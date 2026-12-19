package server_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	bookv1 "github.com/wjkoh/ghostbook/gen/book/v1"
	"github.com/wjkoh/ghostbook/gen/book/v1/bookv1connect"
	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/server"
	"github.com/wjkoh/ghostbook/internal/store"
)

func setupScopedBookEnv(t *testing.T) (*engine.BookEngine, *store.Store, map[string]*store.Author) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()

	st, err := store.Open(filepath.Join(tmp, "book.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfgs := []store.AuthorConfig{
		{
			ID:          "legacy",
			DisplayName: "Legacy Editor",
			Email:       "legacy@example.com",
			Badge:       "Co-Author",
		},
		{
			ID:          "scout",
			DisplayName: "Scout Agent",
			Email:       "scout@example.com",
			Badge:       "Agent · Scout",
			Scopes:      []string{store.ScopeRead},
		},
		{
			ID:          "ontologist",
			DisplayName: "Ontology Agent",
			Email:       "ontologist@example.com",
			Badge:       "Agent · Ontology",
			Scopes:      []string{store.ScopeRead, store.ScopeWriteOntology},
		},
		{
			ID:                     "briefer",
			DisplayName:            "Briefing Agent",
			Email:                  "briefer@example.com",
			Badge:                  "Agent · Briefings",
			Scopes:                 []string{store.ScopeRead, store.ScopeWriteChapters},
			AllowedChapterPrefixes: []string{"briefing-", "appendix-"},
		},
	}
	if err := st.SyncConfiguredAuthors(ctx, cfgs); err != nil {
		t.Fatalf("SyncConfiguredAuthors: %v", err)
	}

	eng, err := engine.NewBookEngine(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090")
	if err != nil {
		t.Fatalf("engine.NewBookEngine: %v", err)
	}

	authors := make(map[string]*store.Author, len(cfgs))
	for _, c := range cfgs {
		a, err := st.ResolveAuthorName(ctx, c.ID)
		if err != nil {
			t.Fatalf("ResolveAuthorName(%s): %v", c.ID, err)
		}
		authors[c.ID] = a
	}

	// Seed an initial chapter as legacy author.
	legacyCtx := engine.WithAuthor(ctx, authors["legacy"])
	if _, err := eng.CreateChapter(legacyCtx, &engine.CreateChapterInput{
		Slug:            "01-overview",
		Title:           "Overview",
		InitialMarkdown: "# Overview\n\nInitial system overview prose.\n",
		CommitMessage:   "Seed overview chapter",
	}); err != nil {
		t.Fatalf("seed 01-overview: %v", err)
	}

	return eng, st, authors
}

func TestScopedPermissions_ReadOnlyScout(t *testing.T) {
	eng, _, authors := setupScopedBookEnv(t)
	scoutCtx := engine.WithAuthor(context.Background(), authors["scout"])

	// Allowed reads: TOC, ReadChapter, SearchBook, QueryGraph.
	if _, err := eng.GetTableOfContents(scoutCtx, &engine.GetTableOfContentsInput{}); err != nil {
		t.Fatalf("scout GetTableOfContents failed: %v", err)
	}
	if _, err := eng.ReadChapter(scoutCtx, &engine.ReadChapterInput{Slug: "01-overview"}); err != nil {
		t.Fatalf("scout ReadChapter failed: %v", err)
	}
	if _, err := eng.SearchBook(scoutCtx, &engine.SearchBookInput{Query: "overview"}); err != nil {
		t.Fatalf("scout SearchBook failed: %v", err)
	}
	if _, err := eng.QueryGraph(scoutCtx, &engine.QueryGraphInput{Query: "overview"}); err != nil {
		t.Fatalf("scout QueryGraph failed: %v", err)
	}

	// Rejected writes: PatchChapter, CreateChapter, RenameChapter, DeleteChapter, UpdateOntology.
	if _, err := eng.PatchChapter(scoutCtx, &engine.PatchChapterInput{
		Slug:    "01-overview",
		OldText: "Initial system overview prose.",
		NewText: "Unauthorized edit.",
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on scout PatchChapter, got %v", err)
	}
	if _, err := eng.CreateChapter(scoutCtx, &engine.CreateChapterInput{
		Slug:            "02-new",
		Title:           "New",
		InitialMarkdown: "# New\n",
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on scout CreateChapter, got %v", err)
	}
	if _, err := eng.RenameChapter(scoutCtx, &engine.RenameChapterInput{
		OldSlug: "01-overview",
		NewSlug: "01-renamed",
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on scout RenameChapter, got %v", err)
	}
	if _, err := eng.DeleteChapter(scoutCtx, &engine.DeleteChapterInput{
		Slug: "01-overview",
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on scout DeleteChapter, got %v", err)
	}
	if _, err := eng.UpdateOntology(scoutCtx, &engine.UpdateOntologyInput{
		AddEntityTypes: []string{"service"},
		CommitMessage:  "Unauthorized ontology edit",
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on scout UpdateOntology, got %v", err)
	}
}

func TestScopedPermissions_OntologyOnlyAgent(t *testing.T) {
	eng, _, authors := setupScopedBookEnv(t)
	ontoCtx := engine.WithAuthor(context.Background(), authors["ontologist"])

	// Allowed: UpdateOntology, recorded under exact Git author identity.
	out, err := eng.UpdateOntology(ontoCtx, &engine.UpdateOntologyInput{
		AddEntityTypes: []string{"service"},
		UpsertEntities: []engine.OntologyEntity{
			{ID: "auth-service", Type: "service", Name: "Auth Service"},
		},
		CommitMessage: "Add auth-service entity",
	})
	if err != nil {
		t.Fatalf("ontologist UpdateOntology failed: %v", err)
	}
	if out.CommittedBy != "Ontology Agent <ontologist@example.com>" {
		t.Fatalf("expected CommittedBy='Ontology Agent <ontologist@example.com>', got %q", out.CommittedBy)
	}

	// Rejected: PatchChapter.
	if _, err := eng.PatchChapter(ontoCtx, &engine.PatchChapterInput{
		Slug:    "01-overview",
		OldText: "Initial system overview prose.",
		NewText: "Unauthorized chapter edit.",
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on ontologist PatchChapter, got %v", err)
	}
}

func TestScopedPermissions_ChapterPrefixAgentAndLegacy(t *testing.T) {
	eng, _, authors := setupScopedBookEnv(t)
	brieferCtx := engine.WithAuthor(context.Background(), authors["briefer"])

	// Allowed: create and patch matching prefix "briefing-daily".
	created, err := eng.CreateChapter(brieferCtx, &engine.CreateChapterInput{
		Slug:            "briefing-daily",
		Title:           "Daily Briefing",
		InitialMarkdown: "# Daily Briefing\n\nMorning summary.\n",
		CommitMessage:   "Create daily briefing",
	})
	if err != nil {
		t.Fatalf("briefer CreateChapter(briefing-daily) failed: %v", err)
	}
	if created.NewRevisionSHA == "" {
		t.Fatalf("expected non-empty revision SHA")
	}

	patched, err := eng.PatchChapter(brieferCtx, &engine.PatchChapterInput{
		Slug:          "briefing-daily",
		OldText:       "Morning summary.",
		NewText:       "Updated morning summary.",
		CommitMessage: "Update daily briefing",
	})
	if err != nil {
		t.Fatalf("briefer PatchChapter(briefing-daily) failed: %v", err)
	}
	if patched.CommittedBy != "Briefing Agent <briefer@example.com>" {
		t.Fatalf("expected CommittedBy='Briefing Agent <briefer@example.com>', got %q", patched.CommittedBy)
	}

	// Rejected: non-matching slug "01-overview", renaming outside allowed prefix, and ontology writes.
	if _, err := eng.PatchChapter(brieferCtx, &engine.PatchChapterInput{
		Slug:    "01-overview",
		OldText: "Initial system overview prose.",
		NewText: "Blocked edit.",
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on non-matching prefix PatchChapter, got %v", err)
	}
	if _, err := eng.RenameChapter(brieferCtx, &engine.RenameChapterInput{
		OldSlug: "briefing-daily",
		NewSlug: "02-escaped",
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied when renaming outside allowed prefix, got %v", err)
	}
	if _, err := eng.UpdateOntology(brieferCtx, &engine.UpdateOntologyInput{
		AddEntityTypes: []string{"concept"},
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on briefer UpdateOntology, got %v", err)
	}

	// Legacy author without scopes retains full access to chapters and ontology.
	legacyCtx := engine.WithAuthor(context.Background(), authors["legacy"])
	if _, err := eng.PatchChapter(legacyCtx, &engine.PatchChapterInput{
		Slug:          "01-overview",
		OldText:       "Initial system overview prose.",
		NewText:       "Legacy author updated prose.",
		CommitMessage: "Legacy update",
	}); err != nil {
		t.Fatalf("legacy PatchChapter failed: %v", err)
	}
	if _, err := eng.UpdateOntology(legacyCtx, &engine.UpdateOntologyInput{
		AddEntityTypes: []string{"component"},
		CommitMessage:  "Legacy ontology update",
	}); err != nil {
		t.Fatalf("legacy UpdateOntology failed: %v", err)
	}
}

func TestScopedPermissions_ConnectRPCHTTP403(t *testing.T) {
	eng, _, authors := setupScopedBookEnv(t)

	mux := http.NewServeMux()
	path, handler := bookv1connect.NewBookServiceHandler(server.NewConnectAdapter(eng))
	// Inject scout author into request context to simulate authenticated ConnectRPC call.
	mux.Handle(path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := engine.WithAuthor(r.Context(), authors["scout"])
		handler.ServeHTTP(w, r.WithContext(ctx))
	}))
	ts := httptest.NewServer(mux)
	defer ts.Close()

	client := bookv1connect.NewBookServiceClient(ts.Client(), ts.URL)

	// Read succeeds.
	if _, err := client.ReadChapter(context.Background(), connect.NewRequest(&bookv1.ReadChapterRequest{
		Slug: "01-overview",
	})); err != nil {
		t.Fatalf("ConnectRPC ReadChapter for scout failed: %v", err)
	}

	// Write fails with Connect CodePermissionDenied (HTTP 403).
	_, err := client.PatchChapter(context.Background(), connect.NewRequest(&bookv1.PatchChapterRequest{
		Slug:    "01-overview",
		OldText: "Initial system overview prose.",
		NewText: "Blocked via ConnectRPC.",
	}))
	if err == nil {
		t.Fatalf("expected permission denied error on ConnectRPC PatchChapter")
	}
	if got := connect.CodeOf(err); got != connect.CodePermissionDenied {
		t.Fatalf("expected connect.CodePermissionDenied, got %v (err=%v)", got, err)
	}
	if !strings.Contains(err.Error(), "write_chapters") {
		t.Fatalf("expected clear scope error message, got %q", err.Error())
	}
}
