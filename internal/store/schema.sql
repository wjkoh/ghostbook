CREATE TABLE IF NOT EXISTS authors (
    id                TEXT PRIMARY KEY,          -- e.g. "alice", "bob", "carol"
    display_name      TEXT NOT NULL,             -- e.g. "Alice Chen"
    git_email         TEXT NOT NULL UNIQUE,      -- e.g. "alice@example.com"
    role_badge        TEXT NOT NULL DEFAULT 'Co-Author',
    secret_key        TEXT NOT NULL DEFAULT '',  -- Per-author random secret key for /u/{email}:{secret-key}/...
    revoked           INTEGER NOT NULL DEFAULT 0, -- 1 when author credentials have been revoked
    invite_sent_at                TEXT NOT NULL DEFAULT '',  -- RFC3339 timestamp when onboarding email was sent via Resend
    invite_message_id             TEXT NOT NULL DEFAULT '',  -- Resend message ID for audit/idempotency
    scopes_json                   TEXT NOT NULL DEFAULT '[]', -- Optional JSON array of scopes; '[]' = full legacy access
    allowed_chapter_prefixes_json TEXT NOT NULL DEFAULT '[]', -- Optional JSON array of allowed chapter slug prefixes
    created_at                    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS auth_tokens (
    token_hash      TEXT PRIMARY KEY,          -- SHA-256 hex digest of canonical <alias>:<secret_key>
    raw_identifier  TEXT NOT NULL,             -- Redacted label (<alias>:redacted)
    author_id       TEXT NOT NULL REFERENCES authors(id),
    client_label    TEXT NOT NULL,             -- e.g. "Alice Chen (alice)"
    revoked         INTEGER NOT NULL DEFAULT 0,
    last_used_at    TEXT,
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

-- SQLite FTS5 Virtual Table for BM25 Full-Text Search across chapters
CREATE VIRTUAL TABLE IF NOT EXISTS chapters_fts USING fts5(
    slug UNINDEXED,
    title,
    headings,
    body_markdown,
    tokenize = 'porter unicode61'
);

-- Immutable Audit Trail of every MCP and ConnectRPC tool invocation (both reads and writes)
CREATE TABLE IF NOT EXISTS agent_audit_log (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    timestamp_iso   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    author_id       TEXT NOT NULL,
    protocol        TEXT NOT NULL,             -- "mcp" or "connectrpc"
    user_agent      TEXT NOT NULL,             -- Distinguishes Claude, ChatGPT, Gemini, Cursor, and CLI agents
    tool_name       TEXT NOT NULL,             -- e.g. "read_chapter", "patch_chapter"
    chapter_slug    TEXT NOT NULL DEFAULT '',
    git_commit_sha  TEXT NOT NULL DEFAULT '',  -- Resulting commit SHA if write succeeded
    status          TEXT NOT NULL,             -- "ok", "conflict", "invalid_arg", "not_found", "error"
    error_message   TEXT NOT NULL DEFAULT '',
    duration_ms     INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_audit_timestamp ON agent_audit_log(timestamp_iso DESC);
CREATE INDEX IF NOT EXISTS idx_audit_author_id_desc ON agent_audit_log(author_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_audit_author_timestamp ON agent_audit_log(author_id, timestamp_iso DESC);

-- Platform bug reports, UX friction notes, and feature requests submitted via report_platform_feedback
CREATE TABLE IF NOT EXISTS platform_feedback (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    author_id         TEXT NOT NULL,
    author_email      TEXT NOT NULL DEFAULT '',
    user_agent        TEXT NOT NULL DEFAULT '',
    kind              TEXT NOT NULL CHECK (kind IN ('bug', 'feature_request', 'ux_friction')),
    summary           TEXT NOT NULL,
    details           TEXT NOT NULL DEFAULT '',
    chapter_slug      TEXT NOT NULL DEFAULT '',
    revision_sha      TEXT NOT NULL DEFAULT '',
    recent_context    TEXT NOT NULL DEFAULT '',
    resend_message_id TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'resolved'))
);

CREATE INDEX IF NOT EXISTS idx_platform_feedback_author_created
    ON platform_feedback(author_id, created_at DESC);

-- Immutable append-only AI editorial timeline entries and watermark state
CREATE TABLE IF NOT EXISTS editorial_timeline_entries (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    start_revision      INTEGER NOT NULL,
    end_revision        INTEGER NOT NULL,
    start_commit_sha    TEXT NOT NULL DEFAULT '',
    end_commit_sha      TEXT NOT NULL DEFAULT '',
    timestamp_iso       TEXT NOT NULL,
    start_timestamp_iso TEXT NOT NULL DEFAULT '',
    commit_count        INTEGER NOT NULL DEFAULT 1,
    revisions_json      TEXT NOT NULL DEFAULT '[]',
    title               TEXT NOT NULL,
    summary             TEXT NOT NULL,
    chapter_slugs_json  TEXT NOT NULL DEFAULT '[]',
    authors_json        TEXT NOT NULL DEFAULT '[]',
    created_at          TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

CREATE INDEX IF NOT EXISTS idx_timeline_end_rev
    ON editorial_timeline_entries(end_revision DESC, id DESC);

CREATE TABLE IF NOT EXISTS editorial_timeline_state (
    singleton_id       INTEGER PRIMARY KEY CHECK (singleton_id = 1),
    last_head_sha      TEXT NOT NULL,
    last_head_revision INTEGER NOT NULL,
    model_name         TEXT NOT NULL DEFAULT '',
    updated_at         TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

-- Derived, rebuildable knowledge graph index (populated from src/ONTOLOGY.json and chapter Markdown)
CREATE TABLE IF NOT EXISTS graph_nodes (
    id                   TEXT PRIMARY KEY,
    node_kind            TEXT NOT NULL,             -- "chapter" or "entity"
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
    origin        TEXT NOT NULL,                    -- "ontology", "explicit_link", "entity_mention"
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

CREATE TABLE IF NOT EXISTS web_sessions (
    session_hash TEXT PRIMARY KEY,
    email        TEXT NOT NULL,
    display_name TEXT NOT NULL DEFAULT '',
    author_id    TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    expires_at   TEXT NOT NULL,
    revoked      INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_web_sessions_email
    ON web_sessions(email);
CREATE INDEX IF NOT EXISTS idx_web_sessions_expires_at
    ON web_sessions(expires_at);

CREATE TABLE IF NOT EXISTS oauth_clients (
    client_id                  TEXT PRIMARY KEY,
    client_secret_hash         TEXT NOT NULL DEFAULT '',
    client_name                TEXT NOT NULL DEFAULT '',
    redirect_uris_json         TEXT NOT NULL,
    token_endpoint_auth_method TEXT NOT NULL DEFAULT 'none',
    created_at                 TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS oauth_auth_codes (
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
);

CREATE INDEX IF NOT EXISTS idx_oauth_auth_codes_expires_at
    ON oauth_auth_codes(expires_at);

CREATE TABLE IF NOT EXISTS oauth_tokens (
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
);

CREATE INDEX IF NOT EXISTS idx_oauth_tokens_email
    ON oauth_tokens(email);
CREATE INDEX IF NOT EXISTS idx_oauth_tokens_client_id
    ON oauth_tokens(client_id);
CREATE INDEX IF NOT EXISTS idx_oauth_tokens_expires_at
    ON oauth_tokens(expires_at);
