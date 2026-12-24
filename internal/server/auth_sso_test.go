package server_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/server"
	"github.com/wjkoh/ghostbook/internal/store"
)

type mockOIDCProvider struct {
	key        *rsa.PrivateKey
	kid        string
	server     *httptest.Server
	nextClaims map[string]any
}

func newMockOIDCProvider(t *testing.T) *mockOIDCProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	m := &mockOIDCProvider{
		key: key,
		kid: "test-kid-1",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		eBytes := big.NewInt(int64(key.PublicKey.E)).Bytes()
		doc := map[string]any{
			"keys": []map[string]any{
				{
					"kid": m.kid,
					"kty": "RSA",
					"alg": "RS256",
					"use": "sig",
					"n":   base64.RawURLEncoding.EncodeToString(key.PublicKey.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(eBytes),
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		idTok := m.signJWT(t, m.nextClaims)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id_token":     idTok,
			"access_token": "mock-google-access",
			"token_type":   "Bearer",
		})
	})
	m.server = httptest.NewServer(mux)
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockOIDCProvider) signJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": m.kid})
	claimsJSON, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, m.key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func newTestSSOEngine(t *testing.T) (*engine.BookEngine, string) {
	t.Helper()
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "book.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	eng, err := engine.NewBookEngineWithConfig(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090", engine.EngineConfig{
		BookTitle: "Private Test Book",
	}, "")
	if err != nil {
		t.Fatalf("NewBookEngineWithConfig: %v", err)
	}
	return eng, tmp
}

func TestValidateAuthConfig(t *testing.T) {
	if err := server.ValidateAuthConfig(server.AuthConfig{}); err != nil {
		t.Fatalf("empty open config should pass: %v", err)
	}
	if err := server.ValidateAuthConfig(server.AuthConfig{Mode: "invalid"}); err == nil {
		t.Fatal("expected error for unknown auth mode")
	}
	baseValid := server.AuthConfig{
		Mode:                         server.AuthModeGoogleSSO,
		GoogleClientID:               "client-id",
		GoogleClientSecret:           "client-secret",
		GoogleAllowedDomains:         []string{"corp.example"},
		GoogleAllowConfiguredAuthors: true,
		BaseURL:                      "https://book.example.com",
	}
	if err := server.ValidateAuthConfig(baseValid); err != nil {
		t.Fatalf("valid google-sso config failed: %v", err)
	}

	// Non-loopback http base URL must fail fast.
	badBase := baseValid
	badBase.BaseURL = "http://book.example.com"
	if err := server.ValidateAuthConfig(badBase); err == nil {
		t.Fatal("expected error for non-loopback http base URL")
	}

	// Short explicit session secret (< 32 bytes) must fail fast, never silently fallback.
	shortSecret := baseValid
	shortSecret.SessionSecret = "too-short-secret"
	if err := server.ValidateAuthConfig(shortSecret); err == nil {
		t.Fatal("expected error for explicit session-secret < 32 bytes")
	}

	// Missing authorization rules must fail fast.
	noRules := baseValid
	noRules.GoogleAllowedDomains = nil
	noRules.GoogleAllowConfiguredAuthors = false
	if err := server.ValidateAuthConfig(noRules); err == nil {
		t.Fatal("expected error when neither allowed domains nor configured authors are enabled")
	}
}

func performMockOIDCLogin(t *testing.T, client *http.Client, baseURL string, oidc *mockOIDCProvider, email, name, hd string) *http.Response {
	t.Helper()
	// 1. Hit /auth/google/start without following redirect to Google.
	startResp, err := client.Get(baseURL + "/auth/google/start")
	if err != nil {
		t.Fatalf("GET /auth/google/start: %v", err)
	}
	_ = startResp.Body.Close()
	if startResp.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 from /auth/google/start, got %d", startResp.StatusCode)
	}
	loc, err := url.Parse(startResp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse start redirect: %v", err)
	}
	state := loc.Query().Get("state")
	nonce := loc.Query().Get("nonce")

	// 2. Configure mock Google token response with matching nonce.
	oidc.nextClaims = map[string]any{
		"iss":            "https://accounts.google.com",
		"aud":            "test-google-client-id",
		"sub":            "sub-" + email,
		"email":          email,
		"email_verified": true,
		"name":           name,
		"hd":             hd,
		"nonce":          nonce,
		"exp":            time.Now().UTC().Add(10 * time.Minute).Unix(),
	}

	// 3. Call /auth/google/callback.
	cbURL := baseURL + "/auth/google/callback?code=mock-code&state=" + url.QueryEscape(state)
	cbResp, err := client.Get(cbURL)
	if err != nil {
		t.Fatalf("GET /auth/google/callback: %v", err)
	}
	return cbResp
}

func TestGoogleSSO_WebLoginAndStrictHD(t *testing.T) {
	eng, tmp := newTestSSOEngine(t)
	oidc := newMockOIDCProvider(t)

	// Add an external configured co-author.
	if _, err := eng.Store().UpsertAuthor(context.Background(), store.AuthorConfig{
		ID:          "partner",
		DisplayName: "External Partner",
		Email:       "partner@example.net",
		Badge:       "Co-Author",
	}); err != nil {
		t.Fatalf("UpsertAuthor: %v", err)
	}

	var ts *httptest.Server
	h := server.NewHTTPHandler(eng, server.HTTPHandlerOptions{
		Auth: server.AuthConfig{
			Mode:                         server.AuthModeGoogleSSO,
			GoogleClientID:               "test-google-client-id",
			GoogleClientSecret:           "test-google-client-secret",
			GoogleAllowedDomains:         []string{"corp.example"},
			GoogleAllowConfiguredAuthors: true,
			AllowBearerTokens:            true,
			BaseURL:                      "http://127.0.0.1:8090",
			DataDir:                      tmp,
			OIDCAuthURL:                  oidc.server.URL + "/auth",
			OIDCTokenURL:                 oidc.server.URL + "/token",
			OIDCJWKSURL:                  oidc.server.URL + "/jwks",
		},
	})
	ts = httptest.NewServer(h)
	defer ts.Close()

	// Verify auto-persisted session.key has 0600 permissions.
	info, err := os.Stat(filepath.Join(tmp, "session.key"))
	if err != nil {
		t.Fatalf("expected persisted session.key: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected session.key perms 0600, got %o", info.Mode().Perm())
	}

	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// Unauthenticated HTML request redirects to /auth/login.
	resp, err := noFollow.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "/auth/login") {
		t.Fatalf("expected 302 to /auth/login, got %d (%s)", resp.StatusCode, resp.Header.Get("Location"))
	}

	// Unauthenticated JSON request returns 401.
	resp, err = noFollow.Get(ts.URL + "/graph.json")
	if err != nil {
		t.Fatalf("GET /graph.json: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for /graph.json, got %d", resp.StatusCode)
	}

	// /healthz stays public.
	resp, err = noFollow.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for /healthz, got %d", resp.StatusCode)
	}

	// Strict hd check: email claiming @corp.example but EMPTY hd must be rejected (403).
	jar1, _ := cookiejar.New(nil)
	c1 := &http.Client{Jar: jar1, CheckRedirect: noFollow.CheckRedirect}
	cb1 := performMockOIDCLogin(t, c1, ts.URL, oidc, "spoof@corp.example", "Spoof", "")
	_ = cb1.Body.Close()
	if cb1.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for empty hd on domain rule, got %d", cb1.StatusCode)
	}

	// Workspace user with matching non-empty hd=corp.example succeeds.
	jar2, _ := cookiejar.New(nil)
	c2 := &http.Client{Jar: jar2, CheckRedirect: noFollow.CheckRedirect}
	cb2 := performMockOIDCLogin(t, c2, ts.URL, oidc, "viewer@corp.example", "Workspace Viewer", "corp.example")
	_ = cb2.Body.Close()
	if cb2.StatusCode != http.StatusFound || cb2.Header.Get("Location") != "/" {
		t.Fatalf("expected 302 to / for valid workspace user, got %d (%s)", cb2.StatusCode, cb2.Header.Get("Location"))
	}
	homeResp, err := c2.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET / authenticated: %v", err)
	}
	_ = homeResp.Body.Close()
	if homeResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on / with valid session, got %d", homeResp.StatusCode)
	}

	// Logout invalidates session.
	logoutResp, err := c2.Post(ts.URL+"/auth/logout", "application/x-www-form-urlencoded", nil)
	if err != nil {
		t.Fatalf("POST /auth/logout: %v", err)
	}
	_ = logoutResp.Body.Close()
	homeAfter, err := c2.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET / after logout: %v", err)
	}
	_ = homeAfter.Body.Close()
	if homeAfter.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 after logout, got %d", homeAfter.StatusCode)
	}
}

func TestMCPOAuth21_ConsentPKCERefreshAndRemovedAuthorFailClosed(t *testing.T) {
	eng, tmp := newTestSSOEngine(t)
	oidc := newMockOIDCProvider(t)

	if _, err := eng.Store().UpsertAuthor(context.Background(), store.AuthorConfig{
		ID:          "partner",
		DisplayName: "External Partner",
		Email:       "partner@example.net",
		Badge:       "Co-Author",
		Scopes:      []string{store.ScopeRead, store.ScopeWriteChapters},
	}); err != nil {
		t.Fatalf("UpsertAuthor: %v", err)
	}

	h := server.NewHTTPHandler(eng, server.HTTPHandlerOptions{
		Auth: server.AuthConfig{
			Mode:                         server.AuthModeGoogleSSO,
			GoogleClientID:               "test-google-client-id",
			GoogleClientSecret:           "test-google-client-secret",
			GoogleAllowedDomains:         []string{"corp.example"},
			GoogleAllowConfiguredAuthors: true,
			AllowBearerTokens:            false,
			BaseURL:                      "http://127.0.0.1:8090",
			DataDir:                      tmp,
			OIDCAuthURL:                  oidc.server.URL + "/auth",
			OIDCTokenURL:                 oidc.server.URL + "/token",
			OIDCJWKSURL:                  oidc.server.URL + "/jwks",
		},
	})
	ts := httptest.NewServer(h)
	defer ts.Close()

	// 1. Discovery metadata advertises public PKCE only ("none").
	metaResp, err := http.Get(ts.URL + "/.well-known/oauth-authorization-server")
	if err != nil {
		t.Fatalf("GET metadata: %v", err)
	}
	var meta map[string]any
	_ = json.NewDecoder(metaResp.Body).Decode(&meta)
	_ = metaResp.Body.Close()
	methods, _ := meta["token_endpoint_auth_methods_supported"].([]any)
	if len(methods) != 1 || methods[0] != "none" {
		t.Fatalf("expected token_endpoint_auth_methods_supported=[none], got %v", methods)
	}

	// 2. URL-embedded /u/... credentials are disabled in google-sso mode.
	uResp, err := http.Get(ts.URL + "/u/partner@example.net:0123456789abcdef0123456789abcdef/mcp")
	if err != nil {
		t.Fatalf("GET /u/.../mcp: %v", err)
	}
	_ = uResp.Body.Close()
	if uResp.StatusCode != http.StatusUnauthorized || !strings.Contains(uResp.Header.Get("WWW-Authenticate"), "resource_metadata=") {
		t.Fatalf("expected 401 with WWW-Authenticate on /u/.../mcp, got %d (%q)", uResp.StatusCode, uResp.Header.Get("WWW-Authenticate"))
	}

	// 3. Dynamic Client Registration rejects non-loopback http, accepts loopback http.
	badDCR, _ := http.Post(ts.URL+"/oauth/register", "application/json", strings.NewReader(`{"client_name":"Bad","redirect_uris":["http://evil.example/cb"]}`))
	_ = badDCR.Body.Close()
	if badDCR.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-loopback http redirect_uri, got %d", badDCR.StatusCode)
	}
	dcrResp, err := http.Post(ts.URL+"/oauth/register", "application/json", strings.NewReader(`{"client_name":"Claude Test","redirect_uris":["http://127.0.0.1:9999/cb"]}`))
	if err != nil {
		t.Fatalf("POST /oauth/register: %v", err)
	}
	var dcr struct {
		ClientID string `json:"client_id"`
	}
	_ = json.NewDecoder(dcrResp.Body).Decode(&dcr)
	_ = dcrResp.Body.Close()
	if dcrResp.StatusCode != http.StatusCreated || dcr.ClientID == "" {
		t.Fatalf("expected 201 with client_id, got %d", dcrResp.StatusCode)
	}

	// 4. Sign in external co-author via Google OIDC.
	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	cb := performMockOIDCLogin(t, client, ts.URL, oidc, "partner@example.net", "External Partner", "")
	_ = cb.Body.Close()
	if cb.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 for configured external co-author, got %d", cb.StatusCode)
	}

	// 5. GET /oauth/authorize MUST render consent HTML (never auto-redirect with code).
	verifier := "test-pkce-verifier-0123456789abcdef0123456789"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authzURL := ts.URL + "/oauth/authorize?client_id=" + url.QueryEscape(dcr.ClientID) +
		"&redirect_uri=" + url.QueryEscape("http://127.0.0.1:9999/cb") +
		"&response_type=code&code_challenge=" + url.QueryEscape(challenge) +
		"&code_challenge_method=S256&state=xyz&scope=read"
	consentResp, err := client.Get(authzURL)
	if err != nil {
		t.Fatalf("GET /oauth/authorize: %v", err)
	}
	var consentBody strings.Builder
	buf := make([]byte, 4096)
	for {
		n, rErr := consentResp.Body.Read(buf)
		if n > 0 {
			consentBody.Write(buf[:n])
		}
		if rErr != nil {
			break
		}
	}
	_ = consentResp.Body.Close()
	if consentResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 consent page on GET /oauth/authorize, got %d", consentResp.StatusCode)
	}
	re := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`)
	m := re.FindStringSubmatch(consentBody.String())
	if len(m) != 2 {
		t.Fatalf("expected csrf_token hidden input in consent page")
	}
	csrfToken := m[1]

	// 6. POST /oauth/authorize with valid CSRF approves and issues code.
	postResp, err := client.PostForm(ts.URL+"/oauth/authorize", url.Values{
		"csrf_token": {csrfToken},
		"decision":   {"approve"},
	})
	if err != nil {
		t.Fatalf("POST /oauth/authorize: %v", err)
	}
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 redirect with code, got %d", postResp.StatusCode)
	}
	cbLoc, _ := url.Parse(postResp.Header.Get("Location"))
	authCode := cbLoc.Query().Get("code")
	if authCode == "" || cbLoc.Query().Get("state") != "xyz" {
		t.Fatalf("expected code and state=xyz, got %s", cbLoc.String())
	}

	// 7. Exchange code for access + refresh token pair.
	tokResp, err := http.PostForm(ts.URL+"/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {dcr.ClientID},
		"redirect_uri":  {"http://127.0.0.1:9999/cb"},
		"code":          {authCode},
		"code_verifier": {verifier},
	})
	if err != nil {
		t.Fatalf("POST /oauth/token: %v", err)
	}
	var tokPair struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		Scope        string `json:"scope"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&tokPair)
	_ = tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusOK || tokPair.AccessToken == "" || tokPair.RefreshToken == "" || tokPair.Scope != "read" {
		t.Fatalf("unexpected token response: status=%d pair=%+v", tokResp.StatusCode, tokPair)
	}

	// 8. Access token works on ConnectRPC GetTableOfContents.
	rpcReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/book.v1.BookService/GetTableOfContents", strings.NewReader(`{}`))
	rpcReq.Header.Set("Content-Type", "application/json")
	rpcReq.Header.Set("Authorization", "Bearer "+tokPair.AccessToken)
	rpcResp, err := http.DefaultClient.Do(rpcReq)
	if err != nil {
		t.Fatalf("POST ListChapters: %v", err)
	}
	_ = rpcResp.Body.Close()
	if rpcResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on ListChapters with OAuth access token, got %d", rpcResp.StatusCode)
	}

	// 9. Atomic refresh token rotation: first rotation succeeds, replay fails.
	rotResp, err := http.PostForm(ts.URL+"/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {dcr.ClientID},
		"refresh_token": {tokPair.RefreshToken},
	})
	if err != nil {
		t.Fatalf("POST /oauth/token refresh: %v", err)
	}
	var tokPair2 struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	_ = json.NewDecoder(rotResp.Body).Decode(&tokPair2)
	_ = rotResp.Body.Close()
	if rotResp.StatusCode != http.StatusOK || tokPair2.AccessToken == "" || tokPair2.RefreshToken == "" {
		t.Fatalf("expected 200 on refresh rotation, got %d", rotResp.StatusCode)
	}
	replayResp, _ := http.PostForm(ts.URL+"/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {dcr.ClientID},
		"refresh_token": {tokPair.RefreshToken},
	})
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on replayed refresh token, got %d", replayResp.StatusCode)
	}

	// 10. CRITICAL REGRESSION (PR #42): Revoke external co-author -> existing web session,
	// existing OAuth access token, and existing OAuth refresh token MUST ALL fail closed immediately.
	if err := eng.Store().RevokeAuthor(context.Background(), "partner"); err != nil {
		t.Fatalf("RevokeAuthor: %v", err)
	}

	// Web session fails closed.
	webAfterRevoke, err := client.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET / after revoke: %v", err)
	}
	_ = webAfterRevoke.Body.Close()
	if webAfterRevoke.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 redirect for revoked co-author session, got %d", webAfterRevoke.StatusCode)
	}

	// OAuth access token fails closed on ConnectRPC/MCP.
	rpcReq2, _ := http.NewRequest(http.MethodPost, ts.URL+"/book.v1.BookService/GetTableOfContents", strings.NewReader(`{}`))
	rpcReq2.Header.Set("Content-Type", "application/json")
	rpcReq2.Header.Set("Authorization", "Bearer "+tokPair2.AccessToken)
	rpcResp2, err := http.DefaultClient.Do(rpcReq2)
	if err != nil {
		t.Fatalf("POST ListChapters after revoke: %v", err)
	}
	_ = rpcResp2.Body.Close()
	if rpcResp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for revoked co-author OAuth access token, got %d", rpcResp2.StatusCode)
	}

	// OAuth refresh token fails closed.
	rotAfterRevoke, err := http.PostForm(ts.URL+"/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {dcr.ClientID},
		"refresh_token": {tokPair2.RefreshToken},
	})
	if err != nil {
		t.Fatalf("POST /oauth/token refresh after revoke: %v", err)
	}
	_ = rotAfterRevoke.Body.Close()
	if rotAfterRevoke.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid_grant for revoked co-author refresh token, got %d", rotAfterRevoke.StatusCode)
	}
}
