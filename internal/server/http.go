package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wjkoh/ghostbook/gen/book/v1/bookv1connect"
	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/renderer"
	"github.com/wjkoh/ghostbook/internal/store"
)

func withUserAgent(ctx context.Context, ua string) context.Context {
	return engine.WithUserAgent(ctx, ua)
}

func userAgentFromContext(ctx context.Context) string {
	return engine.UserAgentFromContext(ctx)
}

func extractTokenFromRequest(r *http.Request) string {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
		return strings.TrimSpace(authHeader[7:])
	}
	return authHeader
}

func writeUnauthorized(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"code":    "unauthenticated",
		"message": msg,
	})
}

func writeJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(payload)
}

func computeStrongETag(body []byte) string {
	sum := sha256.Sum256(body)
	return `"sha256-` + hex.EncodeToString(sum[:]) + `"`
}

func etagMatches(ifNoneMatchHeader, etag string) bool {
	hdr := strings.TrimSpace(ifNoneMatchHeader)
	if hdr == "" || etag == "" {
		return false
	}
	if hdr == "*" {
		return true
	}
	target := strings.TrimPrefix(etag, "W/")
	for _, part := range strings.Split(hdr, ",") {
		candidate := strings.TrimPrefix(strings.TrimSpace(part), "W/")
		if candidate == target {
			return true
		}
	}
	return false
}

func buildDiscoveryLinkHeader(alternateHref, alternateType, canonicalHref, canonicalType string) string {
	var parts []string
	if strings.TrimSpace(alternateHref) != "" && strings.TrimSpace(alternateType) != "" {
		parts = append(parts, fmt.Sprintf("<%s>; rel=\"alternate\"; type=%q", alternateHref, alternateType))
	}
	if strings.TrimSpace(canonicalHref) != "" && strings.TrimSpace(canonicalType) != "" {
		parts = append(parts, fmt.Sprintf("<%s>; rel=\"canonical\"; type=%q", canonicalHref, canonicalType))
	}
	parts = append(parts,
		`</llms.txt>; rel="llms-txt"; type="text/markdown"`,
		`</llms-full.txt>; rel="llms-full-txt"; type="text/markdown"`,
		`</openapi.json>; rel="service-desc"; type="application/vnd.oai.openapi+json"`,
	)
	return strings.Join(parts, ", ")
}

func writeHTMLResponse(w http.ResponseWriter, r *http.Request, pageBytes []byte, err error, markdownAltPath string) {
	if err != nil {
		slog.Error("render_html_failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	etag := computeStrongETag(pageBytes)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "Accept, User-Agent")
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Link", buildDiscoveryLinkHeader(markdownAltPath, "text/markdown", "", ""))
	if r != nil && etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(pageBytes)))
	if r != nil && r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(pageBytes)
}

func writeMarkdownPayload(w http.ResponseWriter, r *http.Request, body string, immutable bool, alternateHTMLPath, canonicalMDPath string) {
	rawBytes := []byte(body)
	etag := computeStrongETag(rawBytes)
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Vary", "Accept, User-Agent")
	if immutable {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Link", buildDiscoveryLinkHeader(alternateHTMLPath, "text/html", canonicalMDPath, "text/markdown"))
	if r != nil && etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(rawBytes)))
	if r != nil && r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(rawBytes)
}

func writeMarkdownExportResult(w http.ResponseWriter, r *http.Request, res *engine.MarkdownExportResult, immutable bool, alternateHTMLPath, canonicalMDPath string) {
	if res.HeadSHA != "" {
		w.Header().Set("X-Book-Head-Revision", res.HeadSHA)
	}
	if res.HeadRevisionNumber > 0 {
		w.Header().Set("X-Book-Head-Revision-Number", fmt.Sprintf("r%d", res.HeadRevisionNumber))
	}
	if res.RevisionSHA != "" {
		w.Header().Set("X-Book-Revision", res.RevisionSHA)
	}
	if res.RevisionNumber > 0 {
		w.Header().Set("X-Book-Revision-Number", fmt.Sprintf("r%d", res.RevisionNumber))
	}
	w.Header().Set("X-Chapter-Is-Latest", strconv.FormatBool(res.IsLatest))
	if res.WordCount >= 0 {
		w.Header().Set("X-Chapter-Word-Count", strconv.Itoa(int(res.WordCount)))
	}
	writeMarkdownPayload(w, r, res.Markdown, immutable, alternateHTMLPath, canonicalMDPath)
}

func AuthMiddleware(eng *engine.BookEngine, next http.Handler) http.Handler {
	return authMiddlewareWithLimiter(eng, nil, next)
}

func authMiddlewareWithLimiter(eng *engine.BookEngine, limiter *authFailureLimiter, next http.Handler) http.Handler {
	return authMiddlewareWithAuthController(eng, limiter, nil, next)
}

func authMiddlewareWithAuthController(eng *engine.BookEngine, limiter *authFailureLimiter, authCtrl *authController, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := withUserAgent(r.Context(), r.Header.Get("User-Agent"))
		if existing := engine.AuthorFromContext(ctx); existing != nil {
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		clientKey := clientRateLimitKey(r)
		if limited, retryAfter := limiter.isLimited(clientKey); limited {
			slog.Warn("auth_rate_limited", "path", redactSecretInPath(r.URL.Path), "client_ip", clientKey, "retry_after", retryAfter)
			writeTooManyRequests(w, retryAfter)
			return
		}
		rawToken := extractTokenFromRequest(r)
		if rawToken == "" {
			limiter.recordFailure(clientKey)
			slog.Warn("auth_rejected", "path", redactSecretInPath(r.URL.Path), "reason", "missing_token", "remote_addr", r.RemoteAddr)
			if authCtrl != nil {
				w.Header().Set("WWW-Authenticate", authCtrl.wwwAuthenticateHeader())
			}
			writeUnauthorized(w, "missing co-author email or bearer token")
			return
		}
		var (
			author *store.Author
			err    error
		)
		if authCtrl != nil {
			author, err = authCtrl.authenticateMCPBearer(ctx, rawToken)
		} else {
			author, err = eng.Store().Authenticate(ctx, rawToken)
		}
		if err != nil {
			limiter.recordFailure(clientKey)
			slog.Warn("auth_rejected", "path", redactSecretInPath(r.URL.Path), "reason", "invalid_token", "remote_addr", r.RemoteAddr)
			if authCtrl != nil {
				w.Header().Set("WWW-Authenticate", authCtrl.wwwAuthenticateHeader())
			}
			writeUnauthorized(w, "invalid or revoked co-author email/token")
			return
		}
		ctx = engine.WithAuthor(ctx, author)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func splitEmailRoutePath(p string) (rawEmailPart, suffix string, ok bool) {
	rest := strings.TrimPrefix(p, "/u/")
	if rest == "" {
		return "", "", false
	}
	slashIdx := strings.IndexByte(rest, '/')
	if slashIdx < 0 {
		return rest, "/", true
	}
	if slashIdx == 0 {
		return "", "", false
	}
	return rest[:slashIdx], rest[slashIdx:], true
}

type noStoreResponseWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *noStoreResponseWriter) enforceNoStore() {
	if w.wroteHeader {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Del("Expires")
}

func (w *noStoreResponseWriter) WriteHeader(code int) {
	w.enforceNoStore()
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *noStoreResponseWriter) Write(b []byte) (int, error) {
	w.enforceNoStore()
	w.wroteHeader = true
	return w.ResponseWriter.Write(b)
}

func (w *noStoreResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *noStoreResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func EmailURLRouterMiddleware(eng *engine.BookEngine, mcpHandler http.Handler, connectHandler http.Handler, next http.Handler) http.Handler {
	return emailURLRouterMiddlewareWithLimiter(eng, nil, mcpHandler, connectHandler, next)
}

func emailURLRouterMiddlewareWithLimiter(eng *engine.BookEngine, limiter *authFailureLimiter, mcpHandler http.Handler, connectHandler http.Handler, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/u/") {
			next.ServeHTTP(w, r)
			return
		}
		// Never allow shared proxies or browsers to cache secret-bearing /u/... URLs.
		nw := &noStoreResponseWriter{ResponseWriter: w}
		nw.enforceNoStore()

		clientKey := clientRateLimitKey(r)
		if limited, retryAfter := limiter.isLimited(clientKey); limited {
			slog.Warn("email_route_rate_limited", "path", redactSecretInPath(r.URL.Path), "client_ip", clientKey, "retry_after", retryAfter)
			writeTooManyRequests(nw, retryAfter)
			return
		}

		rawEmailPart, suffix, ok := splitEmailRoutePath(r.URL.Path)
		if !ok {
			limiter.recordFailure(clientKey)
			slog.Warn("email_route_rejected", "path", redactSecretInPath(r.URL.Path), "reason", "malformed_path", "remote_addr", r.RemoteAddr)
			writeUnauthorized(nw, "malformed /u/{email}/... URL path")
			return
		}

		decodedEmail, err := url.PathUnescape(rawEmailPart)
		if err != nil {
			decodedEmail = rawEmailPart
		}
		ctx := withUserAgent(r.Context(), r.Header.Get("User-Agent"))
		author, err := eng.Store().Authenticate(ctx, decodedEmail)
		if err != nil {
			limiter.recordFailure(clientKey)
			slog.Warn("email_route_rejected", "path", redactSecretInPath(r.URL.Path), "reason", "unrecognized_author", "remote_addr", r.RemoteAddr)
			writeUnauthorized(nw, "unrecognized or revoked co-author email in URL path")
			return
		}
		ctx = engine.WithAuthor(ctx, author)
		r2 := r.Clone(ctx)
		r2.URL.Path = suffix
		r2.URL.RawPath = ""

		switch {
		case suffix == "/mcp" || strings.HasPrefix(suffix, "/mcp/"):
			mcpHandler.ServeHTTP(nw, r2)
		case strings.HasPrefix(suffix, "/book.v1.BookService/"):
			connectHandler.ServeHTTP(nw, r2)
		default:
			next.ServeHTTP(nw, r2)
		}
	})
}

func handleHealthz(eng *engine.BookEngine, version string) http.HandlerFunc {
	ver := strings.TrimSpace(version)
	if ver == "" {
		ver = "dev"
	}
	return func(w http.ResponseWriter, _ *http.Request) {
		headSHA := ""
		headRev := ""
		chaptersCount := 0
		var totalWords int32
		var openComments int32
		recentActivityCount := 0
		if snap := eng.CurrentSnapshot(); snap != nil {
			headSHA = snap.HeadCommitSHA
			if snap.HeadRevisionNumber > 0 {
				headRev = fmt.Sprintf("r%d", snap.HeadRevisionNumber)
			}
			chaptersCount = len(snap.Chapters)
			for _, ch := range snap.Chapters {
				totalWords += ch.WordCount
				openComments += ch.OpenCommentCount
			}
			recentActivityCount = len(snap.RecentActivity)
		}
		writeJSON(w, map[string]any{
			"status":                "ok",
			"version":               ver,
			"schema_version":        store.CurrentSchemaVersion,
			"head_sha":              headSHA,
			"head_revision":         headRev,
			"chapters_count":        chaptersCount,
			"total_words":           totalWords,
			"open_comments":         openComments,
			"recent_activity_count": recentActivityCount,
		})
	}
}

func verifyWebhookSignature(secret, sigHeader string, body []byte) bool {
	if secret == "" || sigHeader == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expectedSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(sigHeader), []byte(expectedSig))
}

func handleGitHubWebhook(eng *engine.BookEngine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "read body failed", http.StatusBadRequest)
			return
		}
		secret := strings.TrimSpace(os.Getenv("GITHUB_WEBHOOK_SECRET"))
		sigHeader := strings.TrimSpace(r.Header.Get("X-Hub-Signature-256"))
		if !verifyWebhookSignature(secret, sigHeader, body) {
			http.Error(w, "invalid webhook signature", http.StatusUnauthorized)
			return
		}
		if err := eng.SyncWithRemote(r.Context()); err != nil {
			slog.Error("github_webhook_sync_failed", "error", err)
			http.Error(w, "webhook sync failed", http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"status": "synced"})
	}
}

func maxBodyBytesMiddleware(maxBytes int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
		}
		next.ServeHTTP(w, r)
	})
}

// NewPprofHandler returns an HTTP handler serving Go runtime profiling routes
// strictly for mounting on a dedicated 127.0.0.1 loopback debug listener.
func NewPprofHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return mux
}

func newDynamicMCPProvider(eng *engine.BookEngine) func(*http.Request) *mcp.Server {
	var (
		mu      sync.RWMutex
		lastKey = eng.MCPName() + "\x00" + eng.StyleGuide()
		cached  = NewMCPServer(eng)
	)
	return func(_ *http.Request) *mcp.Server {
		currentKey := eng.MCPName() + "\x00" + eng.StyleGuide()
		mu.RLock()
		if currentKey == lastKey {
			srv := cached
			mu.RUnlock()
			return srv
		}
		mu.RUnlock()

		mu.Lock()
		defer mu.Unlock()
		currentKey = eng.MCPName() + "\x00" + eng.StyleGuide()
		if currentKey != lastKey {
			cached = NewMCPServer(eng)
			lastKey = currentKey
		}
		return cached
	}
}

// HTTPHandlerOptions customizes optional host reflection and path-prefix stripping on NewHTTPHandler.
// RequestTelemetry tracks lightweight atomic counters for periodic runtime health heartbeats.
type RequestTelemetry struct {
	StartedAt     time.Time
	TotalRequests atomic.Int64
	Status4xx     atomic.Int64
	Status5xx     atomic.Int64
	SlowRequests  atomic.Int64
	StaticErrors  atomic.Int64
	MCPRequests   atomic.Int64
}

func NewRequestTelemetry() *RequestTelemetry {
	return &RequestTelemetry{StartedAt: time.Now().UTC()}
}

// StartRuntimeHeartbeat logs periodic structured runtime and traffic telemetry until ctx is cancelled.
func StartRuntimeHeartbeat(ctx context.Context, eng *engine.BookEngine, version string, tel *RequestTelemetry, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Minute
	}
	if tel == nil {
		tel = NewRequestTelemetry()
	}
	ver := strings.TrimSpace(version)
	if ver == "" {
		ver = "dev"
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			headSHA, headRev, chapters := "", "", 0
			var (
				cacheStats engine.CommitCacheStats
				snapStats  engine.SnapshotCacheStats
			)
			if eng != nil {
				if snap := eng.CurrentSnapshot(); snap != nil {
					headSHA = snap.HeadCommitSHA
					if snap.HeadRevisionNumber > 0 {
						headRev = fmt.Sprintf("r%d", snap.HeadRevisionNumber)
					}
					chapters = len(snap.Chapters)
				}
				cacheStats = eng.CommitCacheStats()
				snapStats = eng.SnapshotCacheStats()
			}
			slog.Info("runtime_heartbeat",
				"version", ver,
				"uptime_sec", int64(time.Since(tel.StartedAt).Seconds()),
				"goroutines", runtime.NumGoroutine(),
				"heap_alloc_mb", float64(ms.HeapAlloc)/(1024*1024),
				"sys_mb", float64(ms.Sys)/(1024*1024),
				"head_rev", headRev,
				"head_sha", headSHA,
				"chapters", chapters,
				"requests_total", tel.TotalRequests.Load(),
				"requests_4xx", tel.Status4xx.Load(),
				"requests_5xx", tel.Status5xx.Load(),
				"requests_slow", tel.SlowRequests.Load(),
				"static_errors", tel.StaticErrors.Load(),
				"mcp_requests", tel.MCPRequests.Load(),
				"commit_cache_entries", cacheStats.Entries,
				"commit_cache_hits", cacheStats.FileHits,
				"commit_cache_misses", cacheStats.FileMisses,
				"commit_chain_hits", cacheStats.ChainHits,
				"render_cache_entries", snapStats.RenderEntries,
				"render_cache_hits", snapStats.RenderHits,
				"render_cache_misses", snapStats.RenderMisses,
			)
		}
	}
}

type HTTPHandlerOptions struct {
	AllowedHosts   []string
	URLPrefixStrip string
	Version        string
	Telemetry      *RequestTelemetry
	CustomCSS      []byte
	Auth           AuthConfig
}

const faviconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" rx="7" fill="#141413"/><path d="M8 10.5c0-.8.7-1.5 1.5-1.5h4.2c1.2 0 2.3.5 2.3 1.7V23c-.5-.8-1.4-1.2-2.5-1.2H9.5c-.8 0-1.5-.7-1.5-1.5v-9.8zm16 0c0-.8-.7-1.5-1.5-1.5h-4.2c-1.2 0-2.3.5-2.3 1.7V23c.5-.8 1.4-1.2 2.5-1.2h4c.8 0 1.5-.7 1.5-1.5v-9.8z" fill="none" stroke="#fcfcfa" stroke-width="1.8" stroke-linejoin="round"/></svg>`

const maxRPCBodyBytes = 16 << 20

func stripHostPortLower(rawHost string) string {
	h := strings.ToLower(strings.TrimSpace(rawHost))
	if h == "" {
		return ""
	}
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		return strings.Trim(parsedHost, "[]")
	}
	return strings.Trim(h, "[]")
}

func allowedHostsMiddleware(baseURL string, allowedHosts []string, next http.Handler) http.Handler {
	if len(allowedHosts) == 0 {
		return next
	}
	allowSet := map[string]bool{
		"localhost": true,
		"127.0.0.1": true,
		"::1":       true,
	}
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil && u.Host != "" {
		allowSet[strings.ToLower(u.Host)] = true
		allowSet[stripHostPortLower(u.Host)] = true
	}
	for _, h := range allowedHosts {
		clean := strings.ToLower(strings.TrimSpace(h))
		if clean != "" {
			allowSet[clean] = true
			allowSet[stripHostPortLower(clean)] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		reqHost := strings.ToLower(strings.TrimSpace(r.Host))
		if reqHost == "" || (!allowSet[reqHost] && !allowSet[stripHostPortLower(reqHost)]) {
			http.Error(w, "misdirected request: host not allowed", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isBrowserMCPNavigation(r *http.Request) bool {
	if r == nil || r.Method != http.MethodGet {
		return false
	}
	if strings.TrimSpace(r.Header.Get("Mcp-Session-Id")) != "" {
		return false
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	if !strings.Contains(accept, "text/html") {
		return false
	}
	if strings.Contains(accept, "text/event-stream") || strings.Contains(accept, "application/json") {
		return false
	}
	return true
}

// mcpBrowserHintMiddleware intercepts direct human browser GET navigations to /mcp (or /u/<cred>/mcp)
// while strictly preserving MCP Streamable HTTP semantics: it still returns HTTP 405 Method Not Allowed
// with Allow: POST, never echoes credentials into the body, and renders a friendly setup hint linking
// to the author's personalized /guide page. Programmatic MCP clients (POST, Accept: text/event-stream,
// Accept: application/json, or Mcp-Session-Id) pass straight through to the SDK handler untouched.
func mcpBrowserHintMiddleware(eng *engine.BookEngine, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isBrowserMCPNavigation(r) {
			next.ServeHTTP(w, r)
			return
		}
		guideHref := "/guide"
		switch r.URL.Path {
		case "/mcp":
			guideHref = "guide"
		case "/mcp/":
			guideHref = "../guide"
		}
		bookTitle := "GhostBook"
		if eng != nil {
			if t := strings.TrimSpace(eng.BookTitle()); t != "" {
				bookTitle = t
			}
		}
		greeting := "Your personal invite is active."
		if auth := engine.AuthorFromContext(r.Context()); auth != nil && strings.TrimSpace(auth.DisplayName) != "" {
			greeting = fmt.Sprintf("Hi %s — your personal invite is active.", strings.TrimSpace(auth.DisplayName))
		}
		w.Header().Set("Allow", "POST")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Vary", "Accept")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow">
<title>%s — Private MCP Endpoint</title>
<style>
body{margin:0;padding:24px;background:#faf8f5;color:#1c1b19;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;line-height:1.6}
main{max-width:540px;margin:8vh auto 0;padding:32px;background:#fff;border:1px solid #e7e2d9;border-radius:10px}
.eyebrow{margin:0 0 8px;font-size:12px;letter-spacing:.06em;text-transform:uppercase;color:#6e675f}
h1{margin:0 0 12px;font-size:22px;line-height:1.3}
p{margin:0 0 16px;color:#3d3934;font-size:15px}
.btn{display:inline-block;padding:10px 18px;background:#1c1b19;color:#faf8f5;text-decoration:none;border-radius:6px;font-weight:600;font-size:14px}
.btn:hover{opacity:.9}
.meta{margin:20px 0 0;padding-top:16px;border-top:1px solid #efebe3;font-size:12px;color:#7a7268}
</style>
</head>
<body>
<main>
<p class="eyebrow">%s · Private MCP Endpoint</p>
<h1>This link is for your AI app, not a web browser</h1>
<p>%s Copy this URL from the address bar and paste it into your AI client&#39;s MCP settings (Claude, ChatGPT, Cursor, or another MCP-compatible app).</p>
<p><a class="btn" href="%s">Open Personalized Setup Guide &rarr;</a></p>
<p class="meta">HTTP 405 Method Not Allowed · MCP Streamable HTTP expects POST requests.</p>
</main>
</body>
</html>
`, html.EscapeString(bookTitle), html.EscapeString(bookTitle), html.EscapeString(greeting), guideHref)
	})
}

func NewHTTPHandler(eng *engine.BookEngine, opts ...HTTPHandlerOptions) http.Handler {
	var cfg HTTPHandlerOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	rawMCPHandler := mcp.NewStreamableHTTPHandler(newDynamicMCPProvider(eng), &mcp.StreamableHTTPOptions{
		DisableLocalhostProtection: true,
		Stateless:                  true,
	})
	mcpHTTPHandler := mcpBrowserHintMiddleware(eng, maxBodyBytesMiddleware(maxRPCBodyBytes, rawMCPHandler))

	connectAdapter := NewConnectAdapter(eng)
	connectPath, rawConnectHandler := bookv1connect.NewBookServiceHandler(connectAdapter)
	connectHandler := maxBodyBytesMiddleware(maxRPCBodyBytes, rawConnectHandler)

	tel := cfg.Telemetry
	if tel == nil {
		tel = NewRequestTelemetry()
	}
	authLimiter := newAuthFailureLimiter(defaultAuthFailureLimit, defaultAuthFailureWindow, defaultAuthFailureMaxTracked)
	renderCache := newStudioRenderCache()

	var authCtrl *authController
	if cfg.Auth.IsGoogleSSO() {
		authCtrl = newAuthController(eng, cfg.Auth)
	}

	mux := http.NewServeMux()
	if authCtrl != nil {
		authCtrl.registerRoutes(mux)
	}
	mux.Handle("/mcp", authMiddlewareWithAuthController(eng, authLimiter, authCtrl, mcpHTTPHandler))
	mux.Handle("/mcp/", authMiddlewareWithAuthController(eng, authLimiter, authCtrl, mcpHTTPHandler))
	mux.Handle(connectPath, authMiddlewareWithAuthController(eng, authLimiter, authCtrl, connectHandler))
	mux.HandleFunc("/openapi.json", ServeOpenAPISpecWithTitleFn(eng.BaseURL(), eng.BookTitle, cfg.AllowedHosts...))
	mux.HandleFunc("/api-docs", ServeOpenAPIDocs(eng))
	mux.HandleFunc("/docs", ServeOpenAPIDocs(eng))
	if len(cfg.CustomCSS) > 0 {
		customCSSBytes := append([]byte(nil), cfg.CustomCSS...)
		customCSSETag := computeStrongETag(customCSSBytes)
		mux.HandleFunc("/static/custom.css", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			if strings.TrimSpace(r.URL.Query().Get("v")) != "" {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "public, max-age=3600")
			}
			w.Header().Set("ETag", customCSSETag)
			if etagMatches(r.Header.Get("If-None-Match"), customCSSETag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(customCSSBytes)))
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusOK)
				return
			}
			_, _ = w.Write(customCSSBytes)
		})
	}
	mux.Handle("/static/", http.StripPrefix("/static/", renderer.StaticAssetsHandler()))
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = io.WriteString(w, faviconSVG)
	})
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = io.WriteString(w, RobotsTxtBody)
	})
	mux.HandleFunc("/healthz", handleHealthz(eng, cfg.Version))
	mux.HandleFunc("/api/github-webhook", handleGitHubWebhook(eng))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		serveWebStudio(eng, renderCache, cfg.URLPrefixStrip, w, r)
	})

	var rootHandler http.Handler = mux
	if authCtrl != nil {
		rootHandler = authCtrl.webSSOMiddleware(mux)
	}
	if authCtrl != nil && !cfg.Auth.AllowURLEmbeddedTokens {
		nextHandler := rootHandler
		rootHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/u/") {
				w.Header().Set("WWW-Authenticate", authCtrl.wwwAuthenticateHeader())
				writeUnauthorized(w, "URL-embedded secret paths are disabled in google-sso mode; use /mcp with OAuth 2.1")
				return
			}
			nextHandler.ServeHTTP(w, r)
		})
	} else {
		rootHandler = emailURLRouterMiddlewareWithLimiter(eng, authLimiter, mcpHTTPHandler, connectHandler, rootHandler)
	}

	return allowedHostsMiddleware(eng.BaseURL(), cfg.AllowedHosts,
		requestLoggerMiddleware(eng, tel, rootHandler))
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	bytes       int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if !r.wroteHeader {
		r.status = code
		r.wroteHeader = true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.status = http.StatusOK
		r.wroteHeader = true
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// RedactSecretInPath scrubs author secret keys or opaque tokens inside any /u/<cred>/ segment
// whether at the start of the path or nested beneath discovery/proxy prefixes (such as RFC 9728
// /.well-known/oauth-protected-resource/u/<email>:<secret>/mcp probes).
func RedactSecretInPath(p string) string {
	return redactSecretInPath(p)
}

func redactSecretInPath(p string) string {
	idx := strings.Index(p, "/u/")
	if idx < 0 {
		return p
	}
	prefix := p[:idx]
	rest := p[idx:]
	rawEmailPart, suffix, ok := splitEmailRoutePath(rest)
	if !ok {
		return prefix + "/u/***"
	}
	// Recursively redact any additional nested /u/ segments in suffix.
	redactedSuffix := redactSecretInPath(suffix)
	if colonIdx := strings.IndexByte(rawEmailPart, ':'); colonIdx >= 0 {
		return prefix + "/u/" + rawEmailPart[:colonIdx] + ":***" + redactedSuffix
	}
	if pctIdx := strings.Index(strings.ToLower(rawEmailPart), "%3a"); pctIdx >= 0 {
		return prefix + "/u/" + rawEmailPart[:pctIdx] + ":***" + redactedSuffix
	}
	if !strings.Contains(rawEmailPart, "@") {
		return prefix + "/u/***" + redactedSuffix
	}
	return prefix + "/u/" + rawEmailPart + redactedSuffix
}

// ClientIPForLog resolves the real client IP behind trusted loopback reverse proxies (e.g. Caddy/Cloudflare)
// while ignoring spoofable forwarding headers when requests arrive directly from non-loopback sockets.
// For X-Forwarded-For chains behind a loopback proxy, it scans right-to-left skipping loopback,
// RFC 1918/ULA private, and link-local proxy hops so attacker-injected leftmost entries cannot spoof the IP.
func ClientIPForLog(r *http.Request) string {
	if r == nil {
		return ""
	}
	remoteHost := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(remoteHost); err == nil {
		remoteHost = host
	}
	ip := net.ParseIP(strings.Trim(remoteHost, "[]"))
	if ip != nil && ip.IsLoopback() {
		if cfIP := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cfIP != "" {
			if parsed := net.ParseIP(strings.Trim(cfIP, "[]")); parsed != nil {
				return parsed.String()
			}
		}
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			parts := strings.Split(xff, ",")
			var fallbackPrivate string
			for i := len(parts) - 1; i >= 0; i-- {
				cand := strings.Trim(strings.TrimSpace(parts[i]), "[]")
				parsed := net.ParseIP(cand)
				if parsed == nil {
					continue
				}
				if parsed.IsLoopback() || parsed.IsPrivate() || parsed.IsLinkLocalUnicast() || parsed.IsLinkLocalMulticast() {
					if fallbackPrivate == "" {
						fallbackPrivate = parsed.String()
					}
					continue
				}
				return parsed.String()
			}
			if fallbackPrivate != "" {
				return fallbackPrivate
			}
		}
	}
	return r.RemoteAddr
}

// RobotsTagHeaderValue instructs all search engines and web archivers never to index, follow, cache, or snippet any response.
const RobotsTagHeaderValue = "noindex, nofollow, noarchive, nosnippet, noimageindex, notranslate, max-snippet:0"

// InteractiveFetcherRobotsTagHeaderValue preserves strict noindex/nofollow/noarchive protection for user-initiated AI link readers
// without setting nosnippet/max-snippet:0 (which can cause strict web-fetch tools to suppress quoting user-requested pages).
const InteractiveFetcherRobotsTagHeaderValue = "noindex, nofollow, noarchive, noimageindex, notranslate"

// DefaultContentSecurityPolicy enforces strict self-hosted origin boundaries, prohibits inline script execution (script-src 'self'), and blocks all browser XHR/Fetch/WebSocket calls (connect-src 'none') on book reader pages.
const DefaultContentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self' data:; img-src 'self' data: blob:; connect-src 'none'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'"

const StandaloneSVGContentSecurityPolicy = "default-src 'none'; sandbox"

// APIDocsContentSecurityPolicy scopes standalone /api-docs (self-hosted Scalar OpenAPI viewer) strictly to same-origin scripts, styles, and /openapi.json + ConnectRPC test requests, blocking all external CDNs, fonts, and proxies.
const APIDocsContentSecurityPolicy = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; font-src 'self' data:; img-src 'self' data: blob:; connect-src 'self'; worker-src 'self' blob:; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'"

// RobotsTxtBody explicitly allows user-initiated interactive AI link fetchers (RFC 9309 specific-group precedence)
// while disallowing all search engine spiders, SEO crawlers, and bulk AI training scrapers across the entire site.
const RobotsTxtBody = `# User-initiated interactive AI link readers (explicit on-demand URL fetches only)
User-agent: Claude-User
Allow: /

User-agent: Claude-Web
Allow: /

User-agent: ChatGPT-User
Allow: /

User-agent: OAI-Operator
Allow: /

User-agent: Perplexity-User
Allow: /

User-agent: Google-NotebookLM
Allow: /

User-agent: Google-CloudVertexBot
Allow: /

User-agent: MistralAI-User
Allow: /

User-agent: DuckAssistBot
Allow: /

User-agent: Meta-ExternalFetcher
Allow: /

# Search engine indexers, archivers, and bulk AI training crawlers (disallowed)
User-agent: Googlebot
Disallow: /

User-agent: Googlebot-Image
Disallow: /

User-agent: Googlebot-News
Disallow: /

User-agent: Storebot-Google
Disallow: /

User-agent: Google-InspectionTool
Disallow: /

User-agent: GoogleOther
Disallow: /

User-agent: Google-Extended
Disallow: /

User-agent: Bingbot
Disallow: /

User-agent: Slurp
Disallow: /

User-agent: DuckDuckBot
Disallow: /

User-agent: Baiduspider
Disallow: /

User-agent: YandexBot
Disallow: /

User-agent: Applebot
Disallow: /

User-agent: Applebot-Extended
Disallow: /

User-agent: GPTBot
Disallow: /

User-agent: OAI-SearchBot
Disallow: /

User-agent: ClaudeBot
Disallow: /

User-agent: Claude-SearchBot
Disallow: /

User-agent: anthropic-ai
Disallow: /

User-agent: CCBot
Disallow: /

User-agent: Bytespider
Disallow: /

User-agent: Amazonbot
Disallow: /

User-agent: Meta-ExternalAgent
Disallow: /

User-agent: PerplexityBot
Disallow: /

User-agent: AhrefsBot
Disallow: /

User-agent: SemrushBot
Disallow: /

User-agent: MJ12bot
Disallow: /

User-agent: DotBot
Disallow: /

User-agent: PetalBot
Disallow: /

User-agent: ia_archiver
Disallow: /

User-agent: archive.org_bot
Disallow: /

User-agent: *
Disallow: /
`

var blockedSearchCrawlerTokens = []string{
	"googlebot",
	"adsbot-google",
	"mediapartners-google",
	"apis-google",
	"googleother",
	"google-extended",
	"google-inspectiontool",
	"storebot-google",
	"bingbot",
	"adidxbot",
	"bingpreview",
	"msnbot",
	"slurp",
	"duckduckbot",
	"baiduspider",
	"yandexbot",
	"yandeximages",
	"sogou",
	"exabot",
	"ia_archiver",
	"archive.org_bot",
	"wayback",
	"ahrefsbot",
	"semrushbot",
	"mj12bot",
	"dotbot",
	"petalbot",
	"bytespider",
	"ccbot",
	"gptbot",
	"oai-searchbot",
	"claudebot",
	"claude-searchbot",
	"anthropic-ai",
	"perplexitybot",
	"amazonbot",
	"applebot",
	"applebot-extended",
	"meta-externalagent",
	"dataforseobot",
	"rogerbot",
	"blexbot",
	"seznambot",
	"seekportbot",
	"zoominfobot",
	"censysinspect",
	"shodan",
}

var externalInteractiveFetcherTokens = []string{
	"chatgpt-user",
	"claude-user",
	"claude-web",
	"perplexity-user",
	"oai-operator",
	"google-notebooklm",
	"google-cloudvertexbot",
	"mistralai-user",
	"duckassistbot",
	"meta-externalfetcher",
}

// IsExternalInteractiveFetcherUserAgent returns true if the User-Agent identifies an external user-initiated AI link reader
// (such as Claude-User, ChatGPT-User, Perplexity-User, or Google-NotebookLM).
func IsExternalInteractiveFetcherUserAgent(ua string) bool {
	lower := strings.ToLower(strings.TrimSpace(ua))
	if lower == "" {
		return false
	}
	for _, tok := range externalInteractiveFetcherTokens {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

// IsBlockedSearchCrawlerUserAgent returns true if the User-Agent string belongs to a known search engine indexing spider,
// SEO crawler, or bulk web archiver, while allowing direct AI agent tools (curl, Go-http-client, ChatGPT-User, Claude-User, MCP clients) and browsers.
func IsBlockedSearchCrawlerUserAgent(ua string) bool {
	lower := strings.ToLower(strings.TrimSpace(ua))
	if lower == "" {
		return false
	}
	for _, tok := range blockedSearchCrawlerTokens {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

func isAuthenticatedAgentRoute(r *http.Request) bool {
	p := r.URL.Path
	return strings.HasPrefix(p, "/u/") ||
		p == "/mcp" ||
		strings.HasPrefix(p, "/mcp/") ||
		strings.HasPrefix(p, "/book.v1.BookService/")
}

const slowRequestThresholdMs int64 = 500

func requestLoggerMiddleware(eng *engine.BookEngine, tel *RequestTelemetry, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		safePath := redactSecretInPath(r.URL.Path)
		clientIP := ClientIPForLog(r)
		ua := r.Header.Get("User-Agent")
		if IsExternalInteractiveFetcherUserAgent(ua) {
			w.Header().Set("X-Robots-Tag", InteractiveFetcherRobotsTagHeaderValue)
		} else {
			w.Header().Set("X-Robots-Tag", RobotsTagHeaderValue)
		}
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", DefaultContentSecurityPolicy)
		if r.URL.Path != "/robots.txt" && r.URL.Path != "/healthz" && r.URL.Path != "/favicon.ico" && !isAuthenticatedAgentRoute(r) && IsBlockedSearchCrawlerUserAgent(ua) {
			slog.Warn("http_crawler_blocked", "method", r.Method, "path", safePath, "client_ip", clientIP, "ua", ua)
			http.Error(w, "Forbidden: search engine indexing and bulk scraping are disallowed", http.StatusForbidden)
			return
		}
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		defer func() {
			if recVal := recover(); recVal != nil {
				stack := string(debug.Stack())
				if tel != nil {
					tel.Status5xx.Add(1)
				}
				slog.Error("http_panic_recovered", "method", r.Method, "path", safePath, "client_ip", clientIP, "panic", fmt.Sprintf("%v", recVal))
				if eng != nil {
					eng.NotifyAlert(r.Context(), "http_panic", fmt.Sprintf("Panic on %s %s: %v", r.Method, safePath, recVal), stack)
				}
				if !rec.wroteHeader {
					http.Error(w, "internal server error", http.StatusInternalServerError)
				}
			}
		}()

		next.ServeHTTP(rec, r)

		durationMs := time.Since(start).Milliseconds()
		isStatic := strings.HasPrefix(r.URL.Path, "/static/")
		isMCP := r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/mcp/") || strings.HasSuffix(r.URL.Path, "/mcp")
		if tel != nil {
			tel.TotalRequests.Add(1)
			if isMCP {
				tel.MCPRequests.Add(1)
			}
			if rec.status >= 500 {
				tel.Status5xx.Add(1)
			} else if rec.status >= 400 {
				tel.Status4xx.Add(1)
			}
			if isStatic && rec.status >= 400 {
				tel.StaticErrors.Add(1)
			}
			if durationMs >= slowRequestThresholdMs {
				tel.SlowRequests.Add(1)
			}
		}

		// Skip noisy static asset, favicon, and health-probe logs when status is 2xx/3xx and fast
		if rec.status < 400 && durationMs < slowRequestThresholdMs && (r.URL.Path == "/healthz" || r.URL.Path == "/favicon.ico" || isStatic) {
			return
		}
		if rec.status >= 500 {
			if eng != nil {
				eng.NotifyAlert(r.Context(), "http_5xx", fmt.Sprintf("HTTP %d on %s %s", rec.status, r.Method, safePath), fmt.Sprintf("ClientIP: %s\nRemoteAddr: %s\nStatus: %d\nDurationMs: %d", clientIP, r.RemoteAddr, rec.status, durationMs))
			}
			slog.Error("http_request_5xx",
				"method", r.Method,
				"path", safePath,
				"status", rec.status,
				"bytes", rec.bytes,
				"duration_ms", durationMs,
				"client_ip", clientIP,
				"static_asset", isStatic,
				"ua", ua,
			)
		} else if rec.status >= 400 {
			slog.Warn("http_request",
				"method", r.Method,
				"path", safePath,
				"status", rec.status,
				"bytes", rec.bytes,
				"duration_ms", durationMs,
				"client_ip", clientIP,
				"remote_addr", r.RemoteAddr,
				"static_asset", isStatic,
				"ua", ua,
			)
		} else if durationMs >= slowRequestThresholdMs {
			slog.Warn("http_request_slow",
				"method", r.Method,
				"path", safePath,
				"status", rec.status,
				"bytes", rec.bytes,
				"duration_ms", durationMs,
				"client_ip", clientIP,
				"ua", ua,
			)
		} else if r.URL.Path == "/robots.txt" {
			slog.Info("http_request",
				"method", r.Method,
				"path", safePath,
				"status", rec.status,
				"bytes", rec.bytes,
				"duration_ms", durationMs,
				"ua", ua,
			)
		} else {
			slog.Info("http_request",
				"method", r.Method,
				"path", safePath,
				"status", rec.status,
				"bytes", rec.bytes,
				"duration_ms", durationMs,
			)
		}
	})
}

func normalizeStudioPath(rawPath, stripPrefix string) string {
	cleanPath := strings.TrimSuffix(rawPath, "/")
	if cleanPath == "" {
		cleanPath = "/"
	}
	if p := strings.TrimSuffix(strings.TrimSpace(stripPrefix), "/"); p != "" {
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		if cleanPath == p {
			cleanPath = "/"
		} else if strings.HasPrefix(cleanPath, p+"/") {
			cleanPath = strings.TrimPrefix(cleanPath, p)
		}
	}
	if cleanPath == "" {
		return "/"
	}
	return cleanPath
}

var (
	immutableHexSHARe = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)
	immutableRevNumRe = regexp.MustCompile(`^[rR][0-9]+$`)
)

// isImmutableRevisionSpec returns true strictly for immutable commit SHAs or sequential rN revisions,
// never for mutable symbolic refs such as HEAD or branch names.
func isImmutableRevisionSpec(rev string) bool {
	trimmed := strings.TrimSpace(rev)
	if trimmed == "" {
		return false
	}
	return immutableHexSHARe.MatchString(trimmed) || immutableRevNumRe.MatchString(trimmed)
}

func trimChapterSlugSuffix(raw string) string {
	s := strings.TrimSuffix(raw, ".html")
	return strings.TrimSuffix(s, ".md")
}

// splitChapterAndRevision parses chapter permalink paths of the form:
// - "{slug}/rev/{rev}"
// - "{slug}/commits/{rev}"
// - "{slug}@{rev}"
// - "{slug}" with query "?rev={rev}"
func splitChapterAndRevision(rawSegment, queryRev string) (slug, rev string, isPermalink bool) {
	cleaned := strings.Trim(rawSegment, "/")
	for _, sep := range []string{"/rev/", "/commits/", "/revision/"} {
		if idx := strings.Index(cleaned, sep); idx > 0 {
			s := trimChapterSlugSuffix(cleaned[:idx])
			r := strings.TrimSpace(cleaned[idx+len(sep):])
			return s, r, r != ""
		}
	}
	if atIdx := strings.LastIndexByte(cleaned, '@'); atIdx > 0 {
		s := trimChapterSlugSuffix(cleaned[:atIdx])
		r := strings.TrimSpace(cleaned[atIdx+1:])
		return s, r, r != ""
	}
	s := trimChapterSlugSuffix(cleaned)
	q := strings.TrimSpace(queryRev)
	return s, q, q != ""
}

func splitHistorySuffix(rawSegment string) (chapterPart string, isHistory bool) {
	cleaned := strings.Trim(rawSegment, "/")
	for _, suffix := range []string{"/history.md", "/history.html", "/history"} {
		if strings.HasSuffix(cleaned, suffix) {
			part := strings.TrimSuffix(cleaned, suffix)
			if part != "" {
				return part, true
			}
		}
	}
	return rawSegment, false
}

func serveChapterHistory(eng *engine.BookEngine, cache *studioRenderCache, snap *renderer.RenderedBook, rawSlug string, wantsMarkdown bool, w http.ResponseWriter, r *http.Request) {
	normSlug, _, slugErr := engine.NormalizeChapterOrMetaSlug(rawSlug)
	if slugErr != nil {
		writeEngineHTTPError(w, r, slugErr)
		return
	}
	if wantsMarkdown {
		res, err := eng.AssembleChapterHistoryMarkdown(r.Context(), normSlug)
		if err != nil {
			writeEngineHTTPError(w, r, err)
			return
		}
		writeMarkdownExportResult(w, r, res, false, "/chapters/"+normSlug+"/history", "/chapters/"+normSlug+"/history.md")
		return
	}
	ch, ok := snap.BySlug[normSlug]
	if !ok || ch == nil {
		http.NotFound(w, r)
		return
	}
	cacheKey := ""
	if snap.HeadCommitSHA != "" {
		cacheKey = eng.BaseURL() + "|" + snap.HeadCommitSHA + "|" + normSlug
	}
	mdPath := "/chapters/" + normSlug + "/history.md"
	if cache != nil && cacheKey != "" {
		if cachedBytes, hit := cache.historyHTMLCache.Get(cacheKey); hit {
			writeHTMLResponse(w, r, cachedBytes, nil, mdPath)
			return
		}
	}
	buildHistory := func() ([]byte, error) {
		ctx := context.WithoutCancel(r.Context())
		blameOut, err := eng.GetChapterBlame(ctx, &engine.GetChapterBlameInput{Slug: normSlug})
		if err != nil {
			slog.Error("chapter_history_blame_failed", "slug", normSlug, "error", err)
			return nil, err
		}
		commitsOut, err := eng.ListRecentChanges(ctx, &engine.ListRecentChangesInput{Slug: normSlug, Limit: 15})
		if err != nil {
			slog.Error("chapter_history_commits_failed", "slug", normSlug, "error", err)
			return nil, err
		}
		var blameViews []renderer.HistoryBlameSectionView
		for _, s := range blameOut.Sections {
			blameViews = append(blameViews, renderer.HistoryBlameSectionView{
				Heading:        s.Heading,
				LastCommitSHA:  s.LastCommitSHA,
				LastAuthor:     s.LastAuthor,
				LastUpdatedISO: s.LastUpdatedISO,
				StartLine:      s.StartLine,
				EndLine:        s.EndLine,
			})
		}
		var commitViews []renderer.HistoryCommitDiffView
		for _, c := range commitsOut.Commits {
			var diffText string
			if dOut, dErr := eng.GetCommitDiff(ctx, &engine.GetCommitDiffInput{CommitSHA: c.CommitSHA, Slug: normSlug}); dErr == nil {
				diffText = dOut.UnifiedDiff
			}
			commitViews = append(commitViews, renderer.HistoryCommitDiffView{
				CommitSHA:      c.CommitSHA,
				RevisionNumber: c.RevisionNumber,
				AuthorName:     c.AuthorName,
				AuthorEmail:    c.AuthorEmail,
				TimestampISO:   c.TimestampISO,
				CommitMessage:  c.CommitMessage,
				UnifiedDiff:    diffText,
			})
		}
		histData := renderer.ChapterHistoryPageData{
			Book:          snap,
			ActiveChapter: ch,
			BaseURL:       eng.BaseURL(),
			BlameSections: blameViews,
			Commits:       commitViews,
		}
		pageBytes, err := renderer.RenderChapterHistoryPage(histData)
		if err == nil && cache != nil && cacheKey != "" {
			cache.historyHTMLCache.Put(cacheKey, pageBytes)
		}
		return pageBytes, err
	}
	var (
		pageBytes []byte
		err       error
	)
	if cache != nil && cacheKey != "" {
		pageBytes, err = cache.historyHTMLGroup.Do(cacheKey, buildHistory)
	} else {
		pageBytes, err = buildHistory()
	}
	writeHTMLResponse(w, r, pageBytes, err, mdPath)
}

func fullBookCacheKey(baseURL, headSHA, rev string, rawExact bool) string {
	rev = strings.TrimSpace(rev)
	suffix := ""
	if rawExact {
		suffix = "|raw"
	}
	if rev == "" {
		if headSHA == "" {
			return ""
		}
		return baseURL + "|head|" + headSHA + suffix
	}
	if isImmutableRevisionSpec(rev) {
		return baseURL + "|rev|" + strings.ToLower(rev) + suffix
	}
	if headSHA == "" {
		return ""
	}
	return baseURL + "|ref|" + headSHA + "|" + rev + suffix
}

func serveFullBookMarkdownCached(eng *engine.BookEngine, cache *studioRenderCache, snap *renderer.RenderedBook, rev string, rawExact bool, altHTMLPath string, w http.ResponseWriter, r *http.Request) {
	cacheKey := fullBookCacheKey(eng.BaseURL(), snap.HeadCommitSHA, rev, rawExact)
	var (
		res *engine.MarkdownExportResult
		err error
	)
	if cache != nil && cacheKey != "" {
		if cached, hit := cache.fullMDCache.Get(cacheKey); hit {
			res = cached
		} else {
			res, err = cache.fullMDGroup.Do(cacheKey, func() (*engine.MarkdownExportResult, error) {
				out, genErr := eng.AssembleFullBookMarkdownWithOptions(context.WithoutCancel(r.Context()), rev, rawExact)
				if genErr == nil && out != nil {
					cache.fullMDCache.Put(cacheKey, out)
				}
				return out, genErr
			})
		}
	} else {
		res, err = eng.AssembleFullBookMarkdownWithOptions(r.Context(), rev, rawExact)
	}
	if err != nil {
		writeEngineHTTPError(w, r, err)
		return
	}
	alt := altHTMLPath
	if alt == "" {
		if rev != "" && res.RevisionSHA != "" {
			alt = "/print?rev=" + url.QueryEscape(res.RevisionSHA)
		} else {
			alt = "/print"
		}
	}
	writeMarkdownExportResult(w, r, res, rawExact && isImmutableRevisionSpec(rev), alt, "/llms-full.txt")
}

func servePrintPageCached(eng *engine.BookEngine, cache *studioRenderCache, snap *renderer.RenderedBook, rev string, w http.ResponseWriter, r *http.Request) {
	rev = strings.TrimSpace(rev)
	cacheKey := fullBookCacheKey(eng.BaseURL(), snap.HeadCommitSHA, rev, false)
	mdPath := "/llms-full.txt"
	if rev != "" {
		mdPath = "/rev/" + url.PathEscape(rev) + "/book.md"
	}
	if cache != nil && cacheKey != "" {
		if cachedBytes, hit := cache.printHTMLCache.Get(cacheKey); hit {
			if rev != "" && isImmutableRevisionSpec(rev) {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			writeHTMLResponse(w, r, cachedBytes, nil, mdPath)
			return
		}
	}
	buildPrint := func() ([]byte, error) {
		printSnap := snap
		if rev != "" {
			revBook, revErr := eng.RenderBookAtRevision(rev)
			if revErr != nil {
				return nil, revErr
			}
			printSnap = revBook
		}
		prData := renderer.PrintPageData{
			Book:           printSnap,
			BaseURL:        eng.BaseURL(),
			PinnedRevision: rev,
		}
		pageBytes, err := renderer.RenderPrintPage(prData)
		if err == nil && cache != nil && cacheKey != "" {
			cache.printHTMLCache.Put(cacheKey, pageBytes)
		}
		return pageBytes, err
	}
	var (
		pageBytes []byte
		err       error
	)
	if cache != nil && cacheKey != "" {
		pageBytes, err = cache.printHTMLGroup.Do(cacheKey, buildPrint)
	} else {
		pageBytes, err = buildPrint()
	}
	if err != nil {
		if rev != "" && (errors.Is(err, engine.ErrNotFound) || errors.Is(err, engine.ErrInvalidSlug) || errors.Is(err, engine.ErrInvalidArgument)) {
			writeEngineHTTPError(w, r, err)
			return
		}
		writeHTMLResponse(w, r, nil, err, mdPath)
		return
	}
	if rev != "" && isImmutableRevisionSpec(rev) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	writeHTMLResponse(w, r, pageBytes, nil, mdPath)
}

func detectPathFormatExtension(cleanPath string) (basePath, explicitFormat string) {
	switch {
	case cleanPath == "/llms.txt" || strings.HasSuffix(cleanPath, "/llms.txt"):
		return cleanPath, "md"
	case cleanPath == "/llms-full.txt" || strings.HasSuffix(cleanPath, "/llms-full.txt"):
		return cleanPath, "md"
	case strings.HasSuffix(cleanPath, ".mmd"):
		b := strings.TrimSuffix(cleanPath, ".mmd")
		if b == "" {
			b = "/"
		}
		return b, "mmd"
	case strings.HasSuffix(cleanPath, ".md"):
		b := strings.TrimSuffix(cleanPath, ".md")
		if b == "" {
			b = "/"
		}
		return b, "md"
	case strings.HasSuffix(cleanPath, ".html"):
		b := strings.TrimSuffix(cleanPath, ".html")
		if b == "" {
			b = "/"
		}
		return b, "html"
	case strings.HasSuffix(cleanPath, ".svg"):
		return cleanPath, "svg"
	default:
		return cleanPath, ""
	}
}

func acceptPrefersMarkdown(acceptHeader string) bool {
	if strings.TrimSpace(acceptHeader) == "" {
		return false
	}
	maxMarkdownQ := -1.0
	maxHTMLQ := -1.0
	maxWildcardQ := -1.0

	for _, rawClause := range strings.Split(acceptHeader, ",") {
		parts := strings.Split(rawClause, ";")
		mediaType := strings.ToLower(strings.TrimSpace(parts[0]))
		if mediaType == "" {
			continue
		}
		q := 1.0
		validQ := true
		for _, param := range parts[1:] {
			kv := strings.SplitN(strings.TrimSpace(param), "=", 2)
			if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "q") {
				parsed, err := strconv.ParseFloat(strings.TrimSpace(kv[1]), 64)
				if err != nil || parsed < 0 || parsed > 1 {
					validQ = false
					break
				}
				q = parsed
			}
		}
		if !validQ {
			continue
		}
		switch mediaType {
		case "text/markdown", "text/x-markdown":
			if q > maxMarkdownQ {
				maxMarkdownQ = q
			}
		case "text/html", "application/xhtml+xml":
			if q > maxHTMLQ {
				maxHTMLQ = q
			}
		case "text/*", "*/*":
			if q > maxWildcardQ {
				maxWildcardQ = q
			}
		}
	}

	effectiveHTMLQ := maxHTMLQ
	if effectiveHTMLQ < 0 && maxWildcardQ >= 0 {
		effectiveHTMLQ = maxWildcardQ
	}
	return maxMarkdownQ > 0 && maxMarkdownQ >= effectiveHTMLQ
}

func negotiateResponseFormat(r *http.Request, explicitFormat string) (wantsMarkdown, rawExact bool) {
	if r == nil {
		return explicitFormat == "md" || explicitFormat == "mmd", false
	}
	q := r.URL.Query()
	qRaw := strings.ToLower(strings.TrimSpace(q.Get("raw")))
	rawExact = qRaw == "exact"
	if qRaw == "1" || qRaw == "true" || qRaw == "exact" {
		return true, rawExact
	}
	qFmt := strings.ToLower(strings.TrimSpace(q.Get("format")))
	switch qFmt {
	case "md", "markdown":
		return true, rawExact
	case "html":
		return false, false
	}
	switch explicitFormat {
	case "md", "mmd":
		return true, rawExact
	case "html", "svg":
		return false, false
	}
	return acceptPrefersMarkdown(r.Header.Get("Accept")), rawExact
}

func splitDiagramSuffix(rawSegment string) (chapterPart string, diagramIdx int, hasDiagram bool) {
	cleaned := strings.Trim(rawSegment, "/")
	const marker = "/diagrams/"
	idx := strings.LastIndex(cleaned, marker)
	if idx <= 0 {
		return rawSegment, 0, false
	}
	numStr := strings.TrimSpace(cleaned[idx+len(marker):])
	for _, ext := range []string{".svg", ".mmd", ".md", ".html"} {
		numStr = strings.TrimSuffix(numStr, ext)
	}
	n, err := strconv.Atoi(numStr)
	if err != nil || n < 1 {
		return rawSegment, 0, false
	}
	return cleaned[:idx], n, true
}

func splitSVGFigureSuffix(rawSegment string) (chapterPart string, figureIdx int, hasFigure bool) {
	cleaned := strings.Trim(rawSegment, "/")
	const marker = "/figures/"
	idx := strings.LastIndex(cleaned, marker)
	if idx <= 0 {
		return rawSegment, 0, false
	}
	numStr := strings.TrimSpace(cleaned[idx+len(marker):])
	for _, ext := range []string{".svg", ".md", ".html"} {
		numStr = strings.TrimSuffix(numStr, ext)
	}
	n, err := strconv.Atoi(numStr)
	if err != nil || n < 1 {
		return rawSegment, 0, false
	}
	return cleaned[:idx], n, true
}

func serveChapterSVGFigure(eng *engine.BookEngine, snap *renderer.RenderedBook, slug, rev string, isPermalink bool, figureIdx int, w http.ResponseWriter, r *http.Request) {
	normSlug, _, slugErr := engine.NormalizeChapterOrMetaSlug(slug)
	if slugErr != nil {
		http.NotFound(w, r)
		return
	}
	var ch *renderer.ChapterView
	if !isPermalink && rev == "" {
		ch = snap.BySlug[normSlug]
	}
	if ch == nil {
		cv, err := eng.RenderChapterAtRevision(r.Context(), normSlug, rev, isPermalink)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		ch = cv
	}
	figures := renderer.ExtractSVGFigures(ch.Markdown)
	if figureIdx < 1 || figureIdx > len(figures) {
		http.NotFound(w, r)
		return
	}
	sanitized, err := renderer.SanitizeSVG(figures[figureIdx-1])
	if err != nil {
		http.Error(w, "invalid SVG figure", http.StatusUnprocessableEntity)
		return
	}

	svgBytes := []byte(sanitized.SanitizedSVG)
	etag := computeStrongETag(svgBytes)
	if snap.HeadCommitSHA != "" {
		w.Header().Set("X-Book-Head-Revision", snap.HeadCommitSHA)
	}
	if snap.HeadRevisionNumber > 0 {
		w.Header().Set("X-Book-Head-Revision-Number", fmt.Sprintf("r%d", snap.HeadRevisionNumber))
	}
	if ch.LastCommitSHA != "" {
		w.Header().Set("X-Book-Revision", ch.LastCommitSHA)
	}
	if ch.RevisionNumber > 0 {
		w.Header().Set("X-Book-Revision-Number", fmt.Sprintf("r%d", ch.RevisionNumber))
	}
	w.Header().Set("X-Chapter-Slug", ch.Slug)
	if ch.LifecycleStatus != "" {
		w.Header().Set("X-Chapter-Lifecycle", ch.LifecycleStatus)
	} else {
		w.Header().Set("X-Chapter-Lifecycle", "current")
	}
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Content-Security-Policy", StandaloneSVGContentSecurityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Vary", "Accept, User-Agent")
	if isPermalink && isImmutableRevisionSpec(rev) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("ETag", etag)
	if r != nil && etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(svgBytes)))
	if r != nil && r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(svgBytes)
}

func writeEngineHTTPError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, engine.ErrInvalidSlug) || errors.Is(err, engine.ErrInvalidArgument) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.NotFound(w, r)
}

func serveChapterDiagram(eng *engine.BookEngine, snap *renderer.RenderedBook, slug, rev string, isPermalink bool, diagramIdx int, explicitFormat string, wantsMarkdown, rawExact bool, w http.ResponseWriter, r *http.Request) {
	normSlug, _, slugErr := engine.NormalizeChapterOrMetaSlug(slug)
	if slugErr != nil {
		if wantsMarkdown {
			http.Error(w, slugErr.Error(), http.StatusBadRequest)
			return
		}
		http.NotFound(w, r)
		return
	}
	var ch *renderer.ChapterView
	if !isPermalink && rev == "" {
		ch = snap.BySlug[normSlug]
	}
	if ch == nil {
		cv, err := eng.RenderChapterAtRevision(r.Context(), normSlug, rev, isPermalink)
		if err != nil {
			if wantsMarkdown {
				writeEngineHTTPError(w, r, err)
				return
			}
			http.NotFound(w, r)
			return
		}
		ch = cv
	}
	diagrams := renderer.ExtractMermaidDiagrams(ch.Markdown)
	if diagramIdx < 1 || diagramIdx > len(diagrams) {
		http.NotFound(w, r)
		return
	}
	if explicitFormat == "svg" {
		target := fmt.Sprintf("/chapters/%s/diagrams/%d", ch.Slug, diagramIdx)
		if isPermalink && rev != "" {
			target = fmt.Sprintf("/chapters/%s/rev/%s/diagrams/%d", ch.Slug, rev, diagramIdx)
		}
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
		return
	}
	if snap.HeadCommitSHA != "" {
		w.Header().Set("X-Book-Head-Revision", snap.HeadCommitSHA)
	}
	if snap.HeadRevisionNumber > 0 {
		w.Header().Set("X-Book-Head-Revision-Number", fmt.Sprintf("r%d", snap.HeadRevisionNumber))
	}
	if ch.LastCommitSHA != "" {
		w.Header().Set("X-Book-Revision", ch.LastCommitSHA)
	}
	if ch.RevisionNumber > 0 {
		w.Header().Set("X-Book-Revision-Number", fmt.Sprintf("r%d", ch.RevisionNumber))
	}
	w.Header().Set("X-Chapter-Slug", ch.Slug)
	if ch.LifecycleStatus != "" {
		w.Header().Set("X-Chapter-Lifecycle", ch.LifecycleStatus)
	} else {
		w.Header().Set("X-Chapter-Lifecycle", "current")
	}

	if wantsMarkdown {
		mmdBody := diagrams[diagramIdx-1]
		if !strings.HasSuffix(mmdBody, "\n") {
			mmdBody += "\n"
		}
		altHTML := fmt.Sprintf("/chapters/%s/diagrams/%d", ch.Slug, diagramIdx)
		canonMD := fmt.Sprintf("/chapters/%s/diagrams/%d.mmd", ch.Slug, diagramIdx)
		if isPermalink && rev != "" && ch.LastCommitSHA != "" {
			altHTML = fmt.Sprintf("/chapters/%s/rev/%s/diagrams/%d", ch.Slug, ch.LastCommitSHA, diagramIdx)
		}
		w.Header().Set("X-Chapter-Is-Latest", strconv.FormatBool(ch.IsLatest || (!isPermalink && rev == "")))
		writeMarkdownPayload(w, r, mmdBody, rawExact && isPermalink && isImmutableRevisionSpec(rev), altHTML, canonMD)
		return
	}

	diagData := renderer.DiagramPageData{
		Book:          snap,
		ActiveChapter: ch,
		BaseURL:       eng.BaseURL(),
		DiagramIndex:  diagramIdx,
		DiagramSource: diagrams[diagramIdx-1],
	}
	pageBytes, err := renderer.RenderDiagramPage(diagData)
	writeHTMLResponse(w, r, pageBytes, err, diagData.MarkdownPath())
}

func tryRelativeSlugRedirect(snap *renderer.RenderedBook, rev string, wantsMarkdown bool, w http.ResponseWriter, r *http.Request) bool {
	if strings.TrimSpace(rev) == "" || snap == nil {
		return false
	}
	candSlug, isMeta, err := engine.NormalizeChapterOrMetaSlug(rev)
	if err != nil {
		return false
	}
	if _, ok := snap.BySlug[candSlug]; !ok && !isMeta {
		return false
	}
	target := "/chapters/" + candSlug
	if isMeta {
		target = "/" + candSlug
	}
	if wantsMarkdown {
		target += ".md"
	}
	http.Redirect(w, r, target, http.StatusTemporaryRedirect)
	return true
}

func serveChapterMarkdown(eng *engine.BookEngine, snap *renderer.RenderedBook, rawSlug, rev string, isPermalink, rawExact bool, w http.ResponseWriter, r *http.Request) {
	normSlug, isMeta, err := engine.NormalizeChapterOrMetaSlug(rawSlug)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	readOut, err := eng.ReadChapter(r.Context(), &engine.ReadChapterInput{
		Slug:     normSlug,
		Revision: rev,
	})
	if err != nil {
		if isPermalink && rev != "" && errors.Is(err, engine.ErrNotFound) {
			if tryRelativeSlugRedirect(snap, rev, true, w, r) {
				return
			}
		}
		writeEngineHTTPError(w, r, err)
		return
	}

	if snap.HeadCommitSHA != "" {
		w.Header().Set("X-Book-Head-Revision", snap.HeadCommitSHA)
	}
	if snap.HeadRevisionNumber > 0 {
		w.Header().Set("X-Book-Head-Revision-Number", fmt.Sprintf("r%d", snap.HeadRevisionNumber))
	}
	if readOut.RevisionSHA != "" {
		w.Header().Set("X-Book-Revision", readOut.RevisionSHA)
	}
	if readOut.RevisionNumber > 0 {
		w.Header().Set("X-Book-Revision-Number", fmt.Sprintf("r%d", readOut.RevisionNumber))
	}

	lifecycle := readOut.LifecycleStatus
	if lifecycle == "" {
		lifecycle = "current"
	}
	w.Header().Set("X-Chapter-Slug", readOut.Slug)
	w.Header().Set("X-Chapter-Lifecycle", lifecycle)
	w.Header().Set("X-Chapter-Is-Latest", strconv.FormatBool(readOut.IsLatest))

	base := eng.BaseURL()
	liveTargetSlug := readOut.Slug
	if (lifecycle == "moved" || lifecycle == "deleted") && readOut.MovedToSlug != "" {
		liveTargetSlug = readOut.MovedToSlug
	}
	var canonMDPath string
	if isMeta {
		canonMDPath = "/" + readOut.Slug + ".md"
		w.Header().Set("X-Chapter-Latest-Markdown-URL", base+canonMDPath)
	} else if lifecycle != "deleted" || readOut.MovedToSlug != "" {
		canonMDPath = "/chapters/" + liveTargetSlug + ".md"
		w.Header().Set("X-Chapter-Latest-Markdown-URL", base+canonMDPath)
	}

	words := len(strings.Fields(readOut.ContentMarkdown))
	w.Header().Set("X-Chapter-Word-Count", strconv.Itoa(words))

	body := readOut.ContentMarkdown
	shouldAnnotate := !rawExact && (isPermalink || rev != "" || !readOut.IsLatest || lifecycle != "current")
	if shouldAnnotate {
		body = engine.FormatPermalinkLineageMarkdownBanner(base, readOut) + body
	}

	altHTMLPath := "/chapters/" + readOut.Slug
	if isPermalink && readOut.RevisionSHA != "" {
		altHTMLPath = "/rev/" + readOut.RevisionSHA + "/chapters/" + readOut.Slug
	}
	immutable := rawExact && isImmutableRevisionSpec(rev) && readOut.RevisionSHA != ""
	writeMarkdownPayload(w, r, body, immutable, altHTMLPath, canonMDPath)
}

func serveTimelineRSS(eng *engine.BookEngine, snap *renderer.RenderedBook, w http.ResponseWriter, r *http.Request) {
	xmlBytes, err := renderer.RenderTimelineRSS(snap, eng.BaseURL())
	if err != nil {
		slog.Error("render_timeline_rss_failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if snap.HeadCommitSHA != "" {
		w.Header().Set("X-Book-Head-Revision", snap.HeadCommitSHA)
	}
	if snap.HeadRevisionNumber > 0 {
		w.Header().Set("X-Book-Head-Revision-Number", fmt.Sprintf("r%d", snap.HeadRevisionNumber))
	}
	etag := computeStrongETag(xmlBytes)
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Vary", "Accept, User-Agent")
	w.Header().Set("ETag", etag)
	w.Header().Set("Link", buildDiscoveryLinkHeader("/timeline", "text/html", "/feed.xml", "application/rss+xml"))
	if r != nil && etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(xmlBytes)))
	if r != nil && r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(xmlBytes)
}

func serveBookConfigJSON(eng *engine.BookEngine, snap *renderer.RenderedBook, rev string, w http.ResponseWriter, r *http.Request) {
	readOut, err := eng.ReadChapter(r.Context(), &engine.ReadChapterInput{
		Slug:     "BOOK_CONFIG",
		Revision: strings.TrimSpace(rev),
	})
	if err != nil {
		writeEngineHTTPError(w, r, err)
		return
	}
	if snap != nil && snap.HeadCommitSHA != "" {
		w.Header().Set("X-Book-Head-Revision", snap.HeadCommitSHA)
	}
	if snap != nil && snap.HeadRevisionNumber > 0 {
		w.Header().Set("X-Book-Head-Revision-Number", fmt.Sprintf("r%d", snap.HeadRevisionNumber))
	}
	if readOut.RevisionSHA != "" {
		w.Header().Set("X-Book-Revision", readOut.RevisionSHA)
	}
	if readOut.RevisionNumber > 0 {
		w.Header().Set("X-Book-Revision-Number", fmt.Sprintf("r%d", readOut.RevisionNumber))
	}
	rawBytes := []byte(readOut.ContentMarkdown)
	etag := computeStrongETag(rawBytes)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Vary", "Accept, User-Agent")
	if strings.TrimSpace(rev) != "" && isImmutableRevisionSpec(rev) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Link", buildDiscoveryLinkHeader("/STYLE_GUIDE", "text/html", "/book.json", "application/json"))
	if r != nil && etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(rawBytes)))
	if r != nil && r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(rawBytes)
}

func isBookConfigAliasPath(cleanPath string) bool {
	trimmed := strings.TrimPrefix(cleanPath, "/")
	trimmed = strings.TrimPrefix(trimmed, "chapters/")
	return strings.EqualFold(trimmed, "BOOK_CONFIG") ||
		strings.EqualFold(trimmed, "book-config")
}

func serveWebStudio(eng *engine.BookEngine, cache *studioRenderCache, urlPrefixStrip string, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	snap := eng.CurrentSnapshot()
	if snap == nil {
		http.Error(w, "book snapshot not initialized", http.StatusServiceUnavailable)
		return
	}

	cleanPath := normalizeStudioPath(r.URL.Path, urlPrefixStrip)
	if cleanPath == "/feed.xml" || cleanPath == "/rss.xml" || cleanPath == "/timeline.xml" {
		serveTimelineRSS(eng, snap, w, r)
		return
	}
	queryRev := strings.TrimSpace(r.URL.Query().Get("rev"))
	if cleanPath == "/book.json" {
		serveBookConfigJSON(eng, snap, queryRev, w, r)
		return
	}
	if strings.HasPrefix(cleanPath, "/rev/") && strings.HasSuffix(cleanPath, "/book.json") {
		revPart := strings.TrimSuffix(strings.TrimPrefix(cleanPath, "/rev/"), "/book.json")
		if revPart != "" && !strings.Contains(revPart, "/") {
			serveBookConfigJSON(eng, snap, revPart, w, r)
			return
		}
	}
	if isBookConfigAliasPath(cleanPath) {
		http.Redirect(w, r, "/book.json", http.StatusFound)
		return
	}
	basePath, explicitFormat := detectPathFormatExtension(cleanPath)
	wantsMarkdown, rawExact := negotiateResponseFormat(r, explicitFormat)

	switch {
	case cleanPath == "/llms.txt" || (basePath == "/index" && explicitFormat != "html") || (basePath == "/" && wantsMarkdown):
		res, err := eng.AssembleLLMsIndex(r.Context(), queryRev)
		if err != nil {
			writeEngineHTTPError(w, r, err)
			return
		}
		writeMarkdownExportResult(w, r, res, rawExact && isImmutableRevisionSpec(queryRev), "/", "/llms.txt")

	case cleanPath == "/llms-full.txt" || (basePath == "/book" && explicitFormat != "html") || (basePath == "/print" && wantsMarkdown):
		serveFullBookMarkdownCached(eng, cache, snap, queryRev, rawExact, "/print", w, r)

	case basePath == "/index" && explicitFormat == "html":
		http.Redirect(w, r, "/", http.StatusTemporaryRedirect)

	case basePath == "/book" && explicitFormat == "html":
		http.Redirect(w, r, "/print", http.StatusTemporaryRedirect)

	case basePath == "/" || basePath == "/timeline":
		if basePath == "/timeline" && wantsMarkdown {
			res, err := eng.AssembleTimelineMarkdown(r.Context())
			if err != nil {
				slog.Error("assemble_timeline_markdown_failed", "error", err)
				http.Error(w, "internal server error", http.StatusInternalServerError)
				return
			}
			writeMarkdownExportResult(w, r, res, false, "/timeline", "/timeline.md")
			return
		}
		if basePath == "/" && queryRev != "" {
			if len(snap.Chapters) == 0 {
				http.NotFound(w, r)
				return
			}
			serveChapterPermalinkOrLive(eng, snap, snap.Chapters[0].Slug, queryRev, true, w, r)
			return
		}
		if snap.HeadCommitSHA != "" {
			w.Header().Set("X-Book-Head-Revision", snap.HeadCommitSHA)
		}
		if snap.HeadRevisionNumber > 0 {
			w.Header().Set("X-Book-Head-Revision-Number", fmt.Sprintf("r%d", snap.HeadRevisionNumber))
		}
		qAll := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("all")))
		canonRoute := "/"
		if basePath == "/timeline" {
			canonRoute = "/timeline"
		}
		briefSynth := eng.BriefSynthesizer()
		homeData := renderer.HomePageData{
			Book:                          snap,
			BaseURL:                       eng.BaseURL(),
			ShowAllTimeline:               qAll == "1" || qAll == "true",
			CanonicalRoute:                canonRoute,
			BriefingSynthesizerConfigured: briefSynth != nil && briefSynth.Enabled(),
		}
		pageBytes, err := renderer.RenderHomePage(homeData)
		writeHTMLResponse(w, r, pageBytes, err, homeData.MarkdownPath())

	case basePath == "/board":
		if wantsMarkdown {
			res, err := eng.AssembleBoardMarkdown()
			if err != nil {
				slog.Error("assemble_board_markdown_failed", "error", err)
				http.Error(w, "internal server error", http.StatusInternalServerError)
				return
			}
			writeMarkdownExportResult(w, r, res, false, "/board", "/board.md")
			return
		}
		if snap.HeadCommitSHA != "" {
			w.Header().Set("X-Book-Head-Revision", snap.HeadCommitSHA)
		}
		if snap.HeadRevisionNumber > 0 {
			w.Header().Set("X-Book-Head-Revision-Number", fmt.Sprintf("r%d", snap.HeadRevisionNumber))
		}
		boardData := renderer.BuildBoardPageData(snap, eng.BaseURL())
		pageBytes, err := renderer.RenderBoardPage(boardData)
		writeHTMLResponse(w, r, pageBytes, err, boardData.MarkdownPath())

	case cleanPath == "/graph.json":
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		nodeID := strings.TrimSpace(r.URL.Query().Get("node_id"))
		origin := strings.TrimSpace(r.URL.Query().Get("origin"))
		entityType := strings.TrimSpace(r.URL.Query().Get("entity_type"))
		relType := strings.TrimSpace(r.URL.Query().Get("relation_type"))
		in := &engine.QueryGraphInput{NodeID: nodeID, Query: q, Depth: 2, Limit: 200}
		if origin != "" {
			in.Origins = []string{origin}
		}
		if entityType != "" {
			in.EntityTypes = []string{entityType}
		}
		if relType != "" {
			in.RelationTypes = []string{relType}
		}
		out, err := eng.QueryGraph(r.Context(), in)
		if err != nil {
			slog.Error("query_graph_json_failed", "error", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		if snap.HeadCommitSHA != "" {
			w.Header().Set("X-Book-Head-Revision", snap.HeadCommitSHA)
		}
		w.Header().Set("Cache-Control", "no-cache")
		writeJSON(w, out)

	case basePath == "/graph":
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		nodeID := strings.TrimSpace(r.URL.Query().Get("node_id"))
		origin := strings.TrimSpace(r.URL.Query().Get("origin"))
		entityType := strings.TrimSpace(r.URL.Query().Get("entity_type"))
		relType := strings.TrimSpace(r.URL.Query().Get("relation_type"))
		in := &engine.QueryGraphInput{NodeID: nodeID, Query: q, Depth: 2, Limit: 200}
		if origin != "" {
			in.Origins = []string{origin}
		}
		if entityType != "" {
			in.EntityTypes = []string{entityType}
		}
		if relType != "" {
			in.RelationTypes = []string{relType}
		}
		out, err := eng.QueryGraph(r.Context(), in)
		if err != nil {
			slog.Error("query_graph_page_failed", "error", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		if wantsMarkdown {
			var md strings.Builder
			fmt.Fprintf(&md, "# %s — Knowledge Graph\n\n", snap.DisplayTitle())
			fmt.Fprintf(&md, "Nodes: %d | Edges: %d\n\n", len(out.Nodes), len(out.Edges))
			md.WriteString("## Nodes\n\n")
			for _, n := range out.Nodes {
				fmt.Fprintf(&md, "- `%s` (%s): **%s**", n.ID, n.EntityType, n.Label)
				if n.Summary != "" {
					fmt.Fprintf(&md, " — %s", n.Summary)
				}
				md.WriteString("\n")
			}
			md.WriteString("\n## Edges\n\n")
			for _, e := range out.Edges {
				fmt.Fprintf(&md, "- `%s` --[%s (%s)]--> `%s`", e.FromID, e.RelationType, e.Origin, e.ToID)
				if e.SourceSlug != "" {
					fmt.Fprintf(&md, " (source: `/chapters/%s`)", e.SourceSlug)
				}
				md.WriteString("\n")
			}
			writeMarkdownPayload(w, r, md.String(), false, "/graph", "/graph.md")
			return
		}
		if snap.HeadCommitSHA != "" {
			w.Header().Set("X-Book-Head-Revision", snap.HeadCommitSHA)
		}
		if snap.HeadRevisionNumber > 0 {
			w.Header().Set("X-Book-Head-Revision-Number", fmt.Sprintf("r%d", snap.HeadRevisionNumber))
		}
		var allEntityTypes, allRelationTypes []string
		if snap.Graph != nil {
			allEntityTypes = snap.Graph.EntityTypes
			allRelationTypes = snap.Graph.RelationTypes
		}
		pageBytes, err := renderer.RenderGraphPage(renderer.GraphPageData{
			Book:             snap,
			ActiveSlug:       "graph",
			ActiveStudioPage: "graph",
			BaseURL:          eng.BaseURL(),
			Query:            q,
			Origin:           origin,
			EntityType:       entityType,
			RelationType:     relType,
			AllEntityTypes:   allEntityTypes,
			AllRelationTypes: allRelationTypes,
			Nodes:            out.Nodes,
			Edges:            out.Edges,
			TotalNodes:       out.TotalNodes,
			Truncated:        out.Truncated,
		})
		writeHTMLResponse(w, r, pageBytes, err, "/graph.md")

	case basePath == "/search":
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		slugFilter := strings.TrimSpace(r.URL.Query().Get("slug"))
		if wantsMarkdown {
			res, err := eng.AssembleSearchMarkdown(r.Context(), q, slugFilter)
			if err != nil {
				writeEngineHTTPError(w, r, err)
				return
			}
			writeMarkdownExportResult(w, r, res, false, "/search", "/search.md")
			return
		}
		var results []renderer.SearchResultView
		if q != "" {
			out, err := eng.SearchBook(r.Context(), &engine.SearchBookInput{
				Query: q,
				Slug:  slugFilter,
				Limit: 25,
			})
			if err != nil {
				writeEngineHTTPError(w, r, err)
				return
			}
			for _, m := range out.Matches {
				var lines []renderer.SearchResultLineView
				for _, lm := range m.LineMatches {
					lines = append(lines, renderer.SearchResultLineView{
						LineNumber: lm.LineNumber,
						LineText:   lm.LineText,
					})
				}
				results = append(results, renderer.SearchResultView{
					Slug:        m.Slug,
					Title:       m.Title,
					Snippet:     m.Snippet,
					BM25Score:   m.BM25Score,
					LineMatches: lines,
				})
			}
		}
		sData := renderer.SearchPageData{
			Book:       snap,
			BaseURL:    eng.BaseURL(),
			Query:      q,
			SlugFilter: slugFilter,
			Results:    results,
		}
		pageBytes, err := renderer.RenderSearchPage(sData)
		writeHTMLResponse(w, r, pageBytes, err, sData.MarkdownPath())

	case basePath == "/activity":
		authorFilter := strings.TrimSpace(r.URL.Query().Get("author"))
		if wantsMarkdown {
			res, err := eng.AssembleActivityMarkdown(r.Context(), authorFilter)
			if err != nil {
				slog.Error("assemble_activity_markdown_failed", "error", err)
				http.Error(w, "internal server error", http.StatusInternalServerError)
				return
			}
			writeMarkdownExportResult(w, r, res, false, "/activity", "/activity.md")
			return
		}
		actOut, err := eng.ListAgentActivity(r.Context(), &engine.ListAgentActivityInput{
			Limit:    50,
			AuthorID: authorFilter,
		})
		if err != nil {
			slog.Error("list_agent_activity_failed", "error", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		actData := renderer.ActivityPageData{
			Book:         snap,
			BaseURL:      eng.BaseURL(),
			AuthorFilter: authorFilter,
			Entries:      actOut.Entries,
		}
		pageBytes, err := renderer.RenderActivityPage(actData)
		writeHTMLResponse(w, r, pageBytes, err, actData.MarkdownPath())

	case basePath == "/guide":
		if wantsMarkdown {
			res, err := eng.AssembleGuideMarkdown(r.Context())
			if err != nil {
				slog.Error("assemble_guide_markdown_failed", "error", err)
				http.Error(w, "internal server error", http.StatusInternalServerError)
				return
			}
			writeMarkdownExportResult(w, r, res, false, "/guide", "/guide.md")
			return
		}
		gdData := renderer.GuidePageData{
			Book:    snap,
			BaseURL: eng.BaseURL(),
		}
		if auth := engine.AuthorFromContext(r.Context()); auth != nil {
			gdData.AuthDisplayName = auth.DisplayName
			gdData.AuthRoleBadge = auth.RoleBadge
		}
		pageBytes, err := renderer.RenderGuidePage(gdData)
		writeHTMLResponse(w, r, pageBytes, err, gdData.MarkdownPath())

	case basePath == "/changelog":
		if wantsMarkdown {
			res, err := eng.AssembleChangelogMarkdown(r.Context())
			if err != nil {
				slog.Error("assemble_changelog_markdown_failed", "error", err)
				http.Error(w, "internal server error", http.StatusInternalServerError)
				return
			}
			writeMarkdownExportResult(w, r, res, false, "/changelog", "/changelog.md")
			return
		}
		clData := renderer.ChangelogPageData{
			Book:    snap,
			BaseURL: eng.BaseURL(),
		}
		pageBytes, err := renderer.RenderChangelogPage(clData)
		writeHTMLResponse(w, r, pageBytes, err, clData.MarkdownPath())

	case basePath == "/print":
		servePrintPageCached(eng, cache, snap, queryRev, w, r)

	case strings.HasPrefix(basePath, "/rev/"):
		// Support /rev/{rev}/llms.txt, /rev/{rev}/book.md, /rev/{rev}/chapters/{slug}[.md], /rev/{rev}/{slug}[.md], or /rev/{rev}
		rest := strings.TrimPrefix(basePath, "/rev/")
		slashIdx := strings.IndexByte(rest, '/')
		if slashIdx < 0 {
			if wantsMarkdown {
				res, err := eng.AssembleLLMsIndex(r.Context(), rest)
				if err != nil {
					writeEngineHTTPError(w, r, err)
					return
				}
				writeMarkdownExportResult(w, r, res, rawExact && isImmutableRevisionSpec(rest), "/rev/"+url.PathEscape(res.RevisionSHA), "/llms.txt")
				return
			}
			if len(snap.Chapters) == 0 {
				http.NotFound(w, r)
				return
			}
			serveChapterPermalinkOrLive(eng, snap, snap.Chapters[0].Slug, rest, true, w, r)
			return
		}
		rev := rest[:slashIdx]
		sub := rest[slashIdx+1:]
		switch {
		case sub == "llms.txt" || (sub == "index" && explicitFormat != "html"):
			res, err := eng.AssembleLLMsIndex(r.Context(), rev)
			if err != nil {
				writeEngineHTTPError(w, r, err)
				return
			}
			writeMarkdownExportResult(w, r, res, rawExact && isImmutableRevisionSpec(rev), "/rev/"+url.PathEscape(res.RevisionSHA), "/llms.txt")
			return
		case sub == "llms-full.txt" || (sub == "book" && explicitFormat != "html") || (sub == "print" && wantsMarkdown):
			serveFullBookMarkdownCached(eng, cache, snap, rev, rawExact, "", w, r)
			return
		case sub == "print" || (sub == "book" && explicitFormat == "html"):
			servePrintPageCached(eng, cache, snap, rev, w, r)
			return
		}
		rem := strings.TrimPrefix(sub, "chapters/")
		if chPart, figIdx, hasFig := splitSVGFigureSuffix(rem); hasFig {
			slug := trimChapterSlugSuffix(chPart)
			serveChapterSVGFigure(eng, snap, slug, rev, true, figIdx, w, r)
			return
		}
		if chPart, diagIdx, hasDiag := splitDiagramSuffix(rem); hasDiag {
			slug := trimChapterSlugSuffix(chPart)
			serveChapterDiagram(eng, snap, slug, rev, true, diagIdx, explicitFormat, wantsMarkdown, rawExact, w, r)
			return
		}
		slug := trimChapterSlugSuffix(rem)
		if wantsMarkdown {
			serveChapterMarkdown(eng, snap, slug, rev, true, rawExact, w, r)
			return
		}
		serveChapterPermalinkOrLive(eng, snap, slug, rev, true, w, r)

	case strings.HasPrefix(basePath, "/chapters/"):
		raw := strings.TrimPrefix(basePath, "/chapters/")
		if chPart, isHist := splitHistorySuffix(raw); isHist {
			serveChapterHistory(eng, cache, snap, trimChapterSlugSuffix(chPart), wantsMarkdown, w, r)
			return
		}
		if chPart, figIdx, hasFig := splitSVGFigureSuffix(raw); hasFig {
			slug, rev, isPermalink := splitChapterAndRevision(chPart, queryRev)
			serveChapterSVGFigure(eng, snap, slug, rev, isPermalink, figIdx, w, r)
			return
		}
		if chPart, diagIdx, hasDiag := splitDiagramSuffix(raw); hasDiag {
			slug, rev, isPermalink := splitChapterAndRevision(chPart, queryRev)
			serveChapterDiagram(eng, snap, slug, rev, isPermalink, diagIdx, explicitFormat, wantsMarkdown, rawExact, w, r)
			return
		}
		slug, rev, isPermalink := splitChapterAndRevision(raw, queryRev)
		if wantsMarkdown {
			serveChapterMarkdown(eng, snap, slug, rev, isPermalink, rawExact, w, r)
			return
		}
		serveChapterPermalinkOrLive(eng, snap, slug, rev, isPermalink, w, r)

	default:
		raw := strings.TrimPrefix(basePath, "/")
		if chPart, isHist := splitHistorySuffix(raw); isHist {
			serveChapterHistory(eng, cache, snap, trimChapterSlugSuffix(chPart), wantsMarkdown, w, r)
			return
		}
		if chPart, figIdx, hasFig := splitSVGFigureSuffix(raw); hasFig {
			slug, rev, isPermalink := splitChapterAndRevision(chPart, queryRev)
			serveChapterSVGFigure(eng, snap, slug, rev, isPermalink, figIdx, w, r)
			return
		}
		if chPart, diagIdx, hasDiag := splitDiagramSuffix(raw); hasDiag {
			slug, rev, isPermalink := splitChapterAndRevision(chPart, queryRev)
			serveChapterDiagram(eng, snap, slug, rev, isPermalink, diagIdx, explicitFormat, wantsMarkdown, rawExact, w, r)
			return
		}
		slug, rev, isPermalink := splitChapterAndRevision(raw, queryRev)
		if wantsMarkdown {
			serveChapterMarkdown(eng, snap, slug, rev, isPermalink, rawExact, w, r)
			return
		}
		serveChapterPermalinkOrLive(eng, snap, slug, rev, isPermalink, w, r)
	}
}

func serveChapterPermalinkOrLive(eng *engine.BookEngine, snap *renderer.RenderedBook, slug, rev string, isPermalink bool, w http.ResponseWriter, r *http.Request) {
	if !isPermalink && rev == "" {
		if ch, ok := snap.BySlug[slug]; ok {
			renderAndWriteChapter(eng, snap, ch, w, r)
			return
		}
	}
	cv, err := eng.RenderChapterAtRevision(r.Context(), slug, rev, isPermalink)
	if err != nil {
		if isPermalink && rev != "" && errors.Is(err, engine.ErrNotFound) {
			if tryRelativeSlugRedirect(snap, rev, false, w, r) {
				return
			}
		}
		http.NotFound(w, r)
		return
	}
	renderAndWriteChapter(eng, snap, cv, w, r)
}

func renderAndWriteChapter(eng *engine.BookEngine, snap *renderer.RenderedBook, ch *renderer.ChapterView, w http.ResponseWriter, r *http.Request) {
	if snap.HeadCommitSHA != "" {
		w.Header().Set("X-Book-Head-Revision", snap.HeadCommitSHA)
	}
	if snap.HeadRevisionNumber > 0 {
		w.Header().Set("X-Book-Head-Revision-Number", fmt.Sprintf("r%d", snap.HeadRevisionNumber))
	}
	if ch.LastCommitSHA != "" {
		w.Header().Set("X-Book-Revision", ch.LastCommitSHA)
	}
	if ch.RevisionNumber > 0 {
		w.Header().Set("X-Book-Revision-Number", fmt.Sprintf("r%d", ch.RevisionNumber))
	}
	if ch.LifecycleStatus != "" {
		w.Header().Set("X-Chapter-Lifecycle", ch.LifecycleStatus)
	} else {
		w.Header().Set("X-Chapter-Lifecycle", "current")
	}
	w.Header().Set("X-Chapter-Slug", ch.Slug)
	chData := renderer.ChapterPageData{
		Book:          snap,
		ActiveChapter: ch,
		BaseURL:       eng.BaseURL(),
	}
	pageBytes, err := renderer.RenderChapterPage(chData)
	writeHTMLResponse(w, r, pageBytes, err, chData.MarkdownPath())
}
