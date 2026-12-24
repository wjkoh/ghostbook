package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/store"
)

const (
	oauthClientTTL       = 30 * 24 * time.Hour
	oauthCodeTTL         = 5 * time.Minute
	oauthAccessTokenTTL  = 1 * time.Hour
	oauthRefreshTokenTTL = 30 * 24 * time.Hour
	oauthCSRFTTL         = 10 * time.Minute
)

var allGhostBookScopes = []string{
	store.ScopeRead,
	store.ScopeWriteChapters,
	store.ScopeWriteOntology,
}

func (am *authManager) registerOAuthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", am.handleOAuthProtectedResource)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", am.handleOAuthProtectedResource)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", am.handleOAuthAuthServerMetadata)
	mux.HandleFunc("POST /oauth/register", am.handleOAuthRegister)
	mux.HandleFunc("GET /oauth/authorize", am.handleOAuthAuthorizeGet)
	mux.HandleFunc("POST /oauth/authorize", am.handleOAuthAuthorizePost)
	mux.HandleFunc("POST /oauth/token", am.handleOAuthToken)
}

func (am *authManager) handleOAuthProtectedResource(w http.ResponseWriter, r *http.Request) {
	writeOAuthJSON(w, http.StatusOK, map[string]any{
		"resource":                 am.baseURL + "/mcp",
		"authorization_servers":    []string{am.baseURL},
		"scopes_supported":         allGhostBookScopes,
		"bearer_methods_supported": []string{"header"},
	})
}

func (am *authManager) handleOAuthAuthServerMetadata(w http.ResponseWriter, r *http.Request) {
	writeOAuthJSON(w, http.StatusOK, map[string]any{
		"issuer":                                am.baseURL,
		"authorization_endpoint":                am.baseURL + "/oauth/authorize",
		"token_endpoint":                        am.baseURL + "/oauth/token",
		"registration_endpoint":                 am.baseURL + "/oauth/register",
		"scopes_supported":                      allGhostBookScopes,
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
	})
}

func (am *authManager) handleOAuthRegister(w http.ResponseWriter, r *http.Request) {
	clientKey := clientRateLimitKey(r)
	if limited, _ := am.dcrLimiter.isLimited(clientKey); limited {
		writeOAuthError(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many client registration requests")
		return
	}
	am.dcrLimiter.recordFailure(clientKey)

	body, err := io.ReadAll(io.LimitReader(r.Body, 32*1024))
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "failed to read request body")
		return
	}
	var req struct {
		ClientName              string   `json:"client_name"`
		RedirectURIs            []string `json:"redirect_uris"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "malformed JSON")
		return
	}
	if req.TokenEndpointAuthMethod != "" && req.TokenEndpointAuthMethod != "none" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "only public PKCE clients (token_endpoint_auth_method=none) are supported")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 10 {
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris must contain 1 to 10 URIs")
		return
	}
	for _, rawURI := range req.RedirectURIs {
		if err := validateOAuthRedirectURI(rawURI); err != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", err.Error())
			return
		}
	}
	clientName := strings.TrimSpace(req.ClientName)
	if len(clientName) > 120 {
		clientName = clientName[:120]
	}
	if clientName == "" {
		clientName = "MCP Client"
	}
	clientID, err := randomURLToken(24)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to generate client_id")
		return
	}
	now := time.Now().UTC()
	rec := store.OAuthClient{
		ClientID:     "gb_" + clientID,
		ClientName:   clientName,
		RedirectURIs: req.RedirectURIs,
		CreatedAt:    now,
		ExpiresAt:    now.Add(oauthClientTTL),
	}
	if err := am.eng.Store().RegisterOAuthClient(r.Context(), rec); err != nil {
		if errors.Is(err, store.ErrOAuthClientLimit) {
			writeOAuthError(w, http.StatusTooManyRequests, "temporarily_unavailable", "client registration capacity reached")
			return
		}
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to persist client")
		return
	}
	writeOAuthJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  rec.ClientID,
		"client_name":                rec.ClientName,
		"redirect_uris":              rec.RedirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
		"client_id_issued_at":        rec.CreatedAt.Unix(),
	})
}

func validateOAuthRedirectURI(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return errors.New("redirect_uri is empty or too long")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Fragment != "" {
		return errors.New("redirect_uri must be a valid absolute URI without fragment")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return nil
		}
		return errors.New("http redirect_uri is only permitted for loopback hosts")
	default:
		return errors.New("redirect_uri must use https or loopback http")
	}
}

type oauthConsentParams struct {
	ClientID      string
	ClientName    string
	RedirectURI   string
	CodeChallenge string
	State         string
	Scope         string
}

type oauthCSRFPayload struct {
	SessionHash   string `json:"sh"`
	ClientID      string `json:"cid"`
	RedirectURI   string `json:"ru"`
	CodeChallenge string `json:"cc"`
	State         string `json:"st"`
	Scope         string `json:"sc"`
	Nonce         string `json:"n"`
	Exp           int64  `json:"exp"`
}

func (am *authManager) validateAuthorizeParams(ctx context.Context, q url.Values) (oauthConsentParams, error) {
	clientID := strings.TrimSpace(q.Get("client_id"))
	redirectURI := strings.TrimSpace(q.Get("redirect_uri"))
	responseType := strings.TrimSpace(q.Get("response_type"))
	codeChallenge := strings.TrimSpace(q.Get("code_challenge"))
	challengeMethod := strings.TrimSpace(q.Get("code_challenge_method"))
	state := q.Get("state")
	scope := strings.TrimSpace(q.Get("scope"))

	if clientID == "" || redirectURI == "" {
		return oauthConsentParams{}, errors.New("missing client_id or redirect_uri")
	}
	client, err := am.eng.Store().GetOAuthClient(ctx, clientID)
	if err != nil {
		return oauthConsentParams{}, errors.New("unknown or expired client_id")
	}
	matchedURI := false
	for _, allowed := range client.RedirectURIs {
		if allowed == redirectURI {
			matchedURI = true
			break
		}
	}
	if !matchedURI {
		return oauthConsentParams{}, errors.New("redirect_uri is not registered for client_id")
	}
	if responseType != "code" {
		return oauthConsentParams{}, errors.New("response_type must be code")
	}
	if codeChallenge == "" || challengeMethod != "S256" {
		return oauthConsentParams{}, errors.New("PKCE code_challenge with S256 is required")
	}
	return oauthConsentParams{
		ClientID:      client.ClientID,
		ClientName:    client.ClientName,
		RedirectURI:   redirectURI,
		CodeChallenge: codeChallenge,
		State:         state,
		Scope:         scope,
	}, nil
}

func (am *authManager) handleOAuthAuthorizeGet(w http.ResponseWriter, r *http.Request) {
	params, err := am.validateAuthorizeParams(r.Context(), r.URL.Query())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	author, sess, err := am.authenticateSession(r.Context(), r)
	if err != nil {
		nextPath := sanitizeNextPath(r.URL.RequestURI())
		http.Redirect(w, r, "/auth/google/start?next="+url.QueryEscape(nextPath), http.StatusFound)
		return
	}
	grantedScopes, err := resolveGrantedScopes(params.Scope, effectiveAuthorScopes(author))
	if err != nil {
		redirectOAuthError(w, r, params.RedirectURI, params.State, "invalid_scope", err.Error())
		return
	}
	params.Scope = strings.Join(grantedScopes, " ")

	nonce, err := randomURLToken(16)
	if err != nil {
		http.Error(w, "failed to initialize consent", http.StatusInternalServerError)
		return
	}
	csrfToken, err := am.signJSON(oauthCSRFPayload{
		SessionHash:   sess.TokenHash,
		ClientID:      params.ClientID,
		RedirectURI:   params.RedirectURI,
		CodeChallenge: params.CodeChallenge,
		State:         params.State,
		Scope:         params.Scope,
		Nonce:         nonce,
		Exp:           time.Now().UTC().Add(oauthCSRFTTL).Unix(),
	})
	if err != nil {
		http.Error(w, "failed to initialize consent", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     oauthCSRFCookieName,
		Value:    csrfToken,
		Path:     "/oauth/authorize",
		HttpOnly: true,
		Secure:   am.secureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(oauthCSRFTTL.Seconds()),
	})
	am.renderOAuthConsentPage(w, author, params, grantedScopes, csrfToken)
}

func (am *authManager) handleOAuthAuthorizePost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form submission", http.StatusBadRequest)
		return
	}
	author, sess, err := am.authenticateSession(r.Context(), r)
	if err != nil {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	csrfCookie, err := r.Cookie(oauthCSRFCookieName)
	if err != nil || csrfCookie.Value == "" {
		http.Error(w, "missing consent CSRF cookie", http.StatusForbidden)
		return
	}
	// Clear CSRF cookie immediately (one-time use).
	http.SetCookie(w, &http.Cookie{
		Name:     oauthCSRFCookieName,
		Value:    "",
		Path:     "/oauth/authorize",
		HttpOnly: true,
		Secure:   am.secureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	formCSRF := r.FormValue("csrf_token")
	if subtle.ConstantTimeCompare([]byte(csrfCookie.Value), []byte(formCSRF)) != 1 {
		http.Error(w, "invalid consent CSRF token", http.StatusForbidden)
		return
	}
	var payload oauthCSRFPayload
	if err := am.verifySignedJSON(formCSRF, &payload); err != nil || time.Now().UTC().Unix() > payload.Exp {
		http.Error(w, "expired or invalid consent token", http.StatusForbidden)
		return
	}
	if subtle.ConstantTimeCompare([]byte(payload.SessionHash), []byte(sess.TokenHash)) != 1 {
		http.Error(w, "session mismatch", http.StatusForbidden)
		return
	}
	if r.FormValue("decision") != "approve" {
		redirectOAuthError(w, r, payload.RedirectURI, payload.State, "access_denied", "user denied authorization")
		return
	}
	grantedScopes, err := resolveGrantedScopes(payload.Scope, effectiveAuthorScopes(author))
	if err != nil {
		redirectOAuthError(w, r, payload.RedirectURI, payload.State, "invalid_scope", err.Error())
		return
	}

	rawCode, err := randomURLToken(32)
	if err != nil {
		http.Error(w, "failed to mint authorization code", http.StatusInternalServerError)
		return
	}
	if err := am.eng.Store().CreateOAuthCode(r.Context(), store.OAuthCode{
		CodeHash:      sha256Hex(rawCode),
		ClientID:      payload.ClientID,
		RedirectURI:   payload.RedirectURI,
		Email:         sess.Email,
		DisplayName:   sess.DisplayName,
		HD:            sess.HD,
		Scope:         strings.Join(grantedScopes, " "),
		CodeChallenge: payload.CodeChallenge,
		ExpiresAt:     time.Now().UTC().Add(oauthCodeTTL),
	}); err != nil {
		http.Error(w, "failed to store authorization code", http.StatusInternalServerError)
		return
	}
	u, err := url.Parse(payload.RedirectURI)
	if err != nil {
		http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
		return
	}
	q := u.Query()
	q.Set("code", rawCode)
	if payload.State != "" {
		q.Set("state", payload.State)
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (am *authManager) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "malformed form body")
		return
	}
	grantType := strings.TrimSpace(r.FormValue("grant_type"))
	clientID := strings.TrimSpace(r.FormValue("client_id"))
	if clientID == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client", "client_id is required")
		return
	}
	switch grantType {
	case "authorization_code":
		am.handleAuthCodeGrant(w, r, clientID)
	case "refresh_token":
		am.handleRefreshTokenGrant(w, r, clientID)
	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "supported grant_types: authorization_code, refresh_token")
	}
}

func (am *authManager) handleAuthCodeGrant(w http.ResponseWriter, r *http.Request, clientID string) {
	rawCode := strings.TrimSpace(r.FormValue("code"))
	redirectURI := strings.TrimSpace(r.FormValue("redirect_uri"))
	codeVerifier := strings.TrimSpace(r.FormValue("code_verifier"))
	if rawCode == "" || redirectURI == "" || codeVerifier == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "code, redirect_uri, and code_verifier are required")
		return
	}
	codeRec, err := am.eng.Store().ConsumeOAuthCode(r.Context(), sha256Hex(rawCode))
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid, expired, or already used authorization code")
		return
	}
	if codeRec.ClientID != clientID || codeRec.RedirectURI != redirectURI {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "client_id or redirect_uri mismatch")
		return
	}
	if subtle.ConstantTimeCompare([]byte(pkceS256(codeVerifier)), []byte(codeRec.CodeChallenge)) != 1 {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "PKCE code_verifier mismatch")
		return
	}
	author, err := am.resolveAuthorizedIdentity(r.Context(), codeRec.Email, codeRec.DisplayName, codeRec.HD)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "user is no longer authorized")
		return
	}
	scopes, err := resolveGrantedScopes(codeRec.Scope, effectiveAuthorScopes(author))
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	}
	am.mintAndWriteTokenPair(w, r, clientID, codeRec.Email, codeRec.DisplayName, codeRec.HD, strings.Join(scopes, " "))
}

func (am *authManager) handleRefreshTokenGrant(w http.ResponseWriter, r *http.Request, clientID string) {
	rawRefresh := strings.TrimSpace(r.FormValue("refresh_token"))
	if rawRefresh == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "refresh_token is required")
		return
	}
	tok, err := am.eng.Store().ConsumeOAuthRefreshToken(r.Context(), sha256Hex(rawRefresh))
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid, expired, or revoked refresh_token")
		return
	}
	if tok.ClientID != clientID {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "client_id mismatch")
		return
	}
	// Fail closed: re-verify authorization with persisted hd claim before issuing rotated tokens.
	author, err := am.resolveAuthorizedIdentity(r.Context(), tok.Email, tok.DisplayName, tok.HD)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "user is no longer authorized")
		return
	}
	scopes, err := resolveGrantedScopes(tok.Scope, effectiveAuthorScopes(author))
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	}
	am.mintAndWriteTokenPair(w, r, clientID, tok.Email, tok.DisplayName, tok.HD, strings.Join(scopes, " "))
}

func (am *authManager) mintAndWriteTokenPair(w http.ResponseWriter, r *http.Request, clientID, email, displayName, hd, scope string) {
	rawAccess, err := randomURLToken(32)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to generate access token")
		return
	}
	rawRefresh, err := randomURLToken(32)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to generate refresh token")
		return
	}
	now := time.Now().UTC()
	accessRec := store.OAuthToken{
		TokenHash:   sha256Hex(rawAccess),
		TokenKind:   "access",
		ClientID:    clientID,
		Email:       email,
		DisplayName: displayName,
		HD:          hd,
		Scope:       scope,
		ExpiresAt:   now.Add(oauthAccessTokenTTL),
		CreatedAt:   now,
	}
	refreshRec := store.OAuthToken{
		TokenHash:   sha256Hex(rawRefresh),
		TokenKind:   "refresh",
		ClientID:    clientID,
		Email:       email,
		DisplayName: displayName,
		HD:          hd,
		Scope:       scope,
		ExpiresAt:   now.Add(oauthRefreshTokenTTL),
		CreatedAt:   now,
	}
	if err := am.eng.Store().IssueOAuthTokenPair(r.Context(), accessRec, refreshRec); err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to persist tokens")
		return
	}
	writeOAuthJSON(w, http.StatusOK, map[string]any{
		"access_token":  rawAccess,
		"token_type":    "Bearer",
		"expires_in":    int(oauthAccessTokenTTL.Seconds()),
		"refresh_token": rawRefresh,
		"scope":         scope,
	})
}

// authenticateMCPBearer authenticates /mcp and /book.v1.BookService/* in google-sso mode.
// It checks OAuth 2.1 access tokens first (re-validating authorization with persisted hd and
// intersecting tok.Scope with the author's effective scopes), then optionally falls back to
// static Authorization: Bearer co-author tokens when --allow-bearer-tokens=true.
func (am *authManager) authenticateMCPBearer(ctx context.Context, rawToken string) (store.Author, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return store.Author{}, store.ErrUnauthorized
	}
	tok, err := am.eng.Store().GetActiveOAuthAccessToken(ctx, sha256Hex(rawToken))
	if err == nil {
		author, authErr := am.resolveAuthorizedIdentity(ctx, tok.Email, tok.DisplayName, tok.HD)
		if authErr != nil {
			return store.Author{}, store.ErrUnauthorized
		}
		scopes, scopeErr := resolveGrantedScopes(tok.Scope, effectiveAuthorScopes(author))
		if scopeErr != nil || len(scopes) == 0 {
			return store.Author{}, store.ErrUnauthorized
		}
		author.Scopes = scopes
		return author, nil
	}
	if am.cfg.AllowBearerTokens {
		a, authErr := am.eng.Store().Authenticate(ctx, rawToken)
		if authErr != nil {
			return store.Author{}, authErr
		}
		return *a, nil
	}
	return store.Author{}, store.ErrUnauthorized
}

func (am *authManager) wwwAuthenticateHeader() string {
	return fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource"`, am.baseURL)
}

func (am *authManager) mcpAuthMiddleware(limiter *authFailureLimiter, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := withUserAgent(r.Context(), r.Header.Get("User-Agent"))
		clientKey := clientRateLimitKey(r)
		if limited, retryAfter := limiter.isLimited(clientKey); limited {
			writeTooManyRequests(w, retryAfter)
			return
		}
		rawToken := extractTokenFromRequest(r)
		if rawToken == "" {
			limiter.recordFailure(clientKey)
			w.Header().Set("WWW-Authenticate", am.wwwAuthenticateHeader())
			writeUnauthorized(w, "missing bearer token")
			return
		}
		author, err := am.authenticateMCPBearer(ctx, rawToken)
		if err != nil {
			limiter.recordFailure(clientKey)
			w.Header().Set("WWW-Authenticate", am.wwwAuthenticateHeader())
			writeUnauthorized(w, "invalid, expired, or unauthorized bearer token")
			return
		}
		ctx = engine.WithAuthor(ctx, &author)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func effectiveAuthorScopes(a store.Author) []string {
	if len(a.Scopes) == 0 {
		return append([]string(nil), allGhostBookScopes...)
	}
	return append([]string(nil), a.Scopes...)
}

func resolveGrantedScopes(requested string, allowed []string) ([]string, error) {
	allowedSet := make(map[string]bool, len(allowed))
	for _, s := range allowed {
		allowedSet[s] = true
	}
	requested = strings.TrimSpace(requested)
	if requested == "" {
		if len(allowed) == 0 {
			return nil, errors.New("no permitted scopes")
		}
		return allowed, nil
	}
	var out []string
	seen := make(map[string]bool)
	for _, s := range strings.Fields(requested) {
		if seen[s] {
			continue
		}
		if allowedSet[s] {
			out = append(out, s)
			seen[s] = true
		}
	}
	if len(out) == 0 {
		return nil, errors.New("requested scope is not permitted for this account")
	}
	return out, nil
}

func (am *authManager) renderOAuthConsentPage(w http.ResponseWriter, author store.Author, params oauthConsentParams, scopes []string, csrfToken string) {
	bookTitle := am.eng.BookTitle()
	if strings.TrimSpace(bookTitle) == "" {
		bookTitle = "GhostBook"
	}
	var scopeItems strings.Builder
	for _, s := range scopes {
		scopeItems.WriteString("<li><code>")
		scopeItems.WriteString(html.EscapeString(s))
		scopeItems.WriteString("</code></li>")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Authorize %s — %s</title>
<style>
:root{--bg:#faf8f5;--card:#ffffff;--ink:#1c1b19;--muted:#6b665e;--border:#e7e2d9;--accent:#1c1b19;--accent-ink:#ffffff;--code-bg:#f3efe8}
@media (prefers-color-scheme: dark){:root{--bg:#141311;--card:#1d1b18;--ink:#f2eee8;--muted:#a39d93;--border:#302d28;--accent:#f2eee8;--accent-ink:#141311;--code-bg:#272420}}
*{box-sizing:border-box}
body{margin:0;padding:24px;min-height:100vh;display:flex;align-items:center;justify-content:center;background:var(--bg);color:var(--ink);font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;line-height:1.6}
main{width:100%%;max-width:480px;padding:32px;background:var(--card);border:1px solid var(--border);border-radius:12px}
.eyebrow{margin:0 0 8px;font-size:12px;letter-spacing:.08em;text-transform:uppercase;color:var(--muted)}
h1{margin:0 0 12px;font-size:22px;font-weight:600;line-height:1.3}
p{margin:0 0 16px;font-size:14px;color:var(--muted)}
dl{margin:0 0 20px;padding:14px 16px;background:var(--code-bg);border-radius:8px;font-size:13px}
dt{font-weight:600;color:var(--muted);margin-top:8px}
dt:first-child{margin-top:0}
dd{margin:2px 0 0;word-break:break-all}
ul{margin:6px 0 0;padding-left:18px}
.actions{display:flex;gap:12px;margin-top:24px}
button{flex:1;padding:11px 16px;border-radius:8px;font-size:15px;font-weight:600;cursor:pointer;border:1px solid var(--border)}
button.approve{background:var(--accent);color:var(--accent-ink);border-color:var(--accent)}
button.deny{background:transparent;color:var(--ink)}
</style>
</head>
<body>
<main>
<p class="eyebrow">%s</p>
<h1>Authorize %s</h1>
<p>Signed in as <strong>%s</strong>. Review the client details below before granting MCP access.</p>
<dl>
<dt>Client</dt>
<dd>%s</dd>
<dt>Redirect URI</dt>
<dd><code>%s</code></dd>
<dt>Permissions</dt>
<dd><ul>%s</ul></dd>
</dl>
<form method="POST" action="/oauth/authorize">
<input type="hidden" name="csrf_token" value="%s">
<div class="actions">
<button type="submit" name="decision" value="deny" class="deny">Deny</button>
<button type="submit" name="decision" value="approve" class="approve">Approve</button>
</div>
</form>
</main>
</body>
</html>`,
		html.EscapeString(params.ClientName),
		html.EscapeString(bookTitle),
		html.EscapeString(bookTitle),
		html.EscapeString(params.ClientName),
		html.EscapeString(author.GitEmail),
		html.EscapeString(params.ClientName),
		html.EscapeString(params.RedirectURI),
		scopeItems.String(),
		html.EscapeString(csrfToken),
	)
}

func writeOAuthJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOAuthError(w http.ResponseWriter, status int, code, desc string) {
	writeOAuthJSON(w, status, map[string]string{
		"error":             code,
		"error_description": desc,
	})
}

func redirectOAuthError(w http.ResponseWriter, r *http.Request, redirectURI, state, code, desc string) {
	u, err := url.Parse(redirectURI)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, code, desc)
		return
	}
	q := u.Query()
	q.Set("error", code)
	if desc != "" {
		q.Set("error_description", desc)
	}
	if state != "" {
		q.Set("state", state)
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}
