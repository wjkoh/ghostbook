package server_test

import (
	"context"
	"errors"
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

func TestValidateMarkdownBinaryEmbedsDelta_Matrix(t *testing.T) {
	rejectCases := []struct {
		name string
		md   string
	}{
		{"md_image_base64_png", "Here is the chart:\n![Yield](data:image/png;base64,iVBORw0KGgo=)\n"},
		{"md_link_base64_pdf", "Read [Deck](data:application/pdf;base64,JVBERi0xLjQK)\n"},
		{"md_file_url", "![Slide](file:///tmp/slide3.png)\n"},
		{"md_macos_users_path", "![Deck](/Users/alice/Desktop/chart.png)\n"},
		{"md_macos_path_with_spaces", "![Deck](</Users/alice/My Deck/slide 1.png>)\n"},
		{"md_windows_path", `![Deck](C:\Users\bob\slide.png)` + "\n"},
		{"md_relative_png_image", "![Slide 3](slide3.png)\n"},
		{"md_relative_pdf_link", "See [Pitch Deck](./truebridge-deck.pdf)\n"},
		{"md_ref_link_relative_webp", "[chart]: ./assets/chart.webp\n"},
		{"html_img_base64", `<img src="data:image/png;base64,AAAA" alt="chart">` + "\n"},
		{"html_img_local_path", `<img src="/Users/alice/slide.png">` + "\n"},
		{"html_anchor_relative_pdf", `<a href="deck.pdf">Download</a>` + "\n"},
	}

	for _, tc := range rejectCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			err := engine.ValidateMarkdownBinaryEmbedsDelta("01-system-architecture", "", tc.md)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if !errors.Is(err, engine.ErrInvalidArgument) {
				t.Fatalf("expected ErrInvalidArgument wrapping for %s, got %v", tc.name, err)
			}
			msg := err.Error()
			if !strings.Contains(msg, "fenced mermaid") || !strings.Contains(msg, "fenced svg") || !strings.Contains(msg, "https://") {
				t.Fatalf("expected actionable reconstruction guide in error, got: %s", msg)
			}
		})
	}

	allowCases := []struct {
		name string
		slug string
		prev string
		next string
	}{
		{"external_https_pdf", "01-system-architecture", "", "Read [First Citizens Report](https://example.com/report.pdf)\n"},
		{"external_http_png", "01-system-architecture", "", "![Diagram](http://example.com/diagram.png)\n"},
		{"static_demo_asset", "01-system-architecture", "", "![Demo](/static/demo/studio.png)\n"},
		{"internal_chapter_md_link", "01-system-architecture", "", "See [Agent Workflow](02-agent-workflow.md) and [Section](#sec-1)\n"},
		{"inline_code_span_example", "01-system-architecture", "", "Never embed `![x](data:image/png;base64,...)` or ``/Users/alice/deck.pdf`` in Markdown.\n"},
		{"fenced_code_block_example", "01-system-architecture", "", "```markdown\n![Bad](data:image/png;base64,AAAA)\n<img src=\"/tmp/foo.png\">\n```\n"},
		{"meta_slug_style_guide", "STYLE_GUIDE", "", "Do not embed ![x](data:image/png;base64,AAAA) or [y](deck.pdf).\n"},
		{"legacy_link_untouched_delta", "01-system-architecture", "# Ch 1\n\nLegacy ![old](legacy.png)\n\nOld text.\n", "# Ch 1\n\nLegacy ![old](legacy.png)\n\nUpdated clean text.\n"},
		{"patch_inside_existing_fence", "01-system-architecture", "```markdown\nold line\n```\n", "```markdown\n![example](slide1.png)\n```\n"},
	}

	for _, tc := range allowCases {
		t.Run("allow_"+tc.name, func(t *testing.T) {
			if err := engine.ValidateMarkdownBinaryEmbedsDelta(tc.slug, tc.prev, tc.next); err != nil {
				t.Fatalf("expected nil error for %s, got: %v", tc.name, err)
			}
		})
	}
}

func TestLintChapterMarkdown_WarnsOver15KiBSVG(t *testing.T) {
	padding := strings.Repeat(`<rect x="0" y="0" width="1" height="1"/>`, 420) // > 16 KiB, < 128 KiB
	md := "# Chapter 1\n\n```svg\n<svg viewBox=\"0 0 100 100\" xmlns=\"http://www.w3.org/2000/svg\"><title>Big Chart</title><desc>Test</desc>" + padding + "</svg>\n```\n"
	warnings := engine.LintChapterMarkdown("01-system-architecture", md)
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "exceeds 15 KiB lean-context target") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected 15 KiB SVG soft warning, got warnings: %v", warnings)
	}
}

func TestMCP_PDFGuidanceAndRejectionPassthrough(t *testing.T) {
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

	connectClient := func(t *testing.T) (*mcp.ClientSession, func()) {
		t.Helper()
		srv := server.NewMCPServer(eng)
		t1, t2 := mcp.NewInMemoryTransports()
		srvSession, err := srv.Connect(ctx, t1, nil)
		if err != nil {
			t.Fatalf("srv.Connect: %v", err)
		}
		client := mcp.NewClient(&mcp.Implementation{Name: "pdf-test-client", Version: "1.0"}, nil)
		cSession, err := client.Connect(ctx, t2, nil)
		if err != nil {
			_ = srvSession.Close()
			t.Fatalf("client.Connect: %v", err)
		}
		return cSession, func() {
			_ = cSession.Close()
			_ = srvSession.Close()
		}
	}

	// 1. Default STYLE_GUIDE includes PDF reconstruction rule without duplicating fallback header
	cSession, cleanup := connectClient(t)
	defer cleanup()
	defaultInstr := cSession.InitializeResult().Instructions
	if !strings.Contains(defaultInstr, "PDF, Slide Deck, and Image Reconstruction") {
		t.Fatalf("expected default STYLE_GUIDE instructions to include PDF reconstruction rule")
	}
	if strings.Contains(defaultInstr, "## PDF, Slide Deck, and Image Reconstruction") {
		t.Fatalf("expected no duplicate fallback PDF section when STYLE_GUIDE already includes it")
	}

	// 2. Tool descriptions for create_chapter and patch_chapter both carry the upload-PDF trigger
	toolsRes, err := cSession.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	checked := map[string]bool{}
	for _, tool := range toolsRes.Tools {
		if tool.Name == "create_chapter" || tool.Name == "patch_chapter" {
			checked[tool.Name] = true
			if !strings.Contains(tool.Description, "upload a PDF") {
				t.Fatalf("expected %s description to include 'upload a PDF', got: %s", tool.Name, tool.Description)
			}
		}
	}
	if !checked["create_chapter"] || !checked["patch_chapter"] {
		t.Fatalf("expected both create_chapter and patch_chapter tools, got %v", checked)
	}

	// 3. MCP create_chapter with base64 PNG must return the full recovery guide (NOT "internal server error")
	badCreateRes, badCreateErr := cSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "create_chapter",
		Arguments: map[string]any{
			"slug":             "99-bad-pdf",
			"title":            "Bad PDF Dump",
			"initial_markdown": "# Bad PDF Dump\n\n![Slide 1](data:image/png;base64,iVBORw0KGgo=)\n",
			"author_name":      "alice",
		},
	})
	errText := ""
	if badCreateErr != nil {
		errText = badCreateErr.Error()
	} else if badCreateRes != nil && badCreateRes.IsError {
		for _, c := range badCreateRes.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				errText += tc.Text
			}
		}
	}
	if errText == "" {
		t.Fatalf("expected create_chapter with base64 image to fail, but it succeeded")
	}
	if strings.Contains(errText, "internal server error") {
		t.Fatalf("MCP masked ErrInvalidArgument recovery guide as internal server error: %s", errText)
	}
	if !strings.Contains(errText, "fenced mermaid") || !strings.Contains(errText, "fenced svg") {
		t.Fatalf("expected full reconstruction recovery guide in MCP error, got: %s", errText)
	}

	// Verify rejected chapter was NOT created in Git
	if _, readErr := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: "99-bad-pdf"}); readErr == nil {
		t.Fatalf("expected rejected chapter 99-bad-pdf not to exist")
	}

	// 4. MCP patch_chapter with raw HTML local path fails with guide, then clean retry succeeds
	badPatchRes, badPatchErr := cSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "patch_chapter",
		Arguments: map[string]any{
			"slug":           "01-system-architecture",
			"old_text":       "## 2. Search & Indexing",
			"new_text":       "## 2. Search & Indexing\n\n<img src=\"/Users/alice/slide4.png\" />\n",
			"commit_message": "Attempt local HTML image embed",
			"author_name":    "alice",
		},
	})
	patchErrText := ""
	if badPatchErr != nil {
		patchErrText = badPatchErr.Error()
	} else if badPatchRes != nil && badPatchRes.IsError {
		for _, c := range badPatchRes.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				patchErrText += tc.Text
			}
		}
	}
	if !strings.Contains(patchErrText, "/Users/alice/slide4.png") || !strings.Contains(patchErrText, "Ghostbook is text-native") {
		t.Fatalf("expected MCP patch_chapter rejection with offending token and guide, got: %s", patchErrText)
	}

	okPatchRes, okPatchErr := cSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "patch_chapter",
		Arguments: map[string]any{
			"slug":           "01-system-architecture",
			"old_text":       "## 2. Search & Indexing",
			"new_text":       "## 2. Search & Indexing\n\n| Metric | Value |\n| :--- | :--- |\n| PDF Format | Reconstructed Markdown |\n",
			"commit_message": "Reconstruct PDF summary as Markdown table",
			"author_name":    "alice",
		},
	})
	if okPatchErr != nil || (okPatchRes != nil && okPatchRes.IsError) {
		t.Fatalf("expected clean retry patch_chapter to succeed, err=%v res=%+v", okPatchErr, okPatchRes)
	}

	// 5. Custom STYLE_GUIDE omitting PDF wording auto-appends fallback PDF reconstruction section
	if _, err := eng.PatchChapter(engine.WithAuthor(ctx, alice), &engine.PatchChapterInput{
		Slug:          "STYLE_GUIDE",
		OldText:       "*",
		NewText:       "# Custom Guide\n\nUse fenced `svg` for diagrams.\n",
		CommitMessage: "Custom style guide with SVG only",
	}); err != nil {
		t.Fatalf("patch STYLE_GUIDE: %v", err)
	}
	cSession2, cleanup2 := connectClient(t)
	defer cleanup2()
	customInstr := cSession2.InitializeResult().Instructions
	if !strings.Contains(customInstr, "## PDF, Slide Deck, and Image Reconstruction") {
		t.Fatalf("expected fallback PDF section for custom STYLE_GUIDE, got:\n%s", customInstr)
	}

	// 6. Verify HTTP /guide, /guide.md, and /openapi.json expose the new guidance
	handler := server.NewHTTPHandler(eng, server.HTTPHandlerOptions{})
	ts := httptest.NewServer(handler)
	defer ts.Close()

	for _, check := range []struct {
		path   string
		needle string
	}{
		{"/guide", "Reconstruct this attached PDF or slide deck"},
		{"/guide.md", "## 5. Adding PDFs, Slide Decks & Screenshots"},
		{"/openapi.json", "upload a PDF, slide deck, or image"},
	} {
		resp, err := http.Get(ts.URL + check.path)
		if err != nil {
			t.Fatalf("GET %s: %v", check.path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), check.needle) {
			t.Fatalf("GET %s status=%d missing %q", check.path, resp.StatusCode, check.needle)
		}
	}
}
