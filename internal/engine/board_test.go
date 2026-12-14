package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wjkoh/ghostbook/internal/renderer"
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
	if len(res.Owners) != 2 {
		t.Fatalf("expected resolved item owners to include Bob Rivera and Alice Chen, got %+v", res.Owners)
	}

	mdOut, err := eng.AssembleBoardMarkdown()
	if err != nil {
		t.Fatalf("AssembleBoardMarkdown: %v", err)
	}
	if !strings.Contains(mdOut.Markdown, "## Open Items (2)") || !strings.Contains(mdOut.Markdown, "## Recently Resolved (1)") {
		t.Fatalf("unexpected board markdown:\n%s", mdOut.Markdown)
	}
}

func TestBoardExtraction_EdgeCases_QuestionsFencesCollisionsAndLookback(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	// 1. parseBoardMeta: future date clamps to 0 days, not overdue; overly long owner tokens skipped.
	label, owners, dateISO, ageDays, isOverdue := parseBoardMeta("· Alice & "+strings.Repeat("x", 40)+" · 2099-01-01", now)
	if dateISO != "2099-01-01" || ageDays != 0 || isOverdue {
		t.Fatalf("expected future date clamped to age 0 / not overdue, got date=%q age=%d overdue=%v", dateISO, ageDays, isOverdue)
	}
	if label == "" || len(owners) != 1 || owners[0] != "Alice" {
		t.Fatalf("unexpected owners parsed: label=%q owners=%+v", label, owners)
	}

	// 2. extractAllBoardOpenItems: skips nil chapters, code fences, placeholders, duplicates;
	// handles Question / Open Question; preserves ambiguous first names (Alice Chen vs Alice Kim).
	chapters := []*renderer.ChapterView{
		nil,
		{
			Slug:  "01-edge",
			Title: "Chapter 1: Edge Cases",
			Markdown: strings.Join([]string{
				"# Chapter 1: Edge Cases",
				"",
				"```markdown",
				"> **[TODO · Alice · 2025-01-01]:** Inside code fence must be ignored.",
				"```",
				"",
				"> **[TODO · Co-Author Name · YYYY-MM-DD]:** Template placeholder must be ignored.",
				"",
				"> **[Open Question · Alice Chen · 2026-12-01]:** Should we compress WAL frames?",
				"",
				"> **[Question · Alice Kim · 2026-12-02]:** What is the target recovery RTO?",
				"",
				"> **[TODO · Alice · 2026-12-03]:** Ambiguous first name must stay Alice.",
				"",
				"> **[TODO · Alice · 2026-12-03]:** Ambiguous first name must stay Alice.",
				"",
				"> **[Comment · 2026-12-04]:** Ownerless review note.",
			}, "\n"),
		},
	}

	openItems, _ := extractAllBoardOpenItems(chapters, now)
	if len(openItems) != 4 {
		t.Fatalf("expected 4 deduplicated non-fence open items, got %d: %+v", len(openItems), openItems)
	}
	if openItems[0].Kind != "Question" || openItems[1].Kind != "Question" {
		t.Fatalf("expected Open Question and Question normalized to Question, got %q and %q", openItems[0].Kind, openItems[1].Kind)
	}
	// Ambiguous first name "Alice" must NOT collapse into Alice Chen or Alice Kim.
	if len(openItems[2].Owners) != 1 || openItems[2].Owners[0] != "Alice" {
		t.Fatalf("expected ambiguous owner Alice preserved verbatim, got %+v", openItems[2].Owners)
	}
	if len(openItems[3].Owners) != 0 {
		t.Fatalf("expected ownerless comment to have 0 owners, got %+v", openItems[3].Owners)
	}

	// 3. toFrontPageOpenCallouts caps at maxDisplayedOpenCallouts.
	many := make([]renderer.BoardItemView, maxDisplayedOpenCallouts+5)
	for i := range many {
		many[i] = renderer.BoardItemView{Kind: "TODO", Excerpt: fmt.Sprintf("Item %d", i)}
	}
	if got := toFrontPageOpenCallouts(many); len(got) != maxDisplayedOpenCallouts {
		t.Fatalf("expected front page callouts capped at %d, got %d", maxDisplayedOpenCallouts, len(got))
	}

	// 4. Empty board Markdown and same-commit callout move (not treated as resolved).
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
		BookTitle: "Empty Board Test",
	}, "")
	if err != nil {
		t.Fatalf("init engine: %v", err)
	}
	emptyMD, err := eng.AssembleBoardMarkdown()
	if err != nil {
		t.Fatalf("AssembleBoardMarkdown empty: %v", err)
	}
	if !strings.Contains(emptyMD.Markdown, "No open editorial callouts.") {
		t.Fatalf("expected empty board markdown message, got:\n%s", emptyMD.Markdown)
	}

	// Create chapter, then move the exact callout to another section in the same commit.
	_, err = eng.CreateChapter(ctx, &CreateChapterInput{
		Slug:            "02-move",
		Title:           "Chapter 2: Move Test",
		InitialMarkdown: "# Chapter 2: Move Test\n\n## Section A\n\n> **[TODO · Alice · 2026-12-08]:** Keep this callout alive when moved.\n\n## Section B\n\nBody.\n",
		CommitMessage:   "Add movable callout",
	})
	if err != nil {
		t.Fatalf("CreateChapter: %v", err)
	}
	_, err = eng.PatchChapter(ctx, &PatchChapterInput{
		Slug:          "02-move",
		OldText:       "## Section A\n\n> **[TODO · Alice · 2026-12-08]:** Keep this callout alive when moved.\n\n## Section B\n\nBody.",
		NewText:       "## Section A\n\nBody.\n\n## Section B\n\n> **[TODO · Alice · 2026-12-08]:** Keep this callout alive when moved.",
		CommitMessage: "Move callout from Section A to Section B",
	})
	if err != nil {
		t.Fatalf("PatchChapter move: %v", err)
	}
	snapMoved := eng.CurrentSnapshot()
	if len(snapMoved.BoardOpenItems) != 1 || len(snapMoved.BoardResolvedItems) != 0 {
		t.Fatalf("expected moved callout to remain open (1) and not resolved (0), got open=%d resolved=%d",
			len(snapMoved.BoardOpenItems), len(snapMoved.BoardResolvedItems))
	}

	// 5. Lookback cutoff: commits older than 14 days are skipped by extractRecentlyResolvedBoardItemsLocked.
	_, err = eng.PatchChapter(ctx, &PatchChapterInput{
		Slug:          "02-move",
		OldText:       "> **[TODO · Alice · 2026-12-08]:** Keep this callout alive when moved.",
		NewText:       "Resolved in prose.",
		CommitMessage: "Resolve moved callout",
	})
	if err != nil {
		t.Fatalf("PatchChapter resolve: %v", err)
	}
	eng.mu.RLock()
	histIdx, histErr := eng.buildCommitHistoryIndexLocked(20)
	eng.mu.RUnlock()
	if histErr != nil {
		t.Fatalf("buildCommitHistoryIndexLocked: %v", histErr)
	}
	futureNow := time.Now().UTC().AddDate(0, 0, boardResolvedLookbackDays+5)
	if oldRes := eng.extractRecentlyResolvedBoardItemsLocked(histIdx.chronological, histIdx.revMap, nil, nil, futureNow); len(oldRes) != 0 {
		t.Fatalf("expected 0 resolved items beyond %d-day lookback, got %d", boardResolvedLookbackDays, len(oldRes))
	}
}

func TestBoardExtraction_GoldmarkHeadingAnchorsAndLintDottedPrefix(t *testing.T) {
	md := strings.Join([]string{
		"# Appendix L.1: Prototype UX Benchmark Audit",
		"",
		"````markdown",
		"```",
		"## Fake Heading Inside Nested Fence",
		"```",
		"````",
		"",
		"    ## Fake Indented Code Heading",
		"",
		"> ## Quoted Heading Must Not Desync",
		"",
		"### 7.1 API_V2 / Overview",
		"",
		"> **[TODO · Alice Chen · 2026-12-08]:** Verify deep link anchor for dotted heading.",
		"",
		"## Summary",
		"",
		"### Summary",
		"",
		"> **[Comment · Bob Rivera · 2026-12-08]:** Verify duplicate heading anchor suffix.",
	}, "\n")

	renderedHTML, _, _, _, err := renderer.RenderMarkdownToHTML(md)
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML: %v", err)
	}
	chapters := []*renderer.ChapterView{{
		Slug:         "appendix-l-1",
		Title:        "Appendix L.1: Prototype UX Benchmark Audit",
		Markdown:     md,
		RenderedHTML: renderedHTML,
	}}
	items, _ := extractAllBoardOpenItems(chapters, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
	if len(items) != 2 {
		t.Fatalf("expected 2 board items, got %d", len(items))
	}
	if items[0].ChapterName != "App. L.1 · Prototype UX Benchmark Audit" {
		t.Fatalf("expected dotted appendix chip formatting, got %q", items[0].ChapterName)
	}
	for i, it := range items {
		parts := strings.SplitN(it.ChapterHref, "#", 2)
		if len(parts) != 2 || parts[1] == "" {
			t.Fatalf("item %d missing fragment anchor in ChapterHref: %q", i, it.ChapterHref)
		}
		if !strings.Contains(string(renderedHTML), `id="`+parts[1]+`"`) {
			t.Errorf("item %d ChapterHref anchor #%s does not match rendered HTML:\n%s", i, parts[1], string(renderedHTML))
		}
	}
	if items[0].ChapterHref == items[1].ChapterHref {
		t.Fatalf("expected distinct anchors, got %q", items[0].ChapterHref)
	}
	front := toFrontPageOpenCallouts(items)
	if len(front) != 2 || front[0].ChapterHref != items[0].ChapterHref {
		t.Fatalf("expected OpenCalloutView to preserve anchored ChapterHref, got %+v", front)
	}

	// Heading length linter strips dotted numeric prefixes without trailing dot ("7.1 ") and en dashes ("–")
	// while preserving standalone years ("2026 Market Outlook").
	dottedOK := "# Appendix L.1 – Prototype UX Benchmark\n\n### 7.1 " + strings.Repeat("a", 40) + "\n"
	if w := LintChapterMarkdown("appendix-l-1", dottedOK); len(w) != 0 {
		t.Fatalf("expected zero lint warnings for dotted heading within 42 chars after '7.1 ', got %v", w)
	}
	yearLong := "# Chapter 1: Test\n\n## 2026 " + strings.Repeat("b", 39) + "\n"
	if w := LintChapterMarkdown("01-test", yearLong); len(w) == 0 {
		t.Fatalf("expected standalone year '2026 ' NOT to be stripped by heading prefix lint")
	}
}
