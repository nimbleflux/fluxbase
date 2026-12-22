package ai

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/ai/integrations"
)

func TestParseSupervisorPlan_ValidJSON(t *testing.T) {
	content := `{"user_language":"German","route":["sql"],"requires_synthesis":false,"is_investigative":true,"min_tool_calls":2}`
	plan, err := parseSupervisorPlan(content)
	require.NoError(t, err)
	require.NotNil(t, plan)
	assert.Equal(t, "German", plan.UserLanguage)
	assert.Equal(t, []string{"sql"}, plan.Route)
	assert.True(t, plan.IsInvestigative)
	assert.Equal(t, 2, plan.MinToolCalls)
}

func TestParseSupervisorPlan_ToleratesMarkdownFences(t *testing.T) {
	content := "```json\n" + `{"user_language":"English","route":["chat"]}` + "\n```"
	plan, err := parseSupervisorPlan(content)
	require.NoError(t, err)
	assert.Equal(t, "English", plan.UserLanguage)
	assert.Equal(t, []string{"chat"}, plan.Route)
}

func TestParseSupervisorPlan_ToleratesStrayProse(t *testing.T) {
	content := `Here is my plan: {"user_language":"English","route":["chat"]}. Done.`
	plan, err := parseSupervisorPlan(content)
	require.NoError(t, err)
	assert.Equal(t, "English", plan.UserLanguage)
}

func TestParseSupervisorPlan_DropsUnknownAgent(t *testing.T) {
	// An unknown agent name no longer fails the plan into the fallback
	// path; it is dropped, visibly, and the route keeps the real agents.
	content := `{"user_language":"English","route":["nonsense","sql"]}`
	plan, err := parseSupervisorPlan(content)
	require.NoError(t, err)
	assert.Equal(t, []string{"sql"}, plan.Route)
	assert.Equal(t, []string{"nonsense"}, plan.Dropped)
}

func TestParseSupervisorPlan_RejectsMissingJSON(t *testing.T) {
	_, err := parseSupervisorPlan("no json here")
	require.Error(t, err)
}

func TestLooksInvestigative_MatchesKeywords(t *testing.T) {
	cases := map[string]bool{
		"how many users":      true,
		"count the orders":    true,
		"show me top 10":      true,
		"list all customers":  true,
		"what is the total":   true,
		"sum of revenue":      true,
		"average order value": true,
		"hello":               false,
		"thanks":              false,
		"what is love":        false, // "what is the" wouldn't match
	}
	for msg, want := range cases {
		assert.Equal(t, want, looksInvestigative(msg), "msg=%q", msg)
	}
}

func TestSupervisorAgent_RunsAndStoresPlan(t *testing.T) {
	provider := newFakeProvider("test")
	provider.QueueResponse(newSimpleResponse(`{"user_language":"English","route":["chat"],"requires_synthesis":false,"is_investigative":false,"min_tool_calls":0}`))

	chatbot := &Chatbot{Name: "test", Model: "gpt-4"}
	deps := &AgentDeps{Chatbot: chatbot, Provider: provider}
	supervisor := NewSupervisorAgent(deps)

	state := NewState()
	state.SetUserMessage("hi")
	err := supervisor.Run(context.Background(), state)
	require.NoError(t, err)

	planVal, ok := state.Get(SupervisorPlanKey)
	require.True(t, ok)
	plan, ok := planVal.(*SupervisorPlan)
	require.True(t, ok)
	assert.Equal(t, "English", plan.UserLanguage)
	assert.Equal(t, []string{"chat"}, plan.Route)
	assert.Equal(t, "English", state.UserLanguage())
}

func TestSupervisorAgent_PageProfileWhitelist_FiltersRoute(t *testing.T) {
	provider := newFakeProvider("test")
	// LLM routes to sql+kb, but page profile only allows sql
	provider.QueueResponse(newSimpleResponse(`{"user_language":"English","route":["sql","kb"],"requires_synthesis":true,"is_investigative":true,"min_tool_calls":1}`))

	chatbot := &Chatbot{Name: "test", Model: "gpt-4"}
	deps := &AgentDeps{
		Chatbot:     chatbot,
		Provider:    provider,
		PageProfile: &PageProfile{Page: "orders", Agents: []string{"sql"}},
	}
	supervisor := NewSupervisorAgent(deps)

	state := NewState()
	state.SetUserMessage("show me the orders")
	state.SetPageProfile(deps.PageProfile)
	err := supervisor.Run(context.Background(), state)
	require.NoError(t, err)

	planVal, _ := state.Get(SupervisorPlanKey)
	plan := planVal.(*SupervisorPlan)
	// kb should have been filtered out
	assert.Equal(t, []string{"sql"}, plan.Route)
}

func TestSupervisorAgent_PageProfileFiltersAll_FallsBackToChat_WhenPageAllowsIt(t *testing.T) {
	provider := newFakeProvider("test")
	// LLM routes to sql, but page profile only allows chat
	provider.QueueResponse(newSimpleResponse(`{"user_language":"English","route":["sql"],"is_investigative":true,"min_tool_calls":1}`))

	chatbot := &Chatbot{Name: "test", Model: "gpt-4"}
	deps := &AgentDeps{
		Chatbot:     chatbot,
		Provider:    provider,
		PageProfile: &PageProfile{Page: "chat-only", Agents: []string{"chat"}},
	}
	supervisor := NewSupervisorAgent(deps)

	state := NewState()
	state.SetUserMessage("query something")
	state.SetPageProfile(deps.PageProfile)
	err := supervisor.Run(context.Background(), state)
	require.NoError(t, err)

	planVal, _ := state.Get(SupervisorPlanKey)
	plan := planVal.(*SupervisorPlan)
	assert.Equal(t, []string{"chat"}, plan.Route)
	assert.Equal(t, []string{"sql"}, plan.Dropped,
		"the agents the page excluded must be recorded on the plan")
}

// TestSupervisorAgent_PageProfileWithoutChat_RoutesGreetingToFirstAllowedAgent
// covers the profile shape that turns "hi" into a SQL investigation: the
// model routes a greeting to "chat", but the page doesn't allow "chat". The
// route then goes to the first agent the page does allow, and the plan says
// so instead of hiding the substitution.
func TestSupervisorAgent_PageProfileWithoutChat_RoutesGreetingToFirstAllowedAgent(t *testing.T) {
	provider := newFakeProvider("test")
	provider.QueueResponse(newSimpleResponse(`{"user_language":"English","route":["chat"],"is_investigative":false,"min_tool_calls":0}`))

	deps := &AgentDeps{
		Chatbot:     &Chatbot{Name: "test", Model: "gpt-4"},
		Provider:    provider,
		PageProfile: &PageProfile{Page: "data", Agents: []string{"sql", "kb", "action"}},
	}
	state := NewState()
	state.SetUserMessage("hi")
	state.SetPageProfile(deps.PageProfile)
	require.NoError(t, NewSupervisorAgent(deps).Run(context.Background(), state))

	planVal, _ := state.Get(SupervisorPlanKey)
	plan := planVal.(*SupervisorPlan)
	assert.Equal(t, []string{"sql"}, plan.Route)
	assert.Equal(t, []string{"chat"}, plan.Dropped)
}

// TestSupervisorAgent_PageProfileDropsDisallowedAgents_AndKeepsTheRest
// verifies a partially disallowed route keeps its allowed agents and
// records only the ones it lost.
func TestSupervisorAgent_PageProfileDropsDisallowedAgents_AndKeepsTheRest(t *testing.T) {
	provider := newFakeProvider("test")
	// Model wants web + action; the page allows sql + action only.
	provider.QueueResponse(newSimpleResponse(`{"user_language":"English","route":["web","action"],"requires_synthesis":true,"is_investigative":false,"min_tool_calls":0}`))

	deps := &AgentDeps{
		Chatbot:      &Chatbot{Name: "test", Model: "gpt-4", WebSearchEnabled: true},
		Provider:     provider,
		PageProfile:  &PageProfile{Page: "no-web", Agents: []string{"sql", "action"}},
		RAGService:   &RAGService{},
		MCPExecutor:  &MCPToolExecutor{},
		Integrations: integrations.NewStorage(nil, nil, nil),
	}
	deps.Chatbot.KnowledgeBases = []string{"kb-1"}
	deps.Chatbot.MCPTools = []string{"invoke_rpc"}
	state := NewState()
	state.SetUserMessage("what's on this weekend? add it to my plan")
	state.SetPageProfile(deps.PageProfile)
	require.NoError(t, NewSupervisorAgent(deps).Run(context.Background(), state))

	planVal, _ := state.Get(SupervisorPlanKey)
	plan := planVal.(*SupervisorPlan)
	assert.Equal(t, []string{"action"}, plan.Route)
	assert.Equal(t, []string{"web"}, plan.Dropped)
}

// TestSupervisorAgent_FallbackGoesToFirstListedAgent: when the page
// excludes every requested agent, the turn goes to the first agent the page
// lists. That entry is the page's primary specialist, with the tools and
// instructions appropriate for the page; "chat", even when allowed, would
// ignore the page's output rules.
func TestSupervisorAgent_FallbackGoesToFirstListedAgent(t *testing.T) {
	provider := newFakeProvider("test")
	provider.QueueResponse(newSimpleResponse(`{"user_language":"English","route":["web"],"is_investigative":true,"min_tool_calls":1}`))

	deps := &AgentDeps{
		Chatbot:      &Chatbot{Name: "test", Model: "gpt-4", WebSearchEnabled: true},
		Provider:     provider,
		PageProfile:  &PageProfile{Page: "no-web", Agents: []string{"action", "chat"}},
		RAGService:   &RAGService{},
		MCPExecutor:  &MCPToolExecutor{},
		Integrations: integrations.NewStorage(nil, nil, nil),
	}
	deps.Chatbot.KnowledgeBases = []string{"kb-1"}
	deps.Chatbot.MCPTools = []string{"invoke_rpc"}
	state := NewState()
	state.SetUserMessage("plan something for this weekend")
	state.SetPageProfile(deps.PageProfile)
	require.NoError(t, NewSupervisorAgent(deps).Run(context.Background(), state))

	planVal, _ := state.Get(SupervisorPlanKey)
	plan := planVal.(*SupervisorPlan)
	assert.Equal(t, []string{"action"}, plan.Route)
	assert.Equal(t, []string{"web"}, plan.Dropped)
}

// TestSupervisorAgent_FallbackToChat_IsNotInvestigative: when every
// requested agent is excluded and "chat" is the page's fallback, the turn
// has no tools behind it. Keeping is_investigative would send a tool-less
// reply to the grounding verifier.
func TestSupervisorAgent_FallbackToChat_IsNotInvestigative(t *testing.T) {
	provider := newFakeProvider("test")
	provider.QueueResponse(newSimpleResponse(`{"user_language":"English","route":["sql"],"is_investigative":true,"min_tool_calls":2}`))

	deps := &AgentDeps{
		Chatbot:     &Chatbot{Name: "test", Model: "gpt-4"},
		Provider:    provider,
		PageProfile: &PageProfile{Page: "chat-only", Agents: []string{"chat"}},
	}
	state := NewState()
	state.SetUserMessage("count users")
	state.SetPageProfile(deps.PageProfile)
	require.NoError(t, NewSupervisorAgent(deps).Run(context.Background(), state))

	planVal, _ := state.Get(SupervisorPlanKey)
	plan := planVal.(*SupervisorPlan)
	assert.Equal(t, []string{"chat"}, plan.Route)
	assert.False(t, plan.IsInvestigative)
	assert.Zero(t, plan.MinToolCalls)
}

func TestSupervisorAgent_InvestigativeWithoutMinCalls_DefaultsTo1(t *testing.T) {
	provider := newFakeProvider("test")
	provider.QueueResponse(newSimpleResponse(`{"user_language":"English","route":["sql"],"is_investigative":true,"min_tool_calls":0}`))

	chatbot := &Chatbot{Name: "test", Model: "gpt-4"}
	deps := &AgentDeps{Chatbot: chatbot, Provider: provider}
	state := NewState()
	state.SetUserMessage("count users")
	require.NoError(t, NewSupervisorAgent(deps).Run(context.Background(), state))

	planVal, _ := state.Get(SupervisorPlanKey)
	plan := planVal.(*SupervisorPlan)
	assert.Equal(t, 1, plan.MinToolCalls)
}

func TestSupervisorAgent_ProviderError_ReturnsError(t *testing.T) {
	provider := newFakeProvider("test")
	provider.QueueError(assertError("provider down"))

	chatbot := &Chatbot{Name: "test", Model: "gpt-4"}
	deps := &AgentDeps{Chatbot: chatbot, Provider: provider}
	state := NewState()
	state.SetUserMessage("hi")
	err := NewSupervisorAgent(deps).Run(context.Background(), state)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "provider call failed")
}

// assertError is a tiny helper to construct an error inline.
func assertError(msg string) error { return &simpleError{msg: msg} }

type simpleError struct{ msg string }

func (e *simpleError) Error() string { return e.msg }
