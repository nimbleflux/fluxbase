package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// restaurantRule is the rule from the report that motivated this: a question
// about restaurants must not be answered from the trips table.
var restaurantRule = IntentRule{
	Keywords:       []string{"restaurant", "cafe", "food"},
	RequiredTable:  "my_place_visits",
	ForbiddenTable: "my_trips",
}

func chatbotWithRestaurantRule() *Chatbot {
	chatbot := &Chatbot{Name: "bot", AllowedSchemas: []string{"public"}, AllowedTables: []string{"my_trips", "my_place_visits"}, AllowedOperations: []string{"SELECT"}}
	chatbot.ApplyConfig(DefaultChatbotConfig())
	chatbot.IntentRules = []IntentRule{restaurantRule}
	return chatbot
}

// toolCallResponse is a model reply that calls execute_sql.
func toolCallResponse(id, sql string) *ChatResponse {
	args, _ := json.Marshal(map[string]string{"sql": sql, "description": "lookup"})
	return &ChatResponse{
		Choices: []Choice{{Message: Message{
			Role: RoleAssistant, ToolCalls: []ToolCall{{ID: id, Type: "function", Function: FunctionCall{Name: "execute_sql", Arguments: string(args)}}},
		}}},
		Usage: &UsageStats{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
	}
}

// toolMessages returns the tool-role messages of a request.
func toolMessages(req *ChatRequest) []Message {
	var out []Message
	for _, m := range req.Messages {
		if m.Role == RoleTool {
			out = append(out, m)
		}
	}
	return out
}

// TestSQLAgent_IntentRulesRefuseTheQuery covers the SQL specialist when the
// model queries a table the chatbot's rules forbid for this question. The
// query was run all the same before; the rules were only enforced on the
// legacy path.
func TestSQLAgent_IntentRulesRefuseTheQuery(t *testing.T) {
	provider := newFakeProvider("p")
	provider.QueueResponse(toolCallResponse("call-1", "SELECT name FROM my_trips LIMIT 5"))
	provider.QueueResponse(newSimpleResponse("You have not recorded any restaurant visits."))
	sender := newCaptureSender()
	state := NewState()
	state.SetUserMessage("What restaurant did I visit?")

	// An executor without a database: a query that reached it would panic.
	err := NewSQLAgent(&AgentDeps{
		Chatbot: chatbotWithRestaurantRule(), Provider: provider, SQLExecutor: &Executor{},
		ConversationID: "c1", Sender: sender,
	}).Run(context.Background(), state)
	require.NoError(t, err)

	requests := provider.Requests()
	require.Len(t, requests, 2)
	tools := toolMessages(requests[1])
	require.Len(t, tools, 1)
	assert.Contains(t, tools[0].Content, "Intent validation failed")
	assert.Contains(t, tools[0].Content, "my_place_visits", "the model is told which table to use instead")
	assert.Empty(t, sender.queryResults, "the forbidden query is never executed")

	rule := restaurantRule
	assert.Equal(t, []MatchedIntentRule{{
		Keyword: "restaurant", RequiredTable: rule.RequiredTable, ForbiddenTable: rule.ForbiddenTable,
	}}, state.MatchedIntentRules(), "the rule that fired is reported")
}

// TestSQLAgent_RequiredColumnsAreEnforced covers a chatbot that requires
// certain columns on queries to a table.
func TestSQLAgent_RequiredColumnsAreEnforced(t *testing.T) {
	chatbot := chatbotWithRestaurantRule()
	chatbot.IntentRules = nil
	chatbot.RequiredColumns = RequiredColumnsMap{"my_place_visits": []string{"visited_at"}}

	provider := newFakeProvider("p")
	provider.QueueResponse(toolCallResponse("call-1", "SELECT name FROM my_place_visits LIMIT 5"))
	provider.QueueResponse(newSimpleResponse("done"))
	sender := newCaptureSender()
	state := NewState()
	state.SetUserMessage("What did I visit?")

	err := NewSQLAgent(&AgentDeps{Chatbot: chatbot, Provider: provider, SQLExecutor: &Executor{}, ConversationID: "c1", Sender: sender}).Run(context.Background(), state)
	require.NoError(t, err)
	tools := toolMessages(provider.Requests()[1])
	require.Len(t, tools, 1)
	assert.Contains(t, tools[0].Content, "Required columns missing")
	assert.Empty(t, sender.queryResults)
}

// TestSupervisorTurn_ReportsMatchedIntentRules covers the done event of a
// turn whose SQL specialist was refused: the rule that fired is on it, as it
// is for a legacy turn.
func TestSupervisorTurn_ReportsMatchedIntentRules(t *testing.T) {
	requireDB(t) // the SQL specialist reads the schema description
	provider := newFakeProvider("p")
	provider.QueueResponse(routingResponse("sql"))
	provider.QueueResponse(toolCallResponse("call-1", "SELECT name FROM my_trips LIMIT 5"))
	provider.QueueResponse(newSimpleResponse("You have not recorded any restaurant visits."))
	h, chatbot, chatCtx := newSeededChatHandler(t, provider)
	chatbot.IntentRules = []IntentRule{restaurantRule}
	chatbot.AllowedSchemas, chatbot.AllowedTables, chatbot.AllowedOperations = []string{"public"}, []string{"my_trips", "my_place_visits"}, []string{"SELECT"}
	h.executor = &Executor{}
	client := dialChatClient(t, serveSeeded(t, h, chatCtx))

	client.send(ClientMessage{Type: "message", ConversationID: firstKey(chatCtx.Conversations), Content: "What restaurant did I visit?"})
	done, events := client.until("done", "error", "cancelled")
	require.Equal(t, "done", done.Type, "%s %s", done.Code, done.Error)
	assert.Equal(t, "You have not recorded any restaurant visits.", strings.Join(contents(events), ""))
	require.Len(t, done.MatchedIntentRules, 1)
	assert.Equal(t, "restaurant", done.MatchedIntentRules[0].Keyword)
	assert.Equal(t, "my_trips", done.MatchedIntentRules[0].ForbiddenTable)
}
