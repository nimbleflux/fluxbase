package ai

import (
	"context"
	"math"
	"time"

	"github.com/nimbleflux/fluxbase/internal/ratelimit"
)

// storeChatbotLimiter is the ChatbotLimiter's counterpart for deployments
// with more than one replica: the counters live in the configured ratelimit
// backend (memory, PostgreSQL or Redis) under fixed-window keys, so a
// restart does not forget what a user spent and every replica sees the
// same quota.
//
// The windows are the counter's lifetime, not a rolling rate: a per-minute
// key exists for two minutes, a daily key until the next day is safely in
// the past. GetDailyUsage reads the counts for today's keys, so the reset
// point is the next local midnight, as with the in-memory limiter.
type storeChatbotLimiter struct {
	store ratelimit.Store
}

// NewStoreChatbotLimiter builds the quota limiter on a ratelimit backend.
func NewStoreChatbotLimiter(store ratelimit.Store) chatLimiter {
	return &storeChatbotLimiter{store: store}
}

// quotaCtx bounds a counter read or write. Quota accounting is best-effort:
// a slow backend must not hold a chat turn hostage, and a failed increment
// fails open (the turn proceeds, the next one may be over quota).
func (l *storeChatbotLimiter) quotaCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Second)
}

// increment returns the counter's value after adding one.
func (l *storeChatbotLimiter) increment(key string, window time.Duration) int64 {
	ctx, cancel := l.quotaCtx()
	defer cancel()
	count, err := l.store.Increment(ctx, key, window)
	if err != nil {
		// Fail open: the counter read as 0.
		return 0
	}
	return count
}

// count reads a counter without incrementing it.
func (l *storeChatbotLimiter) count(key string) int64 {
	ctx, cancel := l.quotaCtx()
	defer cancel()
	count, _, err := l.store.Get(ctx, key)
	if err != nil {
		return 0
	}
	return count
}

func (l *storeChatbotLimiter) minuteKey(chatbotID, userID string) string {
	// The bucket changes every minute, which retires the old key.
	return "ai:rl:" + chatbotID + ":" + userID + ":" + time.Now().Format("200601021504")
}

func (l *storeChatbotLimiter) dailyKey(chatbotID, userID string, kind string) string {
	return "ai:" + kind + ":" + chatbotID + ":" + userID + ":" + time.Now().Format("20060102")
}

// WithinRateLimit reports whether one more request would pass the
// per-minute limit, without counting it (the message counts itself).
func (l *storeChatbotLimiter) WithinRateLimit(chatbotID, userID string, limit int) bool {
	if limit <= 0 {
		return true
	}
	return l.count(l.minuteKey(chatbotID, userID)) < int64(limit)
}

func (l *storeChatbotLimiter) CheckRateLimit(chatbotID, userID string, limit int) bool {
	if limit <= 0 {
		return true
	}
	return l.increment(l.minuteKey(chatbotID, userID), 2*time.Minute) <= int64(limit)
}

func (l *storeChatbotLimiter) WithinDailyRequestLimit(chatbotID, userID string, limit int) bool {
	if limit <= 0 {
		return true
	}
	return l.count(l.dailyKey(chatbotID, userID, "req")) < int64(limit)
}

func (l *storeChatbotLimiter) CheckDailyRequestLimit(chatbotID, userID string, limit int) bool {
	if limit <= 0 {
		return true
	}
	return l.increment(l.dailyKey(chatbotID, userID, "req"), 26*time.Hour) <= int64(limit)
}

func (l *storeChatbotLimiter) CheckDailyTokenBudget(chatbotID, userID string, budget, tokensToAdd int) bool {
	if budget <= 0 {
		return true
	}
	return l.count(l.dailyKey(chatbotID, userID, "tok"))+int64(tokensToAdd) <= int64(budget)
}

// AddTokenUsage adds the turn's effective token spend to the day's
// counter, in one backend call.
func (l *storeChatbotLimiter) AddTokenUsage(chatbotID, userID string, tokens int) {
	if tokens <= 0 {
		return
	}
	ctx, cancel := l.quotaCtx()
	defer cancel()
	// Best-effort: a failed add means the next pre-check under-counts.
	_, _ = l.store.Add(ctx, l.dailyKey(chatbotID, userID, "tok"), int64(tokens), 26*time.Hour)
}

// GetDailyUsage reads today's counters for the done event and the usage
// endpoint.
func (l *storeChatbotLimiter) GetDailyUsage(chatbotID, userID string, requestsLimit, tokensLimit int) DailyUsage {
	reset := time.Date(time.Now().Year(), time.Now().Month(), time.Now().Day(), 0, 0, 0, 0, time.Now().Location()).Add(24 * time.Hour)
	return DailyUsage{
		RequestsUsed:  counterToInt(l.count(l.dailyKey(chatbotID, userID, "req"))),
		TokensUsed:    counterToInt(l.count(l.dailyKey(chatbotID, userID, "tok"))),
		RequestsLimit: requestsLimit,
		TokensLimit:   tokensLimit,
		ResetsAt:      reset,
	}
}

// counterToInt narrows a backend counter to int for the wire. A counter is
// non-negative by construction, and the cap only matters on platforms where
// int is 32-bit: a report would saturate there, not wrap negative.
func counterToInt(v int64) int {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < 0 {
		return 0
	}
	return int(v)
}
