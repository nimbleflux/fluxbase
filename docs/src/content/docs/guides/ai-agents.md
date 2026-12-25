---
title: "Multi-Agent Supervisor"
description: Fluxbase's default chatbot reasoning mode routes user messages through a multi-agent graph — supervisor, SQL, KB, action, chat, synthesizer, verifier — for better tool selection, language matching, and grounded answers.
---

# Multi-Agent Supervisor Mode

By default, Fluxbase chatbots run in **supervisor mode** — a multi-agent pipeline that routes each user message through the right specialist, verifies the answer, and synthesizes multi-source responses into one coherent reply.

This is the recommended mode for production chatbots. It costs slightly more tokens than the legacy single-agent ReAct loop but produces better-structured answers, more reliable SQL investigations, and consistent language matching.

## Why a supervisor?

A single-agent loop (the legacy `react` mode) gives the model all tools and a long prompt, then lets it decide what to do. That works, but it has two well-known failure modes:

1. **Wrong tool selection.** The model answers from memory instead of running SQL, or uses the knowledge-base tool for a data question. A supervisor that _only sees SQL tools_ on the SQL Agent cannot make this mistake.
2. **Language drift.** Tool results come back in English (column names, summaries). On long conversations the model's final answer sometimes drifts to English even when the user wrote in another language.

The supervisor pattern addresses both by **routing at the architecture level**: each specialist agent has a small focused prompt and a constrained tool set, the supervisor detects the user's language once and threads it through every downstream agent, and a verifier performs a deterministic Unicode-script check on the final answer before it ships.

## Architecture

```mermaid
graph TD
    A[User message] --> S[Supervisor]
    S -->|route + plan| R[Router]

    R --> SQL[SQL Agent<br/>execute_sql]
    R --> KB[KB Agent<br/>no tools, chunks retrieved first]
    R --> ACT[Action Agent<br/>invoke_function, invoke_rpc]
    R --> CHAT[Chat Agent<br/>no tools]
    R --> WEB[Web Agent<br/>web_search, fetch_url]

    SQL --> SYNTH
    KB --> SYNTH
    ACT --> SYNTH
    CHAT --> SYNTH
    WEB --> SYNTH

    SYNTH[Synthesizer<br/>merges multi-agent output] --> VERifier
    VERifier[Verifier<br/>language + grounding check] --> OUT[Final answer]
```

Each box is a **node** in a graph executor. The supervisor runs first, decides which specialists to invoke, and stores its plan in graph state. The router fans out (sequentially in v1; parallelism is a planned optimization) and each specialist writes its output to shared state. When two or more specialists produced output, the synthesizer merges them. The verifier runs only when the supervisor flagged the turn as investigative.

## The seven agents

| Agent            | Role                                                                            | Tools                                                           | Default model tier |
| ---------------- | ------------------------------------------------------------------------------- | --------------------------------------------------------------- | ------------------ |
| **Supervisor**   | Reads the user's message, decides which specialists to invoke, detects language | None                                                            | Cheap              |
| **SQL Agent**    | Investigates factual data questions by running SQL queries                      | `execute_sql`                                                   | Strong             |
| **KB Agent**     | Answers conceptual questions from knowledge bases                               | None. Relevant chunks are retrieved before it runs.             | Strong             |
| **Action Agent** | Executes mutations, edge functions, and RPC procedures. With `@fluxbase:confirm-actions` it asks before a call that can write; reads run unasked — `execute_sql`/`query_table`/`vector_search` statements and calls to targets declared `@fluxbase:readonly` | `invoke_function`, `invoke_rpc`, `submit_job`, `get_job_status` | Strong             |
| **Chat Agent**   | Handles greetings, chitchat, follow-ups                                         | None                                                            | Cheap              |
| **Synthesizer**  | Merges multi-agent outputs into one coherent answer in the user's language      | None                                                            | Medium             |
| **Verifier**     | Rule-based language check + optional LLM grounding check                        | None                                                            | Cheap              |

An eighth specialist, the **Web Agent** (`web_search`, `fetch_url`), joins the router only when the chatbot has `@fluxbase:web-search enabled` and a web search integration is configured. See [Tool Integrations](/guides/ai-integrations/).

The supervisor's prompt lists only the agents the chatbot can run — the KB agent exists for chatbots with knowledge bases, the action agent for chatbots with execution tools, and so on. See [What the supervisor offers each chatbot](#what-the-supervisor-offers-each-chatbot).

Specialist prompts are small (~100 lines each) and focused. The SQL Agent's prompt _only_ knows about SQL — it cannot see the KB or action tools. This makes wrong-tool selection structurally impossible.

## The chatbot's own prompt

The prompt an author writes in the chatbot's `export default` reaches every specialist. Each one is sent three system messages:

```text
1. Fluxbase's prompt for that specialist     (what the agent is, which tools it has)
2. The chatbot's prompt, with a short frame  (who it is for, tone, domain rules, output format)
3. The turn's dynamic context                (user, time, schema, page focus)
```

The frame tells the specialist that the prompt was written for the chatbot as a whole. Prompts often describe every agent's job in one place, so a specialist can meet instructions about tools it does not have. It is told to skip those and use what it has.

The order keeps the first two messages stable across turns, so providers that cache a prompt prefix can still do so. The chatbot's prompt changes only when the chatbot does.

Instructions for one specialist only, or for one page only, still belong in the page profile's `suffix` (see [Page-aware chatbots](/guides/ai-chatbots/#page-aware-chatbots)). That text reaches just the agents that run on that page.

The supervisor, synthesizer and verifier do not receive the chatbot's prompt. They route, merge and check; the specialists write the answer.

The prompt is a template literal, so a backtick inside it has to be escaped as `` \` ``. That includes inline code and fenced blocks:

```typescript
export default `You are a railway assistant.
Match names loosely, as in \`name ILIKE '%a%'\`.
Answer with a list of stations.`;
```

An unescaped backtick ends the prompt at that point. Everything written after it is not part of the prompt, and the model never sees it. Fluxbase logs a `Chatbot prompt ends early` warning, with the line number, the first time it loads such a chatbot.

To stop delivering it:

```typescript
/**
 * @fluxbase:supervisor-domain-prompt false
 */
export default `You are a helpful assistant.`;
```

## Page profiles and routing

A chatbot can restrict the agents a page allows with `@fluxbase:page-contexts` (see [Page-aware chatbots](/guides/ai-chatbots/#page-aware-chatbots)). The per-turn context tells the supervisor which agents are available on the current page and which are not, and it routes within that list. The static routing prompt treats that context as authoritative, including for web search: a page that leaves out `web` never routes to it, even when the chatbot has `@fluxbase:web-search enabled` and declares triggers for it.

When the supervisor asks for an agent the page excludes anyway, that agent is removed from the route and listed in the plan's `dropped_from_route` field. If the route is then empty, the turn goes to the first agent in the page's `agents` list. A turn that lands on `chat` this way is not treated as investigative, so its reply is not sent to the grounding check.

## Per-agent model overrides

Different agents benefit from different models. The chat agent doesn't need GPT-4-class reasoning; the SQL agent does. Override per agent with the `@fluxbase:supervisor-models` annotation:

```typescript
/**
 * @fluxbase:supervisor-models {
 *   "supervisor": "gpt-4o-mini",
 *   "sql": "gpt-4-turbo",
 *   "chat": "gpt-4o-mini",
 *   "verifier": "gpt-4o-mini"
 * }
 */
export default `You are a helpful assistant.`;
```

Missing keys fall back to the chatbot's main `@fluxbase:model`. Use this to cut cost on chatbots with high chitchat ratio — the chat agent routes to the cheap model while SQL investigations still get the strong one.

## What the supervisor offers each chatbot

The routing prompt lists only the agents this chatbot can actually run:
`kb` needs knowledge bases and a retrieval service, `action` needs
execution-category MCP tools, `web` needs web search enabled and an
integrations storage. A plan that names an unavailable agent anyway is
substituted visibly — it lands on the plan's `Dropped` list, the same place
page-profile drops go — and the page's fallback agent (or chat) takes the
turn.

## Verification and repair

On investigative turns, the verifier runs two checks before the answer ships:

1. **Language match (always).** Compares the dominant Unicode script of the user's message against the response. If the user wrote in Cyrillic and the answer is Latin, the verifier flags it. This is a stdlib-only check — no LLM call.
2. **Grounding (LLM, investigative only).** When the language check passes and the turn ran tools, the verifier asks a small focused LLM call: "Are all factual claims in the answer supported by the tool results?"

A failed verdict gets **one repair pass**: the model sees the question, the
answer, the findings and the tool results, and its correction streams to the
client in place of the withheld answer. A repair that fails keeps the
original. Either way the verdict travels on the `done` event's `verify`
object (`language_ok`, `grounding_ok`, `issues`, `repaired`), so a client
can show confidence and an app can route on it.

## Streaming and latency

Whether the answer streams depends on the turn, not just the chatbot:

- **Chitchat and single-agent non-investigative turns stream** — the answer
  arrives as deltas while the model writes. `@fluxbase:stream false` opts
  the chatbot out; answers then arrive as one block.
- **Investigative turns wait**: the answer is verified (and possibly
  repaired) before the client sees any of it, so it lands as one block.
- **Multi-agent routes answer through the synthesizer**, which streams the
  merged answer; the specialists behind it run concurrently, and one agent
  failing does not sink the turn — the synthesizer merges what succeeded.
- An answer that stops at the model's token limit is marked `truncated` on
  the `done` event.

If the supervisor hits an internal error mid-turn, the chat falls back to
the ReAct loop and first emits a `progress` event with step `fallback` so
clients can render the mode switch. When the failed turn had already
streamed part of an answer, a `content_reset` event precedes the fallback.

## Long conversations

Everything older than the last few messages is folded into a summary the
specialists see ahead of the verbatim tail — one small LLM call per change
in conversation size, with the previous summary folded in. The routing call
still sees only verbatim messages: routing wants the question, not the
story.

## Cost and latency

| Turn type                  | LLM calls                                                 | Notes                                      |
| -------------------------- | --------------------------------------------------------- | ------------------------------------------ |
| Chitchat ("hi", "thanks")  | 2 (supervisor + chat)                                     | Cheap model on chat; the answer streams    |
| Single-agent investigative | 3-6 (supervisor + 1-3 SQL iterations + verifier + repair) | SQL Agent runs an internal tool loop       |
| Multi-agent investigative  | 5-8 (supervisor + 2 specialists + synthesizer + verifier) | Synthesizer skipped on single-agent routes |

Each specialist call carries the chatbot's own prompt as well, on every iteration of its tool loop, so a long prompt is paid for on each of the calls above. It sits before the dynamic context, so providers that cache a prompt prefix can reuse the first two messages while a turn's tool loop runs. Set `@fluxbase:supervisor-domain-prompt false` to leave it out.

Each specialist call carries the chatbot's own prompt as well, on every iteration of its tool loop, so a long prompt is paid for on each of the calls above. It sits before the dynamic context, so providers that cache a prompt prefix can reuse the first two messages while a turn's tool loop runs. Set `@fluxbase:supervisor-domain-prompt false` to leave it out.

## Opting out

If supervisor mode doesn't fit a chatbot, pin the legacy ReAct loop:

```typescript
/**
 * @fluxbase:reasoning-mode react
 */
export default `You are a helpful assistant.`;
```

The ReAct loop remains fully supported. It runs faster and cheaper, at the cost of the supervisor's quality guarantees.

## See also

- [AI Chatbots](/guides/ai-chatbots/) — overview of chatbot setup and configuration
- [Page-aware chatbots](/guides/ai-chatbots/#page-aware-chatbots) — one chatbot, multiple page profiles
- [AI events reference](/guides/ai-events/) — WebSocket event types
- [Knowledge Bases](/guides/knowledge-bases/) — RAG setup
- [Vector Search](/guides/vector-search/) — embeddings
