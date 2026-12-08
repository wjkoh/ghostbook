package server_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/server"
	"github.com/wjkoh/ghostbook/internal/store"
)

func TestHTTP_LLMsFullCollapsedSVGPinnedURLsAndRawExactCacheIsolation(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	st, err := store.Open(filepath.Join(tmp, "book_studio.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()
	if err := st.SyncConfiguredAuthors(ctx, store.DefaultDemoAuthors[:1]); err != nil {
		t.Fatalf("sync authors: %v", err)
	}
	alice, _ := st.ResolveAuthorName(ctx, "alice")

	var ts *httptest.Server
	eng, err := engine.NewBookEngineWithConfig(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090", engine.EngineConfig{})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}

	const svgV1 = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 300 120"><title>Latency Spectrum V1</title><desc>Original V1 latency chart.</desc><rect x="0" y="0" width="300" height="120" fill="#16a34a"/></svg>`
	const svgV2 = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 300 120"><title>Latency Spectrum V2</title><desc>Updated V2 latency chart.</desc><rect x="0" y="0" width="300" height="120" fill="#0284c7"/></svg>`

	created, err := eng.CreateChapter(engine.WithAuthor(ctx, alice), &engine.CreateChapterInput{
		Slug:            "08-svg-export-qa",
		Title:           "Chapter 8: SVG Export QA",
		InitialMarkdown: "# Chapter 8: SVG Export QA\n\n```svg\n" + svgV1 + "\n```\n",
		CommitMessage:   "Add V1 SVG figure",
	})
	if err != nil {
		t.Fatalf("CreateChapter: %v", err)
	}
	v1SHA := created.NewRevisionSHA

	ts = httptest.NewServer(server.NewHTTPHandler(eng, server.HTTPHandlerOptions{}))
	defer ts.Close()

	get := func(path string) (int, http.Header, string) {
		t.Helper()
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, string(b)
	}

	// 1. Default /llms-full.txt collapses SVG to revision-pinned URL with title + desc
	status, _, collapsedBody := get("/llms-full.txt")
	if status != http.StatusOK {
		t.Fatalf("GET /llms-full.txt status=%d", status)
	}
	wantSuffix := "/rev/" + v1SHA + "/chapters/08-svg-export-qa/figures/1.svg"
	if !strings.Contains(collapsedBody, "![Latency Spectrum V1](") || !strings.Contains(collapsedBody, wantSuffix) {
		t.Fatalf("expected collapsed /llms-full.txt to contain pinned V1 figure URL %s", wantSuffix)
	}
	if !strings.Contains(collapsedBody, "*Figure 1 Description: Original V1 latency chart.*") {
		t.Fatalf("expected collapsed /llms-full.txt to contain Figure 1 Description")
	}
	if strings.Contains(collapsedBody, `fill="#16a34a"`) {
		t.Fatalf("expected collapsed /llms-full.txt to strip raw SVG XML payload")
	}

	// 2. Cache isolation: /llms-full.txt?raw=exact immediately after collapsed call returns verbatim SVG XML
	statusRaw, _, rawBody := get("/llms-full.txt?raw=exact")
	if statusRaw != http.StatusOK || !strings.Contains(rawBody, `fill="#16a34a"`) {
		t.Fatalf("expected /llms-full.txt?raw=exact to return verbatim SVG XML (status=%d)", statusRaw)
	}
	// Re-fetch plain /llms-full.txt to prove rawExact did not poison default cache
	_, _, collapsedAgain := get("/llms-full.txt")
	if strings.Contains(collapsedAgain, `fill="#16a34a"`) {
		t.Fatalf("rawExact request poisoned default collapsed /llms-full.txt cache")
	}

	// 3. Single-chapter raw Markdown endpoint stays verbatim for agent editing
	statusCh, _, chBody := get("/chapters/08-svg-export-qa.md")
	if statusCh != http.StatusOK || !strings.Contains(chBody, `fill="#16a34a"`) {
		t.Fatalf("expected single-chapter .md to keep raw SVG XML for editing (status=%d)", statusCh)
	}

	// 4. Extract pinned figure path from /llms-full.txt, mutate chart to V2, then delete chapter;
	// original pinned URL from V1 must STILL return HTTP 200 with exact V1 SVG bytes!
	re := regexp.MustCompile(`/rev/[a-f0-9]+/chapters/08-svg-export-qa/figures/1\.svg`)
	pinnedPath := re.FindString(collapsedBody)
	if pinnedPath == "" {
		t.Fatalf("could not extract pinned SVG path from /llms-full.txt")
	}

	if _, err := eng.PatchChapter(engine.WithAuthor(ctx, alice), &engine.PatchChapterInput{
		Slug:          "08-svg-export-qa",
		OldText:       svgV1,
		NewText:       svgV2,
		CommitMessage: "Mutate chart to V2",
	}); err != nil {
		t.Fatalf("PatchChapter V2: %v", err)
	}
	if _, err := eng.DeleteChapter(engine.WithAuthor(ctx, alice), &engine.DeleteChapterInput{
		Slug:           "08-svg-export-qa",
		ReplacedBySlug: "01-system-architecture",
		Reason:         "Retire chapter after V2 edit",
	}); err != nil {
		t.Fatalf("DeleteChapter: %v", err)
	}

	figStatus, figHdr, figBody := get(pinnedPath)
	if figStatus != http.StatusOK {
		t.Fatalf("expected archived pinned SVG URL %s to remain HTTP 200 after edit & deletion, got %d", pinnedPath, figStatus)
	}
	if !strings.Contains(figHdr.Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("expected image/svg+xml Content-Type, got %q", figHdr.Get("Content-Type"))
	}
	if !strings.Contains(figBody, `fill="#16a34a"`) || strings.Contains(figBody, `fill="#0284c7"`) {
		t.Fatalf("expected pinned V1 SVG URL to return original V1 fill #16a34a, got:\n%s", figBody)
	}
}
