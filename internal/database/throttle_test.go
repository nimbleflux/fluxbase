package database

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestThrottle returns a throttle whose clock is controlled by the test.
func newTestThrottle(t *testing.T, interval time.Duration) (*WriteThrottle, *time.Time) {
	t.Helper()
	clock := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	th := NewWriteThrottle(interval)
	th.now = func() time.Time { return clock }
	return th, &clock
}

func TestWriteThrottle_Allow_OneWritePerKeyPerInterval(t *testing.T) {
	th, _ := newTestThrottle(t, time.Minute)

	assert.True(t, th.Allow("a"), "first use is written")
	assert.False(t, th.Allow("a"), "still inside the interval")
	assert.True(t, th.Allow("b"), "keys are throttled independently")
	assert.False(t, th.Allow("a"))
	assert.False(t, th.Allow("b"))
}

func TestWriteThrottle_Allow_AgainOnceIntervalElapsed(t *testing.T) {
	th, clock := newTestThrottle(t, time.Minute)
	require.True(t, th.Allow("a"))

	*clock = clock.Add(time.Minute - time.Nanosecond)
	assert.False(t, th.Allow("a"), "just before the interval ends")

	*clock = clock.Add(time.Nanosecond)
	assert.True(t, th.Allow("a"), "once the interval has elapsed")
}

func TestWriteThrottle_Allow_ZeroIntervalNeverThrottles(t *testing.T) {
	th, _ := newTestThrottle(t, 0)

	assert.True(t, th.Allow("a"))
	assert.True(t, th.Allow("a"))
}

func TestWriteThrottle_Forget_LetsTheNextWriteThrough(t *testing.T) {
	th, _ := newTestThrottle(t, time.Hour)
	require.True(t, th.Allow("a"))
	require.False(t, th.Allow("a"))

	th.Forget("a")

	assert.True(t, th.Allow("a"), "a write that did not happen must be retried")
}

func TestWriteThrottle_NilAndZeroValue_DoNotThrottle(t *testing.T) {
	var missing *WriteThrottle
	assert.True(t, missing.Allow("a"))
	assert.True(t, missing.Allow("a"))
	assert.NotPanics(t, func() { missing.Forget("a") })

	zero := &WriteThrottle{}
	assert.True(t, zero.Allow("a"))
	assert.True(t, zero.Allow("a"))
	assert.NotPanics(t, func() { zero.Forget("a") })
}

func TestWriteThrottle_Allow_KeyTableStaysBounded(t *testing.T) {
	t.Run("elapsed keys are swept to make room", func(t *testing.T) {
		th, clock := newTestThrottle(t, time.Minute)
		th.maxKeys = 3
		for _, key := range []string{"k0", "k1", "k2"} {
			require.True(t, th.Allow(key))
		}

		*clock = clock.Add(time.Minute)
		require.True(t, th.Allow("k3"))

		assert.Equal(t, map[string]time.Time{"k3": *clock}, th.last)
	})

	t.Run("a table full of live keys is cleared", func(t *testing.T) {
		th, clock := newTestThrottle(t, time.Minute)
		th.maxKeys = 3
		for _, key := range []string{"k0", "k1", "k2"} {
			require.True(t, th.Allow(key))
		}

		require.True(t, th.Allow("k3"))

		assert.Equal(t, map[string]time.Time{"k3": *clock}, th.last)
	})
}

func TestWriteThrottle_Touch_WritesOnceWhileTheKeyIsHot(t *testing.T) {
	th, _ := newTestThrottle(t, time.Minute)

	var calls atomic.Int32
	ran := make(chan struct{}, 128)
	write := func(context.Context) error {
		calls.Add(1)
		ran <- struct{}{}
		return nil
	}

	// Every caller races for the same key, as concurrent requests would.
	var wg sync.WaitGroup
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			th.Touch("hot", time.Second, write)
		}()
	}
	wg.Wait()

	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("the due write never ran")
	}
	// Any extra write was already spawned when Wait returned; give it a
	// moment to be scheduled before counting.
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, int32(1), calls.Load())
	assert.Len(t, ran, 0)
}

func TestWriteThrottle_Touch_RetriesAFailedWrite(t *testing.T) {
	th, _ := newTestThrottle(t, time.Minute)

	var attempts atomic.Int32
	failing := func(context.Context) error {
		attempts.Add(1)
		return errors.New("database is unavailable")
	}
	succeeding := func(context.Context) error {
		attempts.Add(1)
		return nil
	}

	th.Touch("k", time.Second, failing)
	require.Eventually(t, func() bool {
		th.mu.Lock()
		defer th.mu.Unlock()
		_, recorded := th.last["k"]
		return !recorded
	}, 5*time.Second, time.Millisecond, "a failed write must not count as recorded")

	th.Touch("k", time.Second, succeeding)
	require.Eventually(t, func() bool { return attempts.Load() == 2 }, 5*time.Second, time.Millisecond)
	assert.Equal(t, map[string]time.Time{"k": th.now()}, th.snapshotLast())
}

func TestWriteThrottle_Touch_SkipsThrottledWritesEntirely(t *testing.T) {
	th, _ := newTestThrottle(t, time.Minute)
	var called atomic.Bool

	th.Touch("k", time.Second, func(context.Context) error { return nil })
	th.Touch("k", time.Second, func(context.Context) error { called.Store(true); return nil })

	time.Sleep(20 * time.Millisecond)
	assert.False(t, called.Load(), "a throttled write is not run on a goroutine either")
}

func TestWriteThrottle_Touch_BoundsTheWriteWithTheTimeout(t *testing.T) {
	th, _ := newTestThrottle(t, time.Minute)

	got := make(chan context.Context, 1)
	th.Touch("k", 3*time.Second, func(ctx context.Context) error {
		got <- ctx
		return nil
	})

	select {
	case ctx := <-got:
		deadline, ok := ctx.Deadline()
		require.True(t, ok, "the write gets a deadline")
		assert.WithinDuration(t, time.Now().Add(3*time.Second), deadline, time.Second)
	case <-time.After(5 * time.Second):
		t.Fatal("the write never ran")
	}
}

func (t *WriteThrottle) snapshotLast() map[string]time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[string]time.Time, len(t.last))
	for k, v := range t.last {
		out[k] = v
	}
	return out
}
