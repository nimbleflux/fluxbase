package ai

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nMessages builds a conversation of n alternating turns.
func nMessages(n int) []Message {
	out := make([]Message, 0, n)
	for i := 0; i < n; i++ {
		if i%2 == 0 {
			out = append(out, Message{Role: RoleUser, Content: "question " + string(rune('a'+i%26))})
		} else {
			out = append(out, Message{Role: RoleAssistant, Content: "answer " + string(rune('a'+i%26))})
		}
	}
	return out
}

// TestSummarizeConversationHistory_ShortConversationsStayVerbatim covers the
// threshold: a short conversation is passed through untouched.
func TestSummarizeConversationHistory_ShortConversationsStayVerbatim(t *testing.T) {
	provider := newFakeProvider("p")
	state := &ConversationState{Messages: nMessages(summarizeWhenMoreThan)}

	history := summarizeConversationHistory(context.Background(), chatbotForStreaming(), provider, state)
	assert.Len(t, history, summarizeWhenMoreThan)
	assert.Zero(t, provider.Calls(), "no summarizer call below the threshold")
}

// TestSummarizeConversationHistory_LongConversationsGetOne covers the fold:
// everything older than the verbatim tail is summarized in one call, and
// the result is cached until the conversation grows.
func TestSummarizeConversationHistory_LongConversationsGetOne(t *testing.T) {
	provider := newFakeProvider("p")
	var summarized string
	provider.SetChatFn(func(req *ChatRequest) (*ChatResponse, error) {
		summarized = req.Messages[len(req.Messages)-1].Content
		return newSimpleResponse("The user asked about visits a, c and e; assistant answered b, d and f."), nil
	})
	state := &ConversationState{Messages: nMessages(20)}
	chatbot := chatbotForStreaming()
	ctx := context.Background()

	history := summarizeConversationHistory(ctx, chatbot, provider, state)
	require.Len(t, history, 1+keepRecentVerbatim)
	assert.True(t, strings.HasPrefix(history[0].Content, summaryPrefix), "the summary leads the window")
	assert.Contains(t, history[0].Content, "asked about visits")
	assert.Equal(t, "question o", history[1].Content, "the newest messages stay verbatim")
	assert.Equal(t, "answer t", history[len(history)-1].Content)
	assert.Equal(t, 1, provider.Calls())

	// Same conversation, next turn: the cached summary is reused.
	assert.Len(t, summarizeConversationHistory(ctx, chatbot, provider, state), 1+keepRecentVerbatim)
	assert.Equal(t, 1, provider.Calls(), "an unchanged conversation is not summarized again")

	// The conversation grew: one new fold, with the previous summary along.
	state.Messages = append(state.Messages, Message{Role: RoleUser, Content: "new question"}, Message{Role: RoleAssistant, Content: "new answer"})
	history = summarizeConversationHistory(ctx, chatbot, provider, state)
	assert.Equal(t, 2, provider.Calls())
	assert.Contains(t, summarized, "Summary so far:", "the previous summary is folded in, not re-read")
	require.Len(t, history, 1+keepRecentVerbatim)
	assert.Equal(t, "new answer", history[len(history)-1].Content, "the newest message stays verbatim")
}

// TestSummarizeConversationHistory_FailureKeepsTheRawHistory covers a
// summarizer that fails: the turn proceeds with the raw history.
func TestSummarizeConversationHistory_FailureKeepsTheRawHistory(t *testing.T) {
	provider := newFakeProvider("p")
	provider.SetChatFn(func(*ChatRequest) (*ChatResponse, error) {
		return nil, context.DeadlineExceeded
	})
	state := &ConversationState{Messages: nMessages(20)}

	history := summarizeConversationHistory(context.Background(), chatbotForStreaming(), provider, state)
	assert.Len(t, history, 20, "the raw history is kept, as before summaries existed")
	assert.Empty(t, state.Summary)
}

// TestHistoryWindow_ComposesSummaryAndTail covers what a specialist sees.
func TestHistoryWindow_ComposesSummaryAndTail(t *testing.T) {
	history := append(withSummary("earlier stuff", nMessages(6)), Message{Role: RoleUser, Content: "now"})
	window := historyWindow(history)

	require.Len(t, window, 1+4)
	assert.True(t, strings.HasPrefix(window[0].Content, summaryPrefix))
	assert.Equal(t, "now", window[len(window)-1].Content, "the newest message is in the window")

	// Without a summary, the plain tail.
	plain := historyWindow(nMessages(6))
	assert.Len(t, plain, 4)
}

// TestSpecialistSeesTheSummary covers the composition end to end: a long
// conversation's turn shows the summary in the chat agent's messages.
func TestSpecialistSeesTheSummary(t *testing.T) {
	provider := newFakeProvider("p")
	var seen *ChatRequest
	provider.SetChatFn(func(req *ChatRequest) (*ChatResponse, error) {
		if isRoutingCall(req) {
			return routingResponse("chat"), nil
		}
		seen = req
		return newSimpleResponse("ok"), nil
	})
	provider.streamWithContext = func(_ context.Context, req *ChatRequest, cb StreamCallback) error {
		if !isRoutingCall(req) {
			seen = req
		}
		return emitWholeResponse(newSimpleResponse("ok"), cb)
	}
	h, _, chatCtx := newSeededChatHandler(t, provider)
	conversationID := firstKey(chatCtx.Conversations)
	// A long conversation: the turn folds the older messages into a summary.
	for i := 0; i < 10; i++ {
		_ = h.conversations.AddMessage(context.Background(), conversationID, Message{Role: RoleUser, Content: "question " + string(rune('a'+i))}, 0, 0)
		_ = h.conversations.AddMessage(context.Background(), conversationID, Message{Role: RoleAssistant, Content: "answer " + string(rune('a'+i))}, 0, 0)
	}
	client := dialChatClient(t, serveSeeded(t, h, chatCtx))

	client.send(ClientMessage{Type: "message", ConversationID: conversationID, Content: "[[chat]] and now?"})
	client.until("done", "error")
	require.NotNil(t, seen, "the chat agent ran")
	summarySeen := false
	for _, m := range seen.Messages {
		if strings.Contains(m.Content, summaryPrefix) {
			summarySeen = true
		}
	}
	assert.True(t, summarySeen, "the specialist sees the folded history, not just the last messages")
}
