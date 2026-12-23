package store_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/wjkoh/ghostbook/internal/store"
)

func TestUpgradeCompatibility_FrozenV1ToV2GraphIndexMigration(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "frozen_v1.db")

	// Seed a frozen v1 SQLite database (PRAGMA user_version = 1, no graph_* tables).
	rawDB := openRawSQLite(t, dbPath)
	frozenV1DDL := `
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
CREATE VIRTUAL TABLE chapters_fts USING fts5(slug UNINDEXED, title, headings, body_markdown, tokenize = 'porter unicode61');
CREATE TABLE agent_audit_log (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    timestamp_iso   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    author_id       TEXT NOT NULL,
    protocol        TEXT NOT NULL,
    user_agent      TEXT NOT NULL,
    tool_name       TEXT NOT NULL,
    chapter_slug    TEXT NOT NULL DEFAULT '',
    git_commit_sha  TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL,
    error_message   TEXT NOT NULL DEFAULT '',
    duration_ms     INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE platform_feedback (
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
CREATE TABLE editorial_timeline_entries (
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
CREATE TABLE editorial_timeline_state (
    singleton_id       INTEGER PRIMARY KEY CHECK (singleton_id = 1),
    last_head_sha      TEXT NOT NULL,
    last_head_revision INTEGER NOT NULL,
    model_name         TEXT NOT NULL DEFAULT '',
    updated_at         TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
PRAGMA user_version = 1;
`
	if _, err := rawDB.Exec(frozenV1DDL); err != nil {
		t.Fatalf("seed frozen v1 schema: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO authors (id, display_name, git_email, secret_key) VALUES ('alice', 'Alice Chen', 'alice@example.com', '0123456789abcdef0123456789abcdef')`); err != nil {
		t.Fatalf("insert v1 author: %v", err)
	}
	_ = rawDB.Close()

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open failed on frozen v1 db: %v", err)
	}
	defer func() { _ = st.Close() }()

	if ver, err := st.SchemaVersion(); err != nil || ver != store.CurrentSchemaVersion {
		t.Fatalf("expected upgraded schema version %d, got %d (err=%v)", store.CurrentSchemaVersion, ver, err)
	}

	backupPath := dbPath + ".pre-v3.bak"
	if _, err := os.Stat(backupPath); err != nil {
		t.Fatalf("expected pre-v3 backup at %s: %v", backupPath, err)
	}
	bakDB := openRawSQLite(t, backupPath)
	var bakVer int
	if err := bakDB.QueryRow(`PRAGMA user_version`).Scan(&bakVer); err != nil || bakVer != 1 {
		t.Fatalf("expected pre-v2 backup user_version=1, got %d (err=%v)", bakVer, err)
	}
	_ = bakDB.Close()

	// Verify existing author survived and new graph index works
	authors, err := st.ListAuthors(ctx)
	if err != nil || len(authors) != 1 || authors[0].ID != "alice" {
		t.Fatalf("v1 author did not survive v2 upgrade: %+v err=%v", authors, err)
	}
	if err := st.ReplaceGraphIndex(ctx,
		[]store.GraphNode{
			{ID: "chapter:01-arch", NodeKind: store.GraphNodeKindChapter, EntityType: "chapter", Label: "Architecture"},
			{ID: "entity:sqlite", NodeKind: store.GraphNodeKindEntity, EntityType: "technology", Label: "SQLite", Aliases: []string{"SQLite3", "FTS5"}, PrimaryChapterSlug: "01-arch"},
		},
		[]store.GraphEdge{
			{FromID: "chapter:01-arch", ToID: "entity:sqlite", RelationType: "mentions", Origin: store.GraphOriginEntityMention, SourceSlug: "01-arch"},
		},
	); err != nil {
		t.Fatalf("ReplaceGraphIndex on upgraded v2 db: %v", err)
	}
	res, err := st.QueryGraph(ctx, store.GraphQueryParams{Query: "FTS5", Depth: 1})
	if err != nil {
		t.Fatalf("QueryGraph on upgraded v2 db: %v", err)
	}
	if len(res.MatchedNodes) != 1 || res.MatchedNodes[0].ID != "entity:sqlite" {
		t.Fatalf("expected alias match entity:sqlite, got %+v", res.MatchedNodes)
	}
	if len(res.Edges) != 1 || res.Edges[0].FromID != "chapter:01-arch" || res.Edges[0].ToID != "entity:sqlite" {
		t.Fatalf("expected inbound edge from chapter:01-arch to entity:sqlite, got %+v", res.Edges)
	}
}

func TestGraphIndexAndRecursiveTraversal(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	defer func() { _ = st.Close() }()

	nodes := []store.GraphNode{
		{ID: "entity:a", NodeKind: store.GraphNodeKindEntity, EntityType: "service", Label: "Service A", Aliases: []string{"Alpha"}},
		{ID: "entity:b", NodeKind: store.GraphNodeKindEntity, EntityType: "service", Label: "Service B"},
		{ID: "entity:c", NodeKind: store.GraphNodeKindEntity, EntityType: "database", Label: "DB C"},
		{ID: "entity:d", NodeKind: store.GraphNodeKindEntity, EntityType: "concept", Label: "Concept D"},
	}
	edges := []store.GraphEdge{
		{FromID: "entity:a", ToID: "entity:b", RelationType: "depends_on", Origin: store.GraphOriginOntology},
		{FromID: "entity:b", ToID: "entity:c", RelationType: "depends_on", Origin: store.GraphOriginOntology},
		{FromID: "entity:c", ToID: "entity:d", RelationType: "implements", Origin: store.GraphOriginOntology},
	}
	if err := st.ReplaceGraphIndex(ctx, nodes, edges); err != nil {
		t.Fatalf("ReplaceGraphIndex: %v", err)
	}

	// Depth 1 outbound from entity:a should reach a and b only
	r1, err := st.QueryGraph(ctx, store.GraphQueryParams{NodeID: "entity:a", Depth: 1, Direction: "outbound"})
	if err != nil {
		t.Fatalf("QueryGraph depth 1: %v", err)
	}
	if len(r1.Nodes) != 2 {
		t.Fatalf("expected 2 nodes at depth 1, got %d (%+v)", len(r1.Nodes), r1.Nodes)
	}

	// Depth 2 outbound from entity:a should reach a, b, c
	r2, err := st.QueryGraph(ctx, store.GraphQueryParams{NodeID: "entity:a", Depth: 2, Direction: "outbound"})
	if err != nil {
		t.Fatalf("QueryGraph depth 2: %v", err)
	}
	if len(r2.Nodes) != 3 {
		t.Fatalf("expected 3 nodes at depth 2, got %d (%+v)", len(r2.Nodes), r2.Nodes)
	}

	// Depth 3 outbound from entity:a should reach all 4 nodes
	r3, err := st.QueryGraph(ctx, store.GraphQueryParams{NodeID: "entity:a", Depth: 3, Direction: "outbound"})
	if err != nil {
		t.Fatalf("QueryGraph depth 3: %v", err)
	}
	if len(r3.Nodes) != 4 {
		t.Fatalf("expected 4 nodes at depth 3, got %d (%+v)", len(r3.Nodes), r3.Nodes)
	}
}

func TestGraphOverviewPrioritizesOntologyEdgesOverMentions(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	defer func() { _ = st.Close() }()

	nodes := []store.GraphNode{
		{ID: "entity:alpha", NodeKind: store.GraphNodeKindEntity, EntityType: "organization", Label: "Alpha"},
		{ID: "entity:beta", NodeKind: store.GraphNodeKindEntity, EntityType: "project", Label: "Beta"},
	}
	edges := []store.GraphEdge{
		{FromID: "entity:alpha", ToID: "entity:beta", RelationType: "owns", Origin: store.GraphOriginOntology},
	}
	// Create many chapter->entity mention edges that alphabetically precede "ontology".
	for i := 0; i < 60; i++ {
		chID := fmt.Sprintf("chapter:%02d-ch", i)
		nodes = append(nodes, store.GraphNode{ID: chID, NodeKind: store.GraphNodeKindChapter, Label: chID})
		edges = append(edges,
			store.GraphEdge{FromID: chID, ToID: "entity:alpha", RelationType: "mentions", Origin: store.GraphOriginEntityMention},
			store.GraphEdge{FromID: chID, ToID: "entity:beta", RelationType: "mentions", Origin: store.GraphOriginEntityMention},
		)
	}
	if err := st.ReplaceGraphIndex(ctx, nodes, edges); err != nil {
		t.Fatalf("ReplaceGraphIndex: %v", err)
	}

	// Even with a tight overview node limit, curated ontology edges must appear first and never be starved by mentions.
	res, err := st.QueryGraph(ctx, store.GraphQueryParams{Limit: 10})
	if err != nil {
		t.Fatalf("QueryGraph overview: %v", err)
	}
	if len(res.Edges) == 0 || res.Edges[0].Origin != store.GraphOriginOntology || res.Edges[0].RelationType != "owns" {
		t.Fatalf("expected ontology edge first in overview, got %+v", res.Edges)
	}

	// Filtering strictly by origin=ontology must apply in SQL before LIMIT and return the ontology edge.
	ontOnly, err := st.QueryGraph(ctx, store.GraphQueryParams{Origins: []string{store.GraphOriginOntology}, Limit: 10})
	if err != nil {
		t.Fatalf("QueryGraph ontology-only: %v", err)
	}
	if len(ontOnly.Edges) != 1 || ontOnly.Edges[0].Origin != store.GraphOriginOntology {
		t.Fatalf("expected 1 ontology edge when filtered by origin=ontology, got %+v", ontOnly.Edges)
	}
}

func TestQueryGraph_UnfilteredRanksByEdgeDegreeOverAlphabeticalType(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "degree.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Seed 210 isolated early-alphabet entities ("conference" and "decision") that would
	// consume the entire LIMIT 200 budget under alphabetical entity_type ordering.
	nodes := make([]store.GraphNode, 0, 221)
	for i := 0; i < 105; i++ {
		nodes = append(nodes, store.GraphNode{
			ID:         fmt.Sprintf("entity:conf-%03d", i),
			NodeKind:   store.GraphNodeKindEntity,
			EntityType: "conference",
			Label:      fmt.Sprintf("Conference %03d", i),
		})
		nodes = append(nodes, store.GraphNode{
			ID:         fmt.Sprintf("entity:dec-%03d", i),
			NodeKind:   store.GraphNodeKindEntity,
			EntityType: "decision",
			Label:      fmt.Sprintf("Decision %03d", i),
		})
	}

	// Seed late-alphabet core hubs ("organization", "strategy", "person") with edges.
	nodes = append(nodes,
		store.GraphNode{ID: "entity:org-core", NodeKind: store.GraphNodeKindEntity, EntityType: "organization", Label: "Core Org"},
		store.GraphNode{ID: "entity:strat-alpha", NodeKind: store.GraphNodeKindEntity, EntityType: "strategy", Label: "Alpha Strategy"},
		store.GraphNode{ID: "entity:strat-beta", NodeKind: store.GraphNodeKindEntity, EntityType: "strategy", Label: "Beta Strategy"},
		store.GraphNode{ID: "entity:strat-gamma", NodeKind: store.GraphNodeKindEntity, EntityType: "strategy", Label: "Gamma Strategy"},
		store.GraphNode{ID: "entity:person-link", NodeKind: store.GraphNodeKindEntity, EntityType: "person", Label: "Linked Person"},
		store.GraphNode{ID: "entity:person-peer", NodeKind: store.GraphNodeKindEntity, EntityType: "person", Label: "Peer Person"},
	)

	edges := []store.GraphEdge{
		// Core Org has ontology degree 3; each strategy has ontology degree 1.
		{FromID: "entity:org-core", ToID: "entity:strat-alpha", RelationType: "runs", Origin: store.GraphOriginOntology},
		{FromID: "entity:org-core", ToID: "entity:strat-beta", RelationType: "runs", Origin: store.GraphOriginOntology},
		{FromID: "entity:org-core", ToID: "entity:strat-gamma", RelationType: "runs", Origin: store.GraphOriginOntology},
		// Linked Person has explicit_link degree 2 (0 ontology degree).
		{FromID: "entity:person-link", ToID: "entity:person-peer", RelationType: "references", Origin: store.GraphOriginExplicitLink},
		{FromID: "entity:person-peer", ToID: "entity:person-link", RelationType: "references", Origin: store.GraphOriginExplicitLink},
	}
	if err := st.ReplaceGraphIndex(ctx, nodes, edges); err != nil {
		t.Fatalf("ReplaceGraphIndex: %v", err)
	}

	res, err := st.QueryGraph(ctx, store.GraphQueryParams{Limit: 200})
	if err != nil {
		t.Fatalf("QueryGraph unfiltered: %v", err)
	}
	if len(res.Nodes) != 200 {
		t.Fatalf("expected 200 nodes, got %d", len(res.Nodes))
	}
	if res.TotalNodes != len(nodes) || !res.Truncated {
		t.Fatalf("expected TotalNodes=%d Truncated=true, got TotalNodes=%d Truncated=%v", len(nodes), res.TotalNodes, res.Truncated)
	}
	if res.Nodes[0].ID != "entity:org-core" {
		t.Fatalf("expected highest ontology-degree hub entity:org-core first, got %s", res.Nodes[0].ID)
	}
	returned := make(map[string]bool, len(res.Nodes))
	for _, n := range res.Nodes {
		returned[n.ID] = true
	}
	for _, want := range []string{"entity:org-core", "entity:strat-alpha", "entity:strat-beta", "entity:strat-gamma", "entity:person-link", "entity:person-peer"} {
		if !returned[want] {
			t.Fatalf("expected connected late-alphabet hub %s in top-200 snapshot", want)
		}
	}
	if len(res.Edges) != len(edges) {
		t.Fatalf("expected all %d incident edges between returned hubs, got %d", len(edges), len(res.Edges))
	}

	// Origin-filtered query must rank by degree within the active origin filter.
	linkOnly, err := st.QueryGraph(ctx, store.GraphQueryParams{
		Origins: []string{store.GraphOriginExplicitLink},
		Limit:   200,
	})
	if err != nil {
		t.Fatalf("QueryGraph explicit_link origin: %v", err)
	}
	if len(linkOnly.Nodes) == 0 || (linkOnly.Nodes[0].ID != "entity:person-link" && linkOnly.Nodes[0].ID != "entity:person-peer") {
		t.Fatalf("expected explicit_link-connected person node ranked first, got %+v", linkOnly.Nodes)
	}
	if len(linkOnly.Edges) != 2 {
		t.Fatalf("expected 2 explicit_link edges, got %d", len(linkOnly.Edges))
	}

	// Combined EntityTypes + RelationTypes + Origins filter with Limit >= TotalNodes
	// verifies edgeArgs/nodeArgs placeholder binding, filtered TotalNodes, and Truncated=false.
	combined, err := st.QueryGraph(ctx, store.GraphQueryParams{
		EntityTypes:   []string{"person"},
		RelationTypes: []string{"references"},
		Origins:       []string{store.GraphOriginExplicitLink},
		Limit:         10,
	})
	if err != nil {
		t.Fatalf("QueryGraph combined filters: %v", err)
	}
	if combined.TotalNodes != 2 {
		t.Fatalf("expected filtered TotalNodes=2 (2 person entities), got %d", combined.TotalNodes)
	}
	if combined.Truncated {
		t.Fatalf("expected Truncated=false when Limit=10 >= TotalNodes=2")
	}
	if len(combined.Nodes) != 2 {
		t.Fatalf("expected 2 person nodes, got %d", len(combined.Nodes))
	}
	if combined.Nodes[0].ID != "entity:person-link" && combined.Nodes[0].ID != "entity:person-peer" {
		t.Fatalf("expected connected person node ranked first under combined filters, got %+v", combined.Nodes)
	}
	if len(combined.Edges) != 2 {
		t.Fatalf("expected 2 references/explicit_link edges between person nodes, got %d", len(combined.Edges))
	}
}
