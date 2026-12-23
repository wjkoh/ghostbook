package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"
)

// CurrentSchemaVersion is the SQLite PRAGMA user_version expected by this binary.
// Any change to schema.sql MUST bump this version, add an additive transactional
// migration below, and extend upgrade_compat_test.go with a frozen prior-version fixture.
const CurrentSchemaVersion = 4

// ErrSchemaTooNew is returned when opening a SQLite database whose PRAGMA user_version
// exceeds CurrentSchemaVersion (fail-closed protection against unsafe binary downgrades).
var ErrSchemaTooNew = errors.New("database schema version is newer than this ghostbook binary supports")

type schemaMigration struct {
	Version     int
	Description string
	Apply       func(db *sql.DB) error
}

var schemaMigrations = []schemaMigration{
	{
		Version:     1,
		Description: "baseline schema, author secret/revocation/invite columns, and legacy token redaction",
		Apply:       applyMigrationV1,
	},
	{
		Version:     2,
		Description: "derived knowledge graph index tables (graph_nodes, graph_edges, graph_nodes_fts)",
		Apply:       applyMigrationV2,
	},
	{
		Version:     3,
		Description: "per-author permission scopes and allowed chapter prefixes columns",
		Apply:       applyMigrationV3,
	},
	{
		Version:     4,
		Description: "Google OIDC web_sessions and MCP OAuth 2.1 tables (oauth_clients, oauth_auth_codes, oauth_tokens)",
		Apply:       applyMigrationV4,
	},
}

// SchemaSQLHash returns the SHA-256 hex digest of the embedded schema.sql file.
// Used by CI drift tests to ensure schema edits are paired with a versioned migration.
func SchemaSQLHash() string {
	sum := sha256.Sum256([]byte(schemaSQL))
	return hex.EncodeToString(sum[:])
}

// SchemaVersion returns the active SQLite PRAGMA user_version of the opened database.
func (s *Store) SchemaVersion() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return readUserVersion(s.db)
}

func readUserVersion(db *sql.DB) (int, error) {
	var ver int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil {
		return 0, fmt.Errorf("read PRAGMA user_version: %w", err)
	}
	return ver, nil
}

func hasExistingUserTables(db *sql.DB) (bool, error) {
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`).Scan(&count); err != nil {
		return false, fmt.Errorf("inspect sqlite_master: %w", err)
	}
	return count > 0, nil
}

func isMemoryDBPath(dbPath string) bool {
	lower := strings.ToLower(strings.TrimSpace(dbPath))
	return lower == ":memory:" || strings.Contains(lower, "mode=memory")
}

// createPreMigrationBackup writes a consistent online SQLite snapshot via VACUUM INTO
// before mutating an existing database to a newer schema version.
func createPreMigrationBackup(db *sql.DB, dbPath string, fromVersion, toVersion int) (string, error) {
	if isMemoryDBPath(dbPath) || strings.TrimSpace(dbPath) == "" {
		return "", nil
	}
	basePath := fmt.Sprintf("%s.pre-v%d.bak", dbPath, toVersion)
	backupPath := basePath
	if _, err := os.Stat(backupPath); err == nil {
		backupPath = fmt.Sprintf("%s.pre-v%d.%s.bak", dbPath, toVersion, time.Now().UTC().Format("20060102T150405.000000000Z"))
	}
	if _, err := db.Exec(`VACUUM INTO ?`, backupPath); err != nil {
		return "", fmt.Errorf("create pre-migration SQLite backup at %s: %w", backupPath, err)
	}
	if err := os.Chmod(backupPath, 0o600); err != nil {
		return "", fmt.Errorf("chmod pre-migration SQLite backup at %s: %w", backupPath, err)
	}
	slog.Info("sqlite_pre_migration_backup_created",
		"backup_path", backupPath,
		"from_schema_version", fromVersion,
		"to_schema_version", toVersion,
	)
	return backupPath, nil
}

func applyMigrationV1(db *sql.DB) error {
	if _, err := db.Exec(schemaSQL); err != nil {
		return fmt.Errorf("exec schema.sql: %w", err)
	}

	// Idempotent additive column migrations for pre-v1 SQLite databases.
	for _, stmt := range []string{
		`ALTER TABLE authors ADD COLUMN secret_key TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE authors ADD COLUMN revoked INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE authors ADD COLUMN invite_sent_at TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE authors ADD COLUMN invite_message_id TEXT NOT NULL DEFAULT ''`,
	} {
		if _, err := db.Exec(stmt); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
			return fmt.Errorf("migrate schema (%s): %w", stmt, err)
		}
	}

	// Revoke any legacy secretless bare-email or bare-ID tokens from earlier schema versions.
	if _, err := db.Exec(`UPDATE auth_tokens SET revoked = 1 WHERE instr(raw_identifier, ':') = 0`); err != nil {
		return fmt.Errorf("revoke legacy secretless tokens: %w", err)
	}
	// Scrub any legacy plaintext :<secret_key> values previously stored in auth_tokens.raw_identifier.
	if _, err := db.Exec(`
		UPDATE auth_tokens
		SET raw_identifier = substr(raw_identifier, 1, instr(raw_identifier, ':') - 1) || ':redacted'
		WHERE instr(raw_identifier, ':') > 0 AND raw_identifier NOT LIKE '%:redacted'
	`); err != nil {
		return fmt.Errorf("redact legacy auth_tokens raw_identifier: %w", err)
	}
	return nil
}

func applyMigrationV2(db *sql.DB) error {
	const v2DDL = `
CREATE TABLE IF NOT EXISTS graph_nodes (
    id                   TEXT PRIMARY KEY,
    node_kind            TEXT NOT NULL,
    entity_type          TEXT NOT NULL DEFAULT '',
    label                TEXT NOT NULL,
    summary              TEXT NOT NULL DEFAULT '',
    aliases_json         TEXT NOT NULL DEFAULT '[]',
    primary_chapter_slug TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_graph_nodes_kind_type
    ON graph_nodes(node_kind, entity_type);
CREATE INDEX IF NOT EXISTS idx_graph_nodes_primary_slug
    ON graph_nodes(primary_chapter_slug);

CREATE TABLE IF NOT EXISTS graph_edges (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    from_id       TEXT NOT NULL,
    to_id         TEXT NOT NULL,
    relation_type TEXT NOT NULL,
    origin        TEXT NOT NULL,
    source_slug   TEXT NOT NULL DEFAULT '',
    source_anchor TEXT NOT NULL DEFAULT '',
    note          TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_graph_edges_from
    ON graph_edges(from_id, origin, relation_type);
CREATE INDEX IF NOT EXISTS idx_graph_edges_to
    ON graph_edges(to_id, origin, relation_type);
CREATE INDEX IF NOT EXISTS idx_graph_edges_source_slug
    ON graph_edges(source_slug);

CREATE VIRTUAL TABLE IF NOT EXISTS graph_nodes_fts USING fts5(
    id UNINDEXED,
    label,
    aliases,
    summary,
    tokenize = 'porter unicode61'
);
`
	if _, err := db.Exec(v2DDL); err != nil {
		return fmt.Errorf("apply v2 graph schema: %w", err)
	}
	return nil
}

func applyMigrationV3(db *sql.DB) error {
	for _, stmt := range []string{
		`ALTER TABLE authors ADD COLUMN scopes_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE authors ADD COLUMN allowed_chapter_prefixes_json TEXT NOT NULL DEFAULT '[]'`,
	} {
		if _, err := db.Exec(stmt); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
			return fmt.Errorf("apply v3 author scopes schema (%s): %w", stmt, err)
		}
	}
	return nil
}

func (s *Store) initSchema(dbPath string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	curVer, err := readUserVersion(s.db)
	if err != nil {
		return err
	}
	if curVer > CurrentSchemaVersion {
		return fmt.Errorf("%w: database is at v%d, binary supports up to v%d (upgrade ghostbook or restore a pre-migration backup before downgrading)",
			ErrSchemaTooNew, curVer, CurrentSchemaVersion)
	}
	if curVer == CurrentSchemaVersion {
		return nil
	}

	existingTables, err := hasExistingUserTables(s.db)
	if err != nil {
		return err
	}
	if existingTables {
		if _, err := createPreMigrationBackup(s.db, dbPath, curVer, CurrentSchemaVersion); err != nil {
			return err
		}
	}

	for _, m := range schemaMigrations {
		if m.Version <= curVer {
			continue
		}
		// Acquire an IMMEDIATE write transaction and re-verify user_version to prevent cross-process races.
		if _, err := s.db.Exec(`BEGIN IMMEDIATE`); err != nil {
			return fmt.Errorf("begin immediate migration v%d: %w", m.Version, err)
		}
		var liveVer int
		if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&liveVer); err != nil {
			_, _ = s.db.Exec(`ROLLBACK`)
			return fmt.Errorf("re-read PRAGMA user_version before v%d: %w", m.Version, err)
		}
		if liveVer > CurrentSchemaVersion {
			_, _ = s.db.Exec(`ROLLBACK`)
			return fmt.Errorf("%w: database is at v%d, binary supports up to v%d (upgrade ghostbook or restore a pre-migration backup before downgrading)",
				ErrSchemaTooNew, liveVer, CurrentSchemaVersion)
		}
		if liveVer >= m.Version {
			_, _ = s.db.Exec(`COMMIT`)
			curVer = liveVer
			continue
		}
		if err := m.Apply(s.db); err != nil {
			_, _ = s.db.Exec(`ROLLBACK`)
			return fmt.Errorf("apply migration v%d (%s): %w", m.Version, m.Description, err)
		}
		if _, err := s.db.Exec(fmt.Sprintf("PRAGMA user_version = %d", m.Version)); err != nil {
			_, _ = s.db.Exec(`ROLLBACK`)
			return fmt.Errorf("stamp PRAGMA user_version = %d: %w", m.Version, err)
		}
		if _, err := s.db.Exec(`COMMIT`); err != nil {
			_, _ = s.db.Exec(`ROLLBACK`)
			return fmt.Errorf("commit migration v%d: %w", m.Version, err)
		}
		curVer = m.Version
		if existingTables {
			slog.Info("sqlite_schema_migrated",
				"schema_version", m.Version,
				"description", m.Description,
			)
		}
	}

	if curVer != CurrentSchemaVersion {
		return fmt.Errorf("schema migration ended at v%d, expected v%d", curVer, CurrentSchemaVersion)
	}
	return nil
}

func applyMigrationV4(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS web_sessions (
    session_hash TEXT PRIMARY KEY,
    email        TEXT NOT NULL,
    display_name TEXT NOT NULL DEFAULT '',
    author_id    TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    expires_at   TEXT NOT NULL,
    revoked      INTEGER NOT NULL DEFAULT 0
);`,
		`CREATE INDEX IF NOT EXISTS idx_web_sessions_email ON web_sessions(email);`,
		`CREATE INDEX IF NOT EXISTS idx_web_sessions_expires_at ON web_sessions(expires_at);`,
		`CREATE TABLE IF NOT EXISTS oauth_clients (
    client_id                  TEXT PRIMARY KEY,
    client_secret_hash         TEXT NOT NULL DEFAULT '',
    client_name                TEXT NOT NULL DEFAULT '',
    redirect_uris_json         TEXT NOT NULL,
    token_endpoint_auth_method TEXT NOT NULL DEFAULT 'none',
    created_at                 TEXT NOT NULL
);`,
		`CREATE TABLE IF NOT EXISTS oauth_auth_codes (
    code_hash      TEXT PRIMARY KEY,
    client_id      TEXT NOT NULL,
    redirect_uri   TEXT NOT NULL,
    code_challenge TEXT NOT NULL,
    email          TEXT NOT NULL,
    display_name   TEXT NOT NULL DEFAULT '',
    author_id      TEXT NOT NULL DEFAULT '',
    scope          TEXT NOT NULL DEFAULT '',
    resource       TEXT NOT NULL DEFAULT '',
    expires_at     TEXT NOT NULL,
    used           INTEGER NOT NULL DEFAULT 0,
    created_at     TEXT NOT NULL
);`,
		`CREATE INDEX IF NOT EXISTS idx_oauth_auth_codes_expires_at ON oauth_auth_codes(expires_at);`,
		`CREATE TABLE IF NOT EXISTS oauth_tokens (
    token_hash   TEXT PRIMARY KEY,
    token_type   TEXT NOT NULL,
    client_id    TEXT NOT NULL,
    email        TEXT NOT NULL,
    display_name TEXT NOT NULL DEFAULT '',
    author_id    TEXT NOT NULL DEFAULT '',
    scope        TEXT NOT NULL DEFAULT '',
    resource     TEXT NOT NULL DEFAULT '',
    expires_at   TEXT NOT NULL,
    revoked      INTEGER NOT NULL DEFAULT 0,
    created_at   TEXT NOT NULL
);`,
		`CREATE INDEX IF NOT EXISTS idx_oauth_tokens_email ON oauth_tokens(email);`,
		`CREATE INDEX IF NOT EXISTS idx_oauth_tokens_client_id ON oauth_tokens(client_id);`,
		`CREATE INDEX IF NOT EXISTS idx_oauth_tokens_expires_at ON oauth_tokens(expires_at);`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}
