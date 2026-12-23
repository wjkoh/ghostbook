package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/wjkoh/ghostbook/internal/renderer"
	"github.com/wjkoh/ghostbook/internal/store"
)

const ontologyFilename = "ONTOLOGY.json"
const ontologyRelPath = "src/ONTOLOGY.json"

var (
	validOntologyIDRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,119}$`)
	validOntologyTypeRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	chapterLinkHrefRe   = regexp.MustCompile(`/chapters/([a-z0-9][a-z0-9-]*)`)
)

// OntologyEntity represents a typed domain concept in src/ONTOLOGY.json.
type OntologyEntity struct {
	ID                 string   `json:"id" jsonschema:"Canonical lowercase entity identifier (e.g. sqlite, auth-service)"`
	Type               string   `json:"type" jsonschema:"Entity type declared in entity_types"`
	Name               string   `json:"name" jsonschema:"Human-readable display name"`
	Aliases            []string `json:"aliases,omitempty" jsonschema:"Optional alternative names or acronyms for mention indexing and fuzzy search"`
	Summary            string   `json:"summary,omitempty" jsonschema:"Concise 1-2 sentence description of this entity"`
	PrimaryChapterSlug string   `json:"primary_chapter_slug,omitempty" jsonschema:"Optional canonical chapter slug where this entity is primarily defined"`
	CaseSensitive      bool     `json:"case_sensitive,omitempty" jsonschema:"Optional flag requiring case-sensitive whole-word matching for entity mentions (default false)"`
}

// OntologyRelation represents a directed typed edge in src/ONTOLOGY.json.
type OntologyRelation struct {
	From         string `json:"from" jsonschema:"Source entity ID (or chapter:<slug>)"`
	Type         string `json:"type" jsonschema:"Relation type declared in relation_types"`
	To           string `json:"to" jsonschema:"Target entity ID (or chapter:<slug>)"`
	SourceSlug   string `json:"source_slug,omitempty" jsonschema:"Optional chapter slug anchoring this relation"`
	SourceAnchor string `json:"source_anchor,omitempty" jsonschema:"Optional heading anchor within source_slug"`
	Note         string `json:"note,omitempty" jsonschema:"Optional concise editorial note explaining the relation"`
}

// OntologyFile is the Git-canonical schema serialized to src/ONTOLOGY.json.
type OntologyFile struct {
	SchemaVersion int                `json:"schema_version"`
	EntityTypes   []string           `json:"entity_types"`
	RelationTypes []string           `json:"relation_types"`
	Entities      []OntologyEntity   `json:"entities"`
	Relations     []OntologyRelation `json:"relations"`
}

// QueryGraphInput configures graph lookup, backlink resolution, and bounded 1-3 hop traversal.
type QueryGraphInput struct {
	NodeID        string   `json:"node_id,omitempty" jsonschema:"Optional exact node ID (e.g. chapter:01-arch, entity:sqlite, or bare slug/entity ID)"`
	Query         string   `json:"query,omitempty" jsonschema:"Optional fuzzy name, alias, or keyword query to resolve seed nodes"`
	Depth         int32    `json:"depth,omitempty" jsonschema:"Traversal hop depth from 1 to 3 (default 1)"`
	Direction     string   `json:"direction,omitempty" jsonschema:"Traversal direction: both (default), outbound, or inbound"`
	EntityTypes   []string `json:"entity_types,omitempty" jsonschema:"Optional filter restricting returned nodes to specific entity types or 'chapter'"`
	RelationTypes []string `json:"relation_types,omitempty" jsonschema:"Optional filter restricting traversed/returned edges to specific relation types"`
	Origins       []string `json:"origins,omitempty" jsonschema:"Optional filter restricting edge origins: ontology, explicit_link, entity_mention"`
	Limit         int32    `json:"limit,omitempty" jsonschema:"Maximum number of nodes to return (default 50, max 200)"`
}

// QueryGraphOutput returns matched nodes and the bounded neighborhood graph.
type QueryGraphOutput struct {
	MatchedNodes []store.GraphNode `json:"matched_nodes"`
	Nodes        []store.GraphNode `json:"nodes"`
	Edges        []store.GraphEdge `json:"edges"`
	TotalNodes   int               `json:"total_nodes,omitempty"`
	Truncated    bool              `json:"truncated,omitempty"`
	GraphURL     string            `json:"graph_url"`
}

// UpdateOntologyInput applies optimistic-locked mutations to src/ONTOLOGY.json in a single Git commit.
type UpdateOntologyInput struct {
	ExpectedRevisionSHA string             `json:"expected_revision_sha,omitempty" jsonschema:"Optional revision SHA from read_chapter(slug='ONTOLOGY') for optimistic concurrency"`
	AddEntityTypes      []string           `json:"add_entity_types,omitempty" jsonschema:"Optional entity types to declare (lowercase identifiers)"`
	RemoveEntityTypes   []string           `json:"remove_entity_types,omitempty" jsonschema:"Optional unused entity types to remove"`
	AddRelationTypes    []string           `json:"add_relation_types,omitempty" jsonschema:"Optional relation types to declare (lowercase identifiers)"`
	RemoveRelationTypes []string           `json:"remove_relation_types,omitempty" jsonschema:"Optional unused relation types to remove"`
	UpsertEntities      []OntologyEntity   `json:"upsert_entities,omitempty" jsonschema:"Entities to create or update by id"`
	RemoveEntityIDs     []string           `json:"remove_entity_ids,omitempty" jsonschema:"Entity IDs to remove (also removes incident ontology relations)"`
	UpsertRelations     []OntologyRelation `json:"upsert_relations,omitempty" jsonschema:"Directed relations to add or update"`
	RemoveRelations     []OntologyRelation `json:"remove_relations,omitempty" jsonschema:"Directed relations to remove (matched by from, type, to)"`
	CommitMessage       string             `json:"commit_message" jsonschema:"Concise editorial commit summary explaining the ontology change"`
	AuthorName          string             `json:"author_name,omitempty" jsonschema:"Optional author override"`
	DryRun              bool               `json:"dry_run,omitempty" jsonschema:"When true, run full validation, concurrency checks, and diff preview without writing files or committing to Git"`
}

// UpdateOntologyOutput summarizes the committed ontology update.
type UpdateOntologyOutput struct {
	NewRevisionSHA string `json:"new_revision_sha"`
	CommittedBy    string `json:"committed_by"`
	EntityCount    int32  `json:"entity_count"`
	RelationCount  int32  `json:"relation_count"`
	LiveGraphURL   string `json:"live_graph_url"`
	DryRun         bool   `json:"dry_run,omitempty"`
	DiffPreview    string `json:"diff_preview,omitempty"`
}

func defaultEmptyOntology() *OntologyFile {
	return &OntologyFile{
		SchemaVersion: 1,
		EntityTypes:   []string{},
		RelationTypes: []string{},
		Entities:      []OntologyEntity{},
		Relations:     []OntologyRelation{},
	}
}

func dedupeSortedStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

// NormalizeAndValidateOntology enforces strict schema rules and canonical sorting for clean Git diffs.
func NormalizeAndValidateOntology(o *OntologyFile) error {
	if o == nil {
		return fmt.Errorf("%w: ontology is nil", ErrInvalidArgument)
	}
	if o.SchemaVersion == 0 {
		o.SchemaVersion = 1
	}
	if o.SchemaVersion != 1 {
		return fmt.Errorf("%w: unsupported ontology schema_version %d (expected 1)", ErrInvalidArgument, o.SchemaVersion)
	}

	o.EntityTypes = dedupeSortedStrings(o.EntityTypes)
	entityTypeSet := make(map[string]bool, len(o.EntityTypes))
	for _, t := range o.EntityTypes {
		if !validOntologyTypeRe.MatchString(t) {
			return fmt.Errorf("%w: invalid entity_type %q (use lowercase letters, digits, hyphens, underscores)", ErrInvalidArgument, t)
		}
		entityTypeSet[t] = true
	}

	o.RelationTypes = dedupeSortedStrings(o.RelationTypes)
	relTypeSet := make(map[string]bool, len(o.RelationTypes))
	for _, t := range o.RelationTypes {
		if !validOntologyTypeRe.MatchString(t) {
			return fmt.Errorf("%w: invalid relation_type %q (use lowercase letters, digits, hyphens, underscores)", ErrInvalidArgument, t)
		}
		relTypeSet[t] = true
	}

	entityByID := make(map[string]OntologyEntity, len(o.Entities))
	for _, ent := range o.Entities {
		ent.ID = strings.TrimSpace(ent.ID)
		ent.Type = strings.TrimSpace(ent.Type)
		ent.Name = strings.TrimSpace(ent.Name)
		ent.Summary = strings.TrimSpace(ent.Summary)
		ent.PrimaryChapterSlug = strings.TrimSpace(ent.PrimaryChapterSlug)
		if ent.PrimaryChapterSlug != "" && !validSlugRe.MatchString(ent.PrimaryChapterSlug) {
			return fmt.Errorf("%w: entity %q has invalid primary_chapter_slug %q", ErrInvalidArgument, ent.ID, ent.PrimaryChapterSlug)
		}
		if !validOntologyIDRe.MatchString(ent.ID) {
			return fmt.Errorf("%w: invalid entity id %q (use lowercase alphanumeric, hyphens, underscores)", ErrInvalidArgument, ent.ID)
		}
		if ent.Name == "" {
			return fmt.Errorf("%w: entity %q requires a non-empty name", ErrInvalidArgument, ent.ID)
		}
		if !entityTypeSet[ent.Type] {
			return fmt.Errorf("%w: entity %q uses undeclared entity_type %q", ErrInvalidArgument, ent.ID, ent.Type)
		}
		ent.Aliases = dedupeSortedStrings(ent.Aliases)
		if _, dup := entityByID[ent.ID]; dup {
			return fmt.Errorf("%w: duplicate entity id %q", ErrInvalidArgument, ent.ID)
		}
		entityByID[ent.ID] = ent
	}

	entities := make([]OntologyEntity, 0, len(entityByID))
	for _, ent := range entityByID {
		entities = append(entities, ent)
	}
	sort.Slice(entities, func(i, j int) bool { return entities[i].ID < entities[j].ID })
	o.Entities = entities

	validateEndpoint := func(ep string) error {
		if strings.HasPrefix(ep, "chapter:") {
			slug := strings.TrimPrefix(ep, "chapter:")
			if slug == "" || !validSlugRe.MatchString(slug) {
				return fmt.Errorf("%w: invalid chapter endpoint %q", ErrInvalidArgument, ep)
			}
			return nil
		}
		if _, ok := entityByID[ep]; !ok {
			return fmt.Errorf("%w: relation endpoint %q references unknown entity id", ErrInvalidArgument, ep)
		}
		return nil
	}

	type relKey struct {
		from, typ, to, srcSlug, srcAnchor string
	}
	relMap := make(map[relKey]OntologyRelation, len(o.Relations))
	for _, rel := range o.Relations {
		rel.From = strings.TrimSpace(rel.From)
		rel.Type = strings.TrimSpace(rel.Type)
		rel.To = strings.TrimSpace(rel.To)
		rel.SourceSlug = strings.TrimSpace(rel.SourceSlug)
		if rel.SourceSlug != "" && !validSlugRe.MatchString(rel.SourceSlug) {
			return fmt.Errorf("%w: relation %s->%s has invalid source_slug %q", ErrInvalidArgument, rel.From, rel.To, rel.SourceSlug)
		}
		rel.SourceAnchor = strings.TrimSpace(rel.SourceAnchor)
		rel.Note = strings.TrimSpace(rel.Note)

		if !relTypeSet[rel.Type] {
			return fmt.Errorf("%w: relation %s->%s uses undeclared relation_type %q", ErrInvalidArgument, rel.From, rel.To, rel.Type)
		}
		if err := validateEndpoint(rel.From); err != nil {
			return err
		}
		if err := validateEndpoint(rel.To); err != nil {
			return err
		}
		k := relKey{rel.From, rel.Type, rel.To, rel.SourceSlug, rel.SourceAnchor}
		relMap[k] = rel
	}

	relations := make([]OntologyRelation, 0, len(relMap))
	for _, rel := range relMap {
		relations = append(relations, rel)
	}
	sort.Slice(relations, func(i, j int) bool {
		if relations[i].From != relations[j].From {
			return relations[i].From < relations[j].From
		}
		if relations[i].Type != relations[j].Type {
			return relations[i].Type < relations[j].Type
		}
		if relations[i].To != relations[j].To {
			return relations[i].To < relations[j].To
		}
		if relations[i].SourceSlug != relations[j].SourceSlug {
			return relations[i].SourceSlug < relations[j].SourceSlug
		}
		return relations[i].SourceAnchor < relations[j].SourceAnchor
	})
	o.Relations = relations
	return nil
}

// ParseAndValidateOntology parses and validates raw src/ONTOLOGY.json bytes.
func ParseAndValidateOntology(raw []byte) (*OntologyFile, error) {
	var o OntologyFile
	if err := json.Unmarshal(raw, &o); err != nil {
		return nil, fmt.Errorf("%w: invalid ONTOLOGY.json: %v", ErrInvalidArgument, err)
	}
	if err := NormalizeAndValidateOntology(&o); err != nil {
		return nil, err
	}
	return &o, nil
}

// FormatOntologyJSON serializes an OntologyFile into canonically sorted 2-space indented JSON.
func FormatOntologyJSON(o *OntologyFile) string {
	if o == nil {
		o = defaultEmptyOntology()
	}
	b, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return "{}\n"
	}
	return string(b) + "\n"
}

func (e *BookEngine) loadOntologyLocked() (*OntologyFile, bool, error) {
	raw, err := e.readSrcFileSafe(ontologyFilename)
	if err != nil {
		if os.IsNotExist(err) {
			return defaultEmptyOntology(), false, nil
		}
		return nil, false, err
	}
	o, err := ParseAndValidateOntology(raw)
	if err != nil {
		return nil, true, err
	}
	return o, true, nil
}

// QueryGraph resolves nodes, backlinks, outbound links, and bounded 1-3 hop neighborhoods from SQLite.
func (e *BookEngine) QueryGraph(ctx context.Context, in *QueryGraphInput) (*QueryGraphOutput, error) {
	if err := requireReadScope(ctx); err != nil {
		return nil, err
	}
	if in == nil {
		in = &QueryGraphInput{}
	}
	res, err := e.store.QueryGraph(ctx, store.GraphQueryParams{
		NodeID:        in.NodeID,
		Query:         in.Query,
		Depth:         int(in.Depth),
		Direction:     in.Direction,
		EntityTypes:   in.EntityTypes,
		RelationTypes: in.RelationTypes,
		Origins:       in.Origins,
		Limit:         int(in.Limit),
	})
	if err != nil {
		return nil, err
	}
	return &QueryGraphOutput{
		MatchedNodes: res.MatchedNodes,
		Nodes:        res.Nodes,
		Edges:        res.Edges,
		TotalNodes:   res.TotalNodes,
		Truncated:    res.Truncated,
		GraphURL:     fmt.Sprintf("%s/graph", e.baseURL),
	}, nil
}

// UpdateOntology applies optimistic-locked mutations to src/ONTOLOGY.json and commits via go-git.
func (e *BookEngine) UpdateOntology(ctx context.Context, in *UpdateOntologyInput) (*UpdateOntologyOutput, error) {
	if err := requireWriteOntologyScope(ctx); err != nil {
		return nil, err
	}
	if in == nil {
		return nil, fmt.Errorf("%w: nil input", ErrInvalidArgument)
	}
	commitMsg := strings.TrimSpace(in.CommitMessage)
	if commitMsg == "" {
		commitMsg = "Update ONTOLOGY.json"
	}
	author := e.resolveEffectiveAuthor(ctx, in.AuthorName)

	e.mu.Lock()
	defer e.mu.Unlock()

	onto, existed, err := e.loadOntologyLocked()
	if err != nil {
		return nil, err
	}
	currentJSON := FormatOntologyJSON(onto)
	if existed {
		if _, err := e.verifyOptimisticRevisionLocked(ontologyRelPath, in.ExpectedRevisionSHA, currentJSON); err != nil {
			return nil, err
		}
	} else {
		if _, err := e.verifyHeadRevisionLocked(in.ExpectedRevisionSHA, currentJSON); err != nil {
			return nil, err
		}
	}

	// Apply type additions/removals
	entityTypeSet := make(map[string]bool, len(onto.EntityTypes)+len(in.AddEntityTypes))
	for _, t := range onto.EntityTypes {
		entityTypeSet[t] = true
	}
	for _, t := range in.AddEntityTypes {
		if s := strings.TrimSpace(t); s != "" {
			entityTypeSet[s] = true
		}
	}
	for _, t := range in.RemoveEntityTypes {
		delete(entityTypeSet, strings.TrimSpace(t))
	}
	onto.EntityTypes = onto.EntityTypes[:0]
	for t := range entityTypeSet {
		onto.EntityTypes = append(onto.EntityTypes, t)
	}

	relTypeSet := make(map[string]bool, len(onto.RelationTypes)+len(in.AddRelationTypes))
	for _, t := range onto.RelationTypes {
		relTypeSet[t] = true
	}
	for _, t := range in.AddRelationTypes {
		if s := strings.TrimSpace(t); s != "" {
			relTypeSet[s] = true
		}
	}
	for _, t := range in.RemoveRelationTypes {
		delete(relTypeSet, strings.TrimSpace(t))
	}
	onto.RelationTypes = onto.RelationTypes[:0]
	for t := range relTypeSet {
		onto.RelationTypes = append(onto.RelationTypes, t)
	}

	// Apply entity upserts and removals
	entMap := make(map[string]OntologyEntity, len(onto.Entities)+len(in.UpsertEntities))
	for _, ent := range onto.Entities {
		entMap[ent.ID] = ent
	}
	for _, ent := range in.UpsertEntities {
		id := strings.TrimSpace(ent.ID)
		if id != "" {
			ent.ID = id
			entMap[id] = ent
		}
	}
	removedEntIDs := make(map[string]bool, len(in.RemoveEntityIDs))
	for _, id := range in.RemoveEntityIDs {
		clean := strings.TrimSpace(id)
		if clean != "" {
			delete(entMap, clean)
			removedEntIDs[clean] = true
		}
	}
	onto.Entities = onto.Entities[:0]
	for _, ent := range entMap {
		onto.Entities = append(onto.Entities, ent)
	}

	// Apply relation removals, cascade removed entities, and upserts
	type relTriple struct{ from, typ, to string }
	removeRelSet := make(map[relTriple]bool, len(in.RemoveRelations))
	for _, r := range in.RemoveRelations {
		removeRelSet[relTriple{strings.TrimSpace(r.From), strings.TrimSpace(r.Type), strings.TrimSpace(r.To)}] = true
	}
	keptRelations := make([]OntologyRelation, 0, len(onto.Relations)+len(in.UpsertRelations))
	for _, r := range onto.Relations {
		if removedEntIDs[r.From] || removedEntIDs[r.To] {
			continue
		}
		if removeRelSet[relTriple{r.From, r.Type, r.To}] {
			continue
		}
		keptRelations = append(keptRelations, r)
	}
	keptRelations = append(keptRelations, in.UpsertRelations...)
	onto.Relations = keptRelations

	if err := NormalizeAndValidateOntology(onto); err != nil {
		return nil, err
	}

	updatedJSON := FormatOntologyJSON(onto)
	if existed && updatedJSON == currentJSON {
		return nil, fmt.Errorf("%w: update_ontology produced no changes in src/ONTOLOGY.json", ErrInvalidArgument)
	}
	diffPreview := buildTextDiffPreview(ontologyRelPath, currentJSON, updatedJSON)
	if in.DryRun {
		return &UpdateOntologyOutput{
			NewRevisionSHA: "",
			CommittedBy:    fmt.Sprintf("%s <%s>", author.DisplayName, author.GitEmail),
			EntityCount:    int32(len(onto.Entities)),
			RelationCount:  int32(len(onto.Relations)),
			LiveGraphURL:   fmt.Sprintf("%s/graph", e.baseURL),
			DryRun:         true,
			DiffPreview:    diffPreview,
		}, nil
	}

	fullPath := filepath.Join(e.repoDir, "src", ontologyFilename)
	if err := e.writeSrcFileSafe(ontologyFilename, []byte(updatedJSON)); err != nil {
		return nil, err
	}
	newFullSHA, err := e.commitPathsLocked(author, commitMsg, ontologyRelPath)
	if err != nil {
		if !existed {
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
	slog.Info("ontology_updated",
		"author", author.ID,
		"entities", len(onto.Entities),
		"relations", len(onto.Relations),
		"new_sha", shortNewSHA,
	)
	return &UpdateOntologyOutput{
		NewRevisionSHA: shortNewSHA,
		CommittedBy:    fmt.Sprintf("%s <%s>", author.DisplayName, author.GitEmail),
		EntityCount:    int32(len(onto.Entities)),
		RelationCount:  int32(len(onto.Relations)),
		LiveGraphURL:   fmt.Sprintf("%s/graph", e.baseURL),
		DiffPreview:    diffPreview,
	}, nil
}

// retargetOntologyChapterSlugLocked updates primary_chapter_slug and relation.source_slug
// when a chapter is renamed or deleted (newSlug == "" clears dangling references).
func (e *BookEngine) retargetOntologyChapterSlugLocked(oldSlug, newSlug string) (bool, error) {
	onto, existed, err := e.loadOntologyLocked()
	if err != nil || !existed {
		return false, nil
	}
	changed := false
	for i := range onto.Entities {
		if onto.Entities[i].PrimaryChapterSlug == oldSlug {
			onto.Entities[i].PrimaryChapterSlug = newSlug
			changed = true
		}
	}
	oldChapterEP := "chapter:" + oldSlug
	newChapterEP := ""
	if newSlug != "" {
		newChapterEP = "chapter:" + newSlug
	}
	keptRelations := make([]OntologyRelation, 0, len(onto.Relations))
	for _, r := range onto.Relations {
		if r.SourceSlug == oldSlug {
			r.SourceSlug = newSlug
			changed = true
		}
		if r.From == oldChapterEP {
			if newChapterEP == "" {
				changed = true
				continue
			}
			r.From = newChapterEP
			changed = true
		}
		if r.To == oldChapterEP {
			if newChapterEP == "" {
				changed = true
				continue
			}
			r.To = newChapterEP
			changed = true
		}
		keptRelations = append(keptRelations, r)
	}
	onto.Relations = keptRelations
	if !changed {
		return false, nil
	}
	if err := NormalizeAndValidateOntology(onto); err != nil {
		return false, err
	}
	if err := e.writeSrcFileSafe(ontologyFilename, []byte(FormatOntologyJSON(onto))); err != nil {
		return false, err
	}
	return true, nil
}

func stripMarkdownCodeFences(md string) string {
	var b strings.Builder
	b.Grow(len(md))
	inFence := false
	for _, line := range strings.Split(md, "\n") {
		if isMarkdownCodeFence(strings.TrimSpace(line)) {
			inFence = !inFence
			continue
		}
		if !inFence {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// commonEnglishMentionWords lists common English words (> 5 chars) that frequently
// double as product, project, or company names. Single-word entity names or aliases
// in this set (or any single word with <= 5 runes) automatically require case-sensitive
// whole-word matching so ordinary lowercase prose does not create false entity_mention edges.
var commonEnglishMentionWords = map[string]bool{
	"anchor": true, "beacon": true, "branch": true, "bridge": true, "buffer": true,
	"bundle": true, "button": true, "canvas": true, "carbon": true, "center": true,
	"change": true, "charge": true, "choice": true, "circle": true, "client": true,
	"column": true, "commit": true, "common": true, "compass": true, "config": true,
	"copper": true, "corner": true, "course": true, "create": true, "credit": true,
	"cursor": true, "custom": true, "define": true, "delete": true, "deploy": true,
	"design": true, "detail": true, "detect": true, "device": true, "dialog": true,
	"digest": true, "direct": true, "divide": true, "domain": true, "double": true,
	"driver": true, "editor": true, "effect": true, "effort": true, "enable": true,
	"encode": true, "energy": true, "engine": true, "ensure": true, "entity": true,
	"escape": true, "events": true, "expand": true, "export": true, "extend": true,
	"fabric": true, "factor": true, "figure": true, "filter": true, "finish": true,
	"flight": true, "folder": true, "follow": true, "forest": true, "format": true,
	"future": true, "garden": true, "gather": true, "global": true, "golden": true,
	"ground": true, "growth": true, "handle": true, "harbor": true, "health": true,
	"height": true, "helper": true, "hidden": true, "horizon": true, "impact": true,
	"import": true, "income": true, "inform": true, "inline": true, "insert": true,
	"inside": true, "intent": true, "island": true, "kernel": true, "launch": true,
	"layout": true, "leader": true, "legacy": true, "length": true, "letter": true,
	"linear": true, "listen": true, "living": true, "loader": true, "locate": true,
	"lookup": true, "manage": true, "manual": true, "margin": true, "market": true,
	"master": true, "matrix": true, "matter": true, "medium": true, "member": true,
	"memory": true, "mentor": true, "method": true, "metric": true, "middle": true,
	"mirror": true, "mobile": true, "modern": true, "modify": true, "module": true,
	"moment": true, "motion": true, "native": true, "nature": true, "nearby": true,
	"nested": true, "normal": true, "notice": true, "notion": true, "number": true,
	"object": true, "office": true, "offset": true, "online": true, "option": true,
	"oracle": true, "origin": true, "output": true, "packet": true, "parent": true,
	"parser": true, "people": true, "period": true, "permit": true, "person": true,
	"phrase": true, "pillar": true, "planet": true, "player": true, "pocket": true,
	"policy": true, "portal": true, "prefix": true, "profit": true, "prompt": true,
	"proper": true, "public": true, "pursue": true, "puzzle": true, "radius": true,
	"random": true, "reader": true, "reason": true, "recall": true, "recent": true,
	"record": true, "reduce": true, "region": true, "reject": true, "relate": true,
	"remain": true, "remote": true, "remove": true, "render": true, "repair": true,
	"repeat": true, "report": true, "rescue": true, "result": true, "retain": true,
	"return": true, "reveal": true, "review": true, "reward": true, "ripple": true,
	"rocket": true, "rotate": true, "router": true, "runner": true, "safety": true,
	"sample": true, "scalar": true, "scheme": true, "school": true, "screen": true,
	"script": true, "scroll": true, "search": true, "season": true, "second": true,
	"secret": true, "sector": true, "secure": true, "select": true, "sensor": true,
	"series": true, "server": true, "settle": true, "shadow": true, "shared": true,
	"shield": true, "signal": true, "silent": true, "silver": true, "simple": true,
	"single": true, "sketch": true, "smooth": true, "social": true, "socket": true,
	"solver": true, "source": true, "sphere": true, "spiral": true, "spirit": true,
	"spread": true, "spring": true, "sprint": true, "square": true, "stable": true,
	"static": true, "status": true, "steady": true, "strand": true, "stream": true,
	"street": true, "stress": true, "strict": true, "stride": true, "strike": true,
	"string": true, "stripe": true, "stroke": true, "strong": true, "studio": true,
	"submit": true, "subtle": true, "summer": true, "summit": true, "supply": true,
	"survey": true, "switch": true, "symbol": true, "syntax": true, "system": true,
	"tablet": true, "talent": true, "target": true, "tenant": true, "theory": true,
	"thread": true, "ticket": true, "timber": true, "timing": true, "toggle": true,
	"toward": true, "tracer": true, "travel": true, "triple": true, "tunnel": true,
	"unique": true, "united": true, "unless": true, "update": true, "upload": true,
	"useful": true, "valley": true, "vector": true, "vendor": true, "verify": true,
	"versus": true, "vessel": true, "viewer": true, "vision": true, "visual": true,
	"volume": true, "voyage": true, "wallet": true, "weight": true, "widget": true,
	"window": true, "winner": true, "winter": true, "wisdom": true, "within": true,
	"wonder": true, "worker": true, "writer": true, "zenith": true,
}

func requiresCaseSensitiveMention(term string) bool {
	trimmed := strings.TrimSpace(term)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\n\r") {
		return false
	}
	if utf8.RuneCountInString(trimmed) <= 5 {
		return true
	}
	return commonEnglishMentionWords[strings.ToLower(trimmed)]
}

func containsWholeTerm(text, term string) bool {
	if term == "" || utf8.RuneCountInString(term) < 2 {
		return false
	}
	start := 0
	for {
		idx := strings.Index(text[start:], term)
		if idx < 0 {
			return false
		}
		absStart := start + idx
		absEnd := absStart + len(term)
		leftOK := absStart == 0
		if !leftOK {
			r, _ := utf8.DecodeLastRuneInString(text[:absStart])
			leftOK = !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}
		rightOK := absEnd >= len(text)
		if !rightOK {
			r, _ := utf8.DecodeRuneInString(text[absEnd:])
			rightOK = !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}
		if leftOK && rightOK {
			return true
		}
		start = absStart + 1
	}
}

func entityTermMatches(prose, lowerProse, term string, forceCaseSensitive bool) bool {
	trimmed := strings.TrimSpace(term)
	if trimmed == "" || utf8.RuneCountInString(trimmed) < 2 {
		return false
	}
	if forceCaseSensitive || requiresCaseSensitiveMention(trimmed) {
		return containsWholeTerm(prose, trimmed)
	}
	return containsWholeTerm(lowerProse, strings.ToLower(trimmed))
}

func ontologyEndpointToNodeID(ep string) string {
	if strings.HasPrefix(ep, "chapter:") {
		return ep
	}
	return "entity:" + ep
}

func (e *BookEngine) rebuildGraphIndexLocked(
	ctx context.Context,
	chapters []*renderer.ChapterView,
	bySlug map[string]*renderer.ChapterView,
	histIdx *commitHistoryIndex,
) (*renderer.GraphSnapshotView, error) {
	onto, existed, err := e.loadOntologyLocked()
	if err != nil {
		slog.Warn("ontology_load_failed_using_empty", "error", err)
		onto = defaultEmptyOntology()
		existed = false
	}

	nodes := make([]store.GraphNode, 0, len(chapters)+len(onto.Entities))
	nodeLabels := make(map[string]string, len(chapters)+len(onto.Entities))
	for _, ch := range chapters {
		id := "chapter:" + ch.Slug
		nodes = append(nodes, store.GraphNode{
			ID:                 id,
			NodeKind:           store.GraphNodeKindChapter,
			EntityType:         "chapter",
			Label:              ch.Title,
			PrimaryChapterSlug: ch.Slug,
		})
		nodeLabels[id] = ch.Title
	}

	entityByID := make(map[string]OntologyEntity, len(onto.Entities))
	for _, ent := range onto.Entities {
		id := "entity:" + ent.ID
		entityByID[ent.ID] = ent
		nodes = append(nodes, store.GraphNode{
			ID:                 id,
			NodeKind:           store.GraphNodeKindEntity,
			EntityType:         ent.Type,
			Label:              ent.Name,
			Summary:            ent.Summary,
			Aliases:            ent.Aliases,
			PrimaryChapterSlug: ent.PrimaryChapterSlug,
		})
		nodeLabels[id] = ent.Name
	}

	var edges []store.GraphEdge

	// 1. Ontology relation edges
	for _, rel := range onto.Relations {
		edges = append(edges, store.GraphEdge{
			FromID:       ontologyEndpointToNodeID(rel.From),
			ToID:         ontologyEndpointToNodeID(rel.To),
			RelationType: rel.Type,
			Origin:       store.GraphOriginOntology,
			SourceSlug:   rel.SourceSlug,
			SourceAnchor: rel.SourceAnchor,
			Note:         rel.Note,
		})
	}

	// Track per-chapter links and entities for server-side chapter footers
	outgoingBySlug := make(map[string][]renderer.ChapterLinkView, len(chapters))
	inboundBySlug := make(map[string][]renderer.ChapterLinkView, len(chapters))
	entitiesBySlug := make(map[string][]renderer.ChapterEntityView, len(chapters))
	entitySeenInSlug := make(map[string]map[string]bool, len(chapters))

	// Register primary chapter entities first
	for _, ent := range onto.Entities {
		if ent.PrimaryChapterSlug == "" {
			continue
		}
		if _, ok := bySlug[ent.PrimaryChapterSlug]; !ok {
			continue
		}
		if entitySeenInSlug[ent.PrimaryChapterSlug] == nil {
			entitySeenInSlug[ent.PrimaryChapterSlug] = make(map[string]bool)
		}
		entitySeenInSlug[ent.PrimaryChapterSlug][ent.ID] = true
		entitiesBySlug[ent.PrimaryChapterSlug] = append(entitiesBySlug[ent.PrimaryChapterSlug], renderer.ChapterEntityView{
			ID:                 ent.ID,
			EntityType:         ent.Type,
			Label:              ent.Name,
			Summary:            ent.Summary,
			PrimaryChapterSlug: ent.PrimaryChapterSlug,
			IsPrimary:          true,
		})
	}

	// 2. Explicit /chapters/{slug} links and 3. Entity mention matches
	for _, ch := range chapters {
		prose := stripMarkdownCodeFences(ch.Markdown)
		srcNodeID := "chapter:" + ch.Slug

		// Explicit chapter links
		seenTargets := make(map[string]bool)
		for _, m := range chapterLinkHrefRe.FindAllStringSubmatch(prose, -1) {
			targetSlug := m[1]
			if targetSlug == ch.Slug || seenTargets[targetSlug] {
				continue
			}
			targetCh, exists := bySlug[targetSlug]
			if !exists {
				continue
			}
			seenTargets[targetSlug] = true
			edges = append(edges, store.GraphEdge{
				FromID:       srcNodeID,
				ToID:         "chapter:" + targetSlug,
				RelationType: "links_to",
				Origin:       store.GraphOriginExplicitLink,
				SourceSlug:   ch.Slug,
			})
			outgoingBySlug[ch.Slug] = append(outgoingBySlug[ch.Slug], renderer.ChapterLinkView{
				Slug:  targetSlug,
				Title: targetCh.Title,
				Href:  "/chapters/" + targetSlug,
			})
			inboundBySlug[targetSlug] = append(inboundBySlug[targetSlug], renderer.ChapterLinkView{
				Slug:  ch.Slug,
				Title: ch.Title,
				Href:  "/chapters/" + ch.Slug,
			})
		}

		// Entity mentions (whole-term match on entity name + aliases with case-sensitive / common-word guard)
		if len(onto.Entities) > 0 {
			lowerProse := strings.ToLower(prose)
			for _, ent := range onto.Entities {
				matched := entityTermMatches(prose, lowerProse, ent.Name, ent.CaseSensitive)
				if !matched {
					for _, alias := range ent.Aliases {
						if entityTermMatches(prose, lowerProse, alias, ent.CaseSensitive) {
							matched = true
							break
						}
					}
				}
				if matched {
					edges = append(edges, store.GraphEdge{
						FromID:       srcNodeID,
						ToID:         "entity:" + ent.ID,
						RelationType: "mentions",
						Origin:       store.GraphOriginEntityMention,
						SourceSlug:   ch.Slug,
					})
					if entitySeenInSlug[ch.Slug] == nil {
						entitySeenInSlug[ch.Slug] = make(map[string]bool)
					}
					if !entitySeenInSlug[ch.Slug][ent.ID] {
						entitySeenInSlug[ch.Slug][ent.ID] = true
						entitiesBySlug[ch.Slug] = append(entitiesBySlug[ch.Slug], renderer.ChapterEntityView{
							ID:                 ent.ID,
							EntityType:         ent.Type,
							Label:              ent.Name,
							Summary:            ent.Summary,
							PrimaryChapterSlug: ent.PrimaryChapterSlug,
							IsPrimary:          ent.PrimaryChapterSlug == ch.Slug,
						})
					}
				}
			}
		}
	}

	// Attach sorted links and entities to ChapterView
	for _, ch := range chapters {
		ch.OutgoingLinks = outgoingBySlug[ch.Slug]
		ch.Backlinks = inboundBySlug[ch.Slug]
		ch.LinkedEntities = entitiesBySlug[ch.Slug]
	}

	if err := e.store.ReplaceGraphIndex(ctx, nodes, edges); err != nil {
		return nil, err
	}

	ontoRevSHA := ""
	if existed && histIdx != nil {
		if c := histIdx.latestByPath[ontologyRelPath]; c != nil {
			ontoRevSHA = shortSHA(c.Hash.String())
		}
	}
	return &renderer.GraphSnapshotView{
		EntityTypes:         onto.EntityTypes,
		RelationTypes:       onto.RelationTypes,
		Nodes:               nodes,
		Edges:               edges,
		NodeLabels:          nodeLabels,
		OntologyRevisionSHA: ontoRevSHA,
	}, nil
}
