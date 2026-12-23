package server

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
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

	oidcTxCookieName      = "ghostbook_oidc_tx"
	webSessionCookieName  = "ghostbook_session"
	webSessionTTL         = 7 * 24 * time.Hour
	oidcTxTTL             = 10 * time.Minute
	jwksCacheTTL          = 1 * time.Hour
	oauthAuthCodeTTL      = 5 * time.Minute
	oauthAccessTokenTTL   = 1 * time.Hour
	oauthRefreshTokenTTL  = 30 * 24 * time.Hour
	oauthRegisterLimit    = 20
	oauthRegisterWindow   = 60 * time.Second
	oauthRegisterMaxTrack = 2048
)

type AuthConfig struct {
	Mode                         string
	GoogleClientID               string
	GoogleClientSecret           string
	GoogleAllowedDomains         []string
	GoogleAllowConfiguredAuthors bool
	SessionSecret                []byte
	AllowBearerTokens            bool
	AllowURLEmbeddedTokens       bool

	// Optional overrides for deterministic offline tests.
	GoogleAuthURL  string
	GoogleTokenURL string
	GoogleJWKSURL  string
	GoogleIssuer   string
	HTTPClient     *http.Client
}

func (c AuthConfig) IsGoogleSSO() bool {
	return strings.EqualFold(strings.TrimSpace(c.Mode), AuthModeGoogleSSO)
}

func (c AuthConfig) Validate(baseURL string) error {
	mode := strings.ToLower(strings.TrimSpace(c.Mode))
	if mode == "" || mode == AuthModeOpen {
		return nil
	}
	if mode != AuthModeGoogleSSO {
		return fmt.Errorf("invalid --auth-mode %q: must be %q or %q", c.Mode, AuthModeOpen, AuthModeGoogleSSO)
	}
	if strings.TrimSpace(c.GoogleClientID) == "" {
		return errors.New("--auth-mode=google-sso requires --google-client-id (or GHOSTBOOK_GOOGLE_CLIENT_ID)")
	}
	if strings.TrimSpace(c.GoogleClientSecret) == "" {
		return errors.New("--auth-mode=google-sso requires --google-client-secret (or GHOSTBOOK_GOOGLE_CLIENT_SECRET)")
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		return fmt.Errorf("--auth-mode=google-sso requires a valid --base-url (got %q)", baseURL)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if scheme != "https" && !(scheme == "http" && (host == "127.0.0.1" || host == "localhost" || host == "::1")) {
		return fmt.Errorf("--auth-mode=google-sso requires --base-url with https:// (or http://127.0.0.1 / http://localhost for local dev); got %q", baseURL)
	}
	return nil
}

type authController struct {
	eng          *engine.BookEngine
	cfg          AuthConfig
	baseURL      string
	secureCookie bool
	secret       []byte
	httpClient   *http.Client
	regLimiter   *authFailureLimiter

	jwksMu        sync.RWMutex
	jwksKeys      map[string]crypto.PublicKey
	jwksFetchedAt time.Time
}

func newAuthController(eng *engine.BookEngine, cfg AuthConfig) *authController {
	baseURL := strings.TrimRight(strings.TrimSpace(eng.BaseURL()), "/")
	if cfg.GoogleAuthURL == "" {
		cfg.GoogleAuthURL = defaultGoogleAuthURL
	}
	if cfg.GoogleTokenURL == "" {
		cfg.GoogleTokenURL = defaultGoogleTokenURL
	}
	if cfg.GoogleJWKSURL == "" {
		cfg.GoogleJWKSURL = defaultGoogleJWKSURL
	}
	normDomains := make([]string, 0, len(cfg.GoogleAllowedDomains))
	for _, d := range cfg.GoogleAllowedDomains {
		cleaned := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(d, "@")))
		if cleaned != "" {
			normDomains = append(normDomains, cleaned)
		}
	}
	cfg.GoogleAllowedDomains = normDomains

	secret := append([]byte(nil), cfg.SessionSecret...)
	if len(secret) < 16 {
		secret = make([]byte, 32)
		_, _ = rand.Read(secret)
	}

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	return &authController{
		eng:          eng,
		cfg:          cfg,
		baseURL:      baseURL,
		secureCookie: strings.HasPrefix(strings.ToLower(baseURL), "https://"),
		secret:       secret,
		httpClient:   client,
		regLimiter:   newAuthFailureLimiter(oauthRegisterLimit, oauthRegisterWindow, oauthRegisterMaxTrack),
		jwksKeys:     make(map[string]crypto.PublicKey),
	}
}

func randomToken(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return base64.RawURLEncoding.EncodeToString(buf)
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func pkceS256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// sanitizeNextPath prevents open redirects by allowing only safe relative paths starting with "/".
func sanitizeNextPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.HasPrefix(s, "/\\") {
		return "/"
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	return s
}

func (a *authController) signPayload(payload []byte) string {
	mac := hmac.New(sha256.New, a.secret)
	_, _ = mac.Write(payload)
	sig := mac.Sum(nil)
	return base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (a *authController) verifyPayload(token string) ([]byte, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return nil, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, false
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, false
	}
	mac := hmac.New(sha256.New, a.secret)
	_, _ = mac.Write(payload)
	expectedSig := mac.Sum(nil)
	if subtle.ConstantTimeCompare(gotSig, expectedSig) != 1 {
		return nil, false
	}
	return payload, true
}

type oidcTxState struct {
	State        string `json:"s"`
	Nonce        string `json:"n"`
	CodeVerifier string `json:"v"`
	Next         string `json:"next"`
	Exp          int64  `json:"exp"`
}

func (a *authController) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/auth/login", a.handleLogin)
	mux.HandleFunc("/auth/google/start", a.handleGoogleStart)
	mux.HandleFunc("/auth/google/callback", a.handleGoogleCallback)
	mux.HandleFunc("/auth/logout", a.handleLogout)

	mux.HandleFunc("/.well-known/oauth-protected-resource", a.handleOAuthProtectedResource)
	mux.HandleFunc("/.well-known/oauth-protected-resource/", a.handleOAuthProtectedResource)
	mux.HandleFunc("/.well-known/oauth-authorization-server", a.handleOAuthAuthorizationServer)
	mux.HandleFunc("/.well-known/oauth-authorization-server/", a.handleOAuthAuthorizationServer)
	mux.HandleFunc("/oauth/register", a.handleOAuthRegister)
	mux.HandleFunc("/oauth/authorize", a.handleOAuthAuthorize)
	mux.HandleFunc("/oauth/token", a.handleOAuthToken)
	mux.HandleFunc("/oauth/revoke", a.handleOAuthRevoke)
}

func (a *authController) isDomainAllowed(email, hd string) bool {
	if len(a.cfg.GoogleAllowedDomains) == 0 {
		return false
	}
	parts := strings.SplitN(strings.ToLower(strings.TrimSpace(email)), "@", 2)
	if len(parts) != 2 || parts[1] == "" {
		return false
	}
	emailDomain := parts[1]
	hdNorm := strings.ToLower(strings.TrimSpace(hd))
	for _, allowed := range a.cfg.GoogleAllowedDomains {
		if emailDomain == allowed {
			if hdNorm != "" && hdNorm != allowed {
				return false
			}
			return true
		}
	}
	return false
}

// resolvePermittedAuthor checks whether the verified Google email is permitted by domain allowlist
// or active co-author record, and returns the resolved *store.Author (or a read-only viewer).
func (a *authController) resolvePermittedAuthor(ctx context.Context, email, displayName, hd string) (*store.Author, bool) {
	emailNorm := strings.ToLower(strings.TrimSpace(email))
	if emailNorm == "" {
		return nil, false
	}
	author, err := a.eng.Store().GetActiveAuthorByEmail(ctx, emailNorm)
	if err == nil && author != nil {
		if a.cfg.GoogleAllowConfiguredAuthors || a.isDomainAllowed(emailNorm, hd) {
			return author, true
		}
		return nil, false
	}
	if a.isDomainAllowed(emailNorm, hd) {
		name := strings.TrimSpace(displayName)
		if name == "" {
			name = emailNorm
		}
		return &store.Author{
			ID:          "viewer:" + emailNorm,
			DisplayName: name,
			GitEmail:    emailNorm,
			RoleBadge:   "Viewer",
			Scopes:      []string{store.ScopeRead},
		}, true
	}
	return nil, false
}

func (a *authController) authenticateSession(ctx context.Context, r *http.Request) (*store.WebSession, *store.Author, bool) {
	c, err := r.Cookie(webSessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return nil, nil, false
	}
	sess, err := a.eng.Store().GetWebSession(ctx, sha256Hex(c.Value))
	if err != nil || sess == nil {
		return nil, nil, false
	}
	author, ok := a.resolvePermittedAuthor(ctx, sess.Email, sess.DisplayName, "")
	if !ok {
		_ = a.eng.Store().RevokeWebSession(ctx, sess.SessionHash)
		return nil, nil, false
	}
	return sess, author, true
}

func (a *authController) authenticateMCPBearer(ctx context.Context, rawToken string) (*store.Author, error) {
	trimmed := strings.TrimSpace(rawToken)
	if trimmed == "" {
		return nil, store.ErrUnauthorized
	}
	tok, err := a.eng.Store().GetOAuthToken(ctx, sha256Hex(trimmed), "access")
	if err == nil && tok != nil {
		author, ok := a.resolvePermittedAuthor(ctx, tok.Email, tok.DisplayName, "")
		if !ok {
			_ = a.eng.Store().RevokeOAuthToken(ctx, tok.TokenHash)
			return nil, store.ErrUnauthorized
		}
		return author, nil
	}
	if a.cfg.AllowBearerTokens {
		return a.eng.Store().Authenticate(ctx, trimmed)
	}
	return nil, store.ErrUnauthorized
}

func (a *authController) wwwAuthenticateHeader() string {
	return fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource"`, a.baseURL)
}

func isPublicSSORoute(path string) bool {
	if path == "/healthz" || path == "/favicon.ico" || path == "/robots.txt" || path == "/api/github-webhook" {
		return true
	}
	for _, prefix := range []string{
		"/auth/",
		"/oauth/",
		"/.well-known/oauth-protected-resource",
		"/.well-known/oauth-authorization-server",
		"/static/",
		"/mcp",
		"/book.v1.BookService/",
	} {
		if path == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

func wantsHTMLResponse(r *http.Request) bool {
	p := strings.ToLower(r.URL.Path)
	for _, ext := range []string{".json", ".md", ".txt", ".xml", ".css", ".js", ".svg", ".png"} {
		if strings.HasSuffix(p, ext) {
			return false
		}
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	return strings.Contains(accept, "text/html") || accept == "" || strings.Contains(accept, "*/*")
}

func (a *authController) webSSOMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isPublicSSORoute(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		_, author, ok := a.authenticateSession(r.Context(), r)
		if !ok {
			w.Header().Set("Cache-Control", "private, no-store")
			if wantsHTMLResponse(r) && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
				nextPath := sanitizeNextPath(r.URL.RequestURI())
				http.Redirect(w, r, "/auth/login?next="+url.QueryEscape(nextPath), http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"authentication_required","message":"Sign in with Google is required."}`))
			return
		}
		ctx := engine.WithAuthor(r.Context(), author)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (a *authController) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	nextPath := sanitizeNextPath(r.URL.Query().Get("next"))
	if _, _, ok := a.authenticateSession(r.Context(), r); ok {
		http.Redirect(w, r, nextPath, http.StatusFound)
		return
	}
	a.renderAuthPage(w, http.StatusOK, false, nextPath)
}

func (a *authController) handleGoogleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	nextPath := sanitizeNextPath(r.URL.Query().Get("next"))
	state := randomToken(24)
	nonce := randomToken(24)
	codeVerifier := randomToken(32)
	tx := oidcTxState{
		State:        state,
		Nonce:        nonce,
		CodeVerifier: codeVerifier,
		Next:         nextPath,
		Exp:          time.Now().UTC().Add(oidcTxTTL).Unix(),
	}
	raw, _ := json.Marshal(tx)
	http.SetCookie(w, &http.Cookie{
		Name:     oidcTxCookieName,
		Value:    a.signPayload(raw),
		Path:     "/",
		HttpOnly: true,
		Secure:   a.secureCookie,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(oidcTxTTL.Seconds()),
	})

	q := url.Values{}
	q.Set("client_id", a.cfg.GoogleClientID)
	q.Set("redirect_uri", a.baseURL+"/auth/google/callback")
	q.Set("response_type", "code")
	q.Set("scope", "openid email profile")
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", pkceS256Challenge(codeVerifier))
	q.Set("code_challenge_method", "S256")
	q.Set("prompt", "select_account")

	w.Header().Set("Cache-Control", "private, no-store")
	http.Redirect(w, r, a.cfg.GoogleAuthURL+"?"+q.Encode(), http.StatusFound)
}

func (a *authController) handleGoogleCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	// Clear transaction cookie immediately.
	http.SetCookie(w, &http.Cookie{
		Name:     oidcTxCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   a.secureCookie,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})

	if errParam := strings.TrimSpace(r.URL.Query().Get("error")); errParam != "" {
		http.Error(w, "Google sign-in was cancelled or denied.", http.StatusUnauthorized)
		return
	}
	txCookie, err := r.Cookie(oidcTxCookieName)
	if err != nil {
		http.Error(w, "missing sign-in state cookie", http.StatusBadRequest)
		return
	}
	payload, ok := a.verifyPayload(txCookie.Value)
	if !ok {
		http.Error(w, "invalid sign-in state signature", http.StatusBadRequest)
		return
	}
	var tx oidcTxState
	if err := json.Unmarshal(payload, &tx); err != nil {
		http.Error(w, "invalid sign-in state payload", http.StatusBadRequest)
		return
	}
	if time.Now().UTC().Unix() > tx.Exp {
		http.Error(w, "sign-in state expired; please try again", http.StatusBadRequest)
		return
	}
	gotState := r.URL.Query().Get("state")
	if subtle.ConstantTimeCompare([]byte(gotState), []byte(tx.State)) != 1 {
		http.Error(w, "state mismatch", http.StatusBadRequest)
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		http.Error(w, "missing authorization code", http.StatusBadRequest)
		return
	}

	idToken, err := a.exchangeGoogleCode(r.Context(), code, tx.CodeVerifier)
	if err != nil {
		http.Error(w, "failed to exchange authorization code", http.StatusBadGateway)
		return
	}
	claims, err := a.verifyGoogleIDToken(r.Context(), idToken, tx.Nonce)
	if err != nil {
		http.Error(w, "invalid Google ID token", http.StatusUnauthorized)
		return
	}

	author, permitted := a.resolvePermittedAuthor(r.Context(), claims.Email, claims.Name, claims.HD)
	if !permitted {
		a.renderAuthPage(w, http.StatusForbidden, true, "/")
		return
	}

	rawSessionID := randomToken(32)
	now := time.Now().UTC()
	sess := store.WebSession{
		SessionHash: sha256Hex(rawSessionID),
		Email:       strings.ToLower(strings.TrimSpace(claims.Email)),
		DisplayName: strings.TrimSpace(claims.Name),
		AuthorID:    author.ID,
		CreatedAt:   now,
		ExpiresAt:   now.Add(webSessionTTL),
	}
	if err := a.eng.Store().CreateWebSession(r.Context(), sess); err != nil {
		http.Error(w, "failed to create session", http.StatusInternalServerError)
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     webSessionCookieName,
		Value:    rawSessionID,
		Path:     "/",
		HttpOnly: true,
		Secure:   a.secureCookie,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(webSessionTTL.Seconds()),
	})
	http.Redirect(w, r, sanitizeNextPath(tx.Next), http.StatusFound)
}

func (a *authController) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if c, err := r.Cookie(webSessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		_ = a.eng.Store().RevokeWebSession(r.Context(), sha256Hex(c.Value))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     webSessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   a.secureCookie,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	w.Header().Set("Cache-Control", "private, no-store")
	http.Redirect(w, r, "/auth/login", http.StatusSeeOther)
}

func (a *authController) exchangeGoogleCode(ctx context.Context, code, codeVerifier string) (string, error) {
	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", a.cfg.GoogleClientID)
	form.Set("client_secret", a.cfg.GoogleClientSecret)
	form.Set("redirect_uri", a.baseURL+"/auth/google/callback")
	form.Set("grant_type", "authorization_code")
	form.Set("code_verifier", codeVerifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.GoogleTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token endpoint status %d", resp.StatusCode)
	}
	var parsed struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || strings.TrimSpace(parsed.IDToken) == "" {
		return "", errors.New("missing id_token in token response")
	}
	return parsed.IDToken, nil
}

type googleIDClaims struct {
	Iss           string `json:"iss"`
	Aud           string `json:"aud"`
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	HD            string `json:"hd"`
	Nonce         string `json:"nonce"`
	Exp           int64  `json:"exp"`
	Iat           int64  `json:"iat"`
}

func (a *authController) verifyGoogleIDToken(ctx context.Context, rawJWT, expectedNonce string) (*googleIDClaims, error) {
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed JWT")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, err
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return nil, err
	}
	if hdr.Alg != "RS256" && hdr.Alg != "ES256" {
		return nil, fmt.Errorf("unsupported JWT alg %q", hdr.Alg)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, err
	}
	pubKey, err := a.lookupJWK(ctx, hdr.Kid)
	if err != nil {
		return nil, err
	}
	signingInput := parts[0] + "." + parts[1]
	digest := sha256.Sum256([]byte(signingInput))

	switch hdr.Alg {
	case "RS256":
		rsaKey, ok := pubKey.(*rsa.PublicKey)
		if !ok {
			return nil, errors.New("JWK is not RSA public key")
		}
		if err := rsa.VerifyPKCS1v15(rsaKey, crypto.SHA256, digest[:], sig); err != nil {
			return nil, fmt.Errorf("invalid RS256 signature: %w", err)
		}
	case "ES256":
		ecKey, ok := pubKey.(*ecdsa.PublicKey)
		if !ok || len(sig) != 64 {
			return nil, errors.New("invalid ES256 key or signature length")
		}
		rInt := new(big.Int).SetBytes(sig[:32])
		sInt := new(big.Int).SetBytes(sig[32:])
		if !ecdsa.Verify(ecKey, digest[:], rInt, sInt) {
			return nil, errors.New("invalid ES256 signature")
		}
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var claims googleIDClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, err
	}
	if a.cfg.GoogleIssuer != "" {
		if claims.Iss != a.cfg.GoogleIssuer {
			return nil, fmt.Errorf("unexpected issuer %q", claims.Iss)
		}
	} else if claims.Iss != "https://accounts.google.com" && claims.Iss != "accounts.google.com" {
		return nil, fmt.Errorf("unexpected issuer %q", claims.Iss)
	}
	if claims.Aud != a.cfg.GoogleClientID {
		return nil, errors.New("audience mismatch")
	}
	now := time.Now().UTC().Unix()
	if claims.Exp+30 < now {
		return nil, errors.New("ID token expired")
	}
	if claims.Iat > now+300 {
		return nil, errors.New("ID token issued in future")
	}
	if subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(expectedNonce)) != 1 {
		return nil, errors.New("nonce mismatch")
	}
	if !claims.EmailVerified || strings.TrimSpace(claims.Email) == "" {
		return nil, errors.New("email not verified")
	}
	return &claims, nil
}

func (a *authController) lookupJWK(ctx context.Context, kid string) (crypto.PublicKey, error) {
	a.jwksMu.RLock()
	fresh := time.Since(a.jwksFetchedAt) < jwksCacheTTL
	key, ok := a.jwksKeys[kid]
	a.jwksMu.RUnlock()
	if ok && fresh {
		return key, nil
	}
	if err := a.refreshJWKS(ctx); err != nil {
		return nil, err
	}
	a.jwksMu.RLock()
	key, ok = a.jwksKeys[kid]
	a.jwksMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("JWK kid %q not found", kid)
	}
	return key, nil
}

func (a *authController) refreshJWKS(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.cfg.GoogleJWKSURL, nil)
	if err != nil {
		return err
	}
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("JWKS endpoint status %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var parsed struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
			Crv string `json:"crv"`
			X   string `json:"x"`
			Y   string `json:"y"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return err
	}
	nextKeys := make(map[string]crypto.PublicKey, len(parsed.Keys))
	for _, k := range parsed.Keys {
		switch k.Kty {
		case "RSA":
			nBytes, err1 := base64.RawURLEncoding.DecodeString(k.N)
			eBytes, err2 := base64.RawURLEncoding.DecodeString(k.E)
			if err1 != nil || err2 != nil {
				continue
			}
			eVal := 0
			for _, b := range eBytes {
				eVal = (eVal << 8) | int(b)
			}
			nextKeys[k.Kid] = &rsa.PublicKey{
				N: new(big.Int).SetBytes(nBytes),
				E: eVal,
			}
		case "EC":
			if k.Crv != "P-256" {
				continue
			}
			xBytes, err1 := base64.RawURLEncoding.DecodeString(k.X)
			yBytes, err2 := base64.RawURLEncoding.DecodeString(k.Y)
			if err1 != nil || err2 != nil {
				continue
			}
			nextKeys[k.Kid] = &ecdsa.PublicKey{
				Curve: elliptic.P256(),
				X:     new(big.Int).SetBytes(xBytes),
				Y:     new(big.Int).SetBytes(yBytes),
			}
		}
	}
	a.jwksMu.Lock()
	a.jwksKeys = nextKeys
	a.jwksFetchedAt = time.Now().UTC()
	a.jwksMu.Unlock()
	return nil
}

func (a *authController) renderAuthPage(w http.ResponseWriter, statusCode int, forbidden bool, nextPath string) {
	bookTitle := strings.TrimSpace(a.eng.BookTitle())
	if bookTitle == "" {
		bookTitle = "GhostBook"
	}
	bookLang := ""
	if snap := a.eng.CurrentSnapshot(); snap != nil {
		bookLang = snap.DisplayLanguage()
	}
	isKO := strings.HasPrefix(strings.ToLower(strings.TrimSpace(bookLang)), "ko")

	heading := "Sign in to continue"
	subtitle := "This private book requires an authorized Google account."
	cta := "Sign in with Google"
	if isKO {
		heading = "로그인이 필요합니다"
		subtitle = "이 비공개 서적은 승인된 Google 계정으로만 열람할 수 있습니다."
		cta = "Google 계정으로 로그인"
	}
	if forbidden {
		if isKO {
			heading = "접근 권한이 없습니다"
			subtitle = "로그인한 Google 계정은 이 서적에 접근할 수 있는 권한이 없습니다. 다른 계정으로 다시 시도하거나 관리자에게 문의하세요."
			cta = "다른 Google 계정으로 로그인"
		} else {
			heading = "Access denied"
			subtitle = "Your Google account is not authorized to access this private book. Try a different account or contact the book administrator."
			cta = "Try another Google account"
		}
	}

	startHref := "/auth/google/start?next=" + url.QueryEscape(sanitizeNextPath(nextPath))
	langAttr := "en"
	if isKO {
		langAttr = "ko"
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; form-action 'self'; frame-ancestors 'none'; base-uri 'self'")
	w.WriteHeader(statusCode)

	page := fmt.Sprintf(`<!doctype html>
<html lang="%s">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>%s — %s</title>
<style>
:root{color-scheme:light dark;--bg:#faf9f6;--card:#ffffff;--ink:#1c1917;--muted:#57534e;--border:#e7e5e4;--accent:#1c1917;--accent-ink:#ffffff;--danger:#991b1b}
@media (prefers-color-scheme:dark){:root{--bg:#121110;--card:#1c1b19;--ink:#f5f5f4;--muted:#a8a29e;--border:#292524;--accent:#f5f5f4;--accent-ink:#121110;--danger:#fca5a5}}
*{box-sizing:border-box}
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;padding:24px;background:var(--bg);color:var(--ink);font-family:Georgia,"Times New Roman",serif;line-height:1.6}
.card{width:100%%;max-width:440px;background:var(--card);border:1px solid var(--border);border-radius:12px;padding:36px 32px;box-shadow:0 8px 30px rgba(0,0,0,.06)}
.eyebrow{font-family:ui-sans-serif,system-ui,-apple-system,sans-serif;font-size:12px;letter-spacing:.08em;text-transform:uppercase;color:var(--muted);margin:0 0 10px}
h1{margin:0 0 12px;font-size:26px;font-weight:600;line-height:1.25}
p{margin:0 0 24px;font-size:15px;color:var(--muted);font-family:ui-sans-serif,system-ui,-apple-system,sans-serif}
.btn{display:inline-flex;align-items:center;justify-content:center;gap:10px;width:100%%;padding:12px 18px;border-radius:8px;background:var(--accent);color:var(--accent-ink);text-decoration:none;font-family:ui-sans-serif,system-ui,-apple-system,sans-serif;font-size:15px;font-weight:600;transition:opacity .15s ease}
.btn:hover{opacity:.88}
.danger{color:var(--danger)}
</style>
</head>
<body>
<main class="card">
<p class="eyebrow">%s</p>
<h1%s>%s</h1>
<p>%s</p>
<a class="btn" href="%s">%s</a>
</main>
</body>
</html>`,
		langAttr,
		html.EscapeString(heading),
		html.EscapeString(bookTitle),
		html.EscapeString(bookTitle),
		func() string {
			if forbidden {
				return ` class="danger"`
			}
			return ""
		}(),
		html.EscapeString(heading),
		html.EscapeString(subtitle),
		html.EscapeString(startHref),
		html.EscapeString(cta),
	)
	_, _ = w.Write([]byte(page))
}
