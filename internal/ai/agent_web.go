package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/rs/zerolog/log"

	"github.com/nimbleflux/fluxbase/internal/ai/integrations"
)

// WebAgent is the specialist that answers current-info / lookup questions
// via web search. Routes through the integrations storage to resolve the
// configured search provider at turn start, then runs an internal
// tool-calling loop with two tools: web_search and fetch_url.
//
// Opt-in: only runs when (a) the chatbot has @fluxbase:web-search enabled
// and (b) a default web_search integration exists at the tenant/instance
// level. If either is missing, the supervisor silently excludes "web"
// from the route whitelist.
type WebAgent struct {
	deps *AgentDeps
	// fetchPage reads a page the model asked for, for providers that do
	// not read pages themselves. Production uses the public-only fetcher;
	// tests point it at a local server.
	fetchPage func(ctx context.Context, pageURL string) (string, error)
}

// Per-turn ceilings for the Web Agent. @fluxbase:max-iterations is shared
// with the SQL and action agents and is often set generously for long
// investigations, but every search provider call is a paid or rate-limited
// one, so the Web Agent keeps its own bound. Model iterations and provider
// calls are counted separately because one model response can request
// several tool calls.
const (
	webAgentMaxIterations = 6
	webAgentMaxCalls      = 8
)

// webCallBudget caps the search provider calls one turn may make.
type webCallBudget struct{ remaining int }

// spend reports whether a provider call may proceed, and counts it if so.
func (b *webCallBudget) spend() bool {
	if b == nil || b.remaining <= 0 {
		return false
	}
	b.remaining--
	return true
}

// webBackend is what the resolved default integration can do: search, and
// read a page. Which pair a turn gets follows from the integration's
// provider.
type webBackend struct {
	provider integrations.ProviderName
	searcher interface {
		Search(ctx context.Context, opts integrations.SearchOptions) (*integrations.SearchResult, error)
	}
	fetchPage func(ctx context.Context, pageURL string) (string, error)
}

// newWebBackend builds the backend for an integration, or says what its
// configuration is missing.
func newWebBackend(integration *integrations.Integration, fetchPage func(ctx context.Context, pageURL string) (string, error)) (*webBackend, error) {
	switch integration.Provider {
	case integrations.ProviderTavily:
		apiKey := integration.Config["api_key"]
		if apiKey == "" {
			log.Warn().
				Str("integration", integration.Name).
				Msg("Web agent routed but the resolved integration has an empty api_key. " +
					"Re-enter the Tavily API key in the admin UI (AI → Integrations).")
			return nil, fmt.Errorf("web agent: integration %q has empty api_key", integration.Name)
		}
		client := integrations.NewTavilyClient(apiKey, integration.Config["base_url"], nil)
		return &webBackend{
			provider: integrations.ProviderTavily,
			searcher: client,
			fetchPage: func(ctx context.Context, pageURL string) (string, error) {
				return extractPage(ctx, client, pageURL)
			},
		}, nil
	case integrations.ProviderSearXNG:
		// The instance searches; it does not read pages, so fetch_url is
		// served by the public-only page fetcher.
		client := integrations.NewSearXNGClient(integration.Config["base_url"], integration.Config["language"], nil)
		if err := client.Validate(); err != nil {
			return nil, fmt.Errorf("web agent: integration %q: %w", integration.Name, err)
		}
		return &webBackend{
			provider:  integrations.ProviderSearXNG,
			searcher:  client,
			fetchPage: fetchPage,
		}, nil
	default:
		return nil, fmt.Errorf("web agent: provider %q is not implemented", integration.Provider)
	}
}

// NewWebAgent constructs a WebAgent bound to the given deps.
func NewWebAgent(deps *AgentDeps) *WebAgent {
	return &WebAgent{deps: deps, fetchPage: fetchPublicPage}
}

// Name implements Node.
func (a *WebAgent) Name() string { return "web" }

// Run executes the web agent's search-then-answer loop.
//
// Resolution flow:
//  1. Resolve default web_search integration from deps.Integrations
//  2. Build the provider's backend from the integration's config
//  3. Build messages with focused web-research prompt
//  4. Internal tool loop bounded by chatbot.MaxToolIterations:
//     - LLM call (non-streaming) → may emit reasoning + tool_call
//     - For each tool_call: execute via the provider, return short summary
//     - When LLM emits no tool_call: that's the final answer
//  5. Stream final answer through Sender.SendContent
//  6. Append to state.AgentOutputs + state.FinalResponse
func (a *WebAgent) Run(ctx context.Context, state *State) error {
	chatbot := a.deps.Chatbot
	provider := a.deps.Provider
	if provider == nil {
		return fmt.Errorf("web agent: no provider")
	}
	if a.deps.Integrations == nil {
		log.Warn().
			Str("chatbot", chatbot.Name).
			Str("conversation_id", a.deps.ConversationID).
			Msg("Web agent routed but no integrations storage configured — web search is effectively disabled. " +
				"Configure a web search integration via the admin UI (AI → Integrations), " +
				"FLUXBASE_AI_TAVILY_API_KEY or FLUXBASE_AI_SEARXNG_URL. " +
				"Falling back to ReAct loop (no web tool).")
		return fmt.Errorf("web agent: no integrations storage configured")
	}

	// Resolve default web_search integration. Returns (nil, nil) when
	// none configured — caller (supervisor) shouldn't have routed to us.
	integration, err := a.deps.Integrations.GetDefaultIntegration(ctx, integrations.IntegrationTypeWebSearch)
	if err != nil {
		return fmt.Errorf("web agent: resolve integration: %w", err)
	}
	if integration == nil {
		log.Warn().
			Str("chatbot", chatbot.Name).
			Str("conversation_id", a.deps.ConversationID).
			Msg("Web agent routed but no web_search integration resolves. " +
				"Configure one in the admin UI (AI → Integrations), or via " +
				"FLUXBASE_AI_TAVILY_API_KEY or FLUXBASE_AI_SEARXNG_URL. " +
				"Falling back to ReAct loop (no web tool); current-info questions cannot be answered.")
		return fmt.Errorf("web agent: no web_search integration configured")
	}

	backend, err := newWebBackend(integration, a.fetchPage)
	if err != nil {
		log.Warn().
			Str("chatbot", chatbot.Name).
			Str("integration", integration.Name).
			Str("provider", string(integration.Provider)).
			Str("conversation_id", a.deps.ConversationID).
			Msg("Web agent routed but its search integration is not usable. " +
				"Falling back to ReAct loop (no web tool).")
		return err
	}

	if a.deps.Sender != nil {
		a.deps.Sender.SendAgentTransition(ctx, a.deps.ConversationID, AgentTransition{To: "web"})
	}

	// Build messages
	systemPrompt := BuildWebAgentPrompt(chatbot)
	dynamicContext := BuildDynamicContextForAgent(chatbot, a.deps.UserID, "web", a.deps.PageProfile)
	if lang := state.UserLanguage(); lang != "" {
		dynamicContext += fmt.Sprintf("\nUser's language: %s\n", lang)
	}
	if len(chatbot.WebSearchDomains) > 0 {
		dynamicContext += fmt.Sprintf("\nRestrict web search to these domains: %s\n",
			strings.Join(chatbot.WebSearchDomains, ", "))
	}

	userMsg := specialistUserMessage(state, "web")
	messages := SpecialistSystemMessages(chatbot, systemPrompt, dynamicContext)
	// Wider history window than the default 4: web-search follow-ups often
	// depend on trip/city context established in earlier turns ("plan my Berlin
	// trip" → "what's on there this weekend?"). 10 messages keeps ~3-5 turns
	// of context without bloating the prompt.
	messages = append(messages, historyWindow(state.ConversationHistory())...)
	messages = append(messages, Message{Role: RoleUser, Content: userMsg})

	tools := []Tool{WebSearchTool, FetchURLTool}

	maxIters := chatbot.MaxToolIterations
	if maxIters <= 0 {
		maxIters = 5
	}
	maxIters = min(maxIters, webAgentMaxIterations)
	budget := &webCallBudget{remaining: webAgentMaxCalls}

	model := chatbot.Model
	if override, ok := chatbot.SupervisorAgentModels["web"]; ok && override != "" {
		model = override
	}

	maxTokens, temperature := resolveGenerationParams(chatbot, provider)
	var finalContent string
	for iter := 0; iter < maxIters; iter++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		req := &ChatRequest{
			Messages:    messages,
			Model:       model,
			MaxTokens:   maxTokens,
			Temperature: temperature,
			Tools:       tools,
			Stream:      false,
		}

		resp, err := provider.Chat(ctx, req)
		if err != nil {
			return fmt.Errorf("web agent: provider call failed: %w", err)
		}
		if resp == nil || len(resp.Choices) == 0 {
			return fmt.Errorf("web agent: empty provider response")
		}
		if resp.Usage != nil {
			state.AddUsage(*resp.Usage)
		}

		msg := resp.Choices[0].Message

		// Emit pre-tool reasoning as a thought-process chunk.
		if msg.Content != "" && a.deps.Sender != nil {
			a.deps.Sender.SendAgentThought(ctx, a.deps.ConversationID, AgentThought{
				Agent: "web",
				Kind:  "reasoning",
				Delta: msg.Content,
			})
		}

		if len(msg.ToolCalls) == 0 {
			finalContent = msg.Content
			break
		}

		messages = append(messages, msg)
		for _, tc := range msg.ToolCalls {
			// Emit tool_call thought before executing.
			if a.deps.Sender != nil {
				a.deps.Sender.SendAgentThought(ctx, a.deps.ConversationID, AgentThought{
					Agent:    "web",
					Kind:     "tool_call",
					ToolName: tc.Function.Name,
					ToolArgs: json.RawMessage(tc.Function.Arguments),
				})
			}
			resultStr := a.executeTool(ctx, tc, backend, chatbot, integration, budget)
			// Short tool_result summary in the thought stream.
			if a.deps.Sender != nil {
				summary := resultStr
				if len(summary) > 200 {
					summary = summary[:200] + "..."
				}
				a.deps.Sender.SendAgentThought(ctx, a.deps.ConversationID, AgentThought{
					Agent: "web",
					Kind:  "tool_result",
					Delta: summary,
				})
			}
			messages = append(messages, Message{
				Role:       RoleTool,
				Content:    resultStr,
				ToolCallID: tc.ID,
				Name:       tc.Function.Name,
			})
		}
	}

	if finalContent == "" {
		finalContent = "I wasn't able to find current information on that. Please try rephrasing or check back later."
	}

	state.AppendAgentOutput("web", finalContent)
	state.SetFinalResponse(finalContent)
	return nil
}

// executeTool dispatches one tool call to the integration's provider.
func (a *WebAgent) executeTool(ctx context.Context, tc ToolCall, backend *webBackend, chatbot *Chatbot, integration *integrations.Integration, budget *webCallBudget) string {
	switch tc.Function.Name {
	case "web_search":
		return a.executeWebSearch(ctx, tc, backend, chatbot, integration, budget)
	case "fetch_url":
		return a.executeFetchURL(ctx, tc, backend, budget)
	default:
		return fmt.Sprintf("Error: unknown tool %q", tc.Function.Name)
	}
}

// webBudgetExhaustedMessage is the tool result that tells the model to stop
// searching and answer. It is returned in place of a provider call once the
// turn's budget is spent.
const webBudgetExhaustedMessage = "This turn's web search budget is used up. Do not call web_search or fetch_url again. " +
	"Answer from the results you already have, and say so plainly if they are not enough."

// auditBudgetExhausted records that a tool call was refused because the
// turn's provider-call budget was spent, so "why did it stop searching" is
// answerable from ai.tool_audit_log.
func (a *WebAgent) auditBudgetExhausted(ctx context.Context, tc ToolCall) {
	entry := a.auditEntry(tc)
	entry.Success = boolPtr(false)
	entry.ErrorMessage = strPtr("refused: per-turn web search budget exhausted")
	a.deps.ToolAuditLogger.Log(ctx, entry)
}

// auditEntry starts the audit record for one tool call, attributed to the
// turn's chatbot and user when they are known, so a row can be traced back
// to the account that caused it. The conversation id is left out on purpose:
// its column has a foreign key, and the conversation is not a stored row for
// chatbots that don't persist conversations.
func (a *WebAgent) auditEntry(tc ToolCall) *ToolAuditEntry {
	entry := &ToolAuditEntry{
		ToolName:  tc.Function.Name,
		ToolType:  "web",
		Agent:     "web",
		Arguments: []byte(tc.Function.Arguments),
	}
	if chatbot := a.deps.Chatbot; chatbot != nil && chatbot.ID != "" {
		entry.ChatbotID = strPtr(chatbot.ID)
	}
	if a.deps.UserID != "" {
		entry.UserID = strPtr(a.deps.UserID)
	}
	return entry
}

// executeWebSearch runs a single search through the integration's provider.
func (a *WebAgent) executeWebSearch(ctx context.Context, tc ToolCall, backend *webBackend, chatbot *Chatbot, integration *integrations.Integration, budget *webCallBudget) string {
	var args struct {
		Query          string   `json:"query"`
		MaxResults     int      `json:"max_results,omitempty"`
		SearchDepth    string   `json:"search_depth,omitempty"`
		IncludeDomains []string `json:"include_domains,omitempty"`
		ExcludeDomains []string `json:"exclude_domains,omitempty"`
	}
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
		return fmt.Sprintf("Error: failed to parse web_search arguments: %v", err)
	}
	if args.Query == "" {
		return "Error: web_search requires a non-empty 'query'"
	}
	if !budget.spend() {
		a.auditBudgetExhausted(ctx, tc)
		return webBudgetExhaustedMessage
	}
	if args.MaxResults <= 0 {
		args.MaxResults = 5
	}
	// The integration's configured default fills in what the model left
	// unset; an explicit choice from the model always wins.
	if args.SearchDepth == "" {
		args.SearchDepth = integration.DefaultSearchDepth()
	}

	// Apply chatbot-level domain allowlist if the LLM didn't pass its own.
	// The intersection of chatbot-level + LLM-level is the strictest.
	if len(chatbot.WebSearchDomains) > 0 && len(args.IncludeDomains) == 0 {
		args.IncludeDomains = chatbot.WebSearchDomains
	}

	if a.deps.Sender != nil {
		a.deps.Sender.SendProgress(ctx, a.deps.ConversationID, "searching",
			fmt.Sprintf("Searching the web: %s", args.Query))
	}

	result, err := backend.searcher.Search(ctx, integrations.SearchOptions{
		Query:          args.Query,
		MaxResults:     args.MaxResults,
		SearchDepth:    args.SearchDepth,
		IncludeDomains: args.IncludeDomains,
		ExcludeDomains: args.ExcludeDomains,
		IncludeAnswer:  true,
	})
	if err != nil {
		// Audit the failed web_search so "why isn't search firing" is
		// answerable from the provider named in the record.
		entry := a.auditEntry(tc)
		entry.Success = boolPtr(false)
		entry.ErrorMessage = strPtr(fmt.Sprintf("web_search failed: %v", err))
		entry.ResultMeta = []byte(fmt.Sprintf(`{"provider":%q}`, backend.provider))
		a.deps.ToolAuditLogger.Log(ctx, entry)
		return fmt.Sprintf("Error running web_search: %v", err)
	}

	// Format for LLM consumption. Synthesized answer first (when the
	// provider has one), then result list with title/url/content.
	var sb strings.Builder
	if result.Answer != "" {
		fmt.Fprintf(&sb, "Synthesized answer: %s\n\n", result.Answer)
	}
	fmt.Fprintf(&sb, "Top %d web results:\n", len(result.Results))
	topURL := ""
	for i, r := range result.Results {
		if i == 0 {
			topURL = r.URL
		}
		fmt.Fprintf(&sb, "\n%d. %s\n   URL: %s\n   %s\n",
			i+1, r.Title, r.URL, r.Content)
	}
	formatted := sb.String()

	// Audit the successful web_search with structured metadata (result count,
	// top URL) so post-hoc inspection shows what was searched and returned.
	entry := a.auditEntry(tc)
	entry.Success = boolPtr(true)
	entry.ResultSummary = strPtr(fmt.Sprintf("query=%q → %d results", args.Query, len(result.Results)))
	entry.ResultMeta = []byte(fmt.Sprintf(`{"provider":%q,"query":%q,"results":%d,"top_url":%q}`,
		backend.provider, args.Query, len(result.Results), topURL))
	a.deps.ToolAuditLogger.Log(ctx, entry)
	return formatted
}

// extractPage reads one page with Tavily's /extract endpoint.
func extractPage(ctx context.Context, client *integrations.TavilyClient, pageURL string) (string, error) {
	result, err := client.Extract(ctx, integrations.ExtractOptions{URLs: []string{pageURL}})
	if err != nil {
		return "", err
	}
	if len(result.Results) == 0 {
		return "", fmt.Errorf("tavily returned no results for %s", pageURL)
	}
	r := result.Results[0]
	if r.Failed {
		return "", fmt.Errorf("extracting %s: %s", r.URL, r.Error)
	}
	return r.RawContent, nil
}

// fetchMaxContentBytes caps what one page contributes to the model's
// context. Real-world pages can be 50KB+; the model only needs the
// relevant section.
const fetchMaxContentBytes = 8 * 1024

// executeFetchURL reads one page through the integration's provider.
func (a *WebAgent) executeFetchURL(ctx context.Context, tc ToolCall, backend *webBackend, budget *webCallBudget) string {
	var args struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
		return fmt.Sprintf("Error: failed to parse fetch_url arguments: %v", err)
	}
	if args.URL == "" {
		return "Error: fetch_url requires a non-empty 'url'"
	}
	if !budget.spend() {
		a.auditBudgetExhausted(ctx, tc)
		return webBudgetExhaustedMessage
	}

	if a.deps.Sender != nil {
		a.deps.Sender.SendProgress(ctx, a.deps.ConversationID, "fetching",
			fmt.Sprintf("Fetching page: %s", args.URL))
	}

	content, err := backend.fetchPage(ctx, args.URL)
	if err != nil {
		entry := a.auditEntry(tc)
		entry.Success = boolPtr(false)
		entry.ErrorMessage = strPtr(fmt.Sprintf("fetch_url failed: %v", err))
		entry.ResultSummary = strPtr(fmt.Sprintf("url=%q → failed", args.URL))
		entry.ResultMeta = []byte(fmt.Sprintf(`{"provider":%q}`, backend.provider))
		a.deps.ToolAuditLogger.Log(ctx, entry)
		return fmt.Sprintf("Error running fetch_url: %v", err)
	}

	pageBytes := len(content)
	if pageBytes > fetchMaxContentBytes {
		content = truncateUTF8(content, fetchMaxContentBytes) + "\n\n[... content truncated at 8KB ...]"
	}
	entry := a.auditEntry(tc)
	entry.Success = boolPtr(true)
	entry.ResultSummary = strPtr(fmt.Sprintf("url=%q → %d bytes", args.URL, pageBytes))
	entry.ResultMeta = []byte(fmt.Sprintf(`{"provider":%q}`, backend.provider))
	a.deps.ToolAuditLogger.Log(ctx, entry)
	return fmt.Sprintf("URL: %s\n\n%s", args.URL, content)
}

// truncateUTF8 cuts s to at most maxBytes without splitting a character.
// A byte-offset cut can leave half a multi-byte character behind, which
// providers replace with U+FFFD.
func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// WebSearchTool is the function-calling tool definition for web_search.
var WebSearchTool = Tool{
	Type: "function",
	Function: ToolFunction{
		Name:        "web_search",
		Description: "Search the web for current information. Use for questions about recent events, current prices/hours, news, documentation, or anything that needs up-to-date info from the internet.\n\nWHEN TO USE:\n- User asks about current events, news, or anything time-sensitive (\"this weekend\", \"currently\", \"right now\", \"in 2026\", \"what's on\", \"events in {city}\")\n- Opening hours, admission prices, or whether a venue/attraction is open\n- Festivals, exhibitions, or seasonal happenings in a destination\n- User asks \"what is the latest X\" or \"how do I do X today\"\n- User asks about specific websites, products, or services\n- KB doesn't have the answer and SQL data won't help\n\nWHEN NOT TO USE:\n- The user asks about historical facts that haven't changed\n- The chatbot's knowledge base already has the answer\n- The user is asking about data in the application's own database\n\nReturns: synthesized answer (when available) + top web results with title, URL, and content snippet.",
		Parameters: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{
					"type":        "string",
					"description": "The search query. Be specific — include relevant keywords, dates, or names.",
				},
				"max_results": map[string]interface{}{
					"type":        "integer",
					"description": "Maximum results to return (default 5, max 10).",
				},
				"search_depth": map[string]interface{}{
					"type":        "string",
					"description": `"basic" (default, faster) or "advanced" (slower, more thorough). Use "advanced" for complex research questions. Ignored by providers without a depth setting.`,
				},
			},
			"required": []string{"query"},
		},
	},
}

// FetchURLTool is the function-calling tool definition for fetch_url.
var FetchURLTool = Tool{
	Type: "function",
	Function: ToolFunction{
		Name:        "fetch_url",
		Description: "Fetch the text content of a specific URL. Use after web_search when the top result needs more detail to answer the user's question.\n\nWHEN TO USE:\n- web_search returned a promising URL but the snippet is too short\n- User provided a specific URL directly\n- You need exact content from a page (e.g., current hours, menu, prices)\n\nReturns: the page's text (capped at 8KB to fit context window).",
		Parameters: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"url": map[string]interface{}{
					"type":        "string",
					"description": "The fully-qualified URL to fetch (e.g., https://example.com/page).",
				},
			},
			"required": []string{"url"},
		},
	},
}
