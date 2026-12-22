package ai

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/ai/integrations"
)

// TestCapabilitySet covers what each specialist needs before the supervisor
// may advertise or route to it.
func TestCapabilitySet(t *testing.T) {
	chatbot := func() *Chatbot {
		c := &Chatbot{Name: "bot"}
		c.ApplyConfig(DefaultChatbotConfig())
		return c
	}

	t.Run("sql and chat are always available", func(t *testing.T) {
		caps := capabilitySet(chatbot(), &AgentDeps{})
		assert.True(t, caps.SQL)
		assert.True(t, caps.Chat)
		assert.False(t, caps.KB)
		assert.False(t, caps.Action)
		assert.False(t, caps.Web)
	})

	t.Run("kb needs knowledge bases and a retrieval service", func(t *testing.T) {
		c := chatbot()
		c.KnowledgeBases = []string{"kb-1"}
		assert.False(t, capabilitySet(c, &AgentDeps{}).KB, "no retrieval service wired")
		assert.True(t, capabilitySet(c, &AgentDeps{RAGService: &RAGService{}}).KB)
		assert.False(t, capabilitySet(chatbot(), &AgentDeps{RAGService: &RAGService{}}).KB, "no KBs configured")
	})

	t.Run("action needs execution tools", func(t *testing.T) {
		c := chatbot()
		c.MCPTools = []string{"query_table"} // read-only category
		assert.False(t, capabilitySet(c, &AgentDeps{MCPExecutor: &MCPToolExecutor{}}).Action)

		c.MCPTools = []string{"invoke_rpc"}
		assert.True(t, capabilitySet(c, &AgentDeps{MCPExecutor: &MCPToolExecutor{}}).Action)

		assert.False(t, capabilitySet(c, &AgentDeps{}).Action, "no executor wired")
	})

	t.Run("web needs the flag and an integrations storage", func(t *testing.T) {
		c := chatbot()
		c.WebSearchEnabled = true
		assert.False(t, capabilitySet(c, &AgentDeps{}).Web)
		wired := capabilitySet(c, &AgentDeps{Integrations: integrations.NewStorage(nil, nil, nil)})
		assert.True(t, wired.Web)
		assert.False(t, capabilitySet(chatbot(), &AgentDeps{Integrations: integrations.NewStorage(nil, nil, nil)}).Web, "the flag is off")
	})
}

// TestAgentList_ListsOnlyAvailableAgents covers the prompt's agent block.
func TestAgentList_ListsOnlyAvailableAgents(t *testing.T) {
	full := agentList(AgentCapabilities{SQL: true, KB: true, Action: true, Web: true, Chat: true})
	for _, name := range []string{"sql", "kb", "action", "web", "chat"} {
		assert.Contains(t, full, `"`+name+`"`)
	}

	minimal := agentList(AgentCapabilities{SQL: true, Chat: true})
	assert.Contains(t, minimal, `"sql"`)
	assert.Contains(t, minimal, `"chat"`)
	for _, name := range []string{"kb", "action", "web"} {
		assert.NotContains(t, minimal, `"`+name+`"  —`)
	}
}

// TestBuildSupervisorPrompt_OmitsUnavailableAgents covers the prompt end to
// end for a chatbot with no KBs and no action tools.
func TestBuildSupervisorPrompt_OmitsUnavailableAgents(t *testing.T) {
	c := &Chatbot{Name: "bot"}
	prompt := BuildSupervisorPrompt(c, capabilitySet(c, nil))
	assert.NotContains(t, prompt, `- "kb"`)
	assert.NotContains(t, prompt, `- "action"`)
	assert.Contains(t, prompt, `- "sql"`)
	assert.True(t, strings.Contains(prompt, "Route ONLY to agents listed above as available."))
}

// TestSupervisorAgent_DropsUnroutableAgents covers the route filter: a plan
// naming an agent the chatbot cannot run is substituted visibly, and an
// emptied route falls back to chat with the investigative flag off.
func TestSupervisorAgent_DropsUnroutableAgents(t *testing.T) {
	provider := newFakeProvider("p")
	provider.SetChatFn(func(*ChatRequest) (*ChatResponse, error) {
		return newSimpleResponse(`{"user_language":"English","route":["kb","action"],"is_investigative":true,"min_tool_calls":2}`), nil
	})
	state := NewState()
	state.SetUserMessage("What is Fluxbase and create a thing?")
	chatbot := chatbotForStreaming()

	require.NoError(t, NewSupervisorAgent(&AgentDeps{Chatbot: chatbot, Provider: provider}).Run(context.Background(), state))

	plan, _ := state.Get(SupervisorPlanKey)
	require.NotNil(t, plan)
	supervisorPlan := plan.(*SupervisorPlan)
	assert.Equal(t, []string{"chat"}, supervisorPlan.Route, "nothing the model asked for can run; chat takes it")
	assert.Equal(t, []string{"kb", "action"}, supervisorPlan.Dropped)
	assert.False(t, supervisorPlan.IsInvestigative, "a chat-only fallback is not investigative")
	assert.Zero(t, supervisorPlan.MinToolCalls)
}
