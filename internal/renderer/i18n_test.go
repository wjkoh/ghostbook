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
	if got := renderer.NormalizeUILocale("fr-FR"); got != "en" {
		t.Fatalf("expected fallback en for fr-FR, got %q", got)
	}
	if got := renderer.UIText("ko", "save_pdf"); got != "PDF로 저장" {
		t.Fatalf("expected Korean save_pdf label, got %q", got)
	}
	if got := renderer.UIText("en", "save_pdf"); got != "Save PDF" {
		t.Fatalf("expected English save_pdf label, got %q", got)
	}
	if got := renderer.UIText("ko", "nonexistent_ui_key"); got != "nonexistent_ui_key" {
		t.Fatalf("expected unknown key to return key verbatim, got %q", got)
	}
	if got := renderer.FormatLocalizedDate("ko", "2026-12-09"); got != "2026년 12월 9일" {
		t.Fatalf("unexpected Korean date: %q", got)
	}
	if got := renderer.FormatLocalizedDate("en", "2026-12-09T14:30:00Z"); got != "Dec 9, 2026" {
		t.Fatalf("unexpected English RFC3339 date: %q", got)
	}
	if got := renderer.FormatLocalizedDate("ko", ""); got != "" {
		t.Fatalf("expected empty string for empty date, got %q", got)
	}
	if got := renderer.FormatLocalizedDate("en", "2026"); got != "2026" {
		t.Fatalf("expected short date returned verbatim, got %q", got)
	}
	if got := renderer.FormatLocalizedDate("en", "not-a-valid-date"); got != "not-a-valid-date" {
		t.Fatalf("expected unparseable date returned verbatim, got %q", got)
	}
	if got := renderer.CustomCSSVersionedURL(nil); got != "" {
		t.Fatalf("expected empty URL for nil custom CSS, got %q", got)
	}
	if got := renderer.CustomCSSVersionedURL([]byte{}); got != "" {
		t.Fatalf("expected empty URL for empty custom CSS, got %q", got)
	}
	nilData := renderer.BuildBoardPageData(nil, "https://docs.example.com")
	if nilData.Book != nil || len(nilData.OpenItems) != 0 {
		t.Fatalf("expected empty BoardPageData for nil book, got %+v", nilData)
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
			{
				ID:          "id2",
				Kind:        "Comment",
				AuthorLabel: "Bob Rivera",
				Owners:      []string{"Bob Rivera"},
				DateISO:     "2026-12-08",
				ChapterSlug: "01-arch",
				ChapterName: "Ch. 1 · Architecture",
				ChapterHref: "/chapters/01-arch#wal",
				Excerpt:     "Confirm group commit flush window.",
				AIPrompt:    "Resolve Comment in 01-arch",
			},
			{
				ID:          "id3",
				Kind:        "Question",
				AuthorLabel: "Carol Park",
				Owners:      []string{"Carol Park"},
				DateISO:     "2026-12-08",
				ChapterSlug: "02-consensus",
				ChapterName: "Ch. 2 · Consensus",
				ChapterHref: "/chapters/02-consensus#raft",
				Excerpt:     "Should learner nodes participate in pre-vote?",
				AIPrompt:    "Resolve Question in 02-consensus",
			},
		},
		BoardResolvedItems: []renderer.BoardResolvedItemView{
			{
				ID:              "res1",
				Kind:            "TODO",
				AuthorLabel:     "Bob Rivera",
				Owners:          []string{"Bob Rivera", "Alice Chen"},
				ResolvedBy:      "Alice Chen",
				ResolvedDateISO: "2026-12-09",
				CommitSHA:       "abc1234",
				RevisionNumber:  5,
				ChapterSlug:     "01-arch",
				ChapterName:     "Ch. 1 · Architecture",
				Excerpt:         "Remove temporary debug log.",
			},
		},
		BoardOwners: []renderer.BoardOwnerFilterView{
			{Name: "Alice Chen", Count: 1},
			{Name: "Bob Rivera", Count: 2},
			{Name: "Carol Park", Count: 1},
		},
	}

	data := renderer.BuildBoardPageData(book, "https://docs.example.com")
	if len(data.TodoItems) != 1 || len(data.CommentItems) != 1 || len(data.QuestionItems) != 1 || data.OverdueCount != 1 {
		t.Fatalf("unexpected board page buckets: todos=%d comments=%d questions=%d overdue=%d",
			len(data.TodoItems), len(data.CommentItems), len(data.QuestionItems), data.OverdueCount)
	}

	out, err := renderer.RenderBoardPage(data)
	if err != nil {
		t.Fatalf("RenderBoardPage: %v", err)
	}
	html := string(out)
	for _, want := range []string{
		`lang="ko"`,
		`href="` + customURL + `"`,
		"작업 보드",
		"할 일",
		"리뷰 코멘트",
		"열린 질문",
		"최근 14일 해결",
		`id="statQuestionTotal"`,
		`id="statOverdueTotal"`,
		"2026년 11월 1일",
		"38일 경과",
		"+1",
		"AI 프롬프트 복사",
		`data-owners="|bob rivera|alice chen|"`,
		`class="board-table-badges"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("board HTML missing expected substring %q", want)
		}
	}
}
