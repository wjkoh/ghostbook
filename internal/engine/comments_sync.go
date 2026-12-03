package engine

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"time"
)

var embeddedURLCredsRe = regexp.MustCompile(`(https?://)[^@\s/]+@`)

func redactURLCredentialsInString(s string) string {
	return embeddedURLCredsRe.ReplaceAllString(s, "${1}xxxxx@")
}

// gitSyncAlertThreshold requires consecutive remote sync failures before dispatching
// an alert email so isolated single-packet GitHub SSH EOF hiccups do not page operators,
// while sustained remote/credential outages still alert within ~3 periodic ticks.
const gitSyncAlertThreshold int64 = 3

func (e *BookEngine) triggerSync() {
	select {
	case e.syncCh <- struct{}{}:
	default:
	}
}

// SyncWithRemote synchronizes the Git repository with the configured "origin" remote
// using bounded context timeouts and rebuilds the in-memory snapshot whenever new commits arrive,
// even if a subsequent push fails.
func (e *BookEngine) SyncWithRemote(ctx context.Context) error {
	return e.syncWithRemoteReason(ctx, "periodic")
}

func (e *BookEngine) syncWithRemoteReason(ctx context.Context, reason string) error {
	start := time.Now()
	e.syncMu.Lock()
	defer e.syncMu.Unlock()

	pulledNewCommits, rebuildErr, syncErr := e.pullAndPushOrigin(ctx)
	if pulledNewCommits {
		slog.Info("git_remote_sync_pulled_commits", "reason", reason, "duration_ms", time.Since(start).Milliseconds())
		if rebuildErr != nil {
			slog.Warn("git_remote_sync_rebuild_failed", "reason", reason, "error", rebuildErr.Error())
			e.NotifyAlert(ctx, "git_remote_sync_rebuild", "Failed to rebuild snapshot after Git pull",
				fmt.Sprintf("Reason: %s\nError: %s", reason, rebuildErr.Error()))
			if syncErr == nil {
				return rebuildErr
			}
		} else {
			e.triggerBriefingRefresh()
		}
	}
	if syncErr != nil {
		safeErr := redactURLCredentialsInString(syncErr.Error())
		failures := e.syncConsecutiveFailures.Add(1)
		slog.Warn("git_remote_sync_failed",
			"reason", reason,
			"consecutive_failures", failures,
			"error", safeErr,
			"duration_ms", time.Since(start).Milliseconds(),
		)
		if ctx.Err() == nil && failures >= gitSyncAlertThreshold {
			detail := fmt.Sprintf("Consecutive failures: %d\nReason: %s\nError: %s", failures, reason, safeErr)
			e.NotifyAlert(ctx, "git_remote_sync", "Git remote sync failed", detail)
		}
		return syncErr
	}
	if prevFailures := e.syncConsecutiveFailures.Swap(0); prevFailures > 0 {
		slog.Info("git_remote_sync_recovered",
			"reason", reason,
			"prior_failures", prevFailures,
			"pulled", pulledNewCommits,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	} else if reason == "write_burst" || pulledNewCommits {
		slog.Info("git_remote_sync_completed", "reason", reason, "pulled", pulledNewCommits, "duration_ms", time.Since(start).Milliseconds())
	}
	return nil
}

// StartPeriodicGitHubSync runs background remote synchronization on a fixed cadence and
// coalesces rapid local authoring bursts with a sliding quiet-period debounce (5s quiet
// window, 15s max wait, scaled down for sub-second test intervals) so consecutive agent
// patch_chapter calls do not contend on e.mu with in-flight remote SSH pull/push handshakes.
func (e *BookEngine) StartPeriodicGitHubSync(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 60 * time.Second
	}
	debounce := 5000 * time.Millisecond
	if half := interval / 2; half < debounce {
		debounce = half
	}
	if debounce < 10*time.Millisecond {
		debounce = 10 * time.Millisecond
	}
	maxCoalesce := 15 * time.Second
	if interval < maxCoalesce {
		maxCoalesce = interval
	}
	if maxCoalesce < debounce {
		maxCoalesce = debounce
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var debounceTimer *time.Timer
	var debounceC <-chan time.Time
	var maxWaitTimer *time.Timer
	var maxWaitC <-chan time.Time

	stopTimers := func() {
		if debounceTimer != nil {
			if !debounceTimer.Stop() {
				select {
				case <-debounceTimer.C:
				default:
				}
			}
			debounceTimer = nil
			debounceC = nil
		}
		if maxWaitTimer != nil {
			if !maxWaitTimer.Stop() {
				select {
				case <-maxWaitTimer.C:
				default:
				}
			}
			maxWaitTimer = nil
			maxWaitC = nil
		}
	}
	defer stopTimers()

	flushBurst := func() {
		stopTimers()
		select {
		case <-e.syncCh:
		default:
		}
		_ = e.syncWithRemoteReason(ctx, "write_burst")
	}

	for {
		select {
		case <-ctx.Done():
			if debounceTimer != nil {
				stopTimers()
				flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = e.syncWithRemoteReason(flushCtx, "shutdown_flush")
				cancel()
			}
			return
		case <-e.syncCh:
			if debounceTimer == nil {
				debounceTimer = time.NewTimer(debounce)
				debounceC = debounceTimer.C
				maxWaitTimer = time.NewTimer(maxCoalesce)
				maxWaitC = maxWaitTimer.C
			} else {
				if !debounceTimer.Stop() {
					select {
					case <-debounceTimer.C:
					default:
					}
				}
				debounceTimer.Reset(debounce)
			}
		case <-debounceC:
			flushBurst()
		case <-maxWaitC:
			flushBurst()
		case <-ticker.C:
			stopTimers()
			_ = e.syncWithRemoteReason(ctx, "periodic")
		}
	}
}
