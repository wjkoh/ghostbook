package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	MaxOAuthClients = 1000
)

var (
	ErrOAuthClientLimit = errors.New("oauth dynamic client registration limit reached")
)

type WebSession struct {
	TokenHash   string
	Email       string
	DisplayName string
	HD          string
	ExpiresAt   time.Time
	CreatedAt   time.Time
}

type OAuthClient struct {
	ClientID     string
	ClientName   string
	RedirectURIs []string
	CreatedAt    time.Time
	ExpiresAt    time.Time
}

type OAuthCode struct {
	CodeHash      string
	ClientID      string
	RedirectURI   string
	Email         string
	DisplayName   string
	HD            string
	Scope         string
	CodeChallenge string
	ExpiresAt     time.Time
}

type OAuthToken struct {
	TokenHash   string
	TokenKind   string // "access" or "refresh"
	ClientID    string
	Email       string
	DisplayName string
	HD          string
	Scope       string
	ExpiresAt   time.Time
	CreatedAt   time.Time
}

// GetActiveAuthorByEmail returns the non-revoked co-author matching the normalized email.
func (s *Store) GetActiveAuthorByEmail(ctx context.Context, email string) (Author, error) {
	norm := strings.ToLower(strings.TrimSpace(email))
	if norm == "" {
		return Author{}, ErrUnauthorized
	}
	var a Author
	var scopesJSON, prefixesJSON string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, display_name, git_email, role_badge, secret_key, scopes_json, allowed_chapter_prefixes_json
		FROM authors
		WHERE lower(git_email) = ? AND revoked = 0
		LIMIT 1
	`, norm).Scan(&a.ID, &a.DisplayName, &a.GitEmail, &a.RoleBadge, &a.SecretKey, &scopesJSON, &prefixesJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return Author{}, ErrUnauthorized
	}
	if err != nil {
		return Author{}, fmt.Errorf("query active author by email: %w", err)
	}
	if err := json.Unmarshal([]byte(scopesJSON), &a.Scopes); err != nil {
		a.Scopes = nil
	}
	if err := json.Unmarshal([]byte(prefixesJSON), &a.AllowedChapterPrefixes); err != nil {
		a.AllowedChapterPrefixes = nil
	}
	return a, nil
}

func (s *Store) CreateWebSession(ctx context.Context, sess WebSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	if sess.CreatedAt.IsZero() {
		sess.CreatedAt = now
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE expires_at <= ?`, now.Format(time.RFC3339Nano))
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO web_sessions (token_hash, email, display_name, hd, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, sess.TokenHash, strings.ToLower(strings.TrimSpace(sess.Email)), sess.DisplayName,
		strings.ToLower(strings.TrimSpace(sess.HD)), sess.ExpiresAt.UTC().Format(time.RFC3339Nano),
		sess.CreatedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("insert web session: %w", err)
	}
	return nil
}

func (s *Store) GetWebSession(ctx context.Context, tokenHash string) (WebSession, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var sess WebSession
	var expStr, createdStr string
	err := s.db.QueryRowContext(ctx, `
		SELECT token_hash, email, display_name, hd, expires_at, created_at
		FROM web_sessions
		WHERE token_hash = ? AND expires_at > ?
	`, tokenHash, now).Scan(&sess.TokenHash, &sess.Email, &sess.DisplayName, &sess.HD, &expStr, &createdStr)
	if errors.Is(err, sql.ErrNoRows) {
		return WebSession{}, ErrUnauthorized
	}
	if err != nil {
		return WebSession{}, fmt.Errorf("query web session: %w", err)
	}
	sess.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expStr)
	sess.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	return sess, nil
}

func (s *Store) DeleteWebSession(ctx context.Context, tokenHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE token_hash = ?`, tokenHash)
	if err != nil {
		return fmt.Errorf("delete web session: %w", err)
	}
	return nil
}

func (s *Store) RegisterOAuthClient(ctx context.Context, c OAuthClient) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin oauth client register: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM oauth_clients WHERE expires_at <= ?`, now.Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("prune expired oauth clients: %w", err)
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM oauth_clients`).Scan(&count); err != nil {
		return fmt.Errorf("count oauth clients: %w", err)
	}
	if count >= MaxOAuthClients {
		return ErrOAuthClientLimit
	}
	urisJSON, err := json.Marshal(c.RedirectURIs)
	if err != nil {
		return fmt.Errorf("marshal redirect_uris: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO oauth_clients (client_id, client_name, redirect_uris_json, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?)
	`, c.ClientID, c.ClientName, string(urisJSON),
		c.CreatedAt.UTC().Format(time.RFC3339Nano),
		c.ExpiresAt.UTC().Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("insert oauth client: %w", err)
	}
	return tx.Commit()
}

func (s *Store) GetOAuthClient(ctx context.Context, clientID string) (OAuthClient, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var c OAuthClient
	var urisJSON, createdStr, expStr string
	err := s.db.QueryRowContext(ctx, `
		SELECT client_id, client_name, redirect_uris_json, created_at, expires_at
		FROM oauth_clients
		WHERE client_id = ? AND expires_at > ?
	`, clientID, now).Scan(&c.ClientID, &c.ClientName, &urisJSON, &createdStr, &expStr)
	if errors.Is(err, sql.ErrNoRows) {
		return OAuthClient{}, ErrNotFound
	}
	if err != nil {
		return OAuthClient{}, fmt.Errorf("query oauth client: %w", err)
	}
	if err := json.Unmarshal([]byte(urisJSON), &c.RedirectURIs); err != nil {
		return OAuthClient{}, fmt.Errorf("unmarshal oauth client redirect_uris: %w", err)
	}
	c.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	c.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expStr)
	return c, nil
}

func (s *Store) CreateOAuthCode(ctx context.Context, code OAuthCode) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM oauth_codes WHERE expires_at <= ? OR used = 1`, now)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO oauth_codes (code_hash, client_id, redirect_uri, email, display_name, hd, scope, code_challenge, expires_at, used)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0)
	`, code.CodeHash, code.ClientID, code.RedirectURI,
		strings.ToLower(strings.TrimSpace(code.Email)), code.DisplayName,
		strings.ToLower(strings.TrimSpace(code.HD)), code.Scope,
		code.CodeChallenge, code.ExpiresAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("insert oauth code: %w", err)
	}
	return nil
}

// ConsumeOAuthCode atomically marks an unused, unexpired authorization code as used and returns it.
func (s *Store) ConsumeOAuthCode(ctx context.Context, codeHash string) (OAuthCode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return OAuthCode{}, fmt.Errorf("begin consume oauth code: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		UPDATE oauth_codes
		SET used = 1
		WHERE code_hash = ? AND used = 0 AND expires_at > ?
	`, codeHash, now)
	if err != nil {
		return OAuthCode{}, fmt.Errorf("update oauth code used: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return OAuthCode{}, fmt.Errorf("oauth code rows affected: %w", err)
	}
	if affected != 1 {
		return OAuthCode{}, ErrUnauthorized
	}

	var c OAuthCode
	var expStr string
	if err := tx.QueryRowContext(ctx, `
		SELECT code_hash, client_id, redirect_uri, email, display_name, hd, scope, code_challenge, expires_at
		FROM oauth_codes
		WHERE code_hash = ?
	`, codeHash).Scan(&c.CodeHash, &c.ClientID, &c.RedirectURI, &c.Email, &c.DisplayName, &c.HD, &c.Scope, &c.CodeChallenge, &expStr); err != nil {
		return OAuthCode{}, fmt.Errorf("read consumed oauth code: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return OAuthCode{}, fmt.Errorf("commit consume oauth code: %w", err)
	}
	c.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expStr)
	return c, nil
}

// IssueOAuthTokenPair atomically inserts both access and refresh tokens in a single SQLite transaction.
func (s *Store) IssueOAuthTokenPair(ctx context.Context, accessTok, refreshTok OAuthToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin issue oauth token pair: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM oauth_tokens WHERE expires_at <= ?`, now.Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("prune expired oauth tokens: %w", err)
	}

	for _, tok := range []OAuthToken{accessTok, refreshTok} {
		created := tok.CreatedAt
		if created.IsZero() {
			created = now
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO oauth_tokens (token_hash, token_kind, client_id, email, display_name, hd, scope, expires_at, revoked, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?)
		`, tok.TokenHash, tok.TokenKind, tok.ClientID,
			strings.ToLower(strings.TrimSpace(tok.Email)), tok.DisplayName,
			strings.ToLower(strings.TrimSpace(tok.HD)), tok.Scope,
			tok.ExpiresAt.UTC().Format(time.RFC3339Nano),
			created.UTC().Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("insert oauth %s token: %w", tok.TokenKind, err)
		}
	}
	return tx.Commit()
}

func (s *Store) GetActiveOAuthAccessToken(ctx context.Context, tokenHash string) (OAuthToken, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var tok OAuthToken
	var expStr, createdStr string
	err := s.db.QueryRowContext(ctx, `
		SELECT token_hash, token_kind, client_id, email, display_name, hd, scope, expires_at, created_at
		FROM oauth_tokens
		WHERE token_hash = ? AND token_kind = 'access' AND revoked = 0 AND expires_at > ?
	`, tokenHash, now).Scan(&tok.TokenHash, &tok.TokenKind, &tok.ClientID, &tok.Email, &tok.DisplayName, &tok.HD, &tok.Scope, &expStr, &createdStr)
	if errors.Is(err, sql.ErrNoRows) {
		return OAuthToken{}, ErrUnauthorized
	}
	if err != nil {
		return OAuthToken{}, fmt.Errorf("query oauth access token: %w", err)
	}
	tok.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expStr)
	tok.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	return tok, nil
}

// ConsumeOAuthRefreshToken atomically revokes an active, unexpired refresh token and returns its metadata.
// Concurrent callers attempting to rotate the same refresh token will fail with ErrUnauthorized.
func (s *Store) ConsumeOAuthRefreshToken(ctx context.Context, tokenHash string) (OAuthToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return OAuthToken{}, fmt.Errorf("begin consume oauth refresh token: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		UPDATE oauth_tokens
		SET revoked = 1
		WHERE token_hash = ? AND token_kind = 'refresh' AND revoked = 0 AND expires_at > ?
	`, tokenHash, now)
	if err != nil {
		return OAuthToken{}, fmt.Errorf("revoke oauth refresh token: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return OAuthToken{}, fmt.Errorf("oauth refresh token rows affected: %w", err)
	}
	if affected != 1 {
		return OAuthToken{}, ErrUnauthorized
	}

	var tok OAuthToken
	var expStr, createdStr string
	if err := tx.QueryRowContext(ctx, `
		SELECT token_hash, token_kind, client_id, email, display_name, hd, scope, expires_at, created_at
		FROM oauth_tokens
		WHERE token_hash = ?
	`, tokenHash).Scan(&tok.TokenHash, &tok.TokenKind, &tok.ClientID, &tok.Email, &tok.DisplayName, &tok.HD, &tok.Scope, &expStr, &createdStr); err != nil {
		return OAuthToken{}, fmt.Errorf("read consumed oauth refresh token: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return OAuthToken{}, fmt.Errorf("commit consume oauth refresh token: %w", err)
	}
	tok.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expStr)
	tok.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	return tok, nil
}
