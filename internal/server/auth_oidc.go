package server

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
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
	oidcStateCookieName  = "gb_oidc_state"
	oauthCSRFCookieName  = "gb_oauth_csrf"

	webSessionTTL      = 7 * 24 * time.Hour
	oidcStateTTL       = 10 * time.Minute
	jwksCacheTTL       = 6 * time.Hour
	jwksRefreshBackoff = 30 * time.Second
)

// AuthConfig controls optional Google OIDC Web SSO and MCP OAuth 2.1 authentication.
type AuthConfig struct {
	Mode                         string
	BaseURL                      string
	GoogleClientID               string
	GoogleClientSecret           string
	GoogleAllowedDomains         []string
	GoogleAllowConfiguredAuthors bool
	SessionSecret                []byte
	AllowBearerTokens            bool

	// Optional endpoint overrides for deterministic offline tests.
	GoogleAuthURL  string
	GoogleTokenURL string
	GoogleJWKSURL  string
	GoogleIssuer   string
	HTTPClient     *http.Client
}

// ValidateAuthConfig enforces fail-fast startup validation for --auth-mode.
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
	u, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil || u.Host == "" {
		return errors.New("--base-url must be a valid https:// or loopback http:// URL when --auth-mode=google-sso")
	}
	host := strings.ToLower(u.Hostname())
	isLoopback := host == "127.0.0.1" || host == "localhost" || host == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback) {
		return fmt.Errorf("--base-url %q must use https:// (or http://127.0.0.1 / http://localhost for local dev) when --auth-mode=google-sso", cfg.BaseURL)
	}
	if len(normalizeAllowedDomains(cfg.GoogleAllowedDomains)) == 0 && !cfg.GoogleAllowConfiguredAuthors {
		return errors.New("when --auth-mode=google-sso, configure --google-allowed-domains or keep --google-allow-configured-authors=true")
	}
	return nil
}

func normalizeAllowedDomains(raw []string) []string {
	var out []string
	seen := make(map[string]bool, len(raw))
	for _, d := range raw {
		clean := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(d, "@")))
		if clean != "" && !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	return out
}

type authManager struct {
	cfg            AuthConfig
	eng            *engine.BookEngine
	baseURL        string
	isHTTPS        bool
	allowedDomains []string
	sessionSecret  []byte
	httpClient     *http.Client
	dcrLimiter     *authFailureLimiter

	jwksMu          sync.Mutex
	jwksKeys        map[string]*rsa.PublicKey
	jwksFetchedAt   time.Time
	jwksLastRefresh time.Time
}

func newAuthManager(eng *engine.BookEngine, cfg AuthConfig) *authManager {
	if strings.ToLower(strings.TrimSpace(cfg.Mode)) != AuthModeGoogleSSO {
		return nil
	}
	secret := cfg.SessionSecret
	if len(secret) < 16 {
		secret = make([]byte, 32)
		_, _ = rand.Read(secret)
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	u, _ := url.Parse(baseURL)
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	return &authManager{
		cfg:            cfg,
		eng:            eng,
		baseURL:        baseURL,
		isHTTPS:        u != nil && strings.EqualFold(u.Scheme, "https"),
		allowedDomains: normalizeAllowedDomains(cfg.GoogleAllowedDomains),
		sessionSecret:  secret,
		httpClient:     hc,
		dcrLimiter:     newAuthFailureLimiter(20, 10*time.Minute, 1024),
		jwksKeys:       make(map[string]*rsa.PublicKey),
	}
}

func (a *authManager) googleAuthURL() string {
	if a.cfg.GoogleAuthURL != "" {
		return a.cfg.GoogleAuthURL
	}
	return defaultGoogleAuthURL
}

func (a *authManager) googleTokenURL() string {
	if a.cfg.GoogleTokenURL != "" {
		return a.cfg.GoogleTokenURL
	}
	return defaultGoogleTokenURL
}

func (a *authManager) googleJWKSURL() string {
	if a.cfg.GoogleJWKSURL != "" {
		return a.cfg.GoogleJWKSURL
	}
	return defaultGoogleJWKSURL
}

func generateRandomToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (a *authManager) signCookiePayload(payload []byte) string {
	mac := hmac.New(sha256.New, a.sessionSecret)
	mac.Write(payload)
	sig := mac.Sum(nil)
	return base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (a *authManager) verifyCookiePayload(raw string) ([]byte, bool) {
	parts := strings.Split(raw, ".")
	if len(parts) != 2 {
		return nil, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, false
	}
	mac := hmac.New(sha256.New, a.sessionSecret)
	mac.Write(payload)
	expected := mac.Sum(nil)
	if !hmac.Equal(sig, expected) {
		return nil, false
	}
	return payload, true
}

func sanitizeNextPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.ContainsAny(s, "\\\r\n") {
		return "/"
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	return s
}

func isKoreanRequest(r *http.Request) bool {
	if q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("lang"))); q == "ko" {
		return true
	} else if q == "en" {
		return false
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Accept-Language")), "ko")
}

func (a *authManager) isWorkspaceDomainAllowed(email, hd string) bool {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	normHD := strings.ToLower(strings.TrimSpace(hd))
	if normHD == "" || normEmail == "" {
		return false
	}
	for _, allowed := range a.allowedDomains {
		if normHD == allowed && strings.HasSuffix(normEmail, "@"+allowed) {
			return true
		}
	}
	return false
}

func (a *authManager) resolveAuthorizedIdentity(ctx context.Context, email, displayName, hd string) (author *store.Author, allowed bool) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if normEmail == "" {
		return nil, false
	}
	if a.eng != nil && a.eng.Store() != nil {
		if matched, err := a.eng.Store().GetAuthorByEmail(ctx, normEmail); err == nil && matched != nil {
			if a.cfg.GoogleAllowConfiguredAuthors || a.isWorkspaceDomainAllowed(normEmail, hd) {
				return matched, true
			}
		}
	}
	if a.isWorkspaceDomainAllowed(normEmail, hd) {
		name := strings.TrimSpace(displayName)
		if name == "" {
			name = normEmail
		}
		return &store.Author{
			ID:          "viewer:" + normEmail,
			DisplayName: name,
			GitEmail:    normEmail,
			RoleBadge:   "Viewer",
			Scopes:      []string{store.ScopeRead},
		}, true
	}
	return nil, false
}

func (a *authManager) authenticateSession(r *http.Request) (*store.WebSession, bool) {
	c, err := r.Cookie(webSessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return nil, false
	}
	if a.eng == nil || a.eng.Store() == nil {
		return nil, false
	}
	sess, err := a.eng.Store().GetWebSession(r.Context(), store.HashOpaqueToken(c.Value))
	if err != nil || sess == nil {
		return nil, false
	}
	return sess, true
}

func (a *authManager) setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   a.isHTTPS,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	})
}

func (a *authManager) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	nextPath := sanitizeNextPath(r.URL.Query().Get("next"))
	if _, ok := a.authenticateSession(r); ok {
		http.Redirect(w, r, nextPath, http.StatusFound)
		return
	}
	ko := isKoreanRequest(r)
	bookTitle := "GhostBook"
	if a.eng != nil {
		if t := a.eng.BookTitle(); t != "" {
			bookTitle = t
		}
	}
	startURL := "/auth/google/start?next=" + url.QueryEscape(nextPath)
	heading, lead, cta, note := "Sign in to continue",
		"This private book requires Google Workspace or allowlisted co-author sign-in.",
		"Sign in with Google",
		"Your session is stored securely in an HttpOnly cookie."
	if ko {
		heading = "로그인이 필요합니다"
		lead = "이 비공개 문서는 허용된 Google Workspace 계정 또는 등록된 공동 저자만 열람할 수 있습니다."
		cta = "Google 계정으로 로그인"
		note = "세션은 안전한 HttpOnly 쿠키로 보호됩니다."
	}
	body := fmt.Sprintf(`<p class="eyebrow">%s</p>
<h1>%s</h1>
<p class="lead">%s</p>
<div class="actions"><a class="btn btn-primary" href="%s">%s</a></div>
<p class="footnote">%s</p>`,
		html.EscapeString(bookTitle),
		html.EscapeString(heading),
		html.EscapeString(lead),
		html.EscapeString(startURL),
		html.EscapeString(cta),
		html.EscapeString(note),
	)
	renderAuthPage(w, http.StatusOK, bookTitle+" — Sign In", body)
}

type oidcStatePayload struct {
	State        string `json:"s"`
	Nonce        string `json:"n"`
	CodeVerifier string `json:"v"`
	Next         string `json:"x"`
	Exp          int64  `json:"e"`
}

func (a *authManager) handleGoogleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	state, err := generateRandomToken(24)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	nonce, err := generateRandomToken(24)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	verifier, err := generateRandomToken(32)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	payloadBytes, _ := json.Marshal(oidcStatePayload{
		State:        state,
		Nonce:        nonce,
		CodeVerifier: verifier,
		Next:         sanitizeNextPath(r.URL.Query().Get("next")),
		Exp:          time.Now().Add(oidcStateTTL).Unix(),
	})
	a.setCookie(w, oidcStateCookieName, a.signCookiePayload(payloadBytes), int(oidcStateTTL.Seconds()))

	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	q := url.Values{}
	q.Set("client_id", a.cfg.GoogleClientID)
	q.Set("redirect_uri", a.baseURL+"/auth/google/callback")
	q.Set("response_type", "code")
	q.Set("scope", "openid email profile")
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	if len(a.allowedDomains) == 1 && !a.cfg.GoogleAllowConfiguredAuthors {
		q.Set("hd", a.allowedDomains[0])
	}
	http.Redirect(w, r, a.googleAuthURL()+"?"+q.Encode(), http.StatusFound)
}

func (a *authManager) handleGoogleCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	a.setCookie(w, oidcStateCookieName, "", -1)

	if errParam := strings.TrimSpace(r.URL.Query().Get("error")); errParam != "" {
		a.renderForbiddenPage(w, r, "Google sign-in was cancelled or denied.")
		return
	}
	stateCookie, err := r.Cookie(oidcStateCookieName)
	if err != nil {
		http.Error(w, "missing oauth state", http.StatusBadRequest)
		return
	}
	rawPayload, ok := a.verifyCookiePayload(stateCookie.Value)
	if !ok {
		http.Error(w, "invalid oauth state", http.StatusBadRequest)
		return
	}
	var st oidcStatePayload
	if err := json.Unmarshal(rawPayload, &st); err != nil || time.Now().Unix() > st.Exp {
		http.Error(w, "expired oauth state", http.StatusBadRequest)
		return
	}
	if !hmac.Equal([]byte(st.State), []byte(r.URL.Query().Get("state"))) {
		http.Error(w, "state mismatch", http.StatusBadRequest)
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		http.Error(w, "missing authorization code", http.StatusBadRequest)
		return
	}

	idToken, err := a.exchangeGoogleCode(r.Context(), code, st.CodeVerifier)
	if err != nil {
		slog.Warn("google_oidc_token_exchange_failed", "error", err)
		http.Error(w, "failed to verify Google sign-in", http.StatusBadGateway)
		return
	}
	claims, err := a.verifyGoogleIDToken(r.Context(), idToken, st.Nonce)
	if err != nil {
		slog.Warn("google_oidc_id_token_invalid", "error", err)
		http.Error(w, "invalid Google identity token", http.StatusUnauthorized)
		return
	}

	author, allowed := a.resolveAuthorizedIdentity(r.Context(), claims.Email, claims.Name, claims.HostedDomain)
	if !allowed {
		slog.Warn("google_oidc_access_denied", "email_domain", emailDomain(claims.Email))
		a.renderForbiddenPage(w, r, "")
		return
	}

	rawSess, err := generateRandomToken(32)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	authorID := ""
	if author != nil {
		authorID = author.ID
	}
	if err := a.eng.Store().CreateWebSession(r.Context(), store.WebSession{
		SessionHash: store.HashOpaqueToken(rawSess),
		Email:       strings.ToLower(strings.TrimSpace(claims.Email)),
		DisplayName: strings.TrimSpace(claims.Name),
		AuthorID:    authorID,
		ExpiresAt:   time.Now().Add(webSessionTTL),
	}); err != nil {
		slog.Error("web_session_create_failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	a.setCookie(w, webSessionCookieName, rawSess, int(webSessionTTL.Seconds()))
	http.Redirect(w, r, sanitizeNextPath(st.Next), http.StatusFound)
}

func (a *authManager) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if c, err := r.Cookie(webSessionCookieName); err == nil && c.Value != "" && a.eng != nil && a.eng.Store() != nil {
		_ = a.eng.Store().DeleteWebSession(r.Context(), store.HashOpaqueToken(c.Value))
	}
	a.setCookie(w, webSessionCookieName, "", -1)
	http.Redirect(w, r, "/auth/login", http.StatusFound)
}

func (a *authManager) renderForbiddenPage(w http.ResponseWriter, r *http.Request, customMsg string) {
	ko := isKoreanRequest(r)
	heading, msg, cta := "Access denied",
		"Your Google account is not authorized to access this book.",
		"Try another account"
	if ko {
		heading = "접근 권한이 없습니다"
		msg = "현재 Google 계정은 이 비공개 문서에 접근할 수 없습니다."
		cta = "다른 계정으로 로그인"
	}
	if customMsg != "" && !ko {
		msg = customMsg
	}
	body := fmt.Sprintf(`<p class="eyebrow">403 Forbidden</p>
<h1>%s</h1>
<p class="lead">%s</p>
<div class="actions"><a class="btn" href="/auth/login">%s</a></div>`,
		html.EscapeString(heading),
		html.EscapeString(msg),
		html.EscapeString(cta),
	)
	renderAuthPage(w, http.StatusForbidden, "Access Denied", body)
}

func emailDomain(email string) string {
	if _, after, ok := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@"); ok {
		return after
	}
	return ""
}

func (a *authManager) exchangeGoogleCode(ctx context.Context, code, codeVerifier string) (string, error) {
	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", a.cfg.GoogleClientID)
	form.Set("client_secret", a.cfg.GoogleClientSecret)
	form.Set("redirect_uri", a.baseURL+"/auth/google/callback")
	form.Set("grant_type", "authorization_code")
	form.Set("code_verifier", codeVerifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.googleTokenURL(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("google token endpoint returned %d", resp.StatusCode)
	}
	var tokResp struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &tokResp); err != nil || tokResp.IDToken == "" {
		return "", errors.New("missing id_token in Google response")
	}
	return tokResp.IDToken, nil
}

type googleIDTokenClaims struct {
	Issuer        string `json:"iss"`
	Audience      string `json:"aud"`
	ExpiresAt     int64  `json:"exp"`
	Nonce         string `json:"nonce"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	HostedDomain  string `json:"hd"`
}

func (a *authManager) verifyGoogleIDToken(ctx context.Context, rawJWT, expectedNonce string) (*googleIDTokenClaims, error) {
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed JWT")
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, err
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, err
	}
	if hdr.Alg != "RS256" || hdr.Kid == "" {
		return nil, fmt.Errorf("unsupported JWT alg=%q kid=%q", hdr.Alg, hdr.Kid)
	}
	pub, err := a.getGoogleJWKSKey(ctx, hdr.Kid)
	if err != nil {
		return nil, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		return nil, fmt.Errorf("invalid JWT signature: %w", err)
	}

	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var claims googleIDTokenClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return nil, err
	}
	validIss := claims.Issuer == "https://accounts.google.com" || claims.Issuer == "accounts.google.com"
	if a.cfg.GoogleIssuer != "" {
		validIss = claims.Issuer == a.cfg.GoogleIssuer
	}
	if !validIss {
		return nil, fmt.Errorf("unexpected issuer %q", claims.Issuer)
	}
	if claims.Audience != a.cfg.GoogleClientID {
		return nil, errors.New("audience mismatch")
	}
	if time.Now().Unix() >= claims.ExpiresAt {
		return nil, errors.New("id_token expired")
	}
	if expectedNonce != "" && !hmac.Equal([]byte(claims.Nonce), []byte(expectedNonce)) {
		return nil, errors.New("nonce mismatch")
	}
	if !claims.EmailVerified || strings.TrimSpace(claims.Email) == "" {
		return nil, errors.New("email not verified")
	}
	return &claims, nil
}

func (a *authManager) getGoogleJWKSKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	a.jwksMu.Lock()
	if pub, ok := a.jwksKeys[kid]; ok && time.Since(a.jwksFetchedAt) < jwksCacheTTL {
		a.jwksMu.Unlock()
		return pub, nil
	}
	canRefresh := time.Since(a.jwksLastRefresh) >= jwksRefreshBackoff || len(a.jwksKeys) == 0
	if canRefresh {
		a.jwksLastRefresh = time.Now()
	}
	a.jwksMu.Unlock()

	if !canRefresh {
		return nil, fmt.Errorf("unknown JWKS kid %q", kid)
	}
	keys, err := a.fetchGoogleJWKS(ctx)
	if err != nil {
		return nil, err
	}
	a.jwksMu.Lock()
	a.jwksKeys = keys
	a.jwksFetchedAt = time.Now()
	pub, ok := a.jwksKeys[kid]
	a.jwksMu.Unlock()
	if !ok {
		return nil, fmt.Errorf("JWKS kid %q not found", kid)
	}
	return pub, nil
}

func (a *authManager) fetchGoogleJWKS(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.googleJWKSURL(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("JWKS endpoint returned %d", resp.StatusCode)
	}
	var jwks struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&jwks); err != nil {
		return nil, err
	}
	out := make(map[string]*rsa.PublicKey, len(jwks.Keys))
	for _, k := range jwks.Keys {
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

func isWebSSOPublicPath(p string) bool {
	switch p {
	case "/healthz", "/robots.txt", "/favicon.ico", "/mcp", "/mcp/":
		return true
	}
	return strings.HasPrefix(p, "/auth/") ||
		strings.HasPrefix(p, "/oauth/") ||
		strings.HasPrefix(p, "/.well-known/oauth-protected-resource") ||
		strings.HasPrefix(p, "/.well-known/oauth-authorization-server") ||
		strings.HasPrefix(p, "/static/") ||
		strings.HasPrefix(p, "/book.v1.BookService/")
}

func isBrowserHTMLRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	p := r.URL.Path
	for _, ext := range []string{".json", ".md", ".txt", ".xml", ".svg"} {
		if strings.HasSuffix(p, ext) {
			return false
		}
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	return accept == "" || strings.Contains(accept, "text/html") || strings.Contains(accept, "*/*")
}

func (a *authManager) webSSOMiddleware(next http.Handler) http.Handler {
	if a == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isWebSSOPublicPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if _, ok := a.authenticateSession(r); ok {
			w.Header().Set("Cache-Control", "private, no-store")
			next.ServeHTTP(w, r)
			return
		}
		if isBrowserHTMLRequest(r) {
			nextURL := r.URL.RequestURI()
			http.Redirect(w, r, "/auth/login?next="+url.QueryEscape(sanitizeNextPath(nextURL)), http.StatusFound)
			return
		}
		writeUnauthorized(w, "authentication required")
	})
}

func renderAuthPage(w http.ResponseWriter, status int, title, bodyHTML string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>%s</title>
<style>
:root{--bg:#faf8f5;--card:#ffffff;--ink:#1c1b19;--muted:#5c5850;--border:#e7e2d9;--accent:#1c1b19;--accent-ink:#ffffff;--danger:#9b2c2c}
@media (prefers-color-scheme:dark){:root{--bg:#141312;--card:#1d1b19;--ink:#f3efe8;--muted:#b2aba0;--border:#302d28;--accent:#f3efe8;--accent-ink:#141312;--danger:#f56565}}
*{box-sizing:border-box}
body{margin:0;padding:24px;background:var(--bg);color:var(--ink);font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;line-height:1.6}
main{max-width:480px;margin:8vh auto 0;padding:32px;background:var(--card);border:1px solid var(--border);border-radius:10px}
.eyebrow{margin:0 0 8px;font-size:12px;font-weight:600;letter-spacing:.08em;text-transform:uppercase;color:var(--muted)}
h1{margin:0 0 12px;font-size:24px;line-height:1.25}
.lead{margin:0 0 20px;color:var(--muted)}
.meta{margin:0 0 20px;padding:14px 16px;border:1px solid var(--border);border-radius:8px;font-size:14px;overflow-wrap:anywhere}
.meta dt{font-size:11px;font-weight:600;text-transform:uppercase;letter-spacing:.06em;color:var(--muted);margin-top:8px}
.meta dt:first-child{margin-top:0}
.meta dd{margin:2px 0 0;font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:13px}
.actions{display:flex;gap:12px;flex-wrap:wrap;margin-top:20px}
.btn{display:inline-block;padding:10px 18px;border-radius:6px;border:1px solid var(--border);background:transparent;color:var(--ink);font-size:14px;font-weight:600;text-decoration:none;cursor:pointer}
.btn-primary{background:var(--accent);color:var(--accent-ink);border-color:var(--accent)}
.footnote{margin:20px 0 0;font-size:12px;color:var(--muted)}
</style>
</head>
<body><main>%s</main></body>
</html>`, html.EscapeString(title), bodyHTML)
}

// unused hex import guard
var _ = hex.EncodeToString
