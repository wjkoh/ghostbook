package server_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/server"
	"github.com/wjkoh/ghostbook/internal/store"
)

func (c *cdpClient) screenshotWithOptions(t *testing.T, outPath string, fullPage bool) {
	t.Helper()
	if outPath == "" {
		return
	}
	params := map[string]any{"format": "png"}
	if fullPage {
		params["captureBeyondViewport"] = true
	}
	raw, err := c.call("Page.captureScreenshot", params)
	if err != nil {
		t.Fatalf("captureScreenshot(%s): %v", outPath, err)
	}
	var res struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("unmarshal screenshot: %v", err)
	}
	pngBytes, err := base64.StdEncoding.DecodeString(res.Data)
	if err != nil {
		t.Fatalf("decode screenshot base64: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatalf("mkdir screenshot dir: %v", err)
	}
	if err := os.WriteFile(outPath, pngBytes, 0o644); err != nil {
		t.Fatalf("write screenshot %s: %v", outPath, err)
	}
}

// TestDemoVisualAudit_AllPages runs headless Chrome against a live SeedDemoBook instance,
// auditing every Ghostbook page across Light, Sepia, Dark, Desktop (1440px, 1180px), and
// Mobile (390px) viewports for overflow, rendering errors, and external network leaks.
// Set DEMO_VISUAL_QA_DIR=/path/to/dir to export PNG screenshots for visual inspection.
func TestDemoVisualAudit_AllPages(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	st, err := store.Open(filepath.Join(tmp, "book_studio.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	var ts *httptest.Server
	eng, err := engine.NewBookEngineWithConfig(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090", engine.EngineConfig{
		BookTitle:         "Atlas Systems Handbook",
		BookKicker:        "Interactive Demo",
		MCPName:           "ghostbook-demo",
		InitialCommitTime: time.Now().UTC().Truncate(time.Second).Add(-120 * time.Hour),
	})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	demoRes, err := engine.SeedDemoBook(ctx, eng)
	if err != nil {
		t.Fatalf("SeedDemoBook: %v", err)
	}

	ts = httptest.NewServer(server.NewHTTPHandler(eng, server.HTTPHandlerOptions{}))
	t.Cleanup(ts.Close)

	shotDir := os.Getenv("DEMO_VISUAL_QA_DIR")
	shot := func(name string) string {
		if shotDir == "" {
			return ""
		}
		return filepath.Join(shotDir, name)
	}

	cdp := startChromeCDP(t, ts.URL+"/")

	assertNoOverflow := func(label string) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sw = document.documentElement.scrollWidth;
			const cw = document.documentElement.clientWidth;
			if (sw > cw) return 'overflow:' + sw + '>' + cw;
			return 'ok';
		})()`)
		if res != "ok" {
			t.Errorf("%s horizontal overflow: %s", label, res)
		}
	}

	aliceAuth := demoRes.Authors[0].AuthIdentifier()
	diagramPath := fmt.Sprintf("/chapters/%s/rev/%s/diagrams/1", demoRes.DiagramChapterSlug, demoRes.DiagramChapterSHA)

	// 1. Home / Timeline (Light, Sepia, Dark, Mobile)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/")
	cdp.eval(t, `setReaderTheme('light')`)
	time.Sleep(150 * time.Millisecond)
	assertNoOverflow("home-desktop-light")
	cdp.screenshotWithOptions(t, shot("01-home-light-full.png"), true)

	cdp.eval(t, `setReaderTheme('sepia')`)
	time.Sleep(120 * time.Millisecond)
	cdp.screenshotWithOptions(t, shot("01-home-sepia.png"), false)

	cdp.eval(t, `setReaderTheme('dark')`)
	time.Sleep(120 * time.Millisecond)
	cdp.screenshotWithOptions(t, shot("01-home-dark.png"), false)

	cdp.eval(t, `setReaderTheme('light')`)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/")
	assertNoOverflow("home-mobile")
	cdp.screenshotWithOptions(t, shot("01-home-mobile-full.png"), true)

	// 1b. Introduction (/chapters/00-intro)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/chapters/00-intro")
	time.Sleep(250 * time.Millisecond)
	assertNoOverflow("intro-desktop-light")
	cdp.screenshotWithOptions(t, shot("01b-intro-light-full.png"), true)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/chapters/00-intro")
	time.Sleep(200 * time.Millisecond)
	assertNoOverflow("intro-mobile")
	cdp.screenshotWithOptions(t, shot("01b-intro-mobile-full.png"), true)

	// 2. Chapter 1: Architecture (Mermaid flowchart + sequenceDiagram + table + callout)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/chapters/01-system-architecture")
	time.Sleep(450 * time.Millisecond)
	assertNoOverflow("ch1-desktop-light")
	if svgs := cdp.evalString(t, `String(document.querySelectorAll('.mermaid-container svg').length)`); svgs != "2" {
		t.Errorf("expected 2 rendered Mermaid SVGs in Chapter 1, got %s", svgs)
	}
	if figOK := cdp.evalString(t, `(() => {
		const fig = document.querySelector('#chapterProse figure.svg-figure[data-svg-index="1"]');
		const img = fig ? fig.querySelector('img.svg-figure-img') : null;
		const badge = fig ? fig.querySelector('a.svg-expand-badge') : null;
		const href = badge ? (badge.getAttribute('href') || '') : '';
		return String(!!(img && img.complete && img.naturalWidth > 0 && img.getAttribute('data-zoomable') === 'true' && href.includes('/figures/1.svg')));
	})()`); figOK != "true" {
		t.Errorf("expected Chapter 1 zoomable fenced SVG figure and standalone badge to load cleanly, got %s", figOK)
	}
	cdp.screenshotWithOptions(t, shot("02-chapter1-light-full.png"), true)

	cdp.eval(t, `setReaderTheme('dark')`)
	time.Sleep(200 * time.Millisecond)
	cdp.screenshotWithOptions(t, shot("02-chapter1-dark-full.png"), true)

	cdp.eval(t, `setReaderTheme('light')`)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/chapters/01-system-architecture")
	time.Sleep(350 * time.Millisecond)
	assertNoOverflow("ch1-mobile")
	cdp.screenshotWithOptions(t, shot("02-chapter1-mobile.png"), true)
	cdp.eval(t, `toggleSidebar()`)
	time.Sleep(250 * time.Millisecond)
	cdp.screenshotWithOptions(t, shot("02-chapter1-mobile-toc.png"), false)
	cdp.eval(t, `closeMobileSidebar()`)

	// 2b. Section 1A: Regional Failover Runbook (/chapters/01a-failover-runbook)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/chapters/01a-failover-runbook")
	time.Sleep(200 * time.Millisecond)
	assertNoOverflow("ch1a-desktop-light")
	cdp.screenshotWithOptions(t, shot("02b-section1a-light-full.png"), true)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/chapters/01a-failover-runbook")
	time.Sleep(200 * time.Millisecond)
	assertNoOverflow("ch1a-mobile")
	cdp.screenshotWithOptions(t, shot("02b-section1a-mobile-full.png"), true)

	// 3. Chapter 2: Math (KaTeX) + Code Block + Table
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/chapters/02-agent-workflow")
	time.Sleep(350 * time.Millisecond)
	assertNoOverflow("ch2-desktop-light")
	if kErr := cdp.evalString(t, `String(document.querySelectorAll('.katex-error').length)`); kErr != "0" {
		t.Errorf("expected 0 KaTeX errors in Chapter 2, got %s", kErr)
	}
	cdp.screenshotWithOptions(t, shot("03-chapter2-light-full.png"), true)
	cdp.eval(t, `setReaderTheme('dark')`)
	time.Sleep(150 * time.Millisecond)
	cdp.screenshotWithOptions(t, shot("03-chapter2-dark.png"), false)
	cdp.eval(t, `setReaderTheme('light')`)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/chapters/02-agent-workflow")
	time.Sleep(300 * time.Millisecond)
	assertNoOverflow("ch2-mobile")
	cdp.screenshotWithOptions(t, shot("03-chapter2-mobile-full.png"), true)

	// 3b. Chapter 3: Lineage & Audit Trail (/chapters/03-lineage-and-audit)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/chapters/"+demoRes.RenamedToSlug)
	time.Sleep(200 * time.Millisecond)
	assertNoOverflow("ch3-desktop-light")
	cdp.screenshotWithOptions(t, shot("03b-chapter3-light-full.png"), true)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/chapters/"+demoRes.RenamedToSlug)
	time.Sleep(200 * time.Millisecond)
	assertNoOverflow("ch3-mobile")
	cdp.screenshotWithOptions(t, shot("03b-chapter3-mobile-full.png"), true)

	// 3c. Chapter 4: Single-Binary Deployment (/chapters/04-deployment-ops)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/chapters/04-deployment-ops")
	time.Sleep(250 * time.Millisecond)
	assertNoOverflow("ch4-desktop-light")
	if ch4SVG := cdp.evalString(t, `(() => {
		const fig = document.querySelector('#chapterProse figure.svg-figure[data-svg-index="1"]');
		const img = fig ? fig.querySelector('img.svg-figure-img') : null;
		const badge = fig ? fig.querySelector('a.svg-expand-badge') : null;
		return String(!!(img && img.complete && img.naturalWidth > 0 && badge && (badge.getAttribute('href') || '').includes('/figures/1.svg')));
	})()`); ch4SVG != "true" {
		t.Errorf("expected Chapter 4 fenced SVG deployment schematic to render cleanly, got %s", ch4SVG)
	}
	cdp.screenshotWithOptions(t, shot("03c-chapter4-light-full.png"), true)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/chapters/04-deployment-ops")
	time.Sleep(200 * time.Millisecond)
	assertNoOverflow("ch4-mobile")
	cdp.screenshotWithOptions(t, shot("03c-chapter4-mobile-full.png"), true)

	// 3d. Chapter 5: Executive Briefing Slides (/chapters/05-executive-slides)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/chapters/05-executive-slides")
	time.Sleep(300 * time.Millisecond)
	assertNoOverflow("ch5-slides-desktop-light")
	slideGeomRaw := cdp.evalString(t, `(() => {
		const slides = Array.from(document.querySelectorAll('#chapterProse figure.svg-figure.svg-figure-slide'));
		if (slides.length !== 2) return JSON.stringify({ err: 'count:' + slides.length });
		const s1 = slides[0];
		const img1 = s1.querySelector('img.svg-figure-img');
		const bar1 = s1.querySelector('figcaption.svg-slide-bar');
		const presentBtn = s1.querySelector('button.svg-slide-present-btn');
		const openBadge = s1.querySelector('a.svg-expand-badge');
		const s1Rect = s1.getBoundingClientRect();
		const imgRect = img1.getBoundingClientRect();
		const barRect = bar1.getBoundingClientRect();
		const pRect = document.querySelector('#chapterProse p').getBoundingClientRect();
		return JSON.stringify({
			figWidth: s1Rect.width,
			imgWidth: imgRect.width,
			proseWidth: pRect.width,
			barBelowImg: barRect.top >= imgRect.bottom - 1,
			hasPresent: !!presentBtn,
			hasOpenHref: !!(openBadge && (openBadge.getAttribute('href') || '').includes('/figures/1.svg')),
			loaded: !!(img1.complete && img1.naturalWidth === 960 && img1.naturalHeight === 540)
		});
	})()`)
	var slideGeom struct {
		Err         string  `json:"err"`
		FigWidth    float64 `json:"figWidth"`
		ImgWidth    float64 `json:"imgWidth"`
		ProseWidth  float64 `json:"proseWidth"`
		BarBelowImg bool    `json:"barBelowImg"`
		HasPresent  bool    `json:"hasPresent"`
		HasOpenHref bool    `json:"hasOpenHref"`
		Loaded      bool    `json:"loaded"`
	}
	if err := json.Unmarshal([]byte(slideGeomRaw), &slideGeom); err != nil {
		t.Fatalf("unmarshal ch5 slide geometry: %v (%s)", err, slideGeomRaw)
	}
	if slideGeom.Err != "" || !slideGeom.Loaded || !slideGeom.BarBelowImg || !slideGeom.HasPresent || !slideGeom.HasOpenHref {
		t.Errorf("ch5-slides invalid structure/loading: %+v", slideGeom)
	}
	if slideGeom.ImgWidth < 1040 || slideGeom.ImgWidth <= slideGeom.ProseWidth+300 {
		t.Errorf("ch5-slides expected full-width slide img > 1040px at 1440px viewport (prose=%.1f), got %.1f", slideGeom.ProseWidth, slideGeom.ImgWidth)
	}
	cdp.screenshotWithOptions(t, shot("03d-chapter5-slides-light-top.png"), false)
	cdp.screenshotWithOptions(t, shot("03d-chapter5-slides-light-full.png"), true)

	// Collapse sidebar at 1440px and verify slide widens cleanly up to ~1360px with zero overflow
	cdp.eval(t, `toggleSidebar()`)
	time.Sleep(250 * time.Millisecond)
	assertNoOverflow("ch5-slides-desktop-collapsed")
	collapsedWidthOK := cdp.evalString(t, `String(document.querySelector('#chapterProse figure.svg-figure-slide img.svg-figure-img').getBoundingClientRect().width >= 1300)`)
	if collapsedWidthOK != "true" {
		gotW := cdp.evalString(t, `String(Math.round(document.querySelector('#chapterProse figure.svg-figure-slide img.svg-figure-img').getBoundingClientRect().width))`)
		t.Errorf("ch5-slides expected collapsed-sidebar slide width >= 1300px, got %s", gotW)
	}
	cdp.screenshotWithOptions(t, shot("03d-chapter5-slides-collapsed.png"), false)
	cdp.eval(t, `toggleSidebar()`)
	time.Sleep(250 * time.Millisecond)

	// Open slide Present mode via Present button, verify full-viewport matte stage (~1408px at 1440x900), minimal pill (no SVG link or fullscreen button), hidden caption, and real 1s auto-fade to opacity 0
	slideLBOpen := cdp.evalString(t, `(() => {
		const btn = document.querySelector('#chapterProse figure.svg-figure-slide[data-svg-index="1"] button.svg-slide-present-btn');
		btn.click();
		const dlg = document.querySelector('dialog.ghostbook-lightbox');
		const img = dlg ? dlg.querySelector('.lightbox-stage img.lightbox-svg-img') : null;
		const nav = dlg ? dlg.querySelector('.lightbox-nav') : null;
		const counter = dlg ? dlg.querySelector('.lightbox-nav-counter') : null;
		const prev = dlg ? dlg.querySelector('button[data-slide-nav="prev"]') : null;
		const next = dlg ? dlg.querySelector('button[data-slide-nav="next"]') : null;
		const link = dlg ? dlg.querySelector('.lightbox-standalone-link') : null;
		const caption = dlg ? dlg.querySelector('.lightbox-caption') : null;
		return JSON.stringify({
			open: !!(dlg && dlg.open && dlg.classList.contains('is-slide-lightbox')),
			dlgFocused: document.activeElement === dlg,
			dlgWidth: dlg ? dlg.getBoundingClientRect().width : 0,
			imgWidth: img ? img.getBoundingClientRect().width : 0,
			navVisible: !!(nav && !nav.hidden),
			counter: counter ? counter.textContent : '',
			prevDisabled: !!(prev && prev.disabled),
			nextDisabled: !!(next && next.disabled),
			svgLinkHidden: !!(link && (link.hidden || getComputedStyle(link).display === 'none')),
			captionHidden: !!(caption && (caption.hidden || getComputedStyle(caption).display === 'none'))
		});
	})()`)
	var slideLB struct {
		Open          bool    `json:"open"`
		DlgFocused    bool    `json:"dlgFocused"`
		DlgWidth      float64 `json:"dlgWidth"`
		ImgWidth      float64 `json:"imgWidth"`
		NavVisible    bool    `json:"navVisible"`
		Counter       string  `json:"counter"`
		PrevDisabled  bool    `json:"prevDisabled"`
		NextDisabled  bool    `json:"nextDisabled"`
		SVGLinkHidden bool    `json:"svgLinkHidden"`
		CaptionHidden bool    `json:"captionHidden"`
	}
	if err := json.Unmarshal([]byte(slideLBOpen), &slideLB); err != nil {
		t.Fatalf("unmarshal slide lightbox state: %v (%s)", err, slideLBOpen)
	}
	if !slideLB.Open || !slideLB.DlgFocused || !slideLB.NavVisible || slideLB.Counter != "1 / 2" || !slideLB.PrevDisabled || slideLB.NextDisabled || !slideLB.SVGLinkHidden || !slideLB.CaptionHidden {
		t.Errorf("ch5-slides invalid initial present-mode deck state: %+v", slideLB)
	}
	if slideLB.DlgWidth < 1430 || slideLB.ImgWidth < 1380 {
		t.Errorf("ch5-slides expected full-viewport present mode (dlg>=1430px, img>=1380px at 1440x900), got dlg=%.1f img=%.1f", slideLB.DlgWidth, slideLB.ImgWidth)
	}
	cdp.screenshotWithOptions(t, shot("03d-chapter5-slides-lightbox.png"), false)

	// Verify 1-second HUD auto-fade actually drops computed opacity to 0 and ArrowRight wakes HUD & advances to 2 / 2
	time.Sleep(1400 * time.Millisecond)
	fadeState := cdp.evalString(t, `(() => {
		const dlg = document.querySelector('dialog.ghostbook-lightbox');
		const tb = dlg.querySelector('.lightbox-toolbar');
		return JSON.stringify({
			idle: dlg.classList.contains('hud-idle'),
			opacity: getComputedStyle(tb).opacity
		});
	})()`)
	if !strings.Contains(fadeState, `"idle":true`) || !strings.Contains(fadeState, `"opacity":"0"`) {
		t.Errorf("ch5-slides expected present-mode HUD to auto-fade to computed opacity 0 after 1s idle, got %s", fadeState)
	}
	cdp.pressKey(t, "ArrowRight", "ArrowRight", 39)
	time.Sleep(450 * time.Millisecond)
	step2 := cdp.evalString(t, `(() => {
		const dlg = document.querySelector('dialog.ghostbook-lightbox');
		const tb = dlg.querySelector('.lightbox-toolbar');
		const counter = dlg.querySelector('.lightbox-nav-counter').textContent;
		const prevDis = dlg.querySelector('button[data-slide-nav="prev"]').disabled;
		const nextDis = dlg.querySelector('button[data-slide-nav="next"]').disabled;
		const idle = dlg.classList.contains('hud-idle');
		const opacity = getComputedStyle(tb).opacity;
		const wokeHud = !idle && parseFloat(opacity) >= 0.99;
		const alt = dlg.querySelector('.lightbox-stage img.lightbox-svg-img')?.getAttribute('alt') || '';
		return JSON.stringify({ counter, prevDis, nextDis, wokeHud, idle, opacity, alt });
	})()`)
	if !strings.Contains(step2, `"2 / 2"`) || !strings.Contains(step2, `"prevDis":false`) || !strings.Contains(step2, `"nextDis":true`) || !strings.Contains(step2, `"wokeHud":true`) || !strings.Contains(step2, `Q4 Readiness Scorecard`) {
		t.Errorf("ch5-slides ArrowRight failed to wake HUD or advance to Slide 2 / 2: %s", step2)
	}
	cdp.pressKey(t, "ArrowLeft", "ArrowLeft", 37)
	time.Sleep(120 * time.Millisecond)
	step1Back := cdp.evalString(t, `document.querySelector('dialog.ghostbook-lightbox .lightbox-nav-counter').textContent`)
	if step1Back != "1 / 2" {
		t.Errorf("ch5-slides ArrowLeft failed to return to 1 / 2, got %q", step1Back)
	}
	cdp.pressKey(t, "Escape", "Escape", 27)
	time.Sleep(120 * time.Millisecond)
	slideRestored := cdp.evalString(t, `(() => {
		const dlg = document.querySelector('dialog.ghostbook-lightbox');
		const btn = document.querySelector('#chapterProse figure.svg-figure-slide[data-svg-index="1"] button.svg-slide-present-btn');
		return String(!dlg.open && !dlg.classList.contains('is-slide-lightbox') && !dlg.classList.contains('hud-idle') && document.activeElement === btn);
	})()`)
	if slideRestored != "true" {
		t.Errorf("ch5-slides Escape failed to close present mode, clear slide/hud classes, or restore focus to Present button")
	}

	// Dark mode, 1180px laptop, and 390px mobile checks for Chapter 5 slides
	cdp.eval(t, `setReaderTheme('dark')`)
	time.Sleep(150 * time.Millisecond)
	assertNoOverflow("ch5-slides-dark")
	cdp.screenshotWithOptions(t, shot("03d-chapter5-slides-dark.png"), false)
	cdp.eval(t, `setReaderTheme('light')`)
	cdp.setViewport(t, 1180, 800, false)
	time.Sleep(150 * time.Millisecond)
	assertNoOverflow("ch5-slides-laptop-1180")
	cdp.setViewport(t, 390, 844, true)
	_, _ = cdp.call("Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true, "maxTouchPoints": 5})
	cdp.navigate(t, ts.URL+"/chapters/05-executive-slides")
	time.Sleep(250 * time.Millisecond)
	assertNoOverflow("ch5-slides-mobile")
	cdp.screenshotWithOptions(t, shot("03d-chapter5-slides-mobile.png"), true)

	// Mobile touch Present mode: coarse-pointer >=44x40px targets, horizontal swipe stepping, pinch-ignore
	cdp.eval(t, `document.querySelector('#chapterProse figure.svg-figure-slide[data-svg-index="1"] button.svg-slide-present-btn').click()`)
	time.Sleep(200 * time.Millisecond)
	mobilePresentMetrics := cdp.evalString(t, `(() => {
		const dlg = document.querySelector('dialog.ghostbook-lightbox');
		const btns = Array.from(dlg.querySelectorAll('.lightbox-toolbar button')).map(b => {
			const r = b.getBoundingClientRect();
			return {w: Math.round(r.width), h: Math.round(r.height)};
		});
		const minW = Math.min(...btns.map(b => b.w));
		const minH = Math.min(...btns.map(b => b.h));
		return JSON.stringify({open: dlg.open, minW, minH, count: btns.length});
	})()`)
	var mpm struct {
		Open  bool `json:"open"`
		MinW  int  `json:"minW"`
		MinH  int  `json:"minH"`
		Count int  `json:"count"`
	}
	if err := json.Unmarshal([]byte(mobilePresentMetrics), &mpm); err != nil {
		t.Fatalf("unmarshal mobilePresentMetrics: %v (%s)", err, mobilePresentMetrics)
	}
	if !mpm.Open || mpm.Count < 3 || mpm.MinW < 44 || mpm.MinH < 40 {
		t.Errorf("ch5-slides-mobile Present touch targets too small or closed: %+v", mpm)
	}
	cdp.screenshotWithOptions(t, shot("03d-chapter5-slides-mobile-present.png"), false)

	// Swipe left -> Slide 2 / 2, swipe right -> Slide 1 / 2, and 2-finger pinch must NOT step slides
	swipeRes := cdp.evalString(t, `(() => {
		const dlg = document.querySelector('dialog.ghostbook-lightbox');
		const mkTouch = (id, x, y) => new Touch({identifier: id, target: dlg, clientX: x, clientY: y, pageX: x, pageY: y});
		const fireSwipe = (x1, x2) => {
			const t1 = mkTouch(1, x1, 420);
			const t2 = mkTouch(1, x2, 422);
			dlg.dispatchEvent(new TouchEvent('touchstart', {bubbles: true, touches: [t1], targetTouches: [t1], changedTouches: [t1]}));
			dlg.dispatchEvent(new TouchEvent('touchmove', {bubbles: true, touches: [t2], targetTouches: [t2], changedTouches: [t2]}));
			dlg.dispatchEvent(new TouchEvent('touchend', {bubbles: true, touches: [], targetTouches: [], changedTouches: [t2]}));
		};
		fireSwipe(310, 130);
		const afterLeft = dlg.querySelector('.lightbox-nav-counter').textContent;
		fireSwipe(130, 310);
		const afterRight = dlg.querySelector('.lightbox-nav-counter').textContent;

		// Multi-touch pinch must be ignored
		const p1a = mkTouch(1, 260, 420), p2a = mkTouch(2, 140, 420);
		const p1b = mkTouch(1, 110, 420), p2b = mkTouch(2, 160, 420);
		dlg.dispatchEvent(new TouchEvent('touchstart', {bubbles: true, touches: [p1a, p2a], targetTouches: [p1a, p2a], changedTouches: [p1a, p2a]}));
		dlg.dispatchEvent(new TouchEvent('touchmove', {bubbles: true, touches: [p1b, p2b], targetTouches: [p1b, p2b], changedTouches: [p1b, p2b]}));
		dlg.dispatchEvent(new TouchEvent('touchend', {bubbles: true, touches: [], targetTouches: [], changedTouches: [p1b, p2b]}));
		const afterPinch = dlg.querySelector('.lightbox-nav-counter').textContent;
		return JSON.stringify({afterLeft, afterRight, afterPinch});
	})()`)
	if !strings.Contains(swipeRes, `"afterLeft":"2 / 2"`) ||
		!strings.Contains(swipeRes, `"afterRight":"1 / 2"`) ||
		!strings.Contains(swipeRes, `"afterPinch":"1 / 2"`) {
		t.Errorf("ch5-slides-mobile swipe/pinch check failed: %s", swipeRes)
	}

	cdp.eval(t, `document.querySelector('dialog.ghostbook-lightbox .lightbox-close').click()`)
	time.Sleep(120 * time.Millisecond)
	_, _ = cdp.call("Emulation.setTouchEmulationEnabled", map[string]any{"enabled": false})

	// 4. Outdated revision permalink (with diff expanded)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/chapters/"+demoRes.OutdatedChapterSlug+"/rev/"+demoRes.OutdatedRevision)
	time.Sleep(300 * time.Millisecond)
	cdp.eval(t, `(() => { const d = document.getElementById('permalinkDiffDetails'); if (d) d.open = true; })()`)
	time.Sleep(120 * time.Millisecond)
	assertNoOverflow("permalink-outdated-light")
	cdp.screenshotWithOptions(t, shot("04-permalink-outdated-light.png"), false)
	cdp.eval(t, `setReaderTheme('dark')`)
	time.Sleep(120 * time.Millisecond)
	cdp.screenshotWithOptions(t, shot("04-permalink-outdated-dark.png"), false)
	cdp.eval(t, `setReaderTheme('light')`)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/chapters/"+demoRes.OutdatedChapterSlug+"/rev/"+demoRes.OutdatedRevision)
	time.Sleep(250 * time.Millisecond)
	cdp.eval(t, `(() => { const d = document.getElementById('permalinkDiffDetails'); if (d) d.open = true; })()`)
	time.Sleep(120 * time.Millisecond)
	assertNoOverflow("permalink-outdated-mobile")
	cdp.screenshotWithOptions(t, shot("04-permalink-outdated-mobile.png"), false)

	// 5. Moved / Renamed chapter lineage banner
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/chapters/"+demoRes.RenamedFromSlug)
	time.Sleep(200 * time.Millisecond)
	assertNoOverflow("moved-chapter")
	cdp.screenshotWithOptions(t, shot("05-moved-chapter-light.png"), false)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/chapters/"+demoRes.RenamedFromSlug)
	time.Sleep(200 * time.Millisecond)
	assertNoOverflow("moved-chapter-mobile")
	cdp.screenshotWithOptions(t, shot("05-moved-chapter-mobile.png"), false)

	// 6. Deleted / Retired draft chapter lineage banner
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/chapters/"+demoRes.RetiredDraftSlug)
	time.Sleep(200 * time.Millisecond)
	assertNoOverflow("deleted-draft")
	cdp.screenshotWithOptions(t, shot("06-deleted-draft-light.png"), false)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/chapters/"+demoRes.RetiredDraftSlug)
	time.Sleep(200 * time.Millisecond)
	assertNoOverflow("deleted-draft-mobile")
	cdp.screenshotWithOptions(t, shot("06-deleted-draft-mobile.png"), false)

	// 7. History & Blame (multi-author)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/chapters/01-system-architecture/history")
	time.Sleep(200 * time.Millisecond)
	assertNoOverflow("history-desktop-light")
	cdp.screenshotWithOptions(t, shot("07-history-light-full.png"), true)
	cdp.eval(t, `setReaderTheme('dark')`)
	time.Sleep(120 * time.Millisecond)
	cdp.screenshotWithOptions(t, shot("07-history-dark.png"), false)
	cdp.eval(t, `setReaderTheme('light')`)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/chapters/01-system-architecture/history")
	assertNoOverflow("history-mobile")
	cdp.screenshotWithOptions(t, shot("07-history-mobile.png"), false)

	// 8. Standalone Diagram Viewer
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+diagramPath)
	time.Sleep(350 * time.Millisecond)
	assertNoOverflow("diagram-desktop")
	cdp.screenshotWithOptions(t, shot("08-diagram-standalone.png"), false)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+diagramPath)
	time.Sleep(300 * time.Millisecond)
	assertNoOverflow("diagram-mobile")
	cdp.screenshotWithOptions(t, shot("08-diagram-standalone-mobile.png"), false)

	// 9. STYLE_GUIDE & Active Book Config Card
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/STYLE_GUIDE")
	time.Sleep(200 * time.Millisecond)
	assertNoOverflow("style-guide-desktop")
	cdp.screenshotWithOptions(t, shot("09-style-guide-light-full.png"), true)
	cdp.eval(t, `setReaderTheme('dark')`)
	time.Sleep(120 * time.Millisecond)
	cdp.screenshotWithOptions(t, shot("09-style-guide-dark.png"), false)
	cdp.eval(t, `setReaderTheme('light')`)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/STYLE_GUIDE")
	assertNoOverflow("style-guide-mobile")
	cdp.screenshotWithOptions(t, shot("09-style-guide-mobile.png"), false)

	// 10. Git Commit Log (/changelog)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/changelog")
	assertNoOverflow("changelog-desktop-1440")
	cdp.screenshotWithOptions(t, shot("10-changelog-light.png"), false)
	cdp.eval(t, `setReaderTheme('dark')`)
	time.Sleep(120 * time.Millisecond)
	cdp.screenshotWithOptions(t, shot("10-changelog-dark.png"), false)
	cdp.eval(t, `setReaderTheme('light')`)
	cdp.setViewport(t, 1180, 800, false)
	assertNoOverflow("changelog-laptop-1180")
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/changelog")
	assertNoOverflow("changelog-mobile")
	if clOverlap := cdp.evalString(t, `(() => {
		const row = document.querySelector('#rawCommitLedger tbody tr');
		if (!row) return 'no-row';
		const pill = row.cells[0].querySelector('.rev-pill');
		const col1 = row.cells[1];
		if (!pill || !col1) return 'missing';
		return pill.getBoundingClientRect().right <= col1.getBoundingClientRect().left + 1 ? 'ok' : 'overlap:' + Math.round(pill.getBoundingClientRect().right) + '>' + Math.round(col1.getBoundingClientRect().left);
	})()`); clOverlap != "ok" {
		t.Errorf("changelog-mobile cell 0 pill overlaps cell 1: %s", clOverlap)
	}
	cdp.screenshotWithOptions(t, shot("10-changelog-mobile.png"), false)

	// 11. Agent Tool Audit Log (/activity)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/activity")
	assertNoOverflow("activity-desktop")
	cdp.screenshotWithOptions(t, shot("11-activity-light.png"), false)
	cdp.eval(t, `setReaderTheme('dark')`)
	time.Sleep(120 * time.Millisecond)
	cdp.screenshotWithOptions(t, shot("11-activity-dark.png"), false)
	cdp.eval(t, `setReaderTheme('light')`)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/activity")
	assertNoOverflow("activity-mobile")
	if actOverlap := cdp.evalString(t, `(() => {
		const row = document.querySelector('#ssrActivityTable tbody tr');
		if (!row) return 'no-row';
		const c0 = row.cells[0];
		const c1 = row.cells[1];
		const r = document.createRange();
		r.selectNodeContents(c0);
		const textRight = r.getBoundingClientRect().right;
		const c1Left = c1.getBoundingClientRect().left;
		return textRight <= c1Left + 1 ? 'ok' : 'overlap:' + Math.round(textRight) + '>' + Math.round(c1Left);
	})()`); actOverlap != "ok" {
		t.Errorf("activity-mobile timestamp overlaps author column: %s", actOverlap)
	}
	cdp.screenshotWithOptions(t, shot("11-activity-mobile.png"), false)

	// 12. Full-Text Search (/search?q=quorum)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/search?q=quorum")
	assertNoOverflow("search-desktop")
	cdp.screenshotWithOptions(t, shot("12-search-light.png"), false)
	cdp.eval(t, `setReaderTheme('dark')`)
	time.Sleep(120 * time.Millisecond)
	cdp.screenshotWithOptions(t, shot("12-search-dark.png"), false)
	cdp.eval(t, `setReaderTheme('light')`)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/search?q=quorum")
	assertNoOverflow("search-mobile")
	cdp.screenshotWithOptions(t, shot("12-search-mobile.png"), false)

	// 13. Personalized Co-Author Setup Guide (/u/{alice}/guide)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/u/"+aliceAuth+"/guide")
	time.Sleep(200 * time.Millisecond)
	assertNoOverflow("guide-desktop")
	cdp.screenshotWithOptions(t, shot("13-guide-light.png"), false)
	cdp.eval(t, `setReaderTheme('dark')`)
	time.Sleep(120 * time.Millisecond)
	cdp.screenshotWithOptions(t, shot("13-guide-dark.png"), false)
	cdp.eval(t, `setReaderTheme('light')`)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/u/"+aliceAuth+"/guide")
	assertNoOverflow("guide-mobile")
	cdp.screenshotWithOptions(t, shot("13-guide-mobile.png"), false)

	// 14. US-Letter Print Edition (/print)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/print")
	time.Sleep(450 * time.Millisecond)
	assertNoOverflow("print-desktop")
	cdp.screenshotWithOptions(t, shot("14-print-top.png"), false)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/print")
	time.Sleep(350 * time.Millisecond)
	assertNoOverflow("print-mobile")
	cdp.screenshotWithOptions(t, shot("14-print-mobile.png"), false)

	// 15. Interactive API Docs (/api-docs)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/api-docs")
	for attempt := 0; attempt < 25; attempt++ {
		ok := cdp.evalString(t, `String((document.getElementById('openapi-viewer-mount')?.innerText || '').includes('GetTableOfContents'))`)
		if ok == "true" {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	assertNoOverflow("api-docs-desktop")
	cdp.screenshotWithOptions(t, shot("15-api-docs.png"), false)
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/api-docs")
	for attempt := 0; attempt < 25; attempt++ {
		ok := cdp.evalString(t, `String((document.getElementById('openapi-viewer-mount')?.innerText || '').includes('GetTableOfContents'))`)
		if ok == "true" {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	assertNoOverflow("api-docs-mobile")
	cdp.screenshotWithOptions(t, shot("15-api-docs-mobile.png"), false)

	// Verify zero console errors, CSP violations, >=400 subresources, or external leaks across the entire demo visual audit
	cdp.assertNoBrowserErrors(t, ts.URL)
}

func (c *cdpClient) pressKey(t *testing.T, key, code string, vk int) {
	t.Helper()
	_, err := c.call("Input.dispatchKeyEvent", map[string]any{
		"type":                  "keyDown",
		"key":                   key,
		"code":                  code,
		"windowsVirtualKeyCode": vk,
		"nativeVirtualKeyCode":  vk,
	})
	if err != nil {
		t.Fatalf("dispatchKeyEvent keyDown(%s): %v", key, err)
	}
	_, err = c.call("Input.dispatchKeyEvent", map[string]any{
		"type":                  "keyUp",
		"key":                   key,
		"code":                  code,
		"windowsVirtualKeyCode": vk,
		"nativeVirtualKeyCode":  vk,
	})
	if err != nil {
		t.Fatalf("dispatchKeyEvent keyUp(%s): %v", key, err)
	}
}

func TestDemoVisualAudit_StressAndInteractions(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	st, err := store.Open(filepath.Join(tmp, "book_studio.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng, err := engine.NewBookEngineWithConfig(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090", engine.EngineConfig{
		BookTitle:         "Atlas Systems Handbook",
		BookKicker:        "Interactive Demo",
		MCPName:           "ghostbook-demo",
		InitialCommitTime: time.Now().UTC().Truncate(time.Second).Add(-120 * time.Hour),
	})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	if _, err := engine.SeedDemoBook(ctx, eng); err != nil {
		t.Fatalf("SeedDemoBook: %v", err)
	}
	alice, err := st.ResolveAuthorName(ctx, "alice")
	if err != nil {
		t.Fatalf("resolve alice: %v", err)
	}

	const stressImgURL = "/chapters/01-system-architecture/figures/1.svg"
	stressMD := `# Chapter 5: Wide Layout & Craft Stress

## 1. Eight-Column Financial Matrix

This lead paragraph tests desktop measure capping at 690 pixels so lines stay comfortable to scan while wide tables and diagrams break out symmetrically around it.

| Tranche | Region | Gross NAV | Haircut | Net Yield | Fee Bps | Settlement | Target IRR |
| :--- | :--- | ---: | ---: | ---: | ---: | :--- | ---: |
| Senior A | US-West | $1.50B | 4.5% | $68.2M | 35 bps | T+1 Wire | \(\text{IRR} \ge 12\%\) |
| Mezzanine B | APAC | $420.0M | 9.0% | $31.4M | 60 bps | T+2 Wire | \(\text{IRR} \ge 16\%\) |
| Equity C | EMEA | $185.0M | 15.0% | $24.8M | 110 bps | T+3 Wire | \(\text{IRR} \ge 21\%\) |

## 2. Multi-Line Subgraph Architecture

` + "```mermaid" + `
flowchart LR
    subgraph Primary["Primary Liquidity Pool<br/>Multi-Line Settlement Plane"]
        Wire["Inbound Wire"] --> Engine["Matching Engine"]
        Engine --> Ledger["Double-Entry Ledger"]
    end
    subgraph Custody["Qualified Custodian Vault<br/>Immutable Audit Layer"]
        Ledger --> Proof["Snapshot Hash"]
        Proof --> Report["Investor Statement"]
    end
` + "```" + `

## 3. Code Frames, Alerts & Korean Text

> [!NOTE]
> Breakout code frames wrap cleanly on US-Letter print output while preserving exact clipboard copy text on screen.

> [!WARNING]
> Always reconcile pending wire confirmations before triggering month-end NAV finalization.

> Standard editorial blockquote remains visually distinct from semantic GitHub alerts.

> **[Comment · Alice Chen · 2026-11-30]:** Confirm settlement cutoff times with regional custodians before freezing tranche sizing.

> **[TODO · Bob Rivera · 2026-11-30]:** Attach audited fee schedule appendix for EMEA tranche C.

> **[Update · Carol Park · 2026-11-30]:** Updated APAC haircut from 9.5% to 9.0% following committee review.

> **[Decision · Alice Chen · 2026-11-30]:** Adopted T+1 wire settlement as baseline for Senior A tranche.

> **[Question · Bob Rivera · 2026-11-30]:** Should custody snapshots publish hourly or only at market close?

> **[Draft · Carol Park · 2026-11-30]:** Preliminary tranche figures pending final external audit sign-off.

한국어와 영문이 혼합된 금융 보고서 문단에서도 단어 중간이 어색하게 끊어지지 않고 자연스럽게 줄바꿈되어야 합니다.

` + "```go" + `
package settlement

// ComputeNetProceeds subtracts total basis-point fees from gross principal.
func ComputeNetProceeds(grossCents int64, feeBps int64) int64 {
	return grossCents - (grossCents*feeBps)/10000
}
` + "```" + `

` + "```json" + `
{"endpoint":"https://atlas-example.invalid/v1/settlement/reconciliation/batches/2026-11-29/immutable-audit-checkpoint-verification-payload","status":"verified","checksum":"sha256:9f86d081884c7d659a2feaa0c55ad015"}
` + "```" + `

![Settlement Reference Diagram](` + stressImgURL + `)
`

	if _, err := eng.CreateChapter(engine.WithAuthor(ctx, alice), &engine.CreateChapterInput{
		Slug:            "05-stress-layout",
		Title:           "Chapter 5: Wide Layout & Craft Stress",
		InitialMarkdown: stressMD,
		CommitMessage:   "Add stress layout chapter for typography, breakout grid, lightbox, and print verification",
	}); err != nil {
		t.Fatalf("create stress chapter: %v", err)
	}

	ts := httptest.NewServer(server.NewHTTPHandler(eng, server.HTTPHandlerOptions{}))
	t.Cleanup(ts.Close)

	shotDir := os.Getenv("DEMO_VISUAL_QA_DIR")
	shot := func(name string) string {
		if shotDir == "" {
			return ""
		}
		return filepath.Join(shotDir, name)
	}

	cdp := startChromeCDP(t, ts.URL+"/chapters/05-stress-layout")
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/chapters/05-stress-layout")
	time.Sleep(600 * time.Millisecond)

	// E2E-FONTS-01: Embedded webfonts loaded & dark-mode optical compensation active
	fontRes := cdp.evalString(t, `(async () => {
		await document.fonts.ready;
		const loaded = new Set();
		document.fonts.forEach(f => { if (f.status === 'loaded') loaded.add(f.family.replace(/['"]/g, '')); });
		const hasLit = loaded.has('Literata');
		const hasSans = loaded.has('Source Sans 3');
		const hasMono = loaded.has('JetBrains Mono');
		const prose = document.getElementById('chapterProse');
		const ff = getComputedStyle(prose).fontFamily;
		setReaderTheme('light');
		const wLight = getComputedStyle(prose).fontWeight;
		setReaderTheme('sepia');
		const wSepia = getComputedStyle(prose).fontWeight;
		setReaderTheme('dark');
		const wDark = getComputedStyle(prose).fontWeight;
		const lsDark = parseFloat(getComputedStyle(prose).letterSpacing) || 0;
		setReaderTheme('light');
		return JSON.stringify({ hasLit, hasSans, hasMono, ff, wLight, wSepia, wDark, lsDark });
	})()`)
	var fonts struct {
		HasLit  bool    `json:"hasLit"`
		HasSans bool    `json:"hasSans"`
		HasMono bool    `json:"hasMono"`
		FF      string  `json:"ff"`
		WLight  string  `json:"wLight"`
		WSepia  string  `json:"wSepia"`
		WDark   string  `json:"wDark"`
		LSDark  float64 `json:"lsDark"`
	}
	if err := json.Unmarshal([]byte(fontRes), &fonts); err != nil {
		t.Fatalf("unmarshal E2E-FONTS-01: %v (%s)", err, fontRes)
	}
	if !fonts.HasLit || !fonts.HasSans || !fonts.HasMono {
		t.Errorf("E2E-FONTS-01: expected Literata, Source Sans 3, JetBrains Mono loaded, got %+v", fonts)
	}
	if !strings.Contains(fonts.FF, "Literata") {
		t.Errorf("E2E-FONTS-01: expected #chapterProse fontFamily to include Literata, got %q", fonts.FF)
	}
	if fonts.WLight != "400" || fonts.WSepia != "400" || fonts.WDark != "380" || fonts.LSDark <= 0 {
		t.Errorf("E2E-FONTS-01: unexpected optical compensation weights/tracking: %+v", fonts)
	}

	// E2E-STRESS-01: Breakout geometry, vertical margin non-doubling, subgraph non-overlap, zero overflow
	geomRes := cdp.evalString(t, `(() => {
		const prose = document.getElementById('chapterProse');
		const p = prose.querySelector('p');
		const h2s = prose.querySelectorAll('h2');
		const tableOuter = prose.querySelector('.table-outer');
		const codeFrame = prose.querySelector('.code-frame');
		const mermaidBox = prose.querySelector('.mermaid-container');
		const pRect = p.getBoundingClientRect();
		const tblRect = tableOuter.getBoundingClientRect();
		const codeRect = codeFrame.getBoundingClientRect();
		const merRect = mermaidBox.getBoundingClientRect();
		const katexErrs = document.querySelectorAll('.katex-error').length;
		const sw = document.documentElement.scrollWidth;
		const cw = document.documentElement.clientWidth;

		// Check single-direction spacing between paragraph and next heading
		let maxPToH2Gap = 0;
		for (let i = 1; i < h2s.length; i++) {
			const prev = h2s[i].previousElementSibling;
			if (prev) {
				const gap = h2s[i].getBoundingClientRect().top - prev.getBoundingClientRect().bottom;
				if (gap > maxPToH2Gap) maxPToH2Gap = gap;
			}
		}

		// Check Mermaid multi-line subgraph label vs inner node bounding boxes
		let subgraphOverlaps = 0;
		const svg = mermaidBox.querySelector('svg');
		if (svg) {
			const labels = Array.from(svg.querySelectorAll('.cluster-label'));
			const nodes = Array.from(svg.querySelectorAll('.node'));
			for (const lbl of labels) {
				const lr = lbl.getBoundingClientRect();
				if (lr.width === 0 || lr.height === 0) continue;
				for (const nd of nodes) {
					const nr = nd.getBoundingClientRect();
					if (nr.width === 0 || nr.height === 0) continue;
					const overlapX = lr.left < nr.right - 2 && lr.right > nr.left + 2;
					const overlapY = lr.top < nr.bottom - 2 && lr.bottom > nr.top + 2;
					if (overlapX && overlapY) subgraphOverlaps++;
				}
			}
		}

		return JSON.stringify({
			pWidth: pRect.width,
			tblWidth: tblRect.width,
			codeWidth: codeRect.width,
			merWidth: merRect.width,
			katexErrs,
			overflow: sw > cw,
			maxPToH2Gap,
			subgraphOverlaps
		});
	})()`)
	var geom struct {
		PWidth           float64 `json:"pWidth"`
		TblWidth         float64 `json:"tblWidth"`
		CodeWidth        float64 `json:"codeWidth"`
		MerWidth         float64 `json:"merWidth"`
		KatexErrs        int     `json:"katexErrs"`
		Overflow         bool    `json:"overflow"`
		MaxPToH2Gap      float64 `json:"maxPToH2Gap"`
		SubgraphOverlaps int     `json:"subgraphOverlaps"`
	}
	if err := json.Unmarshal([]byte(geomRes), &geom); err != nil {
		t.Fatalf("unmarshal E2E-STRESS-01 geom: %v (%s)", err, geomRes)
	}
	if geom.Overflow || geom.KatexErrs != 0 {
		t.Errorf("E2E-STRESS-01: overflow=%v katexErrs=%d", geom.Overflow, geom.KatexErrs)
	}
	if geom.PWidth > 692 || geom.PWidth < 600 {
		t.Errorf("E2E-STRESS-01: expected prose width ~690px at 1440px, got %.1f", geom.PWidth)
	}
	if geom.TblWidth <= geom.PWidth+40 || geom.CodeWidth <= geom.PWidth+40 || geom.MerWidth <= geom.PWidth+40 {
		t.Errorf("E2E-STRESS-01: expected breakout elements wider than prose (p=%.1f tbl=%.1f code=%.1f mer=%.1f)", geom.PWidth, geom.TblWidth, geom.CodeWidth, geom.MerWidth)
	}
	if geom.MaxPToH2Gap > 44 {
		t.Errorf("E2E-STRESS-01: detected CSS Grid additive double-gap before h2 (%.1fpx)", geom.MaxPToH2Gap)
	}
	if geom.SubgraphOverlaps > 0 {
		t.Errorf("E2E-STRESS-01: detected %d Mermaid subgraph title / node overlaps", geom.SubgraphOverlaps)
	}

	// Capture screenshots across Light, Sepia, Dark, Sidebar-Collapsed, Laptop 1180, Mobile 390
	cdp.screenshotWithOptions(t, shot("16-stress-1440-light.png"), true)
	cdp.eval(t, `setReaderTheme('sepia')`)
	time.Sleep(120 * time.Millisecond)
	cdp.screenshotWithOptions(t, shot("16-stress-1440-sepia.png"), false)
	cdp.eval(t, `setReaderTheme('dark')`)
	time.Sleep(120 * time.Millisecond)
	cdp.screenshotWithOptions(t, shot("16-stress-1440-dark.png"), true)
	cdp.eval(t, `setReaderTheme('light')`)

	// Sidebar collapsed at 1440px
	cdp.eval(t, `toggleSidebar()`)
	time.Sleep(250 * time.Millisecond)
	if ov := cdp.evalString(t, `String(document.documentElement.scrollWidth > document.documentElement.clientWidth)`); ov != "false" {
		t.Errorf("E2E-STRESS-01: horizontal overflow with sidebar collapsed")
	}
	cdp.screenshotWithOptions(t, shot("16-stress-1440-collapsed.png"), false)
	cdp.eval(t, `toggleSidebar()`)
	time.Sleep(250 * time.Millisecond)

	// E2E-INTERACT-01: Lightbox click on Mermaid (zero duplicate IDs, Escape focus restore), Cmd-click bypass, prose image zoom, code copy
	lbOpenRes := cdp.evalString(t, `(() => {
		const link = document.querySelector('.mermaid-container a.mermaid-diagram-link');
		link.click();
		const dlg = document.querySelector('dialog.ghostbook-lightbox');
		const isOpen = !!(dlg && dlg.open);
		const hasSVG = !!(dlg && dlg.querySelector('svg'));
		const ids = new Map();
		document.querySelectorAll('[id]').forEach(el => {
			const id = el.getAttribute('id');
			ids.set(id, (ids.get(id) || 0) + 1);
		});
		const dupes = [];
		ids.forEach((cnt, id) => { if (cnt > 1) dupes.push(id + ':' + cnt); });
		const standaloneHref = dlg ? dlg.querySelector('.lightbox-standalone-link').getAttribute('href') : '';
		return JSON.stringify({ isOpen, hasSVG, dupes, standaloneHref });
	})()`)
	var lbState struct {
		IsOpen         bool     `json:"isOpen"`
		HasSVG         bool     `json:"hasSVG"`
		Dupes          []string `json:"dupes"`
		StandaloneHref string   `json:"standaloneHref"`
	}
	if err := json.Unmarshal([]byte(lbOpenRes), &lbState); err != nil {
		t.Fatalf("unmarshal lightbox state: %v (%s)", err, lbOpenRes)
	}
	if !lbState.IsOpen || !lbState.HasSVG || len(lbState.Dupes) > 0 || !strings.Contains(lbState.StandaloneHref, "/diagrams/1") {
		t.Errorf("E2E-INTERACT-01: invalid Mermaid lightbox state: %+v", lbState)
	}
	cdp.screenshotWithOptions(t, shot("17-lightbox-mermaid-open.png"), false)

	// Press Escape to close lightbox and verify focus restoration
	cdp.pressKey(t, "Escape", "Escape", 27)
	time.Sleep(150 * time.Millisecond)
	restoredMermaid := cdp.evalString(t, `(() => {
		const dlg = document.querySelector('dialog.ghostbook-lightbox');
		const link = document.querySelector('.mermaid-container a.mermaid-diagram-link');
		return JSON.stringify({ open: dlg.open, restored: document.activeElement === link, active: document.activeElement ? document.activeElement.tagName + '.' + document.activeElement.className : 'null' });
	})()`)
	if !strings.Contains(restoredMermaid, `"open":false`) || !strings.Contains(restoredMermaid, `"restored":true`) {
		t.Errorf("E2E-INTERACT-01: expected Escape to close Mermaid lightbox and restore focus to trigger, got %s", restoredMermaid)
	}

	// Verify modifier click (metaKey) does NOT open lightbox (prevents hijacking Cmd+click)
	cmdBypass := cdp.evalString(t, `(() => {
		const link = document.querySelector('.mermaid-container a.mermaid-diagram-link');
		const ev = new MouseEvent('click', { bubbles: true, cancelable: true, metaKey: true, button: 0 });
		let intercepted = false;
		link.addEventListener('click', (e) => { e.preventDefault(); }, { once: true });
		link.dispatchEvent(ev);
		const dlg = document.querySelector('dialog.ghostbook-lightbox');
		return String(!dlg.open);
	})()`)
	if cmdBypass != "true" {
		t.Errorf("E2E-INTERACT-01: modifier click must bypass lightbox")
	}

	// Prose image click-to-zoom and Escape focus restoration
	imgZoomRes := cdp.evalString(t, `(() => {
		const img = document.querySelector('#chapterProse img[data-zoomable="true"]');
		if (!img) return 'no-img';
		img.scrollIntoView({ block: 'center' });
		img.focus();
		img.click();
		const dlg = document.querySelector('dialog.ghostbook-lightbox');
		return String(!!(dlg && dlg.open && dlg.querySelector('.lightbox-stage img')));
	})()`)
	if imgZoomRes != "true" {
		t.Errorf("E2E-INTERACT-01: prose image lightbox failed: %s", imgZoomRes)
	}
	cdp.pressKey(t, "Escape", "Escape", 27)
	time.Sleep(200 * time.Millisecond)
	restoredImg := cdp.evalString(t, `(() => {
		const dlg = document.querySelector('dialog.ghostbook-lightbox');
		const img = document.querySelector('#chapterProse img[data-zoomable="true"]');
		return JSON.stringify({ open: dlg.open, restored: document.activeElement === img, active: document.activeElement ? document.activeElement.tagName + '.' + document.activeElement.className : 'null' });
	})()`)
	if !strings.Contains(restoredImg, `"open":false`) || !strings.Contains(restoredImg, `"restored":true`) {
		t.Errorf("E2E-INTERACT-01: expected Escape to close image lightbox and restore focus to img, got %s", restoredImg)
	}

	// Code copy button exact text extraction and Copied feedback (real userGesture for clipboard API)
	copyRes := cdp.evalWithUserGesture(t, `(async () => {
		const frame = document.querySelector('.code-frame');
		const btn = frame.querySelector('.code-copy-btn');
		const codeText = frame.querySelector('pre code').textContent;
		btn.click();
		await new Promise(r => setTimeout(r, 120));
		return JSON.stringify({
			btnText: btn.textContent.trim(),
			hasFunc: codeText.includes('func ComputeNetProceeds'),
			leaksCopy: codeText.includes('Copy')
		});
	})()`)
	var copyState struct {
		BtnText   string `json:"btnText"`
		HasFunc   bool   `json:"hasFunc"`
		LeaksCopy bool   `json:"leaksCopy"`
	}
	if err := json.Unmarshal([]byte(copyRes), &copyState); err != nil {
		t.Fatalf("unmarshal copy state: %v (%s)", err, copyRes)
	}
	if copyState.BtnText != "Copied" || !copyState.HasFunc || copyState.LeaksCopy {
		t.Errorf("E2E-INTERACT-01: unexpected code-copy state: %+v", copyState)
	}

	// Verify standalone diagram badge navigates cleanly and loads embedded Source Sans 3
	diagHref := cdp.evalString(t, `document.querySelector('.mermaid-container .mermaid-expand-badge').getAttribute('href')`)
	cdp.navigate(t, ts.URL+diagHref)
	time.Sleep(400 * time.Millisecond)
	diagOK := cdp.evalString(t, `(async () => {
		await document.fonts.ready;
		const loaded = Array.from(document.fonts).some(f => f.status === 'loaded' && f.family.replace(/['"]/g, '') === 'Source Sans 3');
		return String(loaded && !!document.querySelector('pre.mermaid svg'));
	})()`)
	if diagOK != "true" {
		t.Errorf("E2E-INTERACT-01: standalone diagram page failed SVG render or Source Sans 3 font load")
	}

	// Laptop 1180px and Mobile 390px overflow checks on stress chapter
	cdp.setViewport(t, 1180, 800, false)
	cdp.navigate(t, ts.URL+"/chapters/05-stress-layout")
	time.Sleep(450 * time.Millisecond)
	if ov := cdp.evalString(t, `String(document.documentElement.scrollWidth > document.documentElement.clientWidth)`); ov != "false" {
		t.Errorf("E2E-STRESS-01: horizontal overflow at 1180px")
	}
	cdp.screenshotWithOptions(t, shot("16-stress-1180-light.png"), false)

	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/chapters/05-stress-layout")
	time.Sleep(450 * time.Millisecond)
	mobileOv := cdp.evalString(t, `(() => {
		const sw = document.documentElement.scrollWidth;
		const cw = document.documentElement.clientWidth;
		if (sw <= cw) return 'ok';
		const offenders = [];
		const prose = document.getElementById('chapterProse');
		if (prose) {
			offenders.push('PROSE:' + Math.round(prose.getBoundingClientRect().right) + '/sw=' + prose.scrollWidth);
			Array.from(prose.children).forEach((el, idx) => {
				const r = el.getBoundingClientRect();
				if (r.right > cw + 1 || el.scrollWidth > cw + 1) {
					offenders.push('child[' + idx + ']' + el.tagName + '.' + el.className + ':r=' + Math.round(r.right) + ',w=' + Math.round(r.width) + ',sw=' + el.scrollWidth + ',ox=' + getComputedStyle(el).overflowX);
				}
			});
		}
		return 'overflow:' + sw + '>' + cw + ' ' + offenders.join(' | ');
	})()`)
	if mobileOv != "ok" {
		t.Errorf("E2E-STRESS-01: horizontal overflow at 390px mobile: %s", mobileOv)
	}
	cdp.screenshotWithOptions(t, shot("16-stress-390-mobile.png"), true)

	cdp.assertNoBrowserErrors(t, ts.URL)
}

func TestDemoVisualAudit_PrintAndA11y(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	st, err := store.Open(filepath.Join(tmp, "book_studio.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng, err := engine.NewBookEngineWithConfig(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090", engine.EngineConfig{
		BookTitle:         "Atlas Systems Handbook",
		BookKicker:        "Interactive Demo",
		MCPName:           "ghostbook-demo",
		InitialCommitTime: time.Now().UTC().Truncate(time.Second).Add(-120 * time.Hour),
	})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	if _, err := engine.SeedDemoBook(ctx, eng); err != nil {
		t.Fatalf("SeedDemoBook: %v", err)
	}

	ts := httptest.NewServer(server.NewHTTPHandler(eng, server.HTTPHandlerOptions{}))
	t.Cleanup(ts.Close)

	shotDir := os.Getenv("DEMO_VISUAL_QA_DIR")
	shot := func(name string) string {
		if shotDir == "" {
			return ""
		}
		return filepath.Join(shotDir, name)
	}

	cdp := startChromeCDP(t, ts.URL+"/chapters/01-system-architecture")
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigate(t, ts.URL+"/chapters/01-system-architecture")
	time.Sleep(500 * time.Millisecond)

	// E2E-A11Y-01: Keyboard Tab traversal (skip link + 10 stops with visible focus rings) across Light, Sepia, Dark
	for _, theme := range []string{"light", "sepia", "dark"} {
		cdp.navigate(t, ts.URL+"/chapters/01-system-architecture")
		time.Sleep(350 * time.Millisecond)
		cdp.eval(t, fmt.Sprintf(`setReaderTheme(%q)`, theme))
		time.Sleep(100 * time.Millisecond)

		cdp.pressKey(t, "Tab", "Tab", 9)
		skipCheck := cdp.evalString(t, `(() => {
			const el = document.activeElement;
			if (!el || !el.classList.contains('skip-link')) return 'not-skip:' + (el ? el.tagName + '.' + el.className : 'null');
			const r = el.getBoundingClientRect();
			return (r.left >= 0 && r.width > 60 && r.height > 20) ? 'ok' : 'offscreen:' + JSON.stringify(r);
		})()`)
		if skipCheck != "ok" {
			t.Errorf("E2E-A11Y-01 (%s): first Tab did not reveal .skip-link onscreen: %s", theme, skipCheck)
		}

		for stop := 1; stop <= 9; stop++ {
			cdp.pressKey(t, "Tab", "Tab", 9)
			focusOK := cdp.evalString(t, `(() => {
				const el = document.activeElement;
				if (!el || el === document.body) return 'lost-focus';
				const cs = getComputedStyle(el);
				const hasOutline = cs.outlineStyle !== 'none' && parseFloat(cs.outlineWidth) > 0;
				const hasBorder = cs.borderColor && cs.borderWidth !== '0px';
				const insideFocusSearch = !!el.closest('.sidebar-search-form:focus-within');
				return (hasOutline || insideFocusSearch || hasBorder) ? 'ok' : 'invisible:' + el.tagName + '.' + el.className;
			})()`)
			if focusOK != "ok" {
				t.Errorf("E2E-A11Y-01 (%s) Tab stop %d: %s", theme, stop+1, focusOK)
			}
		}

		// WCAG AA luminance contrast checks on Chapter 1 (prose, link, provenance metadata, callout title)
		contrastRes := cdp.evalString(t, `(() => {
			function parseRGBA(str) {
				const m = String(str).match(/rgba?\((\d+),\s*(\d+),\s*(\d+)(?:,\s*([\d.]+))?\)/);
				if (!m) return [0,0,0,1];
				return [+m[1], +m[2], +m[3], m[4] === undefined ? 1 : parseFloat(m[4])];
			}
			function composite(fg, bg) {
				const a = fg[3];
				return [fg[0]*a + bg[0]*(1-a), fg[1]*a + bg[1]*(1-a), fg[2]*a + bg[2]*(1-a), 1];
			}
			function lum(rgb) {
				const f = c => { c /= 255; return c <= 0.03928 ? c/12.92 : Math.pow((c+0.055)/1.055, 2.4); };
				return 0.2126*f(rgb[0]) + 0.7152*f(rgb[1]) + 0.0722*f(rgb[2]);
			}
			function ratio(fgStr, bgStr) {
				const bg = parseRGBA(bgStr);
				const fg = composite(parseRGBA(fgStr), bg);
				const l1 = lum(fg), l2 = lum(bg);
				return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
			}
			function effectiveBg(el) {
				const stack = [];
				let cur = el;
				while (cur && cur.nodeType === 1) {
					stack.push(parseRGBA(getComputedStyle(cur).backgroundColor));
					cur = cur.parentElement;
				}
				let acc = [255,255,255,1];
				for (let i = stack.length - 1; i >= 0; i--) {
					if (stack[i][3] > 0) acc = composite(stack[i], acc);
				}
				return 'rgb(' + Math.round(acc[0]) + ',' + Math.round(acc[1]) + ',' + Math.round(acc[2]) + ')';
			}
			const checks = [
				['prose-p', document.querySelector('#chapterProse p')],
				['prose-link', document.querySelector('#chapterProse a:not(.heading-anchor):not(.mermaid-diagram-link):not(.mermaid-expand-badge)')],
				['provenance', document.querySelector('#provenanceBanner')],
				['callout-title', document.querySelector('.callout-note .callout-title')],
				['sidebar-kicker', document.querySelector('.sidebar-kicker')]
			];
			const out = {};
			for (const [name, el] of checks) {
				if (!el) { out[name] = -1; continue; }
				out[name] = Math.round(ratio(getComputedStyle(el).color, effectiveBg(el)) * 100) / 100;
			}
			return JSON.stringify(out);
		})()`)
		var ratios map[string]float64
		if err := json.Unmarshal([]byte(contrastRes), &ratios); err != nil {
			t.Fatalf("unmarshal contrast (%s): %v (%s)", theme, err, contrastRes)
		}
		for name, r := range ratios {
			if r < 4.5 {
				t.Errorf("E2E-A11Y-01 (%s): %s failed WCAG AA 4.5:1 contrast (got %.2f:1)", theme, name, r)
			}
		}
	}

	// Verify Chroma token WCAG AA contrast across Light, Sepia, Dark on Chapter 2 (JSON code block)
	cdp.navigate(t, ts.URL+"/chapters/02-agent-workflow")
	time.Sleep(400 * time.Millisecond)
	for _, theme := range []string{"light", "sepia", "dark"} {
		cdp.eval(t, fmt.Sprintf(`setReaderTheme(%q)`, theme))
		time.Sleep(100 * time.Millisecond)
		synMin := cdp.evalString(t, `(() => {
			function parseRGBA(str) {
				const m = String(str).match(/rgba?\((\d+),\s*(\d+),\s*(\d+)(?:,\s*([\d.]+))?\)/);
				if (!m) return [0,0,0,1];
				return [+m[1], +m[2], +m[3], m[4] === undefined ? 1 : parseFloat(m[4])];
			}
			function lum(rgb) {
				const f = c => { c /= 255; return c <= 0.03928 ? c/12.92 : Math.pow((c+0.055)/1.055, 2.4); };
				return 0.2126*f(rgb[0]) + 0.7152*f(rgb[1]) + 0.0722*f(rgb[2]);
			}
			const pre = document.querySelector('.code-frame pre.chroma');
			const bg = parseRGBA(getComputedStyle(pre).backgroundColor);
			const spans = Array.from(pre.querySelectorAll('span[class]')).filter(s => s.textContent.trim().length > 0);
			let minR = 99;
			for (const s of spans) {
				const fg = parseRGBA(getComputedStyle(s).color);
				const l1 = lum(fg), l2 = lum(bg);
				const r = (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
				if (r < minR) minR = r;
			}
			return String(Math.round(minR * 100) / 100);
		})()`)
		var minRatio float64
		_, _ = fmt.Sscanf(synMin, "%f", &minRatio)
		if minRatio < 4.5 {
			t.Errorf("E2E-A11Y-01 (%s): Chroma syntax token contrast below 4.5:1 (min=%.2f)", theme, minRatio)
		}
	}

	// E2E-PRINT-PDF-01: Emulated @media print assertions from Dark mode on Chapter 1 + real Page.printToPDF
	cdp.navigate(t, ts.URL+"/chapters/01-system-architecture")
	time.Sleep(500 * time.Millisecond)
	cdp.eval(t, `setReaderTheme('dark')`)
	time.Sleep(100 * time.Millisecond)
	_, err = cdp.call("Emulation.setEmulatedMedia", map[string]any{"media": "print"})
	if err != nil {
		t.Fatalf("setEmulatedMedia(print): %v", err)
	}
	printChecks := cdp.evalString(t, `(() => {
		const rootCS = getComputedStyle(document.documentElement).colorScheme;
		const bodyBg = getComputedStyle(document.body).backgroundColor;
		const proseDisp = getComputedStyle(document.getElementById('chapterProse')).display;
		const h2Break = getComputedStyle(document.querySelector('#chapterProse h2')).breakAfter;
		const theadDisp = getComputedStyle(document.querySelector('#chapterProse thead')).display;
		const skipDisp = getComputedStyle(document.querySelector('.skip-link')).display;
		const sbDisp = getComputedStyle(document.querySelector('.book-sidebar')).display;
		const badgeDisp = getComputedStyle(document.querySelector('.mermaid-expand-badge')).display;
		return JSON.stringify({ rootCS, bodyBg, proseDisp, h2Break, theadDisp, skipDisp, sbDisp, badgeDisp });
	})()`)
	_, _ = cdp.call("Emulation.setEmulatedMedia", map[string]any{"media": ""})
	var pState struct {
		RootCS    string `json:"rootCS"`
		BodyBg    string `json:"bodyBg"`
		ProseDisp string `json:"proseDisp"`
		H2Break   string `json:"h2Break"`
		TheadDisp string `json:"theadDisp"`
		SkipDisp  string `json:"skipDisp"`
		SBDisp    string `json:"sbDisp"`
		BadgeDisp string `json:"badgeDisp"`
	}
	if err := json.Unmarshal([]byte(printChecks), &pState); err != nil {
		t.Fatalf("unmarshal print checks: %v (%s)", err, printChecks)
	}
	if !strings.Contains(pState.RootCS, "light") || pState.BodyBg != "rgb(255, 255, 255)" ||
		pState.ProseDisp != "block" || pState.H2Break != "avoid" || pState.TheadDisp != "table-header-group" ||
		pState.SkipDisp != "none" || pState.SBDisp != "none" || pState.BadgeDisp != "none" {
		t.Errorf("E2E-PRINT-PDF-01: print CSS invariant failed from Dark mode: %+v", pState)
	}

	// Real Page.printToPDF while Dark theme is active on Chapter 1
	ch1PDF := cdp.printToPDF(t, shot("18-print-dark-chapter.pdf"))
	if !bytes.HasPrefix(ch1PDF, []byte("%PDF-")) || len(ch1PDF) < 10_000 {
		t.Errorf("E2E-PRINT-PDF-01: invalid chapter printToPDF output (%d bytes)", len(ch1PDF))
	}

	// Emulated print on Chapter 2 from Sepia mode: pre wraps and copy button hides
	cdp.navigate(t, ts.URL+"/chapters/02-agent-workflow")
	time.Sleep(400 * time.Millisecond)
	cdp.eval(t, `setReaderTheme('sepia')`)
	_, _ = cdp.call("Emulation.setEmulatedMedia", map[string]any{"media": "print"})
	codePrintRes := cdp.evalString(t, `(() => {
		const preWS = getComputedStyle(document.querySelector('.code-frame pre')).whiteSpace;
		const copyDisp = getComputedStyle(document.querySelector('.code-copy-btn')).display;
		return JSON.stringify({ preWS, copyDisp });
	})()`)
	_, _ = cdp.call("Emulation.setEmulatedMedia", map[string]any{"media": ""})
	if !strings.Contains(codePrintRes, `"pre-wrap"`) || !strings.Contains(codePrintRes, `"none"`) {
		t.Errorf("E2E-PRINT-PDF-01: expected wrapped pre and hidden copy button in print: %s", codePrintRes)
	}

	// Real Page.printToPDF on full /print book monograph edition
	cdp.navigate(t, ts.URL+"/print")
	time.Sleep(600 * time.Millisecond)
	bookPDF := cdp.printToPDF(t, shot("19-print-full-book.pdf"))
	if !bytes.HasPrefix(bookPDF, []byte("%PDF-")) || len(bookPDF) < 25_000 {
		t.Errorf("E2E-PRINT-PDF-01: invalid full /print PDF output (%d bytes)", len(bookPDF))
	}
	pageCount := bytes.Count(bookPDF, []byte("/Type /Page\n")) + bytes.Count(bookPDF, []byte("/Type /Page "))
	if pageCount < 4 {
		t.Errorf("E2E-PRINT-PDF-01: expected multi-page full book PDF (>=4 pages), detected %d page markers", pageCount)
	}

	// E2E-SLIDE-MIXED-01 & E2E-SLIDE-PDF-01: Slide chapter Cmd+P prints Landscape slides first + Portrait notes after
	cdp.navigate(t, ts.URL+"/chapters/05-executive-slides")
	time.Sleep(500 * time.Millisecond)
	cdp.eval(t, `setReaderTheme('dark')`)
	time.Sleep(100 * time.Millisecond)

	// Screen invariants: hidden print deck and zero double-counting by studio.js
	screenSlideCheck := cdp.evalString(t, `(() => {
		const deck = document.querySelector('.print-slides-deck');
		const counters = Array.from(document.querySelectorAll('.svg-slide-counter')).map(el => el.textContent.trim());
		return JSON.stringify({
			deckDisplay: deck ? getComputedStyle(deck).display : 'missing',
			deckImgCount: document.querySelectorAll('.print-slide-page img').length,
			counters
		});
	})()`)
	if !strings.Contains(screenSlideCheck, `"deckDisplay":"none"`) ||
		!strings.Contains(screenSlideCheck, `"deckImgCount":2`) ||
		!strings.Contains(screenSlideCheck, `"Slide 1 / 2","Slide 2 / 2"`) {
		t.Errorf("E2E-SLIDE-MIXED-01: screen slide invariants failed: %s", screenSlideCheck)
	}

	// Emulated @media print invariants from Dark mode
	_, _ = cdp.call("Emulation.setEmulatedMedia", map[string]any{"media": "print"})
	slidePrintCheck := cdp.evalString(t, `(() => {
		const deck = document.querySelector('.print-slides-deck');
		const imgs = Array.from(document.querySelectorAll('.print-slide-page img'));
		const inlineSlide = document.querySelector('#chapterProse .svg-figure.svg-figure-slide');
		const inlineImg = inlineSlide ? inlineSlide.querySelector('img.svg-figure-img') : null;
		const beforeContent = inlineSlide ? getComputedStyle(inlineSlide, '::before').content : '';
		const shellMaxW = getComputedStyle(document.querySelector('.layout-shell')).maxWidth;
		return JSON.stringify({
			deckDisplay: deck ? getComputedStyle(deck).display : 'missing',
			allLoaded: imgs.length === 2 && imgs.every(im => im.complete && im.naturalWidth === 960 && im.naturalHeight === 540),
			inlineImgDisplay: inlineImg ? getComputedStyle(inlineImg).display : 'missing',
			beforeContent,
			shellMaxW
		});
	})()`)
	_, _ = cdp.call("Emulation.setEmulatedMedia", map[string]any{"media": ""})
	if !strings.Contains(slidePrintCheck, `"deckDisplay":"block"`) ||
		!strings.Contains(slidePrintCheck, `"allLoaded":true`) ||
		!strings.Contains(slidePrintCheck, `"inlineImgDisplay":"none"`) ||
		!strings.Contains(slidePrintCheck, `printed on landscape page 1`) ||
		!strings.Contains(slidePrintCheck, `"shellMaxW":"681.`) {
		t.Errorf("E2E-SLIDE-MIXED-01: emulated print invariants failed: %s", slidePrintCheck)
	}

	// Real Page.printToPDF: Pages 1-2 US Letter Landscape [0 0 792 612], Page 3+ US Letter Portrait [0 0 612 792]
	mediaBoxRe := regexp.MustCompile(`/MediaBox\s*\[\s*0\s+0\s+([0-9.]+)\s+([0-9.]+)\s*\]`)
	assertMixedSlidePDF := func(label string, pdfBytes []byte) {
		t.Helper()
		if !bytes.HasPrefix(pdfBytes, []byte("%PDF-")) || len(pdfBytes) < 15_000 {
			t.Errorf("%s: invalid PDF output (%d bytes)", label, len(pdfBytes))
			return
		}
		pCount := bytes.Count(pdfBytes, []byte("/Type /Page\n")) + bytes.Count(pdfBytes, []byte("/Type /Page "))
		boxes := mediaBoxRe.FindAllSubmatch(pdfBytes, -1)
		if pCount < 3 || len(boxes) < 3 {
			t.Errorf("%s: expected >=3 pages and >=3 MediaBoxes, got pages=%d boxes=%d", label, pCount, len(boxes))
			return
		}
		for i := 0; i < 2; i++ {
			w, _ := strconv.ParseFloat(string(boxes[i][1]), 64)
			h, _ := strconv.ParseFloat(string(boxes[i][2]), 64)
			if math.Abs(w-792) > 2 || math.Abs(h-612) > 2 {
				t.Errorf("%s: expected Page %d US Letter Landscape (792x612 pt), got %.1fx%.1f", label, i+1, w, h)
			}
		}
		for i := 2; i < len(boxes); i++ {
			w, _ := strconv.ParseFloat(string(boxes[i][1]), 64)
			h, _ := strconv.ParseFloat(string(boxes[i][2]), 64)
			if math.Abs(w-612) > 2 || math.Abs(h-792) > 2 {
				t.Errorf("%s: expected Page %d US Letter Portrait (612x792 pt), got %.1fx%.1f", label, i+1, w, h)
			}
		}
	}

	slidePDF := cdp.printToPDF(t, shot("20-print-slides-mixed-chapter.pdf"))
	assertMixedSlidePDF("E2E-SLIDE-PDF-01", slidePDF)

	// E2E-SLIDE-PRESENT-PRINT-01: Printing while inside Present mode produces the exact same mixed PDF
	cdp.eval(t, `document.querySelector('.svg-slide-present-btn').click()`)
	time.Sleep(250 * time.Millisecond)
	presentPDF := cdp.printToPDF(t, "")
	assertMixedSlidePDF("E2E-SLIDE-PRESENT-PRINT-01", presentPDF)
	cdp.eval(t, `document.querySelector('.ghostbook-lightbox')?.close()`)

	// E2E-SLIDE-ONLY-PDF-01: Save Slides PDF toggles body.print-slides-only + dynamic @page override,
	// hides injected extension nodes so no trailing portrait page is emitted, suppresses headers/footers,
	// prints exact N 16:9 widescreen pages (720x405 pt), and cleans up on afterprint.
	slidesBtnCheck := cdp.evalWithUserGesture(t, `(() => {
		const btn = document.getElementById('btnChapterPrintSlides');
		if (!btn) return 'missing';
		const ext = document.createElement('div');
		ext.id = 'simulated-extension-root';
		ext.textContent = ' ';
		document.body.appendChild(ext);
		const origPrint = window.print;
		let activeDuringPrint = false;
		let styleInjected = false;
		let printCalled = false;
		window.print = () => {
			printCalled = true;
			activeDuringPrint = document.body.classList.contains('print-slides-only');
			styleInjected = !!document.getElementById('ghostbookSlidesOnlyPageStyle');
		};
		btn.click();
		window.print = origPrint;
		return JSON.stringify({ printCalled, activeDuringPrint, styleInjected });
	})()`)
	if !strings.Contains(slidesBtnCheck, `"printCalled":true`) ||
		!strings.Contains(slidesBtnCheck, `"activeDuringPrint":true`) ||
		!strings.Contains(slidesBtnCheck, `"styleInjected":true`) {
		t.Errorf("E2E-SLIDE-ONLY-PDF-01: Save Slides PDF button activation failed: %s", slidesBtnCheck)
	}

	_, _ = cdp.call("Emulation.setEmulatedMedia", map[string]any{"media": "print"})
	slidesOnlyMediaCheck := cdp.evalString(t, `(() => {
		const deck = document.querySelector('.print-slides-deck');
		const shell = document.querySelector('.layout-shell');
		const ext = document.getElementById('simulated-extension-root');
		return JSON.stringify({
			deckDisplay: deck ? getComputedStyle(deck).display : 'missing',
			shellDisplay: shell ? getComputedStyle(shell).display : 'missing',
			extDisplay: ext ? getComputedStyle(ext).display : 'missing'
		});
	})()`)
	_, _ = cdp.call("Emulation.setEmulatedMedia", map[string]any{"media": ""})
	if !strings.Contains(slidesOnlyMediaCheck, `"deckDisplay":"block"`) ||
		!strings.Contains(slidesOnlyMediaCheck, `"shellDisplay":"none"`) ||
		!strings.Contains(slidesOnlyMediaCheck, `"extDisplay":"none"`) {
		t.Errorf("E2E-SLIDE-ONLY-PDF-01: emulated slides-only print layout failed: %s", slidesOnlyMediaCheck)
	}

	// Print with displayHeaderFooter:true (matching Chrome interactive print dialog default) to verify
	// zero trailing portrait page and zero header/footer bleed.
	rawSlidesPDF, err := cdp.call("Page.printToPDF", map[string]any{
		"paperWidth":              8.5,
		"paperHeight":             11.0,
		"printBackground":         true,
		"preferCSSPageSize":       true,
		"displayHeaderFooter":     true,
		"generateTaggedPDF":       false,
		"generateDocumentOutline": false,
	})
	if err != nil {
		t.Fatalf("E2E-SLIDE-ONLY-PDF-01: Page.printToPDF: %v", err)
	}
	var slidesPDFRes struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(rawSlidesPDF, &slidesPDFRes); err != nil {
		t.Fatalf("E2E-SLIDE-ONLY-PDF-01: unmarshal printToPDF: %v", err)
	}
	slidesOnlyPDF, err := base64.StdEncoding.DecodeString(slidesPDFRes.Data)
	if err != nil {
		t.Fatalf("E2E-SLIDE-ONLY-PDF-01: decode printToPDF: %v", err)
	}
	if outPath := shot("21-print-slides-only.pdf"); outPath != "" {
		_ = os.WriteFile(outPath, slidesOnlyPDF, 0o644)
	}

	cleanupCheck := cdp.evalString(t, `(() => {
		window.dispatchEvent(new Event('afterprint'));
		const ext = document.getElementById('simulated-extension-root');
		if (ext) ext.remove();
		return JSON.stringify({
			classLeft: document.body.classList.contains('print-slides-only'),
			styleLeft: !!document.getElementById('ghostbookSlidesOnlyPageStyle')
		});
	})()`)
	if !strings.Contains(cleanupCheck, `"classLeft":false`) || !strings.Contains(cleanupCheck, `"styleLeft":false`) {
		t.Errorf("E2E-SLIDE-ONLY-PDF-01: afterprint cleanup failed: %s", cleanupCheck)
	}

	if !bytes.HasPrefix(slidesOnlyPDF, []byte("%PDF-")) || len(slidesOnlyPDF) < 10_000 {
		t.Errorf("E2E-SLIDE-ONLY-PDF-01: invalid slides-only PDF output (%d bytes)", len(slidesOnlyPDF))
	}
	slidesOnlyPages := bytes.Count(slidesOnlyPDF, []byte("/Type /Page\n")) + bytes.Count(slidesOnlyPDF, []byte("/Type /Page "))
	slidesOnlyBoxes := mediaBoxRe.FindAllSubmatch(slidesOnlyPDF, -1)
	if slidesOnlyPages != 2 || len(slidesOnlyBoxes) != 2 {
		t.Errorf("E2E-SLIDE-ONLY-PDF-01: expected exactly 2 widescreen slide pages (zero notes/extension/blank pages), got pages=%d boxes=%d", slidesOnlyPages, len(slidesOnlyBoxes))
	} else {
		for i, box := range slidesOnlyBoxes {
			w, _ := strconv.ParseFloat(string(box[1]), 64)
			h, _ := strconv.ParseFloat(string(box[2]), 64)
			if math.Abs(w-720) > 2 || math.Abs(h-405) > 2 {
				t.Errorf("E2E-SLIDE-ONLY-PDF-01: expected Page %d 16:9 widescreen (720x405 pt), got %.1fx%.1f", i+1, w, h)
			}
		}
	}

	// Verify subsequent normal Cmd+P still produces mixed landscape slides + portrait notes after cleanup
	postCleanupPDF := cdp.printToPDF(t, "")
	assertMixedSlidePDF("E2E-SLIDE-ONLY-POST-CLEANUP-01", postCleanupPDF)

	cdp.assertNoBrowserErrors(t, ts.URL)
}
