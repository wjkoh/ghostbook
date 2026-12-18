package engine

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wjkoh/ghostbook/internal/renderer"
	"github.com/wjkoh/ghostbook/internal/store"
)

// DemoSeedResult summarizes the seeded demo corpus, co-authors, and notable lineage routes
// created by SeedDemoBook for interactive exploration and automated browser QA.
type DemoSeedResult struct {
	Seeded              bool
	Authors             []store.Author
	HeadRevision        int32
	HeadSHA             string
	OutdatedChapterSlug string
	OutdatedRevision    string
	DiagramChapterSlug  string
	DiagramChapterSHA   string
	RenamedFromSlug     string
	RenamedToSlug       string
	RetiredDraftSlug    string
	RetiredDraftSHA     string
}

// SeedDemoBook populates a fresh GhostBook engine and SQLite store with a realistic
// multi-author, multi-commit living book ("Atlas Systems Handbook") so users and automated
// browser checks can immediately explore every GhostBook view without external API keys.
//
// If the repository already has more than 1 commit (for example when resuming a persisted
// --data-dir), SeedDemoBook preserves the existing history and returns Seeded=false.
func SeedDemoBook(ctx context.Context, eng *BookEngine) (*DemoSeedResult, error) {
	if eng == nil || eng.store == nil {
		return nil, fmt.Errorf("%w: nil engine or store", ErrInvalidArgument)
	}

	if err := eng.store.SyncConfiguredAuthors(ctx, store.DefaultDemoAuthors); err != nil {
		return nil, fmt.Errorf("sync demo authors: %w", err)
	}
	authors, err := eng.store.ListAuthors(ctx)
	if err != nil {
		return nil, fmt.Errorf("list demo authors: %w", err)
	}

	snap := eng.CurrentSnapshot()
	if snap != nil && snap.HeadRevisionNumber > 1 {
		eng.mu.Lock()
		_ = eng.rebuildSnapshotAndFTSLocked(ctx)
		eng.mu.Unlock()
		snap = eng.CurrentSnapshot()
		return &DemoSeedResult{
			Seeded:              false,
			Authors:             authors,
			HeadRevision:        snap.HeadRevisionNumber,
			HeadSHA:             snap.HeadCommitSHA,
			OutdatedChapterSlug: "01-system-architecture",
			OutdatedRevision:    "r4",
			DiagramChapterSlug:  "01-system-architecture",
			DiagramChapterSHA:   chapterSHAFromSnap(snap, "01-system-architecture"),
			RenamedFromSlug:     "03-editorial-lineage",
			RenamedToSlug:       "03-lineage-and-audit",
			RetiredDraftSlug:    "draft-quorum-tuning",
		}, nil
	}

	alice, err := eng.store.ResolveAuthorName(ctx, "alice")
	if err != nil {
		return nil, fmt.Errorf("resolve alice: %w", err)
	}
	bob, err := eng.store.ResolveAuthorName(ctx, "bob")
	if err != nil {
		return nil, fmt.Errorf("resolve bob: %w", err)
	}
	carol, err := eng.store.ResolveAuthorName(ctx, "carol")
	if err != nil {
		return nil, fmt.Errorf("resolve carol: %w", err)
	}

	ctxAlice := WithAuthor(ctx, alice)
	ctxBob := WithAuthor(ctx, bob)
	ctxCarol := WithAuthor(ctx, carol)

	now := time.Now().UTC().Truncate(time.Second)
	var commitTimeUnix atomic.Int64
	commitTimeUnix.Store(now.Add(-96 * time.Hour).UnixNano())
	eng.mu.Lock()
	eng.commitClock = func() time.Time { return time.Unix(0, commitTimeUnix.Load()).UTC() }
	eng.mu.Unlock()
	defer func() {
		eng.mu.Lock()
		eng.commitClock = nil
		eng.mu.Unlock()
	}()
	setCommitOffset := func(offset time.Duration) {
		commitTimeUnix.Store(now.Add(offset).UnixNano())
	}

	headRev := func() int32 {
		if cur := eng.CurrentSnapshot(); cur != nil {
			return cur.HeadRevisionNumber
		}
		return 1
	}

	// r2: Configure src/book.json with book-level title, kicker, lint rules, and timeline guidance
	setCommitOffset(-95 * time.Hour)
	cfgOut, err := eng.PatchChapter(ctxAlice, &PatchChapterInput{
		Slug:          "BOOK_CONFIG",
		OldText:       "*",
		NewText:       demoBookConfigJSON,
		CommitMessage: "Configure book title, kicker, and editorial lint rules in book.json",
	})
	if err != nil {
		return nil, fmt.Errorf("demo r2 book.json: %w", err)
	}
	r2 := headRev()

	// r3: Expand Introduction with overview metrics table and cross-chapter links
	setCommitOffset(-92 * time.Hour)
	introOut, err := eng.PatchChapter(ctxAlice, &PatchChapterInput{
		Slug:          "00-intro",
		OldText:       "*",
		NewText:       demoIntroMarkdown,
		CommitMessage: "Expand handbook introduction with SLO matrix and navigation guide",
	})
	if err != nil {
		return nil, fmt.Errorf("demo r3 00-intro: %w", err)
	}
	r3 := headRev()

	// r4: Author Chapter 1 initial deep technical architecture with Mermaid diagrams and table
	setCommitOffset(-52 * time.Hour)
	ch1Out1, err := eng.PatchChapter(ctxAlice, &PatchChapterInput{
		Slug:          "01-system-architecture",
		OldText:       "*",
		NewText:       demoChapter1V1Markdown,
		CommitMessage: "Draft Atlas storage topology, replication sequence, and capacity targets",
	})
	if err != nil {
		return nil, fmt.Errorf("demo r4 ch1 v1: %w", err)
	}
	r4 := headRev()

	// r5: Bob refines Chapter 1 capacity SLOs, updates the inline SVG latency chart, and adds product rationale (creates multi-author Git blame + rich diff from r4)
	setCommitOffset(-47 * time.Hour)
	ch1Out2, err := eng.PatchChapter(ctxBob, &PatchChapterInput{
		Slug: "01-system-architecture",
		Patches: []ChapterPatchHunk{
			{
				OldText: "| Hot NVMe | 1.8 ms | 9.5 ms | 3x synchronous quorum | $0.24 / GB-mo |",
				NewText: "| Hot NVMe | 1.4 ms | 7.2 ms | 3x synchronous quorum | $0.22 / GB-mo |",
			},
			{
				OldText: "All tiers run inside a single static Go binary with zero external coordinators.",
				NewText: "All tiers run inside a single static Go binary with zero external coordinators. Product teams ship regional rollouts without separate Zookeeper or etcd fleets, cutting baseline infrastructure overhead by 62%.",
			},
			{
				OldText: `  <rect x="160" y="92" width="62" height="16" rx="3" fill="#2c4f8a"/>
  <text x="230" y="104" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11.5" font-weight="600" fill="#2c4f8a">1.8 ms</text>
  <rect x="160" y="113" width="237" height="16" rx="3" fill="#9a6700"/>
  <text x="405" y="125" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11.5" font-weight="600" fill="#7d5610">9.5 ms</text>`,
				NewText: `  <rect x="160" y="92" width="35" height="16" rx="3" fill="#2c4f8a"/>
  <text x="203" y="104" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11.5" font-weight="600" fill="#2c4f8a">1.4 ms</text>
  <rect x="160" y="113" width="208" height="16" rx="3" fill="#9a6700"/>
  <text x="376" y="125" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11.5" font-weight="600" fill="#7d5610">7.2 ms</text>`,
			},
		},
		CommitMessage: "Tighten Hot NVMe P99 SLO to 7.2 ms and patch latency SVG chart",
	})
	if err != nil {
		return nil, fmt.Errorf("demo r5 ch1 v2: %w", err)
	}
	r5 := headRev()

	// r6: Carol expands Chapter 2 with KaTeX display & inline math, code blocks, and benchmark table
	setCommitOffset(-45 * time.Hour)
	ch2Out1, err := eng.PatchChapter(ctxCarol, &PatchChapterInput{
		Slug:          "02-agent-workflow",
		OldText:       "*",
		NewText:       demoChapter2V1Markdown,
		CommitMessage: "Add BM25 ranking formulas, optimistic lock protocol, and benchmark table",
	})
	if err != nil {
		return nil, fmt.Errorf("demo r6 ch2: %w", err)
	}
	r6 := headRev()

	// r7: Bob adds nested child chapter under Chapter 1 to demonstrate sidebar hierarchy (depth-1)
	setCommitOffset(-42 * time.Hour)
	subOut, err := eng.CreateChapter(ctxBob, &CreateChapterInput{
		Slug:            "01a-failover-runbook",
		Title:           "Section 1A: Regional Failover Runbook",
		ParentSlug:      "01-system-architecture",
		InitialMarkdown: demoFailoverSubchapterMarkdown,
		CommitMessage:   "Add regional failover runbook as nested child of Chapter 1",
	})
	if err != nil {
		return nil, fmt.Errorf("demo r7 01a-failover-runbook: %w", err)
	}
	r7 := headRev()

	// r8: Carol stages a draft sub-chapter under Chapter 2 for staged draft-and-swap review
	setCommitOffset(-20 * time.Hour)
	draftOut, err := eng.CreateChapter(ctxCarol, &CreateChapterInput{
		Slug:            "draft-quorum-tuning",
		Title:           "Draft: Quorum Read Tuning",
		ParentSlug:      "02-agent-workflow",
		InitialMarkdown: demoDraftQuorumMarkdown,
		CommitMessage:   "Stage draft quorum read tuning analysis for co-author review",
	})
	if err != nil {
		return nil, fmt.Errorf("demo r8 draft-quorum-tuning: %w", err)
	}
	r8 := headRev()

	// r9: Alice merges quorum tuning findings into Chapter 2
	setCommitOffset(-17 * time.Hour)
	ch2Out2, err := eng.PatchChapter(ctxAlice, &PatchChapterInput{
		Slug:          "02-agent-workflow",
		OldText:       "> **[Comment · Carol Park · 2026-11-19]:** Confirm whether follower reads should require bounded staleness under 250 ms before promoting the draft.",
		NewText:       "Bounded-staleness follower reads (max skew 200 ms) cut cross-region P99 read latency by 41% without violating monotonic session reads.\n\n> **[Comment · Carol Park · 2026-11-19]:** Verify whether read-repair throttling at 15 MB/s is conservative enough during cold replica rebuilds.",
		CommitMessage: "Merge bounded-staleness follower read findings into Chapter 2",
	})
	if err != nil {
		return nil, fmt.Errorf("demo r9 merge draft: %w", err)
	}
	r9 := headRev()

	// r10: Alice retires the merged draft with replacement lineage pointing to 02-agent-workflow
	setCommitOffset(-16 * time.Hour)
	delOut, err := eng.DeleteChapter(ctxAlice, &DeleteChapterInput{
		Slug:           "draft-quorum-tuning",
		ReplacedBySlug: "02-agent-workflow",
		Reason:         "Retire merged quorum tuning draft after folding results into Chapter 2",
	})
	if err != nil {
		return nil, fmt.Errorf("demo r10 delete draft: %w", err)
	}
	r10 := headRev()

	// r11: Bob renames Chapter 3 slug and title to demonstrate permanent slug redirect & lineage
	setCommitOffset(-3 * time.Hour)
	renOut, err := eng.RenameChapter(ctxBob, &RenameChapterInput{
		OldSlug:       "03-editorial-lineage",
		NewSlug:       "03-lineage-and-audit",
		NewTitle:      "Chapter 3: Lineage & Audit Trail",
		CommitMessage: "Rename Chapter 3 to Lineage & Audit Trail for clarity",
	})
	if err != nil {
		return nil, fmt.Errorf("demo r11 rename ch3: %w", err)
	}
	r11 := headRev()

	// r12: Carol enriches Chapter 4 deployment checklist with Caddy snippet and open TODO
	setCommitOffset(-90 * time.Minute)
	ch4Out, err := eng.PatchChapter(ctxCarol, &PatchChapterInput{
		Slug:          "04-deployment-ops",
		OldText:       "*",
		NewText:       demoChapter4Markdown,
		CommitMessage: "Document loopback Caddy deployment, memory budget, and upgrade checklist",
	})
	if err != nil {
		return nil, fmt.Errorf("demo r12 ch4: %w", err)
	}
	r12 := headRev()

	// r13: Alice publishes Chapter 5 executive briefing slide deck using full-width fenced svg slide blocks
	setCommitOffset(-40 * time.Minute)
	ch5Out, err := eng.CreateChapter(ctxAlice, &CreateChapterInput{
		Slug:            "05-executive-slides",
		Title:           "Chapter 5: Executive Briefing Slides",
		PartTitle:       "Part II: Lineage & Operations",
		InitialMarkdown: demoChapter5SlidesMarkdown,
		CommitMessage:   "Add two-slide executive briefing deck using full-width fenced svg slide blocks",
	})
	if err != nil {
		return nil, fmt.Errorf("demo r13 ch5 slides: %w", err)
	}
	r13 := headRev()

	// r14: Alice seeds src/ONTOLOGY.json with Atlas Systems Handbook domain entities and relations
	setCommitOffset(-20 * time.Minute)
	ontOut, err := eng.UpdateOntology(ctxAlice, &UpdateOntologyInput{
		AddEntityTypes:   []string{"component", "protocol", "metric", "service"},
		AddRelationTypes: []string{"depends_on", "implements", "measures", "governed_by"},
		UpsertEntities: []OntologyEntity{
			{
				ID:                 "atlas-storage",
				Type:               "component",
				Name:               "Atlas Storage Engine",
				Aliases:            []string{"Hot NVMe", "Atlas Storage"},
				Summary:            "Single-binary tiered storage engine combining Hot NVMe, Warm SSD, and Cold Object tiers.",
				PrimaryChapterSlug: "01-system-architecture",
			},
			{
				ID:                 "raft-quorum",
				Type:               "protocol",
				Name:               "Raft Synchronous Quorum",
				Aliases:            []string{"3x synchronous quorum", "Raft"},
				Summary:            "3-way synchronous replication protocol providing zero-RPO durability across availability zones.",
				PrimaryChapterSlug: "01-system-architecture",
			},
			{
				ID:                 "nvme-p99-slo",
				Type:               "metric",
				Name:               "Hot NVMe P99 Latency SLO",
				Aliases:            []string{"7.2 ms P99", "Hot NVMe P99"},
				Summary:            "Tail read/write latency target tightened to 7.2 ms for the Hot NVMe storage tier.",
				PrimaryChapterSlug: "01-system-architecture",
			},
			{
				ID:                 "regional-failover",
				Type:               "service",
				Name:               "Regional Failover Controller",
				Aliases:            []string{"Failover Runbook"},
				Summary:            "Automated promotion and drain workflow for cross-region disaster recovery.",
				PrimaryChapterSlug: "01a-failover-runbook",
			},
			{
				ID:                 "bm25-ranker",
				Type:               "component",
				Name:               "BM25 Search Ranker",
				Aliases:            []string{"BM25", "FTS5"},
				Summary:            "Full-text retrieval ranker powering low-latency chapter search and agent context lookup.",
				PrimaryChapterSlug: "02-agent-workflow",
			},
			{
				ID:                 "optimistic-lock",
				Type:               "protocol",
				Name:               "Optimistic Revision Lock",
				Aliases:            []string{"expected_revision_sha"},
				Summary:            "SHA-based concurrency control preventing silent overwrites during parallel agent edits.",
				PrimaryChapterSlug: "02-agent-workflow",
			},
			{
				ID:                 "caddy-proxy",
				Type:               "service",
				Name:               "Caddy TLS Reverse Proxy",
				Aliases:            []string{"Caddy"},
				Summary:            "Loopback-bound TLS terminator serving production GhostBook instances on a single VM.",
				PrimaryChapterSlug: "04-deployment-ops",
			},
		},
		UpsertRelations: []OntologyRelation{
			{
				From:       "atlas-storage",
				Type:       "implements",
				To:         "raft-quorum",
				SourceSlug: "01-system-architecture",
				Note:       "Hot NVMe tier commits writes through 3x synchronous Raft quorum.",
			},
			{
				From:       "nvme-p99-slo",
				Type:       "measures",
				To:         "atlas-storage",
				SourceSlug: "01-system-architecture",
				Note:       "Tracks P99 tail latency against the 7.2 ms budget.",
			},
			{
				From:       "regional-failover",
				Type:       "depends_on",
				To:         "raft-quorum",
				SourceSlug: "01a-failover-runbook",
				Note:       "Failover promotion verifies quorum leader election before shifting traffic.",
			},
			{
				From:       "bm25-ranker",
				Type:       "depends_on",
				To:         "atlas-storage",
				SourceSlug: "02-agent-workflow",
				Note:       "Indexes committed chapter revisions materialized from storage.",
			},
			{
				From:       "bm25-ranker",
				Type:       "governed_by",
				To:         "optimistic-lock",
				SourceSlug: "02-agent-workflow",
				Note:       "Concurrent agent writes must pass revision lock checks before re-indexing.",
			},
			{
				From:       "caddy-proxy",
				Type:       "depends_on",
				To:         "atlas-storage",
				SourceSlug: "04-deployment-ops",
				Note:       "Proxies HTTPS traffic to the loopback Atlas/GhostBook binary.",
			},
		},
		CommitMessage: "Seed Atlas Systems Handbook domain ontology in ONTOLOGY.json",
	})
	if err != nil {
		return nil, fmt.Errorf("demo r14 ontology: %w", err)
	}
	r14 := headRev()

	// Populate realistic staggered Editorial Timeline milestones in SQLite (newest-first)
	milestones := []store.TimelineEntryRecord{
		{
			StartRevision:     r11,
			EndRevision:       r14,
			StartCommitSHA:    renOut.NewRevisionSHA,
			EndCommitSHA:      ontOut.NewRevisionSHA,
			StartTimestampISO: now.Add(-3 * time.Hour).Format(time.RFC3339),
			TimestampISO:      now.Add(-20 * time.Minute).Format(time.RFC3339),
			CommitCount:       4,
			Revisions:         []int32{r11, r12, r13, r14},
			Title:             "Lineage Rename, Ops Playbook, Slides & Knowledge Graph",
			Summary:           "Renamed Chapter 3 to Lineage & Audit Trail with automatic cross-link rewrites, added a single-VM Caddy and memory checklist in Chapter 4, published a two-slide 16:9 executive briefing deck in Chapter 5, and seeded the Atlas domain ontology in ONTOLOGY.json.",
			ChapterSlugs:      []string{"03-lineage-and-audit", "04-deployment-ops", "05-executive-slides"},
			Authors:           []string{"Alice Chen", "Bob Rivera", "Carol Park"},
		},
		{
			StartRevision:     r8,
			EndRevision:       r10,
			StartCommitSHA:    draftOut.NewRevisionSHA,
			EndCommitSHA:      delOut.NewRevisionSHA,
			StartTimestampISO: now.Add(-20 * time.Hour).Format(time.RFC3339),
			TimestampISO:      now.Add(-16 * time.Hour).Format(time.RFC3339),
			CommitCount:       3,
			Revisions:         []int32{r8, r9, r10},
			Title:             "Quorum Read Tuning Merged & Draft Retired",
			Summary:           "Staged bounded-staleness follower read benchmarks in a review draft, folded the 41% P99 latency reduction into Chapter 2, and retired the draft while preserving its archived permalink.",
			ChapterSlugs:      []string{"02-agent-workflow"},
			Authors:           []string{"Carol Park", "Alice Chen"},
		},
		{
			StartRevision:     r4,
			EndRevision:       r7,
			StartCommitSHA:    ch1Out1.NewRevisionSHA,
			EndCommitSHA:      subOut.NewRevisionSHA,
			StartTimestampISO: now.Add(-52 * time.Hour).Format(time.RFC3339),
			TimestampISO:      now.Add(-42 * time.Hour).Format(time.RFC3339),
			CommitCount:       4,
			Revisions:         []int32{r4, r5, r6, r7},
			Title:             "Storage Topology, BM25 Ranking & Failover Runbook",
			Summary:           "Published core storage architecture diagrams, tightened Hot NVMe P99 targets to 7.2 ms, formalized BM25 ranking equations, and added the nested Regional Failover Runbook.",
			ChapterSlugs:      []string{"01-system-architecture", "01a-failover-runbook", "02-agent-workflow"},
			Authors:           []string{"Alice Chen", "Bob Rivera", "Carol Park"},
		},
		{
			StartRevision:     r2,
			EndRevision:       r3,
			StartCommitSHA:    cfgOut.NewRevisionSHA,
			EndCommitSHA:      introOut.NewRevisionSHA,
			StartTimestampISO: now.Add(-96 * time.Hour).Format(time.RFC3339),
			TimestampISO:      now.Add(-92 * time.Hour).Format(time.RFC3339),
			CommitCount:       2,
			Revisions:         []int32{r2, r3},
			Title:             "Book Governance Config & Handbook Charter",
			Summary:           "Initialized repository-level book.json editorial rules and expanded the introduction with service-level objectives and cross-chapter navigation.",
			ChapterSlugs:      []string{"00-intro"},
			Authors:           []string{"Alice Chen"},
		},
	}

	if _, err := eng.store.AppendEditorialTimelineEntries(ctx, milestones, store.TimelineStateRecord{
		LastHeadSHA:      ontOut.NewRevisionSHA,
		LastHeadRevision: r14,
		ModelName:        "demo-seed",
		UpdatedAtISO:     now.Add(-20 * time.Minute).Format(store.TimestampMillisLayout),
	}); err != nil {
		return nil, fmt.Errorf("seed demo timeline: %w", err)
	}

	// Populate realistic MCP and ConnectRPC activity audit entries (including a read + optimistic lock conflict)
	auditSeed := []store.AuditEntry{
		{
			TimestampISO: now.Add(-96 * time.Hour).Format(store.TimestampMillisLayout),
			AuthorID:     alice.ID, Protocol: "mcp", UserAgent: "Claude/2.1 (MCP)",
			ToolName: "get_table_of_contents", Status: "ok", DurationMs: 6,
		},
		{
			TimestampISO: now.Add(-95 * time.Hour).Format(store.TimestampMillisLayout),
			AuthorID:     alice.ID, Protocol: "mcp", UserAgent: "Claude/2.1 (MCP)",
			ToolName: "patch_chapter", ChapterSlug: "BOOK_CONFIG", GitCommitSHA: cfgOut.NewRevisionSHA, Status: "ok", DurationMs: 42,
		},
		{
			TimestampISO: now.Add(-92 * time.Hour).Format(store.TimestampMillisLayout),
			AuthorID:     alice.ID, Protocol: "mcp", UserAgent: "Claude/2.1 (MCP)",
			ToolName: "patch_chapter", ChapterSlug: "00-intro", GitCommitSHA: introOut.NewRevisionSHA, Status: "ok", DurationMs: 58,
		},
		{
			TimestampISO: now.Add(-52 * time.Hour).Format(store.TimestampMillisLayout),
			AuthorID:     alice.ID, Protocol: "mcp", UserAgent: "Cursor/0.49 (MCP)",
			ToolName: "patch_chapter", ChapterSlug: "01-system-architecture", GitCommitSHA: ch1Out1.NewRevisionSHA, Status: "ok", DurationMs: 74,
		},
		{
			TimestampISO: now.Add(-48 * time.Hour).Format(store.TimestampMillisLayout),
			AuthorID:     bob.ID, Protocol: "mcp", UserAgent: "ChatGPT-MCP/1.2",
			ToolName: "patch_chapter", ChapterSlug: "01-system-architecture", Status: "conflict",
			ErrorMessage: "optimistic lock conflict: expected r1 but chapter is at r4", DurationMs: 11,
		},
		{
			TimestampISO: now.Add(-47 * time.Hour).Format(store.TimestampMillisLayout),
			AuthorID:     bob.ID, Protocol: "mcp", UserAgent: "ChatGPT-MCP/1.2",
			ToolName: "patch_chapter", ChapterSlug: "01-system-architecture", GitCommitSHA: ch1Out2.NewRevisionSHA, Status: "ok", DurationMs: 63,
		},
		{
			TimestampISO: now.Add(-45 * time.Hour).Format(store.TimestampMillisLayout),
			AuthorID:     carol.ID, Protocol: "mcp", UserAgent: "Antigravity/1.0 (MCP)",
			ToolName: "patch_chapter", ChapterSlug: "02-agent-workflow", GitCommitSHA: ch2Out1.NewRevisionSHA, Status: "ok", DurationMs: 69,
		},
		{
			TimestampISO: now.Add(-42 * time.Hour).Format(store.TimestampMillisLayout),
			AuthorID:     bob.ID, Protocol: "mcp", UserAgent: "ChatGPT-MCP/1.2",
			ToolName: "create_chapter", ChapterSlug: "01a-failover-runbook", GitCommitSHA: subOut.NewRevisionSHA, Status: "ok", DurationMs: 81,
		},
		{
			TimestampISO: now.Add(-20 * time.Hour).Format(store.TimestampMillisLayout),
			AuthorID:     carol.ID, Protocol: "mcp", UserAgent: "Antigravity/1.0 (MCP)",
			ToolName: "create_chapter", ChapterSlug: "draft-quorum-tuning", GitCommitSHA: draftOut.NewRevisionSHA, Status: "ok", DurationMs: 54,
		},
		{
			TimestampISO: now.Add(-17 * time.Hour).Format(store.TimestampMillisLayout),
			AuthorID:     alice.ID, Protocol: "mcp", UserAgent: "Claude/2.1 (MCP)",
			ToolName: "patch_chapter", ChapterSlug: "02-agent-workflow", GitCommitSHA: ch2Out2.NewRevisionSHA, Status: "ok", DurationMs: 52,
		},
		{
			TimestampISO: now.Add(-16 * time.Hour).Format(store.TimestampMillisLayout),
			AuthorID:     alice.ID, Protocol: "mcp", UserAgent: "Claude/2.1 (MCP)",
			ToolName: "delete_chapter", ChapterSlug: "draft-quorum-tuning", GitCommitSHA: delOut.NewRevisionSHA, Status: "ok", DurationMs: 47,
		},
		{
			TimestampISO: now.Add(-3 * time.Hour).Format(store.TimestampMillisLayout),
			AuthorID:     bob.ID, Protocol: "connectrpc", UserAgent: "AtlasCLI/1.4 (ConnectRPC)",
			ToolName: "RenameChapter", ChapterSlug: "03-lineage-and-audit", GitCommitSHA: renOut.NewRevisionSHA, Status: "ok", DurationMs: 49,
		},
		{
			TimestampISO: now.Add(-90 * time.Minute).Format(store.TimestampMillisLayout),
			AuthorID:     carol.ID, Protocol: "mcp", UserAgent: "Cursor/0.49 (MCP)",
			ToolName: "patch_chapter", ChapterSlug: "04-deployment-ops", GitCommitSHA: ch4Out.NewRevisionSHA, Status: "ok", DurationMs: 61,
		},
		{
			TimestampISO: now.Add(-40 * time.Minute).Format(store.TimestampMillisLayout),
			AuthorID:     alice.ID, Protocol: "mcp", UserAgent: "Claude/2.1 (MCP)",
			ToolName: "create_chapter", ChapterSlug: "05-executive-slides", GitCommitSHA: ch5Out.NewRevisionSHA, Status: "ok", DurationMs: 68,
		},
		{
			TimestampISO: now.Add(-25 * time.Minute).Format(store.TimestampMillisLayout),
			AuthorID:     alice.ID, Protocol: "mcp", UserAgent: "Claude/2.1 (MCP)",
			ToolName: "search_book", Status: "ok", DurationMs: 8,
		},
	}
	for _, ae := range auditSeed {
		if err := eng.store.LogActivity(ctx, ae); err != nil {
			return nil, fmt.Errorf("seed demo audit log: %w", err)
		}
	}

	// Rebuild snapshot once more so timeline milestones, seeded activity, and authors are all live.
	eng.mu.Lock()
	rebuildErr := eng.rebuildSnapshotAndFTSLocked(ctx)
	eng.mu.Unlock()
	if rebuildErr != nil {
		return nil, fmt.Errorf("rebuild demo snapshot: %w", rebuildErr)
	}

	finalSnap := eng.CurrentSnapshot()
	return &DemoSeedResult{
		Seeded:              true,
		Authors:             authors,
		HeadRevision:        finalSnap.HeadRevisionNumber,
		HeadSHA:             finalSnap.HeadCommitSHA,
		OutdatedChapterSlug: "01-system-architecture",
		OutdatedRevision:    fmt.Sprintf("r%d", r4),
		DiagramChapterSlug:  "01-system-architecture",
		DiagramChapterSHA:   chapterSHAFromSnap(finalSnap, "01-system-architecture"),
		RenamedFromSlug:     "03-editorial-lineage",
		RenamedToSlug:       "03-lineage-and-audit",
		RetiredDraftSlug:    "draft-quorum-tuning",
		RetiredDraftSHA:     strings.TrimPrefix(delOut.ArchivedPermalinkURL, eng.baseURL+"/chapters/draft-quorum-tuning/rev/"),
	}, nil
}

func chapterSHAFromSnap(snap *renderer.RenderedBook, slug string) string {
	if snap == nil {
		return ""
	}
	if ch, ok := snap.BySlug[slug]; ok && ch != nil {
		return ch.LastCommitSHA
	}
	return snap.HeadCommitSHA
}

const demoBookConfigJSON = `{
  "title": "Atlas Systems Handbook",
  "kicker": "Interactive Demo",
  "language": "en",
  "hide_powered_by": false,
  "lint": {
    "max_heading_chars": 42,
    "forbid_em_dash": true,
    "banned_words": [
      "synergy",
      "utilize",
      "leverage"
    ]
  },
  "timeline": {
    "prompt_guidance": "Highlight architecture decisions, latency SLO adjustments, and open review questions."
  },
  "announcement": {
    "id": "atlas-v2-4-review",
    "text": "Atlas Systems v2.4 failover benchmark is live for engineering review.",
    "link_label": "Read Failover Runbook →",
    "link_url": "/chapters/01a-failover-runbook",
    "dismissible": true
  }
}
`

const demoIntroMarkdown = `# Introduction: Atlas Systems Handbook

Living Demo Edition · Co-Authors: Alice Chen, Bob Rivera, Carol Park

## 1. Purpose of This Demo Book

This local demo instance runs **GhostBook** with a complete multi-author Git history, live SQLite FTS5 search, KaTeX math, self-hosted Mermaid diagrams, sanitized agent-authored SVG figures, and pre-registered co-authors. Every chapter below simulates a real engineering and product handbook maintained exclusively by AI agents over remote MCP and ConnectRPC.

> A living book compounds institutional reasoning only when every change preserves who wrote it, why it changed, and which decision it superseded.

> [!TIP]
> Press Cmd+K (or Ctrl+K) anywhere to search across every chapter, switch between Light, Sepia, and Dark reading themes in the top bar, or click any diagram or figure to inspect it in full-screen lightbox view.

Use the left sidebar or jump directly into key areas:

- Read [Chapter 1: System Architecture](/chapters/01-system-architecture) for Mermaid diagrams, comparative tables, an agent-authored SVG latency chart, and multi-author Git blame.
- Explore [Chapter 2: Agent Authoring Workflow](/chapters/02-agent-workflow) for KaTeX equations, optimistic locking code snippets, and benchmark results.
- Review [Chapter 4: Single-Binary Deployment](/chapters/04-deployment-ops) for a Caddy config snippet, sizing table, and an annotated SVG traffic-boundary and memory schematic.
- Present [Chapter 5: Executive Briefing Slides](/chapters/05-executive-slides) for full-width 16:9 SVG presentation slides with keyboard-navigable full-screen deck mode and one-shortcut Cmd+P printing (landscape slides first, portrait speaker notes after).
- Inspect [Style Guide & Rules](/STYLE_GUIDE) to see repository-managed editorial rules and active book configuration.
- Open [Git Commit Log](/changelog) and [Agent Activity](/activity) to trace every commit and tool invocation.

## 2. Handbook Service Objectives

| Domain | Target Metric | Current Baseline | Owning Co-Author | Status |
| :--- | :--- | :--- | :--- | :--- |
| Write Path Latency | P99 <= 8.0 ms | 7.2 ms | Alice Chen | On Track |
| Cross-Region Read | P99 <= 35.0 ms | 28.4 ms | Carol Park | Verified |
| Cold Recovery Time | RTO <= 45 sec | 31 sec | Bob Rivera | Verified |
| Memory Footprint | <= 64 MB RSS | 42 MB RSS | Alice Chen | On Track |

> **[Comment · Alice Chen · 2026-11-18]:** Confirm whether we should publish quarterly p99.9 tail-latency percentiles in the public overview table.
`

const demoChapter1V1Markdown = `# Chapter 1: System Architecture

Living Demo Edition · Co-Authors: Alice Chen, Bob Rivera, Carol Park

## 1. Storage Engine & WAL Topology

Atlas stores canonical state in an append-only local Git repository paired with a single-writer SQLite WAL index. Every write commits atomically to disk before updating the in-memory read snapshot so readers never observe partial state.

` + "```mermaid" + `
flowchart LR
    subgraph Ingress["Authenticated AI Agent<br/>Ingestion & Lock Plane"]
        Agent["AI Agent (MCP / RPC)"] --> Auth["Token Auth"]
        Auth --> Engine["Single-Writer Engine"]
    end
    subgraph Storage["Immutable Git & SQLite<br/>Durability Layer"]
        Engine --> Git["Embedded go-git"]
        Engine --> SQLite["SQLite WAL + FTS5"]
        Engine --> Snap["Atomic Read Snapshot"]
    end
    Snap --> Reader["SSR Web Reader"]
` + "```" + `

> [!NOTE]
> Every committed revision produces an immutable permalink and a theme-independent standalone SVG diagram URL.

## 2. Request Lifecycle & Replication

When a co-author's assistant submits a surgical patch, the engine verifies the optimistic revision lock, commits the updated Markdown file, refreshes full-text search, and triggers an asynchronous background sync.

` + "```mermaid" + `
sequenceDiagram
    participant Client as AI Client
    participant Server as GhostBook Engine
    participant Git as Local Git Repo
    participant Remote as Git Remote
    Client->>Server: patch_chapter(slug, expected_sha, hunks)
    Server->>Git: Verify HEAD & commit attributed patch
    Git-->>Server: New commit SHA (rN)
    Server-->>Client: Return diff preview & live URL
    Server--)Remote: Debounced background push
` + "```" + `

## 3. Capacity & Latency Targets

| Storage Tier | Median P50 | Tail P99 | Durability Profile | Monthly Cost |
| :--- | :--- | :--- | :--- | :--- |
| Hot NVMe | 1.8 ms | 9.5 ms | 3x synchronous quorum | $0.24 / GB-mo |
| Warm SSD | 4.2 ms | 18.0 ms | 2x regional + WAL archive | $0.11 / GB-mo |
| Cold Object | 85.0 ms | 240.0 ms | Immutable tar snapshots | $0.004 / GB-mo |

All tiers run inside a single static Go binary with zero external coordinators.

` + "```svg" + `
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 840 306" width="840" height="306" role="img" aria-label="Atlas Storage Engine Read Latency Profile comparing P50 and P99 latency across Hot NVMe, Warm SSD, and Cold Object tiers">
  <title>Atlas Storage Engine Read Latency Profile</title>
  <desc>Log-scale comparison of median P50 and tail P99 read latency across Hot NVMe, Warm SSD, and Cold Object tiers under 32 concurrent readers.</desc>
  <rect x="0" y="0" width="840" height="306" fill="#ffffff"/>

  <text x="20" y="32" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="15.5" font-weight="700" fill="#1a1a1a">Atlas Storage Engine · Read Latency Profile (Log Scale, ms)</text>
  <text x="20" y="52" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="12" fill="#555555">Measured across 32 concurrent readers on a 3-node synchronous quorum · Click figure to zoom</text>

  <rect x="614" y="20" width="12" height="12" rx="2.5" fill="#2c4f8a"/>
  <text x="632" y="30" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11.5" font-weight="600" fill="#333333">Median P50</text>
  <rect x="722" y="20" width="12" height="12" rx="2.5" fill="#9a6700"/>
  <text x="740" y="30" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11.5" font-weight="600" fill="#333333">Tail P99</text>

  <line x1="160" y1="78" x2="160" y2="252" stroke="#e4e2da" stroke-width="1"/>
  <line x1="402" y1="78" x2="402" y2="252" stroke="#e4e2da" stroke-width="1" stroke-dasharray="3 3"/>
  <line x1="644" y1="78" x2="644" y2="252" stroke="#e4e2da" stroke-width="1" stroke-dasharray="3 3"/>
  <line x1="760" y1="78" x2="760" y2="252" stroke="#e4e2da" stroke-width="1" stroke-dasharray="3 3"/>

  <text x="20" y="106" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="13" font-weight="600" fill="#1a1a1a">Hot NVMe</text>
  <text x="20" y="122" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11" fill="#666666">3x sync quorum</text>
  <rect x="160" y="92" width="62" height="16" rx="3" fill="#2c4f8a"/>
  <text x="230" y="104" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11.5" font-weight="600" fill="#2c4f8a">1.8 ms</text>
  <rect x="160" y="113" width="237" height="16" rx="3" fill="#9a6700"/>
  <text x="405" y="125" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11.5" font-weight="600" fill="#7d5610">9.5 ms</text>

  <text x="20" y="166" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="13" font-weight="600" fill="#1a1a1a">Warm SSD</text>
  <text x="20" y="182" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11" fill="#666666">2x regional + WAL</text>
  <rect x="160" y="152" width="151" height="16" rx="3" fill="#2c4f8a"/>
  <text x="319" y="164" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11.5" font-weight="600" fill="#2c4f8a">4.2 ms</text>
  <rect x="160" y="173" width="304" height="16" rx="3" fill="#9a6700"/>
  <text x="472" y="185" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11.5" font-weight="600" fill="#7d5610">18.0 ms</text>

  <text x="20" y="226" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="13" font-weight="600" fill="#1a1a1a">Cold Object</text>
  <text x="20" y="242" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11" fill="#666666">Immutable tar</text>
  <rect x="160" y="212" width="467" height="16" rx="3" fill="#2c4f8a"/>
  <text x="635" y="224" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11.5" font-weight="600" fill="#2c4f8a">85.0 ms</text>
  <rect x="160" y="233" width="577" height="16" rx="3" fill="#9a6700"/>
  <text x="745" y="245" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11.5" font-weight="600" fill="#7d5610">240 ms</text>

  <line x1="160" y1="256" x2="795" y2="256" stroke="#c8c5ba" stroke-width="1"/>
  <text x="160" y="274" text-anchor="middle" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11" fill="#555555">1 ms</text>
  <text x="402" y="274" text-anchor="middle" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11" fill="#555555">10 ms</text>
  <text x="644" y="274" text-anchor="middle" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11" fill="#555555">100 ms</text>
  <text x="760" y="274" text-anchor="middle" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11" fill="#555555">300 ms</text>
  <text x="475" y="294" text-anchor="middle" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11" fill="#666666">Logarithmic read latency axis (lower is faster)</text>
</svg>
` + "```" + `

> **[Decision · Bob Rivera · 2026-11-19]:** Standardize on embedded go-git plus SQLite WAL inside one static binary instead of adding an external coordinator fleet.

## 4. Open Design Questions

See [Section 1A: Regional Failover Runbook](/chapters/01a-failover-runbook) for step-by-step promotion steps during an availability-zone outage.

> **[TODO · Alice Chen · 2026-11-19]:** Benchmark WAL checkpoint pause duration under 50 concurrent read requests on an e2-micro VM.
`

const demoChapter2V1Markdown = `# Chapter 2: Agent Authoring Workflow

Living Demo Edition · Co-Authors: Alice Chen, Bob Rivera, Carol Park

## 1. Ranking & Retrieval Model

Full-text discovery combines SQLite FTS5 BM25 ranking with exact 1-based line matching so agents find both prose concepts and literal callout markers like TODO or Comment.

Let \(f(q, D)\) denote term frequency in chapter \(D\) of length \(|D|\) with corpus mean \(\bar{L}\):

$$\text{BM25}(D, q) = \sum_{t \in q} \text{IDF}(t) \cdot \frac{f(t, D) \cdot (k_1 + 1)}{f(t, D) + k_1 \cdot \left(1 - b + b \cdot \frac{|D|}{\bar{L}}\right)}$$

For tail-latency budgeting across \(n\) replicas with per-replica success probability \(p\), the quorum availability bound is:

$$P(\text{quorum}) = \sum_{k=\lceil (n+1)/2 \rceil}^{n} \binom{n}{k} p^k (1 - p)^{n - k}$$

## 2. Optimistic Locking Protocol

Agents must pass the revision SHA or sequential number returned by read_chapter when submitting a patch. If another co-author's agent committed first, GhostBook rejects the stale write cleanly instead of clobbering prose.

> [!IMPORTANT]
> Always read the live chapter revision immediately before patching and pass expected_revision_sha so concurrent agent sessions fail closed instead of overwriting sibling edits.

` + "```json" + `
{
  "tool": "patch_chapter",
  "arguments": {
    "slug": "01-system-architecture",
    "expected_revision_sha": "r4",
    "old_text": "Tail P99: 9.5 ms",
    "new_text": "Tail P99: 7.2 ms",
    "commit_message": "Tighten Hot NVMe P99 SLO to 7.2 ms"
  }
}
` + "```" + `

## 3. Evaluation Benchmarks

| Scenario | Concurrency | Median Latency | Conflict Retry Rate | Data Loss |
| :--- | :--- | :--- | :--- | :--- |
| Single-Chapter Patch | 4 agents | 19 ms | 12.5% (clean retry) | 0 |
| Multi-Chapter Batch | 8 agents | 27 ms | 2.1% (clean retry) | 0 |
| Full-Book FTS5 Query | 32 readers | 3.4 ms | 0.0% | 0 |

> **[Comment · Carol Park · 2026-11-19]:** Confirm whether follower reads should require bounded staleness under 250 ms before promoting the draft.

> **[Question · Carol Park · 2026-11-19]:** Should per-book read-repair throttling ceilings live in src/book.json or remain deployment-level flags?
`

const demoFailoverSubchapterMarkdown = `# Section 1A: Regional Failover Runbook

Living Demo Edition · Co-Authors: Alice Chen, Bob Rivera, Carol Park

## 1. Trigger Conditions

Initiate regional failover when primary zone health checks fail for three consecutive 10-second probes or when write-ahead log replication lag exceeds 5 seconds.

> [!WARNING]
> Freeze incoming write tokens at the reverse proxy before flipping DNS or tunnel origins so split-brain commits cannot land on both regions.

## 2. Promotion Sequence

1. Freeze incoming write tokens at the reverse proxy while draining active in-flight commits.
2. Verify the standby replica has applied the latest Git commit SHA from the backup remote.
3. Flip DNS or tunnel origin to the promoted node and confirm /healthz reports the expected revision number.
4. Resume write traffic and validate the next periodic remote sync succeeds within 60 seconds.

> [!CAUTION]
> Never force-push an unverified standby repository over a divergent primary remote; inspect commit lineage and reconcile conflicts locally first.

> **[Update · Bob Rivera · 2026-11-28]:** Q4 failover drill cut end-to-end cold recovery time from 45 seconds to 31 seconds after pre-warming standby WAL indexes.
`

const demoDraftQuorumMarkdown = `# Draft: Quorum Read Tuning

Staged Review Draft · Author: Carol Park

> **[Archived · Carol Park · 2026-11-29]:** Findings folded into Chapter 2 (bounded-staleness follower reads); preserved here as an immutable historical permalink.

## 1. Experimental Summary

Testing bounded-staleness follower reads with a 200 ms clock-skew ceiling reduced cross-region P99 read latency by 41% during simulated burst workloads.
`

const demoChapter4Markdown = `# Chapter 4: Single-Binary Deployment

Living Demo Edition · Co-Authors: Alice Chen, Bob Rivera, Carol Park

## 1. Zero-Dependency Runtime

GhostBook compiles with CGO_ENABLED=0 and runs behind Caddy with automatic Let's Encrypt TLS, loopback-only pprof diagnostics, and staged idle-window upgrades.

` + "```caddy" + `
book.example.com {
    handle /debug* {
        respond 404
    }
    handle /u/*/mcp* {
        reverse_proxy 127.0.0.1:8090 {
            flush_interval -1
        }
    }
    reverse_proxy 127.0.0.1:8090
}
` + "```" + `

## 2. Host Sizing & Memory Budget

| Workload Profile | Active Co-Authors | Chapters | Steady RSS | Recommended Host |
| :--- | :--- | :--- | :--- | :--- |
| Small Team | 2 to 6 | 15 to 40 | 32 MB | GCE Always Free e2-micro |
| Department Handbook | 10 to 25 | 50 to 150 | 48 MB | 1 vCPU / 1 GB RAM VPS |
| Enterprise Corpus | 25 to 60 | 200+ | 75 MB | 2 vCPU / 2 GB RAM VM |

` + "```svg" + `
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 840 368" width="840" height="368" role="img" aria-label="Single-VM Traffic Boundary and 42 MB Steady RSS Memory Budget Schematic">
  <title>Single-VM Traffic Boundary &amp; 42 MB Memory Footprint</title>
  <desc>Annotated deployment wireframe showing public HTTPS termination in Caddy, blocked debug routes, loopback-only GhostBook runtime, and a 42 MB steady RSS breakdown.</desc>
  <defs>
    <marker id="gb-arrow" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
      <path d="M 0 1.5 L 8.5 5 L 0 8.5 z" fill="#4a5568"/>
    </marker>
  </defs>
  <rect x="0" y="0" width="840" height="368" fill="#ffffff"/>

  <text x="20" y="30" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="15.5" font-weight="700" fill="#1a1a1a">Single-VM Traffic Boundary &amp; Memory Footprint (42 MB Steady RSS)</text>
  <text x="20" y="49" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="12" fill="#555555">Zero external coordinators · Public ports 80/443 only · Loopback-isolated static binary</text>

  <!-- Public Clients -->
  <rect x="16" y="76" width="144" height="128" rx="8" fill="#f8f7f3" stroke="#d4d2c8" stroke-width="1.2"/>
  <text x="88" y="99" text-anchor="middle" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="12.5" font-weight="700" fill="#1a1a1a">Public Clients</text>
  <rect x="28" y="112" width="120" height="32" rx="5" fill="#ffffff" stroke="#d4d2c8" stroke-width="1"/>
  <text x="88" y="132" text-anchor="middle" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11.5" font-weight="600" fill="#2c4f8a">AI Agents (MCP)</text>
  <rect x="28" y="154" width="120" height="32" rx="5" fill="#ffffff" stroke="#d4d2c8" stroke-width="1"/>
  <text x="88" y="174" text-anchor="middle" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11.5" font-weight="600" fill="#333333">Human Readers</text>

  <!-- Arrow: Clients -> Caddy -->
  <line x1="160" y1="140" x2="202" y2="140" stroke="#4a5568" stroke-width="1.5" marker-end="url(#gb-arrow)"/>
  <text x="181" y="131" text-anchor="middle" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="10" fill="#555555">:443</text>

  <!-- Single VM Perimeter -->
  <rect x="208" y="68" width="468" height="148" rx="10" fill="#fcfcfa" stroke="#b9b5a6" stroke-width="1.2" stroke-dasharray="5 4"/>
  <text x="222" y="85" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="10.5" font-weight="600" fill="#666666">SINGLE VM · 1 vCPU / 1 GB RAM</text>

  <!-- Callout 1: Caddy Edge -->
  <rect x="222" y="96" width="168" height="106" rx="7" fill="#ffffff" stroke="#2c4f8a" stroke-width="1.4"/>
  <circle cx="238" cy="112" r="9" fill="#2c4f8a"/>
  <text x="238" y="116" text-anchor="middle" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11" font-weight="700" fill="#ffffff">1</text>
  <text x="254" y="116" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="12.5" font-weight="700" fill="#1a1a1a">Caddy TLS Edge</text>
  <text x="234" y="138" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="10" fill="#1f6f50">✓ Let's Encrypt HTTPS</text>
  <text x="234" y="155" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="10" fill="#2c4f8a">✓ MCP stream flush</text>
  <rect x="234" y="168" width="144" height="22" rx="4" fill="#fef2f2" stroke="#f3c6c6" stroke-width="1"/>
  <text x="306" y="183" text-anchor="middle" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="10" font-weight="600" fill="#b42318">✕ /debug* → 404</text>

  <!-- Arrow: Caddy -> GhostBook Loopback -->
  <line x1="390" y1="148" x2="448" y2="148" stroke="#4a5568" stroke-width="1.5" marker-end="url(#gb-arrow)"/>
  <text x="419" y="139" text-anchor="middle" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="9.5" fill="#555555">127.0.0.1</text>

  <!-- Callout 2: GhostBook Binary -->
  <rect x="454" y="96" width="208" height="106" rx="7" fill="#ffffff" stroke="#9a6700" stroke-width="1.4"/>
  <circle cx="470" cy="112" r="9" fill="#9a6700"/>
  <text x="470" y="116" text-anchor="middle" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11" font-weight="700" fill="#ffffff">2</text>
  <text x="486" y="116" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="12.5" font-weight="700" fill="#1a1a1a">ghostbook (:8090)</text>
  <rect x="466" y="128" width="88" height="28" rx="4" fill="#f4f6fa" stroke="#cbd5e1" stroke-width="1"/>
  <text x="510" y="146" text-anchor="middle" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="10.5" fill="#1e293b">go-git repo</text>
  <rect x="562" y="128" width="88" height="28" rx="4" fill="#fdf8ec" stroke="#e4cfa0" stroke-width="1"/>
  <text x="606" y="146" text-anchor="middle" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="10.5" fill="#7d5610">SQLite FTS5</text>
  <text x="466" y="176" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11" fill="#555555">Single-writer lock · Atomic HTML +</text>
  <text x="466" y="191" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11" fill="#555555">Markdown twins · Idle staged swaps</text>

  <!-- Arrow: GhostBook -> Git Remote -->
  <line x1="662" y1="148" x2="704" y2="148" stroke="#4a5568" stroke-width="1.5" stroke-dasharray="4 3" marker-end="url(#gb-arrow)"/>
  <text x="683" y="139" text-anchor="middle" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="9.5" fill="#555555">SSH</text>

  <!-- Callout 3: Private Git Backup -->
  <rect x="710" y="106" width="114" height="86" rx="8" fill="#f8f7f3" stroke="#d4d2c8" stroke-width="1.2"/>
  <circle cx="725" cy="122" r="9" fill="#1f6f50"/>
  <text x="725" y="126" text-anchor="middle" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11" font-weight="700" fill="#ffffff">3</text>
  <text x="740" y="126" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="12" font-weight="700" fill="#1a1a1a">Git Remote</text>
  <text x="721" y="150" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11" fill="#555555">Pinned host key</text>
  <text x="721" y="166" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11" fill="#555555">Debounced sync</text>
  <text x="721" y="182" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="10" fill="#1f6f50">off-box backup</text>

  <!-- Memory Budget Section -->
  <line x1="20" y1="238" x2="820" y2="238" stroke="#e4e2da" stroke-width="1"/>
  <text x="20" y="262" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="13" font-weight="700" fill="#1a1a1a">Steady-State Memory Budget · 42 MB Total RSS (Living Handbook · 40 Chapters)</text>
  <text x="820" y="262" text-anchor="end" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11.5" font-weight="600" fill="#1f6f50">4.1% of 1 GB VM</text>

  <!-- Stacked Horizontal Bar (width=800px from x=20 to x=820; 12/42=229, 13/42=248, 10/42=190, 7/42=133) -->
  <rect x="20" y="276" width="227" height="28" rx="4" fill="#2c4f8a"/>
  <text x="133" y="294" text-anchor="middle" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11" font-weight="600" fill="#ffffff">Go Runtime · 12 MB</text>

  <rect x="250" y="276" width="246" height="28" rx="4" fill="#4672b4"/>
  <text x="373" y="294" text-anchor="middle" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11" font-weight="600" fill="#ffffff">Atomic Snapshot · 13 MB</text>

  <rect x="499" y="276" width="188" height="28" rx="4" fill="#9a6700"/>
  <text x="593" y="294" text-anchor="middle" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11" font-weight="600" fill="#ffffff">SQLite WAL · 10 MB</text>

  <rect x="690" y="276" width="130" height="28" rx="4" fill="#5b6770"/>
  <text x="755" y="294" text-anchor="middle" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11" font-weight="600" fill="#ffffff">Buffers · 7 MB</text>

  <!-- Footnote legend -->
  <text x="20" y="330" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11.5" fill="#555555">① Caddy handles TLS termination and blocks /debug* at the edge.  ② GhostBook binds loopback-only with CGO_ENABLED=0.</text>
  <text x="20" y="348" font-family="Source Sans 3, -apple-system, BlinkMacSystemFont, sans-serif" font-size="11.5" fill="#555555">③ Background Git sync mirrors every attributed commit off-box using pinned SSH known_hosts verification.</text>
</svg>
` + "```" + `

## 3. Operational Verification Checklist

- Confirm GhostBook binds strictly to 127.0.0.1:8090 with no public firewall port on 8090.
- Pin GitHub SSH host keys via GITHUB_KNOWN_HOSTS_PATH instead of disabling verification.
- Verify /healthz returns HTTP 200 and matches HEAD before promoting staged binaries.

> **[Draft · Carol Park · 2026-11-29]:** Preliminary systemd socket-activation latency figures are pending final measurement on ARM64 Linux hosts.

> **[TODO · Carol Park · 2026-11-19]:** Add a systemd socket-activation benchmark comparing cold start versus staged binary swap.
`

const demoChapter5SlidesMarkdown = `# Chapter 5: Executive Briefing Slides

Living Demo Edition · Author: Alice Chen

These two 16:9 vector slides are authored directly in Markdown with fenced svg slide blocks and grounded in the live Atlas Systems Handbook figures. Click any slide or press Present to open full-screen deck view and step with arrow keys, or press Cmd+P (Ctrl+P on Windows/Linux) to print or save as PDF: slides print full-width in US Letter Landscape first, followed by speaker notes and comments in US Letter Portrait.

## 1. Slide 1: Architecture Overview

` + "```svg slide" + `
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 960 540" width="960" height="540" role="img" aria-label="Atlas Systems Handbook executive overview slide summarizing single-binary storage architecture, four verified SLO metrics, and the Q1 to Q4 rollout roadmap">
  <title>Atlas Systems: Architecture &amp; Economics</title>
  <desc>Executive overview slide presenting the single-binary Atlas storage architecture, four verified service metrics, three operational advantages, and a four-stage rollout roadmap.</desc>
  <rect x="0" y="0" width="960" height="540" fill="#ffffff"/>
  <rect x="0" y="0" width="960" height="5" fill="#182940"/>
  <rect x="0" y="0" width="168" height="5" fill="#b45309"/>

  <text x="36" y="34" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="10.5" font-weight="700" letter-spacing="1.1" fill="#b45309">ATLAS SYSTEMS HANDBOOK  ·  EXECUTIVE OVERVIEW</text>
  <text x="36" y="64" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="22" font-weight="700" fill="#182940">Single-binary storage cuts infrastructure overhead by 62%</text>
  <text x="36" y="88" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="13" fill="#4b5563">Zero external coordinators, 7.2 ms Hot NVMe P99 latency, and 42 MB steady RSS per regional node</text>

  <!-- KPI Strip -->
  <rect x="36" y="106" width="210" height="74" rx="6" fill="#182940"/>
  <text x="52" y="128" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.5" font-weight="700" letter-spacing="0.8" fill="#fbbf24">HOT NVME P99</text>
  <text x="52" y="156" font-family="ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace" font-size="23" font-weight="700" fill="#ffffff">7.2 ms</text>
  <text x="52" y="171" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.8" fill="#cbd5e1">Down from 9.5 ms baseline</text>

  <rect x="262" y="106" width="210" height="74" rx="6" fill="#f5f7fa" stroke="#d4dce6" stroke-width="1"/>
  <text x="278" y="128" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.5" font-weight="700" letter-spacing="0.8" fill="#525a66">STEADY MEMORY</text>
  <text x="278" y="156" font-family="ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace" font-size="23" font-weight="700" fill="#182940">42 MB</text>
  <text x="278" y="171" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.8" fill="#525a66">4.1% of a 1 GB single VM</text>

  <rect x="488" y="106" width="210" height="74" rx="6" fill="#f5f7fa" stroke="#d4dce6" stroke-width="1"/>
  <text x="504" y="128" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.5" font-weight="700" letter-spacing="0.8" fill="#525a66">COLD RECOVERY</text>
  <text x="504" y="156" font-family="ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace" font-size="23" font-weight="700" fill="#182940">31 sec</text>
  <text x="504" y="171" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.8" fill="#525a66">Pre-warmed WAL standby</text>

  <rect x="714" y="106" width="210" height="74" rx="6" fill="#f5f7fa" stroke="#d4dce6" stroke-width="1"/>
  <text x="730" y="128" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.5" font-weight="700" letter-spacing="0.8" fill="#525a66">INFRA REDUCTION</text>
  <text x="730" y="156" font-family="ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace" font-size="23" font-weight="700" fill="#046c4e">-62%</text>
  <text x="730" y="171" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.8" fill="#525a66">No etcd or Zookeeper fleet</text>

  <!-- Left Architecture Stack -->
  <text x="36" y="210" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="12" font-weight="700" fill="#182940">Three-Layer Single-Binary Architecture</text>
  <line x1="36" y1="217" x2="574" y2="217" stroke="#d4dce6" stroke-width="1"/>

  <rect x="36" y="228" width="538" height="58" rx="6" fill="#f5f7fa" stroke="#c7d2e0" stroke-width="1"/>
  <rect x="36" y="228" width="6" height="58" rx="2" fill="#2c4f8a"/>
  <text x="56" y="250" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11.5" font-weight="700" fill="#182940">1. Ingestion &amp; Optimistic Lock Plane</text>
  <text x="56" y="270" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.8" fill="#374151">Remote MCP and ConnectRPC agents patch chapters under exact Git SHA locks with zero overwrites</text>

  <rect x="36" y="296" width="538" height="58" rx="6" fill="#f5f7fa" stroke="#c7d2e0" stroke-width="1"/>
  <rect x="36" y="296" width="6" height="58" rx="2" fill="#b45309"/>
  <text x="56" y="318" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11.5" font-weight="700" fill="#182940">2. Embedded Durability &amp; Retrieval Engine</text>
  <text x="56" y="338" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.8" fill="#374151">Pure-Go Git history paired with SQLite WAL + FTS5 BM25 ranking (3.4 ms median, 32 readers)</text>

  <rect x="36" y="364" width="538" height="58" rx="6" fill="#f5f7fa" stroke="#c7d2e0" stroke-width="1"/>
  <rect x="36" y="364" width="6" height="58" rx="2" fill="#046c4e"/>
  <text x="56" y="386" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11.5" font-weight="700" fill="#182940">3. Zero-CDN Web Reader &amp; Raw AI Export Surface</text>
  <text x="56" y="406" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.8" fill="#374151">Atomic SSR serves serif reading, US-Letter print, .md twins, /llms.txt, and sandboxed SVG figures</text>

  <!-- Right Key Takeaways -->
  <text x="602" y="210" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="12" font-weight="700" fill="#182940">Why This Architecture Wins</text>
  <line x1="602" y1="217" x2="924" y2="217" stroke="#d4dce6" stroke-width="1"/>

  <rect x="602" y="228" width="322" height="194" rx="6" fill="#182940"/>
  <rect x="602" y="228" width="322" height="4" rx="2" fill="#b45309"/>
  <circle cx="624" cy="258" r="10" fill="#b45309"/>
  <text x="624" y="262" text-anchor="middle" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="10" font-weight="700" fill="#ffffff">1</text>
  <text x="644" y="257" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11.2" font-weight="700" fill="#ffffff">Bounded-Staleness Follower Reads</text>
  <text x="644" y="273" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#d1d5db">200 ms skew ceiling cut cross-region P99 by 41%</text>

  <circle cx="624" cy="316" r="10" fill="#b45309"/>
  <text x="624" y="320" text-anchor="middle" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="10" font-weight="700" fill="#ffffff">2</text>
  <text x="644" y="315" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11.2" font-weight="700" fill="#ffffff">Immutable Audit &amp; Blame Lineage</text>
  <text x="644" y="331" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#d1d5db">Every edit maps to a co-author commit and /rev/rN</text>

  <circle cx="624" cy="374" r="10" fill="#b45309"/>
  <text x="624" y="378" text-anchor="middle" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="10" font-weight="700" fill="#ffffff">3</text>
  <text x="644" y="373" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11.2" font-weight="700" fill="#ffffff">Idle-Window Staged Binary Swaps</text>
  <text x="644" y="389" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#d1d5db">SHA-256 verified promotion with automatic rollback</text>

  <!-- Roadmap Chevrons -->
  <text x="36" y="452" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11.5" font-weight="700" fill="#182940">Rollout Milestones</text>
  <polygon points="36,462 246,462 258,476 246,490 36,490" fill="#046c4e"/>
  <text x="50" y="480" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="10.2" font-weight="700" fill="#ffffff">Phase 1 · Core Engine (Done)</text>

  <polygon points="264,462 474,462 486,476 474,490 264,490 276,476" fill="#2c4f8a"/>
  <text x="286" y="480" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="10.2" font-weight="700" fill="#ffffff">Phase 2 · Failover Drill (Done)</text>

  <polygon points="492,462 702,462 714,476 702,490 492,490 504,476" fill="#b45309"/>
  <text x="514" y="480" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="10.2" font-weight="700" fill="#ffffff">Phase 3 · Strict CSP (Active)</text>

  <polygon points="720,462 912,462 924,476 912,490 720,490 732,476" fill="#64748b"/>
  <text x="742" y="480" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="10.2" font-weight="700" fill="#ffffff">Phase 4 · Multi-Region GA</text>

  <line x1="36" y1="508" x2="924" y2="508" stroke="#e5e7eb" stroke-width="1"/>
  <text x="36" y="525" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9" fill="#6b7280">Atlas Systems Handbook · Derived live from Chapters 1 to 4</text>
  <text x="924" y="525" text-anchor="end" font-family="ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace" font-size="9.5" font-weight="700" fill="#182940">01 / 02</text>
</svg>
` + "```" + `

### Speaker Notes and Sources

* **Source Chapters:** Metrics trace directly to [Introduction](/chapters/00-intro), [Chapter 1: System Architecture](/chapters/01-system-architecture), [Chapter 2: Agent Authoring Workflow](/chapters/02-agent-workflow), and [Chapter 4: Single-Binary Deployment](/chapters/04-deployment-ops).

## 2. Slide 2: Q4 Readiness Scorecard

` + "```svg slide" + `
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 960 540" width="960" height="540" role="img" aria-label="Atlas Systems Q4 operational readiness scorecard summarizing five engineering workstreams with completion status and open launch gates">
  <title>Atlas Systems: Q4 Readiness Scorecard</title>
  <desc>Executive progress scorecard showing five Atlas Systems engineering workstreams with completion Harvey balls, verified milestones, next actions, and three release gates.</desc>
  <rect x="0" y="0" width="960" height="540" fill="#ffffff"/>
  <rect x="0" y="0" width="960" height="5" fill="#182940"/>
  <rect x="0" y="0" width="168" height="5" fill="#b45309"/>

  <text x="36" y="34" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="10.5" font-weight="700" letter-spacing="1.1" fill="#b45309">ATLAS SYSTEMS HANDBOOK  ·  Q4 READINESS SCORECARD</text>
  <text x="36" y="64" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="22" font-weight="700" fill="#182940">Four of five launch gates verified; WAL stress benchmark next</text>
  <text x="36" y="88" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="13" fill="#4b5563">All production tracks maintain zero data loss under concurrent MCP writes and staged binary swaps</text>

  <!-- Left Scorecard Table -->
  <rect x="36" y="106" width="604" height="28" rx="4" fill="#182940"/>
  <text x="48" y="124" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9" font-weight="700" letter-spacing="0.7" fill="#ffffff">WORKSTREAM</text>
  <text x="192" y="124" text-anchor="middle" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9" font-weight="700" letter-spacing="0.7" fill="#ffffff">STATUS</text>
  <text x="230" y="124" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9" font-weight="700" letter-spacing="0.7" fill="#ffffff">VERIFIED PROGRESS</text>
  <text x="454" y="124" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9" font-weight="700" letter-spacing="0.7" fill="#ffffff">NEXT ACTION</text>

  <!-- Row 1: Complete -->
  <rect x="36" y="134" width="604" height="68" fill="#ffffff"/>
  <text x="48" y="162" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11" font-weight="700" fill="#182940">Storage Quorum</text>
  <text x="48" y="179" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.2" fill="#64748b">Owner: Alice Chen</text>
  <circle cx="192" cy="168" r="10" fill="#046c4e" stroke="#046c4e" stroke-width="1.5"/>
  <text x="230" y="161" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• Hot NVMe P99 tightened to 7.2 ms</text>
  <text x="230" y="178" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• Bounded follower reads cut latency 41%</text>
  <text x="454" y="161" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• Benchmark WAL pause at</text>
  <text x="462" y="178" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">50 concurrent readers</text>
  <line x1="36" y1="202" x2="640" y2="202" stroke="#dbe2ea" stroke-width="1"/>

  <!-- Row 2: Complete -->
  <rect x="36" y="202" width="604" height="68" fill="#f8fafc"/>
  <text x="48" y="230" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11" font-weight="700" fill="#182940">Failover Runbook</text>
  <text x="48" y="247" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.2" fill="#64748b">Owner: Bob Rivera</text>
  <circle cx="192" cy="236" r="10" fill="#046c4e" stroke="#046c4e" stroke-width="1.5"/>
  <text x="230" y="229" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• Q4 cold failover verified at 31 sec RTO</text>
  <text x="230" y="246" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• Token freeze prevents split-brain writes</text>
  <text x="454" y="229" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• Automate monthly drill in</text>
  <text x="462" y="246" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">staging cluster</text>
  <line x1="36" y1="270" x2="640" y2="270" stroke="#dbe2ea" stroke-width="1"/>

  <!-- Row 3: 3/4 Advanced -->
  <rect x="36" y="270" width="604" height="68" fill="#ffffff"/>
  <text x="48" y="298" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11" font-weight="700" fill="#182940">Security &amp; CSP</text>
  <text x="48" y="315" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.2" fill="#64748b">Owner: Carol Park</text>
  <circle cx="192" cy="304" r="10" fill="#ffffff" stroke="#182940" stroke-width="1.5"/>
  <path d="M 192 304 L 192 294 A 10 10 0 1 1 182 304 Z" fill="#182940"/>
  <text x="230" y="297" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• Strict script-src self and auth 429 live</text>
  <text x="230" y="314" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• Sanitized SVG allowlist + sandbox CSP</text>
  <text x="454" y="297" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• Complete 2-min soak check</text>
  <text x="462" y="314" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">on v0.1.20 candidate</text>
  <line x1="36" y1="338" x2="640" y2="338" stroke="#dbe2ea" stroke-width="1"/>

  <!-- Row 4: 3/4 Advanced -->
  <rect x="36" y="338" width="604" height="68" fill="#f8fafc"/>
  <text x="48" y="366" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11" font-weight="700" fill="#182940">Single-VM Ops</text>
  <text x="48" y="383" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.2" fill="#64748b">Owner: Carol Park</text>
  <circle cx="192" cy="372" r="10" fill="#ffffff" stroke="#182940" stroke-width="1.5"/>
  <path d="M 192 372 L 192 362 A 10 10 0 1 1 182 372 Z" fill="#182940"/>
  <text x="230" y="365" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• 42 MB steady RSS behind Caddy edge</text>
  <text x="230" y="382" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• Pinned SSH known_hosts backup live</text>
  <text x="454" y="365" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• Measure ARM64 systemd</text>
  <text x="462" y="382" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">socket activation delay</text>
  <line x1="36" y1="406" x2="640" y2="406" stroke="#dbe2ea" stroke-width="1"/>

  <!-- Row 5: 1/2 Underway -->
  <rect x="36" y="406" width="604" height="68" fill="#ffffff"/>
  <text x="48" y="434" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11" font-weight="700" fill="#182940">Book Governance</text>
  <text x="48" y="451" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.2" fill="#64748b">Owner: Alice Chen</text>
  <circle cx="192" cy="440" r="10" fill="#ffffff" stroke="#b45309" stroke-width="1.5"/>
  <path d="M 192 440 L 192 430 A 10 10 0 0 1 192 450 Z" fill="#b45309"/>
  <text x="230" y="433" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• Repository book.json lint active</text>
  <text x="230" y="450" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• Live slide deck publishing validated</text>
  <text x="454" y="433" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">• Decide p99.9 quarterly</text>
  <text x="462" y="450" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.6" fill="#1f2937">disclosure policy</text>
  <line x1="36" y1="474" x2="640" y2="474" stroke="#dbe2ea" stroke-width="1"/>

  <!-- Right Panel: Release Gates -->
  <rect x="658" y="106" width="266" height="368" rx="6" fill="#f5f7fa" stroke="#c7d2e0" stroke-width="1"/>
  <rect x="658" y="106" width="266" height="4" rx="2" fill="#182940"/>
  <text x="674" y="132" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="12.5" font-weight="700" fill="#182940">Three Release Gates</text>
  <text x="674" y="149" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.8" fill="#525a66">Required before GA sign-off</text>
  <line x1="674" y1="158" x2="908" y2="158" stroke="#d4dce6" stroke-width="1"/>

  <rect x="674" y="172" width="234" height="82" rx="5" fill="#ffffff" stroke="#d4dce6" stroke-width="1"/>
  <text x="688" y="193" font-family="ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace" font-size="9.5" font-weight="700" fill="#046c4e">GATE 1 · PASSED</text>
  <text x="688" y="211" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11" font-weight="700" fill="#182940">Zero-Drift Nix &amp; Race Suite</text>
  <text x="688" y="229" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.4" fill="#4b5563">All Go packages pass -race, browser E2E,</text>
  <text x="688" y="243" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.4" fill="#4b5563">and hermetic nix build in CI</text>

  <rect x="674" y="268" width="234" height="82" rx="5" fill="#ffffff" stroke="#d4dce6" stroke-width="1"/>
  <text x="688" y="289" font-family="ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace" font-size="9.5" font-weight="700" fill="#2c4f8a">GATE 2 · IN SOAK</text>
  <text x="688" y="307" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11" font-weight="700" fill="#182940">Sustained Memory Stability</text>
  <text x="688" y="325" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.4" fill="#4b5563">Steady RSS under 64 MB and flat</text>
  <text x="688" y="339" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.4" fill="#4b5563">goroutine count under concurrent load</text>

  <rect x="674" y="364" width="234" height="82" rx="5" fill="#ffffff" stroke="#d4dce6" stroke-width="1"/>
  <text x="688" y="385" font-family="ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace" font-size="9.5" font-weight="700" fill="#b45309">GATE 3 · QUEUED</text>
  <text x="688" y="403" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="11" font-weight="700" fill="#182940">Idle-Window Promotion</text>
  <text x="688" y="421" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.4" fill="#4b5563">Promote SHA-256 verified binary only</text>
  <text x="688" y="435" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9.4" fill="#4b5563">after 15 minutes of zero active edits</text>

  <!-- Footer Legend -->
  <line x1="36" y1="496" x2="924" y2="496" stroke="#e5e7eb" stroke-width="1"/>
  <text x="36" y="518" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9" fill="#6b7280">Atlas Systems Handbook · Live scorecard</text>
  <circle cx="576" cy="515" r="5.5" fill="#ffffff" stroke="#b45309" stroke-width="1.3"/>
  <path d="M 576 515 L 576 509.5 A 5.5 5.5 0 0 1 576 520.5 Z" fill="#b45309"/>
  <text x="588" y="518" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9" fill="#525a66">Underway</text>
  <circle cx="660" cy="515" r="5.5" fill="#ffffff" stroke="#182940" stroke-width="1.3"/>
  <path d="M 660 515 L 660 509.5 A 5.5 5.5 0 1 1 654.5 515 Z" fill="#182940"/>
  <text x="672" y="518" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9" fill="#525a66">Advanced</text>
  <circle cx="744" cy="515" r="5.5" fill="#046c4e" stroke="#046c4e" stroke-width="1.3"/>
  <text x="756" y="518" font-family="system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="9" fill="#525a66">Complete</text>
  <text x="924" y="518" text-anchor="end" font-family="ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace" font-size="9.5" font-weight="700" fill="#182940">02 / 02</text>
</svg>
` + "```" + `

> **[Comment · Bob Rivera · 2026-12-04]:** Slide 2 captures the release gates clearly; once the 50-reader WAL checkpoint benchmark lands, mark Storage Quorum next action closed before the executive review.
`
