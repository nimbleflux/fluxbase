package ai

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/ai/eval"
	"github.com/nimbleflux/fluxbase/internal/ai/integrations"
)

// evalCorpora are the bundled routing corpora. The first lets every page use
// every agent and measures which specialist the supervisor picks. The second
// narrows the agents per page and measures what happens to a route that asks
// for one the page leaves out.
var evalCorpora = []string{"permissive_routing.eval.json", "restrictive_routing.eval.json"}

// loadEvalChatbot reads a corpus and builds the chatbot its cases run against:
// web search on, and the page profiles the corpus carries.
func loadEvalChatbot(t *testing.T, name string) (*eval.Corpus, *Chatbot) {
	t.Helper()

	corpus, err := eval.LoadCorpus(filepath.Join("eval", "testdata", name))
	require.NoError(t, err, "failed to load corpus %s", name)
	require.NotEmpty(t, corpus.Cases, "corpus %s has no cases", name)

	profiles, err := ParsePageProfilesJSON(string(corpus.PageProfiles))
	require.NoError(t, err, "corpus %s: invalid page_profiles", name)
	require.NotEmpty(t, profiles, "corpus %s must say which agents each page allows", name)

	// A case on a page the corpus does not define would run with no profile
	// and nothing to filter, and pass for the wrong reason.
	seen := map[string]bool{}
	for _, c := range corpus.Cases {
		require.False(t, seen[c.ID], "corpus %s: duplicate case id %q", name, c.ID)
		seen[c.ID] = true
		_, defined := profiles[c.PageContext]
		require.True(t, defined, "corpus %s: case %q is on page %q, which page_profiles does not define",
			name, c.ID, c.PageContext)
		for _, agent := range c.ExpectedRouteIncludes {
			require.True(t, validAgentNames[agent], "corpus %s: case %q names unknown agent %q", name, c.ID, agent)
		}
		for _, agent := range c.ExpectedRouteExcludes {
			require.True(t, validAgentNames[agent], "corpus %s: case %q names unknown agent %q", name, c.ID, agent)
		}
		for _, agent := range c.ExpectedDropped {
			require.True(t, validAgentNames[agent], "corpus %s: case %q names unknown agent %q", name, c.ID, agent)
		}
	}

	return corpus, &Chatbot{
		Name:             "eval",
		Namespace:        "eval",
		Model:            "gpt-4",
		WebSearchEnabled: true,
		PageProfiles:     profiles,
	}
}

// runEvalCase runs the supervisor for one case and returns the plan it stored.
func runEvalCase(ctx context.Context, chatbot *Chatbot, provider Provider, c eval.Case) (*SupervisorPlan, error) {
	state := NewState()
	state.SetUserMessage(c.Message)
	if profile := chatbot.PageProfiles.Resolve(c.PageContext); profile != nil {
		state.SetPageProfile(profile)
	}

	// The corpora measure page-profile filtering, so the deployment is
	// fully wired here: every specialist is available, and the capability
	// substitution stays out of the way.
	chatbot.KnowledgeBases = []string{"eval-kb"}
	chatbot.MCPTools = []string{"invoke_rpc"}
	deps := &AgentDeps{
		Chatbot:      chatbot,
		Provider:     provider,
		RAGService:   &RAGService{},
		MCPExecutor:  &MCPToolExecutor{},
		Integrations: integrations.NewStorage(nil, nil, nil),
	}
	if err := NewSupervisorAgent(deps).Run(ctx, state); err != nil {
		return nil, err
	}
	planVal, ok := state.Get(SupervisorPlanKey)
	if !ok {
		return nil, fmt.Errorf("the supervisor stored no plan in state")
	}
	plan, ok := planVal.(*SupervisorPlan)
	if !ok || plan == nil {
		return nil, fmt.Errorf("the plan in state is not a *SupervisorPlan")
	}
	return plan, nil
}

// TestEvalRoutingCorpus_Deterministic runs both corpora with a fake provider
// that returns each case's canned plan. It is the regression guard for
// routing plumbing: the plan parser, the page-profile whitelist and the flow
// through state. Whether the prompt makes a model choose well is measured by
// the live mode below.
func TestEvalRoutingCorpus_Deterministic(t *testing.T) {
	for _, name := range evalCorpora {
		t.Run(name, func(t *testing.T) {
			corpus, chatbot := loadEvalChatbot(t, name)

			var results []eval.Result
			for _, c := range corpus.Cases {
				t.Run(c.ID, func(t *testing.T) {
					provider := newFakeProvider("eval")
					provider.QueueResponse(newSimpleResponse(c.DeterministicPlan))

					plan, err := runEvalCase(context.Background(), chatbot, provider, c)
					require.NoError(t, err, "supervisor Run failed for case %q", c.ID)

					result := eval.Score(c, plan.Route, plan.Dropped, false)
					results = append(results, result)
					if !result.Passed {
						t.Errorf("case %q [%s]: %s\n  route=%v dropped=%v", c.ID, c.Category, result.Reason, plan.Route, plan.Dropped)
					}
				})
			}

			t.Logf("\n%s", eval.SummaryReport(results))
			if passed := eval.CountPassed(results); passed != len(results) {
				t.Fatalf("%d/%d eval cases failed in %s", len(results)-passed, len(results), name)
			}
		})
	}
}

// TestEvalRoutingCorpus_Live sends every corpus to a real model and reports
// the pass rate. It is the measurement behind a prompt change: the
// deterministic test shows that a plan is applied, not that the supervisor's
// prompt makes a model choose well.
//
// Off unless FLUXBASE_EVAL_LIVE=1, because it costs money and needs a model:
//
//	FLUXBASE_EVAL_PROVIDER  openai | anthropic | ollama | azure
//	FLUXBASE_EVAL_MODEL     model name (required for ollama)
//	FLUXBASE_EVAL_API_KEY   secret (not needed for ollama)
//	FLUXBASE_EVAL_BASE_URL  optional; the endpoint for ollama and azure, a compatible API otherwise
//
// The pass rate is printed per corpus and the test passes whatever it is, so
// a run measures. FLUXBASE_EVAL_MIN_PASS, a fraction such as 0.8, turns it
// into a threshold. Run with -v to see the report. On the permissive corpus a
// miss is a wrong specialist. On the restrictive corpus a miss is also a route
// that asked for an agent the page leaves out, even though the page then
// removes it.
func TestEvalRoutingCorpus_Live(t *testing.T) {
	if os.Getenv("FLUXBASE_EVAL_LIVE") != "1" {
		t.Skip("set FLUXBASE_EVAL_LIVE=1 to run the routing eval against a real model")
	}
	provider, err := NewProvider(liveEvalProviderConfig())
	require.NoError(t, err, "building the provider from the FLUXBASE_EVAL_* settings")
	t.Cleanup(func() { _ = provider.Close() })

	minPass := 0.0
	if v := os.Getenv("FLUXBASE_EVAL_MIN_PASS"); v != "" {
		minPass, err = strconv.ParseFloat(v, 64)
		require.NoError(t, err, "FLUXBASE_EVAL_MIN_PASS must be a fraction such as 0.8")
	}

	for _, name := range evalCorpora {
		t.Run(name, func(t *testing.T) {
			corpus, chatbot := loadEvalChatbot(t, name)
			if model := os.Getenv("FLUXBASE_EVAL_MODEL"); model != "" {
				chatbot.Model = model
			}

			var results []eval.Result
			failedCalls, firstErr := 0, error(nil)
			for _, c := range corpus.Cases {
				t.Run(c.ID, func(t *testing.T) {
					// A model that answers with something the parser cannot
					// read is a miss for this case, not a reason to stop.
					plan, err := runEvalCase(context.Background(), chatbot, provider, c)
					if err != nil {
						failedCalls++
						if firstErr == nil {
							firstErr = err
						}
						results = append(results, eval.Result{Case: c, Reason: err.Error()})
						return
					}
					results = append(results, eval.Score(c, plan.Route, plan.Dropped, true))
				})
			}

			// A call that fails on every case is a configuration problem, not
			// a model that routes badly. Report it as such.
			if failedCalls == len(results) && firstErr != nil {
				t.Fatalf("%s: no case got a plan from the model; first error: %v", name, firstErr)
			}

			passed, total := eval.CountPassed(results), len(results)
			t.Logf("\n%s", eval.SummaryReport(results))
			if rate := float64(passed) / float64(total); rate < minPass {
				t.Fatalf("%s: %d/%d passed (%.0f%%), below FLUXBASE_EVAL_MIN_PASS=%.2f",
					name, passed, total, rate*100, minPass)
			}
		})
	}
}

// liveEvalProviderConfig reads the provider settings for the live eval.
func liveEvalProviderConfig() ProviderConfig {
	providerType := ProviderType(os.Getenv("FLUXBASE_EVAL_PROVIDER"))
	config := map[string]string{"api_key": os.Getenv("FLUXBASE_EVAL_API_KEY")}
	if url := os.Getenv("FLUXBASE_EVAL_BASE_URL"); url != "" {
		if providerType == ProviderTypeOllama || providerType == ProviderTypeAzure {
			config["endpoint"] = url
		} else {
			config["base_url"] = url
		}
	}
	return ProviderConfig{
		Name:   "eval",
		Type:   providerType,
		Model:  os.Getenv("FLUXBASE_EVAL_MODEL"),
		Config: config,
	}
}
