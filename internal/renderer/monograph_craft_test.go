package renderer_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wjkoh/ghostbook/internal/renderer"
	"golang.org/x/net/html"
)

func TestMonographCraft_VendorChecksumsBidirectional_UT_VENDOR_01(t *testing.T) {
	manifestPath := filepath.Join("..", "..", "VENDOR_CHECKSUMS.sha256")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read VENDOR_CHECKSUMS.sha256: %v", err)
	}

	manifest := make(map[string]string)
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) != 2 {
			t.Fatalf("malformed checksum line: %q", line)
		}
		digest, relPath := fields[0], fields[1]
		if !strings.HasPrefix(relPath, "internal/renderer/assets/vendor/") {
			t.Fatalf("unexpected non-vendor path in manifest: %q", relPath)
		}
		assetRel := strings.TrimPrefix(relPath, "internal/renderer/assets/")
		manifest[assetRel] = digest
	}
	if len(manifest) < 25 {
		t.Fatalf("expected at least 25 vendor entries in VENDOR_CHECKSUMS.sha256, got %d", len(manifest))
	}

	assets := renderer.EmbeddedAssetsFS()
	embedded := make(map[string]bool)
	err = fs.WalkDir(assets, "vendor", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		embedded[p] = true
		expectedDigest, ok := manifest[p]
		if !ok {
			t.Errorf("embedded vendor asset %q is missing from VENDOR_CHECKSUMS.sha256", p)
			return nil
		}
		data, rErr := fs.ReadFile(assets, p)
		if rErr != nil {
			t.Errorf("read embedded %q: %v", p, rErr)
			return nil
		}
		sum := sha256.Sum256(data)
		actual := hex.EncodeToString(sum[:])
		if actual != expectedDigest {
			t.Errorf("checksum mismatch for %q: expected %s, got %s", p, expectedDigest, actual)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk embedded vendor dir: %v", err)
	}

	for manifestRel := range manifest {
		if !embedded[manifestRel] {
			t.Errorf("manifest entry %q does not exist in embedded assets", manifestRel)
		}
	}
}

func TestMonographCraft_TableOuterAndCodeFramesAndChroma_UT_TABLE_01_CODE_01(t *testing.T) {
	md := `# Chapter: Tables & Code

| Metric | Value | Notes |
| :--- | ---: | :--- |
| Gross IRR | $1.5B | Target \(\alpha > 0\) |

` + "```go" + `
package demo

func Add(a, b int) int {
	return a + b
}
` + "```" + `

` + "```json" + `
{"status": "ok", "count": 42}
` + "```" + `

` + "```sql" + `
SELECT slug, title FROM chapters WHERE rev > 1;
` + "```" + `

` + "```" + `
plain untagged block <raw> & text
` + "```" + `

` + "```mermaid" + `
flowchart LR
    subgraph Top["Layer One<br/>Subhead"]
        A[Start] --> B[End]
    end
` + "```" + `
`
	htmlOut, _, _, _, err := renderer.RenderMarkdownToHTML(md)
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML: %v", err)
	}
	s := string(htmlOut)

	// UT-TABLE-01: outer wrapper around GFM table
	if !strings.Contains(s, `<div class="table-outer"><table>`) || !strings.Contains(s, `</table></div>`) {
		t.Fatalf("expected div.table-outer wrapping GFM table, got:\n%s", s)
	}

	// UT-CODE-01: Chroma class spans, language headers, copy buttons, plain block, and Mermaid exclusion
	for _, want := range []string{
		`<div class="code-frame"><div class="code-header"><span class="code-lang">go</span><button type="button" class="code-copy-btn" aria-label="Copy code">Copy</button></div>`,
		`<div class="code-frame"><div class="code-header"><span class="code-lang">json</span>`,
		`<div class="code-frame"><div class="code-header"><span class="code-lang">sql</span>`,
		`<span class="kd">func</span>`,
		`<div class="code-frame"><div class="code-header"><span class="code-lang"></span>`,
		`plain untagged block &lt;raw&gt; &amp; text`,
		`<div class="mermaid-container"><pre class="mermaid">`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("expected rendered HTML to contain %q, got:\n%s", want, s)
		}
	}
	if strings.Count(s, `class="code-frame"`) != 4 {
		t.Errorf("expected exactly 4 code frames (excluding Mermaid), got %d", strings.Count(s, `class="code-frame"`))
	}
	if strings.Contains(s, `code-lang">mermaid`) {
		t.Errorf("Mermaid fence must never be syntax-highlighted by Chroma")
	}

	// Huge block (> 64 KB) falls back safely without Chroma backtracking
	huge := "```go\n" + strings.Repeat("var x = 1\n", 8000) + "```\n"
	hugeOut, _, _, _, err := renderer.RenderMarkdownToHTML(huge)
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML huge block: %v", err)
	}
	if !strings.Contains(string(hugeOut), `<pre class="chroma"><code>var x = 1`) {
		t.Fatalf("expected >64KB code block to use escaped fallback pre.chroma")
	}
}

func TestMonographCraft_GitHubAlertsAndXSSSafety_UT_ALERT_01_XSS_01(t *testing.T) {
	md := `# Alerts & Security

> [!NOTE]
> Informational note with **emphasis**.

> [!TIP]
> Helpful tip paragraph.

> [!IMPORTANT]
> Crucial architectural rule.

> [!WARNING]
> Careful with stale locks.

> [!CAUTION]
> Irreversible operation ahead.

> Plain standard blockquote should remain a blockquote.

> **[Comment · Alice Chen · 2026-11-29]:** Editorial inline comment stays untouched.

> **[TODO · Bob Rivera · 2026-11-29]:** Editorial inline todo stays untouched.

> **[Update · 2026-11-29]:** Reconciled Q4 numbers.

> **[Decision · 2026-11-29]:** Lock single-binary architecture.

> **[Question · Carol Park]:** Confirm custody cutoff.

> **[Archived 2026-11-29]:** Superseded draft snapshot.

> [!NOTE] <script>alert("xss1")</script>
> Line with inline script after marker must not trigger alert or leak script.

> [!WARNING]
> Body with <script>alert("xss2")</script> and <img src=x onerror=alert(3)> payload.

` + "```go\"><script>alert('xss3')</script>" + `
fmt.Println("<script>safe</script>")
` + "```" + `

| Col | Payload |
| :--- | :--- |
| 1 | <script>alert("xss4")</script> |
`
	htmlOut, _, _, _, err := renderer.RenderMarkdownToHTML(md)
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML: %v", err)
	}
	s := string(htmlOut)

	for _, want := range []string{
		`<div class="callout callout-note" role="note"><p class="callout-title">Note</p>`,
		`<div class="callout callout-tip" role="note"><p class="callout-title">Tip</p>`,
		`<div class="callout callout-important" role="note"><p class="callout-title">Important</p>`,
		`<div class="callout callout-warning" role="note"><p class="callout-title">Warning</p>`,
		`<div class="callout callout-caution" role="note"><p class="callout-title">Caution</p>`,
		`<blockquote>`,
		`Plain standard blockquote should remain a blockquote.`,
		`<blockquote class="editorial-callout editorial-callout-comment" data-callout="comment" data-callout-date="2026-11-29">`,
		`<blockquote class="editorial-callout editorial-callout-todo" data-callout="todo" data-callout-date="2026-11-29">`,
		`<blockquote class="editorial-callout editorial-callout-update" data-callout="update" data-callout-date="2026-11-29">`,
		`<blockquote class="editorial-callout editorial-callout-decision" data-callout="decision" data-callout-date="2026-11-29">`,
		`<blockquote class="editorial-callout editorial-callout-question" data-callout="question">`,
		`<blockquote class="editorial-callout editorial-callout-archive" data-callout="archive" data-callout-date="2026-11-29">`,
		`<span class="editorial-callout-badge">Comment</span><span class="editorial-callout-author">Alice Chen</span>`,
		`<span class="editorial-callout-badge">TODO</span><span class="editorial-callout-author">Bob Rivera</span>`,
		`<time class="editorial-callout-date" datetime="2026-11-29" title="2026-11-29">Nov 29, 2026</time>`,
		`<div class="editorial-callout-body">`,
		`Editorial inline comment stays untouched.`,
		`Editorial inline todo stays untouched.`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("expected rendered HTML to contain %q", want)
		}
	}

	// Marker text must be stripped from converted alert and editorial callout bodies
	for _, forbiddenMarker := range []string{"> [!TIP]", "[!IMPORTANT]", "[!CAUTION]", "[TODO · Bob Rivera · 2026-11-29]:", "[Comment · Alice Chen · 2026-11-29]:"} {
		if strings.Contains(s, forbiddenMarker) {
			t.Errorf("expected alert marker %q to be stripped from rendered HTML", forbiddenMarker)
		}
	}

	// UT-XSS-01: Zero raw script tags or onerror event handlers anywhere
	lower := strings.ToLower(s)
	if strings.Contains(lower, "<script") || strings.Contains(lower, "onerror=") {
		t.Fatalf("XSS payload leaked unescaped into rendered HTML:\n%s", s)
	}
}

func TestMonographCraft_HTML5StructureAndLandmarksAll10Templates_UT_HTML_01(t *testing.T) {
	chHTML, _, _, _, err := renderer.RenderMarkdownToHTML("# Chapter One\n\nBody paragraph.\n\n| A | B |\n|---|---|\n| 1 | 2 |\n")
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML: %v", err)
	}
	ch := &renderer.ChapterView{
		Slug:           "01-intro",
		Title:          "Chapter One",
		RenderedHTML:   chHTML,
		WordCount:      10,
		LastCommitSHA:  "abc1234",
		RevisionNumber: 2,
		LastAuthor:     "Alice Chen",
		LastUpdatedISO: "2026-11-29T12:00:00Z",
	}
	book := &renderer.RenderedBook{
		BookTitle:          "Atlas Handbook",
		BookKicker:         "Living Book",
		BookLanguage:       "ko",
		HeadCommitSHA:      "abc1234",
		HeadRevisionNumber: 2,
		Chapters:           []*renderer.ChapterView{ch},
		BySlug:             map[string]*renderer.ChapterView{ch.Slug: ch},
	}

	pages := []struct {
		name             string
		requireSkipLink  bool
		requireProseGrid bool
		forbidProseGrid  bool
		render           func() ([]byte, error)
	}{
		{"home.html", true, false, true, func() ([]byte, error) {
			return renderer.RenderHomePage(renderer.HomePageData{Book: book, BaseURL: "https://example.com"})
		}},
		{"chapter.html", true, true, false, func() ([]byte, error) {
			return renderer.RenderChapterPage(renderer.ChapterPageData{Book: book, ActiveChapter: ch, BaseURL: "https://example.com"})
		}},
		{"history.html", true, false, true, func() ([]byte, error) {
			return renderer.RenderChapterHistoryPage(renderer.ChapterHistoryPageData{Book: book, ActiveChapter: ch, BaseURL: "https://example.com"})
		}},
		{"changelog.html", true, false, true, func() ([]byte, error) {
			return renderer.RenderChangelogPage(renderer.ChangelogPageData{Book: book, BaseURL: "https://example.com"})
		}},
		{"activity.html", true, false, true, func() ([]byte, error) {
			return renderer.RenderActivityPage(renderer.ActivityPageData{Book: book, BaseURL: "https://example.com"})
		}},
		{"search.html", true, false, true, func() ([]byte, error) {
			return renderer.RenderSearchPage(renderer.SearchPageData{Book: book, Query: "atlas", BaseURL: "https://example.com"})
		}},
		{"guide.html", true, false, true, func() ([]byte, error) {
			return renderer.RenderGuidePage(renderer.GuidePageData{Book: book, BaseURL: "https://example.com"})
		}},
		{"print.html", false, false, true, func() ([]byte, error) {
			return renderer.RenderPrintPage(renderer.PrintPageData{Book: book, BaseURL: "https://example.com"})
		}},
		{"diagram.html", false, false, true, func() ([]byte, error) {
			return renderer.RenderDiagramPage(renderer.DiagramPageData{Book: book, ActiveChapter: ch, BaseURL: "https://example.com", DiagramIndex: 1, DiagramSource: "flowchart LR\nA-->B"})
		}},
		{"apidocs.html", false, false, true, func() ([]byte, error) {
			return renderer.RenderAPIDocsPageWithSpec(renderer.APIDocsPageData{BaseURL: "https://example.com", BookTitle: book.BookTitle, BookLanguage: book.BookLanguage, SpecVersion: "3.1.0"})
		}},
	}

	for _, tc := range pages {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := tc.render()
			if err != nil {
				t.Fatalf("render %s: %v", tc.name, err)
			}
			doc, err := html.Parse(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("html.Parse %s: %v", tc.name, err)
			}

			seenIDs := make(map[string]int)
			var htmlLang string
			hasSkipLink := false
			hasMainContent := false
			hasProseGrid := false

			var walk func(*html.Node)
			walk = func(n *html.Node) {
				if n.Type == html.ElementNode {
					var idVal, classVal, hrefVal string
					for _, a := range n.Attr {
						switch a.Key {
						case "id":
							idVal = a.Val
						case "class":
							classVal = a.Val
						case "href":
							hrefVal = a.Val
						case "lang":
							if n.Data == "html" {
								htmlLang = a.Val
							}
						}
					}
					if idVal != "" {
						seenIDs[idVal]++
						if idVal == "mainContent" && n.Data == "main" {
							hasMainContent = true
						}
					}
					if n.Data == "a" && strings.Contains(classVal, "skip-link") && hrefVal == "#mainContent" {
						hasSkipLink = true
					}
					if strings.Contains(classVal, "prose-grid") || strings.Contains(classVal, "has-prose-grid") {
						hasProseGrid = true
					}
				}
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					walk(c)
				}
			}
			walk(doc)

			if htmlLang != "ko" {
				t.Errorf("%s: expected <html lang=\"ko\">, got %q", tc.name, htmlLang)
			}
			for id, count := range seenIDs {
				if count > 1 {
					t.Errorf("%s: duplicate HTML id %q (%d occurrences)", tc.name, id, count)
				}
			}
			if tc.requireSkipLink && (!hasSkipLink || !hasMainContent) {
				t.Errorf("%s: expected both .skip-link and main#mainContent (skip=%v main=%v)", tc.name, hasSkipLink, hasMainContent)
			}
			if tc.requireProseGrid && !hasProseGrid {
				t.Errorf("%s: expected opt-in prose-grid classes", tc.name)
			}
			if tc.forbidProseGrid && hasProseGrid {
				t.Errorf("%s: must not activate prose-grid breakout layout", tc.name)
			}
		})
	}
}

func TestMonographCraft_CSSLayersFontsAndPrintRules_UT_CSS_01(t *testing.T) {
	css := renderer.StudioCSS()
	if !strings.HasPrefix(strings.TrimSpace(css), "@layer reset, tokens, base, layout, prose, components, syntax, print;") {
		t.Fatalf("expected studio.css to start with explicit @layer declaration")
	}
	if strings.Contains(css, "../vendor/fonts/") {
		t.Fatalf("studio.css must use root-absolute /static/vendor/fonts/ URLs, never relative ../vendor/fonts/")
	}
	for _, want := range []string{
		`/static/vendor/fonts/literata-normal.woff2`,
		`/static/vendor/fonts/literata-italic.woff2`,
		`/static/vendor/fonts/source-sans-3-normal.woff2`,
		`/static/vendor/fonts/pretendard-regular.woff2`,
		`/static/vendor/fonts/pretendard-semibold.woff2`,
		`/static/vendor/fonts/pretendard-bold.woff2`,
		`/static/vendor/fonts/jetbrains-mono-normal.woff2`,
		`/static/vendor/fonts/jetbrains-mono-italic.woff2`,
		`unicode-range: U+AC00-D7AF, U+1100-11FF, U+3130-318F, U+A960-A97F, U+D7B0-D7FF;`,
		`--font-serif: "Literata", "Charter",`,
		`--font-sans: "Source Sans 3", "Pretendard", -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Apple SD Gothic Neo", "Noto Sans KR",`,
		`html:lang(ko)`,
		`--font-serif: var(--font-sans);`,
		`html:lang(ko) .book-prose`,
		`html:lang(ko) .book-prose :is(h1, h2)`,
		`html:lang(ko)[data-theme="dark"] .book-prose`,
		`line-height: 1.78;`,
		`line-height: 1.68;`,
		`line-height: 1.65;`,
		`letter-spacing: -0.01em;`,
		`letter-spacing: -0.025em;`,
		`font-weight: 380;`,
		`letter-spacing: 0.008em;`,
		`:lang(ko)`,
		`word-break: keep-all;`,
		`overflow-wrap: break-word;`,
		`break-after: avoid;`,
		`display: table-header-group;`,
		`white-space: pre-wrap !important;`,
		`font-size: 10pt !important;`,
		`font-size: 19pt !important;`,
		`font-size: 13pt !important;`,
		`font-size: 9pt !important;`,
		`size-adjust: 108%;`,
		`orphans: 3;`,
		`widows: 3;`,
		`:focus-visible`,
		`.skip-link`,
		`.ghostbook-lightbox`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("studio.css missing required token/rule %q", want)
		}
	}
	for _, forbid := range []string{
		`noto-serif-kr`,
		`Noto Serif KR`,
		`size-adjust: 95%;`,
		`size-adjust: 96%;`,
	} {
		if strings.Contains(css, forbid) {
			t.Errorf("studio.css must not contain removed Noto Serif KR token/rule %q", forbid)
		}
	}

	// Verify diagram.html includes embedded Source Sans 3 @font-face and external diagram-init.js
	diagHTML, err := renderer.RenderDiagramPage(renderer.DiagramPageData{
		Book:          &renderer.RenderedBook{BookTitle: "Test"},
		ActiveChapter: &renderer.ChapterView{Slug: "01-a", Title: "A", LastCommitSHA: "1234567"},
		DiagramIndex:  1,
		DiagramSource: "flowchart LR\nA-->B",
	})
	if err != nil {
		t.Fatalf("RenderDiagramPage: %v", err)
	}
	for _, want := range []string{
		`/static/vendor/fonts/source-sans-3-normal.woff2`,
		`/static/diagram-init.js?v=`,
	} {
		if !strings.Contains(string(diagHTML), want) {
			t.Errorf("diagram.html missing %q", want)
		}
	}
	diagJSBytes, err := fs.ReadFile(renderer.EmbeddedAssetsFS(), "diagram-init.js")
	if err != nil {
		t.Fatalf("read embedded diagram-init.js: %v", err)
	}
	for _, want := range []string{
		`subGraphTitleMargin`,
		`wrappingWidth: 280`,
	} {
		if !strings.Contains(string(diagJSBytes), want) {
			t.Errorf("diagram-init.js missing %q", want)
		}
	}
}

func TestConditionalAssets_MathMermaidGatingAndImmutableHashedStatic(t *testing.T) {
	plainHTML, _, _, _, err := renderer.RenderMarkdownToHTML("# Plain Prose\n\nJust regular text and $100 currency.\n")
	if err != nil {
		t.Fatalf("plain render: %v", err)
	}
	mathHTML, _, _, _, err := renderer.RenderMarkdownToHTML("# Math Chapter\n\nInline \\(x^2 + y^2 = z^2\\).\n")
	if err != nil {
		t.Fatalf("math render: %v", err)
	}
	mermaidHTML, _, _, _, err := renderer.RenderMarkdownToHTML("# Diagram Chapter\n\n```mermaid\nflowchart LR\n  A --> B\n```\n")
	if err != nil {
		t.Fatalf("mermaid render: %v", err)
	}

	plainCh := &renderer.ChapterView{Slug: "01-plain", Title: "Plain Prose", RenderedHTML: plainHTML, LastCommitSHA: "1111111"}
	mathCh := &renderer.ChapterView{Slug: "02-math", Title: "Math Chapter", RenderedHTML: mathHTML, LastCommitSHA: "2222222"}
	mermaidCh := &renderer.ChapterView{Slug: "03-mermaid", Title: "Diagram Chapter", RenderedHTML: mermaidHTML, LastCommitSHA: "3333333"}

	if plainCh.HasMath() || plainCh.HasMermaid() {
		t.Fatalf("plain chapter should have HasMath=false, HasMermaid=false; got %v, %v", plainCh.HasMath(), plainCh.HasMermaid())
	}
	if !mathCh.HasMath() || mathCh.HasMermaid() {
		t.Fatalf("math chapter should have HasMath=true, HasMermaid=false; got %v, %v", mathCh.HasMath(), mathCh.HasMermaid())
	}
	if mermaidCh.HasMath() || !mermaidCh.HasMermaid() {
		t.Fatalf("mermaid chapter should have HasMath=false, HasMermaid=true; got %v, %v", mermaidCh.HasMath(), mermaidCh.HasMermaid())
	}

	bookPlainOnly := &renderer.RenderedBook{BookTitle: "Plain Book", Chapters: []*renderer.ChapterView{plainCh}}
	plainPage, err := renderer.RenderChapterPage(renderer.ChapterPageData{Book: bookPlainOnly, ActiveChapter: plainCh})
	if err != nil {
		t.Fatalf("RenderChapterPage plain: %v", err)
	}
	plainStr := string(plainPage)
	for _, absent := range []string{"katex.min.css", "katex.min.js", "auto-render.min.js", "mermaid.min.js"} {
		if strings.Contains(plainStr, absent) {
			t.Errorf("plain chapter HTML should omit %q", absent)
		}
	}
	for _, present := range []string{renderer.StudioCSSURL(), renderer.StudioJSURL(), "/static/theme-init.js?v="} {
		if !strings.Contains(plainStr, present) {
			t.Errorf("plain chapter HTML missing %q", present)
		}
	}

	mathPage, err := renderer.RenderChapterPage(renderer.ChapterPageData{Book: bookPlainOnly, ActiveChapter: mathCh})
	if err != nil {
		t.Fatalf("RenderChapterPage math: %v", err)
	}
	if !strings.Contains(string(mathPage), "katex.min.js") || !strings.Contains(string(mathPage), "katex.min.css") {
		t.Errorf("math chapter HTML must load KaTeX CSS/JS")
	}
	if strings.Contains(string(mathPage), "mermaid.min.js") {
		t.Errorf("math-only chapter HTML should omit mermaid.min.js")
	}

	mermaidPage, err := renderer.RenderChapterPage(renderer.ChapterPageData{Book: bookPlainOnly, ActiveChapter: mermaidCh})
	if err != nil {
		t.Fatalf("RenderChapterPage mermaid: %v", err)
	}
	if !strings.Contains(string(mermaidPage), "mermaid.min.js") {
		t.Errorf("mermaid chapter HTML must load mermaid.min.js")
	}
	if strings.Contains(string(mermaidPage), "katex.min.js") {
		t.Errorf("mermaid-only chapter HTML should omit katex.min.js")
	}

	plainPrint, err := renderer.RenderPrintPage(renderer.PrintPageData{Book: bookPlainOnly})
	if err != nil {
		t.Fatalf("RenderPrintPage plain: %v", err)
	}
	if strings.Contains(string(plainPrint), "katex.min.js") || strings.Contains(string(plainPrint), "mermaid.min.js") {
		t.Errorf("plain-only print page should omit KaTeX and Mermaid")
	}
	if !strings.Contains(string(plainPrint), "/static/print-init.js?v=") {
		t.Errorf("print page missing external print-init.js")
	}

	bookMixed := &renderer.RenderedBook{BookTitle: "Mixed Book", Chapters: []*renderer.ChapterView{plainCh, mathCh, mermaidCh}}
	mixedPrint, err := renderer.RenderPrintPage(renderer.PrintPageData{Book: bookMixed})
	if err != nil {
		t.Fatalf("RenderPrintPage mixed: %v", err)
	}
	if !strings.Contains(string(mixedPrint), "katex.min.js") || !strings.Contains(string(mixedPrint), "mermaid.min.js") {
		t.Errorf("mixed print page must load both KaTeX and Mermaid")
	}
}

func TestMonographCraft_SlideMixedLandscapePortraitPrint_UT_SLIDE_HTML_01_CSS_01(t *testing.T) {
	slideMD := "# Executive Deck\n\n" +
		"```svg slide\n" +
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 960 540" width="960" height="540"><title>Overview &amp; "Scope"</title><rect width="960" height="540" fill="#ffffff"/></svg>` + "\n" +
		"```\n\n" +
		"### Speaker Notes\n\nPortrait notes after slides.\n\n" +
		"```svg slide\n" +
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 960 540" width="960" height="540"><title>Progress</title><rect width="960" height="540" fill="#ffffff"/></svg>` + "\n" +
		"```\n"

	slideHTML, _, _, _, err := renderer.RenderMarkdownToHTML(slideMD)
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML slideMD: %v", err)
	}
	plainHTML, _, _, _, err := renderer.RenderMarkdownToHTML("# Plain\n\nJust text.\n")
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML plain: %v", err)
	}

	slideCh := &renderer.ChapterView{Slug: "05-slides", Title: "Executive Deck", RenderedHTML: slideHTML, LastCommitSHA: "abc1234", RevisionNumber: 5}
	plainCh := &renderer.ChapterView{Slug: "01-plain", Title: "Plain", RenderedHTML: plainHTML, LastCommitSHA: "def5678", RevisionNumber: 1}
	book := &renderer.RenderedBook{
		BookTitle:          "Atlas Handbook",
		HeadCommitSHA:      "abc1234",
		HeadRevisionNumber: 5,
		Chapters:           []*renderer.ChapterView{plainCh, slideCh},
		BySlug:             map[string]*renderer.ChapterView{plainCh.Slug: plainCh, slideCh.Slug: slideCh},
	}

	// 1. Slide chapter emits valid HTML with hoisted print-slides-deck, named @page, 7.1in cap, and 1-line placeholder CSS
	rawSlidePage, err := renderer.RenderChapterPage(renderer.ChapterPageData{Book: book, ActiveChapter: slideCh, BaseURL: "https://example.com"})
	if err != nil {
		t.Fatalf("RenderChapterPage slide: %v", err)
	}
	slidePageStr := string(rawSlidePage)
	if strings.Contains(slidePageStr, "ZgotmplZ") {
		t.Fatalf("html/template mangled data URI into ZgotmplZ")
	}
	for _, want := range []string{
		`@page slide-landscape`,
		`size: letter landscape;`,
		`@page slide-widescreen`,
		`size: 10in 5.625in;`,
		`body.print-slides-only .print-slides-deck`,
		`id="btnChapterPrintSlides"`,
		`Save Slides PDF`,
		`max-width: 7.1in !important;`,
		`content: attr(data-svg-print-ref);`,
		`<div class="print-slides-deck" aria-hidden="true">`,
		`<figure class="print-slide-page"><img src="data:image/svg`,
	} {
		if !strings.Contains(slidePageStr, want) {
			t.Errorf("slide chapter HTML missing %q", want)
		}
	}
	// Verify Korean localization for Save Slides PDF button on slide chapters
	koBook := *book
	koBook.BookLanguage = "ko"
	rawKoSlidePage, err := renderer.RenderChapterPage(renderer.ChapterPageData{Book: &koBook, ActiveChapter: slideCh, BaseURL: "https://example.com"})
	if err != nil {
		t.Fatalf("RenderChapterPage ko slide: %v", err)
	}
	if !strings.Contains(string(rawKoSlidePage), `id="btnChapterPrintSlides"`) || !strings.Contains(string(rawKoSlidePage), "슬라이드 PDF 저장") {
		t.Errorf("Korean slide chapter HTML missing localized Save Slides PDF button")
	}
	if strings.Count(slidePageStr, `<figure class="print-slide-page">`) != 2 {
		t.Errorf("expected exactly 2 .print-slide-page elements, got %d", strings.Count(slidePageStr, `<figure class="print-slide-page">`))
	}
	doc, err := html.Parse(bytes.NewReader(rawSlidePage))
	if err != nil {
		t.Fatalf("html.Parse slide chapter: %v", err)
	}
	seenIDs := make(map[string]bool)
	decodedSlideImgs := 0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			var classVal string
			for _, a := range n.Attr {
				if a.Key == "id" && a.Val != "" {
					if seenIDs[a.Val] {
						t.Errorf("duplicate element id %q in slide chapter HTML", a.Val)
					}
					seenIDs[a.Val] = true
				}
				if a.Key == "class" {
					classVal = a.Val
				}
			}
			if n.Data == "figure" && classVal == "print-slide-page" {
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.ElementNode && c.Data == "img" {
						for _, a := range c.Attr {
							if a.Key == "src" && strings.HasPrefix(a.Val, "data:image/svg+xml;base64,") {
								decodedSlideImgs++
							}
						}
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if decodedSlideImgs != 2 {
		t.Errorf("expected 2 decoded data:image/svg+xml;base64, slide images inside .print-slide-page, got %d", decodedSlideImgs)
	}

	// 2. Non-slide chapter and full-book /print must omit .print-slides-deck and @page slide-landscape
	rawPlainPage, err := renderer.RenderChapterPage(renderer.ChapterPageData{Book: book, ActiveChapter: plainCh, BaseURL: "https://example.com"})
	if err != nil {
		t.Fatalf("RenderChapterPage plain: %v", err)
	}
	for _, forbidden := range []string{"print-slides-deck", "slide-landscape", "slide-widescreen", "print-slides-only", "btnChapterPrintSlides"} {
		if strings.Contains(string(rawPlainPage), forbidden) {
			t.Errorf("non-slide chapter HTML must not contain %q", forbidden)
		}
	}

	rawFullPrint, err := renderer.RenderPrintPage(renderer.PrintPageData{Book: book, BaseURL: "https://example.com"})
	if err != nil {
		t.Fatalf("RenderPrintPage: %v", err)
	}
	for _, forbidden := range []string{"print-slides-deck", "slide-landscape", "slide-widescreen", "print-slides-only", "btnChapterPrintSlides"} {
		if strings.Contains(string(rawFullPrint), forbidden) {
			t.Errorf("full-book /print HTML must not contain %q", forbidden)
		}
	}

	// 3. studio.css @media print keeps crisp square corners and overflow hidden on .svg-figure.svg-figure-slide
	cssBytes, err := fs.ReadFile(renderer.EmbeddedAssetsFS(), "studio.css")
	if err != nil {
		t.Fatalf("read studio.css: %v", err)
	}
	cssStr := string(cssBytes)
	printIdx := strings.Index(cssStr, "@layer print")
	if printIdx < 0 {
		t.Fatalf("studio.css missing @layer print")
	}
	printCSS := cssStr[printIdx:]
	for _, want := range []string{"border-radius: 0 !important;", "overflow: hidden !important;"} {
		if !strings.Contains(printCSS, want) {
			t.Errorf("studio.css @layer print missing %q", want)
		}
	}
}
