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
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/server"
	"github.com/wjkoh/ghostbook/internal/store"
)

type mockGoogleOIDC struct {
	srv      *httptest.Server
	privKey  *rsa.PrivateKey
	kid      string
	issuer   string
	clientID string

	nextClaims map[string]any
}

func newMockGoogleOIDC(t *testing.T, clientID string) *mockGoogleOIDC {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	m := &mockGoogleOIDC{
		privKey:  priv,
		kid:      "test-kid-1",
		clientID: clientID,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		eBytes := big.NewInt(int64(m.privKey.PublicKey.E)).Bytes()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{
				{
					"kty": "RSA",
					"kid": m.kid,
					"alg": "RS256",
					"use": "sig",
					"n":   base64.RawURLEncoding.EncodeToString(m.privKey.PublicKey.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(eBytes),
				},
			},
		})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		redir, _ := url.Parse(q.Get("redirect_uri"))
		rq := redir.Query()
		rq.Set("code", "mock-google-code-"+q.Get("nonce"))
		rq.Set("state", q.Get("state"))
		redir.RawQuery = rq.Encode()
		http.Redirect(w, r, redir.String(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		code := r.FormValue("code")
		nonce := strings.TrimPrefix(code, "mock-google-code-")
		claims := map[string]any{
			"iss":            m.issuer,
			"aud":            m.clientID,
			"sub":            "google-sub-123",
			"email":          "alice@example.org",
			"email_verified": true,
			"name":           "Alice Example",
			"hd":             "example.org",
			"nonce":          nonce,
			"iat":            time.Now().UTC().Unix(),
			"exp":            time.Now().UTC().Add(10 * time.Minute).Unix(),
		}
		for k, v := range m.nextClaims {
			claims[k] = v
		}
		idToken := m.signJWT(t, claims)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "mock-google-access",
			"id_token":     idToken,
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	})
	m.srv = httptest.NewServer(mux)
	m.issuer = m.srv.URL
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockGoogleOIDC) signJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": m.kid})
	payJSON, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, m.privKey, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestGoogleSSO_ConfigValidation(t *testing.T) {
	if err := (server.AuthConfig{Mode: ""}).Validate(""); err != nil {
		t.Fatalf("empty mode should be valid: %v", err)
	}
	if err := (server.AuthConfig{Mode: "open"}).Validate(""); err != nil {
		t.Fatalf("open mode should be valid: %v", err)
	}
	if err := (server.AuthConfig{Mode: "bogus"}).Validate("https://book.example.org"); err == nil {
		t.Fatal("expected error for invalid mode")
	}
	if err := (server.AuthConfig{Mode: "google-sso"}).Validate("https://book.example.org"); err == nil {
		t.Fatal("expected error for missing client id/secret")
	}
	if err := (server.AuthConfig{
		Mode:               "google-sso",
		GoogleClientID:     "cid",
		GoogleClientSecret: "csec",
	}).Validate("http://public.example.org"); err == nil {
		t.Fatal("expected error for non-https non-loopback base-url")
	}
	if err := (server.AuthConfig{
		Mode:               "google-sso",
		GoogleClientID:     "cid",
		GoogleClientSecret: "csec",
	}).Validate("http://127.0.0.1:8080"); err != nil {
		t.Fatalf("loopback base-url should be valid: %v", err)
	}
	if err := (server.AuthConfig{
		Mode:               "google-sso",
		GoogleClientID:     "cid",
		GoogleClientSecret: "csec",
	}).Validate("https://book.example.org"); err != nil {
		t.Fatalf("https base-url should be valid: %v", err)
	}
}

func TestGoogleSSO_WebAndMCPOAuth21EndToEnd(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "ghostbook.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Add an external partner co-author (not on example.org).
	partner, err := st.UpsertAuthor(context.Background(), store.AuthorConfig{
		ID:          "partner",
		DisplayName: "Partner Writer",
		Email:       "partner@example.net",
	})
	if err != nil {
		t.Fatalf("upsert partner: %v", err)
	}

	mockIdP := newMockGoogleOIDC(t, "test-google-client-id")

	// Start server on 127.0.0.1 and set BaseURL to its actual URL.
	var handler http.Handler
	gbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r)
	}))
	defer gbSrv.Close()

	eng2, err := engine.NewBookEngine(filepath.Join(tmp, "book"), st, gbSrv.URL)
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}

	handler = server.NewHTTPHandler(eng2, server.HTTPHandlerOptions{
		Auth: server.AuthConfig{
			Mode:                         server.AuthModeGoogleSSO,
			GoogleClientID:               "test-google-client-id",
			GoogleClientSecret:           "test-google-client-secret",
			GoogleAllowedDomains:         []string{"example.org"},
			GoogleAllowConfiguredAuthors: true,
			AllowBearerTokens:            true,
			AllowURLEmbeddedTokens:       false,
			GoogleAuthURL:                mockIdP.srv.URL + "/authorize",
			GoogleTokenURL:               mockIdP.srv.URL + "/token",
			GoogleJWKSURL:                mockIdP.srv.URL + "/jwks",
			GoogleIssuer:                 mockIdP.issuer,
		},
	})

	// 1. Unauthenticated HTML request redirects to /auth/login.
	noFollowClient := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := noFollowClient.Get(gbSrv.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "/auth/login?next=") {
		t.Fatalf("expected 302 to /auth/login, got %d location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}

	// 2. Unauthenticated JSON request returns 401.
	resp, err = noFollowClient.Get(gbSrv.URL + "/graph.json")
	if err != nil {
		t.Fatalf("GET /graph.json: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for /graph.json, got %d", resp.StatusCode)
	}

	// 3. Public allowlist: /healthz and OAuth discovery endpoints work without session.
	for _, path := range []string{"/healthz", "/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server"} {
		r, err := noFollowClient.Get(gbSrv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for %s, got %d", path, r.StatusCode)
		}
	}

	// 4. Unauthenticated /mcp returns 401 with RFC 9728 WWW-Authenticate header.
	resp, err = noFollowClient.Post(gbSrv.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /mcp: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for /mcp, got %d", resp.StatusCode)
	}
	if !strings.Contains(resp.Header.Get("WWW-Authenticate"), "/.well-known/oauth-protected-resource") {
		t.Fatalf("missing RFC 9728 WWW-Authenticate header: %q", resp.Header.Get("WWW-Authenticate"))
	}

	// 5. URL-embedded /u/<email>:<secret>/mcp is disabled in google-sso mode.
	resp, err = noFollowClient.Post(gbSrv.URL+"/u/"+partner.GitEmail+":"+partner.SecretKey+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /u/.../mcp: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for /u/.../mcp in google-sso mode, got %d", resp.StatusCode)
	}

	// 6. Disallowed email gets 403 Forbidden.
	mockIdP.nextClaims = map[string]any{
		"email":          "outsider@unauthorized.example",
		"email_verified": true,
		"hd":             "unauthorized.example",
	}
	jarDisallowed, _ := cookiejar.New(nil)
	clientDisallowed := &http.Client{Jar: jarDisallowed}
	resp, err = clientDisallowed.Get(gbSrv.URL + "/auth/google/start?next=/")
	if err != nil {
		t.Fatalf("disallowed login: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed email, got %d", resp.StatusCode)
	}

	// 7. Allowed configured co-author email (@example.net) succeeds via Google OIDC.
	mockIdP.nextClaims = map[string]any{
		"email":          "partner@example.net",
		"email_verified": true,
		"name":           "Partner Writer",
		"hd":             "",
	}
	jar, _ := cookiejar.New(nil)
	authedClient := &http.Client{Jar: jar}
	resp, err = authedClient.Get(gbSrv.URL + "/auth/google/start?next=/")
	if err != nil {
		t.Fatalf("allowed login: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after Google OIDC login, got %d", resp.StatusCode)
	}

	// 8. Dynamic Client Registration (RFC 7591).
	regResp, err := http.Post(gbSrv.URL+"/oauth/register", "application/json", strings.NewReader(`{
		"client_name": "Test MCP Client",
		"redirect_uris": ["http://127.0.0.1:49999/callback"],
		"token_endpoint_auth_method": "none"
	}`))
	if err != nil {
		t.Fatalf("POST /oauth/register: %v", err)
	}
	defer regResp.Body.Close()
	if regResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 from /oauth/register, got %d", regResp.StatusCode)
	}
	var regData struct {
		ClientID string `json:"client_id"`
	}
	if err := json.NewDecoder(regResp.Body).Decode(&regData); err != nil || regData.ClientID == "" {
		t.Fatalf("decode client_id: %v", err)
	}

	// 9. /oauth/authorize with active session mints single-use code.
	verifier := "test-pkce-verifier-0123456789abcdefghijklmnopqrstuvwxyz"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authedNoFollow := &http.Client{
		Jar: jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	authzURL := gbSrv.URL + "/oauth/authorize?client_id=" + url.QueryEscape(regData.ClientID) +
		"&redirect_uri=" + url.QueryEscape("http://127.0.0.1:49999/callback") +
		"&response_type=code&code_challenge=" + url.QueryEscape(challenge) +
		"&code_challenge_method=S256&state=xyz123"
	authzResp, err := authedNoFollow.Get(authzURL)
	if err != nil {
		t.Fatalf("GET /oauth/authorize: %v", err)
	}
	authzResp.Body.Close()
	if authzResp.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 from /oauth/authorize, got %d", authzResp.StatusCode)
	}
	loc, _ := url.Parse(authzResp.Header.Get("Location"))
	code := loc.Query().Get("code")
	if code == "" || loc.Query().Get("state") != "xyz123" {
		t.Fatalf("unexpected authorize redirect: %s", authzResp.Header.Get("Location"))
	}

	// 10. Exchange authorization code + PKCE verifier for access + refresh tokens.
	tokForm := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {regData.ClientID},
		"code":          {code},
		"redirect_uri":  {"http://127.0.0.1:49999/callback"},
		"code_verifier": {verifier},
	}
	tokResp, err := http.PostForm(gbSrv.URL+"/oauth/token", tokForm)
	if err != nil {
		t.Fatalf("POST /oauth/token: %v", err)
	}
	defer tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /oauth/token, got %d", tokResp.StatusCode)
	}
	var tokData struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		TokenType    string `json:"token_type"`
	}
	if err := json.NewDecoder(tokResp.Body).Decode(&tokData); err != nil || tokData.AccessToken == "" || tokData.RefreshToken == "" {
		t.Fatalf("decode token response: %v", err)
	}

	// 11. Refresh token rotation.
	refResp, err := http.PostForm(gbSrv.URL+"/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {regData.ClientID},
		"refresh_token": {tokData.RefreshToken},
	})
	if err != nil {
		t.Fatalf("POST /oauth/token refresh: %v", err)
	}
	defer refResp.Body.Close()
	if refResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from refresh_token grant, got %d", refResp.StatusCode)
	}
	var refData struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.NewDecoder(refResp.Body).Decode(&refData); err != nil || refData.AccessToken == "" {
		t.Fatalf("decode refresh response: %v", err)
	}
	// Old refresh token must now fail.
	oldRefResp, err := http.PostForm(gbSrv.URL+"/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {regData.ClientID},
		"refresh_token": {tokData.RefreshToken},
	})
	if err != nil {
		t.Fatalf("POST /oauth/token old refresh: %v", err)
	}
	oldRefResp.Body.Close()
	if oldRefResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for reused refresh_token, got %d", oldRefResp.StatusCode)
	}

	// 12. Revoking author invalidates both web session and OAuth access token.
	if err := st.RevokeAuthor(context.Background(), partner.ID); err != nil {
		t.Fatalf("revoke author: %v", err)
	}
	revokedWebResp, err := authedNoFollow.Get(gbSrv.URL + "/")
	if err != nil {
		t.Fatalf("GET / after revoke: %v", err)
	}
	revokedWebResp.Body.Close()
	if revokedWebResp.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 redirect after author revocation, got %d", revokedWebResp.StatusCode)
	}
	mcpReq, _ := http.NewRequest(http.MethodPost, gbSrv.URL+"/mcp", strings.NewReader(`{}`))
	mcpReq.Header.Set("Authorization", "Bearer "+refData.AccessToken)
	mcpResp, err := http.DefaultClient.Do(mcpReq)
	if err != nil {
		t.Fatalf("POST /mcp after revoke: %v", err)
	}
	mcpResp.Body.Close()
	if mcpResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for /mcp after author revocation, got %d", mcpResp.StatusCode)
	}
}
