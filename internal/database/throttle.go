package database

import (
	"context"
	"sync"
	"time"
)

// LastUsedWriteInterval bounds how often a key's last_used_at is written.
// The timestamp only backs "last used" displays, so one write per key per
// interval per process is enough however hot the key is.
const LastUsedWriteInterval = 5 * time.Minute

// defaultThrottleMaxKeys bounds the per-process table of recently written keys.
const defaultThrottleMaxKeys = 10000

// WriteThrottle lets one write per key through per interval. It exists for
// hot-path bookkeeping such as last_used_at, where a write on every request
// costs a round trip (plus a pool connection or a goroutine) for a value that
// does not change meaningfully within the interval, and turns over a row on
// every request. Each process keeps its own view, so N instances write at most
// N times per interval per key.
//
// A nil *WriteThrottle lets every write through, and the zero value throttles
// nothing, so a service built without one behaves like an unthrottled one.
type WriteThrottle struct {
	interval time.Duration
	maxKeys  int
	now      func() time.Time

	mu   sync.Mutex
	last map[string]time.Time
}

// NewWriteThrottle returns a throttle with the given minimum interval between
// writes for the same key.
func NewWriteThrottle(interval time.Duration) *WriteThrottle {
	return &WriteThrottle{
		interval: interval,
		maxKeys:  defaultThrottleMaxKeys,
		now:      time.Now,
		last:     make(map[string]time.Time),
	}
}

// Allow reports whether key is due for a write now, and records it as written.
// Call Forget if the gated write does not happen.
func (t *WriteThrottle) Allow(key string) bool {
	if t == nil {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.now == nil {
		t.now = time.Now
	}
	if t.last == nil {
		t.last = make(map[string]time.Time)
	}
	now := t.now()
	if last, ok := t.last[key]; ok && now.Sub(last) < t.interval {
		return false
	}
	if len(t.last) >= t.maxKeys {
		t.sweepLocked(now)
	}
	t.last[key] = now
	return true
}

// Forget drops key's record so the next Allow lets a write through, for when
// the write it gated failed.
func (t *WriteThrottle) Forget(key string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	delete(t.last, key)
	t.mu.Unlock()
}

// Touch runs write for key on a background goroutine if key is due. write gets
// a context bounded by timeout. A write that returns an error is not counted,
// so the next request retries it. write must not touch the request context:
// it runs after the handler has returned.
func (t *WriteThrottle) Touch(key string, timeout time.Duration, write func(ctx context.Context) error) {
	if !t.Allow(key) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := write(ctx); err != nil {
			t.Forget(key)
		}
	}()
}

// sweepLocked drops every key whose interval has elapsed. If the table is
// still full (more distinct keys in one interval than maxKeys), it is cleared
// outright: the bound matters more than keeping those entries.
func (t *WriteThrottle) sweepLocked(now time.Time) {
	for key, last := range t.last {
		if now.Sub(last) >= t.interval {
			delete(t.last, key)
		}
	}
	if len(t.last) >= t.maxKeys {
		t.last = make(map[string]time.Time)
	}
}
