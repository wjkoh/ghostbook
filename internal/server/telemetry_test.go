package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/server"
	"github.com/wjkoh/ghostbook/internal/store"
)

func TestRedactSecretInPath_AllPositionsAndEncodings(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"/u/alice@example.com:supersecret123/mcp", "/u/alice@example.com:***/mcp"},
		{"/.well-known/oauth-protected-resource/u/alice@example.com:supersecret123/mcp", "/.well-known/oauth-protected-resource/u/alice@example.com:***/mcp"},
		{"/.well-known/oauth-authorization-server/u/bob@example.com%3Atopsecret99/mcp", "/.well-known/oauth-authorization-server/u/bob@example.com:***/mcp"},
		{"/proxy/book/u/carol@example.com:key456/guide", "/proxy/book/u/carol@example.com:***/guide"},
		{"/u/opaque-bearer-token/mcp", "/u/***/mcp"},
		{"/.well-known/oauth-protected-resource/u/opaque-bearer-token/mcp", "/.well-known/oauth-protected-resource/u/***/mcp"},
		{"/chapters/01-system-architecture", "/chapters/01-system-architecture"},
		{"/favicon.ico", "/favicon.ico"},
	}
	for _, tc := range cases {
		got := server.RedactSecretInPath(tc.in)
		if got != tc.want {
			t.Errorf("RedactSecretInPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if strings.Contains(got, "supersecret123") || strings.Contains(got, "topsecret99") || strings.Contains(got, "key456") || strings.Contains(got, "opaque-bearer-token") {
			t.Errorf("secret leaked in redacted path %q", got)
		}
	}
}

func TestClientIPForLog_LoopbackTrustBoundary(t *testing.T) {
	// Trusted loopback proxy respects CF-Connecting-IP then first X-Forwarded-For hop
	reqCF := httptest.NewRequest(http.MethodGet, "/", nil)
	reqCF.RemoteAddr = "127.0.0.1:54321"
	reqCF.Header.Set("CF-Connecting-IP", "203.0.113.42")
	reqCF.Header.Set("X-Forwarded-For", "198.51.100.9, 10.0.0.1")
	if got := server.ClientIPForLog(reqCF); got != "203.0.113.42" {
		t.Errorf("expected CF-Connecting-IP behind loopback, got %q", got)
	}

	reqXFF := httptest.NewRequest(http.MethodGet, "/", nil)
	reqXFF.RemoteAddr = "[::1]:54321"
	reqXFF.Header.Set("X-Forwarded-For", "198.51.100.9, 10.0.0.1")
	if got := server.ClientIPForLog(reqXFF); got != "198.51.100.9" {
		t.Errorf("expected first XFF hop behind ::1 loopback, got %q", got)
	}

	// Non-loopback client cannot spoof forwarded IP headers
	reqDirect := httptest.NewRequest(http.MethodGet, "/", nil)
	reqDirect.RemoteAddr = "192.0.2.55:41000"
	reqDirect.Header.Set("CF-Connecting-IP", "203.0.113.99")
	reqDirect.Header.Set("X-Forwarded-For", "203.0.113.99")
	if got := server.ClientIPForLog(reqDirect); got != "192.0.2.55:41000" {
		t.Errorf("expected RemoteAddr when non-loopback, got %q", got)
	}
}

func TestTelemetry_FaviconHealthzVersionAndCounters(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "studio.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng, err := engine.NewBookEngine(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090")
	if err != nil {
		t.Fatalf("NewBookEngine: %v", err)
	}

	tel := server.NewRequestTelemetry()
	handler := server.NewHTTPHandler(eng, server.HTTPHandlerOptions{
		Version:   "v0.1.8",
		Telemetry: tel,
	})

	// 1. /healthz exposes version field cleanly
	hRec := httptest.NewRecorder()
	handler.ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hRec.Code != http.StatusOK {
		t.Fatalf("/healthz expected 200, got %d", hRec.Code)
	}
	var health map[string]any
	if err := json.Unmarshal(hRec.Body.Bytes(), &health); err != nil {
		t.Fatalf("unmarshal /healthz: %v", err)
	}
	if health["status"] != "ok" || health["version"] != "v0.1.8" {
		t.Errorf("unexpected /healthz payload: %+v", health)
	}

	// 2. /favicon.ico returns 200 SVG instead of 404 warning noise
	fRec := httptest.NewRecorder()
	handler.ServeHTTP(fRec, httptest.NewRequest(http.MethodGet, "/favicon.ico", nil))
	if fRec.Code != http.StatusOK || !strings.Contains(fRec.Header().Get("Content-Type"), "image/svg+xml") {
		t.Errorf("expected 200 image/svg+xml for /favicon.ico, got %d %q", fRec.Code, fRec.Header().Get("Content-Type"))
	}

	// 3. Static 404 increments Status4xx and StaticErrors; unauth MCP increments MCPRequests & Status4xx
	sRec := httptest.NewRecorder()
	handler.ServeHTTP(sRec, httptest.NewRequest(http.MethodGet, "/static/vendor/fonts/does-not-exist.woff2", nil))
	if sRec.Code != http.StatusNotFound {
		t.Errorf("expected 404 for missing static font, got %d", sRec.Code)
	}
	mRec := httptest.NewRecorder()
	handler.ServeHTTP(mRec, httptest.NewRequest(http.MethodGet, "/mcp", nil))
	if mRec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for unauthenticated /mcp, got %d", mRec.Code)
	}

	if tel.TotalRequests.Load() != 4 || tel.Status4xx.Load() != 2 || tel.StaticErrors.Load() != 1 || tel.MCPRequests.Load() != 1 || tel.Status5xx.Load() != 0 {
		t.Errorf("unexpected telemetry counters: total=%d 4xx=%d 5xx=%d staticErr=%d mcp=%d",
			tel.TotalRequests.Load(), tel.Status4xx.Load(), tel.Status5xx.Load(), tel.StaticErrors.Load(), tel.MCPRequests.Load())
	}

	// 4. StartRuntimeHeartbeat ticks and shuts down cleanly on context cancel
	hbCtx, cancel := context.WithTimeout(context.Background(), 35*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.StartRuntimeHeartbeat(hbCtx, eng, "v0.1.8", tel, 15*time.Millisecond)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("StartRuntimeHeartbeat did not exit on context cancel")
	}
}
