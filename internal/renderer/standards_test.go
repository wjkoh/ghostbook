package renderer_test

import (
	"bytes"
	"encoding/xml"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wjkoh/ghostbook/internal/renderer"
	"github.com/wjkoh/ghostbook/internal/store"
	"golang.org/x/net/html"
)

type standardsFixturePage struct {
	name            string
	requireSkipLink bool
	requireNavCur   bool
	render          func() ([]byte, error)
}

func buildStandardsTestFixtures(t *testing.T) (*renderer.RenderedBook, []standardsFixturePage) {
	t.Helper()

	chMD := `# Chapter 1: Architecture

Lead paragraph with inline math \(\alpha + \beta\) and a [cross-link](02-ops.md).

> [!NOTE]
> Standard GitHub-style alert callout.

> **[TODO · Alice Chen · 2026-12-01]:** Verify p99 latency under load.

| Metric | Target |
| :--- | ---: |
| Latency | 12 ms |

` + "```svg slide" + `
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1280 720">
  <title>Executive Overview</title>
  <rect width="1280" height="720" fill="#ffffff"/>
  <text x="80" y="120" font-size="40" fill="#111111">Executive Overview</text>
</svg>
` + "```" + `

` + "```mermaid" + `
flowchart LR
  A[Client] --> B[GhostBook]
` + "```" + `
`
	chHTML, chTitle, _, chWords, err := renderer.RenderMarkdownToHTML(chMD)
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML(ch1): %v", err)
	}

	styleHTML, styleTitle, _, styleWords, err := renderer.RenderMarkdownToHTML("# Editorial Style Guide\n\nKeep sentences crisp.\n")
	if err != nil {
		t.Fatalf("RenderMarkdownToHTML(style): %v", err)
	}

	ch1 := &renderer.ChapterView{
		Slug:           "01-architecture",
		PartTitle:      "Part I · Core",
		StartsNewPart:  true,
		Title:          chTitle,
		RenderedHTML:   chHTML,
		WordCount:      chWords,
		LastCommitSHA:  "abc1234",
		RevisionNumber: 4,
		LastAuthor:     "Alice Chen",
		LastUpdatedISO: "2026-12-15T10:00:00Z",
		NextSlug:       "02-ops",
		NextTitle:      "Operations",
	}
	ch1Permalink := *ch1
	ch1Permalink.IsPermalinkView = true
	ch1Permalink.LifecycleStatus = "outdated"
	ch1Permalink.LatestRevisionNumber = 5
	ch1Permalink.DiffToLatest = "--- a/src/01-architecture.md\n+++ b/src/01-architecture.md\n@@ -1 +1 @@\n-old\n+new"

	styleCh := &renderer.ChapterView{
		Slug:           "STYLE_GUIDE",
		Title:          styleTitle,
		RenderedHTML:   styleHTML,
		WordCount:      styleWords,
		LastCommitSHA:  "abc1234",
		RevisionNumber: 4,
		LastAuthor:     "Alice Chen",
		LastUpdatedISO: "2026-12-15T10:00:00Z",
	}

	book := &renderer.RenderedBook{
		BookTitle:          "Atlas Handbook",
		BookKicker:         "Living Spec",
		BookLanguage:       "en",
		HeadCommitSHA:      "abc1234",
		HeadRevisionNumber: 5,
		Announcement: renderer.AnnouncementView{
			ID:          "rev-5",
			Text:        "Q4 architecture review closes Friday.",
			LinkLabel:   "Open Board",
			LinkURL:     "/board",
			Dismissible: true,
		},
		BookConfig: renderer.BookConfigView{
			Language:        "en",
			MaxHeadingChars: 42,
			ForbidEmDash:    true,
			BannedWords:     []string{"synergy"},
			HasAnnouncement: true,
			AnnouncementID:  "rev-5",
			FromRepoFile:    true,
		},
		Authors: []renderer.AuthorProfileView{
			{ID: "alice", DisplayName: "Alice Chen", Email: "alice@example.com"},
		},
		Chapters: []*renderer.ChapterView{ch1},
		BySlug:   map[string]*renderer.ChapterView{ch1.Slug: ch1},
		TimelineEntries: []renderer.TimelineMilestoneView{
			{
				ID:            1,
				StartRevision: 3,
				EndRevision:   5,
				EndCommitSHA:  "abc1234",
				TimestampISO:  "2026-12-15T10:00:00Z",
				CommitCount:   3,
				Title:         "Published Architecture Baseline",
				Summary:       "Added latency targets and executive slides.",
				Authors:       "Alice Chen",
				Chapters:      []renderer.BriefingChapterLink{{Slug: ch1.Slug, Label: "Ch. 1 · Architecture"}},
			},
		},
		RecentCommits: []renderer.CommitSummaryView{
			{
				ShortSHA:       "abc1234",
				FullSHA:        "abc1234000000000000000000000000000000000",
				RevisionNumber: 5,
				AuthorName:     "Alice Chen",
				TimestampISO:   "2026-12-15T10:00:00Z",
				CommitMessage:  "Update architecture latency numbers",
				FilesChanged:   []string{"src/01-architecture.md"},
			},
		},
		OpenCallouts: []renderer.OpenCalloutView{
			{
				Kind:        "TODO",
				AuthorLabel: "Alice Chen",
				DateISO:     "2026-12-01",
				AgeDays:     14,
				IsOverdue:   true,
				ChapterSlug: ch1.Slug,
				ChapterName: ch1.Title,
				ChapterHref: "/chapters/" + ch1.Slug,
				Excerpt:     "Verify p99 latency under load.",
			},
		},
		BoardOpenItems: []renderer.BoardItemView{
			{
				ID:          "todo-1",
				Kind:        "TODO",
				AuthorLabel: "Alice Chen",
				Owners:      []string{"Alice Chen"},
				DateISO:     "2026-12-01",
				AgeDays:     14,
				IsOverdue:   true,
				ChapterSlug: ch1.Slug,
				ChapterName: ch1.Title,
				ChapterHref: "/chapters/" + ch1.Slug,
				Excerpt:     "Verify p99 latency under load.",
				AIPrompt:    "Resolve TODO in 01-architecture",
			},
		},
		BoardResolvedItems: []renderer.BoardResolvedItemView{
			{
				ID:              "res-1",
				Kind:            "Comment",
				AuthorLabel:     "Bob Rivera",
				Owners:          []string{"Bob Rivera"},
				ResolvedBy:      "Alice Chen",
				ResolvedDateISO: "2026-12-10",
				CommitSHA:       "abc1234",
				RevisionNumber:  5,
				ChapterSlug:     ch1.Slug,
				ChapterName:     ch1.Title,
				Excerpt:         "Clarify retry backoff window.",
			},
		},
		BoardOwners: []renderer.BoardOwnerFilterView{
			{Name: "Alice Chen", Count: 1},
		},
	}

	pages := []standardsFixturePage{
		{
			name:            "home.html",
			requireSkipLink: true,
			requireNavCur:   true,
			render: func() ([]byte, error) {
				return renderer.RenderHomePage(renderer.HomePageData{Book: book, BaseURL: "https://example.com"})
			},
		},
		{
			name:            "chapter.html",
			requireSkipLink: true,
			requireNavCur:   true,
			render: func() ([]byte, error) {
				return renderer.RenderChapterPage(renderer.ChapterPageData{Book: book, ActiveChapter: ch1, BaseURL: "https://example.com"})
			},
		},
		{
			name:            "chapter-permalink.html",
			requireSkipLink: true,
			requireNavCur:   true,
			render: func() ([]byte, error) {
				return renderer.RenderChapterPage(renderer.ChapterPageData{Book: book, ActiveChapter: &ch1Permalink, BaseURL: "https://example.com"})
			},
		},
		{
			name:            "chapter-style-guide.html",
			requireSkipLink: true,
			requireNavCur:   true,
			render: func() ([]byte, error) {
				return renderer.RenderChapterPage(renderer.ChapterPageData{Book: book, ActiveChapter: styleCh, BaseURL: "https://example.com"})
			},
		},
		{
			name:            "board.html",
			requireSkipLink: true,
			requireNavCur:   true,
			render: func() ([]byte, error) {
				return renderer.RenderBoardPage(renderer.BoardPageData{
					Book:          book,
					BaseURL:       "https://example.com",
					OpenItems:     book.BoardOpenItems,
					TodoItems:     book.BoardOpenItems,
					ResolvedItems: book.BoardResolvedItems,
					Owners:        book.BoardOwners,
					OverdueCount:  1,
				})
			},
		},
		{
			name:            "history.html",
			requireSkipLink: true,
			render: func() ([]byte, error) {
				return renderer.RenderChapterHistoryPage(renderer.ChapterHistoryPageData{
					Book:          book,
					ActiveChapter: ch1,
					BaseURL:       "https://example.com",
					BlameSections: []renderer.HistoryBlameSectionView{
						{
							Heading:        "Chapter 1: Architecture",
							StartLine:      1,
							EndLine:        20,
							LastAuthor:     "Alice Chen",
							LastCommitSHA:  "abc1234",
							LastUpdatedISO: "2026-12-15T10:00:00Z",
						},
					},
					Commits: []renderer.HistoryCommitDiffView{
						{
							CommitSHA:      "abc1234",
							RevisionNumber: 5,
							AuthorName:     "Alice Chen",
							TimestampISO:   "2026-12-15T10:00:00Z",
							CommitMessage:  "Update architecture latency numbers",
							UnifiedDiff:    ch1Permalink.DiffToLatest,
						},
					},
				})
			},
		},
		{
			name:            "changelog.html",
			requireSkipLink: true,
			requireNavCur:   true,
			render: func() ([]byte, error) {
				return renderer.RenderChangelogPage(renderer.ChangelogPageData{Book: book, BaseURL: "https://example.com"})
			},
		},
		{
			name:            "activity.html",
			requireSkipLink: true,
			render: func() ([]byte, error) {
				return renderer.RenderActivityPage(renderer.ActivityPageData{
					Book:    book,
					BaseURL: "https://example.com",
					Entries: []store.AuditEntry{
						{
							TimestampISO: "2026-12-15T10:00:00Z",
							AuthorID:     "alice",
							Protocol:     "mcp",
							ToolName:     "patch_chapter",
							ChapterSlug:  ch1.Slug,
							GitCommitSHA: "abc1234",
							Status:       "ok",
							DurationMs:   42,
						},
					},
				})
			},
		},
		{
			name:            "search.html",
			requireSkipLink: true,
			render: func() ([]byte, error) {
				return renderer.RenderSearchPage(renderer.SearchPageData{
					Book:    book,
					BaseURL: "https://example.com",
					Query:   "latency",
					Results: []renderer.SearchResultView{
						{
							Slug:    ch1.Slug,
							Title:   ch1.Title,
							Snippet: "Verify p99 <mark>latency</mark> under load.",
						},
					},
				})
			},
		},
		{
			name:            "guide.html",
			requireSkipLink: true,
			requireNavCur:   true,
			render: func() ([]byte, error) {
				return renderer.RenderGuidePage(renderer.GuidePageData{Book: book, BaseURL: "https://example.com"})
			},
		},
		{
			name:            "print.html",
			requireSkipLink: false,
			render: func() ([]byte, error) {
				return renderer.RenderPrintPage(renderer.PrintPageData{Book: book, BaseURL: "https://example.com"})
			},
		},
		{
			name:            "diagram.html",
			requireSkipLink: false,
			render: func() ([]byte, error) {
				return renderer.RenderDiagramPage(renderer.DiagramPageData{
					Book:          book,
					ActiveChapter: ch1,
					BaseURL:       "https://example.com",
					DiagramIndex:  1,
					DiagramSource: "flowchart LR\n  A-->B",
				})
			},
		},
		{
			name:            "apidocs.html",
			requireSkipLink: true,
			render: func() ([]byte, error) {
				return renderer.RenderAPIDocsPageWithSpec(renderer.APIDocsPageData{
					BaseURL:      "https://example.com",
					BookTitle:    book.BookTitle,
					BookLanguage: book.BookLanguage,
					SpecVersion:  "3.1.0",
				})
			},
		},
	}

	return book, pages
}

func attrVal(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

func TestWebStandards_SemanticAndARIAInvariants(t *testing.T) {
	book, pages := buildStandardsTestFixtures(t)

	for _, tc := range pages {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := tc.render()
			if err != nil {
				t.Fatalf("render %s: %v", tc.name, err)
			}
			if !strings.HasPrefix(strings.TrimSpace(string(raw)), "<!DOCTYPE html>") {
				t.Errorf("%s missing HTML5 <!DOCTYPE html>", tc.name)
			}

			doc, err := html.Parse(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("html.Parse %s: %v", tc.name, err)
			}

			seenIDs := make(map[string]int)
			labelFor := make(map[string]bool)
			var navs []*html.Node
			var inputs []*html.Node
			hasMain := false
			hasSkipLink := false
			hasNavCurrent := false
			htmlLang := ""

			var walk func(*html.Node, bool)
			walk = func(n *html.Node, insideSummary bool) {
				if n.Type == html.ElementNode {
					if id := attrVal(n, "id"); id != "" {
						seenIDs[id]++
						if n.Data == "main" && id == "mainContent" {
							hasMain = true
						}
					}
					if n.Data == "html" {
						htmlLang = attrVal(n, "lang")
					}
					if n.Data == "a" && strings.Contains(attrVal(n, "class"), "skip-link") && attrVal(n, "href") == "#mainContent" {
						hasSkipLink = true
					}
					if n.Data == "a" && attrVal(n, "aria-current") == "page" {
						hasNavCurrent = true
					}
					if n.Data == "label" {
						if target := attrVal(n, "for"); target != "" {
							labelFor[target] = true
						}
					}
					if n.Data == "nav" {
						navs = append(navs, n)
					}
					if n.Data == "aside" && strings.Contains(attrVal(n, "class"), "book-sidebar") {
						if attrVal(n, "aria-label") == "" && attrVal(n, "aria-labelledby") == "" {
							t.Errorf("%s: <aside class=\"book-sidebar\"> missing aria-label", tc.name)
						}
					}
					if n.Data == "link" {
						rel := attrVal(n, "rel")
						if rel == "llms-txt" || rel == "llms-full-txt" {
							t.Errorf("%s: <link rel=%q> uses unregistered IANA link relation", tc.name, rel)
						}
					}
					if insideSummary {
						switch n.Data {
						case "a", "button", "input", "select", "textarea":
							t.Errorf("%s: interactive <%s> nested inside <summary>", tc.name, n.Data)
						}
					}
					if n.Data == "button" {
						btnType := attrVal(n, "type")
						if btnType != "button" && btnType != "submit" && btnType != "reset" {
							t.Errorf("%s: <button id=%q class=%q> missing explicit type attribute", tc.name, attrVal(n, "id"), attrVal(n, "class"))
						}
					}
					if n.Data == "th" {
						// Only enforce scope="col" on template-authored ledger/reference tables (not Goldmark prose tables).
						if !hasAttr(n, "scope") && !isInsideArticleProseTable(n) {
							t.Errorf("%s: template <th> missing scope attribute", tc.name)
						}
					}
					if n.Data == "input" || n.Data == "select" {
						inpType := strings.ToLower(attrVal(n, "type"))
						if inpType != "hidden" && inpType != "submit" && inpType != "button" && inpType != "reset" {
							inputs = append(inputs, n)
						}
					}
				}
				nextSummary := insideSummary || (n.Type == html.ElementNode && n.Data == "summary")
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					walk(c, nextSummary)
				}
			}
			walk(doc, false)

			if htmlLang == "" {
				t.Errorf("%s: <html> missing lang attribute", tc.name)
			}
			if !hasMain {
				t.Errorf("%s: missing <main id=\"mainContent\"> landmark", tc.name)
			}
			if tc.requireSkipLink && !hasSkipLink {
				t.Errorf("%s: missing skip link targeting #mainContent", tc.name)
			}
			if tc.requireNavCur && !hasNavCurrent {
				t.Errorf("%s: expected active navigation link with aria-current=\"page\"", tc.name)
			}
			for id, count := range seenIDs {
				if count > 1 {
					t.Errorf("%s: duplicate id=%q (%d occurrences)", tc.name, id, count)
				}
			}
			if len(navs) > 1 {
				seenNavLabels := make(map[string]bool)
				for _, nav := range navs {
					lbl := strings.TrimSpace(attrVal(nav, "aria-label"))
					if lbl == "" && attrVal(nav, "aria-labelledby") == "" {
						t.Errorf("%s: multiple <nav> landmarks present, but <nav class=%q> lacks aria-label", tc.name, attrVal(nav, "class"))
						continue
					}
					if lbl != "" {
						if seenNavLabels[lbl] {
							t.Errorf("%s: duplicate <nav aria-label=%q>", tc.name, lbl)
						}
						seenNavLabels[lbl] = true
					}
				}
			}
			for _, inp := range inputs {
				id := attrVal(inp, "id")
				if attrVal(inp, "aria-label") == "" && attrVal(inp, "aria-labelledby") == "" && (id == "" || !labelFor[id]) {
					t.Errorf("%s: <%s id=%q name=%q> lacks accessible label", tc.name, inp.Data, id, attrVal(inp, "name"))
				}
			}
		})
	}

	// Verify prefers-reduced-motion media query exists in embedded studio.css.
	cssRaw, err := fs.ReadFile(renderer.EmbeddedAssetsFS(), "studio.css")
	if err != nil {
		t.Fatalf("read embedded studio.css: %v", err)
	}
	if !strings.Contains(string(cssRaw), "prefers-reduced-motion: reduce") {
		t.Errorf("studio.css missing @media (prefers-reduced-motion: reduce)")
	}

	// Verify RSS <language> honors book language (en -> en-us, ko -> ko).
	for _, tc := range []struct {
		bookLang string
		wantRSS  string
	}{
		{"en", "en-us"},
		{"ko", "ko"},
	} {
		bCopy := *book
		bCopy.BookLanguage = tc.bookLang
		rssBytes, err := renderer.RenderTimelineRSS(&bCopy, "https://example.com")
		if err != nil {
			t.Fatalf("RenderTimelineRSS(%s): %v", tc.bookLang, err)
		}
		var parsed struct {
			Channel struct {
				Language string `xml:"language"`
			} `xml:"channel"`
		}
		if err := xml.Unmarshal(rssBytes, &parsed); err != nil {
			t.Fatalf("xml.Unmarshal RSS(%s): %v", tc.bookLang, err)
		}
		if parsed.Channel.Language != tc.wantRSS {
			t.Errorf("RSS language for book language %q = %q, want %q", tc.bookLang, parsed.Channel.Language, tc.wantRSS)
		}
	}
}

func isInsideArticleProseTable(n *html.Node) bool {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode && p.Data == "div" && strings.Contains(attrVal(p, "class"), "table-outer") {
			return true
		}
	}
	return false
}

func TestWebStandards_VNuHTML5Validation(t *testing.T) {
	vnuBin, err := exec.LookPath("vnu")
	if err != nil {
		if os.Getenv("GHOSTBOOK_REQUIRE_WEB_VALIDATORS") == "1" {
			t.Fatalf("vnu (W3C Nu HTML Checker) is required (GHOSTBOOK_REQUIRE_WEB_VALIDATORS=1) but not found in PATH: %v", err)
		}
		t.Skip("vnu not found in PATH (enter nix develop to run W3C HTML5 validation)")
	}

	_, pages := buildStandardsTestFixtures(t)
	tmpDir := t.TempDir()
	var files []string
	for _, tc := range pages {
		raw, err := tc.render()
		if err != nil {
			t.Fatalf("render %s: %v", tc.name, err)
		}
		outPath := filepath.Join(tmpDir, tc.name)
		if err := os.WriteFile(outPath, raw, 0o600); err != nil {
			t.Fatalf("write %s: %v", outPath, err)
		}
		files = append(files, outPath)
	}

	// Filter only the two modern W3C CSS features (@layer, @font-face size-adjust) not yet implemented
	// in vnu's bundled Jigsaw CSS parser; Biome validates CSS syntax and rules separately.
	const vnuCSSFilter = `CSS: Unrecognized at-rule “@layer”|CSS: “size-adjust”: Property “size-adjust” doesn't exist\.`
	args := append([]string{"--Werror", "--skip-non-html", "--filterpattern", vnuCSSFilter}, files...)
	cmd := exec.Command(vnuBin, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("vnu HTML5 validation failed:\n%s", string(out))
	}
}

func TestWebStandards_BiomeCSSAndJSLint(t *testing.T) {
	biomeBin, err := exec.LookPath("biome")
	if err != nil {
		if os.Getenv("GHOSTBOOK_REQUIRE_WEB_VALIDATORS") == "1" {
			t.Fatalf("biome is required (GHOSTBOOK_REQUIRE_WEB_VALIDATORS=1) but not found in PATH: %v", err)
		}
		t.Skip("biome not found in PATH (enter nix develop to run CSS/JS lint)")
	}

	var files []string
	roots := []string{
		filepath.Join("assets"),
		filepath.Join("..", "..", "deploy", "examples"),
	}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() == "vendor" {
					return filepath.SkipDir
				}
				return nil
			}
			switch strings.ToLower(filepath.Ext(p)) {
			case ".css", ".js":
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	if len(files) < 6 {
		t.Fatalf("expected at least 6 CSS/JS asset files, found %d (%v)", len(files), files)
	}

	args := append([]string{"lint", "--diagnostic-level=error"}, files...)
	cmd := exec.Command(biomeBin, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("biome CSS/JS lint failed:\n%s", string(out))
	}
}

func TestSelectDropdownChevronConsistency(t *testing.T) {
	cssRaw, err := fs.ReadFile(renderer.EmbeddedAssetsFS(), "studio.css")
	if err != nil {
		t.Fatalf("read embedded studio.css: %v", err)
	}
	css := string(cssRaw)

	selectors := []string{
		".theme-select {",
		".form-input.ssr-search-slug-select {",
		".board-chapter-select {",
		".graph-filter-select {",
		".graph-ctrl-select {",
	}
	requiredProps := []string{
		"appearance: none;",
		"background-image: var(--select-chevron);",
		"background-repeat: no-repeat;",
		"background-position: right 9px center;",
		"background-size: 12px 12px;",
	}

	for _, sel := range selectors {
		found := false
		search := css
		for {
			idx := strings.Index(search, sel)
			if idx < 0 {
				break
			}
			blockEnd := strings.Index(search[idx:], "}")
			if blockEnd < 0 {
				t.Fatalf("studio.css unclosed block for %q", sel)
			}
			block := search[idx : idx+blockEnd]
			allOK := strings.Contains(block, "28px")
			for _, prop := range requiredProps {
				if !strings.Contains(block, prop) {
					allOK = false
					break
				}
			}
			if allOK {
				found = true
				break
			}
			search = search[idx+blockEnd+1:]
		}
		if !found {
			t.Errorf("studio.css selector %q missing unified chevron styling (appearance: none, --select-chevron, right 9px center, 12px 12px, 28px right padding)", sel)
		}
	}
}
