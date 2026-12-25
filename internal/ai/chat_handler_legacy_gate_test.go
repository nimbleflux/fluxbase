package ai

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/mcp"
)

// countingTool is a registry stand-in for a tool the legacy loop may call: it
// counts executions and answers the read-only question however the test needs.
type countingTool struct {
	fakeCustomTool
	calls    int
	readOnly bool
}

func (f *countingTool) CallIsReadOnly(context.Context, map[string]any, *mcp.AuthContext) (bool, error) {
	return f.readOnly, nil
}

func (f *countingTool) Execute(context.Context, map[string]any, *mcp.AuthContext) (*mcp.ToolResult, error) {
	f.calls++
	return &mcp.ToolResult{Content: []mcp.Content{mcp.TextContent("done")}}, nil
}

// legacyGateHandler builds a handler whose MCP executor resolves every call
// to the given registry tool, the way a deployed handler's registry would.
func legacyGateHandler(tool mcp.ToolHandler) *ChatHandler {
	registry := mcp.NewToolRegistry()
	registry.Register(tool)
	h := &ChatHandler{}
	h.SetMCPToolRegistry(registry)
	return h
}

// TestGateWriteCall covers the confirmation gate both tool-execution paths
// share. It is a pure decision: opt-in, read-only answer, confirmer, request.
func TestGateWriteCall(t *testing.T) {
	ctx := context.Background()
	req := ConfirmationRequest{ConversationID: "conv-1", ToolName: "invoke_rpc"}

	t.Run("no opt-in: allowed without a confirmer", func(t *testing.T) {
		_, allowed := gateWriteCall(ctx, actionChatbot(false), false, nil, req)
		assert.True(t, allowed)
	})

	t.Run("nil chatbot: allowed", func(t *testing.T) {
		_, allowed := gateWriteCall(ctx, nil, false, nil, req)
		assert.True(t, allowed)
	})

	t.Run("read-only call runs without asking", func(t *testing.T) {
		asked := false
		confirm := func(context.Context, ConfirmationRequest) ConfirmationDecision {
			asked = true
			return ConfirmationDecision{Reason: "declined"}
		}
		_, allowed := gateWriteCall(ctx, actionChatbot(true), true, confirm, req)
		assert.True(t, allowed)
		assert.False(t, asked, "a read must not interrupt the user")
	})

	t.Run("write with no one to ask is refused", func(t *testing.T) {
		refusal, allowed := gateWriteCall(ctx, actionChatbot(true), false, nil, req)
		assert.False(t, allowed)
		assert.Contains(t, refusal, "did not approve this action (no handler)")
		assert.Contains(t, refusal, "do not retry")
	})

	t.Run("approved write is allowed", func(t *testing.T) {
		confirm := func(context.Context, ConfirmationRequest) ConfirmationDecision {
			return ConfirmationDecision{Approved: true}
		}
		refusal, allowed := gateWriteCall(ctx, actionChatbot(true), false, confirm, req)
		assert.True(t, allowed)
		assert.Empty(t, refusal)
	})

	t.Run("declined write is refused with the reason", func(t *testing.T) {
		confirm := func(context.Context, ConfirmationRequest) ConfirmationDecision {
			return ConfirmationDecision{Reason: "declined"}
		}
		refusal, allowed := gateWriteCall(ctx, actionChatbot(true), false, confirm, req)
		assert.False(t, allowed)
		assert.Contains(t, refusal, "did not approve this action (declined)")
	})

	t.Run("the confirmer receives the call it is asked about", func(t *testing.T) {
		var got ConfirmationRequest
		confirm := func(_ context.Context, r ConfirmationRequest) ConfirmationDecision {
			got = r
			return ConfirmationDecision{Approved: true}
		}
		want := ConfirmationRequest{
			ConversationID: "conv-1",
			Agent:          "react",
			ToolName:       "invoke_rpc",
			ToolArgs:       []byte(`{"procedure":"create-trip"}`),
			Reason:         "Creating your trip.",
		}
		_, allowed := gateWriteCall(ctx, actionChatbot(true), false, confirm, want)
		assert.True(t, allowed)
		assert.Equal(t, want, got)
	})
}

// TestStatementIsReadOnly covers the raw-SQL half of the gate's read-only
// answer, which must agree with the rule RPC procedures and the execute_sql
// MCP tool are judged by.
func TestStatementIsReadOnly(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want bool
	}{
		{"plain select", "SELECT id FROM trips WHERE user_id = $1", true},
		{"select union", "SELECT a FROM x UNION SELECT b FROM y", true},
		{"reading cte", "WITH recent AS (SELECT * FROM visits) SELECT count(*) FROM recent", true},
		{"insert", "INSERT INTO trips (title) VALUES ('Paris')", false},
		{"update", "UPDATE trips SET title = 'x'", false},
		{"delete", "DELETE FROM trips", false},
		{"select into", "SELECT * INTO backup FROM trips", false},
		{"writing cte", "WITH del AS (DELETE FROM trips RETURNING id) SELECT count(*) FROM del", false},
		{"multiple statements", "SELECT 1; SELECT 2", false},
		{"unparseable", "not sql{{", false},
		{"empty", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, StatementIsReadOnly(c.sql))
		})
	}
}

// TestLegacyLoop_ConfirmationGate is the regression test for the confirm-actions
// bypass: the gate lived only on the supervisor's action agent, so a supervisor
// chatbot that fell back to the legacy ReAct loop — on any graph error — and
// every react/strict/none chatbot ran writes with no question at all.
func TestLegacyLoop_ConfirmationGate(t *testing.T) {
	ctx := context.Background()
	// No connection: confirmerFor hands back the refusing stand-in, exactly
	// as it does for a one-shot run. A write must not run.
	chatCtx := &ChatContext{Ctx: ctx}
	args := `{"procedure":"apply-trip-plan-changes","params":{"trip_id":"t"}}`
	call := &ToolCall{
		ID:       "t1",
		Type:     "function",
		Function: FunctionCall{Name: "invoke_rpc", Arguments: args},
	}

	t.Run("opted-in write is refused, not executed", func(t *testing.T) {
		tool := &countingTool{fakeCustomTool: fakeCustomTool{name: "invoke_rpc"}}
		h := legacyGateHandler(tool)

		result, _ := h.executeToolCall(ctx, chatCtx, "conv-1", actionChatbot(true), call, "user-1", "fill my plan", "Applying your plan.")

		assert.Contains(t, result, "did not approve this action")
		assert.Equal(t, 0, tool.calls, "an unapproved write must not run")
	})

	t.Run("without the opt-in the call runs as before", func(t *testing.T) {
		tool := &countingTool{fakeCustomTool: fakeCustomTool{name: "invoke_rpc"}}
		h := legacyGateHandler(tool)

		result, _ := h.executeToolCall(ctx, chatCtx, "conv-1", actionChatbot(false), call, "user-1", "fill my plan", "Applying your plan.")

		assert.Contains(t, result, "done")
		assert.Equal(t, 1, tool.calls)
	})

	t.Run("opted-in read-only call runs unasked", func(t *testing.T) {
		tool := &countingTool{fakeCustomTool: fakeCustomTool{name: "invoke_rpc"}, readOnly: true}
		h := legacyGateHandler(tool)

		result, _ := h.executeToolCall(ctx, chatCtx, "conv-1", actionChatbot(true), call, "user-1", "what is my plan?", "Reading your plan.")

		assert.Contains(t, result, "done")
		assert.Equal(t, 1, tool.calls, "a declared read must not be held for a question")
	})

	t.Run("opted-in raw SQL write is refused before any executor", func(t *testing.T) {
		// execute_sql is not in this chatbot's MCP tools, so the call takes
		// the legacy SQL branch. The handler has no executor: reaching it
		// would crash, which is itself the proof the gate stopped the call.
		h := &ChatHandler{}
		sqlCall := &ToolCall{
			ID:       "t2",
			Type:     "function",
			Function: FunctionCall{Name: "execute_sql", Arguments: `{"sql":"DELETE FROM trips","description":"remove"}`},
		}

		result, _ := h.executeToolCall(ctx, chatCtx, "conv-1", actionChatbot(true), sqlCall, "user-1", "delete my trips", "Deleting your trips.")

		assert.Contains(t, result, "did not approve this action")
	})
}

// TestConfirmationRequest_WireShape pins the confirmation_required payload to
// the shape ai-events documents and the SDKs read. The arguments used to go
// out under the Go field name, so an approval card could name the tool but
// never say what the call would do.
func TestConfirmationRequest_WireShape(t *testing.T) {
	msg := ServerMessage{
		Type:           "confirmation_required",
		ConversationID: "conv-1",
		Confirmation: &ConfirmationRequest{
			ConfirmationID: "c-1",
			Agent:          "action",
			ToolName:       "invoke_rpc",
			ToolArgs:       json.RawMessage(`{"procedure":"create-trip","params":{"title":"Paris"}}`),
			Reason:         "Creating your trip.",
		},
	}
	data, err := json.Marshal(msg)
	require.NoError(t, err)

	var wire struct {
		Type           string `json:"type"`
		ConversationID string `json:"conversation_id"`
		Confirmation   struct {
			ConfirmationID string          `json:"confirmation_id"`
			Agent          string          `json:"agent"`
			ToolName       string          `json:"tool_name"`
			ToolArgs       json.RawMessage `json:"tool_args"`
			Reason         string          `json:"reason"`
		} `json:"confirmation"`
	}
	require.NoError(t, json.Unmarshal(data, &wire))
	assert.Equal(t, "confirmation_required", wire.Type)
	assert.Equal(t, "conv-1", wire.ConversationID)
	assert.Equal(t, "c-1", wire.Confirmation.ConfirmationID)
	assert.Equal(t, "action", wire.Confirmation.Agent)
	assert.Equal(t, "invoke_rpc", wire.Confirmation.ToolName)
	assert.JSONEq(t, `{"procedure":"create-trip","params":{"title":"Paris"}}`, string(wire.Confirmation.ToolArgs))
	assert.Equal(t, "Creating your trip.", wire.Confirmation.Reason)
	assert.NotContains(t, string(data), "ToolArgs", "the Go field name must not leak onto the wire")

	// An omitted reason stays omitted rather than going out empty.
	msg.Confirmation.Reason = ""
	data, err = json.Marshal(msg)
	require.NoError(t, err)
	assert.NotContains(t, string(data), `"reason"`)
}
