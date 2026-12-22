package ai

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// chatbotForStreaming returns a chatbot with the stream default applied.
func chatbotForStreaming() *Chatbot {
	chatbot := &Chatbot{Name: "bot"}
	chatbot.ApplyConfig(DefaultChatbotConfig()) // StreamEnabled = true
	return chatbot
}

// TestChatAgent_StreamsTheAnswer covers the streaming turn: deltas reach the
// client as they are generated, the full text still lands in state, and the
// turn does not send the answer a second time.
func TestChatAgent_StreamsTheAnswer(t *testing.T) {
	provider := newFakeProvider("p")
	provider.streamWithContext = func(_ context.Context, _ *ChatRequest, cb StreamCallback) error {
		for _, delta := range []string{"Hel", "lo ", "there."} {
			if err := cb(StreamEvent{Type: "content", Delta: delta}); err != nil {
				return err
			}
		}
		return cb(StreamEvent{Type: "done", FinishReason: "stop", Usage: &UsageStats{PromptTokens: 7, CompletionTokens: 3, TotalTokens: 10}})
	}
	sender := newCaptureSender()
	state := NewState()
	state.SetUserMessage("hi")

	require.NoError(t, NewChatAgent(&AgentDeps{Chatbot: chatbotForStreaming(), Provider: provider, Sender: sender, ConversationID: "c1"}).Run(context.Background(), state))

	assert.Equal(t, []string{"Hel", "lo ", "there."}, sender.content, "deltas arrive as they are generated")
	assert.Equal(t, "Hello there.", state.FinalResponse(), "the full text lands in state")
	assert.True(t, state.FinalStreamed(), "the turn must not send the answer again")
	assert.False(t, state.FinalTruncated())
	assert.Equal(t, 7, state.Usage().PromptTokens)
}

// TestChatAgent_OptOutAndInvestigativeTurnsDoNotStream covers the two gates:
// the chatbot's @fluxbase:stream opt-out, and investigative turns, whose
// answer is verified before the client sees any of it.
func TestChatAgent_OptOutAndInvestigativeTurnsDoNotStream(t *testing.T) {
	newCase := func(stream bool, investigative bool) (*fakeProvider, *captureSender, *State) {
		provider := newFakeProvider("p")
		provider.streamWithContext = func(context.Context, *ChatRequest, StreamCallback) error {
			t.Fatal("a gated turn must not stream")
			return nil
		}
		provider.QueueResponse(newSimpleResponse("whole answer"))
		sender := newCaptureSender()
		state := NewState()
		state.SetUserMessage("hi")
		if investigative {
			state.Set(SupervisorPlanKey, &SupervisorPlan{Route: []string{"chat"}, IsInvestigative: true})
		}
		chatbot := chatbotForStreaming()
		chatbot.StreamEnabled = stream
		require.NoError(t, NewChatAgent(&AgentDeps{Chatbot: chatbot, Provider: provider, Sender: sender, ConversationID: "c1"}).Run(context.Background(), state))
		return provider, sender, state
	}

	t.Run("opted out", func(t *testing.T) {
		_, sender, state := newCase(false, false)
		assert.Empty(t, sender.content, "the whole answer comes as one block at the end of the turn")
		assert.False(t, state.FinalStreamed())
		assert.Equal(t, "whole answer", state.FinalResponse())
	})

	t.Run("investigative", func(t *testing.T) {
		_, sender, state := newCase(true, true)
		assert.Empty(t, sender.content)
		assert.False(t, state.FinalStreamed())
		assert.Equal(t, "whole answer", state.FinalResponse())
	})
}

// TestChatAgent_StreamFallsBackToWholeAnswer covers a provider whose stream
// fails before its first delta: the agent tries a whole-answer call instead
// of failing the turn.
func TestChatAgent_StreamFallsBackToWholeAnswer(t *testing.T) {
	provider := newFakeProvider("p")
	provider.streamWithContext = func(context.Context, *ChatRequest, StreamCallback) error {
		return context.DeadlineExceeded
	}
	provider.QueueResponse(newSimpleResponse("whole answer"))
	sender := newCaptureSender()
	state := NewState()
	state.SetUserMessage("hi")

	require.NoError(t, NewChatAgent(&AgentDeps{Chatbot: chatbotForStreaming(), Provider: provider, Sender: sender, ConversationID: "c1"}).Run(context.Background(), state))
	assert.Equal(t, []string{"whole answer"}, sender.content)
	assert.True(t, state.FinalStreamed())
}

// TestChatAgent_TruncatedStreamIsReported covers finish_reason=length: the
// flag reaches the done event via state, and the text is what was produced.
func TestChatAgent_TruncatedStreamIsReported(t *testing.T) {
	provider := newFakeProvider("p")
	provider.streamWithContext = func(_ context.Context, _ *ChatRequest, cb StreamCallback) error {
		_ = cb(StreamEvent{Type: "content", Delta: "once upon a time"})
		return cb(StreamEvent{Type: "done", FinishReason: "length"})
	}
	sender := newCaptureSender()
	state := NewState()
	state.SetUserMessage("tell me a story")

	require.NoError(t, NewChatAgent(&AgentDeps{Chatbot: chatbotForStreaming(), Provider: provider, Sender: sender, ConversationID: "c1"}).Run(context.Background(), state))
	assert.True(t, state.FinalTruncated())
	assert.Equal(t, "once upon a time", state.FinalResponse())
}

// TestParseChatbotConfig_StreamAnnotation covers the opt-out: streaming is
// on unless the chatbot pins it off.
func TestParseChatbotConfig_StreamAnnotation(t *testing.T) {
	config := ParseChatbotConfig("/**\n * @fluxbase:stream false\n */\nexport default `x`;")
	assert.False(t, config.Stream, "@fluxbase:stream false turns streaming off")

	config = ParseChatbotConfig("/**\n * @fluxbase:stream true\n */\nexport default `x`;")
	assert.True(t, config.Stream)

	config = ParseChatbotConfig("/**\n */\nexport default `x`;")
	assert.True(t, config.Stream, "the annotation absent leaves streaming on")

	chatbot := &Chatbot{Name: "bot"}
	chatbot.ApplyConfig(config)
	assert.True(t, chatbot.StreamEnabled)
}

// TestStreamedFallbackResetsTheClient covers a turn whose answer partially
// streamed and then failed: the client is told to drop what it has before
// anything else is generated, and the connection keeps working.
//
// What the fallback produces after the reset depends on the environment:
// with an integration database the legacy fallback streams its answer;
// without one its prompt build fails and the turn reports an error. Both
// are covered here; the reset and the surviving connection are the contract
// in either case.
func TestStreamedFallbackResetsTheClient(t *testing.T) {
	provider := newFakeProvider("p")
	var streamCalls int
	provider.chatWithContext = func(_ context.Context, req *ChatRequest) (*ChatResponse, error) {
		if isRoutingCall(req) {
			return routingResponse("chat"), nil
		}
		return nil, fmt.Errorf("unexpected non-routing Chat call: %s", lastMessage(req))
	}
	provider.streamWithContext = func(_ context.Context, req *ChatRequest, cb StreamCallback) error {
		if isRoutingCall(req) {
			return emitWholeResponse(routingResponse("chat"), cb)
		}
		streamCalls++
		if streamCalls == 1 {
			// The chat agent's streamed call dies halfway: one delta out,
			// then the provider gives up.
			_ = cb(StreamEvent{Type: "content", Delta: "half an ans"})
			return context.Canceled
		}
		// Later generations succeed (the fallback's re-run, the next turn).
		return emitWholeResponse(newSimpleResponse("recovered"), cb)
	}
	h, _, chatCtx := newSeededChatHandler(t, provider)
	client := dialChatClient(t, serveSeeded(t, h, chatCtx))
	conversationID := firstKey(chatCtx.Conversations)

	client.send(ClientMessage{Type: "message", ConversationID: conversationID, Content: "hi"})

	// The first events are the turn's progress and the failed answer's one
	// delta; the reset follows the failure and precedes anything the
	// fallback generates, so the two answers never mix on the client.
	reset, before := client.until("content_reset", "done", "error")
	require.Equal(t, "content_reset", reset.Type)
	assert.Contains(t, types(before), "content", "the failed attempt had streamed a delta")

	// The turn reaches a terminal event after the reset — the fallback's
	// answer when it can run, an error when it cannot.
	terminal, _ := client.until("done", "error", "cancelled")
	assert.NotEqual(t, "content_reset", terminal.Type)
	assert.Equal(t, conversationID, terminal.ConversationID)

	// The connection survived the failed turn either way.
	client.send(ClientMessage{Type: "message", ConversationID: conversationID, Content: "and now?"})
	next, _ := client.until("done", "error", "cancelled")
	assert.Equal(t, conversationID, next.ConversationID)
}

var _ = strings.Contains
