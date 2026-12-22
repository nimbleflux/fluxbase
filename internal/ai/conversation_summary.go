package ai

import (
	"context"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"
)

// The conversation a supervisor turn sees used to be cut to a fixed number
// of recent messages, so a long chat silently forgot everything before
// them: the user's stated preferences, earlier decisions, entities named
// at the start. Summaries fold the older turns into one paragraph the
// agents see alongside the recent ones.
const (
	// summarizeWhenMoreThan is how many stored messages a conversation
	// may reach before older ones are folded into a summary.
	summarizeWhenMoreThan = 12
	// keepRecentVerbatim is how many of the newest messages stay verbatim.
	keepRecentVerbatim = 6
	// summaryPrefix marks a message as a conversation summary.
	summaryPrefix = "Summary of the earlier conversation:"
)

// summarizerSystemPrompt is the static prompt of the summarizer call.
const summarizerSystemPrompt = `You compress the earlier part of a chat between a user and an assistant into a short paragraph for the next turn's context.

Keep: what the user asked for and their preferences, decisions made, names, places, numbers and dates that were established, and any open question. Drop: pleasantries and phrasing.

Write 3-5 sentences, third person, in English. Output only the paragraph.`

// historyWindow returns what a specialist sees of the conversation: the
// summary of the earlier turns (when there is one) followed by the most
// recent messages verbatim.
func historyWindow(history []Message) []Message {
	var summary []Message
	if len(history) > 0 && history[0].Role == RoleSystem && strings.HasPrefix(history[0].Content, summaryPrefix) {
		summary = history[:1]
	}
	return append(summary, tailMessages(history[len(summary):], 4)...)
}

// summarizeConversationHistory folds everything older than
// keepRecentVerbatim messages into a summary. The result is cached on the
// conversation state until the conversation grows, so a turn only pays for
// it when the conversation changed. On any failure the raw history comes
// back, as it did before summaries existed.
func summarizeConversationHistory(ctx context.Context, chatbot *Chatbot, provider Provider, state *ConversationState) []Message {
	msgs := state.Messages
	if len(msgs) <= summarizeWhenMoreThan || provider == nil {
		return msgs
	}
	older := msgs[:len(msgs)-keepRecentVerbatim]
	recent := msgs[len(msgs)-keepRecentVerbatim:]

	if state.Summary != "" && state.SummaryMessageCount == len(older) {
		return withSummary(state.Summary, recent)
	}

	summary, err := summarizeMessages(ctx, chatbot, provider, state.Summary, older)
	if err != nil {
		log.Warn().Err(err).
			Str("chatbot", chatbot.Name).
			Int("messages", len(msgs)).
			Msg("Conversation summarization failed; continuing with the raw history")
		return msgs
	}
	state.Summary = summary
	state.SummaryMessageCount = len(older)
	return withSummary(summary, recent)
}

// withSummary puts a summary message ahead of the verbatim recent ones.
func withSummary(summary string, recent []Message) []Message {
	out := make([]Message, 0, len(recent)+1)
	out = append(out, Message{Role: RoleSystem, Content: summaryPrefix + "\n" + summary})
	return append(out, recent...)
}

// summarizeMessages runs the summarizer call. The previous summary rides
// along so each turn folds in only what is new rather than re-reading
// everything.
func summarizeMessages(ctx context.Context, chatbot *Chatbot, provider Provider, previous string, msgs []Message) (string, error) {
	var b strings.Builder
	if previous != "" {
		fmt.Fprintf(&b, "Summary so far:\n%s\n\nNew messages since that summary:\n", previous)
	} else {
		b.WriteString("Messages:\n")
	}
	for _, m := range msgs {
		switch m.Role {
		case RoleUser:
			fmt.Fprintf(&b, "User: %s\n", m.Content)
		case RoleAssistant:
			fmt.Fprintf(&b, "Assistant: %s\n", m.Content)
		}
	}

	model := chatbot.Model
	if override, ok := chatbot.SupervisorAgentModels["summarizer"]; ok && override != "" {
		model = override
	}
	maxTokens, temperature := resolveGenerationParams(chatbot, provider)
	if maxTokens > 300 {
		maxTokens = 300
	}

	req := &ChatRequest{
		Messages: []Message{
			{Role: RoleSystem, Content: summarizerSystemPrompt},
			{Role: RoleUser, Content: b.String()},
		},
		Model:       model,
		MaxTokens:   maxTokens,
		Temperature: temperature,
	}
	resp, err := provider.Chat(ctx, req)
	if err != nil {
		return "", err
	}
	if resp == nil || len(resp.Choices) == 0 {
		return "", fmt.Errorf("empty summarizer response")
	}
	return strings.TrimSpace(resp.Choices[0].Message.Content), nil
}
