package ai

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/config"
)

// newCachedChatHandler builds a chat handler with a working response cache
// over the shared stub: a chatbot that opted in, an embedding service on the
// stub, and the cache store on the integration database.
func newCachedChatHandler(t *testing.T, mode string) (*ChatHandler, *Chatbot, *ProviderRecord) {
	t.Helper()
	requireDB(t)
	ctx := aiTestCtx(t)
	stub := openAIStub(t)

	storage := NewStorage(aiTestDB)
	provider := &ProviderRecord{
		Name: "cache-itest-" + time.Now().Format("150405.000000000"), DisplayName: "Cache test provider",
		ProviderType: "openai", Enabled: true, ReadOnly: true,
		Config: map[string]string{"api_key": "test-key", "model": "test-model", "base_url": stub.URL + "/v1"},
	}
	require.NoError(t, storage.CreateProviderWithTenant(ctx, "", provider))
	t.Cleanup(func() { _ = storage.DeleteProvider(context.Background(), provider.ID) })

	// The response-cache flag is read from the chatbot's code on every load,
	// so the opt-in has to be in the annotation, not only on the struct.
	chatbot := &Chatbot{
		Name:      "cache-itest-" + time.Now().Format("150405.000000000"),
		Namespace: "cache-itest", Enabled: true, Source: "api",
		Code: "/**\n * @fluxbase:response-cache true\n * @fluxbase:reasoning-mode " + mode + "\n */\nexport default `You are a cache test assistant.`;\n",
	}
	chatbot.ApplyConfig(DefaultChatbotConfig())
	chatbot.AllowUnauthenticated = true
	chatbot.PersistConversations = false
	chatbot.ReasoningMode = mode
	chatbot.ResponseCacheEnabled = true
	chatbot.ProviderID = &provider.ID // pinned: no fight over the single default slot
	require.NoError(t, storage.CreateChatbot(ctx, chatbot))
	t.Cleanup(func() { _ = storage.DeleteChatbot(context.Background(), chatbot.ID) })

	embedding, err := NewEmbeddingService(EmbeddingServiceConfig{
		Provider: ProviderConfig{
			Type:   ProviderTypeOpenAI,
			Model:  "text-embedding-test",
			Config: map[string]string{"api_key": "test-key", "base_url": stub.URL + "/v1"},
		},
		DefaultModel: "text-embedding-test",
	})
	require.NoError(t, err)

	h := NewChatHandler(aiTestDB, storage, NewConversationManager(aiTestDB, time.Hour, 50), nil,
		&config.AIConfig{ResponseCacheTTL: time.Hour, QueryTimeout: 5 * time.Second, MaxRowsPerQuery: 10},
		embedding, nil)
	h.SetResponseCache(NewResponseCacheStore(aiTestDB))
	t.Cleanup(h.conversations.Close)
	return h, chatbot, provider
}

// TestResponseCache_AnswerIsServedOnTheNextConversation covers the cache
// end to end over a real chat: the same first-turn question asked again on a
// new conversation is answered from the cache. Nothing was ever stored
// before: eligibility was checked against the conversation after the turn
// had already stored its user message, which always said no.
func TestResponseCache_AnswerIsServedOnTheNextConversation(t *testing.T) {
	// The supervisor turn is two provider calls (routing + chat agent); the
	// legacy loop is one.
	for _, mode := range []struct {
		name             string
		wantPromptTokens int
	}{{"react", 10}, {"supervisor", 20}} {
		t.Run(mode.name, func(t *testing.T) {
			h, chatbot, provider := newCachedChatHandler(t, mode.name)
			url := startChatSocket(t, h)

			ask := func() ServerMessage {
				client := dialChatClient(t, url)
				client.send(ClientMessage{Type: "start_chat", Chatbot: chatbot.Name, Namespace: chatbot.Namespace})
				started, _ := client.until("chat_started", "error")
				require.Equal(t, "chat_started", started.Type, "%s %s", started.Code, started.Error)
				client.send(ClientMessage{Type: "message", ConversationID: started.ConversationID, Content: "What can you do?"})
				done, events := client.until("done", "error")
				require.Equal(t, "done", done.Type, "%s %s", done.Code, done.Error)
				assert.Equal(t, []string{"Hello there."}, contents(events))
				return done
			}

			first := ask()
			require.NotNil(t, first.Usage)
			assert.False(t, first.Cached)
			assert.Equal(t, mode.wantPromptTokens, first.Usage.PromptTokens, "the first answer comes from the provider")

			// The store is asynchronous and best-effort: wait for the entry.
			store := NewResponseCacheStore(aiTestDB)
			hash := HashQuestion("What can you do?")
			waitStart := time.Now()
			for {
				entry, err := store.LookupExact(t.Context(), chatbot.ID, provider.Name, hash)
				require.NoError(t, err)
				if entry != nil {
					break
				}
				if time.Since(waitStart) > 5*time.Second {
					t.Fatal("the answer was never stored in the response cache")
				}
				time.Sleep(25 * time.Millisecond)
			}

			second := ask() // same question, new conversation
			assert.True(t, second.Cached, "the second conversation is served from the cache")
			require.NotNil(t, second.Usage)
			assert.Equal(t, first.Usage.PromptTokens, second.Usage.PromptTokens, "the stored usage is replayed")
		})
	}
}
