package engine

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wjkoh/ghostbook/internal/store"
)

func TestBoardExtraction_OwnerCanonicalization_AndGitResolved(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "studio.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	ctx := context.Background()
	if err := st.SyncConfiguredAuthors(ctx, store.DefaultDemoAuthors[:1]); err != nil {
		t.Fatalf("sync authors: %v", err)
	}
	alice, err := st.ResolveAuthorName(ctx, "alice")
	if err != nil {
		t.Fatalf("resolve author: %v", err)
	}
	ctx = WithAuthor(ctx, alice)

	eng, err := NewBookEngineWithConfig(filepath.Join(dir, "repo"), st, "http://127.0.0.1:8090", EngineConfig{
		BookTitle: "Test Handbook",
	}, "")
	if err != nil {
		t.Fatalf("init engine: %v", err)
	}

	_, err = eng.CreateChapter(ctx, &CreateChapterInput{
		Slug:  "01-storage",
		Title: "Chapter 1: Storage Engine",
		InitialMarkdown: strings.Join([]string{
			"# Chapter 1: Storage Engine",
			"",
			"## Write Path",
			"",
			"> **[TODO · Alice & Bob · 2025-01-10]:** Benchmark [Appendix A](/chapters/appendix-a) compaction `p99` latency.",
			"",
			"> **[Comment · Alice Chen · 2026-12-08]:** Confirm WAL fsync group commit size.",
			"",
			"> **[TODO · Bob Rivera · 2026-12-08]:** Remove temporary debug log before release.",
		}, "\n"),
		CommitMessage: "Add storage chapter with open callouts",
	})
	if err != nil {
		t.Fatalf("CreateChapter: %v", err)
	}

	snap := eng.CurrentSnapshot()
	if len(snap.BoardOpenItems) != 3 {
		t.Fatalf("expected 3 open board items, got %d", len(snap.BoardOpenItems))
	}
	// Verify Markdown link stripping and owner canonicalization (Alice -> Alice Chen, Bob -> Bob Rivera).
	first := snap.BoardOpenItems[0]
	if strings.Contains(first.Excerpt, "](/chapters/") || strings.Contains(first.Excerpt, "`") {
		t.Fatalf("expected stripped Markdown links/backticks in excerpt, got %q", first.Excerpt)
	}
	if !first.IsOverdue {
		t.Fatalf("expected 2025-01-10 TODO to be marked overdue")
	}
	ownerNames := make(map[string]int)
	for _, o := range snap.BoardOwners {
		ownerNames[o.Name] = o.Count
	}
	if ownerNames["Alice Chen"] != 2 || ownerNames["Bob Rivera"] != 2 {
		t.Fatalf("expected canonicalized owner counts Alice Chen=2, Bob Rivera=2, got %+v", ownerNames)
	}

	// Resolve one TODO via PatchChapter and verify Git-derived Recently Resolved captures it.
	_, err = eng.PatchChapter(ctx, &PatchChapterInput{
		Slug:          "01-storage",
		OldText:       "> **[TODO · Bob Rivera · 2026-12-08]:** Remove temporary debug log before release.",
		NewText:       "Debug logging has been removed prior to release.",
		CommitMessage: "Resolve debug log TODO",
	})
	if err != nil {
		t.Fatalf("PatchChapter: %v", err)
	}

	snap2 := eng.CurrentSnapshot()
	if len(snap2.BoardOpenItems) != 2 {
		t.Fatalf("expected 2 open board items after resolution, got %d", len(snap2.BoardOpenItems))
	}
	if len(snap2.BoardResolvedItems) != 1 {
		t.Fatalf("expected 1 Git-derived resolved board item, got %d", len(snap2.BoardResolvedItems))
	}
	res := snap2.BoardResolvedItems[0]
	if res.Kind != "TODO" || res.ResolvedBy != "Alice Chen" || !strings.Contains(res.Excerpt, "Remove temporary debug log") {
		t.Fatalf("unexpected resolved board item: %+v", res)
	}

	mdOut, err := eng.AssembleBoardMarkdown()
	if err != nil {
		t.Fatalf("AssembleBoardMarkdown: %v", err)
	}
	if !strings.Contains(mdOut.Markdown, "## Open Items (2)") || !strings.Contains(mdOut.Markdown, "## Recently Resolved (1)") {
		t.Fatalf("unexpected board markdown:\n%s", mdOut.Markdown)
	}
}
