package ai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/ai/integrations"
)

// searxngStub stands in for a SearXNG instance: it answers
// /search?format=json with one hit and records each query it was asked.
type searxngStub struct {
	server  *httptest.Server
	mu      sync.Mutex
	queries []url.Values
}

func newSearXNGStub() *searxngStub {
	s := &searxngStub{}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.queries = append(s.queries, r.URL.Query())
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"url":"https://www.zooberlin.de/","title":"Berlin Zoo",` +
			`"content":"Open 9-18:30","score":2.5,"category":"general"}]}`))
	}))
	return s
}

func (s *searxngStub) Close() { s.server.Close() }

// asked returns the query parameters of each search the instance received.
func (s *searxngStub) asked() []url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]url.Values(nil), s.queries...)
}

// storage builds an integrations storage whose env/YAML config points the
// synthetic web_search row at the stub instance.
func (s *searxngStub) storage(language string) *integrations.Storage {
	return integrations.NewStorage(nil, nil, &integrations.EnvConfig{
		SearXNGURL:      s.server.URL,
		SearXNGLanguage: language,
	})
}

// runSearXNGAgent drives the web agent over the queued provider replies
// and returns the resulting state, so callers can assert on the answer.
func runSearXNGAgent(t *testing.T, ctx context.Context, deps *AgentDeps, responses ...*ChatResponse) *State {
	t.Helper()
	provider := newFakeProvider("test")
	for _, r := range responses {
		provider.QueueResponse(r)
	}
	deps.Provider = provider
	deps.Sender = newCaptureSender()
	state := NewState()
	state.SetUserMessage("what's on this weekend?")
	require.NoError(t, NewWebAgent(deps).Run(ctx, state))
	return state
}

func searxngDeps(storage *integrations.Storage, chatbot *Chatbot) *AgentDeps {
	if chatbot == nil {
		chatbot = &Chatbot{Name: "test", Model: "gpt-4", WebSearchEnabled: true}
	}
	return &AgentDeps{Chatbot: chatbot, Integrations: storage, ConversationID: "conv-test"}
}

// TestWebAgent_SearXNG covers the second search provider end to end: the
// agent must run on a key-less instance and keep both of its tools.
func TestWebAgent_SearXNG(t *testing.T) {
	ctx := context.Background()

	t.Run("search goes to the instance, in its configured language", func(t *testing.T) {
		stub := newSearXNGStub()
		defer stub.Close()

		state := runSearXNGAgent(t, ctx, searxngDeps(stub.storage("de-DE"), nil),
			newWebToolCallResponse("call_1", "web_search", `{"query":"Berlin zoo opening hours"}`),
			newSimpleResponse("The zoo is open 9-18:30."))

		assert.Equal(t, "The zoo is open 9-18:30.", state.FinalResponse())
		asked := stub.asked()
		require.Len(t, asked, 1)
		assert.Equal(t, "Berlin zoo opening hours", asked[0].Get("q"))
		assert.Equal(t, "json", asked[0].Get("format"))
		assert.Equal(t, "de-DE", asked[0].Get("language"))
	})

	t.Run("the chatbot's domain restriction reaches the instance as a site filter", func(t *testing.T) {
		stub := newSearXNGStub()
		defer stub.Close()
		chatbot := &Chatbot{
			Name: "test", Model: "gpt-4", WebSearchEnabled: true,
			WebSearchDomains: []string{"zooberlin.de", "https://en.wikipedia.org"},
		}

		runSearXNGAgent(t, ctx, searxngDeps(stub.storage(""), chatbot),
			newWebToolCallResponse("call_1", "web_search", `{"query":"Berlin zoo"}`),
			newSimpleResponse("done"))

		asked := stub.asked()
		require.Len(t, asked, 1)
		assert.Equal(t, "Berlin zoo (site:zooberlin.de OR site:en.wikipedia.org)", asked[0].Get("q"),
			"a restriction the model did not ask for is still enforced by the provider")
	})

	t.Run("fetch_url reads the page itself and the model gets its text", func(t *testing.T) {
		// SearXNG has no extract endpoint, so the page is fetched directly.
		stub := newSearXNGStub()
		defer stub.Close()
		deps := searxngDeps(stub.storage(""), nil)
		agent := NewWebAgent(deps)
		var fetched []string
		agent.fetchPage = func(_ context.Context, pageURL string) (string, error) {
			fetched = append(fetched, pageURL)
			return "Opening hours\nDaily 9-18:30", nil
		}

		provider := newFakeProvider("test")
		provider.SetChatFn(func(req *ChatRequest) (*ChatResponse, error) {
			if provider.Calls() == 1 {
				return newWebToolCallResponse("call_1", "fetch_url", `{"url":"https://www.zooberlin.de/en/opening-hours"}`), nil
			}
			for _, m := range req.Messages {
				if m.Role == RoleTool {
					assert.Contains(t, m.Content, "URL: https://www.zooberlin.de/en/opening-hours")
					assert.Contains(t, m.Content, "Daily 9-18:30")
				}
			}
			return newSimpleResponse("Daily 9-18:30."), nil
		})
		deps.Provider = provider
		state := NewState()
		state.SetUserMessage("what are the zoo's hours?")
		require.NoError(t, agent.Run(ctx, state))

		assert.Equal(t, []string{"https://www.zooberlin.de/en/opening-hours"}, fetched,
			"the page must be read by the fetcher, not sent to the instance")
		assert.Equal(t, "Daily 9-18:30.", state.FinalResponse())
		assert.Empty(t, stub.asked(), "a page fetch is not a search")
	})

	t.Run("a page the fetcher refuses comes back as the tool's error", func(t *testing.T) {
		stub := newSearXNGStub()
		defer stub.Close()
		deps := searxngDeps(stub.storage(""), nil)
		agent := NewWebAgent(deps)
		agent.fetchPage = func(_ context.Context, _ string) (string, error) {
			return "", errors.New("refused: hostname resolves to private IP 10.0.0.1")
		}
		var toolResult string
		provider := newFakeProvider("test")
		provider.SetChatFn(func(req *ChatRequest) (*ChatResponse, error) {
			if provider.Calls() == 1 {
				return newWebToolCallResponse("call_1", "fetch_url", `{"url":"https://www.zooberlin.de/"}`), nil
			}
			for _, m := range req.Messages {
				if m.Role == RoleTool {
					toolResult = m.Content
				}
			}
			return newSimpleResponse("I could not read that page."), nil
		})
		deps.Provider = provider
		state := NewState()
		state.SetUserMessage("what are the zoo's hours?")
		require.NoError(t, agent.Run(ctx, state))

		assert.Equal(t, "I could not read that page.", state.FinalResponse())
		assert.Equal(t, "Error running fetch_url: refused: hostname resolves to private IP 10.0.0.1", toolResult,
			"the refusal reaches the model as the tool's result, and the turn still ends in an answer")
	})

	t.Run("a long page is still cut to what the model can use", func(t *testing.T) {
		stub := newSearXNGStub()
		defer stub.Close()
		deps := searxngDeps(stub.storage(""), nil)
		agent := NewWebAgent(deps)
		agent.fetchPage = func(_ context.Context, _ string) (string, error) {
			return strings.Repeat("x", 3*fetchMaxContentBytes), nil
		}
		var toolResult string
		provider := newFakeProvider("test")
		provider.SetChatFn(func(req *ChatRequest) (*ChatResponse, error) {
			if provider.Calls() == 1 {
				return newWebToolCallResponse("call_1", "fetch_url", `{"url":"https://example.com/long"}`), nil
			}
			for _, m := range req.Messages {
				if m.Role == RoleTool {
					toolResult = m.Content
				}
			}
			return newSimpleResponse("done"), nil
		})
		deps.Provider = provider
		state := NewState()
		state.SetUserMessage("summarise that page")
		require.NoError(t, agent.Run(ctx, state))

		require.NotEmpty(t, toolResult)
		assert.Less(t, len(toolResult), fetchMaxContentBytes+200)
		assert.Contains(t, toolResult, "content truncated")
	})
}

func TestNewWebBackend(t *testing.T) {
	fetch := func(context.Context, string) (string, error) { return "", nil }

	t.Run("a SearXNG integration needs its instance URL", func(t *testing.T) {
		_, err := newWebBackend(&integrations.Integration{Name: "searx", Provider: integrations.ProviderSearXNG}, fetch)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "base_url")
	})

	t.Run("a SearXNG integration is complete without any key", func(t *testing.T) {
		backend, err := newWebBackend(&integrations.Integration{
			Name: "searx", Provider: integrations.ProviderSearXNG,
			Config: map[string]string{"base_url": "http://searxng:8080"},
		}, fetch)
		require.NoError(t, err)
		assert.Equal(t, integrations.ProviderSearXNG, backend.provider)
	})

	t.Run("a Tavily integration needs its key", func(t *testing.T) {
		_, err := newWebBackend(&integrations.Integration{Name: "tavily", Provider: integrations.ProviderTavily}, fetch)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "api_key")
	})

	t.Run("a reserved provider name has nothing behind it", func(t *testing.T) {
		_, err := newWebBackend(&integrations.Integration{Name: "brave", Provider: integrations.ProviderBrave}, fetch)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not implemented")
	})
}
