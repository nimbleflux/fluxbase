package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/config"
)

// openAIStub answers chat completions like a provider would: a routing plan
// for the supervisor's request and a greeting for everything else, streamed
// or not.
func openAIStub(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/embeddings") {
			// A constant vector of the schema's fixed dimension: enough for
			// the cache to store and look up by, not for real similarity.
			vec := make([]float32, 1536)
			for i := range vec {
				vec[i] = 0.01
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "text-embedding-test",
				"data":  []any{map[string]any{"index": 0, "embedding": vec}},
				"usage": map[string]int{"prompt_tokens": 3, "total_tokens": 3},
			})
			return
		}
		var req struct {
			Stream   bool      `json:"stream"`
			Messages []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		content := "Hello there."
		if len(req.Messages) > 0 && strings.Contains(req.Messages[0].Content, "routing assistant") {
			content = `{"user_language":"English","route":["chat"],"requires_synthesis":false,"is_investigative":false,"min_tool_calls":0}`
		}
		w.Header().Set("Content-Type", "application/json")
		if !req.Stream {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "resp-1", "model": "test-model",
				"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop"}},
				"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
			})
			return
		}
		// SSE framing: the provider's parser only reads "data: " lines.
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range []map[string]any{
			{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant"}}}},
			{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": content}, "finish_reason": "stop"}},
				"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
			},
		} {
			data, _ := json.Marshal(chunk)
			_, _ = w.Write([]byte("data: " + string(data) + "\n\n"))
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestChatRequestQuota_CountsMessagesNotChatStarts covers the daily request
// limit over a real chat: start_chat and every message, up to the limit,
// over a real connection. start_chat and message both used to consume a
// request, so one question cost two.
func TestChatRequestQuota_CountsMessagesNotChatStarts(t *testing.T) {
	requireDB(t)
	ctx := aiTestCtx(t)
	stub := openAIStub(t)

	storage := NewStorage(aiTestDB)
	provider := &ProviderRecord{
		Name: "quota-itest-" + time.Now().Format("150405"), DisplayName: "Quota test provider",
		ProviderType: "openai", IsDefault: true, Enabled: true, ReadOnly: true,
		Config: map[string]string{"api_key": "test-key", "model": "test-model", "base_url": stub.URL + "/v1"},
	}
	require.NoError(t, storage.CreateProviderWithTenant(ctx, "", provider))
	t.Cleanup(func() { _ = storage.DeleteProvider(context.Background(), provider.ID) })

	chatbot := &Chatbot{
		Name: "quota-itest-" + time.Now().Format("150405"), Namespace: "quota-itest", Enabled: true, Source: "api",
	}
	chatbot.ApplyConfig(DefaultChatbotConfig())
	chatbot.AllowUnauthenticated = true // the test connects without a token
	chatbot.PersistConversations = false
	chatbot.DailyRequestLimit = 2
	chatbot.RateLimitPerMinute = 100
	chatbot.ReasoningMode = "supervisor"
	require.NoError(t, storage.CreateChatbot(ctx, chatbot))
	t.Cleanup(func() { _ = storage.DeleteChatbot(context.Background(), chatbot.ID) })

	h := NewChatHandler(aiTestDB, storage, NewConversationManager(aiTestDB, time.Hour, 50), nil, &config.AIConfig{MaxRowsPerQuery: 10, QueryTimeout: 5 * time.Second}, nil, nil)
	t.Cleanup(h.conversations.Close)
	client := dialChatClient(t, startChatSocket(t, h))

	client.send(ClientMessage{Type: "start_chat", Chatbot: chatbot.Name, Namespace: chatbot.Namespace})
	started, _ := client.until("chat_started", "error")
	require.Equal(t, "chat_started", started.Type, "start_chat itself: %s %s", started.Code, started.Error)
	conversationID := started.ConversationID

	ask := func() (ServerMessage, []ServerMessage) {
		client.send(ClientMessage{Type: "message", ConversationID: conversationID, Content: "hello"})
		return client.until("done", "error")
	}

	first, _ := ask()
	require.Equal(t, "done", first.Type, "%s %s", first.Code, first.Error)
	require.NotNil(t, first.DailyQuota)
	assert.Equal(t, 1, first.DailyQuota.Requests.Used, "one message is one request")

	second, _ := ask()
	require.Equal(t, "done", second.Type)
	assert.Equal(t, 2, second.DailyQuota.Requests.Used)

	third, _ := ask()
	assert.Equal(t, "error", third.Type)
	assert.Equal(t, "DAILY_LIMIT", third.Code)

	// Out of quota is still noticed at start_chat, before the user types.
	client.send(ClientMessage{Type: "start_chat", Chatbot: chatbot.Name, Namespace: chatbot.Namespace})
	over, _ := client.until("chat_started", "error")
	assert.Equal(t, "error", over.Type)
	assert.Equal(t, "DAILY_LIMIT", over.Code)
}
