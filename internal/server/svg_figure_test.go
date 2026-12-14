package server_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/server"
	"github.com/wjkoh/ghostbook/internal/store"
)

func TestStandaloneSVGFigureEndpoints_SecurityHeadersAndRevisionPinning(t *testing.T) {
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
	if _, err := engine.SeedDemoBook(ctx, eng); err != nil {
		t.Fatalf("SeedDemoBook: %v", err)
	}

	ts := httptest.NewServer(server.NewHTTPHandler(eng, server.HTTPHandlerOptions{}))
	defer ts.Close()

	// 1. Live Chapter 1 SVG figure reflects Bob's r5 latency patch (7.2 ms) and sandbox CSP
	resp, err := http.Get(ts.URL + "/chapters/01-system-architecture/figures/1.svg")
	if err != nil {
		t.Fatalf("GET live svg figure: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for live svg figure, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/svg+xml; charset=utf-8" {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); csp != server.StandaloneSVGContentSecurityPolicy {
		t.Fatalf("expected sandbox CSP %q, got %q", server.StandaloneSVGContentSecurityPolicy, csp)
	}
	if nosniff := resp.Header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options=nosniff, got %q", nosniff)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("expected live Cache-Control=no-cache, got %q", cc)
	}
	etag := resp.Header.Get("ETag")
	if etag == "" {
		t.Fatalf("expected non-empty ETag on standalone SVG figure")
	}
	body := string(bodyBytes)
	if !strings.Contains(body, "7.2 ms") || !strings.Contains(body, "Atlas Storage Engine Read Latency Profile") {
		t.Fatalf("expected updated 7.2 ms latency chart SVG, got:\n%s", body)
	}

	// Verify conditional GET returns 304 Not Modified
	condReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/chapters/01-system-architecture/figures/1.svg", nil)
	condReq.Header.Set("If-None-Match", etag)
	condResp, err := http.DefaultClient.Do(condReq)
	if err != nil {
		t.Fatalf("conditional GET svg figure: %v", err)
	}
	_ = condResp.Body.Close()
	if condResp.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on matching ETag, got %d", condResp.StatusCode)
	}

	// 2. Historical revision-pinned routes (/chapters/{slug}/rev/r4/figures/1.svg and /rev/r4/chapters/{slug}/figures/1.svg)
	for _, path := range []string{
		"/chapters/01-system-architecture/rev/r4/figures/1.svg",
		"/rev/r4/chapters/01-system-architecture/figures/1.svg",
	} {
		hResp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET historical %s: %v", path, err)
		}
		hBytes, _ := io.ReadAll(hResp.Body)
		_ = hResp.Body.Close()
		if hResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for %s, got %d", path, hResp.StatusCode)
		}
		if cc := hResp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
			t.Fatalf("expected immutable Cache-Control on %s, got %q", path, cc)
		}
		if !strings.Contains(string(hBytes), "9.5 ms") {
			t.Fatalf("expected historical r4 SVG at %s to show 9.5 ms before r5 patch, got:\n%s", path, string(hBytes))
		}
	}

	// 3. Chapter 4 deployment schematic SVG figure
	ch4Resp, err := http.Get(ts.URL + "/chapters/04-deployment-ops/figures/1.svg")
	if err != nil {
		t.Fatalf("GET ch4 svg figure: %v", err)
	}
	ch4Bytes, _ := io.ReadAll(ch4Resp.Body)
	_ = ch4Resp.Body.Close()
	if ch4Resp.StatusCode != http.StatusOK || !strings.Contains(string(ch4Bytes), "Single-VM Traffic Boundary") {
		t.Fatalf("expected Chapter 4 SVG schematic, got status=%d body=%s", ch4Resp.StatusCode, string(ch4Bytes))
	}

	// 3b. Chapter 5 full-width svg slide endpoints
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/chapters/05-executive-slides/figures/1.svg", "Atlas Systems: Architecture"},
		{"/chapters/05-executive-slides/figures/2.svg", "Q4 Readiness Scorecard"},
	} {
		sResp, err := http.Get(ts.URL + tc.path)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		sBytes, _ := io.ReadAll(sResp.Body)
		_ = sResp.Body.Close()
		if sResp.StatusCode != http.StatusOK || !strings.Contains(string(sBytes), tc.want) {
			t.Fatalf("expected 200 with %q for %s, got status=%d", tc.want, tc.path, sResp.StatusCode)
		}
		if csp := sResp.Header.Get("Content-Security-Policy"); csp != server.StandaloneSVGContentSecurityPolicy {
			t.Fatalf("expected sandbox CSP on %s, got %q", tc.path, csp)
		}
	}

	// 4. Out-of-range figure index returns 404
	nfResp, err := http.Get(ts.URL + "/chapters/01-system-architecture/figures/99.svg")
	if err != nil {
		t.Fatalf("GET missing svg figure: %v", err)
	}
	_ = nfResp.Body.Close()
	if nfResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for out-of-range SVG figure index, got %d", nfResp.StatusCode)
	}

	// 5. IT-SLIDE-PRINT-01: Slide chapters emit zero-UI mixed landscape+portrait print deck & 1-line refs;
	// non-slide chapters and /print omit them; revision permalinks preserve historical slides.
	for _, path := range []string{"/chapters/05-executive-slides", "/chapters/05-executive-slides/rev/r13"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		s := string(b)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for %s, got %d", path, resp.StatusCode)
		}
		if csp := resp.Header.Get("Content-Security-Policy"); csp != server.DefaultContentSecurityPolicy {
			t.Fatalf("unexpected CSP on %s: %q", path, csp)
		}
		if strings.Contains(s, "ZgotmplZ") {
			t.Fatalf("mangled ZgotmplZ data URI on %s", path)
		}
		if strings.Count(s, `<figure class="print-slide-page"><img src="data:image/svg`) != 2 {
			t.Fatalf("expected 2 print-slide-page figures on %s", path)
		}
		if !strings.Contains(s, `id="btnChapterPrintSlides"`) {
			t.Fatalf("missing btnChapterPrintSlides on %s", path)
		}
		if !strings.Contains(s, `data-svg-print-ref="Slide 1 of 2 · Atlas Systems: Architecture`) ||
			!strings.Contains(s, `data-svg-print-ref="Slide 2 of 2 · Atlas Systems: Q4 Readiness Scorecard`) {
			t.Fatalf("missing slide print-ref attributes on %s", path)
		}
	}
	for _, path := range []string{"/chapters/01-system-architecture", "/print"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if strings.Contains(string(b), "print-slides-deck") || strings.Contains(string(b), "slide-landscape") || strings.Contains(string(b), "btnChapterPrintSlides") {
			t.Fatalf("expected %s to omit mixed slide print deck CSS/markup", path)
		}
	}
}

func TestMCPInstructions_AutoAppendsSVGGuidanceForCustomStyleGuide(t *testing.T) {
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

	eng, err := engine.NewBookEngineWithConfig(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090", engine.EngineConfig{})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}

	connectAndGetInstructions := func(t *testing.T) string {
		t.Helper()
		srv := server.NewMCPServer(eng)
		t1, t2 := mcp.NewInMemoryTransports()
		srvSession, err := srv.Connect(ctx, t1, nil)
		if err != nil {
			t.Fatalf("srv.Connect: %v", err)
		}
		defer func() { _ = srvSession.Close() }()
		client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0"}, nil)
		cSession, err := client.Connect(ctx, t2, nil)
		if err != nil {
			t.Fatalf("client.Connect: %v", err)
		}
		defer func() { _ = cSession.Close() }()
		return cSession.InitializeResult().Instructions
	}

	// 1. Default STYLE_GUIDE already includes fenced `svg` guidance -> must not duplicate fallback header
	defaultInstr := connectAndGetInstructions(t)
	if !strings.Contains(defaultInstr, "fenced `svg`") {
		t.Fatalf("expected default MCP instructions to mention fenced `svg`")
	}
	if strings.Contains(defaultInstr, "## Sanitized Vector Figures (Fenced SVG)") {
		t.Fatalf("expected no duplicate fallback SVG section when STYLE_GUIDE already documents fenced `svg`")
	}

	// 2. Replace STYLE_GUIDE with a custom minimal guide omitting SVG -> NewMCPServer auto-appends fallback
	if _, err := eng.PatchChapter(engine.WithAuthor(ctx, alice), &engine.PatchChapterInput{
		Slug:          "STYLE_GUIDE",
		OldText:       "*",
		NewText:       "# Custom Guide\n\nKeep chapters concise and accurate.\n",
		CommitMessage: "Install custom style guide without SVG guidance",
	}); err != nil {
		t.Fatalf("patch custom STYLE_GUIDE: %v", err)
	}

	customInstr := connectAndGetInstructions(t)
	if !strings.Contains(customInstr, "## Sanitized Vector Figures (Fenced SVG)") || !strings.Contains(customInstr, "viewBox") {
		t.Fatalf("expected fallback SVG guidance to be auto-appended for custom STYLE_GUIDE, got:\n%s", customInstr)
	}
}
