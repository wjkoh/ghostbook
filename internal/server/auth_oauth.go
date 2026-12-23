package server

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wjkoh/ghostbook/internal/store"
)

func (a *authController) handleOAuthProtectedResource(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"resource":                 a.baseURL + "/mcp",
		"authorization_servers":    []string{a.baseURL},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         []string{store.ScopeRead, store.ScopeWriteChapters, store.ScopeWriteOntology},
	})
}

func (a *authController) handleOAuthAuthorizationServer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"issuer":                                a.baseURL,
		"authorization_endpoint":                a.baseURL + "/oauth/authorize",
		"token_endpoint":                        a.baseURL + "/oauth/token",
		"registration_endpoint":                 a.baseURL + "/oauth/register",
		"revocation_endpoint":                   a.baseURL + "/oauth/revoke",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none", "client_secret_post"},
		"scopes_supported":                      []string{store.ScopeRead, store.ScopeWriteChapters, store.ScopeWriteOntology},
	})
}

func isValidOAuthRedirectURI(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Fragment != "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "https" {
		return true
	}
	if scheme == "http" {
		host := strings.ToLower(u.Hostname())
		return host == "127.0.0.1" || host == "localhost" || host == "::1"
	}
	return false
}

func (a *authController) handleOAuthRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")

	if a.regLimiter != nil {
		key := clientRateLimitKey(r)
		if limited, _ := a.regLimiter.isLimited(key); limited {
			writeOAuthError(w, http.StatusTooManyRequests, "invalid_request", "too many client registrations")
			return
		}
		if key != "" {
			a.regLimiter.recordFailure(key)
		}
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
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
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "invalid JSON payload")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 16 {
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris must contain 1..16 valid URIs")
		return
	}
	cleanedURIs := make([]string, 0, len(req.RedirectURIs))
	for _, uri := range req.RedirectURIs {
		if !isValidOAuthRedirectURI(uri) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uri must be https:// or loopback http://")
			return
		}
		cleanedURIs = append(cleanedURIs, strings.TrimSpace(uri))
	}
	authMethod := strings.TrimSpace(req.TokenEndpointAuthMethod)
	if authMethod == "" {
		authMethod = "none"
	}
	if authMethod != "none" && authMethod != "client_secret_post" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported token_endpoint_auth_method")
		return
	}

	clientID := "gb_" + randomToken(18)
	var clientSecret, clientSecretHash string
	if authMethod == "client_secret_post" {
		clientSecret = "gbs_" + randomToken(24)
		clientSecretHash = sha256Hex(clientSecret)
	}
	now := time.Now().UTC()
	if err := a.eng.Store().CreateOAuthClient(r.Context(), store.OAuthClient{
		ClientID:                clientID,
		ClientSecretHash:        clientSecretHash,
		ClientName:              strings.TrimSpace(req.ClientName),
		RedirectURIs:            cleanedURIs,
		TokenEndpointAuthMethod: authMethod,
		CreatedAt:               now,
	}); err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to store client")
		return
	}

	resp := map[string]any{
		"client_id":                  clientID,
		"client_name":                strings.TrimSpace(req.ClientName),
		"redirect_uris":              cleanedURIs,
		"token_endpoint_auth_method": authMethod,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"client_id_issued_at":        now.Unix(),
	}
	if clientSecret != "" {
		resp["client_secret"] = clientSecret
		resp["client_secret_expires_at"] = 0
	}
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(resp)
}

func (a *authController) handleOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")

	q := r.URL.Query()
	clientID := strings.TrimSpace(q.Get("client_id"))
	redirectURI := strings.TrimSpace(q.Get("redirect_uri"))
	responseType := strings.TrimSpace(q.Get("response_type"))
	codeChallenge := strings.TrimSpace(q.Get("code_challenge"))
	codeChallengeMethod := strings.TrimSpace(q.Get("code_challenge_method"))
	state := q.Get("state")
	scope := strings.TrimSpace(q.Get("scope"))
	resource := strings.TrimSpace(q.Get("resource"))

	client, err := a.eng.Store().GetOAuthClient(r.Context(), clientID)
	if err != nil || client == nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client", "unknown client_id")
		return
	}
	redirectAllowed := false
	for _, allowed := range client.RedirectURIs {
		if allowed == redirectURI {
			redirectAllowed = true
			break
		}
	}
	if !redirectAllowed {
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uri is not registered for client_id")
		return
	}
	if responseType != "code" {
		redirectOAuthError(w, r, redirectURI, state, "unsupported_response_type", "response_type must be code")
		return
	}
	if codeChallenge == "" || codeChallengeMethod != "S256" {
		redirectOAuthError(w, r, redirectURI, state, "invalid_request", "PKCE S256 code_challenge is required")
		return
	}

	sess, author, ok := a.authenticateSession(r.Context(), r)
	if !ok {
		nextPath := sanitizeNextPath(r.URL.RequestURI())
		http.Redirect(w, r, "/auth/google/start?next="+url.QueryEscape(nextPath), http.StatusFound)
		return
	}

	rawCode := randomToken(32)
	now := time.Now().UTC()
	if err := a.eng.Store().CreateOAuthAuthCode(r.Context(), store.OAuthAuthCode{
		CodeHash:      sha256Hex(rawCode),
		ClientID:      client.ClientID,
		RedirectURI:   redirectURI,
		CodeChallenge: codeChallenge,
		Email:         sess.Email,
		DisplayName:   sess.DisplayName,
		AuthorID:      author.ID,
		Scope:         scope,
		Resource:      resource,
		ExpiresAt:     now.Add(oauthAuthCodeTTL),
		CreatedAt:     now,
	}); err != nil {
		redirectOAuthError(w, r, redirectURI, state, "server_error", "failed to issue authorization code")
		return
	}

	dest, err := url.Parse(redirectURI)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", "malformed redirect_uri")
		return
	}
	dq := dest.Query()
	dq.Set("code", rawCode)
	if state != "" {
		dq.Set("state", state)
	}
	dest.RawQuery = dq.Encode()
	http.Redirect(w, r, dest.String(), http.StatusFound)
}

func (a *authController) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")

	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "failed to parse form")
		return
	}
	grantType := strings.TrimSpace(r.FormValue("grant_type"))
	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))

	client, err := a.eng.Store().GetOAuthClient(r.Context(), clientID)
	if err != nil || client == nil {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "unknown client_id")
		return
	}
	if client.TokenEndpointAuthMethod == "client_secret_post" {
		if clientSecret == "" || subtle.ConstantTimeCompare([]byte(sha256Hex(clientSecret)), []byte(client.ClientSecretHash)) != 1 {
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "invalid client_secret")
			return
		}
	}

	switch grantType {
	case "authorization_code":
		code := strings.TrimSpace(r.FormValue("code"))
		redirectURI := strings.TrimSpace(r.FormValue("redirect_uri"))
		codeVerifier := strings.TrimSpace(r.FormValue("code_verifier"))
		if code == "" || codeVerifier == "" {
			writeOAuthError(w, http.StatusBadRequest, "invalid_request", "code and code_verifier are required")
			return
		}
		authCode, err := a.eng.Store().ConsumeOAuthAuthCode(r.Context(), sha256Hex(code))
		if err != nil || authCode == nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid or expired authorization code")
			return
		}
		if authCode.ClientID != client.ClientID || authCode.RedirectURI != redirectURI {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "client_id or redirect_uri mismatch")
			return
		}
		expectedChallenge := pkceS256Challenge(codeVerifier)
		if subtle.ConstantTimeCompare([]byte(expectedChallenge), []byte(authCode.CodeChallenge)) != 1 {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
			return
		}
		author, permitted := a.resolvePermittedAuthor(r.Context(), authCode.Email, authCode.DisplayName, "")
		if !permitted {
			writeOAuthError(w, http.StatusForbidden, "access_denied", "user is no longer authorized")
			return
		}
		a.issueOAuthTokenPair(w, r, client.ClientID, authCode.Email, authCode.DisplayName, author.ID, authCode.Scope, authCode.Resource)

	case "refresh_token":
		rawRefresh := strings.TrimSpace(r.FormValue("refresh_token"))
		if rawRefresh == "" {
			writeOAuthError(w, http.StatusBadRequest, "invalid_request", "refresh_token is required")
			return
		}
		tok, err := a.eng.Store().GetOAuthToken(r.Context(), sha256Hex(rawRefresh), "refresh")
		if err != nil || tok == nil || tok.ClientID != client.ClientID {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid or expired refresh_token")
			return
		}
		// Rotate refresh token immediately.
		_ = a.eng.Store().RevokeOAuthToken(r.Context(), tok.TokenHash)

		author, permitted := a.resolvePermittedAuthor(r.Context(), tok.Email, tok.DisplayName, "")
		if !permitted {
			writeOAuthError(w, http.StatusForbidden, "access_denied", "user is no longer authorized")
			return
		}
		a.issueOAuthTokenPair(w, r, client.ClientID, tok.Email, tok.DisplayName, author.ID, tok.Scope, tok.Resource)

	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "unsupported grant_type")
	}
}

func (a *authController) issueOAuthTokenPair(w http.ResponseWriter, r *http.Request, clientID, email, displayName, authorID, scope, resource string) {
	now := time.Now().UTC()
	rawAccess := "gba_" + randomToken(32)
	rawRefresh := "gbr_" + randomToken(32)

	if err := a.eng.Store().CreateOAuthToken(r.Context(), store.OAuthToken{
		TokenHash:   sha256Hex(rawAccess),
		TokenType:   "access",
		ClientID:    clientID,
		Email:       email,
		DisplayName: displayName,
		AuthorID:    authorID,
		Scope:       scope,
		Resource:    resource,
		ExpiresAt:   now.Add(oauthAccessTokenTTL),
		CreatedAt:   now,
	}); err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to issue access token")
		return
	}
	if err := a.eng.Store().CreateOAuthToken(r.Context(), store.OAuthToken{
		TokenHash:   sha256Hex(rawRefresh),
		TokenType:   "refresh",
		ClientID:    clientID,
		Email:       email,
		DisplayName: displayName,
		AuthorID:    authorID,
		Scope:       scope,
		Resource:    resource,
		ExpiresAt:   now.Add(oauthRefreshTokenTTL),
		CreatedAt:   now,
	}); err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to issue refresh token")
		return
	}

	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token":  rawAccess,
		"token_type":    "Bearer",
		"expires_in":    int(oauthAccessTokenTTL.Seconds()),
		"refresh_token": rawRefresh,
		"scope":         scope,
	})
}

func (a *authController) handleOAuthRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	if tok := strings.TrimSpace(r.FormValue("token")); tok != "" {
		_ = a.eng.Store().RevokeOAuthToken(r.Context(), sha256Hex(tok))
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
}

func writeOAuthError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error":             code,
		"error_description": desc,
	})
}

func redirectOAuthError(w http.ResponseWriter, r *http.Request, redirectURI, state, code, desc string) {
	dest, err := url.Parse(redirectURI)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, code, desc)
		return
	}
	q := dest.Query()
	q.Set("error", code)
	q.Set("error_description", desc)
	if state != "" {
		q.Set("state", state)
	}
	dest.RawQuery = q.Encode()
	http.Redirect(w, r, dest.String(), http.StatusFound)
}
