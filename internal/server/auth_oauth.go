package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wjkoh/ghostbook/internal/store"
)

const (
	oauthClientTTL       = 30 * 24 * time.Hour
	oauthAuthCodeTTL     = 10 * time.Minute
	oauthAccessTokenTTL  = 1 * time.Hour
	oauthRefreshTokenTTL = 30 * 24 * time.Hour
	oauthCSRFTTL         = 15 * time.Minute
	defaultOAuthScope    = "read write_chapters write_ontology"
)

var supportedOAuthScopes = []string{
	store.ScopeRead,
	store.ScopeWriteChapters,
	store.ScopeWriteOntology,
}

func (a *authManager) registerAuthRoutes(mux *http.ServeMux) {
	if a == nil {
		return
	}
	mux.HandleFunc("/auth/login", a.handleLoginPage)
	mux.HandleFunc("/auth/google/start", a.handleGoogleStart)
	mux.HandleFunc("/auth/google/callback", a.handleGoogleCallback)
	mux.HandleFunc("/auth/logout", a.handleLogout)

	mux.HandleFunc("/.well-known/oauth-protected-resource", a.handleOAuthProtectedResource)
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", a.handleOAuthProtectedResource)
	mux.HandleFunc("/.well-known/oauth-authorization-server", a.handleOAuthAuthorizationServer)
	mux.HandleFunc("/oauth/register", a.handleOAuthRegister)
	mux.HandleFunc("/oauth/authorize", a.handleOAuthAuthorize)
	mux.HandleFunc("/oauth/token", a.handleOAuthToken)
}

func (a *authManager) handleOAuthProtectedResource(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeOAuthJSON(w, http.StatusOK, map[string]any{
		"resource":                 a.baseURL + "/mcp",
		"authorization_servers":    []string{a.baseURL},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         supportedOAuthScopes,
	})
}

func (a *authManager) handleOAuthAuthorizationServer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeOAuthJSON(w, http.StatusOK, map[string]any{
		"issuer":                                a.baseURL,
		"authorization_endpoint":                a.baseURL + "/oauth/authorize",
		"token_endpoint":                        a.baseURL + "/oauth/token",
		"registration_endpoint":                 a.baseURL + "/oauth/register",
		"code_challenge_methods_supported":      []string{"S256"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"response_types_supported":              []string{"code"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported":                      supportedOAuthScopes,
	})
}

func validateOAuthRedirectURI(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Fragment != "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if scheme == "https" {
		return true
	}
	return scheme == "http" && (host == "127.0.0.1" || host == "localhost" || host == "::1")
}

func normalizeOAuthScope(raw string) string {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(raw)))
	if len(fields) == 0 {
		return defaultOAuthScope
	}
	valid := map[string]bool{
		store.ScopeRead:          true,
		store.ScopeWriteChapters: true,
		store.ScopeWriteOntology: true,
	}
	seen := make(map[string]bool, len(fields))
	var out []string
	for _, f := range fields {
		if valid[f] && !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		return store.ScopeRead
	}
	return strings.Join(out, " ")
}

func (a *authManager) handleOAuthRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	clientKey := clientRateLimitKey(r)
	if limited, retryAfter := a.dcrLimiter.isLimited(clientKey); limited {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", retryAfter))
		writeOAuthError(w, http.StatusTooManyRequests, "invalid_client_metadata", "rate limit exceeded")
		return
	}
	a.dcrLimiter.recordFailure(clientKey)

	var req struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "invalid JSON body")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 10 {
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", "1 to 10 redirect_uris are required")
		return
	}
	cleanURIs := make([]string, 0, len(req.RedirectURIs))
	for _, rawURI := range req.RedirectURIs {
		trimmed := strings.TrimSpace(rawURI)
		if !validateOAuthRedirectURI(trimmed) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uri must be https:// or loopback http:// without fragment")
			return
		}
		cleanURIs = append(cleanURIs, trimmed)
	}
	clientName := strings.TrimSpace(req.ClientName)
	if len(clientName) > 120 {
		clientName = clientName[:120]
	}
	clientID, err := generateRandomToken(24)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	clientID = "gb_" + clientID
	now := time.Now()
	err = a.eng.Store().CreateOAuthClient(r.Context(), store.OAuthClient{
		ClientID:     clientID,
		ClientName:   clientName,
		RedirectURIs: cleanURIs,
		ExpiresAt:    now.Add(oauthClientTTL),
	})
	if errors.Is(err, store.ErrOAuthClientLimitReached) {
		writeOAuthError(w, http.StatusTooManyRequests, "invalid_client_metadata", "client registration capacity reached")
		return
	}
	if err != nil {
		slog.Error("oauth_dcr_create_failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	writeOAuthJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  clientID,
		"client_name":                clientName,
		"redirect_uris":              cleanURIs,
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"client_id_issued_at":        now.Unix(),
	})
}

type oauthAuthorizeParams struct {
	ClientID            string
	RedirectURI         string
	ResponseType        string
	CodeChallenge       string
	CodeChallengeMethod string
	State               string
	Scope               string
}

func (a *authManager) validateAuthorizeParams(ctx context.Context, p oauthAuthorizeParams) (*store.OAuthClient, string) {
	if p.ResponseType != "code" {
		return nil, "unsupported response_type"
	}
	if p.CodeChallengeMethod != "S256" || len(strings.TrimSpace(p.CodeChallenge)) < 32 {
		return nil, "PKCE S256 code_challenge is required"
	}
	client, err := a.eng.Store().GetOAuthClient(ctx, p.ClientID)
	if err != nil || client == nil {
		return nil, "unknown or expired client_id"
	}
	matchedURI := false
	for _, allowed := range client.RedirectURIs {
		if allowed == p.RedirectURI {
			matchedURI = true
			break
		}
	}
	if !matchedURI {
		return nil, "redirect_uri does not match registered client"
	}
	return client, ""
}

type oauthCSRFPayload struct {
	Token       string `json:"t"`
	SessionHash string `json:"s"`
	Exp         int64  `json:"e"`
}

func (a *authManager) handleOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.handleOAuthAuthorizeGET(w, r)
	case http.MethodPost:
		a.handleOAuthAuthorizePOST(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (a *authManager) handleOAuthAuthorizeGET(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	params := oauthAuthorizeParams{
		ClientID:            strings.TrimSpace(q.Get("client_id")),
		RedirectURI:         strings.TrimSpace(q.Get("redirect_uri")),
		ResponseType:        strings.TrimSpace(q.Get("response_type")),
		CodeChallenge:       strings.TrimSpace(q.Get("code_challenge")),
		CodeChallengeMethod: strings.TrimSpace(q.Get("code_challenge_method")),
		State:               q.Get("state"),
		Scope:               normalizeOAuthScope(q.Get("scope")),
	}
	client, errMsg := a.validateAuthorizeParams(r.Context(), params)
	if errMsg != "" {
		http.Error(w, errMsg, http.StatusBadRequest)
		return
	}

	sess, ok := a.authenticateSession(r)
	if !ok {
		nextURL := sanitizeNextPath(r.URL.RequestURI())
		http.Redirect(w, r, "/auth/google/start?next="+url.QueryEscape(nextURL), http.StatusFound)
		return
	}

	csrfToken, err := generateRandomToken(24)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	csrfBytes, _ := json.Marshal(oauthCSRFPayload{
		Token:       csrfToken,
		SessionHash: sess.SessionHash,
		Exp:         time.Now().Add(oauthCSRFTTL).Unix(),
	})
	a.setCookie(w, oauthCSRFCookieName, a.signCookiePayload(csrfBytes), int(oauthCSRFTTL.Seconds()))

	clientDisplay := client.ClientName
	if clientDisplay == "" {
		clientDisplay = client.ClientID
	}
	ko := isKoreanRequest(r)
	heading, lead, approveLabel, denyLabel := "Authorize MCP client",
		"Review the application details below before granting access to this book.",
		"Approve access",
		"Deny"
	if ko {
		heading = "MCP 클라이언트 접근 승인"
		lead = "아래 애플리케이션 정보를 확인한 뒤 접근 권한을 승인하세요."
		approveLabel = "접근 승인"
		denyLabel = "거부"
	}

	body := fmt.Sprintf(`<p class="eyebrow">OAuth 2.1 Consent</p>
<h1>%s</h1>
<p class="lead">%s</p>
<dl class="meta">
  <dt>Application</dt><dd>%s</dd>
  <dt>Redirect URI</dt><dd>%s</dd>
  <dt>Requested Scopes</dt><dd>%s</dd>
  <dt>Signed in as</dt><dd>%s</dd>
</dl>
<form method="POST" action="/oauth/authorize">
  <input type="hidden" name="csrf_token" value="%s">
  <input type="hidden" name="client_id" value="%s">
  <input type="hidden" name="redirect_uri" value="%s">
  <input type="hidden" name="response_type" value="code">
  <input type="hidden" name="code_challenge" value="%s">
  <input type="hidden" name="code_challenge_method" value="S256">
  <input type="hidden" name="state" value="%s">
  <input type="hidden" name="scope" value="%s">
  <div class="actions">
    <button class="btn btn-primary" type="submit" name="decision" value="approve">%s</button>
    <button class="btn" type="submit" name="decision" value="deny">%s</button>
  </div>
</form>`,
		html.EscapeString(heading),
		html.EscapeString(lead),
		html.EscapeString(clientDisplay),
		html.EscapeString(params.RedirectURI),
		html.EscapeString(params.Scope),
		html.EscapeString(sess.Email),
		html.EscapeString(csrfToken),
		html.EscapeString(params.ClientID),
		html.EscapeString(params.RedirectURI),
		html.EscapeString(params.CodeChallenge),
		html.EscapeString(params.State),
		html.EscapeString(params.Scope),
		html.EscapeString(approveLabel),
		html.EscapeString(denyLabel),
	)
	renderAuthPage(w, http.StatusOK, "Authorize MCP Client", body)
}

func (a *authManager) handleOAuthAuthorizePOST(w http.ResponseWriter, r *http.Request) {
	sess, ok := a.authenticateSession(r)
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form submission", http.StatusBadRequest)
		return
	}

	csrfCookie, err := r.Cookie(oauthCSRFCookieName)
	a.setCookie(w, oauthCSRFCookieName, "", -1)
	if err != nil {
		http.Error(w, "missing CSRF token", http.StatusForbidden)
		return
	}
	rawCSRF, ok := a.verifyCookiePayload(csrfCookie.Value)
	if !ok {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}
	var csrf oauthCSRFPayload
	if err := json.Unmarshal(rawCSRF, &csrf); err != nil || time.Now().Unix() > csrf.Exp {
		http.Error(w, "expired CSRF token", http.StatusForbidden)
		return
	}
	if !hmac.Equal([]byte(csrf.Token), []byte(r.PostFormValue("csrf_token"))) ||
		!hmac.Equal([]byte(csrf.SessionHash), []byte(sess.SessionHash)) {
		http.Error(w, "CSRF token mismatch", http.StatusForbidden)
		return
	}

	params := oauthAuthorizeParams{
		ClientID:            strings.TrimSpace(r.PostFormValue("client_id")),
		RedirectURI:         strings.TrimSpace(r.PostFormValue("redirect_uri")),
		ResponseType:        strings.TrimSpace(r.PostFormValue("response_type")),
		CodeChallenge:       strings.TrimSpace(r.PostFormValue("code_challenge")),
		CodeChallengeMethod: strings.TrimSpace(r.PostFormValue("code_challenge_method")),
		State:               r.PostFormValue("state"),
		Scope:               normalizeOAuthScope(r.PostFormValue("scope")),
	}
	if _, errMsg := a.validateAuthorizeParams(r.Context(), params); errMsg != "" {
		http.Error(w, errMsg, http.StatusBadRequest)
		return
	}

	redir, err := url.Parse(params.RedirectURI)
	if err != nil {
		http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
		return
	}
	rq := redir.Query()
	if params.State != "" {
		rq.Set("state", params.State)
	}
	if strings.ToLower(strings.TrimSpace(r.PostFormValue("decision"))) != "approve" {
		rq.Set("error", "access_denied")
		redir.RawQuery = rq.Encode()
		http.Redirect(w, r, redir.String(), http.StatusFound)
		return
	}

	rawCode, err := generateRandomToken(32)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if err := a.eng.Store().CreateOAuthAuthCode(r.Context(), store.OAuthAuthCode{
		CodeHash:      store.HashOpaqueToken(rawCode),
		ClientID:      params.ClientID,
		RedirectURI:   params.RedirectURI,
		CodeChallenge: params.CodeChallenge,
		Scope:         params.Scope,
		Email:         sess.Email,
		DisplayName:   sess.DisplayName,
		AuthorID:      sess.AuthorID,
		ExpiresAt:     time.Now().Add(oauthAuthCodeTTL),
	}); err != nil {
		slog.Error("oauth_auth_code_create_failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	rq.Set("code", rawCode)
	redir.RawQuery = rq.Encode()
	http.Redirect(w, r, redir.String(), http.StatusFound)
}

func (a *authManager) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")

	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "invalid form body")
		return
	}
	grantType := strings.TrimSpace(r.PostFormValue("grant_type"))
	clientID := strings.TrimSpace(r.PostFormValue("client_id"))
	if clientID == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "client_id is required")
		return
	}

	switch grantType {
	case "authorization_code":
		rawCode := strings.TrimSpace(r.PostFormValue("code"))
		redirectURI := strings.TrimSpace(r.PostFormValue("redirect_uri"))
		verifier := strings.TrimSpace(r.PostFormValue("code_verifier"))
		if rawCode == "" || redirectURI == "" || verifier == "" {
			writeOAuthError(w, http.StatusBadRequest, "invalid_request", "code, redirect_uri, and code_verifier are required")
			return
		}
		authCode, err := a.eng.Store().ConsumeOAuthAuthCode(r.Context(), store.HashOpaqueToken(rawCode))
		if err != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid or expired authorization code")
			return
		}
		if authCode.ClientID != clientID || authCode.RedirectURI != redirectURI {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "client_id or redirect_uri mismatch")
			return
		}
		sum := sha256.Sum256([]byte(verifier))
		computedChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
		if !hmac.Equal([]byte(computedChallenge), []byte(authCode.CodeChallenge)) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
			return
		}

		rawAccess, err := generateRandomToken(32)
		if err != nil {
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		rawRefresh, err := generateRandomToken(32)
		if err != nil {
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		now := time.Now()
		err = a.eng.Store().IssueOAuthTokenPair(r.Context(),
			store.OAuthToken{
				TokenHash:   store.HashOpaqueToken(rawAccess),
				TokenType:   "access",
				ClientID:    authCode.ClientID,
				Email:       authCode.Email,
				DisplayName: authCode.DisplayName,
				AuthorID:    authCode.AuthorID,
				Scope:       authCode.Scope,
				ExpiresAt:   now.Add(oauthAccessTokenTTL),
			},
			store.OAuthToken{
				TokenHash:   store.HashOpaqueToken(rawRefresh),
				TokenType:   "refresh",
				ClientID:    authCode.ClientID,
				Email:       authCode.Email,
				DisplayName: authCode.DisplayName,
				AuthorID:    authCode.AuthorID,
				Scope:       authCode.Scope,
				ExpiresAt:   now.Add(oauthRefreshTokenTTL),
			},
		)
		if err != nil {
			slog.Error("oauth_issue_token_pair_failed", "error", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		writeOAuthJSON(w, http.StatusOK, map[string]any{
			"access_token":  rawAccess,
			"token_type":    "Bearer",
			"expires_in":    int(oauthAccessTokenTTL.Seconds()),
			"refresh_token": rawRefresh,
			"scope":         authCode.Scope,
		})

	case "refresh_token":
		rawRefresh := strings.TrimSpace(r.PostFormValue("refresh_token"))
		if rawRefresh == "" {
			writeOAuthError(w, http.StatusBadRequest, "invalid_request", "refresh_token is required")
			return
		}
		newAccess, err := generateRandomToken(32)
		if err != nil {
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		newRefresh, err := generateRandomToken(32)
		if err != nil {
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		now := time.Now()
		prev, err := a.eng.Store().ConsumeOAuthRefreshToken(
			r.Context(),
			store.HashOpaqueToken(rawRefresh),
			clientID,
			store.HashOpaqueToken(newAccess),
			now.Add(oauthAccessTokenTTL),
			store.HashOpaqueToken(newRefresh),
			now.Add(oauthRefreshTokenTTL),
		)
		if errors.Is(err, store.ErrOAuthInvalidGrant) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid or expired refresh_token")
			return
		}
		if err != nil {
			slog.Error("oauth_refresh_rotation_failed", "error", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		writeOAuthJSON(w, http.StatusOK, map[string]any{
			"access_token":  newAccess,
			"token_type":    "Bearer",
			"expires_in":    int(oauthAccessTokenTTL.Seconds()),
			"refresh_token": newRefresh,
			"scope":         prev.Scope,
		})

	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "supported grant_types are authorization_code and refresh_token")
	}
}

func (a *authManager) authenticateMCPBearer(ctx context.Context, rawToken string) (*store.Author, error) {
	tok, err := a.eng.Store().GetOAuthAccessToken(ctx, store.HashOpaqueToken(rawToken))
	if err == nil && tok != nil {
		var author *store.Author
		if matched, err := a.eng.Store().GetAuthorByEmail(ctx, tok.Email); err == nil && matched != nil {
			author = matched
		} else {
			name := strings.TrimSpace(tok.DisplayName)
			if name == "" {
				name = tok.Email
			}
			author = &store.Author{
				ID:          "viewer:" + tok.Email,
				DisplayName: name,
				GitEmail:    tok.Email,
				RoleBadge:   "Viewer",
				Scopes:      []string{store.ScopeRead},
			}
		}
		return store.IntersectAuthorScopes(author, tok.Scope), nil
	}
	if a.cfg.AllowBearerTokens {
		return a.eng.Store().Authenticate(ctx, rawToken)
	}
	return nil, store.ErrUnauthorized
}

func (a *authManager) writeMCPUnauthorized(w http.ResponseWriter, msg string) {
	if a != nil {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource/mcp"`, a.baseURL))
	}
	writeUnauthorized(w, msg)
}

func writeOAuthJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOAuthError(w http.ResponseWriter, status int, code, desc string) {
	writeOAuthJSON(w, status, map[string]string{
		"error":             code,
		"error_description": desc,
	})
}
