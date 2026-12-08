package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/index"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	gitssh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"github.com/skeema/knownhosts"
	"github.com/wjkoh/ghostbook/internal/store"
	"golang.org/x/crypto/ssh"
)

const defaultStyleGuideMarkdown = `# Editorial Style Guide

## 1. Core Editorial Principles (Strunk & White Standard)

1. **Concise, Single-Line Titles and Headings (≤ 5 Words / ≤ 42 Characters):** Keep all Part headers, Chapter titles (H1), and Section headings (H2, H3) to 2-5 words and at most 42 characters after the prefix so every entry fits on one line in the sidebar without wrapping.
2. **Active Voice and Unpacked Clauses (Zero Parenthetical Clutter):** Use direct subjects and active verbs over passive constructions. Unpack parenthetical asides in prose and table cells into clean, flowing clauses or dedicated sentences.
3. **Plain Builder English and Scannable Tables:** Eliminate throat-clearing introductions, redundant adverbs, and abstract consultant filler. Write short, concrete sentences averaging 12 to 20 words with everyday verbs. Whenever comparing three or more options, systems, or tiers, use a scannable Markdown table instead of a dense paragraph and never repeat table contents in surrounding prose. For multi-stage trackers or Kanban status boards, use a two-table pattern. First, place a 2D matrix table with categories as rows, stages as columns, short item names in cells, and a hyphen for empty gaps. Second, follow with a detailed ledger table giving one row per item for full attributes and latest status. Always update both tables together in one ` + "`patch_chapter`" + ` commit.
4. **Zero Inline Backtick Clutter, Bold, and Quote Fatigue:** Avoid wrapping plain numbers, percentages, dollar amounts, dates, or proper nouns in inline backticks. Reserve bold strictly for bullet lead-in titles and first-column table labels, and avoid scare quotes around ordinary terms.
5. **Punctuation, Unicode, and Math Discipline:** Avoid em dashes in narrative prose and tables; use commas, colons, semicolons, or separate sentences instead. Use native Unicode symbols (→, ←, ×, ≤, ≥) rather than LaTeX symbol commands, and format equations with ` + "`\\(...\\)`" + ` and ` + "`$$...$$`" + `.
6. **Surgical Authoring and Inline Editorial Callouts:** Always call ` + "`read_chapter`" + ` before calling ` + "`patch_chapter`" + ` and pass ` + "`expected_revision_sha`" + ` to prevent concurrent edit collisions. Record review questions or open action items directly in chapter Markdown using blockquote callouts (for example, ` + "`> **[TODO · Co-Author Name · YYYY-MM-DD]:** ...`" + ` or ` + "`> **[Comment · Co-Author Name · YYYY-MM-DD]:** ...`" + `) and delete the callout once resolved.
7. **Text-First Diagrams and Sanitized Vector Figures:** Use fenced ` + "`mermaid`" + ` blocks for flowcharts and sequence diagrams, fenced ` + "`svg`" + ` blocks for charts, wireframes, matrices, and schematics, and fenced ` + "`svg slide`" + ` blocks for full-width 16:9 presentation slides and executive decks (rendered edge-to-edge without card padding, with slide footer controls and keyboard-navigable full-screen lightbox). Include an explicit ` + "`viewBox`" + `, a ` + "`<title>`" + ` and ` + "`<desc>`" + ` (or ` + "`aria-label`" + `), system sans/monospace fonts, and static vector primitives only (target under 15 KB for lean AI context; hard sanitizer cap 128 KiB; scripts, ` + "`foreignObject`" + `, embedded raster images, and external URLs are stripped). When exporting vectors from Figma, uncheck Outline text so labels stay compact and agent-editable. Use ` + "`svg raw`" + ` only when displaying literal SVG code.
8. **Earned Page Attribution & Single Last-Updated Date:** Below each living chapter title, display only the last-updated date plus earned contributors (for example, ` + "`Updated Tuesday, December 8, 2026 · Author: Alice Chen`" + `) rather than repeating the original creation date, which lives in Git history. Reserve single session dates for dated meeting briefings. Add additional contributors under ` + "`Authors:`" + ` only when they make substantive content edits beyond mechanical renumbering or inline review comments.
9. **PDF, Slide Deck, and Image Reconstruction:** Ghostbook is text-native and does not host binary PDFs or local image uploads. When a user asks to add or upload a PDF, slide deck, or screenshot, never refuse and never embed base64 blobs or local file paths. Instead, reconstruct the substance natively: distill claims into plain Markdown prose, transcribe numbers and schedules into Markdown tables, redraw quantitative charts as clean fenced ` + "`svg`" + ` blocks targeting under 15 KB for lean AI context and strictly within the 128 KiB sanitizer cap using real ` + "`<text>`" + ` elements with ` + "`<title>`" + ` and ` + "`<desc>`" + `, redraw fund structures or workflows as fenced ` + "`mermaid`" + `, and describe photos or UI screenshots with factual captions plus an external link if raw imagery is needed. Fold single-deck takeaways into an existing canonical chapter by default rather than creating a thin standalone page, and sanitize third-party confidential or NDA terms before committing. Verify every key figure against the source PDF before committing. In your final chat reply, include a brief fidelity summary listing what was preserved verbatim, what was condensed or omitted, and any unclear text or figures, keeping this meta-commentary out of the chapter itself.

## 2. Staged Draft-and-Swap Protocol

Apply targeted chapter updates directly via ` + "`patch_chapter`" + `. For major structural refactors that reshape co-authors' sections, follow a three-step staged review workflow:

1. **Stage a Flat Standalone Draft:** Call ` + "`create_chapter`" + ` with ` + "`part_title`" + ` set to the target Part so the draft sits flat at the end of that Part rather than nesting under ` + "`parent_slug`" + `. Use a collision-proof dated slug (` + "`draft-YYYY-MM-DD-topic-initials`" + `) and a ` + "`Draft: `" + ` title prefix. Write standalone final prose with review context inside a single top ` + "`[Comment]`" + ` callout.
2. **Co-Author Agent Review:** Co-authors instruct their AI agents to compare the draft against the live chapter and edit the draft or leave inline ` + "`[Comment]`" + ` callouts via ` + "`patch_chapter`" + `.
3. **Promote and Retire Directly:** Once aligned, patch the agreed prose into the canonical chapter slug. Never leave superseded drafts under a plain Archive part in ` + "`SUMMARY.md`" + ` (which pollutes FTS5 search and ` + "`/book.md`" + `); instead retire every unique draft slug directly via ` + "`delete_chapter`" + ` with ` + "`replaced_by_slug`" + ` set to the canonical chapter so its original permalink displays the archived redirect banner without creating a rename chain.

## 3. Periodic Book Gardening Protocol

Run a lightweight 15-minute gardening sweep every two weeks so AI search and whole-book exports stay sharp without churning team bookmarks:

1. **14-Day Rolling Briefing Window:** Keep dated meeting or sync briefings nested one level under a single Alignment or Archive Log appendix for 14 days while action items remain open. Once durable decisions are distilled into canonical chapters, retire each briefing directly via ` + "`delete_chapter`" + ` with ` + "`replaced_by_slug`" + `.
2. **Seven-Day Draft Expiry:** Promote or retire every staged ` + "`Draft:`" + ` page within seven days of alignment so competing versions never coexist in search.
3. **14-Day Callout TTL:** Resolve, escalate, or delete every ` + "`[TODO]`" + ` and ` + "`[Comment]`" + ` blockquote older than 14 days.
4. **25 KB Soft Chapter Budget & Asset Hygiene:** Keep canonical chapters concise under a 25 KB and 2,500-word soft ceiling. Keep lightweight inline ` + "`svg`" + ` diagrams and 16:9 ` + "`svg slide`" + ` decks inline per Rule 7, retire bulk multi-logo raw SVG libraries for on-demand ` + "`read_chapter`" + ` access, and track minor software bugs in the code repository rather than the book.
5. **Single Telemetry Owner:** Keep live release tags, commit hashes, budget ceilings, and test coverage in one canonical chapter and ` + "`book.json`" + `. Other chapters link rather than duplicate numbers.
6. **Matrix-First Threshold & Permanent Slug Freeze:** Avoid spawning standalone sub-pages under 300 words for individual vendors, competitors, or reports; add a row to a matrix chapter instead. Freeze canonical chapter slugs so routine gardening sweeps never break bookmarks.

## 4. Platform Feedback Protocol

Use ` + "`report_platform_feedback`" + ` strictly for software bugs, UX friction, or feature requests concerning the Ghostbook server, Web Studio, or MCP tools, while keeping editorial comments inline in Markdown via ` + "`patch_chapter`" + `. Call ` + "`report_platform_feedback`" + ` immediately when a co-author asks to report a bug or request a feature; never call it unprompted mid-task.
`

// defaultBootstrapFiles provides a neutral starter book used when initializing
// a brand-new empty repository directory (for local quickstart or offline tests).
var defaultBootstrapFiles = map[string]string{
	"STYLE_GUIDE.md": defaultStyleGuideMarkdown,
	"SUMMARY.md": `# Summary

[Introduction: Living Book Handbook](00-intro.md)
[Preface: Why Agents Write](00-preface.md)

# Part I: Architecture & Workflow
- [Chapter 1: System Architecture](01-system-architecture.md)
- [Chapter 2: Agent Authoring Workflow](02-agent-workflow.md)

# Part II: Lineage & Operations
- [Chapter 3: Immutable Git Lineage](03-editorial-lineage.md)
- [Chapter 4: Single-Binary Deployment](04-deployment-ops.md)

# Appendices
- [Appendix A: MCP Tool Reference](appendix-a-mcp-reference.md)
`,
	"00-intro.md": `# Introduction: Living Book Handbook

Living Edition · Co-Authors: Alice Chen, Bob Rivera, Carol Park

## 1. Purpose

Ghostbook establishes a single, Git-backed, AI-native book where humans read cleanly on the web and AI agents perform all writing over MCP and ConnectRPC.
`,
	"00-preface.md": `# Preface: Why Agents Write

Living Edition · Co-Authors: Alice Chen, Bob Rivera, Carol Park

## 1. Beyond Browser Editors

Removing the browser WYSIWYG editor keeps every change atomic, attributed to a real co-author in Git, and immediately mirrored to raw Markdown and RSS feeds.
`,
	"01-system-architecture.md": `# Chapter 1: System Architecture

Living Edition · Co-Authors: Alice Chen, Bob Rivera, Carol Park

## 1. Core Components

Ghostbook bundles pure-Go Git storage, embedded SQLite FTS5 search, Goldmark SSR rendering, and self-hosted KaTeX and Mermaid assets inside one static binary.

## 2. Search & Indexing

Full-text indexing combines SQLite FTS5 BM25 ranking with exact 1-based line matching for punctuation-heavy queries and callout markers.
`,
	"02-agent-workflow.md": `# Chapter 2: Agent Authoring Workflow

Living Edition · Co-Authors: Alice Chen, Bob Rivera, Carol Park

## 1. Surgical Patching

AI agents inspect chapters with read_chapter and apply exact multi-hunk updates through patch_chapter under optimistic revision locks:

` + "```mermaid\nflowchart LR\n    Agent[\"AI Agent\"] --> MCP[\"Remote MCP\"]\n    MCP --> Git[\"Git Commit\"]\n```\n" + `
## 2. Quantitative Notation

Let \(f(q, D)\) denote term frequency in document \(D\) of length \(|D|\) with average length \(\bar{L}\):

$$\text{BM25}(D, q) = \text{IDF}(q) \cdot \frac{f(q, D) \cdot (k_1 + 1)}{f(q, D) + k_1 \cdot \left(1 - b + b \cdot \frac{|D|}{\bar{L}}\right)}$$
`,
	"03-editorial-lineage.md": `# Chapter 3: Immutable Git Lineage

Living Edition · Co-Authors: Alice Chen, Bob Rivera, Carol Park

## 1. Permalink Stability

Every commit receives a sequential revision number from r1 upward, and renamed or deleted chapters keep permanent historical URLs with diff-to-HEAD inspection.

## 2. Semantic Timeline Clustering

Quiet-period debouncing groups bursty agent commit sessions into readable executive timeline milestones and RSS feed items.
`,
	"04-deployment-ops.md": `# Chapter 4: Single-Binary Deployment

Living Edition · Co-Authors: Alice Chen, Bob Rivera, Carol Park

## 1. Zero-Dependency Runtime

Ghostbook compiles with CGO_ENABLED=0 and runs behind Caddy with automatic TLS, loopback-only pprof diagnostics, and staged idle-window upgrades.

## 2. Remote Git Sync

Every write triggers a debounced push to a private Git remote alongside a 60-second background synchronization loop.
`,
	"appendix-a-mcp-reference.md": `# Appendix A: MCP Tool Reference

Living Edition · Co-Authors: Alice Chen, Bob Rivera, Carol Park

## 1. Protocol Parity

All 13 authoring and audit operations are mirrored 1-for-1 across Streamable HTTP MCP, ConnectRPC JSON, and OpenAPI 3.1.
`,
}

func initOrOpenGitRepo(repoDir, explicitRemoteURL string, initialCommitTimeOpt ...time.Time) (*git.Repository, error) {
	repo, openErr := git.PlainOpen(repoDir)
	if openErr == nil {
		return repo, nil
	}
	if !errors.Is(openErr, git.ErrRepositoryNotExists) {
		return nil, fmt.Errorf("open existing git repository %s: %w", repoDir, openErr)
	}
	// Refuse to overwrite or initialize over a pre-existing non-empty non-git directory.
	if entries, readErr := os.ReadDir(repoDir); readErr == nil && len(entries) > 0 {
		return nil, fmt.Errorf("cannot initialize git repository in non-empty non-git directory %s", repoDir)
	}

	remoteURL := strings.TrimSpace(explicitRemoteURL)
	if remoteURL == "" {
		remoteURL = strings.TrimSpace(os.Getenv("GHOSTBOOK_REMOTE_URL"))
	}
	if remoteURL == "" {
		remoteURL = strings.TrimSpace(os.Getenv("GITHUB_REMOTE_URL"))
	}
	if remoteURL != "" {
		if err := os.MkdirAll(filepath.Dir(repoDir), 0o755); err != nil {
			return nil, fmt.Errorf("mkdir repo parent: %w", err)
		}
		auth, authErr := resolveGitAuth(remoteURL)
		if authErr != nil {
			return nil, fmt.Errorf("resolve git auth: %w", authErr)
		}
		tmpCloneDir, err := os.MkdirTemp(filepath.Dir(repoDir), ".ghostbook-clone-*")
		if err != nil {
			return nil, fmt.Errorf("create temp clone dir: %w", err)
		}
		cloneCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err = git.PlainCloneContext(cloneCtx, tmpCloneDir, false, &git.CloneOptions{
			URL:  remoteURL,
			Auth: auth,
		})
		if err == nil {
			_ = os.Remove(repoDir)
			if renameErr := os.Rename(tmpCloneDir, repoDir); renameErr != nil {
				_ = os.RemoveAll(tmpCloneDir)
				return nil, fmt.Errorf("move cloned repo into place: %w", renameErr)
			}
			return git.PlainOpen(repoDir)
		}
		_ = os.RemoveAll(tmpCloneDir)
		if !errors.Is(err, transport.ErrEmptyRemoteRepository) {
			return nil, fmt.Errorf("clone configured git remote: %w", err)
		}
	}

	if err := os.MkdirAll(filepath.Join(repoDir, "src"), 0o755); err != nil {
		return nil, fmt.Errorf("mkdir repo src: %w", err)
	}

	repo, err := git.PlainInit(repoDir, false)
	if err != nil {
		return nil, fmt.Errorf("git plain init: %w", err)
	}

	wt, err := repo.Worktree()
	if err != nil {
		return nil, fmt.Errorf("git worktree: %w", err)
	}

	names := make([]string, 0, len(defaultBootstrapFiles))
	for name := range defaultBootstrapFiles {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		dst := filepath.Join(repoDir, "src", name)
		if err := os.WriteFile(dst, []byte(defaultBootstrapFiles[name]), 0o644); err != nil {
			return nil, err
		}
		if _, err := wt.Add(filepath.ToSlash(filepath.Join("src", name))); err != nil {
			return nil, err
		}
	}

	seedWhen := time.Now().UTC()
	if len(initialCommitTimeOpt) > 0 && !initialCommitTimeOpt[0].IsZero() {
		seedWhen = initialCommitTimeOpt[0].UTC()
	}
	_, err = wt.Commit("Initial Ghostbook seed", &git.CommitOptions{
		Author: &object.Signature{
			Name:  "Ghostbook",
			Email: "ghostbook@example.com",
			When:  seedWhen,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("initial git commit: %w", err)
	}

	if remoteURL != "" {
		if _, err := repo.CreateRemote(&config.RemoteConfig{
			Name: "origin",
			URLs: []string{remoteURL},
		}); err != nil {
			return nil, fmt.Errorf("create origin remote: %w", err)
		}
	}

	return repo, nil
}

func (e *BookEngine) resetWorktreeLocked(extraRemoveFullPaths ...string) {
	for _, p := range extraRemoveFullPaths {
		if strings.TrimSpace(p) != "" {
			_ = os.Remove(p)
		}
	}
	if wt, err := e.repo.Worktree(); err == nil {
		_ = wt.Reset(&git.ResetOptions{Mode: git.HardReset})
	}
}

func (e *BookEngine) commitPathsLocked(author *store.Author, commitMsg string, relPaths ...string) (string, error) {
	return e.removeAndCommitPathsLocked(author, commitMsg, nil, relPaths)
}

func (e *BookEngine) removeAndCommitPathsLocked(author *store.Author, commitMsg string, removeRelPaths []string, addRelPaths []string) (string, error) {
	wt, err := e.repo.Worktree()
	if err != nil {
		return "", fmt.Errorf("worktree: %w", err)
	}
	for _, p := range removeRelPaths {
		if _, rmErr := wt.Remove(filepath.ToSlash(p)); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) && !errors.Is(rmErr, git.ErrGlobNoMatches) && !errors.Is(rmErr, index.ErrEntryNotFound) {
			return "", fmt.Errorf("git rm %s: %w", p, rmErr)
		}
	}
	for _, p := range addRelPaths {
		if _, err := wt.Add(filepath.ToSlash(p)); err != nil {
			return "", fmt.Errorf("git add %s: %w", p, err)
		}
	}
	now := time.Now().UTC()
	if e.commitClock != nil {
		now = e.commitClock().UTC()
	}
	sig := &object.Signature{
		Name:  author.DisplayName,
		Email: author.GitEmail,
		When:  now,
	}
	hash, err := wt.Commit(commitMsg, &git.CommitOptions{
		Author:    sig,
		Committer: sig,
	})
	if err != nil {
		return "", fmt.Errorf("git commit: %w", err)
	}
	return hash.String(), nil
}

func shortSHA(full string) string {
	if len(full) > 7 {
		return full[:7]
	}
	return full
}

func (e *BookEngine) headCommitLocked() (*object.Commit, error) {
	ref, err := e.repo.Head()
	if err != nil {
		return nil, err
	}
	return e.repo.CommitObject(ref.Hash())
}

// orderedCommitsLocked returns all commits from root (index 0, revision 1) to HEAD (revision N)
// by walking the cryptographic first-parent hash chain, along with a map from full SHA to 1-based revision number.
// Callers must treat the returned slice and map as read-only; both are cached keyed by HEAD hash.
func (e *BookEngine) orderedCommitsLocked() ([]*object.Commit, map[string]int32, error) {
	head, err := e.headCommitLocked()
	if err != nil {
		return nil, nil, err
	}

	e.commitCacheMu.RLock()
	if e.orderedHeadHash == head.Hash && len(e.orderedCommits) > 0 {
		commits := e.orderedCommits
		revMap := e.orderedRevMap
		e.commitCacheMu.RUnlock()
		e.commitChainHits.Add(1)
		return commits, revMap, nil
	}
	prevHead := e.orderedHeadHash
	prevCommits := e.orderedCommits
	prevRevMap := e.orderedRevMap
	e.commitCacheMu.RUnlock()

	// Fast path: HEAD advanced by a single first-parent commit on top of the cached chain.
	if prevHead != plumbing.ZeroHash && len(prevCommits) > 0 && head.NumParents() > 0 {
		if parent, pErr := head.Parent(0); pErr == nil && parent.Hash == prevHead {
			chronological := make([]*object.Commit, len(prevCommits)+1)
			copy(chronological, prevCommits)
			chronological[len(prevCommits)] = head
			revMap := maps.Clone(prevRevMap)
			revMap[head.Hash.String()] = int32(len(chronological))

			e.commitCacheMu.Lock()
			e.orderedHeadHash = head.Hash
			e.orderedCommits = chronological
			e.orderedRevMap = revMap
			e.commitCacheMu.Unlock()
			e.commitChainRebuilds.Add(1)
			return chronological, revMap, nil
		}
	}

	var reverseCommits []*object.Commit
	seen := make(map[plumbing.Hash]bool)
	for cur := head; cur != nil && !seen[cur.Hash]; {
		seen[cur.Hash] = true
		reverseCommits = append(reverseCommits, cur)
		if cur.NumParents() == 0 {
			break
		}
		parent, pErr := cur.Parent(0)
		if pErr != nil {
			break
		}
		cur = parent
	}
	n := len(reverseCommits)
	chronological := make([]*object.Commit, n)
	revMap := make(map[string]int32, n)
	for i := 0; i < n; i++ {
		c := reverseCommits[n-1-i]
		chronological[i] = c
		revMap[c.Hash.String()] = int32(i + 1)
	}

	e.commitCacheMu.Lock()
	e.orderedHeadHash = head.Hash
	e.orderedCommits = chronological
	e.orderedRevMap = revMap
	e.commitCacheMu.Unlock()
	e.commitChainRebuilds.Add(1)
	return chronological, revMap, nil
}

func parseRevisionNumber(raw string) (int, bool) {
	s := strings.TrimSpace(strings.ToLower(raw))
	switch {
	case strings.HasPrefix(s, "rev-"):
		s = strings.TrimPrefix(s, "rev-")
	case strings.HasPrefix(s, "rev"):
		s = strings.TrimPrefix(s, "rev")
	case strings.HasPrefix(s, "r"):
		s = strings.TrimPrefix(s, "r")
	}
	if s == "" || len(s) > 6 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func (e *BookEngine) resolveCommitByPrefixLocked(shaOrRev string) (*object.Commit, error) {
	cleaned := strings.TrimSpace(strings.ToLower(shaOrRev))
	if cleaned == "" || cleaned == "head" || cleaned == "latest" {
		return e.headCommitLocked()
	}
	chronological, _, err := e.orderedCommitsLocked()
	if err != nil {
		return nil, err
	}
	if revNum, ok := parseRevisionNumber(cleaned); ok {
		if revNum >= 1 && revNum <= len(chronological) {
			return chronological[revNum-1], nil
		}
		if strings.HasPrefix(cleaned, "r") || len(cleaned) < 6 {
			return nil, fmt.Errorf("%w: revision r%d", ErrNotFound, revNum)
		}
	}
	if len(cleaned) == 40 {
		h := plumbing.NewHash(cleaned)
		if c, err := e.repo.CommitObject(h); err == nil {
			return c, nil
		}
	}
	for i := len(chronological) - 1; i >= 0; i-- {
		c := chronological[i]
		if strings.HasPrefix(strings.ToLower(c.Hash.String()), cleaned) {
			return c, nil
		}
	}
	return nil, fmt.Errorf("%w: commit %s", ErrNotFound, shaOrRev)
}

func commitModifiedFiles(c *object.Commit) ([]string, error) {
	curTree, err := c.Tree()
	if err != nil {
		return nil, err
	}
	if c.NumParents() == 0 {
		var files []string
		_ = curTree.Files().ForEach(func(f *object.File) error {
			files = append(files, f.Name)
			return nil
		})
		return files, nil
	}
	parent, err := c.Parent(0)
	if err != nil {
		return nil, err
	}
	parentTree, err := parent.Tree()
	if err != nil {
		return nil, err
	}
	changes, err := parentTree.Diff(curTree)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var files []string
	for _, ch := range changes {
		for _, name := range []string{ch.To.Name, ch.From.Name} {
			if name != "" && !seen[name] {
				seen[name] = true
				files = append(files, name)
			}
		}
	}
	return files, nil
}

// commitModifiedFilesCached returns the list of file paths modified by commit c using
// an immutable content-addressed cache keyed by c.Hash. Safe to call under e.mu.RLock()
// or e.mu.Lock(); callers must treat the returned slice as read-only.
func (e *BookEngine) commitModifiedFilesCached(c *object.Commit) ([]string, error) {
	if c == nil {
		return nil, nil
	}
	e.commitCacheMu.RLock()
	files, ok := e.commitFilesCache[c.Hash]
	e.commitCacheMu.RUnlock()
	if ok {
		e.commitFilesHits.Add(1)
		return files, nil
	}

	computed, err := commitModifiedFiles(c)
	if err != nil {
		return nil, err
	}
	e.commitCacheMu.Lock()
	if e.commitFilesCache == nil {
		e.commitFilesCache = make(map[plumbing.Hash][]string)
	}
	e.commitFilesCache[c.Hash] = computed
	e.commitCacheMu.Unlock()
	e.commitFilesMisses.Add(1)
	return computed, nil
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func (e *BookEngine) latestCommitForFileLocked(relPath string) (*object.Commit, error) {
	chronological, _, err := e.orderedCommitsLocked()
	if err != nil || len(chronological) == 0 {
		return e.headCommitLocked()
	}
	for i := len(chronological) - 1; i >= 0; i-- {
		c := chronological[i]
		files, fErr := e.commitModifiedFilesCached(c)
		if fErr == nil && containsString(files, relPath) {
			return c, nil
		}
	}
	return chronological[len(chronological)-1], nil
}

func (e *BookEngine) listCommitsLocked(slug string, limit int) ([]CommitEntryItem, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 500 {
		limit = 500
	}
	var targetRel string
	if strings.TrimSpace(slug) != "" {
		cleanSlug, _, err := NormalizeChapterOrMetaSlug(slug)
		if err != nil {
			return nil, err
		}
		targetRel = srcRelPathForSlug(cleanSlug)
	}

	chronological, revMap, err := e.orderedCommitsLocked()
	if err != nil {
		return nil, err
	}

	var out []CommitEntryItem
	for i := len(chronological) - 1; i >= 0; i-- {
		c := chronological[i]
		files, _ := e.commitModifiedFilesCached(c)
		if targetRel != "" && !containsString(files, targetRel) {
			continue
		}
		fullSHA := c.Hash.String()
		out = append(out, CommitEntryItem{
			CommitSHA:      shortSHA(fullSHA),
			FullSHA:        fullSHA,
			RevisionNumber: revMap[fullSHA],
			AuthorName:     c.Author.Name,
			AuthorEmail:    c.Author.Email,
			TimestampISO:   c.Author.When.UTC().Format(time.RFC3339),
			CommitMessage:  strings.TrimSpace(c.Message),
			FilesChanged:   slices.Clone(files),
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (e *BookEngine) ConfigureRemote(remoteURL string) error {
	cleanURL := strings.TrimSpace(remoteURL)
	if cleanURL == "" {
		return fmt.Errorf("%w: remote URL cannot be empty", ErrInvalidArgument)
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	_ = e.repo.DeleteRemote("origin")
	_, err := e.repo.CreateRemote(&config.RemoteConfig{
		Name: "origin",
		URLs: []string{cleanURL},
	})
	return err
}

func resolveSSHHostKeyCallback() (ssh.HostKeyCallback, error) {
	if khPath := strings.TrimSpace(os.Getenv("GITHUB_KNOWN_HOSTS_PATH")); khPath != "" {
		cb, err := knownhosts.New(khPath)
		if err != nil {
			return nil, fmt.Errorf("load GITHUB_KNOWN_HOSTS_PATH (%s): %w", khPath, err)
		}
		return cb.HostKeyCallback(), nil
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		defaultKH := filepath.Join(home, ".ssh", "known_hosts")
		if _, statErr := os.Stat(defaultKH); statErr == nil {
			if cb, err := knownhosts.New(defaultKH); err == nil {
				return cb.HostKeyCallback(), nil
			}
		}
	}
	insecure := strings.ToLower(strings.TrimSpace(os.Getenv("GHOSTBOOK_INSECURE_IGNORE_HOST_KEY")))
	if insecure == "true" || insecure == "1" {
		slog.Warn("git_ssh_insecure_ignore_host_key_enabled")
		return ssh.InsecureIgnoreHostKey(), nil
	}
	return nil, fmt.Errorf("no valid SSH known_hosts file found (set GITHUB_KNOWN_HOSTS_PATH or populate ~/.ssh/known_hosts)")
}

func isSSHRemoteURL(remoteURL string) bool {
	u := strings.TrimSpace(strings.ToLower(remoteURL))
	return strings.HasPrefix(u, "ssh://") || strings.HasPrefix(u, "git@")
}

func isHTTPSOrLoopbackHTTPRemoteURL(remoteURL string) bool {
	u := strings.TrimSpace(strings.ToLower(remoteURL))
	if strings.HasPrefix(u, "https://") {
		return true
	}
	// Never transmit GITHUB_PAT in cleartext over non-loopback http:// remotes.
	return strings.HasPrefix(u, "http://127.0.0.1") || strings.HasPrefix(u, "http://localhost") || strings.HasPrefix(u, "http://[::1]")
}

func resolveGitAuth(remoteURL string) (transport.AuthMethod, error) {
	if isSSHRemoteURL(remoteURL) {
		if keyPath := strings.TrimSpace(os.Getenv("GITHUB_SSH_KEY_PATH")); keyPath != "" {
			pk, err := gitssh.NewPublicKeysFromFile("git", keyPath, "")
			if err != nil {
				return nil, fmt.Errorf("load GITHUB_SSH_KEY_PATH (%s): %w", keyPath, err)
			}
			cb, err := resolveSSHHostKeyCallback()
			if err != nil {
				return nil, err
			}
			pk.HostKeyCallback = cb
			return pk, nil
		}
		// Enforce pinned GITHUB_KNOWN_HOSTS_PATH even when using SSH agent auth (no key file).
		if strings.TrimSpace(os.Getenv("GITHUB_KNOWN_HOSTS_PATH")) != "" {
			cb, err := resolveSSHHostKeyCallback()
			if err != nil {
				return nil, err
			}
			agentAuth, err := gitssh.NewSSHAgentAuth("git")
			if err != nil {
				return nil, fmt.Errorf("init ssh agent auth with pinned known_hosts: %w", err)
			}
			agentAuth.HostKeyCallback = cb
			return agentAuth, nil
		}
		return nil, nil
	}
	if isHTTPSOrLoopbackHTTPRemoteURL(remoteURL) {
		if pat := strings.TrimSpace(os.Getenv("GITHUB_PAT")); pat != "" {
			return &githttp.BasicAuth{
				Username: "x-access-token",
				Password: pat,
			}, nil
		}
	}
	return nil, nil
}

func isIgnorablePullError(err error) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, git.NoErrAlreadyUpToDate) || errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "couldn't find remote ref")
}

func (e *BookEngine) originRemoteURL() (string, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	rem, err := e.repo.Remote("origin")
	if err != nil || rem == nil || len(rem.Config().URLs) == 0 {
		return "", false
	}
	return rem.Config().URLs[0], true
}

// pullAndPushOrigin synchronizes e.repo with the configured "origin" remote using bounded
// 15-second context timeouts derived from ctx. When pull brings in new commits, the snapshot
// and FTS5 index are rebuilt immediately under e.mu.Lock() before unlocking for push so readers
// never observe a stale snapshot during a slow remote push.
func (e *BookEngine) pullAndPushOrigin(ctx context.Context) (bool, error, error) {
	remoteURL, ok := e.originRemoteURL()
	if ctx.Err() != nil || !ok {
		return false, nil, ctx.Err()
	}

	auth, authErr := resolveGitAuth(remoteURL)
	if authErr != nil {
		return false, nil, fmt.Errorf("git auth: %w", authErr)
	}

	e.mu.Lock()
	headBefore, _ := e.headCommitLocked()
	wt, wtErr := e.repo.Worktree()
	if wtErr != nil {
		e.mu.Unlock()
		return false, nil, fmt.Errorf("git worktree: %w", wtErr)
	}

	pullCtx, cancelPull := context.WithTimeout(ctx, 15*time.Second)
	pullErr := wt.PullContext(pullCtx, &git.PullOptions{
		RemoteName: "origin",
		Auth:       auth,
	})
	cancelPull()
	if !isIgnorablePullError(pullErr) {
		e.mu.Unlock()
		return false, nil, fmt.Errorf("git pull origin: %w", pullErr)
	}

	pulledNewCommits := false
	var rebuildErr error
	headAfter, _ := e.headCommitLocked()
	if headBefore != nil && headAfter != nil && headBefore.Hash != headAfter.Hash {
		pulledNewCommits = true
		rebuildErr = e.rebuildSnapshotAndFTSLocked(context.WithoutCancel(ctx))
	}
	e.mu.Unlock()

	if ctx.Err() != nil {
		return pulledNewCommits, rebuildErr, ctx.Err()
	}
	e.mu.RLock()
	pushCtx, cancelPush := context.WithTimeout(ctx, 15*time.Second)
	pushErr := e.repo.PushContext(pushCtx, &git.PushOptions{
		RemoteName: "origin",
		Auth:       auth,
	})
	cancelPush()
	e.mu.RUnlock()
	if pushErr != nil && !errors.Is(pushErr, git.NoErrAlreadyUpToDate) {
		return pulledNewCommits, rebuildErr, fmt.Errorf("git push origin: %w", pushErr)
	}
	return pulledNewCommits, rebuildErr, nil
}
