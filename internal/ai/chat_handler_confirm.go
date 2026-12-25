package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
)

// ConfirmationRequest is what a specialist asks the user before it runs a
// tool call that changes something. It reaches the client as a
// confirmation_required event and is answered with a confirm message.
type ConfirmationRequest struct {
	// ConfirmationID is set by the server and names the question in the
	// client's confirm message.
	ConfirmationID string `json:"confirmation_id"`
	// ConversationID labels the event so a client with several
	// conversations open knows which one is asking.
	ConversationID string `json:"-"`
	Agent          string `json:"agent"`
	ToolName       string `json:"tool_name"`
	// ToolArgs is the call's arguments as the model wrote them. The wire key
	// is tool_args — the shape ai-events documents and every SDK reads. The
	// field used to go out under its Go name, which left clients with a
	// question that named the tool but never said what the call would do.
	ToolArgs json.RawMessage `json:"tool_args,omitempty"`
	// Reason is one line, written by the model, on what the call will do.
	Reason string `json:"reason,omitempty"`
}

// ConfirmationDecision is the answer to a ConfirmationRequest.
type ConfirmationDecision struct {
	Approved bool
	// Reason says why a request was not approved, for the tool result the
	// model reads: "declined", "timeout" or "no handler".
	Reason string
}

// Confirmer asks the user to approve a tool call. The connection's
// implementation returns once the user answered, the turn was cancelled, or
// nothing answered in time.
type Confirmer func(ctx context.Context, req ConfirmationRequest) ConfirmationDecision

// handleConfirm answers a confirmation_required event. An answer to a
// question that is no longer open (already answered, timed out, or from a
// turn that was cancelled) is ignored.
func (h *ChatHandler) handleConfirm(chatCtx *ChatContext, msg *ClientMessage) {
	if msg.ConfirmationID == "" || msg.Approve == nil {
		h.sendError(chatCtx, msg.ConversationID, "INVALID_CONFIRMATION", "A confirm message needs confirmation_id and approve")
		return
	}
	if !chatCtx.answerConfirmation(msg.ConfirmationID, *msg.Approve) {
		log.Debug().
			Str("confirmation_id", msg.ConfirmationID).
			Msg("Confirmation answer for a request that is no longer open")
	}
}

// confirmationWait is how long a specialist waits for the user's answer by
// default; @fluxbase:confirmation-timeout overrides it per chatbot. Plan
// proposals can be long — reviewing a dozen proposed items takes longer than
// the default, and a late answer after the timeout is dropped silently.
const confirmationWait = 2 * time.Minute

// requestConfirmation is the Confirmer of a live connection: it sends the
// confirmation_required event and waits for the client's confirm message,
// which the read loop delivers through answerConfirmation.
func (h *ChatHandler) requestConfirmation(ctx context.Context, chatCtx *ChatContext, req ConfirmationRequest, wait time.Duration) ConfirmationDecision {
	req.ConfirmationID = uuid.NewString()
	answer := chatCtx.askConfirmation(req.ConfirmationID)
	defer chatCtx.closeConfirmation(req.ConfirmationID)

	h.send(chatCtx, ServerMessage{
		Type:           "confirmation_required",
		ConversationID: req.ConversationID,
		Confirmation:   &req,
	})
	if chatCtx.gone.Load() {
		return ConfirmationDecision{Reason: "connection closed"}
	}

	select {
	case approved := <-answer:
		if approved {
			return ConfirmationDecision{Approved: true}
		}
		return ConfirmationDecision{Reason: "declined"}
	case <-ctx.Done():
		return ConfirmationDecision{Reason: "cancelled"}
	case <-time.After(wait):
		return ConfirmationDecision{Reason: "timeout"}
	}
}

// declineWithoutConfirmer is the Confirmer for turns that have no connection
// to ask (tests, one-shot runs). A tool that needs confirmation is not run.
func declineWithoutConfirmer(context.Context, ConfirmationRequest) ConfirmationDecision {
	return ConfirmationDecision{Reason: "no handler"}
}

// confirmerFor returns the turn's Confirmer when the chatbot opted in and
// the connection can ask: the live confirmation flow. Without the opt-in it
// returns nil, and tools run directly as they always have. With the opt-in
// but no connection, a refusing stand-in is returned so nothing executes
// silently.
func (h *ChatHandler) confirmerFor(chatCtx *ChatContext, chatbot *Chatbot) Confirmer {
	if chatbot == nil || !chatbot.ConfirmActions {
		return nil
	}
	if chatCtx == nil || chatCtx.Conn == nil {
		return declineWithoutConfirmer
	}
	wait := confirmationWait
	if chatbot.ConfirmationTimeout > 0 {
		wait = chatbot.ConfirmationTimeout
	}
	return func(ctx context.Context, req ConfirmationRequest) ConfirmationDecision {
		return h.requestConfirmation(ctx, chatCtx, req, wait)
	}
}

// confirmationRefusal is what the model reads when a call was not approved:
// the action did not happen and must not be retried.
func confirmationRefusal(reason string) string {
	return fmt.Sprintf("The user did not approve this action (%s). It was not performed; do not retry it. Tell the user the action was not carried out.", reason)
}

// gateWriteCall is the confirmation gate every tool-execution path shares:
// the supervisor's action agent and the legacy ReAct loop — which every
// supervisor chatbot falls back to on a graph error, and which
// react/strict/none chatbots use outright. A gate on one path only would
// let the opt-in be bypassed on the other. readOnly is the caller's answer
// for this specific call (MCPExecutor.CallIsReadOnly, or StatementIsReadOnly
// for raw SQL). A nil confirm means there is no one to ask; that refuses the
// call rather than executing it silently. The refusal text is the tool
// result the model reads.
func gateWriteCall(ctx context.Context, chatbot *Chatbot, readOnly bool, confirm Confirmer, req ConfirmationRequest) (string, bool) {
	if chatbot == nil || !chatbot.ConfirmActions || readOnly {
		return "", true
	}
	if confirm == nil {
		return confirmationRefusal("no handler"), false
	}
	decision := confirm(ctx, req)
	if decision.Approved {
		return "", true
	}
	return confirmationRefusal(decision.Reason), false
}

// confirmToolCall is the legacy ReAct loop's confirmation gate: gateWriteCall
// wired to this connection's confirmer. reason is the assistant text that
// accompanied the tool call, shown to the user as what the call will do.
// readOnly answers for this specific call and is only consulted once the
// chatbot opted in, so everyone else pays nothing. It returns a refusal for
// the model when the call must not run.
func (h *ChatHandler) confirmToolCall(ctx context.Context, chatCtx *ChatContext, conversationID string, chatbot *Chatbot, toolName, rawArgs, reason string, readOnly func() bool) (string, bool) {
	if chatbot == nil || !chatbot.ConfirmActions {
		return "", true
	}
	return gateWriteCall(ctx, chatbot, readOnly(), h.confirmerFor(chatCtx, chatbot), ConfirmationRequest{
		ConversationID: conversationID,
		Agent:          "react",
		ToolName:       toolName,
		ToolArgs:       json.RawMessage(rawArgs),
		Reason:         reason,
	})
}

// askConfirmation opens a question and returns the channel its answer
// arrives on.
func (c *ChatContext) askConfirmation(id string) <-chan bool {
	answer := make(chan bool, 1)
	c.confirmMu.Lock()
	if c.confirmations == nil {
		c.confirmations = make(map[string]chan bool)
	}
	c.confirmations[id] = answer
	c.confirmMu.Unlock()
	return answer
}

// answerConfirmation delivers the client's answer. It reports whether a
// question with that id was open.
func (c *ChatContext) answerConfirmation(id string, approved bool) bool {
	c.confirmMu.Lock()
	answer, ok := c.confirmations[id]
	if ok {
		delete(c.confirmations, id)
	}
	c.confirmMu.Unlock()
	if !ok {
		return false
	}
	answer <- approved
	return true
}

func (c *ChatContext) closeConfirmation(id string) {
	c.confirmMu.Lock()
	delete(c.confirmations, id)
	c.confirmMu.Unlock()
}
