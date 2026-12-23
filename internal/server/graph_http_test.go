package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/wjkoh/ghostbook/internal/engine"
)

func TestGraphEndpointsAndChapterBacklinksFooter(t *testing.T) {
	ctx := context.Background()
	ts, eng, st := setupTestServer(t)

	alice, err := st.ResolveAuthorName(ctx, "alice")
	if err != nil {
		t.Fatalf("resolve alice: %v", err)
	}
	ctx = engine.WithAuthor(ctx, alice)

	if _, err := eng.UpdateOntology(ctx, &engine.UpdateOntologyInput{
		AddEntityTypes:   []string{"technology"},
		AddRelationTypes: []string{"powers"},
		UpsertEntities: []engine.OntologyEntity{
			{
				ID:                 "sqlite",
				Type:               "technology",
				Name:               "SQLite",
				Aliases:            []string{"FTS5"},
				Summary:            "Embedded relational storage.",
				PrimaryChapterSlug: "01-system-architecture",
			},
		},
		CommitMessage: "Add SQLite entity",
	}); err != nil {
		t.Fatalf("UpdateOntology: %v", err)
	}

	// 1. /graph HTML page renders with filter controls and entity
	resp, err := http.Get(ts.URL + "/graph")
	if err != nil {
		t.Fatalf("GET /graph: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for /graph, got %d", resp.StatusCode)
	}
	htmlBody := string(bodyBytes)
	if !strings.Contains(htmlBody, "Knowledge Graph") || !strings.Contains(htmlBody, "entity:sqlite") {
		t.Fatalf("expected /graph HTML to render Knowledge Graph and entity:sqlite")
	}
	if !strings.Contains(htmlBody, `id="graphShowChapters"`) || !strings.Contains(htmlBody, `id="graphInspector"`) {
		t.Fatalf("expected /graph HTML to render Show Chapters toggle and node inspector")
	}
	if !strings.Contains(htmlBody, `id="graphHideOrphans"`) || !strings.Contains(htmlBody, `id="graphLayout"`) || !strings.Contains(htmlBody, `id="graphFocusDepth"`) {
		t.Fatalf("expected /graph HTML to render Hide Orphans, Layout switcher, and Focus depth controls")
	}
	if !strings.Contains(htmlBody, "/static/vendor/cytoscape/cytoscape.min.js") {
		t.Fatalf("expected /graph HTML to load self-hosted cytoscape.min.js")
	}

	// 1b. Self-hosted cytoscape.min.js is served offline
	respCy, err := http.Get(ts.URL + "/static/vendor/cytoscape/cytoscape.min.js")
	if err != nil {
		t.Fatalf("GET cytoscape.min.js: %v", err)
	}
	_ = respCy.Body.Close()
	if respCy.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for cytoscape.min.js, got %d", respCy.StatusCode)
	}

	// 2. /graph.json returns structured graph query output
	respJSON, err := http.Get(ts.URL + "/graph.json?q=FTS5")
	if err != nil {
		t.Fatalf("GET /graph.json: %v", err)
	}
	var graphOut engine.QueryGraphOutput
	if err := json.NewDecoder(respJSON.Body).Decode(&graphOut); err != nil {
		t.Fatalf("decode /graph.json: %v", err)
	}
	_ = respJSON.Body.Close()
	if len(graphOut.MatchedNodes) != 1 || graphOut.MatchedNodes[0].ID != "entity:sqlite" {
		t.Fatalf("expected entity:sqlite match from /graph.json?q=FTS5, got %+v", graphOut.MatchedNodes)
	}

	// 3. /graph.md returns Markdown representation
	respMD, err := http.Get(ts.URL + "/graph.md")
	if err != nil {
		t.Fatalf("GET /graph.md: %v", err)
	}
	mdBytes, _ := io.ReadAll(respMD.Body)
	_ = respMD.Body.Close()
	if respMD.StatusCode != http.StatusOK || !strings.Contains(string(mdBytes), "# ") || !strings.Contains(string(mdBytes), "entity:sqlite") {
		t.Fatalf("unexpected /graph.md response: status=%d body=%s", respMD.StatusCode, string(mdBytes))
	}

	// 4. /llms.txt links to /graph, /graph.json, and /graph.md
	respLLMs, err := http.Get(ts.URL + "/llms.txt")
	if err != nil {
		t.Fatalf("GET /llms.txt: %v", err)
	}
	llmsBytes, _ := io.ReadAll(respLLMs.Body)
	_ = respLLMs.Body.Close()
	if !strings.Contains(string(llmsBytes), "/graph.json") || !strings.Contains(string(llmsBytes), "/graph.md") {
		t.Fatalf("expected /llms.txt to link /graph.json and /graph.md")
	}

	// 5. Chapter page renders Linked Entities & Backlinks footer
	respCh, err := http.Get(ts.URL + "/chapters/01-system-architecture")
	if err != nil {
		t.Fatalf("GET /chapters/01-system-architecture: %v", err)
	}
	chBytes, _ := io.ReadAll(respCh.Body)
	_ = respCh.Body.Close()
	if !strings.Contains(string(chBytes), "chapterGraphFooter") || !strings.Contains(string(chBytes), "SQLite") {
		t.Fatalf("expected chapter page to render Linked Entities & Backlinks footer with SQLite")
	}
	if strings.Contains(string(chBytes), "cytoscape.min.js") {
		t.Fatalf("expected regular chapter page NOT to load cytoscape.min.js")
	}
}

func TestGraphEndpoints_UnfilteredRanksLateAlphabetHubsByDegree(t *testing.T) {
	ctx := context.Background()
	ts, eng, _ := setupTestServer(t)

	entities := make([]engine.OntologyEntity, 0, 210)
	for i := 0; i < 103; i++ {
		entities = append(entities,
			engine.OntologyEntity{
				ID:      fmt.Sprintf("conf-%03d", i),
				Type:    "conference",
				Name:    fmt.Sprintf("Conference %03d", i),
				Summary: "Early-alphabet conference entity.",
			},
			engine.OntologyEntity{
				ID:      fmt.Sprintf("dec-%03d", i),
				Type:    "decision",
				Name:    fmt.Sprintf("Decision %03d", i),
				Summary: "Early-alphabet decision entity.",
			},
		)
	}
	entities = append(entities,
		engine.OntologyEntity{ID: "org-hub", Type: "organization", Name: "Hub Organization", Summary: "Core organization hub."},
		engine.OntologyEntity{ID: "strat-one", Type: "strategy", Name: "Strategy One", Summary: "Core strategy one."},
		engine.OntologyEntity{ID: "strat-two", Type: "strategy", Name: "Strategy Two", Summary: "Core strategy two."},
		engine.OntologyEntity{ID: "strat-three", Type: "strategy", Name: "Strategy Three", Summary: "Core strategy three."},
	)
	relations := []engine.OntologyRelation{
		{From: "org-hub", Type: "operates", To: "strat-one"},
		{From: "org-hub", Type: "operates", To: "strat-two"},
		{From: "org-hub", Type: "operates", To: "strat-three"},
	}

	if _, err := eng.UpdateOntology(ctx, &engine.UpdateOntologyInput{
		AddEntityTypes:   []string{"conference", "decision", "organization", "strategy"},
		AddRelationTypes: []string{"operates"},
		UpsertEntities:   entities,
		UpsertRelations:  relations,
		CommitMessage:    "Seed >200 ontology entities with late-alphabet hubs",
	}); err != nil {
		t.Fatalf("UpdateOntology: %v", err)
	}

	respJSON, err := http.Get(ts.URL + "/graph.json")
	if err != nil {
		t.Fatalf("GET /graph.json: %v", err)
	}
	defer func() { _ = respJSON.Body.Close() }()
	if respJSON.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for /graph.json, got %d", respJSON.StatusCode)
	}
	var payload engine.QueryGraphOutput
	if err := json.NewDecoder(respJSON.Body).Decode(&payload); err != nil {
		t.Fatalf("decode /graph.json: %v", err)
	}
	if len(payload.Nodes) != 200 {
		t.Fatalf("expected 200 nodes in /graph.json, got %d", len(payload.Nodes))
	}
	if !payload.Truncated || payload.TotalNodes < 210 {
		t.Fatalf("expected truncated=true and total_nodes>=210, got truncated=%v total_nodes=%d", payload.Truncated, payload.TotalNodes)
	}
	if payload.Nodes[0].ID != "entity:org-hub" {
		t.Fatalf("expected entity:org-hub first in /graph.json, got %s", payload.Nodes[0].ID)
	}
	if len(payload.Edges) < 3 {
		t.Fatalf("expected >=3 incident hub edges in /graph.json, got %d", len(payload.Edges))
	}

	respHTML, err := http.Get(ts.URL + "/graph")
	if err != nil {
		t.Fatalf("GET /graph: %v", err)
	}
	htmlBytes, _ := io.ReadAll(respHTML.Body)
	_ = respHTML.Body.Close()
	if respHTML.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for /graph, got %d", respHTML.StatusCode)
	}
	if !strings.Contains(string(htmlBytes), "Showing top 200 connected nodes of") {
		t.Fatalf("expected /graph HTML to display truncation notice")
	}
}
