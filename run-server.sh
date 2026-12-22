#!/bin/bash

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

# Trap SIGINT (Ctrl+C) and SIGTERM
cleanup() {
    echo ""
    echo -e "${YELLOW}Shutting down server...${NC}"
    if [ ! -z "$SERVER_PID" ]; then
        kill $SERVER_PID 2>/dev/null
        wait $SERVER_PID 2>/dev/null
    fi
    echo -e "${GREEN}Server stopped${NC}"
    exit 0
}

trap cleanup SIGINT SIGTERM

# Add Deno to PATH (required for edge functions)
export PATH="$HOME/.deno/bin:$PATH"

# Dev-friendly resource defaults: the server idles at ~63 MB, but the default
# 25-connection pool keeps ~10 idle Postgres backends around (each costing
# memory on the database side). Two connections cover local development fine;
# an explicit FLUXBASE_DATABASE_* value in the environment always wins.
export FLUXBASE_DATABASE_MAX_CONNECTIONS="${FLUXBASE_DATABASE_MAX_CONNECTIONS:-10}"
export FLUXBASE_DATABASE_MIN_CONNECTIONS="${FLUXBASE_DATABASE_MIN_CONNECTIONS:-1}"
# make dev-backend serves the admin UI straight from the embed; with Vite HMR
# (:5050) the embed only hosts the placeholder that links over to it.
export FLUXBASE_ADMIN_ENABLED="${FLUXBASE_ADMIN_ENABLED:-true}"

echo -e "${YELLOW}Starting fluxbase...${NC}"
echo -e "${GREEN}Server will be available at:${NC}"
echo -e "  ${GREEN}API:${NC}  http://localhost:8080/api/v1/"
echo -e "  ${GREEN}Admin UI:${NC}  http://localhost:8080/admin"
echo -e "  ${GREEN}Health:${NC}  http://localhost:8080/health"
echo -e "${YELLOW}Press Ctrl+C to stop${NC}"
echo ""

# Run the server and capture its PID
# Go build tags: defaults to "ocr" (Tesseract OCR for PDF text extraction; needs
# libtesseract + leptonica). `make dev-lite` sets BUILD_TAGS="" for a lite build
# with no C media dependencies (OCR/vips features self-disable at runtime).
BUILD_TAGS="${BUILD_TAGS-ocr}"
TAGS_ARGS=()
[ -n "$BUILD_TAGS" ] && TAGS_ARGS=(-tags "$BUILD_TAGS")
GOGC=50 go run "${TAGS_ARGS[@]}" ./cmd/fluxbase &
SERVER_PID=$!

# Wait for the server process
wait $SERVER_PID
