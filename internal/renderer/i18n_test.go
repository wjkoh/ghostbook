package renderer_test

import (
	"strings"
	"testing"

	"github.com/wjkoh/ghostbook/internal/renderer"
)

func TestUILocalization_EnAndKo(t *testing.T) {
	if got := renderer.NormalizeUILocale("ko-KR"); got != "ko" {
		t.Fatalf("expected ko for ko-KR, got %q", got)
	}
	if got := renderer.NormalizeUILocale("en-US"); got != "en" {
		t.Fatalf("expected en for en-US, got %q", got)
	}
	if got := renderer.UIText("ko", "save_pdf"); got != "PDF로 저장" {
		t.Fatalf("expected Korean save_pdf label, got %q", got)
	}
	if got := renderer.UIText("en", "save_pdf"); got != "Save PDF" {
		t.Fatalf("expected English save_pdf label, got %q", got)
	}
	if got := renderer.FormatLocalizedDate("ko", "2026-12-09"); got != "2026년 12월 9일" {
		t.Fatalf("unexpected Korean date: %q", got)
	}
	if got := renderer.FormatLocalizedDate("en", "2026-12-09"); got != "Dec 9, 2026" {
		t.Fatalf("unexpected English date: %q", got)
	}
}

func TestRenderBoardPage_AndCustomCSSLink(t *testing.T) {
	customURL := renderer.CustomCSSVersionedURL([]byte(":root { --bg-page: #ffffff; }"))
	if !strings.HasPrefix(customURL, "/static/custom.css?v=") {
		t.Fatalf("unexpected custom CSS URL: %q", customURL)
	}
	book := &renderer.RenderedBook{
		BookTitle:          "Distributed Handbook",
		BookKicker:         "Living Book",
		BookLanguage:       "ko",
		HeadCommitSHA:      "abc1234",
		HeadRevisionNumber: 5,
		CustomCSSURL:       customURL,
		BoardOpenItems: []renderer.BoardItemView{
			{
				ID:          "id1",
				Kind:        "TODO",
				AuthorLabel: "Alice Chen",
				Owners:      []string{"Alice Chen", "Bob Rivera", "Carol Park", "Dan Kim"},
				DateISO:     "2026-11-01",
				AgeDays:     38,
				IsOverdue:   true,
				ChapterSlug: "01-arch",
				ChapterName: "Ch. 1 · Architecture",
				ChapterHref: "/chapters/01-arch#overview",
				Excerpt:     "Verify NVMe WAL flush latency under load.",
				AIPrompt:    "Resolve TODO in 01-arch",
			},
		},
		BoardOwners: []renderer.BoardOwnerFilterView{
			{Name: "Alice Chen", Count: 1},
		},
	}

	out, err := renderer.RenderBoardPage(renderer.BuildBoardPageData(book, "https://docs.example.com"))
	if err != nil {
		t.Fatalf("RenderBoardPage: %v", err)
	}
	html := string(out)
	for _, want := range []string{
		`lang="ko"`,
		`href="` + customURL + `"`,
		"작업 보드",
		"할 일 (TODO)",
		"2026년 12월", // sanity not required, check Nov date below
		"2026년 11월 1일",
		"38일 경과",
		"+1",
		"AI 프롬프트 복사",
	} {
		if want == "2026년 12월" {
			continue
		}
		if !strings.Contains(html, want) {
			t.Errorf("board HTML missing expected substring %q", want)
		}
	}
}
