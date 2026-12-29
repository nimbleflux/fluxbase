package ai

import (
	"context"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/nimbleflux/fluxbase/internal/auth"
)

// canRunSupervisor returns true if the chatbot has the minimum dependencies
// required to run the supervisor pipeline (a provider, at minimum). Used to
// decide whether to attempt the supervisor path or fall back to ReAct.
func (h *ChatHandler) canRunSupervisor(chatbot *Chatbot) bool {
	if chatbot == nil {
		return false
	}
	if chatbot.ReasoningMode != "supervisor" {
		return false
	}
	// Provider check happens lazily inside runSupervisorTurn — if it can't
	// resolve a provider, it returns supervisorRan=false and we fall through.
	return true
}

// runSupervisorTurn executes one user turn via the supervisor graph.
//
// Returns (ran, err):
//   - ran=true, err=nil: supervisor handled the turn completely. Caller returns.
//   - ran=true, err!=nil: supervisor started but a node failed. Caller logs
//     and falls back to the legacy ReAct loop for safety.
//   - ran=false: supervisor couldn't start (e.g., no provider). Caller
//     falls through to the legacy path silently.
func (h *ChatHandler) runSupervisorTurn(ctx context.Context, chatCtx *ChatContext, chatbot *Chatbot, msg *ClientMessage, userID string, provider Provider, start time.Time, isFirstTurn bool) (bool, error) {
	if provider == nil {
		return false, nil
	}

	// Build initial state
	state := NewState()
	state.SetUserMessage(msg.Content)
	state.SetPageContext(msg.PageContext)

	// Read conversation history from the live chat session. Depth respects
	// the chatbot's MaxConversationTurns (each turn = 1 user + 1 assistant
	// message, so multiply by 2). Fallback to 6 when unset.
	if state2, ok := chatCtx.Conversations[msg.ConversationID]; ok && len(state2.Messages) > 0 {
		// Long conversations fold their older turns into a summary; the
		// recent ones stay verbatim.
		state.SetConversationHistory(summarizeConversationHistory(ctx, chatbot, provider, state2))
	}

	// Resolve page profile from chatbot config (if any)
	if profile := chatbot.PageProfiles.Resolve(msg.PageContext); profile != nil {
		state.SetPageProfile(profile)
	}

	// Build deps bundle for this turn
	deps := &AgentDeps{
		Chatbot:         chatbot,
		Provider:        provider,
		UserID:          userID,
		Role:            chatCtx.Role,
		Claims:          chatCtx.Claims,
		PageProfile:     state.PageProfile(),
		SQLExecutor:     h.executor,
		SchemaBuilder:   h.schemaBuilder,
		RAGService:      h.ragService,
		MCPExecutor:     h.mcpExecutor,
		Integrations:    h.integrationsStorage,
		ChatCtx:         chatCtx,
		ConversationID:  msg.ConversationID,
		ToolAuditLogger: h.toolAuditLogger,
		Confirmer:       h.confirmerFor(chatCtx, chatbot),
		Sender: &chatHandlerSender{
			h:              h,
			chatCtx:        chatCtx,
			conversationID: msg.ConversationID,
			pageContext:    msg.PageContext,
			showReasoning:  chatbot.ShowReasoning,
		},
	}

	graph := NewSupervisorGraph(deps)
	if err := graph.Run(ctx, state); err != nil {
		if state.FinalStreamed() {
			// Part of an answer is on the client already, and what follows
			// (a fallback loop, another attempt) would stream a different
			// one underneath it.
			h.send(chatCtx, ServerMessage{
				Type:           "content_reset",
				ConversationID: msg.ConversationID,
			})
		}
		return true, fmt.Errorf("supervisor graph failed: %w", err)
	}

	finalResponse := state.FinalResponse()
	if finalResponse == "" && !state.FinalStreamed() {
		finalResponse = "I wasn't able to generate a response. Please try again."
	}

	// Whatever synthesis did with a specialist's proposal — dropped it,
	// paraphrased it — the reply the client parses must end with the real
	// block. The suffix reaches a streamed client as one more delta.
	var proposalSuffix string
	finalResponse, proposalSuffix = ensureProposalBlock(finalResponse, state.AgentOutputs())
	if proposalSuffix != "" && state.FinalStreamed() {
		h.send(chatCtx, ServerMessage{
			Type:           "content",
			ConversationID: msg.ConversationID,
			Delta:          proposalSuffix,
		})
	}

	// When the answer was streamed while it was generated (the chatbot has
	// not opted out of @fluxbase:stream, and the turn was not
	// investigative), the client already has every word of it. Otherwise it
	// arrives here as one block, as before.
	if !state.FinalStreamed() {
		h.send(chatCtx, ServerMessage{
			Type:           "content",
			ConversationID: msg.ConversationID,
			Delta:          finalResponse,
		})
	}

	// Save assistant message with query results + supervisor turn metadata.
	// Metadata captures per-agent outputs and the supervisor plan so later
	// turns (and debugging tools) can recover what each specialist concluded
	// without re-reading the whole conversation.
	assistantMsg := Message{
		Role:         RoleAssistant,
		Content:      finalResponse,
		QueryResults: state.ToolResults(),
		Metadata:     buildSupervisorTurnMetadata(state),
	}
	totalUsage := state.Usage()
	_ = h.conversations.AddMessage(ctx, msg.ConversationID, assistantMsg, totalUsage.PromptTokens, totalUsage.CompletionTokens)

	// Response cache store: a first-turn answer that no tool grounded, as on
	// the legacy loop. A streamed answer is stored whole. A turn that ran SQL, an action or a web search
	// depends on data fetched at answer time, which the cache key does not
	// capture.
	if h.responseCacheEligible(chatbot, isFirstTurn) && supervisorTurnToolFree(state) {
		h.storeCachedResponse(ctx, chatbot, responseCacheModelKey(chatbot, provider), msg.Content, finalResponse, totalUsage)
	}

	// Track token usage for daily budget enforcement
	if chatbot.DailyTokenBudget > 0 {
		userIdentifier := rateLimitIdentifier(chatCtx)
		effective := totalUsage.PromptTokens - totalUsage.CachedTokens + totalUsage.CompletionTokens
		if effective < 0 {
			effective = 0
		}
		h.limiter.AddTokenUsage(chatbot.ID, userIdentifier, effective)
	}

	// Build per-user daily quota snapshot for the done event
	var dailyQuota *DailyQuotaSnapshot
	if chatbot.DailyRequestLimit > 0 || chatbot.DailyTokenBudget > 0 {
		userIdentifier := rateLimitIdentifier(chatCtx)
		usage := h.limiter.GetDailyUsage(chatbot.ID, userIdentifier, chatbot.DailyRequestLimit, chatbot.DailyTokenBudget)
		dailyQuota = &DailyQuotaSnapshot{
			Requests: Quota{Used: usage.RequestsUsed, Limit: usage.RequestsLimit},
			Tokens:   Quota{Used: usage.TokensUsed, Limit: usage.TokensLimit},
			ResetsAt: usage.ResetsAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
		}
	}

	doneMsg := ServerMessage{
		Type:               "done",
		ConversationID:     msg.ConversationID,
		Usage:              &totalUsage,
		DailyQuota:         dailyQuota,
		PageContext:        msg.PageContext,
		MatchedIntentRules: state.MatchedIntentRules(),
		Truncated:          state.FinalTruncated(),
	}
	if reportVal, ok := state.Get(VerifyReportKey); ok {
		if report, ok := reportVal.(*VerifyReport); ok {
			doneMsg.Verify = report.Summary()
		}
	}
	h.sendDone(chatCtx, doneMsg)

	// Record metrics
	if h.metrics != nil {
		h.metrics.RecordAIChatRequest(chatbot.Name, "success", time.Since(start))
		h.metrics.RecordAITokens(chatbot.Name, totalUsage.PromptTokens, totalUsage.CompletionTokens)
	}

	log.Debug().
		Str("conversation_id", msg.ConversationID).
		Int("prompt_tokens", totalUsage.PromptTokens).
		Int("completion_tokens", totalUsage.CompletionTokens).
		Msg("Supervisor turn processed")

	return true, nil
}

// supervisorTurnToolFree reports whether a turn ran no tool at all: the
// specialists on its route were the conversation and knowledge-base agents,
// which answer from the prompt and retrieved documents.
func supervisorTurnToolFree(state *State) bool {
	plan, _ := state.Get(SupervisorPlanKey)
	supervisorPlan, _ := plan.(*SupervisorPlan)
	if supervisorPlan == nil {
		return false
	}
	if len(state.ToolResults()) > 0 {
		return false
	}
	for _, agent := range supervisorPlan.Route {
		if agent != "chat" && agent != "kb" {
			return false
		}
	}
	return true
}

// buildSupervisorTurnMetadata captures the supervisor's routing decision
// and each specialist agent's output for the turn. Stored on the persisted
// assistant message's metadata field so subsequent turns (and debugging
// tools) can recover what each agent concluded.
func buildSupervisorTurnMetadata(state *State) map[string]any {
	meta := map[string]any{}

	// Supervisor plan
	if v, ok := state.Get(SupervisorPlanKey); ok {
		if plan, ok := v.(*SupervisorPlan); ok && plan != nil {
			meta["supervisor_plan"] = plan
		}
	}

	// Per-agent outputs
	outputs := state.AgentOutputs()
	if len(outputs) > 0 {
		agentOutputs := make(map[string]string, len(outputs))
		for _, o := range outputs {
			// Last write wins per agent name — specialists only Run once
			// per turn, so this is well-defined.
			agentOutputs[o.Name] = o.Content
		}
		meta["agent_outputs"] = agentOutputs
	}

	// Detected language
	if lang := state.UserLanguage(); lang != "" {
		meta["user_language"] = lang
	}

	// Verifier report
	if v, ok := state.Get(VerifyReportKey); ok {
		if report, ok := v.(*VerifyReport); ok && report != nil {
			meta["verify_report"] = map[string]any{
				"language_ok":  report.LanguageOK,
				"grounding_ok": report.GroundingOK,
				"issues":       report.Issues,
			}
		}
	}

	if len(meta) == 0 {
		return nil
	}
	return meta
}

// chatHandlerSender bridges AgentEventSender to the ChatHandler's WS send.
// Each agent calls these methods to emit events to the connected client.
//
// ShowReasoning controls whether kind=reasoning agent_thought events are
// emitted. When false (the chatbot's @fluxbase:show-reasoning false), only
// structural events (plan / tool_call / tool_result) are emitted — clients
// still see what tools the agent ran, but not the streamed reasoning text.
type chatHandlerSender struct {
	h              *ChatHandler
	chatCtx        *ChatContext
	conversationID string
	pageContext    string
	showReasoning  bool
}

// SendProgress emits a progress event.
func (s *chatHandlerSender) SendProgress(ctx context.Context, conversationID, step, message string) {
	if s == nil || s.h == nil {
		return
	}
	s.h.sendProgress(s.chatCtx, conversationID, step, message)
}

// SendContent streams a content delta to the client.
func (s *chatHandlerSender) SendContent(ctx context.Context, conversationID, delta string) {
	if s == nil || s.h == nil {
		return
	}
	s.h.send(s.chatCtx, ServerMessage{
		Type:           "content",
		ConversationID: conversationID,
		Delta:          delta,
	})
}

// SendQueryResult emits a structured query_result event.
func (s *chatHandlerSender) SendQueryResult(ctx context.Context, conversationID string, result QueryResult) {
	if s == nil || s.h == nil {
		return
	}
	s.h.send(s.chatCtx, ServerMessage{
		Type:           "query_result",
		ConversationID: conversationID,
		Query:          result.Query,
		Summary:        result.Summary,
		RowCount:       result.RowCount,
		Data:           result.Data,
	})
}

// SendAgentTransition emits an agent_transition event with the optional
// page_context echo so multi-page clients can correlate.
func (s *chatHandlerSender) SendAgentTransition(ctx context.Context, conversationID string, transition AgentTransition) {
	if s == nil || s.h == nil {
		return
	}
	transition.PageContext = s.pageContext
	s.h.send(s.chatCtx, ServerMessage{
		Type:            "agent_transition",
		ConversationID:  conversationID,
		Agent:           transition.To,
		AgentTransition: &transition,
		PageContext:     s.pageContext,
	})
}

// SendAgentThought emits an agent_thought event. Reasoning chunks are
// suppressed when the chatbot has @fluxbase:show-reasoning false. Other
// kinds (plan / tool_call / tool_result) always emit so clients can
// still render the action flow.
func (s *chatHandlerSender) SendAgentThought(ctx context.Context, conversationID string, thought AgentThought) {
	if s == nil || s.h == nil {
		return
	}
	if thought.Kind == "reasoning" && !s.showReasoning {
		return
	}
	s.h.send(s.chatCtx, ServerMessage{
		Type:           "agent_thought",
		ConversationID: conversationID,
		AgentThought:   &thought,
		PageContext:    s.pageContext,
	})
}

// Compile-time assertion that chatHandlerSender satisfies AgentEventSender.
var _ AgentEventSender = (*chatHandlerSender)(nil)

// Unused import guard — auth is imported for the AgentDeps.Claims field
// type. Keep the import even when other code paths don't reference it
// directly here.
var _ = (*auth.TokenClaims)(nil)
