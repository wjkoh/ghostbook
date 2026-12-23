package server_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/renderer"
	"golang.org/x/net/websocket"
)

const macChromeBin = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"

type cdpClient struct {
	ws               *websocket.Conn
	nextID           atomic.Int64
	networkURLs      []string
	xhrOrFetchURLs   []string
	consoleErrors    []string
	pageExceptions   []string
	logErrors        []string
	badHTTPResponses []string
}

type cdpMessage struct {
	ID     int64           `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params map[string]any  `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func findChromeBin() (string, error) {
	if envBin := strings.TrimSpace(os.Getenv("CHROME_BIN")); envBin != "" {
		if _, err := os.Stat(envBin); err == nil {
			return envBin, nil
		}
	}
	if _, err := os.Stat(macChromeBin); err == nil {
		return macChromeBin, nil
	}
	for _, name := range []string{"google-chrome", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	for _, pattern := range []string{
		"/ms-playwright/chromium-*/chrome-linux/chrome",
		"/root/.cache/ms-playwright/chromium-*/chrome-linux/chrome",
	} {
		if matches, err := filepath.Glob(pattern); err == nil && len(matches) > 0 {
			return matches[0], nil
		}
	}
	return "", fmt.Errorf("no Chrome/Chromium binary found (checked %s, PATH, and Playwright cache)", macChromeBin)
}

func startChromeCDP(t *testing.T, initialURL string) *cdpClient {
	t.Helper()
	chromeBin, err := findChromeBin()
	if err != nil {
		if os.Getenv("GHOSTBOOK_REQUIRE_BROWSER_E2E") == "1" {
			t.Fatalf("Chrome/Chromium required (GHOSTBOOK_REQUIRE_BROWSER_E2E=1): %v", err)
		}
		t.Skipf("Chrome/Chromium unavailable: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	debugPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	userDataDir := filepath.Join(t.TempDir(), "chrome-profile")
	args := []string{
		"--headless=new",
		"--disable-gpu",
		"--disable-dev-shm-usage",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--remote-allow-origins=*",
		"--window-size=1440,900",
		fmt.Sprintf("--user-data-dir=%s", userDataDir),
		fmt.Sprintf("--remote-debugging-port=%d", debugPort),
	}
	if os.Geteuid() == 0 || os.Getenv("CI") != "" {
		args = append(args, "--no-sandbox")
	}
	args = append(args, initialURL)
	cmd := exec.Command(chromeBin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start chrome: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
		for range 10 {
			if err := os.RemoveAll(userDataDir); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	})

	listURL := fmt.Sprintf("http://127.0.0.1:%d/json/list", debugPort)
	var wsURL string
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(listURL)
		if err == nil {
			var targets []struct {
				Type                 string `json:"type"`
				URL                  string `json:"url"`
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&targets)
			_ = resp.Body.Close()
			for _, tgt := range targets {
				if tgt.Type == "page" && tgt.WebSocketDebuggerURL != "" {
					wsURL = tgt.WebSocketDebuggerURL
					break
				}
			}
			if wsURL != "" {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if wsURL == "" {
		t.Fatalf("timed out waiting for Chrome DevTools page target on %s", listURL)
	}

	ws, err := websocket.Dial(wsURL, "", "http://127.0.0.1")
	if err != nil {
		t.Fatalf("dial cdp websocket %s: %v", wsURL, err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	c := &cdpClient{ws: ws}
	_, _ = c.call("Page.enable", nil)
	_, _ = c.call("Runtime.enable", nil)
	_, _ = c.call("Network.enable", nil)
	_, _ = c.call("Log.enable", nil)
	c.waitForInitialLoad(t, initialURL)
	return c
}

func (c *cdpClient) waitForInitialLoad(t *testing.T, initialURL string) {
	t.Helper()
	if initialURL == "" || initialURL == "about:blank" {
		return
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := c.call("Runtime.evaluate", map[string]any{
			"expression":    `window.location.href !== 'about:blank' && document.readyState === 'complete'`,
			"returnByValue": true,
		})
		if err == nil {
			var res struct {
				Result struct {
					Value bool `json:"value"`
				} `json:"result"`
			}
			if json.Unmarshal(raw, &res) == nil && res.Result.Value {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for initial page load of %s (href=%q, readyState=%q)",
		initialURL,
		c.evalString(t, `window.location.href`),
		c.evalString(t, `document.readyState`),
	)
}

func (c *cdpClient) recordCDPEvent(msg cdpMessage) {
	switch msg.Method {
	case "Network.requestWillBeSent":
		resType, _ := msg.Params["type"].(string)
		if reqMap, ok := msg.Params["request"].(map[string]any); ok {
			if u, ok := reqMap["url"].(string); ok && u != "" {
				c.networkURLs = append(c.networkURLs, u)
				switch resType {
				case "XHR", "Fetch", "WebSocket", "EventSource":
					c.xhrOrFetchURLs = append(c.xhrOrFetchURLs, resType+":"+u)
				}
			}
		}
	case "Network.responseReceived":
		if respMap, ok := msg.Params["response"].(map[string]any); ok {
			statusFloat, _ := respMap["status"].(float64)
			u, _ := respMap["url"].(string)
			if int(statusFloat) >= 400 && u != "" {
				c.badHTTPResponses = append(c.badHTTPResponses, fmt.Sprintf("%d %s", int(statusFloat), u))
			}
		}
	case "Runtime.consoleAPICalled":
		if typ, _ := msg.Params["type"].(string); typ == "error" {
			var parts []string
			if args, ok := msg.Params["args"].([]any); ok {
				for _, a := range args {
					if m, ok := a.(map[string]any); ok {
						if v, ok := m["value"]; ok {
							parts = append(parts, fmt.Sprintf("%v", v))
						} else if desc, ok := m["description"].(string); ok {
							parts = append(parts, desc)
						}
					}
				}
			}
			c.consoleErrors = append(c.consoleErrors, strings.Join(parts, " "))
		}
	case "Runtime.exceptionThrown":
		if det, ok := msg.Params["exceptionDetails"].(map[string]any); ok {
			text, _ := det["text"].(string)
			if exc, ok := det["exception"].(map[string]any); ok {
				if desc, ok := exc["description"].(string); ok && desc != "" {
					text = text + ": " + desc
				}
			}
			c.pageExceptions = append(c.pageExceptions, text)
		}
	case "Log.entryAdded":
		if entry, ok := msg.Params["entry"].(map[string]any); ok {
			level, _ := entry["level"].(string)
			text, _ := entry["text"].(string)
			source, _ := entry["source"].(string)
			if level == "error" || strings.Contains(strings.ToLower(text), "content security policy") {
				c.logErrors = append(c.logErrors, fmt.Sprintf("[%s/%s] %s", source, level, text))
			}
		}
	}
}

func (c *cdpClient) assertNoBrowserErrors(t *testing.T, allowedOriginPrefix string) {
	t.Helper()
	if len(c.consoleErrors) > 0 {
		t.Errorf("E2E-TELEMETRY-01: browser console errors: %v", c.consoleErrors)
	}
	if len(c.pageExceptions) > 0 {
		t.Errorf("E2E-TELEMETRY-01: uncaught page exceptions: %v", c.pageExceptions)
	}
	if len(c.logErrors) > 0 {
		t.Errorf("E2E-TELEMETRY-01: browser/CSP log errors: %v", c.logErrors)
	}
	if len(c.badHTTPResponses) > 0 {
		t.Errorf("E2E-TELEMETRY-01: HTTP >= 400 subresource responses: %v", c.badHTTPResponses)
	}
	for _, u := range c.networkURLs {
		if strings.HasPrefix(u, "data:") || strings.HasPrefix(u, "blob:") || strings.HasPrefix(u, "chrome") || u == "about:blank" {
			continue
		}
		if allowedOriginPrefix != "" && !strings.HasPrefix(u, allowedOriginPrefix) {
			t.Errorf("E2E-TELEMETRY-01: external network request leaked: %s", u)
		}
	}
}

func (c *cdpClient) printToPDF(t *testing.T, outPath string) []byte {
	t.Helper()
	raw, err := c.call("Page.printToPDF", map[string]any{
		"paperWidth":              8.5,
		"paperHeight":             11.0,
		"marginTop":               0.65,
		"marginBottom":            0.65,
		"marginLeft":              0.7,
		"marginRight":             0.7,
		"printBackground":         true,
		"preferCSSPageSize":       true,
		"displayHeaderFooter":     false,
		"generateTaggedPDF":       false,
		"generateDocumentOutline": false,
	})
	if err != nil {
		t.Fatalf("Page.printToPDF: %v", err)
	}
	var res struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("unmarshal printToPDF: %v", err)
	}
	pdfBytes, err := base64.StdEncoding.DecodeString(res.Data)
	if err != nil {
		t.Fatalf("decode printToPDF base64: %v", err)
	}
	if outPath != "" {
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			t.Fatalf("mkdir pdf dir: %v", err)
		}
		if err := os.WriteFile(outPath, pdfBytes, 0o644); err != nil {
			t.Fatalf("write pdf %s: %v", outPath, err)
		}
	}
	return pdfBytes
}

func (c *cdpClient) call(method string, params map[string]any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	req := cdpMessage{
		ID:     id,
		Method: method,
		Params: params,
	}
	if err := websocket.JSON.Send(c.ws, req); err != nil {
		return nil, fmt.Errorf("cdp send %s: %w", method, err)
	}
	for {
		var msg cdpMessage
		if err := websocket.JSON.Receive(c.ws, &msg); err != nil {
			return nil, fmt.Errorf("cdp recv %s: %w", method, err)
		}
		c.recordCDPEvent(msg)
		if msg.ID == id {
			if msg.Error != nil {
				return nil, fmt.Errorf("cdp error %s (%d): %s", method, msg.Error.Code, msg.Error.Message)
			}
			return msg.Result, nil
		}
	}
}

func (c *cdpClient) setViewport(t *testing.T, width, height int, mobile bool) {
	t.Helper()
	_, err := c.call("Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             width,
		"height":            height,
		"deviceScaleFactor": 2,
		"mobile":            mobile,
	})
	if err != nil {
		t.Fatalf("setViewport(%dx%d): %v", width, height, err)
	}
	time.Sleep(150 * time.Millisecond)
}

func (c *cdpClient) navigate(t *testing.T, url string) {
	t.Helper()
	_, err := c.call("Page.navigate", map[string]any{"url": url})
	if err != nil {
		t.Fatalf("navigate(%s): %v", url, err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		state := c.evalString(t, `document.readyState`)
		if state == "complete" {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	time.Sleep(250 * time.Millisecond)
}

func (c *cdpClient) eval(t *testing.T, expr string) any {
	t.Helper()
	return c.evalOpts(t, expr, false)
}

func (c *cdpClient) evalWithUserGesture(t *testing.T, expr string) string {
	t.Helper()
	v := c.evalOpts(t, expr, true)
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

func (c *cdpClient) evalOpts(t *testing.T, expr string, userGesture bool) any {
	t.Helper()
	raw, err := c.call("Runtime.evaluate", map[string]any{
		"expression":    expr,
		"awaitPromise":  true,
		"returnByValue": true,
		"userGesture":   userGesture,
	})
	if err != nil {
		t.Fatalf("eval(%s): %v", expr, err)
	}
	var res struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("unmarshal eval result: %v", err)
	}
	if res.ExceptionDetails != nil {
		t.Fatalf("JS exception in eval(%s): %s", expr, res.ExceptionDetails.Text)
	}
	return res.Result.Value
}

func (c *cdpClient) evalString(t *testing.T, expr string) string {
	t.Helper()
	v := c.eval(t, expr)
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

func (c *cdpClient) screenshot(t *testing.T, outPath string) {
	t.Helper()
	if outPath == "" {
		return
	}
	raw, err := c.call("Page.captureScreenshot", map[string]any{
		"format": "png",
	})
	if err != nil {
		t.Fatalf("captureScreenshot: %v", err)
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

// UT-SSR-05: Static Source Audit on studio.js & diagram.html for Zero Browser Fetch / XHR / RPC Coupling
func TestStudioJS_ZeroBrowserFetchAndRPCCoupling_UT_SSR_05(t *testing.T) {
	js := renderer.StudioJS()
	for _, forbidden := range []string{
		"fetch(",
		"XMLHttpRequest",
		"sendBeacon",
		"BookService",
		"rpcCall",
		"/api/studio/",
		"revertToCommit",
		"openStudioDrawer",
		"openSearchModal",
	} {
		if strings.Contains(js, forbidden) {
			t.Fatalf("UT-SSR-05: studio.js still contains forbidden browser RPC/fetch token %q", forbidden)
		}
	}
}

// TestBrowserEndToEnd_BT01_to_BT05 runs BT-01 through BT-16 + UT-SSR-06 in a real headless Google Chrome instance.
func TestBrowserEndToEnd_BT01_to_BT05(t *testing.T) {
	ts, eng, st := setupTestServer(t)
	ctx := context.Background()

	carol, _ := st.ResolveAuthorName(ctx, "carol")
	alice, _ := st.ResolveAuthorName(ctx, "alice")

	screenshotDir := os.Getenv("BOOK_SCREENSHOT_DIR")
	shotPath := func(name string) string {
		if screenshotDir == "" {
			return filepath.Join(t.TempDir(), name)
		}
		return filepath.Join(screenshotDir, name)
	}

	cdp := startChromeCDP(t, ts.URL+"/")

	// =========================================================================
	// BT-01: ReaderLayoutAndSidebarTOC (Desktop 1440x900, Themes, Mobile 390x844)
	// =========================================================================
	t.Run("BT-01_ReaderLayoutAndSidebarTOC", func(t *testing.T) {
		cdp.setViewport(t, 1440, 900, false)
		cdp.navigate(t, ts.URL+"/chapters/01-system-architecture")

		title := cdp.evalString(t, `document.querySelector('h1').textContent`)
		if !strings.Contains(title, "System Architecture") {
			t.Fatalf("expected Chapter 1 H1 title, got %q", title)
		}

		// Verify active chapter automatically unfolds H2 section links matching body heading text verbatim
		sectionMatch := cdp.evalString(t, `(() => {
			const h2 = document.querySelector('#chapterProse h2');
			const link = document.querySelector('#activeChapterOutline .toc-section-link span');
			if (!h2 || !link) return 'missing';
			const clone = h2.cloneNode(true);
			clone.querySelectorAll('.heading-anchor').forEach(el => el.remove());
			const bodyText = clone.textContent.trim();
			const sideText = link.textContent.trim();
			if (bodyText !== sideText) return 'mismatch:' + sideText + '!==' + bodyText;
			if (/^[A-Z]\.\s/.test(sideText) && !/^[A-Z]\.\s/.test(bodyText)) return 'unexpected-alpha:' + sideText;
			return 'ok';
		})()`)
		if sectionMatch != "ok" {
			t.Fatalf("expected active chapter H2 sidebar outline to match body heading verbatim, got %q", sectionMatch)
		}

		// Verify zero horizontal overflow on desktop
		overflow := cdp.evalString(t, `String(document.documentElement.scrollWidth > document.documentElement.clientWidth)`)
		if overflow != "false" {
			t.Fatalf("unexpected horizontal overflow on desktop 1440x900")
		}
		cdp.screenshot(t, shotPath("bt01-desktop-light.png"))

		// Switch to Sepia theme, Dark theme, and System auto-detection
		cdp.eval(t, `setReaderTheme('sepia')`)
		themeAttr := cdp.evalString(t, `document.documentElement.getAttribute('data-theme')`)
		if themeAttr != "sepia" {
			t.Fatalf("expected sepia theme attribute, got %q", themeAttr)
		}
		cdp.screenshot(t, shotPath("bt01-desktop-sepia.png"))

		cdp.eval(t, `setReaderTheme('dark')`)
		cdp.screenshot(t, shotPath("bt01-desktop-dark.png"))

		// Verify default "system" theme follows OS prefers-color-scheme: dark and light
		_, _ = cdp.call("Emulation.setEmulatedMedia", map[string]any{
			"features": []map[string]string{{"name": "prefers-color-scheme", "value": "dark"}},
		})
		cdp.eval(t, `setReaderTheme('system')`)
		if sysDark := cdp.evalString(t, `document.documentElement.getAttribute('data-theme')`); sysDark != "dark" {
			t.Fatalf("expected system theme to resolve to dark when OS prefers-color-scheme is dark, got %q", sysDark)
		}
		_, _ = cdp.call("Emulation.setEmulatedMedia", map[string]any{
			"features": []map[string]string{{"name": "prefers-color-scheme", "value": "light"}},
		})
		cdp.eval(t, `setReaderTheme('system')`)
		if sysLight := cdp.evalString(t, `document.documentElement.getAttribute('data-theme')`); sysLight != "light" {
			t.Fatalf("expected system theme to live-update to light when OS prefers-color-scheme changes to light, got %q", sysLight)
		}

		// Verify mobile 390x844 responsive layout & zero horizontal overflow across Chapter, Guide, and Changelog
		cdp.setViewport(t, 390, 844, true)
		cdp.navigate(t, ts.URL+"/chapters/01-system-architecture")
		mobileOverflow := cdp.evalString(t, `String(document.documentElement.scrollWidth > document.documentElement.clientWidth)`)
		if mobileOverflow != "false" {
			t.Fatalf("unexpected horizontal overflow on mobile 390x844 chapter view")
		}
		cdp.screenshot(t, shotPath("bt01-mobile-chapter.png"))

		cdp.eval(t, `toggleSidebar()`)
		time.Sleep(250 * time.Millisecond)
		cdp.screenshot(t, shotPath("bt01-mobile-toc.png"))
		cdp.eval(t, `closeMobileSidebar()`)

		cdp.navigate(t, ts.URL+"/guide")
		guideMobileOverflow := cdp.evalString(t, `String(document.documentElement.scrollWidth > document.documentElement.clientWidth)`)
		if guideMobileOverflow != "false" {
			t.Fatalf("unexpected horizontal overflow on mobile 390x844 /guide view")
		}
		cdp.screenshot(t, shotPath("bt01-mobile-guide.png"))

		cdp.navigate(t, ts.URL+"/changelog")
		changelogMobileOverflow := cdp.evalString(t, `String(document.documentElement.scrollWidth > document.documentElement.clientWidth)`)
		if changelogMobileOverflow != "false" {
			t.Fatalf("unexpected horizontal overflow on mobile 390x844 /changelog view")
		}
		cdp.screenshot(t, shotPath("bt01-mobile-changelog.png"))

		cdp.setViewport(t, 1440, 900, false)
		cdp.navigate(t, ts.URL+"/changelog")
		for _, deskW := range []int{1100, 1280, 1440} {
			cdp.setViewport(t, deskW, 900, false)
			ledgerBounds := cdp.evalString(t, `(() => {
				const tbl = document.getElementById('rawCommitLedger');
				const main = document.querySelector('main.chapter-container');
				if (!tbl || !main) return 'missing';
				if (document.documentElement.scrollWidth > document.documentElement.clientWidth) {
					return 'doc-overflow:' + document.documentElement.scrollWidth + '>' + document.documentElement.clientWidth;
				}
				const tr = tbl.getBoundingClientRect();
				const mr = main.getBoundingClientRect();
				if (tr.right > mr.right + 1) {
					return 'table-overflows-container:' + tr.right + '>' + mr.right;
				}
				return 'ok';
			})()`)
			if ledgerBounds != "ok" {
				t.Fatalf("desktop %dpx /changelog overflow check failed: %s", deskW, ledgerBounds)
			}
		}
		cdp.screenshot(t, shotPath("bt01-desktop-changelog.png"))

		// Verify Chapter 2 KaTeX math rendering (inline & display) and Mermaid diagram
		cdp.navigate(t, ts.URL+"/chapters/02-agent-workflow")
		time.Sleep(300 * time.Millisecond)
		katexCount := cdp.evalString(t, `String(document.querySelectorAll('.katex').length)`)
		katexDisplayCount := cdp.evalString(t, `String(document.querySelectorAll('.katex-display').length)`)
		katexErrorCount := cdp.evalString(t, `String(document.querySelectorAll('.katex-error').length)`)
		if katexCount == "0" || katexDisplayCount == "0" {
			t.Fatalf("expected KaTeX inline & display equations on Chapter 2, got katex=%s display=%s", katexCount, katexDisplayCount)
		}
		if katexErrorCount != "0" {
			t.Fatalf("expected 0 KaTeX errors on Chapter 2, got %s", katexErrorCount)
		}
		cdp.screenshot(t, shotPath("bt01-chapter2-math-mermaid.png"))

		// Verify sidebar TOC items never disappear when navigating between Chapter, Guide, and Changelog pages
		evalSidebarHrefs := `Array.from(document.querySelectorAll('#bookSidebar .toc-item')).map(a => a.getAttribute('href')).join(',')`
		chapterHrefs := cdp.evalString(t, evalSidebarHrefs)
		if !strings.Contains(chapterHrefs, "/guide") || !strings.Contains(chapterHrefs, "/changelog") || !strings.Contains(chapterHrefs, "/print") {
			t.Fatalf("expected all studio links in chapter sidebar, got %q", chapterHrefs)
		}

		cdp.navigate(t, ts.URL+"/guide")
		guideHrefs := cdp.evalString(t, evalSidebarHrefs)
		if guideHrefs != chapterHrefs {
			t.Fatalf("sidebar links drifted on /guide:\ngot:  %s\nwant: %s", guideHrefs, chapterHrefs)
		}

		cdp.navigate(t, ts.URL+"/changelog")
		changelogHrefs := cdp.evalString(t, evalSidebarHrefs)
		if changelogHrefs != chapterHrefs {
			t.Fatalf("sidebar links drifted on /changelog:\ngot:  %s\nwant: %s", changelogHrefs, chapterHrefs)
		}
	})

	// =========================================================================
	// BT-02: AI-Agent-First Pure SSR Web UI & Engine Surgical Patch Verification
	// =========================================================================
	t.Run("BT-02_BrowserSurgicalSectionEdit", func(t *testing.T) {
		cdp.navigate(t, ts.URL+"/u/"+carol.AuthIdentifier()+"/chapters/01-system-architecture")
		beforeRev := cdp.evalString(t, `document.getElementById('chapterRevBadge').textContent.trim()`)

		// Verify web edit buttons, RPC drawers, and JS search modals are absent (pure SSR AI-agent-first web interface)
		hasWebAuthoringControls := cdp.evalString(t, `String(!!(document.getElementById('activeAuthorSelect') || document.getElementById('btnOpenEditModal') || document.getElementById('studioDrawer') || document.getElementById('searchModalBackdrop')))`)
		if hasWebAuthoringControls != "false" {
			t.Fatalf("expected web authoring controls, JS drawer, and JS search modal to be absent in pure SSR UI")
		}

		// Perform an authenticated server-side patch as Carol Park (simulating MCP / ConnectRPC agent write)
		if _, err := eng.PatchChapter(engine.WithAuthor(ctx, carol), &engine.PatchChapterInput{
			Slug:          "01-system-architecture",
			OldText:       "embedded SQLite FTS5 search",
			NewText:       "embedded SQLite FTS5 BM25 search",
			CommitMessage: "Annotate SQLite FTS5 BM25 via agent",
		}); err != nil {
			t.Fatalf("PatchChapter: %v", err)
		}

		cdp.navigate(t, ts.URL+"/chapters/01-system-architecture")
		afterRev := cdp.evalString(t, `document.getElementById('chapterRevBadge').textContent.trim()`)
		if afterRev == beforeRev {
			t.Fatalf("expected chapter revision badge to update after surgical edit (stayed %q)", afterRev)
		}
		bodyText := cdp.evalString(t, `document.getElementById('chapterProse').textContent`)
		if !strings.Contains(bodyText, "embedded SQLite FTS5 BM25 search") {
			t.Fatalf("expected updated prose in chapter view after surgical patch")
		}
	})

	// =========================================================================
	// BT-03 & UT-SSR-06a: Pure SSR Chapter History & Blame Page (/chapters/{slug}/history)
	// =========================================================================
	t.Run("BT-03_SSRChapterHistoryAndBlame", func(t *testing.T) {
		cdp.setViewport(t, 1440, 900, false)
		cdp.navigate(t, ts.URL+"/chapters/01-system-architecture")
		histHref := cdp.evalString(t, `document.getElementById('linkChapterHistory').getAttribute('href')`)
		if histHref != "/chapters/01-system-architecture/history" {
			t.Fatalf("expected History & Blame link href='/chapters/01-system-architecture/history', got %q", histHref)
		}

		cdp.navigate(t, ts.URL+histHref)
		blameText := cdp.evalString(t, `document.getElementById('ssrBlameList').textContent`)
		if !strings.Contains(blameText, "Carol Park") && !strings.Contains(blameText, "Bob Rivera") {
			t.Fatalf("expected author attribution on SSR history page, got: %q", blameText)
		}
		diffText := cdp.evalString(t, `document.getElementById('ssrCommitsList').textContent`)
		if !strings.Contains(diffText, "embedded SQLite FTS5 BM25 search") {
			t.Fatalf("expected unified diff preview on SSR history page, got: %q", diffText)
		}
		// Verify native <details> diff is expanded on latest commit with zero horizontal overflow on 375px mobile
		cdp.setViewport(t, 375, 812, true)
		if ov := cdp.evalString(t, `String(document.documentElement.scrollWidth > document.documentElement.clientWidth)`); ov != "false" {
			t.Fatalf("unexpected mobile overflow on SSR history page")
		}
		cdp.setViewport(t, 1440, 900, false)
		cdp.screenshot(t, shotPath("bt03-ssr-history-diffs-blame.png"))
	})

	// =========================================================================
	// BT-04 & UT-SSR-06b: Cmd+K Focus & Pure SSR Full-Text Search (/search?q=...)
	// =========================================================================
	t.Run("BT-04_CmdKAndSSRFullTextSearch", func(t *testing.T) {
		for _, pagePath := range []string{"/chapters/01-system-architecture", "/changelog", "/guide"} {
			cdp.navigate(t, ts.URL+pagePath)
			cdp.eval(t, `focusSidebarOrPageSearch()`)
			activeID := cdp.evalString(t, `document.activeElement ? document.activeElement.id : ''`)
			if activeID != "sidebarSearchInput" {
				t.Fatalf("expected Cmd+K helper on %s to focus #sidebarSearchInput, got %q", pagePath, activeID)
			}
		}

		// Navigate via GET /search?q=BM25 and verify server-rendered <mark> highlight & exact line match
		cdp.navigate(t, ts.URL+"/search?q=BM25")
		resultsHTML := cdp.evalString(t, `document.getElementById('ssrSearchResults').innerHTML`)
		if !strings.Contains(resultsHTML, "<mark>") {
			t.Fatalf("expected <mark> highlighted FTS5 search result for BM25 on /search, got: %s", resultsHTML)
		}
		cdp.screenshot(t, shotPath("bt04-ssr-fts5-search.png"))

		cdp.navigate(t, ts.URL+"/search?q=ConnectRPC")
		polyHTML := cdp.evalString(t, `document.getElementById('ssrSearchResults').innerHTML`)
		if !strings.Contains(polyHTML, "appendix-a-mcp-reference") {
			t.Fatalf("expected /search?q=ConnectRPC to find appendix-a-mcp-reference, got: %s", polyHTML)
		}

		// Verify 375px mobile layout on /search and /activity
		cdp.setViewport(t, 375, 812, true)
		if ov := cdp.evalString(t, `String(document.documentElement.scrollWidth > document.documentElement.clientWidth)`); ov != "false" {
			t.Fatalf("unexpected mobile overflow on /search")
		}
		cdp.navigate(t, ts.URL+"/activity")
		if ov := cdp.evalString(t, `String(document.documentElement.scrollWidth > document.documentElement.clientWidth)`); ov != "false" {
			t.Fatalf("unexpected mobile overflow on /activity")
		}
		cdp.setViewport(t, 1440, 900, false)
	})

	// =========================================================================
	// BT-05: PrintView
	// =========================================================================
	t.Run("BT-05_PrintView", func(t *testing.T) {
		cdp.navigate(t, ts.URL+"/print")
		printText := cdp.evalString(t, `document.body.textContent`)
		if !strings.Contains(printText, "US-Letter Grayscale-Laser-Printer Edition") {
			t.Fatalf("expected US-Letter print header on /print")
		}
		tocExists := cdp.evalString(t, `String(!!document.getElementById('printToc'))`)
		if tocExists != "true" {
			t.Fatalf("expected #printToc Table of Contents section on /print")
		}
		chapterSections := cdp.evalString(t, `String(document.querySelectorAll('.print-chapter').length)`)
		if chapterSections != "7" {
			t.Fatalf("expected 7 chapters rendered sequentially on /print, got %s", chapterSections)
		}
		cdp.screenshot(t, shotPath("bt05-us-letter-print-view.png"))
	})

	// =========================================================================
	// BT-06 to BT-12: Zero-CDN Network Verification, Self-Hosted Fonts, & Mermaid Pan/Pinch/Zoom Lightbox
	// =========================================================================
	t.Run("BT-06_to_BT-12_ZeroCDNAndInteractiveMermaidLightbox", func(t *testing.T) {
		cdp.setViewport(t, 1440, 900, false)

		// BT-06: Visit all 5 studio/reference page types and verify 0 external network requests leave 127.0.0.1
		for _, pagePath := range []string{
			"/chapters/02-agent-workflow",
			"/print",
			"/guide",
			"/changelog",
			"/api-docs",
		} {
			cdp.navigate(t, ts.URL+pagePath)
			resNames := cdp.evalString(t, `performance.getEntriesByType('resource').map(r => r.name).join('\n')`)
			for _, line := range strings.Split(resNames, "\n") {
				u := strings.TrimSpace(line)
				if u == "" || strings.HasPrefix(u, "data:") || strings.HasPrefix(u, "blob:") {
					continue
				}
				if !strings.HasPrefix(u, ts.URL) {
					t.Fatalf("BT-06: page %s made external subresource request to %q (want only %s)", pagePath, u, ts.URL)
				}
			}
		}
		for _, u := range cdp.networkURLs {
			if strings.HasPrefix(u, "data:") || strings.HasPrefix(u, "blob:") || strings.HasPrefix(u, "chrome") || u == "about:blank" {
				continue
			}
			if !strings.HasPrefix(u, ts.URL) {
				t.Fatalf("BT-06: CDP Network.requestWillBeSent captured external request %q (want only %s)", u, ts.URL)
			}
		}

		// Verify self-hosted Scalar mounted /openapi.json inside #openapi-viewer-mount with zero external CDN/font/proxy requests
		var scalarRendered string
		for attempt := 0; attempt < 25; attempt++ {
			scalarRendered = cdp.evalString(t, `(() => {
				const mount = document.getElementById('openapi-viewer-mount');
				if (!mount) return 'no-mount';
				const txt = mount.innerText || mount.textContent || '';
				if (txt.includes('GhostBook') && (txt.includes('GetTableOfContents') || txt.includes('Return Table of Contents'))) {
					return 'ok';
				}
				return 'waiting:' + txt.slice(0, 120);
			})()`)
			if scalarRendered == "ok" {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		if scalarRendered != "ok" {
			t.Fatalf("BT-06: expected self-hosted Scalar to render OpenAPI 3.1 reference inside #openapi-viewer-mount, got %q", scalarRendered)
		}
		// Re-check network requests after Scalar finishes async mount & /openapi.json fetch
		for _, u := range cdp.networkURLs {
			if strings.HasPrefix(u, "data:") || strings.HasPrefix(u, "blob:") || strings.HasPrefix(u, "chrome") || u == "about:blank" {
				continue
			}
			if !strings.HasPrefix(u, ts.URL) {
				t.Fatalf("BT-06: post-Scalar CDP Network.requestWillBeSent captured external request %q (want only %s)", u, ts.URL)
			}
		}

		// BT-07: Verify KaTeX self-hosted WOFF2 math fonts & equation rendering on Chapter 2
		cdp.navigate(t, ts.URL+"/chapters/02-agent-workflow")
		time.Sleep(350 * time.Millisecond)
		fontCheck := cdp.evalString(t, `(async () => {
			await document.fonts.ready;
			return String(document.fonts.check('16px KaTeX_Main'));
		})()`)
		if fontCheck != "true" {
			t.Fatalf("BT-07: expected self-hosted KaTeX_Main WOFF2 font to be loaded and verified, got %s", fontCheck)
		}

		// BT-08: Verify inline Mermaid SVG rendering, native <a href="/chapters/.../diagrams/1"> link, and .mermaid-expand-badge
		hasMermaidSVG := cdp.evalString(t, `String(!!document.querySelector('.mermaid-container a.mermaid-diagram-link svg') && document.querySelector('.mermaid-container svg').getBoundingClientRect().width > 200)`)
		if hasMermaidSVG != "true" {
			t.Fatalf("BT-08: expected rendered .mermaid-container a.mermaid-diagram-link svg with width > 200px")
		}
		linkHref := cdp.evalString(t, `document.querySelector('.mermaid-container a.mermaid-diagram-link').getAttribute('href')`)
		activeRev := cdp.evalString(t, `document.body.getAttribute('data-active-rev')`)
		expectedDiagramHref := "/chapters/02-agent-workflow/rev/" + activeRev + "/diagrams/1"
		if linkHref != expectedDiagramHref {
			t.Fatalf("BT-08: expected a.mermaid-diagram-link href=%q, got %q", expectedDiagramHref, linkHref)
		}
		badgeText := cdp.evalString(t, `document.querySelector('.mermaid-container .mermaid-expand-badge').textContent.trim()`)
		if !strings.Contains(badgeText, "Open Diagram") {
			t.Fatalf("BT-08: expected .mermaid-expand-badge on .mermaid-container, got %q", badgeText)
		}

		// BT-09..12: Theme switching survival, @media print hiding, and standalone white-canvas diagram rendering
		cdp.eval(t, `setReaderTheme('dark')`)
		time.Sleep(150 * time.Millisecond)
		badgeSurvived := cdp.evalString(t, `String(!!document.querySelector('.mermaid-container .mermaid-expand-badge') && !!document.querySelector('.mermaid-container a.mermaid-diagram-link svg') && getComputedStyle(document.querySelector('.mermaid-container')).backgroundColor === 'rgb(255, 255, 255)')`)
		darkHref := cdp.evalString(t, `document.querySelector('.mermaid-container a.mermaid-diagram-link').getAttribute('href')`)
		if badgeSurvived != "true" || darkHref != expectedDiagramHref {
			t.Fatalf("BT-12: expected .mermaid-container to keep #ffffff background and href=%q in dark mode, got survived=%s href=%q", expectedDiagramHref, badgeSurvived, darkHref)
		}
		cdp.eval(t, `setReaderTheme('light')`)
		time.Sleep(150 * time.Millisecond)

		// Emulate @media print at US-Letter width (816px) and verify .book-sidebar, .studio-topbar, and .mermaid-expand-badge are display:none
		// and body prose scales down cleanly to US-Letter print typography (~10pt = 13.33px, never screen 18-19px)
		cdp.setViewport(t, 816, 1056, false)
		_, _ = cdp.call("Emulation.setEmulatedMedia", map[string]any{"media": "print"})
		printSidebarDisplay := cdp.evalString(t, `getComputedStyle(document.getElementById('bookSidebar')).display`)
		printBadgeDisplay := cdp.evalString(t, `getComputedStyle(document.querySelector('.mermaid-expand-badge')).display`)
		printBodyFontPx := cdp.evalString(t, `String(parseFloat(getComputedStyle(document.getElementById('chapterProse')).fontSize).toFixed(2))`)
		printH1FontPx := cdp.evalString(t, `String(parseFloat(getComputedStyle(document.querySelector('#chapterProse h1')).fontSize).toFixed(2))`)
		if printSidebarDisplay != "none" || printBadgeDisplay != "none" {
			t.Fatalf("unexpected @media print styles: sidebar=%s badge=%s", printSidebarDisplay, printBadgeDisplay)
		}
		if printBodyFontPx != "13.33" {
			t.Fatalf("expected @media print body prose font-size 10pt (13.33px), got %spx", printBodyFontPx)
		}
		if printH1FontPx != "25.33" {
			t.Fatalf("expected @media print h1 font-size 19pt (25.33px), got %spx", printH1FontPx)
		}
		_, _ = cdp.call("Emulation.setEmulatedMedia", map[string]any{"media": "screen"})

		// Navigate browser to /chapters/02-agent-workflow/rev/{sha}/diagrams/1 and verify standalone white-canvas SVG rendering with zero POST write-back
		cdp.setViewport(t, 1440, 900, false)
		cdp.navigate(t, ts.URL+expectedDiagramHref)
		time.Sleep(300 * time.Millisecond)
		standaloneSVG := cdp.evalString(t, `String(!!document.querySelector('#standaloneMermaidPre svg') && getComputedStyle(document.body).backgroundColor === 'rgb(255, 255, 255)')`)
		if standaloneSVG != "true" {
			t.Fatalf("expected standalone diagram page to render SVG on #ffffff canvas without network write-back")
		}
		cdp.screenshot(t, shotPath("bt09-mermaid-native-svg.png"))

		// Verify minimal permalink banner on outdated revision (r1 of 01-system-architecture) in both Light and Dark themes
		cdp.navigate(t, ts.URL+"/chapters/01-system-architecture/rev/r1")
		time.Sleep(250 * time.Millisecond)
		for _, th := range []string{"light", "dark"} {
			cdp.eval(t, fmt.Sprintf("setReaderTheme(%q)", th))
			bannerCheck := cdp.evalString(t, `(() => {
				const b = document.getElementById('permalinkLineageBanner');
				const btn = document.getElementById('btnPermalinkViewLatest');
				if (!b || !btn) return 'missing';
				const cs = getComputedStyle(btn);
				const rect = b.getBoundingClientRect();
				const noRestore = !b.innerText.includes('Restore');
				return String(noRestore && rect.height <= 80 && cs.color !== cs.backgroundColor && cs.textDecorationLine === 'none');
			})()`)
			if bannerCheck != "true" {
				t.Fatalf("permalink banner check failed in theme %s: got %s", th, bannerCheck)
			}
		}
	})

	// =========================================================================
	// BT-13 to BT-16: HTML Agent Discovery Tags, JSON-LD, Fetch Content Negotiation, & Raw Markdown Rendering
	// =========================================================================
	t.Run("BT-13_to_BT-16_AgentDiscoveryJSONLDAndMarkdownNegotiation", func(t *testing.T) {
		cdp.setViewport(t, 1440, 900, false)

		// Create a fresh chapter with a Mermaid diagram so diagram.html?noreplace=1 can be inspected before SVG caching
		if _, err := eng.CreateChapter(context.Background(), &engine.CreateChapterInput{
			Slug:            "90-agent-diagram-check",
			Title:           "Chapter 90: Agent Diagram Check",
			InitialMarkdown: "# Chapter 90: Agent Diagram Check\n\n```mermaid\nflowchart LR\n  Agent[\"AI Agent\"] --> MD[\"Raw Markdown\"]\n```\n",
			CommitMessage:   "Add chapter 90 for BT-13 diagram.html discovery verification",
		}); err != nil {
			t.Fatalf("CreateChapter 90: %v", err)
		}

		ch1Info, err := eng.ReadChapter(context.Background(), &engine.ReadChapterInput{Slug: "01-system-architecture", Revision: "r1"})
		if err != nil {
			t.Fatalf("ReadChapter ch1 r1: %v", err)
		}
		ch90Info, err := eng.ReadChapter(context.Background(), &engine.ReadChapterInput{Slug: "90-agent-diagram-check"})
		if err != nil {
			t.Fatalf("ReadChapter ch90: %v", err)
		}

		// BT-13 & BT-16: Verify <link>, <meta>, JSON-LD, and 0x0 visual footprint across all 6 HTML templates
		discoveryPages := []struct {
			path       string
			wantMDHref string
			wantLDType string
		}{
			{"/chapters/01-system-architecture", "/chapters/01-system-architecture.md", "TechArticle"},
			{"/chapters/01-system-architecture/rev/r1", "/rev/" + ch1Info.RevisionSHA + "/chapters/01-system-architecture.md", "TechArticle"},
			{"/print", "/book.md", "Book"},
			{"/guide", "/guide.md", "TechArticle"},
			{"/changelog", "/changelog.md", "TechArticle"},
			{"/api-docs", "/guide.md", "WebAPI"},
			{"/chapters/90-agent-diagram-check/diagrams/1?noreplace=1", "/chapters/90-agent-diagram-check/rev/" + ch90Info.RevisionSHA + "/diagrams/1.mmd", "ImageObject"},
		}

		for _, dp := range discoveryPages {
			cdp.navigate(t, ts.URL+dp.path)
			time.Sleep(150 * time.Millisecond)

			checkResult := cdp.evalString(t, fmt.Sprintf(`(() => {
				const llms = document.querySelector('link[rel="alternate"][href="/llms.txt"]');
				const llmsFull = document.querySelector('link[rel="alternate"][href="/llms-full.txt"]');
				const alt = document.querySelector('link[rel="alternate"][type="text/markdown"][href="' + %q + '"]');
				const meta = document.querySelector('meta[name="markdown-url"]');
				const metaLlms = document.querySelector('meta[name="llms-txt"]');
				const metaLlmsFull = document.querySelector('meta[name="llms-full-txt"]');
				const ldEl = document.getElementById('agentDiscoveryJsonLd');
				if (!llms || llms.getAttribute('href') !== '/llms.txt' || !metaLlms || metaLlms.getAttribute('content') !== '/llms.txt') return 'bad-llms';
				if (!llmsFull || llmsFull.getAttribute('href') !== '/llms-full.txt' || !metaLlmsFull || metaLlmsFull.getAttribute('content') !== '/llms-full.txt') return 'bad-llms-full';
				if (!alt || alt.getAttribute('href') !== %q) return 'bad-alt:' + (alt ? alt.getAttribute('href') : 'null');
				if (!meta || meta.getAttribute('content') !== %q) return 'bad-meta:' + (meta ? meta.getAttribute('content') : 'null');
				if (!ldEl) return 'missing-jsonld';
				const rect = ldEl.getBoundingClientRect();
				if (rect.width !== 0 || rect.height !== 0) return 'visible-jsonld';
				let parsed;
				try { parsed = JSON.parse(ldEl.textContent); } catch (e) { return 'invalid-json:' + e.message; }
				if (parsed['@context'] !== 'https://schema.org' || parsed['@type'] !== %q) return 'bad-ld-type:' + parsed['@type'];
				return 'ok';
			})()`, dp.wantMDHref, dp.wantMDHref, dp.wantMDHref, dp.wantLDType))
			if checkResult != "ok" {
				t.Fatalf("BT-13/BT-16 failed on %s: %s", dp.path, checkResult)
			}
		}

		// BT-14 & UT-SSR-06c: Verify browser fetch() is strictly blocked by CSP connect-src 'none', while HTTP Accept: text/markdown works natively
		cdp.navigate(t, ts.URL+"/u/"+alice.AuthIdentifier()+"/chapters/01-system-architecture")
		time.Sleep(150 * time.Millisecond)
		for _, u := range cdp.xhrOrFetchURLs {
			if u != "Fetch:"+ts.URL+"/openapi.json" {
				t.Fatalf("UT-SSR-06: expected ZERO book-reader XHR/Fetch/WebSocket calls (only standalone Scalar /openapi.json allowed), got %v", cdp.xhrOrFetchURLs)
			}
		}
		cspBlockedFetch := cdp.evalString(t, `(async () => {
			try {
				await fetch('/openapi.json');
				return 'unexpected-fetch-allowed';
			} catch (e) {
				return 'blocked-by-csp';
			}
		})()`)
		if cspBlockedFetch != "blocked-by-csp" {
			t.Fatalf("UT-SSR-06: expected CSP connect-src 'none' to block in-page fetch(), got %s", cspBlockedFetch)
		}

		// BT-15: Direct Chrome navigation to /llms.txt and /chapters/01-system-architecture.md renders raw text/markdown with zero HTML sniffing
		for _, rawPath := range []string{"/llms.txt", "/chapters/01-system-architecture.md"} {
			cdp.navigate(t, ts.URL+rawPath)
			time.Sleep(150 * time.Millisecond)
			docMime := cdp.evalString(t, `document.contentType`)
			if docMime != "text/markdown" {
				t.Fatalf("BT-15: expected Chrome document.contentType === 'text/markdown' on %s, got %q", rawPath, docMime)
			}
		}

		// Re-verify zero external network requests across all BT-13..BT-16 navigations
		for _, u := range cdp.networkURLs {
			if strings.HasPrefix(u, "data:") || strings.HasPrefix(u, "blob:") || strings.HasPrefix(u, "chrome") || u == "about:blank" {
				continue
			}
			if !strings.HasPrefix(u, ts.URL) {
				t.Fatalf("BT-16: unexpected external network request %q (want only %s)", u, ts.URL)
			}
		}
	})

	t.Run("UT-TL-06_FrontPageAndChangelogTimelineDesktopAndMobileLayout", func(t *testing.T) {
		mockGemini := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"candidates": [{
					"content": {
						"parts": [{"text": "{\"milestones\":[{\"revisions\":[3,4],\"title\":\"pure-Go Git Custody Economics\",\"summary\":\"Updated institutional credit yield targets and custody fee tier assumptions across two sleeves.\",\"chapter_slugs\":[\"01-system-architecture\",\"02-agent-workflow\"],\"authors\":[\"Alice Chen\",\"Bob Rivera\"]},{\"revisions\":[2],\"title\":\"Tool-First Onboarding Sequence\",\"summary\":\"Clarified zero-migration portfolio ingestion steps ahead of balance-sheet integration.\",\"chapter_slugs\":[\"04-deployment-ops\"],\"authors\":[\"Carol Park\"]}]}"}]
					}
				}]
			}`))
		}))
		defer mockGemini.Close()

		eng.SetBriefSynthesizer(engine.NewBriefSynthesizer("gm_cdp_test", "gemini-3-flash-preview", mockGemini.URL))
		if _, err := eng.SynthesizeBriefingIfNeeded(context.Background()); err != nil {
			t.Fatalf("SynthesizeBriefingIfNeeded: %v", err)
		}

		// Desktop 1440x900 check on / + local <time> formatting + dark theme + collapse/expand
		_, _ = cdp.call("Emulation.setDeviceMetricsOverride", map[string]any{
			"width":             1440,
			"height":            900,
			"deviceScaleFactor": 1,
			"mobile":            false,
		})
		cdp.navigate(t, ts.URL+"/")
		time.Sleep(200 * time.Millisecond)

		desktopCheck := cdp.evalString(t, `(() => {
			const root = document.getElementById('frontPageBriefing');
			const feed = document.getElementById('frontPageTimeline');
			if (!root || !feed) return 'missing-top-level-timeline';
			if (root.querySelector('details')) return 'unexpected-card-details-wrapper';
			const entries = feed.querySelectorAll('.timeline-entry');
			if (entries.length !== 2) return 'bad-entry-count:' + entries.length;
			const timeEl = feed.querySelector('time.timeline-time');
			if (!timeEl || !timeEl.textContent.trim()) return 'missing-time';
			const activeSidebar = document.querySelector('.book-sidebar .toc-item.active');
			if (!activeSidebar || activeSidebar.getAttribute('href') !== '/timeline') return 'bad-active-sidebar';
			if (document.documentElement.scrollWidth > document.documentElement.clientWidth) {
				return 'desktop-overflow:' + document.documentElement.scrollWidth + '>' + document.documentElement.clientWidth;
			}
			setReaderTheme('dark');
			return 'ok';
		})()`)
		if desktopCheck != "ok" {
			t.Fatalf("UT-TL-06 desktop check failed: %s", desktopCheck)
		}

		// Mobile 375x812 viewport overflow check on both / and /changelog
		_, _ = cdp.call("Emulation.setDeviceMetricsOverride", map[string]any{
			"width":             375,
			"height":            812,
			"deviceScaleFactor": 2,
			"mobile":            true,
		})
		time.Sleep(150 * time.Millisecond)
		mobileHomeCheck := cdp.evalString(t, `(() => {
			const card = document.getElementById('frontPageBriefing');
			if (!card) return 'missing-card';
			const rect = card.getBoundingClientRect();
			if (rect.width <= 0 || rect.right > window.innerWidth + 1) {
				return 'card-bounds:' + rect.right + '>' + window.innerWidth;
			}
			if (document.documentElement.scrollWidth > document.documentElement.clientWidth) {
				return 'mobile-overflow:' + document.documentElement.scrollWidth + '>' + document.documentElement.clientWidth;
			}
			return 'ok';
		})()`)
		if mobileHomeCheck != "ok" {
			t.Fatalf("UT-TL-06 mobile 375px check on / failed: %s", mobileHomeCheck)
		}

		cdp.navigate(t, ts.URL+"/changelog")
		time.Sleep(150 * time.Millisecond)
		changelogCheck := cdp.evalString(t, `(() => {
			const h1 = document.querySelector('h1');
			const tbl = document.getElementById('rawCommitLedger');
			if (!h1 || !h1.textContent.includes('Git Commit Log') || !tbl) return 'missing-commit-log';
			if (document.querySelector('.timeline-feed')) return 'unexpected-duplicate-timeline';
			if (document.documentElement.scrollWidth > document.documentElement.clientWidth) {
				return 'changelog-mobile-overflow:' + document.documentElement.scrollWidth + '>' + document.documentElement.clientWidth;
			}
			return 'ok';
		})()`)
		if changelogCheck != "ok" {
			t.Fatalf("UT-TL-06 /changelog mobile check failed: %s", changelogCheck)
		}

		// E2E-CDP-01: Navigate to /STYLE_GUIDE via sidebar link and verify governance card + zero overflow
		_, _ = cdp.call("Emulation.setDeviceMetricsOverride", map[string]any{
			"width":             1440,
			"height":            900,
			"deviceScaleFactor": 1,
			"mobile":            false,
		})
		cdp.navigate(t, ts.URL+"/")
		time.Sleep(150 * time.Millisecond)
		styleLinkHref := cdp.evalString(t, `(() => {
			const a = document.querySelector('.book-sidebar a[href="/STYLE_GUIDE"]');
			return a ? a.getAttribute('href') : 'missing';
		})()`)
		if styleLinkHref != "/STYLE_GUIDE" {
			t.Fatalf("E2E-CDP-01: expected sidebar link to /STYLE_GUIDE, got %q", styleLinkHref)
		}
		cdp.navigate(t, ts.URL+"/STYLE_GUIDE")
		time.Sleep(150 * time.Millisecond)
		stylePageCheck := cdp.evalString(t, `(() => {
			const gov = document.getElementById('styleGuideGovernanceBanner');
			const cfg = document.getElementById('activeBookConfigCard');
			const active = document.querySelector('.book-sidebar .toc-item.active');
			if (!gov || !cfg) return 'missing-governance-card';
			if (!active || active.getAttribute('href') !== '/STYLE_GUIDE') return 'bad-active-link';
			if (document.documentElement.scrollWidth > document.documentElement.clientWidth) {
				return 'style-guide-overflow:' + document.documentElement.scrollWidth + '>' + document.documentElement.clientWidth;
			}
			return 'ok';
		})()`)
		if stylePageCheck != "ok" {
			t.Fatalf("E2E-CDP-01 /STYLE_GUIDE check failed: %s", stylePageCheck)
		}
	})
}

// TestBrowserEndToEndSidebarActiveScroll verifies that rendering any page with an
// off-screen active chapter scrolls #bookSidebar to reveal the active item and its
// unfolded outline without using sessionStorage or shifting window.scrollY, while
// leaving top-of-book chapters at scrollTop = 0.
func TestBrowserEndToEndSidebarActiveScroll(t *testing.T) {
	ts, eng, _ := setupTestServer(t)
	ctx := context.Background()

	for i := 1; i <= 28; i++ {
		slug := fmt.Sprintf("ch-%02d", i)
		title := fmt.Sprintf("Chapter %02d: Sidebar Scroll Verification", i)
		body := fmt.Sprintf("# %s\n\n## Overview\n\nContent for chapter %02d.\n\n## Implementation\n\nDetails for chapter %02d.\n", title, i, i)
		if _, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
			Slug:            slug,
			Title:           title,
			InitialMarkdown: body,
			CommitMessage:   fmt.Sprintf("Add %s for sidebar active scroll browser test", slug),
		}); err != nil {
			t.Fatalf("CreateChapter %s: %v", slug, err)
		}
	}

	cdp := startChromeCDP(t, ts.URL+"/")
	cdp.setViewport(t, 1440, 760, false)

	waitForPath := func(t *testing.T, wantPath string) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			got := cdp.evalString(t, `window.location.pathname + '|' + document.readyState`)
			if got == wantPath+"|complete" {
				time.Sleep(150 * time.Millisecond)
				return
			}
			time.Sleep(60 * time.Millisecond)
		}
		got := cdp.evalString(t, `window.location.pathname + '|' + document.readyState`)
		t.Fatalf("timed out waiting for %q|complete, got %q", wantPath, got)
	}

	// 1. Clicking a deep sidebar chapter scrolls it into the upper third of #bookSidebar
	//    with its unfolded outline visible, zero window.scrollY shift, and zero sessionStorage.
	cdp.navigate(t, ts.URL+"/chapters/ch-01")
	cdp.evalWithUserGesture(t, `document.querySelector('#bookSidebar a.toc-item[href="/chapters/ch-22"]').click()`)
	waitForPath(t, "/chapters/ch-22")

	deepCheck := cdp.evalString(t, `(() => {
		const sb = document.getElementById('bookSidebar');
		const active = sb.querySelector('.toc-item.active');
		const outline = document.getElementById('activeChapterOutline');
		if (!sb || !active || !outline) return 'missing-elements';
		if (active.getAttribute('href') !== '/chapters/ch-22') return 'bad-active:' + active.getAttribute('href');
		if (sb.scrollTop < 200) return 'not-scrolled:' + sb.scrollTop;
		if (window.scrollY !== 0) return 'window-shifted:' + window.scrollY;
		if (sessionStorage.length !== 0) return 'unexpected-session-storage:' + sessionStorage.length;
		const sbRect = sb.getBoundingClientRect();
		const activeRect = active.getBoundingClientRect();
		const outlineRect = outline.getBoundingClientRect();
		if (activeRect.top < sbRect.top || activeRect.bottom > sbRect.bottom) return 'active-out-of-view';
		if (outlineRect.bottom > sbRect.bottom) return 'outline-clipped';
		return 'ok';
	})()`)
	if deepCheck != "ok" {
		t.Fatalf("deep sidebar click check failed: %s", deepCheck)
	}

	// 2. Pager navigation to the next deep chapter keeps the new active chapter visible.
	cdp.evalWithUserGesture(t, `document.querySelector('.chapter-pager a[href="/chapters/ch-23"]').click()`)
	waitForPath(t, "/chapters/ch-23")
	pagerCheck := cdp.evalString(t, `(() => {
		const sb = document.getElementById('bookSidebar');
		const active = sb.querySelector('.toc-item.active');
		const sbRect = sb.getBoundingClientRect();
		const activeRect = active.getBoundingClientRect();
		if (sb.scrollTop < 200) return 'not-scrolled:' + sb.scrollTop;
		if (activeRect.top < sbRect.top || activeRect.bottom > sbRect.bottom) return 'active-out-of-view';
		return 'ok';
	})()`)
	if pagerCheck != "ok" {
		t.Fatalf("pager navigation check failed: %s", pagerCheck)
	}

	// 3. Direct URL load to a deep chapter scrolls it into view cleanly.
	cdp.navigate(t, ts.URL+"/chapters/ch-26")
	directCheck := cdp.evalString(t, `(() => {
		const sb = document.getElementById('bookSidebar');
		const active = sb.querySelector('.toc-item.active');
		const sbRect = sb.getBoundingClientRect();
		const activeRect = active.getBoundingClientRect();
		if (sb.scrollTop < 200) return 'not-scrolled:' + sb.scrollTop;
		if (activeRect.top < sbRect.top || activeRect.bottom > sbRect.bottom) return 'active-out-of-view';
		return 'ok';
	})()`)
	if directCheck != "ok" {
		t.Fatalf("direct deep-chapter navigation check failed: %s", directCheck)
	}

	// 4. Top-of-book pages (/ and early chapters) stay at scrollTop = 0 so brand header and search stay visible.
	cdp.navigate(t, ts.URL+"/chapters/ch-01")
	topScroll := cdp.evalString(t, `String(Math.round(document.getElementById('bookSidebar').scrollTop))`)
	if topScroll != "0" {
		t.Fatalf("expected scrollTop=0 on early chapter ch-01, got %s", topScroll)
	}

	cdp.navigate(t, ts.URL+"/")
	homeScroll := cdp.evalString(t, `String(Math.round(document.getElementById('bookSidebar').scrollTop))`)
	if homeScroll != "0" {
		t.Fatalf("expected scrollTop=0 on /, got %s", homeScroll)
	}

	cdp.assertNoBrowserErrors(t, ts.URL)
}

func TestBrowserEndToEnd_ActionBoardInteractions(t *testing.T) {
	ts, eng, _ := setupTestServer(t)
	ctx := context.Background()
	now := time.Now().UTC()
	overdueDate := now.AddDate(0, 0, -30).Format("2006-01-02")
	recentDate := now.AddDate(0, 0, -2).Format("2006-01-02")

	if _, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:  "01-storage",
		Title: "Chapter 1: Storage Engine",
		InitialMarkdown: strings.Join([]string{
			"# Chapter 1: Storage Engine",
			"",
			"## Write Path",
			"",
			"> **[TODO · Alice Chen · " + overdueDate + "]:** Benchmark NVMe WAL flush latency under load.",
			"",
			"> **[Comment · Bob Rivera · " + recentDate + "]:** Confirm WAL fsync group commit size.",
			"",
			"> **[Question · Alice Chen · " + recentDate + "]:** Should learner nodes participate in pre-vote?",
			"",
			"> **[TODO · Bob Rivera · " + recentDate + "]:** Remove temporary debug log before release.",
		}, "\n"),
		CommitMessage: "Seed storage chapter with board callouts",
	}); err != nil {
		t.Fatalf("CreateChapter: %v", err)
	}
	if _, err := eng.PatchChapter(ctx, &engine.PatchChapterInput{
		Slug:          "01-storage",
		OldText:       "> **[TODO · Bob Rivera · " + recentDate + "]:** Remove temporary debug log before release.",
		NewText:       "Temporary debug log removed.",
		CommitMessage: "Resolve debug log TODO",
	}); err != nil {
		t.Fatalf("PatchChapter resolve: %v", err)
	}

	cdp := startChromeCDP(t, ts.URL+"/board")
	cdp.setViewport(t, 1440, 900, false)

	// 1. Initial Kanban render and KPI strip counts (including Question and Overdue).
	initCheck := cdp.evalString(t, `(() => {
		const g = (id) => (document.getElementById(id) || {}).textContent || '';
		const res = [g('statOpenTotal'), g('statTodoTotal'), g('statCommentTotal'), g('statQuestionTotal'), g('statOverdueTotal'), g('statResolvedTotal')].join(',');
		const kanbanHidden = document.getElementById('boardKanbanView').hidden;
		const tableHidden = document.getElementById('boardTableView').hidden;
		return res + '|' + kanbanHidden + '|' + tableHidden;
	})()`)
	if initCheck != "3,1,1,1,1,1|false|true" {
		t.Fatalf("unexpected initial board state: got %q, want 3,1,1,1,1,1|false|true", initCheck)
	}

	// 2. Owner filter pill updates all KPI counters (including Overdue and Question) and syncs URL.
	cdp.evalWithUserGesture(t, `document.querySelector('.board-owner-chip[data-owner="bob rivera"]').click()`)
	ownerCheck := cdp.evalString(t, `(() => {
		const g = (id) => (document.getElementById(id) || {}).textContent || '';
		const res = [g('statOpenTotal'), g('statTodoTotal'), g('statCommentTotal'), g('statQuestionTotal'), g('statOverdueTotal'), g('statResolvedTotal')].join(',');
		return res + '|' + window.location.search;
	})()`)
	if ownerCheck != "1,0,1,0,0,1|?owner=bob+rivera" {
		t.Fatalf("unexpected Bob Rivera owner filter state: got %q, want 1,0,1,0,0,1|?owner=bob+rivera", ownerCheck)
	}

	// 3. Reset to All Owners, toggle Overdue 14d+, verify only overdue open item remains.
	cdp.evalWithUserGesture(t, `document.querySelector('.board-owner-chip[data-owner=""]').click()`)
	cdp.evalWithUserGesture(t, `document.getElementById('boardOverdueToggle').click()`)
	overdueCheck := cdp.evalString(t, `(() => {
		const g = (id) => (document.getElementById(id) || {}).textContent || '';
		return [g('statOpenTotal'), g('statOverdueTotal'), g('statResolvedTotal'), window.location.search].join('|');
	})()`)
	if overdueCheck != "1|1|0|?overdue=1" {
		t.Fatalf("unexpected overdue toggle state: got %q, want 1|1|0|?overdue=1", overdueCheck)
	}
	cdp.evalWithUserGesture(t, `document.getElementById('boardOverdueToggle').click()`)

	// 4. Switch to Table view, verify localStorage persistence and zero badge-to-summary overlap.
	cdp.evalWithUserGesture(t, `document.getElementById('btnBoardViewList').click()`)
	tableCheck := cdp.evalString(t, `(() => {
		const kanbanHidden = document.getElementById('boardKanbanView').hidden;
		const tableHidden = document.getElementById('boardTableView').hidden;
		const saved = localStorage.getItem('ghostbook_board_view');
		const firstRow = document.querySelector('#boardTableView tbody tr');
		const badges = firstRow.querySelector('.board-table-badges');
		const summary = firstRow.querySelector('.board-table-summary');
		const overlap = badges.getBoundingClientRect().right > summary.getBoundingClientRect().left + 1;
		return [kanbanHidden, tableHidden, saved, overlap, window.location.search].join('|');
	})()`)
	if tableCheck != "true|false|list|false|?view=list" {
		t.Fatalf("unexpected table view state: got %q, want true|false|list|false|?view=list", tableCheck)
	}

	// 5. Reload /board without query string restores Table view from localStorage;
	//    explicit URL query ?owner=alice+chen&view=kanban hydrates Kanban + Alice filter.
	cdp.navigate(t, ts.URL+"/board")
	if got := cdp.evalString(t, `String(document.getElementById('boardTableView').hidden)`); got != "false" {
		t.Fatalf("expected persisted Table view on reload, got tableView.hidden=%s", got)
	}
	cdp.navigate(t, ts.URL+"/board?owner=alice+chen&view=kanban")
	hydrated := cdp.evalString(t, `(() => {
		const g = (id) => (document.getElementById(id) || {}).textContent || '';
		return [document.getElementById('boardKanbanView').hidden, g('statOpenTotal'), g('statOverdueTotal')].join('|');
	})()`)
	if hydrated != "false|2|1" {
		t.Fatalf("unexpected URL-hydrated board state: got %q, want false|2|1", hydrated)
	}

	// 6. Chapter page Save PDF button fires window.print() cleanly.
	cdp.navigate(t, ts.URL+"/chapters/01-storage")
	printFired := cdp.evalWithUserGesture(t, `(() => {
		let called = false;
		window.print = () => { called = true; };
		const btn = document.getElementById('btnChapterPrint');
		if (!btn) return 'missing';
		btn.click();
		return called ? 'ok' : 'not-called';
	})()`)
	if printFired != "ok" {
		t.Fatalf("expected #btnChapterPrint to invoke window.print(), got %q", printFired)
	}

	cdp.assertNoBrowserErrors(t, ts.URL)
}

func TestBrowserEndToEnd_BFCacheStateSync(t *testing.T) {
	ts, eng, _ := setupTestServer(t)
	ctx := context.Background()

	// Enable an announcement banner via BOOK_CONFIG so every page renders #announcementBar.
	cfgCh, err := eng.ReadChapter(ctx, &engine.ReadChapterInput{Slug: "BOOK_CONFIG"})
	if err != nil {
		t.Fatalf("read BOOK_CONFIG: %v", err)
	}
	if _, err := eng.PatchChapter(ctx, &engine.PatchChapterInput{
		Slug:          "BOOK_CONFIG",
		OldText:       cfgCh.ContentMarkdown,
		NewText:       `{"announcement":{"id":"bfcache-test-1","text":"Scheduled maintenance tonight","link_url":"/changelog","link_label":"Details","dismissible":true}}`,
		CommitMessage: "Enable announcement bar for bfcache test",
	}); err != nil {
		t.Fatalf("patch BOOK_CONFIG: %v", err)
	}
	for _, ch := range []struct {
		slug  string
		title string
		body  string
	}{
		{"01-bf-a", "Chapter 1: BFCache Alpha", "# Chapter 1: BFCache Alpha\n\nAlpha content.\n"},
		{"02-bf-b", "Chapter 2: BFCache Beta", "# Chapter 2: BFCache Beta\n\nBeta content.\n"},
	} {
		if _, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
			Slug:            ch.slug,
			Title:           ch.title,
			InitialMarkdown: ch.body,
			CommitMessage:   "Add " + ch.slug,
		}); err != nil {
			t.Fatalf("CreateChapter %s: %v", ch.slug, err)
		}
	}

	cdp := startChromeCDP(t, ts.URL+"/chapters/01-bf-a")
	cdp.setViewport(t, 1440, 900, false)

	waitForPath := func(t *testing.T, wantPath string) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if got := cdp.evalString(t, `window.location.pathname + '|' + document.readyState`); got == wantPath+"|complete" {
				time.Sleep(150 * time.Millisecond)
				return
			}
			time.Sleep(60 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for pathname %q complete, got %q", wantPath, cdp.evalString(t, `window.location.pathname + '|' + document.readyState`))
	}

	// 1. Desktop (1440x900): start on Chapter 1 in light theme with visible announcement bar,
	//    attach a probe to verify genuine browser bfcache restoration (ev.persisted === true).
	initState := cdp.evalString(t, `(() => {
		window.__bfPersisted = false;
		window.addEventListener('pageshow', (ev) => { if (ev.persisted) window.__bfPersisted = true; });
		const sel = document.getElementById('themeSelect');
		sel.value = 'light';
		sel.dispatchEvent(new Event('change', { bubbles: true }));
		const bar = document.getElementById('announcementBar');
		return [
			document.documentElement.getAttribute('data-theme'),
			sel.value,
			bar ? getComputedStyle(bar).display : 'missing'
		].join('|');
	})()`)
	if initState != "light|light|block" && initState != "light|light|flex" {
		t.Fatalf("unexpected initial Chapter 1 state: %q", initState)
	}

	// Navigate via normal sidebar link to Chapter 2 so Chapter 1 enters Chrome bfcache.
	cdp.evalWithUserGesture(t, `document.querySelector('#bookSidebar a.toc-item[href="/chapters/02-bf-b"]').click()`)
	waitForPath(t, "/chapters/02-bf-b")

	// On Chapter 2, switch to dark theme and dismiss the announcement banner.
	ch2State := cdp.evalWithUserGesture(t, `(() => {
		const sel = document.getElementById('themeSelect');
		sel.value = 'dark';
		sel.dispatchEvent(new Event('change', { bubbles: true }));
		const dismissBtn = document.getElementById('announcementDismissBtn');
		if (dismissBtn) dismissBtn.click();
		return [
			document.documentElement.getAttribute('data-theme'),
			document.documentElement.getAttribute('data-announcement-dismissed') || ''
		].join('|');
	})()`)
	if ch2State != "dark|true" {
		t.Fatalf("expected Chapter 2 dark|true after changes, got %q", ch2State)
	}

	// Navigate Back into Chapter 1 from bfcache.
	cdp.evalWithUserGesture(t, `window.history.back()`)
	waitForPath(t, "/chapters/01-bf-a")

	desktopBack := cdp.evalString(t, `(() => {
		const sel = document.getElementById('themeSelect');
		const bar = document.getElementById('announcementBar');
		return [
			String(Boolean(window.__bfPersisted)),
			document.documentElement.getAttribute('data-theme') || '',
			sel ? sel.value : '',
			document.documentElement.getAttribute('data-announcement-dismissed') || '',
			bar ? getComputedStyle(bar).display : 'missing'
		].join('|');
	})()`)
	if desktopBack != "true|dark|dark|true|none" {
		t.Fatalf("desktop bfcache Back state mismatch: got %q, want true|dark|dark|true|none", desktopBack)
	}

	// 2. Mobile (390x844): open drawer on Chapter 1, tap Chapter 2 link, press Back,
	//    and confirm bfcache restores with mobile drawer and backdrop cleanly closed.
	cdp.setViewport(t, 390, 844, true)
	cdp.navigate(t, ts.URL+"/chapters/01-bf-a")
	cdp.evalWithUserGesture(t, `(() => {
		window.__bfMobilePersisted = false;
		window.addEventListener('pageshow', (ev) => { if (ev.persisted) window.__bfMobilePersisted = true; });
		document.getElementById('sidebarToggleBtn').click();
	})()`)
	if got := cdp.evalString(t, `String(document.getElementById('bookSidebar').classList.contains('mobile-open'))`); got != "true" {
		t.Fatalf("expected mobile sidebar drawer open before click, got %s", got)
	}
	cdp.evalWithUserGesture(t, `document.querySelector('#bookSidebar a.toc-item[href="/chapters/02-bf-b"]').click()`)
	waitForPath(t, "/chapters/02-bf-b")
	cdp.evalWithUserGesture(t, `window.history.back()`)
	waitForPath(t, "/chapters/01-bf-a")

	mobileBack := cdp.evalString(t, `(() => {
		const sb = document.getElementById('bookSidebar');
		const bd = document.getElementById('sidebarBackdrop');
		return [
			String(Boolean(window.__bfMobilePersisted)),
			String(sb.classList.contains('mobile-open')),
			String(bd.classList.contains('open'))
		].join('|');
	})()`)
	if mobileBack != "true|false|false" {
		t.Fatalf("mobile bfcache Back drawer mismatch: got %q, want true|false|false", mobileBack)
	}

	cdp.assertNoBrowserErrors(t, ts.URL)
}

func TestBrowserEndToEnd_OutlineHierarchyCopyAndSlidesMetadata(t *testing.T) {
	ts, eng, _ := setupTestServer(t)
	ctx := context.Background()

	// 1. Create a chapter with orphan H3 before H2, numbered H2 ("7. ..."), dotted H3 ("7.1 ..."),
	// unnumbered H2/H3, and an overdue TODO callout.
	if _, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:  "appendix-l-benchmarks",
		Title: "Appendix L: Platform Page Benchmarks",
		InitialMarkdown: strings.Join([]string{
			"# Appendix L: Platform Page Benchmarks",
			"",
			"### Leading Context Note",
			"",
			"Intro note before first H2.",
			"",
			"## 7. Visual Layout & SVG Patterns",
			"",
			"### 7.1 Fourteen-Screenshot Visual Anatomy",
			"",
			"> **[TODO · Alice Chen · 2025-01-10]:** Verify dotted subsection anchor jump.",
			"",
			"## Unnumbered Takeaways",
			"",
			"### Compact Action Bar",
			"",
			"Body text.",
		}, "\n"),
		CommitMessage: "Add Appendix L for outline fidelity test",
	}); err != nil {
		t.Fatalf("CreateChapter appendix-l-benchmarks: %v", err)
	}

	// 2. Create a 3-level nested chapter hierarchy (depth 0 -> depth 1 -> depth 2) and an unrelated branch.
	if _, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:            "tree-parent",
		Title:           "Chapter 10: Tree Parent",
		InitialMarkdown: "# Chapter 10: Tree Parent\n\n## Overview\n\nParent body.\n",
		CommitMessage:   "Add depth-0 parent chapter",
	}); err != nil {
		t.Fatalf("CreateChapter tree-parent: %v", err)
	}
	if _, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:            "tree-child",
		Title:           "Chapter 10.1: Tree Child",
		ParentSlug:      "tree-parent",
		InitialMarkdown: "# Chapter 10.1: Tree Child\n\n## Details\n\nChild body.\n",
		CommitMessage:   "Add depth-1 child chapter",
	}); err != nil {
		t.Fatalf("CreateChapter tree-child: %v", err)
	}
	if _, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:            "tree-grandchild",
		Title:           "Appendix L.1: Prototype UX Benchmark Audit",
		ParentSlug:      "tree-child",
		InitialMarkdown: "# Appendix L.1: Prototype UX Benchmark Audit\n\n## Audit Summary\n\nGrandchild body.\n",
		CommitMessage:   "Add depth-2 grandchild chapter",
	}); err != nil {
		t.Fatalf("CreateChapter tree-grandchild: %v", err)
	}
	if _, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:            "other-parent",
		Title:           "Chapter 11: Other Parent",
		InitialMarkdown: "# Chapter 11: Other Parent\n\nOther parent.\n",
		CommitMessage:   "Add unrelated depth-0 chapter",
	}); err != nil {
		t.Fatalf("CreateChapter other-parent: %v", err)
	}
	if _, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:            "other-child",
		Title:           "Chapter 11.1: Other Child",
		ParentSlug:      "other-parent",
		InitialMarkdown: "# Chapter 11.1: Other Child\n\nOther child.\n",
		CommitMessage:   "Add unrelated depth-1 chapter",
	}); err != nil {
		t.Fatalf("CreateChapter other-child: %v", err)
	}

	// 3. Create a Draft slide chapter to test clean PDF /Title metadata and document.title restoration.
	if _, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:  "draft-referral-deck",
		Title: "Draft: Investor Referral Deck",
		InitialMarkdown: strings.Join([]string{
			"# Draft: Investor Referral Deck",
			"",
			"```svg slide",
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 960 540" width="960" height="540"><title>Slide One</title><rect width="960" height="540" fill="#ffffff"/><text x="80" y="140" font-size="36" fill="#111111">Investor Referral Deck</text></svg>`,
			"```",
		}, "\n"),
		CommitMessage: "Add draft slide deck chapter",
	}); err != nil {
		t.Fatalf("CreateChapter draft-referral-deck: %v", err)
	}

	cdp := startChromeCDP(t, ts.URL+"/")
	cdp.setViewport(t, 1440, 900, false)

	// A. Sidebar outline matches body headings verbatim (no G. rewrite, no "a. 7.1" double prefix, orphan H3 kept)
	cdp.navigate(t, ts.URL+"/chapters/appendix-l-benchmarks")
	outlineCheck := cdp.evalString(t, `(() => {
		const outline = document.getElementById('activeChapterOutline');
		if (!outline) return 'missing-outline';
		const links = Array.from(outline.querySelectorAll('a'));
		const labels = links.map(a => {
			const sp = a.querySelector('span');
			return (sp ? sp.textContent : a.textContent).trim();
		});
		const want = [
			'Leading Context Note',
			'7. Visual Layout & SVG Patterns',
			'7.1 Fourteen-Screenshot Visual Anatomy',
			'Unnumbered Takeaways',
			'Compact Action Bar'
		];
		if (JSON.stringify(labels) !== JSON.stringify(want)) {
			return 'labels:' + JSON.stringify(labels);
		}
		if (links[0].classList.contains('sub-folded')) {
			return 'orphan-h3-folded';
		}
		for (const a of links) {
			const id = a.getAttribute('data-target-id');
			if (!id || !document.getElementById(id)) return 'broken-target:' + id;
		}
		return 'ok';
	})()`)
	if outlineCheck != "ok" {
		t.Fatalf("sidebar outline fidelity check failed: %s", outlineCheck)
	}

	// A2. Stale editorial callout badge localizes cleanly when <html lang="ko">
	koStaleCheck := cdp.evalString(t, `(() => {
		const prevLang = document.documentElement.lang;
		document.querySelectorAll('.editorial-callout-stale').forEach(el => el.remove());
		document.documentElement.lang = 'ko';
		annotateStaleEditorialCallouts();
		const koText = (document.querySelector('.editorial-callout-stale')?.textContent || '').trim();
		document.documentElement.lang = prevLang;
		if (!koText.endsWith('일 경과')) return 'bad-ko-stale:' + koText;
		return 'ok';
	})()`)
	if koStaleCheck != "ok" {
		t.Fatalf("Korean stale callout badge check failed: %s", koStaleCheck)
	}

	// B. Rapid double-click on Copy Permalink must NOT corrupt button label permanently
	permalinkCheck := cdp.evalString(t, `(() => {
		const btn = document.getElementById('btnCopyPermalink');
		if (!btn) return 'missing';
		const initial = btn.textContent;
		const origClip = navigator.clipboard;
		Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined });
		document.execCommand = () => true;
		btn.click();
		const afterFirst = btn.textContent;
		btn.click();
		const afterSecond = btn.textContent;
		const storedOrig = btn.dataset.origLabel || '';
		Object.defineProperty(navigator, 'clipboard', { configurable: true, value: origClip });
		if (afterFirst !== '✓ Permalink Copied' || afterSecond !== '✓ Permalink Copied') {
			return 'copied-state:' + afterFirst + '|' + afterSecond;
		}
		if (storedOrig !== initial) {
			return 'corrupted-orig:' + storedOrig + '!==' + initial;
		}
		return 'ok';
	})()`)
	if permalinkCheck != "ok" {
		t.Fatalf("permalink double-click check failed: %s", permalinkCheck)
	}

	// C. Depth-2 grandchild chapter keeps its depth-1 parent visible while collapsing unrelated depth-1 chapters,
	//    and sidebar formats "Appendix L.1:" -> "L.1 ..." and "Chapter 10.1:" -> "10.1 ..." cleanly.
	cdp.navigate(t, ts.URL+"/chapters/tree-grandchild")
	depthCheck := cdp.evalString(t, `(() => {
		const child = document.querySelector('#bookSidebar .toc-item[data-slug="tree-child"]');
		const grand = document.querySelector('#bookSidebar .toc-item[data-slug="tree-grandchild"]');
		const other = document.querySelector('#bookSidebar .toc-item[data-slug="other-child"]');
		if (!child || !grand || !other) return 'missing-items';
		if (child.classList.contains('sub-collapsed')) return 'depth1-parent-collapsed';
		if (grand.classList.contains('sub-collapsed')) return 'depth2-active-collapsed';
		if (!other.classList.contains('sub-collapsed')) return 'unrelated-child-not-collapsed';
		const childLabel = child.textContent.trim();
		const grandLabel = grand.textContent.trim();
		if (childLabel !== '10.1 Tree Child') return 'bad-child-label:' + childLabel;
		if (grandLabel !== 'L.1 Prototype UX Benchmark Audit') return 'bad-grand-label:' + grandLabel;
		return 'ok';
	})()`)
	if depthCheck != "ok" {
		t.Fatalf("depth-2 TOC folding & dotted title check failed: %s", depthCheck)
	}

	// D. Action Board: Table view empty state on zero filter matches + board-copy-btn fallback without navigator.clipboard
	cdp.navigate(t, ts.URL+"/board?view=list")
	boardCheck := cdp.evalString(t, `(() => {
		const emptyRow = document.getElementById('boardTableEmptyRow');
		const search = document.getElementById('boardSearchInput');
		const copyBtn = document.querySelector('#boardTableView .board-copy-btn');
		if (!emptyRow || !search || !copyBtn) return 'missing-board-els';
		if (!emptyRow.hidden) return 'empty-row-visible-initially';
		const origClip = navigator.clipboard;
		Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined });
		document.execCommand = () => true;
		copyBtn.click();
		const copiedText = copyBtn.textContent.trim();
		copyBtn.click();
		Object.defineProperty(navigator, 'clipboard', { configurable: true, value: origClip });
		if (copiedText !== 'Copied') return 'board-copy-fallback-failed:' + copiedText;
		search.value = 'zzznomatch999';
		search.dispatchEvent(new Event('input', { bubbles: true }));
		if (emptyRow.hidden) return 'empty-row-still-hidden-on-no-match';
		search.value = '';
		search.dispatchEvent(new Event('input', { bubbles: true }));
		if (!emptyRow.hidden) return 'empty-row-not-rehidden';
		return 'ok';
	})()`)
	if boardCheck != "ok" {
		t.Fatalf("board table empty state & copy fallback check failed: %s", boardCheck)
	}

	// E. Guide copy button rapid double-click keeps original label in dataset.origLabel
	cdp.navigate(t, ts.URL+"/guide")
	guideCopyCheck := cdp.evalString(t, `(() => {
		const btn = document.querySelector('[data-copy-target="claudeMcpUrl"]');
		if (!btn) return 'missing';
		const initial = btn.textContent;
		const origClip = navigator.clipboard;
		Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined });
		document.execCommand = () => true;
		btn.click();
		btn.click();
		Object.defineProperty(navigator, 'clipboard', { configurable: true, value: origClip });
		if (btn.textContent !== '✓ Copied!') return 'not-copied:' + btn.textContent;
		if (btn.dataset.origLabel !== initial) return 'corrupted:' + btn.dataset.origLabel;
		return 'ok';
	})()`)
	if guideCopyCheck != "ok" {
		t.Fatalf("guide double-click copy check failed: %s", guideCopyCheck)
	}

	// F. Save Slides PDF sanitizes document.title (strips "Draft:" and "· Book Title") during print
	//    so PDF /Title metadata does not leak internal book names, and restores document.title on afterprint.
	cdp.navigate(t, ts.URL+"/chapters/draft-referral-deck")
	slideTitleCheck := cdp.evalWithUserGesture(t, `(() => {
		const origTitle = document.title;
		const origPrint = window.print;
		let titleDuringPrint = '';
		window.print = () => { titleDuringPrint = document.title; };
		document.getElementById('btnChapterPrintSlides').click();
		window.print = origPrint;
		return JSON.stringify({ origTitle, titleDuringPrint });
	})()`)
	if !strings.Contains(slideTitleCheck, `"titleDuringPrint":"Investor Referral Deck"`) {
		t.Fatalf("expected Save Slides PDF to set clean document.title 'Investor Referral Deck', got %s", slideTitleCheck)
	}
	rawPDF, err := cdp.call("Page.printToPDF", map[string]any{
		"preferCSSPageSize":   true,
		"printBackground":     true,
		"displayHeaderFooter": false,
	})
	if err != nil {
		t.Fatalf("Page.printToPDF draft-referral-deck: %v", err)
	}
	var pdfRes struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(rawPDF, &pdfRes); err != nil {
		t.Fatalf("unmarshal printToPDF: %v", err)
	}
	pdfBytes, err := base64.StdEncoding.DecodeString(pdfRes.Data)
	if err != nil {
		t.Fatalf("decode printToPDF: %v", err)
	}
	if bytes.Contains(pdfBytes, []byte("Draft:")) {
		t.Errorf("slides-only PDF metadata leaked 'Draft:' prefix")
	}
	if !bytes.Contains(pdfBytes, []byte("Investor Referral Deck")) {
		t.Errorf("slides-only PDF metadata missing clean title 'Investor Referral Deck'")
	}

	restoredTitle := cdp.evalString(t, `(() => {
		window.dispatchEvent(new Event('afterprint'));
		return document.title;
	})()`)
	if !strings.HasPrefix(restoredTitle, "Draft: Investor Referral Deck · ") {
		t.Fatalf("expected document.title restored after afterprint, got %q", restoredTitle)
	}

	cdp.assertNoBrowserErrors(t, ts.URL)
}
