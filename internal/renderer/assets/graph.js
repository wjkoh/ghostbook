(function () {
  "use strict";

  var dataEl = document.getElementById("graphData");
  var canvas = document.getElementById("graphCanvas");
  if (!dataEl || !canvas) return;

  var payload;
  try {
    payload = JSON.parse(dataEl.textContent || "{}");
  } catch (_) {
    return;
  }

  var rawNodes = Array.isArray(payload.nodes) ? payload.nodes : [];
  var rawEdges = Array.isArray(payload.edges) ? payload.edges : [];
  if (rawNodes.length === 0) return;

  var ctx = canvas.getContext("2d");
  if (!ctx) return;

  var legendEl = document.getElementById("graphLegend");
  var tooltipEl = document.getElementById("graphTooltip");
  var zoomInBtn = document.getElementById("graphZoomIn");
  var zoomOutBtn = document.getElementById("graphZoomOut");
  var resetBtn = document.getElementById("graphReset");

  var PALETTE_LIGHT = ["#1d4ed8", "#046c4e", "#6d28d9", "#9a4708", "#b91c1c", "#0f766e", "#4338ca"];
  var PALETTE_DARK = ["#60a5fa", "#34d399", "#a78bfa", "#fbbf24", "#f87171", "#2dd4bf", "#818cf8"];

  function isDark() {
    var t = document.documentElement.getAttribute("data-theme");
    if (t === "dark") return true;
    if (t === "light") return false;
    return window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
  }

  function themeColors() {
    var cs = getComputedStyle(document.documentElement);
    var dark = isDark();
    return {
      bg: cs.getPropertyValue("--bg-surface").trim() || (dark ? "#161615" : "#ffffff"),
      text: cs.getPropertyValue("--text-primary").trim() || (dark ? "#f3f2ee" : "#141413"),
      muted: cs.getPropertyValue("--text-muted").trim() || (dark ? "#a8a69e" : "#5d5c56"),
      edge: cs.getPropertyValue("--border-subtle").trim() || (dark ? "#2e2d2a" : "#d8d5cc"),
      palette: dark ? PALETTE_DARK : PALETTE_LIGHT,
      dark: dark
    };
  }

  var typeIndex = {};
  var typeList = [];
  rawNodes.forEach(function (n) {
    var t = n.entity_type || n.node_kind || "entity";
    if (!(t in typeIndex)) {
      typeIndex[t] = typeList.length;
      typeList.push(t);
    }
  });

  function nodeColor(type, colors) {
    var idx = typeIndex[type] || 0;
    return colors.palette[idx % colors.palette.length];
  }

  function renderLegend() {
    if (!legendEl) return;
    var colors = themeColors();
    legendEl.textContent = "";
    typeList.forEach(function (t) {
      var item = document.createElement("span");
      item.className = "graph-legend-item";
      var dot = document.createElement("span");
      dot.className = "graph-legend-dot";
      dot.style.backgroundColor = nodeColor(t, colors);
      item.appendChild(dot);
      item.appendChild(document.createTextNode(t));
      legendEl.appendChild(item);
    });
  }

  var nodeMap = {};
  var nodes = rawNodes.map(function (n, i) {
    var angle = (2 * Math.PI * i) / Math.max(rawNodes.length, 1);
    var radius = Math.min(180, 45 + rawNodes.length * 10);
    var item = {
      id: n.id,
      label: n.label || n.id,
      type: n.entity_type || n.node_kind || "entity",
      kind: n.node_kind || "entity",
      slug: n.primary_chapter_slug || "",
      summary: n.summary || "",
      x: Math.cos(angle) * radius,
      y: Math.sin(angle) * radius,
      vx: 0,
      vy: 0,
      deg: 0
    };
    nodeMap[item.id] = item;
    return item;
  });

  var edges = [];
  var adj = {};
  rawEdges.forEach(function (e) {
    var a = nodeMap[e.from_id];
    var b = nodeMap[e.to_id];
    if (!a || !b || a === b) return;
    edges.push({ source: a, target: b, type: e.relation_type || "", origin: e.origin || "" });
    a.deg++;
    b.deg++;
    (adj[a.id] = adj[a.id] || {})[b.id] = true;
    (adj[b.id] = adj[b.id] || {})[a.id] = true;
  });

  function nodeRadius(n) {
    return (n.kind === "chapter" ? 9 : 7) + Math.min(n.deg, 6) * 1.1;
  }

  var width = 800;
  var height = 420;
  var cam = { x: 0, y: 0, scale: 1 };
  var hovered = null;
  var dragging = null;
  var panning = false;
  var dragMoved = false;
  var pointerStart = { x: 0, y: 0 };
  var camStart = { x: 0, y: 0 };
  var energy = 1;
  var rafId = 0;

  function resize() {
    var rect = canvas.parentElement.getBoundingClientRect();
    width = Math.max(280, Math.floor(rect.width));
    height = Math.max(300, Math.min(460, Math.floor(width * 0.48)));
    var dpr = window.devicePixelRatio || 1;
    canvas.width = Math.floor(width * dpr);
    canvas.height = Math.floor(height * dpr);
    canvas.style.width = width + "px";
    canvas.style.height = height + "px";
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    draw();
  }

  function stepSimulation() {
    var repulse = 11000;
    var springK = 0.02;
    var springLen = 165;
    var minDist = 105;
    var gravity = 0.008;
    var damping = 0.8;
    var maxV = 0;

    for (var i = 0; i < nodes.length; i++) {
      var a = nodes[i];
      for (var j = i + 1; j < nodes.length; j++) {
        var b = nodes[j];
        var dx = a.x - b.x;
        var dy = a.y - b.y;
        var d2 = dx * dx + dy * dy + 25;
        var dist = Math.sqrt(d2);
        var f = repulse / d2;
        if (dist < minDist) {
          f += (minDist - dist) * 0.35;
        }
        var fx = (dx / dist) * f;
        var fy = (dy / dist) * f;
        a.vx += fx;
        a.vy += fy;
        b.vx -= fx;
        b.vy -= fy;
      }
      a.vx -= a.x * gravity;
      a.vy -= a.y * gravity;
    }

    for (var k = 0; k < edges.length; k++) {
      var e = edges[k];
      var ex = e.target.x - e.source.x;
      var ey = e.target.y - e.source.y;
      var ed = Math.sqrt(ex * ex + ey * ey) || 1;
      var sf = (ed - springLen) * springK;
      var sfx = (ex / ed) * sf;
      var sfy = (ey / ed) * sf;
      e.source.vx += sfx;
      e.source.vy += sfy;
      e.target.vx -= sfx;
      e.target.vy -= sfy;
    }

    for (var m = 0; m < nodes.length; m++) {
      var n = nodes[m];
      if (n === dragging) {
        n.vx = 0;
        n.vy = 0;
        continue;
      }
      n.vx *= damping;
      n.vy *= damping;
      n.x += n.vx;
      n.y += n.vy;
      var v = Math.abs(n.vx) + Math.abs(n.vy);
      if (v > maxV) maxV = v;
    }
    energy = maxV;
  }

  function fitView() {
    if (nodes.length === 0) return;
    var minX = Infinity, maxX = -Infinity, minY = Infinity, maxY = -Infinity;
    nodes.forEach(function (n) {
      if (n.x < minX) minX = n.x;
      if (n.x > maxX) maxX = n.x;
      if (n.y < minY) minY = n.y;
      if (n.y > maxY) maxY = n.y;
    });
    var spanX = Math.max(120, maxX - minX + 120);
    var spanY = Math.max(120, maxY - minY + 100);
    cam.scale = Math.max(0.45, Math.min(1.25, Math.min(width / spanX, height / spanY)));
    cam.x = -(minX + maxX) / 2;
    cam.y = -(minY + maxY) / 2;
  }

  function toWorld(clientX, clientY) {
    var rect = canvas.getBoundingClientRect();
    var sx = clientX - rect.left;
    var sy = clientY - rect.top;
    return {
      x: (sx - width / 2) / cam.scale - cam.x,
      y: (sy - height / 2) / cam.scale - cam.y
    };
  }

  function hitTest(wx, wy) {
    for (var i = nodes.length - 1; i >= 0; i--) {
      var n = nodes[i];
      var r = nodeRadius(n) + 5 / cam.scale;
      var dx = wx - n.x;
      var dy = wy - n.y;
      if (dx * dx + dy * dy <= r * r) return n;
    }
    return null;
  }

  function draw() {
    var colors = themeColors();
    ctx.save();
    ctx.clearRect(0, 0, width, height);
    ctx.fillStyle = colors.bg;
    ctx.fillRect(0, 0, width, height);

    ctx.translate(width / 2, height / 2);
    ctx.scale(cam.scale, cam.scale);
    ctx.translate(cam.x, cam.y);

    var hId = hovered ? hovered.id : null;

    edges.forEach(function (e) {
      var active = !hId || e.source.id === hId || e.target.id === hId;
      ctx.beginPath();
      ctx.moveTo(e.source.x, e.source.y);
      ctx.lineTo(e.target.x, e.target.y);
      ctx.strokeStyle = active && hId ? colors.text : colors.edge;
      ctx.globalAlpha = active ? (hId ? 0.75 : 0.85) : 0.14;
      ctx.lineWidth = (active && hId ? 1.8 : 1.1) / cam.scale;
      ctx.stroke();
    });

    var fontSize = Math.max(10, Math.round(11 / Math.sqrt(cam.scale)));
    ctx.font = "500 " + fontSize + "px 'Source Sans 3', system-ui, sans-serif";
    ctx.textAlign = "center";
    ctx.textBaseline = "top";

    nodes.forEach(function (n) {
      var isNeighbor = !hId || n.id === hId || (adj[hId] && adj[hId][n.id]);
      var r = nodeRadius(n);
      ctx.globalAlpha = isNeighbor ? 1 : 0.18;
      ctx.beginPath();
      ctx.arc(n.x, n.y, r, 0, Math.PI * 2);
      ctx.fillStyle = nodeColor(n.type, colors);
      ctx.fill();
      ctx.lineWidth = (n === hovered ? 2.5 : 1.5) / cam.scale;
      ctx.strokeStyle = colors.bg;
      ctx.stroke();
    });

    // Draw labels with bounding-box collision avoidance (hovered node always wins)
    var placed = [];
    var padX = 4 / cam.scale;
    var padY = 2 / cam.scale;
    var ordered = nodes.slice().sort(function (a, b) {
      if (a === hovered) return -1;
      if (b === hovered) return 1;
      return b.deg - a.deg;
    });

    ordered.forEach(function (n) {
      var isNeighbor = !hId || n.id === hId || (adj[hId] && adj[hId][n.id]);
      if (hId && !isNeighbor) return;
      var r = nodeRadius(n);
      var maxChars = width < 520 ? 15 : 20;
      var label = n.label.length > maxChars ? n.label.slice(0, maxChars - 1) + "…" : n.label;
      var tw = ctx.measureText(label).width;
      var th = fontSize + 2;
      var candidates = [
        { x: n.x - tw / 2, y: n.y + r + 4 },
        { x: n.x - tw / 2, y: n.y - r - th - 4 }
      ];
      var chosen = null;
      for (var c = 0; c < candidates.length; c++) {
        var box = {
          x1: candidates[c].x - padX,
          y1: candidates[c].y - padY,
          x2: candidates[c].x + tw + padX,
          y2: candidates[c].y + th + padY
        };
        var overlaps = false;
        for (var p = 0; p < placed.length; p++) {
          var pb = placed[p];
          if (box.x1 < pb.x2 && box.x2 > pb.x1 && box.y1 < pb.y2 && box.y2 > pb.y1) {
            overlaps = true;
            break;
          }
        }
        if (!overlaps) {
          chosen = { x: candidates[c].x, y: candidates[c].y, box: box };
          break;
        }
      }
      if (!chosen && n !== hovered) return;
      if (!chosen) chosen = { x: candidates[0].x, y: candidates[0].y, box: null };
      if (chosen.box) placed.push(chosen.box);

      ctx.globalAlpha = 0.92;
      ctx.fillStyle = colors.bg;
      ctx.fillRect(chosen.x - 2, chosen.y - 1, tw + 4, th + 1);
      ctx.globalAlpha = 1;
      ctx.fillStyle = colors.text;
      ctx.fillText(label, n.x, chosen.y);
    });

    ctx.restore();
  }

  function tick() {
    if (energy > 0.08 || dragging) {
      stepSimulation();
      draw();
      rafId = requestAnimationFrame(tick);
    } else {
      rafId = 0;
    }
  }

  function wake() {
    energy = Math.max(energy, 1);
    if (!rafId) rafId = requestAnimationFrame(tick);
  }

  function updateTooltip(n, clientX, clientY) {
    if (!tooltipEl) return;
    if (!n) {
      tooltipEl.hidden = true;
      return;
    }
    var rect = canvas.parentElement.getBoundingClientRect();
    tooltipEl.textContent = n.label + " (" + n.type + ")" + (n.slug ? " · click to open" : "");
    tooltipEl.style.left = Math.min(rect.width - 220, Math.max(8, clientX - rect.left + 12)) + "px";
    tooltipEl.style.top = Math.max(8, clientY - rect.top - 32) + "px";
    tooltipEl.hidden = false;
  }

  canvas.addEventListener("pointerdown", function (ev) {
    var w = toWorld(ev.clientX, ev.clientY);
    var hit = hitTest(w.x, w.y);
    dragMoved = false;
    pointerStart = { x: ev.clientX, y: ev.clientY };
    if (hit) {
      dragging = hit;
      canvas.setPointerCapture(ev.pointerId);
      wake();
    } else {
      panning = true;
      camStart = { x: cam.x, y: cam.y };
      canvas.setPointerCapture(ev.pointerId);
    }
  });

  canvas.addEventListener("pointermove", function (ev) {
    var dx = ev.clientX - pointerStart.x;
    var dy = ev.clientY - pointerStart.y;
    if (Math.abs(dx) > 3 || Math.abs(dy) > 3) dragMoved = true;

    if (dragging) {
      var w = toWorld(ev.clientX, ev.clientY);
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
    var hit = hitTest(toWorld(ev.clientX, ev.clientY).x, toWorld(ev.clientX, ev.clientY).y);
    if (hit !== hovered) {
      hovered = hit;
      canvas.style.cursor = hit ? "pointer" : "grab";
      draw();
    }
    updateTooltip(hit, ev.clientX, ev.clientY);
  });

  canvas.addEventListener("pointerup", function (ev) {
    if (dragging && !dragMoved && dragging.slug && !ev.shiftKey) {
      window.location.href = "/chapters/" + encodeURIComponent(dragging.slug);
    } else if (dragging && !dragMoved) {
      cam.x = -dragging.x;
      cam.y = -dragging.y;
      draw();
    }
    dragging = null;
    panning = false;
  });

  canvas.addEventListener("pointerleave", function () {
    if (!dragging) {
      hovered = null;
      updateTooltip(null, 0, 0);
      draw();
    }
  });

  canvas.addEventListener("wheel", function (ev) {
    ev.preventDefault();
    var factor = ev.deltaY < 0 ? 1.12 : 0.89;
    cam.scale = Math.max(0.35, Math.min(2.8, cam.scale * factor));
    draw();
  }, { passive: false });

  if (zoomInBtn) zoomInBtn.addEventListener("click", function () {
    cam.scale = Math.min(2.8, cam.scale * 1.2);
    draw();
  });
  if (zoomOutBtn) zoomOutBtn.addEventListener("click", function () {
    cam.scale = Math.max(0.35, cam.scale / 1.2);
    draw();
  });
  if (resetBtn) resetBtn.addEventListener("click", function () {
    fitView();
    draw();
  });

  for (var w = 0; w < 90; w++) stepSimulation();
  renderLegend();
  resize();
  fitView();
  draw();

  window.addEventListener("resize", resize);
  new MutationObserver(function () {
    renderLegend();
    draw();
  }).observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
})();
