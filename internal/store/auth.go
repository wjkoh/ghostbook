package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type WebSession struct {
	SessionHash string
	Email       string
	DisplayName string
	AuthorID    string
	CreatedAt   time.Time
	ExpiresAt   time.Time
	Revoked     bool
}

type OAuthClient struct {
	ClientID                string
	ClientSecretHash        string
	ClientName              string
	RedirectURIs            []string
	TokenEndpointAuthMethod string
	CreatedAt               time.Time
}

type OAuthAuthCode struct {
	CodeHash      string
	ClientID      string
	RedirectURI   string
	CodeChallenge string
	Email         string
	DisplayName   string
	AuthorID      string
	Scope         string
	Resource      string
	ExpiresAt     time.Time
	Used          bool
	CreatedAt     time.Time
}

type OAuthToken struct {
	TokenHash   string
	TokenType   string // "access" or "refresh"
	ClientID    string
	Email       string
	DisplayName string
	AuthorID    string
	Scope       string
	Resource    string
	ExpiresAt   time.Time
	Revoked     bool
	CreatedAt   time.Time
}

// GetActiveAuthorByEmail returns the non-revoked co-author matching the given email (case-insensitive).
func (s *Store) GetActiveAuthorByEmail(ctx context.Context, email string) (*Author, error) {
	cleaned := strings.ToLower(strings.TrimSpace(email))
	if cleaned == "" {
		return nil, ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var a Author
	var revoked int
	var scopesRaw, prefixesRaw string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, display_name, git_email, role_badge, secret_key, revoked, invite_sent_at, invite_message_id, scopes_json, allowed_chapter_prefixes_json
		FROM authors
		WHERE LOWER(git_email) = ?
		LIMIT 1`, cleaned).Scan(
		&a.ID, &a.DisplayName, &a.GitEmail, &a.RoleBadge, &a.SecretKey, &revoked,
		&a.InviteSentAt, &a.InviteMessageID, &scopesRaw, &prefixesRaw,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	a.Revoked = revoked != 0
	scopes, err := unmarshalStringSliceJSON(scopesRaw)
	if err != nil {
		return nil, err
	}
	prefixes, err := unmarshalStringSliceJSON(prefixesRaw)
	if err != nil {
		return nil, err
	}
	a.Scopes = scopes
	a.AllowedChapterPrefixes = prefixes
	if a.Revoked {
		return nil, ErrTokenRevoked
	}
	return &a, nil
}

func (s *Store) CreateWebSession(ctx context.Context, sess WebSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	created := sess.CreatedAt.UTC()
	if created.IsZero() {
		created = now
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO web_sessions (session_hash, email, display_name, author_id, created_at, expires_at, revoked)
		VALUES (?, ?, ?, ?, ?, ?, 0)`,
		sess.SessionHash,
		strings.ToLower(strings.TrimSpace(sess.Email)),
		strings.TrimSpace(sess.DisplayName),
		strings.TrimSpace(sess.AuthorID),
		created.Format(time.RFC3339Nano),
		sess.ExpiresAt.UTC().Format(time.RFC3339Nano),
	)
	return err
}

func (s *Store) GetWebSession(ctx context.Context, sessionHash string) (*WebSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var sess WebSession
	var createdStr, expiresStr string
	var revoked int
	err := s.db.QueryRowContext(ctx, `
		SELECT session_hash, email, display_name, author_id, created_at, expires_at, revoked
		FROM web_sessions
		WHERE session_hash = ?
		LIMIT 1`, sessionHash).Scan(
		&sess.SessionHash, &sess.Email, &sess.DisplayName, &sess.AuthorID, &createdStr, &expiresStr, &revoked,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	sess.Revoked = revoked != 0
	sess.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	sess.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expiresStr)
	if sess.Revoked || time.Now().UTC().After(sess.ExpiresAt) {
		return nil, ErrUnauthorized
	}
	return &sess, nil
}

func (s *Store) RevokeWebSession(ctx context.Context, sessionHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE web_sessions SET revoked = 1 WHERE session_hash = ?`, sessionHash)
	return err
}

func (s *Store) CreateOAuthClient(ctx context.Context, client OAuthClient) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	urisJSON, err := json.Marshal(client.RedirectURIs)
	if err != nil {
		return err
	}
	created := client.CreatedAt.UTC()
	if created.IsZero() {
		created = time.Now().UTC()
	}
	method := strings.TrimSpace(client.TokenEndpointAuthMethod)
	if method == "" {
		method = "none"
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO oauth_clients (client_id, client_secret_hash, client_name, redirect_uris_json, token_endpoint_auth_method, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		client.ClientID, client.ClientSecretHash, strings.TrimSpace(client.ClientName), string(urisJSON), method, created.Format(time.RFC3339Nano),
	)
	return err
}

func (s *Store) GetOAuthClient(ctx context.Context, clientID string) (*OAuthClient, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var c OAuthClient
	var urisJSON, createdStr string
	err := s.db.QueryRowContext(ctx, `
		SELECT client_id, client_secret_hash, client_name, redirect_uris_json, token_endpoint_auth_method, created_at
		FROM oauth_clients
		WHERE client_id = ?
		LIMIT 1`, clientID).Scan(
		&c.ClientID, &c.ClientSecretHash, &c.ClientName, &urisJSON, &c.TokenEndpointAuthMethod, &createdStr,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	_ = json.Unmarshal([]byte(urisJSON), &c.RedirectURIs)
	c.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	return &c, nil
}

func (s *Store) CreateOAuthAuthCode(ctx context.Context, code OAuthAuthCode) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	created := code.CreatedAt.UTC()
	if created.IsZero() {
		created = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO oauth_auth_codes (code_hash, client_id, redirect_uri, code_challenge, email, display_name, author_id, scope, resource, expires_at, used, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`,
		code.CodeHash,
		code.ClientID,
		code.RedirectURI,
		code.CodeChallenge,
		strings.ToLower(strings.TrimSpace(code.Email)),
		strings.TrimSpace(code.DisplayName),
		strings.TrimSpace(code.AuthorID),
		strings.TrimSpace(code.Scope),
		strings.TrimSpace(code.Resource),
		code.ExpiresAt.UTC().Format(time.RFC3339Nano),
		created.Format(time.RFC3339Nano),
	)
	return err
}

// ConsumeOAuthAuthCode atomically marks an unused, unexpired authorization code as used and returns it.
func (s *Store) ConsumeOAuthAuthCode(ctx context.Context, codeHash string) (*OAuthAuthCode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var c OAuthAuthCode
	var expiresStr, createdStr string
	var used int
	err = tx.QueryRowContext(ctx, `
		SELECT code_hash, client_id, redirect_uri, code_challenge, email, display_name, author_id, scope, resource, expires_at, used, created_at
		FROM oauth_auth_codes
		WHERE code_hash = ?
		LIMIT 1`, codeHash).Scan(
		&c.CodeHash, &c.ClientID, &c.RedirectURI, &c.CodeChallenge,
		&c.Email, &c.DisplayName, &c.AuthorID, &c.Scope, &c.Resource,
		&expiresStr, &used, &createdStr,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	c.Used = used != 0
	c.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expiresStr)
	c.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	if c.Used || time.Now().UTC().After(c.ExpiresAt) {
		return nil, ErrUnauthorized
	}
	if _, err := tx.ExecContext(ctx, `UPDATE oauth_auth_codes SET used = 1 WHERE code_hash = ?`, codeHash); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	c.Used = true
	return &c, nil
}

func (s *Store) CreateOAuthToken(ctx context.Context, tok OAuthToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	created := tok.CreatedAt.UTC()
	if created.IsZero() {
		created = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO oauth_tokens (token_hash, token_type, client_id, email, display_name, author_id, scope, resource, expires_at, revoked, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`,
		tok.TokenHash,
		tok.TokenType,
		tok.ClientID,
		strings.ToLower(strings.TrimSpace(tok.Email)),
		strings.TrimSpace(tok.DisplayName),
		strings.TrimSpace(tok.AuthorID),
		strings.TrimSpace(tok.Scope),
		strings.TrimSpace(tok.Resource),
		tok.ExpiresAt.UTC().Format(time.RFC3339Nano),
		created.Format(time.RFC3339Nano),
	)
	return err
}

func (s *Store) GetOAuthToken(ctx context.Context, tokenHash, expectedType string) (*OAuthToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var tok OAuthToken
	var expiresStr, createdStr string
	var revoked int
	err := s.db.QueryRowContext(ctx, `
		SELECT token_hash, token_type, client_id, email, display_name, author_id, scope, resource, expires_at, revoked, created_at
		FROM oauth_tokens
		WHERE token_hash = ?
		LIMIT 1`, tokenHash).Scan(
		&tok.TokenHash, &tok.TokenType, &tok.ClientID, &tok.Email, &tok.DisplayName,
		&tok.AuthorID, &tok.Scope, &tok.Resource, &expiresStr, &revoked, &createdStr,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	tok.Revoked = revoked != 0
	tok.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expiresStr)
	tok.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	if expectedType != "" && tok.TokenType != expectedType {
		return nil, ErrUnauthorized
	}
	if tok.Revoked || time.Now().UTC().After(tok.ExpiresAt) {
		return nil, ErrUnauthorized
	}
	return &tok, nil
}

func (s *Store) RevokeOAuthToken(ctx context.Context, tokenHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE oauth_tokens SET revoked = 1 WHERE token_hash = ?`, tokenHash)
	return err
}
