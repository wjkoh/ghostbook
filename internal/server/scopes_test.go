package server_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"
	bookv1 "github.com/wjkoh/ghostbook/gen/book/v1"
	"github.com/wjkoh/ghostbook/gen/book/v1/bookv1connect"
	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/store"
)

func TestScopedAuthorPermissions_EndToEnd(t *testing.T) {
	ctx := context.Background()
	ts, eng, st := setupTestServer(t)

	// Register scoped specialist agents alongside legacy unrestricted alice.
	scout, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID:          "scout",
		DisplayName: "Scout Agent",
		Email:       "scout@example.com",
		Scopes:      []string{store.ScopeRead},
	})
	if err != nil {
		t.Fatalf("UpsertAuthor scout: %v", err)
	}
	ontoAgent, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID:          "ontologist",
		DisplayName: "Ontology Agent",
		Email:       "ontology@example.com",
		Scopes:      []string{store.ScopeRead, store.ScopeWriteOntology},
	})
	if err != nil {
		t.Fatalf("UpsertAuthor ontologist: %v", err)
	}
	briefAgent, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID:                     "briefing",
		DisplayName:            "Briefing Agent",
		Email:                  "briefing@example.com",
		Scopes:                 []string{store.ScopeRead, store.ScopeWriteChapters},
		AllowedChapterPrefixes: []string{"briefing-", "appendix-"},
	})
	if err != nil {
		t.Fatalf("UpsertAuthor briefing: %v", err)
	}
	writeOnlyAgent, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID:          "writer-only",
		DisplayName: "Write-Only Agent",
		Email:       "writer@example.com",
		Scopes:      []string{store.ScopeWriteChapters},
	})
	if err != nil {
		t.Fatalf("UpsertAuthor writer-only: %v", err)
	}
	legacyAlice, err := st.ResolveAuthorName(ctx, "alice")
	if err != nil {
		t.Fatalf("ResolveAuthorName alice: %v", err)
	}

	ctxScout := engine.WithAuthor(ctx, scout)
	ctxOnto := engine.WithAuthor(ctx, ontoAgent)
	ctxBrief := engine.WithAuthor(ctx, briefAgent)
	ctxWriteOnly := engine.WithAuthor(ctx, writeOnlyAgent)
	ctxAlice := engine.WithAuthor(ctx, legacyAlice)

	// 1. Read-only scout can read TOC, read chapter, search, and query_graph.
	toc, err := eng.GetTableOfContents(ctxScout, &engine.GetTableOfContentsInput{})
	if err != nil || len(toc.Chapters) == 0 {
		t.Fatalf("scout GetTableOfContents failed: %v", err)
	}
	firstSlug := toc.Chapters[0].Slug
	ch, err := eng.ReadChapter(ctxScout, &engine.ReadChapterInput{Slug: firstSlug})
	if err != nil {
		t.Fatalf("scout ReadChapter failed: %v", err)
	}
	if _, err := eng.SearchBook(ctxScout, &engine.SearchBookInput{Query: "architecture"}); err != nil {
		t.Fatalf("scout SearchBook failed: %v", err)
	}
	if _, err := eng.QueryGraph(ctxScout, &engine.QueryGraphInput{Query: "architecture"}); err != nil {
		t.Fatalf("scout QueryGraph failed: %v", err)
	}
	if _, err := eng.AuditBookHealth(ctxScout, &engine.AuditBookHealthInput{}); err != nil {
		t.Fatalf("scout AuditBookHealth failed: %v", err)
	}

	// Read-only scout is rejected fail-closed on chapter writes and ontology writes.
	if _, err := eng.PatchChapter(ctxScout, &engine.PatchChapterInput{
		Slug:                firstSlug,
		ExpectedRevisionSHA: ch.RevisionSHA,
		OldText:             ch.Title,
		NewText:             ch.Title + " Updated",
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for scout PatchChapter, got %v", err)
	}
	if _, err := eng.CreateChapter(ctxScout, &engine.CreateChapterInput{
		Slug:            "scout-notes",
		Title:           "Scout Notes",
		InitialMarkdown: "# Scout Notes\n\nBody.\n",
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for scout CreateChapter, got %v", err)
	}
	if _, err := eng.UpdateOntology(ctxScout, &engine.UpdateOntologyInput{
		AddEntityTypes: []string{"system"},
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for scout UpdateOntology, got %v", err)
	}

	// 2. Write-only author is denied on all read operations.
	if _, err := eng.GetTableOfContents(ctxWriteOnly, &engine.GetTableOfContentsInput{}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for write-only GetTableOfContents, got %v", err)
	}
	if _, err := eng.ReadChapter(ctxWriteOnly, &engine.ReadChapterInput{Slug: firstSlug}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for write-only ReadChapter, got %v", err)
	}
	if _, err := eng.SearchBook(ctxWriteOnly, &engine.SearchBookInput{Query: "architecture"}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for write-only SearchBook, got %v", err)
	}
	if _, err := eng.QueryGraph(ctxWriteOnly, &engine.QueryGraphInput{Query: "architecture"}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for write-only QueryGraph, got %v", err)
	}
	if _, err := eng.AuditBookHealth(ctxWriteOnly, &engine.AuditBookHealthInput{}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for write-only AuditBookHealth, got %v", err)
	}
	if _, err := eng.ListRecentChanges(ctxWriteOnly, &engine.ListRecentChangesInput{Limit: 5}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for write-only ListRecentChanges, got %v", err)
	}
	if _, err := eng.GetChapterBlame(ctxWriteOnly, &engine.GetChapterBlameInput{Slug: firstSlug}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for write-only GetChapterBlame, got %v", err)
	}
	if _, err := eng.ListAgentActivity(ctxWriteOnly, &engine.ListAgentActivityInput{Limit: 5}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for write-only ListAgentActivity, got %v", err)
	}
	if _, err := eng.GetCommitDiff(ctxWriteOnly, &engine.GetCommitDiffInput{CommitSHA: ch.RevisionSHA}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for write-only GetCommitDiff, got %v", err)
	}

	// 3. Ontology-only agent can update_ontology (with exact Git author identity), but cannot patch chapters.
	ontoOut1, err := eng.UpdateOntology(ctxOnto, &engine.UpdateOntologyInput{
		AddEntityTypes: []string{"component"},
		CommitMessage:  "Ontology agent adds component type",
	})
	if err != nil {
		t.Fatalf("ontologist UpdateOntology failed: %v", err)
	}
	changes, err := eng.ListRecentChanges(ctxOnto, &engine.ListRecentChangesInput{Limit: 1})
	if err != nil || len(changes.Commits) == 0 || !strings.Contains(changes.Commits[0].AuthorName, "Ontology Agent") {
		t.Fatalf("expected Git commit author 'Ontology Agent', got %+v (err=%v)", changes, err)
	}
	if _, err := eng.PatchChapter(ctxOnto, &engine.PatchChapterInput{
		Slug:                firstSlug,
		ExpectedRevisionSHA: ch.RevisionSHA,
		OldText:             ch.Title,
		NewText:             ch.Title + " X",
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for ontologist PatchChapter, got %v", err)
	}

	// Second ontology update so we can test RevertChapterRevision on ONTOLOGY.json.
	ontoOut2, err := eng.UpdateOntology(ctxOnto, &engine.UpdateOntologyInput{
		ExpectedRevisionSHA: ontoOut1.NewRevisionSHA,
		AddEntityTypes:      []string{"metric"},
		CommitMessage:       "Ontology agent adds metric type",
	})
	if err != nil {
		t.Fatalf("ontologist second UpdateOntology failed: %v", err)
	}
	if ontoOut2.NewRevisionSHA == ontoOut1.NewRevisionSHA {
		t.Fatalf("expected new revision SHA for second ontology update")
	}

	// 4. Prefix-scoped briefing agent:
	// Allowed on briefing-* and appendix-*; denied on non-matching slugs and ONTOLOGY.json.
	created, err := eng.CreateChapter(ctxBrief, &engine.CreateChapterInput{
		Slug:            "briefing-weekly",
		Title:           "Weekly Briefing",
		InitialMarkdown: "# Weekly Briefing\n\nInitial summary.\n",
	})
	if err != nil {
		t.Fatalf("briefing CreateChapter(briefing-weekly) failed: %v", err)
	}
	patched, err := eng.PatchChapter(ctxBrief, &engine.PatchChapterInput{
		Slug:                "briefing-weekly",
		ExpectedRevisionSHA: created.NewRevisionSHA,
		OldText:             "Initial summary.",
		NewText:             "Updated summary.",
	})
	if err != nil {
		t.Fatalf("briefing PatchChapter(briefing-weekly) failed: %v", err)
	}
	// Verify Git author identity on briefing commit
	briefChanges, err := eng.ListRecentChanges(ctxBrief, &engine.ListRecentChangesInput{Slug: "briefing-weekly", Limit: 1})
	if err != nil || len(briefChanges.Commits) == 0 || !strings.Contains(briefChanges.Commits[0].AuthorName, "Briefing Agent") {
		t.Fatalf("expected Git commit author 'Briefing Agent', got %+v (err=%v)", briefChanges, err)
	}
	// Denied on non-matching chapter create/patch/rename/delete/revert
	if _, err := eng.CreateChapter(ctxBrief, &engine.CreateChapterInput{
		Slug:            "core-spec",
		Title:           "Core Spec",
		InitialMarkdown: "# Core Spec\n\nNope.\n",
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for briefing CreateChapter(core-spec), got %v", err)
	}
	if _, err := eng.RenameChapter(ctxBrief, &engine.RenameChapterInput{
		OldSlug: "briefing-weekly",
		NewSlug: "core-weekly",
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for briefing RenameChapter to non-matching slug, got %v", err)
	}
	if _, err := eng.DeleteChapter(ctxBrief, &engine.DeleteChapterInput{
		Slug: firstSlug,
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for briefing DeleteChapter(non-matching), got %v", err)
	}
	// RevertChapterRevision enforcement:
	// - briefing agent CAN revert briefing-weekly
	if _, err := eng.RevertChapterRevision(ctxBrief, &engine.RevertChapterRevisionInput{
		Slug:            "briefing-weekly",
		TargetCommitSHA: created.NewRevisionSHA,
	}); err != nil {
		t.Fatalf("briefing RevertChapterRevision(briefing-weekly) should succeed, got %v", err)
	}
	// - briefing agent CANNOT revert non-matching chapter
	if _, err := eng.RevertChapterRevision(ctxBrief, &engine.RevertChapterRevisionInput{
		Slug:            firstSlug,
		TargetCommitSHA: ch.RevisionSHA,
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for briefing RevertChapterRevision(non-matching), got %v", err)
	}
	// - briefing agent CANNOT revert ONTOLOGY.json
	if _, err := eng.RevertChapterRevision(ctxBrief, &engine.RevertChapterRevisionInput{
		Slug:            "ONTOLOGY.json",
		TargetCommitSHA: ontoOut1.NewRevisionSHA,
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for briefing RevertChapterRevision(ONTOLOGY.json), got %v", err)
	}
	// - ontologist CAN revert ONTOLOGY.json, but CANNOT revert chapter
	if _, err := eng.RevertChapterRevision(ctxOnto, &engine.RevertChapterRevisionInput{
		Slug:            "ONTOLOGY.json",
		TargetCommitSHA: ontoOut1.NewRevisionSHA,
	}); err != nil {
		t.Fatalf("ontologist RevertChapterRevision(ONTOLOGY.json) should succeed, got %v", err)
	}
	if _, err := eng.RevertChapterRevision(ctxOnto, &engine.RevertChapterRevisionInput{
		Slug:            "briefing-weekly",
		TargetCommitSHA: patched.NewRevisionSHA,
	}); !errors.Is(err, engine.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for ontologist RevertChapterRevision(chapter), got %v", err)
	}

	// 5. Legacy author without scopes retains full access.
	if _, err := eng.UpdateOntology(ctxAlice, &engine.UpdateOntologyInput{
		AddEntityTypes: []string{"legacy_type"},
	}); err != nil {
		t.Fatalf("legacy alice UpdateOntology should succeed, got %v", err)
	}
	if _, err := eng.CreateChapter(ctxAlice, &engine.CreateChapterInput{
		Slug:            "legacy-chapter",
		Title:           "Legacy Chapter",
		InitialMarkdown: "# Legacy Chapter\n\nFull access.\n",
	}); err != nil {
		t.Fatalf("legacy alice CreateChapter should succeed, got %v", err)
	}

	// 6. ConnectRPC & HTTP 403 PermissionDenied mapping + audit log "forbidden" status.
	scoutClient := bookv1connect.NewBookServiceClient(http.DefaultClient, ts.URL)
	req := connect.NewRequest(&bookv1.CreateChapterRequest{
		Slug:            "scout-rpc-chapter",
		Title:           "Scout RPC Chapter",
		InitialMarkdown: "# Scout RPC\n\nDenied.\n",
	})
	req.Header().Set("Authorization", "Bearer "+scout.AuthIdentifier())
	_, rpcErr := scoutClient.CreateChapter(ctx, req)
	if rpcErr == nil {
		t.Fatalf("expected ConnectRPC PermissionDenied error for scout CreateChapter")
	}
	if code := connect.CodeOf(rpcErr); code != connect.CodePermissionDenied {
		t.Fatalf("expected ConnectRPC code %v, got %v (%v)", connect.CodePermissionDenied, code, rpcErr)
	}

	// Raw HTTP POST to ConnectRPC endpoint must return HTTP 403 Forbidden.
	httpReq, err := http.NewRequest(http.MethodPost, ts.URL+"/book.v1.BookService/CreateChapter", bytes.NewBufferString(`{"slug":"scout-http","title":"Scout HTTP","initialMarkdown":"# Scout\n"}`))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+scout.AuthIdentifier())
	httpResp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("HTTP Do: %v", err)
	}
	_ = httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected HTTP 403 Forbidden for scoped write denial, got %d", httpResp.StatusCode)
	}

	// Audit log must record status="forbidden" for scout's denied ConnectRPC call.
	auditEntries, err := st.ListActivity(ctx, "scout", 5)
	if err != nil || len(auditEntries) == 0 {
		t.Fatalf("expected audit entry for scout, got %+v (err=%v)", auditEntries, err)
	}
	if auditEntries[0].Status != "forbidden" {
		t.Fatalf("expected audit status 'forbidden', got %q", auditEntries[0].Status)
	}
}
