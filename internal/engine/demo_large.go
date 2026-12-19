package engine

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wjkoh/ghostbook/internal/store"
)

// SeedLargeDemoBook populates a fresh GhostBook engine with a deterministic,
// 100% synthetic large knowledge graph (135 entities across 7 types, 200+ typed
// semantic edges with a power-law degree distribution, and 52 chapters with
// mentions and cross-links) for large-graph Visual QA and performance testing.
//
// If the repository already has more than 1 commit, it preserves the existing
// history and returns Seeded=false.
func SeedLargeDemoBook(ctx context.Context, eng *BookEngine) (*DemoSeedResult, error) {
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
			Seeded:       false,
			Authors:      authors,
			HeadRevision: snap.HeadRevisionNumber,
			HeadSHA:      snap.HeadCommitSHA,
		}, nil
	}

	alice, err := eng.store.ResolveAuthorName(ctx, "alice")
	if err != nil {
		return nil, fmt.Errorf("resolve alice: %w", err)
	}
	ctxAlice := WithAuthor(ctx, alice)

	now := time.Now().UTC().Truncate(time.Second)
	var commitTimeUnix atomic.Int64
	commitTimeUnix.Store(now.Add(-120 * time.Hour).UnixNano())
	eng.mu.Lock()
	eng.commitClock = func() time.Time { return time.Unix(0, commitTimeUnix.Load()).UTC() }
	eng.mu.Unlock()
	defer func() {
		eng.mu.Lock()
		eng.commitClock = nil
		eng.mu.Unlock()
	}()
	advanceClock := func(hours int) {
		commitTimeUnix.Store(now.Add(time.Duration(hours) * time.Hour).UnixNano())
	}

	entityTypes := []string{"system", "service", "platform", "project", "decision", "regulator", "technology"}
	relationTypes := []string{"depends_on", "governs", "emits_to", "implements", "audits", "routes_to", "supersedes"}

	// Build 135 deterministic synthetic entities with a realistic power-law topology:
	// - 1 primary hub (degree ~50)
	// - 4 secondary domain hubs (degree ~16-22)
	// - 12 cluster leads (degree ~6-10)
	// - 115 long-tail nodes (degree 1-5)
	// - 3 isolated orphan nodes (degree 0)
	entities := make([]OntologyEntity, 0, 135)
	chapters := make([]struct {
		slug  string
		title string
	}, 0, 52)

	domains := []string{"ledger", "identity", "telemetry", "policy"}
	domainLabels := []string{"Ledger", "Identity", "Telemetry", "Policy"}

	for i := 1; i <= 52; i++ {
		dom := domains[(i-1)%len(domains)]
		domLabel := domainLabels[(i-1)%len(domainLabels)]
		slug := fmt.Sprintf("%02d-%s-module-%02d", i, dom, i)
		title := fmt.Sprintf("Chapter %d: %s Architecture Module %d", i, domLabel, i)
		chapters = append(chapters, struct {
			slug  string
			title string
		}{slug: slug, title: title})
	}

	// 0: Primary hub
	entities = append(entities, OntologyEntity{
		ID:                 "atlas-core",
		Type:               "platform",
		Name:               "Atlas Core",
		Aliases:            []string{"Core Platform"},
		Summary:            "Central coordination platform connecting all synthetic Atlas domains.",
		PrimaryChapterSlug: chapters[0].slug,
	})

	// 1..4: Secondary domain hubs
	secondaryIDs := make([]string, 0, 4)
	for i, dom := range domains {
		id := fmt.Sprintf("%s-hub", dom)
		secondaryIDs = append(secondaryIDs, id)
		entities = append(entities, OntologyEntity{
			ID:                 id,
			Type:               "system",
			Name:               fmt.Sprintf("%s Hub", domainLabels[i]),
			Summary:            fmt.Sprintf("Primary domain hub coordinating %s services and governance.", dom),
			PrimaryChapterSlug: chapters[i+1].slug,
		})
	}

	// 5..16: 12 cluster leads (3 per domain)
	clusterIDs := make([]string, 0, 12)
	clusterRoles := []string{"Gateway", "Engine", "Broker"}
	for d, dom := range domains {
		for r, role := range clusterRoles {
			idx := d*3 + r
			id := fmt.Sprintf("%s-%s", dom, strings.ToLower(role))
			clusterIDs = append(clusterIDs, id)
			entities = append(entities, OntologyEntity{
				ID:                 id,
				Type:               entityTypes[(idx+1)%len(entityTypes)],
				Name:               fmt.Sprintf("%s %s", domainLabels[d], role),
				Summary:            fmt.Sprintf("Cluster lead %s component in the %s domain.", role, dom),
				PrimaryChapterSlug: chapters[5+idx].slug,
			})
		}
	}

	// 17..131: 115 long-tail entities
	tailIDs := make([]string, 0, 115)
	tailKinds := []string{"Worker", "Adapter", "Policy", "Audit", "Schema", "Index", "Cache", "Proxy", "Rule", "Spec"}
	for i := 0; i < 115; i++ {
		domIdx := i % len(domains)
		kind := tailKinds[i%len(tailKinds)]
		id := fmt.Sprintf("%s-%s-%03d", domains[domIdx], strings.ToLower(kind), i+1)
		tailIDs = append(tailIDs, id)
		entities = append(entities, OntologyEntity{
			ID:                 id,
			Type:               entityTypes[(i+2)%len(entityTypes)],
			Name:               fmt.Sprintf("%s %s %d", domainLabels[domIdx], kind, i+1),
			Summary:            fmt.Sprintf("Synthetic %s %s component #%d.", domains[domIdx], strings.ToLower(kind), i+1),
			PrimaryChapterSlug: chapters[(17+i)%len(chapters)].slug,
		})
	}

	// 132..134: 3 orphan entities (for testing Hide Orphans toggle)
	for i := 1; i <= 3; i++ {
		entities = append(entities, OntologyEntity{
			ID:                 fmt.Sprintf("archive-note-%02d", i),
			Type:               "decision",
			Name:               fmt.Sprintf("Archive Note %d", i),
			Summary:            fmt.Sprintf("Standalone synthetic decision record #%d.", i),
			PrimaryChapterSlug: chapters[len(chapters)-i].slug,
		})
	}

	// Build ~215 deterministic semantic edges with power-law degree distribution.
	relations := make([]OntologyRelation, 0, 220)
	addRel := func(from, relType, to, sourceSlug string) {
		relations = append(relations, OntologyRelation{
			From:       from,
			Type:       relType,
			To:         to,
			SourceSlug: sourceSlug,
		})
	}

	// Connect primary hub to all 4 secondary hubs + all 12 cluster leads + 34 tail nodes (~50 degree)
	for i, sec := range secondaryIDs {
		addRel(sec, "depends_on", "atlas-core", chapters[i+1].slug)
	}
	for i, cl := range clusterIDs {
		addRel(cl, "routes_to", "atlas-core", chapters[5+i].slug)
		addRel(cl, "depends_on", secondaryIDs[i/3], chapters[5+i].slug)
	}
	// Cross-domain links between secondary hubs
	for i := 0; i < len(secondaryIDs); i++ {
		next := secondaryIDs[(i+1)%len(secondaryIDs)]
		addRel(secondaryIDs[i], "emits_to", next, chapters[i+1].slug)
	}

	// Connect 115 tail nodes to their cluster leads, plus 34 to atlas-core, plus 28 cross-links
	for i, tid := range tailIDs {
		clusterIdx := i % len(clusterIDs)
		relType := relationTypes[i%len(relationTypes)]
		chSlug := chapters[(17+i)%len(chapters)].slug
		addRel(tid, relType, clusterIDs[clusterIdx], chSlug)

		if i < 34 {
			addRel(tid, "implements", "atlas-core", chSlug)
		} else if i < 66 {
			secIdx := (i / 8) % len(secondaryIDs)
			addRel(tid, "audits", secondaryIDs[secIdx], chSlug)
		}
		if i%4 == 0 && i+1 < len(tailIDs) {
			addRel(tid, "governs", tailIDs[i+1], chSlug)
		}
	}

	// Seed 52 chapters with entity mentions and chapter cross-links.
	for i, ch := range chapters {
		advanceClock(-118 + i*2)
		e1 := entities[i%len(entities)]
		e2 := entities[(i*3+5)%len(entities)]
		nextCh := chapters[(i+1)%len(chapters)]
		body := fmt.Sprintf(
			"# %s\n\nThis synthetic chapter documents **%s** and its integration with **%s** inside the Atlas Core architecture.\n\nSee also [%s](/chapters/%s).\n",
			ch.title, e1.Name, e2.Name, nextCh.title, nextCh.slug,
		)
		if _, err := eng.CreateChapter(ctxAlice, &CreateChapterInput{
			Slug:            ch.slug,
			Title:           ch.title,
			InitialMarkdown: body,
			CommitMessage:   fmt.Sprintf("Seed synthetic chapter %s", ch.slug),
		}); err != nil {
			return nil, fmt.Errorf("seed large demo chapter %s: %w", ch.slug, err)
		}
	}

	// Seed ONTOLOGY.json in one commit.
	advanceClock(-2)
	if _, err := eng.UpdateOntology(ctxAlice, &UpdateOntologyInput{
		AddEntityTypes:   entityTypes,
		AddRelationTypes: relationTypes,
		UpsertEntities:   entities,
		UpsertRelations:  relations,
		CommitMessage:    "Seed large synthetic ontology for graph Visual QA",
	}); err != nil {
		return nil, fmt.Errorf("seed large demo ontology: %w", err)
	}

	snap = eng.CurrentSnapshot()
	return &DemoSeedResult{
		Seeded:       true,
		Authors:      authors,
		HeadRevision: snap.HeadRevisionNumber,
		HeadSHA:      snap.HeadCommitSHA,
	}, nil
}
