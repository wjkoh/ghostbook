package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

const (
	GraphOriginOntology      = "ontology"
	GraphOriginExplicitLink  = "explicit_link"
	GraphOriginEntityMention = "entity_mention"

	GraphNodeKindChapter = "chapter"
	GraphNodeKindEntity  = "entity"
)

// GraphNode represents a chapter or ontology entity in the derived SQLite graph index.
type GraphNode struct {
	ID                 string   `json:"id"`
	NodeKind           string   `json:"node_kind"` // "chapter" or "entity"
	EntityType         string   `json:"entity_type,omitempty"`
	Label              string   `json:"label"`
	Summary            string   `json:"summary,omitempty"`
	Aliases            []string `json:"aliases,omitempty"`
	PrimaryChapterSlug string   `json:"primary_chapter_slug,omitempty"`
}

// GraphEdge represents a directed relationship between two graph nodes.
type GraphEdge struct {
	FromID       string `json:"from_id"`
	ToID         string `json:"to_id"`
	RelationType string `json:"relation_type"`
	Origin       string `json:"origin"` // "ontology", "explicit_link", "entity_mention"
	SourceSlug   string `json:"source_slug,omitempty"`
	SourceAnchor string `json:"source_anchor,omitempty"`
	Note         string `json:"note,omitempty"`
}

// GraphQueryParams configures bounded graph lookup and traversal.
type GraphQueryParams struct {
	NodeID        string
	Query         string
	Depth         int    // 1..3 (default 1)
	Direction     string // "both" (default), "outbound", "inbound"
	EntityTypes   []string
	RelationTypes []string
	Origins       []string
	Limit         int // max nodes/edges returned (default 50, max 200)
}

// GraphQueryResult holds resolved seed nodes, inbound backlinks, outbound links, and bounded neighborhood.
type GraphQueryResult struct {
	MatchedNodes []GraphNode `json:"matched_nodes"`
	Nodes        []GraphNode `json:"nodes"`
	Edges        []GraphEdge `json:"edges"`
	TotalNodes   int         `json:"total_nodes,omitempty"`
	Truncated    bool        `json:"truncated,omitempty"`
}

// ReplaceGraphIndex atomically replaces all derived graph tables inside a single transaction.
func (s *Store) ReplaceGraphIndex(ctx context.Context, nodes []GraphNode, edges []GraphEdge) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin graph index tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM graph_edges`); err != nil {
		return fmt.Errorf("clear graph_edges: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM graph_nodes`); err != nil {
		return fmt.Errorf("clear graph_nodes: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM graph_nodes_fts`); err != nil {
		return fmt.Errorf("clear graph_nodes_fts: %w", err)
	}

	nodeStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO graph_nodes (id, node_kind, entity_type, label, summary, aliases_json, primary_chapter_slug)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return fmt.Errorf("prepare graph_nodes insert: %w", err)
	}
	defer func() { _ = nodeStmt.Close() }()

	ftsStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO graph_nodes_fts (id, label, aliases, summary)
		VALUES (?, ?, ?, ?)
	`)
	if err != nil {
		return fmt.Errorf("prepare graph_nodes_fts insert: %w", err)
	}
	defer func() { _ = ftsStmt.Close() }()

	for _, n := range nodes {
		aliases := n.Aliases
		if aliases == nil {
			aliases = []string{}
		}
		aliasBytes, err := json.Marshal(aliases)
		if err != nil {
			return fmt.Errorf("marshal aliases for %s: %w", n.ID, err)
		}
		if _, err := nodeStmt.ExecContext(ctx, n.ID, n.NodeKind, n.EntityType, n.Label, n.Summary, string(aliasBytes), n.PrimaryChapterSlug); err != nil {
			return fmt.Errorf("insert graph_node %s: %w", n.ID, err)
		}
		if _, err := ftsStmt.ExecContext(ctx, n.ID, n.Label, strings.Join(aliases, " "), n.Summary); err != nil {
			return fmt.Errorf("insert graph_nodes_fts %s: %w", n.ID, err)
		}
	}

	edgeStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO graph_edges (from_id, to_id, relation_type, origin, source_slug, source_anchor, note)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return fmt.Errorf("prepare graph_edges insert: %w", err)
	}
	defer func() { _ = edgeStmt.Close() }()

	for _, e := range edges {
		if _, err := edgeStmt.ExecContext(ctx, e.FromID, e.ToID, e.RelationType, e.Origin, e.SourceSlug, e.SourceAnchor, e.Note); err != nil {
			return fmt.Errorf("insert graph_edge %s->%s: %w", e.FromID, e.ToID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit graph index tx: %w", err)
	}
	return nil
}

func scanGraphNode(scanner interface{ Scan(dest ...any) error }) (GraphNode, error) {
	var n GraphNode
	var aliasesJSON string
	if err := scanner.Scan(&n.ID, &n.NodeKind, &n.EntityType, &n.Label, &n.Summary, &aliasesJSON, &n.PrimaryChapterSlug); err != nil {
		return GraphNode{}, err
	}
	if aliasesJSON != "" && aliasesJSON != "[]" {
		_ = json.Unmarshal([]byte(aliasesJSON), &n.Aliases)
	}
	return n, nil
}

func normalizeStringFilter(values []string) map[string]bool {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]bool, len(values))
	for _, v := range values {
		if trimmed := strings.ToLower(strings.TrimSpace(v)); trimmed != "" {
			out[trimmed] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func buildInClause(col string, values []string) (string, []any) {
	if len(values) == 0 {
		return "", nil
	}
	placeholders := make([]string, 0, len(values))
	args := make([]any, 0, len(values))
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			placeholders = append(placeholders, "?")
			args = append(args, trimmed)
		}
	}
	if len(placeholders) == 0 {
		return "", nil
	}
	return fmt.Sprintf("LOWER(%s) IN (%s)", col, strings.Join(placeholders, ",")), args
}

// QueryGraph resolves seed nodes by exact ID/slug or fuzzy FTS5 alias search and traverses
// a bounded 1..3-hop neighborhood using SQLite WITH RECURSIVE CTEs.
func (s *Store) QueryGraph(ctx context.Context, p GraphQueryParams) (*GraphQueryResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	depth := p.Depth
	if depth < 1 {
		depth = 1
	}
	if depth > 3 {
		depth = 3
	}
	limit := p.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	dir := strings.ToLower(strings.TrimSpace(p.Direction))
	if dir != "outbound" && dir != "inbound" {
		dir = "both"
	}

	entityTypeSet := normalizeStringFilter(p.EntityTypes)
	relTypeSet := normalizeStringFilter(p.RelationTypes)
	originSet := normalizeStringFilter(p.Origins)

	res := &GraphQueryResult{
		MatchedNodes: []GraphNode{},
		Nodes:        []GraphNode{},
		Edges:        []GraphEdge{},
	}

	seedIDs, err := s.resolveGraphSeedIDsLocked(ctx, strings.TrimSpace(p.NodeID), strings.TrimSpace(p.Query), limit)
	if err != nil {
		return nil, err
	}

	// If neither node_id nor query was provided, return filtered snapshot of nodes and edges.
	if strings.TrimSpace(p.NodeID) == "" && strings.TrimSpace(p.Query) == "" {
		nodes, edges, totalNodes, err := s.listGraphFilteredLocked(ctx, entityTypeSet, relTypeSet, originSet, limit)
		if err != nil {
			return nil, err
		}
		res.Nodes = nodes
		res.Edges = edges
		res.TotalNodes = totalNodes
		res.Truncated = totalNodes > len(nodes)
		return res, nil
	}

	if len(seedIDs) == 0 {
		return res, nil
	}

	// Load matched seed nodes
	seedNodes, err := s.fetchGraphNodesByIDsLocked(ctx, seedIDs)
	if err != nil {
		return nil, err
	}
	res.MatchedNodes = seedNodes

	// Run bounded WITH RECURSIVE traversal from seedIDs
	reachableIDs, err := s.traverseGraphRecursiveLocked(ctx, seedIDs, depth, dir, p.Origins, p.RelationTypes, limit)
	if err != nil {
		return nil, err
	}

	allNodeIDs := make([]string, 0, len(reachableIDs))
	nodeIDSet := make(map[string]bool, len(reachableIDs))
	for _, id := range reachableIDs {
		if !nodeIDSet[id] {
			nodeIDSet[id] = true
			allNodeIDs = append(allNodeIDs, id)
		}
	}

	nodes, err := s.fetchGraphNodesByIDsLocked(ctx, allNodeIDs)
	if err != nil {
		return nil, err
	}
	// Apply entity_types filter to non-seed nodes if specified
	seedSet := make(map[string]bool, len(seedIDs))
	for _, id := range seedIDs {
		seedSet[id] = true
	}
	filteredNodeIDs := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if entityTypeSet != nil && !seedSet[n.ID] {
			if !entityTypeSet[strings.ToLower(n.EntityType)] && !entityTypeSet[strings.ToLower(n.NodeKind)] {
				continue
			}
		}
		filteredNodeIDs[n.ID] = true
		res.Nodes = append(res.Nodes, n)
	}

	// Fetch edges within the filtered neighborhood
	edges, err := s.fetchEdgesForNodeSetLocked(ctx, filteredNodeIDs, relTypeSet, originSet, limit*4)
	if err != nil {
		return nil, err
	}
	res.Edges = edges

	return res, nil
}

func (s *Store) resolveGraphSeedIDsLocked(ctx context.Context, nodeID, query string, limit int) ([]string, error) {
	if nodeID != "" {
		candidates := []string{nodeID}
		if !strings.Contains(nodeID, ":") {
			candidates = append(candidates, "entity:"+nodeID, "chapter:"+nodeID)
		}
		for _, cand := range candidates {
			var found string
			err := s.db.QueryRowContext(ctx, `SELECT id FROM graph_nodes WHERE id = ?`, cand).Scan(&found)
			if err == nil {
				return []string{found}, nil
			}
			if err != sql.ErrNoRows {
				return nil, fmt.Errorf("lookup graph node %s: %w", cand, err)
			}
		}
		return nil, nil
	}

	if query == "" {
		return nil, nil
	}

	// Exact ID or case-insensitive label match first
	var exactIDs []string
	rows, err := s.db.QueryContext(ctx, `
		SELECT id FROM graph_nodes
		WHERE LOWER(id) = LOWER(?) OR LOWER(label) = LOWER(?) OR LOWER(id) = LOWER(?) OR LOWER(id) = LOWER(?)
		ORDER BY id ASC LIMIT ?
	`, query, query, "entity:"+query, "chapter:"+query, limit)
	if err != nil {
		return nil, fmt.Errorf("exact graph node lookup: %w", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			exactIDs = append(exactIDs, id)
		}
	}
	_ = rows.Close()
	if len(exactIDs) > 0 {
		return exactIDs, nil
	}

	// Fuzzy FTS5 match on label, aliases, summary
	ftsQuery := sanitizeFTSQuery(query)
	if ftsQuery != "" {
		ftsRows, err := s.db.QueryContext(ctx, `
			SELECT id FROM graph_nodes_fts
			WHERE graph_nodes_fts MATCH ?
			ORDER BY bm25(graph_nodes_fts) ASC
			LIMIT ?
		`, ftsQuery, limit)
		if err == nil {
			var ftsIDs []string
			for ftsRows.Next() {
				var id string
				if err := ftsRows.Scan(&id); err == nil {
					ftsIDs = append(ftsIDs, id)
				}
			}
			_ = ftsRows.Close()
			if len(ftsIDs) > 0 {
				return ftsIDs, nil
			}
		}
	}

	// Substring fallback on label and aliases_json
	likePat := "%" + strings.ToLower(query) + "%"
	subRows, err := s.db.QueryContext(ctx, `
		SELECT id FROM graph_nodes
		WHERE LOWER(label) LIKE ? OR LOWER(aliases_json) LIKE ? OR LOWER(id) LIKE ?
		ORDER BY id ASC LIMIT ?
	`, likePat, likePat, likePat, limit)
	if err != nil {
		return nil, fmt.Errorf("substring graph node lookup: %w", err)
	}
	defer func() { _ = subRows.Close() }()
	var subIDs []string
	for subRows.Next() {
		var id string
		if err := subRows.Scan(&id); err == nil {
			subIDs = append(subIDs, id)
		}
	}
	return subIDs, nil
}

func (s *Store) traverseGraphRecursiveLocked(ctx context.Context, seedIDs []string, depth int, dir string, origins, relTypes []string, limit int) ([]string, error) {
	placeholders := make([]string, len(seedIDs))
	args := make([]any, 0, len(seedIDs)+len(origins)+len(relTypes)+2)
	for i, id := range seedIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}

	var edgeConds []string
	if clause, cArgs := buildInClause("e.origin", origins); clause != "" {
		edgeConds = append(edgeConds, clause)
		args = append(args, cArgs...)
	}
	if clause, cArgs := buildInClause("e.relation_type", relTypes); clause != "" {
		edgeConds = append(edgeConds, clause)
		args = append(args, cArgs...)
	}
	extraFilter := ""
	if len(edgeConds) > 0 {
		extraFilter = " AND " + strings.Join(edgeConds, " AND ")
	}

	var stepSQL string
	switch dir {
	case "outbound":
		stepSQL = fmt.Sprintf(`
			SELECT e.to_id, t.depth + 1
			FROM traverse t
			JOIN graph_edges e ON e.from_id = t.node_id
			WHERE t.depth < ?%s
		`, extraFilter)
		args = append(args, depth)
	case "inbound":
		stepSQL = fmt.Sprintf(`
			SELECT e.from_id, t.depth + 1
			FROM traverse t
			JOIN graph_edges e ON e.to_id = t.node_id
			WHERE t.depth < ?%s
		`, extraFilter)
		args = append(args, depth)
	default:
		// Both directions
		stepSQL = fmt.Sprintf(`
			SELECT CASE WHEN e.from_id = t.node_id THEN e.to_id ELSE e.from_id END, t.depth + 1
			FROM traverse t
			JOIN graph_edges e ON (e.from_id = t.node_id OR e.to_id = t.node_id)
			WHERE t.depth < ?%s
		`, extraFilter)
		args = append(args, depth)
	}

	query := fmt.Sprintf(`
		WITH RECURSIVE traverse(node_id, depth) AS (
			SELECT id, 0 FROM graph_nodes WHERE id IN (%s)
			UNION
			%s
		)
		SELECT node_id FROM traverse
		GROUP BY node_id
		ORDER BY MIN(depth) ASC, node_id ASC
		LIMIT ?
	`, strings.Join(placeholders, ","), stepSQL)
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("recursive graph traversal: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

func (s *Store) fetchGraphNodesByIDsLocked(ctx context.Context, ids []string) ([]GraphNode, error) {
	if len(ids) == 0 {
		return []GraphNode{}, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`
		SELECT id, node_kind, entity_type, label, summary, aliases_json, primary_chapter_slug
		FROM graph_nodes
		WHERE id IN (%s)
		ORDER BY node_kind ASC, id ASC
	`, strings.Join(placeholders, ",")), args...)
	if err != nil {
		return nil, fmt.Errorf("fetch graph nodes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]GraphNode, 0, len(ids))
	for rows.Next() {
		n, err := scanGraphNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func (s *Store) fetchEdgesForNodeSetLocked(ctx context.Context, nodeSet map[string]bool, relTypeSet, originSet map[string]bool, limit int) ([]GraphEdge, error) {
	if len(nodeSet) == 0 {
		return []GraphEdge{}, nil
	}
	ids := make([]string, 0, len(nodeSet))
	for id := range nodeSet {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	placeholders := make([]string, len(ids))
	args := make([]any, 0, len(ids)*2+len(relTypeSet)+len(originSet)+1)
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}
	for _, id := range ids {
		args = append(args, id)
	}
	inList := strings.Join(placeholders, ",")

	var whereExtra strings.Builder
	if len(relTypeSet) > 0 {
		relVals := make([]string, 0, len(relTypeSet))
		for k := range relTypeSet {
			relVals = append(relVals, k)
		}
		sort.Strings(relVals)
		ph := make([]string, len(relVals))
		for i, v := range relVals {
			ph[i] = "?"
			args = append(args, v)
		}
		fmt.Fprintf(&whereExtra, " AND LOWER(relation_type) IN (%s)", strings.Join(ph, ","))
	}
	if len(originSet) > 0 {
		origVals := make([]string, 0, len(originSet))
		for k := range originSet {
			origVals = append(origVals, k)
		}
		sort.Strings(origVals)
		ph := make([]string, len(origVals))
		for i, v := range origVals {
			ph[i] = "?"
			args = append(args, v)
		}
		fmt.Fprintf(&whereExtra, " AND LOWER(origin) IN (%s)", strings.Join(ph, ","))
	}
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`
		SELECT from_id, to_id, relation_type, origin, source_slug, source_anchor, note
		FROM graph_edges
		WHERE from_id IN (%s) AND to_id IN (%s)%s
		ORDER BY CASE origin
			WHEN 'ontology' THEN 0
			WHEN 'explicit_link' THEN 1
			ELSE 2
		END ASC, from_id ASC, relation_type ASC, to_id ASC
		LIMIT ?
	`, inList, inList, whereExtra.String()), args...)
	if err != nil {
		return nil, fmt.Errorf("fetch graph edges: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []GraphEdge
	for rows.Next() {
		var e GraphEdge
		if err := rows.Scan(&e.FromID, &e.ToID, &e.RelationType, &e.Origin, &e.SourceSlug, &e.SourceAnchor, &e.Note); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func (s *Store) listGraphFilteredLocked(ctx context.Context, entityTypeSet, relTypeSet, originSet map[string]bool, limit int) ([]GraphNode, []GraphEdge, int, error) {
	var edgeConds []string
	edgeArgs := make([]any, 0, len(relTypeSet)+len(originSet))
	if len(relTypeSet) > 0 {
		vals := make([]string, 0, len(relTypeSet))
		for k := range relTypeSet {
			vals = append(vals, k)
		}
		sort.Strings(vals)
		ph := make([]string, len(vals))
		for i, v := range vals {
			ph[i] = "?"
			edgeArgs = append(edgeArgs, v)
		}
		edgeConds = append(edgeConds, fmt.Sprintf("LOWER(relation_type) IN (%s)", strings.Join(ph, ",")))
	}
	if len(originSet) > 0 {
		vals := make([]string, 0, len(originSet))
		for k := range originSet {
			vals = append(vals, k)
		}
		sort.Strings(vals)
		ph := make([]string, len(vals))
		for i, v := range vals {
			ph[i] = "?"
			edgeArgs = append(edgeArgs, v)
		}
		edgeConds = append(edgeConds, fmt.Sprintf("LOWER(origin) IN (%s)", strings.Join(ph, ",")))
	}
	var edgeWhere string
	if len(edgeConds) > 0 {
		edgeWhere = "WHERE " + strings.Join(edgeConds, " AND ")
	}

	var nodeWhere string
	nodeArgs := make([]any, 0, len(entityTypeSet)*2)
	if len(entityTypeSet) > 0 {
		vals := make([]string, 0, len(entityTypeSet))
		for k := range entityTypeSet {
			vals = append(vals, k)
		}
		sort.Strings(vals)
		ph := make([]string, len(vals))
		for i, v := range vals {
			ph[i] = "?"
			nodeArgs = append(nodeArgs, v)
		}
		for _, v := range vals {
			nodeArgs = append(nodeArgs, v)
		}
		in := strings.Join(ph, ",")
		nodeWhere = fmt.Sprintf("WHERE LOWER(n.entity_type) IN (%s) OR LOWER(n.node_kind) IN (%s)", in, in)
	}

	var totalNodes int
	if err := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM graph_nodes n %s`, nodeWhere), nodeArgs...).Scan(&totalNodes); err != nil {
		return nil, nil, 0, fmt.Errorf("count graph nodes: %w", err)
	}

	queryArgs := make([]any, 0, len(edgeArgs)+len(nodeArgs)+1)
	queryArgs = append(queryArgs, edgeArgs...)
	queryArgs = append(queryArgs, nodeArgs...)
	queryArgs = append(queryArgs, limit)

	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`
		WITH filtered_edges AS (
			SELECT from_id, to_id, origin
			FROM graph_edges
			%s
		),
		edge_endpoints AS (
			SELECT from_id AS node_id, origin FROM filtered_edges
			UNION ALL
			SELECT to_id AS node_id, origin FROM filtered_edges
		),
		node_degrees AS (
			SELECT
				node_id,
				SUM(CASE WHEN LOWER(origin) = 'ontology' THEN 1 ELSE 0 END) AS ontology_degree,
				COUNT(*) AS total_degree
			FROM edge_endpoints
			GROUP BY node_id
		)
		SELECT n.id, n.node_kind, n.entity_type, n.label, n.summary, n.aliases_json, n.primary_chapter_slug
		FROM graph_nodes n
		LEFT JOIN node_degrees d ON d.node_id = n.id
		%s
		ORDER BY
			COALESCE(d.ontology_degree, 0) DESC,
			COALESCE(d.total_degree, 0) DESC,
			CASE n.node_kind WHEN 'entity' THEN 0 ELSE 1 END ASC,
			n.entity_type ASC,
			n.label ASC,
			n.id ASC
		LIMIT ?
	`, edgeWhere, nodeWhere), queryArgs...)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("list graph nodes: %w", err)
	}
	var nodes []GraphNode
	nodeSet := make(map[string]bool)
	for rows.Next() {
		n, err := scanGraphNode(rows)
		if err != nil {
			_ = rows.Close()
			return nil, nil, 0, err
		}
		nodes = append(nodes, n)
		nodeSet[n.ID] = true
	}
	_ = rows.Close()

	edgeLimit := limit * 8
	if edgeLimit < 2000 {
		edgeLimit = 2000
	}
	edges, err := s.fetchEdgesForNodeSetLocked(ctx, nodeSet, relTypeSet, originSet, edgeLimit)
	if err != nil {
		return nil, nil, 0, err
	}
	return nodes, edges, totalNodes, nil
}
