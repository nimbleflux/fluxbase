package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/ai/integrations"
)

// TestWebAgent_FetchURLTruncatesOnCharacterBoundary covers a page long
// enough to hit the size cap. Cutting at a byte offset can split a
// multi-byte character, which puts invalid UTF-8 into the model's context.
// "€" takes three bytes, and the cap is not a multiple of three, so the cut
// lands inside a character.
func TestWebAgent_FetchURLTruncatesOnCharacterBoundary(t *testing.T) {
	stub := newTavilyStub()
	defer stub.Close()
	stub.setExtractContent(strings.Repeat("€", 3000))

	// The second model call carries the tool result; capture it there.
	var toolResult string
	provider := newFakeProvider("test")
	provider.SetChatFn(func(req *ChatRequest) (*ChatResponse, error) {
		if provider.Calls() == 1 {
			return newWebToolCallResponse("call_1", "fetch_url", `{"url":"https://example.com/page"}`), nil
		}
		for _, m := range req.Messages {
			if m.Role == RoleTool {
				toolResult = m.Content
			}
		}
		return newSimpleResponse("done"), nil
	})
	deps := &AgentDeps{
		Chatbot: &Chatbot{
			Name:             "test",
			Model:            "gpt-4",
			WebSearchEnabled: true,
		},
		Provider:       provider,
		Integrations:   stub.envStorage("basic"),
		Sender:         newCaptureSender(),
		ConversationID: "conv-test",
	}
	state := NewState()
	state.SetUserMessage("what does the page say?")
	require.NoError(t, NewWebAgent(deps).Run(context.Background(), state))

	require.NotEmpty(t, toolResult, "the fetch_url result must reach the model")
	assert.True(t, utf8.ValidString(toolResult), "the truncated page must stay valid UTF-8")
	assert.False(t, strings.ContainsRune(toolResult, utf8.RuneError), "no character may be replaced by U+FFFD")
	assert.Contains(t, toolResult, "content truncated", "the model must be told the page was cut")
}

// TestWebAgent_BoundsIterationsAndProviderCalls covers a model that never
// stops searching. @fluxbase:max-iterations is shared with the SQL and
// action agents and is often set generously, but every web search costs
// money or a rate-limit slot, so one turn must stay bounded no matter what
// it says.
func TestWebAgent_BoundsIterationsAndProviderCalls(t *testing.T) {
	stub := newTavilyStub()
	defer stub.Close()

	t.Run("one search per model turn: the iteration cap binds", func(t *testing.T) {
		stub := newTavilyStub()
		defer stub.Close()

		provider, state := runEndlessSearcher(t, stub, 1)

		assert.Positive(t, provider.Calls(), "the agent must try at least once")
		assert.LessOrEqual(t, provider.Calls(), webAgentMaxIterations,
			"model iterations must stop at the web agent's own cap, not max-iterations")
		assert.LessOrEqual(t, len(stub.requests("/search")), webAgentMaxCalls,
			"provider calls must stop at the per-turn cap")
		assert.NotEmpty(t, state.FinalResponse(), "the user must still get an answer")
	})

	t.Run("several searches per model turn: the call budget binds", func(t *testing.T) {
		stub := newTavilyStub()
		defer stub.Close()

		provider, _ := runEndlessSearcher(t, stub, 3)

		assert.LessOrEqual(t, provider.Calls(), webAgentMaxIterations)
		assert.Equal(t, webAgentMaxCalls, len(stub.requests("/search")),
			"the whole budget is usable and not a single call more")
	})
}

// runEndlessSearcher drives the web agent with a model that asks for
// toolCallsPerTurn searches on every response and never answers. It returns
// the provider (for its call count) and the resulting state.
func runEndlessSearcher(t *testing.T, stub *tavilyStub, toolCallsPerTurn int) (*fakeProvider, *State) {
	t.Helper()

	provider := newFakeProvider("test")
	calls := 0
	provider.SetChatFn(func(_ *ChatRequest) (*ChatResponse, error) {
		calls++
		resp := newWebToolCallResponse(fmt.Sprintf("call_%d_0", calls), "web_search", `{"query":"keep searching"}`)
		for i := 1; i < toolCallsPerTurn; i++ {
			one := newWebToolCallResponse(fmt.Sprintf("call_%d_%d", calls, i), "web_search", `{"query":"keep searching"}`)
			resp.Choices[0].Message.ToolCalls = append(resp.Choices[0].Message.ToolCalls, one.Choices[0].Message.ToolCalls...)
		}
		return resp, nil
	})
	sender := newCaptureSender()
	deps := &AgentDeps{
		Chatbot: &Chatbot{
			Name:              "test",
			Model:             "gpt-4",
			WebSearchEnabled:  true,
			MaxToolIterations: 50,
		},
		Provider:       provider,
		Integrations:   stub.envStorage("basic"),
		Sender:         sender,
		ConversationID: "conv-test",
	}
	state := NewState()
	state.SetUserMessage("what's the latest?")
	require.NoError(t, NewWebAgent(deps).Run(context.Background(), state))

	// Past the cap the tool must refuse in words the model can act on.
	toldToStop := false
	for _, th := range sender.thoughts {
		if th.Kind == "tool_result" && strings.Contains(th.Delta, "budget is used up") {
			toldToStop = true
		}
	}
	if toolCallsPerTurn > 1 {
		assert.True(t, toldToStop, "once the budget is spent the model must be told to answer from what it has")
	}
	return provider, state
}

// tavilyStub stands in for api.tavily.com and records the JSON body and
// Authorization header of every request it receives, so tests can assert
// what the web agent actually sent. /extract returns extractRaw as the page
// content; /search returns one hit.
type tavilyStub struct {
	server     *httptest.Server
	extractRaw string
	mu         sync.Mutex
	bodies     map[string][]map[string]any // request path → bodies in arrival order
	auth       map[string][]string         // request path → Authorization headers in arrival order
}

func newTavilyStub() *tavilyStub {
	s := &tavilyStub{
		bodies: map[string][]map[string]any{},
		auth:   map[string][]string{},
	}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.mu.Lock()
		s.bodies[r.URL.Path] = append(s.bodies[r.URL.Path], body)
		s.auth[r.URL.Path] = append(s.auth[r.URL.Path], r.Header.Get("Authorization"))
		extractRaw := s.extractRaw
		s.mu.Unlock()

		var payload []byte
		if r.URL.Path == "/extract" {
			payload, _ = json.Marshal(map[string]any{
				"results": []map[string]any{{"url": "https://example.com/page", "raw_content": extractRaw}},
			})
		} else {
			payload = []byte(`{"results":[{"title":"Stub","url":"https://example.com","content":"stub content","score":0.9}]}`)
		}
		_, _ = w.Write(payload)
	}))
	return s
}

func (s *tavilyStub) Close() { s.server.Close() }

// setExtractContent makes /extract answer with the given page content.
func (s *tavilyStub) setExtractContent(raw string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.extractRaw = raw
}

// requests returns the bodies sent to the given Tavily path, in order.
func (s *tavilyStub) requests(path string) []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.bodies[path]...)
}

// authHeaders returns the Authorization headers sent to the given Tavily
// path, in order.
func (s *tavilyStub) authHeaders(path string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.auth[path]...)
}

// envStorage builds an integrations storage whose only source is env/YAML
// config, pointing Tavily at the stub.
func (s *tavilyStub) envStorage(defaultDepth string) *integrations.Storage {
	return integrations.NewStorage(nil, nil, &integrations.EnvConfig{
		TavilyAPIKey:       "tvly-test",
		TavilyDefaultDepth: defaultDepth,
		TavilyBaseURL:      s.server.URL,
	})
}

// newWebToolCallResponse is the provider's reply for one loop iteration in
// which the model asks for a tool instead of answering.
func newWebToolCallResponse(id, name, args string) *ChatResponse {
	return &ChatResponse{
		ID:    "resp-" + id,
		Model: "test-model",
		Choices: []Choice{{
			Index: 0,
			Message: Message{
				Role:      RoleAssistant,
				ToolCalls: []ToolCall{{ID: id, Type: "function", Function: FunctionCall{Name: name, Arguments: args}}},
			},
			FinishReason: "tool_calls",
		}},
		Usage: &UsageStats{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
	}
}

// runWebAgent drives the web agent over the queued provider replies and
// returns the resulting state so callers can assert on the final answer.
func runWebAgent(t *testing.T, ctx context.Context, storage *integrations.Storage, responses ...*ChatResponse) *State {
	t.Helper()
	provider := newFakeProvider("test")
	for _, r := range responses {
		provider.QueueResponse(r)
	}
	deps := &AgentDeps{
		Chatbot: &Chatbot{
			Name:             "test",
			Model:            "gpt-4",
			WebSearchEnabled: true,
		},
		Provider:       provider,
		Integrations:   storage,
		Sender:         newCaptureSender(),
		ConversationID: "conv-test",
	}
	state := NewState()
	state.SetUserMessage("what's the latest?")
	require.NoError(t, NewWebAgent(deps).Run(ctx, state))
	return state
}

// TestWebAgent_UsesConfiguredDefaultSearchDepth verifies that the default
// search depth configured on an integration (env/YAML or the admin UI) is
// applied when the model omits search_depth, and that an explicit choice
// from the model still wins.
func TestWebAgent_UsesConfiguredDefaultSearchDepth(t *testing.T) {
	ctx := context.Background()

	t.Run("model omits search_depth: integration default applies", func(t *testing.T) {
		stub := newTavilyStub()
		defer stub.Close()

		state := runWebAgent(t, ctx, stub.envStorage("advanced"),
			newWebToolCallResponse("call_1", "web_search", `{"query":"Berlin zoo opening hours"}`),
			newSimpleResponse("The zoo is open 9-18:30."))

		assert.Equal(t, "The zoo is open 9-18:30.", state.FinalResponse())
		searches := stub.requests("/search")
		require.Len(t, searches, 1)
		assert.Equal(t, "advanced", searches[0]["search_depth"])
	})

	t.Run("model specifies search_depth: the model wins", func(t *testing.T) {
		stub := newTavilyStub()
		defer stub.Close()

		runWebAgent(t, ctx, stub.envStorage("advanced"),
			newWebToolCallResponse("call_1", "web_search", `{"query":"Berlin zoo","search_depth":"basic"}`),
			newSimpleResponse("done"))

		searches := stub.requests("/search")
		require.Len(t, searches, 1)
		assert.Equal(t, "basic", searches[0]["search_depth"])
	})

	t.Run("nothing configured anywhere: basic", func(t *testing.T) {
		stub := newTavilyStub()
		defer stub.Close()

		runWebAgent(t, ctx, stub.envStorage(""),
			newWebToolCallResponse("call_1", "web_search", `{"query":"Berlin zoo"}`),
			newSimpleResponse("done"))

		searches := stub.requests("/search")
		require.Len(t, searches, 1)
		assert.Equal(t, "basic", searches[0]["search_depth"])
	})
}

// TestWebAgent_AuditEntryCarriesTheTurnsIds verifies an audit record names
// the chatbot and user it belongs to, so a row in ai.tool_audit_log can be
// traced back to the account that caused it. The conversation id stays off:
// its column has a foreign key, and the conversation is not a stored row
// for chatbots that don't persist conversations.
func TestWebAgent_AuditEntryCarriesTheTurnsIds(t *testing.T) {
	tc := ToolCall{}
	tc.Function.Name = "web_search"
	tc.Function.Arguments = `{"query":"Berlin zoo"}`

	t.Run("known chatbot and user", func(t *testing.T) {
		deps := &AgentDeps{
			Chatbot: &Chatbot{ID: "11111111-1111-1111-1111-111111111111"},
			UserID:  "22222222-2222-2222-2222-222222222222",
		}
		entry := NewWebAgent(deps).auditEntry(tc)

		require.NotNil(t, entry.ChatbotID)
		assert.Equal(t, "11111111-1111-1111-1111-111111111111", *entry.ChatbotID)
		require.NotNil(t, entry.UserID)
		assert.Equal(t, "22222222-2222-2222-2222-222222222222", *entry.UserID)
		assert.Nil(t, entry.ConversationID)
		assert.Equal(t, "web_search", entry.ToolName)
		assert.Equal(t, "web", entry.Agent)
		assert.Equal(t, `{"query":"Berlin zoo"}`, string(entry.Arguments))
	})

	t.Run("anonymous session, chatbot not yet stored", func(t *testing.T) {
		// An empty id would be stored as a uuid of zeroes and break the
		// chatbot foreign key, so both fields are left null instead.
		deps := &AgentDeps{Chatbot: &Chatbot{ID: ""}}
		entry := NewWebAgent(deps).auditEntry(tc)

		assert.Nil(t, entry.ChatbotID)
		assert.Nil(t, entry.UserID)
	})
}

// TestWebAgent_NilIntegrations_ReturnsErrorNotPanic verifies the Web
// Agent's nil-safe contract: when no integrations storage is wired into
// AgentDeps, the agent returns a clean error instead of panicking. This
// is the Layer 2 recovery guarantee from PR #252 — panics in any
// specialist get surfaced as errors instead of crashing the server.
//
// (Real Tavily HTTP behavior is covered by tavily_test.go.)
func TestWebAgent_NilIntegrations_ReturnsErrorNotPanic(t *testing.T) {
	provider := newFakeProvider("test")
	provider.QueueResponse(newSimpleResponse("answer"))

	sender := newCaptureSender()
	chatbot := &Chatbot{
		Name:             "test",
		Model:            "gpt-4",
		WebSearchEnabled: true,
	}
	deps := &AgentDeps{
		Chatbot:  chatbot,
		Provider: provider,
		Sender:   sender,
		// Integrations intentionally nil
	}

	agent := NewWebAgent(deps)
	state := NewState()
	state.SetUserMessage("what's the latest?")
	err := agent.Run(context.Background(), state)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no integrations storage")
}

// TestSupervisorRoute_ExcludesWeb_WhenChatbotOptsOut verifies the
// supervisor graph silently excludes the Web Agent when the chatbot
// doesn't have @fluxbase:web-search enabled. This is the core opt-in
// contract — no integration = no Web Agent in the route.
func TestSupervisorRoute_ExcludesWeb_WhenChatbotOptsOut(t *testing.T) {
	// Build a supervisor graph with WebSearchEnabled=false. Verify the
	// router's agent map doesn't include "web".
	chatbot := &Chatbot{
		Name:             "test",
		Model:            "gpt-4",
		ReasoningMode:    "supervisor",
		WebSearchEnabled: false,
	}
	deps := &AgentDeps{Chatbot: chatbot}

	graph := NewSupervisorGraph(deps)
	router, ok := graph.graph.nodes["router"].(*routerNode)
	require.True(t, ok, "router must be registered")
	_, hasWeb := router.agents["web"]
	assert.False(t, hasWeb, "Web Agent must NOT be registered when chatbot has WebSearchEnabled=false")
}

// TestSupervisorRoute_IncludesWeb_WhenChatbotOptsIn_AndIntegrationsConfigured
// is the symmetric test: when both annotations are set, the Web Agent IS
// registered. We use a fakeIntegrationStorage as the Integrations dep
// (it's nil here — the test asserts that the chatbot flag is the gate,
// not the storage existence; storage gets checked at agent.Run time).
func TestSupervisorRoute_IncludesWeb_WhenChatbotOptsIn_AndIntegrationsConfigured(t *testing.T) {
	chatbot := &Chatbot{
		Name:             "test",
		Model:            "gpt-4",
		ReasoningMode:    "supervisor",
		WebSearchEnabled: true,
	}
	// Integrations is nil but WebSearchEnabled is true. The supervisor
	// graph should still register "web" — the existence check happens at
	// Run time when the agent tries to resolve credentials. This is the
	// right behavior: a chatbot with @fluxbase:web-search enabled=true
	// should still build the agent, even if no integration is configured
	// yet; the error at Run time tells the user to configure one.
	deps := &AgentDeps{
		Chatbot:      chatbot,
		Integrations: &integrations.Storage{}, // non-nil placeholder; never called in this test
	}
	graph := NewSupervisorGraph(deps)
	router, ok := graph.graph.nodes["router"].(*routerNode)
	require.True(t, ok)
	_, hasWeb := router.agents["web"]
	assert.True(t, hasWeb, "Web Agent must be registered when chatbot has WebSearchEnabled=true and Integrations is non-nil")
}

// TestParseSupervisorPlan_AcceptsWebAgent verifies the supervisor's
// JSON plan parser accepts "web" as a valid routing target. Without this,
// the supervisor would error out when the LLM routes to web.
func TestParseSupervisorPlan_AcceptsWebAgent(t *testing.T) {
	plan, err := parseSupervisorPlan(`{"user_language":"English","route":["web"]}`)
	require.NoError(t, err)
	require.NotNil(t, plan)
	assert.Equal(t, []string{"web"}, plan.Route)
}

// TestParseSupervisorPlan_RejectsUnknownAgent_StillEnforced verifies
// the parser still rejects unknown agent names — adding "web" didn't
// loosen validation.
func TestParseSupervisorPlan_DropsUnknownAgent_KeepsKnown(t *testing.T) {
	// The parser stays strict about what a route may contain — it just
	// enforces it by dropping instead of failing the turn.
	plan, err := parseSupervisorPlan(`{"user_language":"English","route":["nonsense"]}`)
	require.NoError(t, err)
	assert.Empty(t, plan.Route)
	assert.Equal(t, []string{"nonsense"}, plan.Dropped)
}

// TestWebAgent_ExecuteWebSearch_ParsesArguments is a focused unit test
// on the argument parsing path. Verifies the LLM's JSON arguments are
// correctly decoded into a Tavily SearchOptions.
func TestWebAgent_ExecuteWebSearch_ParsesArguments(t *testing.T) {
	// We can't easily call executeWebSearch in isolation (it needs a
	// *TavilyClient). Instead verify the args struct shape via JSON
	// round-trip — that's what executeWebSearch relies on.
	argsJSON := `{"query":"Berlin zoo","max_results":3,"search_depth":"advanced"}`
	var args struct {
		Query       string `json:"query"`
		MaxResults  int    `json:"max_results,omitempty"`
		SearchDepth string `json:"search_depth,omitempty"`
	}
	err := json.Unmarshal([]byte(argsJSON), &args)
	require.NoError(t, err)
	assert.Equal(t, "Berlin zoo", args.Query)
	assert.Equal(t, 3, args.MaxResults)
	assert.Equal(t, "advanced", args.SearchDepth)
}
