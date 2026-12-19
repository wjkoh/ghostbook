package store_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/wjkoh/ghostbook/internal/store"
)

func TestAuthorScopes_LoadSyncAndEvaluate(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	authorsPath := filepath.Join(tmp, "authors.json")

	rawJSON := `[
		{
			"id": "legacy",
			"display_name": "Legacy Editor",
			"email": "legacy@example.com"
		},
		{
			"id": "scout",
			"display_name": "Scout Agent",
			"email": "scout@example.com",
			"role_badge": "Agent · Read-Only",
			"scopes": ["read"]
		},
		{
			"id": "ontologist",
			"display_name": "Ontology Agent",
			"email": "ontologist@example.com",
			"role_badge": "Agent · Ontology",
			"scopes": ["read", "write_ontology"]
		},
		{
			"id": "briefer",
			"display_name": "Briefing Compiler",
			"email": "briefer@example.com",
			"role_badge": "Agent · Briefings",
			"scopes": ["read", "write_chapters"],
			"allowed_chapter_prefixes": ["briefing-", "appendix-"]
		}
	]`
	if err := os.WriteFile(authorsPath, []byte(rawJSON), 0o600); err != nil {
		t.Fatalf("write authors.json: %v", err)
	}

	cfgs, err := store.LoadAuthorsFile(authorsPath)
	if err != nil {
		t.Fatalf("LoadAuthorsFile: %v", err)
	}
	if len(cfgs) != 4 {
		t.Fatalf("expected 4 authors, got %d", len(cfgs))
	}

	st, err := store.Open(filepath.Join(tmp, "book.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if err := st.SyncConfiguredAuthors(ctx, cfgs); err != nil {
		t.Fatalf("SyncConfiguredAuthors: %v", err)
	}

	// 1. Legacy author (omitted scopes) retains full access.
	legacy, err := st.ResolveAuthorName(ctx, "legacy")
	if err != nil {
		t.Fatalf("ResolveAuthorName(legacy): %v", err)
	}
	legacyAuth, err := st.Authenticate(ctx, legacy.AuthIdentifier())
	if err != nil {
		t.Fatalf("Authenticate(legacy): %v", err)
	}
	if !legacyAuth.CanRead() || !legacyAuth.CanWriteChapter("01-intro") || !legacyAuth.CanWriteOntology() {
		t.Fatalf("expected legacy author to have full access, got scopes=%v", legacyAuth.Scopes)
	}

	// 2. Read-only scout can read, cannot write chapters or ontology.
	scout, err := st.ResolveAuthorName(ctx, "scout")
	if err != nil {
		t.Fatalf("ResolveAuthorName(scout): %v", err)
	}
	scoutAuth, err := st.Authenticate(ctx, scout.AuthIdentifier())
	if err != nil {
		t.Fatalf("Authenticate(scout): %v", err)
	}
	if !scoutAuth.CanRead() {
		t.Fatalf("expected scout CanRead=true")
	}
	if scoutAuth.CanWriteChapter("01-intro") || scoutAuth.CanWriteOntology() {
		t.Fatalf("expected scout write permissions false, got scopes=%v", scoutAuth.Scopes)
	}

	// 3. Ontology agent can read and write ontology, cannot write chapters.
	onto, err := st.ResolveAuthorName(ctx, "ontologist")
	if err != nil {
		t.Fatalf("ResolveAuthorName(ontologist): %v", err)
	}
	ontoAuth, err := st.Authenticate(ctx, onto.AuthIdentifier())
	if err != nil {
		t.Fatalf("Authenticate(ontologist): %v", err)
	}
	if !ontoAuth.CanRead() || !ontoAuth.CanWriteOntology() || ontoAuth.CanWriteChapter("01-intro") {
		t.Fatalf("unexpected ontologist permissions: scopes=%v", ontoAuth.Scopes)
	}

	// 4. Chapter-scoped briefer can only write matching prefixes.
	briefer, err := st.ResolveAuthorName(ctx, "briefer")
	if err != nil {
		t.Fatalf("ResolveAuthorName(briefer): %v", err)
	}
	brieferAuth, err := st.Authenticate(ctx, briefer.AuthIdentifier())
	if err != nil {
		t.Fatalf("Authenticate(briefer): %v", err)
	}
	if !brieferAuth.CanRead() || brieferAuth.CanWriteOntology() {
		t.Fatalf("unexpected briefer read/ontology permissions: scopes=%v", brieferAuth.Scopes)
	}
	if !brieferAuth.CanWriteChapter("briefing-weekly") || !brieferAuth.CanWriteChapter("appendix-a") {
		t.Fatalf("expected briefer to write matching prefixes, got %v", brieferAuth.AllowedChapterPrefixes)
	}
	if brieferAuth.CanWriteChapter("01-architecture") || brieferAuth.CanWriteChapter("SUMMARY") {
		t.Fatalf("expected briefer to be denied non-matching slugs")
	}
}

func TestAuthorScopes_ValidationRejectsInvalidConfig(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "book.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if _, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID:          "bad-scope",
		DisplayName: "Bad Scope",
		Email:       "bad-scope@example.com",
		Scopes:      []string{"read", "superadmin"},
	}); err == nil {
		t.Fatalf("expected invalid scope to be rejected")
	}

	if _, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID:                     "bad-prefix",
		DisplayName:            "Bad Prefix",
		Email:                  "bad-prefix@example.com",
		Scopes:                 []string{"read", "write_chapters"},
		AllowedChapterPrefixes: []string{"../etc"},
	}); err == nil {
		t.Fatalf("expected invalid allowed_chapter_prefixes to be rejected")
	}
}
