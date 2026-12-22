#!/usr/bin/env bash
#
# scripts/smoke-test.sh — Verify a running Fluxbase stack actually works.
#
# Brings up nothing itself; pair with deploy/docker-compose.smoke.yml. The CI
# job (and local use) does:
#   docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.smoke.yml up -d
#   ./scripts/smoke-test.sh [options]
#
# What this verifies (the "does the Fluxbase setup actually work?" check):
#   1. GET /health returns 200 with status=ok (the handler pings the database;
#      a broken database answers 503, which the poll rejects).
#   2. GET / returns 200 (root health, DB-ready).
#   3. The running image advertises what it can do:
#        - GET /api/v1/storage/config/transforms reports enabled=true (libvips)
#          and the logs say "Image transformations enabled".
#        - The OCR init appears in the logs when AI is enabled.
#   4. An edge function is created and invoked, and must return a value
#      computed by the Deno runtime. Nothing above the HTTP layer starts Deno,
#      so a broken runtime (a missing shared library, a wrong architecture)
#      passes every other check in this file: the image once shipped without
#      libgcc_s.so.1 and /health stayed green while every invocation failed
#      with "exit status 127". Needs the service role key from the stack's env
#      file (--env-file deploy/.smoke.env).
#   5. Nothing is uploaded here, so an actual resize is not asserted by this
#      lightweight probe; real-image transform coverage lives in
#      internal/storage/transform_real_test.go (vips build) and the download
#      path in test/e2e/storage_transform_test.go.
#
# Fails fast on the first broken expectation. Exits non-zero on failure.

set -euo pipefail

# --- pretty output ------------------------------------------------------------
RED=$'\033[0;31m'
GREEN=$'\033[0;32m'
YELLOW=$'\033[1;33m'
NC=$'\033[0m'

BASE_URL="http://localhost:8080"
COMPOSE_FILES=( -f deploy/docker-compose.yml -f deploy/docker-compose.smoke.yml )
ENV_FILES=()
SCRATCH=$(mktemp -d)
STACK_LOG="$SCRATCH/stack.log"
trap 'rm -rf "$SCRATCH"' EXIT
TIMEOUT=300  # seconds to wait for /health (a fresh stack runs ~150 migrations)

usage() {
    cat <<'EOF'
Usage: scripts/smoke-test.sh [--base-url URL] [--compose-file FILE...]

Verifies a running Fluxbase stack (brought up via docker-compose.smoke.yml).

Options:
  --base-url URL       Base URL of the running stack (default: http://localhost:8080).
  --compose-file FILE  Additional compose -f file(s); the smoke overlay is
                       always included. May be repeated. Used only for log
                       dumping on failure.
  --env-file FILE      The stack's env file (e.g. deploy/.smoke.env). May be
                       repeated; the last one that defines
                       FLUXBASE_SERVICE_ROLE_KEY wins. Given but without a
                       key, the edge function check fails instead of skipping.
  -h, --help           Show this help.
EOF
}

while [ $# -gt 0 ]; do
    case "$1" in
        --base-url) BASE_URL="$2"; shift 2 ;;
        --compose-file) COMPOSE_FILES+=( -f "$2" ); shift 2 ;;
        --env-file) ENV_FILES+=( "$2" ); shift 2 ;;
        -h|--help) usage; exit 0 ;;
        *) echo "${RED}Error: unknown argument '$1'${NC}" >&2; usage >&2; exit 1 ;;
    esac
done

pass() { echo "${GREEN}✓ $1${NC}"; }
fail() { echo "${RED}✗ $1${NC}" >&2; }
info() { echo "${YELLOW}… $1${NC}"; }

dump_logs() {
    echo "${YELLOW}--- stack logs (tail) ---${NC}" >&2
    refresh_stack_log
    tail -100 "$STACK_LOG" >&2 2>/dev/null || true
}

# refresh_stack_log captures the Fluxbase container's log into a file. Every
# check below greps that file: under `set -o pipefail`, piping the log into
# `grep -q` reports a *found* match as a failure whenever the log is longer
# than the pipe buffer, because grep exits on the match and the writer dies of
# SIGPIPE (status 141).
refresh_stack_log() {
    docker compose "${COMPOSE_FILES[@]}" logs --no-color --tail=100000 fluxbase > "$STACK_LOG" 2>&1 || true
}

# has_log reports whether the captured stack log contains $1.
has_log() { grep -aqF -- "$1" "$STACK_LOG"; }

# --- 1. Health check (poll until ready or timeout) ----------------------------
info "Waiting for Fluxbase health at $BASE_URL/health (up to ${TIMEOUT}s)..."
HEALTH_OK=false
for _ in $(seq 1 "$TIMEOUT"); do
    if body=$(curl -fsS "$BASE_URL/health" 2>/dev/null); then
        HEALTH_OK=true
        break
    fi
    sleep 1
done

if [ "$HEALTH_OK" != "true" ]; then
    fail "Fluxbase did not become healthy within ${TIMEOUT}s"
    dump_logs
    exit 1
fi

if ! echo "$body" | grep -q '"status"[[:space:]]*:[[:space:]]*"ok"'; then
    fail "Health response missing status=ok: $body"
    dump_logs
    exit 1
fi

# status=ok already means the database is connected: handleHealth answers
# 503 with status=degraded when its database ping fails, and the poll above
# only accepts a 200.
pass "GET /health -> status=ok (database pinged)"

# --- 2. Root health -----------------------------------------------------------
if ! curl -fsS "$BASE_URL/" >/dev/null 2>&1; then
    fail "GET / (root health) did not return 2xx"
    dump_logs
    exit 1
fi
pass "GET / -> 2xx"

# --- 3. Startup-log and capability assertions ---------------------------------
info "Inspecting Fluxbase startup logs for capability signals..."
refresh_stack_log

# Image transformations must be advertised only when the build can perform
# them; clients use this flag to decide whether to request resized variants.
TRANSFORMS=$(curl -fsS "$BASE_URL/api/v1/storage/config/transforms" 2>/dev/null || true)
if [ -z "$TRANSFORMS" ]; then
    fail "GET /api/v1/storage/config/transforms did not answer"
    dump_logs
    exit 1
fi

if echo "$TRANSFORMS" | grep -q '"enabled"[[:space:]]*:[[:space:]]*true'; then
    pass "image transformations advertised"
else
    fail "/storage/config/transforms does not report enabled=true (built with WITH_VIPS=false?): $TRANSFORMS"
    dump_logs
    exit 1
fi
if has_log "Image transformations enabled"; then
    pass "libvips initialized (log)"
else
    fail "no 'Image transformations enabled' log (stub build?)"
    dump_logs
    exit 1
fi
# distroless has no shell, so tesseract cannot be exec'd in the container;
# whether OCR actually initializes depends on AI being enabled, so fall back
# to the log signal.
if has_log "OCR service initialized"; then
    pass "OCR service initialized (log)"
else
    echo "${YELLOW}! no 'OCR service initialized' log (AI disabled? Tesseract presence is asserted by the build)${NC}"
fi

# --- 4. Edge function runtime starts and runs code ----------------------------
SERVICE_ROLE_KEY=""
for f in ${ENV_FILES[@]+"${ENV_FILES[@]}"}; do
    if [ -f "$f" ] && grep -qE '^FLUXBASE_SERVICE_ROLE_KEY=.+' "$f"; then
        SERVICE_ROLE_KEY=$(grep -E '^FLUXBASE_SERVICE_ROLE_KEY=' "$f" | tail -1 | cut -d= -f2-)
        SERVICE_ROLE_KEY=${SERVICE_ROLE_KEY#\"}
        SERVICE_ROLE_KEY=${SERVICE_ROLE_KEY%\"}
    fi
done

if [ -z "$SERVICE_ROLE_KEY" ]; then
    if [ ${#ENV_FILES[@]} -gt 0 ]; then
        fail "no FLUXBASE_SERVICE_ROLE_KEY in ${ENV_FILES[*]}; cannot exercise the edge function runtime"
        exit 1
    fi
    echo "${YELLOW}! No --env-file given: edge function runtime not exercised${NC}"
else
    FNAME="smoke-runtime-$(date +%s)"
    # One line with no backslashes, so escaping its double quotes is all the
    # JSON string needs.
    FUNC_CODE='export default async function handler(req) { return new Response(JSON.stringify({ runtime: "deno", version: Deno.version.deno }), { headers: { "content-type": "application/json" } }); }'
    ESCAPED_CODE=$(printf '%s' "$FUNC_CODE" | sed 's/"/\\"/g')
    FUNC_BODY=$(printf '{"name":"%s","verify_jwt":false,"enabled":true,"code":"%s"}' "$FNAME" "$ESCAPED_CODE")

    CODE=$(curl -s -o "$SCRATCH/fn-create.json" -w '%{http_code}' --max-time 30 -X POST "$BASE_URL/api/v1/functions" \
        -H "Authorization: Bearer $SERVICE_ROLE_KEY" -H "Content-Type: application/json" --data "$FUNC_BODY")
    if [ "$CODE" != "200" ] && [ "$CODE" != "201" ]; then
        fail "create edge function -> $CODE: $(head -c 300 "$SCRATCH/fn-create.json")"
        dump_logs
        exit 1
    fi
    pass "create edge function -> $CODE"

    # A cold runtime starts a Deno process; allow the default function timeout.
    CODE=$(curl -s -o "$SCRATCH/fn-invoke.json" -w '%{http_code}' --max-time 120 -X POST \
        "$BASE_URL/api/v1/functions/$FNAME/invoke" \
        -H "Authorization: Bearer $SERVICE_ROLE_KEY" -H "Content-Type: application/json" --data '{}')
    if [ "$CODE" != "200" ] || ! grep -q 'deno' "$SCRATCH/fn-invoke.json" \
        || ! grep -qE '[0-9]+\.[0-9]+\.[0-9]+' "$SCRATCH/fn-invoke.json"; then
        fail "invoke edge function -> $CODE: $(head -c 300 "$SCRATCH/fn-invoke.json")"
        dump_logs
        exit 1
    fi
    pass "edge function ran in the Deno runtime: $(head -c 160 "$SCRATCH/fn-invoke.json")"

    # The fresh-boot workflow restarts this stack on the same volume, so do not
    # leave the probe function behind.
    curl -s -o /dev/null --max-time 30 -X DELETE "$BASE_URL/api/v1/functions/$FNAME" \
        -H "Authorization: Bearer $SERVICE_ROLE_KEY" || true
fi

echo ""
echo "${GREEN}=== Smoke test PASSED ===${NC}"
