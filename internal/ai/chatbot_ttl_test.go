package ai

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestParseConversationTTL(t *testing.T) {
	cases := []struct {
		value string
		want  time.Duration
	}{
		{value: "24", want: 24 * time.Hour},   // the documented form: hours
		{value: " 72 ", want: 72 * time.Hour}, // the documented form with another number
		{value: "0.5", want: 30 * time.Minute},
		{value: "24h", want: 24 * time.Hour}, // Go durations, as before
		{value: "90m", want: 90 * time.Minute},
		{value: "1h30m", want: 90 * time.Minute},
		{value: "30 days", want: 30 * 24 * time.Hour}, // a count with a unit
		{value: "30 Days", want: 30 * 24 * time.Hour},
		{value: "7d", want: 7 * 24 * time.Hour},
		{value: "2 weeks", want: 14 * 24 * time.Hour},
		{value: "1 week", want: 7 * 24 * time.Hour},
		{value: "1.5 days", want: 36 * time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.value, func(t *testing.T) {
			got, err := parseConversationTTL(tc.value)
			assert.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseConversationTTL_Rejects(t *testing.T) {
	for _, value := range []string{"", "   ", "0", "-24", "0h", "-3 days", "soon", "12 parsecs", "1e400 days", "NaN"} {
		t.Run(value, func(t *testing.T) {
			_, err := parseConversationTTL(value)
			assert.Error(t, err)
		})
	}
}

// TestParseChatbotConfig_ConversationTTL covers the annotation end to end:
// the value lands on the config when it can be read, and the default stays
// when it cannot.
func TestParseChatbotConfig_ConversationTTL(t *testing.T) {
	defaults := DefaultChatbotConfig()

	config := ParseChatbotConfig("/**\n * @fluxbase:conversation-ttl 30 days\n */\nexport default `x`;")
	assert.Equal(t, 30*24*time.Hour, config.ConversationTTL, "the documented 'days' form used to parse as nothing")

	config = ParseChatbotConfig("/**\n * @fluxbase:conversation-ttl 72\n */\nexport default `x`;")
	assert.Equal(t, 72*time.Hour, config.ConversationTTL, "a bare number is hours, as documented")

	config = ParseChatbotConfig("/**\n * @fluxbase:conversation-ttl soon\n */\nexport default `x`;")
	assert.Equal(t, defaults.ConversationTTL, config.ConversationTTL, "an unreadable value keeps the default")
}
