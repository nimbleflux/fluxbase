package ai

import (
	"sync"
	"time"
)

type rateLimitEntry struct {
	count       int
	windowStart time.Time
}

type dailyUsageEntry struct {
	requestCount int
	tokenCount   int
	dayStart     time.Time
}

type ChatbotLimiter struct {
	mu         sync.Mutex
	rateLimits map[string]*rateLimitEntry
	dailyUsage map[string]*dailyUsageEntry
}

func NewChatbotLimiter() *ChatbotLimiter {
	cl := &ChatbotLimiter{
		rateLimits: make(map[string]*rateLimitEntry),
		dailyUsage: make(map[string]*dailyUsageEntry),
	}
	go cl.cleanupLoop()
	return cl
}

func (cl *ChatbotLimiter) key(chatbotID, userID string) string {
	return chatbotID + ":" + userID
}

func (cl *ChatbotLimiter) CheckRateLimit(chatbotID, userID string, limit int) bool {
	if limit <= 0 {
		return true
	}
	cl.mu.Lock()
	defer cl.mu.Unlock()

	k := cl.key(chatbotID, userID)
	now := time.Now()
	entry, ok := cl.rateLimits[k]
	if !ok || now.Sub(entry.windowStart) >= time.Minute {
		cl.rateLimits[k] = &rateLimitEntry{count: 1, windowStart: now}
		return true
	}
	if entry.count >= limit {
		return false
	}
	entry.count++
	return true
}

// WithinRateLimit reports whether one more request would pass the
// per-minute limit right now. Unlike CheckRateLimit it counts nothing: for
// a check that only gates an earlier step (starting a chat) while the
// request itself is counted later (the message).
func (cl *ChatbotLimiter) WithinRateLimit(chatbotID, userID string, limit int) bool {
	if limit <= 0 {
		return true
	}
	cl.mu.Lock()
	defer cl.mu.Unlock()

	entry, ok := cl.rateLimits[cl.key(chatbotID, userID)]
	return !ok || time.Since(entry.windowStart) >= time.Minute || entry.count < limit
}

func (cl *ChatbotLimiter) CheckDailyRequestLimit(chatbotID, userID string, limit int) bool {
	if limit <= 0 {
		return true
	}
	cl.mu.Lock()
	defer cl.mu.Unlock()

	k := cl.key(chatbotID, userID)
	entry := cl.getOrCreateDaily(k)
	if entry.requestCount >= limit {
		return false
	}
	entry.requestCount++
	return true
}

// WithinDailyRequestLimit reports whether one more request would pass the
// daily limit, without counting it. See WithinRateLimit.
func (cl *ChatbotLimiter) WithinDailyRequestLimit(chatbotID, userID string, limit int) bool {
	if limit <= 0 {
		return true
	}
	cl.mu.Lock()
	defer cl.mu.Unlock()

	entry := cl.getOrCreateDaily(cl.key(chatbotID, userID))
	return entry.requestCount < limit
}

func (cl *ChatbotLimiter) CheckDailyTokenBudget(chatbotID, userID string, budget, tokensToAdd int) bool {
	if budget <= 0 {
		return true
	}
	cl.mu.Lock()
	defer cl.mu.Unlock()

	k := cl.key(chatbotID, userID)
	entry := cl.getOrCreateDaily(k)
	return entry.tokenCount+tokensToAdd <= budget
}

func (cl *ChatbotLimiter) AddTokenUsage(chatbotID, userID string, tokens int) {
	if tokens <= 0 {
		return
	}
	cl.mu.Lock()
	defer cl.mu.Unlock()

	k := cl.key(chatbotID, userID)
	entry := cl.getOrCreateDaily(k)
	entry.tokenCount += tokens
}

// DailyUsage is a point-in-time view of the per-user daily counters for a
// chatbot. ResetsAt is the start of the *next* local day (when counters roll).
type DailyUsage struct {
	RequestsUsed  int
	TokensUsed    int
	RequestsLimit int // configured @fluxbase:daily-limit, 0 = unlimited
	TokensLimit   int // configured @fluxbase:token-budget, 0 = unlimited
	ResetsAt      time.Time
}

// GetDailyUsage returns the current per-user daily counters for a chatbot.
// Pass the configured limits in (the limiter itself doesn't know them — they
// live on the Chatbot struct). Used to surface remaining quota in the done
// event (Ask 2) and the GET /api/v1/ai/usage/:chatbotId endpoint.
func (cl *ChatbotLimiter) GetDailyUsage(chatbotID, userID string, requestsLimit, tokensLimit int) DailyUsage {
	cl.mu.Lock()
	defer cl.mu.Unlock()

	k := cl.key(chatbotID, userID)
	entry := cl.getOrCreateDaily(k)

	reset := entry.dayStart.Add(24 * time.Hour)
	return DailyUsage{
		RequestsUsed:  entry.requestCount,
		TokensUsed:    entry.tokenCount,
		RequestsLimit: requestsLimit,
		TokensLimit:   tokensLimit,
		ResetsAt:      reset,
	}
}

func (cl *ChatbotLimiter) getOrCreateDaily(k string) *dailyUsageEntry {
	now := time.Now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	entry, ok := cl.dailyUsage[k]
	if !ok || entry.dayStart != dayStart {
		entry = &dailyUsageEntry{dayStart: dayStart}
		cl.dailyUsage[k] = entry
	}
	return entry
}

func (cl *ChatbotLimiter) cleanupLoop() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		cl.cleanup()
	}
}

func (cl *ChatbotLimiter) cleanup() {
	cl.mu.Lock()
	defer cl.mu.Unlock()

	now := time.Now()
	for k, entry := range cl.rateLimits {
		if now.Sub(entry.windowStart) >= 2*time.Minute {
			delete(cl.rateLimits, k)
		}
	}
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	for k, entry := range cl.dailyUsage {
		if entry.dayStart.Before(dayStart) {
			delete(cl.dailyUsage, k)
		}
	}
}
