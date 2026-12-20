package engine

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/wjkoh/ghostbook/internal/store"
)

func newHealthAuditTestEngine(t *testing.T) *BookEngine {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "book_studio.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng, err := NewBookEngineWithConfig(filepath.Join(dir, "repo"), st, "http://127.0.0.1:8090", EngineConfig{})
	if err != nil {
		t.Fatalf("NewBookEngineWithConfig: %v", err)
	}
	return eng
}

func TestAuditBookHealth_CleanBook(t *testing.T) {
	ctx := context.Background()
	eng := newHealthAuditTestEngine(t)

	out, err := eng.auditBookHealthAt(ctx, &AuditBookHealthInput{}, time.Date(2026, 4, 15, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("AuditBookHealth: %v", err)
	}
	if out.ChaptersScanned == 0 {
		t.Fatalf("expected chapters_scanned > 0")
	}
	if out.Counts.TotalFindings != 0 || len(out.Findings) != 0 || out.Truncated {
		t.Fatalf("expected clean book with 0 findings, got counts=%+v findings=%+v", out.Counts, out.Findings)
	}
}

func TestAuditBookHealth_AllCategoriesAndDeterministicCap(t *testing.T) {
	ctx := context.Background()
	eng := newHealthAuditTestEngine(t)

	// Create 1 chapter with broken link, code-fenced link, and overdue/recent callouts,
	// and ensure ubiquity_token appears in every active chapter (>80% of >=5 chapters).
	if _, err := eng.CreateChapter(ctx, &CreateChapterInput{
		Slug:  "ch-alpha",
		Title: "Chapter ch-alpha",
		InitialMarkdown: "# Chapter ch-alpha\n\nThis chapter discusses ubiquity_token in detail.\n" +
			"\nSee [missing](/chapters/nonexistent-target) and repeat [missing2](/chapters/nonexistent-target).\n" +
			"```markdown\n[ignored](/chapters/inside-code-fence)\n```\n" +
			"\n> [TODO · Alice · 2026-03-01] Refresh architecture diagram.\n" +
			"> [Question · Bob · 2026-04-10] Recent question within 14 days.\n",
		CommitMessage: "Add ch-alpha",
	}); err != nil {
		t.Fatalf("CreateChapter ch-alpha: %v", err)
	}
	toc, err := eng.GetTableOfContents(ctx, &GetTableOfContentsInput{})
	if err != nil {
		t.Fatalf("GetTableOfContents: %v", err)
	}
	for _, chSummary := range toc.Chapters {
		if chSummary.Slug == "ch-alpha" {
			continue
		}
		ch, err := eng.ReadChapter(ctx, &ReadChapterInput{Slug: chSummary.Slug})
		if err != nil {
			t.Fatalf("ReadChapter %s: %v", chSummary.Slug, err)
		}
		if _, err := eng.PatchChapter(ctx, &PatchChapterInput{
			Slug:                chSummary.Slug,
			ExpectedRevisionSHA: ch.RevisionSHA,
			OldText:             ch.ContentMarkdown,
			NewText:             ch.ContentMarkdown + "\nMentions ubiquity_token.\n",
			CommitMessage:       "Add ubiquity_token to " + chSummary.Slug,
		}); err != nil {
			t.Fatalf("PatchChapter %s: %v", chSummary.Slug, err)
		}
	}

	// Add ontology entities covering:
	// - stale primary_chapter_slug ("ghost-entity")
	// - orphan entity ("orphan-entity": no relations, no mentions)
	// - noisy short alias ("short-alias-entity": alias "db" with case_sensitive=false)
	// - non-noisy short alias ("cs-alias-entity": alias "AI" with case_sensitive=true, mentioned via relation)
	// - noisy high-frequency alias ("ubiquitous-entity": alias "ubiquity_token" matching >80% of chapters)
	if _, err := eng.UpdateOntology(ctx, &UpdateOntologyInput{
		AddEntityTypes:   []string{"concept"},
		AddRelationTypes: []string{"relates_to"},
		UpsertEntities: []OntologyEntity{
			{
				ID:                 "ghost-entity",
				Type:               "concept",
				Name:               "Ghost Entity",
				PrimaryChapterSlug: "deleted-chapter-slug",
			},
			{
				ID:   "orphan-entity",
				Type: "concept",
				Name: "Completely Unmentioned Concept",
			},
			{
				ID:            "short-alias-entity",
				Type:          "concept",
				Name:          "Database Engine",
				Aliases:       []string{"db"},
				CaseSensitive: false,
			},
			{
				ID:            "cs-alias-entity",
				Type:          "concept",
				Name:          "Artificial Intelligence",
				Aliases:       []string{"AI"},
				CaseSensitive: true,
			},
			{
				ID:      "ubiquitous-entity",
				Type:    "concept",
				Name:    "Ubiquitous Concept",
				Aliases: []string{"ubiquity_token"},
			},
		},
		UpsertRelations: []OntologyRelation{
			{From: "ghost-entity", Type: "relates_to", To: "cs-alias-entity"},
			{From: "short-alias-entity", Type: "relates_to", To: "ubiquitous-entity"},
		},
		CommitMessage: "Seed ontology for health audit test",
	}); err != nil {
		t.Fatalf("UpdateOntology: %v", err)
	}

	now := time.Date(2026, 4, 15, 0, 0, 0, 0, time.UTC)
	out, err := eng.auditBookHealthAt(ctx, &AuditBookHealthInput{}, now)
	if err != nil {
		t.Fatalf("auditBookHealthAt: %v", err)
	}

	if out.Counts.BrokenChapterLinks != 1 {
		t.Errorf("expected 1 broken_chapter_link, got %d (findings=%+v)", out.Counts.BrokenChapterLinks, out.Findings)
	}
	if out.Counts.StalePrimaryChapter != 1 {
		t.Errorf("expected 1 stale_primary_chapter, got %d", out.Counts.StalePrimaryChapter)
	}
	if out.Counts.OrphanEntities != 1 {
		t.Errorf("expected 1 orphan_entity, got %d", out.Counts.OrphanEntities)
	}
	if out.Counts.NoisyAliases != 2 {
		t.Errorf("expected 2 noisy_aliases (short 'db' + ubiquitous 'ubiquity_token'), got %d (findings=%+v)", out.Counts.NoisyAliases, out.Findings)
	}
	if out.Counts.OverdueCallouts != 1 {
		t.Errorf("expected 1 overdue_callout, got %d", out.Counts.OverdueCallouts)
	}
	if out.Counts.TotalFindings != 6 {
		t.Errorf("expected 6 total_findings, got %d", out.Counts.TotalFindings)
	}
	if out.Truncated {
		t.Errorf("expected truncated=false")
	}

	// Verify deterministic ordering: errors come before warnings.
	if len(out.Findings) < 2 || out.Findings[0].Severity != HealthSeverityError || out.Findings[1].Severity != HealthSeverityError {
		t.Errorf("expected errors sorted first, got %+v", out.Findings)
	}

	// Verify MaxFindings cap and Truncated flag.
	capped, err := eng.auditBookHealthAt(ctx, &AuditBookHealthInput{MaxFindings: 2}, now)
	if err != nil {
		t.Fatalf("auditBookHealthAt capped: %v", err)
	}
	if len(capped.Findings) != 2 || !capped.Truncated {
		t.Fatalf("expected 2 findings with truncated=true, got len=%d truncated=%v", len(capped.Findings), capped.Truncated)
	}
	if capped.Counts.TotalFindings != 6 {
		t.Fatalf("expected uncapped total_findings=6, got %d", capped.Counts.TotalFindings)
	}
}
