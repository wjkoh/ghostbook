package a2ui

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/wjkoh/ghostbook/internal/engine"
)

const (
	DefaultPushInterval = 60 * time.Second
	DefaultSurfaceTTL   = 5 * time.Minute
	DefaultHTTPTimeout  = 10 * time.Second

	HeaderNodeTimestamp = "X-Node-Timestamp"
	HeaderNodeNonce     = "X-Node-Nonce"
	HeaderNodeSignature = "X-Node-Signature"

	ToneOK   = "ok"
	ToneWarn = "warn"
)

// Config controls the optional outbound A2UI health card pusher.
type Config struct {
	SyncURL     string
	Secret      string
	Interval    time.Duration
	NodeID      string
	Version     string
	HTTPTimeout time.Duration
	HTTPClient  *http.Client
	Now         func() time.Time
}

// ConfigFromEnv loads A2UI pusher configuration from environment variables.
// It returns (cfg, true) only when both A2UI_HUB_SYNC_URL and a non-empty
// secret (A2UI_HUB_SYNC_SECRET or A2UI_HUB_SYNC_SECRET_FILE) are configured.
func ConfigFromEnv(version string) (Config, bool) {
	syncURL := strings.TrimSpace(os.Getenv("A2UI_HUB_SYNC_URL"))
	secret := strings.TrimSpace(os.Getenv("A2UI_HUB_SYNC_SECRET"))
	if secret == "" {
		if secretFile := strings.TrimSpace(os.Getenv("A2UI_HUB_SYNC_SECRET_FILE")); secretFile != "" {
			raw, err := os.ReadFile(secretFile)
			if err != nil {
				slog.Warn("a2ui_pusher_disabled_secret_file_error", "error", err)
				return Config{}, false
			}
			secret = strings.TrimSpace(string(raw))
		}
	}
	if syncURL == "" || secret == "" {
		return Config{}, false
	}

	parsed, err := url.Parse(syncURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		slog.Warn("a2ui_pusher_disabled_invalid_url")
		return Config{}, false
	}

	interval := DefaultPushInterval
	if rawSec := strings.TrimSpace(os.Getenv("A2UI_HUB_PUSH_INTERVAL_SEC")); rawSec != "" {
		if sec, err := strconv.Atoi(rawSec); err == nil && sec > 0 {
			interval = time.Duration(sec) * time.Second
		} else {
			slog.Warn("a2ui_pusher_invalid_interval_using_default", "value", rawSec, "default_sec", int(DefaultPushInterval.Seconds()))
		}
	}

	nodeID := strings.TrimSpace(os.Getenv("A2UI_HUB_NODE_ID"))
	if nodeID == "" {
		if host, err := os.Hostname(); err == nil && strings.TrimSpace(host) != "" {
			nodeID = strings.TrimSpace(host)
		} else {
			nodeID = "ghostbook"
		}
	}

	return Config{
		SyncURL:     syncURL,
		Secret:      secret,
		Interval:    interval,
		NodeID:      nodeID,
		Version:     strings.TrimSpace(version),
		HTTPTimeout: DefaultHTTPTimeout,
	}, true
}

// NodeInfo identifies the GhostBook node publishing the surface.
type NodeInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Version string `json:"version"`
}

// BookMetrics holds deterministic health and revision metrics from the store.
type BookMetrics struct {
	LatestRevision      int32  `json:"latestRevision"`
	TotalChapters       int    `json:"totalChapters"`
	OpenCallouts        int    `json:"openCallouts"`
	BrokenLinks         int32  `json:"brokenLinks"`
	OntologyErrors      int32  `json:"ontologyErrors"`
	LastCommitTimestamp string `json:"lastCommitTimestamp,omitempty"`
}

// A2UISurface represents a compact, read-only A2UI v0.9 health summary card.
type A2UISurface struct {
	ID        string      `json:"id"`
	Version   string      `json:"version"`
	Kind      string      `json:"kind"`
	Title     string      `json:"title"`
	Summary   string      `json:"summary"`
	Tone      string      `json:"tone"`
	ReadOnly  bool        `json:"readOnly"`
	UpdatedAt string      `json:"updatedAt"`
	ExpiresAt string      `json:"expiresAt"`
	Metrics   BookMetrics `json:"metrics"`
}

// NodeSyncPayload is the JSON body pushed to the external A2UI briefing hub.
type NodeSyncPayload struct {
	Node     NodeInfo      `json:"node"`
	Surfaces []A2UISurface `json:"surfaces"`
}

// Pusher periodically builds and pushes a signed A2UI health card.
type Pusher struct {
	cfg     Config
	eng     *engine.BookEngine
	client  *http.Client
	now     func() time.Time
	syncURL *url.URL
}

// NewPusher constructs a Pusher from a validated Config.
// Returns nil when sync URL or secret is empty or invalid.
func NewPusher(eng *engine.BookEngine, cfg Config) *Pusher {
	cfg.SyncURL = strings.TrimSpace(cfg.SyncURL)
	cfg.Secret = strings.TrimSpace(cfg.Secret)
	if cfg.SyncURL == "" || cfg.Secret == "" {
		return nil
	}
	parsed, err := url.Parse(cfg.SyncURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil
	}
	cfg.SyncURL = parsed.String()
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultPushInterval
	}
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = DefaultHTTPTimeout
	}
	if cfg.NodeID == "" {
		cfg.NodeID = "ghostbook"
	}
	if cfg.Version == "" {
		cfg.Version = "dev"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{
			Timeout: cfg.HTTPTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Pusher{
		cfg:     cfg,
		eng:     eng,
		client:  client,
		now:     nowFn,
		syncURL: parsed,
	}
}

// BuildPayload deterministically constructs a NodeSyncPayload from the engine snapshot and health audit.
func (p *Pusher) BuildPayload(ctx context.Context) NodeSyncPayload {
	now := p.now().UTC()
	var (
		bookTitle    = "GhostBook"
		metrics      BookMetrics
		auditErrored bool
	)
	if p.eng != nil {
		if snap := p.eng.CurrentSnapshot(); snap != nil {
			bookTitle = snap.DisplayTitle()
			metrics.LatestRevision = snap.HeadRevisionNumber
			metrics.TotalChapters = len(snap.Chapters)
			metrics.OpenCallouts = len(snap.OpenCallouts)
			if len(snap.RecentCommits) > 0 {
				metrics.LastCommitTimestamp = snap.RecentCommits[0].TimestampISO
			}
		}
		if health, err := p.eng.AuditBookHealth(ctx, &engine.AuditBookHealthInput{MaxFindings: 10}); err == nil && health != nil {
			metrics.BrokenLinks = health.Counts.BrokenChapterLinks
			metrics.OntologyErrors = health.Counts.StalePrimaryChapter
		} else if err != nil {
			auditErrored = true
			slog.Warn("a2ui_pusher_health_audit_failed", "error", err)
		}
	}

	tone := ToneOK
	if auditErrored || metrics.BrokenLinks > 0 || metrics.OntologyErrors > 0 {
		tone = ToneWarn
	}

	summary := fmt.Sprintf("r%d, %d chapters, %d open callouts, %d broken links",
		metrics.LatestRevision,
		metrics.TotalChapters,
		metrics.OpenCallouts,
		metrics.BrokenLinks,
	)

	surface := A2UISurface{
		ID:        "ghostbook-health",
		Version:   "0.9",
		Kind:      "ghostbook.health",
		Title:     bookTitle,
		Summary:   summary,
		Tone:      tone,
		ReadOnly:  true,
		UpdatedAt: now.Format(time.RFC3339),
		ExpiresAt: now.Add(DefaultSurfaceTTL).Format(time.RFC3339),
		Metrics:   metrics,
	}

	return NodeSyncPayload{
		Node: NodeInfo{
			ID:      p.cfg.NodeID,
			Name:    bookTitle,
			Kind:    "ghostbook",
			Version: p.cfg.Version,
		},
		Surfaces: []A2UISurface{surface},
	}
}

// SignRequest computes the canonical HMAC-SHA256 signature for an outbound A2UI sync request.
// Canonical string format:
// UPPER(METHOD) + "\n" + URL.Path + "\n" + tsUnixStr + "\n" + randomHexNonce + "\n" + hex(sha256(body))
func SignRequest(method, urlPath, tsUnixStr, nonce string, body []byte, secret string) string {
	if urlPath == "" {
		urlPath = "/"
	}
	bodySum := sha256.Sum256(body)
	canonical := strings.ToUpper(method) + "\n" +
		urlPath + "\n" +
		tsUnixStr + "\n" +
		nonce + "\n" +
		hex.EncodeToString(bodySum[:])

	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

// PushOnce builds, signs, and sends a single A2UI health card payload.
// Network and non-2xx errors are logged as warnings (fail-open) and returned for caller inspection.
func (p *Pusher) PushOnce(ctx context.Context) error {
	payload := p.BuildPayload(ctx)
	body, err := json.Marshal(payload)
	if err != nil {
		slog.Warn("a2ui_pusher_marshal_failed", "error", err)
		return err
	}

	nonceBytes := make([]byte, 16)
	if _, err := rand.Read(nonceBytes); err != nil {
		slog.Warn("a2ui_pusher_nonce_failed", "error", err)
		return err
	}
	nonce := hex.EncodeToString(nonceBytes)
	tsUnixStr := strconv.FormatInt(p.now().UTC().Unix(), 10)
	sig := SignRequest(http.MethodPost, p.syncURL.Path, tsUnixStr, nonce, body, p.cfg.Secret)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.SyncURL, bytes.NewReader(body))
	if err != nil {
		slog.Warn("a2ui_pusher_request_build_failed", "error", err)
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderNodeTimestamp, tsUnixStr)
	req.Header.Set(HeaderNodeNonce, nonce)
	req.Header.Set(HeaderNodeSignature, sig)

	resp, err := p.client.Do(req)
	if err != nil {
		slog.Warn("a2ui_pusher_request_failed", "error", err)
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		slog.Warn("a2ui_pusher_non_2xx_response", "status", resp.StatusCode)
		return fmt.Errorf("a2ui hub returned status %d", resp.StatusCode)
	}
	return nil
}

// Run pushes immediately once and then on every interval tick until ctx is cancelled.
// All push errors are fail-open and never terminate the loop.
func (p *Pusher) Run(ctx context.Context) {
	if p == nil {
		return
	}
	_ = p.PushOnce(ctx)
	ticker := time.NewTicker(p.cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = p.PushOnce(ctx)
		}
	}
}
