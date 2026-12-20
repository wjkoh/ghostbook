package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/wjkoh/ghostbook/internal/renderer"
)

// RecommendedMaxSVGBytes is the lean-context soft target for fenced SVG figures
// (hard sanitizer cap remains renderer.MaxSVGBytes = 128 KiB).
const RecommendedMaxSVGBytes = 15 * 1024

var (
	headingPrefixLintRe = regexp.MustCompile(`(?i)^(?:(?:chapter|section|appendix)\s+[a-z0-9]+(?:\.[a-z0-9]+)*\s*[:.\-–—]\s*|(?:introduction|preface|foreword|prologue|epilogue)\s*:\s*|\d+(?:\.\d+)*\s*[:.\-–—]\s*|\d+(?:\.\d+)+\s+)`)
	mdLinkTargetRe      = regexp.MustCompile(`!?\[[^\]]*\]\(\s*(?:<([^>\n]+)>|([^)\s]+))`)
	mdRefLinkTargetRe   = regexp.MustCompile(`^\s*\[[^\]]+\]:\s*(?:<([^>\n]+)>|(\S+))`)
	htmlSrcHrefRe       = regexp.MustCompile(`(?i)\b(?:src|href)\s*=\s*(?:"([^"]+)"|'([^']+)'|([^\s>"']+))`)
)

func stripInlineCodeSpans(line string) string {
	if !strings.Contains(line, "`") {
		return line
	}
	var b strings.Builder
	b.Grow(len(line))
	for i := 0; i < len(line); {
		if line[i] != '`' {
			b.WriteByte(line[i])
			i++
			continue
		}
		tickCount := 0
		for i+tickCount < len(line) && line[i+tickCount] == '`' {
			tickCount++
		}
		delim := strings.Repeat("`", tickCount)
		closeIdx := strings.Index(line[i+tickCount:], delim)
		if closeIdx < 0 {
			b.WriteString(delim)
			i += tickCount
			continue
		}
		i += tickCount + closeIdx + tickCount
	}
	return b.String()
}

func isForbiddenBinaryOrLocalTarget(raw string) bool {
	t := strings.TrimSpace(strings.Trim(raw, `<>'"`))
	if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "?") {
		return false
	}
	lower := strings.ToLower(t)
	if strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "mailto:") ||
		strings.HasPrefix(lower, "/static/") {
		return false
	}
	if strings.HasPrefix(lower, "data:image/") ||
		strings.HasPrefix(lower, "data:application/pdf") ||
		strings.HasPrefix(lower, "file://") {
		return true
	}
	for _, prefix := range []string{"/users/", "/home/", "/tmp/", "/var/", "/private/", "/volumes/"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	if len(t) >= 3 && ((t[0] >= 'A' && t[0] <= 'Z') || (t[0] >= 'a' && t[0] <= 'z')) && t[1] == ':' && (t[2] == '\\' || t[2] == '/') {
		return true
	}
	pathOnly := lower
	if idx := strings.IndexAny(pathOnly, "?#"); idx >= 0 {
		pathOnly = pathOnly[:idx]
	}
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".tif", ".tiff", ".heic", ".pdf"} {
		if strings.HasSuffix(pathOnly, ext) {
			return true
		}
	}
	return false
}

func extractForbiddenBinaryTargets(md string) []string {
	var found []string
	inFence := false
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		if isMarkdownCodeFence(trimmed) {
			inFence = !inFence
			continue
		}
		if inFence || trimmed == "" {
			continue
		}
		cleaned := stripInlineCodeSpans(line)
		for _, m := range mdLinkTargetRe.FindAllStringSubmatch(cleaned, -1) {
			target := m[1]
			if target == "" {
				target = m[2]
			}
			if isForbiddenBinaryOrLocalTarget(target) {
				found = append(found, strings.TrimSpace(target))
			}
		}
		if m := mdRefLinkTargetRe.FindStringSubmatch(cleaned); m != nil {
			target := m[1]
			if target == "" {
				target = m[2]
			}
			if isForbiddenBinaryOrLocalTarget(target) {
				found = append(found, strings.TrimSpace(target))
			}
		}
		for _, m := range htmlSrcHrefRe.FindAllStringSubmatch(cleaned, -1) {
			target := m[1]
			if target == "" {
				target = m[2]
			}
			if target == "" {
				target = m[3]
			}
			if isForbiddenBinaryOrLocalTarget(target) {
				found = append(found, strings.TrimSpace(target))
			}
		}
	}
	return found
}

// ValidateMarkdownBinaryEmbedsDelta rejects newly introduced base64 binary data URIs,
// local workstation paths, and unhosted relative image/PDF embeds or links outside code blocks,
// wrapping ErrInvalidArgument so MCP surfaces the actionable reconstruction guide to AI agents.
func ValidateMarkdownBinaryEmbedsDelta(slug, currentContent, updatedContent string) error {
	if strings.EqualFold(slug, "STYLE_GUIDE") || strings.EqualFold(slug, "SUMMARY") || strings.EqualFold(slug, "BOOK_CONFIG") {
		return nil
	}
	prevCounts := make(map[string]int)
	for _, target := range extractForbiddenBinaryTargets(currentContent) {
		prevCounts[target]++
	}
	seenCounts := make(map[string]int)
	for _, target := range extractForbiddenBinaryTargets(updatedContent) {
		seenCounts[target]++
		if seenCounts[target] > prevCounts[target] {
			return fmt.Errorf(
				"%w: embedded base64 binaries and local or unhosted image/PDF paths (%s) are not supported. GhostBook is text-native: reconstruct tables as Markdown, flows as fenced mermaid, charts as clean fenced svg targeting under 15 KB with real <text> labels, <title>, and <desc>, and photos as factual text captions or external https:// links, then retry",
				ErrInvalidArgument,
				truncateUTF8(target, 64),
			)
		}
	}
	return nil
}

func isMarkdownH1ToH3Line(trimmed string) bool {
	return strings.HasPrefix(trimmed, "# ") || strings.HasPrefix(trimmed, "## ") || strings.HasPrefix(trimmed, "### ")
}

// LintChapterMarkdown performs non-blocking editorial checks against STYLE_GUIDE.md
// using the default heading and em-dash rules plus any optional banned words.
func LintChapterMarkdown(slug, md string, bannedWordsOpt ...[]string) []string {
	cfg := EffectiveLintConfig{
		MaxHeadingChars: DefaultMaxHeadingChars,
		ForbidEmDash:    true,
	}
	if len(bannedWordsOpt) > 0 {
		cfg.BannedWords = bannedWordsOpt[0]
	}
	return LintChapterMarkdownWithConfig(slug, md, cfg)
}

// LintChapterMarkdownWithConfig performs non-blocking editorial checks using the
// active book-level EffectiveLintConfig resolved from defaults and optional src/book.json.
func LintChapterMarkdownWithConfig(slug, md string, cfg EffectiveLintConfig) []string {
	if strings.EqualFold(slug, "STYLE_GUIDE") || strings.EqualFold(slug, "SUMMARY") || strings.EqualFold(slug, "BOOK_CONFIG") {
		return nil
	}
	type bannedPattern struct {
		word string
		re   *regexp.Regexp
	}
	var banned []bannedPattern
	for _, w := range cfg.BannedWords {
		if clean := strings.ToLower(strings.TrimSpace(w)); clean != "" {
			if re, err := regexp.Compile(`(?i)\b` + regexp.QuoteMeta(clean) + `\b`); err == nil {
				banned = append(banned, bannedPattern{word: clean, re: re})
			}
		}
	}
	var warnings []string
	inFence := false
	emDashReported := false
	bannedReported := make(map[string]bool)

	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		if isMarkdownCodeFence(trimmed) {
			inFence = !inFence
			continue
		}
		if inFence || trimmed == "" {
			continue
		}
		if cfg.MaxHeadingChars > 0 && isMarkdownH1ToH3Line(trimmed) {
			rawTitle := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
			coreTitle := strings.TrimSpace(headingPrefixLintRe.ReplaceAllString(rawTitle, ""))
			if utf8.RuneCountInString(coreTitle) > cfg.MaxHeadingChars {
				warnings = append(warnings, fmt.Sprintf("Rule 1 (Concise Headings <= %d chars): heading %q is %d chars after prefix", cfg.MaxHeadingChars, rawTitle, utf8.RuneCountInString(coreTitle)))
			}
		}
		for _, bp := range banned {
			if !bannedReported[bp.word] && bp.re.MatchString(trimmed) {
				bannedReported[bp.word] = true
				warnings = append(warnings, fmt.Sprintf("Rule 6 (Terminology): avoid the configured banned term %q", bp.word))
			}
		}
		if cfg.ForbidEmDash && !emDashReported && !strings.HasPrefix(trimmed, "|") && strings.Contains(trimmed, "—") {
			emDashReported = true
			warnings = append(warnings, "Rule 5 (Punctuation Discipline): avoid em dashes (—) in narrative prose")
		}
	}

	for idx, rawSVG := range renderer.ExtractSVGFigures(md) {
		figNum := idx + 1
		fig, err := renderer.SanitizeSVG(rawSVG)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("SVG Figure %d: invalid SVG (%v)", figNum, err))
			continue
		}
		if len(fig.Stripped) > 0 {
			warnings = append(warnings, fmt.Sprintf("SVG Figure %d: stripped disallowed constructs (%s)", figNum, strings.Join(fig.Stripped, ", ")))
		}
		if !fig.HasViewBox {
			warnings = append(warnings, fmt.Sprintf("SVG Figure %d: add a viewBox attribute on <svg> for responsive scaling", figNum))
		}
		if fig.Title == "" && fig.AltText == "Vector figure" {
			warnings = append(warnings, fmt.Sprintf("SVG Figure %d: add a <title> or aria-label for accessibility and AI search", figNum))
		}
		if len(rawSVG) > RecommendedMaxSVGBytes {
			warnings = append(warnings, fmt.Sprintf("SVG Figure %d: %d KiB exceeds 15 KiB lean-context target (hard cap 128 KiB); prefer real <text> elements over outlined paths", figNum, (len(rawSVG)+1023)/1024))
		}
	}
	return warnings
}

func buildInlineDiffPreview(slug string, hunks []ChapterPatchHunk) string {
	var buf bytes.Buffer
	relPath := srcRelPathForSlug(slug)
	fmt.Fprintf(&buf, "--- a/%s\n+++ b/%s\n", relPath, relPath)
	for _, h := range hunks {
		fmt.Fprintf(&buf, "@@ surgical patch @@\n")
		for _, line := range strings.Split(h.OldText, "\n") {
			fmt.Fprintf(&buf, "-%s\n", line)
		}
		for _, line := range strings.Split(h.NewText, "\n") {
			fmt.Fprintf(&buf, "+%s\n", line)
		}
	}
	return buf.String()
}

func buildTextDiffPreview(relPath, before, after string) string {
	oldLines := splitContentLines(before)
	newLines := splitContentLines(after)
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "--- a/%s\n+++ b/%s\n", relPath, relPath)
	// Trim common prefix and suffix for a concise diff preview.
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd := len(oldLines)
	newEnd := len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}
	if prefix == oldEnd && prefix == newEnd {
		return buf.String()
	}
	fmt.Fprintf(&buf, "@@ -%d,%d +%d,%d @@\n", prefix+1, oldEnd-prefix, prefix+1, newEnd-prefix)
	for i := prefix; i < oldEnd; i++ {
		fmt.Fprintf(&buf, "-%s\n", oldLines[i])
	}
	for i := prefix; i < newEnd; i++ {
		fmt.Fprintf(&buf, "+%s\n", newLines[i])
	}
	return buf.String()
}

func splitContentLines(content string) []string {
	if content == "" {
		return nil
	}
	trimmed := strings.TrimSuffix(content, "\n")
	return strings.Split(trimmed, "\n")
}

func parseATXHeading(line string) (level int, text string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "#") {
		return 0, "", false
	}
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level < 1 || level > 6 || level >= len(trimmed) || (trimmed[level] != ' ' && trimmed[level] != '\t') {
		return 0, "", false
	}
	rest := strings.TrimSpace(trimmed[level:])
	rest = strings.TrimSpace(strings.TrimRight(rest, "#"))
	if rest == "" {
		return 0, "", false
	}
	return level, rest, true
}

func validateReadChapterSliceInput(in *ReadChapterInput) error {
	heading := strings.TrimSpace(in.SectionHeading)
	hasLineBounds := in.StartLine != 0 || in.EndLine != 0
	if heading != "" && hasLineBounds {
		return fmt.Errorf("%w: section_heading cannot be combined with start_line or end_line", ErrInvalidArgument)
	}
	if in.StartLine < 0 || in.EndLine < 0 {
		return fmt.Errorf("%w: start_line and end_line must be >= 0", ErrInvalidArgument)
	}
	if in.StartLine > 0 && in.EndLine > 0 && in.EndLine < in.StartLine {
		return fmt.Errorf("%w: end_line (%d) must be >= start_line (%d)", ErrInvalidArgument, in.EndLine, in.StartLine)
	}
	return nil
}

func applyReadChapterSlice(out *ReadChapterOutput, in *ReadChapterInput) error {
	if out == nil || in == nil {
		return nil
	}
	lines := splitContentLines(out.ContentMarkdown)
	totalLines := int32(len(lines))
	out.TotalLines = totalLines

	heading := strings.TrimSpace(in.SectionHeading)
	hasLineBounds := in.StartLine > 0 || in.EndLine > 0

	if heading == "" && !hasLineBounds {
		if totalLines > 0 {
			out.ReturnedStartLine = 1
			out.ReturnedEndLine = totalLines
		}
		out.Truncated = false
		return nil
	}

	if totalLines == 0 {
		if heading != "" {
			return fmt.Errorf("%w: section heading %q not found in %s", ErrNotFound, in.SectionHeading, out.Slug)
		}
		return fmt.Errorf("%w: line range out of bounds for empty chapter %s", ErrInvalidArgument, out.Slug)
	}

	var startLine, endLine int32
	if heading != "" {
		target := strings.TrimSpace(strings.TrimLeft(heading, "#"))
		target = strings.TrimSpace(strings.TrimRight(target, "#"))
		inFence := false
		matchLevel := 0
		for idx, line := range lines {
			if isMarkdownCodeFence(strings.TrimSpace(line)) {
				inFence = !inFence
				continue
			}
			if inFence {
				continue
			}
			lvl, text, ok := parseATXHeading(line)
			if !ok {
				continue
			}
			if startLine == 0 {
				if strings.EqualFold(text, target) {
					startLine = int32(idx + 1)
					matchLevel = lvl
				}
			} else if lvl <= matchLevel {
				endLine = int32(idx)
				break
			}
		}
		if startLine == 0 {
			return fmt.Errorf("%w: section heading %q not found in %s", ErrNotFound, in.SectionHeading, out.Slug)
		}
		if endLine == 0 {
			endLine = totalLines
		}
	} else {
		startLine = in.StartLine
		if startLine == 0 {
			startLine = 1
		}
		if startLine > totalLines {
			return fmt.Errorf("%w: start_line (%d) exceeds total_lines (%d) in %s", ErrInvalidArgument, startLine, totalLines, out.Slug)
		}
		endLine = in.EndLine
		if endLine == 0 || endLine > totalLines {
			endLine = totalLines
		}
	}

	sliced := strings.Join(lines[startLine-1:endLine], "\n")
	if strings.HasSuffix(out.ContentMarkdown, "\n") {
		sliced += "\n"
	}
	out.ContentMarkdown = sliced
	out.ReturnedStartLine = startLine
	out.ReturnedEndLine = endLine
	out.Truncated = startLine > 1 || endLine < totalLines
	return nil
}

func (e *BookEngine) verifyOptimisticRevisionLocked(relPath, expectedRaw, currentContent string) (string, error) {
	lastCommit, err := e.latestCommitForFileLocked(relPath)
	if err != nil {
		return "", err
	}
	headCommit, err := e.headCommitLocked()
	if err != nil {
		return "", err
	}
	currentFileSHA := lastCommit.Hash.String()
	currentHeadSHA := headCommit.Hash.String()

	expected := strings.TrimSpace(strings.ToLower(expectedRaw))
	if expected == "" {
		return currentFileSHA, nil
	}
	if _, isRevNum := parseRevisionNumber(expected); isRevNum && strings.HasPrefix(expected, "r") {
		if resolved, rErr := e.resolveCommitByPrefixLocked(expected); rErr == nil {
			resolvedSHA := resolved.Hash.String()
			if resolvedSHA == currentFileSHA || resolvedSHA == currentHeadSHA {
				return currentFileSHA, nil
			}
		}
	}
	if len(expected) >= 4 && (strings.HasPrefix(strings.ToLower(currentFileSHA), expected) ||
		strings.HasPrefix(strings.ToLower(currentHeadSHA), expected)) {
		return currentFileSHA, nil
	}
	if _, isRevNum := parseRevisionNumber(expected); isRevNum {
		if resolved, rErr := e.resolveCommitByPrefixLocked(expected); rErr == nil {
			resolvedSHA := resolved.Hash.String()
			if resolvedSHA == currentFileSHA || resolvedSHA == currentHeadSHA {
				return currentFileSHA, nil
			}
		}
	}
	return "", fmt.Errorf("%w: expected %s but chapter is at revision %s (latest text: %s)",
		ErrRevisionConflict, expected, shortSHA(currentFileSHA), truncateUTF8(currentContent, 400))
}

func applyChapterPatchText(slug, currentContent, oldText, newText, currentFileSHA string) (string, string, error) {
	if oldText == "*" {
		if strings.TrimSpace(newText) == "" {
			return "", "", fmt.Errorf("%w: new_text must not be empty when replacing full chapter", ErrInvalidArgument)
		}
		if !strings.HasSuffix(newText, "\n") {
			newText += "\n"
		}
		return currentContent, newText, nil
	}
	occurrences := strings.Count(currentContent, oldText)
	if occurrences == 0 {
		return "", "", fmt.Errorf("%w (current revision %s; excerpt: %s)",
			ErrPatchNotFound, shortSHA(currentFileSHA), truncateUTF8(currentContent, 400))
	}
	if occurrences > 1 {
		return "", "", fmt.Errorf("%w: matched %d occurrences in %s", ErrPatchAmbiguous, occurrences, slug)
	}
	return oldText, strings.Replace(currentContent, oldText, newText, 1), nil
}

func collectPatchHunks(in *PatchChapterInput) ([]ChapterPatchHunk, error) {
	var hunks []ChapterPatchHunk
	if strings.TrimSpace(in.OldText) != "" {
		hunks = append(hunks, ChapterPatchHunk{
			OldText: in.OldText,
			NewText: in.NewText,
		})
	}
	for _, h := range in.Patches {
		if strings.TrimSpace(h.OldText) == "" {
			return nil, fmt.Errorf("%w: old_text in patches must not be empty", ErrInvalidArgument)
		}
		hunks = append(hunks, h)
	}
	if len(hunks) == 0 {
		return nil, fmt.Errorf("%w: old_text (or patches array) must not be empty", ErrInvalidArgument)
	}
	return hunks, nil
}

func (e *BookEngine) verifyHeadRevisionLocked(expectedRaw, currentContent string) (string, error) {
	headCommit, err := e.headCommitLocked()
	if err != nil {
		return "", err
	}
	currentHeadSHA := headCommit.Hash.String()
	expected := strings.TrimSpace(strings.ToLower(expectedRaw))
	if expected == "" {
		return currentHeadSHA, nil
	}
	if _, isRevNum := parseRevisionNumber(expected); isRevNum && strings.HasPrefix(expected, "r") {
		if resolved, rErr := e.resolveCommitByPrefixLocked(expected); rErr == nil {
			if resolved.Hash.String() == currentHeadSHA {
				return currentHeadSHA, nil
			}
		}
	}
	if len(expected) >= 4 && strings.HasPrefix(strings.ToLower(currentHeadSHA), expected) {
		return currentHeadSHA, nil
	}
	return "", fmt.Errorf("%w: expected %s but repository HEAD is at revision %s (latest text: %s)",
		ErrRevisionConflict, expected, shortSHA(currentHeadSHA), truncateUTF8(currentContent, 400))
}

func (e *BookEngine) PatchChapter(ctx context.Context, in *PatchChapterInput) (*PatchChapterOutput, error) {
	if in == nil {
		return nil, fmt.Errorf("%w: nil input", ErrInvalidArgument)
	}
	slug, isMeta, err := NormalizeChapterOrMetaSlug(in.Slug)
	if err != nil {
		return nil, err
	}
	if slug == "ONTOLOGY" {
		return nil, fmt.Errorf("%w: ONTOLOGY cannot be edited with patch_chapter; use update_ontology for validated, canonically sorted ontology mutations", ErrInvalidArgument)
	}
	if err := requireWriteChapterScope(ctx, slug); err != nil {
		return nil, err
	}
	hunks, err := collectPatchHunks(in)
	if err != nil {
		return nil, err
	}
	commitMsg := strings.TrimSpace(in.CommitMessage)
	if commitMsg == "" {
		commitMsg = fmt.Sprintf("Update %s", slug)
	}
	author := e.resolveEffectiveAuthor(ctx, in.AuthorName)

	e.mu.Lock()
	defer e.mu.Unlock()

	filename := srcFilenameForSlug(slug)
	relPath := srcRelPathForSlug(slug)
	fullPath := filepath.Join(e.repoDir, "src", filename)
	existedOnDisk := true
	rawBytes, err := e.readSrcFileSafe(filename)
	if err != nil {
		if os.IsNotExist(err) && (slug == "BOOK_CONFIG" || slug == "STYLE_GUIDE") {
			existedOnDisk = false
			if slug == "BOOK_CONFIG" {
				rawBytes = []byte(FormatEffectiveBookConfigJSON(e.EffectiveConfig()))
			} else {
				rawBytes = []byte(strings.TrimSpace(defaultStyleGuideMarkdown) + "\n")
			}
		} else if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, slug)
		} else {
			return nil, err
		}
	}
	currentContent := string(rawBytes)

	var currentFileSHA string
	if existedOnDisk {
		currentFileSHA, err = e.verifyOptimisticRevisionLocked(relPath, in.ExpectedRevisionSHA, currentContent)
	} else {
		currentFileSHA, err = e.verifyHeadRevisionLocked(in.ExpectedRevisionSHA, currentContent)
	}
	if err != nil {
		return nil, err
	}

	updatedContent := currentContent
	appliedHunks := make([]ChapterPatchHunk, 0, len(hunks))
	for _, h := range hunks {
		diffOld, nextContent, pErr := applyChapterPatchText(slug, updatedContent, h.OldText, h.NewText, currentFileSHA)
		if pErr != nil {
			return nil, pErr
		}
		updatedContent = nextContent
		appliedHunks = append(appliedHunks, ChapterPatchHunk{OldText: diffOld, NewText: h.NewText})
	}
	if existedOnDisk && updatedContent == currentContent {
		return nil, fmt.Errorf("%w: patch produced no changes in %s", ErrInvalidArgument, slug)
	}
	if slug == "BOOK_CONFIG" {
		if _, valErr := ParseAndValidateBookConfig([]byte(updatedContent)); valErr != nil {
			return nil, valErr
		}
	}
	if !isMeta {
		if valErr := ValidateMarkdownBinaryEmbedsDelta(slug, currentContent, updatedContent); valErr != nil {
			return nil, valErr
		}
	}
	if in.DryRun {
		return &PatchChapterOutput{
			Slug:           slug,
			NewRevisionSHA: "",
			CommittedBy:    fmt.Sprintf("%s <%s>", author.DisplayName, author.GitEmail),
			DiffPreview:    buildInlineDiffPreview(slug, appliedHunks),
			LiveChapterURL: e.liveURLForSlug(slug),
			StyleWarnings:  LintChapterMarkdownWithConfig(slug, updatedContent, e.LintConfig()),
			DryRun:         true,
		}, nil
	}
	if err := e.writeSrcFileSafe(filename, []byte(updatedContent)); err != nil {
		return nil, err
	}

	commitPaths := []string{relPath}
	if !isMeta {
		oldH1 := extractMarkdownH1(currentContent)
		newH1 := extractMarkdownH1(updatedContent)
		if newH1 != "" && newH1 != oldH1 {
			if rawSummary, sumErr := e.readSrcFileSafe("SUMMARY.md"); sumErr == nil {
				updatedSummary := rewriteSummaryForRename(string(rawSummary), slug, slug, newH1)
				if updatedSummary != string(rawSummary) {
					if err := e.writeSrcFileSafe("SUMMARY.md", []byte(updatedSummary)); err != nil {
						e.resetWorktreeLocked()
						return nil, err
					}
					commitPaths = append(commitPaths, "src/SUMMARY.md")
				}
			}
		}
	}

	newFullSHA, err := e.commitPathsLocked(author, commitMsg, commitPaths...)
	if err != nil {
		if !existedOnDisk {
			e.resetWorktreeLocked(fullPath)
		} else {
			e.resetWorktreeLocked()
		}
		return nil, err
	}
	if err := e.rebuildSnapshotAndFTSLocked(context.WithoutCancel(ctx)); err != nil {
		return nil, err
	}
	e.triggerSync()
	e.triggerBriefingRefresh()

	shortNewSHA := shortSHA(newFullSHA)
	slog.Info("chapter_patched",
		"slug", slug,
		"author", author.ID,
		"prev_sha", shortSHA(currentFileSHA),
		"new_sha", shortNewSHA,
		"commit_msg", commitMsg,
	)
	return &PatchChapterOutput{
		Slug:           slug,
		NewRevisionSHA: shortNewSHA,
		CommittedBy:    fmt.Sprintf("%s <%s>", author.DisplayName, author.GitEmail),
		DiffPreview:    buildInlineDiffPreview(slug, appliedHunks),
		LiveChapterURL: e.liveURLForSlug(slug),
		StyleWarnings:  LintChapterMarkdownWithConfig(slug, updatedContent, e.LintConfig()),
	}, nil
}

func (e *BookEngine) CreateChapter(ctx context.Context, in *CreateChapterInput) (*CreateChapterOutput, error) {
	if in == nil {
		return nil, fmt.Errorf("%w: nil input", ErrInvalidArgument)
	}
	slug, err := ValidateSlug(in.Slug)
	if err != nil {
		return nil, err
	}
	if err := requireWriteChapterScope(ctx, slug); err != nil {
		return nil, err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrInvalidArgument)
	}
	body := formatInitialChapterBody(title, in.InitialMarkdown)
	if valErr := ValidateMarkdownBinaryEmbedsDelta(slug, "", body); valErr != nil {
		return nil, valErr
	}
	author := e.resolveEffectiveAuthor(ctx, in.AuthorName)

	e.mu.Lock()
	defer e.mu.Unlock()

	relChapter := filepath.ToSlash(filepath.Join("src", slug+".md"))
	fullChapter := filepath.Join(e.repoDir, "src", slug+".md")
	if _, err := os.Stat(fullChapter); err == nil {
		return nil, fmt.Errorf("%w: chapter %s already exists", ErrInvalidArgument, slug)
	}
	if err := e.writeSrcFileSafe(slug+".md", []byte(body)); err != nil {
		return nil, err
	}

	rawSummary, sumReadErr := e.readSrcFileSafe("SUMMARY.md")
	if sumReadErr != nil && !errors.Is(sumReadErr, os.ErrNotExist) {
		e.resetWorktreeLocked(fullChapter)
		return nil, fmt.Errorf("read SUMMARY.md: %w", sumReadErr)
	}
	updatedSummary := insertSummaryEntry(string(rawSummary), title, slug, in.ParentSlug, in.PartTitle)
	if updatedSummary != string(rawSummary) {
		if err := e.writeSrcFileSafe("SUMMARY.md", []byte(updatedSummary)); err != nil {
			e.resetWorktreeLocked(fullChapter)
			return nil, err
		}
	}

	commitMsg := strings.TrimSpace(in.CommitMessage)
	if commitMsg == "" {
		commitMsg = fmt.Sprintf("Create chapter %s (%s)", slug, title)
	}

	newFullSHA, err := e.commitPathsLocked(author, commitMsg, relChapter, "src/SUMMARY.md")
	if err != nil {
		e.resetWorktreeLocked(fullChapter)
		return nil, err
	}
	if err := e.rebuildSnapshotAndFTSLocked(context.WithoutCancel(ctx)); err != nil {
		return nil, err
	}
	e.triggerSync()
	e.triggerBriefingRefresh()

	shortNewSHA := shortSHA(newFullSHA)
	slog.Info("chapter_created",
		"slug", slug,
		"title", title,
		"author", author.ID,
		"new_sha", shortNewSHA,
	)
	return &CreateChapterOutput{
		Slug:           slug,
		NewRevisionSHA: shortNewSHA,
		LiveChapterURL: e.liveURLForSlug(slug),
		StyleWarnings:  LintChapterMarkdownWithConfig(slug, body, e.LintConfig()),
	}, nil
}

func (e *BookEngine) RevertChapterRevision(ctx context.Context, in *RevertChapterRevisionInput) (*RevertChapterRevisionOutput, error) {
	if in == nil {
		return nil, fmt.Errorf("%w: nil input", ErrInvalidArgument)
	}
	slug, isMeta, err := NormalizeChapterOrMetaSlug(in.Slug)
	if err != nil {
		return nil, err
	}
	if slug == "ONTOLOGY" {
		if err := requireWriteOntologyScope(ctx); err != nil {
			return nil, err
		}
	} else {
		if err := requireWriteChapterScope(ctx, slug); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(in.TargetCommitSHA) == "" {
		return nil, fmt.Errorf("%w: target_commit_sha is required", ErrInvalidArgument)
	}
	author := e.resolveEffectiveAuthor(ctx, in.AuthorName)

	e.mu.Lock()
	defer e.mu.Unlock()

	targetCommit, err := e.resolveCommitByPrefixLocked(in.TargetCommitSHA)
	if err != nil {
		return nil, err
	}

	filename := srcFilenameForSlug(slug)
	relPath := srcRelPathForSlug(slug)
	fileObj, err := targetCommit.File(relPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %s at commit %s", ErrNotFound, slug, in.TargetCommitSHA)
	}
	historicalContent, err := fileObj.Contents()
	if err != nil {
		return nil, err
	}
	if slug == "BOOK_CONFIG" {
		if _, valErr := ParseAndValidateBookConfig([]byte(historicalContent)); valErr != nil {
			return nil, valErr
		}
	}

	fullPath := filepath.Join(e.repoDir, "src", filename)
	_, existedBefore := os.Stat(fullPath)
	if currentBytes, readErr := e.readSrcFileSafe(filename); readErr == nil && string(currentBytes) == historicalContent {
		return nil, fmt.Errorf("%w: chapter %s is already identical to revision %s", ErrInvalidArgument, slug, shortSHA(targetCommit.Hash.String()))
	}
	if err := e.writeSrcFileSafe(filename, []byte(historicalContent)); err != nil {
		return nil, err
	}

	commitPaths := []string{relPath}
	if !isMeta {
		if rawSummary, sumErr := e.readSrcFileSafe("SUMMARY.md"); sumErr == nil {
			restoredTitle := extractMarkdownH1(historicalContent)
			if restoredTitle == "" {
				restoredTitle = slug
			}
			updatedSummary := rewriteSummaryForRename(string(rawSummary), slug, slug, restoredTitle)
			if updatedSummary != string(rawSummary) {
				if err := e.writeSrcFileSafe("SUMMARY.md", []byte(updatedSummary)); err != nil {
					if os.IsNotExist(existedBefore) {
						e.resetWorktreeLocked(fullPath)
					} else {
						e.resetWorktreeLocked()
					}
					return nil, err
				}
				commitPaths = append(commitPaths, "src/SUMMARY.md")
			}
		}
	}

	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = fmt.Sprintf("Restore %s to revision %s", slug, shortSHA(targetCommit.Hash.String()))
	}
	newFullSHA, err := e.commitPathsLocked(author, reason, commitPaths...)
	if err != nil {
		if os.IsNotExist(existedBefore) {
			e.resetWorktreeLocked(fullPath)
		} else {
			e.resetWorktreeLocked()
		}
		return nil, err
	}
	if err := e.rebuildSnapshotAndFTSLocked(context.WithoutCancel(ctx)); err != nil {
		return nil, err
	}
	e.triggerSync()
	e.triggerBriefingRefresh()

	shortNewSHA := shortSHA(newFullSHA)
	slog.Info("chapter_reverted",
		"slug", slug,
		"target_rev", in.TargetCommitSHA,
		"author", author.ID,
		"new_sha", shortNewSHA,
	)
	return &RevertChapterRevisionOutput{
		Slug:           slug,
		NewRevisionSHA: shortNewSHA,
		LiveChapterURL: e.liveURLForSlug(slug),
	}, nil
}

func validateRenameChapterInput(in *RenameChapterInput) (string, string, string, error) {
	if in == nil {
		return "", "", "", fmt.Errorf("%w: nil input", ErrInvalidArgument)
	}
	oldSlug, err := ValidateSlug(in.OldSlug)
	if err != nil {
		return "", "", "", err
	}
	newSlug := oldSlug
	if strings.TrimSpace(in.NewSlug) != "" {
		newSlug, err = ValidateSlug(in.NewSlug)
		if err != nil {
			return "", "", "", err
		}
	}
	newTitle := strings.TrimSpace(in.NewTitle)
	if newSlug == oldSlug && newTitle == "" {
		return "", "", "", fmt.Errorf("%w: either a different new_slug or a non-empty new_title is required", ErrInvalidArgument)
	}
	return oldSlug, newSlug, newTitle, nil
}

func (e *BookEngine) applyChapterRenameFilesLocked(oldSlug, newSlug, newTitle string) (string, []string, []string, error) {
	oldRel := filepath.ToSlash(filepath.Join("src", oldSlug+".md"))
	oldFull := filepath.Join(e.repoDir, "src", oldSlug+".md")
	rawBytes, err := e.readSrcFileSafe(oldSlug + ".md")
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil, nil, fmt.Errorf("%w: %s", ErrNotFound, oldSlug)
		}
		return "", nil, nil, err
	}
	mdContent := string(rawBytes)

	newRel := filepath.ToSlash(filepath.Join("src", newSlug+".md"))
	newFull := filepath.Join(e.repoDir, "src", newSlug+".md")
	if newSlug != oldSlug {
		if _, statErr := os.Stat(newFull); statErr == nil {
			return "", nil, nil, fmt.Errorf("%w: destination chapter %s already exists", ErrInvalidArgument, newSlug)
		}
	}

	existingH1 := extractMarkdownH1(mdContent)
	if newSlug == oldSlug && newTitle != "" && newTitle == existingH1 {
		return "", nil, nil, fmt.Errorf("%w: chapter %s already has title %q", ErrInvalidArgument, oldSlug, newTitle)
	}
	effectiveTitle := existingH1
	if newTitle != "" {
		mdContent = replaceFirstH1Heading(mdContent, newTitle)
		effectiveTitle = newTitle
	}
	if effectiveTitle == "" {
		effectiveTitle = newSlug
	}

	if err := e.writeSrcFileSafe(newSlug+".md", []byte(mdContent)); err != nil {
		return "", nil, nil, err
	}
	var removePaths []string
	if newSlug != oldSlug {
		if err := os.Remove(oldFull); err != nil && !os.IsNotExist(err) {
			e.resetWorktreeLocked(newFull)
			return "", nil, nil, err
		}
		removePaths = append(removePaths, oldRel)
	}

	addPaths := []string{newRel}
	if rawSummary, sumErr := e.readSrcFileSafe("SUMMARY.md"); sumErr == nil {
		updatedSummary := rewriteSummaryForRename(string(rawSummary), oldSlug, newSlug, effectiveTitle)
		if updatedSummary != string(rawSummary) {
			if err := e.writeSrcFileSafe("SUMMARY.md", []byte(updatedSummary)); err != nil {
				if newSlug != oldSlug {
					e.resetWorktreeLocked(newFull)
				} else {
					e.resetWorktreeLocked()
				}
				return "", nil, nil, err
			}
			addPaths = append(addPaths, "src/SUMMARY.md")
		}
	}
	addPaths = append(addPaths, e.rewriteCrossChapterLinksLocked(oldSlug, newSlug)...)
	if newSlug != oldSlug {
		if ontoChanged, ontoErr := e.retargetOntologyChapterSlugLocked(oldSlug, newSlug); ontoErr != nil {
			return "", nil, nil, ontoErr
		} else if ontoChanged {
			addPaths = append(addPaths, ontologyRelPath)
		}
	}
	return effectiveTitle, removePaths, addPaths, nil
}

func (e *BookEngine) RenameChapter(ctx context.Context, in *RenameChapterInput) (*RenameChapterOutput, error) {
	oldSlug, newSlug, newTitle, err := validateRenameChapterInput(in)
	if err != nil {
		return nil, err
	}
	if err := requireWriteChapterScope(ctx, oldSlug, newSlug); err != nil {
		return nil, err
	}
	author := e.resolveEffectiveAuthor(ctx, in.AuthorName)

	e.mu.Lock()
	defer e.mu.Unlock()

	effectiveTitle, removePaths, addPaths, err := e.applyChapterRenameFilesLocked(oldSlug, newSlug, newTitle)
	if err != nil {
		return nil, err
	}

	commitMsg := strings.TrimSpace(in.CommitMessage)
	if commitMsg == "" {
		if newSlug != oldSlug {
			commitMsg = fmt.Sprintf("Move/rename chapter %s to %s (%s)", oldSlug, newSlug, effectiveTitle)
		} else {
			commitMsg = fmt.Sprintf("Rename chapter %s title to %s", oldSlug, effectiveTitle)
		}
	}

	newFullSHA, err := e.removeAndCommitPathsLocked(author, commitMsg, removePaths, addPaths)
	if err != nil {
		if newSlug != oldSlug {
			e.resetWorktreeLocked(filepath.Join(e.repoDir, "src", newSlug+".md"))
		} else {
			e.resetWorktreeLocked()
		}
		return nil, err
	}

	if err := e.rebuildSnapshotAndFTSLocked(context.WithoutCancel(ctx)); err != nil {
		return nil, err
	}
	e.triggerSync()
	e.triggerBriefingRefresh()

	shortNewSHA := shortSHA(newFullSHA)
	slog.Info("chapter_renamed",
		"old_slug", oldSlug,
		"new_slug", newSlug,
		"new_title", effectiveTitle,
		"author", author.ID,
		"new_sha", shortNewSHA,
	)
	return &RenameChapterOutput{
		OldSlug:        oldSlug,
		NewSlug:        newSlug,
		NewTitle:       effectiveTitle,
		NewRevisionSHA: shortNewSHA,
		LiveChapterURL: fmt.Sprintf("%s/chapters/%s", e.baseURL, newSlug),
		PermalinkURL:   fmt.Sprintf("%s/chapters/%s/rev/%s", e.baseURL, newSlug, shortNewSHA),
	}, nil
}

func (e *BookEngine) DeleteChapter(ctx context.Context, in *DeleteChapterInput) (*DeleteChapterOutput, error) {
	if in == nil {
		return nil, fmt.Errorf("%w: nil input", ErrInvalidArgument)
	}
	slug, err := ValidateSlug(in.Slug)
	if err != nil {
		return nil, err
	}
	if err := requireWriteChapterScope(ctx, slug); err != nil {
		return nil, err
	}
	var replacedBy string
	if strings.TrimSpace(in.ReplacedBySlug) != "" {
		replacedBy, err = ValidateSlug(in.ReplacedBySlug)
		if err != nil {
			return nil, err
		}
		if replacedBy == slug {
			return nil, fmt.Errorf("%w: replaced_by_slug cannot equal deleted slug %s", ErrInvalidArgument, slug)
		}
	}
	author := e.resolveEffectiveAuthor(ctx, in.AuthorName)

	e.mu.Lock()
	defer e.mu.Unlock()

	relPath := filepath.ToSlash(filepath.Join("src", slug+".md"))
	fullPath := filepath.Join(e.repoDir, "src", slug+".md")
	if _, err := os.Stat(fullPath); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, slug)
		}
		return nil, err
	}

	lastCommitBeforeDelete, _ := e.latestCommitForFileLocked(relPath)
	archivedSHA := "HEAD"
	if lastCommitBeforeDelete != nil {
		archivedSHA = shortSHA(lastCommitBeforeDelete.Hash.String())
	}

	if err := os.Remove(fullPath); err != nil {
		return nil, err
	}
	removePaths := []string{relPath}
	var addPaths []string

	if rawSummary, sumErr := e.readSrcFileSafe("SUMMARY.md"); sumErr == nil {
		updatedSummary := removeSummaryEntry(string(rawSummary), slug)
		if updatedSummary != string(rawSummary) {
			if err := e.writeSrcFileSafe("SUMMARY.md", []byte(updatedSummary)); err != nil {
				e.resetWorktreeLocked()
				return nil, err
			}
			addPaths = append(addPaths, "src/SUMMARY.md")
		}
	}
	if ontoChanged, ontoErr := e.retargetOntologyChapterSlugLocked(slug, replacedBy); ontoErr != nil {
		e.resetWorktreeLocked()
		return nil, ontoErr
	} else if ontoChanged {
		addPaths = append(addPaths, ontologyRelPath)
	}

	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = fmt.Sprintf("Delete chapter %s", slug)
	}
	if replacedBy != "" && !strings.Contains(strings.ToLower(reason), "[replaced-by:") {
		reason = fmt.Sprintf("%s [replaced-by: %s]", reason, replacedBy)
	}

	newFullSHA, err := e.removeAndCommitPathsLocked(author, reason, removePaths, addPaths)
	if err != nil {
		e.resetWorktreeLocked()
		return nil, err
	}
	if err := e.rebuildSnapshotAndFTSLocked(context.WithoutCancel(ctx)); err != nil {
		return nil, err
	}
	e.triggerSync()
	e.triggerBriefingRefresh()

	shortNewSHA := shortSHA(newFullSHA)
	slog.Info("chapter_deleted",
		"slug", slug,
		"replaced_by", replacedBy,
		"archived_sha", archivedSHA,
		"author", author.ID,
		"new_sha", shortNewSHA,
	)
	return &DeleteChapterOutput{
		DeletedSlug:          slug,
		NewRevisionSHA:       shortNewSHA,
		ArchivedPermalinkURL: fmt.Sprintf("%s/chapters/%s/rev/%s", e.baseURL, slug, archivedSHA),
	}, nil
}
