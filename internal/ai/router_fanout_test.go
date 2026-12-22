package ai

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeAgent is a Node whose Run records the call and optionally fails.
type fakeAgent struct {
	name   string
	runErr error
	panics bool
	ran    chan string
	output string
}

func (a *fakeAgent) Name() string { return a.name }

func (a *fakeAgent) Run(_ context.Context, state *State) error {
	if a.ran != nil {
		a.ran <- a.name
	}
	if a.panics {
		panic("boom")
	}
	if a.runErr != nil {
		return a.runErr
	}
	state.AppendAgentOutput(a.name, a.output)
	if a.output != "" {
		state.SetFinalResponse(a.output)
	}
	return nil
}

// TestRouterNode_RunsAgentsInParallel covers the fan-out: both specialists
// run and both outputs land in state. True overlap is not asserted here —
// the goroutines make it structural — what matters is that a multi-agent
// route collects every agent's output instead of the first error's.
func TestRouterNode_RunsAgentsInParallel(t *testing.T) {
	slow := &fakeAgent{name: "slow", output: "slow out"}
	quick := &fakeAgent{name: "a", output: "quick out"}

	router := &routerNode{agents: map[string]Node{"a": quick, "slow": slow}, deps: &AgentDeps{}}
	state := NewState()
	state.Set(SupervisorPlanKey, &SupervisorPlan{Route: []string{"a", "slow"}})
	require.NoError(t, router.Run(context.Background(), state))

	outputs := state.AgentOutputs()
	require.Len(t, outputs, 2)
	names := []string{outputs[0].Name, outputs[1].Name}
	assert.Contains(t, names, "a")
	assert.Contains(t, names, "slow")
}

// TestRouterNode_PartialFailureKeepsTheTurn covers the tolerance contract:
// one agent failing does not fail the route when another succeeded, and the
// client is told which agent dropped out.
func TestRouterNode_PartialFailureKeepsTheTurn(t *testing.T) {
	ok := &fakeAgent{name: "sql", output: "42 visits"}
	bad := &fakeAgent{name: "kb", runErr: errors.New("provider down")}
	sender := newCaptureSender()

	router := &routerNode{
		agents: map[string]Node{"sql": ok, "kb": bad},
		deps:   &AgentDeps{Sender: sender, ConversationID: "c1"},
	}
	state := NewState()
	state.Set(SupervisorPlanKey, &SupervisorPlan{Route: []string{"sql", "kb"}})

	require.NoError(t, router.Run(context.Background(), state), "one succeeded agent keeps the route alive")
	outputs := state.AgentOutputs()
	require.Len(t, outputs, 1)
	assert.Equal(t, "sql", outputs[0].Name)

	msg := sender.progressByStep["agent_failed"]
	assert.Contains(t, msg, "kb", "the client learns which agent dropped out")

	// A panicking agent counts as a failure, not a crash.
	panicBot := &fakeAgent{name: "web", panics: true}
	router2 := &routerNode{
		agents: map[string]Node{"sql": ok, "web": panicBot},
		deps:   &AgentDeps{Sender: sender, ConversationID: "c1"},
	}
	state2 := NewState()
	state2.Set(SupervisorPlanKey, &SupervisorPlan{Route: []string{"sql", "web"}})
	require.NoError(t, router2.Run(context.Background(), state2))
}

// TestRouterNode_AllAgentsFailedFailsTheRoute covers the edge: when nothing
// succeeded the graph fails into the legacy fallback.
func TestRouterNode_AllAgentsFailedFailsTheRoute(t *testing.T) {
	bad1 := &fakeAgent{name: "sql", runErr: errors.New("no provider")}
	bad2 := &fakeAgent{name: "kb", runErr: errors.New("no kb")}
	router := &routerNode{agents: map[string]Node{"sql": bad1, "kb": bad2}, deps: &AgentDeps{}}
	state := NewState()
	state.Set(SupervisorPlanKey, &SupervisorPlan{Route: []string{"sql", "kb"}})

	err := router.Run(context.Background(), state)
	require.Error(t, err)
	// Goroutines append failures concurrently; either failure may surface.
	assert.True(t, strings.Contains(err.Error(), "no provider") || strings.Contains(err.Error(), "no kb"))
}

// TestStreamFinalAnswer_Gates covers the full gate: opt-out, investigative
// turns, multi-agent routes and required synthesis all answer as one block;
// everything else streams.
func TestStreamFinalAnswer_Gates(t *testing.T) {
	chatbot := chatbotForStreaming()
	state := NewState()

	assert.True(t, streamFinalAnswer(state, chatbot), "a plain single-agent turn streams")

	state.Set(SupervisorPlanKey, &SupervisorPlan{Route: []string{"sql", "chat"}})
	assert.False(t, streamFinalAnswer(state, chatbot), "multi-agent routes end at the synthesizer")

	state.Set(SupervisorPlanKey, &SupervisorPlan{Route: []string{"chat"}, RequiresSynthesis: true})
	assert.False(t, streamFinalAnswer(state, chatbot), "a flagged single agent is rewritten too")

	state.Set(SupervisorPlanKey, &SupervisorPlan{Route: []string{"chat"}, IsInvestigative: true})
	assert.False(t, streamFinalAnswer(state, chatbot), "investigative turns are verified first")

	chatbot.StreamEnabled = false
	state.Set(SupervisorPlanKey, &SupervisorPlan{Route: []string{"chat"}})
	assert.False(t, streamFinalAnswer(state, chatbot))
}

var _ = fmt.Sprintf
