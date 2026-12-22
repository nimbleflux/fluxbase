package ai

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/mcp"
)

// fakeMCPResources records which reader the schema builder used.
type fakeMCPResources struct{ called bool }

func (f *fakeMCPResources) ReadResource(context.Context, string, *mcp.AuthContext) ([]mcp.Content, error) {
	f.called = true
	// The MCP schema resource carries the tables as JSON, keyed by name.
	payload, _ := json.Marshal(map[string]any{
		"public.visits": map[string]any{
			"schema": "public", "name": "visits",
			"columns": []map[string]any{{"name": "id", "dataType": "integer", "isNullable": false}},
		},
	})
	return []mcp.Content{{Type: "text", Text: string(payload)}}, nil
}

// TestSQLAgent_BuildSchemaDescription_MCPWhenConfigured covers
// @fluxbase:use-mcp-schema: the schema comes from MCP resources, with
// direct introspection as the fallback when the fetch fails.
func TestSQLAgent_BuildSchemaDescription_MCPWhenConfigured(t *testing.T) {
	newAgent := func(resources MCPResourceReader) *SQLAgent {
		sb := NewSchemaBuilder(nil)
		sb.SetMCPResources(resources)
		return &SQLAgent{deps: &AgentDeps{
			SchemaBuilder: sb,
			Chatbot:       chatbotForStreaming(),
			MCPAuthCtx:    ChatbotAuthContext(nil, chatbotForStreaming()),
		}}
	}

	t.Run("reads from MCP when the chatbot says so", func(t *testing.T) {
		resources := &fakeMCPResources{}
		chatbot := chatbotForStreaming()
		chatbot.UseMCPSchema = true
		agent := newAgent(resources)
		agent.deps.Chatbot = chatbot
		agent.deps.MCPAuthCtx = ChatbotAuthContext(nil, chatbot)

		desc, err := agent.buildSchemaDescription(context.Background())
		require.NoError(t, err)
		assert.True(t, resources.called)
		assert.Contains(t, desc, "public.visits")
	})

	// The direct-introspection path needs a database; it is covered with
	// the integration database below.
	t.Run("direct introspection without the flag", func(t *testing.T) {
		requireDB(t)
		resources := &fakeMCPResources{}
		agent := newAgent(resources)
		agent.deps.SchemaBuilder = NewSchemaBuilder(aiTestDB)

		_, err := agent.buildSchemaDescription(context.Background())
		assert.NoError(t, err)
		assert.False(t, resources.called, "the flag is off: MCP is not read")
	})

	t.Run("MCP failure falls back to direct introspection", func(t *testing.T) {
		requireDB(t)
		chatbot := chatbotForStreaming()
		chatbot.UseMCPSchema = true
		sb := NewSchemaBuilder(aiTestDB)
		sb.SetMCPResources(failingMCPResources{})
		agent := &SQLAgent{deps: &AgentDeps{SchemaBuilder: sb, Chatbot: chatbot, MCPAuthCtx: ChatbotAuthContext(nil, chatbot)}}

		desc, err := agent.buildSchemaDescription(context.Background())
		assert.NoError(t, err, "the MCP failure falls back to introspection instead of failing the turn")
		assert.NotEmpty(t, desc)
	})
}

type failingMCPResources struct{}

func (failingMCPResources) ReadResource(context.Context, string, *mcp.AuthContext) ([]mcp.Content, error) {
	return nil, context.DeadlineExceeded
}
