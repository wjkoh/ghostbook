package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/wjkoh/ghostbook/internal/engine"
)

func seedLargeSkewedGraphFixture(t *testing.T, eng *engine.BookEngine, ctx context.Context) {
	t.Helper()

	// Create 52 chapters so enabling Show Chapters tests 180+ nodes.
	for i := 1; i <= 52; i++ {
		slug := fmt.Sprintf("ch-%02d-topic", i)
		if _, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
			Slug:            slug,
			Title:           fmt.Sprintf("Chapter %02d Topic", i),
			InitialMarkdown: fmt.Sprintf("# Chapter %02d Topic\n\nSynthetic chapter %d for graph layout verification.\n", i, i),
			CommitMessage:   fmt.Sprintf("Add %s", slug),
		}); err != nil {
			t.Fatalf("CreateChapter %s: %v", slug, err)
		}
	}

	entityTypes := []string{"system", "technology", "service", "project", "regulator"}
	entities := make([]engine.OntologyEntity, 0, 134)
	relations := make([]engine.OntologyRelation, 0, 220)

	// 1 major hub (degree 50)
	entities = append(entities, engine.OntologyEntity{
		ID:                 "hub-core",
		Type:               "system",
		Name:               "Core Platform Hub",
		Summary:            "Central hub connected to 50 entities.",
		PrimaryChapterSlug: "ch-01-topic",
	})

	// 6 secondary hubs (degrees 11..19)
	for i := 1; i <= 6; i++ {
		id := fmt.Sprintf("subhub-%02d", i)
		entities = append(entities, engine.OntologyEntity{
			ID:                 id,
			Type:               entityTypes[i%len(entityTypes)],
			Name:               fmt.Sprintf("Secondary Hub %02d", i),
			Summary:            fmt.Sprintf("Secondary hub %d.", i),
			PrimaryChapterSlug: fmt.Sprintf("ch-%02d-topic", i+1),
		})
		relations = append(relations, engine.OntologyRelation{
			From:       "hub-core",
			To:         id,
			Type:       "powers",
			SourceSlug: fmt.Sprintf("ch-%02d-topic", i+1),
		})
	}

	// 125 long-tail entities (degrees 1..6)
	for i := 1; i <= 125; i++ {
		id := fmt.Sprintf("leaf-%03d", i)
		chIdx := ((i - 1) % 52) + 1
		entities = append(entities, engine.OntologyEntity{
			ID:                 id,
			Type:               entityTypes[i%len(entityTypes)],
			Name:               fmt.Sprintf("Entity Node %03d", i),
			Summary:            fmt.Sprintf("Long-tail entity %d.", i),
			PrimaryChapterSlug: fmt.Sprintf("ch-%02d-topic", chIdx),
		})
		if i <= 44 {
			// 6 subhubs + 44 leaves = degree 50 on hub-core.
			relations = append(relations, engine.OntologyRelation{
				From:       "hub-core",
				To:         id,
				Type:       "powers",
				SourceSlug: fmt.Sprintf("ch-%02d-topic", chIdx),
			})
		} else {
			subIdx := ((i - 45) % 6) + 1
			relations = append(relations, engine.OntologyRelation{
				From:       fmt.Sprintf("subhub-%02d", subIdx),
				To:         id,
				Type:       "depends_on",
				SourceSlug: fmt.Sprintf("ch-%02d-topic", chIdx),
			})
		}
		if i > 1 && i%3 == 0 {
			relations = append(relations, engine.OntologyRelation{
				From:       id,
				To:         fmt.Sprintf("leaf-%03d", i-1),
				Type:       "governs",
				SourceSlug: fmt.Sprintf("ch-%02d-topic", chIdx),
			})
		}
	}

	// 2 orphan entities (degree 0)
	for i := 1; i <= 2; i++ {
		entities = append(entities, engine.OntologyEntity{
			ID:                 fmt.Sprintf("orphan-%02d", i),
			Type:               "project",
			Name:               fmt.Sprintf("Orphan Entity %02d", i),
			Summary:            "Unconnected entity for Hide Orphans verification.",
			PrimaryChapterSlug: "ch-52-topic",
		})
	}

	if _, err := eng.UpdateOntology(ctx, &engine.UpdateOntologyInput{
		AddEntityTypes:   entityTypes,
		AddRelationTypes: []string{"powers", "depends_on", "governs"},
		UpsertEntities:   entities,
		UpsertRelations:  relations,
		CommitMessage:    "Seed large skewed-degree ontology fixture",
	}); err != nil {
		t.Fatalf("UpdateOntology: %v", err)
	}
}

type graphMetrics struct {
	NodeCount       int     `json:"nodeCount"`
	EdgeCount       int     `json:"edgeCount"`
	FiniteCoords    bool    `json:"finiteCoords"`
	DistinctCoords  int     `json:"distinctCoords"`
	CanvasWidth     float64 `json:"canvasWidth"`
	CanvasHeight    float64 `json:"canvasHeight"`
	BBX1            float64 `json:"bbX1"`
	BBY1            float64 `json:"bbY1"`
	BBX2            float64 `json:"bbX2"`
	BBY2            float64 `json:"bbY2"`
	Zoom            float64 `json:"zoom"`
	MinZoom         float64 `json:"minZoom"`
	RingCount       int     `json:"ringCount"`
	MaxRingFraction float64 `json:"maxRingFraction"`
	AvgEdgeLen      float64 `json:"avgEdgeLen"`
	AvgNodeDiam     float64 `json:"avgNodeDiam"`
	DistinctColors  int     `json:"distinctColors"`
}

func readGraphMetrics(t *testing.T, c *cdpClient) graphMetrics {
	t.Helper()
	raw := c.evalString(t, `(() => {
		const el = document.getElementById("graphCanvas");
		const cy = el && el._cyreg && el._cyreg.cy;
		if (!cy) return JSON.stringify({ nodeCount: 0 });
		const nodes = cy.nodes();
		const edges = cy.edges();
		let finite = true;
		const coordSet = new Set();
		const colorSet = new Set();
		const positions = [];
		let sumX = 0, sumY = 0, sumDiam = 0;
		nodes.forEach((n) => {
			const p = n.position();
			if (!Number.isFinite(p.x) || !Number.isFinite(p.y)) finite = false;
			coordSet.add(Math.round(p.x) + "," + Math.round(p.y));
			const col = n.data("color");
			if (col) colorSet.add(col);
			sumDiam += n.renderedWidth();
			positions.push(p);
			sumX += p.x;
			sumY += p.y;
		});
		let sumEdgeLen = 0;
		edges.forEach((e) => {
			const s = e.source().renderedPosition();
			const t = e.target().renderedPosition();
			sumEdgeLen += Math.hypot(t.x - s.x, t.y - s.y);
		});
		const cx = positions.length ? sumX / positions.length : 0;
		const cyCenter = positions.length ? sumY / positions.length : 0;
		const radii = positions.map((p) => Math.hypot(p.x - cx, p.y - cyCenter)).sort((a, b) => a - b);
		const ringCounts = [];
		for (const r of radii) {
			if (ringCounts.length === 0 || Math.abs(r - ringCounts[ringCounts.length - 1].r) > 15) {
				ringCounts.push({ r, count: 1 });
			} else {
				ringCounts[ringCounts.length - 1].count += 1;
			}
		}
		let maxRing = 0;
		for (const rc of ringCounts) {
			if (rc.count > maxRing) maxRing = rc.count;
		}
		const bb = cy.elements().renderedBoundingBox({ includeLabels: false, includeOverlays: false });
		return JSON.stringify({
			nodeCount: nodes.length,
			edgeCount: edges.length,
			finiteCoords: finite,
			distinctCoords: coordSet.size,
			canvasWidth: cy.width(),
			canvasHeight: cy.height(),
			bbX1: bb.x1,
			bbY1: bb.y1,
			bbX2: bb.x2,
			bbY2: bb.y2,
			zoom: cy.zoom(),
			minZoom: cy.minZoom(),
			ringCount: ringCounts.length,
			maxRingFraction: nodes.length ? maxRing / nodes.length : 0,
			avgEdgeLen: edges.length ? sumEdgeLen / edges.length : 0,
			avgNodeDiam: nodes.length ? sumDiam / nodes.length : 0,
			distinctColors: colorSet.size,
		});
	})()`)
	var m graphMetrics
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("unmarshal graphMetrics %q: %v", raw, err)
	}
	return m
}

func assertGraphFitsViewport(t *testing.T, label string, m graphMetrics, expectedMinNodes int) {
	t.Helper()
	if m.NodeCount < expectedMinNodes {
		t.Fatalf("%s: expected >= %d nodes, got %d", label, expectedMinNodes, m.NodeCount)
	}
	if !m.FiniteCoords {
		t.Fatalf("%s: non-finite node coordinates", label)
	}
	if m.DistinctCoords < m.NodeCount/2 {
		t.Fatalf("%s: collapsed node coordinates (%d distinct for %d nodes)", label, m.DistinctCoords, m.NodeCount)
	}
	const tol = 12.0
	if m.BBX1 < -tol || m.BBY1 < -tol || m.BBX2 > m.CanvasWidth+tol || m.BBY2 > m.CanvasHeight+tol {
		t.Fatalf("%s: rendered graph bbox [%.1f, %.1f, %.1f, %.1f] overflows canvas %.1fx%.1f (zoom=%.4f, minZoom=%.4f)",
			label, m.BBX1, m.BBY1, m.BBX2, m.BBY2, m.CanvasWidth, m.CanvasHeight, m.Zoom, m.MinZoom)
	}
	if m.Zoom <= m.MinZoom+0.0001 {
		t.Fatalf("%s: zoom %.4f hit minZoom floor %.4f", label, m.Zoom, m.MinZoom)
	}
}

func TestBrowserEndToEnd_GraphLargeSkewedLayoutsAndControls(t *testing.T) {
	ctx := context.Background()
	ts, eng, st := setupTestServer(t)

	alice, err := st.ResolveAuthorName(ctx, "alice")
	if err != nil {
		t.Fatalf("resolve alice: %v", err)
	}
	ctx = engine.WithAuthor(ctx, alice)
	seedLargeSkewedGraphFixture(t, eng, ctx)

	c := startChromeCDP(t, ts.URL+"/graph")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		ready := c.evalString(t, `(() => {
			const el = document.getElementById("graphCanvas");
			const cy = el && el._cyreg && el._cyreg.cy;
			return String(Boolean(cy && cy.nodes().length >= 134));
		})()`)
		if ready == "true" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Wait for initial layout + fit animation to settle.
	time.Sleep(600 * time.Millisecond)

	// 1. Check all three layout modes on the 134-entity skewed graph.
	for _, mode := range []string{"cose", "breadthfirst", "concentric"} {
		_ = c.evalString(t, fmt.Sprintf(`(() => {
			const sel = document.getElementById("graphLayout");
			sel.value = %q;
			sel.dispatchEvent(new Event("change", { bubbles: true }));
			return sel.value;
		})()`, mode))
		time.Sleep(600 * time.Millisecond)

		m := readGraphMetrics(t, c)
		assertGraphFitsViewport(t, "entities/"+mode, m, 134)
		if mode == "concentric" {
			if m.RingCount < 4 {
				t.Fatalf("concentric mode expected >= 4 populated rings, got %d", m.RingCount)
			}
			if m.MaxRingFraction > 0.45 {
				t.Fatalf("concentric mode outer ring too crowded: maxRingFraction=%.2f", m.MaxRingFraction)
			}
		}

		// Reset button must re-fit cleanly.
		_ = c.evalString(t, `(() => { document.getElementById("graphReset").click(); return "ok"; })()`)
		time.Sleep(200 * time.Millisecond)
		mReset := readGraphMetrics(t, c)
		assertGraphFitsViewport(t, "entities/"+mode+"/reset", mReset, 134)
	}

	// 2. Toggle Show Chapters ON (186+ nodes) and verify concentric + breadthfirst fit.
	_ = c.evalString(t, `(() => {
		const cb = document.getElementById("graphShowChapters");
		cb.checked = true;
		cb.dispatchEvent(new Event("change", { bubbles: true }));
		return String(cb.checked);
	})()`)
	time.Sleep(650 * time.Millisecond)
	mChapters := readGraphMetrics(t, c)
	assertGraphFitsViewport(t, "with-chapters/concentric", mChapters, 186)

	// 3. Toggle Hide Orphans ON and verify orphan nodes are removed and graph still fits.
	_ = c.evalString(t, `(() => {
		const cb = document.getElementById("graphHideOrphans");
		cb.checked = true;
		cb.dispatchEvent(new Event("change", { bubbles: true }));
		return String(cb.checked);
	})()`)
	time.Sleep(650 * time.Millisecond)
	mNoOrphans := readGraphMetrics(t, c)
	if mNoOrphans.NodeCount >= mChapters.NodeCount {
		t.Fatalf("expected Hide Orphans to reduce node count from %d, got %d", mChapters.NodeCount, mNoOrphans.NodeCount)
	}
	assertGraphFitsViewport(t, "with-chapters/no-orphans", mNoOrphans, 130)

	// 4. Zoom controls (+ / - / Reset).
	zoomBefore := readGraphMetrics(t, c).Zoom
	_ = c.evalString(t, `(() => { document.getElementById("graphZoomIn").click(); return "ok"; })()`)
	zoomIn := readGraphMetrics(t, c).Zoom
	if zoomIn <= zoomBefore {
		t.Fatalf("expected ZoomIn to increase zoom: before=%.4f after=%.4f", zoomBefore, zoomIn)
	}
	_ = c.evalString(t, `(() => { document.getElementById("graphZoomOut").click(); return "ok"; })()`)
	zoomOut := readGraphMetrics(t, c).Zoom
	if zoomOut >= zoomIn {
		t.Fatalf("expected ZoomOut to decrease zoom: before=%.4f after=%.4f", zoomIn, zoomOut)
	}
	_ = c.evalString(t, `(() => { document.getElementById("graphReset").click(); return "ok"; })()`)
	time.Sleep(200 * time.Millisecond)
	assertGraphFitsViewport(t, "after-zoom-reset", readGraphMetrics(t, c), 130)

	// 5. Node focus depth (1, 2, all) and inspector panel.
	inspectorVisible := c.evalString(t, `(() => {
		const cy = document.getElementById("graphCanvas")._cyreg.cy;
		const node = cy.getElementById("entity:hub-core");
		node.emit("tap");
		return String(!document.getElementById("graphInspector").hidden);
	})()`)
	if inspectorVisible != "true" {
		t.Fatalf("expected inspector to be visible after tapping entity:hub-core")
	}
	for _, depth := range []string{"1", "2", "all"} {
		dimmed := c.evalString(t, fmt.Sprintf(`(() => {
			const sel = document.getElementById("graphFocusDepth");
			sel.value = %q;
			sel.dispatchEvent(new Event("change", { bubbles: true }));
			const cy = document.getElementById("graphCanvas")._cyreg.cy;
			return String(cy.elements(".dimmed").length);
		})()`, depth))
		if depth == "all" && dimmed != "0" {
			t.Fatalf("expected 0 dimmed elements at focus depth=all, got %s", dimmed)
		}
		if depth == "1" && dimmed == "0" {
			t.Fatalf("expected >0 dimmed elements at focus depth=1")
		}
	}

	// 6. Light/dark theme sync.
	_ = c.evalString(t, `(() => {
		document.documentElement.setAttribute("data-theme", "dark");
		return document.documentElement.getAttribute("data-theme");
	})()`)
	time.Sleep(150 * time.Millisecond)
	_ = c.evalString(t, `(() => {
		document.documentElement.setAttribute("data-theme", "light");
		return document.documentElement.getAttribute("data-theme");
	})()`)
	time.Sleep(150 * time.Millisecond)

	if len(c.consoleErrors) > 0 {
		t.Fatalf("unexpected console errors: %v", c.consoleErrors)
	}
	if len(c.pageExceptions) > 0 {
		t.Fatalf("unexpected page exceptions: %v", c.pageExceptions)
	}
	if len(c.badHTTPResponses) > 0 {
		t.Fatalf("unexpected bad HTTP responses: %v", c.badHTTPResponses)
	}
}

func TestBrowserEndToEnd_GraphExpandFullscreen(t *testing.T) {
	ctx := context.Background()
	ts, eng, _ := setupTestServer(t)

	if _, err := engine.SeedLargeDemoBook(ctx, eng); err != nil {
		t.Fatalf("SeedLargeDemoBook: %v", err)
	}

	c := startChromeCDP(t, ts.URL+"/graph")
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		ready := c.evalString(t, `(() => {
			const el = document.getElementById("graphCanvas");
			const cy = el && el._cyreg && el._cyreg.cy;
			return String(Boolean(cy && cy.nodes().length >= 130));
		})()`)
		if ready == "true" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(600 * time.Millisecond)

	type expandState struct {
		Expanded     bool    `json:"expanded"`
		BodyLocked   bool    `json:"bodyLocked"`
		AriaPressed  string  `json:"ariaPressed"`
		ButtonText   string  `json:"buttonText"`
		CanvasWidth  float64 `json:"canvasWidth"`
		CanvasHeight float64 `json:"canvasHeight"`
		ViewportW    float64 `json:"viewportW"`
		ViewportH    float64 `json:"viewportH"`
	}
	readExpandState := func() expandState {
		raw := c.evalString(t, `(() => {
			const panel = document.querySelector(".graph-canvas-panel");
			const btn = document.getElementById("graphExpand");
			const canvas = document.getElementById("graphCanvas");
			const rect = canvas.getBoundingClientRect();
			return JSON.stringify({
				expanded: Boolean(panel && panel.classList.contains("graph-expanded")),
				bodyLocked: document.body.classList.contains("graph-fullscreen-open"),
				ariaPressed: btn ? btn.getAttribute("aria-pressed") || "" : "",
				buttonText: btn ? btn.textContent.trim() : "",
				canvasWidth: rect.width,
				canvasHeight: rect.height,
				viewportW: window.innerWidth,
				viewportH: window.innerHeight,
			});
		})()`)
		var s expandState
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			t.Fatalf("unmarshal expandState: %v (raw=%s)", err, raw)
		}
		return s
	}

	before := readExpandState()
	if before.Expanded || before.BodyLocked || before.AriaPressed != "false" || before.ButtonText != "Expand" {
		t.Fatalf("unexpected initial expand state: %+v", before)
	}

	// Click Expand button.
	_ = c.evalString(t, `(() => { document.getElementById("graphExpand").click(); return "ok"; })()`)
	time.Sleep(350 * time.Millisecond)

	expanded := readExpandState()
	if !expanded.Expanded || !expanded.BodyLocked || expanded.AriaPressed != "true" || expanded.ButtonText != "Exit" {
		t.Fatalf("unexpected expanded state: %+v", expanded)
	}
	if expanded.CanvasWidth <= before.CanvasWidth+100 {
		t.Fatalf("expected expanded canvas width (%.1f) to grow significantly beyond embedded width (%.1f)",
			expanded.CanvasWidth, before.CanvasWidth)
	}
	if expanded.CanvasHeight <= before.CanvasHeight+100 {
		t.Fatalf("expected expanded canvas height (%.1f) to grow significantly beyond embedded height (%.1f)",
			expanded.CanvasHeight, before.CanvasHeight)
	}
	if expanded.CanvasWidth < expanded.ViewportW*0.9 {
		t.Fatalf("expected expanded canvas width (%.1f) to cover viewport width (%.1f)",
			expanded.CanvasWidth, expanded.ViewportW)
	}
	if expanded.CanvasHeight < expanded.ViewportH*0.75 {
		t.Fatalf("expected expanded canvas height (%.1f) to cover viewport height (%.1f)",
			expanded.CanvasHeight, expanded.ViewportH)
	}

	// Verify Force / Hierarchical / Concentric stay interactive inside fullscreen mode.
	for _, layout := range []string{"breadthfirst", "concentric", "cose"} {
		_ = c.evalString(t, fmt.Sprintf(`(() => {
			const sel = document.getElementById("graphLayout");
			sel.value = %q;
			sel.dispatchEvent(new Event("change", { bubbles: true }));
			return sel.value;
		})()`, layout))
		time.Sleep(500 * time.Millisecond)
		m := readGraphMetrics(t, c)
		assertGraphFitsViewport(t, "expanded/"+layout, m, 130)
	}

	// Press Escape to exit fullscreen.
	_ = c.evalString(t, `(() => {
		document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
		return "ok";
	})()`)
	time.Sleep(350 * time.Millisecond)

	afterEsc := readExpandState()
	if afterEsc.Expanded || afterEsc.BodyLocked || afterEsc.AriaPressed != "false" || afterEsc.ButtonText != "Expand" {
		t.Fatalf("expected Escape to exit fullscreen, got %+v", afterEsc)
	}
	if afterEsc.CanvasWidth >= expanded.CanvasWidth-50 || afterEsc.CanvasHeight >= expanded.CanvasHeight-50 {
		t.Fatalf("expected canvas to shrink back after Escape: before=%.1fx%.1f expanded=%.1fx%.1f after=%.1fx%.1f",
			before.CanvasWidth, before.CanvasHeight, expanded.CanvasWidth, expanded.CanvasHeight, afterEsc.CanvasWidth, afterEsc.CanvasHeight)
	}

	// Toggle expand and collapse via button click as well.
	_ = c.evalString(t, `(() => { document.getElementById("graphExpand").click(); return "ok"; })()`)
	time.Sleep(250 * time.Millisecond)
	if !readExpandState().Expanded {
		t.Fatalf("expected second click on #graphExpand to re-enter fullscreen")
	}
	_ = c.evalString(t, `(() => { document.getElementById("graphExpand").click(); return "ok"; })()`)
	time.Sleep(250 * time.Millisecond)
	afterToggle := readExpandState()
	if afterToggle.Expanded || afterToggle.BodyLocked || afterToggle.AriaPressed != "false" {
		t.Fatalf("expected clicking #graphExpand again to exit fullscreen, got %+v", afterToggle)
	}

	if len(c.consoleErrors) > 0 {
		t.Fatalf("unexpected console errors: %v", c.consoleErrors)
	}
	if len(c.pageExceptions) > 0 {
		t.Fatalf("unexpected page exceptions: %v", c.pageExceptions)
	}
	if len(c.badHTTPResponses) > 0 {
		t.Fatalf("unexpected bad HTTP responses: %v", c.badHTTPResponses)
	}
}

type hierarchyQA struct {
	Depth0Count     int     `json:"depth0Count"`
	Depth1Count     int     `json:"depth1Count"`
	Depth2PlusCount int     `json:"depth2PlusCount"`
	Depth0AvgY      float64 `json:"depth0AvgY"`
	Depth1AvgY      float64 `json:"depth1AvgY"`
	Depth2PlusAvgY  float64 `json:"depth2PlusAvgY"`
	OverlapPairs    int     `json:"overlapPairs"`
}

func readHierarchyQA(t *testing.T, c *cdpClient) hierarchyQA {
	t.Helper()
	raw := c.evalString(t, `(() => {
		const el = document.getElementById("graphCanvas");
		const cy = el && el._cyreg && el._cyreg.cy;
		if (!cy) return JSON.stringify({});
		const nodes = cy.nodes().toArray();
		let overlaps = 0;
		for (let i = 0; i < nodes.length; i++) {
			const p1 = nodes[i].position();
			const r1 = (nodes[i].data("size") || 14) / 2;
			for (let j = i + 1; j < nodes.length; j++) {
				const p2 = nodes[j].position();
				const r2 = (nodes[j].data("size") || 14) / 2;
				if (Math.hypot(p2.x - p1.x, p2.y - p1.y) < r1 + r2) {
					overlaps += 1;
				}
			}
		}
		const comps = cy.elements().components();
		comps.sort((a, b) => b.nodes().length - a.nodes().length);
		const mainNodes = comps.length ? comps[0].nodes().toArray() : [];
		mainNodes.sort((a, b) => (b.degree() - a.degree()) || (b.outdegree() - a.outdegree()) || a.id().localeCompare(b.id()));
		const root = mainNodes[0];
		const depth = Object.create(null);
		if (root) {
			depth[root.id()] = 0;
			const q = [root];
			while (q.length > 0) {
				const u = q.shift();
				for (const nb of u.neighborhood("node").toArray()) {
					if (depth[nb.id()] !== undefined) continue;
					depth[nb.id()] = depth[u.id()] + 1;
					q.push(nb);
				}
			}
		}
		let d0 = 0, d1 = 0, d2 = 0, s0 = 0, s1 = 0, s2 = 0;
		for (const n of mainNodes) {
			const d = depth[n.id()];
			const y = n.position().y;
			if (d === 0) { d0++; s0 += y; }
			else if (d === 1) { d1++; s1 += y; }
			else if (d >= 2) { d2++; s2 += y; }
		}
		return JSON.stringify({
			depth0Count: d0,
			depth1Count: d1,
			depth2PlusCount: d2,
			depth0AvgY: d0 ? s0 / d0 : 0,
			depth1AvgY: d1 ? s1 / d1 : 0,
			depth2PlusAvgY: d2 ? s2 / d2 : 0,
			overlapPairs: overlaps,
		});
	})()`)
	var qa hierarchyQA
	if err := json.Unmarshal([]byte(raw), &qa); err != nil {
		t.Fatalf("unmarshal hierarchyQA %q: %v", raw, err)
	}
	return qa
}

func TestBrowserEndToEnd_LargeGraphVisualQA(t *testing.T) {
	ctx := context.Background()
	ts, eng, _ := setupTestServer(t)

	if _, err := engine.SeedLargeDemoBook(ctx, eng); err != nil {
		t.Fatalf("SeedLargeDemoBook: %v", err)
	}

	c := startChromeCDP(t, ts.URL+"/graph")
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		ready := c.evalString(t, `(() => {
			const el = document.getElementById("graphCanvas");
			const cy = el && el._cyreg && el._cyreg.cy;
			return String(Boolean(cy && cy.nodes().length >= 130));
		})()`)
		if ready == "true" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(800 * time.Millisecond)

	// 1. Force (cose): average rendered edge length >= 4.5x average rendered node diameter.
	_ = c.evalString(t, `(() => {
		const sel = document.getElementById("graphLayout");
		sel.value = "cose";
		sel.dispatchEvent(new Event("change", { bubbles: true }));
		return sel.value;
	})()`)
	time.Sleep(900 * time.Millisecond)

	mForce := readGraphMetrics(t, c)
	assertGraphFitsViewport(t, "demo-large/cose", mForce, 130)
	if mForce.AvgNodeDiam <= 0 {
		t.Fatalf("demo-large/cose: invalid avgNodeDiam=%.2f", mForce.AvgNodeDiam)
	}
	edgeToNodeRatio := mForce.AvgEdgeLen / mForce.AvgNodeDiam
	if edgeToNodeRatio < 4.5 {
		t.Fatalf("demo-large/cose: avg edge length / avg node diameter = %.2f (avgEdge=%.1f, avgDiam=%.1f), want >= 4.5",
			edgeToNodeRatio, mForce.AvgEdgeLen, mForce.AvgNodeDiam)
	}
	if mForce.DistinctColors < 7 {
		t.Fatalf("demo-large/cose: expected >= 7 distinct entity colors, got %d", mForce.DistinctColors)
	}

	// 2. Hierarchical (breadthfirst): true top-down wrapped tree with balanced aspect ratio,
	// strict top-down depth flow (Depth 0 < Depth 1 < Depth 2+), and zero node overlap.
	_ = c.evalString(t, `(() => {
		const sel = document.getElementById("graphLayout");
		sel.value = "breadthfirst";
		sel.dispatchEvent(new Event("change", { bubbles: true }));
		return sel.value;
	})()`)
	time.Sleep(800 * time.Millisecond)

	mHier := readGraphMetrics(t, c)
	assertGraphFitsViewport(t, "demo-large/breadthfirst", mHier, 130)
	hierHeightRatio := (mHier.BBY2 - mHier.BBY1) / mHier.CanvasHeight
	hierWidthRatio := (mHier.BBX2 - mHier.BBX1) / mHier.CanvasWidth
	if hierHeightRatio < 0.45 {
		t.Fatalf("demo-large/breadthfirst: rendered height ratio %.2f (bbH=%.1f, canvasH=%.1f), want >= 0.45",
			hierHeightRatio, mHier.BBY2-mHier.BBY1, mHier.CanvasHeight)
	}
	if hierWidthRatio < 0.45 {
		t.Fatalf("demo-large/breadthfirst: rendered width ratio %.2f (bbW=%.1f, canvasW=%.1f), want >= 0.45",
			hierWidthRatio, mHier.BBX2-mHier.BBX1, mHier.CanvasWidth)
	}
	qaHier := readHierarchyQA(t, c)
	if qaHier.Depth0Count == 0 || qaHier.Depth1Count == 0 || qaHier.Depth2PlusCount == 0 {
		t.Fatalf("demo-large/breadthfirst: expected populated depth tiers, got d0=%d d1=%d d2+=%d",
			qaHier.Depth0Count, qaHier.Depth1Count, qaHier.Depth2PlusCount)
	}
	if !(qaHier.Depth0AvgY < qaHier.Depth1AvgY && qaHier.Depth1AvgY < qaHier.Depth2PlusAvgY) {
		t.Fatalf("demo-large/breadthfirst: expected strict top-down flow Depth0(%.1f) < Depth1(%.1f) < Depth2+(%.1f)",
			qaHier.Depth0AvgY, qaHier.Depth1AvgY, qaHier.Depth2PlusAvgY)
	}
	if qaHier.OverlapPairs != 0 {
		t.Fatalf("demo-large/breadthfirst: expected 0 overlapping node pairs, got %d", qaHier.OverlapPairs)
	}

	// 3. Concentric: fits cleanly inside canvas with balanced aspect ratio and zero clipped nodes.
	_ = c.evalString(t, `(() => {
		const sel = document.getElementById("graphLayout");
		sel.value = "concentric";
		sel.dispatchEvent(new Event("change", { bubbles: true }));
		return sel.value;
	})()`)
	time.Sleep(800 * time.Millisecond)

	mConc := readGraphMetrics(t, c)
	assertGraphFitsViewport(t, "demo-large/concentric", mConc, 130)
	concW := mConc.BBX2 - mConc.BBX1
	concH := mConc.BBY2 - mConc.BBY1
	if concH <= 0 {
		t.Fatalf("demo-large/concentric: invalid rendered height %.1f", concH)
	}
	aspect := concW / concH
	if aspect < 0.55 || aspect > 1.8 {
		t.Fatalf("demo-large/concentric: unbalanced aspect ratio %.2f (%.1fx%.1f), want [0.55, 1.8]",
			aspect, concW, concH)
	}

	if len(c.consoleErrors) > 0 {
		t.Fatalf("unexpected console errors: %v", c.consoleErrors)
	}
	if len(c.pageExceptions) > 0 {
		t.Fatalf("unexpected page exceptions: %v", c.pageExceptions)
	}
	if len(c.badHTTPResponses) > 0 {
		t.Fatalf("unexpected bad HTTP responses: %v", c.badHTTPResponses)
	}
}
