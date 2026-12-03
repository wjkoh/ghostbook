package server

import (
	"container/list"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wjkoh/ghostbook/internal/engine"
)

const (
	defaultAuthFailureLimit      = 20
	defaultAuthFailureWindow     = 60 * time.Second
	defaultAuthFailureMaxTracked = 4096
	defaultPrintCacheCapacity    = 16
	defaultFullMDCacheCapacity   = 16
	defaultHistoryCacheCapacity  = 64
)

// authFailureLimiter tracks per-IP failed authentication attempts using a bounded
// sliding window. It intentionally only penalizes failing credentials so valid
// co-author requests never incur lockout overhead.
type authFailureLimiter struct {
	mu         sync.Mutex
	limit      int
	window     time.Duration
	maxTracked int
	now        func() time.Time
	entries    map[string][]time.Time
}

func newAuthFailureLimiter(limit int, window time.Duration, maxTracked int) *authFailureLimiter {
	if limit <= 0 {
		limit = defaultAuthFailureLimit
	}
	if window <= 0 {
		window = defaultAuthFailureWindow
	}
	if maxTracked <= 0 {
		maxTracked = defaultAuthFailureMaxTracked
	}
	return &authFailureLimiter{
		limit:      limit,
		window:     window,
		maxTracked: maxTracked,
		now:        time.Now,
		entries:    make(map[string][]time.Time),
	}
}

func (l *authFailureLimiter) isLimited(ip string) (bool, int) {
	if l == nil || ip == "" {
		return false, 0
	}
	now := l.now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	ts := l.pruneLocked(ip, cutoff)
	if len(ts) < l.limit {
		return false, 0
	}
	oldestInWindow := ts[0]
	retryAfter := int(l.window.Seconds())
	if remaining := oldestInWindow.Add(l.window).Sub(now); remaining > 0 {
		retryAfter = int(remaining.Seconds()) + 1
	}
	if retryAfter < 1 {
		retryAfter = 1
	}
	return true, retryAfter
}

func (l *authFailureLimiter) recordFailure(ip string) {
	if l == nil || ip == "" {
		return
	}
	now := l.now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	ts := l.pruneLocked(ip, cutoff)
	if len(ts) == 0 && len(l.entries) >= l.maxTracked {
		l.evictLocked(cutoff)
	}
	ts = append(ts, now)
	if len(ts) > l.limit+4 {
		ts = ts[len(ts)-(l.limit+4):]
	}
	l.entries[ip] = ts
}

func (l *authFailureLimiter) pruneLocked(ip string, cutoff time.Time) []time.Time {
	ts := l.entries[ip]
	if len(ts) == 0 {
		return nil
	}
	keepIdx := 0
	for keepIdx < len(ts) && !ts[keepIdx].After(cutoff) {
		keepIdx++
	}
	if keepIdx == len(ts) {
		delete(l.entries, ip)
		return nil
	}
	if keepIdx > 0 {
		ts = append([]time.Time(nil), ts[keepIdx:]...)
		l.entries[ip] = ts
	}
	return ts
}

func (l *authFailureLimiter) evictLocked(cutoff time.Time) {
	for k := range l.entries {
		l.pruneLocked(k, cutoff)
	}
	if len(l.entries) < l.maxTracked {
		return
	}
	var oldestKey string
	var oldestTime time.Time
	for k, ts := range l.entries {
		if len(ts) == 0 {
			delete(l.entries, k)
			continue
		}
		last := ts[len(ts)-1]
		if oldestKey == "" || last.Before(oldestTime) {
			oldestKey = k
			oldestTime = last
		}
	}
	if oldestKey != "" {
		delete(l.entries, oldestKey)
	}
}

func clientRateLimitKey(r *http.Request) string {
	raw := strings.TrimSpace(ClientIPForLog(r))
	if raw == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = host
	}
	raw = strings.Trim(raw, "[]")
	if ip := net.ParseIP(raw); ip != nil {
		return ip.String()
	}
	return raw
}

func writeTooManyRequests(w http.ResponseWriter, retryAfterSec int) {
	if retryAfterSec < 1 {
		retryAfterSec = 1
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSec))
	w.WriteHeader(http.StatusTooManyRequests)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"code":    "resource_exhausted",
		"message": "too many failed authentication attempts; retry later",
	})
}

// singleflightGroup coalesces concurrent in-flight calls for the same cache key
// without external dependencies.
type singleflightCall[T any] struct {
	done chan struct{}
	val  T
	err  error
}

type singleflightGroup[T any] struct {
	mu    sync.Mutex
	calls map[string]*singleflightCall[T]
}

func (g *singleflightGroup[T]) Do(key string, fn func() (T, error)) (T, error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*singleflightCall[T])
	}
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		<-c.done
		return c.val, c.err
	}
	c := &singleflightCall[T]{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		close(c.done)
	}()

	c.val, c.err = fn()
	return c.val, c.err
}

type lruEntry[V any] struct {
	key string
	val V
}

// lruCache is a bounded thread-safe O(1) LRU cache for immutable or HEAD-keyed renders.
type lruCache[V any] struct {
	mu       sync.Mutex
	capacity int
	ll       *list.List
	items    map[string]*list.Element
}

func newLRUCache[V any](capacity int) *lruCache[V] {
	if capacity <= 0 {
		capacity = 16
	}
	return &lruCache[V]{
		capacity: capacity,
		ll:       list.New(),
		items:    make(map[string]*list.Element, capacity),
	}
}

func (c *lruCache[V]) Get(key string) (V, bool) {
	var zero V
	if c == nil || key == "" {
		return zero, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	el, ok := c.items[key]
	if !ok {
		return zero, false
	}
	c.ll.MoveToFront(el)
	return el.Value.(*lruEntry[V]).val, true
}

func (c *lruCache[V]) Put(key string, val V) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if el, ok := c.items[key]; ok {
		el.Value.(*lruEntry[V]).val = val
		c.ll.MoveToFront(el)
		return
	}
	el := c.ll.PushFront(&lruEntry[V]{key: key, val: val})
	c.items[key] = el
	for c.ll.Len() > c.capacity {
		oldest := c.ll.Back()
		if oldest == nil {
			break
		}
		c.ll.Remove(oldest)
		delete(c.items, oldest.Value.(*lruEntry[V]).key)
	}
}

func (c *lruCache[V]) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

// studioRenderCache owns all per-handler expensive render caches and singleflight
// groups so multiple NewHTTPHandler instances never share package-global mutable maps.
type studioRenderCache struct {
	printHTMLCache *lruCache[[]byte]
	printHTMLGroup singleflightGroup[[]byte]

	fullMDCache *lruCache[*engine.MarkdownExportResult]
	fullMDGroup singleflightGroup[*engine.MarkdownExportResult]

	historyHTMLCache *lruCache[[]byte]
	historyHTMLGroup singleflightGroup[[]byte]
}

func newStudioRenderCache() *studioRenderCache {
	return &studioRenderCache{
		printHTMLCache:   newLRUCache[[]byte](defaultPrintCacheCapacity),
		fullMDCache:      newLRUCache[*engine.MarkdownExportResult](defaultFullMDCacheCapacity),
		historyHTMLCache: newLRUCache[[]byte](defaultHistoryCacheCapacity),
	}
}
