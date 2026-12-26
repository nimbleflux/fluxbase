package ai

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
)

// IntentRule defines a mapping between user keywords and required/forbidden tables/tools
type IntentRule struct {
	Keywords       []string `json:"keywords"`
	RequiredTable  string   `json:"requiredTable,omitempty"`
	ForbiddenTable string   `json:"forbiddenTable,omitempty"`
	RequiredTool   string   `json:"requiredTool,omitempty"`
	ForbiddenTool  string   `json:"forbiddenTool,omitempty"`
}

// RequiredColumnsMap maps table names to required column lists
type RequiredColumnsMap map[string][]string

// Chatbot represents an AI chatbot definition
type Chatbot struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Namespace    string `json:"namespace"`
	Description  string `json:"description,omitempty"`
	Code         string `json:"code"`          // Full code content
	OriginalCode string `json:"original_code"` // Code before bundling
	IsBundled    bool   `json:"is_bundled"`
	BundleError  string `json:"bundle_error,omitempty"`

	// Parsed from annotations
	AllowedTables      []string `json:"allowed_tables"`
	AllowedOperations  []string `json:"allowed_operations"`
	AllowedSchemas     []string `json:"allowed_schemas"`
	HTTPAllowedDomains []string `json:"http_allowed_domains"`

	// Intent validation (parsed from annotations)
	IntentRules     []IntentRule       `json:"intent_rules,omitempty"`
	RequiredColumns RequiredColumnsMap `json:"required_columns,omitempty"`
	DefaultTable    string             `json:"default_table,omitempty"`

	// Runtime config
	Enabled              bool    `json:"enabled"`
	MaxTokens            int     `json:"max_tokens"`
	Temperature          float64 `json:"temperature"`
	HasMaxTokens         bool    `json:"has_max_tokens,omitempty"`          // true when @fluxbase:max-tokens was explicitly set
	HasTemperature       bool    `json:"has_temperature,omitempty"`         // true when @fluxbase:temperature was explicitly set
	HasDailyRequestLimit bool    `json:"has_daily_request_limit,omitempty"` // true when @fluxbase:daily-limit was explicitly set
	HasDailyTokenBudget  bool    `json:"has_daily_token_budget,omitempty"`  // true when @fluxbase:token-budget was explicitly set
	Model                string  `json:"model,omitempty"`                   // Model name from @fluxbase:model annotation
	ProviderID           *string `json:"provider_id,omitempty"`

	// Conversation config
	PersistConversations bool `json:"persist_conversations"`
	ConversationTTLHours int  `json:"conversation_ttl_hours"`
	MaxConversationTurns int  `json:"max_conversation_turns"`

	// Rate limiting (per user, per chatbot)
	RateLimitPerMinute int `json:"rate_limit_per_minute"`
	DailyRequestLimit  int `json:"daily_request_limit"`
	DailyTokenBudget   int `json:"daily_token_budget"`

	// Access control
	AllowUnauthenticated bool     `json:"allow_unauthenticated"`
	IsPublic             bool     `json:"is_public"`
	RequireRoles         []string `json:"require_roles,omitempty"` // Required roles to access (OR semantics)

	// Response language
	ResponseLanguage string `json:"response_language"` // "auto" (default), ISO code, or language name

	// Logging
	DisableExecutionLogs bool `json:"disable_execution_logs"` // If true, skip creating execution logs

	// Settings
	RequiredSettings []string `json:"required_settings,omitempty"` // Setting keys this chatbot requires

	// MCP integration
	MCPTools     []string `json:"mcp_tools,omitempty"`      // Allowed MCP tools (e.g., query_table, insert_record)
	UseMCPSchema bool     `json:"use_mcp_schema,omitempty"` // If true, fetch schema from MCP resources

	// RAG/Knowledge Base settings
	KnowledgeBases         []string `json:"knowledge_bases,omitempty"`
	RAGMaxChunks           int      `json:"rag_max_chunks"`
	RAGSimilarityThreshold float64  `json:"rag_similarity_threshold"`
	RAGGraphBoostWeight    float64  `json:"rag_graph_boost_weight,omitempty"` // 0=off (default), 1=fully entity-driven
	RAGTable               string   `json:"rag_table,omitempty"`              // User table for vector search
	RAGColumn              string   `json:"rag_column,omitempty"`             // Vector column in RAG table
	RAGContentColumn       string   `json:"rag_content_column,omitempty"`     // Text content column in RAG table

	// Agent behavior settings
	ReasoningMode     string       `json:"reasoning_mode,omitempty"`      // "supervisor" (default), "react", "strict", "none"
	MaxToolIterations int          `json:"max_tool_iterations,omitempty"` // Max tool calling iterations (default: 5)
	ShowReasoning     bool         `json:"show_reasoning,omitempty"`      // If true, expose agent reasoning to users
	PageProfiles      PageProfiles `json:"page_profiles,omitempty"`       // Per-page routing/config overrides (Level 2 page-aware chatbots)
	// ConfirmationTimeout overrides how long a confirm-actions question waits
	// for the user's answer (default 2m). Parsed from code in
	// PopulateDerivedFields — no DB column, like SupervisorAgentModels.
	ConfirmationTimeout time.Duration `json:"confirmation_timeout,omitempty"`
	// SupervisorAgentModels optionally overrides the model used per specialist
	// agent in supervisor mode. Keys are agent names: "supervisor", "sql",
	// "kb", "action", "chat", "verifier". Missing keys fall
	// back to the chatbot's main Model.
	SupervisorAgentModels map[string]string `json:"supervisor_agent_models,omitempty"`

	// WebSearchEnabled turns on the Web Agent specialist. Requires a
	// configured Tavily integration at the tenant/instance level.
	WebSearchEnabled bool `json:"web_search_enabled,omitempty"`
	// ResponseCacheEnabled opts this chatbot into the semantic response
	// cache for single-turn questions (parsed from
	// @fluxbase:response-cache, default false).
	ResponseCacheEnabled bool `json:"response_cache_enabled,omitempty"`
	// StreamEnabled lets a specialist stream its final answer to the client
	// as it is generated, instead of the turn arriving as one block (parsed
	// from @fluxbase:stream, default true). Investigative turns still wait:
	// their answer is verified before the client sees it.
	StreamEnabled bool `json:"stream_enabled,omitempty"`
	// ConfirmActions asks the user before the action agent executes a
	// write: every execution-category MCP tool call waits for a confirm
	// message on the chat socket (parsed from @fluxbase:confirm-actions,
	// default false). Read-only tools run without asking.
	ConfirmActions bool `json:"confirm_actions,omitempty"`
	// WebSearchDomains optionally restricts the Web Agent to results from
	// these domains only. Empty = no restriction.
	WebSearchDomains []string `json:"web_search_domains,omitempty"`

	// SupervisorWebTriggers are user-message phrases that the chatbot author
	// has declared as strong signals for routing to the web agent. Surfaced
	// to the supervisor LLM via BuildSupervisorPrompt so it routes correctly
	// on implicit cues. Empty = rely on the supervisor's general heuristics.
	SupervisorWebTriggers []string `json:"supervisor_web_triggers,omitempty"`
	// SupervisorDomainPromptDisabled turns off delivering the chatbot's own
	// prompt to the specialist agents in supervisor mode (parsed from
	// @fluxbase:supervisor-domain-prompt false; delivered by default).
	SupervisorDomainPromptDisabled bool `json:"supervisor_domain_prompt_disabled,omitempty"`

	Version   int       `json:"version"`
	Source    string    `json:"source"` // "filesystem" or "api"
	CreatedBy *string   `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ChatbotConfig represents the parsed configuration from annotations
type ChatbotConfig struct {
	// Data access
	AllowedTables      []string
	AllowedOperations  []string
	AllowedSchemas     []string
	HTTPAllowedDomains []string

	// Intent validation
	IntentRules     []IntentRule
	RequiredColumns RequiredColumnsMap
	DefaultTable    string

	// Model settings
	MaxTokens      int
	Temperature    float64
	HasMaxTokens   bool // true when @fluxbase:max-tokens was explicitly set
	HasTemperature bool // true when @fluxbase:temperature was explicitly set

	HasDailyRequestLimit bool // true when @fluxbase:daily-limit was explicitly set
	HasDailyTokenBudget  bool // true when @fluxbase:token-budget was explicitly set
	Model                string

	// Conversation settings
	PersistConversations bool
	ConversationTTL      time.Duration
	MaxTurns             int

	// Rate limiting
	RateLimitPerMinute int
	DailyRequestLimit  int
	DailyTokenBudget   int

	// Access control
	AllowUnauthenticated bool
	IsPublic             bool
	RequireRoles         []string // Required roles to access (OR semantics)

	// RAG/Knowledge Base settings
	KnowledgeBases         []string // Knowledge base names to link
	RAGMaxChunks           int      // Max chunks to retrieve per query
	RAGSimilarityThreshold float64  // Minimum similarity score (0-1)
	RAGGraphBoostWeight    float64  // Graph-boost weight (0=off, 1=fully entity-driven); falls back to global config
	RAGTable               string   // User table for vector search (optional)
	RAGColumn              string   // Vector column in RAG table
	RAGContentColumn       string   // Text content column in RAG table

	// Response language
	ResponseLanguage string // "auto" (default), ISO code, or language name

	// Logging
	DisableExecutionLogs bool

	// Settings
	RequiredSettings []string // Setting keys this chatbot requires

	// MCP integration
	MCPTools     []string // Allowed MCP tools (e.g., query_table, insert_record)
	UseMCPSchema bool     // If true, fetch schema from MCP resources

	// Agent behavior settings
	ReasoningMode         string            // "supervisor" (default), "react", "strict", "none"
	MaxToolIterations     int               // Max tool calling iterations (default: 5)
	ShowReasoning         bool              // If true, expose agent reasoning to users
	PageProfiles          PageProfiles      // Per-page routing/config overrides
	SupervisorAgentModels map[string]string // Optional per-agent model overrides in supervisor mode

	// Web Search (Web Agent specialist). Off by default. When enabled
	// and a Tavily integration exists at the tenant/instance level, the
	// supervisor routes current-info questions to the Web Agent.
	WebSearchEnabled bool     // parsed from @fluxbase:web-search
	WebSearchDomains []string // parsed from @fluxbase:web-search-domains (optional allowlist)

	// Supervisor routing hints. Surfaced to the supervisor LLM via
	// BuildSupervisorPrompt so it routes correctly on domain-specific cues
	// that the static supervisor prompt can't anticipate.
	SupervisorWebTriggers []string // parsed from @fluxbase:supervisor-web-triggers (optional, comma-separated)

	// ResponseCache enables the semantic response cache for single-turn
	// questions (parsed from @fluxbase:response-cache, default false).
	ResponseCache bool
	// Stream is the @fluxbase:stream opt-out for the final answer. Default
	// true; a chatbot that pins false gets whole answers as before.
	Stream bool
	// ConfirmActions is the @fluxbase:confirm-actions opt-in. Default
	// false: actions execute directly, as they always have.
	ConfirmActions bool

	// Metadata
	Version int
}

// DefaultChatbotConfig returns the default configuration for a chatbot
func DefaultChatbotConfig() ChatbotConfig {
	return ChatbotConfig{
		AllowedTables:          []string{},
		AllowedOperations:      []string{"SELECT"},
		AllowedSchemas:         []string{"public"},
		HTTPAllowedDomains:     []string{},
		MaxTokens:              4096,
		Temperature:            0.7,
		PersistConversations:   false,
		ConversationTTL:        24 * time.Hour,
		MaxTurns:               50,
		RateLimitPerMinute:     20,
		DailyRequestLimit:      500,
		DailyTokenBudget:       100000,
		AllowUnauthenticated:   false,
		IsPublic:               true,
		KnowledgeBases:         []string{},
		RAGMaxChunks:           5,
		RAGSimilarityThreshold: 0.7,
		ResponseLanguage:       "auto",
		ReasoningMode:          "supervisor", // Default: multi-agent supervisor pipeline. Pin "react" for the legacy ReAct loop.
		MaxToolIterations:      5,
		ShowReasoning:          false,
		Stream:                 true,
		Version:                1,
	}
}

// Annotation patterns for parsing chatbot configuration
var (
	// @fluxbase:allowed-tables tracker_data,locations,venues
	allowedTablesPattern = regexp.MustCompile(`@fluxbase:allowed-tables\s+([^\n*]+)`)

	// @fluxbase:allowed-operations SELECT,INSERT
	allowedOperationsPattern = regexp.MustCompile(`@fluxbase:allowed-operations\s+([^\n*]+)`)

	// @fluxbase:allowed-schemas public,app
	allowedSchemasPattern = regexp.MustCompile(`@fluxbase:allowed-schemas\s+([^\n*]+)`)

	// @fluxbase:http-allowed-domains api.fake-domain.com,api.fake-example.com
	httpAllowedDomainsPattern = regexp.MustCompile(`@fluxbase:http-allowed-domains\s+([^\n*]+)`)

	// @fluxbase:max-tokens 4096
	maxTokensPattern = regexp.MustCompile(`@fluxbase:max-tokens\s+(\d+)`)

	// @fluxbase:temperature 0.7
	temperaturePattern = regexp.MustCompile(`@fluxbase:temperature\s+([\d.]+)`)

	// @fluxbase:model gpt-4-turbo
	modelPattern = regexp.MustCompile(`@fluxbase:model\s+([^\n*]+)`)

	// @fluxbase:persist-conversations true
	persistConversationsPattern = regexp.MustCompile(`@fluxbase:persist-conversations\s+(true|false)`)

	// @fluxbase:conversation-ttl 24h
	conversationTTLPattern = regexp.MustCompile(`@fluxbase:conversation-ttl\s+([^\n*]+)`)

	// A count followed by a day or week unit: "30 days", "2 weeks", "7d".
	// Go durations have no day unit, which is why these get their own form.
	conversationTTLUnits = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*(d|w|days?|weeks?)$`)

	// @fluxbase:max-turns 50
	maxTurnsPattern = regexp.MustCompile(`@fluxbase:max-turns\s+(\d+)`)

	// @fluxbase:rate-limit 20/min
	rateLimitPattern = regexp.MustCompile(`@fluxbase:rate-limit\s+(\d+)/min`)

	// @fluxbase:daily-limit 500
	dailyLimitPattern = regexp.MustCompile(`@fluxbase:daily-limit\s+(\d+)`)

	// @fluxbase:token-budget 100000/day
	tokenBudgetPattern = regexp.MustCompile(`@fluxbase:token-budget\s+(\d+)/day`)

	// @fluxbase:allow-unauthenticated true
	allowUnauthenticatedPattern = regexp.MustCompile(`@fluxbase:allow-unauthenticated\s+(true|false)`)

	// @fluxbase:public false
	publicPattern = regexp.MustCompile(`@fluxbase:public\s+(true|false)`)

	// @fluxbase:version 2
	versionPattern = regexp.MustCompile(`@fluxbase:version\s+(\d+)`)

	// Extract description from JSDoc: first line after /**
	descriptionPattern = regexp.MustCompile(`/\*\*\s*\n\s*\*\s*([^\n@]+)`)

	// Extract system prompt: the export default's template literal. Only
	// the opening backtick is matched here; ParseSystemPrompt reads the
	// literal itself, because its body may contain escaped backticks.
	exportDefaultPattern = regexp.MustCompile(`export\s+default\s*`)

	// @fluxbase:intent-rules [{"keywords":["restaurant"],"requiredTable":"my_places"}]
	// Note: We just match the start and use extractBalancedJSON for the full array
	intentRulesPattern = regexp.MustCompile(`@fluxbase:intent-rules\s+(\[)`)

	// @fluxbase:required-columns my_trips=id,title,image_url
	requiredColumnsPattern = regexp.MustCompile(`@fluxbase:required-columns\s+([^\n*]+)`)

	// @fluxbase:default-table my_place_visits
	defaultTablePattern = regexp.MustCompile(`@fluxbase:default-table\s+([^\n*\s]+)`)

	// RAG/Knowledge Base annotations
	// @fluxbase:knowledge-base support-docs,faq-base
	knowledgeBasePattern = regexp.MustCompile(`@fluxbase:knowledge-base\s+([^\n*]+)`)

	// @fluxbase:rag-max-chunks 5
	ragMaxChunksPattern = regexp.MustCompile(`@fluxbase:rag-max-chunks\s+(\d+)`)

	// @fluxbase:rag-similarity-threshold 0.7
	ragThresholdPattern = regexp.MustCompile(`@fluxbase:rag-similarity-threshold\s+([\d.]+)`)

	// @fluxbase:rag-graph-boost-weight 0.3 (0=off, 1=fully entity-driven)
	ragGraphBoostPattern = regexp.MustCompile(`@fluxbase:rag-graph-boost-weight\s+([\d.]+)`)

	// @fluxbase:rag-table documents (for user-table RAG)
	ragTablePattern = regexp.MustCompile(`@fluxbase:rag-table\s+([^\n*\s]+)`)

	// @fluxbase:rag-column embedding (vector column in rag-table)
	ragColumnPattern = regexp.MustCompile(`@fluxbase:rag-column\s+([^\n*\s]+)`)

	// @fluxbase:rag-content-column content (text column to retrieve)
	ragContentColumnPattern = regexp.MustCompile(`@fluxbase:rag-content-column\s+([^\n*\s]+)`)

	// @fluxbase:response-language auto | en | German | Deutsch
	responseLanguagePattern = regexp.MustCompile(`@fluxbase:response-language\s+([^\n*]+)`)

	// @fluxbase:disable-execution-logs true
	disableExecutionLogsPattern = regexp.MustCompile(`@fluxbase:disable-execution-logs(?:\s+(true|false))?`)

	// @fluxbase:required-settings pelias.endpoint,google.maps.api_key
	requiredSettingsPattern = regexp.MustCompile(`@fluxbase:required-settings\s+([^\n*]+)`)

	// MCP integration annotations
	// @fluxbase:mcp-tools query_table,insert_record,invoke_function
	mcpToolsPattern = regexp.MustCompile(`@fluxbase:mcp-tools\s+([^\n*]+)`)

	// @fluxbase:use-mcp-schema (or @fluxbase:use-mcp-schema true)
	useMCPSchemaPattern = regexp.MustCompile(`@fluxbase:use-mcp-schema(?:\s+(true|false))?`)

	// Agent behavior annotations
	// @fluxbase:reasoning-mode supervisor|react|strict|none
	reasoningModePattern = regexp.MustCompile(`@fluxbase:reasoning-mode\s+(supervisor|react|strict|none)`)

	// @fluxbase:page-contexts [{...}]
	// JSON array of page profiles. See PageProfile struct in page_context.go.
	pageContextsPattern = regexp.MustCompile(`@fluxbase:page-contexts\s+(\[)`)

	// @fluxbase:supervisor-models {"sql":"gpt-4-turbo","chat":"gpt-4o-mini"}
	// Optional per-agent model overrides for supervisor mode.
	supervisorModelsPattern = regexp.MustCompile(`@fluxbase:supervisor-models\s+(\{)`)

	// @fluxbase:max-iterations 10
	maxToolIterationsPattern = regexp.MustCompile(`@fluxbase:max-iterations\s+(\d+)`)

	// @fluxbase:show-reasoning true
	showReasoningPattern = regexp.MustCompile(`@fluxbase:show-reasoning\s+(true|false)`)

	// @fluxbase:stream false
	streamPattern = regexp.MustCompile(`@fluxbase:stream\s+(true|false)`)

	// @fluxbase:confirm-actions true
	confirmActionsPattern = regexp.MustCompile(`@fluxbase:confirm-actions\s+(true|false)`)

	// @fluxbase:confirmation-timeout 10m
	// Optional per-chatbot override of how long a confirm-actions question
	// waits for the user's answer (default 2m).
	confirmationTimeoutPattern = regexp.MustCompile(`@fluxbase:confirmation-timeout\s+([^\n*]+)`)

	// @fluxbase:supervisor-domain-prompt false
	// Opt-out from delivering the chatbot's own prompt to the specialist
	// agents in supervisor mode. Delivered by default.
	supervisorDomainPromptPattern = regexp.MustCompile(`@fluxbase:supervisor-domain-prompt\s+(true|false)`)

	// @fluxbase:web-search enabled=true
	// Enables the Web Agent specialist for this chatbot. The supervisor
	// will route current-info questions to it when a Tavily integration
	// is configured at the tenant/instance level.
	webSearchPattern = regexp.MustCompile(`@fluxbase:web-search\s+(enabled|disabled|true|false)`)

	// @fluxbase:web-search-domains wikipedia.org,mdn.dev
	// Optional allowlist for web search results. Domains not in this list
	// are filtered out by the Web Agent before passing results to the LLM.
	webSearchDomainsPattern = regexp.MustCompile(`@fluxbase:web-search-domains\s+(.+)`)

	// @fluxbase:response-cache true
	responseCachePattern = regexp.MustCompile(`@fluxbase:response-cache\s+(true|false)`)

	// @fluxbase:supervisor-web-triggers "this weekend","next weekend","currently","events in"
	// Optional comma-separated list of user-message phrases that the chatbot
	// author declares as strong signals for routing to the web agent. The
	// supervisor LLM sees these and includes "web" in the route when any
	// phrase matches (case-insensitive, partial). Empty = the supervisor
	// relies on its general heuristics only.
	supervisorWebTriggersPattern = regexp.MustCompile(`@fluxbase:supervisor-web-triggers\s+(.+)`)
)

// parseConversationTTL reads an @fluxbase:conversation-ttl value. A bare
// number is hours, which is how the annotation is documented; a Go duration
// (24h, 90m, 1h30m) or a count of days or weeks (30 days, 2 weeks, 7d) is
// accepted as written. A duration has to be positive.
func parseConversationTTL(value string) (time.Duration, error) {
	v := strings.ToLower(strings.TrimSpace(value))
	if v == "" {
		return 0, fmt.Errorf("no value given")
	}

	if hours, err := strconv.ParseFloat(v, 64); err == nil {
		return positiveDuration(hours * float64(time.Hour))
	}

	if m := conversationTTLUnits.FindStringSubmatch(v); m != nil {
		n, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return 0, err
		}
		if m[2] == "d" || m[2] == "day" || m[2] == "days" {
			return positiveDuration(n * float64(24*time.Hour))
		}
		return positiveDuration(n * float64(7*24*time.Hour))
	}

	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, err
	}
	return positiveDuration(float64(d))
}

func positiveDuration(d float64) (time.Duration, error) {
	if math.IsNaN(d) || math.IsInf(d, 0) || d <= 0 || d > float64(math.MaxInt64) {
		return 0, fmt.Errorf("must be a positive duration, got %g", d)
	}
	return time.Duration(d), nil
}

// ParseChatbotConfig parses chatbot configuration from TypeScript source code
func ParseChatbotConfig(code string) ChatbotConfig {
	config := DefaultChatbotConfig()

	// Parse allowed tables
	if matches := allowedTablesPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.AllowedTables = parseCSV(matches[1])
	}

	// Parse allowed operations
	if matches := allowedOperationsPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.AllowedOperations = parseCSV(matches[1])
	}

	// Parse allowed schemas
	if matches := allowedSchemasPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.AllowedSchemas = parseCSV(matches[1])
	}

	// Parse HTTP allowed domains
	if matches := httpAllowedDomainsPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.HTTPAllowedDomains = parseCSV(matches[1])
	}

	// Parse max tokens
	if matches := maxTokensPattern.FindStringSubmatch(code); len(matches) > 1 {
		if v, err := strconv.Atoi(matches[1]); err == nil {
			config.MaxTokens = v
			config.HasMaxTokens = true
		}
	}

	// Parse temperature
	if matches := temperaturePattern.FindStringSubmatch(code); len(matches) > 1 {
		if v, err := strconv.ParseFloat(matches[1], 64); err == nil {
			config.Temperature = v
			config.HasTemperature = true
		}
	}

	// Parse model
	if matches := modelPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.Model = strings.TrimSpace(matches[1])
	}

	// Parse persist conversations
	if matches := persistConversationsPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.PersistConversations = matches[1] == "true"
	}

	// Parse conversation TTL
	if matches := conversationTTLPattern.FindStringSubmatch(code); len(matches) > 1 {
		d, err := parseConversationTTL(matches[1])
		if err != nil {
			// Say so instead of keeping the default quietly: the author asked
			// for a retention period and would otherwise never learn that the
			// chatbot runs with another one.
			log.Warn().Err(err).
				Str("value", strings.TrimSpace(matches[1])).
				Msg("conversation-ttl could not be parsed; keeping the default")
		} else {
			config.ConversationTTL = d
		}
	}

	// Parse max turns
	if matches := maxTurnsPattern.FindStringSubmatch(code); len(matches) > 1 {
		if v, err := strconv.Atoi(matches[1]); err == nil {
			config.MaxTurns = v
		}
	}

	// Parse rate limit
	if matches := rateLimitPattern.FindStringSubmatch(code); len(matches) > 1 {
		if v, err := strconv.Atoi(matches[1]); err == nil {
			config.RateLimitPerMinute = v
		}
	}

	// Parse daily limit
	if matches := dailyLimitPattern.FindStringSubmatch(code); len(matches) > 1 {
		if v, err := strconv.Atoi(matches[1]); err == nil {
			config.DailyRequestLimit = v
			config.HasDailyRequestLimit = true
		}
	}

	// Parse token budget
	if matches := tokenBudgetPattern.FindStringSubmatch(code); len(matches) > 1 {
		if v, err := strconv.Atoi(matches[1]); err == nil {
			config.DailyTokenBudget = v
			config.HasDailyTokenBudget = true
		}
	}

	// Parse allow unauthenticated
	if matches := allowUnauthenticatedPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.AllowUnauthenticated = matches[1] == "true"
	}

	// Parse public
	if matches := publicPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.IsPublic = matches[1] == "true"
	}

	// Parse version
	if matches := versionPattern.FindStringSubmatch(code); len(matches) > 1 {
		if v, err := strconv.Atoi(matches[1]); err == nil && v > 0 {
			config.Version = v
		}
	}

	// Parse intent rules (JSON array) - supports multiple annotations, merges all rules
	allIntentLocs := intentRulesPattern.FindAllStringIndex(code, -1)
	for _, loc := range allIntentLocs {
		// Find the opening bracket position
		bracketIdx := strings.Index(code[loc[0]:], "[")
		if bracketIdx >= 0 {
			jsonStr := extractBalancedJSON(code, loc[0]+bracketIdx)
			if jsonStr != "" {
				var rules []IntentRule
				if err := json.Unmarshal([]byte(jsonStr), &rules); err == nil {
					config.IntentRules = append(config.IntentRules, rules...)
				}
			}
		}
	}

	// Parse required columns (format: table1=col1,col2 table2=col1,col2,col3)
	// Supports multiple annotations, merges all column requirements
	allColMatches := requiredColumnsPattern.FindAllStringSubmatch(code, -1)
	for _, matches := range allColMatches {
		if len(matches) > 1 {
			parsed := parseRequiredColumns(matches[1])
			if len(parsed) > 0 {
				if config.RequiredColumns == nil {
					config.RequiredColumns = make(RequiredColumnsMap)
				}
				for table, cols := range parsed {
					config.RequiredColumns[table] = cols
				}
			}
		}
	}

	// Parse default table
	if matches := defaultTablePattern.FindStringSubmatch(code); len(matches) > 1 {
		config.DefaultTable = strings.TrimSpace(matches[1])
	}

	// Parse RAG/Knowledge Base annotations
	if matches := knowledgeBasePattern.FindStringSubmatch(code); len(matches) > 1 {
		config.KnowledgeBases = parseCSV(matches[1])
	}

	// Parse RAG max chunks
	if matches := ragMaxChunksPattern.FindStringSubmatch(code); len(matches) > 1 {
		if v, err := strconv.Atoi(matches[1]); err == nil && v > 0 {
			config.RAGMaxChunks = v
		}
	}

	// Parse RAG similarity threshold
	if matches := ragThresholdPattern.FindStringSubmatch(code); len(matches) > 1 {
		if v, err := strconv.ParseFloat(matches[1], 64); err == nil && v >= 0 && v <= 1 {
			config.RAGSimilarityThreshold = v
		}
	}

	// Parse RAG graph boost weight
	if matches := ragGraphBoostPattern.FindStringSubmatch(code); len(matches) > 1 {
		if v, err := strconv.ParseFloat(matches[1], 64); err == nil && v >= 0 && v <= 1 {
			config.RAGGraphBoostWeight = v
		}
	}

	// Parse RAG table (user-table RAG)
	if matches := ragTablePattern.FindStringSubmatch(code); len(matches) > 1 {
		config.RAGTable = strings.TrimSpace(matches[1])
	}

	// Parse RAG column
	if matches := ragColumnPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.RAGColumn = strings.TrimSpace(matches[1])
	}

	// Parse RAG content column
	if matches := ragContentColumnPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.RAGContentColumn = strings.TrimSpace(matches[1])
	}

	// Parse response language
	if matches := responseLanguagePattern.FindStringSubmatch(code); len(matches) > 1 {
		config.ResponseLanguage = strings.TrimSpace(matches[1])
	}

	// Parse disable-execution-logs flag
	if matches := disableExecutionLogsPattern.FindStringSubmatch(code); matches != nil {
		// If no value specified or value is "true", disable logs
		if len(matches) <= 1 || matches[1] == "" || matches[1] == "true" {
			config.DisableExecutionLogs = true
		}
	}

	// Parse required settings
	if matches := requiredSettingsPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.RequiredSettings = parseCSV(matches[1])
	}

	// Parse MCP tools
	if matches := mcpToolsPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.MCPTools = parseCSV(matches[1])
	}

	// Parse use-mcp-schema flag
	if matches := useMCPSchemaPattern.FindStringSubmatch(code); matches != nil {
		// If no value specified or value is "true", enable MCP schema
		if len(matches) <= 1 || matches[1] == "" || matches[1] == "true" {
			config.UseMCPSchema = true
		}
	}

	// Parse reasoning mode
	if matches := reasoningModePattern.FindStringSubmatch(code); len(matches) > 1 {
		config.ReasoningMode = matches[1]
	}

	// Parse page contexts (JSON array of PageProfile objects)
	// Supports multiple annotations — later ones merge with earlier ones (last wins per page name).
	allPageLocs := pageContextsPattern.FindAllStringIndex(code, -1)
	for _, loc := range allPageLocs {
		bracketIdx := strings.Index(code[loc[0]:], "[")
		if bracketIdx >= 0 {
			jsonStr := extractBalancedJSON(code, loc[0]+bracketIdx)
			if jsonStr != "" {
				profiles, err := ParsePageProfilesJSON(jsonStr)
				if err != nil {
					// ponytail: skip malformed block, don't fail the whole parse
					continue
				}
				if config.PageProfiles == nil {
					config.PageProfiles = make(PageProfiles)
				}
				for name, p := range profiles {
					config.PageProfiles[name] = p
				}
			}
		}
	}

	// Parse supervisor per-agent model overrides (JSON object)
	allModelLocs := supervisorModelsPattern.FindAllStringIndex(code, -1)
	for _, loc := range allModelLocs {
		braceIdx := strings.Index(code[loc[0]:], "{")
		if braceIdx >= 0 {
			jsonStr := extractBalancedJSONObject(code, loc[0]+braceIdx)
			if jsonStr != "" {
				var models map[string]string
				if err := json.Unmarshal([]byte(jsonStr), &models); err == nil {
					if config.SupervisorAgentModels == nil {
						config.SupervisorAgentModels = make(map[string]string)
					}
					for k, v := range models {
						config.SupervisorAgentModels[k] = v
					}
				}
			}
		}
	}

	// Parse max tool iterations
	if matches := maxToolIterationsPattern.FindStringSubmatch(code); len(matches) > 1 {
		if v, err := strconv.Atoi(matches[1]); err == nil && v > 0 {
			config.MaxToolIterations = v
		}
	}

	// Parse response cache opt-in. Default is disabled (annotation absent);
	// opt-in per chatbot so operators consciously accept the staleness
	// trade-off.
	if matches := responseCachePattern.FindStringSubmatch(code); len(matches) > 1 {
		config.ResponseCache = matches[1] == "true"
	}

	// Parse show reasoning flag
	if matches := showReasoningPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.ShowReasoning = matches[1] == "true"
	}

	// Parse stream opt-out
	if matches := streamPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.Stream = matches[1] == "true"
	}

	// Parse the confirmation opt-in
	if matches := confirmActionsPattern.FindStringSubmatch(code); len(matches) > 1 {
		config.ConfirmActions = matches[1] == "true"
	}

	// Parse web-search enable/disable.
	// Accepted forms: enabled, disabled, true, false. Default is disabled
	// (annotation absent). This is opt-in per chatbot to avoid surprise
	// Tavily API charges.
	if matches := webSearchPattern.FindStringSubmatch(code); len(matches) > 1 {
		v := strings.ToLower(matches[1])
		config.WebSearchEnabled = v == "enabled" || v == "true"
	}

	// Parse optional web-search domain allowlist. Comma-separated. Empty
	// when annotation absent (no restriction). Scheme prefixes are stripped
	// (https://, http://) so users can paste URLs verbatim.
	if matches := webSearchDomainsPattern.FindStringSubmatch(code); len(matches) > 1 {
		raw := strings.TrimSpace(matches[1])
		if raw != "" {
			for _, d := range strings.Split(raw, ",") {
				d = strings.TrimSpace(d)
				d = strings.TrimPrefix(d, "https://")
				d = strings.TrimPrefix(d, "http://")
				d = strings.TrimSpace(d)
				if d != "" {
					config.WebSearchDomains = append(config.WebSearchDomains, d)
				}
			}
		}
	}

	// Parse optional supervisor web triggers. Comma-separated, optional
	// double-quoted. Empty when annotation absent (the supervisor relies
	// on its general heuristics only).
	if matches := supervisorWebTriggersPattern.FindStringSubmatch(code); len(matches) > 1 {
		raw := strings.TrimSpace(matches[1])
		// Strip an optional trailing comment marker if the author put a
		// closing */ on the same line as the annotation.
		if idx := strings.Index(raw, "*/"); idx >= 0 {
			raw = raw[:idx]
		}
		for _, phrase := range strings.Split(raw, ",") {
			phrase = strings.Trim(strings.TrimSpace(phrase), `"`)
			if phrase != "" {
				config.SupervisorWebTriggers = append(config.SupervisorWebTriggers, phrase)
			}
		}
	}

	return config
}

// ParseDescription extracts the chatbot description from JSDoc comments
func ParseDescription(code string) string {
	if matches := descriptionPattern.FindStringSubmatch(code); len(matches) > 1 {
		return strings.TrimSpace(matches[1])
	}
	return ""
}

// ParseSystemPrompt extracts the system prompt from the export default template literal.
// The literal is read rather than matched, because a prompt is full of
// escaped backticks (inline code, fenced blocks) that would end a regex at
// the first one.
func ParseSystemPrompt(code string) string {
	loc := exportDefaultPattern.FindStringIndex(code)
	if loc == nil || loc[1] >= len(code) || code[loc[1]] != '`' {
		return ""
	}
	body, ok := templateLiteralBody(code[loc[1]+1:])
	if !ok {
		return ""
	}
	return strings.TrimSpace(unescapeTemplateLiteral(body))
}

// templateLiteralBody returns the source text between the opening backtick
// (already consumed) and the closing one. A backslash escapes the character
// after it, so \` inside the literal does not end it. ok is false when the
// literal is never closed.
func templateLiteralBody(s string) (body string, ok bool) {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '`':
			return s[:i], true
		}
	}
	return "", false
}

// unescapeTemplateLiteral resolves the escape sequences a template literal
// defines that a prompt can plausibly use. Anything else is copied as
// written, which also leaves a ${...} expression in place.
func unescapeTemplateLiteral(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case '`', '\\', '$':
			b.WriteByte(s[i])
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '\n':
			// Line continuation: backslash and line break disappear together.
		case '\r':
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
		default:
			b.WriteByte('\\')
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// warnedEarlyPrompts remembers the chatbot versions already reported, so a
// chatbot that is loaded on every request is logged once per version.
var warnedEarlyPrompts sync.Map

// earlyPromptEnd reports a prompt that ends early (the line of the backtick
// that ended it), and whether this is the first load of this chatbot version
// to see it.
func (c *Chatbot) earlyPromptEnd() (line int, first bool) {
	line = promptLiteralEndsEarly(c.Code)
	if line == 0 {
		return 0, false
	}
	key := c.ID + ":" + strconv.FormatInt(c.UpdatedAt.UnixNano(), 10)
	_, reported := warnedEarlyPrompts.LoadOrStore(key, struct{}{})
	return line, !reported
}

// promptLiteralEndsEarly returns the 1-based line of the backtick that ends
// the export default template literal before the author meant it to, or 0
// when the literal is well-formed. An unescaped backtick inside a prompt
// (inline code, a fenced block) ends it, and the rest of the prompt is then
// read as code. After a well-formed literal a file continues with ";" or a
// new statement, so a backtick that shows up before any ";" is prompt text
// that leaked out of the literal.
func promptLiteralEndsEarly(code string) int {
	loc := exportDefaultPattern.FindStringIndex(code)
	if loc == nil || loc[1] >= len(code) || code[loc[1]] != '`' {
		return 0
	}
	body, ok := templateLiteralBody(code[loc[1]+1:])
	if !ok {
		return 0
	}
	closing := loc[1] + 1 + len(body) // index of the closing backtick
	rest := code[closing+1:]
	if end := strings.IndexByte(rest, ';'); end >= 0 {
		rest = rest[:end]
	}
	if !strings.ContainsRune(rest, '`') {
		return 0
	}
	return 1 + strings.Count(code[:closing], "\n")
}

// parseCSV parses a comma-separated list of values
func parseCSV(s string) []string {
	parts := strings.Split(s, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

// parseRequiredColumns parses "table1=col1,col2 table2=col3,col4" format
func parseRequiredColumns(s string) RequiredColumnsMap {
	result := make(RequiredColumnsMap)

	// Split by whitespace to get individual table=columns pairs
	pairs := strings.Fields(s)
	for _, pair := range pairs {
		parts := strings.SplitN(pair, "=", 2)
		if len(parts) == 2 {
			tableName := strings.TrimSpace(parts[0])
			columns := parseCSV(parts[1])
			if tableName != "" && len(columns) > 0 {
				result[tableName] = columns
			}
		}
	}

	return result
}

// extractBalancedJSON extracts a balanced JSON array starting from the given position
// startIdx should point to the opening bracket '['
func extractBalancedJSON(s string, startIdx int) string {
	return extractBalanced(s, startIdx, '[', ']')
}

// extractBalancedJSONObject extracts a balanced JSON object starting from the
// given position. startIdx should point to the opening brace '{'.
func extractBalancedJSONObject(s string, startIdx int) string {
	return extractBalanced(s, startIdx, '{', '}')
}

// extractBalanced extracts a balanced bracketed region (array or object),
// respecting string literals and escape sequences. Returns "" if unbalanced.
func extractBalanced(s string, startIdx int, open, close byte) string {
	if startIdx >= len(s) || s[startIdx] != open {
		return ""
	}

	depth := 0
	inString := false
	escaped := false

	for i := startIdx; i < len(s); i++ {
		c := s[i]

		if escaped {
			escaped = false
			continue
		}

		if c == '\\' && inString {
			escaped = true
			continue
		}

		if c == '"' {
			inString = !inString
			continue
		}

		if inString {
			continue
		}

		switch c {
		case open:
			depth++
		case close:
			depth--
			if depth == 0 {
				return s[startIdx : i+1]
			}
		}
	}

	return "" // Unbalanced
}

// ApplyConfig applies a ChatbotConfig to a Chatbot
func (c *Chatbot) ApplyConfig(config ChatbotConfig) {
	c.AllowedTables = config.AllowedTables
	c.AllowedOperations = config.AllowedOperations
	c.AllowedSchemas = config.AllowedSchemas
	c.HTTPAllowedDomains = config.HTTPAllowedDomains
	c.IntentRules = config.IntentRules
	c.RequiredColumns = config.RequiredColumns
	c.DefaultTable = config.DefaultTable
	c.MaxTokens = config.MaxTokens
	c.Temperature = config.Temperature
	c.HasMaxTokens = config.HasMaxTokens
	c.HasTemperature = config.HasTemperature
	c.Model = config.Model
	c.PersistConversations = config.PersistConversations
	c.ConversationTTLHours = int(config.ConversationTTL.Hours())
	c.MaxConversationTurns = config.MaxTurns
	c.RateLimitPerMinute = config.RateLimitPerMinute
	c.DailyRequestLimit = config.DailyRequestLimit
	c.DailyTokenBudget = config.DailyTokenBudget
	c.HasDailyRequestLimit = config.HasDailyRequestLimit
	c.HasDailyTokenBudget = config.HasDailyTokenBudget
	c.AllowUnauthenticated = config.AllowUnauthenticated
	c.IsPublic = config.IsPublic
	c.ResponseLanguage = config.ResponseLanguage
	c.DisableExecutionLogs = config.DisableExecutionLogs
	c.RequiredSettings = config.RequiredSettings
	c.MCPTools = config.MCPTools
	c.UseMCPSchema = config.UseMCPSchema

	// RAG/Knowledge Base settings
	c.KnowledgeBases = config.KnowledgeBases
	c.RAGMaxChunks = config.RAGMaxChunks
	c.RAGSimilarityThreshold = config.RAGSimilarityThreshold
	c.RAGGraphBoostWeight = config.RAGGraphBoostWeight
	c.RAGTable = config.RAGTable
	c.RAGColumn = config.RAGColumn
	c.RAGContentColumn = config.RAGContentColumn

	// Agent behavior settings
	c.ReasoningMode = config.ReasoningMode
	c.MaxToolIterations = config.MaxToolIterations
	c.ShowReasoning = config.ShowReasoning
	c.StreamEnabled = config.Stream
	c.ConfirmActions = config.ConfirmActions
	c.PageProfiles = config.PageProfiles
	c.SupervisorAgentModels = config.SupervisorAgentModels
	c.WebSearchEnabled = config.WebSearchEnabled
	c.WebSearchDomains = config.WebSearchDomains
	c.SupervisorWebTriggers = config.SupervisorWebTriggers
	c.ResponseCacheEnabled = config.ResponseCache

	// Only override version if explicitly set in annotation
	if config.Version > 0 {
		c.Version = config.Version
	}
}

// ChatbotSummary represents a lightweight chatbot summary for listing
type ChatbotSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	Description string `json:"description,omitempty"`
	Model       string `json:"model,omitempty"`
	Enabled     bool   `json:"enabled"`
	IsPublic    bool   `json:"is_public"`
	Source      string `json:"source"`
	UpdatedAt   string `json:"updated_at"`
}

// ToSummary converts a Chatbot to a ChatbotSummary
func (c *Chatbot) ToSummary() ChatbotSummary {
	return ChatbotSummary{
		ID:          c.ID,
		Name:        c.Name,
		Namespace:   c.Namespace,
		Description: c.Description,
		Model:       c.Model,
		Enabled:     c.Enabled,
		IsPublic:    c.IsPublic,
		Source:      c.Source,
		UpdatedAt:   c.UpdatedAt.Format(time.RFC3339),
	}
}

// PopulateDerivedFields populates fields that are parsed from code but not stored in DB
// This should be called after loading a chatbot from the database
func (c *Chatbot) PopulateDerivedFields() {
	// Parse model from code if not already set
	if c.Model == "" && c.Code != "" {
		if matches := modelPattern.FindStringSubmatch(c.Code); len(matches) > 1 {
			c.Model = strings.TrimSpace(matches[1])
		}
	}

	// Parse agent behavior annotations from code if not already set on the
	// chatbot (DB-loaded chatbots don't have these columns). This is a
	// best-effort parse — if it fails, defaults apply (supervisor mode).
	if c.Code != "" {
		// ReasoningMode: parse from code if empty, else default to "supervisor"
		if c.ReasoningMode == "" {
			if matches := reasoningModePattern.FindStringSubmatch(c.Code); len(matches) > 1 {
				c.ReasoningMode = matches[1]
			} else {
				c.ReasoningMode = "supervisor"
			}
		}

		// Domain prompt opt-out (no DB column)
		if matches := supervisorDomainPromptPattern.FindStringSubmatch(c.Code); len(matches) > 1 {
			c.SupervisorDomainPromptDisabled = matches[1] == "false"
		}

		// An unescaped backtick inside the prompt ends it early, and the rest
		// of what the author wrote never reaches the model.
		if line, first := c.earlyPromptEnd(); first {
			log.Warn().
				Str("chatbot", c.Name).
				Int("line", line).
				Msg("Chatbot prompt ends early: a backtick inside the export default template literal is not escaped, " +
					"and everything after it is not part of the prompt. Escape it as \\`.")
		}

		// PageProfiles: parse from code (no DB column for this)
		if c.PageProfiles == nil {
			if locs := pageContextsPattern.FindAllStringIndex(c.Code, -1); len(locs) > 0 {
				merged := make(PageProfiles)
				for _, loc := range locs {
					bracketIdx := strings.Index(c.Code[loc[0]:], "[")
					if bracketIdx < 0 {
						continue
					}
					jsonStr := extractBalancedJSON(c.Code, loc[0]+bracketIdx)
					if jsonStr == "" {
						continue
					}
					profiles, err := ParsePageProfilesJSON(jsonStr)
					if err != nil {
						continue
					}
					for name, p := range profiles {
						merged[name] = p
					}
				}
				if len(merged) > 0 {
					c.PageProfiles = merged
				}
			}
		}

		// SupervisorAgentModels: parse from code (no DB column)
		if c.SupervisorAgentModels == nil {
			if locs := supervisorModelsPattern.FindAllStringIndex(c.Code, -1); len(locs) > 0 {
				merged := make(map[string]string)
				for _, loc := range locs {
					braceIdx := strings.Index(c.Code[loc[0]:], "{")
					if braceIdx < 0 {
						continue
					}
					jsonStr := extractBalancedJSONObject(c.Code, loc[0]+braceIdx)
					if jsonStr == "" {
						continue
					}
					var models map[string]string
					if err := json.Unmarshal([]byte(jsonStr), &models); err != nil {
						continue
					}
					for k, v := range models {
						merged[k] = v
					}
				}
				if len(merged) > 0 {
					c.SupervisorAgentModels = merged
				}
			}

			// Web-search enable + optional domain allowlist (no DB column)
			if matches := webSearchPattern.FindStringSubmatch(c.Code); len(matches) > 1 {
				v := strings.ToLower(matches[1])
				c.WebSearchEnabled = v == "enabled" || v == "true"
			}
			// Confirmation-timeout override (no DB column). Accepts the same
			// duration shapes as conversation-ttl; invalid values keep the 2m
			// default rather than poisoning every confirm question.
			if matches := confirmationTimeoutPattern.FindStringSubmatch(c.Code); len(matches) > 1 {
				if wait, err := parseConversationTTL(matches[1]); err == nil && wait > 0 {
					c.ConfirmationTimeout = wait
				}
			}
			// Response-cache opt-in (no DB column)
			if matches := responseCachePattern.FindStringSubmatch(c.Code); len(matches) > 1 {
				c.ResponseCacheEnabled = matches[1] == "true"
			}
			if matches := webSearchDomainsPattern.FindStringSubmatch(c.Code); len(matches) > 1 {
				raw := strings.TrimSpace(matches[1])
				if raw != "" {
					for _, d := range strings.Split(raw, ",") {
						d = strings.TrimSpace(d)
						d = strings.TrimPrefix(d, "https://")
						d = strings.TrimPrefix(d, "http://")
						d = strings.TrimSpace(d)
						if d != "" {
							c.WebSearchDomains = append(c.WebSearchDomains, d)
						}
					}
				}
			}
		}
	}
}

// QualifiedTable represents a table with its schema
type QualifiedTable struct {
	Schema string
	Table  string
}

// ParseQualifiedTables extracts schema and table from allowed-tables annotation.
// Tables can be specified as "table" (defaults to public schema) or "schema.table".
// Returns a list of qualified tables.
func ParseQualifiedTables(allowedTables []string, defaultSchema string) []QualifiedTable {
	if defaultSchema == "" {
		defaultSchema = "public"
	}

	result := make([]QualifiedTable, 0, len(allowedTables))
	for _, table := range allowedTables {
		if strings.Contains(table, ".") {
			parts := strings.SplitN(table, ".", 2)
			result = append(result, QualifiedTable{
				Schema: parts[0],
				Table:  parts[1],
			})
		} else {
			result = append(result, QualifiedTable{
				Schema: defaultSchema,
				Table:  table,
			})
		}
	}
	return result
}

// GroupTablesBySchema groups qualified tables by schema for efficient filtering.
// Returns a map of schema -> []table names.
func GroupTablesBySchema(tables []QualifiedTable) map[string][]string {
	result := make(map[string][]string)
	for _, qt := range tables {
		result[qt.Schema] = append(result[qt.Schema], qt.Table)
	}
	return result
}

// HasMCPTools returns true if the chatbot has MCP tools configured
func (c *Chatbot) HasMCPTools() bool {
	return len(c.MCPTools) > 0
}

// AccessLevel defines the level of access a chatbot has to a knowledge base
type AccessLevel string

const (
	// AccessLevelFull - chatbot can retrieve all chunks from the KB
	AccessLevelFull AccessLevel = "full"
	// AccessLevelFiltered - chatbot retrieves chunks matching filter_expression
	AccessLevelFiltered AccessLevel = "filtered"
	// AccessLevelTiered - chatbot retrieves based on priority ordering
	AccessLevelTiered AccessLevel = "tiered"
)

// DefaultTraceIDGenerator implements trace ID generation
type DefaultTraceIDGenerator struct{}

// NewTraceIDGenerator creates a new trace ID generator
func NewTraceIDGenerator() *DefaultTraceIDGenerator {
	return &DefaultTraceIDGenerator{}
}

// GenerateTraceID generates a unique trace ID
func (t *DefaultTraceIDGenerator) GenerateTraceID() string {
	return fmt.Sprintf("trace_%x", uuid.New().String())
}

// GenerateSpanID generates a unique span ID
func (t *DefaultTraceIDGenerator) GenerateSpanID() string {
	return fmt.Sprintf("span_%x", uuid.New().String())
}
