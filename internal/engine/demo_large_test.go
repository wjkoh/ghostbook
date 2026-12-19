package engine

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/wjkoh/ghostbook/internal/store"
)

func TestSeedLargeDemoBook(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "book.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng, err := NewBookEngineWithConfig(filepath.Join(dir, "repo"), st, "http://127.0.0.1:8090", EngineConfig{
		BookTitle:  "Atlas Large Graph Demo",
		BookKicker: "Large Graph QA",
		MCPName:    "ghostbook-large-demo",
	})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}

	res, err := SeedLargeDemoBook(context.Background(), eng)
	if err != nil {
		t.Fatalf("SeedLargeDemoBook: %v", err)
	}
	if !res.Seeded {
		t.Fatalf("expected Seeded=true on fresh repo")
	}

	snap := eng.CurrentSnapshot()
	if snap == nil {
		t.Fatalf("expected non-nil snapshot")
	}
	if len(snap.Chapters) < 50 {
		t.Fatalf("expected >= 50 chapters, got %d", len(snap.Chapters))
	}

	out, err := eng.QueryGraph(context.Background(), &QueryGraphInput{Limit: 200})
	if err != nil {
		t.Fatalf("QueryGraph: %v", err)
	}
	entityCount := 0
	for _, n := range out.Nodes {
		if n.NodeKind == "entity" {
			entityCount++
		}
	}
	if entityCount < 130 {
		t.Fatalf("expected >= 130 entity nodes in graph, got %d", entityCount)
	}
	if len(out.Edges) < 180 {
		t.Fatalf("expected >= 180 edges in graph, got %d", len(out.Edges))
	}

	// Verify idempotency on second call.
	res2, err := SeedLargeDemoBook(context.Background(), eng)
	if err != nil {
		t.Fatalf("second SeedLargeDemoBook: %v", err)
	}
	if res2.Seeded {
		t.Fatalf("expected Seeded=false on already-seeded repo")
	}
}
