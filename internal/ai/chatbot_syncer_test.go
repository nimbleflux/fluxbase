package ai

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	syncframework "github.com/nimbleflux/fluxbase/internal/sync"
)

// syncerTestDefinition is a chatbot definition with the given limit
// annotations. The description line is what makes the block a valid one.
func syncerTestDefinition(limits string) string {
	return "/**\n" +
		" * @fluxbase:description Answers questions about trips.\n" +
		limits +
		" */\n" +
		"\n" +
		"export default `You answer questions about trips.`;\n"
}

// parseForSync parses a chatbot definition the way a sync does.
func parseForSync(t *testing.T, limits string) *Chatbot {
	t.Helper()
	chatbot, err := NewLoader("").ParseChatbotFromCode(syncerTestDefinition(limits), "default")
	require.NoError(t, err)
	return chatbot
}

func TestParseChatbotConfig_UsageLimitsProvenance(t *testing.T) {
	t.Run("defaults are not marked as set", func(t *testing.T) {
		chatbot := parseForSync(t, "")

		assert.False(t, chatbot.HasDailyRequestLimit)
		assert.False(t, chatbot.HasDailyTokenBudget)
		assert.Equal(t, DefaultChatbotConfig().DailyRequestLimit, chatbot.DailyRequestLimit)
		assert.Equal(t, DefaultChatbotConfig().DailyTokenBudget, chatbot.DailyTokenBudget)
	})

	t.Run("annotations are marked as set, zero included", func(t *testing.T) {
		chatbot := parseForSync(t, " * @fluxbase:daily-limit 0\n * @fluxbase:token-budget 0/day\n")

		assert.True(t, chatbot.HasDailyRequestLimit)
		assert.True(t, chatbot.HasDailyTokenBudget)
		assert.Equal(t, 0, chatbot.DailyRequestLimit)
		assert.Equal(t, 0, chatbot.DailyTokenBudget)
	})
}

func TestKeepOperatorLimits(t *testing.T) {
	// An admin lifted the limits in the dashboard: zero means unlimited.
	stored := &Chatbot{DailyRequestLimit: 0, DailyTokenBudget: 0}

	t.Run("a definition without limits keeps what the admin set", func(t *testing.T) {
		chatbot := parseForSync(t, "")
		require.False(t, chatbot.HasDailyRequestLimit)
		require.False(t, chatbot.HasDailyTokenBudget)
		// Left alone, the parsed defaults would overwrite the stored values.
		require.NotZero(t, chatbot.DailyRequestLimit)

		keepOperatorLimits(chatbot, stored)

		assert.Equal(t, 0, chatbot.DailyRequestLimit)
		assert.Equal(t, 0, chatbot.DailyTokenBudget)
	})

	t.Run("a definition that sets limits is followed", func(t *testing.T) {
		chatbot := parseForSync(t, " * @fluxbase:daily-limit 200\n * @fluxbase:token-budget 100000/day\n")

		keepOperatorLimits(chatbot, stored)

		assert.Equal(t, 200, chatbot.DailyRequestLimit)
		assert.Equal(t, 100000, chatbot.DailyTokenBudget)
	})

	t.Run("each limit is decided on its own", func(t *testing.T) {
		stored := &Chatbot{DailyRequestLimit: 25, DailyTokenBudget: 50000}
		chatbot := parseForSync(t, " * @fluxbase:daily-limit 200\n")

		keepOperatorLimits(chatbot, stored)

		assert.Equal(t, 200, chatbot.DailyRequestLimit)
		assert.Equal(t, 50000, chatbot.DailyTokenBudget)
	})
}

// TestChatbotSyncer_KeepsOperatorLimits replays what a synced deployment
// goes through: a sync creates the chatbot, an admin lifts its limits in the
// dashboard, and the next restart syncs the definition again.
func TestChatbotSyncer_KeepsOperatorLimits(t *testing.T) {
	requireDB(t)
	ctx := aiTestCtx(t)
	storage := NewStorage(aiTestDB)
	handler := NewHandler(storage, NewLoader(""), nil, nil)
	name := "limits-" + uuid.New().String()[:8]

	sync := func(limits string) {
		syncer := newChatbotSyncer(handler, "default")
		result, err := syncframework.Execute[chatbotSyncItem](ctx, syncer,
			[]chatbotSyncItem{{name: name, code: syncerTestDefinition(limits)}},
			syncframework.Options{Namespace: "default"},
		)
		require.NoError(t, err)
		require.Empty(t, result.Errors)
	}
	stored := func() *Chatbot {
		chatbot, err := storage.GetChatbotByName(ctx, "default", name)
		require.NoError(t, err)
		return chatbot
	}

	sync(" * @fluxbase:daily-limit 200\n * @fluxbase:token-budget 100000/day\n")
	chatbot := stored()
	t.Cleanup(func() { _ = storage.DeleteChatbot(context.Background(), chatbot.ID) })
	require.Equal(t, 200, chatbot.DailyRequestLimit)

	chatbot.DailyRequestLimit, chatbot.DailyTokenBudget = 0, 0
	require.NoError(t, storage.UpdateChatbot(ctx, chatbot))

	sync("")
	chatbot = stored()
	assert.Equal(t, 0, chatbot.DailyRequestLimit, "a sync must not restore a limit the admin lifted")
	assert.Equal(t, 0, chatbot.DailyTokenBudget, "a sync must not restore a budget the admin lifted")

	sync(" * @fluxbase:daily-limit 50\n")
	chatbot = stored()
	assert.Equal(t, 50, chatbot.DailyRequestLimit, "a limit the definition sets is applied")
	assert.Equal(t, 0, chatbot.DailyTokenBudget)
}
