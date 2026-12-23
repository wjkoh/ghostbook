package server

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
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/store"
)

func TestValidateAuthConfig(t *testing.T) {
	if err := ValidateAuthConfig(AuthConfig{}); err != nil {
		t.Fatalf("empty config should be valid open mode: %v", err)
	}
	if err := ValidateAuthConfig(AuthConfig{Mode: AuthModeOpen}); err != nil {
		t.Fatalf("open mode should be valid: %v", err)
	}
	for _, tc := range []struct {
		name string
		cfg  AuthConfig
	}{
		{"invalid_mode", AuthConfig{Mode: "bogus"}},
		{"missing_client_id", AuthConfig{Mode: AuthModeGoogleSSO, GoogleClientSecret: "s", BaseURL: "https://book.example", GoogleAllowConfiguredAuthors: true}},
		{"missing_client_secret", AuthConfig{Mode: AuthModeGoogleSSO, GoogleClientID: "c", BaseURL: "https://book.example", GoogleAllowConfiguredAuthors: true}},
		{"non_https_non_loopback", AuthConfig{Mode: AuthModeGoogleSSO, GoogleClientID: "c", GoogleClientSecret: "s", BaseURL: "http://book.example", GoogleAllowConfiguredAuthors: true}},
		{"no_access_rule", AuthConfig{Mode: AuthModeGoogleSSO, GoogleClientID: "c", GoogleClientSecret: "s", BaseURL: "https://book.example"}},
	} {
		if err := ValidateAuthConfig(tc.cfg); err == nil {
			t.Errorf("%s: expected validation error, got nil", tc.name)
		}
	}
	if err := ValidateAuthConfig(AuthConfig{
		Mode:                         AuthModeGoogleSSO,
		BaseURL:                      "http://127.0.0.1:8090",
		GoogleClientID:               "cid",
		GoogleClientSecret:           "csec",
		GoogleAllowConfiguredAuthors: true,
	}); err != nil {
		t.Fatalf("valid loopback google-sso config failed: %v", err)
	}
}

func TestSanitizeNextPath(t *testing.T) {
	cases := map[string]string{
		"":                     "/",
		"/":                    "/",
		"/chapters/01-intro":   "/chapters/01-intro",
		"/oauth/authorize?a=1": "/oauth/authorize?a=1",
		"https://evil.example": "/",
		"//evil.example/path":  "/",
		"/\\evil.example":      "/",
	}
	for in, want := range cases {
		if got := sanitizeNextPath(in); got != want {
			t.Errorf("sanitizeNextPath(%q) = %q, want %q", in, got, want)
		}
	}
}

type mockGoogleOIDC struct {
	key    *rsa.PrivateKey
	kid    string
	claims googleIDTokenClaims
	srv    *httptest.Server
}

func newMockGoogleOIDC(t *testing.T) *mockGoogleOIDC {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	m := &mockGoogleOIDC{
		key: key,
		kid: "test-kid-1",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		eBytes := big.NewInt(int64(key.PublicKey.E)).Bytes()
		writeOAuthJSON(w, http.StatusOK, map[string]any{
			"keys": []map[string]string{{
				"kid": m.kid,
				"kty": "RSA",
				"n":   base64.RawURLEncoding.EncodeToString(key.PublicKey.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(eBytes),
			}},
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": m.kid})
		pld, _ := json.Marshal(m.claims)
		signingInput := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(pld)
		digest := sha256.Sum256([]byte(signingInput))
		sig, err := rsa.SignPKCS1v15(rand.Reader, m.key, crypto.SHA256, digest[:])
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeOAuthJSON(w, http.StatusOK, map[string]string{
			"id_token": signingInput + "." + base64.RawURLEncoding.EncodeToString(sig),
		})
	})
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func newTestSSOServer(t *testing.T, google *mockGoogleOIDC, domains []string, allowAuthors bool) (http.Handler, *engine.BookEngine, *authManager) {
	t.Helper()
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "book.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if _, err := st.UpsertAuthor(context.Background(), store.AuthorConfig{
		ID:          "alice",
		DisplayName: "Alice Example",
		Email:       "alice@partner.example",
		Badge:       "Lead",
	}); err != nil {
		t.Fatalf("upsert author: %v", err)
	}

	eng, err := engine.NewBookEngineWithConfig(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090", engine.EngineConfig{
		BookTitle: "Private Book",
	})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}

	authCfg := AuthConfig{
		Mode:                         AuthModeGoogleSSO,
		BaseURL:                      "http://127.0.0.1:8090",
		GoogleClientID:               "test-client-id",
		GoogleClientSecret:           "test-client-secret",
		GoogleAllowedDomains:         domains,
		GoogleAllowConfiguredAuthors: allowAuthors,
		SessionSecret:                []byte("0123456789abcdef0123456789abcdef"),
		AllowBearerTokens:            true,
		GoogleAuthURL:                google.srv.URL + "/auth",
		GoogleTokenURL:               google.srv.URL + "/token",
		GoogleJWKSURL:                google.srv.URL + "/jwks",
		GoogleIssuer:                 "https://accounts.google.com",
		HTTPClient:                   google.srv.Client(),
	}
	h := NewHTTPHandler(eng, HTTPHandlerOptions{Auth: authCfg})
	mgr := newAuthManager(eng, authCfg)
	return h, eng, mgr
}

func performOIDCLogin(t *testing.T, h http.Handler, google *mockGoogleOIDC, email, hd string) *http.Response {
	t.Helper()
	// 1. Start OIDC login
	recStart := httptest.NewRecorder()
	reqStart := httptest.NewRequest(http.MethodGet, "/auth/google/start?next=%2F", nil)
	h.ServeHTTP(recStart, reqStart)
	respStart := recStart.Result()
	if respStart.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 from /auth/google/start, got %d", respStart.StatusCode)
	}
	loc, _ := url.Parse(respStart.Header.Get("Location"))
	state := loc.Query().Get("state")
	nonce := loc.Query().Get("nonce")

	google.claims = googleIDTokenClaims{
		Issuer:        "https://accounts.google.com",
		Audience:      "test-client-id",
		ExpiresAt:     time.Now().Add(time.Hour).Unix(),
		Nonce:         nonce,
		Email:         email,
		EmailVerified: true,
		Name:          "Test User",
		HostedDomain:  hd,
	}

	// 2. Callback
	recCB := httptest.NewRecorder()
	reqCB := httptest.NewRequest(http.MethodGet, "/auth/google/callback?code=mock-code&state="+url.QueryEscape(state), nil)
	for _, c := range respStart.Cookies() {
		reqCB.AddCookie(c)
	}
	h.ServeHTTP(recCB, reqCB)
	return recCB.Result()
}

func TestGoogleSSOWebFlowAndStrictHDVerification(t *testing.T) {
	google := newMockGoogleOIDC(t)
	h, _, _ := newTestSSOServer(t, google, []string{"workspace.example"}, true)

	// Unauthenticated HTML redirects to /auth/login
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), "/auth/login?next=") {
		t.Fatalf("expected 302 to /auth/login, got %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// Unauthenticated JSON returns 401
	recJSON := httptest.NewRecorder()
	h.ServeHTTP(recJSON, httptest.NewRequest(http.MethodGet, "/graph.json", nil))
	if recJSON.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for /graph.json, got %d", recJSON.Code)
	}

	// Empty hd MUST be rejected for domain rules even if email ends with @workspace.example
	respEmptyHD := performOIDCLogin(t, h, google, "spoof@workspace.example", "")
	if respEmptyHD.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when hd claim is empty for domain allowlist, got %d", respEmptyHD.StatusCode)
	}

	// Valid Workspace hd succeeds
	respOK := performOIDCLogin(t, h, google, "member@workspace.example", "workspace.example")
	if respOK.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 on valid workspace login, got %d", respOK.StatusCode)
	}
	var sessCookie *http.Cookie
	for _, c := range respOK.Cookies() {
		if c.Name == webSessionCookieName && c.Value != "" {
			sessCookie = c
		}
	}
	if sessCookie == nil {
		t.Fatalf("expected %s cookie after login", webSessionCookieName)
	}

	// Authenticated GET / returns 200
	recHome := httptest.NewRecorder()
	reqHome := httptest.NewRequest(http.MethodGet, "/", nil)
	reqHome.AddCookie(sessCookie)
	h.ServeHTTP(recHome, reqHome)
	if recHome.Code != http.StatusOK {
		t.Fatalf("expected 200 for authenticated /, got %d", recHome.Code)
	}

	// Logout invalidates session
	recOut := httptest.NewRecorder()
	reqOut := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	reqOut.AddCookie(sessCookie)
	h.ServeHTTP(recOut, reqOut)
	if recOut.Code != http.StatusFound {
		t.Fatalf("expected 302 on logout, got %d", recOut.Code)
	}
	recAfter := httptest.NewRecorder()
	reqAfter := httptest.NewRequest(http.MethodGet, "/", nil)
	reqAfter.AddCookie(sessCookie)
	h.ServeHTTP(recAfter, reqAfter)
	if recAfter.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect after logout, got %d", recAfter.Code)
	}
}

func TestMCPOAuth21ConsentPKCERefreshAndScopeEnforcement(t *testing.T) {
	google := newMockGoogleOIDC(t)
	h, _, mgr := newTestSSOServer(t, google, []string{"workspace.example"}, true)

	// 1. Discovery endpoints
	recPR := httptest.NewRecorder()
	h.ServeHTTP(recPR, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource/mcp", nil))
	if recPR.Code != http.StatusOK || !strings.Contains(recPR.Body.String(), `"authorization_servers"`) {
		t.Fatalf("protected resource metadata failed: %d %s", recPR.Code, recPR.Body.String())
	}
	recAS := httptest.NewRecorder()
	h.ServeHTTP(recAS, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil))
	if recAS.Code != http.StatusOK || !strings.Contains(recAS.Body.String(), `"token_endpoint_auth_methods_supported":["none"]`) {
		t.Fatalf("authorization server metadata failed: %d %s", recAS.Code, recAS.Body.String())
	}

	// 2. Unauthenticated /mcp returns 401 with RFC 9728 WWW-Authenticate
	recMCP := httptest.NewRecorder()
	h.ServeHTTP(recMCP, httptest.NewRequest(http.MethodPost, "/mcp", nil))
	if recMCP.Code != http.StatusUnauthorized || !strings.Contains(recMCP.Header().Get("WWW-Authenticate"), "resource_metadata=") {
		t.Fatalf("expected 401 with resource_metadata, got %d %q", recMCP.Code, recMCP.Header().Get("WWW-Authenticate"))
	}

	// 3. DCR rejects non-loopback HTTP redirect_uri
	recBadDCR := httptest.NewRecorder()
	h.ServeHTTP(recBadDCR, httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{"client_name":"Bad","redirect_uris":["http://evil.example/cb"]}`)))
	if recBadDCR.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-loopback http redirect_uri, got %d", recBadDCR.Code)
	}

	// 4. DCR succeeds for loopback redirect_uri
	recDCR := httptest.NewRecorder()
	h.ServeHTTP(recDCR, httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{"client_name":"Test MCP Client","redirect_uris":["http://127.0.0.1:9999/cb"]}`)))
	if recDCR.Code != http.StatusCreated {
		t.Fatalf("expected 201 from /oauth/register, got %d %s", recDCR.Code, recDCR.Body.String())
	}
	var dcrResp struct {
		ClientID string `json:"client_id"`
	}
	_ = json.Unmarshal(recDCR.Body.Bytes(), &dcrResp)

	// 5. Sign in as configured co-author alice@partner.example (no hd needed for configured author)
	respLogin := performOIDCLogin(t, h, google, "alice@partner.example", "")
	if respLogin.StatusCode != http.StatusFound {
		t.Fatalf("expected configured author login to succeed, got %d", respLogin.StatusCode)
	}
	var sessCookie *http.Cookie
	for _, c := range respLogin.Cookies() {
		if c.Name == webSessionCookieName && c.Value != "" {
			sessCookie = c
		}
	}

	// 6. GET /oauth/authorize MUST render consent page (200), NEVER auto-redirect with code
	verifier := "test-pkce-verifier-0123456789abcdefghijklmnopqrstuvwxyz"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authQ := url.Values{
		"client_id":             {dcrResp.ClientID},
		"redirect_uri":          {"http://127.0.0.1:9999/cb"},
		"response_type":         {"code"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {"xyz123"},
		"scope":                 {"read"},
	}
	recConsent := httptest.NewRecorder()
	reqConsent := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+authQ.Encode(), nil)
	reqConsent.AddCookie(sessCookie)
	h.ServeHTTP(recConsent, reqConsent)
	if recConsent.Code != http.StatusOK {
		t.Fatalf("expected 200 consent page on GET /oauth/authorize, got %d", recConsent.Code)
	}
	if !strings.Contains(recConsent.Body.String(), "Test MCP Client") || !strings.Contains(recConsent.Body.String(), "http://127.0.0.1:9999/cb") {
		t.Fatalf("consent page missing client_name or redirect_uri")
	}
	reCSRF := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`)
	m := reCSRF.FindStringSubmatch(recConsent.Body.String())
	if len(m) != 2 {
		t.Fatalf("consent page missing csrf_token")
	}
	csrfToken := m[1]

	// 7. POST /oauth/authorize without CSRF cookie MUST fail 403
	form := url.Values{
		"csrf_token":            {csrfToken},
		"client_id":             {dcrResp.ClientID},
		"redirect_uri":          {"http://127.0.0.1:9999/cb"},
		"response_type":         {"code"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {"xyz123"},
		"scope":                 {"read"},
		"decision":              {"approve"},
	}
	recNoCSRF := httptest.NewRecorder()
	reqNoCSRF := httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(form.Encode()))
	reqNoCSRF.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqNoCSRF.AddCookie(sessCookie)
	h.ServeHTTP(recNoCSRF, reqNoCSRF)
	if recNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF cookie, got %d", recNoCSRF.Code)
	}

	// 8. POST /oauth/authorize with valid CSRF cookie issues auth code
	recApprove := httptest.NewRecorder()
	reqApprove := httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(form.Encode()))
	reqApprove.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqApprove.AddCookie(sessCookie)
	for _, c := range recConsent.Result().Cookies() {
		reqApprove.AddCookie(c)
	}
	h.ServeHTTP(recApprove, reqApprove)
	if recApprove.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect with code, got %d %s", recApprove.Code, recApprove.Body.String())
	}
	cbURL, _ := url.Parse(recApprove.Header().Get("Location"))
	code := cbURL.Query().Get("code")
	if code == "" || cbURL.Query().Get("state") != "xyz123" {
		t.Fatalf("unexpected callback URL: %s", cbURL.String())
	}

	// 9. Exchange code for access + refresh tokens
	tokForm := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {dcrResp.ClientID},
		"code":          {code},
		"redirect_uri":  {"http://127.0.0.1:9999/cb"},
		"code_verifier": {verifier},
	}
	recTok := httptest.NewRecorder()
	reqTok := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokForm.Encode()))
	reqTok.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(recTok, reqTok)
	if recTok.Code != http.StatusOK {
		t.Fatalf("expected 200 from /oauth/token, got %d %s", recTok.Code, recTok.Body.String())
	}
	var tokResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		Scope        string `json:"scope"`
	}
	_ = json.Unmarshal(recTok.Body.Bytes(), &tokResp)
	if tokResp.AccessToken == "" || tokResp.RefreshToken == "" || tokResp.Scope != "read" {
		t.Fatalf("unexpected token response: %+v", tokResp)
	}

	// 10. Scope intersection: alice has full write scopes, but token has scope=read only!
	authAuthor, err := mgr.authenticateMCPBearer(context.Background(), tokResp.AccessToken)
	if err != nil {
		t.Fatalf("authenticateMCPBearer: %v", err)
	}
	if !authAuthor.CanRead() || authAuthor.CanWriteChapter("01-intro") || authAuthor.CanWriteOntology() {
		t.Fatalf("expected read-only intersected scopes, got %+v", authAuthor.Scopes)
	}

	// 11. Atomic refresh rotation: first rotation succeeds, replay fails
	refForm := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {dcrResp.ClientID},
		"refresh_token": {tokResp.RefreshToken},
	}
	recRef1 := httptest.NewRecorder()
	reqRef1 := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(refForm.Encode()))
	reqRef1.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(recRef1, reqRef1)
	if recRef1.Code != http.StatusOK {
		t.Fatalf("expected 200 on first refresh rotation, got %d %s", recRef1.Code, recRef1.Body.String())
	}
	recRefReplay := httptest.NewRecorder()
	reqRefReplay := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(refForm.Encode()))
	reqRefReplay.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(recRefReplay, reqRefReplay)
	if recRefReplay.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid_grant on refresh token replay, got %d", recRefReplay.Code)
	}
}
