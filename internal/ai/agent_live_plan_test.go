package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/ai/integrations"
)

// TestLivePlanTurn_Paris runs the FULL supervisor pipeline — supervisor →
// parallel web + action → synthesizer → verifier — against a real model,
// with the Wayli assistant's real chatbot definition and stubbed tools. It
// exists because the reported failure ("the message proposed June 25–27, the
// trip I accepted was June 11–13") is a model-behavior failure that no
// fake-provider test can reproduce: the specialists genuinely diverge and
// the synthesizer genuinely has to be held to the proposal.
//
// Off unless FLUXBASE_EVAL_LIVE=1 — it costs real tokens:
//
//	FLUXBASE_EVAL_LIVE      1
//	FLUXBASE_EVAL_PROVIDER  openai | anthropic | ollama | azure
//	FLUXBASE_EVAL_MODEL     model name
//	FLUXBASE_EVAL_API_KEY   secret (not needed for ollama)
//	FLUXBASE_EVAL_BASE_URL  optional endpoint override
//	FLUXBASE_EVAL_CHATBOT   path to a chatbot definition; defaults to the
//	                        Wayli assistant in the sibling checkout
//	                        (../../../wayli/fluxbase/chatbots/wayli-assistant.ts)
//	FLUXBASE_EVAL_PLAN_RUNS how often to run the scenario (default 3)
//
// What the test asserts hard: the reply the client parses carries the action
// agent's proposal block — that is ensureProposalBlock's guarantee and must
// hold whatever the model does. What it reports per run: whether the PROSE
// names the same dates as the block, which is the part only a real model
// can demonstrate. Like the routing eval, the test passes either way so a
// run measures; read the -v output.
func TestLivePlanTurn_Paris(t *testing.T) {
	if os.Getenv("FLUXBASE_EVAL_LIVE") != "1" {
		t.Skip("set FLUXBASE_EVAL_LIVE=1 to run the planning turn against a real model")
	}
	provider, err := NewProvider(liveEvalProviderConfig())
	require.NoError(t, err, "building the provider from the FLUXBASE_EVAL_* settings")
	t.Cleanup(func() { _ = provider.Close() })

	chatbot := livePlanChatbot(t, provider)
	tools := &livePlanTools{}
	webSearch := httptest.NewServer(http.HandlerFunc(livePlanSearXNG))
	t.Cleanup(webSearch.Close)

	integrationStore := integrations.NewStorage(nil, nil, &integrations.EnvConfig{
		SearXNGURL: webSearch.URL,
	})

	runs := 3
	if v := os.Getenv("FLUXBASE_EVAL_PLAN_RUNS"); v != "" {
		_, err := fmt.Sscanf(v, "%d", &runs)
		require.NoError(t, err, "FLUXBASE_EVAL_PLAN_RUNS must be a number")
	}

	agree := 0
	for run := 1; run <= runs; run++ {
		t.Run(fmt.Sprintf("run%d", run), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()

			state := NewState()
			state.SetUserMessage("Plan a trip to Paris with me in Summer. " +
				"Come up with a good weekend (Fri-Sun). And create an itinerary for me.")
			state.SetPageContext("default")

			deps := &AgentDeps{
				Chatbot:      chatbot,
				Provider:     provider,
				UserID:       "eval-user",
				MCPExecutor:  tools,
				Integrations: integrationStore,
			}
			graph := NewSupervisorGraph(deps)
			require.NoError(t, graph.Run(ctx, state), "the supervisor graph must complete")

			final := state.FinalResponse()
			outputs := state.AgentOutputs()

			// Dump the turn before asserting: a missing chip, an empty
			// specialist, a surprise route — the transcript is the finding.
			if plan, ok := state.Get(SupervisorPlanKey); ok {
				supervisorPlan := plan.(*SupervisorPlan)
				t.Logf("route: %v sub_questions: %q", supervisorPlan.Route, supervisorPlan.SubQuestions)
			}
			for _, o := range outputs {
				t.Logf("--- %s agent output (%d chars) ---\n%s", o.Name, len(o.Content), o.Content)
			}
			t.Logf("--- final reply (%d chars) ---\n%s", len(final), final)
			require.NotEmpty(t, final, "the turn must produce an answer")

			chip := livePlanChip(t, outputs)
			require.NotEmpty(t, chip["start_date"], "a specialist must have proposed a trip chip")

			// The deterministic guarantee: whatever synthesis wrote, the
			// client parses the specialist's proposal out of this reply.
			guaranteed, _ := ensureProposalBlock(final, outputs)
			require.Equal(t, guaranteed, final, "the reply must carry the proposal block")

			// The model-behavior question: does the prose the user reads
			// describe the same weekend as the block? Strip fenced blocks
			// (the proposal itself) and look for the block's month and both
			// day numbers in what remains — prose spells dates as "July
			// 14–16", never as ISO, so the raw strings never match.
			prose := stripFencedBlocks(final)
			startOK := proseNamesDate(prose, chip["start_date"])
			endOK := proseNamesDate(prose, chip["end_date"])
			if startOK && endOK {
				agree++
			}
			t.Logf("run %d: chip proposes %s..%s; prose names start=%v end=%v\n--- reply ---\n%s",
				run, chip["start_date"], chip["end_date"], startOK, endOK, final)
		})
	}

	t.Logf("prose agreed with the proposal in %d/%d runs", agree, runs)
}

// livePlanChatbot loads the real Wayli assistant definition so the turn runs
// against the prompts that production uses, with two harness deviations:
// the model is overridden (FLUXBASE_EVAL_MODEL), and confirm-actions is off
// — nothing in the harness executes a write, so there is nothing to
// confirm, and a nil Confirmer must not be reached.
func livePlanChatbot(t *testing.T, provider Provider) *Chatbot {
	t.Helper()

	path := os.Getenv("FLUXBASE_EVAL_CHATBOT")
	if path == "" {
		path = filepath.Join("..", "..", "..", "wayli", "fluxbase", "chatbots", "wayli-assistant.ts")
	}
	code, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("chatbot definition not available at %s (set FLUXBASE_EVAL_CHATBOT): %v", path, err)
	}
	chatbot, err := NewLoader("").ParseChatbotFromCode(string(code), "wayli")
	require.NoError(t, err, "parsing the chatbot definition")

	if model := os.Getenv("FLUXBASE_EVAL_MODEL"); model != "" {
		chatbot.Model = model
	}
	chatbot.ConfirmActions = false
	chatbot.ID = "eval-wayli-assistant"
	chatbot.Name = "wayli-assistant"
	_ = provider
	return chatbot
}

// livePlanTools stubs the MCP tools the definition enables. Nothing here
// writes: a trip is proposed through a chip in the answer, not applied.
type livePlanTools struct{}

func (f *livePlanTools) GetAvailableTools(chatbot *Chatbot) []ToolDefinition {
	parameterObject := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}
	return []ToolDefinition{
		{
			Name:        "execute_sql",
			Description: "Run a read-only SQL query (stub: returns no rows in the harness).",
			Parameters:  parameterObject(map[string]any{"query": map[string]any{"type": "string"}}),
		},
		{
			Name:        "invoke_rpc",
			Description: "Invoke an RPC procedure (stub).",
			Parameters:  parameterObject(map[string]any{"name": map[string]any{"type": "string"}, "params": map[string]any{"type": "object"}}),
		},
		{
			Name:        "invoke_function",
			Description: "Invoke an edge function, e.g. discover-places to find places by name.",
			Parameters:  parameterObject(map[string]any{"name": map[string]any{"type": "string"}, "body": map[string]any{"type": "object"}}),
		},
	}
}

func (f *livePlanTools) ExecuteTool(
	ctx context.Context, toolName string, args map[string]any, chatCtx *ChatContext, chatbot *Chatbot,
) (*ExecuteToolResult, error) {
	switch toolName {
	case "invoke_function":
		// discover-places: canned results in the shape the real function
		// returns, centred on Paris so the scenario resembles production.
		places := map[string]any{
			"count": 4,
			"places": []map[string]any{
				{"name": "Eiffel Tower", "layer": "address", "city": "Paris", "country": "France", "latitude": 48.8584, "longitude": 2.2945},
				{"name": "Louvre Museum", "layer": "address", "city": "Paris", "country": "France", "latitude": 48.8606, "longitude": 2.3376},
				{"name": "Sacré-Cœur", "layer": "address", "city": "Paris", "country": "France", "latitude": 48.8867, "longitude": 2.3431},
				{"name": "Le Marais", "layer": "locality", "city": "Paris", "country": "France", "latitude": 48.8575, "longitude": 2.3622},
			},
		}
		out, _ := json.Marshal(places)
		return &ExecuteToolResult{Content: string(out)}, nil
	case "invoke_rpc":
		out, _ := json.Marshal(map[string]any{"ok": true, "note": "stub: nothing applied"})
		return &ExecuteToolResult{Content: string(out)}, nil
	default:
		return &ExecuteToolResult{Content: `{"rows": []}`}, nil
	}
}

// CallIsReadOnly claims every tool is read-only: the harness must not end up
// in the confirm-actions flow, and a write attempt would be a model fault
// worth seeing in the transcript, not something to gate.
func (f *livePlanTools) CallIsReadOnly(
	ctx context.Context, toolName string, args map[string]any, chatCtx *ChatContext, chatbot *Chatbot,
) bool {
	return true
}

// livePlanSearXNG is a SearXNG instance for the harness: the web agent's
// searches always return the same handful of Paris results, including the
// June events the real search surfaced.
func livePlanSearXNG(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"results": []map[string]any{
			{
				"title":   "Fête de la Musique — June 21, citywide",
				"url":     "https://www.paris.fr/pages/fete-de-la-musique",
				"content": "Paris celebrates the Fête de la Musique every 21 June with free concerts across the city.",
				"score":   8.1,
			},
			{
				"title":   "Eiffel Tower — rates and opening times",
				"url":     "https://www.toureiffel.paris/en/rates-opening-times",
				"content": "Open every day 9:00–23:45 in summer; book online ahead of your visit.",
				"score":   7.4,
			},
			{
				"title":   "Louvre — visiting hours",
				"url":     "https://www.louvre.fr/en/visit",
				"content": "Open 9:00–18:00, closed Tuesdays; late opening Wednesdays and Fridays until 21:00.",
				"score":   7.0,
			},
		},
	})
}

// livePlanChip finds the trip-create proposal among the specialists'
// outputs and returns its dates. Any specialist can propose: the chatbot's
// rule 14 (proactive trip chips) reaches every one of them through the
// domain prompt, and which one puts up the block varies by model and route.
func livePlanChip(t *testing.T, outputs []AgentOutput) map[string]string {
	t.Helper()
	for _, o := range outputs {
		for _, m := range fencedJSONBlock.FindAllStringSubmatch(o.Content, -1) {
			var probe struct {
				Target    string          `json:"target"`
				Action    string          `json:"action"`
				StartDate string          `json:"start_date"`
				EndDate   string          `json:"end_date"`
				Raw       json.RawMessage `json:"-"`
			}
			if err := json.Unmarshal([]byte(m[1]), &probe); err != nil {
				continue
			}
			if probe.Target == "trip" && probe.Action == "create" {
				return map[string]string{
					"start_date": probe.StartDate,
					"end_date":   probe.EndDate,
				}
			}
		}
	}
	return map[string]string{}
}

// stripFencedBlocks removes fenced blocks so a date check runs against the
// prose alone.
func stripFencedBlocks(content string) string {
	return regexp.MustCompile("(?s)```.*?```").ReplaceAllString(content, "")
}

// proseNamesDate reports whether the prose spells a YYYY-MM-DD date the way
// prose does: its month name and its day number, in any arrangement ("July
// 14", "14 July", "July 14th"). Numbers are matched whole-word so "16" does
// not ride along inside other figures.
func proseNamesDate(prose, iso string) bool {
	parsed, err := time.Parse("2006-01-02", iso)
	if err != nil {
		return strings.Contains(prose, iso)
	}
	day := regexp.MustCompile(`\b` + regexp.QuoteMeta(parsed.Format("2")) + `(th|st|nd|rd)?\b`)
	return strings.Contains(strings.ToLower(prose), strings.ToLower(parsed.Format("January"))) &&
		day.MatchString(prose)
}
