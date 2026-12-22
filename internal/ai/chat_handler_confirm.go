package ai

import (
	"context"
	"encoding/json"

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
	ToolArgs       json.RawMessage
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
