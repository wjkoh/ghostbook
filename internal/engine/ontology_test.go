package engine_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/store"
)

func TestOntology_CRUDValidationQueryAndChapterLifecycle(t *testing.T) {
	ctx := context.Background()
	eng, _ := setupTestEngine(t)

	alice := &store.Author{ID: "alice", DisplayName: "Alice Chen", GitEmail: "alice@example.com"}
	ctx = engine.WithAuthor(ctx, alice)

	// 1. ReadChapter(slug="ONTOLOGY") returns canonical empty JSON before creation
	readEmpty, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: "ONTOLOGY"})
	if err != nil {
		t.Fatalf("ReadChapter(ONTOLOGY) before creation: %v", err)
	}
	if !strings.Contains(readEmpty.ContentMarkdown, `"schema_version": 1`) {
		t.Fatalf("expected canonical empty ontology JSON, got: %s", readEmpty.ContentMarkdown)
	}

	// 2. PatchChapter(slug="ONTOLOGY") must be rejected with ErrInvalidArgument
	_, err = eng.PatchChapter(ctx, &engine.PatchChapterInput{
		Slug:          "ONTOLOGY",
		OldText:       `"entities": []`,
		NewText:       `"entities": []`,
		CommitMessage: "Attempt patch on ONTOLOGY",
	})
	if !errors.Is(err, engine.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument when patching ONTOLOGY, got: %v", err)
	}

	// 3. Create two chapters with an explicit /chapters/{slug} link and entity alias mention
	_, err = eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:            "01-storage",
		Title:           "Storage Architecture",
		InitialMarkdown: "GhostBook uses embedded SQLite3 with FTS5 for search. See [Query Engine](/chapters/02-query) for traversal details.",
		CommitMessage:   "Add storage chapter",
	})
	if err != nil {
		t.Fatalf("CreateChapter 01-storage: %v", err)
	}
	_, err = eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:            "02-query",
		Title:           "Query Engine",
		InitialMarkdown: "The query engine runs recursive CTEs over the derived graph index.",
		CommitMessage:   "Add query chapter",
	})
	if err != nil {
		t.Fatalf("CreateChapter 02-query: %v", err)
	}

	// 4. UpdateOntology validation rejects undeclared entity_type
	_, err = eng.UpdateOntology(ctx, &engine.UpdateOntologyInput{
		UpsertEntities: []engine.OntologyEntity{
			{ID: "sqlite", Type: "undeclared_type", Name: "SQLite"},
		},
		CommitMessage: "Invalid entity type",
	})
	if !errors.Is(err, engine.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for undeclared entity_type, got: %v", err)
	}

	// 5. Valid UpdateOntology with unsorted inputs -> canonically sorted src/ONTOLOGY.json
	upd, err := eng.UpdateOntology(ctx, &engine.UpdateOntologyInput{
		AddEntityTypes:   []string{"technology", "component"},
		AddRelationTypes: []string{"uses", "depends_on"},
		UpsertEntities: []engine.OntologyEntity{
			{
				ID:                 "sqlite",
				Type:               "technology",
				Name:               "SQLite",
				Aliases:            []string{"SQLite3", "FTS5"},
				Summary:            "Embedded zero-CGO relational database.",
				PrimaryChapterSlug: "01-storage",
			},
			{
				ID:                 "graph-index",
				Type:               "component",
				Name:               "Graph Index",
				Aliases:            []string{"derived graph index"},
				Summary:            "Rebuildable SQLite graph tables.",
				PrimaryChapterSlug: "02-query",
			},
		},
		UpsertRelations: []engine.OntologyRelation{
			{
				From:       "graph-index",
				Type:       "uses",
				To:         "sqlite",
				SourceSlug: "01-storage",
				Note:       "Stored in book_studio.db",
			},
		},
		CommitMessage: "Seed core ontology",
	})
	if err != nil {
		t.Fatalf("UpdateOntology valid: %v", err)
	}
	if upd.EntityCount != 2 || upd.RelationCount != 1 {
		t.Fatalf("expected 2 entities and 1 relation, got %+v", upd)
	}

	// 6. Optimistic lock conflict on stale expected_revision_sha
	_, err = eng.UpdateOntology(ctx, &engine.UpdateOntologyInput{
		ExpectedRevisionSHA: "0000000",
		AddEntityTypes:      []string{"concept"},
		CommitMessage:       "Stale update",
	})
	if !errors.Is(err, engine.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict, got: %v", err)
	}

	// 7. QueryGraph resolves alias "SQLite3", backlinks from 01-storage, and 2-hop neighborhood
	qRes, err := eng.QueryGraph(ctx, &engine.QueryGraphInput{
		Query: "SQLite3",
		Depth: 2,
	})
	if err != nil {
		t.Fatalf("QueryGraph: %v", err)
	}
	if len(qRes.MatchedNodes) != 1 || qRes.MatchedNodes[0].ID != "entity:sqlite" {
		t.Fatalf("expected entity:sqlite match, got %+v", qRes.MatchedNodes)
	}
	// Inbound edges to entity:sqlite should include ontology edge from entity:graph-index and entity_mention from chapter:01-storage
	var sawOntology, sawMention bool
	for _, e := range qRes.Edges {
		if e.ToID != "entity:sqlite" {
			continue
		}
		if e.Origin == store.GraphOriginOntology && e.FromID == "entity:graph-index" {
			sawOntology = true
		}
		if e.Origin == store.GraphOriginEntityMention && e.FromID == "chapter:01-storage" {
			sawMention = true
		}
	}
	if !sawOntology || !sawMention {
		t.Fatalf("expected both ontology and entity_mention inbound edges, got %+v", qRes.Edges)
	}

	// Explicit chapter link 01-storage -> 02-query should appear in ChapterView
	snap := eng.CurrentSnapshot()
	if ch2 := snap.BySlug["02-query"]; ch2 == nil || len(ch2.Backlinks) != 1 || ch2.Backlinks[0].Slug != "01-storage" {
		t.Fatalf("expected 02-query to have backlink from 01-storage, got %+v", ch2)
	}

	// 8. RenameChapter retargets primary_chapter_slug and source_slug in src/ONTOLOGY.json
	_, err = eng.RenameChapter(ctx, &engine.RenameChapterInput{
		OldSlug:       "01-storage",
		NewSlug:       "01-storage-engine",
		NewTitle:      "Storage Engine",
		CommitMessage: "Rename storage chapter",
	})
	if err != nil {
		t.Fatalf("RenameChapter: %v", err)
	}
	readAfterRename, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: "ONTOLOGY"})
	if err != nil {
		t.Fatalf("ReadChapter(ONTOLOGY) after rename: %v", err)
	}
	if strings.Contains(readAfterRename.ContentMarkdown, `"01-storage"`) || !strings.Contains(readAfterRename.ContentMarkdown, `"01-storage-engine"`) {
		t.Fatalf("expected ONTOLOGY.json references retargeted to 01-storage-engine, got:\n%s", readAfterRename.ContentMarkdown)
	}

	// 9. DeleteChapter with replaced_by_slug retargets references; without replaced_by_slug clears them
	_, err = eng.DeleteChapter(ctx, &engine.DeleteChapterInput{
		Slug:           "01-storage-engine",
		ReplacedBySlug: "02-query",
		Reason:         "Consolidated into query chapter",
	})
	if err != nil {
		t.Fatalf("DeleteChapter with replaced_by_slug: %v", err)
	}
	readAfterDelReplace, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: "ONTOLOGY"})
	if err != nil {
		t.Fatalf("ReadChapter(ONTOLOGY) after delete+replace: %v", err)
	}
	if strings.Contains(readAfterDelReplace.ContentMarkdown, `"01-storage-engine"`) || !strings.Contains(readAfterDelReplace.ContentMarkdown, `"primary_chapter_slug": "02-query"`) {
		t.Fatalf("expected ONTOLOGY.json references retargeted to 02-query, got:\n%s", readAfterDelReplace.ContentMarkdown)
	}

	_, err = eng.DeleteChapter(ctx, &engine.DeleteChapterInput{
		Slug:   "02-query",
		Reason: "Remove query chapter",
	})
	if err != nil {
		t.Fatalf("DeleteChapter without replaced_by_slug: %v", err)
	}
	readAfterDelClear, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: "ONTOLOGY"})
	if err != nil {
		t.Fatalf("ReadChapter(ONTOLOGY) after delete clear: %v", err)
	}
	if strings.Contains(readAfterDelClear.ContentMarkdown, `"02-query"`) {
		t.Fatalf("expected dangling 02-query references cleared, got:\n%s", readAfterDelClear.ContentMarkdown)
	}
	if !strings.Contains(readAfterDelClear.ContentMarkdown, `"id": "sqlite"`) {
		t.Fatalf("expected entity sqlite preserved when chapter deleted, got:\n%s", readAfterDelClear.ContentMarkdown)
	}
}

func TestNormalizeAndValidateOntology_RejectsInvalidSlugs(t *testing.T) {
	t.Run("invalid primary_chapter_slug", func(t *testing.T) {
		o := &engine.OntologyFile{
			SchemaVersion: 1,
			EntityTypes:   []string{"component"},
			Entities: []engine.OntologyEntity{
				{
					ID:                 "graph-index",
					Type:               "component",
					Name:               "Graph Index",
					PrimaryChapterSlug: "../secret?x=1",
				},
			},
		}
		err := engine.NormalizeAndValidateOntology(o)
		if !errors.Is(err, engine.ErrInvalidArgument) {
			t.Fatalf("expected ErrInvalidArgument for invalid primary_chapter_slug, got: %v", err)
		}
	})

	t.Run("invalid relation source_slug", func(t *testing.T) {
		o := &engine.OntologyFile{
			SchemaVersion: 1,
			EntityTypes:   []string{"component"},
			RelationTypes: []string{"uses"},
			Entities: []engine.OntologyEntity{
				{ID: "a", Type: "component", Name: "A"},
				{ID: "b", Type: "component", Name: "B"},
			},
			Relations: []engine.OntologyRelation{
				{
					From:       "a",
					Type:       "uses",
					To:         "b",
					SourceSlug: "01-storage/../../etc/passwd",
				},
			},
		}
		err := engine.NormalizeAndValidateOntology(o)
		if !errors.Is(err, engine.ErrInvalidArgument) {
			t.Fatalf("expected ErrInvalidArgument for invalid source_slug, got: %v", err)
		}
	})
}
