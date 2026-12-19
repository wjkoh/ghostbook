(() => {
  "use strict";

  const dataEl = document.getElementById("graphData");
  const canvas = document.getElementById("graphCanvas");
  if (!dataEl || !canvas) return;

  let payload;
  try {
    payload = JSON.parse(dataEl.textContent || "{}");
  } catch {
    return;
  }

  const rawNodes = Array.isArray(payload.nodes) ? payload.nodes : [];
  const rawEdges = Array.isArray(payload.edges) ? payload.edges : [];
  if (rawNodes.length === 0) return;

  const ctx = canvas.getContext("2d");
  if (!ctx) return;

  const legendEl = document.getElementById("graphLegend");
  const tooltipEl = document.getElementById("graphTooltip");
  const inspectorEl = document.getElementById("graphInspector");
  const showChaptersToggle = document.getElementById("graphShowChapters");
  const zoomInBtn = document.getElementById("graphZoomIn");
  const zoomOutBtn = document.getElementById("graphZoomOut");
  const resetBtn = document.getElementById("graphReset");

  const PALETTE_LIGHT = [
    "#1d4ed8",
    "#046c4e",
    "#6d28d9",
    "#9a4708",
    "#b91c1c",
    "#0f766e",
    "#4338ca",
  ];
  const PALETTE_DARK = [
    "#60a5fa",
    "#34d399",
    "#a78bfa",
    "#fbbf24",
    "#f87171",
    "#2dd4bf",
    "#818cf8",
  ];

  const ALPHA_MIN = 0.01;
  const ALPHA_DECAY = 0.96;
  const MAX_DISPLACEMENT = 12;
  const MAX_POST_RELEASE_FRAMES = 240;

  function isDark() {
    const t = document.documentElement.getAttribute("data-theme");
    if (t === "dark") return true;
    if (t === "light") return false;
    return (
      Boolean(window.matchMedia) &&
      window.matchMedia("(prefers-color-scheme: dark)").matches
    );
  }

  function themeColors() {
    const cs = getComputedStyle(document.documentElement);
    const dark = isDark();
    return {
      bg: cs.getPropertyValue("--bg-surface").trim() || (dark ? "#161615" : "#ffffff"),
      text: cs.getPropertyValue("--text-primary").trim() || (dark ? "#f3f2ee" : "#141413"),
      muted: cs.getPropertyValue("--text-muted").trim() || (dark ? "#a8a69e" : "#5d5c56"),
      edge: cs.getPropertyValue("--border-subtle").trim() || (dark ? "#2e2d2a" : "#d8d5cc"),
      chapterFill: dark ? "#3f3e3a" : "#b8b4a8",
      chapterStroke: dark ? "#8c897f" : "#6f6c63",
      palette: dark ? PALETTE_DARK : PALETTE_LIGHT,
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

  function nodeColor(n, colors) {
    if (n.kind === "chapter") return colors.chapterFill;
    const idx = typeIndex[n.type] || 0;
    return colors.palette[idx % colors.palette.length];
  }

  const nodeMap = Object.create(null);
  const chapterBySlug = Object.create(null);
  const allNodes = rawNodes.map((n, i) => {
    const angle = (2 * Math.PI * i) / Math.max(rawNodes.length, 1);
    const radius = Math.min(180, 45 + rawNodes.length * 10);
    const item = {
      id: n.id,
      label: n.label || n.id,
      type: n.entity_type || n.node_kind || "entity",
      kind: n.node_kind || "entity",
      slug: n.primary_chapter_slug || "",
      summary: n.summary || "",
      aliases: Array.isArray(n.aliases) ? n.aliases : [],
      x: Math.cos(angle) * radius,
      y: Math.sin(angle) * radius,
      vx: 0,
      vy: 0,
      deg: 0,
    };
    nodeMap[item.id] = item;
    if (item.kind === "chapter" && item.slug) {
      chapterBySlug[item.slug] = item;
    }
    return item;
  });

  const allEdges = [];
  for (const e of rawEdges) {
    const a = nodeMap[e.from_id];
    const b = nodeMap[e.to_id];
    if (!a || !b || a === b) continue;
    allEdges.push({
      source: a,
      target: b,
      type: e.relation_type || "",
      origin: e.origin || "",
      sourceSlug: e.source_slug || "",
      sourceAnchor: e.source_anchor || "",
      note: e.note || "",
    });
  }

  const hasEntities = allNodes.some((n) => n.kind === "entity");
  let showChapters = !hasEntities;
  if (showChaptersToggle) {
    showChaptersToggle.checked = showChapters;
    if (!hasEntities) {
      showChaptersToggle.disabled = true;
    }
  }

  let activeNodes = [];
  let activeEdges = [];
  let activeAdj = Object.create(null);

  function rebuildActiveGraph() {
    const visibleSet = new Set();
    activeNodes = [];
    for (const n of allNodes) {
      n.deg = 0;
      if (showChapters || n.kind === "entity") {
        activeNodes.push(n);
        visibleSet.add(n.id);
      }
    }
    activeEdges = [];
    activeAdj = Object.create(null);
    for (const e of allEdges) {
      if (!visibleSet.has(e.source.id) || !visibleSet.has(e.target.id)) continue;
      activeEdges.push(e);
      e.source.deg++;
      e.target.deg++;
      if (!activeAdj[e.source.id]) activeAdj[e.source.id] = Object.create(null);
      if (!activeAdj[e.target.id]) activeAdj[e.target.id] = Object.create(null);
      activeAdj[e.source.id][e.target.id] = true;
      activeAdj[e.target.id][e.source.id] = true;
    }
    renderLegend();
  }

  function renderLegend() {
    if (!legendEl) return;
    const colors = themeColors();
    legendEl.textContent = "";
    const visibleTypes = new Set();
    for (const n of activeNodes) {
      visibleTypes.add(n.type);
    }
    for (const t of typeList) {
      if (!visibleTypes.has(t)) continue;
      const item = document.createElement("span");
      item.className = "graph-legend-item";
      const dot = document.createElement("span");
      const isChapter = t === "chapter";
      dot.className = isChapter
        ? "graph-legend-dot graph-legend-dot--chapter"
        : "graph-legend-dot";
      dot.style.backgroundColor = isChapter
        ? colors.chapterFill
        : colors.palette[(typeIndex[t] || 0) % colors.palette.length];
      item.appendChild(dot);
      item.appendChild(document.createTextNode(t));
      legendEl.appendChild(item);
    }
  }

  function nodeRadius(n) {
    if (n.kind === "chapter") {
      return 5.5 + Math.min(n.deg, 4) * 0.4;
    }
    return 8 + Math.min(n.deg, 6) * 1.1;
  }

  let width = 800;
  let height = 420;
  const cam = { x: 0, y: 0, scale: 1 };
  let hovered = null;
  let selected = null;
  let dragging = null;
  let panning = false;
  let dragMoved = false;
  let pointerStart = { x: 0, y: 0 };
  let camStart = { x: 0, y: 0 };
  let alpha = 1.0;
  let postReleaseFrames = 0;
  let rafId = 0;

  function resize() {
    const rect = canvas.parentElement.getBoundingClientRect();
    width = Math.max(280, Math.floor(rect.width));
    height = Math.max(300, Math.min(460, Math.floor(width * 0.48)));
    const dpr = window.devicePixelRatio || 1;
    canvas.width = Math.floor(width * dpr);
    canvas.height = Math.floor(height * dpr);
    canvas.style.width = `${width}px`;
    canvas.style.height = `${height}px`;
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    draw();
  }

  function stepSimulation() {
    const repulse = 11000;
    const springK = 0.02;
    const springLen = 165;
    const minDist = 105;
    const gravity = 0.008;
    const damping = 0.78;
    const forceScale = Math.max(alpha, 0.001);

    for (let i = 0; i < activeNodes.length; i++) {
      const a = activeNodes[i];
      for (let j = i + 1; j < activeNodes.length; j++) {
        const b = activeNodes[j];
        const dx = a.x - b.x;
        const dy = a.y - b.y;
        const d2 = dx * dx + dy * dy + 25;
        const dist = Math.sqrt(d2);
        let f = (repulse / d2) * forceScale;
        if (dist < minDist) {
          f += (minDist - dist) * 0.25 * forceScale;
        }
        const fx = (dx / dist) * f;
        const fy = (dy / dist) * f;
        a.vx += fx;
        a.vy += fy;
        b.vx -= fx;
        b.vy -= fy;
      }
      a.vx -= a.x * gravity * forceScale;
      a.vy -= a.y * gravity * forceScale;
    }

    for (const e of activeEdges) {
      const ex = e.target.x - e.source.x;
      const ey = e.target.y - e.source.y;
      const ed = Math.sqrt(ex * ex + ey * ey) || 1;
      const sf = (ed - springLen) * springK * forceScale;
      const sfx = (ex / ed) * sf;
      const sfy = (ey / ed) * sf;
      e.source.vx += sfx;
      e.source.vy += sfy;
      e.target.vx -= sfx;
      e.target.vy -= sfy;
    }

    for (const n of activeNodes) {
      if (n === dragging) {
        n.vx = 0;
        n.vy = 0;
        continue;
      }
      n.vx *= damping;
      n.vy *= damping;
      const speed = Math.hypot(n.vx, n.vy);
      if (speed > MAX_DISPLACEMENT) {
        const clamp = MAX_DISPLACEMENT / speed;
        n.vx *= clamp;
        n.vy *= clamp;
      }
      n.x += n.vx;
      n.y += n.vy;
    }

    if (!dragging) {
      alpha *= ALPHA_DECAY;
    }
  }

  function fitView() {
    if (activeNodes.length === 0) return;
    let minX = Number.POSITIVE_INFINITY;
    let maxX = Number.NEGATIVE_INFINITY;
    let minY = Number.POSITIVE_INFINITY;
    let maxY = Number.NEGATIVE_INFINITY;
    for (const n of activeNodes) {
      if (n.x < minX) minX = n.x;
      if (n.x > maxX) maxX = n.x;
      if (n.y < minY) minY = n.y;
      if (n.y > maxY) maxY = n.y;
    }
    const spanX = Math.max(120, maxX - minX + 120);
    const spanY = Math.max(120, maxY - minY + 100);
    cam.scale = Math.max(0.45, Math.min(1.25, Math.min(width / spanX, height / spanY)));
    cam.x = -(minX + maxX) / 2;
    cam.y = -(minY + maxY) / 2;
  }

  function toWorld(clientX, clientY) {
    const rect = canvas.getBoundingClientRect();
    const sx = clientX - rect.left;
    const sy = clientY - rect.top;
    return {
      x: (sx - width / 2) / cam.scale - cam.x,
      y: (sy - height / 2) / cam.scale - cam.y,
    };
  }

  function hitTest(wx, wy) {
    for (let i = activeNodes.length - 1; i >= 0; i--) {
      const n = activeNodes[i];
      const r = nodeRadius(n) + 5 / cam.scale;
      const dx = wx - n.x;
      const dy = wy - n.y;
      if (dx * dx + dy * dy <= r * r) return n;
    }
    return null;
  }

  function drawRoundedRect(x, y, w, h, radius) {
    const r = Math.min(radius, w / 2, h / 2);
    ctx.beginPath();
    ctx.moveTo(x + r, y);
    ctx.lineTo(x + w - r, y);
    ctx.quadraticCurveTo(x + w, y, x + w, y + r);
    ctx.lineTo(x + w, y + h - r);
    ctx.quadraticCurveTo(x + w, y + h, x + w - r, y + h);
    ctx.lineTo(x + r, y + h);
    ctx.quadraticCurveTo(x, y + h, x, y + h - r);
    ctx.lineTo(x, y + r);
    ctx.quadraticCurveTo(x, y, x + r, y);
    ctx.closePath();
  }

  function draw() {
    const colors = themeColors();
    ctx.save();
    ctx.clearRect(0, 0, width, height);
    ctx.fillStyle = colors.bg;
    ctx.fillRect(0, 0, width, height);

    ctx.translate(width / 2, height / 2);
    ctx.scale(cam.scale, cam.scale);
    ctx.translate(cam.x, cam.y);

    const focusNode = hovered || selected;
    const focusId = focusNode ? focusNode.id : null;

    for (const e of activeEdges) {
      const active = !focusId || e.source.id === focusId || e.target.id === focusId;
      ctx.beginPath();
      ctx.moveTo(e.source.x, e.source.y);
      ctx.lineTo(e.target.x, e.target.y);
      ctx.strokeStyle = active && focusId ? colors.text : colors.edge;
      ctx.globalAlpha = active ? (focusId ? 0.75 : 0.85) : 0.14;
      ctx.lineWidth = (active && focusId ? 1.8 : 1.1) / cam.scale;
      ctx.stroke();
    }

    const fontSize = Math.max(10, Math.round(11 / Math.sqrt(cam.scale)));
    ctx.font = `500 ${fontSize}px 'Source Sans 3', system-ui, sans-serif`;
    ctx.textAlign = "center";
    ctx.textBaseline = "top";

    for (const n of activeNodes) {
      const isNeighbor =
        !focusId ||
        n.id === focusId ||
        Boolean(activeAdj[focusId] && activeAdj[focusId][n.id]);
      const r = nodeRadius(n);
      const isFocused = n === hovered || n === selected;
      ctx.globalAlpha = isNeighbor ? 1 : 0.18;
      if (n.kind === "chapter") {
        const size = r * 1.9;
        drawRoundedRect(n.x - size / 2, n.y - size / 2, size, size, 2.5);
        ctx.fillStyle = colors.chapterFill;
        ctx.fill();
        ctx.lineWidth = (isFocused ? 2.2 : 1.2) / cam.scale;
        ctx.strokeStyle = isFocused ? colors.text : colors.chapterStroke;
        ctx.stroke();
      } else {
        ctx.beginPath();
        ctx.arc(n.x, n.y, r, 0, Math.PI * 2);
        ctx.fillStyle = nodeColor(n, colors);
        ctx.fill();
        ctx.lineWidth = (isFocused ? 2.5 : 1.5) / cam.scale;
        ctx.strokeStyle = isFocused ? colors.text : colors.bg;
        ctx.stroke();
      }
    }

    const placed = [];
    const padX = 4 / cam.scale;
    const padY = 2 / cam.scale;
    const ordered = activeNodes.slice().sort((a, b) => {
      if (a === focusNode) return -1;
      if (b === focusNode) return 1;
      if (a.kind !== b.kind) return a.kind === "entity" ? -1 : 1;
      return b.deg - a.deg;
    });

    for (const n of ordered) {
      const isNeighbor =
        !focusId ||
        n.id === focusId ||
        Boolean(activeAdj[focusId] && activeAdj[focusId][n.id]);
      if (focusId && !isNeighbor) continue;
      const r = nodeRadius(n);
      const maxChars = width < 520 ? 15 : 20;
      const label =
        n.label.length > maxChars ? `${n.label.slice(0, maxChars - 1)}…` : n.label;
      const tw = ctx.measureText(label).width;
      const th = fontSize + 2;
      const candidates = [
        { x: n.x - tw / 2, y: n.y + r + 4 },
        { x: n.x - tw / 2, y: n.y - r - th - 4 },
      ];
      let chosen = null;
      for (const cand of candidates) {
        const box = {
          x1: cand.x - padX,
          y1: cand.y - padY,
          x2: cand.x + tw + padX,
          y2: cand.y + th + padY,
        };
        let overlaps = false;
        for (const pb of placed) {
          if (box.x1 < pb.x2 && box.x2 > pb.x1 && box.y1 < pb.y2 && box.y2 > pb.y1) {
            overlaps = true;
            break;
          }
        }
        if (!overlaps) {
          chosen = { x: cand.x, y: cand.y, box };
          break;
        }
      }
      if (!chosen && n !== focusNode) continue;
      if (!chosen) chosen = { x: candidates[0].x, y: candidates[0].y, box: null };
      if (chosen.box) placed.push(chosen.box);

      ctx.globalAlpha = 0.92;
      ctx.fillStyle = colors.bg;
      ctx.fillRect(chosen.x - 2, chosen.y - 1, tw + 4, th + 1);
      ctx.globalAlpha = 1;
      ctx.fillStyle = n.kind === "chapter" ? colors.muted : colors.text;
      ctx.fillText(label, n.x, chosen.y);
    }

    ctx.restore();
  }

  function tick() {
    if (dragging) {
      postReleaseFrames = 0;
      alpha = Math.max(alpha, 0.25);
      stepSimulation();
      draw();
      rafId = requestAnimationFrame(tick);
      return;
    }
    if (alpha >= ALPHA_MIN && postReleaseFrames < MAX_POST_RELEASE_FRAMES) {
      postReleaseFrames++;
      stepSimulation();
      draw();
      rafId = requestAnimationFrame(tick);
      return;
    }
    alpha = 0;
    rafId = 0;
  }

  function reheat(targetAlpha) {
    alpha = Math.max(alpha, targetAlpha);
    postReleaseFrames = 0;
    if (!rafId) {
      rafId = requestAnimationFrame(tick);
    }
  }

  function collectChapterLinks(node) {
    const links = [];
    const seen = new Set();

    function addChapter(slug, label) {
      if (!slug || seen.has(slug)) return;
      seen.add(slug);
      const chNode = chapterBySlug[slug];
      links.push({
        slug,
        label: label || (chNode ? chNode.label : slug),
      });
    }

    if (node.slug) {
      addChapter(node.slug, "");
    }
    for (const e of allEdges) {
      if (e.source.id !== node.id && e.target.id !== node.id) continue;
      const other = e.source.id === node.id ? e.target : e.source;
      if (other.kind === "chapter" && other.slug) {
        addChapter(other.slug, other.label);
      } else if (e.origin === "entity_mention" && e.sourceSlug) {
        addChapter(e.sourceSlug, "");
      }
    }
    return links;
  }

  function renderInspector(node) {
    if (!inspectorEl) return;
    if (!node) {
      inspectorEl.hidden = true;
      inspectorEl.textContent = "";
      return;
    }

    inspectorEl.textContent = "";

    const header = document.createElement("div");
    header.className = "graph-inspector-header";

    const titleRow = document.createElement("div");
    titleRow.className = "graph-inspector-title-row";

    const title = document.createElement("h3");
    title.className = "graph-inspector-title";
    title.textContent = node.label;
    titleRow.appendChild(title);

    const typeChip = document.createElement("span");
    typeChip.className = "provenance-chip";
    typeChip.textContent = node.type;
    titleRow.appendChild(typeChip);

    header.appendChild(titleRow);

    const closeBtn = document.createElement("button");
    closeBtn.type = "button";
    closeBtn.className = "studio-btn graph-inspector-close";
    closeBtn.setAttribute("aria-label", "Close node details");
    closeBtn.textContent = "×";
    closeBtn.addEventListener("click", () => {
      selected = null;
      renderInspector(null);
      draw();
    });
    header.appendChild(closeBtn);
    inspectorEl.appendChild(header);

    const meta = document.createElement("div");
    meta.className = "graph-inspector-meta";
    const idCode = document.createElement("code");
    idCode.textContent = node.id;
    meta.appendChild(idCode);
    if (node.aliases.length > 0) {
      const aliasSpan = document.createElement("span");
      aliasSpan.textContent = `Aliases: ${node.aliases.join(", ")}`;
      meta.appendChild(aliasSpan);
    }
    inspectorEl.appendChild(meta);

    if (node.summary) {
      const summary = document.createElement("p");
      summary.className = "graph-inspector-summary";
      summary.textContent = node.summary;
      inspectorEl.appendChild(summary);
    }

    const chapterLinks = collectChapterLinks(node);
    if (chapterLinks.length > 0) {
      const sec = document.createElement("div");
      sec.className = "graph-inspector-section";
      const lbl = document.createElement("div");
      lbl.className = "graph-inspector-label";
      lbl.textContent = "Source Chapters";
      sec.appendChild(lbl);

      const linksWrap = document.createElement("div");
      linksWrap.className = "graph-inspector-links";
      for (const ch of chapterLinks) {
        const a = document.createElement("a");
        a.className = "provenance-chip";
        a.href = `/chapters/${encodeURIComponent(ch.slug)}`;
        a.textContent = ch.label;
        linksWrap.appendChild(a);
      }
      sec.appendChild(linksWrap);
      inspectorEl.appendChild(sec);
    }

    const relations = allEdges.filter((e) => {
      if (e.source.id !== node.id && e.target.id !== node.id) return false;
      if (node.kind === "entity" && !showChapters) {
        const other = e.source.id === node.id ? e.target : e.source;
        return other.kind === "entity";
      }
      return true;
    });

    if (relations.length > 0) {
      const sec = document.createElement("div");
      sec.className = "graph-inspector-section";
      const lbl = document.createElement("div");
      lbl.className = "graph-inspector-label";
      lbl.textContent = "Relations";
      sec.appendChild(lbl);

      const ul = document.createElement("ul");
      ul.className = "graph-inspector-relations";
      for (const e of relations) {
        const li = document.createElement("li");
        const isOut = e.source.id === node.id;
        const other = isOut ? e.target : e.source;
        const dir = isOut ? "→" : "←";
        li.appendChild(document.createTextNode(`${e.type} ${dir} `));
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "graph-inspector-rel-btn";
        btn.textContent = other.label;
        btn.addEventListener("click", () => {
          if (other.kind === "chapter" && !showChapters && other.slug) {
            window.location.href = `/chapters/${encodeURIComponent(other.slug)}`;
            return;
          }
          selected = other;
          cam.x = -other.x;
          cam.y = -other.y;
          renderInspector(other);
          draw();
        });
        li.appendChild(btn);
        ul.appendChild(li);
      }
      sec.appendChild(ul);
      inspectorEl.appendChild(sec);
    }

    inspectorEl.hidden = false;
  }

  function updateTooltip(n, clientX, clientY) {
    if (!tooltipEl) return;
    if (!n) {
      tooltipEl.hidden = true;
      return;
    }
    const rect = canvas.parentElement.getBoundingClientRect();
    tooltipEl.textContent = `${n.label} (${n.type}) · click to inspect`;
    tooltipEl.style.left = `${Math.min(rect.width - 220, Math.max(8, clientX - rect.left + 12))}px`;
    tooltipEl.style.top = `${Math.max(8, clientY - rect.top - 32)}px`;
    tooltipEl.hidden = false;
  }

  canvas.addEventListener("pointerdown", (ev) => {
    const w = toWorld(ev.clientX, ev.clientY);
    const hit = hitTest(w.x, w.y);
    dragMoved = false;
    pointerStart = { x: ev.clientX, y: ev.clientY };
    if (hit) {
      dragging = hit;
      canvas.setPointerCapture(ev.pointerId);
      reheat(0.35);
    } else {
      panning = true;
      camStart = { x: cam.x, y: cam.y };
      canvas.setPointerCapture(ev.pointerId);
    }
  });

  canvas.addEventListener("pointermove", (ev) => {
    const dx = ev.clientX - pointerStart.x;
    const dy = ev.clientY - pointerStart.y;
    if (Math.abs(dx) > 3 || Math.abs(dy) > 3) dragMoved = true;

    if (dragging) {
      const w = toWorld(ev.clientX, ev.clientY);
      dragging.x = w.x;
      dragging.y = w.y;
      hovered = dragging;
      updateTooltip(dragging, ev.clientX, ev.clientY);
      draw();
      return;
    }
    if (panning) {
      cam.x = camStart.x + dx / cam.scale;
      cam.y = camStart.y + dy / cam.scale;
      draw();
      return;
    }
    const w = toWorld(ev.clientX, ev.clientY);
    const hit = hitTest(w.x, w.y);
    if (hit !== hovered) {
      hovered = hit;
      canvas.style.cursor = hit ? "pointer" : "grab";
      draw();
    }
    updateTooltip(hit, ev.clientX, ev.clientY);
  });

  canvas.addEventListener("pointerup", () => {
    if (dragging && !dragMoved) {
      selected = dragging;
      renderInspector(selected);
      draw();
    } else if (panning && !dragMoved && selected) {
      selected = null;
      renderInspector(null);
      draw();
    }
    dragging = null;
    panning = false;
    postReleaseFrames = 0;
  });

  canvas.addEventListener("pointercancel", () => {
    dragging = null;
    panning = false;
    hovered = null;
    postReleaseFrames = 0;
    updateTooltip(null, 0, 0);
    draw();
  });

  canvas.addEventListener("pointerleave", () => {
    if (!dragging) {
      hovered = null;
      updateTooltip(null, 0, 0);
      draw();
    }
  });

  canvas.addEventListener(
    "wheel",
    (ev) => {
      ev.preventDefault();
      const factor = ev.deltaY < 0 ? 1.12 : 0.89;
      cam.scale = Math.max(0.35, Math.min(2.8, cam.scale * factor));
      draw();
    },
    { passive: false },
  );

  if (showChaptersToggle) {
    showChaptersToggle.addEventListener("change", () => {
      showChapters = showChaptersToggle.checked;
      if (selected && !showChapters && selected.kind === "chapter") {
        selected = null;
        renderInspector(null);
      }
      if (hovered && !showChapters && hovered.kind === "chapter") {
        hovered = null;
        updateTooltip(null, 0, 0);
      }
      rebuildActiveGraph();
      if (selected) {
        renderInspector(selected);
      }
      reheat(0.35);
      draw();
    });
  }

  if (zoomInBtn) {
    zoomInBtn.addEventListener("click", () => {
      cam.scale = Math.min(2.8, cam.scale * 1.2);
      draw();
    });
  }
  if (zoomOutBtn) {
    zoomOutBtn.addEventListener("click", () => {
      cam.scale = Math.max(0.35, cam.scale / 1.2);
      draw();
    });
  }
  if (resetBtn) {
    resetBtn.addEventListener("click", () => {
      fitView();
      draw();
    });
  }

  rebuildActiveGraph();
  for (let w = 0; w < 90; w++) {
    stepSimulation();
  }
  alpha = 0;
  postReleaseFrames = 0;

  resize();
  fitView();
  draw();

  window.addEventListener("resize", resize);
  new MutationObserver(() => {
    renderLegend();
    draw();
  }).observe(document.documentElement, {
    attributes: true,
    attributeFilter: ["data-theme"],
  });
})();
