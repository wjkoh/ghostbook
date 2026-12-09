package engine

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/wjkoh/ghostbook/internal/store"
	"golang.org/x/crypto/ssh"
)

func TestInternalHelpers_CoverageAndEdgeCases(t *testing.T) {
	// 1. shortSHA & truncateUTF8
	if got := shortSHA("abc"); got != "abc" {
		t.Fatalf("shortSHA(abc) = %q, want abc", got)
	}
	if got := shortSHA("1234567890"); got != "1234567" {
		t.Fatalf("shortSHA(1234567890) = %q, want 1234567", got)
	}
	if got := truncateUTF8("short", 10); got != "short" {
		t.Fatalf("truncateUTF8(short) = %q", got)
	}
	// Multi-byte UTF-8 truncation boundary (Korean Hangul is 3 bytes per rune)
	if got := truncateUTF8("한글테스트", 4); !strings.HasSuffix(got, "…") {
		t.Fatalf("truncateUTF8 multi-byte = %q", got)
	}

	// 2. parseRevisionNumber
	for _, invalid := range []string{"", "r", "r0", "r1234567", "r12a", "rev-0", "-5"} {
		if _, ok := parseRevisionNumber(invalid); ok {
			t.Fatalf("expected parseRevisionNumber(%q) to be false", invalid)
		}
	}
	if n, ok := parseRevisionNumber("rev-12"); !ok || n != 12 {
		t.Fatalf("parseRevisionNumber(rev-12) = %d, %v", n, ok)
	}

	// 3. isIgnorablePullError
	if !isIgnorablePullError(nil) {
		t.Fatalf("expected nil to be ignorable")
	}
	if !isIgnorablePullError(git.NoErrAlreadyUpToDate) {
		t.Fatalf("expected NoErrAlreadyUpToDate to be ignorable")
	}
	if !isIgnorablePullError(transport.ErrEmptyRemoteRepository) {
		t.Fatalf("expected ErrEmptyRemoteRepository to be ignorable")
	}
	if !isIgnorablePullError(errors.New("couldn't find remote ref refs/heads/main")) {
		t.Fatalf("expected missing remote ref to be ignorable")
	}
	if isIgnorablePullError(errors.New("fatal network failure")) {
		t.Fatalf("expected fatal network failure not to be ignorable")
	}

	// 4. resolveGitAuth with valid temporary Ed25519 SSH key & GITHUB_PAT
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	pemBlock, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatalf("marshal private key: %v", err)
	}
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(pemBlock), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	t.Setenv("GITHUB_SSH_KEY_PATH", keyPath)
	t.Setenv("GITHUB_KNOWN_HOSTS_PATH", filepath.Join(t.TempDir(), "missing_known_hosts"))
	if _, err := resolveGitAuth("git@github.com:example/book.git"); err == nil {
		t.Fatalf("expected fail-closed error when GITHUB_KNOWN_HOSTS_PATH is missing")
	}
	t.Setenv("GITHUB_KNOWN_HOSTS_PATH", "")
	t.Setenv("GHOSTBOOK_INSECURE_IGNORE_HOST_KEY", "true")
	if auth, err := resolveGitAuth("git@github.com:example/book.git"); err != nil || auth == nil {
		t.Fatalf("expected non-nil SSH auth with explicit insecure opt-in, got auth=%v err=%v", auth, err)
	}
	// SSH key must NOT be returned for HTTPS URLs
	if auth, err := resolveGitAuth("https://github.com/example/book.git"); err != nil || auth != nil {
		t.Fatalf("expected nil auth for HTTPS URL without PAT, got auth=%v err=%v", auth, err)
	}
	t.Setenv("GHOSTBOOK_INSECURE_IGNORE_HOST_KEY", "")
	t.Setenv("GITHUB_SSH_KEY_PATH", "")
	t.Setenv("GITHUB_PAT", "ghp_test_token")
	if auth, err := resolveGitAuth("https://github.com/example/book.git"); err != nil || auth == nil {
		t.Fatalf("expected non-nil HTTP PAT auth, got auth=%v err=%v", auth, err)
	}
	t.Setenv("GITHUB_PAT", "")

	// 5. filterUnifiedDiffByPath & readFileAtCommit
	samplePatch := "diff --git a/src/a.md b/src/a.md\n--- a/src/a.md\n+++ b/src/a.md\n@@ -1 +1 @@\n-old\n+new\n"
	if got := filterUnifiedDiffByPath(samplePatch, "src/nonexistent.md"); got != "" {
		t.Fatalf("expected empty patch when targetPath not matched, got %q", got)
	}
	if _, ok := readFileAtCommit(nil, "src/00-preface.md"); ok {
		t.Fatalf("expected readFileAtCommit(nil) to be false")
	}
	if got := detectAddedChapterSlugInCommit(nil, "00-preface"); got != "" {
		t.Fatalf("expected empty slug for nil commit")
	}

	// 6. extractReplacedByHint & extractBlameAuthor
	for _, msg := range []string{
		"no hint here",
		"[replaced-by: unclosed",
		"[replaced-by: ../invalid-slug]",
	} {
		if got := extractReplacedByHint(msg); got != "" {
			t.Fatalf("expected empty hint for %q, got %q", msg, got)
		}
	}
	if got := extractBlameAuthor(&git.Line{Author: "fallback@example.com"}); got != "fallback@example.com" {
		t.Fatalf("extractBlameAuthor fallback = %q", got)
	}
	if got := extractBlameAuthor(&git.Line{AuthorName: "Bob Rivera", Author: "bob@example.com"}); got != "Bob Rivera" {
		t.Fatalf("extractBlameAuthor AuthorName = %q", got)
	}

	// 7. Summary helpers edge cases (indented parent, multiple children, no trailing newline)
	indentedSummary := "# Summary\n  - [Parent](01-parent.md)\n    - [Child1](01a-child.md)\n\n- [Next](02-next.md)"
	if out, ok := insertChildSummaryEntry(indentedSummary, "- [Child2](01b-child.md)", "01-parent"); !ok || !strings.Contains(out, "    - [Child2](01b-child.md)") {
		t.Fatalf("unexpected insertChildSummaryEntry output: %q", out)
	}
	if _, ok := insertChildSummaryEntry(indentedSummary, "- [Orphan](99-orphan.md)", "nonexistent-parent"); ok {
		t.Fatalf("expected false when parent does not exist")
	}
	noNewlineSummary := "# Summary\n- [Preface](00-preface.md)"
	if out := insertPartSummaryEntry(noNewlineSummary, "- [New](01-new.md)", "Part IX"); !strings.Contains(out, "# Part IX") {
		t.Fatalf("expected new part appended, got %q", out)
	}
	if out := insertSummaryEntry(noNewlineSummary, "Appended", "02-appended", "", ""); !strings.Contains(out, "(02-appended.md)") {
		t.Fatalf("expected appended entry, got %q", out)
	}
	if out := rewriteSummaryForRename("# Summary", "unlisted-old", "unlisted-new", ""); !strings.Contains(out, "[unlisted-new](unlisted-new.md)") {
		t.Fatalf("expected fallback title=newSlug when newTitle is empty, got %q", out)
	}
}

func TestResetWorktreeLocked_CleansDirtyAndUntrackedFiles(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "studio.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng, err := NewBookEngine(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090")
	if err != nil {
		t.Fatalf("NewBookEngine: %v", err)
	}

	summaryPath := filepath.Join(eng.repoDir, "src", "SUMMARY.md")
	origSummary, err := os.ReadFile(summaryPath)
	if err != nil {
		t.Fatalf("read original SUMMARY.md: %v", err)
	}
	untrackedPath := filepath.Join(eng.repoDir, "src", "99-temp-rollback.md")
	if err := os.WriteFile(summaryPath, []byte("# Corrupted Summary\n"), 0o644); err != nil {
		t.Fatalf("dirty SUMMARY.md: %v", err)
	}
	if err := os.WriteFile(untrackedPath, []byte("# Temp\n"), 0o644); err != nil {
		t.Fatalf("write untracked file: %v", err)
	}

	eng.mu.Lock()
	eng.resetWorktreeLocked(untrackedPath, "")
	eng.mu.Unlock()

	if _, err := os.Stat(untrackedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected untracked file to be removed, stat err=%v", err)
	}
	afterSummary, err := os.ReadFile(summaryPath)
	if err != nil {
		t.Fatalf("read restored SUMMARY.md: %v", err)
	}
	if string(afterSummary) != string(origSummary) {
		t.Fatalf("expected SUMMARY.md restored to HEAD, got %q", string(afterSummary))
	}
}

func TestStartupOrRemainingDebounceDelayAndStartBriefingSynthesizer(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "studio.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng, err := NewBookEngine(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090")
	if err != nil {
		t.Fatalf("NewBookEngine: %v", err)
	}

	ctx := context.Background()
	// 1. Cold start (no timeline state yet) -> immediate bootstrap
	shouldRun, delay := eng.startupOrRemainingDebounceDelay(ctx, 10*time.Minute)
	if !shouldRun || delay != 0 {
		t.Fatalf("cold start expected (true, 0), got (%v, %v)", shouldRun, delay)
	}

	// 2. Record timeline state caught up at HEAD r1 -> no run needed
	snap := eng.CurrentSnapshot()
	if _, err := st.AppendEditorialTimelineEntries(ctx, []store.TimelineEntryRecord{{
		StartRevision:     1,
		EndRevision:       snap.HeadRevisionNumber,
		StartCommitSHA:    snap.HeadCommitSHA,
		EndCommitSHA:      snap.HeadCommitSHA,
		TimestampISO:      time.Now().UTC().Format(time.RFC3339),
		StartTimestampISO: time.Now().UTC().Format(time.RFC3339),
		CommitCount:       1,
		Title:             "Initial Seed",
		Summary:           "Seeded.",
	}}, store.TimelineStateRecord{
		LastHeadSHA:      snap.HeadCommitSHA,
		LastHeadRevision: snap.HeadRevisionNumber,
		ModelName:        "test-model",
	}); err != nil {
		t.Fatalf("AppendEditorialTimelineEntries: %v", err)
	}
	if shouldRun, delay = eng.startupOrRemainingDebounceDelay(ctx, 10*time.Minute); shouldRun || delay != 0 {
		t.Fatalf("caught up at HEAD expected (false, 0), got (%v, %v)", shouldRun, delay)
	}

	// 3. New commit within debounce window -> remaining delay > 0
	alice, err := st.UpsertAuthor(ctx, store.AuthorConfig{
		ID:          "alice",
		DisplayName: "Alice",
		Email:       "alice@example.com",
	})
	if err != nil {
		t.Fatalf("UpsertAuthor: %v", err)
	}
	authCtx := WithAuthor(ctx, alice)
	if _, err := eng.CreateChapter(authCtx, &CreateChapterInput{
		Slug:            "88-debounce-check",
		Title:           "Chapter 88: Debounce Check",
		InitialMarkdown: "# Chapter 88: Debounce Check\n\nBody.\n",
		CommitMessage:   "Add debounce check chapter",
	}); err != nil {
		t.Fatalf("CreateChapter: %v", err)
	}
	shouldRun, delay = eng.startupOrRemainingDebounceDelay(ctx, 10*time.Minute)
	if !shouldRun || delay <= 0 || delay > 10*time.Minute {
		t.Fatalf("recent commit expected (true, 0 < delay <= 10m), got (%v, %v)", shouldRun, delay)
	}

	// 4. Same commit with tiny debounce window -> already aged past debounce -> delay == 0
	shouldRun, delay = eng.startupOrRemainingDebounceDelay(ctx, time.Nanosecond)
	if !shouldRun || delay != 0 {
		t.Fatalf("aged commit expected (true, 0), got (%v, %v)", shouldRun, delay)
	}

	// 5. StartBriefingSynthesizer exits immediately when synthesizer is disabled and cleanly on ctx cancel when enabled
	eng.StartBriefingSynthesizer(ctx, 50*time.Millisecond)
	eng.SetBriefSynthesizer(NewBriefSynthesizer("dummy_key", "gemini-2.5-flash", "http://127.0.0.1:1"))
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		eng.StartBriefingSynthesizer(runCtx, 10*time.Minute)
	}()
	time.Sleep(25 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("StartBriefingSynthesizer did not exit cleanly on context cancellation")
	}
}

func TestGeminiRetryAfterAndExponentialBackoff(t *testing.T) {
	now := time.Date(2026, 12, 9, 17, 0, 0, 0, time.UTC)

	// 1. parseRetryAfter: delta seconds, HTTP-date, and invalid/non-positive inputs
	if d, ok := parseRetryAfter("12", now); !ok || d != 12*time.Second {
		t.Fatalf("parseRetryAfter(12) = (%v, %v), want (12s, true)", d, ok)
	}
	futureDate := now.Add(9 * time.Second).Format(http.TimeFormat)
	if d, ok := parseRetryAfter(futureDate, now); !ok || d != 9*time.Second {
		t.Fatalf("parseRetryAfter(futureDate) = (%v, %v), want (9s, true)", d, ok)
	}
	pastDate := now.Add(-5 * time.Second).Format(http.TimeFormat)
	for _, invalid := range []string{"", "   ", "0", "-5", "abc", pastDate} {
		if d, ok := parseRetryAfter(invalid, now); ok || d != 0 {
			t.Fatalf("parseRetryAfter(%q) = (%v, %v), want (0, false)", invalid, d, ok)
		}
	}

	// 2. computeRetryBackoff: exponential progression, jitter bounds, maxDelay cap, and Retry-After precedence + cap
	base := 2 * time.Second
	maxDelay := 30 * time.Second
	maxRA := 45 * time.Second

	// Midpoint jitter (0.5 -> 1.0x multiplier): 2s, 4s, 8s, 16s, 30s (capped)
	expected := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second}
	for attempt, want := range expected {
		if got := computeRetryBackoff(attempt, base, maxDelay, 0, maxRA, 0.5); got != want {
			t.Fatalf("attempt %d midpoint backoff = %v, want %v", attempt, got, want)
		}
	}
	// Jitter bounds at attempt 1 (4s nominal -> [3.2s, 4.8s])
	if got := computeRetryBackoff(1, base, maxDelay, 0, maxRA, 0.0); got != 3200*time.Millisecond {
		t.Fatalf("min jitter backoff = %v, want 3.2s", got)
	}
	if got := computeRetryBackoff(1, base, maxDelay, 0, maxRA, 1.0); got != 4800*time.Millisecond {
		t.Fatalf("max jitter backoff = %v, want 4.8s", got)
	}
	// Retry-After overrides smaller exponential backoff and respects maxRetryAfter cap
	if got := computeRetryBackoff(0, base, maxDelay, 12*time.Second, maxRA, 0.5); got != 12*time.Second {
		t.Fatalf("Retry-After override = %v, want 12s", got)
	}
	if got := computeRetryBackoff(0, base, maxDelay, 120*time.Second, maxRA, 0.5); got != 45*time.Second {
		t.Fatalf("Retry-After cap = %v, want 45s", got)
	}
	// Smaller Retry-After does not shorten exponential backoff
	if got := computeRetryBackoff(2, base, maxDelay, 3*time.Second, maxRA, 0.5); got != 8*time.Second {
		t.Fatalf("smaller Retry-After shortened backoff: got %v, want 8s", got)
	}

	// 3. sleepWithContext returns promptly on cancelled context
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepWithContext(cctx, 5*time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("sleepWithContext on cancelled ctx = %v, want context.Canceled", err)
	}
}
