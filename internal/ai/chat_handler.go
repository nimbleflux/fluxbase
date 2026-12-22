package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"

	"github.com/nimbleflux/fluxbase/internal/ai/integrations"
	"github.com/nimbleflux/fluxbase/internal/auth"
	"github.com/nimbleflux/fluxbase/internal/config"
	"github.com/nimbleflux/fluxbase/internal/database"
	"github.com/nimbleflux/fluxbase/internal/logging"
	"github.com/nimbleflux/fluxbase/internal/mcp"
	"github.com/nimbleflux/fluxbase/internal/observability"
)

// chatLimiter is the quota surface a chat turn consumes. The in-memory
// ChatbotLimiter serves single-instance deployments; the store-backed one
// in chatbot_limiter_store.go serves multi-replica deployments through the
// configured ratelimit backend (memory, PostgreSQL or Redis).
type chatLimiter interface {
	WithinRateLimit(chatbotID, userID string, limit int) bool
	CheckRateLimit(chatbotID, userID string, limit int) bool
	WithinDailyRequestLimit(chatbotID, userID string, limit int) bool
	CheckDailyRequestLimit(chatbotID, userID string, limit int) bool
	CheckDailyTokenBudget(chatbotID, userID string, budget, tokensToAdd int) bool
	AddTokenUsage(chatbotID, userID string, tokens int)
	GetDailyUsage(chatbotID, userID string, requestsLimit, tokensLimit int) DailyUsage
}

// ChatHandler handles WebSocket chat connections
type ChatHandler struct {
	storage         *Storage
	conversations   *ConversationManager
	schemaBuilder   *SchemaBuilder
	executor        *Executor
	auditLogger     *AuditLogger
	toolAuditLogger *ToolAuditLogger
	ragService      *RAGService
	loggingService  *logging.Service
	metrics         *observability.Metrics
	config          *config.AIConfig
	providers       map[string]Provider
	// defaultProviderID is the cache key of the provider that was resolved
	// as the instance default. It is empty until the default is first
	// resolved, and InvalidateProvider clears it on every call: any provider
	// mutation may have changed which provider is the default, and the next
	// default lookup then re-reads storage (one cheap query) instead of
	// serving the previous default until the process restarts.
	defaultProviderID string
	providersMu       sync.RWMutex
	limiter           chatLimiter
	// embeddingService is retained for the response cache question
	// embeddings; may be nil when vector search is not configured.
	embeddingService *EmbeddingService
	// responseCache is the optional semantic response cache store. nil when
	// the cache is not configured.
	responseCache *ResponseCacheStore
	// MCP integration
	mcpExecutor *MCPToolExecutor
	// Tool integrations (Web Agent). nil when AI is disabled or no
	// integrations are configured — the supervisor silently excludes
	// "web" from the route in that case.
	integrationsStorage *integrations.Storage
}

// NewChatHandler creates a new chat handler
func NewChatHandler(
	db *database.Connection,
	storage *Storage,
	conversations *ConversationManager,
	metrics *observability.Metrics,
	cfg *config.AIConfig,
	embeddingService *EmbeddingService,
	loggingService *logging.Service,
) *ChatHandler {
	// Initialize RAG service if embedding is available
	var ragService *RAGService
	if embeddingService != nil {
		kbStorage := NewKnowledgeBaseStorage(db)
		// Initialize knowledge graph and entity extractor for graph-boosted
		// search. The extractor defaults to rules; SetEntityExtractor upgrades
		// it to the strategy-aware dispatcher.
		knowledgeGraph := NewKnowledgeGraph(kbStorage)
		ragService = NewRAGService(kbStorage, embeddingService, knowledgeGraph, NewRuleBasedExtractor())
	}

	return &ChatHandler{
		storage:          storage,
		conversations:    conversations,
		schemaBuilder:    NewSchemaBuilder(db),
		executor:         NewExecutor(db, metrics, cfg.MaxRowsPerQuery, cfg.QueryTimeout),
		auditLogger:      NewAuditLogger(db),
		toolAuditLogger:  NewToolAuditLogger(db),
		ragService:       ragService,
		loggingService:   loggingService,
		metrics:          metrics,
		config:           cfg,
		providers:        make(map[string]Provider),
		limiter:          NewChatbotLimiter(),
		embeddingService: embeddingService,
	}
}

// SetChatLimiter replaces the handler's quota limiter. The AI module calls
// it with the store-backed limiter when a ratelimit backend is configured,
// so per-user quotas survive restarts and are shared across replicas.
func (h *ChatHandler) SetChatLimiter(limiter chatLimiter) {
	if limiter != nil {
		h.limiter = limiter
	}
}

// SetSettingsResolver sets the settings resolver for template variable resolution in system prompts
func (h *ChatHandler) SetSettingsResolver(resolver *SettingsResolver) {
	h.schemaBuilder.SetSettingsResolver(resolver)
}

// SetReranker wires an optional reranker into the chat RAG path.
func (h *ChatHandler) SetReranker(reranker Reranker, topN int) {
	if h.ragService != nil {
		h.ragService.SetReranker(reranker, topN)
	}
}

// SetResponseCache wires the optional semantic response cache store. nil
// (the default) disables response caching regardless of chatbot opt-in.
func (h *ChatHandler) SetResponseCache(store *ResponseCacheStore) {
	h.responseCache = store
}

// SetEntityExtractor upgrades the RAG path's entity extractor (used for
// query-time graph-boost extraction) to a strategy-aware implementation.
func (h *ChatHandler) SetEntityExtractor(extractor EntityExtractor) {
	if h.ragService != nil && extractor != nil {
		h.ragService.entityExtractor = extractor
	}
}

// SetIntegrationsStorage wires the tool integrations storage (Tavily,
// future Brave/Jina) into the chat handler. The supervisor's Web Agent
// reads from this to resolve credentials at turn start. nil-safe — when
// never called, the Web Agent is silently excluded from routes.
func (h *ChatHandler) SetIntegrationsStorage(s *integrations.Storage) {
	h.integrationsStorage = s
}

// SetMCPToolRegistry sets the MCP tool registry for MCP-enabled chatbots
func (h *ChatHandler) SetMCPToolRegistry(registry *mcp.ToolRegistry) {
	if registry != nil {
		h.mcpExecutor = NewMCPToolExecutor(registry)
	}
}

// SetMCPResources sets the MCP resource registry for schema fetching
func (h *ChatHandler) SetMCPResources(resources MCPResourceReader) {
	h.schemaBuilder.SetMCPResources(resources)
}

// InvalidateProvider drops a cached provider so the next request reloads it
// from the database. Called by the admin Handler when a provider is mutated
// (config update, deletion, default change). Without this, rotated API keys
// and changed models never take effect for the chat path.
//
// It also forgets which cached provider was the default. Setting a new
// default only invalidates that provider's own entry, so the previous default
// would otherwise stay cached and keep serving every chatbot without a
// provider of its own.
func (h *ChatHandler) InvalidateProvider(providerID string) {
	if providerID == "" {
		return
	}
	h.providersMu.Lock()
	delete(h.providers, providerID)
	h.defaultProviderID = ""
	h.providersMu.Unlock()
}

// GetRAGService returns the RAG service (may be nil if not initialized)
func (h *ChatHandler) GetRAGService() *RAGService {
	return h.ragService
}

// ResolveChatbotTemplates resolves template variables in chatbot annotation values.
// This resolves {{key}}, {{user:key}}, and {{system:key}} placeholders in fields
// like HTTPAllowedDomains that are parsed from annotations.
func (h *ChatHandler) ResolveChatbotTemplates(ctx context.Context, chatbot *Chatbot, userID *string) error {
	resolver := h.schemaBuilder.GetSettingsResolver()
	if resolver == nil {
		return nil
	}

	// Convert userID string to uuid.UUID pointer for resolver
	var userUUID *uuid.UUID
	if userID != nil && *userID != "" {
		parsed, err := uuid.Parse(*userID)
		if err == nil {
			userUUID = &parsed
		}
	}

	// Resolve HTTP allowed domains
	if len(chatbot.HTTPAllowedDomains) > 0 {
		resolved := make([]string, 0, len(chatbot.HTTPAllowedDomains))
		for _, domain := range chatbot.HTTPAllowedDomains {
			if strings.Contains(domain, "{{") {
				resolvedDomain, err := resolver.ResolveTemplate(ctx, domain, userUUID)
				if err != nil {
					return fmt.Errorf("failed to resolve template in http-allowed-domains: %w", err)
				}
				// Only add non-empty resolved values
				if resolvedDomain != "" {
					resolved = append(resolved, resolvedDomain)
				}
			} else {
				resolved = append(resolved, domain)
			}
		}
		chatbot.HTTPAllowedDomains = resolved
	}

	return nil
}

// ClientMessage represents a message from the client
type ClientMessage struct {
	Type              string `json:"type"`
	Chatbot           string `json:"chatbot,omitempty"`
	Namespace         string `json:"namespace,omitempty"`
	ConversationID    string `json:"conversation_id,omitempty"`
	Content           string `json:"content,omitempty"`
	ImpersonateUserID string `json:"impersonate_user_id,omitempty"` // Admin-only: test as this user
	// ConfirmationID and Approve answer a confirmation_required event.
	ConfirmationID string `json:"confirmation_id,omitempty"`
	Approve        *bool  `json:"approve,omitempty"`
	// PageContext is the optional page-context string sent per-message by
	// clients that embed a single chatbot across multiple app pages. When
	// present, the supervisor looks up the matching PageProfile (if any)
	// and uses it to bias routing and override per-page config. Missing or
	// unknown values fall back to the chatbot's global config.
	PageContext string `json:"page_context,omitempty"`
}

// ServerMessage represents a message to the client
type ServerMessage struct {
	Type           string           `json:"type"`
	ConversationID string           `json:"conversation_id,omitempty"`
	MessageID      string           `json:"message_id,omitempty"`
	Chatbot        string           `json:"chatbot,omitempty"`
	Step           string           `json:"step,omitempty"`
	Message        string           `json:"message,omitempty"`
	Delta          string           `json:"delta,omitempty"`
	Query          string           `json:"query,omitempty"`
	Summary        string           `json:"summary,omitempty"`
	RowCount       int              `json:"row_count,omitempty"`
	Data           []map[string]any `json:"data,omitempty"`
	Usage          *UsageStats      `json:"usage,omitempty"`
	// Cached is true on done events whose answer was served from the
	// semantic response cache (@fluxbase:response-cache chatbots).
	Cached bool `json:"cached,omitempty"`
	// MatchedIntentRules surfaces the intent rules that fired for this turn
	// (Add 5). Empty/omitted when no rules match or no rules are configured.
	MatchedIntentRules []MatchedIntentRule `json:"matched_intent_rules,omitempty"`
	// Truncated is true on done events whose answer stopped at the model's
	// token limit rather than finishing (finish_reason=length). The text is
	// what the model produced; a client can offer "continue".
	Truncated bool `json:"truncated,omitempty"`
	// Verify is set on done events of investigative turns: the verifier's
	// verdict on the answer's language and grounding, and whether a failed
	// verdict was repaired. Omitted when the turn was not verified.
	Verify *VerifySummary `json:"verify,omitempty"`
	// DailyQuota carries the per-user remaining quota snapshot at turn end
	// (Ask 2). Omitted when no daily limits are configured for the chatbot.
	DailyQuota *DailyQuotaSnapshot `json:"daily_quota,omitempty"`
	// AgentTransition is set on agent_transition event types, emitted by
	// the supervisor graph when one agent hands off to another. Optional
	// observability for clients that want to render the routing flow.
	AgentTransition *AgentTransition `json:"agent_transition,omitempty"`
	// Agent names the currently-active specialist in agent_transition /
	// agent_complete events.
	Agent string `json:"agent,omitempty"`
	// PageContext echoes the page_context string from the client's message
	// back in agent_transition events, so multi-page clients can correlate.
	PageContext string `json:"page_context,omitempty"`
	// AgentThought carries one piece of agent reasoning (routing plan,
	// streamed thought chunk, tool call decision, tool result summary).
	// Emitted as agent_thought events; clients render them as the
	// thought-process stream alongside the final response. Suppressed
	// when chatbot.ShowReasoning is false (only reasoning kind —
	// tool_call/tool_result events still emit so users see actions).
	AgentThought *AgentThought `json:"agent_thought,omitempty"`
	// Confirmation is set on confirmation_required events: the tool call a
	// specialist wants to run and will run only once the client answers it
	// with a confirm message. Sent only for chatbots that opted in.
	Confirmation *ConfirmationRequest `json:"confirmation,omitempty"`
	Error        string               `json:"error,omitempty"`
	Code         string               `json:"code,omitempty"`
	// Detail is the underlying cause of an error, sent to instance admins
	// only (see errorWithDetail). Omitted for everyone else.
	Detail string `json:"detail,omitempty"`
}

// DailyQuotaSnapshot is a point-in-time view of the per-user daily counters
// for a chatbot. Surfaced in the done event so clients can render
// "X requests/tokens left today" without an extra round-trip.
type DailyQuotaSnapshot struct {
	Requests Quota  `json:"requests"`
	Tokens   Quota  `json:"tokens"`
	ResetsAt string `json:"resets_at,omitempty"` // RFC3339; empty when unknown
}

// Quota is one counter half of a DailyQuotaSnapshot.
type Quota struct {
	Used  int `json:"used"`
	Limit int `json:"limit"`
}

// ChatContext holds the context for a chat session: one WebSocket
// connection and everything that runs on it.
//
// A connection reads on one goroutine and generates on another, so the
// turn in flight can be cancelled while the read loop keeps reading. The
// fields below are either set once before the loop starts or guarded by
// the connection's own sequencing: the identity fields change only in
// start_chat, which runs on the same worker as the turns, between two of
// them.
type ChatContext struct {
	Conn          *websocket.Conn
	UserID        *string
	Role          string
	Claims        *auth.TokenClaims
	IPAddress     string
	UserAgent     string
	Conversations map[string]*ConversationState
	ActiveChatbot *Chatbot

	// Ctx lives as long as the connection. Cancel ends it, and with it every
	// turn derived from it: the client disconnected, or a write failed.
	Ctx    context.Context
	Cancel context.CancelFunc

	// writes are serialised because the read loop answers some messages
	// while a turn streams its events.
	writeMu sync.Mutex
	// gone is set by the first failed write. Later sends are dropped rather
	// than written to a connection that is no longer there.
	gone atomic.Bool
	// turnFinished is set when the running turn sent its last event.
	turnFinished atomic.Bool

	turnMu sync.Mutex
	// turn is the generation in flight, nil when the connection is idle.
	turn *inFlightTurn

	confirmMu     sync.Mutex
	confirmations map[string]chan bool
}

// HandleWebSocket handles a WebSocket chat connection upgrade
func (h *ChatHandler) HandleWebSocket(c fiber.Ctx) error {
	// Check if WebSocket upgrade
	if !websocket.IsWebSocketUpgrade(c) {
		return fiber.ErrUpgradeRequired
	}

	// Upgrade to WebSocket
	return websocket.New(h.handleConnection)(c)
}

// maxMessageSize is the cap on one inbound chat message in bytes.
func (h *ChatHandler) maxMessageSize() int64 {
	if h.config != nil {
		return h.config.GetChatMaxMessageSize()
	}
	return config.DefaultAIChatMaxMessageSize
}

// inFlightTurn is the generation currently running on a connection.
type inFlightTurn struct {
	conversationID string
	cancel         context.CancelFunc
	// done is closed once the turn's handler has returned.
	done chan struct{}
}

// cancelTurn cancels the turn in flight when it matches conversationID (any
// turn when that is empty), and reports whether there was one.
func (c *ChatContext) cancelTurn(conversationID string) bool {
	c.turnMu.Lock()
	turn := c.turn
	c.turnMu.Unlock()
	if turn == nil || (conversationID != "" && turn.conversationID != conversationID) {
		return false
	}
	turn.cancel()
	return true
}

func (c *ChatContext) setTurn(turn *inFlightTurn) {
	c.turnMu.Lock()
	c.turn = turn
	c.turnMu.Unlock()
}

// maxQueuedMessages is how many messages one connection may have waiting
// behind the turn in flight. They run in order, as they did when the read
// loop handled each one before reading the next; beyond this a message is
// refused instead of buffered.
const maxQueuedMessages = 4

// writeWait bounds one WebSocket write. A client that stopped reading must
// not hold a turn, and with it the connection's write lock, forever.
const writeWait = 15 * time.Second

// handleConnection handles an individual WebSocket connection
func (h *ChatHandler) handleConnection(c *websocket.Conn) {
	// Cap inbound message size so one large message cannot exhaust server
	// memory; the websocket library applies no limit of its own. A message
	// over the cap fails the read and the library closes with 1009.
	c.SetReadLimit(h.maxMessageSize())

	// The websocket wrapper runs this handler on a hijacked connection and
	// tells the HTTP server to leave hijacked connections alone, so nothing
	// closes the socket once the handler returns. Until now nothing did:
	// every chat connection that ended, by the client closing it or by a
	// failed read, stayed half-open on the server until the process did.
	defer func() {
		_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(writeWait))
		_ = c.Close()
	}()

	h.serveConnection(c, h.newChatContext(c))
}

// newChatContext builds the connection's context from the auth middleware's
// locals. It is separate from serveConnection so tests can supply their own.
func (h *ChatHandler) newChatContext(c *websocket.Conn) *ChatContext {
	ctx, cancel := context.WithCancel(context.Background())

	if tenantID := extractStringDefault(c.Locals("tenant_id"), ""); tenantID != "" {
		ctx = database.ContextWithTenant(ctx, tenantID)
	}

	// Extract auth context from locals (set by auth middleware).
	// rls_role is only present for client-key/service-key requests; JWT
	// requests (OptionalAuth) carry user_role + jwt_claims instead, so the
	// database role is derived from those with the same mapping the REST
	// path uses. Without this, JWT-authenticated chat users executed SQL
	// as the anon database role.
	claims, _ := c.Locals("jwt_claims").(*auth.TokenClaims)

	return &ChatContext{
		Conn:          c,
		Ctx:           ctx,
		Cancel:        cancel,
		UserID:        extractString(c.Locals("user_id")),
		Role:          ResolveDatabaseRole(c.Locals("rls_role"), c.Locals("user_role")),
		Claims:        claims,
		IPAddress:     c.RemoteAddr().String(),
		UserAgent:     c.Headers("User-Agent"),
		Conversations: make(map[string]*ConversationState),
	}
}

// serveConnection reads client messages for as long as the connection lasts.
//
// Reading and generating run on separate goroutines. The read loop only
// reads: it queues messages and start_chat for the turn worker, which runs
// them one at a time in order, and answers cancel and confirm itself. That
// is what makes cancellation and a client disconnect visible while a turn is
// waiting on the provider, and it keeps every write to the socket ordered.
//
// serveConnection returns only after the worker has stopped, because the
// caller reuses the connection object once it does.
func (h *ChatHandler) serveConnection(c *websocket.Conn, chatCtx *ChatContext) {
	log.Info().
		Interface("user_id", chatCtx.UserID).
		Str("role", chatCtx.Role).
		Msg("AI WebSocket connection established")

	if h.metrics != nil {
		h.metrics.UpdateAIWebSocketConnections(1)
	}

	queue := make(chan *ClientMessage, maxQueuedMessages)
	workerDone := make(chan struct{})
	go h.turnWorker(chatCtx, queue, workerDone)
	stopKeepalive := h.startKeepalive(c, chatCtx)
	// Stopped in reverse order: pings, then the counter, then the worker.
	// Cancelling the connection's context stops the worker wherever it is.
	defer func() {
		chatCtx.Cancel()
		<-workerDone
		log.Info().Interface("user_id", chatCtx.UserID).Msg("AI WebSocket connection closed")
	}()
	defer func() {
		if h.metrics != nil {
			h.metrics.UpdateAIWebSocketConnections(-1)
		}
	}()
	defer stopKeepalive()

	for {
		_, msgBytes, err := c.ReadMessage()
		if err != nil {
			switch {
			case isExpectedClose(err):
			case isPingTimeout(err):
				log.Info().Interface("user_id", chatCtx.UserID).Msg("AI WebSocket connection closed: the client stopped answering pings")
			default:
				log.Error().Err(err).Msg("Error reading WebSocket message")
			}
			return
		}

		var msg ClientMessage
		if err := json.Unmarshal(msgBytes, &msg); err != nil {
			h.sendError(chatCtx, "", "INVALID_MESSAGE", "Invalid message format")
			continue
		}

		switch msg.Type {
		case "start_chat", "message":
			// Same worker, so a chat started while a turn runs waits for it,
			// and a message sent before its turn ended is not refused.
			select {
			case queue <- &msg:
			case <-chatCtx.Ctx.Done():
				return
			}
		case "cancel":
			h.handleCancel(chatCtx, &msg, queue)
		case "confirm":
			h.handleConfirm(chatCtx, &msg)
		default:
			h.sendError(chatCtx, msg.ConversationID, "UNKNOWN_TYPE", "Unknown message type")
		}
	}
}

// isExpectedClose reports whether a read error is the client closing the
// connection normally, which is not something to log as an error.
func isExpectedClose(err error) bool {
	return websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway)
}

// turnWorker runs queued messages and chat starts one at a time, in order,
// until the connection's context ends.
func (h *ChatHandler) turnWorker(chatCtx *ChatContext, queue <-chan *ClientMessage, done chan<- struct{}) {
	defer close(done)
	for {
		var msg *ClientMessage
		select {
		case <-chatCtx.Ctx.Done():
			return
		case msg = <-queue:
		}

		switch msg.Type {
		case "start_chat":
			h.handleStartChat(chatCtx, msg)
		case "message":
			h.runTurn(chatCtx, msg)
		}
	}
}

// runTurn runs one user message with a context of its own, so that cancel
// stops this turn and nothing else.
func (h *ChatHandler) runTurn(chatCtx *ChatContext, msg *ClientMessage) {
	ctx, cancel := context.WithCancel(chatCtx.Ctx)
	defer cancel()

	turn := &inFlightTurn{conversationID: msg.ConversationID, cancel: cancel, done: make(chan struct{})}
	chatCtx.setTurn(turn)
	chatCtx.turnFinished.Store(false)
	defer func() {
		chatCtx.setTurn(nil)
		close(turn.done)
	}()

	started := time.Now()
	h.handleTurn(ctx, chatCtx, msg)

	// A cancelled turn ends where it noticed the cancellation. When that is
	// a provider call returning an error, the handler leaves without a last
	// event, and the client would be left waiting on an open socket; the
	// turn is closed here instead. A connection that ended needs no event.
	if ctx.Err() != nil && chatCtx.Ctx.Err() == nil && !chatCtx.turnFinished.Load() {
		if h.metrics != nil && chatCtx.ActiveChatbot != nil {
			h.metrics.RecordAIChatRequest(chatCtx.ActiveChatbot.Name, "cancelled", time.Since(started))
		}
		h.send(chatCtx, ServerMessage{Type: "cancelled", ConversationID: msg.ConversationID})
	}
}

// handleTurn runs handleMessage and turns a panic in it into an error event.
// The turn runs on its own goroutine, where a panic would otherwise take the
// whole server down over one chatbot's bad configuration.
func (h *ChatHandler) handleTurn(ctx context.Context, chatCtx *ChatContext, msg *ClientMessage) {
	defer func() {
		if r := recover(); r != nil {
			err := fmt.Errorf("chat turn panicked: %v", r)
			log.Error().Err(err).
				Str("conversation_id", msg.ConversationID).
				Bytes("stack", debug.Stack()).
				Msg("Recovered from a panic in a chat turn")
			chatCtx.turnFinished.Store(true)
			h.sendErrorWithDetail(chatCtx, msg.ConversationID, "INTERNAL_ERROR", "The turn failed on the server", err)
		}
	}()
	h.handleMessage(ctx, chatCtx, msg)
}

// handleCancel handles cancellation of a generation.
//
// The turn in flight stops and says so with its own cancelled event once it
// has; the connection stays open for the next message. Messages of the same
// conversation still waiting to run are dropped, and so is the rest of the
// queue when the cancel names no conversation.
func (h *ChatHandler) handleCancel(chatCtx *ChatContext, msg *ClientMessage, queue chan *ClientMessage) {
	dropQueued(queue, msg.ConversationID)
	if chatCtx.cancelTurn(msg.ConversationID) {
		return
	}
	h.send(chatCtx, ServerMessage{Type: "cancelled", ConversationID: msg.ConversationID})
}

// dropQueued removes queued messages of conversationID (all of them when it
// is empty). The worker may have taken one meanwhile; that one still runs.
func dropQueued(queue chan *ClientMessage, conversationID string) {
	var kept []*ClientMessage
	for {
		var msg *ClientMessage
		select {
		case msg = <-queue:
		default:
			for _, m := range kept {
				select {
				case queue <- m:
				default:
				}
			}
			return
		}
		if conversationID != "" && msg.ConversationID != conversationID {
			kept = append(kept, msg)
		}
	}
}

// handleStartChat handles starting a new chat session
func (h *ChatHandler) handleStartChat(chatCtx *ChatContext, msg *ClientMessage) {
	ctx := chatCtx.Ctx

	namespace := msg.Namespace
	if namespace == "" {
		namespace = "default"
	}

	// Get chatbot
	chatbot, err := h.storage.GetChatbotByName(ctx, namespace, msg.Chatbot)
	if err != nil {
		log.Error().Err(err).Str("chatbot", msg.Chatbot).Msg("Failed to get chatbot")
		h.sendError(chatCtx, "", "CHATBOT_ERROR", "Failed to get chatbot")
		return
	}

	if chatbot == nil || !chatbot.Enabled {
		h.sendError(chatCtx, "", "CHATBOT_NOT_FOUND", "Chatbot not found or disabled")
		return
	}

	// Handle admin impersonation
	if msg.ImpersonateUserID != "" {
		// Only instance admins can impersonate. The gate accepts the role
		// from either the resolved database role (service-key paths) or the
		// raw JWT claims (dashboard instance_admin JWTs, whose role maps to
		// service_role at the database level).
		if !isInstanceAdminPrincipal(chatCtx) {
			h.sendError(chatCtx, "", "FORBIDDEN", "Only admins can impersonate users")
			return
		}

		// Verify the impersonated user exists
		exists, verifyErr := h.storage.UserExists(ctx, msg.ImpersonateUserID)
		if verifyErr != nil {
			log.Error().Err(verifyErr).Str("user_id", msg.ImpersonateUserID).Msg("Failed to verify user")
			h.sendError(chatCtx, "", "USER_ERROR", "Failed to verify user")
			return
		}
		if !exists {
			h.sendError(chatCtx, "", "USER_NOT_FOUND", "User not found")
			return
		}

		// Log admin ID before overriding
		adminID := "unknown"
		if chatCtx.UserID != nil {
			adminID = *chatCtx.UserID
		}

		// Swap the context wholesale to the impersonated user so downstream
		// role checks (RequireRoles, RLS claims) evaluate the target user,
		// not the admin.
		impersonatedID := msg.ImpersonateUserID
		chatCtx.UserID = &impersonatedID
		chatCtx.Role = "authenticated" // Impersonated users run as authenticated, not admin
		if chatCtx.Claims != nil {
			swapped := *chatCtx.Claims
			swapped.UserID = impersonatedID
			swapped.Role = "authenticated"
			swapped.SessionID = ""
			swapped.ImpersonatedBy = adminID
			chatCtx.Claims = &swapped
		}

		log.Info().
			Str("admin_id", adminID).
			Str("impersonated_user_id", msg.ImpersonateUserID).
			Msg("Admin impersonating user for chatbot test")
	}

	// Check access control
	if !chatbot.AllowUnauthenticated && chatCtx.UserID == nil {
		h.sendError(chatCtx, "", "AUTH_REQUIRED", "Authentication required")
		return
	}

	// Check role-based access control
	if len(chatbot.RequireRoles) > 0 && chatCtx.Claims != nil {
		if !hasRequiredRole(chatCtx.Claims, chatbot.RequireRoles) {
			h.sendError(chatCtx, "", "FORBIDDEN", "Insufficient role to access this chatbot")
			return
		}
	}

	// Determine user identifier for rate limiting
	userIdentifier := rateLimitIdentifier(chatCtx)

	// A chatbot's limits count requests, and a request is a user message.
	// Starting a chat only checks that a message would still be allowed, so
	// the user learns early that they are out of quota; the message that
	// follows is the one that is counted (see handleMessage). Counting here
	// as well charged two requests per question.
	if !h.limiter.WithinRateLimit(chatbot.ID, userIdentifier, chatbot.RateLimitPerMinute) {
		h.sendError(chatCtx, "", "RATE_LIMITED", "Rate limit exceeded. Please try again later.")
		return
	}
	if !h.limiter.WithinDailyRequestLimit(chatbot.ID, userIdentifier, chatbot.DailyRequestLimit) {
		h.sendError(chatCtx, "", "DAILY_LIMIT", "Daily request limit exceeded.")
		return
	}

	// Resume existing conversation or create new
	var state *ConversationState
	if msg.ConversationID != "" {
		state, err = h.conversations.GetConversation(ctx, msg.ConversationID)
		if err != nil {
			log.Error().Err(err).Msg("Failed to get conversation")
		}
		// Ownership check: a caller may only resume their own conversation
		// (both sides empty = anonymous chatbot + anonymous caller, allowed).
		if state != nil && !conversationOwnedBy(state, chatCtx.UserID) {
			log.Warn().
				Str("conversation_id", msg.ConversationID).
				Msg("Conversation resume rejected: caller does not own conversation")
			h.sendError(chatCtx, "", "FORBIDDEN", "Conversation not found")
			return
		}
	}

	if state == nil {
		state, err = h.conversations.CreateConversation(ctx, chatbot, chatCtx.UserID, nil)
		if err != nil {
			log.Error().Err(err).Msg("Failed to create conversation")
			h.sendError(chatCtx, "", "CONVERSATION_ERROR", "Failed to create conversation")
			return
		}
	}

	chatCtx.ActiveChatbot = chatbot
	chatCtx.Conversations[state.ID] = state

	// Send confirmation
	h.send(chatCtx, ServerMessage{
		Type:           "chat_started",
		ConversationID: state.ID,
		Chatbot:        chatbot.Name,
	})

	log.Debug().
		Str("conversation_id", state.ID).
		Str("chatbot", chatbot.Name).
		Msg("Chat session started")
}

// Helper methods

func (h *ChatHandler) send(chatCtx *ChatContext, msg ServerMessage) {
	if chatCtx == nil || chatCtx.Conn == nil || chatCtx.gone.Load() {
		return
	}
	data, err := json.Marshal(msg)
	if err != nil {
		log.Error().Err(err).Msg("Failed to marshal server message")
		return
	}

	chatCtx.writeMu.Lock()
	defer chatCtx.writeMu.Unlock()
	if chatCtx.gone.Load() { // a write that ran while this one waited for the lock failed
		return
	}
	_ = chatCtx.Conn.SetWriteDeadline(time.Now().Add(writeWait))
	if err := chatCtx.Conn.WriteMessage(websocket.TextMessage, data); err != nil {
		// The peer is gone: stop reading (which stops every turn derived
		// from the connection) and drop what is still being generated.
		chatCtx.gone.Store(true)
		log.Error().Err(err).Msg("Failed to send WebSocket message")
		chatCtx.Cancel()
		_ = chatCtx.Conn.Close()
	}
}

// sendDone sends a turn's last event. runTurn reads the flag to tell a turn
// that ended from one that was cut short without a last event.
func (h *ChatHandler) sendDone(chatCtx *ChatContext, msg ServerMessage) {
	msg.Type = "done"
	chatCtx.turnFinished.Store(true)
	h.send(chatCtx, msg)
}

func (h *ChatHandler) sendError(chatCtx *ChatContext, conversationID, code, message string) {
	h.send(chatCtx, ServerMessage{
		Type:           "error",
		ConversationID: conversationID,
		Code:           code,
		Error:          message,
	})
}

// maxErrorDetailRunes caps the detail sent with an error.
const maxErrorDetailRunes = 2000

// errorWithDetail is the message for a request that failed on the server's
// side. Instance admins also get the underlying error, which is what tells an
// account out of credit from a model that refuses function calls or a key
// that no longer works. Other users get the generic message only: a
// provider's error can name the model, the account and a masked key.
func errorWithDetail(conversationID, code, message string, err error, instanceAdmin bool) ServerMessage {
	msg := ServerMessage{
		Type:           "error",
		ConversationID: conversationID,
		Code:           code,
		Error:          message,
	}
	if instanceAdmin && err != nil {
		msg.Detail = errorDetail(err)
	}
	return msg
}

// errorDetail returns err's text, cut to maxErrorDetailRunes on a character
// boundary.
func errorDetail(err error) string {
	runes := []rune(err.Error())
	if len(runes) <= maxErrorDetailRunes {
		return string(runes)
	}
	return string(runes[:maxErrorDetailRunes]) + "…"
}

// sendErrorWithDetail sends a generic error to the client, with the cause
// attached when the client is an instance admin.
func (h *ChatHandler) sendErrorWithDetail(chatCtx *ChatContext, conversationID, code, message string, err error) {
	h.send(chatCtx, errorWithDetail(conversationID, code, message, err, isInstanceAdminPrincipal(chatCtx)))
}

func (h *ChatHandler) sendProgress(chatCtx *ChatContext, conversationID, step, message string) {
	h.send(chatCtx, ServerMessage{
		Type:           "progress",
		ConversationID: conversationID,
		Step:           step,
		Message:        message,
	})
}

// Helper functions

func extractString(v interface{}) *string {
	if v == nil {
		return nil
	}
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

func extractStringDefault(v interface{}, defaultVal string) string {
	if v == nil {
		return defaultVal
	}
	if s, ok := v.(string); ok {
		return s
	}
	return defaultVal
}

// ResolveDatabaseRole derives the PostgreSQL role for a WebSocket connection
// from the auth middleware locals. Client-key and service-key authentication
// set rls_role directly (already a database role); JWT authentication
// (OptionalAuth) only sets user_role + jwt_claims, so the role is mapped with
// the same semantics as the REST path's middleware mapper. Falls back to
// "anon" only when no identity is present at all.
func ResolveDatabaseRole(rlsRole, userRole interface{}) string {
	if s, ok := rlsRole.(string); ok && s != "" {
		return s
	}
	if s, ok := userRole.(string); ok && s != "" {
		return mapAppRoleToDatabaseRole(s)
	}
	return "anon"
}

// mapAppRoleToDatabaseRole mirrors internal/middleware's application-role to
// database-role mapping (kept local because the middleware mapper is
// unexported and internal/middleware must not gain an ai dependency).
func mapAppRoleToDatabaseRole(appRole string) string {
	switch appRole {
	case "service_role", "instance_admin":
		// Instance admins are Fluxbase platform admins and get full data access
		return "service_role"
	case "tenant_service":
		return "tenant_service"
	case "tenant_admin":
		// Tenant admins respect RLS with tenant context from the JWT claims
		return "authenticated"
	case "anon", "":
		return "anon"
	default:
		// admin, user, authenticated, moderator, etc.
		return "authenticated"
	}
}

// isInstanceAdminPrincipal reports whether the connection is authenticated as
// an instance admin. Checks both the resolved database role (service-key
// paths where rls_role carries the app role) and the raw JWT claims
// (dashboard instance_admin JWTs, which map to service_role at the DB level).
func isInstanceAdminPrincipal(chatCtx *ChatContext) bool {
	if chatCtx == nil {
		return false
	}
	if chatCtx.Role == "instance_admin" {
		return true
	}
	return chatCtx.Claims != nil && chatCtx.Claims.Role == "instance_admin"
}

// conversationOwnedBy reports whether the caller may resume the conversation.
// Ownership matches when the conversation's user ID equals the caller's;
// both empty (anonymous chatbot, anonymous caller) is allowed.
func conversationOwnedBy(state *ConversationState, callerUserID *string) bool {
	if state == nil {
		return false
	}
	stateID := ""
	if state.UserID != nil {
		stateID = *state.UserID
	}
	callerID := ""
	if callerUserID != nil {
		callerID = *callerUserID
	}
	return stateID == callerID
}

// rateLimitIdentifier returns the bucket key for per-user rate limiting:
// the authenticated user ID, or the client IP for anonymous callers so they
// don't all share a single "anonymous" bucket.
func rateLimitIdentifier(chatCtx *ChatContext) string {
	if chatCtx == nil {
		return "anonymous"
	}
	if chatCtx.UserID != nil && *chatCtx.UserID != "" {
		return *chatCtx.UserID
	}
	if chatCtx.IPAddress != "" {
		return "ip:" + chatCtx.IPAddress
	}
	return "anonymous"
}

// hasRequiredRole checks if the user's JWT claims contain any of the required roles (OR semantics).
// It checks the "role" claim directly and also looks for a "roles" key in app_metadata.
func hasRequiredRole(claims *auth.TokenClaims, requiredRoles []string) bool {
	if claims == nil || len(requiredRoles) == 0 {
		return false
	}

	roleSet := make(map[string]bool, len(requiredRoles))
	for _, r := range requiredRoles {
		roleSet[r] = true
	}

	if claims.Role != "" && roleSet[claims.Role] {
		return true
	}

	if claims.AppMetadata != nil {
		if metaMap, ok := claims.AppMetadata.(map[string]interface{}); ok {
			if rolesVal, exists := metaMap["roles"]; exists {
				switch rv := rolesVal.(type) {
				case []string:
					for _, r := range rv {
						if roleSet[r] {
							return true
						}
					}
				case []interface{}:
					for _, r := range rv {
						if rs, ok := r.(string); ok && roleSet[rs] {
							return true
						}
					}
				}
			}
		}
	}

	return false
}
