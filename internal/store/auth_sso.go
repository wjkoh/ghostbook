package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	MaxActiveOAuthClients = 500
	oauthTimeLayout       = "2006-01-02T15:04:05.000Z"
)

var (
	ErrOAuthClientLimitReached = errors.New("oauth dynamic client registration limit reached")
	ErrOAuthInvalidGrant       = errors.New("invalid or expired oauth grant")
)

type WebSession struct {
	SessionHash string
	Email       string
	DisplayName string
	AuthorID    string
	ExpiresAt   time.Time
}

type OAuthClient struct {
	ClientID     string
	ClientName   string
	RedirectURIs []string
	ExpiresAt    time.Time
}

type OAuthAuthCode struct {
	CodeHash      string
	ClientID      string
	RedirectURI   string
	CodeChallenge string
	Scope         string
	Email         string
	DisplayName   string
	AuthorID      string
	ExpiresAt     time.Time
}

type OAuthToken struct {
	TokenHash   string
	TokenType   string // "access" or "refresh"
	ClientID    string
	Email       string
	DisplayName string
	AuthorID    string
	Scope       string
	ExpiresAt   time.Time
}

// HashOpaqueToken returns the lowercase SHA-256 hex digest of an opaque secret token.
func HashOpaqueToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func formatOAuthTime(t time.Time) string {
	return t.UTC().Format(oauthTimeLayout)
}

func parseOAuthTime(raw string) time.Time {
	t, err := time.Parse(oauthTimeLayout, raw)
	if err == nil {
		return t
	}
	t, _ = time.Parse(time.RFC3339Nano, raw)
	return t
}

// GetAuthorByEmail returns the active (non-revoked) author matching email case-insensitively.
func (s *Store) GetAuthorByEmail(ctx context.Context, email string) (*Author, error) {
	norm := strings.ToLower(strings.TrimSpace(email))
	if norm == "" {
		return nil, ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var a Author
	var scopesJSON, prefixesJSON string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, display_name, git_email, role_badge, revoked, scopes_json, allowed_chapter_prefixes_json
		FROM authors
		WHERE lower(trim(git_email)) = ? AND revoked = 0
		LIMIT 1
	`, norm).Scan(&a.ID, &a.DisplayName, &a.GitEmail, &a.RoleBadge, &a.Revoked, &scopesJSON, &prefixesJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	scopes, err := unmarshalAuthorScopesJSON(scopesJSON)
	if err != nil {
		return nil, fmt.Errorf("decode author scopes for %s: %w", a.ID, err)
	}
	prefixes, err := unmarshalAllowedChapterPrefixesJSON(prefixesJSON)
	if err != nil {
		return nil, fmt.Errorf("decode author chapter prefixes for %s: %w", a.ID, err)
	}
	a.Scopes = scopes
	a.AllowedChapterPrefixes = prefixes
	return &a, nil
}

// CreateWebSession stores a hashed web SSO session and prunes expired sessions.
func (s *Store) CreateWebSession(ctx context.Context, sess WebSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	nowStr := formatOAuthTime(time.Now())
	_, _ = s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE expires_at <= ? OR revoked = 1`, nowStr)

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO web_sessions (session_hash, email, display_name, author_id, expires_at, revoked)
		VALUES (?, ?, ?, ?, ?, 0)
	`, sess.SessionHash, strings.ToLower(strings.TrimSpace(sess.Email)), sess.DisplayName, sess.AuthorID, formatOAuthTime(sess.ExpiresAt))
	return err
}

// GetWebSession returns the active, unexpired web session matching sessionHash.
func (s *Store) GetWebSession(ctx context.Context, sessionHash string) (*WebSession, error) {
	if sessionHash == "" {
		return nil, ErrUnauthorized
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	nowStr := formatOAuthTime(time.Now())
	var sess WebSession
	var expStr string
	err := s.db.QueryRowContext(ctx, `
		SELECT session_hash, email, display_name, author_id, expires_at
		FROM web_sessions
		WHERE session_hash = ? AND revoked = 0 AND expires_at > ?
	`, sessionHash, nowStr).Scan(&sess.SessionHash, &sess.Email, &sess.DisplayName, &sess.AuthorID, &expStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	sess.ExpiresAt = parseOAuthTime(expStr)
	return &sess, nil
}

// DeleteWebSession removes a web session by hash.
func (s *Store) DeleteWebSession(ctx context.Context, sessionHash string) error {
	if sessionHash == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE session_hash = ?`, sessionHash)
	return err
}

// CreateOAuthClient registers a bounded, expiring Dynamic Client Registration record.
func (s *Store) CreateOAuthClient(ctx context.Context, client OAuthClient) error {
	urisJSON, err := json.Marshal(client.RedirectURIs)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	nowStr := formatOAuthTime(time.Now())
	if _, err := s.db.ExecContext(ctx, `DELETE FROM oauth_clients WHERE expires_at <= ?`, nowStr); err != nil {
		return err
	}

	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM oauth_clients`).Scan(&count); err != nil {
		return err
	}
	if count >= MaxActiveOAuthClients {
		return ErrOAuthClientLimitReached
	}

	_, err = s.db.ExecContext(ctx, `
		INSERT INTO oauth_clients (client_id, client_name, redirect_uris_json, expires_at)
		VALUES (?, ?, ?, ?)
	`, client.ClientID, client.ClientName, string(urisJSON), formatOAuthTime(client.ExpiresAt))
	return err
}

// GetOAuthClient returns an unexpired OAuth client by client_id.
func (s *Store) GetOAuthClient(ctx context.Context, clientID string) (*OAuthClient, error) {
	if clientID == "" {
		return nil, ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	nowStr := formatOAuthTime(time.Now())
	var c OAuthClient
	var urisJSON, expStr string
	err := s.db.QueryRowContext(ctx, `
		SELECT client_id, client_name, redirect_uris_json, expires_at
		FROM oauth_clients
		WHERE client_id = ? AND expires_at > ?
	`, clientID, nowStr).Scan(&c.ClientID, &c.ClientName, &urisJSON, &expStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(urisJSON), &c.RedirectURIs); err != nil {
		return nil, err
	}
	c.ExpiresAt = parseOAuthTime(expStr)
	return &c, nil
}

// CreateOAuthAuthCode stores a single-use authorization code and prunes expired codes.
func (s *Store) CreateOAuthAuthCode(ctx context.Context, code OAuthAuthCode) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	nowStr := formatOAuthTime(time.Now())
	_, _ = s.db.ExecContext(ctx, `DELETE FROM oauth_auth_codes WHERE expires_at <= ? OR used = 1`, nowStr)

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO oauth_auth_codes (
			code_hash, client_id, redirect_uri, code_challenge, scope,
			email, display_name, author_id, expires_at, used
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0)
	`, code.CodeHash, code.ClientID, code.RedirectURI, code.CodeChallenge, code.Scope,
		strings.ToLower(strings.TrimSpace(code.Email)), code.DisplayName, code.AuthorID, formatOAuthTime(code.ExpiresAt))
	return err
}

// ConsumeOAuthAuthCode atomically marks an unexpired, unused auth code as used and returns it.
func (s *Store) ConsumeOAuthAuthCode(ctx context.Context, codeHash string) (*OAuthAuthCode, error) {
	if codeHash == "" {
		return nil, ErrOAuthInvalidGrant
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	nowStr := formatOAuthTime(time.Now())
	res, err := tx.ExecContext(ctx, `
		UPDATE oauth_auth_codes
		SET used = 1
		WHERE code_hash = ? AND used = 0 AND expires_at > ?
	`, codeHash, nowStr)
	if err != nil {
		return nil, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected != 1 {
		return nil, ErrOAuthInvalidGrant
	}

	var c OAuthAuthCode
	var expStr string
	err = tx.QueryRowContext(ctx, `
		SELECT code_hash, client_id, redirect_uri, code_challenge, scope, email, display_name, author_id, expires_at
		FROM oauth_auth_codes
		WHERE code_hash = ?
	`, codeHash).Scan(&c.CodeHash, &c.ClientID, &c.RedirectURI, &c.CodeChallenge, &c.Scope,
		&c.Email, &c.DisplayName, &c.AuthorID, &expStr)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	c.ExpiresAt = parseOAuthTime(expStr)
	return &c, nil
}

// IssueOAuthTokenPair inserts an access token and refresh token atomically in a single transaction.
func (s *Store) IssueOAuthTokenPair(ctx context.Context, accessTok, refreshTok OAuthToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	nowStr := formatOAuthTime(time.Now())
	if _, err := tx.ExecContext(ctx, `DELETE FROM oauth_tokens WHERE expires_at <= ?`, nowStr); err != nil {
		return err
	}
	for _, tok := range []OAuthToken{accessTok, refreshTok} {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO oauth_tokens (token_hash, token_type, client_id, email, display_name, author_id, scope, expires_at, revoked)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)
		`, tok.TokenHash, tok.TokenType, tok.ClientID, strings.ToLower(strings.TrimSpace(tok.Email)),
			tok.DisplayName, tok.AuthorID, tok.Scope, formatOAuthTime(tok.ExpiresAt)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetOAuthAccessToken returns an active, unexpired access token by hash.
func (s *Store) GetOAuthAccessToken(ctx context.Context, tokenHash string) (*OAuthToken, error) {
	if tokenHash == "" {
		return nil, ErrUnauthorized
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	nowStr := formatOAuthTime(time.Now())
	var tok OAuthToken
	var expStr string
	err := s.db.QueryRowContext(ctx, `
		SELECT token_hash, token_type, client_id, email, display_name, author_id, scope, expires_at
		FROM oauth_tokens
		WHERE token_hash = ? AND token_type = 'access' AND revoked = 0 AND expires_at > ?
	`, tokenHash, nowStr).Scan(&tok.TokenHash, &tok.TokenType, &tok.ClientID,
		&tok.Email, &tok.DisplayName, &tok.AuthorID, &tok.Scope, &expStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	tok.ExpiresAt = parseOAuthTime(expStr)
	return &tok, nil
}

// ConsumeOAuthRefreshToken atomically revokes an active refresh token for clientID and inserts
// the rotated access+refresh token pair in a single SQLite transaction.
func (s *Store) ConsumeOAuthRefreshToken(
	ctx context.Context,
	refreshHash string,
	clientID string,
	newAccessHash string,
	newAccessExp time.Time,
	newRefreshHash string,
	newRefreshExp time.Time,
) (*OAuthToken, error) {
	if refreshHash == "" || clientID == "" {
		return nil, ErrOAuthInvalidGrant
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	nowStr := formatOAuthTime(time.Now())
	res, err := tx.ExecContext(ctx, `
		UPDATE oauth_tokens
		SET revoked = 1
		WHERE token_hash = ? AND token_type = 'refresh' AND client_id = ? AND revoked = 0 AND expires_at > ?
	`, refreshHash, clientID, nowStr)
	if err != nil {
		return nil, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected != 1 {
		return nil, ErrOAuthInvalidGrant
	}

	var prev OAuthToken
	var expStr string
	err = tx.QueryRowContext(ctx, `
		SELECT token_hash, token_type, client_id, email, display_name, author_id, scope, expires_at
		FROM oauth_tokens
		WHERE token_hash = ?
	`, refreshHash).Scan(&prev.TokenHash, &prev.TokenType, &prev.ClientID,
		&prev.Email, &prev.DisplayName, &prev.AuthorID, &prev.Scope, &expStr)
	if err != nil {
		return nil, err
	}
	prev.ExpiresAt = parseOAuthTime(expStr)

	for _, nextTok := range []OAuthToken{
		{
			TokenHash:   newAccessHash,
			TokenType:   "access",
			ClientID:    prev.ClientID,
			Email:       prev.Email,
			DisplayName: prev.DisplayName,
			AuthorID:    prev.AuthorID,
			Scope:       prev.Scope,
			ExpiresAt:   newAccessExp,
		},
		{
			TokenHash:   newRefreshHash,
			TokenType:   "refresh",
			ClientID:    prev.ClientID,
			Email:       prev.Email,
			DisplayName: prev.DisplayName,
			AuthorID:    prev.AuthorID,
			Scope:       prev.Scope,
			ExpiresAt:   newRefreshExp,
		},
	} {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO oauth_tokens (token_hash, token_type, client_id, email, display_name, author_id, scope, expires_at, revoked)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)
		`, nextTok.TokenHash, nextTok.TokenType, nextTok.ClientID, nextTok.Email,
			nextTok.DisplayName, nextTok.AuthorID, nextTok.Scope, formatOAuthTime(nextTok.ExpiresAt)); err != nil {
			return nil, fmt.Errorf("insert rotated %s token: %w", nextTok.TokenType, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &prev, nil
}

// IntersectAuthorScopes returns a shallow copy of author whose Scopes are restricted to
// the intersection of author.EffectiveScopes() and the space-delimited OAuth token scopes.
func IntersectAuthorScopes(author *Author, tokenScope string) *Author {
	if author == nil {
		return nil
	}
	clone := *author
	rawFields := strings.Fields(strings.ToLower(strings.TrimSpace(tokenScope)))
	if len(rawFields) == 0 {
		clone.Scopes = []string{ScopeRead}
		return &clone
	}
	allowed := make(map[string]bool, len(rawFields))
	for _, f := range rawFields {
		if validAuthorScopes[f] {
			allowed[f] = true
		}
	}
	var intersected []string
	for _, s := range []string{ScopeRead, ScopeWriteChapters, ScopeWriteOntology} {
		if allowed[s] && author.HasScope(s) {
			intersected = append(intersected, s)
		}
	}
	if len(intersected) == 0 {
		// Fail closed: set a sentinel non-empty slice that grants no valid scope.
		clone.Scopes = []string{"none"}
		return &clone
	}
	clone.Scopes = intersected
	return &clone
}
