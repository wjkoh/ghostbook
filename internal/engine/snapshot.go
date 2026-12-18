package engine

import (
	"context"
	"crypto/sha256"
	"fmt"
	"html/template"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/wjkoh/ghostbook/internal/renderer"
	"github.com/wjkoh/ghostbook/internal/store"
)

type commitHistoryIndex struct {
	headCommit    *object.Commit
	headRevNum    int32
	chronological []*object.Commit
	revMap        map[string]int32
	latestByPath  map[string]*object.Commit
	recentCommits []CommitEntryItem
}

// buildCommitHistoryIndexLocked walks the first-parent commit chain once in O(N) time,
// recording the latest commit for every modified path and the most recent commits list.
func (e *BookEngine) buildCommitHistoryIndexLocked(recentLimit int) (*commitHistoryIndex, error) {
	chronological, revMap, err := e.orderedCommitsLocked()
	if err != nil {
		return nil, err
	}
	if len(chronological) == 0 {
		return nil, fmt.Errorf("git repository has no commits")
	}

	head := chronological[len(chronological)-1]
	headRev := revMap[head.Hash.String()]

	latestByPath := make(map[string]*object.Commit, 32)
	capHint := recentLimit
	if capHint <= 0 || capHint > len(chronological) {
		capHint = len(chronological)
	}
	recent := make([]CommitEntryItem, 0, capHint)

	for i := len(chronological) - 1; i >= 0; i-- {
		c := chronological[i]
		files, _ := e.commitModifiedFilesCached(c)
		for _, p := range files {
			if _, seen := latestByPath[p]; !seen {
				latestByPath[p] = c
			}
		}
		if recentLimit <= 0 || len(recent) < recentLimit {
			fullSHA := c.Hash.String()
			recent = append(recent, CommitEntryItem{
				CommitSHA:      shortSHA(fullSHA),
				FullSHA:        fullSHA,
				RevisionNumber: revMap[fullSHA],
				AuthorName:     c.Author.Name,
				AuthorEmail:    c.Author.Email,
				TimestampISO:   c.Author.When.UTC().Format(time.RFC3339),
				CommitMessage:  strings.TrimSpace(c.Message),
				FilesChanged:   slices.Clone(files),
			})
		}
	}

	return &commitHistoryIndex{
		headCommit:    head,
		headRevNum:    headRev,
		chronological: chronological,
		revMap:        revMap,
		latestByPath:  latestByPath,
		recentCommits: recent,
	}, nil
}

func ftsDocFingerprint(doc store.ChapterFTSDoc) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte(doc.Title))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(doc.Headings))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(doc.BodyMarkdown))
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

func (e *BookEngine) buildChapterViewLocked(
	item renderer.SummaryEntry,
	histIdx *commitHistoryIndex,
	nextCache map[string]cachedChapterRender,
) (*renderer.ChapterView, store.ChapterFTSDoc, bool, error) {
	slug := item.Slug
	relPath := filepath.ToSlash(filepath.Join("src", slug+".md"))
	rawBytes, err := e.readSrcFileSafe(slug + ".md")
	if err != nil {
		return nil, store.ChapterFTSDoc{}, false, err
	}
	contentHash := sha256.Sum256(rawBytes)
	mdText := string(rawBytes)

	var (
		renderedHTML template.HTML
		title        string
		headings     []string
		wordCount    int32
		calloutCount int32
		cacheHit     bool
	)
	if prev, ok := e.chapterRenderCache[slug]; ok && prev.contentHash == contentHash {
		renderedHTML = prev.renderedHTML
		title = prev.parsedTitle
		headings = prev.headings
		wordCount = prev.wordCount
		calloutCount = prev.calloutCount
		nextCache[slug] = prev
		cacheHit = true
		e.chapterRenderHits.Add(1)
	} else {
		renderedHTML, title, headings, wordCount, err = renderer.RenderMarkdownToHTML(mdText)
		if err != nil {
			return nil, store.ChapterFTSDoc{}, false, err
		}
		calloutCount = countChapterInlineCallouts(mdText)
		nextCache[slug] = cachedChapterRender{
			contentHash:  contentHash,
			renderedHTML: renderedHTML,
			parsedTitle:  title,
			headings:     headings,
			wordCount:    wordCount,
			calloutCount: calloutCount,
		}
		e.chapterRenderMisses.Add(1)
	}

	if title == "" {
		if item.SummaryTitle != "" {
			title = item.SummaryTitle
		} else {
			title = slug
		}
	}

	lastCommit := histIdx.latestByPath[relPath]
	if lastCommit == nil {
		lastCommit = histIdx.headCommit
	}
	lastSHA := shortSHA(lastCommit.Hash.String())
	revNum := histIdx.revMap[lastCommit.Hash.String()]
	if revNum <= 0 {
		revNum = 1
	}

	liveURL := fmt.Sprintf("%s/chapters/%s", e.baseURL, slug)
	permalinkURL := fmt.Sprintf("%s/chapters/%s/rev/%s", e.baseURL, slug, lastSHA)

	ftsDoc := store.ChapterFTSDoc{
		Slug:         slug,
		Title:        title,
		Headings:     strings.Join(headings, " "),
		BodyMarkdown: mdText,
	}

	cv := &renderer.ChapterView{
		Slug:                 slug,
		NumberLabel:          item.NumberLabel,
		PartTitle:            item.PartTitle,
		StartsNewPart:        item.StartsNewPart,
		Depth:                item.Depth,
		ParentSlug:           item.ParentSlug,
		Title:                title,
		Markdown:             mdText,
		RenderedHTML:         renderedHTML,
		WordCount:            wordCount,
		OpenCommentCount:     calloutCount,
		LastCommitSHA:        lastSHA,
		RevisionNumber:       revNum,
		LastAuthor:           lastCommit.Author.Name,
		LastUpdatedISO:       lastCommit.Author.When.UTC().Format(time.RFC3339),
		PermalinkURL:         permalinkURL,
		LifecycleStatus:      "current",
		IsLatest:             true,
		LatestRevisionSHA:    lastSHA,
		LatestRevisionNumber: revNum,
		LatestLiveURL:        liveURL,
	}
	return cv, ftsDoc, cacheHit, nil
}

func linkChapterPagination(chapters []*renderer.ChapterView) {
	for i, ch := range chapters {
		if i > 0 {
			ch.PrevSlug = chapters[i-1].Slug
			ch.PrevTitle = chapters[i-1].Title
		}
		if i+1 < len(chapters) {
			ch.NextSlug = chapters[i+1].Slug
			ch.NextTitle = chapters[i+1].Title
		}
	}
}

func toCommitSummaryViews(commits []CommitEntryItem) []renderer.CommitSummaryView {
	out := make([]renderer.CommitSummaryView, 0, len(commits))
	for _, c := range commits {
		out = append(out, renderer.CommitSummaryView{
			ShortSHA:       c.CommitSHA,
			FullSHA:        c.FullSHA,
			RevisionNumber: c.RevisionNumber,
			AuthorName:     c.AuthorName,
			AuthorEmail:    c.AuthorEmail,
			TimestampISO:   c.TimestampISO,
			CommitMessage:  c.CommitMessage,
			FilesChanged:   c.FilesChanged,
		})
	}
	return out
}

func (e *BookEngine) rebuildSnapshotAndFTSLocked(ctx context.Context) error {
	start := time.Now()
	summaryEntries, summaryText, err := e.parseOrderedChapterEntriesLocked()
	if err != nil {
		return err
	}

	histIdx, err := e.buildCommitHistoryIndexLocked(0)
	if err != nil {
		return err
	}

	renderStart := time.Now()
	chapters := make([]*renderer.ChapterView, 0, len(summaryEntries))
	bySlug := make(map[string]*renderer.ChapterView, len(summaryEntries))
	ftsDocs := make([]store.ChapterFTSDoc, 0, len(summaryEntries))
	nextRenderCache := make(map[string]cachedChapterRender, len(summaryEntries))
	nextFTSHashes := make(map[string][32]byte, len(summaryEntries))
	var (
		totalWords       int32
		chaptersRendered int
		chaptersCached   int
	)

	for _, item := range summaryEntries {
		cv, ftsDoc, cacheHit, err := e.buildChapterViewLocked(item, histIdx, nextRenderCache)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if cacheHit {
			chaptersCached++
		} else {
			chaptersRendered++
		}
		chapters = append(chapters, cv)
		bySlug[item.Slug] = cv
		ftsDocs = append(ftsDocs, ftsDoc)
		nextFTSHashes[item.Slug] = ftsDocFingerprint(ftsDoc)
		totalWords += cv.WordCount
	}
	renderDur := time.Since(renderStart)

	ftsStart := time.Now()
	var (
		ftsUpdated int
		ftsDeleted int
	)
	if !e.ftsInitialized {
		if err := e.store.ReplaceAllChaptersFTS(ctx, ftsDocs); err != nil {
			return fmt.Errorf("replace chapters fts: %w", err)
		}
		e.ftsInitialized = true
		e.indexedFTSHashes = nextFTSHashes
		ftsUpdated = len(ftsDocs)
	} else {
		var deleteSlugs []string
		for oldSlug := range e.indexedFTSHashes {
			if _, stillPresent := nextFTSHashes[oldSlug]; !stillPresent {
				deleteSlugs = append(deleteSlugs, oldSlug)
			}
		}
		var upsertDocs []store.ChapterFTSDoc
		for _, doc := range ftsDocs {
			newHash := nextFTSHashes[doc.Slug]
			if oldHash, existed := e.indexedFTSHashes[doc.Slug]; !existed || oldHash != newHash {
				upsertDocs = append(upsertDocs, doc)
			}
		}
		if err := e.store.SyncChaptersFTS(ctx, deleteSlugs, upsertDocs); err != nil {
			e.ftsInitialized = false
			return fmt.Errorf("sync chapters fts: %w", err)
		}
		e.indexedFTSHashes = nextFTSHashes
		ftsUpdated = len(upsertDocs)
		ftsDeleted = len(deleteSlugs)
	}
	ftsDur := time.Since(ftsStart)
	e.chapterRenderCache = nextRenderCache
	e.chapterRenderEntries.Store(int64(len(nextRenderCache)))
	linkChapterPagination(chapters)

	recentAct, actErr := e.store.ListActivity(ctx, "", 30)
	if actErr != nil {
		slog.Warn("snapshot_list_activity_failed", "error", actErr)
	}
	timelineRecords, tlErr := e.store.ListEditorialTimelineEntries(ctx, 0)
	if tlErr != nil {
		slog.Warn("snapshot_list_timeline_failed", "error", tlErr)
	}
	timelineState, stErr := e.store.GetEditorialTimelineState(ctx)
	if stErr != nil {
		slog.Warn("snapshot_get_timeline_state_failed", "error", stErr)
	}
	pendingCount, pStart, pEnd := computePendingTimelineWindow(histIdx.headRevNum, timelineState)
	nowUTC := time.Now().UTC()
	boardOpenItems, liveCalloutFPs := extractAllBoardOpenItems(chapters, nowUTC)
	boardResolvedItems := e.extractRecentlyResolvedBoardItemsLocked(histIdx.chronological, histIdx.revMap, bySlug, liveCalloutFPs, nowUTC)
	canonicalizeResolvedBoardOwners(boardOpenItems, boardResolvedItems)
	boardOwners := summarizeBoardOwners(boardOpenItems)
	openCallouts := toFrontPageOpenCallouts(boardOpenItems)
	headSHA := shortSHA(histIdx.headCommit.Hash.String())

	var authorViews []renderer.AuthorProfileView
	if dbAuthors, aErr := e.store.ListAuthors(ctx); aErr == nil {
		for _, a := range dbAuthors {
			authorViews = append(authorViews, renderer.AuthorProfileView{
				ID:          a.ID,
				DisplayName: a.DisplayName,
				Email:       a.GitEmail,
				RoleBadge:   a.RoleBadge,
			})
		}
	} else {
		slog.Warn("snapshot_list_authors_failed", "error", aErr)
	}

	var rawBookConfig []byte
	if cfgBytes, cfgErr := e.readSrcFileSafe("book.json"); cfgErr == nil {
		rawBookConfig = cfgBytes
	} else if !os.IsNotExist(cfgErr) {
		slog.Warn("book_config_read_failed", "error", cfgErr)
	}
	effCfg, cfgWarning := ResolveEffectiveBookConfig(e.cfg, rawBookConfig)
	e.effectiveCfg.Store(&effCfg)
	if cfgWarning != "" {
		slog.Warn("book_config_parse_failed", "warning", cfgWarning)
		if alerter := e.AlertNotifier(); alerter != nil {
			alerter.DispatchAsyncAlert(ctx, "book_config_parse_failed", 0, "Invalid src/book.json; falling back to server defaults", cfgWarning)
		}
	}

	graphSnap, graphErr := e.rebuildGraphIndexLocked(ctx, chapters, bySlug, histIdx)
	if graphErr != nil {
		slog.Warn("graph_index_rebuild_failed", "error", graphErr)
	}

	e.snapshot.Store(&renderer.RenderedBook{
		BookTitle:     effCfg.BookTitle,
		BookKicker:    effCfg.BookKicker,
		BookLanguage:  effCfg.Language,
		MCPName:       e.MCPName(),
		HidePoweredBy: effCfg.HidePoweredBy,
		Announcement: renderer.AnnouncementView{
			ID:          effCfg.Announcement.ID,
			Text:        effCfg.Announcement.Text,
			LinkLabel:   effCfg.Announcement.LinkLabel,
			LinkURL:     effCfg.Announcement.LinkURL,
			Dismissible: effCfg.Announcement.Dismissible,
		},
		BookConfig: renderer.BookConfigView{
			Language:         effCfg.Language,
			MaxHeadingChars:  effCfg.Lint.MaxHeadingChars,
			ForbidEmDash:     effCfg.Lint.ForbidEmDash,
			BannedWords:      slices.Clone(effCfg.Lint.BannedWords),
			TimelineGuidance: effCfg.TimelineGuidance,
			HasExtraLLMs:     effCfg.ExtraLLMsMarkdown != "",
			HidePoweredBy:    effCfg.HidePoweredBy,
			HasAnnouncement:  effCfg.Announcement.Active(),
			AnnouncementID:   effCfg.Announcement.ID,
			FromRepoFile:     effCfg.FromRepoFile,
			ConfigWarning:    cfgWarning,
		},
		Authors:                authorViews,
		HeadCommitSHA:          headSHA,
		HeadRevisionNumber:     histIdx.headRevNum,
		SummaryMarkdown:        summaryText,
		Chapters:               chapters,
		BySlug:                 bySlug,
		RecentCommits:          toCommitSummaryViews(histIdx.recentCommits),
		RecentActivity:         recentAct,
		TimelineEntries:        toTimelineMilestoneViews(timelineRecords, bySlug),
		PendingTimelineCommits: pendingCount,
		PendingStartRevision:   pStart,
		PendingEndRevision:     pEnd,
		OpenCallouts:           openCallouts,
		BoardOpenItems:         boardOpenItems,
		BoardResolvedItems:     boardResolvedItems,
		BoardOwners:            boardOwners,
		Graph:                  graphSnap,
		CustomCSSURL:           strings.TrimSpace(e.cfg.CustomCSSURL),
	})
	slog.Info("snapshot_rebuilt",
		"head_sha", headSHA,
		"revision", fmt.Sprintf("r%d", histIdx.headRevNum),
		"chapters", len(chapters),
		"chapters_rendered", chaptersRendered,
		"chapters_cached", chaptersCached,
		"fts_updated", ftsUpdated,
		"fts_deleted", ftsDeleted,
		"total_words", totalWords,
		"open_callouts", len(openCallouts),
		"render_ms", renderDur.Milliseconds(),
		"fts_ms", ftsDur.Milliseconds(),
		"duration_ms", time.Since(start).Milliseconds(),
	)
	return nil
}
