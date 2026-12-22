package ai

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChatbotLimiter_GetDailyUsage(t *testing.T) {
	limiter := NewChatbotLimiter()
	t.Cleanup(func() {
		// cleanupLoop goroutine runs forever; the limiter is local so it leaks,
		// but that's fine for a unit test.
		_ = limiter
	})

	chatbotID := "chatbot-1"
	userID := "user-1"

	t.Run("zero before any activity", func(t *testing.T) {
		usage := limiter.GetDailyUsage(chatbotID, userID, 500, 100_000)
		assert.Equal(t, 0, usage.RequestsUsed)
		assert.Equal(t, 0, usage.TokensUsed)
		assert.Equal(t, 500, usage.RequestsLimit)
		assert.Equal(t, 100_000, usage.TokensLimit)
		assert.False(t, usage.ResetsAt.IsZero())
	})

	t.Run("reflects request counter after CheckDailyRequestLimit", func(t *testing.T) {
		for i := 0; i < 3; i++ {
			require.True(t, limiter.CheckDailyRequestLimit(chatbotID, userID, 500))
		}
		usage := limiter.GetDailyUsage(chatbotID, userID, 500, 100_000)
		assert.Equal(t, 3, usage.RequestsUsed)
	})

	t.Run("reflects token counter after AddTokenUsage", func(t *testing.T) {
		limiter.AddTokenUsage(chatbotID, userID, 1234)
		usage := limiter.GetDailyUsage(chatbotID, userID, 500, 100_000)
		assert.Equal(t, 1234, usage.TokensUsed)
	})

	t.Run("resets_at is the start of the next local day", func(t *testing.T) {
		usage := limiter.GetDailyUsage(chatbotID, userID, 500, 100_000)
		now := time.Now()
		expectedReset := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).
			Add(24 * time.Hour)
		assert.WithinDuration(t, expectedReset, usage.ResetsAt, time.Second)
	})
}

// TestChatbotLimiter_WithinDoesNotCount covers the peeking checks. They gate
// an earlier step of a request (start_chat) while the request itself is
// counted once, by the message.
func TestChatbotLimiter_WithinDoesNotCount(t *testing.T) {
	cl := &ChatbotLimiter{rateLimits: map[string]*rateLimitEntry{}, dailyUsage: map[string]*dailyUsageEntry{}}

	for i := 0; i < 5; i++ {
		assert.True(t, cl.WithinRateLimit("bot", "user", 2), "looking never consumes the per-minute allowance")
		assert.True(t, cl.WithinDailyRequestLimit("bot", "user", 2), "looking never consumes the daily allowance")
	}

	assert.True(t, cl.CheckRateLimit("bot", "user", 2))
	assert.True(t, cl.WithinRateLimit("bot", "user", 2), "one of two used: another would pass")
	assert.False(t, cl.WithinRateLimit("bot", "user", 1), "one of one used: another would not pass")

	assert.True(t, cl.CheckDailyRequestLimit("bot", "user", 2))
	assert.True(t, cl.WithinDailyRequestLimit("bot", "user", 2))
	assert.False(t, cl.WithinDailyRequestLimit("bot", "user", 1))

	// Counting the second request closes both doors.
	assert.True(t, cl.CheckRateLimit("bot", "user", 2))
	assert.True(t, cl.CheckDailyRequestLimit("bot", "user", 2))
	assert.False(t, cl.WithinRateLimit("bot", "user", 2))
	assert.False(t, cl.WithinDailyRequestLimit("bot", "user", 2))
	assert.False(t, cl.CheckDailyRequestLimit("bot", "user", 2))

	// No limit configured: always within.
	assert.True(t, cl.WithinRateLimit("bot", "user", 0))
	assert.True(t, cl.WithinDailyRequestLimit("bot", "user", 0))
}
