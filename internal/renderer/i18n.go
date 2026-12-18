package renderer

import (
	"fmt"
	"strings"
	"time"
)

// NormalizeUILocale resolves a book language tag to a supported UI chrome locale ("en" or "ko").
func NormalizeUILocale(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	if strings.HasPrefix(l, "ko") {
		return "ko"
	}
	return "en"
}

var uiStrings = map[string]map[string]string{
	"en": {
		"skip_to_main":                  "Skip to main content",
		"close_toc":                     "Close Table of Contents",
		"toggle_toc":                    "Toggle Table of Contents",
		"contents":                      "Contents",
		"search_placeholder":            "Search chapters & concepts…",
		"search_aria":                   "Search chapters and concepts",
		"timeline":                      "Timeline",
		"board":                         "Board",
		"toc":                           "Table of Contents",
		"studio_export":                 "Editorial Studio & Export",
		"setup_guide":                   "Co-Author AI Setup Guide",
		"style_guide":                   "Style Guide & Rules",
		"commit_log":                    "Git Commit Log",
		"full_print":                    "US-Letter Full Book Print View",
		"history_blame":                 "History & Blame",
		"save_pdf":                      "Save PDF",
		"save_slides_pdf":               "Save Slides PDF",
		"save_slides_pdf_title":         "Save only the 16:9 slides as PDF without notes or comments",
		"theme_system":                  "◐ System",
		"theme_light":                   "☀ Light",
		"theme_sepia":                   "📖 Sepia",
		"theme_dark":                    "☾ Dark",
		"theme_label":                   "Color Theme",
		"open_callouts":                 "Open Callouts",
		"view_all_board":                "Open Action Board →",
		"board_title":                   "Action Board",
		"board_lead":                    "Live work-tracking board derived from editorial callouts across chapters and Git-resolved history. Humans filter and inspect here; AI agents update chapters via MCP.",
		"board_stat_open":               "Open",
		"board_stat_todos":              "TODOs",
		"board_stat_comments":           "Comments",
		"board_stat_questions":          "Questions",
		"board_stat_overdue":            "Overdue 14d+",
		"board_stat_resolved":           "Resolved 14d",
		"board_col_todos":               "Open TODOs",
		"board_col_comments":            "Review Comments",
		"board_col_questions":           "Open Questions",
		"board_col_resolved":            "Resolved Last 14d",
		"board_view_kanban":             "Kanban",
		"board_view_list":               "Table",
		"board_all_owners":              "All Owners",
		"board_all_chapters":            "All Chapters",
		"board_filter_search":           "Filter cards by text, owner, or chapter…",
		"board_only_overdue":            "Overdue 14d+",
		"board_copy_prompt":             "Copy AI Prompt",
		"board_copied":                  "Copied",
		"board_empty":                   "No matching items.",
		"board_resolved_by":             "Resolved by",
		"board_overdue_suffix":          "d · overdue",
		"back_timeline":                 "← Timeline",
		"col_type":                      "Type",
		"col_summary":                   "Summary",
		"col_owner":                     "Owner",
		"col_chapter":                   "Chapter",
		"col_date":                      "Date",
		"col_action":                    "Action",
		"author_singular":               "Author",
		"author_plural":                 "Co-Authors",
		"powered_by":                    "Powered by",
		"copy_permalink":                "🔗 Copy Permalink",
		"permalink_copied":              "✓ Permalink Copied",
		"prev_chapter":                  "← Previous Chapter",
		"next_chapter":                  "Next Chapter →",
		"back_to_reader":                "← Back to Reader",
		"chapter_singular":              "chapter",
		"chapter_plural":                "chapters",
		"milestone_singular":            "milestone",
		"milestone_plural":              "milestones",
		"commit_singular":               "commit",
		"commit_plural":                 "commits",
		"words_unit":                    "words",
		"recent_updates":                "Recent Updates",
		"active_session":                "Active session:",
		"commit_log_arrow":              "Git Commit Log →",
		"rss_feed":                      "RSS Feed",
		"timeline_lead_suffix":          ", grouped by topic and editing session with minor copy-edits filtered out.",
		"timeline_lead_prefix":          "Recent changes across ",
		"timeline_fallback_lead_prefix": "Recent Git commits across ",
		"timeline_fallback_lead_suffix": ", listed chronologically from the repository.",
		"timeline_llm_hint_lead":        "Optional AI summaries:",
		"timeline_llm_hint_body":        "Showing raw Git commits. Configure Gemini or Vertex AI (--gemini-api-key or --vertex-project) to synthesize grouped change milestones.",
		"audit_trail":                   "Audit Trail",
		"start_reading":                 "Start Reading →",
		"search_book":                   "Search Book",
		"search_input_ph":               "Search chapters by keyword, phrase, or [TODO…",
		"search_all_chapters":           "All chapters",
		"search_btn":                    "Search",
		"search_empty_prefix":           "No matching chapters found for ",
		"agent_activity":                "Agent Activity",
		"col_revision":                  "Revision",
		"col_author":                    "Author",
		"col_timestamp_utc":             "UTC Timestamp",
		"col_modified_chapters":         "Modified Chapters",
		"back_to_chapter":               "← Back to Chapter",
		"git_provenance":                "Git Provenance & Unified Diffs",
		"section_blame":                 "Section-Level Git Blame",
		"chapter_commits":               "Chapter Commits & Unified Diffs",
		"unified_diff":                  "Unified Diff",
		"open_snapshot":                 "Open Snapshot →",
		"no_blame":                      "No section blame records available.",
		"graph":                         "Knowledge Graph",
		"graph_subtitle":                "Derived from src/ONTOLOGY.json, explicit /chapters links, and entity alias mentions.",
		"graph_filter_query":            "Filter nodes or aliases…",
		"graph_all_origins":             "All origins",
		"graph_all_entity_types":        "All entity types",
		"graph_all_relation_types":      "All relation types",
		"graph_apply_filters":           "Filter",
		"graph_entities":                "Entities & Chapters",
		"graph_edges":                   "Relationships",
		"graph_empty":                   "No graph nodes or edges match the current filters.",
		"graph_show_chapters":           "Show Chapters",
		"chapter_linked_entities":       "Linked Entities",
		"chapter_backlinks":             "Backlinks",
		"chapter_outgoing_links":        "Outgoing Links",
		"chapter_graph_footer_title":    "Linked Entities & Backlinks",
		"chapter_explore_graph":         "Explore Knowledge Graph →",
	},
	"ko": {
		"skip_to_main":                  "본문으로 건너뛰기",
		"close_toc":                     "목차 닫기",
		"toggle_toc":                    "목차 열기/닫기",
		"contents":                      "목차",
		"search_placeholder":            "문서 및 개념 검색…",
		"search_aria":                   "문서 및 개념 검색",
		"timeline":                      "타임라인",
		"board":                         "보드",
		"toc":                           "목차",
		"studio_export":                 "스튜디오 및 내보내기",
		"setup_guide":                   "AI 에이전트 설정 가이드",
		"style_guide":                   "작성 원칙 및 스타일 가이드",
		"commit_log":                    "수정 이력",
		"full_print":                    "전체 PDF 인쇄",
		"history_blame":                 "이 문서 이력",
		"save_pdf":                      "PDF로 저장",
		"save_slides_pdf":               "슬라이드 PDF 저장",
		"save_slides_pdf_title":         "노트와 코멘트를 제외하고 16:9 슬라이드만 PDF로 저장",
		"theme_system":                  "◐ 시스템",
		"theme_light":                   "☀ 밝게",
		"theme_sepia":                   "📖 세피아",
		"theme_dark":                    "☾ 어둡게",
		"theme_label":                   "화면 테마",
		"open_callouts":                 "열린 작업 및 코멘트",
		"view_all_board":                "전체 보드 보기 →",
		"board_title":                   "작업 보드",
		"board_lead":                    "모든 문서의 TODO, 코멘트, 질문과 Git 해결 이력을 자동 집계한 작업 보드입니다. 웹에서 필터링하고 확인하며, 실제 수정과 해결은 AI 에이전트가 MCP로 처리합니다.",
		"board_stat_open":               "열림",
		"board_stat_todos":              "할 일",
		"board_stat_comments":           "코멘트",
		"board_stat_questions":          "질문",
		"board_stat_overdue":            "14일 초과",
		"board_stat_resolved":           "최근 14일 해결",
		"board_col_todos":               "할 일",
		"board_col_comments":            "리뷰 코멘트",
		"board_col_questions":           "열린 질문",
		"board_col_resolved":            "최근 14일 해결",
		"board_view_kanban":             "칸반",
		"board_view_list":               "테이블",
		"board_all_owners":              "전체 담당자",
		"board_all_chapters":            "전체 문서",
		"board_filter_search":           "내용, 담당자, 문서명으로 필터…",
		"board_only_overdue":            "14일 초과만",
		"board_copy_prompt":             "AI 프롬프트 복사",
		"board_copied":                  "복사됨",
		"board_empty":                   "해당하는 항목이 없습니다.",
		"board_resolved_by":             "해결:",
		"board_overdue_suffix":          "일 경과",
		"back_timeline":                 "← 타임라인",
		"col_type":                      "유형",
		"col_summary":                   "내용",
		"col_owner":                     "담당자",
		"col_chapter":                   "문서",
		"col_date":                      "날짜",
		"col_action":                    "작업",
		"author_singular":               "작성자",
		"author_plural":                 "공동 작성자",
		"powered_by":                    "Powered by",
		"copy_permalink":                "🔗 영구 링크 복사",
		"permalink_copied":              "✓ 영구 링크 복사됨",
		"prev_chapter":                  "← 이전 문서",
		"next_chapter":                  "다음 문서 →",
		"back_to_reader":                "← 리더로 돌아가기",
		"chapter_singular":              "문서",
		"chapter_plural":                "문서",
		"milestone_singular":            "마일스톤",
		"milestone_plural":              "마일스톤",
		"commit_singular":               "커밋",
		"commit_plural":                 "커밋",
		"words_unit":                    "단어",
		"recent_updates":                "최근 업데이트",
		"active_session":                "진행 중인 세션:",
		"commit_log_arrow":              "수정 이력 →",
		"rss_feed":                      "RSS 피드",
		"timeline_lead_prefix":          "",
		"timeline_lead_suffix":          "의 최근 변경 내역을 주제와 편집 세션 단위로 정리했습니다.",
		"timeline_fallback_lead_prefix": "",
		"timeline_fallback_lead_suffix": "의 최근 Git 커밋 이력을 시간순으로 표시합니다.",
		"timeline_llm_hint_lead":        "AI 요약 타임라인 옵션:",
		"timeline_llm_hint_body":        "현재 최근 Git 커밋을 그대로 표시합니다. Gemini 또는 Vertex AI(--gemini-api-key 또는 --vertex-project)를 설정하면 변경 내역을 주제별 요약 타임라인으로 자동 정리합니다.",
		"audit_trail":                   "감사 로그",
		"start_reading":                 "읽기 시작 →",
		"search_book":                   "문서 검색",
		"search_input_ph":               "전체 문서에서 키워드, 구문, [TODO 등을 검색하세요…",
		"search_all_chapters":           "전체 문서",
		"search_btn":                    "검색",
		"search_empty_prefix":           "일치하는 문서를 찾지 못했습니다: ",
		"agent_activity":                "에이전트 활동",
		"col_revision":                  "리비전",
		"col_author":                    "작성자",
		"col_timestamp_utc":             "UTC 시각",
		"col_modified_chapters":         "변경된 문서",
		"back_to_chapter":               "← 문서로 돌아가기",
		"git_provenance":                "Git 수정 이력 및 변경 비교",
		"section_blame":                 "섹션별 작성자 이력",
		"chapter_commits":               "문서 커밋 및 변경 비교",
		"unified_diff":                  "변경 내역",
		"open_snapshot":                 "스냅샷 열기 →",
		"no_blame":                      "섹션별 이력 정보가 없습니다.",
		"graph":                         "지식 그래프",
		"graph_subtitle":                "src/ONTOLOGY.json, 명시적 /chapters 링크, 엔티티 별칭 언급에서 자동 생성됩니다.",
		"graph_filter_query":            "노드 또는 별칭 검색…",
		"graph_all_origins":             "모든 출처",
		"graph_all_entity_types":        "모든 엔티티 유형",
		"graph_all_relation_types":      "모든 관계 유형",
		"graph_apply_filters":           "필터 적용",
		"graph_entities":                "엔티티 및 문서",
		"graph_edges":                   "관계 목록",
		"graph_empty":                   "현재 필터에 일치하는 노드나 관계가 없습니다.",
		"graph_show_chapters":           "문서 표시",
		"chapter_linked_entities":       "연결된 엔티티",
		"chapter_backlinks":             "백링크",
		"chapter_outgoing_links":        "나가는 링크",
		"chapter_graph_footer_title":    "연결된 엔티티 및 백링크",
		"chapter_explore_graph":         "지식 그래프 탐색 →",
	},
}

// UIText returns a localized UI chrome string for the given book language tag and key.
func UIText(lang, key string) string {
	loc := NormalizeUILocale(lang)
	if dict, ok := uiStrings[loc]; ok {
		if val, found := dict[key]; found {
			return val
		}
	}
	if val, found := uiStrings["en"][key]; found {
		return val
	}
	return key
}

// FormatLocalizedDate formats a YYYY-MM-DD or RFC3339 date according to the UI locale.
func FormatLocalizedDate(lang, iso string) string {
	s := strings.TrimSpace(iso)
	if s == "" {
		return ""
	}
	var t time.Time
	var err error
	if len(s) >= 10 {
		t, err = time.Parse("2006-01-02", s[:10])
	} else {
		err = fmt.Errorf("short date")
	}
	if err != nil {
		return s
	}
	if NormalizeUILocale(lang) == "ko" {
		return fmt.Sprintf("%d년 %d월 %d일", t.Year(), int(t.Month()), t.Day())
	}
	return t.Format("Jan 2, 2006")
}
