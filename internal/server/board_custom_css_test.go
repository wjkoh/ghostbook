package server_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/renderer"
	"github.com/wjkoh/ghostbook/internal/server"
	"github.com/wjkoh/ghostbook/internal/store"
)

func TestBoardRoutes_CustomCSS_SavePDF_AndKoreanLocale(t *testing.T) {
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
	ctx = engine.WithAuthor(ctx, alice)

	customCSS := []byte(":root { --bg-page: #ffffff; }\n")
	customCSSURL := renderer.CustomCSSVersionedURL(customCSS)

	eng, err := engine.NewBookEngineWithConfig(filepath.Join(dir, "repo"), st, "http://127.0.0.1:8090", engine.EngineConfig{
		BookTitle:    "Atlas Handbook",
		CustomCSSURL: customCSSURL,
	}, "")
	if err != nil {
		t.Fatalf("init engine: %v", err)
	}

	// Set language to Korean via BOOK_CONFIG and create a chapter with an open TODO.
	cfgCh, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: "BOOK_CONFIG"})
	if err != nil {
		t.Fatalf("read BOOK_CONFIG: %v", err)
	}
	_, err = eng.PatchChapter(ctx, &engine.PatchChapterInput{
		Slug:          "BOOK_CONFIG",
		OldText:       cfgCh.ContentMarkdown,
		NewText:       `{"language":"ko"}`,
		CommitMessage: "Set Korean UI language",
	})
	if err != nil {
		t.Fatalf("set BOOK_CONFIG: %v", err)
	}
	_, err = eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:            "01-plan",
		Title:           "Chapter 1: Plan",
		InitialMarkdown: "# Chapter 1: Plan\n\n> **[TODO · Alice Chen · 2026-12-09]:** Verify latency budget.\n",
		CommitMessage:   "Add plan chapter",
	})
	if err != nil {
		t.Fatalf("CreateChapter: %v", err)
	}

	handler := server.NewHTTPHandler(eng, server.HTTPHandlerOptions{
		CustomCSS: customCSS,
	})

	// 1. /board HTML includes Korean chrome, custom CSS link, and open TODO.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/board", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /board expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`lang="ko"`, customCSSURL, "작업 보드", "Verify latency budget."} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /board HTML missing %q", want)
		}
	}

	// 2. /board.md returns Markdown representation.
	recMD := httptest.NewRecorder()
	handler.ServeHTTP(recMD, httptest.NewRequest(http.MethodGet, "/board.md", nil))
	if recMD.Code != http.StatusOK || !strings.Contains(recMD.Header().Get("Content-Type"), "text/markdown") {
		t.Fatalf("GET /board.md failed: code=%d ct=%q", recMD.Code, recMD.Header().Get("Content-Type"))
	}
	if !strings.Contains(recMD.Body.String(), "Verify latency budget.") {
		t.Errorf("GET /board.md missing open TODO text")
	}

	// 3. Chapter page includes Save PDF button (Korean label) and custom CSS link.
	recCh := httptest.NewRecorder()
	handler.ServeHTTP(recCh, httptest.NewRequest(http.MethodGet, "/chapters/01-plan", nil))
	if recCh.Code != http.StatusOK {
		t.Fatalf("GET /chapters/01-plan expected 200, got %d", recCh.Code)
	}
	chBody := recCh.Body.String()
	for _, want := range []string{`id="btnChapterPrint"`, "PDF로 저장", "이 문서 이력", customCSSURL} {
		if !strings.Contains(chBody, want) {
			t.Errorf("chapter HTML missing %q", want)
		}
	}

	// 4. /static/custom.css serves operator stylesheet with ETag and 304 support.
	recCSS := httptest.NewRecorder()
	handler.ServeHTTP(recCSS, httptest.NewRequest(http.MethodGet, customCSSURL, nil))
	if recCSS.Code != http.StatusOK {
		t.Fatalf("GET %s expected 200, got %d", customCSSURL, recCSS.Code)
	}
	if ct := recCSS.Header().Get("Content-Type"); !strings.Contains(ct, "text/css") {
		t.Fatalf("expected text/css Content-Type, got %q", ct)
	}
	if recCSS.Body.String() != string(customCSS) {
		t.Fatalf("custom CSS body mismatch")
	}
	etag := recCSS.Header().Get("ETag")
	req304 := httptest.NewRequest(http.MethodGet, customCSSURL, nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	handler.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 for matching custom CSS ETag, got %d", rec304.Code)
	}
}
