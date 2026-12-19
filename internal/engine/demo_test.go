package engine_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/store"
)

func TestSeedDemoBook_PopulatesRichLineageTimelineAndIdempotency(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "book_studio.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	eng, err := engine.NewBookEngineWithConfig(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090", engine.EngineConfig{})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}

	res, err := engine.SeedDemoBook(ctx, eng)
	if err != nil {
		t.Fatalf("SeedDemoBook: %v", err)
	}
	if !res.Seeded {
		t.Fatalf("expected Seeded=true on fresh engine")
	}
	if len(res.Authors) != 3 {
		t.Fatalf("expected 3 demo authors, got %d", len(res.Authors))
	}
	if res.HeadRevision < 10 {
		t.Fatalf("expected >= 10 demo revisions, got r%d", res.HeadRevision)
	}

	snap := eng.CurrentSnapshot()
	if snap.BookTitle != "Atlas Systems Handbook" {
		t.Fatalf("expected book.json title 'Atlas Systems Handbook', got %q", snap.BookTitle)
	}
	if !snap.BookConfig.FromRepoFile {
		t.Fatalf("expected BookConfig.FromRepoFile=true")
	}
	if len(snap.TimelineEntries) != 4 {
		t.Fatalf("expected 4 demo timeline milestones, got %d", len(snap.TimelineEntries))
	}
	if len(snap.OpenCallouts) < 3 {
		t.Fatalf("expected >= 3 open callouts on demo timeline, got %d", len(snap.OpenCallouts))
	}
	if len(snap.RecentActivity) < 10 {
		t.Fatalf("expected >= 10 seeded audit entries, got %d", len(snap.RecentActivity))
	}
	if _, ok := snap.BySlug["03-lineage-and-audit"]; !ok {
		t.Fatalf("expected renamed chapter 03-lineage-and-audit in snapshot")
	}
	if ch, ok := snap.BySlug["01a-failover-runbook"]; !ok || ch.Depth != 1 {
		t.Fatalf("expected nested chapter 01a-failover-runbook at depth 1, got ok=%v ch=%+v", ok, ch)
	}

	// UT-DEMO-02: Verify Chapter 1 includes multi-line Mermaid subgraph, GitHub [!NOTE] alert, and agent-authored fenced SVG chart
	ch1 := snap.BySlug["01-system-architecture"]
	if ch1 == nil || !strings.Contains(ch1.Markdown, "subgraph Ingress") || !strings.Contains(ch1.Markdown, "> [!NOTE]") || !strings.Contains(ch1.Markdown, "```svg") {
		t.Fatalf("UT-DEMO-02: expected multi-line Mermaid subgraph, [!NOTE] callout, and fenced svg block in Chapter 1")
	}
	if !strings.Contains(string(ch1.RenderedHTML), `class="callout callout-note"`) || !strings.Contains(string(ch1.RenderedHTML), `class="table-outer"`) || !strings.Contains(string(ch1.RenderedHTML), `class="svg-figure" data-svg-index="1"`) || !strings.Contains(string(ch1.RenderedHTML), `alt="Atlas Storage Engine Read Latency Profile"`) {
		t.Fatalf("UT-DEMO-02: expected rendered callout-note, table-outer, and sanitized svg-figure in Chapter 1 HTML")
	}

	// Verify Chapter 4 includes the annotated Single-VM traffic boundary and memory footprint SVG schematic
	ch4 := snap.BySlug["04-deployment-ops"]
	if ch4 == nil || !strings.Contains(string(ch4.RenderedHTML), `class="svg-figure" data-svg-index="1"`) || !strings.Contains(string(ch4.RenderedHTML), `alt="Single-VM Traffic Boundary`) {
		t.Fatalf("UT-DEMO-02b: expected rendered sanitized svg-figure in Chapter 4 HTML")
	}

	// Verify Chapter 5 includes two full-width fenced svg slide executive slides
	ch5 := snap.BySlug["05-executive-slides"]
	if ch5 == nil || !strings.Contains(string(ch5.RenderedHTML), `class="svg-figure svg-figure-slide" data-svg-index="1" data-svg-variant="slide"`) || !strings.Contains(string(ch5.RenderedHTML), `class="svg-figure svg-figure-slide" data-svg-index="2" data-svg-variant="slide"`) {
		t.Fatalf("UT-DEMO-02c: expected two rendered svg-figure-slide blocks in Chapter 5 HTML")
	}

	// Verify SeedDemoBook covers all 5 GitHub alerts and all 6 inline editorial callouts across active chapters
	var allDemoHTML strings.Builder
	for _, ch := range snap.Chapters {
		allDemoHTML.WriteString(string(ch.RenderedHTML))
	}
	combined := allDemoHTML.String()
	for _, wantClass := range []string{
		`class="callout callout-note"`,
		`class="callout callout-tip"`,
		`class="callout callout-important"`,
		`class="callout callout-warning"`,
		`class="callout callout-caution"`,
		`class="editorial-callout editorial-callout-comment"`,
		`class="editorial-callout editorial-callout-todo"`,
		`class="editorial-callout editorial-callout-update"`,
		`class="editorial-callout editorial-callout-decision"`,
		`class="editorial-callout editorial-callout-question"`,
		`class="editorial-callout editorial-callout-archive"`,
		"<blockquote>\n<p>A living book compounds",
	} {
		if !strings.Contains(combined, wantClass) {
			t.Fatalf("UT-DEMO-03: expected SeedDemoBook active chapters to showcase %q", wantClass)
		}
	}

	// Verify lint cleanliness across all active demo chapters
	for _, ch := range snap.Chapters {
		if warns := engine.LintChapterMarkdownWithConfig(ch.Slug, ch.Markdown, eng.LintConfig()); len(warns) > 0 {
			t.Fatalf("demo chapter %s failed style lint: %v", ch.Slug, warns)
		}
	}

	// Verify outdated permalink, renamed redirect, and deleted draft lineage all resolve cleanly
	outdated, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: res.OutdatedChapterSlug, Revision: res.OutdatedRevision})
	if err != nil || outdated.LifecycleStatus != "outdated" {
		t.Fatalf("expected outdated lifecycle for %s@%s, got status=%q err=%v", res.OutdatedChapterSlug, res.OutdatedRevision, outdated.LifecycleStatus, err)
	}
	moved, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: res.RenamedFromSlug})
	if err != nil || moved.LifecycleStatus != "moved" || moved.MovedToSlug != res.RenamedToSlug {
		t.Fatalf("expected moved lifecycle for %s -> %s, got %+v err=%v", res.RenamedFromSlug, res.RenamedToSlug, moved, err)
	}
	deleted, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: res.RetiredDraftSlug})
	if err != nil || deleted.LifecycleStatus != "deleted" || deleted.MovedToSlug != "02-agent-workflow" {
		t.Fatalf("expected deleted lifecycle for %s -> 02-agent-workflow, got %+v err=%v", res.RetiredDraftSlug, deleted, err)
	}

	// Verify multi-author Git blame on Chapter 1
	blame, err := eng.GetChapterBlame(ctx, &engine.GetChapterBlameInput{Slug: "01-system-architecture"})
	if err != nil {
		t.Fatalf("GetChapterBlame: %v", err)
	}
	authorsSeen := map[string]bool{}
	for _, sec := range blame.Sections {
		authorsSeen[sec.LastAuthor] = true
	}
	if !authorsSeen["Alice Chen"] || !authorsSeen["Bob Rivera"] {
		t.Fatalf("expected multi-author blame (Alice Chen & Bob Rivera) on Chapter 1, got %v", authorsSeen)
	}

	// Verify seeded src/ONTOLOGY.json is valid and has zero orphan entities
	ontRaw, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: "ONTOLOGY"})
	if err != nil {
		t.Fatalf("ReadChapter(ONTOLOGY): %v", err)
	}
	ontFile, err := engine.ParseAndValidateOntology([]byte(ontRaw.ContentMarkdown))
	if err != nil {
		t.Fatalf("ParseAndValidateOntology: %v", err)
	}
	if len(ontFile.Entities) == 0 || len(ontFile.Relations) == 0 {
		t.Fatalf("expected non-empty demo ontology entities (%d) and relations (%d)", len(ontFile.Entities), len(ontFile.Relations))
	}
	connected := make(map[string]bool, len(ontFile.Entities))
	for _, rel := range ontFile.Relations {
		connected[rel.From] = true
		connected[rel.To] = true
	}
	for _, ent := range ontFile.Entities {
		if !connected[ent.ID] {
			t.Fatalf("expected zero orphan ontology entities in demo book, found orphan %q", ent.ID)
		}
	}

	// Verify idempotency when calling SeedDemoBook a second time on the same engine
	res2, err := engine.SeedDemoBook(ctx, eng)
	if err != nil {
		t.Fatalf("second SeedDemoBook: %v", err)
	}
	if res2.Seeded {
		t.Fatalf("expected Seeded=false when resuming already-seeded demo repo")
	}
	if res2.HeadRevision != res.HeadRevision || !strings.EqualFold(res2.HeadSHA, res.HeadSHA) {
		t.Fatalf("expected head revision unchanged on re-seed: got r%d (%s), want r%d (%s)", res2.HeadRevision, res2.HeadSHA, res.HeadRevision, res.HeadSHA)
	}
}

func TestComputeChapterBlame_SameSecondSequentialCommits(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "book_studio.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()
	if err := st.SyncConfiguredAuthors(ctx, store.DefaultDemoAuthors); err != nil {
		t.Fatalf("sync authors: %v", err)
	}
	alice, _ := st.ResolveAuthorName(ctx, "alice")
	bob, _ := st.ResolveAuthorName(ctx, "bob")

	eng, err := engine.NewBookEngineWithConfig(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090", engine.EngineConfig{})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}

	// Perform two rapid back-to-back patches in the same wall-clock second by different authors.
	if _, err := eng.PatchChapter(engine.WithAuthor(ctx, alice), &engine.PatchChapterInput{
		Slug:    "01-system-architecture",
		OldText: "GhostBook bundles pure-Go Git storage",
		NewText: "GhostBook bundles embedded pure-Go Git storage",
	}); err != nil {
		t.Fatalf("alice patch: %v", err)
	}
	if _, err := eng.PatchChapter(engine.WithAuthor(ctx, bob), &engine.PatchChapterInput{
		Slug:    "01-system-architecture",
		OldText: "Full-text indexing combines SQLite FTS5 BM25 ranking",
		NewText: "Full-text indexing combines embedded SQLite FTS5 BM25 ranking",
	}); err != nil {
		t.Fatalf("bob patch: %v", err)
	}

	blame, err := eng.GetChapterBlame(ctx, &engine.GetChapterBlameInput{Slug: "01-system-architecture"})
	if err != nil {
		t.Fatalf("GetChapterBlame: %v", err)
	}
	sectionOwner := map[string]string{}
	for _, s := range blame.Sections {
		sectionOwner[s.Heading] = s.LastAuthor
	}
	if sectionOwner["1. Core Components"] != "Alice Chen" {
		t.Fatalf("expected section 1 owned by Alice Chen, got %+v", sectionOwner)
	}
	if sectionOwner["2. Search & Indexing"] != "Bob Rivera" {
		t.Fatalf("expected section 2 owned by Bob Rivera, got %+v", sectionOwner)
	}
}

func TestLintChapterMarkdown_SVGFigures(t *testing.T) {
	cleanMD := "# Architecture\n\n```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 400 120\"><title>Clean Chart</title><rect x=\"0\" y=\"0\" width=\"400\" height=\"120\" fill=\"#ffffff\"/></svg>\n```\n"
	if warns := engine.LintChapterMarkdown("01-arch", cleanMD); len(warns) != 0 {
		t.Fatalf("expected zero warnings on clean SVG figure, got %v", warns)
	}

	noisyMD := "# Architecture\n\n```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\" onload=\"alert(1)\"><script>evil()</script><rect width=\"10\" height=\"10\"/></svg>\n```\n"
	warns := engine.LintChapterMarkdown("01-arch", noisyMD)
	joined := strings.Join(warns, "\n")
	for _, want := range []string{"stripped disallowed constructs", "viewBox", "<title> or aria-label"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected lint warning containing %q, got:\n%s", want, joined)
		}
	}

	brokenMD := "# Architecture\n\n```svg\n<div>not svg</div>\n```\n"
	brokenWarns := engine.LintChapterMarkdown("01-arch", brokenMD)
	if len(brokenWarns) == 0 || !strings.Contains(brokenWarns[0], "invalid SVG") {
		t.Fatalf("expected invalid SVG lint warning, got %v", brokenWarns)
	}
}
