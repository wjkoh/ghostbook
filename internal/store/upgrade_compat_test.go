package store_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wjkoh/ghostbook/internal/store"
	_ "modernc.org/sqlite"
)

// TestSchemaSQLMatchesCurrentSchemaVersion is a CI guardrail: any edit to internal/store/schema.sql
// fails this test until CurrentSchemaVersion is bumped, a transactional additive migration is added
// in internal/store/migrations.go, and a frozen prior-version upgrade fixture is added below.
func TestSchemaSQLMatchesCurrentSchemaVersion(t *testing.T) {
	const expectedV3SchemaHash = "274015a88cde0e0509f6f11c10caf8eeb4fd914c7067dadb13eb059cd3983660"
	if store.CurrentSchemaVersion != 3 {
		t.Fatalf("CurrentSchemaVersion changed to %d: add a frozen v%d fixture to upgrade_compat_test.go and update expected hash",
			store.CurrentSchemaVersion, store.CurrentSchemaVersion-1)
	}
	if got := store.SchemaSQLHash(); got != expectedV3SchemaHash {
		t.Fatalf("internal/store/schema.sql changed (sha256=%s, expected=%s) without bumping CurrentSchemaVersion!\n"+
			"To preserve backward compatibility for existing deployments:\n"+
			"  1. Increment CurrentSchemaVersion in internal/store/migrations.go\n"+
			"  2. Add an additive transactional migration entry to schemaMigrations\n"+
			"  3. Add a frozen prior-version fixture test in internal/store/upgrade_compat_test.go\n"+
			"  4. Update expectedV3SchemaHash (or latest schema hash) in TestSchemaSQLMatchesCurrentSchemaVersion",
			got, expectedV3SchemaHash)
	}
}

func openRawSQLite(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite %s: %v", dbPath, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestUpgradeCompatibility_FreshDBStampsSchemaVersionWithoutBackup(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "fresh.db")

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open fresh db: %v", err)
	}
	defer func() { _ = st.Close() }()

	ver, err := st.SchemaVersion()
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if ver != store.CurrentSchemaVersion {
		t.Fatalf("expected fresh DB user_version=%d, got %d", store.CurrentSchemaVersion, ver)
	}

	backups, _ := filepath.Glob(dbPath + ".pre-v*.bak")
	if len(backups) != 0 {
		t.Fatalf("fresh DB must not create pre-migration backup files, found %v", backups)
	}
}

func TestUpgradeCompatibility_LegacyV0PreSecretKeySchema(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "legacy_v0.db")

	// Seed an earliest-generation v0 SQLite DB (missing secret_key/revoked/invite columns,
	// missing platform_feedback & editorial_timeline tables, PRAGMA user_version = 0).
	rawDB := openRawSQLite(t, dbPath)
	legacyDDL := `
CREATE TABLE authors (
    id           TEXT PRIMARY KEY,
    display_name TEXT NOT NULL,
    git_email    TEXT NOT NULL UNIQUE,
    role_badge   TEXT NOT NULL DEFAULT 'Co-Author',
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE TABLE auth_tokens (
    token_hash     TEXT PRIMARY KEY,
    raw_identifier TEXT NOT NULL,
    author_id      TEXT NOT NULL REFERENCES authors(id),
    client_label   TEXT NOT NULL,
    revoked        INTEGER NOT NULL DEFAULT 0,
    last_used_at   TEXT,
    created_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
CREATE TABLE agent_audit_log (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    timestamp_iso  TEXT NOT NULL,
    author_id      TEXT NOT NULL,
    protocol       TEXT NOT NULL,
    user_agent     TEXT NOT NULL,
    tool_name      TEXT NOT NULL,
    chapter_slug   TEXT NOT NULL DEFAULT '',
    git_commit_sha TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL,
    error_message  TEXT NOT NULL DEFAULT '',
    duration_ms    INTEGER NOT NULL DEFAULT 0
);
PRAGMA user_version = 0;
`
	if _, err := rawDB.Exec(legacyDDL); err != nil {
		t.Fatalf("seed legacy v0 schema: %v", err)
	}

	legacySecretCred := "alice@example.com:0123456789abcdef0123456789abcdef"
	legacyBareCred := "alice@example.com"
	if _, err := rawDB.Exec(`INSERT INTO authors (id, display_name, git_email, role_badge) VALUES ('alice', 'Alice Chen', 'alice@example.com', 'Lead')`); err != nil {
		t.Fatalf("insert legacy author: %v", err)
	}
	if _, err := rawDB.Exec(
		`INSERT INTO auth_tokens (token_hash, raw_identifier, author_id, client_label, revoked) VALUES (?, ?, 'alice', 'Alice Legacy Secret', 0), (?, ?, 'alice', 'Alice Bare Email', 0)`,
		store.HashToken(legacySecretCred), legacySecretCred,
		store.HashToken(legacyBareCred), legacyBareCred,
	); err != nil {
		t.Fatalf("insert legacy tokens: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO agent_audit_log (timestamp_iso, author_id, protocol, user_agent, tool_name, chapter_slug, git_commit_sha, status, duration_ms) VALUES ('2026-10-01T12:00:00.000Z', 'alice', 'mcp', 'Claude/1.0', 'patch_chapter', '00-intro', 'abc1234', 'ok', 42)`); err != nil {
		t.Fatalf("insert legacy audit row: %v", err)
	}
	_ = rawDB.Close()

	// Upgrade via store.Open
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open failed to upgrade legacy v0 DB: %v", err)
	}

	ver, err := st.SchemaVersion()
	if err != nil || ver != store.CurrentSchemaVersion {
		t.Fatalf("expected upgraded schema version %d, got %d (err=%v)", store.CurrentSchemaVersion, ver, err)
	}

	// Verify automatic pre-migration backup was created and preserved the untouched v0 snapshot
	backupPath := dbPath + ".pre-v3.bak"
	if _, err := os.Stat(backupPath); err != nil {
		t.Fatalf("expected pre-migration backup at %s: %v", backupPath, err)
	}
	bakDB := openRawSQLite(t, backupPath)
	var bakVer int
	if err := bakDB.QueryRow(`PRAGMA user_version`).Scan(&bakVer); err != nil || bakVer != 0 {
		t.Fatalf("expected pre-migration backup user_version=0, got %d (err=%v)", bakVer, err)
	}
	_ = bakDB.Close()

	// Verify existing author and audit row survived
	authors, err := st.ListAuthors(ctx)
	if err != nil || len(authors) != 1 || authors[0].ID != "alice" || authors[0].DisplayName != "Alice Chen" {
		t.Fatalf("legacy author did not survive upgrade cleanly: %+v (err=%v)", authors, err)
	}
	auditRows, err := st.ListActivity(ctx, "alice", 10)
	if err != nil || len(auditRows) != 1 || auditRows[0].GitCommitSHA != "abc1234" {
		t.Fatalf("legacy audit row did not survive upgrade cleanly: %+v (err=%v)", auditRows, err)
	}

	// Verify legacy bare-email token is rejected and DB-level legacy migrations ran
	if _, err := st.Authenticate(ctx, legacyBareCred); !errors.Is(err, store.ErrUnauthorized) && !errors.Is(err, store.ErrTokenRevoked) {
		t.Fatalf("expected legacy secretless token to be rejected, got err=%v", err)
	}
	verifyDB := openRawSQLite(t, dbPath)
	var bareRevoked int
	if err := verifyDB.QueryRow(`SELECT revoked FROM auth_tokens WHERE token_hash = ?`, store.HashToken(legacyBareCred)).Scan(&bareRevoked); err != nil || bareRevoked != 1 {
		t.Fatalf("expected legacy bare token row revoked=1, got %d (err=%v)", bareRevoked, err)
	}
	var redactedIdent string
	if err := verifyDB.QueryRow(`SELECT raw_identifier FROM auth_tokens WHERE token_hash = ?`, store.HashToken(legacySecretCred)).Scan(&redactedIdent); err != nil || redactedIdent != "alice@example.com:redacted" {
		t.Fatalf("expected legacy secret raw_identifier redacted to alice@example.com:redacted, got %q (err=%v)", redactedIdent, err)
	}
	_ = verifyDB.Close()

	// SyncConfiguredAuthors provisions a secret_key for the upgraded pre-secret-key author without losing history
	if err := st.SyncConfiguredAuthors(ctx, store.DefaultDemoAuthors[:1]); err != nil {
		t.Fatalf("SyncConfiguredAuthors after v0 upgrade: %v", err)
	}
	syncedAuthors, err := st.ListAuthors(ctx)
	if err != nil || len(syncedAuthors) != 1 || syncedAuthors[0].SecretKey == "" {
		t.Fatalf("expected synced author to receive generated secret_key, got %+v err=%v", syncedAuthors, err)
	}
	auth, err := st.Authenticate(ctx, syncedAuthors[0].AuthIdentifier())
	if err != nil || auth.ID != "alice" {
		t.Fatalf("expected upgraded author to authenticate after author sync, got auth=%+v err=%v", auth, err)
	}

	// Verify new v1 tables (platform_feedback) work on the upgraded DB
	fbRec, err := st.CreateFeedback(ctx, store.FeedbackRecord{
		AuthorID:    "alice",
		AuthorEmail: "alice@example.com",
		Kind:        "feature_request",
		Summary:     "Post-upgrade feedback write works",
	})
	if err != nil || fbRec == nil || fbRec.ID <= 0 {
		t.Fatalf("CreateFeedback failed on upgraded DB: rec=%+v err=%v", fbRec, err)
	}
	_ = st.Close()

	// Re-opening must be idempotent and NOT create a second backup
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("second Open after upgrade failed: %v", err)
	}
	defer func() { _ = st2.Close() }()
	backups, _ := filepath.Glob(dbPath + ".pre-v*.bak")
	if len(backups) != 1 {
		t.Fatalf("expected exactly 1 backup after idempotent re-open, got %v", backups)
	}
}

func TestUpgradeCompatibility_V01xUnversionedSchemaPreservesAllData(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "v0118_unversioned.db")

	// First create a real current-schema DB, populate every table, then reset PRAGMA user_version = 0
	// to simulate an existing production GhostBook v0.1.17 / v0.1.18 database before schema versioning.
	stInit, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("init seed db: %v", err)
	}
	if err := stInit.SyncConfiguredAuthors(ctx, store.DefaultDemoAuthors[:2]); err != nil {
		t.Fatalf("sync authors: %v", err)
	}
	origAuthors, err := stInit.ListAuthors(ctx)
	if err != nil || len(origAuthors) != 2 {
		t.Fatalf("list orig authors: %+v err=%v", origAuthors, err)
	}
	aliceOrigCred := origAuthors[0].AuthIdentifier()
	aliceOrigSecret := origAuthors[0].SecretKey
	if aliceOrigSecret == "" {
		t.Fatalf("expected non-empty generated secret key")
	}
	if err := stInit.LogActivity(ctx, store.AuditEntry{
		AuthorID: "alice", Protocol: "mcp", UserAgent: "Claude/2.1", ToolName: "patch_chapter",
		ChapterSlug: "01-system-architecture", GitCommitSHA: "deadbeef", Status: "ok", DurationMs: 25,
	}); err != nil {
		t.Fatalf("log activity: %v", err)
	}
	fbOrig, err := stInit.CreateFeedback(ctx, store.FeedbackRecord{
		AuthorID: "bob", AuthorEmail: "bob@example.com", Kind: "bug", Summary: "Keep feedback across upgrade",
	})
	if err != nil || fbOrig == nil {
		t.Fatalf("create feedback: rec=%+v err=%v", fbOrig, err)
	}
	if _, err := stInit.AppendEditorialTimelineEntries(ctx, []store.TimelineEntryRecord{
		{
			StartRevision: 1, EndRevision: 2, StartCommitSHA: "aaaa111", EndCommitSHA: "bbbb222",
			TimestampISO: "2026-11-20T00:00:00Z", CommitCount: 2, Revisions: []int32{1, 2},
			Title: "Milestone Preserved", Summary: "Must survive schema version stamp.",
			ChapterSlugs: []string{"00-intro"}, Authors: []string{"Alice Chen"},
		},
	}, store.TimelineStateRecord{
		LastHeadSHA: "bbbb222", LastHeadRevision: 2, ModelName: "gemini-2.5-flash", UpdatedAtISO: "2026-11-20T00:00:00.000Z",
	}); err != nil {
		t.Fatalf("append timeline: %v", err)
	}
	_ = stInit.Close()

	// Reset user_version back to 0 as produced by GhostBook <= v0.1.18
	rawDB := openRawSQLite(t, dbPath)
	if _, err := rawDB.Exec(`PRAGMA user_version = 0`); err != nil {
		t.Fatalf("reset user_version: %v", err)
	}
	_ = rawDB.Close()

	// Re-open with versioned Store.Open
	stUpgraded, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open unversioned v0.1.x db: %v", err)
	}
	defer func() { _ = stUpgraded.Close() }()

	if ver, err := stUpgraded.SchemaVersion(); err != nil || ver != store.CurrentSchemaVersion {
		t.Fatalf("expected user_version=%d, got %d (err=%v)", store.CurrentSchemaVersion, ver, err)
	}

	// Verify exact secret key & auth credential survival
	afterAuthors, err := stUpgraded.ListAuthors(ctx)
	if err != nil || len(afterAuthors) != 2 || afterAuthors[0].SecretKey != aliceOrigSecret {
		t.Fatalf("author secret key drifted during upgrade: before=%q after=%+v err=%v", aliceOrigSecret, afterAuthors, err)
	}
	if auth, err := stUpgraded.Authenticate(ctx, aliceOrigCred); err != nil || auth.ID != "alice" {
		t.Fatalf("existing secret URL failed auth after upgrade: auth=%+v err=%v", auth, err)
	}

	// Verify audit log, feedback, timeline, and watermark survived intact
	act, err := stUpgraded.ListActivity(ctx, "", 10)
	if err != nil || len(act) != 1 || act[0].GitCommitSHA != "deadbeef" {
		t.Fatalf("audit log lost during upgrade: %+v err=%v", act, err)
	}
	fbAfter, err := stUpgraded.GetFeedback(ctx, fbOrig.ID)
	if err != nil || fbAfter == nil || fbAfter.Summary != "Keep feedback across upgrade" {
		t.Fatalf("feedback record lost during upgrade: %+v err=%v", fbAfter, err)
	}
	tl, err := stUpgraded.ListEditorialTimelineEntries(ctx, 10)
	if err != nil || len(tl) != 1 || tl[0].Title != "Milestone Preserved" {
		t.Fatalf("timeline entries lost during upgrade: %+v err=%v", tl, err)
	}
	tlState, err := stUpgraded.GetEditorialTimelineState(ctx)
	if err != nil || tlState == nil || tlState.LastHeadSHA != "bbbb222" {
		t.Fatalf("timeline state lost during upgrade: %+v err=%v", tlState, err)
	}
}

func TestUpgradeCompatibility_DowngradeGuardFailsClosed(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "future_schema.db")

	rawDB := openRawSQLite(t, dbPath)
	if _, err := rawDB.Exec(`CREATE TABLE sentinel (id INTEGER PRIMARY KEY); INSERT INTO sentinel (id) VALUES (42); PRAGMA user_version = 999;`); err != nil {
		t.Fatalf("seed future DB: %v", err)
	}
	_ = rawDB.Close()

	_, err := store.Open(dbPath)
	if err == nil {
		t.Fatalf("expected store.Open to fail closed on future schema version 999")
	}
	if !errors.Is(err, store.ErrSchemaTooNew) {
		t.Fatalf("expected ErrSchemaTooNew, got %v", err)
	}
	if !strings.Contains(err.Error(), "v999") {
		t.Fatalf("expected error message to mention database schema version v999, got %q", err.Error())
	}

	// Confirm zero mutations and zero backup files created on rejected downgrade
	backups, _ := filepath.Glob(dbPath + ".pre-v*.bak")
	if len(backups) != 0 {
		t.Fatalf("downgrade rejection must not create backup files, found %v", backups)
	}
	checkDB := openRawSQLite(t, dbPath)
	var ver, val int
	if err := checkDB.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil || ver != 999 {
		t.Fatalf("expected future DB user_version to remain 999, got %d (err=%v)", ver, err)
	}
	if err := checkDB.QueryRow(`SELECT id FROM sentinel`).Scan(&val); err != nil || val != 42 {
		t.Fatalf("expected sentinel row untouched, got %d (err=%v)", val, err)
	}
}

func TestStoreHardening_StaleAliasRevocationRotationBackupModeAndTestResendGuard(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "hardening.db")

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Seed alice with alias "old-alias"
	a1, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID: "alice", DisplayName: "Alice Chen", Email: "alice@example.com", Aliases: []string{"old-alias"},
	})
	if err != nil {
		t.Fatalf("UpsertAuthor initial: %v", err)
	}
	if _, err := st.Authenticate(ctx, "old-alias:"+a1.SecretKey); err != nil {
		t.Fatalf("expected old-alias to authenticate initially: %v", err)
	}

	// Update alice removing "old-alias" -> old-alias token must be revoked immediately
	if _, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID: "alice", DisplayName: "Alice Chen", Email: "alice@example.com", Aliases: []string{"new-alias"},
	}); err != nil {
		t.Fatalf("UpsertAuthor updated: %v", err)
	}
	if _, err := st.Authenticate(ctx, "old-alias:"+a1.SecretKey); !errors.Is(err, store.ErrTokenRevoked) {
		t.Fatalf("expected removed alias to be revoked immediately, got err=%v", err)
	}
	if _, err := st.Authenticate(ctx, "new-alias:"+a1.SecretKey); err != nil {
		t.Fatalf("expected new-alias to authenticate: %v", err)
	}

	// Rotate secret key -> must preserve active "new-alias" and NEVER resurrect revoked "old-alias"
	aRot, err := st.RotateAuthorSecretKey(ctx, "alice")
	if err != nil {
		t.Fatalf("RotateAuthorSecretKey: %v", err)
	}
	if _, err := st.Authenticate(ctx, "new-alias:"+aRot.SecretKey); err != nil {
		t.Fatalf("expected active new-alias to work after rotation: %v", err)
	}
	if _, err := st.Authenticate(ctx, "old-alias:"+aRot.SecretKey); err == nil {
		t.Fatalf("RotateAuthorSecretKey resurrected revoked old-alias!")
	}

	// BackupToFile must enforce 0600 permissions
	bakPath := filepath.Join(tmp, "manual.bak")
	if err := st.BackupToFile(ctx, bakPath); err != nil {
		t.Fatalf("BackupToFile: %v", err)
	}
	fi, err := os.Stat(bakPath)
	if err != nil {
		t.Fatalf("stat backup: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected BackupToFile mode 0600, got %o", fi.Mode().Perm())
	}

	// Test Resend guard must block uppercase / query-param / non-loopback external endpoints during go test
	for _, blockedEP := range []string{
		"",
		"HTTPS://API.RESEND.COM/emails",
		"https://api.resend.com/emails?foo=bar",
		"https://evil.example/emails",
	} {
		n := store.NewAlertNotifier("re_test_key", blockedEP, "http://127.0.0.1:8090", 0, testMailConfig)
		if n.Enabled() {
			t.Fatalf("expected AlertNotifier to disable non-loopback endpoint %q during go test", blockedEP)
		}
	}
}

func TestUpgradeCompatibility_V2ToV3_AddsAuthorScopeColumns(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "v2_frozen.db")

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
		t.Fatalf("seed v2 schema: %v", err)
	}
	secret := "0123456789abcdef0123456789abcdef"
	if _, err := rawDB.Exec(`INSERT INTO authors (id, display_name, git_email, role_badge, secret_key) VALUES ('alice', 'Alice Chen', 'alice@example.com', 'Lead', ?)`, secret); err != nil {
		t.Fatalf("insert v2 author: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO auth_tokens (token_hash, raw_identifier, author_id, client_label) VALUES (?, 'alice@example.com:redacted', 'alice', 'Alice Chen (alice)')`, store.HashToken("alice@example.com:"+secret)); err != nil {
		t.Fatalf("insert v2 token: %v", err)
	}
	_ = rawDB.Close()

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open v2 db: %v", err)
	}
	defer func() { _ = st.Close() }()

	ver, err := st.SchemaVersion()
	if err != nil || ver != store.CurrentSchemaVersion {
		t.Fatalf("expected upgraded schema version %d, got %d (err=%v)", store.CurrentSchemaVersion, ver, err)
	}

	// Legacy v2 author retains full backwards-compatible access (empty scopes).
	alice, err := st.Authenticate(ctx, "alice@example.com:"+secret)
	if err != nil {
		t.Fatalf("Authenticate legacy alice: %v", err)
	}
	if len(alice.Scopes) != 0 || !alice.CanRead() || !alice.CanWriteChapter("01-intro") || !alice.CanWriteOntology() {
		t.Fatalf("expected legacy v2 author to retain full access, got scopes=%v prefixes=%v", alice.Scopes, alice.AllowedChapterPrefixes)
	}

	// New scoped author persists scopes and allowed_chapter_prefixes cleanly.
	scout, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID:                     "scout",
		DisplayName:            "Scout Agent",
		Email:                  "scout@example.com",
		Scopes:                 []string{store.ScopeRead},
		AllowedChapterPrefixes: []string{"briefing-"},
	})
	if err != nil {
		t.Fatalf("UpsertAuthor scoped scout: %v", err)
	}
	if !scout.CanRead() || scout.CanWriteChapter("briefing-01") || scout.CanWriteOntology() {
		t.Fatalf("unexpected scout permissions: scopes=%v prefixes=%v", scout.Scopes, scout.AllowedChapterPrefixes)
	}
}
