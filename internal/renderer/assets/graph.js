(() => {
  "use strict";

  const dataEl = document.getElementById("graphData");
  const container = document.getElementById("graphCanvas");
  if (!dataEl || !container || typeof window.cytoscape !== "function") return;

  let payload;
  try {
    payload = JSON.parse(dataEl.textContent || "{}");
  } catch {
    return;
  }

  const rawNodes = Array.isArray(payload.nodes) ? payload.nodes : [];
  const rawEdges = Array.isArray(payload.edges) ? payload.edges : [];
  if (rawNodes.length === 0) return;

  const legendEl = document.getElementById("graphLegend");
  const tooltipEl = document.getElementById("graphTooltip");
  const inspectorEl = document.getElementById("graphInspector");
  const showChaptersEl = document.getElementById("graphShowChapters");
  const hideOrphansEl = document.getElementById("graphHideOrphans");
  const layoutEl = document.getElementById("graphLayout");
  const focusDepthEl = document.getElementById("graphFocusDepth");
  const zoomInBtn = document.getElementById("graphZoomIn");
  const zoomOutBtn = document.getElementById("graphZoomOut");
  const resetBtn = document.getElementById("graphReset");
  const expandBtn = document.getElementById("graphExpand");
  const panelEl = container.closest(".graph-canvas-panel");
  const searchInput = document.querySelector('#graphFilterForm input[name="q"]');

  const PALETTE_LIGHT = ["#2563eb", "#059669", "#dc2626", "#d97706", "#7c3aed", "#0891b2", "#db2777"];
  const PALETTE_DARK = ["#60a5fa", "#34d399", "#f87171", "#fbbf24", "#a78bfa", "#22d3ee", "#f472b6"];

  const TYPE_COLORS_LIGHT = Object.assign(Object.create(null), {
    system: "#2563eb",
    organization: "#059669",
    regulator: "#dc2626",
    project: "#d97706",
    decision: "#7c3aed",
    technology: "#0891b2",
    person: "#db2777",
  });

  const TYPE_COLORS_DARK = Object.assign(Object.create(null), {
    system: "#60a5fa",
    organization: "#34d399",
    regulator: "#f87171",
    project: "#fbbf24",
    decision: "#a78bfa",
    technology: "#22d3ee",
    person: "#f472b6",
  });

  const SHAPE_MAP = Object.assign(Object.create(null), {
    regulator: "hexagon",
    decision: "diamond",
    system: "round-rectangle",
    technology: "round-rectangle",
    service: "round-rectangle",
    platform: "round-rectangle",
    project: "barrel",
    initiative: "barrel",
    product: "barrel",
    chapter: "rectangle",
  });

  function isDark() {
    const t = document.documentElement.getAttribute("data-theme");
    if (t === "dark") return true;
    if (t === "light") return false;
    return Boolean(window.matchMedia) && window.matchMedia("(prefers-color-scheme: dark)").matches;
  }

  function themeColors() {
    const cs = getComputedStyle(document.documentElement);
    const dark = isDark();
    return {
      bg: cs.getPropertyValue("--bg-surface").trim() || (dark ? "#161615" : "#ffffff"),
      text: cs.getPropertyValue("--text-primary").trim() || (dark ? "#f3f2ee" : "#141413"),
      muted: cs.getPropertyValue("--text-muted").trim() || (dark ? "#a8a69e" : "#5d5c56"),
      edge: dark ? "#8c8980" : "#807b6f",
      chapterFill: dark ? "#7a776d" : "#8c8779",
      palette: dark ? PALETTE_DARK : PALETTE_LIGHT,
      typeColors: dark ? TYPE_COLORS_DARK : TYPE_COLORS_LIGHT,
      dark,
    };
  }

  const typeIndex = Object.create(null);
  const typeList = [];
  for (const n of rawNodes) {
    const t = n.entity_type || n.node_kind || "entity";
    if (!(t in typeIndex)) {
      typeIndex[t] = typeList.length;
      typeList.push(t);
    }
  }

  function nodeShape(kind, type) {
    if (kind === "chapter") return "rectangle";
    return SHAPE_MAP[String(type || "").toLowerCase()] || "ellipse";
  }

  function buildTypeColorMap(colors) {
    const map = Object.create(null);
    const used = new Set();
    for (const t of typeList) {
      const key = String(t || "").toLowerCase();
      if (colors.typeColors[key]) {
        map[t] = colors.typeColors[key];
        used.add(colors.typeColors[key]);
      }
    }
    const remaining = colors.palette.filter((c) => !used.has(c));
    let remIdx = 0;
    for (const t of typeList) {
      if (t in map) continue;
      if (remIdx < remaining.length) {
        map[t] = remaining[remIdx++];
      } else {
        map[t] = colors.palette[(typeIndex[t] || 0) % colors.palette.length];
      }
    }
    return map;
  }

  function nodeColor(kind, type, colors, colorMap) {
    if (kind === "chapter") return colors.chapterFill;
    if (colorMap && colorMap[type]) return colorMap[type];
    const key = String(type || "").toLowerCase();
    if (colors.typeColors[key]) return colors.typeColors[key];
    return colors.palette[(typeIndex[type] || 0) % colors.palette.length];
  }

  const nodeMap = Object.create(null);
  const allNodes = rawNodes.map((n) => {
    const kind = n.node_kind || "entity";
    const type = n.entity_type || kind;
    const item = {
      id: n.id,
      label: n.label || n.id,
      type,
      kind,
      shape: nodeShape(kind, type),
      slug: n.primary_chapter_slug || "",
      summary: n.summary || "",
      aliases: Array.isArray(n.aliases) ? n.aliases : [],
    };
    nodeMap[item.id] = item;
    return item;
  });

  const allEdges = [];
  for (let i = 0; i < rawEdges.length; i++) {
    const e = rawEdges[i];
    if (!nodeMap[e.from_id] || !nodeMap[e.to_id] || e.from_id === e.to_id) continue;
    allEdges.push({
      source: e.from_id,
      target: e.to_id,
      relation: e.relation_type || "",
      sourceSlug: e.source_slug || "",
      note: e.note || "",
    });
  }

  const urlParams = new URLSearchParams(window.location.search);
  const validLayouts = new Set(["cose", "breadthfirst", "concentric"]);
  const initialLayoutParam = urlParams.get("layout");
  if (layoutEl && initialLayoutParam && validLayouts.has(initialLayoutParam)) {
    layoutEl.value = initialLayoutParam;
  }

  const hasEntities = allNodes.some((n) => n.kind === "entity");
  let showChapters = !hasEntities || urlParams.get("chapters") === "1" || urlParams.get("chapters") === "true";
  let hideOrphans = urlParams.get("hide_orphans") === "1" || urlParams.get("hide_orphans") === "true";
  let selectedId = null;
  let activeLayout = null;

  if (showChaptersEl) {
    showChaptersEl.checked = showChapters;
    if (!hasEntities) showChaptersEl.disabled = true;
  }
  if (hideOrphansEl) {
    hideOrphansEl.checked = hideOrphans;
  }

  function buildElements() {
    const colors = themeColors();
    const colorMap = buildTypeColorMap(colors);
    const visibleNodes = allNodes.filter((n) => showChapters || n.kind === "entity");
    const visibleSet = new Set(visibleNodes.map((n) => n.id));
    const visibleEdges = allEdges.filter((e) => visibleSet.has(e.source) && visibleSet.has(e.target));

    const deg = Object.create(null);
    for (const e of visibleEdges) {
      deg[e.source] = (deg[e.source] || 0) + 1;
      deg[e.target] = (deg[e.target] || 0) + 1;
    }

    const finalNodes = hideOrphans ? visibleNodes.filter((n) => (deg[n.id] || 0) > 0) : visibleNodes;
    const finalSet = new Set(finalNodes.map((n) => n.id));
    const finalEdges = visibleEdges.filter((e) => finalSet.has(e.source) && finalSet.has(e.target));

    const elements = [];
    for (const n of finalNodes) {
      const size = Math.min(26, 10 + Math.sqrt(deg[n.id] || 0) * 3.2);
      elements.push({
        data: {
          id: n.id,
          label: n.label,
          type: n.type,
          kind: n.kind,
          shape: n.shape,
          color: nodeColor(n.kind, n.type, colors, colorMap),
          size,
        },
      });
    }
    for (const e of finalEdges) {
      elements.push({
        data: {
          source: e.source,
          target: e.target,
          relation: e.relation,
        },
      });
    }
    return { elements, finalNodes };
  }

  function buildStyle() {
    const c = themeColors();
    return [
      {
        selector: "node",
        style: {
          shape: "data(shape)",
          "background-color": "data(color)",
          width: "data(size)",
          height: "data(size)",
          label: "",
          color: c.text,
          "font-size": 11,
          "font-family": "system-ui, -apple-system, sans-serif",
          "text-valign": "bottom",
          "text-margin-y": 5,
          "text-wrap": "ellipsis",
          "text-max-width": "105px",
          "text-background-color": c.bg,
          "text-background-opacity": 0.65,
          "text-background-padding": "1px",
          "text-background-shape": "roundrectangle",
          "border-width": 1,
          "border-color": c.bg,
        },
      },
      {
        selector: "node.show-label, node.hub-label, node.focused-node, node.hover-node, node.search-hit, node.hover-neighbor-label, node.focus-neighbor-label",
        style: {
          label: "data(label)",
        },
      },
      {
        selector: "node.hub-label",
        style: {
          "font-size": 12,
          "font-weight": 600,
          "z-index": 10,
        },
      },
      {
        selector: "edge",
        style: {
          width: 1.5,
          opacity: c.dark ? 0.74 : 0.78,
          "line-color": c.edge,
          "target-arrow-color": c.edge,
          "target-arrow-shape": "triangle",
          "arrow-scale": 0.85,
          "curve-style": "bezier",
          "font-size": 9,
          color: c.muted,
          "text-background-color": c.bg,
          "text-background-opacity": 0.78,
          "text-background-padding": "2px",
          "text-rotation": "autorotate",
        },
      },
      {
        selector: "edge.show-label, edge.focused-edge, edge.hover-edge",
        style: { label: "data(relation)" },
      },
      {
        selector: "edge.focused-edge, edge.hover-edge",
        style: {
          width: 2.4,
          opacity: 1,
          "line-color": c.text,
          "target-arrow-color": c.text,
          color: c.text,
          "z-index": 20,
        },
      },
      {
        selector: "node.focused-node, node.hover-node",
        style: {
          "border-width": 3,
          "border-color": c.text,
          "z-index": 20,
        },
      },
      {
        selector: "node.search-hit",
        style: {
          "border-width": 3,
          "border-color": c.palette[0],
        },
      },
      {
        selector: ".hover-dimmed",
        style: { opacity: 0.24 },
      },
      {
        selector: ".dimmed",
        style: { opacity: 0.16 },
      },
    ];
  }

  function buildConcentricLevels() {
    const nodes = cy.nodes().toArray();
    nodes.sort((a, b) => {
      const diff = b.degree() - a.degree();
      if (diff !== 0) return diff;
      return a.id().localeCompare(b.id());
    });
    const ringById = Object.create(null);
    let ring = 0;
    let ringCount = 0;
    let ringCap = 1;
    for (const node of nodes) {
      ringById[node.id()] = ring;
      ringCount += 1;
      if (ringCount >= ringCap) {
        ring += 1;
        ringCount = 0;
        ringCap = ring * 8;
      }
    }
    const maxRing = ringCount === 0 && ring > 0 ? ring - 1 : ring;
    return { ringById, maxRing };
  }

  function selectHierarchyRoots() {
    const comps = cy.elements().components();
    const roots = [];
    for (const comp of comps) {
      const compNodes = comp.nodes().toArray();
      if (compNodes.length === 0) continue;
      compNodes.sort((a, b) => {
        const degDiff = b.degree() - a.degree();
        if (degDiff !== 0) return degDiff;
        const outDiff = b.outdegree() - a.outdegree();
        if (outDiff !== 0) return outDiff;
        return a.id().localeCompare(b.id());
      });
      roots.push(compNodes[0]);
    }
    return cy.collection(roots);
  }

  function updateLabelLOD() {
    const nodes = cy.nodes().toArray();
    const count = nodes.length;
    const z = cy.zoom();
    cy.batch(() => {
      cy.nodes().removeClass("show-label hub-label");
      if (count <= 35) {
        cy.nodes().addClass("show-label");
        return;
      }
      nodes.sort((a, b) => {
        const aEntity = a.data("kind") === "entity" ? 1 : 0;
        const bEntity = b.data("kind") === "entity" ? 1 : 0;
        if (aEntity !== bEntity) return bEntity - aEntity;
        const degDiff = b.degree() - a.degree();
        if (degDiff !== 0) return degDiff;
        return a.id().localeCompare(b.id());
      });
      const hubLimit = count > 100 ? 14 : 16;
      for (let i = 0; i < Math.min(hubLimit, nodes.length); i++) {
        if (nodes[i].degree() > 0) {
          nodes[i].addClass("hub-label");
        }
      }
      if (z >= 0.95) {
        cy.nodes().addClass("show-label");
      } else if (z >= 0.65) {
        for (let i = 0; i < Math.min(40, nodes.length); i++) {
          nodes[i].addClass("show-label");
        }
      }
    });
  }

  function seedForcePositions() {
    const nodes = cy.nodes().toArray();
    nodes.sort((a, b) => {
      const diff = b.degree() - a.degree();
      if (diff !== 0) return diff;
      return a.id().localeCompare(b.id());
    });
    const goldenAngle = Math.PI * (3 - Math.sqrt(5));
    const step = nodes.length > 80 ? 52 : 42;
    cy.batch(() => {
      for (let i = 0; i < nodes.length; i++) {
        const r = Math.sqrt(i + 1) * step;
        const theta = i * goldenAngle;
        nodes[i].position({
          x: Math.cos(theta) * r,
          y: Math.sin(theta) * r,
        });
      }
    });
  }

  function buildHierarchicalPositions() {
    const roots = selectHierarchyRoots().toArray();
    const comps = cy.elements().components();
    const rootByComp = new Map();
    for (const r of roots) {
      for (const comp of comps) {
        if (comp.nodes().contains(r)) {
          rootByComp.set(comp, r);
          break;
        }
      }
    }

    const mainComps = [];
    const orphanNodes = [];
    for (const comp of comps) {
      const compNodes = comp.nodes().toArray();
      if (compNodes.length === 0) continue;
      if (compNodes.length === 1) {
        orphanNodes.push(compNodes[0]);
      } else {
        mainComps.push({
          root: rootByComp.get(comp) || compNodes[0],
          size: compNodes.length,
        });
      }
    }
    mainComps.sort((a, b) => b.size - a.size || a.root.id().localeCompare(b.root.id()));
    orphanNodes.sort((a, b) => a.id().localeCompare(b.id()));

    const cellX = 56;
    const cellY = 56;
    const clusterGap = 52;
    const compGap = 96;
    const tierStep = 150;
    const positions = Object.create(null);

    function sortNodes(list) {
      list.sort((a, b) => {
        const degDiff = b.degree() - a.degree();
        if (degDiff !== 0) return degDiff;
        const outDiff = b.outdegree() - a.outdegree();
        if (outDiff !== 0) return outDiff;
        return a.id().localeCompare(b.id());
      });
      return list;
    }

    let cursorX = 0;
    let globalMaxY = 0;

    for (const item of mainComps) {
      const root = item.root;
      const visited = new Set([root.id()]);
      const depth = Object.create(null);
      const parentId = Object.create(null);
      const children = Object.create(null);
      depth[root.id()] = 0;
      parentId[root.id()] = null;
      children[root.id()] = [];

      const queue = [root];
      while (queue.length > 0) {
        const curr = queue.shift();
        const currId = curr.id();
        const outNeighbors = sortNodes(curr.outgoers("node").toArray());
        const inNeighbors = sortNodes(curr.incomers("node").toArray());
        for (const nb of outNeighbors.concat(inNeighbors)) {
          const nbId = nb.id();
          if (visited.has(nbId)) continue;
          visited.add(nbId);
          depth[nbId] = depth[currId] + 1;
          parentId[nbId] = currId;
          children[nbId] = [];
          children[currId].push(nb);
          queue.push(nb);
        }
      }

      const depth1Nodes = children[root.id()] || [];
      const branchHubs = [];
      const directLeaves = [];
      for (const n of depth1Nodes) {
        if ((children[n.id()] || []).length > 0) {
          branchHubs.push(n);
        } else {
          directLeaves.push(n);
        }
      }

      const directLeafRows = directLeaves.length === 0 ? 0 : directLeaves.length <= 6 ? 1 : Math.min(3, Math.ceil(directLeaves.length / 8));
      const directLeafCols = directLeafRows === 0 ? 0 : Math.ceil(directLeaves.length / directLeafRows);
      const depth1Y = tierStep;
      const depth2StartY = Math.max(tierStep * 2, depth1Y + Math.max(1, directLeafRows) * cellY + 56);

      const slots = [];
      for (const hub of branchHubs) {
        const descendants = [];
        const stack = [...(children[hub.id()] || [])];
        while (stack.length > 0) {
          const d = stack.shift();
          descendants.push(d);
          for (const ch of children[d.id()] || []) {
            stack.push(ch);
          }
        }
        descendants.sort((a, b) => {
          const dDiff = depth[a.id()] - depth[b.id()];
          if (dDiff !== 0) return dDiff;
          const pA = parentId[a.id()] || "";
          const pB = parentId[b.id()] || "";
          if (pA !== pB) return pA.localeCompare(pB);
          const degDiff = b.degree() - a.degree();
          if (degDiff !== 0) return degDiff;
          return a.id().localeCompare(b.id());
        });

        const cols = descendants.length <= 1 ? 1 : descendants.length <= 4 ? 2 : descendants.length <= 12 ? 3 : 4;
        const rows = Math.ceil(descendants.length / cols);
        const gridW = Math.max(0, (cols - 1) * cellX);
        slots.push({
          kind: "branch",
          hub,
          descendants,
          cols,
          rows,
          width: Math.max(cellX, gridW) + clusterGap,
        });
      }

      if (directLeaves.length > 0) {
        const gridW = Math.max(0, (directLeafCols - 1) * cellX);
        slots.push({
          kind: "leaves",
          leaves: directLeaves,
          cols: directLeafCols,
          rows: directLeafRows,
          width: Math.max(cellX, gridW) + clusterGap,
        });
      }

      let compWidth = 0;
      for (const s of slots) compWidth += s.width;
      if (compWidth === 0) compWidth = cellX;

      const rootX = cursorX + compWidth / 2;
      positions[root.id()] = { x: rootX, y: 0 };

      let slotX = cursorX;
      for (const s of slots) {
        const centerX = slotX + s.width / 2;
        if (s.kind === "branch") {
          positions[s.hub.id()] = { x: centerX, y: depth1Y };
          if (depth1Y > globalMaxY) globalMaxY = depth1Y;
          for (let i = 0; i < s.descendants.length; i++) {
            const col = i % s.cols;
            const row = Math.floor(i / s.cols);
            const rowLen = row === s.rows - 1 && s.descendants.length % s.cols !== 0 ? s.descendants.length % s.cols : s.cols;
            const x = centerX + (col - (rowLen - 1) / 2) * cellX;
            const y = depth2StartY + row * cellY;
            positions[s.descendants[i].id()] = { x, y };
            if (y > globalMaxY) globalMaxY = y;
          }
        } else {
          for (let i = 0; i < s.leaves.length; i++) {
            const col = i % s.cols;
            const row = Math.floor(i / s.cols);
            const rowLen = row === s.rows - 1 && s.leaves.length % s.cols !== 0 ? s.leaves.length % s.cols : s.cols;
            const x = centerX + (col - (rowLen - 1) / 2) * cellX;
            const y = depth1Y + row * cellY;
            positions[s.leaves[i].id()] = { x, y };
            if (y > globalMaxY) globalMaxY = y;
          }
        }
        slotX += s.width;
      }

      cursorX += compWidth + compGap;
    }

    if (orphanNodes.length > 0) {
      const cols = Math.max(4, Math.ceil(Math.sqrt(orphanNodes.length)));
      const rows = Math.ceil(orphanNodes.length / cols);
      const totalMainW = cursorX > 0 ? cursorX - compGap : cols * cellX;
      const centerX = totalMainW / 2;
      const startY = mainComps.length > 0 ? globalMaxY + 88 : 0;
      for (let i = 0; i < orphanNodes.length; i++) {
        const col = i % cols;
        const row = Math.floor(i / cols);
        const rowLen = row === rows - 1 && orphanNodes.length % cols !== 0 ? orphanNodes.length % cols : cols;
        positions[orphanNodes[i].id()] = {
          x: centerX + (col - (rowLen - 1) / 2) * cellX,
          y: startY + row * cellY,
        };
      }
    }

    return positions;
  }

  function layoutOptions(name) {
    const nodeCount = cy.nodes().length;
    const compact = nodeCount > 40;
    if (name === "breadthfirst") {
      const positions = buildHierarchicalPositions();
      return {
        name: "preset",
        positions: (node) => positions[node.id()] || { x: 0, y: 0 },
        padding: 36,
        fit: true,
        animate: true,
        animationDuration: 350,
      };
    }
    if (name === "concentric") {
      const { ringById, maxRing } = buildConcentricLevels();
      const spacing = nodeCount > 80 ? 52 : nodeCount > 35 ? 48 : 50;
      return {
        name: "concentric",
        padding: 32,
        minNodeSpacing: spacing,
        avoidOverlap: true,
        equidistant: false,
        nodeDimensionsIncludeLabels: !compact,
        concentric: (node) => maxRing - (ringById[node.id()] || 0),
        levelWidth: () => 1,
        animate: true,
        animationDuration: 350,
      };
    }
    return {
      name: "cose",
      padding: 36,
      animate: true,
      animationDuration: 350,
      nodeRepulsion: nodeCount > 100 ? 280000 : compact ? 120000 : 32000,
      componentSpacing: compact ? 140 : 160,
      nodeOverlap: compact ? 36 : 40,
      idealEdgeLength: nodeCount > 100 ? 210 : compact ? 150 : 140,
      edgeElasticity: 100,
      gravity: nodeCount > 100 ? 0.12 : compact ? 0.18 : 0.8,
      numIter: 1000,
      nodeDimensionsIncludeLabels: !compact,
      randomize: false,
    };
  }

  const cy = window.cytoscape({
    container,
    elements: [],
    style: buildStyle(),
    minZoom: 0.05,
    maxZoom: 3.5,
    wheelSensitivity: 0.25,
  });

  function renderLegend(nodes) {
    if (!legendEl) return;
    legendEl.textContent = "";
    const colors = themeColors();
    const colorMap = buildTypeColorMap(colors);
    const seen = new Set();
    for (const n of nodes) {
      if (seen.has(n.type)) continue;
      seen.add(n.type);
      const item = document.createElement("span");
      item.className = "graph-legend-item";
      const dot = document.createElement("span");
      dot.className = n.kind === "chapter" ? "graph-legend-dot graph-legend-dot--chapter" : "graph-legend-dot";
      dot.style.background = nodeColor(n.kind, n.type, colors, colorMap);
      const label = document.createElement("span");
      label.textContent = n.type;
      item.append(dot, label);
      legendEl.append(item);
    }
  }

  function applySearchHighlight() {
    cy.nodes().removeClass("search-hit");
    const q = searchInput ? searchInput.value.trim().toLowerCase() : "";
    if (!q) return;
    cy.nodes().forEach((n) => {
      const meta = nodeMap[n.id()];
      if (!meta) return;
      const hay = `${meta.id} ${meta.label} ${meta.aliases.join(" ")}`.toLowerCase();
      if (hay.includes(q)) n.addClass("search-hit");
    });
  }

  function clearHoverHighlight() {
    cy.elements().removeClass("hover-dimmed hover-node hover-edge hover-neighbor-label");
  }

  function applyHoverHighlight(target) {
    if (selectedId || !target || target.empty()) return;
    cy.batch(() => {
      cy.elements().removeClass("hover-dimmed hover-node hover-edge hover-neighbor-label");
      const hood = target.closedNeighborhood();
      cy.elements().difference(hood).addClass("hover-dimmed");
      hood.edges().addClass("hover-edge");
      hood.nodes().addClass("hover-neighbor-label");
      target.addClass("hover-node");
    });
  }

  function applyFocus(nodeId) {
    selectedId = nodeId || null;
    clearHoverHighlight();
    cy.elements().removeClass("dimmed focused-node focused-edge focus-neighbor-label");
    if (!selectedId) {
      if (inspectorEl) inspectorEl.hidden = true;
      return;
    }
    const target = cy.getElementById(selectedId);
    if (!target || target.empty()) {
      if (inspectorEl) inspectorEl.hidden = true;
      return;
    }

    const depth = focusDepthEl ? focusDepthEl.value : "1";
    if (depth !== "all") {
      let hood = target.closedNeighborhood();
      if (depth === "2") hood = hood.closedNeighborhood();
      cy.elements().difference(hood).addClass("dimmed");
      hood.edges().addClass("focused-edge");
      hood.nodes().addClass("focus-neighbor-label");
    } else {
      target.connectedEdges().addClass("focused-edge");
      target.closedNeighborhood().nodes().addClass("focus-neighbor-label");
    }
    target.addClass("focused-node");
    renderInspector(nodeMap[selectedId]);
  }

  function renderInspector(node) {
    if (!inspectorEl || !node) return;
    inspectorEl.textContent = "";

    const header = document.createElement("div");
    header.className = "graph-inspector-header";
    const titleRow = document.createElement("div");
    titleRow.className = "graph-inspector-title-row";
    const title = document.createElement("h3");
    title.className = "graph-inspector-title";
    title.textContent = node.label;
    const chip = document.createElement("span");
    chip.className = "provenance-chip";
    chip.textContent = node.type;
    titleRow.append(title, chip);

    const closeBtn = document.createElement("button");
    closeBtn.type = "button";
    closeBtn.className = "studio-btn graph-inspector-close";
    closeBtn.textContent = "×";
    closeBtn.setAttribute("aria-label", "Close inspector");
    closeBtn.addEventListener("click", () => applyFocus(null));
    header.append(titleRow, closeBtn);
    inspectorEl.append(header);

    if (node.summary) {
      const p = document.createElement("p");
      p.className = "graph-inspector-summary";
      p.textContent = node.summary;
      inspectorEl.append(p);
    }

    if (node.aliases.length > 0) {
      const meta = document.createElement("div");
      meta.className = "graph-inspector-meta";
      meta.textContent = `Aliases: ${node.aliases.join(", ")}`;
      inspectorEl.append(meta);
    }

    const rels = allEdges.filter((e) => e.source === node.id || e.target === node.id);
    const actionableRels = rels.filter((e) => {
      const otherId = e.source === node.id ? e.target : e.source;
      const other = nodeMap[otherId];
      if (!other) return false;
      const el = cy.getElementById(other.id);
      return (el && !el.empty()) || (other.kind === "chapter" && Boolean(other.slug));
    });
    if (actionableRels.length > 0) {
      const sec = document.createElement("div");
      sec.className = "graph-inspector-section";
      const lbl = document.createElement("div");
      lbl.className = "graph-inspector-label";
      lbl.textContent = "Relations";
      const ul = document.createElement("ul");
      ul.className = "graph-inspector-relations";
      for (const e of actionableRels) {
        const otherId = e.source === node.id ? e.target : e.source;
        const other = nodeMap[otherId];
        const li = document.createElement("li");
        const dir = e.source === node.id ? `→ ${e.relation} → ` : `← ${e.relation} ← `;
        li.append(document.createTextNode(dir));
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "graph-inspector-rel-btn";
        btn.textContent = other.label;
        btn.addEventListener("click", () => {
          const el = cy.getElementById(other.id);
          if (el && !el.empty()) {
            applyFocus(other.id);
            cy.animate({ center: { eles: el } }, { duration: 250 });
          } else if (other.kind === "chapter" && other.slug) {
            window.location.assign(`/chapters/${encodeURIComponent(other.slug)}`);
          }
        });
        li.append(btn);
        ul.append(li);
      }
      sec.append(lbl, ul);
      inspectorEl.append(sec);
    }

    const slugs = new Set();
    if (node.slug) slugs.add(node.slug);
    for (const e of rels) {
      if (e.sourceSlug) slugs.add(e.sourceSlug);
    }
    if (slugs.size > 0) {
      const sec = document.createElement("div");
      sec.className = "graph-inspector-section";
      const lbl = document.createElement("div");
      lbl.className = "graph-inspector-label";
      lbl.textContent = "Source Chapters";
      const links = document.createElement("div");
      links.className = "graph-inspector-links";
      for (const slug of slugs) {
        const a = document.createElement("a");
        a.className = "provenance-chip";
        a.href = `/chapters/${encodeURIComponent(slug)}`;
        a.textContent = slug;
        links.append(a);
      }
      sec.append(lbl, links);
      inspectorEl.append(sec);
    }
    inspectorEl.hidden = false;
  }

  function fitGraph(padding = 30) {
    cy.resize();
    if (cy.elements().length > 0) {
      cy.fit(undefined, padding);
    }
  }

  function stopActiveLayout() {
    if (activeLayout) {
      activeLayout.stop();
      activeLayout = null;
    }
  }

  function runLayout(name) {
    stopActiveLayout();
    if (name === "cose") {
      seedForcePositions();
    }
    const layout = cy.layout(layoutOptions(name));
    activeLayout = layout;
    layout.one("layoutstop", () => {
      if (activeLayout === layout) {
        activeLayout = null;
        fitGraph(30);
        updateLabelLOD();
      }
    });
    layout.run();
  }

  function rebuildGraph() {
    stopActiveLayout();
    const { elements, finalNodes } = buildElements();
    cy.elements().remove();
    cy.add(elements);
    renderLegend(finalNodes);
    applySearchHighlight();
    updateLabelLOD();
    const layoutName = layoutEl ? layoutEl.value : "cose";
    runLayout(layoutName);
    if (selectedId && !cy.getElementById(selectedId).empty()) {
      applyFocus(selectedId);
    } else {
      applyFocus(null);
    }
  }

  function syncTheme() {
    const colors = themeColors();
    const colorMap = buildTypeColorMap(colors);
    cy.nodes().forEach((n) => {
      n.data("color", nodeColor(n.data("kind"), n.data("type"), colors, colorMap));
    });
    cy.style(buildStyle()).update();
    const visibleNodes = cy.nodes().map((n) => nodeMap[n.id()]).filter(Boolean);
    renderLegend(visibleNodes);
  }

  cy.on("tap", "node", (evt) => applyFocus(evt.target.id()));
  cy.on("tap", (evt) => {
    if (evt.target === cy) applyFocus(null);
  });
  cy.on("zoom", () => {
    cy.edges().toggleClass("show-label", cy.zoom() >= 1.25);
    updateLabelLOD();
  });
  cy.on("mouseover", "node", (evt) => {
    applyHoverHighlight(evt.target);
    if (!tooltipEl) return;
    const n = nodeMap[evt.target.id()];
    if (!n) return;
    tooltipEl.textContent = `${n.label} (${n.type})`;
    const pos = evt.target.renderedPosition();
    tooltipEl.hidden = false;
    const maxLeft = Math.max(8, container.clientWidth - tooltipEl.offsetWidth - 8);
    const maxTop = Math.max(8, container.clientHeight - tooltipEl.offsetHeight - 8);
    tooltipEl.style.left = `${Math.min(maxLeft, Math.max(8, pos.x + 12))}px`;
    tooltipEl.style.top = `${Math.min(maxTop, Math.max(8, pos.y - 28))}px`;
  });
  cy.on("mouseout", "node", () => {
    clearHoverHighlight();
    if (tooltipEl) tooltipEl.hidden = true;
  });

  if (showChaptersEl) {
    showChaptersEl.addEventListener("change", () => {
      showChapters = showChaptersEl.checked;
      rebuildGraph();
    });
  }
  if (hideOrphansEl) {
    hideOrphansEl.addEventListener("change", () => {
      hideOrphans = hideOrphansEl.checked;
      rebuildGraph();
    });
  }
  if (layoutEl) {
    layoutEl.addEventListener("change", () => {
      runLayout(layoutEl.value);
    });
  }
  if (focusDepthEl) {
    focusDepthEl.addEventListener("change", () => {
      if (selectedId) applyFocus(selectedId);
    });
  }
  if (zoomInBtn) {
    zoomInBtn.addEventListener("click", () => cy.zoom({ level: cy.zoom() * 1.25, renderedPosition: { x: cy.width() / 2, y: cy.height() / 2 } }));
  }
  if (zoomOutBtn) {
    zoomOutBtn.addEventListener("click", () => cy.zoom({ level: cy.zoom() / 1.25, renderedPosition: { x: cy.width() / 2, y: cy.height() / 2 } }));
  }
  if (resetBtn) {
    resetBtn.addEventListener("click", () => {
      applyFocus(null);
      fitGraph(30);
    });
  }

  let isExpanded = false;
  function setExpanded(next) {
    isExpanded = Boolean(next);
    if (panelEl) {
      panelEl.classList.toggle("graph-expanded", isExpanded);
    }
    document.body.classList.toggle("graph-fullscreen-open", isExpanded);
    if (expandBtn) {
      expandBtn.setAttribute("aria-pressed", isExpanded ? "true" : "false");
      expandBtn.textContent = isExpanded ? "Exit" : "Expand";
      const label = isExpanded ? "Exit full screen" : "Expand graph to full screen";
      expandBtn.title = label;
      expandBtn.setAttribute("aria-label", label);
    }
    requestAnimationFrame(() => {
      cy.resize();
      if (cy.elements().length > 0) {
        cy.fit(undefined, 36);
      }
      updateLabelLOD();
    });
  }

  if (expandBtn) {
    expandBtn.addEventListener("click", () => {
      setExpanded(!isExpanded);
    });
  }

  document.addEventListener("keydown", (evt) => {
    if (evt.key !== "Escape") return;
    if (isExpanded) {
      evt.preventDefault();
      setExpanded(false);
      if (expandBtn) expandBtn.focus();
    } else if (selectedId) {
      applyFocus(null);
    }
  });

  new MutationObserver(syncTheme).observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
  if (window.matchMedia) {
    window.matchMedia("(prefers-color-scheme: dark)").addEventListener("change", syncTheme);
  }

  rebuildGraph();
})();
