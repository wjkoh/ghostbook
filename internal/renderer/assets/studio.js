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

function syncSidebarToggleAria() {
  const btn = document.getElementById('sidebarToggleBtn');
  const sb = document.getElementById('bookSidebar');
  if (!btn || !sb) return;
  const expanded = window.innerWidth <= 900
    ? sb.classList.contains('mobile-open')
    : !sb.classList.contains('collapsed');
  btn.setAttribute('aria-expanded', String(expanded));
}

function closeMobileSidebar() {
  const sb = document.getElementById('bookSidebar');
  const bd = document.getElementById('sidebarBackdrop');
  if (sb) sb.classList.remove('mobile-open');
  if (bd) bd.classList.remove('open');
  syncSidebarToggleAria();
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
  syncSidebarToggleAria();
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

  subs.forEach(el => {
    el.classList.toggle('sub-folded', nextFolded);
  });
  if (chev) chev.textContent = nextFolded ? '▸' : '▾';
}

function getHeadingPlainText(hEl) {
  if (!hEl) return '';
  const clone = hEl.cloneNode(true);
  clone.querySelectorAll('.heading-anchor').forEach(el => {
    el.remove();
  });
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
  const h2Elements = [];

  headings.forEach((hEl, rawIdx) => {
    if (!hEl.id) {
      hEl.id = 'sec-' + rawIdx;
    }
    const tag = hEl.tagName.toLowerCase();
    const label = getHeadingPlainText(hEl);
    if (!label) return;

    if (tag === 'h2') {
      h2Index++;
      const secIdx = h2Index;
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
    } else if (tag === 'h3') {
      const subA = document.createElement('a');
      subA.href = '#' + hEl.id;
      subA.setAttribute('data-target-id', hEl.id);
      subA.textContent = label;
      subA.addEventListener('click', () => {
        if (window.innerWidth <= 900) closeMobileSidebar();
      });

      if (h2Index >= 0) {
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
        subA.className = 'toc-subsection-link sub-folded';
        subA.setAttribute('data-parent-section', String(h2Index));
      } else {
        subA.className = 'toc-subsection-link';
      }
      outline.appendChild(subA);
    }
  });

  if (outline.childElementCount === 0) return;
  activeItem.insertAdjacentElement('afterend', outline);
}

function initTocFolding() {
  const tocItems = Array.from(document.querySelectorAll('.toc-item'));
  const activeItem = document.querySelector('.toc-item.active');
  const activeSlug = activeItem ? (activeItem.getAttribute('data-slug') || '') : (ACTIVE_SLUG || '');
  const parentBySlug = new Map();
  tocItems.forEach((item) => {
    const slug = item.getAttribute('data-slug') || '';
    const parent = item.getAttribute('data-parent') || '';
    if (slug && parent) {
      parentBySlug.set(slug, parent);
    }
  });

  const ancestorSlugs = new Set();
  let cursor = activeSlug;
  let guard = 0;
  while (cursor && guard < 16) {
    ancestorSlugs.add(cursor);
    cursor = parentBySlug.get(cursor) || '';
    guard++;
  }

  tocItems.forEach((item) => {
    const depth = parseInt(item.getAttribute('data-depth') || '0', 10);
    if (depth >= 1) {
      const parentSlug = item.getAttribute('data-parent') || '';
      const itemSlug = item.getAttribute('data-slug') || '';
      const shouldShow = (itemSlug !== '' && ancestorSlugs.has(itemSlug)) ||
        (parentSlug !== '' && ancestorSlugs.has(parentSlug));
      item.classList.toggle('sub-collapsed', !shouldShow);
    }
  });

  initActiveChapterSectionOutline();
}

function scrollActiveSidebarItemIntoView() {
  const sb = document.getElementById('bookSidebar');
  const activeItem = sb ? sb.querySelector('.toc-item.active') : null;
  if (!sb || !activeItem) return;
  const sbRect = sb.getBoundingClientRect();
  const itemRect = activeItem.getBoundingClientRect();
  if (sbRect.height <= 0 || itemRect.height <= 0) return;
  const margin = Math.min(24, Math.floor(sbRect.height * 0.15));
  if (itemRect.top < sbRect.top + margin || itemRect.bottom > sbRect.bottom - margin) {
    sb.scrollTop = Math.max(0, sb.scrollTop + (itemRect.top - sbRect.top) - Math.round(sbRect.height * 0.33));
  }
}

function annotateStaleEditorialCallouts() {
  const now = new Date();
  const todayUTC = Date.UTC(now.getFullYear(), now.getMonth(), now.getDate());
  const isKorean = /^ko\b/i.test((document.documentElement.lang || '').trim());
  document.querySelectorAll('blockquote.editorial-callout[data-callout-date]').forEach((card) => {
    const kind = (card.getAttribute('data-callout') || '').toLowerCase();
    if (kind !== 'todo' && kind !== 'comment' && kind !== 'question') return;
    const iso = (card.getAttribute('data-callout-date') || '').trim();
    const parts = /^(\d{4})-(\d{2})-(\d{2})$/.exec(iso);
    if (!parts) return;
    const dateUTC = Date.UTC(Number(parts[1]), Number(parts[2]) - 1, Number(parts[3]));
    const ageDays = Math.floor((todayUTC - dateUTC) / 86400000);
    if (ageDays <= 14) return;
    const right = card.querySelector('.editorial-callout-header-right');
    if (!right || right.querySelector('.editorial-callout-stale')) return;
    const badge = document.createElement('span');
    badge.className = 'editorial-callout-stale';
    badge.textContent = isKorean ? (ageDays + '일 경과') : (ageDays + 'd · overdue');
    badge.title = 'Open for more than 14 days (Book Gardening TTL)';
    right.insertBefore(badge, right.firstChild);
  });
}

function syncAnnouncementBarState() {
  const bar = document.getElementById('announcementBar');
  const annMeta = document.querySelector('meta[name="ghostbook-announcement-id"]');
  const annId = (bar && bar.getAttribute('data-announcement-id')) || (annMeta && annMeta.getAttribute('content')) || '';
  if (!annId) return;
  const dismissed = safeGetStudioStorage('ghostbook_announcement_dismissed') === annId;
  if (dismissed) {
    document.documentElement.setAttribute('data-announcement-dismissed', 'true');
    if (bar) bar.hidden = true;
  } else {
    document.documentElement.removeAttribute('data-announcement-dismissed');
    if (bar) bar.hidden = false;
  }
}

let syncBoardViewOnRestore = null;

window.addEventListener('pageshow', (ev) => {
  if (!ev.persisted) return;
  closeMobileSidebar();
  clearSlidesOnlyPrintMode();
  setReaderTheme(safeGetStudioStorage('ghostbook_theme') || 'system');
  syncAnnouncementBarState();
  if (typeof ghostbookLightboxDialog !== 'undefined' && ghostbookLightboxDialog && ghostbookLightboxDialog.open) {
    ghostbookLightboxDialog.close();
  }
  if (typeof syncBoardViewOnRestore === 'function') {
    syncBoardViewOnRestore();
  }
  requestAnimationFrame(scrollActiveSidebarItemIntoView);
});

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
      if (!btn.dataset.origLabel) {
        btn.dataset.origLabel = btn.textContent;
      }
      const doneLabel = btn.getAttribute('data-label-copied') || '✓ Permalink Copied';
      btn.textContent = doneLabel;
      if (btn._copyResetTimer) clearTimeout(btn._copyResetTimer);
      btn._copyResetTimer = setTimeout(() => {
        btn.textContent = btn.dataset.origLabel;
        btn._copyResetTimer = null;
      }, 1600);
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
let ghostbookLightboxNav = null;
let ghostbookLightboxPrevBtn = null;
let ghostbookLightboxNextBtn = null;
let ghostbookLightboxCounter = null;
let ghostbookLightboxCloseBtn = null;
let ghostbookLightboxTrigger = null;
let ghostbookLightboxSeq = 0;
let ghostbookSlideDeckItems = [];
let ghostbookSlideDeckIndex = -1;
let ghostbookHudIdleTimer = null;
let ghostbookSwipeStartX = 0;
let ghostbookSwipeStartY = 0;
let ghostbookSwipeStartTime = 0;
let ghostbookSwipeMulti = false;
let ghostbookSuppressBackdropCloseUntil = 0;

function isCoarseTouchPointer() {
  return !!(window.matchMedia && window.matchMedia('(pointer: coarse)').matches);
}

function clearSlideHudIdleTimer() {
  if (ghostbookHudIdleTimer) {
    clearTimeout(ghostbookHudIdleTimer);
    ghostbookHudIdleTimer = null;
  }
}

function wakeSlideHud(delayMs) {
  if (!ghostbookLightboxDialog || !ghostbookLightboxDialog.open || !ghostbookLightboxDialog.classList.contains('is-slide-lightbox')) {
    return;
  }
  const wait = (typeof delayMs === 'number' && delayMs > 0) ? delayMs : (isCoarseTouchPointer() ? 2500 : 1000);
  ghostbookLightboxDialog.classList.remove('hud-idle');
  clearSlideHudIdleTimer();
  ghostbookHudIdleTimer = setTimeout(() => {
    if (ghostbookLightboxDialog && ghostbookLightboxDialog.open && ghostbookLightboxDialog.classList.contains('is-slide-lightbox')) {
      ghostbookLightboxDialog.classList.add('hud-idle');
    }
  }, wait);
}

function ensureGhostbookLightbox() {
  if (ghostbookLightboxDialog) return ghostbookLightboxDialog;
  const dlg = document.createElement('dialog');
  dlg.className = 'ghostbook-lightbox';
  dlg.setAttribute('aria-label', 'Enlarged figure');
  dlg.setAttribute('tabindex', '-1');

  const toolbar = document.createElement('div');
  toolbar.className = 'lightbox-toolbar';

  const nav = document.createElement('div');
  nav.className = 'lightbox-nav';
  nav.hidden = true;

  const prevBtn = document.createElement('button');
  prevBtn.type = 'button';
  prevBtn.className = 'lightbox-nav-btn';
  prevBtn.setAttribute('data-slide-nav', 'prev');
  prevBtn.setAttribute('aria-label', 'Previous slide');
  prevBtn.textContent = '←';
  prevBtn.addEventListener('click', () => { stepGhostbookSlideDeck(-1); });

  const counter = document.createElement('span');
  counter.className = 'lightbox-nav-counter';

  const nextBtn = document.createElement('button');
  nextBtn.type = 'button';
  nextBtn.className = 'lightbox-nav-btn';
  nextBtn.setAttribute('data-slide-nav', 'next');
  nextBtn.setAttribute('aria-label', 'Next slide');
  nextBtn.textContent = '→';
  nextBtn.addEventListener('click', () => { stepGhostbookSlideDeck(1); });

  nav.appendChild(prevBtn);
  nav.appendChild(counter);
  nav.appendChild(nextBtn);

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

  toolbar.appendChild(nav);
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
    if (ev.target === dlg) {
      if (Date.now() < ghostbookSuppressBackdropCloseUntil) return;
      dlg.close();
    }
  });
  dlg.addEventListener('mousemove', () => { wakeSlideHud(1000); });
  dlg.addEventListener('touchstart', (ev) => {
    if (!dlg.open || !dlg.classList.contains('is-slide-lightbox')) return;
    const wasIdle = dlg.classList.contains('hud-idle');
    wakeSlideHud(2500);
    const inToolbar = !!(ev.target && ev.target.closest && ev.target.closest('.lightbox-toolbar'));
    if (wasIdle && !inToolbar) {
      ghostbookSuppressBackdropCloseUntil = Date.now() + 400;
    }
    if (ev.touches && ev.touches.length === 1 && !inToolbar) {
      ghostbookSwipeStartX = ev.touches[0].clientX;
      ghostbookSwipeStartY = ev.touches[0].clientY;
      ghostbookSwipeStartTime = Date.now();
      ghostbookSwipeMulti = false;
    } else {
      ghostbookSwipeStartTime = 0;
      ghostbookSwipeMulti = true;
    }
  }, { passive: true });
  dlg.addEventListener('touchmove', (ev) => {
    if (ev.touches && ev.touches.length > 1) {
      ghostbookSwipeMulti = true;
      ghostbookSwipeStartTime = 0;
    }
  }, { passive: true });
  dlg.addEventListener('touchend', (ev) => {
    if (!dlg.open || !dlg.classList.contains('is-slide-lightbox') || ghostbookSwipeMulti || ghostbookSwipeStartTime <= 0) {
      ghostbookSwipeStartTime = 0;
      return;
    }
    const elapsed = Date.now() - ghostbookSwipeStartTime;
    ghostbookSwipeStartTime = 0;
    if (elapsed > 800 || !ev.changedTouches || ev.changedTouches.length !== 1) return;
    const dx = ev.changedTouches[0].clientX - ghostbookSwipeStartX;
    const dy = ev.changedTouches[0].clientY - ghostbookSwipeStartY;
    if (Math.abs(dx) >= 45 && Math.abs(dx) > Math.abs(dy) * 1.4 && ghostbookSlideDeckItems.length > 1) {
      ghostbookSuppressBackdropCloseUntil = Date.now() + 400;
      stepGhostbookSlideDeck(dx < 0 ? 1 : -1);
      wakeSlideHud(2500);
    }
  }, { passive: true });
  dlg.addEventListener('touchcancel', () => {
    ghostbookSwipeStartTime = 0;
    ghostbookSwipeMulti = false;
  }, { passive: true });
  dlg.addEventListener('close', () => {
    clearSlideHudIdleTimer();
    ghostbookSwipeStartTime = 0;
    ghostbookSwipeMulti = false;
    ghostbookSuppressBackdropCloseUntil = 0;
    dlg.classList.remove('is-slide-lightbox', 'hud-idle');
    closeBtn.textContent = '× Close';
    stage.innerHTML = '';
    caption.textContent = '';
    standaloneLink.hidden = true;
    standaloneLink.removeAttribute('href');
    nav.hidden = true;
    counter.textContent = '';
    ghostbookSlideDeckItems = [];
    ghostbookSlideDeckIndex = -1;
    const triggerToRestore = ghostbookLightboxTrigger;
    ghostbookLightboxTrigger = null;
    if (triggerToRestore && typeof triggerToRestore.focus === 'function') {
      triggerToRestore.focus();
      requestAnimationFrame(() => {
        if (document.activeElement === document.body && triggerToRestore.isConnected) {
          triggerToRestore.focus();
        }
      });
    }
  });

  document.body.appendChild(dlg);
  ghostbookLightboxDialog = dlg;
  ghostbookLightboxStage = stage;
  ghostbookLightboxCaption = caption;
  ghostbookLightboxStandaloneLink = standaloneLink;
  ghostbookLightboxNav = nav;
  ghostbookLightboxPrevBtn = prevBtn;
  ghostbookLightboxNextBtn = nextBtn;
  ghostbookLightboxCounter = counter;
  ghostbookLightboxCloseBtn = closeBtn;
  return dlg;
}

function buildLightboxImageNode(img, isSVGFigure, isSlide) {
  const clone = document.createElement('img');
  clone.src = img.currentSrc || img.src;
  clone.alt = img.getAttribute('alt') || 'figure';
  if (isSVGFigure) {
    clone.className = 'lightbox-svg-img';
    const nw = img.naturalWidth || 0;
    const nh = img.naturalHeight || 0;
    let aspect = isSlide ? (16 / 9) : 0;
    if (nw > 0 && nh > 0) {
      aspect = Math.min(4.0, Math.max(0.25, nw / nh));
    }
    if (aspect > 0) {
      clone.style.setProperty('--svg-aspect', aspect.toFixed(4));
    }
  }
  return clone;
}

function renderSlideDeckAt(index) {
  if (!ghostbookSlideDeckItems.length) return;
  const clamped = Math.max(0, Math.min(ghostbookSlideDeckItems.length - 1, index));
  ghostbookSlideDeckIndex = clamped;
  const item = ghostbookSlideDeckItems[clamped];
  const total = ghostbookSlideDeckItems.length;
  const clone = buildLightboxImageNode(item.img, true, true);
  ghostbookLightboxStage.innerHTML = '';
  ghostbookLightboxStage.appendChild(clone);

  ghostbookLightboxStandaloneLink.hidden = true;
  ghostbookLightboxStandaloneLink.removeAttribute('href');

  if (total > 1) {
    ghostbookLightboxNav.hidden = false;
    ghostbookLightboxCounter.textContent = (clamped + 1) + ' / ' + total;
    ghostbookLightboxPrevBtn.disabled = clamped === 0;
    ghostbookLightboxNextBtn.disabled = clamped === total - 1;
  } else {
    ghostbookLightboxNav.hidden = true;
    ghostbookLightboxCounter.textContent = '';
  }
  ghostbookLightboxCaption.textContent = '';
  ghostbookLightboxCaption.hidden = true;
  wakeSlideHud();
}

function stepGhostbookSlideDeck(delta) {
  if (ghostbookSlideDeckItems.length <= 1 || ghostbookSlideDeckIndex < 0) return;
  const next = ghostbookSlideDeckIndex + delta;
  if (next < 0 || next >= ghostbookSlideDeckItems.length) return;
  renderSlideDeckAt(next);
}

function openSlideInLightbox(targetFig, triggerEl) {
  const dlg = ensureGhostbookLightbox();
  if (typeof dlg.showModal !== 'function') return;
  const scope = document.getElementById('chapterProse') || document;
  const slideFigs = Array.from(scope.querySelectorAll('.svg-figure.svg-figure-slide'));
  const items = [];
  let startIdx = 0;
  slideFigs.forEach((fig) => {
    const img = fig.querySelector('img.svg-figure-img');
    if (!img) return;
    if (fig === targetFig) {
      startIdx = items.length;
    }
    items.push({
      fig,
      img,
      alt: img.getAttribute('alt') || 'Slide',
      title: (fig.getAttribute('data-svg-title') || '').trim(),
      svgURL: fig.getAttribute('data-svg-url') || ''
    });
  });
  if (!items.length) return;
  ghostbookLightboxTrigger = triggerEl;
  ghostbookSlideDeckItems = items;
  dlg.classList.add('is-slide-lightbox');
  dlg.classList.remove('hud-idle');
  if (ghostbookLightboxCloseBtn) ghostbookLightboxCloseBtn.textContent = '×';
  renderSlideDeckAt(startIdx);
  if (!dlg.open) {
    dlg.showModal();
  }
  dlg.focus({ preventScroll: true });
  wakeSlideHud();
}

function namespaceClonedSVGIds(svgEl, prefix) {
  const idMap = new Map();
  const withIds = [];
  if (svgEl.hasAttribute('id')) withIds.push(svgEl);
  svgEl.querySelectorAll('[id]').forEach((el) => {
    withIds.push(el);
  });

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
  clearSlideHudIdleTimer();
  dlg.classList.remove('is-slide-lightbox', 'hud-idle');
  ghostbookSlideDeckItems = [];
  ghostbookSlideDeckIndex = -1;
  if (ghostbookLightboxNav) ghostbookLightboxNav.hidden = true;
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
  const slideFigs = Array.from(document.querySelectorAll('.svg-figure.svg-figure-slide'));
  const totalSlides = slideFigs.length;
  let slideOrder = 0;

  document.querySelectorAll('.svg-figure').forEach((fig, i) => {
    const rawIdx = parseInt(fig.getAttribute('data-svg-index') || '', 10);
    const idx = Number.isFinite(rawIdx) && rawIdx > 0 ? rawIdx : (i + 1);
    const svgURL = buildSVGFigureURL(idx);
    fig.setAttribute('data-svg-index', String(idx));
    fig.setAttribute('data-svg-url', svgURL);

    if (fig.classList.contains('svg-figure-slide')) {
      slideOrder++;
      const slidePos = slideOrder;
      let bar = fig.querySelector('figcaption.svg-slide-bar');
      if (!bar) {
        bar = document.createElement('figcaption');
        bar.className = 'svg-slide-bar';

        const meta = document.createElement('span');
        meta.className = 'svg-slide-meta';

        const counter = document.createElement('span');
        counter.className = 'svg-slide-counter';
        counter.textContent = totalSlides > 1 ? ('Slide ' + slidePos + ' / ' + totalSlides) : 'Slide';
        meta.appendChild(counter);

        const img = fig.querySelector('img.svg-figure-img');
        const titleText = (fig.getAttribute('data-svg-title') || (img ? img.getAttribute('alt') : '') || '').trim();
        if (titleText && titleText !== 'Vector figure') {
          const titleSpan = document.createElement('span');
          titleSpan.className = 'svg-slide-title';
          titleSpan.textContent = titleText;
          meta.appendChild(titleSpan);
        }

        const actions = document.createElement('span');
        actions.className = 'svg-slide-actions';

        const presentBtn = document.createElement('button');
        presentBtn.type = 'button';
        presentBtn.className = 'svg-slide-btn svg-slide-present-btn';
        presentBtn.textContent = '⤢ Present';
        presentBtn.title = 'Open full-screen slide view';
        presentBtn.setAttribute('aria-label', 'Present slide ' + slidePos + ' full screen');
        presentBtn.addEventListener('click', () => {
          openSlideInLightbox(fig, presentBtn);
        });

        const badge = document.createElement('a');
        badge.className = 'svg-slide-btn svg-expand-badge';
        badge.href = svgURL;
        badge.textContent = '↗ Open SVG';
        badge.title = 'Open standalone SVG (' + svgURL + ')';

        actions.appendChild(presentBtn);
        actions.appendChild(badge);
        bar.appendChild(meta);
        bar.appendChild(actions);
        fig.appendChild(bar);
      } else {
        const badge = bar.querySelector('a.svg-expand-badge');
        if (badge) {
          badge.href = svgURL;
          badge.title = 'Open standalone SVG (' + svgURL + ')';
        }
      }
      return;
    }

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
      const fig = img.closest('figure');
      if (fig && fig.classList.contains('svg-figure-slide')) {
        openSlideInLightbox(fig, img);
        return;
      }
      const isSVGFigure = !!(fig && fig.classList.contains('svg-figure'));
      const clone = buildLightboxImageNode(img, isSVGFigure, false);
      const cap = fig ? fig.querySelector('figcaption:not(.svg-slide-bar)') : null;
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
  if (ghostbookLightboxDialog && ghostbookLightboxDialog.open && ghostbookLightboxDialog.classList.contains('is-slide-lightbox') && ghostbookSlideDeckItems.length > 1) {
    if (e.key === 'ArrowLeft' || e.key === 'PageUp') {
      e.preventDefault();
      stepGhostbookSlideDeck(-1);
      return;
    }
    if (e.key === 'ArrowRight' || e.key === 'PageDown') {
      e.preventDefault();
      stepGhostbookSlideDeck(1);
      return;
    }
    if (e.key === 'Home') {
      e.preventDefault();
      renderSlideDeckAt(0);
      return;
    }
    if (e.key === 'End') {
      e.preventDefault();
      renderSlideDeckAt(ghostbookSlideDeckItems.length - 1);
      return;
    }
    if (e.key === ' ' && !(e.target && e.target.closest && e.target.closest('button, a, input, textarea, select'))) {
      e.preventDefault();
      stepGhostbookSlideDeck(1);
      return;
    }
  }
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

function initBoardInteractions() {
  const kanbanView = document.getElementById('boardKanbanView');
  const tableView = document.getElementById('boardTableView');
  if (!kanbanView && !tableView) return;

  const searchInput = document.getElementById('boardSearchInput');
  const chapterSelect = document.getElementById('boardChapterSelect');
  const overdueToggle = document.getElementById('boardOverdueToggle');
  const ownerPills = Array.from(document.querySelectorAll('.board-owner-chip'));
  const viewButtons = Array.from(document.querySelectorAll('.board-view-btn'));
  const statOpenTotal = document.getElementById('statOpenTotal');
  const statTodoTotal = document.getElementById('statTodoTotal');
  const statCommentTotal = document.getElementById('statCommentTotal');
  const statQuestionTotal = document.getElementById('statQuestionTotal');
  const statOverdueTotal = document.getElementById('statOverdueTotal');
  const statResolvedTotal = document.getElementById('statResolvedTotal');
  const liveStatus = document.getElementById('boardFilterLiveStatus');

  let activeOwner = '';
  let onlyOverdue = false;
  let activeView = 'kanban';

  const params = new URLSearchParams(window.location.search);
  if (params.get('owner')) {
    activeOwner = params.get('owner').toLowerCase().trim();
    ownerPills.forEach((p) => {
      const isSelected = (p.getAttribute('data-owner') || '') === activeOwner;
      p.classList.toggle('active', isSelected);
      p.setAttribute('aria-pressed', String(isSelected));
    });
  }
  if (params.get('chapter') && chapterSelect) {
    chapterSelect.value = params.get('chapter');
  }
  if (params.get('overdue') === '1' && overdueToggle) {
    onlyOverdue = true;
    overdueToggle.setAttribute('aria-pressed', 'true');
  }
  if (params.get('view') === 'list' || params.get('view') === 'kanban') {
    activeView = params.get('view');
  } else {
    const savedBoardView = safeGetStudioStorage('ghostbook_board_view');
    if (savedBoardView === 'list' || savedBoardView === 'kanban') {
      activeView = savedBoardView;
    }
  }

  function syncBoardURL() {
    try {
      const next = new URLSearchParams();
      if (activeOwner) next.set('owner', activeOwner);
      if (chapterSelect && chapterSelect.value) next.set('chapter', chapterSelect.value);
      if (onlyOverdue) next.set('overdue', '1');
      if (activeView === 'list') next.set('view', 'list');
      if (searchInput && searchInput.value.trim()) next.set('q', searchInput.value.trim());
      const qs = next.toString();
      const target = window.location.pathname + (qs ? '?' + qs : '');
      window.history.replaceState(null, '', target);
    } catch (_) {}
  }

  if (params.get('q') && searchInput) {
    searchInput.value = params.get('q');
  }

  function applyBoardView(mode, persist) {
    activeView = mode === 'list' ? 'list' : 'kanban';
    if (persist) {
      safeSetStudioStorage('ghostbook_board_view', activeView);
    }
    if (kanbanView) kanbanView.hidden = activeView === 'list';
    if (tableView) tableView.hidden = activeView !== 'list';
    viewButtons.forEach((btn) => {
      const isSelected = btn.getAttribute('data-board-view') === activeView;
      btn.classList.toggle('active', isSelected);
      btn.setAttribute('aria-pressed', String(isSelected));
    });
    if (persist) {
      syncBoardURL();
    }
  }

  function matchesFilter(el) {
    const q = searchInput ? searchInput.value.trim().toLowerCase() : '';
    const ch = chapterSelect ? chapterSelect.value : '';
    const itemChapter = el.getAttribute('data-chapter') || '';
    const itemOwners = (el.getAttribute('data-owners') || '').toLowerCase();
    const itemOverdue = el.getAttribute('data-overdue') === '1';
    const itemSearch = (el.getAttribute('data-search') || '').toLowerCase();
    const isResolved = el.getAttribute('data-board-card') === 'resolved';

    if (ch && itemChapter !== ch) return false;
    if (onlyOverdue && (!itemOverdue || isResolved)) return false;
    if (activeOwner && !itemOwners.includes('|' + activeOwner + '|')) return false;
    if (q && !itemSearch.includes(q)) return false;
    return true;
  }

  function applyBoardFilters() {
    const colCounts = { TODO: 0, Comment: 0, Question: 0, Resolved: 0 };
    let openVisible = 0;
    let overdueVisible = 0;

    document.querySelectorAll('[data-board-card]').forEach((card) => {
      const show = matchesFilter(card);
      card.hidden = !show;
      if (show) {
        const isRes = card.getAttribute('data-board-card') === 'resolved';
        if (isRes) {
          colCounts.Resolved++;
        } else {
          const kind = card.getAttribute('data-kind') || 'Comment';
          colCounts[kind] = (colCounts[kind] || 0) + 1;
          openVisible++;
          if (card.getAttribute('data-overdue') === '1') {
            overdueVisible++;
          }
        }
      }
    });

    let visibleTableRows = 0;
    document.querySelectorAll('[data-board-row]').forEach((row) => {
      const show = matchesFilter(row);
      row.hidden = !show;
      if (show) visibleTableRows++;
    });
    const tableEmptyRow = document.getElementById('boardTableEmptyRow');
    if (tableEmptyRow) {
      tableEmptyRow.hidden = visibleTableRows > 0;
    }

    Object.keys(colCounts).forEach((colKey) => {
      const countEl = document.querySelector('[data-col-count="' + colKey + '"]');
      if (countEl) countEl.textContent = String(colCounts[colKey]);
      const emptyEl = document.querySelector('[data-col-empty="' + colKey + '"]');
      if (emptyEl) emptyEl.hidden = colCounts[colKey] > 0;
    });
    if (statOpenTotal) statOpenTotal.textContent = String(openVisible);
    if (statTodoTotal) statTodoTotal.textContent = String(colCounts.TODO);
    if (statCommentTotal) statCommentTotal.textContent = String(colCounts.Comment);
    if (statQuestionTotal) statQuestionTotal.textContent = String(colCounts.Question);
    if (statOverdueTotal) statOverdueTotal.textContent = String(overdueVisible);
    if (statResolvedTotal) statResolvedTotal.textContent = String(colCounts.Resolved);
    if (liveStatus) {
      liveStatus.textContent = openVisible + ' open, ' + colCounts.Resolved + ' resolved';
    }
  }

  ownerPills.forEach((pill) => {
    pill.addEventListener('click', () => {
      activeOwner = (pill.getAttribute('data-owner') || '').toLowerCase();
      ownerPills.forEach((p) => {
        const isSelected = p === pill;
        p.classList.toggle('active', isSelected);
        p.setAttribute('aria-pressed', String(isSelected));
      });
      applyBoardFilters();
      syncBoardURL();
    });
  });

  if (searchInput) searchInput.addEventListener('input', () => { applyBoardFilters(); syncBoardURL(); });
  if (chapterSelect) chapterSelect.addEventListener('change', () => { applyBoardFilters(); syncBoardURL(); });
  if (overdueToggle) {
    overdueToggle.addEventListener('click', () => {
      onlyOverdue = !onlyOverdue;
      overdueToggle.setAttribute('aria-pressed', onlyOverdue ? 'true' : 'false');
      applyBoardFilters();
      syncBoardURL();
    });
  }

  viewButtons.forEach((btn) => {
    btn.addEventListener('click', () => applyBoardView(btn.getAttribute('data-board-view') || 'kanban', true));
  });

  document.querySelectorAll('.board-copy-btn').forEach((btn) => {
    btn.addEventListener('click', () => {
      const text = btn.getAttribute('data-copy-prompt') || '';
      if (!text) return;
      copyTextToClipboard(text, () => {
        const orig = btn.getAttribute('data-label-default') || btn.dataset.origLabel || 'Copy AI Prompt';
        btn.dataset.origLabel = orig;
        const done = btn.getAttribute('data-label-copied') || 'Copied';
        btn.textContent = done;
        btn.classList.add('copied');
        if (btn._copyResetTimer) clearTimeout(btn._copyResetTimer);
        btn._copyResetTimer = setTimeout(() => {
          btn.textContent = orig;
          btn.classList.remove('copied');
          btn._copyResetTimer = null;
        }, 1600);
      });
    });
  });

  syncBoardViewOnRestore = () => {
    const curParams = new URLSearchParams(window.location.search);
    if (curParams.get('view') === 'list' || curParams.get('view') === 'kanban') {
      applyBoardView(curParams.get('view'), false);
      return;
    }
    const saved = safeGetStudioStorage('ghostbook_board_view');
    if (saved === 'list' || saved === 'kanban') {
      applyBoardView(saved, false);
    }
  };

  applyBoardView(activeView);
  applyBoardFilters();
}

let savedSlidesPrintDocumentTitle = null;

function buildCleanSlidesPrintTitle() {
  const rawChapterTitle = (document.body && document.body.getAttribute('data-active-title')) || '';
  let candidate = rawChapterTitle.trim();
  if (!candidate) {
    candidate = String(document.title || '').split(' · ')[0].trim();
  }
  const stripped = candidate.replace(/^(?:\[\s*draft\s*\]|draft\s*[:\-–—])\s*/i, '').trim();
  return stripped || candidate || document.title;
}

function clearSlidesOnlyPrintMode() {
  document.body.classList.remove('print-slides-only');
  const styleEl = document.getElementById('ghostbookSlidesOnlyPageStyle');
  if (styleEl && styleEl.parentNode) {
    styleEl.parentNode.removeChild(styleEl);
  }
  if (savedSlidesPrintDocumentTitle !== null) {
    document.title = savedSlidesPrintDocumentTitle;
    savedSlidesPrintDocumentTitle = null;
  }
}

function printSlidesOnly() {
  clearSlidesOnlyPrintMode();
  const cleanTitle = buildCleanSlidesPrintTitle();
  if (cleanTitle && cleanTitle !== document.title) {
    savedSlidesPrintDocumentTitle = document.title;
    document.title = cleanTitle;
  }
  const pageStyle = document.createElement('style');
  pageStyle.id = 'ghostbookSlidesOnlyPageStyle';
  pageStyle.textContent = '@media print { @page { size: 10in 5.625in; margin: 0; @top-left { content: none; } @top-center { content: none; } @top-right { content: none; } @bottom-left { content: none; } @bottom-center { content: none; } @bottom-right { content: none; } } body.print-slides-only .print-slides-deck { page: auto !important; } }';
  document.head.appendChild(pageStyle);
  document.body.classList.add('print-slides-only');
  let cleaned = false;
  let printMql = null;
  const onMediaChange = (ev) => {
    if (!ev.matches) cleanup();
  };
  const cleanup = () => {
    if (cleaned) return;
    cleaned = true;
    clearSlidesOnlyPrintMode();
    window.removeEventListener('afterprint', cleanup);
    if (printMql && typeof printMql.removeEventListener === 'function') {
      printMql.removeEventListener('change', onMediaChange);
    }
  };
  window.addEventListener('afterprint', cleanup);
  if (window.matchMedia) {
    printMql = window.matchMedia('print');
    if (typeof printMql.addEventListener === 'function') {
      printMql.addEventListener('change', onMediaChange);
    }
  }
  window.print();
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
    syncSidebarToggleAria();
    window.addEventListener('resize', syncSidebarToggleAria);
  }
  document.querySelectorAll('.toc-part-header').forEach((headerEl) => {
    headerEl.addEventListener('click', () => toggleTocPart(headerEl));
  });
  const copyPermalinkBtn = document.getElementById('btnCopyPermalink');
  if (copyPermalinkBtn) {
    copyPermalinkBtn.addEventListener('click', copyChapterPermalink);
  }
  const printChapterBtn = document.getElementById('btnChapterPrint');
  if (printChapterBtn) {
    printChapterBtn.addEventListener('click', () => {
      clearSlidesOnlyPrintMode();
      window.print();
    });
  }
  const printSlidesBtn = document.getElementById('btnChapterPrintSlides');
  if (printSlidesBtn) {
    printSlidesBtn.addEventListener('click', printSlidesOnly);
  }
  initBoardInteractions();
  const announcementDismissBtn = document.getElementById('announcementDismissBtn');
  if (announcementDismissBtn) {
    announcementDismissBtn.addEventListener('click', () => {
      const bar = document.getElementById('announcementBar');
      const annId = bar ? (bar.getAttribute('data-announcement-id') || '') : '';
      if (annId) {
        safeSetStudioStorage('ghostbook_announcement_dismissed', annId);
      }
      document.documentElement.setAttribute('data-announcement-dismissed', 'true');
      if (bar) {
        bar.hidden = true;
      }
    });
  }
  document.querySelectorAll('[data-stop-propagation="true"]').forEach((el) => {
    el.addEventListener('click', (ev) => ev.stopPropagation());
  });
}

document.addEventListener('DOMContentLoaded', async () => {
  initStudioEventBindings();
  initTocFolding();
  scrollActiveSidebarItemIntoView();
  annotateStaleEditorialCallouts();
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
