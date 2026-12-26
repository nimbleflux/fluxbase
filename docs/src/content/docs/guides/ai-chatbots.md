---
title: "AI Chatbots"
description: Build natural language interfaces to your database with Fluxbase AI chatbots. WebSocket streaming, custom TypeScript chatbots, and RAG support with OpenAI or Ollama.
---

Fluxbase provides WebSocket-based AI chatbot integration, allowing you to build natural language interfaces to your database with streaming responses and custom behavior.

## Overview

AI chatbots in Fluxbase enable:

- **Natural Language Queries**: Users can ask questions in plain English instead of writing SQL
- **Streaming Responses**: Real-time streaming of AI responses via WebSocket
- **Custom Chatbots**: Create domain-specific assistants with TypeScript
- **Provider Management**: Support for OpenAI, Azure OpenAI, and Ollama
- **Built-in Security**: Rate limiting, token budgets, and row-level security
- **Conversation History**: Optional persistence of chat sessions
- **RAG Support**: Connect knowledge bases for context-aware responses

Common use cases include SQL assistants, customer support bots, data exploration tools, and domain-specific query interfaces.

## Architecture

```mermaid
graph LR
    A[Client App] -->|WebSocket| B[Fluxbase Server]
    B -->|HTTP| C[LLM Provider<br/>OpenAI/Azure/Ollama]
    B -->|SQL| D[(PostgreSQL)]
    C -->|Streaming Response| B
    B -->|Stream to Client| A
    D -->|Query Results| B

    style B fill:#3178c6,color:#fff
    style C fill:#10a37f,color:#fff
    style D fill:#336791,color:#fff
```

The chatbot system:

1. Client connects to Fluxbase via WebSocket
2. User sends a message to the chatbot
3. Fluxbase sends the prompt to the LLM provider
4. LLM may call tools (like `execute_sql`) to query the database
5. Fluxbase streams the response back to the client
6. Query results are sent directly to the client for display

## Installation

```bash
npm install @nimbleflux/fluxbase-sdk
```

## Basic Usage

### Connecting to a Chatbot

```typescript
import { createClient } from "@nimbleflux/fluxbase-sdk";

const client = createClient("http://localhost:8080", "your-anon-key");

// List available chatbots
const { data: chatbots, error } = await client.ai.listChatbots();
console.log("Available chatbots:", chatbots);

// Create a chat connection
const chat = client.ai.createChat({
  token: "your-jwt-token",
  onContent: (delta, conversationId) => {
    // Stream content as it arrives
    process.stdout.write(delta);
  },
  onProgress: (step, message, conversationId) => {
    // Progress updates (e.g., "Querying database...")
    console.log(`[${step}] ${message}`);
  },
  onQueryResult: (query, summary, rowCount, data, conversationId) => {
    // SQL query results
    console.log(`Query: ${query}`);
    console.log(`Summary: ${summary}`);
    console.log(`Rows: ${rowCount}`);
    console.log("Data:", data);
  },
  onDone: (usage, conversationId) => {
    // Completion with token usage stats
    console.log(`\nTokens used: ${usage?.total_tokens}`);
  },
  onError: (error, code, conversationId) => {
    console.error(`Error: ${error} (${code})`);
  },
});

// Connect and start chatting
await chat.connect();
const conversationId = await chat.startChat("sql-assistant");
chat.sendMessage(conversationId, "Show me the top 10 users by order count");
```

### Event Callbacks

The chat client provides several event callbacks:

| Callback        | Description                  | Parameters                                                                                                 |
| --------------- | ---------------------------- | ---------------------------------------------------------------------------------------------------------- |
| `onEvent`       | All events (general handler) | `(event: AIChatEvent) => void`                                                                             |
| `onContent`     | Streaming content chunks     | `(delta: string, conversationId: string) => void`                                                          |
| `onProgress`    | Progress updates             | `(step: string, message: string, conversationId: string) => void`                                          |
| `onQueryResult` | SQL query results            | `(query, summary, rowCount, data, conversationId) => void`                                                 |
| `onDone`        | Message completion           | `(usage: AIUsageStats \| undefined, conversationId) => void`                                               |
| `onError`       | Error events                 | `(error: string, code: string \| undefined, conversationId: string \| undefined, detail?: string) => void` |

An error event carries a generic `error` and a `code`. When the request failed
on the server's side (`STREAM_ERROR`, `PROVIDER_ERROR`), instance admins also
get `detail`: the provider's own message, such as `You have no credits
remaining` or `Function tools with reasoning_effort are not supported`. Other
users never receive it, because a provider's message can name the model, the
account and a masked key.

```typescript
const chat = new FluxbaseAIChat({
  // …
  onError: (error, code, conversationId, detail) => {
    if (detail) {
      // Instance admin: the provider's own message
      console.error(`Assistant failed: ${detail}`);
    }
  },
});
```

### React Example

```typescript
import { useState, useEffect, useRef } from 'react'
import { createClient } from '@nimbleflux/fluxbase-sdk'

function ChatInterface() {
  const [messages, setMessages] = useState<string[]>([])
  const [input, setInput] = useState('')
  const [conversationId, setConversationId] = useState<string | null>(null)
  const chatRef = useRef<any>(null)

  const client = createClient('http://localhost:8080', process.env.ANON_KEY!)

  useEffect(() => {
    const chat = client.ai.createChat({
      token: localStorage.getItem('access_token'),
      onContent: (delta) => {
        setMessages(prev => {
          const newMessages = [...prev]
          const lastIdx = newMessages.length - 1
          if (lastIdx >= 0 && newMessages[lastIdx].startsWith('AI: ')) {
            newMessages[lastIdx] += delta
          } else {
            newMessages.push('AI: ' + delta)
          }
          return newMessages
        })
      },
      onQueryResult: (query, summary, rowCount, data) => {
        console.log('Query executed:', { query, summary, rowCount, data })
      },
      onError: (error) => {
        setMessages(prev => [...prev, `Error: ${error}`])
      },
    })

    chatRef.current = chat

    chat.connect().then(() => {
      return chat.startChat('sql-assistant')
    }).then((convId) => {
      setConversationId(convId)
    })

    return () => chat.disconnect()
  }, [])

  const sendMessage = () => {
    if (!input.trim() || !conversationId) return

    setMessages(prev => [...prev, `You: ${input}`])
    chatRef.current.sendMessage(conversationId, input)
    setInput('')
  }

  return (
    <div>
      <div className="messages">
        {messages.map((msg, i) => (
          <div key={i}>{msg}</div>
        ))}
      </div>
      <input
        value={input}
        onChange={(e) => setInput(e.target.value)}
        onKeyPress={(e) => e.key === 'Enter' && sendMessage()}
        placeholder="Ask a question..."
      />
      <button onClick={sendMessage}>Send</button>
    </div>
  )
}
```

## Creating Custom Chatbots

Chatbots are defined in TypeScript files with metadata annotations and exported system prompts.

### File Structure

Create a chatbot file (e.g., `chatbots/my-assistant/index.ts`):

```typescript
/**
 * My Custom Assistant
 *
 * A helpful assistant for my specific domain.
 *
 * @fluxbase:description Custom assistant for domain-specific queries
 * @fluxbase:allowed-tables products,orders,customers
 * @fluxbase:allowed-operations SELECT
 * @fluxbase:allowed-schemas public
 * @fluxbase:max-tokens 4096
 * @fluxbase:temperature 0.7
 * @fluxbase:persist-conversations true
 * @fluxbase:conversation-ttl 24h
 * @fluxbase:max-turns 50
 * @fluxbase:rate-limit 20/min
 * @fluxbase:daily-limit 500
 * @fluxbase:token-budget 100000/day
 * @fluxbase:allow-unauthenticated false
 * @fluxbase:public true
 */

export default `You are a helpful assistant that helps users query their data.

## Your Capabilities

1. You can execute SELECT queries against the database
2. You understand the database schema
3. You explain results clearly

## Guidelines

1. **Security First**: Only execute SELECT queries
2. **User Context**: Always filter by current user's ID when appropriate
3. **Pagination**: Use LIMIT clauses (max 100 rows)
4. **Explain First**: Describe what you're querying before executing
5. **Clear Answers**: Explain results in plain language

## Query Process

1. Understand the user's question
2. Examine the schema
3. Formulate a SQL query
4. Execute using execute_sql tool
5. Interpret and explain results

Current user ID: {{user_id}}
`;

export const tools = [
  {
    name: "execute_sql",
    description: "Execute a read-only SQL query against the database",
    parameters: {
      type: "object",
      properties: {
        sql: {
          type: "string",
          description: "The SQL SELECT query to execute",
        },
        description: {
          type: "string",
          description: "Brief description of what this query retrieves",
        },
      },
      required: ["sql", "description"],
    },
  },
];
```

### Configuration Annotations

Available metadata annotations:

| Annotation                           | Description                                                                                                                                              | Default                   |
| ------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------- |
| `@fluxbase:description`              | Short description of the chatbot                                                                                                                         | Required                  |
| `@fluxbase:allowed-tables`           | Comma-separated table names or `*`                                                                                                                       | `*`                       |
| `@fluxbase:allowed-operations`       | Allowed SQL operations (SELECT, INSERT, etc.)                                                                                                            | `SELECT`                  |
| `@fluxbase:allowed-schemas`          | Allowed database schemas                                                                                                                                 | `public`                  |
| `@fluxbase:max-tokens`               | Maximum tokens per response                                                                                                                              | `4096`                    |
| `@fluxbase:temperature`              | LLM temperature (0.0-2.0)                                                                                                                                | `0.7`                     |
| `@fluxbase:response-language`        | Response language: `auto` (match user), ISO code, or name                                                                                                | `auto`                    |
| `@fluxbase:persist-conversations`    | Save conversation history                                                                                                                                | `false`                   |
| `@fluxbase:conversation-ttl`         | How long a conversation is kept. A bare number is hours; `24h`, `90m`, `30 days`, `2 weeks` are also accepted. An unreadable value is logged and the default is kept. | `24h`                     |
| `@fluxbase:max-turns`                | Max messages in conversation                                                                                                                             | `50`                      |
| `@fluxbase:rate-limit`               | Requests per minute (write as `N/min`)                                                                                                                   | `20`                      |
| `@fluxbase:daily-limit`              | Requests per day                                                                                                                                         | `500`                     |
| `@fluxbase:token-budget`             | Max tokens per day (write as `N/day`)                                                                                                                    | `100000`                  |
| `@fluxbase:allow-unauthenticated`    | Allow anonymous access                                                                                                                                   | `false`                   |
| `@fluxbase:public`                   | Show in public chatbot list                                                                                                                              | `true`                    |
| `@fluxbase:http-allowed-domains`     | Domains chatbot can fetch (comma-separated)                                                                                                              | `""` (disabled)           |
| `@fluxbase:knowledge-base`           | Name of knowledge base for RAG (can specify multiple)                                                                                                    | -                         |
| `@fluxbase:rag-max-chunks`           | Maximum chunks to retrieve for RAG context                                                                                                               | `5`                       |
| `@fluxbase:rag-similarity-threshold` | Minimum similarity score for RAG (0.0-1.0)                                                                                                               | `0.7`                     |
| `@fluxbase:rag-graph-boost-weight`   | Re-rank RAG chunks by entity salience (0.0=off, 1.0=fully entity-driven). See [Graph-Boosted Retrieval](/guides/knowledge-bases#graph-boosted-retrieval) | `0` (off)                 |
| `@fluxbase:required-settings`        | Setting keys to load for template resolution                                                                                                             | -                         |
| `@fluxbase:mcp-tools`                | Comma-separated MCP tools to enable (see [MCP Tools](#mcp-tools))                                                                                        | `""` (legacy execute_sql) |
| `@fluxbase:use-mcp-schema`           | Fetch schema from MCP resources instead of direct DB introspection                                                                                       | `false`                   |
| `@fluxbase:model`                    | LLM model override (e.g. `gpt-4o`, `claude-3-5-sonnet`)                                                                                                  | provider default          |
| `@fluxbase:reasoning-mode`           | `supervisor` (multi-agent pipeline), `react` (think-before-act), `strict`, or `none`                                                                     | `supervisor`              |
| `@fluxbase:max-iterations`           | Max tool-call iterations per turn                                                                                                                        | `5`                       |
| `@fluxbase:show-reasoning`           | Expose the agent's reasoning steps to the user                                                                                                           | `false`                   |
| `@fluxbase:supervisor-domain-prompt` | Deliver the chatbot's own prompt to the specialist agents in supervisor mode (see [Multi-Agent Supervisor](/guides/ai-agents/#the-chatbots-own-prompt))  | `true`                    |
| `@fluxbase:intent-rules`             | JSON array of keyword → required/forbidden table/tool rules                                                                                              | `[]`                      |
| `@fluxbase:response-cache`           | Serve single-turn questions from the semantic response cache                                                                                             | `false`                   |
| `@fluxbase:stream`                   | Stream the answer as it is generated. Investigative turns always wait for verification, whatever this says                                                | `true`                    |
| `@fluxbase:confirm-actions`          | Ask the user (a `confirmation_required` event) before the action agent executes a write; the client answers with a `confirm` message                      | `false`                   |
| `@fluxbase:confirmation-timeout`     | How long a confirm-actions question waits for the user's answer before the model is told it timed out (e.g. `10m`, `1h30m`)                               | `2m`                      |

### Reasoning Mode

The `@fluxbase:reasoning-mode` annotation controls how the chatbot uses tools:

- **`supervisor`** (default) — the multi-agent pipeline described in [Multi-Agent Architecture](#multi-agent-architecture). See [ai-agents](/guides/ai-agents/) for the full graph. If the supervisor fails internally mid-turn, the chat falls back to the legacy ReAct loop and emits a `progress` event with step `fallback` first so clients can render the switch.
- **`react`** — the chatbot runs the `think` tool to plan before calling data tools (ReAct pattern).
- **`strict`** — stricter planning discipline; the chatbot must produce an explicit plan and stays within it.
- **`none`** — no `think` step; tools may be called directly. Faster but less reliable for multi-step questions.

Combine with `@fluxbase:max-iterations` (tool-call rounds, default `5`) and `@fluxbase:show-reasoning true` to surface the planning steps in the streamed response.

### Streaming, verification and repair

By default the final answer streams to the client as it is generated — a
chitchat reply arrives while the model is still writing. Three things shape
that:

- `@fluxbase:stream false` turns streaming off for the chatbot; answers
  arrive as one block, as they always did.
- **Investigative turns never stream.** Their answer is checked before the
  client sees any of it: a verifier checks the language and, when the turn
  ran tools, whether the answer is grounded in what the tools returned. A
  failed check gets one repair pass whose correction streams in place of
  the withheld answer. The verdict travels on the `done` event's `verify`
  object, and an answer cut off at the model's token limit is marked
  `truncated`.
- **Multi-agent routes answer through the synthesizer**, which streams the
  merged answer; the specialists behind it run concurrently.

Long conversations are summarized for the agents: everything older than the
last few messages is folded into one paragraph (one small LLM call per
change in conversation size), so turn 30 still knows what was said at turn
2. Recent messages stay verbatim.

### Asking before writes

Without any configuration the action agent executes the tools the model
calls. With `@fluxbase:confirm-actions true`, every execution-category tool
call first sends a `confirmation_required` event and waits for the client's
`confirm` message: approved, it runs; declined or timed out, the model is
told the action was not performed and must not retry it. See
[ai-events](/guides/ai-events/) for the event shapes, and the admin test
dialog, which renders the pending call with Approve/Decline buttons.

**Both reasoning paths ask.** The gate covers the supervisor's action agent
and the legacy ReAct loop alike: chatbots in `react`, `strict` or `none`
mode, and supervisor chatbots that fall back to that loop after a graph
error, are asked by the same rule — an opt-in that held on one path and was
bypassed on the other would not be an opt-in. On the legacy loop a raw
`execute_sql` write is judged by its statement too, so a chatbot whose
allowed operations include writes is still only asked about its writes.

**Read-only calls skip the question.** A chatbot that reads through the
action agent — SQL lookups via `execute_sql`, stored lookups via
`invoke_rpc`, a geocoder behind `invoke_function` — would face a question on
nearly every turn. Three kinds of call run without asking:

- `execute_sql` statements that can only read — one `SELECT` that creates no
  table and writes nothing through a CTE, judged per statement the same way
  RPC procedures are. A chatbot whose allowed operations include writes is
  still asked about its actual writes.
- `query_table` and `vector_search`, which only ever read rows and
  embeddings.
- Calls whose target declares `@fluxbase:readonly` (on the
  [procedure](/guides/rpc/#read-only-procedures) or the
  [function](/guides/edge-functions/#read-only-annotation)).

Everything else still asks, including calls to targets without the
declaration, so the safe default is unchanged. An RPC's declaration is
checked against its statement at sync and at execution; a function's is the
author's promise.

Questions wait **two minutes** for the user's answer by default; on a
timeout (or a decline) the model is told the action was not performed.
Chatbots whose questions deserve a longer read — whole-day plan proposals —
raise it per chatbot:

```
* @fluxbase:confirmation-timeout 10m
```

A late answer after the timeout is dropped by the server, so the timeout
should comfortably cover how long users realistically spend deciding.

### Response Cache

Chatbots that answer frequently-repeated questions can serve those answers
from a semantic cache instead of paying LLM cost and latency every time:

```
* @fluxbase:response-cache true
```

- Only **single-turn** questions are cached or served (multi-turn context
  would make cache keys unreliable), and only plain-text answers — turns that
  used tools (SQL, web search) are never cached because their correctness
  depends on data fetched at answer time.
- A cache hit requires an exact question match or a near-duplicate (cosine
  ≥ 0.95) within the same chatbot and model. Clients see `cached: true` on
  the `done` event.
- Entries expire after `ai.response_cache_ttl` (default `1h`; `0s` disables
  globally) and are invalidated for every linked chatbot when a knowledge
  base document finishes processing, so grounded answers never go stale. The
  cache also requires an embedding provider to be configured.
- An entry belongs to the tenant of the session that stored it. A session in
  another tenant is never served it, however close the question.

### Intent Rules

`@fluxbase:intent-rules` accepts a JSON array that gates the conversation based on the user's message. When a keyword matches, you can require a specific table or forbid a tool:

```typescript
 * @fluxbase:intent-rules [{"keywords":["restaurant","cafe"],"requiredTable":"public.places"},{"keywords":["payment"],"forbiddenTool":"execute_sql"}]
```

Matched rules are surfaced in the chat done event's `matched_intent_rules` field.

### HTTP Tool

Chatbots can make HTTP requests to external APIs using the HTTP tool. This is useful for fetching external data, calling webhooks, or integrating with third-party services.

**Enable HTTP requests by specifying allowed domains:**

```typescript
/**
 * @fluxbase:http-allowed-domains api.example.com,data.weather.gov
 */
```

**Security restrictions:**

- Only GET requests are supported
- HTTPS is required for non-localhost domains
- Maximum response size: 1MB
- Request timeout: 10 seconds
- URLs containing credentials (basic auth) are blocked
- Only explicitly listed domains are allowed

**Example chatbot with HTTP tool:**

```typescript
/**
 * Weather Assistant
 *
 * @fluxbase:description Answers questions about weather using external API
 * @fluxbase:http-allowed-domains api.openweathermap.org
 * @fluxbase:allowed-tables locations
 */

export default `You can query weather data from the OpenWeatherMap API.

Use the http_get tool to fetch weather data:
- Endpoint: https://api.openweathermap.org/data/2.5/weather
- Parameters: lat, lon, appid (API key is provided automatically)

Current user ID: {{user_id}}
`;
```

### RAG & Knowledge Bases

Chatbots can use Retrieval-Augmented Generation (RAG) to provide context-aware responses based on your custom documentation, FAQs, or other content stored in knowledge bases.

**Enable RAG by linking knowledge bases:**

```typescript
/**
 * Support Assistant
 *
 * @fluxbase:description Customer support with knowledge base
 * @fluxbase:knowledge-base product-docs
 * @fluxbase:knowledge-base faq
 * @fluxbase:rag-max-chunks 5
 * @fluxbase:rag-similarity-threshold 0.7
 */

export default `You are a helpful customer support assistant.

Use the provided context from the knowledge base to answer questions.
If you can't find relevant information in the context, say so honestly.

Current user ID: {{user_id}}
`;
```

**How RAG works:**

1. When a user sends a message, the query is embedded using the same model as documents
2. Similar chunks are retrieved from linked knowledge bases via vector similarity search
3. Retrieved context is injected into the system prompt before the LLM call
4. The LLM generates an informed response using the provided context

**RAG configuration options:**

| Annotation                           | Description                                | Default |
| ------------------------------------ | ------------------------------------------ | ------- |
| `@fluxbase:knowledge-base`           | Knowledge base name (can specify multiple) | -       |
| `@fluxbase:rag-max-chunks`           | Maximum chunks to retrieve                 | `5`     |
| `@fluxbase:rag-similarity-threshold` | Minimum similarity (0.0-1.0)               | `0.7`   |

**Advanced RAG Linking:**

For more control over how knowledge bases are accessed, use the admin API:

```typescript
// Link a knowledge base with custom settings
await client.admin.ai.linkKnowledgeBase("chatbot-id", {
  knowledge_base_id: "priority-kb",
  max_chunks: 5,
});

// Link another knowledge base
await client.admin.ai.linkKnowledgeBase("chatbot-id", {
  knowledge_base_id: "technical-docs",
});

// Link a support knowledge base
await client.admin.ai.linkKnowledgeBase("chatbot-id", {
  knowledge_base_id: "support-kb",
});
```

**Knowledge Graph Integration:**

When knowledge bases have entity extraction enabled, the RAG system can also leverage entity relationships to provide more context-aware responses:

```typescript
// The RAG system automatically:
// 1. Extracts entities from the user query
// 2. Finds related entities through the knowledge graph
// 3. Retrieves chunks mentioning those entities
// 4. Provides entity context in the system prompt
```

For detailed documentation on creating knowledge bases, adding documents, and configuring RAG, see the [Knowledge Bases & RAG](/guides/knowledge-bases) guide.

### MCP Tools

By default, chatbots use the legacy `execute_sql` tool which allows raw SQL execution. For more structured and secure database access, you can enable MCP (Model Context Protocol) tools.

**Enable MCP tools:**

```typescript
/**
 * Order Management Assistant
 *
 * @fluxbase:description Helps users manage orders
 * @fluxbase:allowed-tables orders,order_items,products,analytics.order_metrics
 * @fluxbase:mcp-tools query_table,insert_record,invoke_function
 * @fluxbase:use-mcp-schema
 */

export default `You are an order management assistant.
You can query orders, create new orders, and call functions.
Current user: {{user_id}}`;
```

**Available MCP tools:**

| Tool                | Description                                                                  | Required Scope      |
| ------------------- | ---------------------------------------------------------------------------- | ------------------- |
| **Data Tools**      |                                                                              |                     |
| `query_table`       | Query a table with filters, ordering, pagination, and optional vector search | `read:tables`       |
| `insert_record`     | Insert a new record into a table                                             | `write:tables`      |
| `update_record`     | Update records matching filters                                              | `write:tables`      |
| `delete_record`     | Delete records matching filters                                              | `write:tables`      |
| **Execution Tools** |                                                                              |                     |
| `invoke_function`   | Call an edge function with body/headers                                      | `execute:functions` |
| `invoke_rpc`        | Execute an RPC procedure with parameters                                     | `execute:rpc`       |
| `submit_job`        | Queue a background job for async execution                                   | `execute:jobs`      |
| `get_job_status`    | Check the status of a submitted job                                          | `execute:jobs`      |
| **Storage Tools**   |                                                                              |                     |
| `list_objects`      | List objects in a storage bucket                                             | `read:storage`      |
| `upload_object`     | Upload a file to a storage bucket                                            | `write:storage`     |
| `download_object`   | Download a file from a storage bucket                                        | `read:storage`      |
| `delete_object`     | Delete a file from a storage bucket                                          | `write:storage`     |
| **Vector Search**   |                                                                              |                     |
| `search_vectors`    | Semantic search over vector embeddings                                       | `read:vectors`      |

**Benefits of MCP tools over `execute_sql`:**

1. **Structured queries**: Tools have typed parameters with validation
2. **Better security**: Scoped permissions per tool (read vs write)
3. **Vector search**: `query_table` supports semantic search on tables with embeddings
4. **Cross-resource access**: Call functions, manage storage, run jobs
5. **Table filtering**: Enforced `allowed-tables` restrictions

**Vector search with `query_table`:**

When a table has a vector/embedding column, the AI can perform semantic search:

```typescript
// The AI might call query_table with:
{
  "table": "documents",
  "vector_search": {
    "query": "How do I reset my password?",
    "column": "embedding",
    "threshold": 0.7
  },
  "limit": 10
}
```

**Qualified table names:**

You can use `schema.table` format in `@fluxbase:allowed-tables` to allow access to tables in different schemas:

```typescript
/**
 * @fluxbase:allowed-tables users,orders,analytics.metrics,billing.invoices
 */
```

- `users`, `orders` → default to `public` schema
- `analytics.metrics` → explicit `analytics` schema
- `billing.invoices` → explicit `billing` schema

**MCP schema fetching:**

When `@fluxbase:use-mcp-schema` is enabled, the chatbot fetches schema information from MCP resources instead of querying the database directly. This provides cached schema data for better performance.

### Settings & Secrets

Chatbots can access system and user settings at runtime using template variables. This allows you to inject API keys, endpoints, and configuration without hardcoding values in your chatbot code.

**Template syntax:**

Use `{{setting.key}}` in your system prompt to reference a setting. Add a scope prefix to control resolution:

| Syntax           | Resolution                | Use Case          |
| ---------------- | ------------------------- | ----------------- |
| `{{key}}`        | User → System fallback    | Default behavior  |
| `{{user:key}}`   | User-only, no fallback    | Per-user API keys |
| `{{system:key}}` | System-only, ignores user | Shared endpoints  |

**Example:**

```typescript
/**
 * Location Assistant
 *
 * @fluxbase:required-settings pelias.endpoint,google.maps.api_key
 */

export default `You help users find locations.

System endpoint (shared): {{system:pelias.endpoint}}
User API key (per-user): {{user:google.maps.api_key}}
Theme preference (with fallback): {{theme.mode}}
Current user: {{user_id}}
`;
```

**How it works:**

1. When a chat starts, Fluxbase loads required settings from the `app.settings` table
2. Scope prefixes control which settings are checked (user-specific, system-wide, or both)
3. Template variables are resolved server-side before the prompt is sent to the LLM
4. Secrets are decrypted automatically (never exposed to clients)

**Setting up values:**

```bash
# System-wide setting (used by {{system:...}} or as fallback for {{key}})
fluxbase settings set pelias.endpoint "https://pelias.example.com"

# User-specific secret (used by {{user:...}})
fluxbase settings set google.maps.api_key "user-api-key" --secret --user abc123
```

**Configuration annotations:**

| Annotation                    | Description                  | Example                          |
| ----------------------------- | ---------------------------- | -------------------------------- |
| `@fluxbase:required-settings` | Comma-separated setting keys | `pelias.endpoint,google.api_key` |

**Reserved template variables:**

| Variable      | Description         |
| ------------- | ------------------- |
| `{{user_id}}` | Current user's UUID |

### Response Language

Control the language of chatbot responses using the `@fluxbase:response-language` annotation. By default, chatbots will respond in the same language as the user's message (auto-detect).

**Auto-detect (default):**

```typescript
/**
 * Multilingual Assistant
 *
 * @fluxbase:response-language auto
 */

export default `You are a helpful assistant.`;
```

With `auto`, if a user asks a question in German, the chatbot responds in German. If they ask in Spanish, it responds in Spanish.

**Fixed language:**

```typescript
/**
 * German Support Bot
 *
 * @fluxbase:response-language German
 */

export default `You are a customer support assistant.`;
```

You can use ISO language codes (`en`, `de`, `fr`, `es`) or language names (`English`, `German`, `French`, `Spanish`, `Deutsch`, `Français`).

**Use cases:**

- **Multilingual applications**: Use `auto` to support users in their preferred language
- **Region-specific bots**: Force a specific language for compliance or brand consistency
- **Internal tools**: Ensure responses match your team's working language

### System Prompt Best Practices

1. **Be Specific**: Clearly define the chatbot's purpose and capabilities
2. **Security Rules**: Emphasize security constraints (e.g., read-only operations)
3. **User Context**: Explain how to use `{{user_id}}` for user-specific queries
4. **Examples**: Include example queries users might ask
5. **Formatting**: Use clear sections with markdown headers

### Variable Substitution

Available template variables:

- `{{user_id}}`: Current authenticated user's ID
- `{{namespace}}`: Current namespace

## Admin Management

Administrators can manage chatbots and AI providers through the admin API.

### Listing Chatbots

```typescript
// List all chatbots (admin view)
const { data, error } = await client.admin.ai.listChatbots();

// Filter by namespace
const { data, error } = await client.admin.ai.listChatbots("production");
```

### Managing Chatbots

```typescript
// Get chatbot details
const { data, error } = await client.admin.ai.getChatbot("chatbot-id");

// Enable/disable a chatbot
const { data, error } = await client.admin.ai.toggleChatbot("chatbot-id", true);

// Delete a chatbot
const { data, error } = await client.admin.ai.deleteChatbot("chatbot-id");
```

### Syncing Chatbots

Sync chatbots from filesystem or API payload:

```typescript
// Sync from filesystem (loads from configured chatbots directory)
const { data, error } = await client.admin.ai.sync();

// Sync with provided chatbot code
const { data, error } = await client.admin.ai.sync({
  namespace: "default",
  chatbots: [
    {
      name: "my-assistant",
      code: chatbotCodeString,
    },
  ],
  options: {
    delete_missing: false, // Don't remove chatbots not in this sync
    dry_run: false, // Preview changes without applying
  },
});

if (data) {
  console.log(`Created: ${data.summary.created}`);
  console.log(`Updated: ${data.summary.updated}`);
  console.log(`Deleted: ${data.summary.deleted}`);
}
```

A sync reapplies the definition, so a setting the definition sets replaces
whatever was changed in the dashboard. The usage limits are the exception:
they are an operator setting. `@fluxbase:daily-limit` and
`@fluxbase:token-budget` own their limit only while they are in the
definition. Leave one out and the value from the dashboard is kept across
syncs (a new chatbot starts from the defaults listed above).

### Provider Management

Configure AI providers (OpenAI, Azure OpenAI, Anthropic Claude, or Ollama):

```typescript
// List providers
const { data: providers } = await client.admin.ai.listProviders();

// Create an OpenAI provider
const { data, error } = await client.admin.ai.createProvider({
  name: "openai-main",
  display_name: "OpenAI (Main)",
  provider_type: "openai",
  is_default: true,
  config: {
    api_key: "sk-...",
    model: "gpt-4-turbo",
  },
});

// Create an Anthropic Claude provider (supports explicit prompt caching via
// cache_control breakpoints — see Prompt Caching below)
const { data: anthropic, error: anthropicErr } =
  await client.admin.ai.createProvider({
    name: "anthropic-main",
    display_name: "Anthropic Claude",
    provider_type: "anthropic",
    config: {
      api_key: "sk-ant-...",
      model: "claude-sonnet-4-5-20250929",
    },
  });

// Set as default
await client.admin.ai.setDefaultProvider("provider-id");

// Delete provider
await client.admin.ai.deleteProvider("provider-id");
```

#### Reasoning effort (OpenAI and Azure OpenAI)

OpenAI and Azure OpenAI providers take an optional `reasoning_effort`. It is
sent as the API's `reasoning_effort`. When it is unset and the request carries
function tools, Fluxbase defaults GPT-6-and-later models to `none`: those
models refuse tools while they reason (table below), so `none` is the only
value that works for them on Chat Completions. An explicit setting always
wins, and requests without tools keep the provider's default. An OpenAI
provider with a custom `base_url` sends nothing unless the effort is set: such
a service shares the model's name, not necessarily its behaviour. In the
dashboard it is the **Reasoning Effort** select of the provider dialog.

```typescript
// Set it when creating a provider
await client.admin.ai.createProvider({
  name: "openai-main",
  provider_type: "openai",
  config: {
    api_key: "sk-...",
    model: "gpt-6.1-terra",
    reasoning_effort: "none",
  },
});

// Change it, or clear it, later: an empty value removes the setting
await client.admin.ai.updateProvider("provider-id", {
  config: { reasoning_effort: "" },
});
```

Which value a model accepts is the provider's to answer; Fluxbase forwards
what was configured. For OpenAI's models that reason by default it decides
whether a chatbot can call tools at all:

| Models                     | Function calls on Chat Completions                                                                      | Setting to use                                               |
| -------------------------- | ------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------ |
| GPT‑5.5 and earlier        | Work as before                                                                                          | leave unset                                                  |
| GPT‑5.6                    | No default is applied; if the model refuses tools while it reasons, the single retry below sends `none` | leave unset, or set `none` to skip the refused first request |
| GPT‑6.1 Terra, GPT‑6 Luna  | Rejected while the model reasons; `none` turns reasoning off                                            | `none`                                                       |
| GPT‑6.2 Astra, GPT‑6.2 Sol | Require the Responses API, which Fluxbase's OpenAI provider does not speak; `none` is rejected          | usable only for chatbots that call no tools                  |

A chatbot that calls tools (SQL, RPC, functions, web search) on a model from
the last row fails every turn with `Function tools with reasoning_effort are
not supported for <model> in /v1/chat/completions` — no effort value fixes
that row, because the model needs the Responses API for tool calls.

For the Terra/Luna row the failure cannot be hit by accident anymore: beyond
the default above, a request whose configured effort the model refuses for
tools is retried once with `none`. The same rules reach Azure OpenAI
deployments, except that deployment names are arbitrary, so the default only
fires for deployments named like a GPT-6 model — the retry covers the rest.
Anthropic and Ollama providers have no such parameter.

Fluxbase leaves `temperature` out of requests to GPT‑5 and later models, which
OpenAI rejects there.

## Security & Best Practices

### Authentication

Chatbots require authentication by default. Configure with `@fluxbase:allow-unauthenticated` for public access.

```typescript
// Authenticated usage (recommended)
const chat = client.ai.createChat({
  token: userJWT, // User's JWT token
  // ... event handlers
});
```

### Row-Level Security

Chatbots respect PostgreSQL Row-Level Security (RLS) policies. Always use `{{user_id}}` in your system prompt to filter user-specific data:

```typescript
export default `
When querying user-specific tables, ALWAYS filter by:
WHERE user_id = '{{user_id}}'

Current user: {{user_id}}
`;
```

### Rate Limiting

Protect your API with rate limits and token budgets:

```typescript
/**
 * @fluxbase:rate-limit 20/min        # 20 requests per minute
 * @fluxbase:daily-limit 500          # 500 requests per day
 * @fluxbase:token-budget 100000/day  # 100k tokens per day
 */
```

### Allowed Operations

Restrict database operations to prevent data modification:

```typescript
/**
 * @fluxbase:allowed-operations SELECT
 * @fluxbase:allowed-tables products,orders
 */
```

### Best Practices

1. **Start with SELECT Only**: Only allow SELECT queries unless you have a specific need
2. **Use RLS**: Implement Row-Level Security policies for all user data
3. **Set Token Budgets**: Prevent runaway costs with daily token limits
4. **Enable Conversation Persistence**: Store chat history for better context
5. **Monitor Usage**: Track token consumption and query patterns
6. **Validate Table Access**: Limit `allowed-tables` to only what's needed
7. **Set Reasonable Limits**: Configure appropriate rate limits for your use case

## Troubleshooting

### Connection Issues

**WebSocket fails to connect:**

- Verify the WebSocket URL is correct
- Check CORS settings if connecting from browser
- Ensure JWT token is valid and not expired
- Verify network allows WebSocket connections

**Connection drops after a minute or so without traffic:**

- The server keeps idle chat connections alive by pinging them every 30
  seconds, which is what stops proxies and load balancers from closing them
  as idle. A client that stops answering the pings is disconnected
- The interval is `ai.chat_ping_interval`
  (`FLUXBASE_AI_CHAT_PING_INTERVAL`); set it to `0` to turn the keepalive
  off
- A reverse proxy in front of Fluxbase should allow WebSocket connections
  to stay idle for longer than that interval

### Rate Limit Errors

**"Rate limit exceeded" error:**

- User has exceeded `@fluxbase:rate-limit` (per minute)
- Wait or increase the limit in chatbot configuration

**"Daily limit exceeded" error:**

- User has exceeded `@fluxbase:daily-limit` (per day)
- Reset occurs at midnight UTC or increase the limit

**"Token budget exceeded" error:**

- Total tokens consumed exceeded `@fluxbase:token-budget`
- Monitor usage via admin API and increase if needed

### Where the counters live

Per-user request and token counters live in the rate limit backend
configured under `scaling.backend` — `local` (the default, per-process
memory), `postgres` or `redis`. With `postgres` or `redis`, the counters
survive a restart and are shared across replicas; with `local`, they are
per-instance and reset when the server restarts. The chat counters use
the same backend as the rest of the platform's rate limiting.

### Provider Configuration

**"No AI provider configured" error:**

- Create at least one AI provider via admin API
- Set a default provider with `setDefaultProvider()`

**"Provider authentication failed" error:**

- Verify API key is correct
- Check provider is enabled
- Ensure API key has sufficient credits/quota

**"Error generating response" (`STREAM_ERROR`):**

- The provider refused the request or failed while answering
- Instance admins get the provider's message as `detail` on the error event,
  shown by the dashboard's chatbot test dialog, and in the server log under
  `Chat stream error`; other users get the generic text only
- Common causes are an account without credits (HTTP 429) and a model that
  will not call functions as configured (HTTP 400)

**"Function tools with reasoning_effort are not supported for \<model\> in /v1/chat/completions":**

- The OpenAI model reasons by default and will not call functions on Chat
  Completions while it does
- This usually fixes itself: with no effort configured Fluxbase sends `none`
  by default for GPT-6-and-later models that carry tools, and an explicit
  effort the model refuses for tools is retried once with `none`. A provider
  with a custom `base_url` gets no default, only the retry. If you still see
  the error, check the provider's `reasoning_effort` setting; see
  [Reasoning effort](#reasoning-effort-openai-and-azure-openai)
- GPT‑6.2 Astra and GPT‑6.2 Sol reject `none` and need the Responses API for
  tool calls, so they cannot run a chatbot that calls tools

### Query Execution Errors

**"Table not allowed" error:**

- Table not in `@fluxbase:allowed-tables` list
- Update chatbot configuration to include the table

**"Operation not allowed" error:**

- Query uses operation not in `@fluxbase:allowed-operations`
- Typically means attempting INSERT/UPDATE/DELETE when only SELECT is allowed

**"Permission denied" error:**

- User lacks PostgreSQL permissions on the table
- Check Row-Level Security policies
- Verify user authentication

## Turn Metadata (`done` event)

Every chat turn ends with a `done` WebSocket event. The payload extends the basic usage shape with optional fields that surface live state to clients:

```typescript
chat.onDone((usage, conversationId, extras) => {
  // Token accounting for the turn that just finished
  console.log(usage?.prompt_tokens, usage?.completion_tokens);
  // cached_tokens: subset of prompt_tokens served from the provider's prompt
  // cache (0 when caching didn't fire). See Prompt Caching below.
  console.log(`  cached: ${usage?.cached_tokens ?? 0}`);

  // Per-user daily quota snapshot at turn end (omitted when the chatbot has
  // no daily-limit / token-budget configured).
  if (extras?.daily_quota) {
    const reqLeft =
      extras.daily_quota.requests.limit - extras.daily_quota.requests.used;
    const tokLeft =
      extras.daily_quota.tokens.limit - extras.daily_quota.tokens.used;
    console.log(`${reqLeft} requests / ${tokLeft} tokens left today`);
  }

  // Intent rules that fired for this turn (omitted when none match or no
  // rules are configured). Use this to log and tune @fluxbase:intent-rules.
  for (const rule of extras?.matched_intent_rules ?? []) {
    console.log(`Rule fired: "${rule.keyword}" →`, rule);
  }
});
```

For the initial load (before any turn is sent), use `fluxbase.ai.getUsage(chatbotId)` to fetch the same quota snapshot via REST:

```typescript
const { data, error } = await client.ai.getUsage("chatbot-uuid");
if (data)
  console.log(
    `${data.requests.limit - data.requests.used} requests left today`,
  );
```

:::note
Quota counters are best-effort in-memory and reset on server restart; per-instance in multi-replica deployments. They are accurate enough for "X left today" displays but not for billing.
:::

## Prompt Caching

Fluxbase enables provider-side prompt caching so the static portion of your chatbot's system prompt is cached across turns of a conversation. The cache is automatic; you don't opt in per chatbot.

**How it works:**

- The static system prompt (your `export default` text + schema description + query guidelines + intent rules) is sent as a separate system message at the start of the conversation.
- The dynamic per-turn context (current user ID, current time, RAG retrieval) is sent as a _second_ system message after the static one, so the static prefix is byte-identical across turns.
- OpenAI caches the byte-identical prefix automatically (≥1024 tokens).
- Anthropic (when configured as the provider) marks the static system block and the last tool definition with `cache_control: {type: "ephemeral"}`, the explicit-cache model. Cached reads are billed at **0.1x** instead of 1x.

**Reading the cache hit rate:**

`usage.cached_tokens` in the `done` event carries the count of input tokens served from cache (0 when caching didn't fire). For Anthropic providers, this is `cache_read_input_tokens`. For OpenAI/Azure, it's `prompt_tokens_details.cached_tokens`.

**Budget impact:**

Cached input tokens are billed at **0x** against the chatbot's `@fluxbase:token-budget` — they cost the provider 0.1x–0.5x, so the user doesn't foot the full bill. Effective daily spend = `(prompt_tokens - cached_tokens) + completion_tokens`.

**Cache-breakers to avoid in your prompt:**

The static prefix is cached up to the first differing token. To maximize cache hits:

- Avoid `{{user_id}}` and user-scoped `{{user:key}}` templates near the top of the system prompt — these vary per user. (Fluxbase already moves `Current user ID` into the dynamic context; user-injected templates in your prompt are your responsibility.)
- Don't put timestamps, request IDs, or other per-turn values in the static portion.

## Multi-Agent Supervisor Mode

By default, Fluxbase chatbots run in **supervisor mode** — a multi-agent pipeline where a routing LLM (the supervisor) decides which specialist agent should handle each turn, the specialist investigates, and a verifier checks the final answer for language consistency and grounding.

Supervisor mode addresses two common failure modes of single-agent chatbots:

- **Wrong tool selection**: a single agent given every tool sometimes answers from memory instead of running SQL. In supervisor mode, the SQL Agent _only_ has the `execute_sql` tool — it cannot make this mistake.
- **Language drift**: tool results come back in English; on long conversations the model's reply sometimes drifts to English even when the user wrote in another language. In supervisor mode, the supervisor detects the user's language once and threads it through every agent; a verifier performs a deterministic Unicode-script check on the final answer.

### Reasoning modes

Control the chatbot's reasoning pipeline with `@fluxbase:reasoning-mode`:

| Value                  | Behavior                                                                                     |
| ---------------------- | -------------------------------------------------------------------------------------------- |
| `supervisor` (default) | Multi-agent pipeline. Recommended for production.                                            |
| `react`                | Legacy single-agent ReAct loop. Forces `think` tool before other tools. Lower cost, simpler. |
| `strict`               | ReAct with stricter enforcement.                                                             |
| `none`                 | No reasoning tool. Direct tool calls only.                                                   |

```typescript
/**
 * Multi-agent supervisor (default — annotation optional).
 * @fluxbase:reasoning-mode supervisor
 */
export default `You are a helpful assistant.`;
```

### Per-agent model overrides

Different specialists benefit from different model tiers. Override per agent:

```typescript
/**
 * Route chitchat to a cheap model, SQL to a strong one.
 *
 * @fluxbase:supervisor-models {
 *   "supervisor": "gpt-4o-mini",
 *   "sql": "gpt-4-turbo",
 *   "chat": "gpt-4o-mini",
 *   "verifier": "gpt-4o-mini"
 * }
 */
export default `You are a helpful assistant.`;
```

Missing keys fall back to the chatbot's main `@fluxbase:model`. This is the most effective cost lever for chatbots with high chitchat ratio.

### Cost expectations

| Turn type                  | LLM calls                                                 |
| -------------------------- | --------------------------------------------------------- |
| Chitchat ("hi", "thanks")  | 2 (supervisor + chat)                                     |
| Single-agent investigative | 3-5 (supervisor + 1-3 SQL iterations + verifier)          |
| Multi-agent investigative  | 5-7 (supervisor + 2 specialists + synthesizer + verifier) |

First-token latency is higher than legacy `react` mode because the supervisor runs before any specialist streams. The trade-off is fewer hallucinated answers and consistent language matching.

### Opting out

If supervisor mode doesn't fit a chatbot, pin the legacy ReAct loop:

```typescript
/**
 * @fluxbase:reasoning-mode react
 */
export default `You are a helpful assistant.`;
```

The ReAct loop remains fully supported and is the right choice for simple low-cost chatbots that don't need multi-agent routing.

### Web Search (Web Agent specialist)

When the supervisor pipeline is enabled, you can also enable the Web Agent — a specialist that answers current-info questions by searching the live web through the tenant's web search integration (Tavily or SearXNG).

Two-part setup:

1. **Tenant/instance level**: configure a web search provider in **AI → Tool Integrations** (UI) or via the `FLUXBASE_AI_TAVILY_API_KEY` or `FLUXBASE_AI_SEARXNG_URL` env vars. See [Tool Integrations](/guides/ai-integrations/) for full setup.

2. **Chatbot level**: opt in via annotation:

   ```typescript
   /**
    * @fluxbase:web-search enabled
    *
    * Optional: restrict results to specific domains
    * @fluxbase:web-search-domains wikipedia.org, docs.python.org
    */
   export default `You are a helpful assistant.`;
   ```

When both are set, the supervisor routes current-info questions ("what's the latest X", "what time does Y close today", "find docs for Z") to the Web Agent automatically. No code changes elsewhere.

If no usable integration resolves — a Tavily one without a key, a SearXNG one without an instance URL — the Web Agent can't run — the supervisor logs an actionable warning and falls back to the ReAct loop (which has no web tool). Check the server logs for `"Web agent routed but no web_search integration resolves"` to confirm the cause, and inspect the [`tool_audit_log`](#observability) table to see whether web searches were actually issued.

See [Multi-Agent Supervisor](/guides/ai-agents/) for the full architecture, agent reference, and verification details.

## Page-aware Chatbots

A common pattern: one assistant chatbot embedded across multiple pages of your application, with different behavior on each page. Instead of creating five separate chatbots (orders, docs, billing, etc.), create one chatbot with **page profiles**.

Page profiles are per-page overrides for the supervisor's routing and per-agent config. The client sends `page_context` with each message; the supervisor looks up the matching profile and uses it to bias routing.

### Defining page profiles

Use the `@fluxbase:page-contexts` annotation with a JSON array:

```typescript
/**
 * App-wide assistant with per-page behavior.
 *
 * @fluxbase:page-contexts [
 *   {
 *     "page": "orders",
 *     "agents": ["sql", "action", "chat"],
 *     "tables": ["orders", "order_items", "customers"],
 *     "suffix": "You are helping on the orders page. Focus on order-related queries."
 *   },
 *   {
 *     "page": "docs",
 *     "agents": ["kb", "chat"],
 *     "kbs": ["product-docs", "faq"],
 *     "suffix": "You are helping on the documentation page. Use KB search."
 *   },
 *   {
 *     "page": "billing",
 *     "agents": ["sql", "chat"],
 *     "tables": ["invoices", "payments"],
 *     "suffix": "Be precise about amounts and dates."
 *   }
 * ]
 */
export default `You are a helpful app assistant.`;
```

**Fields:**

| Field    | Type              | Description                                                                                                                     |
| -------- | ----------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `page`   | string (required) | Page identifier; matches the client's `page_context`                                                                            |
| `agents` | string[]          | Whitelist of specialist agents (`sql`, `kb`, `action`, `chat`, `web`). Agents left out are removed from the route on this page. |
| `tables` | string[]          | Overrides `@fluxbase:allowed-tables` for SQL/Action agents on this page                                                         |
| `kbs`    | string[]          | Overrides `@fluxbase:knowledge-base` for the KB agent on this page                                                              |
| `suffix` | string            | Added to the context of the supervisor and of every specialist that runs for this turn                                          |

All fields except `page` are optional. Empty fields inherit from the chatbot's global config.

### Sending page context from the client

The TypeScript SDK accepts `pageContext` on each `sendMessage` call:

```typescript
chat.sendMessage(convId, "How many orders shipped yesterday?", {
  pageContext: "orders",
});
```

For React/Next.js apps, derive `pageContext` from the router on every message:

```typescript
"use client";
import { usePathname } from "next/navigation";
import { useFluxbaseChat } from "@fluxbase/sdk-react";

export function AppChat() {
  const pathname = usePathname();
  const pageContext = pathname.split("/")[1] || "home";

  const { send } = useFluxbaseChat({
    chatbot: "app-assistant",
    pageContext,
  });
  // ...
}
```

`pageContext` is re-derived on every render and included in each outgoing message. Conversation history persists across page switches — one chat, multiple modes.

### Fallback behavior

If the client sends `page_context` that doesn't match any profile, OR omits `page_context` entirely, the chatbot uses its global config. No error visible to end users — graceful degradation. There is no fallback to a profile named `default`: that profile only applies to a client that sends `page_context: "default"`. A page name without a profile therefore runs without any page `suffix`.

### What happens when a page excludes an agent

The supervisor is told which agents the page allows and normally routes within that list. When it asks for an agent the page leaves out anyway:

- The agent is removed from the route, and the turn runs with the remaining agents.
- If nothing remains, the turn goes to the first entry in the page's `agents` list. Make that entry the page's primary specialist.
- The removed agents are listed in the plan's `dropped_from_route` field, which travels in the `agent_thought` event and is stored with the turn. A warning is logged as well.

A page that leaves out `chat` has nowhere to send a greeting, so "hi" reaches the first-listed specialist. Keep `chat` in every profile, and `web` on pages where current information matters, or omit `agents` altogether.

### When to use one chatbot vs many

Use **one page-aware chatbot** when:

- The same assistant follows the user across your app
- You want shared conversation history across pages
- Per-page differences are mostly routing/data-scope tweaks

Use **separate chatbots** when:

- Each page needs a fundamentally different system prompt or personality
- You want isolated rate limits / token budgets per page
- Different chatbots need different providers or models

## Observability

Every AI tool call is recorded for post-hoc debugging — so "the chatbot didn't do what I expected" is answerable from data rather than guesswork.

### Tool audit log

SQL queries are logged to `ai.query_audit_log` (the pre-existing table). Non-SQL tool calls — `web_search`, `fetch_url`, `invoke_rpc`, `invoke_function`, and custom tools — are logged to the new `ai.tool_audit_log` table:

| Column                      | Description                                                            |
| --------------------------- | ---------------------------------------------------------------------- |
| `tool_name`                 | The tool invoked (e.g. `web_search`, `custom:wayli:search_feed_posts`) |
| `tool_type`                 | Category: `web`, `rpc`, `function`, `custom`                           |
| `arguments`                 | The raw tool-call argument JSON                                        |
| `success` / `error_message` | Outcome                                                                |
| `result_summary`            | Short human-readable result (e.g. `query="berlin events" → 3 results`) |
| `result_meta`               | Structured detail JSON (e.g. `{"results":3,"top_url":"..."}`)          |
| `agent`                     | Which specialist ran it (`web`, `action`, `react`, …)                  |
| `duration_ms`               | Execution time                                                         |

```sql
-- "Did the chatbot search the web for this conversation?"
SELECT tool_name, result_summary, success, created_at
FROM ai.tool_audit_log
WHERE conversation_id = '<conv-id>'
ORDER BY created_at;
```

### Supervisor metadata

Supervisor-mode turns also persist their routing decision, per-agent outputs, and verification report to `ai.messages.metadata`. This is now surfaced through the user conversations API (`GET /api/v1/ai/conversations/:id`) on each assistant message's `metadata` field, so chat UIs can render a debug panel showing _why_ the agent routed the way it did. Look for `metadata.supervisor_plan.route` (the chosen specialists) and `metadata.agent_outputs` (each specialist's final text).

### Diagnosing "web search isn't firing"

1. Check the server logs for `Web agent routed but no web_search integration resolves` → no web search integration is usable (a missing Tavily key or SearXNG instance URL).
2. Query `ai.tool_audit_log` for the conversation → if there are no `web_search` rows, the supervisor never routed to web (a prompt/routing issue) or the agent was gated off.
3. Inspect `ai.messages.metadata.supervisor_plan.route` → confirm whether `web` was in the route at all.

## Evaluation harness

The `internal/ai/eval` package and the corpora in `internal/ai/eval/testdata/` are the regression guard for **supervisor routing**. Each corpus carries the page profiles its cases run against and a list of cases: a message, a page, and the route expected there. A corpus that does not say which agents each page allows measures nothing, because the page decides what a route may contain.

Two corpora ship, and they answer two different questions:

- **`permissive_routing.eval.json`** lets every page use every agent. A case measures which specialist the supervisor picks for a message.
- **`restrictive_routing.eval.json`** narrows the agents per page: its home page has no web search, and no page has small talk. A case measures what happens to a route that asks for an agent the page leaves out. The agent is removed from the route and listed in the plan's `dropped_from_route`.

The deterministic mode runs in CI. A fake provider returns each case's canned plan, so it shows that the parser, the page-profile whitelist and the flow through state apply a plan correctly. It cannot show that the prompt makes a model choose well.

```bash
go test ./internal/ai/ -run TestEvalRoutingCorpus_Deterministic -v
```

The live mode sends each case to a real model and prints the pass rate per corpus. Run it before and after a prompt change to see what the change did. It is off by default, because it costs money.

```bash
FLUXBASE_EVAL_LIVE=1 \
FLUXBASE_EVAL_PROVIDER=openai \        # openai | anthropic | ollama | azure
FLUXBASE_EVAL_API_KEY=... \            # not needed for ollama
FLUXBASE_EVAL_MODEL=gpt-4o-mini \      # required for ollama
go test ./internal/ai/ -run TestEvalRoutingCorpus_Live -v
```

`FLUXBASE_EVAL_BASE_URL` sets the endpoint for Ollama and Azure, or an OpenAI-compatible API. The run passes whatever the pass rate is, so that it measures; set `FLUXBASE_EVAL_MIN_PASS` to a fraction such as `0.8` to turn it into a threshold. On the restrictive corpus a route that names an agent the page leaves out counts as a miss even though the page removes it: the model was told not to.

To add a case, append it to the corpus that asks the question the case is about. Its `page_context` has to be one of the pages in that corpus's `page_profiles`.

**Your own corpus.** `FLUXBASE_EVAL_CORPUS=/path/to/corpus.json` (comma-separated paths) replaces the bundled corpora with your own files, so a project can keep a corpus of its page profiles and real questions in its own repo and run it through this harness — the same validation and scoring apply. Bundled corpora are used when the variable is unset; a path that does not exist refuses the run before any model call.

## Next Steps

- [Knowledge Bases & RAG](/guides/knowledge-bases) - Create knowledge bases for RAG-powered chatbots
- [TypeScript SDK Reference](/api/sdk/readme/) - Full SDK API documentation
- [Row-Level Security](/guides/row-level-security) - Secure your data access
- [Authentication](/guides/authentication) - User authentication setup
- [Rate Limiting](/guides/rate-limiting) - Configure rate limits
- [Monitoring](/guides/monitoring-observability) - Track chatbot usage
