package engine_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/store"
)

// TestUpgradeCompatibility_LegacyGitRepoWithoutBookConfigOrStyleGuide verifies that upgrading
// Ghostbook against an existing older Git book repository (containing only src/SUMMARY.md and
// chapters, with no src/book.json or src/STYLE_GUIDE.md) loads cleanly, preserves all historical
// commits without mutating Git, and accepts subsequent agent patches including fenced SVG figures.
func TestUpgradeCompatibility_LegacyGitRepoWithoutBookConfigOrStyleGuide(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	srcDir := filepath.Join(repoDir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}

	repo, err := git.PlainInit(repoDir, false)
	if err != nil {
		t.Fatalf("git init: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "SUMMARY.md"), []byte("# Summary\n\n- [Chapter 1: Legacy Overview](01-overview.md)\n"), 0o644); err != nil {
		t.Fatalf("write SUMMARY.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "01-overview.md"), []byte("# Chapter 1: Legacy Overview\n\nAuthor: Alice Chen\n\n## 1. Existing Knowledge\n\nThis chapter predates book.json and fenced SVG support.\n"), 0o644); err != nil {
		t.Fatalf("write 01-overview.md: %v", err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatalf("worktree: %v", err)
	}
	if _, err := wt.Add("src/SUMMARY.md"); err != nil {
		t.Fatalf("git add summary: %v", err)
	}
	if _, err := wt.Add("src/01-overview.md"); err != nil {
		t.Fatalf("git add chapter: %v", err)
	}
	legacyCommitHash, err := wt.Commit("Initial legacy book commit", &git.CommitOptions{
		Author: &object.Signature{
			Name:  "Alice Chen",
			Email: "alice@example.com",
			When:  time.Date(2026, 9, 15, 10, 0, 0, 0, time.UTC),
		},
	})
	if err != nil {
		t.Fatalf("legacy commit: %v", err)
	}

	st, err := store.Open(filepath.Join(tmp, "book_studio.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()
	if err := st.SyncConfiguredAuthors(ctx, store.DefaultDemoAuthors[:1]); err != nil {
		t.Fatalf("sync authors: %v", err)
	}

	eng, err := engine.NewBookEngineWithConfig(repoDir, st, "http://127.0.0.1:8090", engine.EngineConfig{
		BookTitle: "Legacy Book",
	})
	if err != nil {
		t.Fatalf("NewBookEngineWithConfig on legacy repo: %v", err)
	}

	snap := eng.CurrentSnapshot()
	if snap == nil || snap.HeadRevisionNumber != 1 || !strings.HasPrefix(legacyCommitHash.String(), snap.HeadCommitSHA) {
		t.Fatalf("expected startup not to mutate legacy Git HEAD (got snap=%+v)", snap)
	}
	if snap.BookConfig.FromRepoFile {
		t.Fatalf("expected BookConfig.FromRepoFile=false on legacy repo without book.json")
	}
	if _, ok := snap.BySlug["01-overview"]; !ok {
		t.Fatalf("expected legacy chapter 01-overview in snapshot")
	}

	// Fallback STYLE_GUIDE and BOOK_CONFIG remain readable via MCP ReadChapter
	sg, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: "STYLE_GUIDE"})
	if err != nil || !strings.Contains(sg.ContentMarkdown, "Editorial Style Guide") {
		t.Fatalf("expected fallback STYLE_GUIDE on legacy repo, got %+v err=%v", sg, err)
	}
	bc, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: "BOOK_CONFIG"})
	if err != nil || !strings.Contains(bc.ContentMarkdown, `"Legacy Book"`) {
		t.Fatalf("expected fallback BOOK_CONFIG on legacy repo, got %+v err=%v", bc, err)
	}

	// Patch legacy chapter with a fenced SVG figure and confirm full rendering + preserved r1 history
	alice, _ := st.ResolveAuthorName(ctx, "alice")
	patchOut, err := eng.PatchChapter(engine.WithAuthor(ctx, alice), &engine.PatchChapterInput{
		Slug:                "01-overview",
		ExpectedRevisionSHA: "r1",
		OldText:             "This chapter predates book.json and fenced SVG support.",
		NewText:             "This chapter now includes an agent-authored vector chart.\n\n```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 320 100\"><title>Legacy Upgrade Check</title><rect x=\"0\" y=\"0\" width=\"320\" height=\"100\" fill=\"#ffffff\"/></svg>\n```",
		CommitMessage:       "Add vector chart after Ghostbook upgrade",
	})
	if err != nil {
		t.Fatalf("PatchChapter on upgraded legacy repo: %v", err)
	}
	if len(patchOut.StyleWarnings) != 0 {
		t.Fatalf("expected zero style warnings on clean upgrade patch, got %v", patchOut.StyleWarnings)
	}
	if ch := eng.CurrentSnapshot().BySlug["01-overview"]; ch == nil || !strings.Contains(string(ch.RenderedHTML), `class="svg-figure"`) {
		t.Fatalf("expected rendered svg-figure after patching legacy repo")
	}
	if oldRev, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: "01-overview", Revision: "r1"}); err != nil || !strings.Contains(oldRev.ContentMarkdown, "predates book.json") {
		t.Fatalf("expected original r1 legacy revision to remain intact, got %+v err=%v", oldRev, err)
	}
}
