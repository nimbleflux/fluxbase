/**
 * AI Chat module for interacting with AI chatbots
 * Provides WebSocket-based chat functionality with streaming support
 */

import type { AIAgentThought, AIAgentTransition, AIChatbotLookupResponse, AIChatbotSummary, AIChatClientMessage, AIChatServerMessage, AIConfirmationRequest, AIDailyQuotaSnapshot, AIMatchedIntentRule, AIVerifySummary, AIUsageStats, AIUserConversationDetail, FluxbaseError, ListConversationsOptions, ListConversationsResult, UpdateConversationOptions } from "./types";

/**
 * Event types for chat callbacks
 */
export type AIChatEventType =
  | "connected"
  | "chat_started"
  | "progress"
  | "content"
  | "content_reset"
  | "query_result"
  | "tool_result"
  | "agent_transition"
  | "agent_thought"
  | "confirmation_required"
  | "done"
  | "error"
  | "cancelled"
  | "disconnected";

/**
 * Chat event data
 */
export interface AIChatEvent {
  type: AIChatEventType;
  conversationId?: string;
  chatbot?: string;
  step?: string;
  message?: string;
  delta?: string;
  query?: string;
  summary?: string;
  rowCount?: number;
  data?: Record<string, any>[];
  usage?: AIUsageStats;
  /** Agent transition payload, present on agent_transition events (supervisor mode). */
  agentTransition?: AIAgentTransition;
  /** Agent thought payload, present on agent_thought events (supervisor mode). */
  agentThought?: AIAgentThought;
  /** Currently-active specialist agent name, on agent_transition events. */
  agent?: string;
  /** Echo of the client's page_context, on agent_transition events. */
  pageContext?: string;
  error?: string;
  code?: string;
  /** Underlying cause of an error, on error events. Present for instance admins only. */
  detail?: string;
  /** True on done events whose answer stopped at the model's token limit. */
  truncated?: boolean;
  /** Verifier verdict, on done events of investigative turns. */
  verify?: AIVerifySummary;
  /** A tool call awaiting the user's answer, on confirmation_required events. */
  confirmation?: AIConfirmationRequest;
}

/**
 * Chat connection options
 */
export interface AIChatOptions {
  /** WebSocket URL (defaults to ws://host/ai/ws) */
  wsUrl?: string;
  /** JWT token for authentication */
  token?: string;
  /** Callback for all events */
  onEvent?: (event: AIChatEvent) => void;
  /** Callback for content chunks (streaming) */
  onContent?: (delta: string, conversationId: string) => void;
  /**
   * Callback when a streamed answer is withdrawn (content_reset). A turn
   * that failed halfway resets the client before regenerating; the next
   * onContent deltas are the new answer.
   */
  onContentReset?: (conversationId: string) => void;
  /** Callback for progress updates */
  onProgress?: (step: string, message: string, conversationId: string) => void;
  /** Callback for query results */
  onQueryResult?: (
    query: string,
    summary: string,
    rowCount: number,
    data: Record<string, any>[],
    conversationId: string,
  ) => void;
  /** Callback when message is complete */
  onDone?: (
    usage: AIUsageStats | undefined,
    conversationId: string,
    /**
     * Turn metadata (Ask 2/4/5). Optional third argument — old callbacks
     * that only declare two params keep working unchanged.
     */
    extras?: {
      matched_intent_rules?: AIMatchedIntentRule[];
      daily_quota?: AIDailyQuotaSnapshot;
      truncated?: boolean;
      verify?: AIVerifySummary;
    },
  ) => void;
  /**
   * Callback for agent transition events (supervisor mode only). Fires
   * when the supervisor routes to a specialist agent, when one agent
   * hands off to another, and when the synthesizer/verifier engage.
   * Use this to render the multi-agent flow as observable UI.
   */
  onAgentTransition?: (
    transition: AIAgentTransition,
    conversationId: string,
  ) => void;
  /**
   * Callback for agent thought events (supervisor mode only). Fires for
   * each piece of agent reasoning: routing plan, streamed thought chunk,
   * tool call decision, or tool result summary. Use this to render a
   * "thought process" stream alongside the final response.
   *
   * Suppressed server-side when the chatbot has
   * @fluxbase:show-reasoning false — only reasoning chunks are gated,
   * tool_call/tool_result/plan events always fire so users see actions.
   */
  onAgentThought?: (
    thought: AIAgentThought,
    conversationId: string,
  ) => void;
  /**
   * Callback for errors.
   *
   * `detail` is the server's underlying cause. The server attaches it for
   * instance admins only, so it is absent for other users.
   */
  /**
   * Callback for confirmation_required events. Fires when a chatbot with
   * @fluxbase:confirm-actions asks before a write runs. Answer it with
   * chat.confirm(req.confirmation_id, approved).
   */
  onConfirmationRequired?: (
    request: AIConfirmationRequest,
    conversationId: string,
  ) => void;
  onError?: (
    error: string,
    code: string | undefined,
    conversationId: string | undefined,
    detail?: string,
  ) => void;
  /** Reconnect attempts (0 = no reconnect) */
  reconnectAttempts?: number;
  /** Reconnect delay in ms */
  reconnectDelay?: number;
  /** @internal Lookup function for smart namespace resolution */
  _lookupChatbot?: (
    name: string,
  ) => Promise<{ data: AIChatbotLookupResponse | null; error: FluxbaseError | null }>;
}

/**
 * AI Chat client for WebSocket-based chat with AI chatbots
 *
 * @example
 * ```typescript
 * const chat = new FluxbaseAIChat({
 *   wsUrl: 'ws://localhost:8080/ai/ws',
 *   token: 'my-jwt-token',
 *   onContent: (delta, convId) => {
 *     process.stdout.write(delta)
 *   },
 *   onProgress: (step, message) => {
 *     console.log(`[${step}] ${message}`)
 *   },
 *   onQueryResult: (query, summary, rowCount, data) => {
 *     console.log(`Query: ${query}`)
 *     console.log(`Result: ${summary} (${rowCount} rows)`)
 *   },
 *   onDone: (usage) => {
 *     console.log(`\nTokens: ${usage?.total_tokens}`)
 *   },
 *   onError: (error, code) => {
 *     console.error(`Error: ${error} (${code})`)
 *   },
 * })
 *
 * await chat.connect()
 * const convId = await chat.startChat('sql-assistant')
 * await chat.sendMessage(convId, 'Show me the top 10 users by order count')
 * ```
 */
export class FluxbaseAIChat {
  private ws: WebSocket | null = null;
  private options: AIChatOptions;
  private reconnectCount = 0;
  private pendingStartResolve: ((convId: string) => void) | null = null;
  private pendingStartReject: ((error: Error) => void) | null = null;
  private accumulatedContent: Map<string, string> = new Map();

  constructor(options: AIChatOptions) {
    this.options = {
      reconnectAttempts: 3,
      reconnectDelay: 1000,
      ...options,
    };
  }

  /**
   * Connect to the AI chat WebSocket
   *
   * @returns Promise that resolves when connected
   */
  async connect(): Promise<void> {
    return new Promise((resolve, reject) => {
      const url = this.buildWsUrl();

      try {
        this.ws = new WebSocket(url);

        this.ws.onopen = () => {
          this.reconnectCount = 0;
          this.emitEvent({ type: "connected" });
          resolve();
        };

        this.ws.onmessage = (event) => {
          this.handleMessage(event.data);
        };

        this.ws.onclose = (event) => {
          this.emitEvent({ type: "disconnected" });
          // Reject a pending startChat so it does not hang until timeout
          if (this.pendingStartReject) {
            this.pendingStartReject(new Error("Not connected to AI chat"));
            this.pendingStartResolve = null;
            this.pendingStartReject = null;
          }
          this.handleClose(event);
        };

        this.ws.onerror = () => {
          reject(new Error("WebSocket connection failed"));
        };
      } catch (error) {
        reject(error);
      }
    });
  }

  /**
   * Disconnect from the AI chat WebSocket
   */
  disconnect(): void {
    if (this.ws) {
      this.ws.close();
      this.ws = null;
    }
  }

  /**
   * Check if connected
   */
  isConnected(): boolean {
    return this.ws?.readyState === WebSocket.OPEN;
  }

  /**
   * Start a new chat session with a chatbot
   *
   * @param chatbot - Chatbot name
   * @param namespace - Optional namespace. If not provided and a lookup function is available,
   *                    performs smart resolution:
   *                    - If exactly one chatbot with this name exists, uses it
   *                    - If multiple exist, tries "default" namespace
   *                    - If ambiguous and not in default, throws error with available namespaces
   *                    If no lookup function, falls back to "default" namespace.
   * @param conversationId - Optional conversation ID to resume
   * @param impersonateUserId - Optional user ID to impersonate (admin only)
   * @returns Promise resolving to conversation ID
   */
  async startChat(
    chatbot: string,
    namespace?: string,
    conversationId?: string,
    impersonateUserId?: string,
  ): Promise<string> {
    if (!this.isConnected()) {
      throw new Error("Not connected to AI chat");
    }

    // If namespace is not provided, try smart lookup
    let resolvedNamespace = namespace;
    if (!resolvedNamespace && this.options._lookupChatbot) {
      const { data, error } = await this.options._lookupChatbot(chatbot);
      if (error) {
        throw new Error(`Failed to lookup chatbot: ${error.message}`);
      }
      if (!data) {
        throw new Error(`Chatbot '${chatbot}' not found`);
      }
      if (data.ambiguous) {
        throw new Error(
          `Chatbot '${chatbot}' exists in multiple namespaces: ${data.namespaces?.join(", ")}. ` +
            `Please specify the namespace explicitly.`,
        );
      }
      if (data.chatbot) {
        resolvedNamespace = data.chatbot.namespace;
      } else if (data.error) {
        throw new Error(data.error);
      }
    }

    // Fall back to "default" if still not resolved
    if (!resolvedNamespace) {
      resolvedNamespace = "default";
    }

    return new Promise((resolve, reject) => {
      this.pendingStartResolve = resolve;
      this.pendingStartReject = reject;

      const message: AIChatClientMessage = {
        type: "start_chat",
        chatbot,
        namespace: resolvedNamespace,
        conversation_id: conversationId,
        impersonate_user_id: impersonateUserId,
      };

      try {
        this.sendOrThrow(message);
      } catch (err) {
        this.pendingStartResolve = null;
        this.pendingStartReject = null;
        reject(err);
      }
    });
  }

  /**
   * Send a message in a conversation
   *
   * @param conversationId - Conversation ID
   * @param content - Message content
   * @param options - Optional per-message options
   * @param options.pageContext - Page context string for page-aware chatbots.
   *   The supervisor looks up the matching PageProfile (if any) and uses it
   *   to bias routing and override per-page config. Missing or unknown
   *   values fall back to the chatbot's global config.
   */
  sendMessage(
    conversationId: string,
    content: string,
    options?: { pageContext?: string },
  ): void {
    if (!this.isConnected()) {
      throw new Error("Not connected to AI chat");
    }

    // Reset accumulated content for this conversation
    this.accumulatedContent.set(conversationId, "");

    const message: AIChatClientMessage = {
      type: "message",
      conversation_id: conversationId,
      content,
    };
    if (options?.pageContext) {
      message.page_context = options.pageContext;
    }

    this.sendOrThrow(message);
  }

  /**
   * Cancel an ongoing message generation
   *
   * @param conversationId - Conversation ID
   */
  cancel(conversationId: string): void {
    if (!this.isConnected()) {
      throw new Error("Not connected to AI chat");
    }

    const message: AIChatClientMessage = {
      type: "cancel",
      conversation_id: conversationId,
    };

    this.sendOrThrow(message);
  }

  /**
   * Answer a confirmation_required event: whether the user approves the
   * tool call it described. Chatbots with @fluxbase:confirm-actions ask
   * before a write runs; the turn proceeds (or refuses the tool) once the
   * answer arrives.
   *
   * @param confirmationId - The id from the confirmation_required event
   * @param approved - Whether to let the tool run
   */
  confirm(confirmationId: string, approved: boolean): void {
    if (!this.isConnected()) {
      throw new Error("Not connected to AI chat");
    }

    const message: AIChatClientMessage = {
      type: "confirm",
      confirmation_id: confirmationId,
      approve: approved,
    };

    this.sendOrThrow(message);
  }

  /**
   * Send a message on the WebSocket, re-checking the connection state first.
   * Guards against the socket closing between the isConnected() check and
   * the send (TOCTOU), which would otherwise throw an opaque DOMException.
   */
  private sendOrThrow(message: AIChatClientMessage): void {
    if (this.ws?.readyState !== WebSocket.OPEN) {
      throw new Error("Not connected to AI chat");
    }
    this.ws.send(JSON.stringify(message));
  }

  /**
   * Get the full accumulated response content for a conversation
   *
   * @param conversationId - Conversation ID
   * @returns Accumulated content string
   */
  getAccumulatedContent(conversationId: string): string {
    return this.accumulatedContent.get(conversationId) || "";
  }

  private buildWsUrl(): string {
    let url = this.options.wsUrl || "/ai/ws";

    // Add token if provided
    if (this.options.token) {
      const separator = url.includes("?") ? "&" : "?";
      url = `${url}${separator}token=${encodeURIComponent(this.options.token)}`;
    }

    return url;
  }

  private handleMessage(data: string): void {
    try {
      const message: AIChatServerMessage = JSON.parse(data);
      const event = this.serverMessageToEvent(message);

      // Handle special cases
      switch (message.type) {
        case "chat_started":
          if (this.pendingStartResolve && message.conversation_id) {
            this.pendingStartResolve(message.conversation_id);
            this.pendingStartResolve = null;
            this.pendingStartReject = null;
          }
          break;

        case "content":
          if (message.conversation_id && message.delta) {
            const current =
              this.accumulatedContent.get(message.conversation_id) || "";
            this.accumulatedContent.set(
              message.conversation_id,
              current + message.delta,
            );
            this.options.onContent?.(message.delta, message.conversation_id);
          }
          break;

        case "content_reset":
          // The answer the client has so far is withdrawn (a streamed turn
          // failed halfway); what follows is a new generation.
          if (message.conversation_id) {
            this.accumulatedContent.set(message.conversation_id, "");
            this.options.onContentReset?.(message.conversation_id);
          }
          break;

        case "confirmation_required":
          if (message.conversation_id && message.confirmation) {
            this.options.onConfirmationRequired?.(
              message.confirmation,
              message.conversation_id,
            );
          }
          break;

        case "progress":
          if (message.step && message.message && message.conversation_id) {
            this.options.onProgress?.(
              message.step,
              message.message,
              message.conversation_id,
            );
          }
          break;

        case "query_result":
          if (message.conversation_id) {
            this.options.onQueryResult?.(
              message.query || "",
              message.summary || "",
              message.row_count || 0,
              message.data || [],
              message.conversation_id,
            );
          }
          break;

        case "tool_result":
          // If this tool_result contains query data, treat it as a query_result
          if (
            message.query !== undefined &&
            message.data !== undefined &&
            message.conversation_id
          ) {
            this.options.onQueryResult?.(
              message.query,
              message.summary || "",
              message.row_count || 0,
              message.data,
              message.conversation_id,
            );
          }
          break;

        case "agent_transition":
          // Supervisor-mode event: one agent handed off to another (or the
          // supervisor made its initial routing decision). Surfaces the
          // multi-agent flow to clients that want to render it.
          if (message.conversation_id && message.agent_transition) {
            this.options.onAgentTransition?.(
              message.agent_transition,
              message.conversation_id,
            );
          }
          break;

        case "agent_thought":
          // Supervisor-mode event: one piece of agent reasoning (routing
          // plan, streamed thought chunk, tool call, or tool result
          // summary). Surfaces the thought-process stream to clients that
          // want to render it.
          if (message.conversation_id && message.agent_thought) {
            this.options.onAgentThought?.(
              message.agent_thought,
              message.conversation_id,
            );
          }
          break;

        case "done":
          if (message.conversation_id) {
            this.options.onDone?.(
              message.usage,
              message.conversation_id,
              {
                matched_intent_rules: message.matched_intent_rules,
                daily_quota: message.daily_quota,
                truncated: message.truncated,
                verify: message.verify,
              },
            );
          }
          break;

        case "error":
          if (this.pendingStartReject) {
            this.pendingStartReject(
              new Error(message.error || "Unknown error"),
            );
            this.pendingStartResolve = null;
            this.pendingStartReject = null;
          }
          // Without a detail the callback keeps its three arguments, so
          // callers that assert on them are unaffected.
          if (message.detail !== undefined) {
            this.options.onError?.(
              message.error || "Unknown error",
              message.code,
              message.conversation_id,
              message.detail,
            );
          } else {
            this.options.onError?.(
              message.error || "Unknown error",
              message.code,
              message.conversation_id,
            );
          }
          break;
      }

      // Always emit the general event
      this.emitEvent(event);
    } catch (error) {
      console.error("Failed to parse AI chat message:", error);
    }
  }

  private serverMessageToEvent(message: AIChatServerMessage): AIChatEvent {
    return {
      type: message.type as AIChatEventType,
      conversationId: message.conversation_id,
      chatbot: message.chatbot,
      step: message.step,
      message: message.message,
      delta: message.delta,
      query: message.query,
      summary: message.summary,
      rowCount: message.row_count,
      data: message.data,
      usage: message.usage,
      agentTransition: message.agent_transition,
      agentThought: message.agent_thought,
      agent: message.agent,
      pageContext: message.page_context,
      error: message.error,
      code: message.code,
      detail: message.detail,
      truncated: message.truncated,
      verify: message.verify,
      confirmation: message.confirmation,
    };
  }

  private emitEvent(event: AIChatEvent): void {
    this.options.onEvent?.(event);
  }

  private handleClose(_event: CloseEvent): void {
    // Attempt reconnect if configured
    if (
      this.options.reconnectAttempts &&
      this.reconnectCount < this.options.reconnectAttempts
    ) {
      this.reconnectCount++;
      setTimeout(() => {
        this.connect().catch(() => {
          // Reconnect failed, will try again if attempts remain
        });
      }, this.options.reconnectDelay);
    }
  }
}

/**
 * Fluxbase AI client for listing chatbots and managing conversations
 *
 * @example
 * ```typescript
 * const ai = new FluxbaseAI(fetchClient, 'ws://localhost:8080')
 *
 * // List available chatbots
 * const { data, error } = await ai.listChatbots()
 *
 * // Create a chat connection
 * const chat = ai.createChat({
 *   token: 'my-jwt-token',
 *   onContent: (delta) => process.stdout.write(delta),
 * })
 *
 * await chat.connect()
 * const convId = await chat.startChat('sql-assistant')
 * chat.sendMessage(convId, 'Show me recent orders')
 * ```
 */
export class FluxbaseAI {
  private fetch: {
    get: <T>(path: string) => Promise<T>;
    patch: <T>(path: string, body?: unknown) => Promise<T>;
    delete: (path: string) => Promise<void>;
  };
  private wsBaseUrl: string;

  constructor(
    fetch: {
      get: <T>(path: string) => Promise<T>;
      patch: <T>(path: string, body?: unknown) => Promise<T>;
      delete: (path: string) => Promise<void>;
    },
    wsBaseUrl: string,
  ) {
    this.fetch = fetch;
    this.wsBaseUrl = wsBaseUrl;
  }

  /**
   * List available chatbots (public, enabled)
   *
   * @returns Promise resolving to { data, error } tuple with array of chatbot summaries
   */
  async listChatbots(namespace?: string): Promise<{
    data: AIChatbotSummary[] | null;
    error: FluxbaseError | null;
  }> {
    try {
      const params = namespace ? `?namespace=${encodeURIComponent(namespace)}` : "";
      const response = await this.fetch.get<{
        chatbots: AIChatbotSummary[];
        count: number;
      }>(`/api/v1/ai/chatbots${params}`);
      return { data: response.chatbots || [], error: null };
    } catch (error) {
      return { data: null, error: error as FluxbaseError };
    }
  }

  /**
   * Get details of a specific chatbot
   *
   * @param id - Chatbot ID
   * @returns Promise resolving to { data, error } tuple with chatbot details
   */
  async getChatbot(
    id: string,
  ): Promise<{ data: AIChatbotSummary | null; error: FluxbaseError | null }> {
    try {
      const data = await this.fetch.get<AIChatbotSummary>(
        `/api/v1/ai/chatbots/${id}`,
      );
      return { data, error: null };
    } catch (error) {
      return { data: null, error: error as FluxbaseError };
    }
  }

  /**
   * Lookup a chatbot by name with smart namespace resolution
   *
   * Resolution logic:
   * 1. If exactly one chatbot with this name exists -> returns it
   * 2. If multiple exist -> tries "default" namespace first
   * 3. If multiple exist and none in "default" -> returns ambiguous=true with namespaces list
   *
   * @param name - Chatbot name
   * @returns Promise resolving to { data, error } tuple with lookup result
   *
   * @example
   * ```typescript
   * // Lookup chatbot by name
   * const { data, error } = await ai.lookupChatbot('sql-assistant')
   * if (data?.chatbot) {
   *   console.log(`Found in namespace: ${data.chatbot.namespace}`)
   * } else if (data?.ambiguous) {
   *   console.log(`Chatbot exists in: ${data.namespaces?.join(', ')}`)
   * }
   * ```
   */
  async lookupChatbot(
    name: string,
  ): Promise<{ data: AIChatbotLookupResponse | null; error: FluxbaseError | null }> {
    try {
      const data = await this.fetch.get<AIChatbotLookupResponse>(
        `/api/v1/ai/chatbots/by-name/${encodeURIComponent(name)}`,
      );
      return { data, error: null };
    } catch (error) {
      return { data: null, error: error as FluxbaseError };
    }
  }

  /**
   * Create a new AI chat connection
   *
   * @param options - Chat connection options
   * @returns FluxbaseAIChat instance
   */
  createChat(
    options: Omit<AIChatOptions, "wsUrl" | "_lookupChatbot">,
  ): FluxbaseAIChat {
    return new FluxbaseAIChat({
      ...options,
      wsUrl: `${this.wsBaseUrl}/ai/ws`,
      _lookupChatbot: (name: string) => this.lookupChatbot(name),
    });
  }

  /**
   * List the authenticated user's conversations
   *
   * @param options - Optional filters and pagination
   * @returns Promise resolving to { data, error } tuple with conversations
   *
   * @example
   * ```typescript
   * // List all conversations
   * const { data, error } = await ai.listConversations()
   *
   * // Filter by chatbot
   * const { data, error } = await ai.listConversations({ chatbot: 'sql-assistant' })
   *
   * // With pagination
   * const { data, error } = await ai.listConversations({ limit: 20, offset: 0 })
   * ```
   */
  async listConversations(
    options?: ListConversationsOptions,
  ): Promise<{ data: ListConversationsResult | null; error: FluxbaseError | null }> {
    try {
      const params = new URLSearchParams();
      if (options?.chatbot) params.set("chatbot", options.chatbot);
      if (options?.namespace) params.set("namespace", options.namespace);
      if (options?.limit !== undefined)
        params.set("limit", String(options.limit));
      if (options?.offset !== undefined)
        params.set("offset", String(options.offset));

      const queryString = params.toString();
      const path = `/api/v1/ai/conversations${queryString ? `?${queryString}` : ""}`;

      const response = await this.fetch.get<ListConversationsResult>(path);
      return { data: response, error: null };
    } catch (error) {
      return { data: null, error: error as FluxbaseError };
    }
  }

  /**
   * Get a single conversation with all messages
   *
   * @param id - Conversation ID
   * @returns Promise resolving to { data, error } tuple with conversation detail
   *
   * @example
   * ```typescript
   * const { data, error } = await ai.getConversation('conv-uuid-123')
   * if (data) {
   *   console.log(`Title: ${data.title}`)
   *   console.log(`Messages: ${data.messages.length}`)
   * }
   * ```
   */
  async getConversation(
    id: string,
  ): Promise<{ data: AIUserConversationDetail | null; error: FluxbaseError | null }> {
    try {
      const response = await this.fetch.get<AIUserConversationDetail>(
        `/api/v1/ai/conversations/${id}`,
      );
      return { data: response, error: null };
    } catch (error) {
      return { data: null, error: error as FluxbaseError };
    }
  }

  /**
   * Delete a conversation
   *
   * @param id - Conversation ID
   * @returns Promise resolving to { error } (null on success)
   *
   * @example
   * ```typescript
   * const { error } = await ai.deleteConversation('conv-uuid-123')
   * if (!error) {
   *   console.log('Conversation deleted')
   * }
   * ```
   */
  async deleteConversation(id: string): Promise<{ error: FluxbaseError | null }> {
    try {
      await this.fetch.delete(`/api/v1/ai/conversations/${id}`);
      return { error: null };
    } catch (error) {
      return { error: error as FluxbaseError };
    }
  }

  /**
   * Update a conversation (currently supports title update only)
   *
   * @param id - Conversation ID
   * @param updates - Fields to update
   * @returns Promise resolving to { data, error } tuple with updated conversation
   *
   * @example
   * ```typescript
   * const { data, error } = await ai.updateConversation('conv-uuid-123', {
   *   title: 'My custom conversation title'
   * })
   * ```
   */
  async updateConversation(
    id: string,
    updates: UpdateConversationOptions,
  ): Promise<{ data: AIUserConversationDetail | null; error: FluxbaseError | null }> {
    try {
      const response = await this.fetch.patch<AIUserConversationDetail>(
        `/api/v1/ai/conversations/${id}`,
        updates,
      );
      return { data: response, error: null };
    } catch (error) {
      return { data: null, error: error as FluxbaseError };
    }
  }

  /**
   * Get the current user's daily quota for a chatbot (Ask 2).
   *
   * Returns requests used/limit and tokens used/limit, plus the RFC3339
   * timestamp of when the counters reset. Best-effort: counters are in-memory
   * and reset on server restart; per-instance in multi-replica deployments.
   *
   * For per-turn updates without an extra round-trip, read `daily_quota` from
   * the `onDone` callback's third argument.
   *
   * @param chatbotId - Chatbot ID
   * @returns Promise resolving to { data, error } with the quota snapshot
   *
   * @example
   * ```typescript
   * const { data, error } = await ai.getUsage('chatbot-uuid')
   * if (data) {
   *   console.log(`${data.requests.limit - data.requests.used} requests left today`)
   *   console.log(`${data.tokens.limit - data.tokens.used} tokens left today`)
   * }
   * ```
   */
  async getUsage(
    chatbotId: string,
  ): Promise<{ data: AIDailyQuotaSnapshot | null; error: FluxbaseError | null }> {
    try {
      const response = await this.fetch.get<AIDailyQuotaSnapshot>(
        `/api/v1/ai/usage/${chatbotId}`,
      );
      return { data: response, error: null };
    } catch (error) {
      return { data: null, error: error as FluxbaseError };
    }
  }
}
