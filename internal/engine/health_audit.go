package engine

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	HealthSeverityError   = "error"
	HealthSeverityWarning = "warning"

	HealthCategoryBrokenChapterLink   = "broken_chapter_link"
	HealthCategoryOrphanEntity        = "orphan_entity"
	HealthCategoryStalePrimaryChapter = "stale_primary_chapter"
	HealthCategoryNoisyAlias          = "noisy_alias"
	HealthCategoryOverdueCallout      = "overdue_callout"

	defaultHealthAuditMaxFindings = 100
	maxHealthAuditMaxFindings     = 500
	noisyAliasMinChapters         = 5
	noisyAliasMaxPercent          = 80
)

// AuditBookHealthInput configures the deterministic offline book health audit.
type AuditBookHealthInput struct {
	MaxFindings int32 `json:"max_findings,omitempty" jsonschema:"Maximum number of findings to return (default 100, max 500)"`
}

// HealthFinding represents a single deterministic structural or editorial drift finding.
type HealthFinding struct {
	Severity       string `json:"severity"`
	Category       string `json:"category"`
	SlugOrEntityID string `json:"slug_or_entity_id"`
	Message        string `json:"message"`
}

// HealthAuditCounts summarizes total uncapped finding counts by category.
type HealthAuditCounts struct {
	BrokenChapterLinks  int32 `json:"broken_chapter_links"`
	OrphanEntities      int32 `json:"orphan_entities"`
	StalePrimaryChapter int32 `json:"stale_primary_chapter"`
	NoisyAliases        int32 `json:"noisy_aliases"`
	OverdueCallouts     int32 `json:"overdue_callouts"`
	TotalFindings       int32 `json:"total_findings"`
}

// AuditBookHealthOutput returns structured category counts and capped deterministic findings.
type AuditBookHealthOutput struct {
	ChaptersScanned int32             `json:"chapters_scanned"`
	EntitiesScanned int32             `json:"entities_scanned"`
	Counts          HealthAuditCounts `json:"counts"`
	Findings        []HealthFinding   `json:"findings"`
	Truncated       bool              `json:"truncated"`
}

// AuditBookHealth scans active chapters, src/ONTOLOGY.json, and open editorial callouts
// deterministically offline without invoking any external LLM or network service.
func (e *BookEngine) AuditBookHealth(ctx context.Context, in *AuditBookHealthInput) (*AuditBookHealthOutput, error) {
	return e.auditBookHealthAt(ctx, in, time.Now().UTC())
}

func (e *BookEngine) auditBookHealthAt(ctx context.Context, in *AuditBookHealthInput, now time.Time) (*AuditBookHealthOutput, error) {
	if err := requireReadScope(ctx); err != nil {
		return nil, err
	}

	maxFindings := defaultHealthAuditMaxFindings
	if in != nil && in.MaxFindings > 0 {
		maxFindings = int(in.MaxFindings)
		if maxFindings > maxHealthAuditMaxFindings {
			maxFindings = maxHealthAuditMaxFindings
		}
	}

	e.mu.RLock()
	snap := e.snapshot.Load()
	if snap == nil {
		e.mu.RUnlock()
		return nil, fmt.Errorf("%w: snapshot not initialized", ErrNotFound)
	}
	onto, _, err := e.loadOntologyLocked()
	e.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	if onto == nil {
		onto = defaultEmptyOntology()
	}

	chapters := snap.Chapters
	bySlug := snap.BySlug

	type chapterProse struct {
		slug  string
		prose string
		lower string
	}
	chapterTexts := make([]chapterProse, 0, len(chapters))
	for _, ch := range chapters {
		if ch == nil {
			continue
		}
		prose := stripMarkdownCodeFences(ch.Markdown)
		chapterTexts = append(chapterTexts, chapterProse{
			slug:  ch.Slug,
			prose: prose,
			lower: strings.ToLower(prose),
		})
	}

	var (
		counts   HealthAuditCounts
		findings []HealthFinding
	)

	// 1. Broken chapter links: internal /chapters/<slug> links whose target slug is not in active chapters.
	for _, ct := range chapterTexts {
		seenBroken := make(map[string]bool)
		for _, m := range chapterLinkHrefRe.FindAllStringSubmatch(ct.prose, -1) {
			targetSlug := m[1]
			if _, exists := bySlug[targetSlug]; exists {
				continue
			}
			if seenBroken[targetSlug] {
				continue
			}
			seenBroken[targetSlug] = true
			counts.BrokenChapterLinks++
			findings = append(findings, HealthFinding{
				Severity:       HealthSeverityError,
				Category:       HealthCategoryBrokenChapterLink,
				SlugOrEntityID: ct.slug,
				Message:        fmt.Sprintf("broken internal link to /chapters/%s", targetSlug),
			})
		}
	}

	// Build incident ontology relation set for orphan entity detection.
	incidentEntities := make(map[string]bool, len(onto.Relations)*2)
	for _, rel := range onto.Relations {
		if !strings.HasPrefix(rel.From, "chapter:") {
			incidentEntities[rel.From] = true
		}
		if !strings.HasPrefix(rel.To, "chapter:") {
			incidentEntities[rel.To] = true
		}
	}

	// 2. Stale primary_chapter_slug, 3. Orphan ontology entities, and 4. Noisy aliases.
	totalChapters := len(chapterTexts)
	for _, ent := range onto.Entities {
		if ent.PrimaryChapterSlug != "" {
			if _, exists := bySlug[ent.PrimaryChapterSlug]; !exists {
				counts.StalePrimaryChapter++
				findings = append(findings, HealthFinding{
					Severity:       HealthSeverityError,
					Category:       HealthCategoryStalePrimaryChapter,
					SlugOrEntityID: ent.ID,
					Message:        fmt.Sprintf("primary_chapter_slug %q does not match any active chapter", ent.PrimaryChapterSlug),
				})
			}
		}

		// Check entity mentions across active chapters.
		mentioned := false
		for _, ct := range chapterTexts {
			if entityTermMatches(ct.prose, ct.lower, ent.Name, ent.CaseSensitive) {
				mentioned = true
				break
			}
			for _, alias := range ent.Aliases {
				if entityTermMatches(ct.prose, ct.lower, alias, ent.CaseSensitive) {
					mentioned = true
					break
				}
			}
			if mentioned {
				break
			}
		}
		if !incidentEntities[ent.ID] && !mentioned {
			counts.OrphanEntities++
			findings = append(findings, HealthFinding{
				Severity:       HealthSeverityWarning,
				Category:       HealthCategoryOrphanEntity,
				SlugOrEntityID: ent.ID,
				Message:        fmt.Sprintf("entity %q has no ontology relations and no chapter mentions", ent.Name),
			})
		}

		// Check noisy aliases.
		for _, rawAlias := range ent.Aliases {
			alias := strings.TrimSpace(rawAlias)
			if alias == "" {
				continue
			}
			if !ent.CaseSensitive && utf8.RuneCountInString(alias) < 3 {
				counts.NoisyAliases++
				findings = append(findings, HealthFinding{
					Severity:       HealthSeverityWarning,
					Category:       HealthCategoryNoisyAlias,
					SlugOrEntityID: ent.ID,
					Message:        fmt.Sprintf("alias %q is shorter than 3 characters with case_sensitive=false", alias),
				})
				continue
			}
			if totalChapters >= noisyAliasMinChapters {
				matchedChapters := 0
				for _, ct := range chapterTexts {
					if entityTermMatches(ct.prose, ct.lower, alias, ent.CaseSensitive) {
						matchedChapters++
					}
				}
				if matchedChapters*100 > totalChapters*noisyAliasMaxPercent {
					counts.NoisyAliases++
					findings = append(findings, HealthFinding{
						Severity:       HealthSeverityWarning,
						Category:       HealthCategoryNoisyAlias,
						SlugOrEntityID: ent.ID,
						Message:        fmt.Sprintf("alias %q matches %d/%d chapters (>%d%%)", alias, matchedChapters, totalChapters, noisyAliasMaxPercent),
					})
				}
			}
		}
	}

	// 5. Overdue callouts (> 14 days old), reusing existing board callout parsing.
	openItems, _ := extractAllBoardOpenItems(chapters, now)
	for _, item := range openItems {
		if !item.IsOverdue {
			continue
		}
		counts.OverdueCallouts++
		findings = append(findings, HealthFinding{
			Severity:       HealthSeverityWarning,
			Category:       HealthCategoryOverdueCallout,
			SlugOrEntityID: item.ChapterSlug,
			Message:        fmt.Sprintf("overdue %s (%d days old, dated %s): %s", item.Kind, item.AgeDays, item.DateISO, truncateUTF8(item.Excerpt, 120)),
		})
	}

	counts.TotalFindings = counts.BrokenChapterLinks +
		counts.OrphanEntities +
		counts.StalePrimaryChapter +
		counts.NoisyAliases +
		counts.OverdueCallouts

	// Sort deterministically: errors before warnings, then category, slug_or_entity_id, message.
	sort.Slice(findings, func(i, j int) bool {
		if findings[i].Severity != findings[j].Severity {
			return severityRank(findings[i].Severity) < severityRank(findings[j].Severity)
		}
		if findings[i].Category != findings[j].Category {
			return findings[i].Category < findings[j].Category
		}
		if findings[i].SlugOrEntityID != findings[j].SlugOrEntityID {
			return findings[i].SlugOrEntityID < findings[j].SlugOrEntityID
		}
		return findings[i].Message < findings[j].Message
	})

	truncated := false
	if len(findings) > maxFindings {
		findings = findings[:maxFindings]
		truncated = true
	}
	if findings == nil {
		findings = []HealthFinding{}
	}

	return &AuditBookHealthOutput{
		ChaptersScanned: int32(totalChapters),
		EntitiesScanned: int32(len(onto.Entities)),
		Counts:          counts,
		Findings:        findings,
		Truncated:       truncated,
	}, nil
}

func severityRank(sev string) int {
	switch sev {
	case HealthSeverityError:
		return 0
	case HealthSeverityWarning:
		return 1
	default:
		return 2
	}
}
