---
title: "Tool Integrations"
description: Configure external services (web search via Tavily or SearXNG) that chatbot specialists can call. Supports env/YAML config, admin UI, and API.
---

# Tool Integrations

Fluxbase chatbots can call external services beyond the database — web search being the first-class example. This page covers configuration, the chatbot-side opt-in, and the architecture.

Tool integrations are **separate from AI providers**: they don't do chat completions, don't take a model, and aren't selected per-chatbot via `chatbot.provider_id`. They live in their own `ai.tool_integrations` table with their own CRUD API and admin UI.

## What's available

| Integration type | Providers                         | What it does                                                                                                                                   |
| ---------------- | --------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| `web_search`     | Tavily (v1), SearXNG (v1)         | Search the web for current info. Used by the Web Agent specialist.                                                                             |
| `fetch_url`      | Tavily Extract (v1), direct fetch | Read a single URL as text. Auto-derived from a `web_search` integration; SearXNG has no extract endpoint, so Fluxbase fetches the page itself. |

Future providers (Brave, Jina, custom) fit into the same schema without restructuring.

## Choosing a provider

**Tavily** is a hosted search API with a key and a per-search bill. It returns a synthesized answer alongside the results and extracts pages on request.

**SearXNG** is a self-hosted metasearch engine: no key, no per-search bill, and no third party between Fluxbase and the search engines. You run the instance, so you decide what it may query and how it is rate-limited.

Either one is enough on its own. A chatbot uses whichever `web_search` integration is the default for its tenant.

## Configuration

Set the integration up in one of the following ways. The environment variable, YAML, API and Helm paths all produce the same result.

### 1. Environment variable (simplest)

```bash
# Tavily
export FLUXBASE_AI_TAVILY_API_KEY="tvly-..."
# Optional:
# export FLUXBASE_AI_TAVILY_DEFAULT_DEPTH="advanced"
# export FLUXBASE_AI_TAVILY_BASE_URL="https://api.tavily.com"

# …or SearXNG (self-hosted; no key)
export FLUXBASE_AI_SEARXNG_URL="https://searx.example.com"
# export FLUXBASE_AI_SEARXNG_LANGUAGE="en-US"

# Only needed when both are set: which one the Web Agent uses
# export FLUXBASE_AI_WEB_SEARCH_PROVIDER="searxng"   # "tavily" (the default) or "searxng"
```

When the server starts, it constructs a synthetic `FROM_CONFIG` integration row marked read-only. Chatbots with `@fluxbase:web-search enabled=true` immediately use it. The depth and base URL settings ride along on that row: `tavily_default_depth` is the depth a search uses when the model doesn't choose one.

With both configured and `web_search_provider` unset, Tavily is used. A named provider must have its own setting: `web_search_provider: searxng` without `searxng_url` is a configuration error, reported when the server starts.

### 2. YAML config file

```yaml
ai:
  tavily_api_key: "tvly-..."
  tavily_default_depth: "advanced" # optional: "basic" (default) or "advanced"
  # tavily_base_url: ""                        # optional override
  # …or instead of Tavily:
  # searxng_url: "https://searx.example.com"   # FLUXBASE_AI_SEARXNG_URL
  # searxng_language: "en-US"                  # FLUXBASE_AI_SEARXNG_LANGUAGE (optional)
  # web_search_provider: "searxng"             # only needed when both are set
```

Same synthetic read-only row as env vars.

### 3. Admin UI

Navigate to **AI → Tool Integrations** in the sidebar. Click **New Integration**, fill in:

- **Name**: human label (e.g., "Tavily prod")
- **Provider**: Tavily, or SearXNG (self-hosted). Brave/Jina will appear here when implemented.
- **API Key** (Tavily): your Tavily key (encrypted at rest with AES-256-GCM via the master `FLUXBASE_ENCRYPTION_KEY`)
- **Default Search Depth** (Tavily): `basic` (faster, cheaper) or `advanced` (slower, more thorough). Used whenever the model doesn't pick a depth.
- **Instance URL** (SearXNG): where the instance lives, for example `http://searxng:8080` on a private network
- **Result language** (SearXNG): optional SearXNG language code such as `en-US`, `nl-NL` or `all`. Empty leaves it to the instance's default.
- **Default**: check to make this the default `web_search` integration for the tenant

Click the **Test connection** button in the row's dropdown menu to verify the configuration works. The result is stored on the integration row and surfaced as a status pill in the list. For SearXNG the test is a real one-result search, because answering with its HTML interface instead of JSON is the common misconfiguration.

### 4. API

```bash
# Create (Tavily)
curl -X POST https://your-server/api/v1/admin/ai/integrations \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "Tavily prod",
    "integration_type": "web_search",
    "provider": "tavily",
    "config": {"api_key": "tvly-..."},
    "enabled": true,
    "is_default": true
  }'

# Create (SearXNG) — config.base_url takes the place of the key
curl -X POST https://your-server/api/v1/admin/ai/integrations \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "SearXNG",
    "integration_type": "web_search",
    "provider": "searxng",
    "config": {"base_url": "http://searxng:8080", "language": "en-US"},
    "enabled": true,
    "is_default": true
  }'

# Test connection
curl -X POST https://your-server/api/v1/admin/ai/integrations/$ID/test \
  -H "Authorization: Bearer $TOKEN"
```

Full CRUD endpoints listed in the [API reference](/guides/ai-events/).

### 5. Helm

On Kubernetes the Tavily key comes from a secret, never from a plain value in your values file:

```yaml
config:
  ai:
    enabled: true
    tavily_default_depth: "basic"
    # SearXNG instead of, or next to, the Tavily key
    # searxng_url: "http://searxng.search.svc:8080"
    # searxng_language: "en-US"
    # web_search_provider: "searxng"
existingSecret: "my-fluxbase-secrets" # must contain a `tavily-api-key` entry
# existingSecretKeyRef:
#   tavilyApiKey: "TAVILY_API_KEY"        # only if your secret uses another key name
```

Setting `config.ai.tavily_api_key` also works: the chart then stores it in the Secret it manages. The SearXNG settings are not secrets and go straight into the deployment's environment.

## SearXNG

### Instance requirements

- The instance must list `json` under `search.formats` in its `settings.yml`. Without it the instance answers `403` with its HTML interface, and the integration's Test reports exactly that.
- If the instance's limiter is enabled, allow the Fluxbase server's address (`limiter.trusted_ips`). A rate-limited search fails with a message naming the limiter; the failure is recorded in `ai.tool_audit_log`.

An instance on a private network is the normal deployment — `base_url` may point at one.

### What differs from Tavily

- **No synthesized answer.** SearXNG returns results; the model writes its answer from their snippets.
- **Search depth is ignored.** `search_depth` and `default_depth` have no SearXNG equivalent.
- **Domain restrictions are enforced twice.** The chatbot's `@fluxbase:web-search-domains` and the model's `include_domains` / `exclude_domains` are added to the query as `site:` operators and then checked against every result, so an engine that ignores the operator cannot let a result through. A domain matches itself and its subdomains.
- **`fetch_url` fetches the page directly.** SearXNG does not read pages, so Fluxbase downloads the page and extracts its text (the same 8KB cap applies; it is plain text, not markdown). Only public internet addresses are reached: every request, redirects included, is resolved and checked before it is sent, and the connection is made to the address that was checked. A page behind a login or rendered only by JavaScript yields no text, and the model is told the page could not be read.
- **Audit records name the provider.** `result_meta` on a `web_search` or `fetch_url` entry carries `"provider":"searxng"`, so a difference in answers can be traced to the engine behind them.

## Enable for a chatbot

Tool integrations are tenant-level — but the chatbot decides whether to use them. Add the annotation to the chatbot's source:

```typescript
/**
 * Enable web search for this chatbot.
 * @fluxbase:web-search enabled
 *
 * Optional: restrict results to specific domains
 * @fluxbase:web-search-domains wikipedia.org, docs.python.org, https://news.ycombinator.com
 */
export default `You are a helpful assistant.`;
```

The supervisor's router now includes the **Web Agent** as a routable specialist. When the user asks about current info ("what's the latest X", "what time does Y close today"), the supervisor routes to `web` instead of `chat` with an "I don't know" fallback.

## How the Web Agent works

```
User: "What time does the Berlin zoo close today?"
   │
[SUPERVISOR] routes to ["web"]   (KB has nothing, SQL has nothing, current info needed)
   │
[WEB AGENT]
   ├─ web_search("Berlin zoo closing time today")
   │     → 5 results, top hit zooberlin.de
   ├─ fetch_url("https://www.zooberlin.de/")
   │     → the page's text
   └─ final answer: "Berlin zoo closes at 18:30 today ([source](https://www.zooberlin.de))."
```

The Web Agent emits `agent_thought` events for each step (search query, fetch URL, result summary), so clients can render the thought process in real time. See [Multi-Agent Supervisor](/guides/ai-agents/) for the full event reference.

### Per-turn limits

Whatever the chatbot's `@fluxbase:max-iterations` says, one turn allows at most **6 model iterations** and **8 provider calls** (searches and fetches combined) from the Web Agent. `max-iterations` is shared with the SQL and action agents and is often set high for long investigations; a search is billed per call or rate-limited per instance, so it has its own ceiling. Once the budget is spent, further tool calls are refused, the model is told to answer from the results it already has, and the refusal is recorded in `ai.tool_audit_log`.

## Cost

Tavily pricing (as of this writing):

| Plan       | Cost                                         |
| ---------- | -------------------------------------------- |
| Free       | 1,000 searches/month                         |
| Pro        | $30/month, 4,000 searches, then $0.01/search |
| Enterprise | Custom                                       |

Per chatbot turn that routes to the Web Agent:

- 1-2 Tavily calls (search + optional fetch) ≈ $0.01-0.03
- 1-3 extra LLM calls for the agent's reasoning loop ≈ $0.005-0.02

Typical chatbot with websearch enabled: $5-20/month additional cost on top of the existing LLM provider bill. Disable per chatbot by removing the annotation. The [per-turn limits](#per-turn-limits) bound the worst case of a single turn to 8 provider calls.

SearXNG has no per-search cost. What it costs is hosting the instance and staying within the rate limits of the engines behind it.

## Secrets and encryption

API keys in `tool_integrations.config.api_key` are encrypted at the application layer with AES-256-GCM, keyed by the master `FLUXBASE_ENCRYPTION_KEY`. They never appear in plaintext in API responses (masked to `"***masked***"`).

The key is sent to Tavily as an `Authorization: Bearer` header, which is the method Tavily documents, and also in the request body for self-hosted mirrors that read only the legacy field.

A SearXNG integration has no key: its `config` holds the instance URL and the result language, neither of which is secret.

If the encryption key is missing or changed, decryption fails gracefully — the integration's `api_key` becomes unusable but no other data is lost. Document this clearly in your deploy runbook.

## Multi-tenancy

Each tenant can have its own integrations. Tenant scoping is enforced by the same RLS policies used elsewhere — tenant A's integrations are invisible to tenant B. The synthetic `FROM_CONFIG` row (env/YAML config) is instance-wide and read-only.

A stored integration serves only sessions in the same tenant scope: sessions without a tenant see instance-wide rows, and a tenant's sessions see only that tenant's rows. To give every session on the instance the same provider, use the environment variable.

## See also

- [Multi-Agent Supervisor](/guides/ai-agents/) — where the Web Agent fits in the pipeline
- [AI Chatbots](/guides/ai-chatbots/) — chatbot configuration including the `@fluxbase:web-search` annotation
- [AI events reference](/guides/ai-events/) — WebSocket events emitted by the Web Agent
