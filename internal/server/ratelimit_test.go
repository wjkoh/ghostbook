package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/store"
)

func TestAuthFailureLimiter_WindowExpiryAndBoundedEviction(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	lim := newAuthFailureLimiter(3, 60*time.Second, 2)
	lim.now = func() time.Time { return now }

	// 1. First 3 failures from IP A trigger rate limit on check #4
	for i := 0; i < 3; i++ {
		if limited, _ := lim.isLimited("203.0.113.10"); limited {
			t.Fatalf("unexpected limit before threshold at attempt %d", i+1)
		}
		lim.recordFailure("203.0.113.10")
	}
	limited, retryAfter := lim.isLimited("203.0.113.10")
	if !limited || retryAfter < 1 || retryAfter > 61 {
		t.Fatalf("expected rate limit with 1..61s retry-after, got limited=%v retryAfter=%d", limited, retryAfter)
	}

	// 2. Distinct IP B is completely unaffected
	if limitedB, _ := lim.isLimited("203.0.113.20"); limitedB {
		t.Fatalf("distinct IP must not be limited")
	}

	// 3. Bounded map eviction at maxTracked=2 never exceeds cap
	now = now.Add(5 * time.Second)
	lim.recordFailure("203.0.113.20")
	now = now.Add(5 * time.Second)
	lim.recordFailure("203.0.113.30")
	lim.mu.Lock()
	tracked := len(lim.entries)
	lim.mu.Unlock()
	if tracked > 2 {
		t.Fatalf("expected tracked IPs <= 2, got %d", tracked)
	}

	// 4. Sliding window expiry unblocks IP after window passes
	now = now.Add(65 * time.Second)
	if limitedAfter, _ := lim.isLimited("203.0.113.10"); limitedAfter {
		t.Fatalf("expected IP to be unblocked after sliding window expires")
	}
}

func TestClientIPForLog_LeftmostSpoofResistanceAndRateLimitKey(t *testing.T) {
	cases := []struct {
		name       string
		remoteAddr string
		cfIP       string
		xff        string
		wantIP     string
		wantKey    string
	}{
		{
			name:       "attacker spoofed leftmost loopback ignored",
			remoteAddr: "127.0.0.1:41234",
			xff:        "127.0.0.1, 203.0.113.5",
			wantIP:     "203.0.113.5",
			wantKey:    "203.0.113.5",
		},
		{
			name:       "attacker spoofed leftmost public IP ignored behind edge+internal hop",
			remoteAddr: "127.0.0.1:41234",
			xff:        "1.2.3.4, 203.0.113.5, 10.0.0.1",
			wantIP:     "203.0.113.5",
			wantKey:    "203.0.113.5",
		},
		{
			name:       "standard single client plus internal proxy hop",
			remoteAddr: "[::1]:54321",
			xff:        "198.51.100.9, 10.0.0.1",
			wantIP:     "198.51.100.9",
			wantKey:    "198.51.100.9",
		},
		{
			name:       "malformed CF-Connecting-IP ignored in favor of valid XFF",
			remoteAddr: "127.0.0.1:54321",
			cfIP:       "not-a-valid-ip",
			xff:        "198.51.100.44",
			wantIP:     "198.51.100.44",
			wantKey:    "198.51.100.44",
		},
		{
			name:       "direct non-loopback strips ephemeral port for rate limit key",
			remoteAddr: "192.0.2.55:49152",
			xff:        "203.0.113.99",
			wantIP:     "192.0.2.55:49152",
			wantKey:    "192.0.2.55",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.cfIP != "" {
				req.Header.Set("CF-Connecting-IP", tc.cfIP)
			}
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if got := ClientIPForLog(req); got != tc.wantIP {
				t.Fatalf("ClientIPForLog = %q, want %q", got, tc.wantIP)
			}
			if gotKey := clientRateLimitKey(req); gotKey != tc.wantKey {
				t.Fatalf("clientRateLimitKey = %q, want %q", gotKey, tc.wantKey)
			}
		})
	}
}

func TestSingleflightAndLRUCache(t *testing.T) {
	// 1. Singleflight coalesces 12 concurrent callers into 1 execution
	var g singleflightGroup[string]
	var runs atomic.Int32
	gate := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]string, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			v, err := g.Do("same-key", func() (string, error) {
				runs.Add(1)
				<-gate
				return "computed-once", nil
			})
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			results[idx] = v
		}(i)
	}
	time.Sleep(15 * time.Millisecond)
	close(gate)
	wg.Wait()
	if got := runs.Load(); got != 1 {
		t.Fatalf("expected singleflight to run fn once, ran %d times", got)
	}
	for i, r := range results {
		if r != "computed-once" {
			t.Fatalf("caller %d got %q, want computed-once", i, r)
		}
	}

	// 2. LRU cache evicts least recently used entry
	lru := newLRUCache[string](2)
	lru.Put("a", "1")
	lru.Put("b", "2")
	// Touch "a" so "b" becomes LRU
	if v, ok := lru.Get("a"); !ok || v != "1" {
		t.Fatalf("expected hit for a")
	}
	lru.Put("c", "3")
	if _, ok := lru.Get("b"); ok {
		t.Fatalf("expected b to be evicted as LRU")
	}
	if lru.Len() != 2 {
		t.Fatalf("expected len=2, got %d", lru.Len())
	}
}

func TestHTTPHandler_AuthRateLimitAndHistoricalCaching(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "studio.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	alice, err := st.UpsertAuthor(context.Background(), store.AuthorConfig{
		ID:          "alice",
		DisplayName: "Alice",
		Email:       "alice@example.com",
	})
	if err != nil {
		t.Fatalf("UpsertAuthor: %v", err)
	}

	eng, err := engine.NewBookEngine(filepath.Join(tmp, "repo"), st, "http://127.0.0.1:8090")
	if err != nil {
		t.Fatalf("NewBookEngine: %v", err)
	}
	handler := NewHTTPHandler(eng, HTTPHandlerOptions{Version: "v0.1.19"})

	// 1. Exhaust 20 bad auth attempts from attacker IP on /u/ and /mcp -> 21st returns 429 + Retry-After
	for i := 0; i < defaultAuthFailureLimit; i++ {
		req := httptest.NewRequest(http.MethodGet, "/u/attacker@example.com:wrongkey/guide", nil)
		req.RemoteAddr = "127.0.0.1:50000"
		req.Header.Set("X-Forwarded-For", "198.51.100.77")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i+1, rec.Code)
		}
	}
	reqBlocked := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`))
	reqBlocked.RemoteAddr = "127.0.0.1:50001"
	reqBlocked.Header.Set("X-Forwarded-For", "198.51.100.77")
	reqBlocked.Header.Set("Authorization", "Bearer wrong")
	recBlocked := httptest.NewRecorder()
	handler.ServeHTTP(recBlocked, reqBlocked)
	if recBlocked.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 Too Many Requests after %d failures, got %d", defaultAuthFailureLimit, recBlocked.Code)
	}
	if recBlocked.Header().Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header on 429 response")
	}

	// 2. Valid co-author from a different IP continues succeeding without penalty
	reqValid := httptest.NewRequest(http.MethodGet, "/u/"+alice.AuthIdentifier()+"/guide", nil)
	reqValid.RemoteAddr = "127.0.0.1:50002"
	reqValid.Header.Set("X-Forwarded-For", "198.51.100.10")
	recValid := httptest.NewRecorder()
	handler.ServeHTTP(recValid, reqValid)
	if recValid.Code != http.StatusOK {
		t.Fatalf("expected valid co-author from other IP to get 200 OK, got %d", recValid.Code)
	}

	// 3. Immutable historical /rev/r1/print returns 200 with immutable Cache-Control and serves cleanly on repeat
	for pass := 1; pass <= 2; pass++ {
		recPrint := httptest.NewRecorder()
		handler.ServeHTTP(recPrint, httptest.NewRequest(http.MethodGet, "/rev/r1/print", nil))
		if recPrint.Code != http.StatusOK {
			t.Fatalf("pass %d /rev/r1/print: expected 200, got %d", pass, recPrint.Code)
		}
		if cc := recPrint.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
			t.Fatalf("pass %d /rev/r1/print: expected immutable Cache-Control, got %q", pass, cc)
		}
	}
	// Repeat /rev/r1/book.md and /chapters/01-system-architecture/history
	for _, path := range []string{"/rev/r1/book.md", "/chapters/01-system-architecture/history"} {
		for pass := 1; pass <= 2; pass++ {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("pass %d %s: expected 200, got %d", pass, path, rec.Code)
			}
		}
	}
}

func TestClassifyErrorStatus_Forbidden(t *testing.T) {
	if got := classifyErrorStatus(engine.ErrPermissionDenied); got != "forbidden" {
		t.Fatalf("expected classifyErrorStatus(engine.ErrPermissionDenied) = %q, got %q", "forbidden", got)
	}
	if got := classifyErrorStatus(store.ErrPermissionDenied); got != "forbidden" {
		t.Fatalf("expected classifyErrorStatus(store.ErrPermissionDenied) = %q, got %q", "forbidden", got)
	}
}
