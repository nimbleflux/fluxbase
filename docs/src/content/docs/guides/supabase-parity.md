---
title: "Supabase Parity"
description: How Fluxbase maps to Supabase — feature by feature, including the gaps.
---

Fluxbase aims to be a drop-in-enough Supabase alternative for projects built on
its SDK surface. This page maps the two platforms feature by feature, including
what is intentionally different and what is still missing. Supabase naming is
used for the Supabase column; the Fluxbase column names the corresponding
surface (docs link where one exists).

## At parity

| Supabase | Fluxbase | Notes |
| --- | --- | --- |
| PostgREST auto-API | [REST API](/guides/http/) (PostgREST conventions) | CRUD, filters, ordering, pagination, upsert with `Prefer: resolution=…`/`missing=default` semantics |
| GoTrue auth | [Authentication](/guides/authentication/) | Email/password, magic links, OTP, OAuth/OIDC, SAML SSO, MFA/TOTP, CAPTCHA, impersonation, admin users/sessions |
| `signInAnonymously` | [Anonymous sign-in](/guides/authentication/#anonymous-authentication) | Real guest identities, `is_anonymous` claim, conversion by setting credentials |
| Storage | [Storage](/guides/storage/) | Buckets, policies, multipart uploads, signed URLs, sharing |
| Storage image transforms | [Image transformations](/guides/image-transformations/) | libvips-backed resize on download (`/storage/v1/render/…`-style params) |
| Edge Functions (Deno) | [Edge Functions](/guides/edge-functions/) | Deno runtime, JS/TS, npm imports, sandboxed permissions |
| Scheduled Functions / pg_cron | [Jobs](/guides/jobs/) + scheduler | Cron schedules, concurrency guard, retries, progress, worker pools |
| Database Webhooks | [Webhooks](/guides/webhooks/) | INSERT/UPDATE/DELETE triggers, HMAC signing, retries with backoff |
| Realtime (Postgres Changes / Broadcast / Presence) | [Realtime](/guides/realtime/) | WebSocket subscriptions over LISTEN/NOTIFY, presence, tenant-scoped broadcast |
| pgvector embeddings | [Vector search](/guides/vector-search/) + knowledge bases | Collections, OCR ingestion, reranking, chatbots |
| Supabase Studio | [Admin dashboard](/deployment/) | Tables, SQL editor, auth, storage, logs, tenants, monitoring |
| Self-hosting (Docker) | [Docker deployment](/deployment/docker/) | Single distroless image + PostgreSQL |
| Row Level Security | RLS with `auth.*` helper functions | Same policy model; `auth.uid()`, `auth.role()` helpers |
| CLI (migrations, secrets, functions) | [CLI](/cli/) | Migrations, secrets, functions, jobs, branches |

## Partial (differences that matter)

| Area | Supabase | Fluxbase | Migration note |
| --- | --- | --- | --- |
| Anonymous conversion | `updateUser({ email, password })` upgrades an anon identity | The anon user row can be updated by admins (or your backend with a service key) today; a self-service credential-update endpoint is on the roadmap | Data created under the anon identity carries over automatically — it is the same user row |
| Auth emails | Dashboard-editable email templates | [Email settings](/guides/email-services/) via settings | Template variable names differ |
| Database branching | `supabase branch` (hosted) | [Branching](/guides/branching/) with per-tenant clone sources | CLI-managed, ephemeral branches |
| Function log streaming | Real-time function logs in Studio | Live: the execution dialog subscribes over WebSocket (`subscribe_logs`/`execution_log`), and the admin logs page streams every category (`subscribe_all_logs`/`log_entry`) | Different message shapes, same capability |
| Multi-tenancy | Not a Supabase concept | [Tenants](/guides/multi-tenancy/), per-tenant databases/keys/admins | Fluxbase is ahead here — no Supabase equivalent |

## Not yet (roadmap)

| Supabase capability | Status | Notes |
| --- | --- | --- |
| Generated TypeScript types (`supabase gen types`) | [CLI: `fluxbase gen types typescript`](/cli/) | Supabase-shaped `Database` interface: per-table Row/Insert/Update/Relationships, Views, Enums, Json alias; same type quirks (bigint/numeric as string) |
| Phone/SMS auth | Roadmap | OTP infrastructure exists (email OTP); needs SMS providers (Twilio/Vonage) and a phone column on identities |
| Self-service credential update (`updateUser`) | Roadmap | The missing piece for anonymous→permanent conversion from the client |
| tus wire protocol | Roadmap — evaluate | Resumable chunked uploads already exist (see Partial); only the tus wire format itself is absent |
| Storage CDN / caching layer | Roadmap | Serve transforms through a CDN in front; no built-in edge cache |
| Resumable uploads | Chunked upload API: init → per-chunk PUT → complete, with status and abort; sessions persist in the database and survive restarts | Not tus wire-compatible — the storage-js resumable client expects tus; SDK/HTTP clients use the chunked endpoints |
| Flutter/Swift/Python SDKs | Roadmap | TypeScript-family SDKs (ts/react/vue/svelte/next) and Kotlin exist today |
| Realtime WAL-based changes | Evaluating | LISTEN/NOTIFY covers change events; WAL replication would add resume-from-offset durability |
| Edge function live tail in dashboard | Roadmap | Requires the function log stream (above) |

## Wire-compat notes for migrating clients

- The SDK surface mirrors supabase-js method names (`signInWithPassword`-style
  flows, `from().select()`, `signInAnonymously`, `resetPasswordForEmail`) with
  the same option semantics (including `upsert`'s `defaultToNull`, which
  follows PostgREST `missing=default`).
- REST paths use `/api/v1/…` (not `/rest/v1/…`, `/auth/v1/…`, `/storage/v1/…`);
  the SDKs hide the difference. Route-for-route URL parity is not a goal.
- Response envelopes are Supabase-shaped for auth (`user`, `session`) and
  PostgREST-shaped for data (arrays, `Content-Range` headers, empty listings
  as `[]`).
