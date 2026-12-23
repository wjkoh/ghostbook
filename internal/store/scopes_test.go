package store_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wjkoh/ghostbook/internal/store"
)

func TestAuthorScopes_PersistenceAndPermissions(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if err := st.SyncConfiguredAuthors(ctx, []store.AuthorConfig{
		{
			ID:          "legacy",
			DisplayName: "Legacy Author",
			Email:       "legacy@example.com",
		},
		{
			ID:          "scout",
			DisplayName: "Scout Agent",
			Email:       "scout@example.com",
			Scopes:      []string{"read"},
		},
		{
			ID:          "ontologist",
			DisplayName: "Ontology Agent",
			Email:       "ontology@example.com",
			Scopes:      []string{"read", "write_ontology"},
		},
		{
			ID:                     "briefing",
			DisplayName:            "Briefing Compiler",
			Email:                  "briefing@example.com",
			Scopes:                 []string{"read", "write_chapters"},
			AllowedChapterPrefixes: []string{"briefing-", "appendix-"},
		},
	}); err != nil {
		t.Fatalf("SyncConfiguredAuthors: %v", err)
	}

	authors, err := st.ListAuthors(ctx)
	if err != nil {
		t.Fatalf("ListAuthors: %v", err)
	}
	byID := make(map[string]store.Author, len(authors))
	for _, a := range authors {
		byID[a.ID] = a
	}

	legacy := byID["legacy"]
	if !legacy.CanRead() || !legacy.CanWriteOntology() || !legacy.CanWriteChapter("01-intro") {
		t.Fatalf("legacy author without scopes must retain full access, got %+v", legacy)
	}

	scout := byID["scout"]
	if !scout.CanRead() {
		t.Fatalf("scout should have read scope")
	}
	if scout.CanWriteChapter("01-intro") || scout.CanWriteOntology() {
		t.Fatalf("scout must not have write permissions, got %+v", scout)
	}

	onto := byID["ontologist"]
	if !onto.CanRead() || !onto.CanWriteOntology() || onto.CanWriteChapter("01-intro") {
		t.Fatalf("ontologist permissions mismatch: %+v", onto)
	}

	brief := byID["briefing"]
	if !brief.CanRead() || brief.CanWriteOntology() {
		t.Fatalf("briefing permissions mismatch: %+v", brief)
	}
	if !brief.CanWriteChapter("briefing-weekly") || !brief.CanWriteChapter("appendix-notes") {
		t.Fatalf("briefing should be allowed to write matching prefixes")
	}
	if brief.CanWriteChapter("01-intro") || brief.CanWriteChapter("core-briefing-weekly") {
		t.Fatalf("briefing must be denied non-matching chapter slugs")
	}

	// Authenticate should also return populated scopes and prefixes
	authed, err := st.Authenticate(ctx, brief.AuthIdentifier())
	if err != nil {
		t.Fatalf("Authenticate briefing: %v", err)
	}
	if len(authed.Scopes) != 2 || len(authed.AllowedChapterPrefixes) != 2 {
		t.Fatalf("Authenticate did not load scopes/prefixes: %+v", authed)
	}

	// Partial UpsertAuthor without Scopes/AllowedChapterPrefixes must preserve existing restrictions
	// rather than silently escalating the author to unrestricted access.
	updatedBrief, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID:          "briefing",
		DisplayName: "Briefing Compiler v2",
		Email:       "briefing@example.com",
	})
	if err != nil {
		t.Fatalf("partial UpsertAuthor briefing: %v", err)
	}
	if updatedBrief.CanWriteOntology() || updatedBrief.CanWriteChapter("01-intro") || !updatedBrief.CanWriteChapter("briefing-weekly") {
		t.Fatalf("partial UpsertAuthor must preserve scopes/prefixes, got %+v", updatedBrief)
	}
}

func TestAuthorScopes_ValidationRejectsInvalidConfig(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if _, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID:          "bad-scope",
		DisplayName: "Bad Scope",
		Email:       "bad-scope@example.com",
		Scopes:      []string{"read", "admin"},
	}); err == nil {
		t.Fatalf("expected error for unknown scope")
	}

	if _, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID:                     "bad-prefix",
		DisplayName:            "Bad Prefix",
		Email:                  "bad-prefix@example.com",
		Scopes:                 []string{"write_chapters"},
		AllowedChapterPrefixes: []string{"../etc/"},
	}); err == nil {
		t.Fatalf("expected error for invalid allowed_chapter_prefixes")
	}
}

func TestAuthorScopes_CorruptJSONFailsClosed(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "corrupt_scopes.db")

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	alice, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID:          "alice",
		DisplayName: "Alice Chen",
		Email:       "alice@example.com",
		Scopes:      []string{"read"},
	})
	if err != nil {
		t.Fatalf("UpsertAuthor: %v", err)
	}

	malformedPayloads := []string{
		"not-json",
		"null",
		"{}",
		`"read"`,
		"",
		`[123]`,
		`[null]`,
		`[""]`,
	}

	rawDB := openRawSQLite(t, dbPath)

	for _, col := range []string{"scopes_json", "allowed_chapter_prefixes_json"} {
		payloads := append([]string(nil), malformedPayloads...)
		if col == "scopes_json" {
			payloads = append(payloads, `["admin"]`)
		} else {
			payloads = append(payloads, `["../etc"]`)
		}
		for _, payload := range payloads {
			// Reset both columns to valid JSON first
			if _, err := rawDB.Exec(`UPDATE authors SET scopes_json = '["read"]', allowed_chapter_prefixes_json = '[]' WHERE id = 'alice'`); err != nil {
				t.Fatalf("reset columns: %v", err)
			}
			if _, err := rawDB.Exec(`UPDATE authors SET `+col+` = ? WHERE id = 'alice'`, payload); err != nil {
				t.Fatalf("corrupt %s with %q: %v", col, payload, err)
			}

			if _, err := st.Authenticate(ctx, alice.AuthIdentifier()); err == nil {
				t.Fatalf("Authenticate must fail closed when %s=%q", col, payload)
			}
			if _, err := st.ResolveAuthorName(ctx, "alice"); err == nil {
				t.Fatalf("ResolveAuthorName(id) must fail closed when %s=%q", col, payload)
			}
			if _, err := st.ResolveAuthorName(ctx, alice.AuthIdentifier()); err == nil {
				t.Fatalf("ResolveAuthorName(cred) must fail closed when %s=%q", col, payload)
			}
			if _, err := st.ListAuthors(ctx); err == nil {
				t.Fatalf("ListAuthors must fail closed when %s=%q", col, payload)
			}
		}
	}
}

func TestUpgradeCompatibility_FrozenV2ToV3AuthorScopes(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "frozen_v2.db")

	rawDB := openRawSQLite(t, dbPath)
	v2DDL := `
CREATE TABLE authors (
    id                TEXT PRIMARY KEY,
    display_name      TEXT NOT NULL,
    git_email         TEXT NOT NULL UNIQUE,
    role_badge        TEXT NOT NULL DEFAULT 'Co-Author',
    secret_key        TEXT NOT NULL DEFAULT '',
    revoked           INTEGER NOT NULL DEFAULT 0,
    invite_sent_at    TEXT NOT NULL DEFAULT '',
    invite_message_id TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE TABLE auth_tokens (
    token_hash      TEXT PRIMARY KEY,
    raw_identifier  TEXT NOT NULL,
    author_id       TEXT NOT NULL REFERENCES authors(id),
    client_label    TEXT NOT NULL,
    revoked         INTEGER NOT NULL DEFAULT 0,
    last_used_at    TEXT,
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
PRAGMA user_version = 2;
`
	if _, err := rawDB.Exec(v2DDL); err != nil {
		t.Fatalf("seed frozen v2 db: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO authors (id, display_name, git_email, role_badge, secret_key) VALUES ('alice', 'Alice Chen', 'alice@example.com', 'Lead', '0123456789abcdef0123456789abcdef')`); err != nil {
		t.Fatalf("insert v2 author: %v", err)
	}
	_ = rawDB.Close()

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open frozen v2 db: %v", err)
	}
	defer func() { _ = st.Close() }()

	if ver, err := st.SchemaVersion(); err != nil || ver != store.CurrentSchemaVersion {
		t.Fatalf("expected schema version %d, got %d (err=%v)", store.CurrentSchemaVersion, ver, err)
	}
	if _, err := os.Stat(dbPath + ".pre-v4.bak"); err != nil {
		t.Fatalf("expected pre-v4 backup: %v", err)
	}

	alice, err := st.Authenticate(ctx, "alice@example.com:0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("Authenticate migrated v2 author: %v", err)
	}
	if len(alice.Scopes) != 0 || !alice.CanRead() || !alice.CanWriteChapter("01-intro") || !alice.CanWriteOntology() {
		t.Fatalf("migrated v2 author must retain full access, got %+v", alice)
	}

	scout, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID:          "scout",
		DisplayName: "Scout Agent",
		Email:       "scout@example.com",
		Scopes:      []string{"read"},
	})
	if err != nil {
		t.Fatalf("UpsertAuthor scoped after v2->v3 upgrade: %v", err)
	}
	if scout.CanWriteChapter("01-intro") || !scout.CanRead() || strings.Join(scout.Scopes, ",") != "read" {
		t.Fatalf("unexpected scout scopes after upgrade: %+v", scout)
	}
}
