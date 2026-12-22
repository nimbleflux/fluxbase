package ai

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// investigativeState builds a state as the graph leaves it before the
// verifier gate: an investigative plan, an answer, and tool results.
func investigativeState() *State {
	state := NewState()
	state.SetUserMessage("How many visits do I have?")
	state.SetUserLanguage("English")
	state.SetFinalResponse("You have 42 visits.")
	state.AppendToolResult(QueryResult{
		Query: "SELECT count(*) FROM visits", Summary: "1 row", RowCount: 1,
		Data: []map[string]any{{"count": 12}},
	})
	state.Set(SupervisorPlanKey, &SupervisorPlan{Route: []string{"sql"}, IsInvestigative: true, MinToolCalls: 1})
	return state
}

// groundedResponse is the verifier's JSON verdict.
func groundedResponse(ok bool, issues ...string) *ChatResponse {
	body, _ := json.Marshal(map[string]any{"ok": ok, "issues": issues})
	return newSimpleResponse(string(body))
}

// TestVerifierGate_FailedVerdictIsRepaired covers the gate end to end with a
// fake provider: the grounding check fails, one repair call follows, its
// answer streams to the client and replaces the stored one, and the verdict
// says it was repaired.
func TestVerifierGate_FailedVerdictIsRepaired(t *testing.T) {
	provider := newFakeProvider("p")
	provider.QueueResponse(groundedResponse(false, "the count 42 is not in the tool results"))
	provider.streamWithContext = func(_ context.Context, req *ChatRequest, cb StreamCallback) error {
		// The repair pass streams its corrected answer.
		require.Contains(t, req.Messages[len(req.Messages)-1].Content, "the count 42 is not in the tool results",
			"the repair is told what the verifier found")
		require.Contains(t, req.Messages[len(req.Messages)-1].Content, "count\":12", "the repair sees the tool results")
		_ = cb(StreamEvent{Type: "content", Delta: "You have "})
		_ = cb(StreamEvent{Type: "content", Delta: "12 visits."})
		return cb(StreamEvent{Type: "done", FinishReason: "stop"})
	}
	deps := &AgentDeps{Chatbot: chatbotForStreaming(), Provider: provider, Sender: newCaptureSender(), ConversationID: "c1"}
	state := investigativeState()

	gate := &verifierGateNode{verifier: NewVerifierAgent(deps), deps: deps}
	require.NoError(t, gate.Run(ContextWithState(context.Background(), state), state))

	assert.Equal(t, "You have 12 visits.", state.FinalResponse())
	assert.True(t, state.FinalStreamed(), "the repaired answer streams")
	report := verifyReportOf(state)
	require.NotNil(t, report)
	assert.False(t, report.GroundingOK, "the verdict keeps what the verifier found")
	assert.True(t, report.Repaired)
	assert.Equal(t, []string{"the count 42 is not in the tool results"}, report.Issues)
}

// TestVerifierGate_PassingVerdictMakesNoRepairCall covers the happy path:
// a grounded answer is left alone.
func TestVerifierGate_PassingVerdictMakesNoRepairCall(t *testing.T) {
	provider := newFakeProvider("p")
	provider.QueueResponse(groundedResponse(true))
	deps := &AgentDeps{Chatbot: chatbotForStreaming(), Provider: provider, Sender: newCaptureSender(), ConversationID: "c1"}
	state := investigativeState()

	gate := &verifierGateNode{verifier: NewVerifierAgent(deps), deps: deps}
	require.NoError(t, gate.Run(ContextWithState(context.Background(), state), state))

	assert.Equal(t, 1, provider.Calls(), "one verifier call, no repair")
	assert.Equal(t, "You have 42 visits.", state.FinalResponse(), "the answer stands")
	assert.False(t, state.FinalStreamed())
}

// TestVerifierGate_AFailedRepairKeepsTheOriginal covers the repair pass
// itself failing: the original answer stands, and the verdict still reports
// the findings unrepaired.
func TestVerifierGate_AFailedRepairKeepsTheOriginal(t *testing.T) {
	provider := newFakeProvider("p")
	provider.QueueResponse(groundedResponse(false, "wrong number"))
	provider.streamWithContext = func(context.Context, *ChatRequest, StreamCallback) error {
		return context.DeadlineExceeded
	}
	provider.QueueError(errors.New("provider down")) // the whole-answer fallback fails too
	deps := &AgentDeps{Chatbot: chatbotForStreaming(), Provider: provider, Sender: newCaptureSender(), ConversationID: "c1"}
	state := investigativeState()

	gate := &verifierGateNode{verifier: NewVerifierAgent(deps), deps: deps}
	require.NoError(t, gate.Run(ContextWithState(context.Background(), state), state))

	report := verifyReportOf(state)
	require.NotNil(t, report)
	assert.False(t, report.Repaired, "a failed repair is not reported as one")
	assert.Equal(t, "You have 42 visits.", state.FinalResponse())
}

// TestVerifySummary_IsOmittedWhenNothingWasVerified covers the wire shape.
func TestVerifySummary_IsOmittedWhenNothingWasVerified(t *testing.T) {
	var nilReport *VerifyReport
	assert.Nil(t, nilReport.Summary())

	report := &VerifyReport{LanguageOK: true, GroundingOK: false, Issues: []string{"x"}, Repaired: true}
	summary := report.Summary()
	require.NotNil(t, summary)
	assert.False(t, summary.GroundingOK)
	assert.True(t, summary.Repaired)
	data, err := json.Marshal(summary)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "repaired\":false", "omitted, not false")
	assert.Contains(t, string(data), `"repaired":true`)
	assert.Contains(t, string(data), `"language_ok":true`)
}

var _ = strings.Contains

// verifyReportOf pulls the verifier's report out of graph state.
func verifyReportOf(state *State) *VerifyReport {
	v, ok := state.Get(VerifyReportKey)
	if !ok {
		return nil
	}
	report, _ := v.(*VerifyReport)
	return report
}
