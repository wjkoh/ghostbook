package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing/format/diff"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/wjkoh/ghostbook/internal/renderer"
)

const (
	boardOverdueThresholdDays   = 14
	boardResolvedLookbackDays   = 14
	boardResolvedMaxCommitsScan = 40
	boardResolvedMaxItems       = 20
)

var (
	boardCalloutLineRe = regexp.MustCompile(`(?i)^>\s*(?:\*\*)?\[(TODO|Comment|Open\s+Question|Question)\b([^\]]*)\](?:\*\*)?\s*:?\s*(.+)$`)
	boardDateISOInMeta = regexp.MustCompile(`\b(20\d{2}-\d{2}-\d{2})\b`)
	boardParenStripRe  = regexp.MustCompile(`\([^)]*\)`)
	boardHeadingLineRe = regexp.MustCompile(`^(#{2,3})\s+(.+)$`)
	boardMDLinkRe      = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
)

func slugifyHeadingAnchor(heading string) string {
	s := strings.ToLower(strings.TrimSpace(heading))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r >= 0x80:
			b.WriteRune(r)
			prevDash = false
		case r == ' ' || r == '-' || r == '_' || r == '/' || r == '.' || r == ':':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

func parseBoardMeta(rawMeta string, now time.Time) (authorLabel string, owners []string, dateISO string, ageDays int, isOverdue bool) {
	cleaned := strings.TrimSpace(strings.Trim(rawMeta, "·•|—–:- "))
	if m := boardDateISOInMeta.FindStringSubmatch(cleaned); len(m) == 2 {
		dateISO = m[1]
		cleaned = strings.TrimSpace(strings.Replace(cleaned, dateISO, "", 1))
		cleaned = strings.TrimSpace(strings.Trim(cleaned, "·•|—–:- "))
		if t, err := time.Parse("2006-01-02", dateISO); err == nil {
			todayUTC := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
			ageDays = int(todayUTC.Sub(t).Hours() / 24)
			if ageDays < 0 {
				ageDays = 0
			}
			isOverdue = ageDays > boardOverdueThresholdDays
		}
	}
	authorLabel = truncateUTF8(cleaned, 72)

	// Extract individual owner tokens cleanly for filter chips.
	stripped := boardParenStripRe.ReplaceAllString(cleaned, " ")
	replacer := strings.NewReplacer("·", ",", "•", ",", "|", ",", "&", ",", "/", ",", " and ", ",", " AND ", ",")
	parts := strings.Split(replacer.Replace(stripped), ",")
	seen := make(map[string]bool)
	for _, p := range parts {
		name := strings.Join(strings.Fields(strings.Trim(p, " -—–:")), " ")
		if name == "" || len(name) > 36 {
			continue
		}
		// Normalize first-name collisions gently while keeping full names if distinct.
		key := strings.ToLower(name)
		if !seen[key] {
			seen[key] = true
			owners = append(owners, name)
		}
	}
	return authorLabel, owners, dateISO, ageDays, isOverdue
}

func normalizeBoardKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "todo":
		return "TODO"
	case "question", "open question":
		return "Question"
	default:
		return "Comment"
	}
}

func cleanCalloutBody(raw string, maxRunes int) string {
	body := boardMDLinkRe.ReplaceAllString(strings.TrimSpace(raw), "$1")
	body = strings.ReplaceAll(body, "**", "")
	body = strings.ReplaceAll(body, "`", "")
	body = strings.ReplaceAll(body, `\$`, "$")
	body = strings.ReplaceAll(body, `\~`, "~")
	body = strings.Join(strings.Fields(body), " ")
	return truncateUTF8(body, maxRunes)
}

func calloutFingerprint(slug, kind, body string) string {
	norm := strings.ToLower(strings.TrimSpace(slug) + "|" + strings.TrimSpace(kind) + "|" + truncateUTF8(strings.TrimSpace(body), 96))
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:6])
}

func extractAllBoardOpenItems(chapters []*renderer.ChapterView, now time.Time) ([]renderer.BoardItemView, map[string]bool) {
	var out []renderer.BoardItemView
	liveFingerprints := make(map[string]bool)

	for _, ch := range chapters {
		if ch == nil {
			continue
		}
		chapLabel := renderer.FormatBriefingChapterChip(ch.Title)
		headingAnchors := renderer.ExtractHeadingAnchors(ch.Markdown)
		anchorIdx := 0
		var fenceChar byte
		fenceLen := 0
		currentHeading := ""
		currentAnchor := ""

		for _, rawLine := range strings.Split(ch.Markdown, "\n") {
			trimmed := strings.TrimSpace(rawLine)
			if chFence, run, rest, isFence := parseMarkdownFenceMarker(rawLine); isFence {
				if fenceChar == 0 {
					if !(chFence == '`' && strings.ContainsRune(rest, '`')) {
						fenceChar = chFence
						fenceLen = run
						continue
					}
				} else if chFence == fenceChar && run >= fenceLen && strings.TrimSpace(rest) == "" {
					fenceChar = 0
					fenceLen = 0
					continue
				}
			}
			if fenceChar != 0 {
				continue
			}
			isIndentedCode := strings.HasPrefix(rawLine, "    ") || strings.HasPrefix(rawLine, "\t")
			if !isIndentedCode {
				if hm := boardHeadingLineRe.FindStringSubmatch(trimmed); len(hm) == 3 {
					level := len(hm[1])
					matched := false
					for anchorIdx < len(headingAnchors) {
						cand := headingAnchors[anchorIdx]
						anchorIdx++
						if cand.Level == level {
							currentHeading = cand.Text
							currentAnchor = cand.ID
							matched = true
							break
						}
					}
					if !matched {
						currentHeading = cleanHeadingTitle(trimmed)
						currentAnchor = slugifyHeadingAnchor(currentHeading)
					}
					continue
				}
			}
			if !strings.HasPrefix(trimmed, ">") {
				continue
			}
			upper := strings.ToUpper(trimmed)
			if strings.Contains(upper, "YYYY-MM-DD") || strings.Contains(upper, "CO-AUTHOR NAME") || strings.Contains(upper, "NAME · YYYY") {
				continue
			}
			m := boardCalloutLineRe.FindStringSubmatch(trimmed)
			if len(m) != 4 {
				continue
			}
			kind := normalizeBoardKind(m[1])
			body := cleanCalloutBody(m[3], 240)
			if body == "" {
				continue
			}
			fp := calloutFingerprint(ch.Slug, kind, body)
			if liveFingerprints[fp] {
				continue
			}
			liveFingerprints[fp] = true

			authorLabel, owners, dateISO, ageDays, isOverdue := parseBoardMeta(m[2], now)
			href := "/chapters/" + ch.Slug
			if currentAnchor != "" {
				href += "#" + currentAnchor
			}
			prompt := fmt.Sprintf(`Read chapter %q and address this %s`, ch.Slug, kind)
			if authorLabel != "" {
				prompt += fmt.Sprintf(" (%s)", authorLabel)
			}
			prompt += fmt.Sprintf(": %q. Fold the resolution into clean prose and delete the callout.", truncateUTF8(body, 140))

			out = append(out, renderer.BoardItemView{
				ID:             fp,
				Kind:           kind,
				AuthorLabel:    authorLabel,
				Owners:         owners,
				DateISO:        dateISO,
				AgeDays:        ageDays,
				IsOverdue:      isOverdue,
				ChapterSlug:    ch.Slug,
				ChapterName:    chapLabel,
				ChapterHref:    href,
				SectionHeading: truncateUTF8(currentHeading, 64),
				Excerpt:        body,
				AIPrompt:       prompt,
			})
		}
	}
	canonicalizeBoardOwners(out)
	return out, liveFingerprints
}

// canonicalizeBoardOwners merges single-word first names (e.g. "Alice", "Bob") into
// an unambiguous full name ("Alice Chen", "Bob Rivera") when present in the same book.
func canonicalizeBoardOwners(items []renderer.BoardItemView) {
	fullByFirst, ambiguous := buildCanonicalOwnerIndex(items, nil)
	for i := range items {
		items[i].Owners = resolveOwnerSlice(items[i].Owners, fullByFirst, ambiguous)
	}
}

func canonicalizeResolvedBoardOwners(openItems []renderer.BoardItemView, resolvedItems []renderer.BoardResolvedItemView) {
	if len(resolvedItems) == 0 {
		return
	}
	fullByFirst, ambiguous := buildCanonicalOwnerIndex(openItems, resolvedItems)
	for i := range resolvedItems {
		resolvedItems[i].Owners = resolveOwnerSlice(resolvedItems[i].Owners, fullByFirst, ambiguous)
	}
}

func buildCanonicalOwnerIndex(openItems []renderer.BoardItemView, resolvedItems []renderer.BoardResolvedItemView) (map[string]string, map[string]bool) {
	fullByFirst := make(map[string]string)
	ambiguous := make(map[string]bool)
	record := func(owners []string) {
		for _, o := range owners {
			fields := strings.Fields(o)
			if len(fields) < 2 {
				continue
			}
			first := strings.ToLower(fields[0])
			if prev, exists := fullByFirst[first]; exists && !strings.EqualFold(prev, o) {
				ambiguous[first] = true
			} else {
				fullByFirst[first] = o
			}
		}
	}
	for _, it := range openItems {
		record(it.Owners)
	}
	for _, it := range resolvedItems {
		record(it.Owners)
	}
	return fullByFirst, ambiguous
}

func resolveOwnerSlice(owners []string, fullByFirst map[string]string, ambiguous map[string]bool) []string {
	if len(owners) == 0 {
		return owners
	}
	seen := make(map[string]bool)
	merged := make([]string, 0, len(owners))
	for _, o := range owners {
		fields := strings.Fields(o)
		resolved := o
		if len(fields) == 1 {
			first := strings.ToLower(fields[0])
			if full, ok := fullByFirst[first]; ok && !ambiguous[first] {
				resolved = full
			}
		}
		k := strings.ToLower(resolved)
		if !seen[k] {
			seen[k] = true
			merged = append(merged, resolved)
		}
	}
	return merged
}

func toFrontPageOpenCallouts(boardItems []renderer.BoardItemView) []renderer.OpenCalloutView {
	if len(boardItems) == 0 {
		return nil
	}
	limit := len(boardItems)
	if limit > maxDisplayedOpenCallouts {
		limit = maxDisplayedOpenCallouts
	}
	out := make([]renderer.OpenCalloutView, 0, limit)
	for i := 0; i < limit; i++ {
		item := boardItems[i]
		out = append(out, renderer.OpenCalloutView{
			Kind:        item.Kind,
			AuthorLabel: item.AuthorLabel,
			DateISO:     item.DateISO,
			AgeDays:     item.AgeDays,
			IsOverdue:   item.IsOverdue,
			ChapterSlug: item.ChapterSlug,
			ChapterName: item.ChapterName,
			ChapterHref: item.ChapterHref,
			Excerpt:     truncateUTF8(item.Excerpt, 160),
		})
	}
	return out
}

func (e *BookEngine) extractRecentlyResolvedBoardItemsLocked(
	chronological []*object.Commit,
	revMap map[string]int32,
	bySlug map[string]*renderer.ChapterView,
	liveFingerprints map[string]bool,
	now time.Time,
) []renderer.BoardResolvedItemView {
	if len(chronological) < 2 {
		return nil
	}
	cutoff := now.AddDate(0, 0, -boardResolvedLookbackDays)
	var out []renderer.BoardResolvedItemView
	seenResolved := make(map[string]bool)

	scanned := 0
	for i := len(chronological) - 1; i >= 1 && scanned < boardResolvedMaxCommitsScan && len(out) < boardResolvedMaxItems; i-- {
		c := chronological[i]
		if c.Author.When.Before(cutoff) {
			break
		}
		scanned++
		parent := chronological[i-1]
		cTree, err := c.Tree()
		if err != nil {
			continue
		}
		pTree, err := parent.Tree()
		if err != nil {
			continue
		}
		patch, err := pTree.Patch(cTree)
		if err != nil {
			continue
		}
		fullSHA := c.Hash.String()
		short := shortSHA(fullSHA)
		revNum := revMap[fullSHA]
		resolvedDateISO := c.Author.When.UTC().Format("2006-01-02")

		for _, fp := range patch.FilePatches() {
			fromFile, toFile := fp.Files()
			targetPath := ""
			if fromFile != nil {
				targetPath = fromFile.Path()
			} else if toFile != nil {
				targetPath = toFile.Path()
			}
			if !strings.HasPrefix(targetPath, "src/") || !strings.HasSuffix(targetPath, ".md") {
				continue
			}
			slug := strings.TrimSuffix(strings.TrimPrefix(targetPath, "src/"), ".md")
			if slug == "SUMMARY" || slug == "STYLE_GUIDE" {
				continue
			}

			var removedLines []string
			addedFingerprints := make(map[string]bool)
			for _, chunk := range fp.Chunks() {
				lines := strings.Split(chunk.Content(), "\n")
				switch chunk.Type() {
				case diff.Add:
					for _, ln := range lines {
						t := strings.TrimSpace(ln)
						if m := boardCalloutLineRe.FindStringSubmatch(t); len(m) == 4 {
							k := normalizeBoardKind(m[1])
							b := cleanCalloutBody(m[3], 240)
							addedFingerprints[calloutFingerprint(slug, k, b)] = true
						}
					}
				case diff.Delete:
					removedLines = append(removedLines, lines...)
				}
			}

			for _, ln := range removedLines {
				t := strings.TrimSpace(ln)
				if !strings.HasPrefix(t, ">") {
					continue
				}
				upper := strings.ToUpper(t)
				if strings.Contains(upper, "YYYY-MM-DD") || strings.Contains(upper, "CO-AUTHOR NAME") || strings.Contains(upper, "NAME · YYYY") {
					continue
				}
				m := boardCalloutLineRe.FindStringSubmatch(t)
				if len(m) != 4 {
					continue
				}
				kind := normalizeBoardKind(m[1])
				body := cleanCalloutBody(m[3], 240)
				if body == "" {
					continue
				}
				key := calloutFingerprint(slug, kind, body)
				if liveFingerprints[key] || addedFingerprints[key] || seenResolved[key] {
					continue
				}
				seenResolved[key] = true
				authorLabel, owners, _, _, _ := parseBoardMeta(m[2], now)
				if resBy := strings.TrimSpace(c.Author.Name); resBy != "" {
					owners = append(owners, resBy)
				}
				chapName := slug
				if ch, ok := bySlug[slug]; ok && ch != nil {
					chapName = renderer.FormatBriefingChapterChip(ch.Title)
				}
				out = append(out, renderer.BoardResolvedItemView{
					ID:              key,
					Kind:            kind,
					AuthorLabel:     authorLabel,
					Owners:          owners,
					ResolvedBy:      c.Author.Name,
					ResolvedDateISO: resolvedDateISO,
					CommitSHA:       short,
					RevisionNumber:  revNum,
					ChapterSlug:     slug,
					ChapterName:     chapName,
					Excerpt:         truncateUTF8(body, 200),
				})
				if len(out) >= boardResolvedMaxItems {
					break
				}
			}
		}
	}
	return out
}

func summarizeBoardOwners(items []renderer.BoardItemView) []renderer.BoardOwnerFilterView {
	counts := make(map[string]int)
	display := make(map[string]string)
	for _, it := range items {
		for _, o := range it.Owners {
			k := strings.ToLower(o)
			counts[k]++
			if _, exists := display[k]; !exists {
				display[k] = o
			}
		}
	}
	out := make([]renderer.BoardOwnerFilterView, 0, len(counts))
	for k, n := range counts {
		out = append(out, renderer.BoardOwnerFilterView{
			Name:  display[k],
			Count: n,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// AssembleBoardMarkdown returns a clean Markdown summary of all open callouts and recently resolved items.
func (e *BookEngine) AssembleBoardMarkdown() (*MarkdownExportResult, error) {
	snap := e.CurrentSnapshot()
	if snap == nil {
		return nil, fmt.Errorf("book snapshot not initialized")
	}
	var b strings.Builder
	b.WriteString("# Action Board · " + snap.DisplayTitle() + "\n\n")
	if len(snap.BoardOpenItems) == 0 {
		b.WriteString("No open editorial callouts.\n")
	} else {
		fmt.Fprintf(&b, "## Open Items (%d)\n\n", len(snap.BoardOpenItems))
		for _, it := range snap.BoardOpenItems {
			meta := it.Kind
			if it.AuthorLabel != "" {
				meta += " · " + it.AuthorLabel
			}
			if it.DateISO != "" {
				meta += " · " + it.DateISO
			}
			if it.IsOverdue {
				meta += fmt.Sprintf(" (%dd overdue)", it.AgeDays)
			}
			fmt.Fprintf(&b, "- **[%s]** ([%s](%s)): %s\n", meta, it.ChapterName, it.ChapterHref, it.Excerpt)
		}
	}
	if len(snap.BoardResolvedItems) > 0 {
		fmt.Fprintf(&b, "\n## Recently Resolved (%d)\n\n", len(snap.BoardResolvedItems))
		for _, it := range snap.BoardResolvedItems {
			fmt.Fprintf(&b, "- **[%s · Resolved by %s on %s · r%d]** (%s): %s\n",
				it.Kind, it.ResolvedBy, it.ResolvedDateISO, it.RevisionNumber, it.ChapterName, it.Excerpt)
		}
	}
	return &MarkdownExportResult{
		Markdown:           b.String(),
		HeadSHA:            snap.HeadCommitSHA,
		HeadRevisionNumber: snap.HeadRevisionNumber,
		RevisionSHA:        snap.HeadCommitSHA,
		RevisionNumber:     snap.HeadRevisionNumber,
		IsLatest:           true,
		WordCount:          -1,
	}, nil
}
