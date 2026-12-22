package ai

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"
)

// SupervisorGraphFactory builds the graph for one turn of a chatbot running
// in "supervisor" reasoning mode. A fresh graph is constructed per turn
// because the routing depends on the supervisor's plan, which is itself
// derived from the user's message.
//
// Graph shape:
//
//     ┌──────────┐
//     │supervisor│
//     └────┬─────┘
//          │ conditional: route to specialists based on SupervisorPlan
//     ┌────┴────┐
//     │ fan-out │ (parallel goroutines for multi-agent routes)
//     └────┬────┘
//          │ conditional: skip synthesizer when route has 1 agent
//     ┌────┴────┐
//     │ synth   │ (only when 2+ agents OR requires_synthesis)
//     └────┬────┘
//          │
//     ┌────┴────┐
//     │ verifier│ (only on investigative route)
//     └─────────┘
//
// The graph executor itself is generic (see graph.go); this file knows
// about the specific nodes and edges for the supervisor pipeline.

// SupervisorGraph wraps a Graph with supervisor-specific helpers.
type SupervisorGraph struct {
	graph *Graph
	deps  *AgentDeps
}

// NewSupervisorGraph builds a supervisor graph bound to the given deps.
// The returned graph is ready to Run(); one graph per turn.
func NewSupervisorGraph(deps *AgentDeps) *SupervisorGraph {
	supervisor := NewSupervisorAgent(deps)
	sql := NewSQLAgent(deps)
	kb := NewKBAgent(deps)
	action := NewActionAgent(deps)
	chat := NewChatAgent(deps)
	synthesizer := NewSynthesizerAgent(deps)
	verifier := NewVerifierAgent(deps)

	// Router fan-out node — exists only to own the conditional edge from
	// supervisor → specialists. Each invocation reads the plan from state
	// and runs the routed specialists in parallel.
	//
	// Web Agent is included only when both:
	//   (a) the chatbot has @fluxbase:web-search enabled=true, AND
	//   (b) an integrations storage is configured on deps
	// Otherwise "web" is absent from the map and the router returns an
	// error if the supervisor tries to route to it — the supervisor's
	// prompt then knows to fall back to "chat" with a clarification.
	routerAgents := map[string]Node{
		"sql": sql, "kb": kb, "action": action, "chat": chat,
	}
	if deps.Chatbot != nil && deps.Chatbot.WebSearchEnabled && deps.Integrations != nil {
		routerAgents["web"] = NewWebAgent(deps)
	}
	router := &routerNode{deps: deps, agents: routerAgents}

	// Synthesizer gate node — reads agent outputs and decides whether
	// synthesis is needed based on count + SupervisorPlan.RequiresSynthesis.
	// Single-agent routes skip synthesis entirely.
	synthGate := &synthesizerGateNode{synthesizer: synthesizer}

	// Verifier gate node — runs the verifier only on investigative routes.
	verifierGate := &verifierGateNode{verifier: verifier, deps: deps}

	g := NewGraph("supervisor")
	g.AddNode(supervisor)
	g.AddNode(router)
	g.AddNode(synthGate)
	g.AddNode(verifierGate)

	_ = g.AddUnconditionalEdge("supervisor", "router")
	_ = g.AddUnconditionalEdge("router", "synthesizer_gate")
	_ = g.AddUnconditionalEdge("synthesizer_gate", "verifier_gate")

	return &SupervisorGraph{graph: g, deps: deps}
}

// Run executes the supervisor graph with the given initial state.
func (g *SupervisorGraph) Run(ctx context.Context, state *State) error {
	ctx = ContextWithState(ctx, state)
	return g.graph.Run(ctx, state)
}

// ── Router node ──────────────────────────────────────────────────────────────

// routerNode is a Node that fans out to specialist agents based on the
// SupervisorPlan stored in state. It does the parallel execution inline
// rather than declaring multiple outgoing edges, because the targets are
// chosen dynamically based on state.
type routerNode struct {
	deps   *AgentDeps
	agents map[string]Node
}

func (n *routerNode) Name() string { return "router" }

func (n *routerNode) Run(ctx context.Context, state *State) error {
	planVal, _ := state.Get(SupervisorPlanKey)
	plan, _ := planVal.(*SupervisorPlan)
	if plan == nil {
		// No plan from supervisor — fallback: route to chat
		plan = &SupervisorPlan{Route: []string{"chat"}}
	}

	// Emit a routing transition event so the client can render the decision
	if n.deps.Sender != nil {
		n.deps.Sender.SendAgentTransition(ctx, n.deps.ConversationID, AgentTransition{
			Route: plan.Route,
		})
	}

	// Deduplicate route entries (LLMs occasionally repeat)
	seen := make(map[string]bool)
	route := make([]string, 0, len(plan.Route))
	for _, r := range plan.Route {
		if !seen[r] {
			seen[r] = true
			route = append(route, r)
		}
	}

	// Single-agent path: run inline (no goroutines). Still wrap with
	// recover so a panic in the agent surfaces as a graph error rather
	// than crashing the server. Same defense-in-depth as the multi-agent
	// goroutine path below.
	if len(route) == 1 {
		node, ok := n.agents[route[0]]
		if !ok {
			return fmt.Errorf("router: unknown agent %q", route[0])
		}
		var agentErr error
		func() {
			defer func() {
				if r := recover(); r != nil {
					agentErr = fmt.Errorf("agent %q panicked: %v", node.Name(), r)
				}
			}()
			agentErr = node.Run(ctx, state)
		}()
		return agentErr
	}

	// Multi-agent path: run the routed specialists concurrently. The route
	// is two or three agents at most, and each writes its output through
	// state's mutex-guarded accumulators. None of them streams in this
	// path (see streamFinalAnswer): the synthesizer produces and streams
	// the final answer, so nothing interleaves on the client.
	//
	// Each agent runs with its own deferred recover so a panic in one
	// specialist (nil deref, unexpected state, provider bug) becomes a
	// result instead of crashing the server.
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var failures []error
	succeeded := 0
	for _, name := range route {
		node, ok := n.agents[name]
		if !ok {
			errMu.Lock()
			failures = append(failures, fmt.Errorf("router: unknown agent %q", name))
			errMu.Unlock()
			continue
		}
		wg.Add(1)
		go func(node Node) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					errMu.Lock()
					failures = append(failures, fmt.Errorf("agent %q panicked: %v", node.Name(), r))
					errMu.Unlock()
				}
			}()
			if err := node.Run(ctx, state); err != nil {
				errMu.Lock()
				failures = append(failures, fmt.Errorf("agent %q failed: %w", node.Name(), err))
				errMu.Unlock()
				return
			}
			errMu.Lock()
			succeeded++
			errMu.Unlock()
		}(node)
	}
	wg.Wait()

	// A partial failure does not sink the turn: the agents that succeeded
	// have real output, and the synthesizer merges what exists. Only a
	// route where nothing succeeded fails the graph into the fallback.
	if len(failures) > 0 {
		warn := log.Warn().
			Strs("route", route).
			Int("succeeded", succeeded)
		for _, f := range failures {
			warn = warn.AnErr("failure", f)
		}
		warn.Msg("One or more routed agents failed; continuing with the output of those that succeeded")
		if n.deps != nil && n.deps.Sender != nil {
			n.deps.Sender.SendProgress(ctx, n.deps.ConversationID, "agent_failed",
				fmt.Sprintf("%s could not complete; answering with the other results", humanAgentList(failures)))
		}
	}
	if succeeded == 0 {
		return failures[0]
	}
	return nil
}

// humanAgentList names the failed agents from their errors, for the client
// note.
func humanAgentList(failures []error) string {
	var names []string
	for _, f := range failures {
		msg := f.Error()
		if idx := strings.Index(msg, " failed:"); idx > 0 {
			names = append(names, msg[:idx])
		} else if idx := strings.Index(msg, " panicked:"); idx > 0 {
			names = append(names, msg[:idx])
		} else {
			names = append(names, msg)
		}
	}
	return strings.Join(names, ", ")
}

// ── Synthesizer gate node ────────────────────────────────────────────────────

// synthesizerGateNode runs the synthesizer when there are 2+ agent outputs
// OR the supervisor explicitly requested synthesis. Otherwise it passes
// through (the single agent's output is already in state.FinalResponse).
type synthesizerGateNode struct {
	synthesizer *SynthesizerAgent
}

func (n *synthesizerGateNode) Name() string { return "synthesizer_gate" }

func (n *synthesizerGateNode) Run(ctx context.Context, state *State) error {
	outputs := state.AgentOutputs()

	// Need synthesis if 2+ agents produced output, OR the supervisor plan
	// explicitly requested synthesis regardless of agent count.
	planVal, _ := state.Get(SupervisorPlanKey)
	plan, _ := planVal.(*SupervisorPlan)

	requiresSynth := len(outputs) >= 2
	if plan != nil && plan.RequiresSynthesis {
		requiresSynth = true
	}

	if !requiresSynth {
		// Pass through: single agent's final response is already set
		return nil
	}

	return n.synthesizer.Run(ctx, state)
}

// ── Verifier gate node ───────────────────────────────────────────────────────

// verifierGateNode runs the verifier only when the supervisor flagged the
// turn as investigative. Non-investigative turns (chitchat) skip
// verification. A failed verdict gets one repair pass whose answer replaces
// the original — acting on the verdict, which previously only travelled to
// the turn's metadata where nothing read it.
type verifierGateNode struct {
	verifier *VerifierAgent
	deps     *AgentDeps
}

func (n *verifierGateNode) Name() string { return "verifier_gate" }

func (n *verifierGateNode) Run(ctx context.Context, state *State) error {
	planVal, _ := state.Get(SupervisorPlanKey)
	plan, _ := planVal.(*SupervisorPlan)
	if plan == nil || !plan.IsInvestigative {
		return nil
	}
	if err := n.verifier.Run(ctx, state); err != nil {
		return err
	}
	reportVal, _ := state.Get(VerifyReportKey)
	report, _ := reportVal.(*VerifyReport)
	if report == nil || (report.LanguageOK && report.GroundingOK) {
		return nil
	}
	n.verifier.Repair(ctx, state, report)
	return nil
}
