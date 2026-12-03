const ACTIVE_SLUG = document.body.getAttribute('data-active-slug');

function resolveSystemTheme() {
  if (window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches) {
    return 'dark';
  }
  return 'light';
}

function safeGetStudioStorage(key) {
  try {
    return localStorage.getItem(key) || '';
  } catch (_) {
    return '';
  }
}

function safeSetStudioStorage(key, val) {
  try {
    localStorage.setItem(key, val);
  } catch (_) {}
}

function setReaderTheme(themePref) {
  const pref = themePref || 'system';
  safeSetStudioStorage('ghostbook_theme', pref);
  const resolved = (pref === 'system') ? resolveSystemTheme() : pref;
  document.documentElement.setAttribute('data-theme', resolved);
  const sel = document.getElementById('themeSelect');
  if (sel) sel.value = pref;
}

function closeMobileSidebar() {
  const sb = document.getElementById('bookSidebar');
  const bd = document.getElementById('sidebarBackdrop');
  if (sb) sb.classList.remove('mobile-open');
  if (bd) bd.classList.remove('open');
}

function toggleSidebar() {
  const sb = document.getElementById('bookSidebar');
  const bd = document.getElementById('sidebarBackdrop');
  if (!sb) return;
  if (window.innerWidth <= 900) {
    const isOpen = sb.classList.toggle('mobile-open');
    if (bd) bd.classList.toggle('open', isOpen);
  } else {
    sb.classList.toggle('collapsed');
  }
}

function toggleTocPart(headerEl) {
  if (!headerEl) return;
  const partTitle = headerEl.getAttribute('data-part-header') || '';
  const isCollapsed = headerEl.classList.toggle('collapsed');
  headerEl.setAttribute('aria-expanded', String(!isCollapsed));
  document.querySelectorAll('.toc-item').forEach(item => {
    if (item.getAttribute('data-part') === partTitle) {
      item.classList.toggle('part-collapsed', isCollapsed);
    }
  });
  const outline = document.getElementById('activeChapterOutline');
  if (outline && outline.getAttribute('data-part') === partTitle) {
    outline.classList.toggle('part-collapsed', isCollapsed);
  }
}

function stripLeadingOutlinePrefix(text) {
  return String(text || '').trim().replace(/^(?:section\s+)?(?:\d+(?:\.\d+)*\s*[:.\-—)]\s*|[A-Za-z](?:\s*[:.)]\s+|\s+[-—]\s+))/i, '');
}

function toAlphaLabel(index, lower) {
  const base = lower ? 97 : 65;
  let n = index;
  let out = '';
  while (n >= 0) {
    out = String.fromCharCode(base + (n % 26)) + out;
    n = Math.floor(n / 26) - 1;
  }
  return out;
}

function setExpandedH2Section(sectionIdx, forceToggle) {
  const outline = document.getElementById('activeChapterOutline');
  if (!outline) return;
  const secLink = outline.querySelector('.toc-section-link[data-section-idx="' + sectionIdx + '"]');
  const chev = secLink ? secLink.querySelector('.toc-section-chevron') : null;
  const subs = outline.querySelectorAll('.toc-subsection-link[data-parent-section="' + sectionIdx + '"]');
  if (!subs.length) return;

  const currentlyFolded = subs[0].classList.contains('sub-folded');
  const nextFolded = forceToggle ? !currentlyFolded : false;

  if (!nextFolded) {
    outline.querySelectorAll('.toc-subsection-link').forEach(el => {
      if (el.getAttribute('data-parent-section') !== String(sectionIdx)) {
        el.classList.add('sub-folded');
      }
    });
    outline.querySelectorAll('.toc-section-chevron').forEach(c => {
      c.textContent = '▸';
    });
  }

  subs.forEach(el => el.classList.toggle('sub-folded', nextFolded));
  if (chev) chev.textContent = nextFolded ? '▸' : '▾';
}

function getHeadingPlainText(hEl) {
  if (!hEl) return '';
  const clone = hEl.cloneNode(true);
  clone.querySelectorAll('.heading-anchor').forEach(el => el.remove());
  return (clone.textContent || '').trim();
}

function initActiveChapterSectionOutline() {
  const activeItem = document.querySelector('#bookSidebar .toc-item.active');
  const prose = document.getElementById('chapterProse');
  if (!activeItem || !prose) return;

  const existing = document.getElementById('activeChapterOutline');
  if (existing) existing.remove();

  const headings = Array.from(prose.querySelectorAll('h2, h3'));
  if (headings.length === 0) return;

  const outline = document.createElement('div');
  outline.className = 'toc-outline';
  outline.id = 'activeChapterOutline';
  outline.setAttribute('data-part', activeItem.getAttribute('data-part') || '');

  let h2Index = -1;
  let h3Index = 0;
  const h2Elements = [];

  headings.forEach((hEl, rawIdx) => {
    if (!hEl.id) {
      hEl.id = 'sec-' + rawIdx;
    }
    const tag = hEl.tagName.toLowerCase();
    const cleanText = stripLeadingOutlinePrefix(getHeadingPlainText(hEl));

    if (tag === 'h2') {
      h2Index++;
      h3Index = 0;
      const secIdx = h2Index;
      const label = toAlphaLabel(secIdx, false) + '. ' + cleanText;
      const a = document.createElement('a');
      a.href = '#' + hEl.id;
      a.className = 'toc-section-link';
      a.setAttribute('data-section-idx', String(secIdx));
      a.setAttribute('data-target-id', hEl.id);

      const span = document.createElement('span');
      span.textContent = label;
      a.appendChild(span);

      a.addEventListener('click', () => {
        setExpandedH2Section(secIdx, false);
        if (window.innerWidth <= 900) closeMobileSidebar();
      });

      outline.appendChild(a);
      h2Elements.push({ secIdx, hEl, linkEl: a, hasSub: false });
    } else if (tag === 'h3' && h2Index >= 0) {
      const parentObj = h2Elements[h2Index];
      if (parentObj && !parentObj.hasSub) {
        parentObj.hasSub = true;
        const chev = document.createElement('span');
        chev.className = 'toc-section-chevron';
        chev.textContent = '▸';
        chev.title = 'Toggle subsections';
        chev.addEventListener('click', (ev) => {
          ev.preventDefault();
          ev.stopPropagation();
          setExpandedH2Section(parentObj.secIdx, true);
        });
        parentObj.linkEl.appendChild(chev);
      }

      const subLabel = toAlphaLabel(h3Index, true) + '. ' + cleanText;
      h3Index++;
      const subA = document.createElement('a');
      subA.href = '#' + hEl.id;
      subA.className = 'toc-subsection-link sub-folded';
      subA.setAttribute('data-parent-section', String(h2Index));
      subA.setAttribute('data-target-id', hEl.id);
      subA.textContent = subLabel;
      subA.addEventListener('click', () => {
        if (window.innerWidth <= 900) closeMobileSidebar();
      });
      outline.appendChild(subA);
    }
  });

  activeItem.insertAdjacentElement('afterend', outline);
}

function initTocFolding() {
  const activeItem = document.querySelector('.toc-item.active');
  const activeSlug = activeItem ? activeItem.getAttribute('data-slug') : (ACTIVE_SLUG || '');
  const activeParent = activeItem ? activeItem.getAttribute('data-parent') : '';

  document.querySelectorAll('.toc-item').forEach(item => {
    const depth = parseInt(item.getAttribute('data-depth') || '0', 10);
    if (depth >= 1) {
      const parentSlug = item.getAttribute('data-parent') || '';
      const itemSlug = item.getAttribute('data-slug') || '';
      const shouldShow = (itemSlug === activeSlug) || (parentSlug !== '' && (parentSlug === activeSlug || parentSlug === activeParent));
      item.classList.toggle('sub-collapsed', !shouldShow);
    }
  });

  initActiveChapterSectionOutline();
}

function copyTextToClipboard(text, onSuccess) {
  const fallbackCopy = () => {
    try {
      const ta = document.createElement('textarea');
      ta.value = text;
      ta.setAttribute('readonly', '');
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      const ok = document.execCommand('copy');
      document.body.removeChild(ta);
      if (ok && typeof onSuccess === 'function') onSuccess();
    } catch (_) {}
  };
  if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
    navigator.clipboard.writeText(text).then(() => {
      if (typeof onSuccess === 'function') onSuccess();
    }).catch(fallbackCopy);
    return;
  }
  fallbackCopy();
}

function copyChapterPermalink() {
  const anchor = document.getElementById('chapterPermalinkAnchor');
  const btn = document.getElementById('btnCopyPermalink');
  if (!anchor) return;
  const fullURL = window.location.origin + anchor.getAttribute('href');
  copyTextToClipboard(fullURL, () => {
    if (btn) {
      const prev = btn.textContent;
      btn.textContent = '✓ Permalink Copied';
      setTimeout(() => { btn.textContent = prev; }, 1600);
    }
  });
}

function initHeadingAnchors() {
  const prose = document.getElementById('chapterProse');
  if (!prose) return;

  const headings = Array.from(prose.querySelectorAll('h2, h3'));
  headings.forEach((hEl, rawIdx) => {
    if (!hEl.id) {
      hEl.id = 'sec-' + rawIdx;
    }
    if (hEl.querySelector('.heading-anchor')) return;

    const anchor = document.createElement('a');
    anchor.className = 'heading-anchor';
    anchor.href = '#' + hEl.id;
    anchor.textContent = '#';
    anchor.setAttribute('aria-label', 'Copy link to section');
    anchor.title = 'Copy section link';

    let resetTimer = null;
    anchor.addEventListener('click', (ev) => {
      ev.preventDefault();
      const targetHash = '#' + hEl.id;
      const cleanPath = (window.location.pathname || '').replace(/^\/u\/[^/]+/, '') || '/';
      const fullURL = window.location.origin + cleanPath + targetHash;
      if (window.history && typeof window.history.replaceState === 'function') {
        window.history.replaceState(null, '', targetHash);
      } else {
        window.location.hash = hEl.id;
      }
      copyTextToClipboard(fullURL, () => {
        anchor.textContent = '✓';
        anchor.classList.add('copied');
        if (resetTimer) clearTimeout(resetTimer);
        resetTimer = setTimeout(() => {
          anchor.textContent = '#';
          anchor.classList.remove('copied');
        }, 1400);
      });
    });

    hEl.appendChild(anchor);
  });
}

function focusSidebarOrPageSearch() {
  const pageInp = document.getElementById('searchPageInput');
  if (pageInp) {
    pageInp.focus();
    pageInp.select();
    return;
  }
  const sb = document.getElementById('bookSidebar');
  const bd = document.getElementById('sidebarBackdrop');
  if (sb) {
    if (window.innerWidth <= 900) {
      sb.classList.add('mobile-open');
      if (bd) bd.classList.add('open');
    } else {
      sb.classList.remove('collapsed');
    }
  }
  const sideInp = document.getElementById('sidebarSearchInput');
  if (sideInp) {
    sideInp.focus();
    sideInp.select();
  }
}

function buildMermaidDiagramURL(idx) {
  const slug = (document.body && document.body.getAttribute('data-active-slug')) || '';
  const rev = (document.body && document.body.getAttribute('data-active-rev')) || '';
  if (slug && rev) {
    return '/chapters/' + slug + '/rev/' + rev + '/diagrams/' + idx;
  }
  if (slug) {
    return '/chapters/' + slug + '/diagrams/' + idx;
  }
  const path = (window.location.pathname || '').replace(/^\/u\/[^/]+/, '');
  const base = path.replace(/\/+$/, '').replace(/\/diagrams\/\d+$/, '');
  return (base || '/chapters') + '/diagrams/' + idx;
}

function buildSVGFigureURL(idx) {
  const slug = (document.body && document.body.getAttribute('data-active-slug')) || '';
  const rev = (document.body && document.body.getAttribute('data-active-rev')) || '';
  if (slug && rev) {
    return '/chapters/' + slug + '/rev/' + rev + '/figures/' + idx + '.svg';
  }
  if (slug) {
    return '/chapters/' + slug + '/figures/' + idx + '.svg';
  }
  const path = (window.location.pathname || '').replace(/^\/u\/[^/]+/, '');
  const base = path.replace(/\/+$/, '').replace(/\/figures\/\d+(?:\.svg)?$/, '');
  return (base || '/chapters') + '/figures/' + idx + '.svg';
}

let ghostbookLightboxDialog = null;
let ghostbookLightboxStage = null;
let ghostbookLightboxCaption = null;
let ghostbookLightboxStandaloneLink = null;
let ghostbookLightboxTrigger = null;
let ghostbookLightboxSeq = 0;

function ensureGhostbookLightbox() {
  if (ghostbookLightboxDialog) return ghostbookLightboxDialog;
  const dlg = document.createElement('dialog');
  dlg.className = 'ghostbook-lightbox';
  dlg.setAttribute('aria-label', 'Enlarged figure');

  const toolbar = document.createElement('div');
  toolbar.className = 'lightbox-toolbar';

  const standaloneLink = document.createElement('a');
  standaloneLink.className = 'lightbox-standalone-link';
  standaloneLink.textContent = '↗ Open standalone diagram';
  standaloneLink.hidden = true;

  const closeBtn = document.createElement('button');
  closeBtn.type = 'button';
  closeBtn.className = 'lightbox-close';
  closeBtn.setAttribute('aria-label', 'Close enlarged view');
  closeBtn.textContent = '× Close';
  closeBtn.addEventListener('click', () => { dlg.close(); });

  toolbar.appendChild(standaloneLink);
  toolbar.appendChild(closeBtn);

  const stage = document.createElement('div');
  stage.className = 'lightbox-stage';

  const caption = document.createElement('p');
  caption.className = 'lightbox-caption';

  dlg.appendChild(toolbar);
  dlg.appendChild(stage);
  dlg.appendChild(caption);

  dlg.addEventListener('click', (ev) => {
    if (ev.target === dlg) dlg.close();
  });
  dlg.addEventListener('close', () => {
    stage.innerHTML = '';
    caption.textContent = '';
    standaloneLink.hidden = true;
    standaloneLink.removeAttribute('href');
    if (ghostbookLightboxTrigger && typeof ghostbookLightboxTrigger.focus === 'function') {
      ghostbookLightboxTrigger.focus();
    }
    ghostbookLightboxTrigger = null;
  });

  document.body.appendChild(dlg);
  ghostbookLightboxDialog = dlg;
  ghostbookLightboxStage = stage;
  ghostbookLightboxCaption = caption;
  ghostbookLightboxStandaloneLink = standaloneLink;
  return dlg;
}

function namespaceClonedSVGIds(svgEl, prefix) {
  const idMap = new Map();
  const withIds = [];
  if (svgEl.hasAttribute('id')) withIds.push(svgEl);
  svgEl.querySelectorAll('[id]').forEach((el) => withIds.push(el));

  withIds.forEach((el) => {
    const oldId = el.getAttribute('id');
    if (!oldId) return;
    const nextId = prefix + oldId;
    idMap.set(oldId, nextId);
    el.setAttribute('id', nextId);
  });

  if (idMap.size === 0) return;

  const urlAttrs = [
    'marker-start', 'marker-mid', 'marker-end', 'clip-path', 'mask', 'filter',
    'fill', 'stroke', 'style', 'href', 'xlink:href', 'aria-labelledby', 'aria-describedby'
  ];

  const rewriteValue = (val) => {
    if (!val) return val;
    let out = val.replace(/url\((['"]?)#([^)'"]+)\1\)/g, (m, q, ref) => {
      const mapped = idMap.get(ref);
      return mapped ? 'url(' + q + '#' + mapped + q + ')' : m;
    });
    if (out.charAt(0) === '#') {
      const mapped = idMap.get(out.slice(1));
      if (mapped) out = '#' + mapped;
    }
    return out;
  };

  const allNodes = [svgEl].concat(Array.from(svgEl.querySelectorAll('*')));
  allNodes.forEach((el) => {
    urlAttrs.forEach((attr) => {
      if (!el.hasAttribute(attr)) return;
      const orig = el.getAttribute(attr);
      if (attr === 'aria-labelledby' || attr === 'aria-describedby') {
        const next = orig.split(/\s+/).map((tok) => idMap.get(tok) || tok).join(' ');
        el.setAttribute(attr, next);
      } else {
        el.setAttribute(attr, rewriteValue(orig));
      }
    });
    if (el.tagName && el.tagName.toLowerCase() === 'style' && el.textContent) {
      let css = el.textContent;
      idMap.forEach((nextId, oldId) => {
        const escaped = oldId.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
        css = css.replace(new RegExp('#' + escaped + '(?=[\\s,{.:>\\[])', 'g'), '#' + nextId);
      });
      el.textContent = css;
    }
  });
}

function openGhostbookLightbox(triggerEl, contentNode, captionText, standaloneHref, standaloneLabel) {
  const dlg = ensureGhostbookLightbox();
  if (typeof dlg.showModal !== 'function') return;
  ghostbookLightboxTrigger = triggerEl;
  ghostbookLightboxStage.innerHTML = '';
  ghostbookLightboxStage.appendChild(contentNode);
  ghostbookLightboxCaption.textContent = captionText || '';
  ghostbookLightboxCaption.hidden = !captionText;
  if (standaloneHref) {
    ghostbookLightboxStandaloneLink.href = standaloneHref;
    ghostbookLightboxStandaloneLink.textContent = standaloneLabel || '↗ Open standalone diagram';
    ghostbookLightboxStandaloneLink.hidden = false;
  } else {
    ghostbookLightboxStandaloneLink.hidden = true;
    ghostbookLightboxStandaloneLink.removeAttribute('href');
  }
  dlg.showModal();
}

function initCodeCopyButtons() {
  document.querySelectorAll('.code-frame .code-copy-btn').forEach((btn) => {
    if (btn.getAttribute('data-copy-bound') === 'true') return;
    btn.setAttribute('data-copy-bound', 'true');
    let resetTimer = null;
    btn.addEventListener('click', () => {
      const frame = btn.closest('.code-frame');
      const code = frame ? frame.querySelector('pre code') : null;
      if (!code) return;
      copyTextToClipboard(code.textContent || '', () => {
        btn.textContent = 'Copied';
        if (resetTimer) clearTimeout(resetTimer);
        resetTimer = setTimeout(() => {
          btn.textContent = 'Copy';
          resetTimer = null;
        }, 1600);
      });
    });
  });
}

function attachSVGFigureAffordances() {
  document.querySelectorAll('.svg-figure').forEach((fig, i) => {
    const rawIdx = parseInt(fig.getAttribute('data-svg-index') || '', 10);
    const idx = Number.isFinite(rawIdx) && rawIdx > 0 ? rawIdx : (i + 1);
    const svgURL = buildSVGFigureURL(idx);
    fig.setAttribute('data-svg-index', String(idx));
    fig.setAttribute('data-svg-url', svgURL);
    let badge = fig.querySelector('.svg-expand-badge');
    if (!badge) {
      badge = document.createElement('a');
      badge.className = 'svg-expand-badge';
      badge.href = svgURL;
      badge.textContent = '↗ Open SVG';
      badge.title = 'Open standalone SVG (' + svgURL + ')';
      fig.appendChild(badge);
    } else {
      badge.href = svgURL;
      badge.title = 'Open standalone SVG (' + svgURL + ')';
    }
  });
}

function initZoomableProseImages() {
  const prose = document.getElementById('chapterProse');
  if (!prose) return;
  prose.querySelectorAll('img:not(.no-zoom)').forEach((img) => {
    if (img.closest('a') || img.getAttribute('data-zoomable') === 'true') return;
    img.setAttribute('data-zoomable', 'true');
    img.setAttribute('tabindex', '0');
    img.setAttribute('role', 'button');
    const alt = img.getAttribute('alt') || 'figure';
    img.setAttribute('aria-label', 'Zoom image: ' + alt);

    const triggerZoom = () => {
      const clone = document.createElement('img');
      clone.src = img.currentSrc || img.src;
      clone.alt = alt;
      const fig = img.closest('figure');
      const cap = fig ? fig.querySelector('figcaption') : null;
      const svgURL = fig ? (fig.getAttribute('data-svg-url') || '') : '';
      openGhostbookLightbox(
        img,
        clone,
        cap ? cap.textContent.trim() : alt,
        svgURL,
        svgURL ? '↗ Open standalone SVG' : ''
      );
    };

    img.addEventListener('click', triggerZoom);
    img.addEventListener('keydown', (ev) => {
      if (ev.key === 'Enter' || ev.key === ' ') {
        ev.preventDefault();
        triggerZoom();
      }
    });
  });
}

function attachMermaidExpandAffordances() {
  document.querySelectorAll('.mermaid-container').forEach((container, i) => {
    const idx = i + 1;
    const diagURL = buildMermaidDiagramURL(idx);
    container.setAttribute('data-diagram-index', String(idx));
    container.setAttribute('data-diagram-url', diagURL);
    const pre = container.querySelector('.mermaid');
    let linkWrap = container.querySelector('a.mermaid-diagram-link');
    if (!linkWrap && pre) {
      linkWrap = document.createElement('a');
      linkWrap.className = 'mermaid-diagram-link';
      linkWrap.href = diagURL;
      linkWrap.title = 'Click to enlarge diagram (Cmd/Ctrl+click to open standalone ' + diagURL + ')';
      pre.parentNode.insertBefore(linkWrap, pre);
      linkWrap.appendChild(pre);
    } else if (linkWrap) {
      linkWrap.href = diagURL;
      linkWrap.title = 'Click to enlarge diagram (Cmd/Ctrl+click to open standalone ' + diagURL + ')';
    }
    if (linkWrap && linkWrap.getAttribute('data-lightbox-bound') !== 'true') {
      linkWrap.setAttribute('data-lightbox-bound', 'true');
      linkWrap.addEventListener('click', (ev) => {
        if (ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) {
          return;
        }
        const svg = linkWrap.querySelector('svg');
        if (!svg || typeof HTMLDialogElement === 'undefined') {
          return;
        }
        ev.preventDefault();
        ghostbookLightboxSeq++;
        const clone = svg.cloneNode(true);
        namespaceClonedSVGIds(clone, 'gb-lb-' + ghostbookLightboxSeq + '-');
        clone.style.maxWidth = '100%';
        clone.style.width = '100%';
        clone.style.height = 'auto';
        openGhostbookLightbox(linkWrap, clone, 'Diagram ' + idx + ' · Press Esc to close', linkWrap.getAttribute('href') || diagURL);
      });
    }
    let badge = container.querySelector('.mermaid-expand-badge');
    if (!badge) {
      badge = document.createElement('a');
      badge.className = 'mermaid-expand-badge';
      badge.href = diagURL;
      badge.textContent = '↗ Open Diagram';
      badge.title = 'Open standalone diagram (' + diagURL + ')';
      container.appendChild(badge);
    } else {
      badge.href = diagURL;
      badge.title = 'Open standalone diagram (' + diagURL + ')';
    }
  });
}

async function renderMermaidDiagramsOnce() {
  if (!window.mermaid) return;
  window.mermaid.initialize({
    startOnLoad: false,
    theme: 'neutral',
    fontFamily: '"Source Sans 3", -apple-system, BlinkMacSystemFont, sans-serif',
    securityLevel: 'strict',
    flowchart: {
      useMaxWidth: true,
      htmlLabels: true,
      wrappingWidth: 280,
      subGraphTitleMargin: { top: 8, bottom: 16 }
    }
  });
  const nodes = Array.from(document.querySelectorAll('.mermaid-container .mermaid'));
  if (nodes.length > 0) {
    try {
      if (typeof window.mermaid.run === 'function') {
        await window.mermaid.run({ nodes });
      } else if (typeof window.mermaid.init === 'function') {
        window.mermaid.init(undefined, nodes);
      }
    } catch (_) {}
  }
  attachMermaidExpandAffordances();
}

document.addEventListener('keydown', (e) => {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
    if (ghostbookLightboxDialog && ghostbookLightboxDialog.open) return;
    e.preventDefault();
    focusSidebarOrPageSearch();
  } else if (e.key === 'Escape') {
    closeMobileSidebar();
  }
});

function formatTimelineTimestamps() {
  const nodes = document.querySelectorAll('time.timeline-time[datetime]');
  nodes.forEach((el) => {
    const raw = el.getAttribute('datetime');
    if (!raw) return;
    const dt = new Date(raw);
    if (Number.isNaN(dt.getTime())) return;
    try {
      const formatted = new Intl.DateTimeFormat(undefined, {
        month: 'short',
        day: 'numeric',
        year: 'numeric',
        hour: 'numeric',
        minute: '2-digit',
        timeZoneName: 'short'
      }).format(dt);
      el.textContent = formatted;
    } catch (_) {}
  });
}

function initStudioEventBindings() {
  const themeSel = document.getElementById('themeSelect');
  if (themeSel) {
    themeSel.addEventListener('change', () => setReaderTheme(themeSel.value));
  }
  const backdrop = document.getElementById('sidebarBackdrop');
  if (backdrop) {
    backdrop.addEventListener('click', closeMobileSidebar);
  }
  const closeBtn = document.getElementById('sidebarCloseBtn');
  if (closeBtn) {
    closeBtn.addEventListener('click', closeMobileSidebar);
  }
  const toggleBtn = document.getElementById('sidebarToggleBtn');
  if (toggleBtn) {
    toggleBtn.addEventListener('click', toggleSidebar);
  }
  document.querySelectorAll('.toc-part-header').forEach((headerEl) => {
    headerEl.addEventListener('click', () => toggleTocPart(headerEl));
  });
  const copyPermalinkBtn = document.getElementById('btnCopyPermalink');
  if (copyPermalinkBtn) {
    copyPermalinkBtn.addEventListener('click', copyChapterPermalink);
  }
  document.querySelectorAll('[data-stop-propagation="true"]').forEach((el) => {
    el.addEventListener('click', (ev) => ev.stopPropagation());
  });
}

document.addEventListener('DOMContentLoaded', async () => {
  initStudioEventBindings();
  initTocFolding();
  initHeadingAnchors();
  initCodeCopyButtons();
  attachSVGFigureAffordances();
  initZoomableProseImages();
  formatTimelineTimestamps();
  attachMermaidExpandAffordances();
  const savedTheme = safeGetStudioStorage('ghostbook_theme') || 'system';
  setReaderTheme(savedTheme);
  if (window.matchMedia) {
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const onSystemThemeChange = () => {
      if ((safeGetStudioStorage('ghostbook_theme') || 'system') === 'system') {
        const resolved = resolveSystemTheme();
        document.documentElement.setAttribute('data-theme', resolved);
      }
    };
    if (typeof mq.addEventListener === 'function') {
      mq.addEventListener('change', onSystemThemeChange);
    }
  }
  const proseEl = document.getElementById('chapterProse');
  if (window.renderMathInElement && proseEl) {
    renderMathInElement(proseEl, {
      delimiters: [
        {left: '$$', right: '$$', display: true},
        {left: '\\(', right: '\\)', display: false},
        {left: '\\[', right: '\\]', display: true}
      ],
      throwOnError: false
    });
  }
  if (window.mermaid) {
    await renderMermaidDiagramsOnce();
  }
});
