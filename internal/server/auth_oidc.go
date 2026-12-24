package server

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/store"
)

const (
	AuthModeOpen      = "open"
	AuthModeGoogleSSO = "google-sso"

	defaultGoogleAuthURL  = "https://accounts.google.com/o/oauth2/v2/auth"
	defaultGoogleTokenURL = "https://oauth2.googleapis.com/token"
	defaultGoogleJWKSURL  = "https://www.googleapis.com/oauth2/v3/certs"

	webSessionCookieName = "gb_session"
	oidcTxCookieName     = "gb_oidc_tx"
	oauthCSRFCookieName  = "gb_oauth_csrf"

	webSessionTTL = 7 * 24 * time.Hour
	oidcTxTTL     = 10 * time.Minute
	jwksCacheTTL  = 1 * time.Hour
)

// AuthConfig configures optional Google OIDC SSO and MCP OAuth 2.1.
type AuthConfig struct {
	Mode                         string
	GoogleClientID               string
	GoogleClientSecret           string
	GoogleAllowedDomains         []string
	GoogleAllowConfiguredAuthors bool
	SessionSecret                string
	AllowBearerTokens            bool
	BaseURL                      string
	DataDir                      string

	// Optional overrides for deterministic offline tests.
	OIDCAuthURL  string
	OIDCTokenURL string
	OIDCJWKSURL  string
	HTTPClient   *http.Client
}

// ValidateAuthConfig validates AuthConfig and fails fast on misconfiguration.
func ValidateAuthConfig(cfg AuthConfig) error {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" || mode == AuthModeOpen {
		return nil
	}
	if mode != AuthModeGoogleSSO {
		return fmt.Errorf("invalid --auth-mode %q: must be %q or %q", cfg.Mode, AuthModeOpen, AuthModeGoogleSSO)
	}
	if strings.TrimSpace(cfg.GoogleClientID) == "" {
		return errors.New("--google-client-id is required when --auth-mode=google-sso")
	}
	if strings.TrimSpace(cfg.GoogleClientSecret) == "" {
		return errors.New("--google-client-secret is required when --auth-mode=google-sso")
	}
	if err := validateAuthBaseURL(cfg.BaseURL); err != nil {
		return err
	}
	if len(normalizeAllowedDomains(cfg.GoogleAllowedDomains)) == 0 && !cfg.GoogleAllowConfiguredAuthors {
		return errors.New("google-sso requires --google-allowed-domains or --google-allow-configured-authors=true")
	}
	if cfg.SessionSecret != "" && len(cfg.SessionSecret) < 32 {
		return fmt.Errorf("--session-secret must be at least 32 bytes (got %d)", len(cfg.SessionSecret))
	}
	return nil
}

func validateAuthBaseURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New("--base-url is required when --auth-mode=google-sso (https:// or loopback http://)")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid --base-url %q", raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("--base-url %q must use https:// (http:// is only allowed for localhost/127.0.0.1)", raw)
	default:
		return fmt.Errorf("--base-url %q must use https:// or loopback http://", raw)
	}
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func normalizeAllowedDomains(domains []string) map[string]bool {
	out := make(map[string]bool)
	for _, d := range domains {
		norm := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(d, "@")))
		if norm != "" {
			out[norm] = true
		}
	}
	return out
}

func loadOrCreateSessionSecret(cfg AuthConfig) ([]byte, error) {
	if cfg.SessionSecret != "" {
		if len(cfg.SessionSecret) < 32 {
			return nil, fmt.Errorf("--session-secret must be at least 32 bytes (got %d)", len(cfg.SessionSecret))
		}
		return []byte(cfg.SessionSecret), nil
	}
	if strings.TrimSpace(cfg.DataDir) != "" {
		keyPath := filepath.Join(cfg.DataDir, "session.key")
		if raw, err := os.ReadFile(keyPath); err == nil {
			trimmed := strings.TrimSpace(string(raw))
			if len(trimmed) >= 32 {
				return []byte(trimmed), nil
			}
		}
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return nil, fmt.Errorf("generate session key: %w", err)
		}
		hexKey := hex.EncodeToString(buf)
		if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
			return nil, fmt.Errorf("create data dir for session key: %w", err)
		}
		if err := os.WriteFile(keyPath, []byte(hexKey+"\n"), 0o600); err != nil {
			return nil, fmt.Errorf("persist session key %s: %w", keyPath, err)
		}
		return []byte(hexKey), nil
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("generate ephemeral session key: %w", err)
	}
	return buf, nil
}

type authManager struct {
	eng            *engine.BookEngine
	cfg            AuthConfig
	baseURL        string
	secureCookies  bool
	allowedDomains map[string]bool
	sessionSecret  []byte
	httpClient     *http.Client

	authURL  string
	tokenURL string
	jwksURL  string

	jwksMu      sync.RWMutex
	jwksKeys    map[string]*rsa.PublicKey
	jwksFetched time.Time

	dcrLimiter *authFailureLimiter
}

func newAuthManager(eng *engine.BookEngine, cfg AuthConfig) (*authManager, error) {
	if err := ValidateAuthConfig(cfg); err != nil {
		return nil, err
	}
	if strings.ToLower(strings.TrimSpace(cfg.Mode)) != AuthModeGoogleSSO {
		return nil, nil
	}
	secret, err := loadOrCreateSessionSecret(cfg)
	if err != nil {
		return nil, err
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	u, _ := url.Parse(baseURL)
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	authURL := cfg.OIDCAuthURL
	if authURL == "" {
		authURL = defaultGoogleAuthURL
	}
	tokenURL := cfg.OIDCTokenURL
	if tokenURL == "" {
		tokenURL = defaultGoogleTokenURL
	}
	jwksURL := cfg.OIDCJWKSURL
	if jwksURL == "" {
		jwksURL = defaultGoogleJWKSURL
	}
	return &authManager{
		eng:            eng,
		cfg:            cfg,
		baseURL:        baseURL,
		secureCookies:  u != nil && strings.EqualFold(u.Scheme, "https"),
		allowedDomains: normalizeAllowedDomains(cfg.GoogleAllowedDomains),
		sessionSecret:  secret,
		httpClient:     client,
		authURL:        authURL,
		tokenURL:       tokenURL,
		jwksURL:        jwksURL,
		jwksKeys:       make(map[string]*rsa.PublicKey),
		dcrLimiter:     newAuthFailureLimiter(20, 10*time.Minute, 1024),
	}, nil
}

// isDomainAllowed enforces strict Workspace hd verification:
// hd MUST be non-empty, match an allowed domain, AND match the email's domain.
func (am *authManager) isDomainAllowed(email, hd string) bool {
	if len(am.allowedDomains) == 0 {
		return false
	}
	hd = strings.ToLower(strings.TrimSpace(hd))
	if hd == "" || !am.allowedDomains[hd] {
		return false
	}
	parts := strings.Split(strings.ToLower(strings.TrimSpace(email)), "@")
	if len(parts) != 2 || parts[1] != hd {
		return false
	}
	return true
}

// resolveAuthorizedIdentity is the single fail-closed authorization check used by
// OIDC login, web sessions, OAuth code/refresh token grants, and MCP/ConnectRPC bearer auth.
func (am *authManager) resolveAuthorizedIdentity(ctx context.Context, email, displayName, hd string) (store.Author, error) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if normEmail == "" {
		return store.Author{}, store.ErrUnauthorized
	}
	if am.cfg.GoogleAllowConfiguredAuthors {
		if author, err := am.eng.Store().GetActiveAuthorByEmail(ctx, normEmail); err == nil {
			return author, nil
		}
	}
	if am.isDomainAllowed(normEmail, hd) {
		name := strings.TrimSpace(displayName)
		if name == "" {
			name = normEmail
		}
		return store.Author{
			ID:          "sso:" + normEmail,
			DisplayName: name,
			GitEmail:    normEmail,
			RoleBadge:   "Viewer",
			Scopes:      []string{store.ScopeRead},
		}, nil
	}
	return store.Author{}, store.ErrUnauthorized
}

func (am *authManager) authenticateSession(ctx context.Context, r *http.Request) (store.Author, store.WebSession, error) {
	c, err := r.Cookie(webSessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return store.Author{}, store.WebSession{}, store.ErrUnauthorized
	}
	tokenHash := sha256Hex(c.Value)
	sess, err := am.eng.Store().GetWebSession(ctx, tokenHash)
	if err != nil {
		return store.Author{}, store.WebSession{}, store.ErrUnauthorized
	}
	author, err := am.resolveAuthorizedIdentity(ctx, sess.Email, sess.DisplayName, sess.HD)
	if err != nil {
		_ = am.eng.Store().DeleteWebSession(ctx, tokenHash)
		return store.Author{}, store.WebSession{}, store.ErrUnauthorized
	}
	return author, sess, nil
}

func (am *authManager) webSSOMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isPublicSSORoute(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		author, _, err := am.authenticateSession(r.Context(), r)
		if err != nil {
			if prefersHTML(r) {
				nextPath := sanitizeNextPath(r.URL.RequestURI())
				target := "/auth/login"
				if nextPath != "/" {
					target += "?next=" + url.QueryEscape(nextPath)
				}
				http.Redirect(w, r, target, http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"authentication required"}`))
			return
		}
		ctx := engine.WithAuthor(r.Context(), &author)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func isPublicSSORoute(p string) bool {
	switch {
	case p == "/healthz" || p == "/robots.txt" || p == "/favicon.ico":
		return true
	case p == "/api/github-webhook" || p == "/webhooks/github":
		return true
	case strings.HasPrefix(p, "/auth/"):
		return true
	case strings.HasPrefix(p, "/oauth/"):
		return true
	case strings.HasPrefix(p, "/.well-known/oauth-protected-resource"):
		return true
	case strings.HasPrefix(p, "/.well-known/oauth-authorization-server"):
		return true
	case strings.HasPrefix(p, "/static/"):
		return true
	case p == "/mcp" || strings.HasPrefix(p, "/mcp/") || strings.HasPrefix(p, "/book.v1.BookService/") || strings.HasPrefix(p, "/u/"):
		// Handled by MCP/ConnectRPC bearer auth middleware.
		return true
	default:
		return false
	}
}

func prefersHTML(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	if strings.Contains(accept, "application/json") && !strings.Contains(accept, "text/html") {
		return false
	}
	p := r.URL.Path
	if strings.HasSuffix(p, ".json") || strings.HasSuffix(p, ".md") || strings.HasSuffix(p, ".txt") || strings.HasSuffix(p, ".xml") {
		return false
	}
	return strings.Contains(accept, "text/html") || accept == "" || strings.Contains(accept, "*/*")
}

// sanitizeNextPath prevents open redirects by allowing only local relative paths.
func sanitizeNextPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, "/\\") {
		return "/"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	return u.RequestURI()
}

func (am *authManager) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/login", am.handleLoginPage)
	mux.HandleFunc("GET /auth/google/start", am.handleGoogleStart)
	mux.HandleFunc("GET /auth/google/callback", am.handleGoogleCallback)
	mux.HandleFunc("POST /auth/logout", am.handleLogout)

	am.registerOAuthRoutes(mux)
}

func (am *authManager) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	nextPath := sanitizeNextPath(r.URL.Query().Get("next"))
	if _, _, err := am.authenticateSession(r.Context(), r); err == nil {
		http.Redirect(w, r, nextPath, http.StatusFound)
		return
	}
	startURL := "/auth/google/start"
	if nextPath != "/" {
		startURL += "?next=" + url.QueryEscape(nextPath)
	}
	bookTitle := am.eng.BookTitle()
	if strings.TrimSpace(bookTitle) == "" {
		bookTitle = "GhostBook"
	}
	bookLang := "en"
	isKO := strings.Contains(strings.ToLower(r.Header.Get("Accept-Language")), "ko")
	if isKO {
		bookLang = "ko"
	}
	heading := "Sign in to continue"
	subtitle := "This private book requires an authorized Google account."
	cta := "Sign in with Google"
	if isKO {
		heading = "계속하려면 로그인하세요"
		subtitle = "이 비공개 책은 승인된 Google 계정으로만 열람할 수 있습니다."
		cta = "Google로 로그인"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="%s">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>%s — %s</title>
<style>
:root{--bg:#faf8f5;--card:#ffffff;--ink:#1c1b19;--muted:#6b665e;--border:#e7e2d9;--accent:#1c1b19;--accent-ink:#ffffff}
@media (prefers-color-scheme: dark){:root{--bg:#141311;--card:#1d1b18;--ink:#f2eee8;--muted:#a39d93;--border:#302d28;--accent:#f2eee8;--accent-ink:#141311}}
*{box-sizing:border-box}
body{margin:0;padding:24px;min-height:100vh;display:flex;align-items:center;justify-content:center;background:var(--bg);color:var(--ink);font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;line-height:1.6}
main{width:100%%;max-width:440px;padding:36px 32px;background:var(--card);border:1px solid var(--border);border-radius:12px}
.eyebrow{margin:0 0 8px;font-size:12px;letter-spacing:.08em;text-transform:uppercase;color:var(--muted)}
h1{margin:0 0 12px;font-size:24px;font-weight:600;line-height:1.3}
p{margin:0 0 24px;font-size:15px;color:var(--muted)}
a.btn{display:inline-flex;align-items:center;justify-content:center;width:100%%;padding:12px 18px;border-radius:8px;background:var(--accent);color:var(--accent-ink);text-decoration:none;font-weight:600;font-size:15px}
a.btn:hover{opacity:.92}
</style>
</head>
<body>
<main>
<p class="eyebrow">%s</p>
<h1>%s</h1>
<p>%s</p>
<a class="btn" href="%s">%s</a>
</main>
</body>
</html>`,
		html.EscapeString(bookLang),
		html.EscapeString(heading),
		html.EscapeString(bookTitle),
		html.EscapeString(bookTitle),
		html.EscapeString(heading),
		html.EscapeString(subtitle),
		html.EscapeString(startURL),
		html.EscapeString(cta),
	)
}

type oidcTxPayload struct {
	State        string `json:"s"`
	Nonce        string `json:"n"`
	CodeVerifier string `json:"v"`
	Next         string `json:"next"`
	Exp          int64  `json:"exp"`
}

func (am *authManager) handleGoogleStart(w http.ResponseWriter, r *http.Request) {
	state, err := randomURLToken(24)
	if err != nil {
		http.Error(w, "failed to initialize login", http.StatusInternalServerError)
		return
	}
	nonce, err := randomURLToken(24)
	if err != nil {
		http.Error(w, "failed to initialize login", http.StatusInternalServerError)
		return
	}
	verifier, err := randomURLToken(32)
	if err != nil {
		http.Error(w, "failed to initialize login", http.StatusInternalServerError)
		return
	}
	payload := oidcTxPayload{
		State:        state,
		Nonce:        nonce,
		CodeVerifier: verifier,
		Next:         sanitizeNextPath(r.URL.Query().Get("next")),
		Exp:          time.Now().UTC().Add(oidcTxTTL).Unix(),
	}
	signed, err := am.signJSON(payload)
	if err != nil {
		http.Error(w, "failed to initialize login", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     oidcTxCookieName,
		Value:    signed,
		Path:     "/auth/google/callback",
		HttpOnly: true,
		Secure:   am.secureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(oidcTxTTL.Seconds()),
	})
	q := url.Values{
		"client_id":             {am.cfg.GoogleClientID},
		"redirect_uri":          {am.baseURL + "/auth/google/callback"},
		"response_type":         {"code"},
		"scope":                 {"openid email profile"},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {pkceS256(verifier)},
		"code_challenge_method": {"S256"},
		"prompt":                {"select_account"},
	}
	http.Redirect(w, r, am.authURL+"?"+q.Encode(), http.StatusFound)
}

func (am *authManager) handleGoogleCallback(w http.ResponseWriter, r *http.Request) {
	txCookie, err := r.Cookie(oidcTxCookieName)
	if err != nil {
		http.Error(w, "missing login state cookie", http.StatusBadRequest)
		return
	}
	// Clear transaction cookie immediately.
	http.SetCookie(w, &http.Cookie{
		Name:     oidcTxCookieName,
		Value:    "",
		Path:     "/auth/google/callback",
		HttpOnly: true,
		Secure:   am.secureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	var tx oidcTxPayload
	if err := am.verifySignedJSON(txCookie.Value, &tx); err != nil || time.Now().UTC().Unix() > tx.Exp {
		http.Error(w, "invalid or expired login state", http.StatusBadRequest)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("state")), []byte(tx.State)) != 1 {
		http.Error(w, "state mismatch", http.StatusBadRequest)
		return
	}
	if errParam := r.URL.Query().Get("error"); errParam != "" {
		http.Error(w, "Google sign-in was cancelled or denied", http.StatusUnauthorized)
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		http.Error(w, "missing authorization code", http.StatusBadRequest)
		return
	}

	idToken, err := am.exchangeGoogleCode(r.Context(), code, tx.CodeVerifier)
	if err != nil {
		slog.Warn("google_oidc_token_exchange_failed", "err", err)
		http.Error(w, "Google sign-in failed", http.StatusBadGateway)
		return
	}
	claims, err := am.verifyGoogleIDToken(r.Context(), idToken, tx.Nonce)
	if err != nil {
		slog.Warn("google_oidc_id_token_invalid", "err", err)
		http.Error(w, "Google identity verification failed", http.StatusUnauthorized)
		return
	}
	if _, err := am.resolveAuthorizedIdentity(r.Context(), claims.Email, claims.Name, claims.HD); err != nil {
		slog.Warn("google_oidc_access_denied", "email_domain", emailDomain(claims.Email))
		am.renderForbiddenPage(w)
		return
	}

	rawSession, err := randomURLToken(32)
	if err != nil {
		http.Error(w, "failed to create session", http.StatusInternalServerError)
		return
	}
	if err := am.eng.Store().CreateWebSession(r.Context(), store.WebSession{
		TokenHash:   sha256Hex(rawSession),
		Email:       claims.Email,
		DisplayName: claims.Name,
		HD:          claims.HD,
		ExpiresAt:   time.Now().UTC().Add(webSessionTTL),
	}); err != nil {
		http.Error(w, "failed to persist session", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     webSessionCookieName,
		Value:    rawSession,
		Path:     "/",
		HttpOnly: true,
		Secure:   am.secureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(webSessionTTL.Seconds()),
	})
	http.Redirect(w, r, sanitizeNextPath(tx.Next), http.StatusFound)
}

func (am *authManager) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(webSessionCookieName); err == nil && c.Value != "" {
		_ = am.eng.Store().DeleteWebSession(r.Context(), sha256Hex(c.Value))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     webSessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   am.secureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	http.Redirect(w, r, "/auth/login", http.StatusSeeOther)
}

func (am *authManager) renderForbiddenPage(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Access Denied</title>
<style>
:root{--bg:#faf8f5;--card:#ffffff;--ink:#1c1b19;--muted:#6b665e;--border:#e7e2d9}
@media (prefers-color-scheme: dark){:root{--bg:#141311;--card:#1d1b18;--ink:#f2eee8;--muted:#a39d93;--border:#302d28}}
body{margin:0;padding:24px;min-height:100vh;display:flex;align-items:center;justify-content:center;background:var(--bg);color:var(--ink);font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;line-height:1.6}
main{width:100%%;max-width:440px;padding:36px 32px;background:var(--card);border:1px solid var(--border);border-radius:12px}
h1{margin:0 0 12px;font-size:22px}
p{margin:0 0 20px;color:var(--muted)}
a{color:var(--ink)}
</style>
</head>
<body>
<main>
<h1>Access denied</h1>
<p>Your Google account is not authorized to view this book. Contact the book administrator or try signing in with another account.</p>
<a href="/auth/login">Back to sign in</a>
</main>
</body>
</html>`)
}

type googleIDTokenClaims struct {
	Iss           string `json:"iss"`
	Aud           string `json:"aud"`
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	HD            string `json:"hd"`
	Nonce         string `json:"nonce"`
	Exp           int64  `json:"exp"`
}

func (am *authManager) exchangeGoogleCode(ctx context.Context, code, verifier string) (string, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {am.cfg.GoogleClientID},
		"client_secret": {am.cfg.GoogleClientSecret},
		"redirect_uri":  {am.baseURL + "/auth/google/callback"},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, am.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := am.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token endpoint status %d", resp.StatusCode)
	}
	var out struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.IDToken == "" {
		return "", errors.New("missing id_token in token response")
	}
	return out.IDToken, nil
}

func (am *authManager) verifyGoogleIDToken(ctx context.Context, rawJWT, expectedNonce string) (googleIDTokenClaims, error) {
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 {
		return googleIDTokenClaims{}, errors.New("malformed jwt")
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return googleIDTokenClaims{}, err
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return googleIDTokenClaims{}, err
	}
	if hdr.Alg != "RS256" || hdr.Kid == "" {
		return googleIDTokenClaims{}, fmt.Errorf("unsupported jwt alg/kid: %s", hdr.Alg)
	}
	pubKey, err := am.getJWKSKey(ctx, hdr.Kid)
	if err != nil {
		return googleIDTokenClaims{}, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return googleIDTokenClaims{}, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, digest[:], sig); err != nil {
		return googleIDTokenClaims{}, fmt.Errorf("jwt signature invalid: %w", err)
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return googleIDTokenClaims{}, err
	}
	var claims googleIDTokenClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return googleIDTokenClaims{}, err
	}
	if claims.Iss != "https://accounts.google.com" && claims.Iss != "accounts.google.com" {
		return googleIDTokenClaims{}, fmt.Errorf("unexpected iss %q", claims.Iss)
	}
	if claims.Aud != am.cfg.GoogleClientID {
		return googleIDTokenClaims{}, errors.New("aud mismatch")
	}
	if time.Now().UTC().Unix() >= claims.Exp {
		return googleIDTokenClaims{}, errors.New("id_token expired")
	}
	if subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(expectedNonce)) != 1 {
		return googleIDTokenClaims{}, errors.New("nonce mismatch")
	}
	if !claims.EmailVerified || strings.TrimSpace(claims.Email) == "" {
		return googleIDTokenClaims{}, errors.New("email not verified")
	}
	claims.Email = strings.ToLower(strings.TrimSpace(claims.Email))
	claims.HD = strings.ToLower(strings.TrimSpace(claims.HD))
	return claims, nil
}

func (am *authManager) getJWKSKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	am.jwksMu.RLock()
	if time.Since(am.jwksFetched) < jwksCacheTTL {
		if k, ok := am.jwksKeys[kid]; ok {
			am.jwksMu.RUnlock()
			return k, nil
		}
	}
	am.jwksMu.RUnlock()

	keys, err := am.fetchJWKS(ctx)
	if err != nil {
		return nil, err
	}
	am.jwksMu.Lock()
	am.jwksKeys = keys
	am.jwksFetched = time.Now()
	am.jwksMu.Unlock()

	k, ok := keys[kid]
	if !ok {
		return nil, fmt.Errorf("jwks kid %q not found", kid)
	}
	return k, nil
}

func (am *authManager) fetchJWKS(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, am.jwksURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := am.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks endpoint status %d", resp.StatusCode)
	}
	var doc struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return nil, err
	}
	out := make(map[string]*rsa.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Kty != "RSA" || k.Kid == "" || k.N == "" || k.E == "" {
			continue
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			continue
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			continue
		}
		eInt := 0
		for _, b := range eBytes {
			eInt = (eInt << 8) | int(b)
		}
		if eInt <= 0 {
			continue
		}
		out[k.Kid] = &rsa.PublicKey{
			N: new(big.Int).SetBytes(nBytes),
			E: eInt,
		}
	}
	return out, nil
}

func (am *authManager) signJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	b64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, am.sessionSecret)
	mac.Write([]byte(b64))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return b64 + "." + sig, nil
}

func (am *authManager) verifySignedJSON(token string, dst any) error {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return errors.New("malformed signed payload")
	}
	mac := hmac.New(sha256.New, am.sessionSecret)
	mac.Write([]byte(parts[0]))
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(parts[1]), []byte(expectedSig)) != 1 {
		return errors.New("invalid signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func randomURLToken(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func pkceS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func emailDomain(email string) string {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(email)), "@")
	if len(parts) == 2 {
		return parts[1]
	}
	return ""
}
