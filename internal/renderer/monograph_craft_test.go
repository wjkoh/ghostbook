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
		`<blockquote class="editorial-callout editorial-callout-comment" data-callout="comment">`,
		`<blockquote class="editorial-callout editorial-callout-todo" data-callout="todo">`,
		`<blockquote class="editorial-callout editorial-callout-update" data-callout="update">`,
		`<blockquote class="editorial-callout editorial-callout-decision" data-callout="decision">`,
		`<blockquote class="editorial-callout editorial-callout-question" data-callout="question">`,
		`<blockquote class="editorial-callout editorial-callout-archive" data-callout="archive">`,
		`Editorial inline comment stays untouched.`,
		`Editorial inline todo stays untouched.`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("expected rendered HTML to contain %q", want)
		}
	}

	// Marker text must be stripped from converted alert bodies
	for _, forbiddenMarker := range []string{"> [!TIP]", "[!IMPORTANT]", "[!CAUTION]"} {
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
		`/static/vendor/fonts/jetbrains-mono-normal.woff2`,
		`/static/vendor/fonts/jetbrains-mono-italic.woff2`,
		`font-weight: 380;`,
		`letter-spacing: 0.008em;`,
		`:lang(ko)`,
		`word-break: keep-all;`,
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

	// Verify diagram.html includes embedded Inter @font-face and Mermaid subgraph options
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
		`subGraphTitleMargin`,
		`wrappingWidth: 280`,
	} {
		if !strings.Contains(string(diagHTML), want) {
			t.Errorf("diagram.html missing %q", want)
		}
	}
}
