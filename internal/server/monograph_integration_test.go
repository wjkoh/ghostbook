package server_test

import (
	"context"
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

func TestMonographCraft_StaticFontHeaders_UT_STATIC_01(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "studio.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng, err := engine.NewBookEngine(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090")
	if err != nil {
		t.Fatalf("NewBookEngine: %v", err)
	}
	handler := server.NewHTTPHandler(eng, server.HTTPHandlerOptions{})

	fonts := []string{
		"/static/vendor/fonts/literata-normal.woff2",
		"/static/vendor/fonts/literata-italic.woff2",
		"/static/vendor/fonts/source-sans-3-normal.woff2",
		"/static/vendor/fonts/pretendard-regular.woff2",
		"/static/vendor/fonts/pretendard-semibold.woff2",
		"/static/vendor/fonts/pretendard-bold.woff2",
		"/static/vendor/fonts/jetbrains-mono-normal.woff2",
		"/static/vendor/fonts/jetbrains-mono-italic.woff2",
	}
	for _, p := range fonts {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: expected 200, got %d", p, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "font/woff2" {
			t.Errorf("GET %s: expected Content-Type font/woff2, got %q", p, ct)
		}
		if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") || !strings.Contains(cc, "31536000") {
			t.Errorf("GET %s: expected immutable 1y Cache-Control, got %q", p, cc)
		}
		if rec.Body.Len() < 10_000 {
			t.Errorf("GET %s: unexpectedly tiny font payload (%d bytes)", p, rec.Body.Len())
		}
	}

	// Verify removed Noto Serif KR fonts are no longer served
	for _, removed := range []string{
		"/static/vendor/fonts/noto-serif-kr-regular.woff2",
		"/static/vendor/fonts/noto-serif-kr-bold.woff2",
	} {
		req := httptest.NewRequest(http.MethodGet, removed, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: expected 404 after removal, got %d", removed, rec.Code)
		}
	}
}

func TestMonographCraft_FullMCPPipeline_IT_PIPELINE_01(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "studio.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	alice, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID:          "alice",
		DisplayName: "Alice Chen",
		Email:       "alice@example.com",
	})
	if err != nil {
		t.Fatalf("UpsertAuthor: %v", err)
	}

	eng, err := engine.NewBookEngine(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090")
	if err != nil {
		t.Fatalf("NewBookEngine: %v", err)
	}
	ts := httptest.NewServer(server.NewHTTPHandler(eng, server.HTTPHandlerOptions{}))
	t.Cleanup(ts.Close)

	client := mcp.NewClient(&mcp.Implementation{Name: "pipeline-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: ts.URL + "/u/" + alice.AuthIdentifier() + "/mcp",
	}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	richBody := `# Chapter 1: Pipeline Craft Verification

> [!WARNING]
> Always verify quarterly valuation haircuts before settlement.

한국어와 영문이 혼합된 문장에서도 자연스러운 줄바꿈이 유지되어야 합니다.

| Scenario | Gross NAV | Target Metric |
| :--- | ---: | :--- |
| Base Case | $1.5B | \(\text{IRR} \ge 14\%\) |

` + "```go" + `
package settlement

func NetProceeds(gross, fee int64) int64 {
	return gross - fee
}
` + "```" + `

` + "```mermaid" + `
flowchart LR
    subgraph Custody["Qualified Custodian<br/>Settlement Rail"]
        Cash["Wire In"] --> Vault["Omnibus Account"]
    end
` + "```" + `

> **[TODO · Alice Chen · 2026-11-29]:** Confirm T+1 custody cut-off window for APAC wires.
`

	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "patch_chapter",
		Arguments: map[string]any{
			"slug":           "01-system-architecture",
			"old_text":       "*",
			"new_text":       richBody,
			"commit_message": "Add alerts, Chroma Go block, GFM table, Mermaid subgraph, and Korean text",
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("MCP patch_chapter failed: err=%v res=%+v", err, res)
	}

	// 1. Raw .md and /llms-full.txt stay byte-exact with zero HTML wrapper pollution
	for _, mdPath := range []string{"/chapters/01-system-architecture.md?raw=exact", "/llms-full.txt"} {
		resp, err := http.Get(ts.URL + mdPath)
		if err != nil {
			t.Fatalf("GET %s: %v", mdPath, err)
		}
		var bodyBuf strings.Builder
		buf := make([]byte, 4096)
		for {
			n, rErr := resp.Body.Read(buf)
			if n > 0 {
				bodyBuf.Write(buf[:n])
			}
			if rErr != nil {
				break
			}
		}
		_ = resp.Body.Close()
		raw := bodyBuf.String()
		if !strings.Contains(raw, "> [!WARNING]") || !strings.Contains(raw, "NetProceeds") {
			t.Errorf("%s missing expected raw markdown content", mdPath)
		}
		if strings.Contains(raw, `class="table-outer"`) || strings.Contains(raw, `class="code-frame"`) || strings.Contains(raw, `class="callout-warning"`) {
			t.Errorf("%s leaked rendered HTML wrappers into raw Markdown", mdPath)
		}
	}

	// 2. OpenCallouts extracts ONLY editorial TODO and ignores GitHub [!WARNING]
	snap := eng.CurrentSnapshot()
	if len(snap.OpenCallouts) != 1 {
		t.Fatalf("expected exactly 1 OpenCallout (TODO only), got %d: %+v", len(snap.OpenCallouts), snap.OpenCallouts)
	}
	if snap.OpenCallouts[0].Kind != "TODO" || !strings.Contains(snap.OpenCallouts[0].Excerpt, "APAC wires") {
		t.Errorf("unexpected OpenCallout entry: %+v", snap.OpenCallouts[0])
	}

	// 3. FTS5 search indexes words inside alert, table, and code block
	for _, query := range []string{"haircuts", "NetProceeds", "Omnibus"} {
		searchOut, err := eng.SearchBook(ctx, &engine.SearchBookInput{Query: query})
		if err != nil || len(searchOut.Matches) == 0 {
			t.Errorf("expected FTS5 hit for %q, got err=%v matches=%d", query, err, len(searchOut.Matches))
		}
	}

	// 4. Both /chapters/01-system-architecture and /print render new wrappers cleanly
	for _, route := range []string{"/chapters/01-system-architecture", "/print"} {
		resp, err := http.Get(ts.URL + route)
		if err != nil {
			t.Fatalf("GET %s: %v", route, err)
		}
		var b strings.Builder
		buf := make([]byte, 4096)
		for {
			n, rErr := resp.Body.Read(buf)
			if n > 0 {
				b.Write(buf[:n])
			}
			if rErr != nil {
				break
			}
		}
		_ = resp.Body.Close()
		htmlStr := b.String()
		for _, want := range []string{
			`class="callout callout-warning"`,
			`class="table-outer"`,
			`class="code-frame"`,
			`class="mermaid-container"`,
			`NetProceeds`,
		} {
			if !strings.Contains(htmlStr, want) {
				t.Errorf("GET %s missing %q", route, want)
			}
		}
	}
}

func TestMonographCraft_URLPrefixStripAndCSP_IT_PREFIX_01(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "studio.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng, err := engine.NewBookEngine(filepath.Join(tmp, "repo"), st, "https://docs.example.com")
	if err != nil {
		t.Fatalf("NewBookEngine: %v", err)
	}
	handler := server.NewHTTPHandler(eng, server.HTTPHandlerOptions{
		URLPrefixStrip: "/proxy/book",
	})

	// Stripped chapter path serves HTML with strict default CSP (no relaxed script/connect/font origins)
	req := httptest.NewRequest(http.MethodGet, "/proxy/book/chapters/01-system-architecture", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for stripped chapter route, got %d", rec.Code)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); csp != server.DefaultContentSecurityPolicy {
		t.Errorf("unexpected CSP on stripped chapter route: %q", csp)
	}
	if !strings.Contains(rec.Body.String(), `class="chapter-container has-prose-grid"`) {
		t.Errorf("expected chapter breakout grid markup on stripped route")
	}

	// Embedded webfont still serves cleanly under /static/vendor/fonts/
	fReq := httptest.NewRequest(http.MethodGet, "/static/vendor/fonts/literata-normal.woff2", nil)
	fRec := httptest.NewRecorder()
	handler.ServeHTTP(fRec, fReq)
	if fRec.Code != http.StatusOK || fRec.Header().Get("Content-Type") != "font/woff2" {
		t.Fatalf("expected 200 font/woff2 for embedded font, got %d %q", fRec.Code, fRec.Header().Get("Content-Type"))
	}
}
