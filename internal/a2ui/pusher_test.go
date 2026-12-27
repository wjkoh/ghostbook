package a2ui_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wjkoh/ghostbook/internal/a2ui"
	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/store"
)

func newTestEngine(t *testing.T) *engine.BookEngine {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "book_studio.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng, err := engine.NewBookEngineWithConfig(filepath.Join(dir, "repo"), st, "http://127.0.0.1:8090", engine.EngineConfig{})
	if err != nil {
		t.Fatalf("NewBookEngineWithConfig: %v", err)
	}
	return eng
}

func TestConfigFromEnv_DisabledWhenUnset(t *testing.T) {
	t.Setenv("A2UI_HUB_SYNC_URL", "")
	t.Setenv("A2UI_HUB_SYNC_SECRET", "")
	t.Setenv("A2UI_HUB_SYNC_SECRET_FILE", "")
	t.Setenv("A2UI_HUB_PUSH_INTERVAL_SEC", "")

	if _, ok := a2ui.ConfigFromEnv("1.0.0"); ok {
		t.Fatalf("expected ConfigFromEnv to be disabled when env vars are unset")
	}

	t.Setenv("A2UI_HUB_SYNC_URL", "https://hub.example.test/api/v1/sync")
	if _, ok := a2ui.ConfigFromEnv("1.0.0"); ok {
		t.Fatalf("expected ConfigFromEnv to be disabled when secret is unset")
	}

	t.Setenv("A2UI_HUB_SYNC_URL", "")
	t.Setenv("A2UI_HUB_SYNC_SECRET", "test-secret")
	if _, ok := a2ui.ConfigFromEnv("1.0.0"); ok {
		t.Fatalf("expected ConfigFromEnv to be disabled when sync URL is unset")
	}

	t.Setenv("A2UI_HUB_SYNC_URL", "ftp://invalid.example.test/sync")
	if _, ok := a2ui.ConfigFromEnv("1.0.0"); ok {
		t.Fatalf("expected ConfigFromEnv to be disabled for non-http(s) URL")
	}
}

func TestConfigFromEnv_SecretFileAndInterval(t *testing.T) {
	secretPath := filepath.Join(t.TempDir(), "hub.secret")
	if err := os.WriteFile(secretPath, []byte("file-secret-value\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("A2UI_HUB_SYNC_URL", "https://hub.example.test/v1/nodes/sync")
	t.Setenv("A2UI_HUB_SYNC_SECRET", "")
	t.Setenv("A2UI_HUB_SYNC_SECRET_FILE", secretPath)
	t.Setenv("A2UI_HUB_PUSH_INTERVAL_SEC", "15")
	t.Setenv("A2UI_HUB_NODE_ID", "ghostbook-test-node")

	cfg, ok := a2ui.ConfigFromEnv("1.2.3")
	if !ok {
		t.Fatalf("expected ConfigFromEnv to be enabled")
	}
	if cfg.Secret != "file-secret-value" {
		t.Fatalf("expected trimmed secret from file, got %q", cfg.Secret)
	}
	if cfg.Interval != 15*time.Second {
		t.Fatalf("expected 15s interval, got %v", cfg.Interval)
	}
	if cfg.NodeID != "ghostbook-test-node" {
		t.Fatalf("expected node ID ghostbook-test-node, got %q", cfg.NodeID)
	}
}

func TestPusher_HMACSignatureAndPayload(t *testing.T) {
	eng := newTestEngine(t)
	fixedNow := time.Date(2026, 4, 15, 12, 30, 0, 0, time.UTC)
	const secret = "synthetic-hmac-secret-key"

	var (
		gotMethod  string
		gotPath    string
		gotTS      string
		gotNonce   string
		gotSig     string
		gotBody    []byte
		gotPayload a2ui.NodeSyncPayload
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotTS = r.Header.Get(a2ui.HeaderNodeTimestamp)
		gotNonce = r.Header.Get(a2ui.HeaderNodeNonce)
		gotSig = r.Header.Get(a2ui.HeaderNodeSignature)
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("ReadAll: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if err := json.Unmarshal(gotBody, &gotPayload); err != nil {
			t.Errorf("Unmarshal: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	pusher := a2ui.NewPusher(eng, a2ui.Config{
		SyncURL: srv.URL + "/api/a2ui/sync",
		Secret:  secret,
		NodeID:  "node-alpha",
		Version: "0.9.0-test",
		Now:     func() time.Time { return fixedNow },
	})
	if pusher == nil {
		t.Fatalf("expected non-nil pusher")
	}

	if err := pusher.PushOnce(context.Background()); err != nil {
		t.Fatalf("PushOnce: %v", err)
	}

	if gotMethod != http.MethodPost {
		t.Fatalf("expected POST, got %s", gotMethod)
	}
	if gotPath != "/api/a2ui/sync" {
		t.Fatalf("expected path /api/a2ui/sync, got %s", gotPath)
	}
	if gotTS != "1776256200" {
		t.Fatalf("expected unix timestamp 1776256200, got %q", gotTS)
	}
	if len(gotNonce) != 32 {
		t.Fatalf("expected 32-char hex nonce, got %q (len %d)", gotNonce, len(gotNonce))
	}

	// Independently verify canonical HMAC-SHA256 signature.
	bodySum := sha256.Sum256(gotBody)
	canonical := "POST\n/api/a2ui/sync\n" + gotTS + "\n" + gotNonce + "\n" + hex.EncodeToString(bodySum[:])
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(canonical))
	expectedSig := hex.EncodeToString(mac.Sum(nil))
	if gotSig != expectedSig {
		t.Fatalf("signature mismatch: got %q, want %q", gotSig, expectedSig)
	}

	if gotPayload.Node.ID != "node-alpha" || gotPayload.Node.Kind != "ghostbook" || gotPayload.Node.Version != "0.9.0-test" {
		t.Fatalf("unexpected node info: %+v", gotPayload.Node)
	}
	if len(gotPayload.Surfaces) != 1 {
		t.Fatalf("expected 1 surface, got %d", len(gotPayload.Surfaces))
	}
	surf := gotPayload.Surfaces[0]
	if surf.Version != "0.9" {
		t.Fatalf("expected A2UI version 0.9, got %q", surf.Version)
	}
	if !surf.ReadOnly {
		t.Fatalf("expected readOnly=true")
	}
	if surf.Tone != a2ui.ToneOK {
		t.Fatalf("expected tone %q on clean book, got %q", a2ui.ToneOK, surf.Tone)
	}
	if surf.ExpiresAt != fixedNow.Add(5*time.Minute).Format(time.RFC3339) {
		t.Fatalf("expected expiresAt=%s, got %s", fixedNow.Add(5*time.Minute).Format(time.RFC3339), surf.ExpiresAt)
	}
	if surf.Metrics.TotalChapters == 0 {
		t.Fatalf("expected totalChapters > 0")
	}
	if surf.Metrics.LastCommitTimestamp == "" {
		t.Fatalf("expected non-empty lastCommitTimestamp")
	}
}

func TestPusher_BrokenLinkElevatesToneToWarn(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	if _, err := eng.CreateChapter(ctx, &engine.CreateChapterInput{
		Slug:            "broken-link-ch",
		Title:           "Broken Link Chapter",
		InitialMarkdown: "# Broken Link Chapter\n\nSee [missing](/chapters/does-not-exist).\n\n> [TODO · Editor · 2026-04-10] Fix link.\n",
		CommitMessage:   "Add chapter with broken link",
	}); err != nil {
		t.Fatalf("CreateChapter: %v", err)
	}

	pusher := a2ui.NewPusher(eng, a2ui.Config{
		SyncURL: "https://hub.example.test/sync",
		Secret:  "test-secret",
	})
	payload := pusher.BuildPayload(ctx)
	if len(payload.Surfaces) != 1 {
		t.Fatalf("expected 1 surface, got %d", len(payload.Surfaces))
	}
	surf := payload.Surfaces[0]
	if surf.Metrics.BrokenLinks == 0 {
		t.Fatalf("expected brokenLinks > 0, got 0")
	}
	if surf.Metrics.OpenCallouts == 0 {
		t.Fatalf("expected openCallouts > 0, got 0")
	}
	if surf.Tone != a2ui.ToneWarn {
		t.Fatalf("expected tone %q when broken links > 0, got %q", a2ui.ToneWarn, surf.Tone)
	}
	if !surf.ReadOnly {
		t.Fatalf("expected readOnly=true")
	}
}

func TestPusher_RunShutdownOnCancelAndFailOpen(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		// Return 500 to verify fail-open behavior does not stop the loop.
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	pusher := a2ui.NewPusher(nil, a2ui.Config{
		SyncURL:  srv.URL + "/sync",
		Secret:   "test-secret",
		Interval: 20 * time.Millisecond,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		pusher.Run(ctx)
	}()

	deadline := time.After(2 * time.Second)
	for hits.Load() < 2 {
		select {
		case <-deadline:
			cancel()
			t.Fatalf("timed out waiting for periodic fail-open pushes; hits=%d", hits.Load())
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("pusher.Run did not exit cleanly after context cancellation")
	}
}

func TestPusher_RefusesRedirects(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/leaked", http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	pusher := a2ui.NewPusher(nil, a2ui.Config{
		SyncURL: redirector.URL + "/sync",
		Secret:  "test-secret",
	})
	if pusher == nil {
		t.Fatalf("expected non-nil pusher")
	}

	err := pusher.PushOnce(context.Background())
	if err == nil {
		t.Fatalf("expected non-nil error on HTTP 307 redirect")
	}
	if targetHits.Load() != 0 {
		t.Fatalf("expected redirect target not to be called, got %d hits", targetHits.Load())
	}
}

func TestPusher_TrimsWhitespacePaddedConfig(t *testing.T) {
	fixedNow := time.Date(2026, 4, 15, 12, 30, 0, 0, time.UTC)
	const secret = "trimmed-secret-key"

	var (
		gotTS    string
		gotNonce string
		gotSig   string
		gotBody  []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTS = r.Header.Get(a2ui.HeaderNodeTimestamp)
		gotNonce = r.Header.Get(a2ui.HeaderNodeNonce)
		gotSig = r.Header.Get(a2ui.HeaderNodeSignature)
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("ReadAll: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	pusher := a2ui.NewPusher(nil, a2ui.Config{
		SyncURL: "  " + srv.URL + "/api/sync  \n",
		Secret:  "  " + secret + "\t\n",
		Now:     func() time.Time { return fixedNow },
	})
	if pusher == nil {
		t.Fatalf("expected non-nil pusher for whitespace-padded config")
	}

	if err := pusher.PushOnce(context.Background()); err != nil {
		t.Fatalf("PushOnce with whitespace-padded config: %v", err)
	}

	expectedSig := a2ui.SignRequest(http.MethodPost, "/api/sync", gotTS, gotNonce, gotBody, secret)
	if gotSig != expectedSig {
		t.Fatalf("signature mismatch with trimmed secret: got %q, want %q", gotSig, expectedSig)
	}
}

func TestPusher_AuditErrorElevatesToneToWarn(t *testing.T) {
	// An uninitialized BookEngine has no snapshot, so AuditBookHealth fails deterministically.
	eng := &engine.BookEngine{}

	pusher := a2ui.NewPusher(eng, a2ui.Config{
		SyncURL: "https://hub.example.test/sync",
		Secret:  "test-secret",
	})
	payload := pusher.BuildPayload(context.Background())
	if len(payload.Surfaces) != 1 {
		t.Fatalf("expected 1 surface, got %d", len(payload.Surfaces))
	}
	if payload.Surfaces[0].Tone != a2ui.ToneWarn {
		t.Fatalf("expected tone %q when AuditBookHealth fails, got %q", a2ui.ToneWarn, payload.Surfaces[0].Tone)
	}
}
