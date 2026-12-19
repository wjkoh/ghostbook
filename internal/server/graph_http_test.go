package server_test

import (
	"context"
	"encoding/json"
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
