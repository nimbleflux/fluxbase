package ai

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/nimbleflux/fluxbase/internal/ratelimit"
)

// TestStoreChatbotLimiter_QuotasSurviveAndShare covers the store-backed
// limiter over a real in-memory store: the same counter semantics as the
// in-memory limiter, minus the forgetfulness.
func TestStoreChatbotLimiter_QuotasSurviveAndShare(t *testing.T) {
	lim := NewStoreChatbotLimiter(ratelimit.NewMemoryStore(time.Minute)).(*storeChatbotLimiter)

	// Requests: peeking does not consume, checking does — even the check
	// that fails records the attempt, as it would for any replica.
	for i := 0; i < 3; i++ {
		assert.True(t, lim.WithinDailyRequestLimit("bot", "user", 2), "looking never consumes")
	}
	assert.True(t, lim.CheckDailyRequestLimit("bot", "user", 2))
	assert.True(t, lim.WithinDailyRequestLimit("bot", "user", 2))
	assert.False(t, lim.WithinDailyRequestLimit("bot", "user", 1))
	assert.True(t, lim.CheckDailyRequestLimit("bot", "user", 2))
	assert.False(t, lim.CheckDailyRequestLimit("bot", "user", 2))

	// The same user through a second limiter on the same backend — another
	// replica — sees the same counters: that is the point of the store.
	shared := NewStoreChatbotLimiter(lim.store).(*storeChatbotLimiter)
	assert.False(t, shared.CheckDailyRequestLimit("bot", "user", 2), "the shared backend remembers all four attempts")
	independent := NewStoreChatbotLimiter(ratelimit.NewMemoryStore(time.Minute)).(*storeChatbotLimiter)
	assert.True(t, independent.CheckDailyRequestLimit("bot", "user", 2), "an independent store starts fresh")

	// Per-minute window counts too.
	assert.True(t, lim.CheckRateLimit("bot", "user", 1))
	assert.False(t, lim.CheckRateLimit("bot", "user", 1))

	// Tokens accumulate by amount in one call.
	lim.AddTokenUsage("bot", "user", 1500)
	lim.AddTokenUsage("bot", "user", 500)
	usage := lim.GetDailyUsage("bot", "user", 2, 100000)
	assert.Equal(t, 4, usage.RequestsUsed, "every check counted, including the refused ones")
	assert.Equal(t, 2000, usage.TokensUsed)
	assert.Equal(t, 100000, usage.TokensLimit)
	assert.True(t, usage.ResetsAt.After(time.Now()), "the reset point is in the future")

	// The pre-check honours the accumulated spend.
	assert.False(t, lim.CheckDailyTokenBudget("bot", "user", 1999, 2))
	assert.True(t, lim.CheckDailyTokenBudget("bot", "user", 2000, 0))

	// Different users never share counters.
	assert.True(t, lim.CheckDailyRequestLimit("bot", "stranger", 1))
}

// TestStoreChatbotLimiter_FailsOpen covers a backend that errors: the turn
// proceeds, quota enforcement resumes when the backend recovers.
func TestStoreChatbotLimiter_FailsOpen(t *testing.T) {
	lim := NewStoreChatbotLimiter(failingQuotaStore{}).(*storeChatbotLimiter)

	assert.True(t, lim.CheckDailyRequestLimit("bot", "user", 1), "a failed increment lets the turn through")
	assert.True(t, lim.WithinDailyRequestLimit("bot", "user", 1))
	assert.True(t, lim.CheckRateLimit("bot", "user", 1))
	lim.AddTokenUsage("bot", "user", 100)
	usage := lim.GetDailyUsage("bot", "user", 1, 100)
	assert.Zero(t, usage.RequestsUsed, "a failed read reports nothing spent, never a made-up number")
}

type failingQuotaStore struct{}

func (failingQuotaStore) Get(context.Context, string) (int64, time.Time, error) {
	return 0, time.Time{}, errQuotaBackend
}

func (failingQuotaStore) Increment(context.Context, string, time.Duration) (int64, error) {
	return 0, errQuotaBackend
}

func (failingQuotaStore) Add(context.Context, string, int64, time.Duration) (int64, error) {
	return 0, errQuotaBackend
}

func (failingQuotaStore) Reset(context.Context, string) error { return errQuotaBackend }

func (failingQuotaStore) ResetAll(context.Context, string) error { return errQuotaBackend }

func (failingQuotaStore) Close() error { return nil }

var errQuotaBackend = assert.AnError
