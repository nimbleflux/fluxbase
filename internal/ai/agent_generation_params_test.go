package ai

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rawConfigProvider is a Provider that exposes a raw config, as the real
// providers do, without needing a network client.
type rawConfigProvider struct {
	*fakeProvider
	raw map[string]string
}

func (p *rawConfigProvider) RawConfig() map[string]string { return p.raw }

func TestResolveGenerationParams(t *testing.T) {
	base := func(hasMax, hasTemp bool) *Chatbot {
		c := &Chatbot{Name: "bot", MaxTokens: 4096, Temperature: 0.7, HasMaxTokens: hasMax, HasTemperature: hasTemp}
		return c
	}
	plain := newFakeProvider("plain")
	configured := &rawConfigProvider{fakeProvider: newFakeProvider("configured"), raw: map[string]string{"max_tokens": "1500", "temperature": "0.2"}}
	junk := &rawConfigProvider{fakeProvider: newFakeProvider("junk"), raw: map[string]string{"max_tokens": "many", "temperature": "cold"}}

	cases := []struct {
		name            string
		chatbot         *Chatbot
		provider        Provider
		wantMaxTokens   int
		wantTemperature float64
	}{
		{name: "annotations win over the provider", chatbot: base(true, true), provider: configured, wantMaxTokens: 4096, wantTemperature: 0.7},
		{name: "provider config fills what the annotations leave open", chatbot: base(false, false), provider: configured, wantMaxTokens: 1500, wantTemperature: 0.2},
		{name: "only temperature from the provider", chatbot: base(true, false), provider: configured, wantMaxTokens: 4096, wantTemperature: 0.2},
		{name: "unreadable provider values keep the chatbot default", chatbot: base(false, false), provider: junk, wantMaxTokens: 4096, wantTemperature: 0.7},
		{name: "provider without a raw config", chatbot: base(false, false), provider: plain, wantMaxTokens: 4096, wantTemperature: 0.7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			maxTokens, temperature := resolveGenerationParams(tc.chatbot, tc.provider)
			assert.Equal(t, tc.wantMaxTokens, maxTokens)
			assert.InDelta(t, tc.wantTemperature, temperature, 1e-9)
		})
	}
}

// TestChatAgent_HonoursMaxTokens covers the chat specialist's request. It
// capped every reply at 512 tokens whatever the chatbot or its provider
// asked for, so a long answer was cut off mid-sentence.
func TestChatAgent_HonoursMaxTokens(t *testing.T) {
	chatbot := &Chatbot{Name: "bot", MaxTokens: 900, Temperature: 0.4, HasMaxTokens: true, HasTemperature: true}
	provider := newFakeProvider("p")
	var seen *ChatRequest
	provider.SetChatFn(func(req *ChatRequest) (*ChatResponse, error) {
		seen = req
		return newSimpleResponse("hello"), nil
	})

	state := NewState()
	state.SetUserMessage("hi")
	agent := NewChatAgent(&AgentDeps{Chatbot: chatbot, Provider: provider})
	require.NoError(t, agent.Run(context.Background(), state))

	require.NotNil(t, seen)
	assert.Equal(t, 900, seen.MaxTokens)
	assert.InDelta(t, 0.4, seen.Temperature, 1e-9)
}
