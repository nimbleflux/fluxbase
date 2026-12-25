package ai

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// confirmingToolExecutor is an MCP executor stand-in that records whether a
// tool ran. The real one needs a registry and a database. readOnly names the
// calls the stand-in vouches for as reads.
type confirmingToolExecutor struct {
	ran      []string
	readOnly map[string]bool
}

func (e *confirmingToolExecutor) ExecuteTool(_ context.Context, name string, _ map[string]any, _ *ChatContext, _ *Chatbot) (*ExecuteToolResult, error) {
	e.ran = append(e.ran, name)
	return &ExecuteToolResult{Content: "ok"}, nil
}

func (e *confirmingToolExecutor) GetAvailableTools(*Chatbot) []ToolDefinition {
	return []ToolDefinition{{Name: "invoke_rpc", Description: "Run a stored procedure"}}
}

func (e *confirmingToolExecutor) CallIsReadOnly(_ context.Context, name string, _ map[string]any, _ *ChatContext, _ *Chatbot) bool {
	return e.readOnly[name]
}

// actionCall builds the action agent's tool loop input: one call to a write
// tool, answered by a final text.
func actionCall(t *testing.T, args string) *fakeProvider {
	t.Helper()
	provider := newFakeProvider("p")
	callArgs, _ := json.Marshal(map[string]any{})
	_ = callArgs
	provider.QueueResponse(&ChatResponse{Choices: []Choice{{Message: Message{
		Role: RoleAssistant, Content: "Doing the thing.",
		ToolCalls: []ToolCall{{
			ID: "t1", Type: "function",
			Function: FunctionCall{Name: "invoke_rpc", Arguments: args},
		}},
	}}}})
	provider.QueueResponse(newSimpleResponse("Done."))
	return provider
}

// actionChatbot is a chatbot with one execution-category MCP tool.
func actionChatbot(confirm bool) *Chatbot {
	c := chatbotForStreaming()
	c.ConfirmActions = confirm
	c.MCPTools = []string{"invoke_rpc"}
	return c
}

// TestActionAgent_ConfirmationGate covers @fluxbase:confirm-actions: an
// approved call runs, a declined one reports a refusal to the model without
// running, and a chatbot without the opt-in runs directly as before.
func TestActionAgent_ConfirmationGate(t *testing.T) {
	args := `{"procedure":"add_visit","params":{"city":"Berlin"}}`

	t.Run("approved action runs", func(t *testing.T) {
		executor := &confirmingToolExecutor{}
		provider := actionCall(t, args)
		agent := NewActionAgent(&AgentDeps{
			Chatbot: actionChatbot(true), Provider: provider,
			MCPExecutor: executor,
			Confirmer: func(_ context.Context, req ConfirmationRequest) ConfirmationDecision {
				assert.Equal(t, "invoke_rpc", req.ToolName)
				assert.Equal(t, "action", req.Agent)
				return ConfirmationDecision{Approved: true}
			},
		})
		state := NewState()
		state.SetUserMessage("Add a visit in Berlin")

		require.NoError(t, agent.Run(context.Background(), state))
		assert.Equal(t, []string{"invoke_rpc"}, executor.ran)
	})

	t.Run("declined action is not run", func(t *testing.T) {
		executor := &confirmingToolExecutor{}
		provider := actionCall(t, args)
		agent := NewActionAgent(&AgentDeps{
			Chatbot: actionChatbot(true), Provider: provider,
			MCPExecutor: executor,
			Confirmer: func(context.Context, ConfirmationRequest) ConfirmationDecision {
				return ConfirmationDecision{Reason: "declined"}
			},
		})
		state := NewState()
		state.SetUserMessage("Add a visit in Berlin")

		require.NoError(t, agent.Run(context.Background(), state))
		assert.Empty(t, executor.ran, "the declined tool never executed")
		// The model is told the action did not happen, in the tool message.
		tools := toolMessages(provider.Requests()[1])
		require.Len(t, tools, 1)
		assert.Contains(t, tools[0].Content, "did not approve")
		assert.Contains(t, tools[0].Content, "declined")
	})

	t.Run("timed-out confirmation is not run", func(t *testing.T) {
		executor := &confirmingToolExecutor{}
		provider := actionCall(t, args)
		agent := NewActionAgent(&AgentDeps{
			Chatbot: actionChatbot(true), Provider: provider,
			MCPExecutor: executor,
			Confirmer: func(context.Context, ConfirmationRequest) ConfirmationDecision {
				return ConfirmationDecision{Reason: "timeout"}
			},
		})
		state := NewState()
		state.SetUserMessage("Add a visit in Berlin")

		require.NoError(t, agent.Run(context.Background(), state))
		assert.Empty(t, executor.ran)
	})

	t.Run("without the opt-in nothing is asked", func(t *testing.T) {
		executor := &confirmingToolExecutor{}
		provider := actionCall(t, args)
		agent := NewActionAgent(&AgentDeps{
			Chatbot: actionChatbot(false), Provider: provider,
			MCPExecutor: executor,
		})
		state := NewState()
		state.SetUserMessage("Add a visit in Berlin")

		require.NoError(t, agent.Run(context.Background(), state))
		assert.Equal(t, []string{"invoke_rpc"}, executor.ran, "the historical behaviour: run directly")
	})

	t.Run("opted in but nobody to ask refuses the tool", func(t *testing.T) {
		executor := &confirmingToolExecutor{}
		provider := actionCall(t, args)
		agent := NewActionAgent(&AgentDeps{
			Chatbot: actionChatbot(true), Provider: provider,
			MCPExecutor: executor, // no Confirmer
		})
		state := NewState()
		state.SetUserMessage("Add a visit in Berlin")

		require.NoError(t, agent.Run(context.Background(), state))
		assert.Empty(t, executor.ran, "a confirmable tool never runs without someone to ask")
	})

	t.Run("a call declared read-only runs without a question", func(t *testing.T) {
		// A chatbot that reads through invoke_rpc (stored lookups, a geocoder
		// behind invoke_function) stays usable with the opt-in: the reads the
		// target declares with @fluxbase:readonly are not worth a question.
		executor := &confirmingToolExecutor{readOnly: map[string]bool{"invoke_rpc": true}}
		provider := actionCall(t, `{"name":"get-trip-summary","params":{"trip_id":"11111111-1111-4111-8111-111111111111"}}`)
		agent := NewActionAgent(&AgentDeps{
			Chatbot: actionChatbot(true), Provider: provider,
			MCPExecutor: executor, // no Confirmer: asking would refuse the call
		})
		state := NewState()
		state.SetUserMessage("Summarize my Berlin trip")

		require.NoError(t, agent.Run(context.Background(), state))
		assert.Equal(t, []string{"invoke_rpc"}, executor.ran, "the read runs unasked")
	})
}

// TestParseChatbotConfig_ConfirmActions covers the annotation.
func TestParseChatbotConfig_ConfirmActions(t *testing.T) {
	config := ParseChatbotConfig("/**\n * @fluxbase:confirm-actions true\n */\nexport default `x`;")
	assert.True(t, config.ConfirmActions)

	config = ParseChatbotConfig("/**\n */\nexport default `x`;")
	assert.False(t, config.ConfirmActions, "the annotation absent keeps direct execution")

	chatbot := &Chatbot{Name: "bot"}
	chatbot.ApplyConfig(config)
	assert.False(t, chatbot.ConfirmActions)
}

// TestConfirmerFor_CoversTheWiring covers which confirmer a turn gets.
func TestConfirmerFor_CoversTheWiring(t *testing.T) {
	h := &ChatHandler{}

	assert.Nil(t, h.confirmerFor(nil, actionChatbot(false)), "no opt-in, no confirmer")

	optedIn := actionChatbot(true)
	assert.NotNil(t, h.confirmerFor(nil, optedIn), "opted in without a connection: the refusing stand-in")
	// With a connection but no send method wired, the live confirmer is
	// returned and asks over the socket.
	live := h.confirmerFor(&ChatContext{Ctx: context.Background()}, optedIn)
	require.NotNil(t, live)
}

// TestParseConfirmationTimeout covers the per-chatbot override of how long a
// confirm-actions question waits. Plan proposals are long; reviewing a dozen
// items past the 2m default drops a late approval silently, so deployments
// raise it per chatbot. The value rides PopulateDerivedFields (no DB column).
func TestParseConfirmationTimeout(t *testing.T) {
	chatbot := &Chatbot{Name: "bot", Code: "/**\n * @fluxbase:confirmation-timeout 10m\n */\nexport default `x`;"}
	chatbot.PopulateDerivedFields()
	assert.Equal(t, 10*time.Minute, chatbot.ConfirmationTimeout)

	// Hours, bare numbers (hours), and h+m compounds all parse via the
	// conversation-ttl shape parser.
	chatbot = &Chatbot{Name: "bot", Code: "/**\n * @fluxbase:confirmation-timeout 1h30m\n */\nexport default `x`;"}
	chatbot.PopulateDerivedFields()
	assert.Equal(t, 90*time.Minute, chatbot.ConfirmationTimeout)

	// Absent annotation keeps the zero value: confirmerFor then applies the
	// 2m default.
	chatbot = &Chatbot{Name: "bot", Code: "/**\n */\nexport default `x`;"}
	chatbot.PopulateDerivedFields()
	assert.Zero(t, chatbot.ConfirmationTimeout)

	// Garbage values keep the default rather than poisoning every question.
	chatbot = &Chatbot{Name: "bot", Code: "/**\n * @fluxbase:confirmation-timeout banana\n */\nexport default `x`;"}
	chatbot.PopulateDerivedFields()
	assert.Zero(t, chatbot.ConfirmationTimeout)
}
