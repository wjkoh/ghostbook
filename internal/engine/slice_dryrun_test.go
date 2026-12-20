package engine_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/store"
)

func TestReadChapter_SectionHeadingSlice(t *testing.T) {
	eng, st := setupTestEngine(t)
	ctx := context.Background()

	aliceRef, _ := st.ResolveAuthorName(ctx, "alice")
	alice, err := st.Authenticate(ctx, aliceRef.AuthIdentifier())
	if err != nil {
		t.Fatalf("authenticate Alice: %v", err)
	}
	ctx = engine.WithAuthor(ctx, alice)

	body := strings.Join([]string{
		"# Slice Test Chapter",
		"",
		"Intro paragraph.",
		"",
		"## Overview",
		"Overview line 1.",
		"```markdown",
		"## Fake Heading Inside Fence",
		"```",
		"### Nested Detail",
		"Nested body.",
		"",
		"## Architecture",
		"Architecture body.",
		"",
	}, "\n")

	if _, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:            "90-slice-test",
		Title:           "Slice Test Chapter",
		InitialMarkdown: body,
		CommitMessage:   "Add slice test chapter",
	}); err != nil {
		t.Fatalf("create chapter: %v", err)
	}

	// Full read without slice options returns unchanged content and line metadata.
	full, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: "90-slice-test"})
	if err != nil {
		t.Fatalf("full read: %v", err)
	}
	if full.ContentMarkdown != body {
		t.Fatalf("full read content mismatch:\ngot:\n%s\nwant:\n%s", full.ContentMarkdown, body)
	}
	if full.TotalLines != 14 || full.ReturnedStartLine != 1 || full.ReturnedEndLine != 14 || full.Truncated {
		t.Fatalf("unexpected full line metadata: total=%d start=%d end=%d truncated=%v",
			full.TotalLines, full.ReturnedStartLine, full.ReturnedEndLine, full.Truncated)
	}

	// Case-insensitive heading slice includes nested H3 and ignores fenced fake heading.
	sec, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{
		Slug:           "90-slice-test",
		SectionHeading: "overview",
	})
	if err != nil {
		t.Fatalf("section slice: %v", err)
	}
	if !sec.Truncated || sec.TotalLines != 14 || sec.ReturnedStartLine != 5 || sec.ReturnedEndLine != 12 {
		t.Fatalf("unexpected section metadata: total=%d start=%d end=%d truncated=%v",
			sec.TotalLines, sec.ReturnedStartLine, sec.ReturnedEndLine, sec.Truncated)
	}
	if !strings.Contains(sec.ContentMarkdown, "## Overview") ||
		!strings.Contains(sec.ContentMarkdown, "## Fake Heading Inside Fence") ||
		!strings.Contains(sec.ContentMarkdown, "### Nested Detail") {
		t.Fatalf("expected overview + fence + nested detail in slice, got:\n%s", sec.ContentMarkdown)
	}
	if strings.Contains(sec.ContentMarkdown, "## Architecture") {
		t.Fatalf("section slice leaked into next equal-level heading:\n%s", sec.ContentMarkdown)
	}

	// Leading '#' in section_heading is accepted.
	arch, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{
		Slug:           "90-slice-test",
		SectionHeading: "## ARCHITECTURE",
	})
	if err != nil {
		t.Fatalf("architecture section slice: %v", err)
	}
	if arch.ReturnedStartLine != 13 || arch.ReturnedEndLine != 14 || !arch.Truncated {
		t.Fatalf("unexpected arch metadata: start=%d end=%d truncated=%v",
			arch.ReturnedStartLine, arch.ReturnedEndLine, arch.Truncated)
	}

	// Missing heading returns ErrNotFound.
	if _, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{
		Slug:           "90-slice-test",
		SectionHeading: "Does Not Exist",
	}); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing heading, got %v", err)
	}
}

func TestReadChapter_LineSliceAndValidation(t *testing.T) {
	eng, st := setupTestEngine(t)
	ctx := context.Background()

	aliceRef, _ := st.ResolveAuthorName(ctx, "alice")
	alice, err := st.Authenticate(ctx, aliceRef.AuthIdentifier())
	if err != nil {
		t.Fatalf("authenticate Alice: %v", err)
	}
	ctx = engine.WithAuthor(ctx, alice)

	full, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: "01-system-architecture"})
	if err != nil {
		t.Fatalf("full read: %v", err)
	}
	if full.TotalLines < 5 {
		t.Fatalf("expected at least 5 lines in 01-system-architecture, got %d", full.TotalLines)
	}

	// Exact line range.
	sliced, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{
		Slug:      "01-system-architecture",
		StartLine: 2,
		EndLine:   4,
	})
	if err != nil {
		t.Fatalf("line slice: %v", err)
	}
	if sliced.TotalLines != full.TotalLines || sliced.ReturnedStartLine != 2 || sliced.ReturnedEndLine != 4 || !sliced.Truncated {
		t.Fatalf("unexpected line slice metadata: total=%d start=%d end=%d truncated=%v",
			sliced.TotalLines, sliced.ReturnedStartLine, sliced.ReturnedEndLine, sliced.Truncated)
	}

	// Out-of-bounds end_line clamps to total_lines.
	clamped, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{
		Slug:      "01-system-architecture",
		StartLine: full.TotalLines - 1,
		EndLine:   full.TotalLines + 500,
	})
	if err != nil {
		t.Fatalf("clamped slice: %v", err)
	}
	if clamped.ReturnedStartLine != full.TotalLines-1 || clamped.ReturnedEndLine != full.TotalLines || !clamped.Truncated {
		t.Fatalf("unexpected clamped metadata: start=%d end=%d truncated=%v",
			clamped.ReturnedStartLine, clamped.ReturnedEndLine, clamped.Truncated)
	}

	// Error cases.
	badInputs := []engine.ReadChapterInput{
		{Slug: "01-system-architecture", SectionHeading: "Overview", StartLine: 1},
		{Slug: "01-system-architecture", SectionHeading: "Overview", EndLine: 5},
		{Slug: "01-system-architecture", StartLine: -1},
		{Slug: "01-system-architecture", EndLine: -2},
		{Slug: "01-system-architecture", StartLine: 5, EndLine: 3},
		{Slug: "01-system-architecture", StartLine: full.TotalLines + 1},
	}
	for i, in := range badInputs {
		inCopy := in
		if _, err := eng.ReadChapter(ctx, &inCopy); !errors.Is(err, engine.ErrInvalidArgument) {
			t.Fatalf("case %d: expected ErrInvalidArgument, got %v", i, err)
		}
	}
}

func TestPatchChapter_DryRunZeroMutationAndScope(t *testing.T) {
	eng, st := setupTestEngine(t)
	ctx := context.Background()

	aliceRef, _ := st.ResolveAuthorName(ctx, "alice")
	alice, err := st.Authenticate(ctx, aliceRef.AuthIdentifier())
	if err != nil {
		t.Fatalf("authenticate Alice: %v", err)
	}
	aliceCtx := engine.WithAuthor(ctx, alice)

	beforeCh, err := eng.ReadChapter(aliceCtx, &engine.ReadChapterInput{Slug: "01-system-architecture"})
	if err != nil {
		t.Fatalf("read before: %v", err)
	}
	beforeChanges, err := eng.ListRecentChanges(aliceCtx, &engine.ListRecentChangesInput{Limit: 10})
	if err != nil {
		t.Fatalf("list changes before: %v", err)
	}

	// Dry-run patch with a unique marker and an em-dash to trigger style_warnings.
	marker := "DRYRUN_UNIQUE_MARKER_98765 — preview"
	dryOut, err := eng.PatchChapter(aliceCtx, &engine.PatchChapterInput{
		Slug:                "01-system-architecture",
		OldText:             "GhostBook bundles pure-Go",
		NewText:             "GhostBook bundles pure-Go (" + marker + ")",
		CommitMessage:       "Dry-run preview test",
		ExpectedRevisionSHA: beforeCh.RevisionSHA,
		DryRun:              true,
	})
	if err != nil {
		t.Fatalf("dry-run patch failed: %v", err)
	}
	if !dryOut.DryRun {
		t.Fatalf("expected dry_run=true in output")
	}
	if dryOut.NewRevisionSHA != "" {
		t.Fatalf("expected empty new_revision_sha on dry-run, got %q", dryOut.NewRevisionSHA)
	}
	if !strings.Contains(dryOut.DiffPreview, "+"+"GhostBook bundles pure-Go ("+marker+")") {
		t.Fatalf("expected diff_preview to contain replacement, got:\n%s", dryOut.DiffPreview)
	}
	if len(dryOut.StyleWarnings) == 0 {
		t.Fatalf("expected style_warnings for em-dash in dry-run preview")
	}

	// Verify zero Git commits, zero file writes, and zero FTS5 index mutations.
	afterCh, err := eng.ReadChapter(aliceCtx, &engine.ReadChapterInput{Slug: "01-system-architecture"})
	if err != nil {
		t.Fatalf("read after: %v", err)
	}
	if afterCh.RevisionSHA != beforeCh.RevisionSHA || afterCh.ContentMarkdown != beforeCh.ContentMarkdown {
		t.Fatalf("dry-run mutated chapter content or revision SHA")
	}
	afterChanges, err := eng.ListRecentChanges(aliceCtx, &engine.ListRecentChangesInput{Limit: 10})
	if err != nil {
		t.Fatalf("list changes after: %v", err)
	}
	if len(afterChanges.Commits) != len(beforeChanges.Commits) {
		t.Fatalf("dry-run created a Git commit: before=%d after=%d", len(beforeChanges.Commits), len(afterChanges.Commits))
	}
	searchOut, err := eng.SearchBook(aliceCtx, &engine.SearchBookInput{Query: "DRYRUN_UNIQUE_MARKER_98765"})
	if err != nil {
		t.Fatalf("search after dry-run: %v", err)
	}
	if len(searchOut.Matches) != 0 {
		t.Fatalf("dry-run mutated SQLite FTS5 index: found %d matches", len(searchOut.Matches))
	}

	// Dry-run still enforces optimistic concurrency.
	if _, err := eng.PatchChapter(aliceCtx, &engine.PatchChapterInput{
		Slug:                "01-system-architecture",
		OldText:             "GhostBook bundles pure-Go",
		NewText:             "GhostBook bundles pure-Go (stale)",
		ExpectedRevisionSHA: "deadbeef",
		DryRun:              true,
	}); !errors.Is(err, engine.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict on stale dry-run, got %v", err)
	}

	// Dry-run still enforces fail-closed write scope for read-only authors.
	readOnlyCtx := engine.WithAuthor(ctx, &store.Author{
		ID:          "reader",
		DisplayName: "Read Only",
		GitEmail:    "reader@example.com",
		Scopes:      []string{store.ScopeRead},
	})
	if _, err := eng.PatchChapter(readOnlyCtx, &engine.PatchChapterInput{
		Slug:    "01-system-architecture",
		OldText: "GhostBook bundles pure-Go",
		NewText: "GhostBook bundles pure-Go (denied)",
		DryRun:  true,
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for read-only author on dry-run patch, got %v", err)
	}
}

func TestUpdateOntology_DryRunZeroMutationAndScope(t *testing.T) {
	eng, st := setupTestEngine(t)
	ctx := context.Background()

	aliceRef, _ := st.ResolveAuthorName(ctx, "alice")
	alice, err := st.Authenticate(ctx, aliceRef.AuthIdentifier())
	if err != nil {
		t.Fatalf("authenticate Alice: %v", err)
	}
	aliceCtx := engine.WithAuthor(ctx, alice)

	beforeOnto, err := eng.ReadChapter(aliceCtx, &engine.ReadChapterInput{Slug: "ONTOLOGY"})
	if err != nil {
		t.Fatalf("read ontology before: %v", err)
	}
	beforeChanges, err := eng.ListRecentChanges(aliceCtx, &engine.ListRecentChangesInput{Limit: 10})
	if err != nil {
		t.Fatalf("list changes before: %v", err)
	}

	dryOut, err := eng.UpdateOntology(aliceCtx, &engine.UpdateOntologyInput{
		ExpectedRevisionSHA: beforeOnto.RevisionSHA,
		AddEntityTypes:      []string{"component"},
		UpsertEntities: []engine.OntologyEntity{
			{
				ID:      "dryrun-preview-node",
				Type:    "component",
				Name:    "DryRun Preview Node",
				Summary: "Preview-only entity that must never be committed",
			},
		},
		CommitMessage: "Dry-run ontology preview",
		DryRun:        true,
	})
	if err != nil {
		t.Fatalf("dry-run update_ontology failed: %v", err)
	}
	if !dryOut.DryRun {
		t.Fatalf("expected dry_run=true in output")
	}
	if dryOut.NewRevisionSHA != "" {
		t.Fatalf("expected empty new_revision_sha on dry-run, got %q", dryOut.NewRevisionSHA)
	}
	if dryOut.EntityCount < 1 {
		t.Fatalf("expected updated entity_count >= 1, got %d", dryOut.EntityCount)
	}
	if !strings.Contains(dryOut.DiffPreview, "dryrun-preview-node") {
		t.Fatalf("expected diff_preview to mention dryrun-preview-node, got:\n%s", dryOut.DiffPreview)
	}

	// Verify zero Git commits, zero file writes, and zero SQLite graph mutations.
	afterOnto, err := eng.ReadChapter(aliceCtx, &engine.ReadChapterInput{Slug: "ONTOLOGY"})
	if err != nil {
		t.Fatalf("read ontology after: %v", err)
	}
	if afterOnto.RevisionSHA != beforeOnto.RevisionSHA || afterOnto.ContentMarkdown != beforeOnto.ContentMarkdown {
		t.Fatalf("dry-run mutated ONTOLOGY.json or revision SHA")
	}
	afterChanges, err := eng.ListRecentChanges(aliceCtx, &engine.ListRecentChangesInput{Limit: 10})
	if err != nil {
		t.Fatalf("list changes after: %v", err)
	}
	if len(afterChanges.Commits) != len(beforeChanges.Commits) {
		t.Fatalf("dry-run created a Git commit: before=%d after=%d", len(beforeChanges.Commits), len(afterChanges.Commits))
	}
	graphOut, err := eng.QueryGraph(aliceCtx, &engine.QueryGraphInput{NodeID: "entity:dryrun-preview-node"})
	if err != nil {
		t.Fatalf("query graph after dry-run: %v", err)
	}
	if len(graphOut.MatchedNodes) != 0 {
		t.Fatalf("dry-run mutated SQLite knowledge graph: found %d matched nodes", len(graphOut.MatchedNodes))
	}

	// Dry-run still enforces optimistic concurrency.
	if _, err := eng.UpdateOntology(aliceCtx, &engine.UpdateOntologyInput{
		ExpectedRevisionSHA: "deadbeef",
		AddEntityTypes:      []string{"component"},
		DryRun:              true,
	}); !errors.Is(err, engine.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict on stale dry-run ontology, got %v", err)
	}

	// Dry-run still enforces fail-closed write scope for read-only authors.
	readOnlyCtx := engine.WithAuthor(ctx, &store.Author{
		ID:          "reader",
		DisplayName: "Read Only",
		GitEmail:    "reader@example.com",
		Scopes:      []string{store.ScopeRead},
	})
	if _, err := eng.UpdateOntology(readOnlyCtx, &engine.UpdateOntologyInput{
		AddEntityTypes: []string{"component"},
		DryRun:         true,
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for read-only author on dry-run ontology, got %v", err)
	}
}
