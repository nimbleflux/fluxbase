package ai

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These scenarios walk full supervisor turns over a real socket with a
// scripted provider, and pin the observable timeline: which events a client
// sees, in which order, with which payloads. They are the Go counterpart of
// the routing corpora in eval/testdata: plumbing regression, not model
// quality.

// ensurePipelineTables creates the tables the scenarios query. They live in
// the integration database only for these tests.
func ensurePipelineTables(t *testing.T) {
	t.Helper()
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS public.visits (id serial PRIMARY KEY, user_id text, city text, visited_at timestamptz DEFAULT now())`,
		`CREATE TABLE IF NOT EXISTS public.my_trips (id serial PRIMARY KEY, user_id text, destination text)`,
		`CREATE TABLE IF NOT EXISTS public.my_place_visits (id serial PRIMARY KEY, user_id text, place text)`,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE public.visits, public.my_trips, public.my_place_visits TO anon, authenticated, service_role, tenant_service`,
	} {
		if _, err := aiTestDB.Exec(context.Background(), ddl); err != nil {
			require.NoError(t, err, ddl)
		}
	}
	t.Cleanup(func() {
		_, _ = aiTestDB.Exec(context.Background(), `DROP TABLE IF EXISTS public.visits, public.my_trips, public.my_place_visits`)
	})
}

// planResponse is the supervisor's routing decision for the given route.
func planResponse(route string, investigative bool, minToolCalls int) *ChatResponse {
	plan := map[string]any{
		"user_language": "English", "route": []string{route},
		"requires_synthesis": false, "is_investigative": investigative, "min_tool_calls": minToolCalls,
	}
	body, _ := json.Marshal(plan)
	return newSimpleResponse(string(body))
}

// toolCallMessage is a model reply that calls execute_sql once.
func toolCallMessage(sql string) *ChatResponse {
	args, _ := json.Marshal(map[string]string{"sql": sql, "description": "lookup"})
	return &ChatResponse{Choices: []Choice{{Message: Message{
		Role: RoleAssistant, ToolCalls: []ToolCall{{
			ID: "c1", Type: "function",
			Function: FunctionCall{Name: "execute_sql", Arguments: string(args)},
		}},
	}}}}
}

// yesResponse is the verifier's language verdict: yes, it is English.
func yesResponse() *ChatResponse { return newSimpleResponse(`{"yes":true}`) }

// TestPipeline_DataQuestion_VerifiedAndGrounded walks an investigative data
// question end to end: route → refused query (the chatbot's intent rule
// forbids my_trips for restaurant questions) → corrected query → answer →
// verification. The answer arrives as one block, because investigative
// turns are verified before the client sees any of them, and the done event
// carries the verdict.
func TestPipeline_DataQuestion_VerifiedAndGrounded(t *testing.T) {
	requireDB(t)
	ensurePipelineTables(t)
	provider := newFakeProvider("p")
	provider.QueueResponse(planResponse("sql", true, 1))                                 // routing
	provider.QueueResponse(toolCallMessage("SELECT name FROM my_trips"))                 // refused by the intent rule
	provider.QueueResponse(toolCallMessage("SELECT place FROM my_place_visits LIMIT 1")) // runs
	provider.QueueResponse(newSimpleResponse("You visited Cafe Berlin."))                // answer
	provider.QueueResponse(yesResponse())                                                // verifier: language ok
	provider.QueueResponse(groundedResponse(true))                                       // verifier: grounded

	h, chatbot, chatCtx := newSeededChatHandler(t, provider)
	chatbot.IntentRules = []IntentRule{restaurantRule}
	chatbot.AllowedSchemas, chatbot.AllowedTables, chatbot.AllowedOperations = []string{"public"}, []string{"my_trips", "my_place_visits"}, []string{"SELECT"}
	h.executor = NewExecutor(aiTestDB, nil, 100, 5*time.Second)
	client := dialChatClient(t, serveSeeded(t, h, chatCtx))
	conversationID := firstKey(chatCtx.Conversations)

	client.send(ClientMessage{Type: "message", ConversationID: conversationID, Content: "What restaurant did I visit?"})
	done, events := client.until("done", "error", "cancelled")
	require.Equal(t, "done", done.Type, "%s %s", done.Code, done.Error)

	// The timeline: the query result event shows the data behind the
	// answer, and the answer itself arrives as one block — investigative
	// turns are verified before the client sees any of them.
	var sawQueryResult bool
	var contentBlocks []string
	for _, e := range events {
		switch e.Type {
		case "query_result":
			sawQueryResult = true
			assert.Contains(t, e.Query, "my_place_visits")
		case "content":
			contentBlocks = append(contentBlocks, e.Delta)
		}
	}
	assert.True(t, sawQueryResult, "the query result event shows the data behind the answer")
	assert.Equal(t, []string{"You visited Cafe Berlin."}, contentBlocks,
		"one verified block, not streamed deltas")

	require.NotNil(t, done.Verify, "the verdict is on the done event")
	assert.True(t, done.Verify.GroundingOK)
	assert.False(t, done.Verify.Repaired)
	require.NotNil(t, done.Usage)
	assert.Greater(t, done.Usage.TotalTokens, 0)
}

// TestPipeline_Chitchat_StreamsTheAnswer walks a chitchat turn: two provider
// calls (routing + chat agent) and the answer streaming as deltas, with no
// verification overhead.
func TestPipeline_Chitchat_StreamsTheAnswer(t *testing.T) {
	provider := newFakeProvider("p")
	provider.QueueResponse(planResponse("chat", false, 0))
	provider.streamWithContext = func(_ context.Context, req *ChatRequest, cb StreamCallback) error {
		require.False(t, isRoutingCall(req), "the routing call is non-streaming")
		_ = cb(StreamEvent{Type: "content", Delta: "Hi!"})
		return cb(StreamEvent{Type: "done", FinishReason: "stop", Usage: &UsageStats{PromptTokens: 9, CompletionTokens: 2, TotalTokens: 11}})
	}

	h, _, chatCtx := newSeededChatHandler(t, provider)
	client := dialChatClient(t, serveSeeded(t, h, chatCtx))

	client.send(ClientMessage{Type: "message", ConversationID: firstKey(chatCtx.Conversations), Content: "[[chat]] hello"})
	done, events := client.until("done", "error", "cancelled")
	require.Equal(t, "done", done.Type, "%s %s", done.Code, done.Error)

	deltas := contents(events)
	require.Len(t, deltas, 1, "the answer streams as deltas: %v", deltas)
	assert.Equal(t, "Hi!", deltas[0])
	assert.Nil(t, done.Verify, "chitchat is not verified")
	require.NotNil(t, done.Usage)
	assert.Equal(t, 26, done.Usage.TotalTokens, "routing (15) plus the chat agent (11)")
}

// TestPipeline_UngroundedAnswer_IsRepaired walks the repair path end to
// end: the verifier fails the first answer, the repair streams its
// correction, and the verdict says repaired.
func TestPipeline_UngroundedAnswer_IsRepaired(t *testing.T) {
	requireDB(t)
	ensurePipelineTables(t)
	provider := newFakeProvider("p")
	provider.QueueResponse(planResponse("sql", true, 1))
	provider.QueueResponse(toolCallMessage("SELECT count(*) FROM visits"))
	provider.QueueResponse(newSimpleResponse("You have 999 visits.")) // ungrounded
	provider.QueueResponse(yesResponse())                             // language ok
	provider.QueueResponse(groundedResponse(false, "999 is not in the tool results"))
	// The repair pass streams its corrected answer.
	provider.streamWithContext = func(_ context.Context, req *ChatRequest, cb StreamCallback) error {
		require.False(t, isRoutingCall(req), "no second routing in one turn")
		require.Contains(t, req.Messages[len(req.Messages)-1].Content, "999 is not in the tool results")
		_ = cb(StreamEvent{Type: "content", Delta: "You have "})
		_ = cb(StreamEvent{Type: "content", Delta: "12 visits."})
		return cb(StreamEvent{Type: "done", FinishReason: "stop"})
	}

	h, chatbot, chatCtx := newSeededChatHandler(t, provider)
	chatbot.AllowedSchemas, chatbot.AllowedTables, chatbot.AllowedOperations = []string{"public"}, []string{"visits"}, []string{"SELECT"}
	h.executor = NewExecutor(aiTestDB, nil, 100, 5*time.Second)
	client := dialChatClient(t, serveSeeded(t, h, chatCtx))

	client.send(ClientMessage{Type: "message", ConversationID: firstKey(chatCtx.Conversations), Content: "How many visits do I have?"})
	done, events := client.until("done", "error", "cancelled")
	require.Equal(t, "done", done.Type, "%s %s", done.Code, done.Error)

	// The ungrounded answer is withheld: the client sees only the streamed
	// correction, never the wrong text.
	deltas := contents(events)
	require.Len(t, deltas, 2, "%v", deltas)
	assert.Equal(t, "You have ", deltas[0])
	assert.Equal(t, "12 visits.", deltas[1])

	require.NotNil(t, done.Verify)
	assert.False(t, done.Verify.GroundingOK, "the verdict keeps the finding")
	assert.True(t, done.Verify.Repaired)
}
