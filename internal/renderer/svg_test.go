package renderer_test

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wjkoh/ghostbook/internal/renderer"
)

func TestSanitizeSVG_ValidFigureAndMetadata(t *testing.T) {
	raw := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 200" width="400" height="200" role="img" aria-label="Fallback Aria">
  <title>Quarterly Throughput</title>
  <desc>Bar chart comparing Q1 and Q2 write throughput.</desc>
  <defs>
    <marker id="arr" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto">
      <path d="M 0 0 L 10 5 L 0 10 z" fill="#2c4f8a"/>
    </marker>
    <linearGradient id="barGrad" x1="0" y1="0" x2="1" y2="0">
      <stop offset="0%" stop-color="#2c4f8a"/>
      <stop offset="100%" stop-color="#4672b4"/>
    </linearGradient>
  </defs>
  <rect x="20" y="30" width="120" height="24" rx="4" fill="url(#barGrad)" style="opacity: 0.95"/>
  <line x1="20" y1="90" x2="180" y2="90" stroke="#333" stroke-width="1.5" marker-end="url(#arr)"/>
  <use href="#barGrad"/>
  <text x="20" y="130" font-size="13" fill="#1a1a1a">Q1: 12.4k ops/s</text>
</svg>`

	fig, err := renderer.SanitizeSVG(raw)
	if err != nil {
		t.Fatalf("SanitizeSVG failed on valid SVG: %v", err)
	}
	if fig.Title != "Quarterly Throughput" {
		t.Fatalf("expected Title 'Quarterly Throughput', got %q", fig.Title)
	}
	if fig.Description != "Bar chart comparing Q1 and Q2 write throughput." {
		t.Fatalf("unexpected Description: %q", fig.Description)
	}
	if fig.AltText != "Quarterly Throughput" {
		t.Fatalf("expected AltText to prefer <title>, got %q", fig.AltText)
	}
	if !fig.HasViewBox {
		t.Fatalf("expected HasViewBox=true")
	}
	if len(fig.Stripped) != 0 {
		t.Fatalf("expected zero stripped items on clean SVG, got %v", fig.Stripped)
	}
	for _, want := range []string{
		`xmlns="http://www.w3.org/2000/svg"`,
		`viewBox="0 0 400 200"`,
		`<linearGradient`,
		`fill="url(#barGrad)"`,
		`marker-end="url(#arr)"`,
		`href="#barGrad"`,
		`Q1: 12.4k ops/s`,
	} {
		if !strings.Contains(fig.SanitizedSVG, want) {
			t.Fatalf("expected sanitized SVG to contain %q, got:\n%s", want, fig.SanitizedSVG)
		}
	}
}

func TestSanitizeSVG_StripsDangerousElementsAndAttributes(t *testing.T) {
	raw := `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 300 120" onload="alert(1)">
  <title>Untrusted Diagram</title>
  <script>alert('xss')</script>
  <foreignObject width="100" height="50"><body xmlns="http://www.w3.org/1999/xhtml"><img src="https://evil.example/px"/></body></foreignObject>
  <image href="https://evil.example/leak.png" width="50" height="50"/>
  <a href="javascript:alert(2)"><text x="10" y="20">Link</text></a>
  <use xlink:href="https://evil.example/sprite.svg#x"/>
  <rect x="10" y="10" width="80" height="40" fill="url(https://evil.example/grad#g)" onclick="evil()" style="fill:#2c4f8a; background-image:url(https://evil.example/bg)"/>
  <text x="15" y="80" font-size="12" fill="#111111">Safe Label</text>
</svg>`

	fig, err := renderer.SanitizeSVG(raw)
	if err != nil {
		t.Fatalf("SanitizeSVG unexpectedly errored instead of stripping: %v", err)
	}
	if len(fig.Stripped) == 0 {
		t.Fatalf("expected non-empty Stripped diagnostics")
	}
	for _, forbidden := range []string{
		"<script",
		"alert(",
		"onload",
		"onclick",
		"foreignObject",
		"evil.example",
		"javascript:",
		"<image",
		"background-image",
	} {
		if strings.Contains(strings.ToLower(fig.SanitizedSVG), strings.ToLower(forbidden)) {
			t.Fatalf("sanitized SVG leaked forbidden token %q:\n%s", forbidden, fig.SanitizedSVG)
		}
	}
	if !strings.Contains(fig.SanitizedSVG, "Safe Label") || !strings.Contains(fig.SanitizedSVG, "fill: #2c4f8a") {
		t.Fatalf("expected safe elements/styles to survive sanitization:\n%s", fig.SanitizedSVG)
	}
}

func TestSanitizeSVG_RejectsInvalidAndOversizedInputs(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"empty", "   "},
		{"non-svg root", `<div><svg viewBox="0 0 10 10"></svg></div>`},
		{"doctype XXE", `<!DOCTYPE svg [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><svg viewBox="0 0 10 10"><text>&xxe;</text></svg>`},
		{"malformed xml", `<svg viewBox="0 0 10 10"><rect x="0"></svg>`},
		{"oversized", `<svg viewBox="0 0 10 10"><desc>` + strings.Repeat("a", renderer.MaxSVGBytes+64) + `</desc></svg>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := renderer.SanitizeSVG(tc.raw); err == nil {
				t.Fatalf("expected SanitizeSVG to reject %s", tc.name)
			}
		})
	}
}

func TestRenderMarkdownToHTML_FencedSVGBlocksAndRawEscapeHatch(t *testing.T) {
	md := "# Visuals\n\n" +
		"```svg\n" +
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 240 80"><title>Signal Flow</title><rect x="0" y="0" width="240" height="80" fill="#ffffff"/><script>alert(1)</script></svg>` + "\n" +
		"```\n\n" +
		"```svg raw\n" +
		`<svg viewBox="0 0 10 10"><rect width="10" height="10"/></svg>` + "\n" +
		"```\n\n" +
		"```svg\n" +
		`<div>not an svg</div>` + "\n" +
		"```\n"

	htmlOut, _, _, _, err := renderer.RenderMarkdownToHTML(md)
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML: %v", err)
	}
	s := string(htmlOut)

	// 1. Valid fenced svg renders as figure with base64 data URI img (script stripped)
	if !strings.Contains(s, `<figure class="svg-figure" data-svg-index="1"><img class="svg-figure-img" src="data:image/svg+xml;base64,`) {
		t.Fatalf("expected rendered .svg-figure with data URI img, got:\n%s", s)
	}
	if !strings.Contains(s, `alt="Signal Flow"`) {
		t.Fatalf("expected alt attribute from SVG <title>, got:\n%s", s)
	}
	// Decode the embedded base64 payload and confirm <script> was stripped
	const prefix = `src="data:image/svg+xml;base64,`
	start := strings.Index(s, prefix)
	if start < 0 {
		t.Fatalf("missing base64 prefix")
	}
	rest := s[start+len(prefix):]
	end := strings.IndexByte(rest, '"')
	decoded, err := base64.StdEncoding.DecodeString(rest[:end])
	if err != nil {
		t.Fatalf("decode embedded svg base64: %v", err)
	}
	if strings.Contains(string(decoded), "<script") || strings.Contains(string(decoded), "alert(") {
		t.Fatalf("embedded SVG data URI leaked script: %s", string(decoded))
	}

	// 2. ```svg raw remains a syntax-highlighted code frame
	if !strings.Contains(s, `<div class="code-frame"><div class="code-header"><span class="code-lang">svg</span>`) {
		t.Fatalf("expected ```svg raw to stay a syntax-highlighted code frame, got:\n%s", s)
	}

	// 3. Invalid ```svg fails closed into a caution callout
	if !strings.Contains(s, `class="callout callout-caution svg-figure-error"`) {
		t.Fatalf("expected invalid SVG block to render fail-closed .svg-figure-error callout, got:\n%s", s)
	}

	// 4. ExtractSVGFigures returns the 2 renderable fenced svg blocks (excluding ```svg raw)
	figs := renderer.ExtractSVGFigures(md)
	if len(figs) != 2 {
		t.Fatalf("expected 2 extracted SVG figures (excluding svg raw), got %d", len(figs))
	}
}

func TestRenderMarkdownToHTML_SVGSlideVariantAndRawPrecedence(t *testing.T) {
	md := "# Executive Deck\n\n" +
		"```svg slide\n" +
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 960 540" width="960" height="540"><title>Slide One</title><desc>Overview</desc><rect width="960" height="540" fill="#ffffff"/></svg>` + "\n" +
		"```\n\n" +
		"```SVG   SLIDE\n" +
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 960 540" width="960" height="540"><title>Slide Two</title><rect width="960" height="540" fill="#ffffff"/></svg>` + "\n" +
		"```\n\n" +
		"```svg slide raw\n" +
		`<svg viewBox="0 0 10 10"><rect width="10" height="10"/></svg>` + "\n" +
		"```\n\n" +
		"```svg slide\n" +
		`<div>bad slide</div>` + "\n" +
		"```\n"

	htmlOut, _, _, _, err := renderer.RenderMarkdownToHTML(md)
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML: %v", err)
	}
	s := string(htmlOut)

	if !strings.Contains(s, `<figure class="svg-figure svg-figure-slide" data-svg-index="1" data-svg-variant="slide" data-svg-title="Slide One" data-svg-print-ref="Slide 1 of 2 · Slide One — printed on landscape page 1"><img class="svg-figure-img" src="data:image/svg+xml;base64,`) {
		t.Fatalf("expected first svg slide figure with slide class, variant, title, and print-ref attributes, got:\n%s", s)
	}
	if !strings.Contains(s, `<figure class="svg-figure svg-figure-slide" data-svg-index="2" data-svg-variant="slide" data-svg-title="Slide Two" data-svg-print-ref="Slide 2 of 2 · Slide Two — printed on landscape page 2"><img class="svg-figure-img" src="data:image/svg+xml;base64,`) {
		t.Fatalf("expected case-insensitive SVG SLIDE figure at index 2 with exact 2-of-2 print-ref (ignoring malformed slide), got:\n%s", s)
	}
	if !strings.Contains(s, `<div class="code-frame"><div class="code-header"><span class="code-lang">svg</span>`) {
		t.Fatalf("expected ```svg slide raw to stay a syntax-highlighted code frame, got:\n%s", s)
	}
	if !strings.Contains(s, `class="callout callout-caution svg-figure-error"`) {
		t.Fatalf("expected malformed svg slide block to fail closed into .svg-figure-error, got:\n%s", s)
	}
	figs := renderer.ExtractSVGFigures(md)
	if len(figs) != 3 {
		t.Fatalf("expected 3 extracted renderable SVG figures (excluding svg slide raw), got %d", len(figs))
	}

	// Verify ChapterView.HasSlides and PrintSlides extract only the 2 valid sanitized slides
	slideCh := &renderer.ChapterView{Slug: "deck", Title: "Executive Deck", RenderedHTML: htmlOut}
	if !slideCh.HasSlides() {
		t.Fatalf("expected HasSlides=true for slide chapter")
	}
	printSlides := slideCh.PrintSlides()
	if len(printSlides) != 2 {
		t.Fatalf("expected 2 valid PrintSlides (ignoring malformed slide and raw block), got %d", len(printSlides))
	}
	for i, ps := range printSlides {
		if ps.Order != i+1 || !strings.HasPrefix(string(ps.DataURI), "data:image/svg+xml;base64,") {
			t.Fatalf("unexpected PrintSlides[%d]: order=%d uri=%q", i, ps.Order, ps.DataURI)
		}
	}

	// Regular SVG figure (non-slide) and untitled single slide behavior
	regularHTML, _, _, _, err := renderer.RenderMarkdownToHTML("# Diagram\n\n```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 100 50\"><rect width=\"100\" height=\"50\"/></svg>\n```\n")
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML regular svg: %v", err)
	}
	regularCh := &renderer.ChapterView{Slug: "diag", Title: "Diagram", RenderedHTML: regularHTML}
	if regularCh.HasSlides() || len(regularCh.PrintSlides()) != 0 {
		t.Fatalf("expected HasSlides=false and 0 PrintSlides for non-slide SVG chapter")
	}

	untitledSlideHTML, _, _, _, err := renderer.RenderMarkdownToHTML("# One Pager\n\n```svg slide\n<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 960 540\"><rect width=\"960\" height=\"540\"/></svg>\n```\n")
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML untitled slide: %v", err)
	}
	if !strings.Contains(string(untitledSlideHTML), `data-svg-print-ref="Slide 1 — printed on landscape page 1"`) {
		t.Fatalf("expected single untitled slide print-ref, got:\n%s", untitledSlideHTML)
	}
}

func TestRendererHardening_SVGBillionLaughsCSSEscapesMarkdownASTAndStaticHandler(t *testing.T) {
	// 1. Nested <use> billion-laughs expansion must be rejected
	billionLaughs := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
  <defs>
    <g id="g0"><rect width="10" height="10"/></g>
    <g id="g1"><use href="#g0"/><use href="#g0"/></g>
  </defs>
  <use href="#g1"/>
</svg>`
	if _, err := renderer.SanitizeSVG(billionLaughs); err == nil || !strings.Contains(err.Error(), "nested or cyclic <use>") {
		t.Fatalf("expected nested <use> billion-laughs SVG to be rejected, got err=%v", err)
	}

	// 2. Excessive nesting depth (> 32) must be rejected
	deep := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">` + strings.Repeat("<g>", 40) + `<rect width="1" height="1"/>` + strings.Repeat("</g>", 40) + `</svg>`
	if _, err := renderer.SanitizeSVG(deep); err == nil || !strings.Contains(err.Error(), "nesting exceeds maximum depth") {
		t.Fatalf("expected deep SVG nesting to be rejected, got err=%v", err)
	}

	// 3. CSS backslash escapes and CSS comments in style/fill must be stripped
	cssBypass := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
  <title>Escape Check</title>
  <rect x="0" y="0" width="50" height="50" fill="url/**/(https://evil.example/#x)" style="fill: u\72 l(https://evil.example/y)"/>
</svg>`
	fig, err := renderer.SanitizeSVG(cssBypass)
	if err != nil {
		t.Fatalf("unexpected error sanitizing CSS escape SVG: %v", err)
	}
	if strings.Contains(fig.SanitizedSVG, "evil.example") || len(fig.Stripped) == 0 {
		t.Fatalf("expected CSS escape/comment bypass to be stripped, got stripped=%v svg:\n%s", fig.Stripped, fig.SanitizedSVG)
	}

	// 4. ParseSummaryMarkdown handles standard 4-space nested lists without skipping depth 1
	summary4Space := "# Summary\n\n# Part I\n- [Chapter 1](01-ch.md)\n    - [Section 1A](01a-sub.md)\n        - [Topic 1A.1](01a-deep.md)\n"
	entries := renderer.ParseSummaryMarkdown(summary4Space)
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(entries))
	}
	if entries[1].Depth != 1 || entries[1].ParentSlug != "01-ch" || entries[2].Depth != 2 || entries[2].ParentSlug != "01a-sub" {
		t.Fatalf("expected contiguous 4-space depths & ParentSlugs, got %+v", entries)
	}

	// 5. extractHeadingsFromAST strips inline Markdown formatting from Title and Headings
	_, title, headings, _, err := renderer.RenderMarkdownToHTML("# **Bold** `Code` [Linked](https://example.com) Title\n\n$$$$ \n\nParagraph stays intact.\n")
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML: %v", err)
	}
	if title != "Bold Code Linked Title" || len(headings) != 1 || headings[0] != "Bold Code Linked Title" {
		t.Fatalf("expected clean plain-text heading without Markdown syntax, got title=%q headings=%v", title, headings)
	}

	// 6. Empty $$$$ must not swallow subsequent paragraphs
	htmlOut, _, _, _, err := renderer.RenderMarkdownToHTML("# Math\n\n$$$$\n\nAfter empty math.\n")
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML empty math: %v", err)
	}
	if !strings.Contains(string(htmlOut), "<p>After empty math.</p>") {
		t.Fatalf("empty $$$$ swallowed following paragraph:\n%s", string(htmlOut))
	}

	// 7. StaticAssetsHandler blocks directory listings and never sets immutable Cache-Control on 404s
	h := renderer.StaticAssetsHandler()
	for _, p := range []string{"/vendor/", "/vendor/does-not-exist.js"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, p, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for %s, got %d", p, rec.Code)
		}
		if strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
			t.Fatalf("404 response for %s must not carry immutable Cache-Control: %q", p, rec.Header().Get("Cache-Control"))
		}
	}
}
