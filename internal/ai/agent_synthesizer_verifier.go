package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/rs/zerolog/log"
)

// SynthesizerAgent merges outputs from multiple specialist agents into one
// coherent answer in the user's detected language. Skipped when only one
// agent ran (the single agent's output is the final answer).
type SynthesizerAgent struct {
	deps *AgentDeps
}

// NewSynthesizerAgent constructs a SynthesizerAgent bound to the given deps.
func NewSynthesizerAgent(deps *AgentDeps) *SynthesizerAgent {
	return &SynthesizerAgent{deps: deps}
}

// Name implements Node.
func (a *SynthesizerAgent) Name() string { return "synthesizer" }

// Run merges specialist outputs into one final answer.
func (a *SynthesizerAgent) Run(ctx context.Context, state *State) error {
	chatbot := a.deps.Chatbot
	provider := a.deps.Provider
	if provider == nil {
		return fmt.Errorf("synthesizer: no provider")
	}

	outputs := state.AgentOutputs()
	if len(outputs) == 0 {
		// Nothing to synthesize — final response stays whatever was last set
		return nil
	}
	if len(outputs) == 1 {
		// Single agent → its output IS the final response. Skip synthesis.
		state.SetFinalResponse(outputs[0].Content)
		return nil
	}

	if a.deps.Sender != nil {
		a.deps.Sender.SendAgentTransition(ctx, a.deps.ConversationID, AgentTransition{To: "synthesizer"})
	}

	systemPrompt := BuildSynthesizerPrompt(chatbot)
	dynamicContext := fmt.Sprintf("Current date and time: %s\n", currentTimeForPrompt())
	if lang := state.UserLanguage(); lang != "" {
		dynamicContext += fmt.Sprintf("\nUser's detected language: %s\n", lang)
		dynamicContext += "Write the synthesized answer in this language.\n"
	}

	// Build the user message: original question + each agent's output
	var userMsg strings.Builder
	fmt.Fprintf(&userMsg, "Original user question:\n%s\n\n", state.UserMessage())
	userMsg.WriteString("Specialist agent outputs:\n\n")
	for _, o := range outputs {
		fmt.Fprintf(&userMsg, "## %s agent\n%s\n\n", o.Name, o.Content)
	}
	userMsg.WriteString("Synthesize the above into a single coherent answer.")

	messages := []Message{
		{Role: RoleSystem, Content: systemPrompt},
		{Role: RoleSystem, Content: dynamicContext},
		{Role: RoleUser, Content: userMsg.String()},
	}

	model := chatbot.Model
	if override, ok := chatbot.SupervisorAgentModels["synthesizer"]; ok && override != "" {
		model = override
	}

	maxTokens, temperature := resolveGenerationParams(chatbot, provider)

	content, truncated, err := generateFinalAnswer(ctx, a.deps, state, model, maxTokens, temperature, messages, streamFinalAnswer(state, chatbot))
	if err != nil {
		return fmt.Errorf("synthesizer: %w", err)
	}
	state.SetFinalTruncated(truncated)
	state.SetFinalResponse(content)
	return nil
}

// VerifierAgent checks the final answer against (1) the user's language
// and (2) tool-result grounding. Runs only on the investigative path.
// One retry cap — verifier never blocks the response permanently.
type VerifierAgent struct {
	deps *AgentDeps
}

// NewVerifierAgent constructs a VerifierAgent bound to the given deps.
func NewVerifierAgent(deps *AgentDeps) *VerifierAgent {
	return &VerifierAgent{deps: deps}
}

// Name implements Node.
func (a *VerifierAgent) Name() string { return "verifier" }

// Run performs the verification checks. Stores the report in state but
// does NOT mutate the final response directly — the caller (supervisor
// graph) decides whether to retry based on the report.
func (a *VerifierAgent) Run(ctx context.Context, state *State) error {
	report := &VerifyReport{}

	userMsg := state.UserMessage()
	response := state.FinalResponse()

	chatbot := a.deps.Chatbot

	// Determine the expected language: prefer the chatbot's configured
	// ResponseLanguage when set, else fall back to the supervisor's
	// detected language from state.
	expectedLanguage := state.UserLanguage()
	if chatbot != nil && chatbot.ResponseLanguage != "" && chatbot.ResponseLanguage != "auto" {
		expectedLanguage = chatbot.ResponseLanguage
	}

	// Always: rule-based language script check
	report.LanguageOK = checkLanguageScriptMatch(userMsg, response)

	// Conditional LLM language check: run when (a) the script check was
	// ambiguous (Latin family — can't distinguish English/German/French
	// etc. by script alone), AND (b) we have a concrete expected language
	// to check against. This catches the regression where the supervisor
	// mis-detects language on a Latin-script conversation. Skipped for
	// non-Latin scripts (CJK, Arabic, etc.) where the script check is
	// already conclusive.
	if report.LanguageOK && a.deps.Provider != nil && expectedLanguage != "" {
		if needsLLMLanguageCheck(userMsg, response, expectedLanguage) {
			if a.deps.Sender != nil {
				a.deps.Sender.SendAgentTransition(ctx, a.deps.ConversationID, AgentTransition{To: "verifier"})
			}
			ok, err := a.languageCheck(ctx, response, expectedLanguage)
			if err == nil {
				report.LanguageOK = ok
			}
		}
	}

	// Conditional LLM grounding check
	plan, _ := state.Get(SupervisorPlanKey)
	supervisorPlan, _ := plan.(*SupervisorPlan)
	toolResults := state.ToolResults()

	if supervisorPlan != nil && supervisorPlan.IsInvestigative && report.LanguageOK && len(toolResults) > 0 && a.deps.Provider != nil {
		if a.deps.Sender != nil {
			a.deps.Sender.SendAgentTransition(ctx, a.deps.ConversationID, AgentTransition{To: "verifier"})
		}
		llmReport, err := a.groundingCheck(ctx, userMsg, response, toolResults, supervisorPlan)
		if err == nil && llmReport != nil {
			report.GroundingOK = llmReport.OK
			report.Issues = append(report.Issues, llmReport.Issues...)
		}
	} else {
		report.GroundingOK = true
	}

	state.Set(VerifyReportKey, report)
	return nil
}

// Repair rewrites a verified answer that failed. One pass: the model gets
// the question, the answer, what the verifier found wrong and the tool
// results, and its rewrite streams to the client — the answer is final at
// this point, so there is nothing left to wait for. On a repair that fails,
// the original answer stands and the verdict on done says what did not
// check out.
func (a *VerifierAgent) Repair(ctx context.Context, state *State, report *VerifyReport) {
	chatbot := a.deps.Chatbot
	if a.deps.Provider == nil || chatbot == nil {
		return
	}
	if a.deps.Sender != nil {
		a.deps.Sender.SendAgentTransition(ctx, a.deps.ConversationID, AgentTransition{To: "verifier", Reason: "repair"})
	}

	var issues strings.Builder
	for _, issue := range report.Issues {
		issues.WriteString("- ")
		issues.WriteString(issue)
		issues.WriteString("\n")
	}
	if !report.LanguageOK {
		fmt.Fprintf(&issues, "- The answer was not written in the user's language (%s). Rewrite it in that language.\n", state.UserLanguage())
	}

	var toolDump strings.Builder
	for i, r := range state.ToolResults() {
		fmt.Fprintf(&toolDump, "### Query %d\nSQL: %s\nSummary: %s\nRows returned: %d\n", i+1, r.Query, r.Summary, r.RowCount)
		if len(r.Data) > 0 {
			sample := r.Data
			if len(sample) > 3 {
				sample = sample[:3]
			}
			sampleJSON, _ := json.Marshal(sample)
			fmt.Fprintf(&toolDump, "Sample rows: %s\n", string(sampleJSON))
		}
	}

	messages := []Message{
		{Role: RoleSystem, Content: repairSystemPrompt},
		{
			Role: RoleUser, Content: fmt.Sprintf(
				"User question:\n%s\n\nAnswer to correct:\n%s\n\nVerification findings:\n%s\nTool results you must stay grounded in:\n%s\nWrite the corrected answer.",
				state.UserMessage(), state.FinalResponse(), issues.String(), toolDump.String()),
		},
	}

	model := chatbot.Model
	if override, ok := chatbot.SupervisorAgentModels["verifier"]; ok && override != "" {
		model = override
	}
	maxTokens, temperature := resolveGenerationParams(chatbot, a.deps.Provider)

	// The repair is the last word of the turn: it streams regardless of the
	// investigative gate, because verification is done.
	repaired, truncated, err := generateFinalAnswer(ctx, a.deps, state, model, maxTokens, temperature, messages, true)
	if err != nil {
		log.Warn().Err(err).
			Str("conversation_id", a.deps.ConversationID).
			Msg("Verifier repair pass failed; keeping the original answer")
		return
	}
	if strings.TrimSpace(repaired) == "" {
		return
	}
	report.Repaired = true
	state.SetFinalTruncated(truncated)
	state.SetFinalResponse(repaired)
}

// repairSystemPrompt is the static prompt of the repair pass.
const repairSystemPrompt = `You are correcting an answer that a verification pass found faulty.

You receive the user's question, the flawed answer, what the verification
found, and the tool results from the investigation.

Rules:
1. Fix every listed finding. Do not introduce new facts that are not in the tool results.
2. Keep the answer in the user's language.
3. Keep the answer's structure and tone; change only what the findings require. Keep any fenced JSON block in the answer unchanged — the client parses it as the proposal, and a rewritten block is a different proposal.
4. If the tool results do not support part of the answer, drop that part and say what the data shows.
5. Output only the corrected answer, no commentary.`

// VerifyReport is the verifier's output, stored in state for the supervisor
// graph to act on.
type VerifyReport struct {
	LanguageOK  bool
	GroundingOK bool
	Issues      []string
	// Repaired is true when a failed verdict led to a repair pass whose
	// answer replaced the original.
	Repaired bool
}

// Summary is the client-facing view of the report, carried on the done
// event for investigative turns.
func (r *VerifyReport) Summary() *VerifySummary {
	if r == nil {
		return nil
	}
	return &VerifySummary{
		LanguageOK:  r.LanguageOK,
		GroundingOK: r.GroundingOK,
		Issues:      r.Issues,
		Repaired:    r.Repaired,
	}
}

// VerifySummary is the done event's view of the verifier's verdict.
type VerifySummary struct {
	LanguageOK  bool     `json:"language_ok"`
	GroundingOK bool     `json:"grounding_ok"`
	Issues      []string `json:"issues,omitempty"`
	Repaired    bool     `json:"repaired,omitempty"`
}

// VerifyReportKey is the state key for the verifier's report.
const VerifyReportKey = "verify_report"

// needsLLMLanguageCheck decides whether the cheap Unicode-script check
// was conclusive enough or whether we need a real LLM call to verify
// language. Returns true only when:
//   - Both user message and response are Latin-script (script check is
//     ambiguous among English / German / French / Spanish / etc.).
//   - We have a concrete expected language to verify against.
//   - The response is long enough to give the LLM something to classify.
//
// For CJK, Arabic, Hebrew, etc. the script alone is conclusive — no LLM
// call needed. For very short messages (< 20 chars), we also skip: too
// little signal to make the LLM call worthwhile.
func needsLLMLanguageCheck(userMsg, response, expectedLanguage string) bool {
	if expectedLanguage == "" {
		return false
	}
	userScript := dominantScript(userMsg)
	respScript := dominantScript(response)
	if userScript != "latin" || respScript != "latin" {
		return false
	}
	if len(response) < 20 {
		return false
	}
	// Many languages share Latin script — they all need LLM disambiguation.
	return true
}

// languageCheck runs a single cheap LLM call asking "is this text in <lang>?".
// Returns true when the response is in the expected language, false otherwise.
// On parse failure, returns true (don't fail the response on a verifier bug).
func (a *VerifierAgent) languageCheck(ctx context.Context, response, expectedLanguage string) (bool, error) {
	chatbot := a.deps.Chatbot
	provider := a.deps.Provider

	prompt := fmt.Sprintf(
		`Is the following text written in %s? Reply with a JSON object: {"yes": true} or {"yes": false}.

Text:
%s`, expectedLanguage, response,
	)

	messages := []Message{
		{Role: RoleSystem, Content: "You are a language classifier. Reply with JSON only, no prose."},
		{Role: RoleUser, Content: prompt},
	}

	model := chatbot.Model
	if override, ok := chatbot.SupervisorAgentModels["verifier"]; ok && override != "" {
		model = override
	}

	req := &ChatRequest{
		Messages:    messages,
		Model:       model,
		MaxTokens:   30,
		Temperature: 0,
		Stream:      false,
	}

	resp, err := provider.Chat(ctx, req)
	if err != nil {
		return true, err
	}
	if resp == nil || len(resp.Choices) == 0 {
		return true, fmt.Errorf("empty verifier response")
	}
	if resp.Usage != nil {
		s := getStateFromContext(ctx)
		if s != nil {
			s.AddUsage(*resp.Usage)
		}
	}

	content := resp.Choices[0].Message.Content
	cleaned := extractJSONObjectFromString(content)
	if cleaned == "" {
		return true, nil
	}
	var verdict struct {
		Yes bool `json:"yes"`
	}
	if err := json.Unmarshal([]byte(cleaned), &verdict); err != nil {
		return true, nil
	}
	return verdict.Yes, nil
}

// groundingCheck runs the LLM grounding check and returns its verdict.
func (a *VerifierAgent) groundingCheck(ctx context.Context, userMsg, response string, toolResults []QueryResult, plan *SupervisorPlan) (*verifierLLMReport, error) {
	chatbot := a.deps.Chatbot
	provider := a.deps.Provider

	systemPrompt := BuildVerifierPrompt()

	// Format tool results compactly for the verifier
	var toolDump strings.Builder
	for i, r := range toolResults {
		fmt.Fprintf(&toolDump, "### Query %d\nSQL: %s\nSummary: %s\nRows returned: %d\n", i+1, r.Query, r.Summary, r.RowCount)
		if len(r.Data) > 0 {
			sample := r.Data
			if len(sample) > 3 {
				sample = sample[:3]
			}
			sampleJSON, _ := json.Marshal(sample)
			fmt.Fprintf(&toolDump, "Sample rows: %s\n\n", string(sampleJSON))
		} else {
			toolDump.WriteString("\n")
		}
	}

	userContent := fmt.Sprintf(
		"User question:\n%s\n\nAnswer to verify:\n%s\n\nTool results:\n%s",
		userMsg, response, toolDump.String(),
	)

	messages := []Message{
		{Role: RoleSystem, Content: systemPrompt},
		{Role: RoleUser, Content: userContent},
	}

	model := chatbot.Model
	if override, ok := chatbot.SupervisorAgentModels["verifier"]; ok && override != "" {
		model = override
	}

	req := &ChatRequest{
		Messages:    messages,
		Model:       model,
		MaxTokens:   300,
		Temperature: 0,
		Stream:      false,
	}

	resp, err := provider.Chat(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp == nil || len(resp.Choices) == 0 {
		return nil, fmt.Errorf("empty verifier response")
	}
	if resp.Usage != nil {
		s := getStateFromContext(ctx)
		if s != nil {
			s.AddUsage(*resp.Usage)
		}
	}

	content := resp.Choices[0].Message.Content
	cleaned := extractJSONObjectFromString(content)
	if cleaned == "" {
		// ponytail: if LLM didn't return JSON, assume grounding OK
		// (don't fail the response on a verifier formatting bug)
		return &verifierLLMReport{OK: true}, nil
	}
	var out verifierLLMReport
	if err := json.Unmarshal([]byte(cleaned), &out); err != nil {
		return &verifierLLMReport{OK: true}, nil
	}
	return &out, nil
}

type verifierLLMReport struct {
	OK     bool     `json:"ok"`
	Issues []string `json:"issues"`
}

// checkLanguageScriptMatch returns true if userMsg and response are written
// in the same dominant Unicode script. Catches the common failure mode
// where the model replies in English to a non-English question.
//
// Heuristic, not a hard guarantee — mixed-script messages (e.g., a German
// message with English brand names) are matched permissively.
func checkLanguageScriptMatch(userMsg, response string) bool {
	userScript := dominantScript(userMsg)
	respScript := dominantScript(response)

	// If either is empty/mixed, treat as a match (be permissive)
	if userScript == "" || respScript == "" || userScript == "mixed" || respScript == "mixed" {
		return true
	}
	return userScript == respScript
}

// dominantScript returns the dominant Unicode script of s by counting
// letters in each script. Returns "mixed" if no script has >60% of letters,
// "" if there are no letters at all.
func dominantScript(s string) string {
	counts := map[string]int{}
	total := 0
	for _, r := range s {
		if !unicode.IsLetter(r) {
			continue
		}
		total++
		for name, table := range scriptTables {
			if table(r) {
				counts[name]++
				break
			}
		}
	}
	if total == 0 {
		return ""
	}
	var dominant string
	max := 0
	for name, c := range counts {
		if c > max {
			max = c
			dominant = name
		}
	}
	if max*100/total < 60 {
		return "mixed"
	}
	return dominant
}

// scriptTables is the per-script classifier set. Order matters: more
// specific checks first (e.g., Hiragana before "any Han").
var scriptTables = map[string]func(rune) bool{
	"latin":      func(r rune) bool { return unicode.In(r, unicode.Latin) },
	"cyrillic":   func(r rune) bool { return unicode.In(r, unicode.Cyrillic) },
	"greek":      func(r rune) bool { return unicode.In(r, unicode.Greek) },
	"arabic":     func(r rune) bool { return unicode.In(r, unicode.Arabic) },
	"hebrew":     func(r rune) bool { return unicode.In(r, unicode.Hebrew) },
	"han":        func(r rune) bool { return unicode.In(r, unicode.Han) },
	"hiragana":   func(r rune) bool { return unicode.In(r, unicode.Hiragana) },
	"katakana":   func(r rune) bool { return unicode.In(r, unicode.Katakana) },
	"hangul":     func(r rune) bool { return unicode.In(r, unicode.Hangul) },
	"devanagari": func(r rune) bool { return unicode.In(r, unicode.Devanagari) },
	"thai":       func(r rune) bool { return unicode.In(r, unicode.Thai) },
}

// getStateFromContext pulls the state back out of context for usage
// accumulation in nested helper functions. Returns nil if not present.
// ponytail: thread-through-context saves us threading *State through every
// helper signature. If usage accounting gets complex, upgrade to explicit
// parameter.
func getStateFromContext(ctx context.Context) *State {
	if s, ok := ctx.Value(stateContextKey{}).(*State); ok {
		return s
	}
	return nil
}

// stateContextKey is the context key type for *State values.
type stateContextKey struct{}

// ContextWithState returns ctx with state attached for downstream helpers.
func ContextWithState(ctx context.Context, state *State) context.Context {
	return context.WithValue(ctx, stateContextKey{}, state)
}
