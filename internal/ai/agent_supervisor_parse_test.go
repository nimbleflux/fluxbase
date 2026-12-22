package ai

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The supervisor's plan is model output, so the parser gets what models
// actually emit: fenced JSON, prose around it, a route as a bare name, a
// language as a number, and agent names that do not exist.

func TestParseSupervisorPlan_TolerantShapes(t *testing.T) {
	t.Run("prose and fences around the JSON", func(t *testing.T) {
		plan, err := parseSupervisorPlan("Here is my plan:\n```json\n{\"user_language\":\"English\",\"route\":[\"sql\"]}\n```")
		require.NoError(t, err)
		assert.Equal(t, []string{"sql"}, plan.Route)
	})

	t.Run("route as a bare name", func(t *testing.T) {
		plan, err := parseSupervisorPlan(`{"user_language": 5, "route": "sql", "is_investigative": true}`)
		require.NoError(t, err)
		assert.Equal(t, []string{"sql"}, plan.Route)
		assert.Equal(t, "5", plan.UserLanguage, "a numeric language keeps its text")
		assert.True(t, plan.IsInvestigative)
	})

	t.Run("unknown agents are dropped, not fatal", func(t *testing.T) {
		plan, err := parseSupervisorPlan(`{"route": ["sql", "database", "chat"]}`)
		require.NoError(t, err)
		assert.Equal(t, []string{"sql", "chat"}, plan.Route)
		assert.Equal(t, []string{"database"}, plan.Dropped)
	})

	t.Run("no JSON at all still fails", func(t *testing.T) {
		_, err := parseSupervisorPlan("I would route this to the SQL agent.")
		assert.Error(t, err)
	})

	t.Run("route with only unknown agents", func(t *testing.T) {
		plan, err := parseSupervisorPlan(`{"route": ["database"]}`)
		require.NoError(t, err)
		assert.Empty(t, plan.Route)
		assert.Equal(t, []string{"database"}, plan.Dropped)
		// The caller routes an empty route to chat.
	})
}

// TestTrimHistory covers the supervisor's history budget: newest messages
// first, whole messages, never the prompts.
func TestTrimHistory(t *testing.T) {
	msgs := []Message{
		{Role: RoleSystem, Content: "system prompt"},
		{Role: RoleUser, Content: strings.Repeat("a", 400)},
		{Role: RoleAssistant, Content: strings.Repeat("b", 400)},
		{Role: RoleUser, Content: strings.Repeat("c", 400)},
		{Role: RoleAssistant, Content: "short"},
	}
	trimmed := trimHistory(msgs, 500)
	require.Len(t, trimmed, 2)
	assert.Equal(t, strings.Repeat("c", 400), trimmed[0].Content)
	assert.Equal(t, "short", trimmed[1].Content)

	assert.Len(t, trimHistory(msgs, 100000), 4, "a large budget keeps everything but the system prompt")
}

// TestSupervisorAgent_RoutesFollowUpsWithHistory covers the supervisor's
// routing request carrying the recent turns.
func TestSupervisorAgent_RoutesFollowUpsWithHistory(t *testing.T) {
	provider := newFakeProvider("p")
	var seen *ChatRequest
	provider.SetChatFn(func(req *ChatRequest) (*ChatResponse, error) {
		seen = req
		return newSimpleResponse(`{"user_language":"English","route":["sql"],"is_investigative":true,"min_tool_calls":1}`), nil
	})
	state := NewState()
	state.SetUserMessage("and in Berlin?")
	state.SetConversationHistory([]Message{
		{Role: RoleUser, Content: "How many visits do I have?"},
		{Role: RoleAssistant, Content: "You have 12 visits."},
	})
	require.NoError(t, NewSupervisorAgent(&AgentDeps{Chatbot: chatbotForStreaming(), Provider: provider}).Run(context.Background(), state))

	require.NotNil(t, seen)
	var userContents []string
	for _, m := range seen.Messages {
		if m.Role == RoleUser {
			userContents = append(userContents, m.Content)
		}
	}
	assert.Contains(t, userContents, "How many visits do I have?", "the routing call sees the turn the follow-up refers to")
}
