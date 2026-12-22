# ------------------------------------------------------------------------------
# Multi-Stage Dockerfile for Fluxbase (glibc-only, no musl)
# ------------------------------------------------------------------------------
#
# One production image, built on distroless/base-debian12: glibc CGO binary
# (pg_query_go's C parser requires cgo) with Deno, pgschema, Tesseract OCR and
# libvips image transformations. No shell and no package manager inside the
# container; health checks use the built-in `fluxbase-server healthcheck`
# subcommand (the image's HEALTHCHECK), and Kubernetes probes use httpGet on
# /livez and /health.
#
# Two optional capability switches (build-time, both default true):
#   WITH_OCR=false    omit Tesseract OCR (scanned-document ingestion)
#   WITH_VIPS=false   omit libvips storage image transformations
# The build tags follow the switches, so the binary matches the image; the
# features self-disable at runtime and report unavailable via the API.
#
# The image ships no media tools for user code (no ffmpeg, no archive
# utilities). Edge functions and jobs run in a sandbox that cannot spawn
# subprocesses, so a binary in the image would be unreachable from them;
# image resizing is available to user code through the storage transformation
# API and through pure-JavaScript libraries inside the sandbox.
#
# Usage:
#   Production image (default):     docker build -t fluxbase:latest .
#   Without OCR:                    docker build --build-arg WITH_OCR=false .
#   Without OCR and transforms:     docker build --build-arg WITH_OCR=false \
#                                          --build-arg WITH_VIPS=false .
#   Backend only (for testing):     docker build --target go-builder -t fluxbase:backend .
#
# ------------------------------------------------------------------------------

FROM denoland/deno:bin-2.6.4@sha256:6da792238fa246d07e7a4f4ade1ffe43bd8b72a0a7bebb5bc91d437734fd9d42 AS deno-bin

# ------------------------------------------------------------------------------
# Stage 1: Build SDKs and Admin UI
# ------------------------------------------------------------------------------
FROM oven/bun:1.4.5-debian@sha256:3dddea58e1f8f2240eca906b023fedb944f9a8352515a35309fd0c879fe00aaa AS admin-builder

WORKDIR /build

# Install Node.js first so the layer survives source changes (bun has
# compatibility issues with the Vite build, which runs under Node).
RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    set -eu; \
    rm -f /etc/apt/apt.conf.d/docker-clean; \
    apt-get update; \
    apt-get install -y --no-install-recommends nodejs npm; \
    rm -rf /var/lib/apt/lists/*

# Copy workspace manifests and sources (excluding node_modules via .dockerignore).
# Only docs/package.json is needed here: it makes `docs` a resolvable workspace
# for `bun install`. Nothing in the admin build imports the docs sources.
COPY package.json bun.lock ./
COPY sdk/ ./sdk/
COPY sdk-react/ ./sdk-react/
COPY sdk-svelte/ ./sdk-svelte/
COPY sdk-next/ ./sdk-next/
COPY sdk-vue/ ./sdk-vue/
COPY admin/ ./admin/
COPY docs/package.json ./docs/package.json

# Install dependencies (no-cache to avoid integrity issues)
RUN bun install --no-cache

# Build SDK (run from root to ensure proper binary resolution)
RUN bun run --cwd sdk build

# Generate embedded SDK for job and function runtime
RUN mkdir -p /build/internal/jobs /build/internal/runtime \
    && bun run --cwd sdk generate:embedded-sdk

# Build SDK-React
RUN bun run --cwd sdk-react build

# Refresh dependencies to ensure proper symlinks after SDK builds
# (SDK exports point to dist/ which didn't exist during initial install)
RUN bun install

# Build admin UI (use npx with node for better vite compatibility)
RUN cd /build/admin && bunx tsc -b && npx vite build


# ------------------------------------------------------------------------------
# Stage 2: Build Go Binary
# ------------------------------------------------------------------------------
FROM golang:1.26.12-bookworm@sha256:d82c8c8dab5c865232fec0667bc1d1e7796800739ec1cac0c9ba88dd744adeb0 AS go-builder

ARG WITH_OCR=true
ARG WITH_VIPS=true

# Install build dependencies. CGO is required because pg_query_go (used for SQL
# validation) compiles a C parser via cgo. The Tesseract/Leptonica and libvips
# dev packages back the OCR and image-transform code paths and are only
# installed when the corresponding capability is kept.
RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    set -eu; \
    rm -f /etc/apt/apt.conf.d/docker-clean; \
    pkgs="git make gcc g++ pkg-config ca-certificates"; \
    if [ "$WITH_OCR" = true ]; then pkgs="$pkgs libtesseract-dev libleptonica-dev"; fi; \
    if [ "$WITH_VIPS" = true ]; then pkgs="$pkgs libvips-dev"; fi; \
    apt-get update; \
    apt-get install -y --no-install-recommends $pkgs; \
    rm -rf /var/lib/apt/lists/*

WORKDIR /build

# Copy go mod files first for caching
COPY go.mod go.sum ./
RUN go mod download && go mod verify

# Copy source code
COPY . .

# Copy built admin UI
COPY --from=admin-builder /build/admin/dist ./internal/adminui/dist

# Copy generated embedded SDKs
COPY --from=admin-builder /build/internal/jobs/embedded_sdk.js ./internal/jobs/embedded_sdk.js
COPY --from=admin-builder /build/internal/runtime/embedded_sdk.js ./internal/runtime/embedded_sdk.js

# Build arguments for versioning
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown

# Build the Go binary. Build tags follow the capabilities kept in the image:
#   ocr   -> Tesseract (cgo)
#   vips  -> libvips image transformations (cgo)
# With neither tag the stub implementations compile in and the features
# report unavailable at runtime. The binary is glibc-linked (NOT pure-static).
RUN --mount=type=cache,target=/root/.cache/go-build \
    set -eux; \
    BUILD_TAGS=""; \
    if [ "$WITH_OCR" = true ]; then BUILD_TAGS="ocr"; fi; \
    if [ "$WITH_VIPS" = true ]; then BUILD_TAGS="${BUILD_TAGS:+$BUILD_TAGS }vips"; fi; \
    CGO_ENABLED=1 GOOS=linux go build \
      -tags "$BUILD_TAGS" \
      -ldflags="-w -s \
        -X github.com/nimbleflux/fluxbase/internal/buildinfo.version=${VERSION} \
        -X github.com/nimbleflux/fluxbase/internal/buildinfo.commit=${COMMIT} \
        -X github.com/nimbleflux/fluxbase/internal/buildinfo.buildDate=${BUILD_DATE}" \
      -o fluxbase-server \
      ./cmd/fluxbase


# ------------------------------------------------------------------------------
# Stage 3a: Fetch pgschema
# ------------------------------------------------------------------------------
FROM debian:bookworm-slim@sha256:734a72b3d6142a71993b4bc580ca01d8ca687f77a2c422d96a961d3376b179bc AS pgschema-fetcher

# Install pgschema for declarative schema management
# Bumped from 1.7.4 to 1.12.5: fixes plan validation for LANGUAGE sql functions
# with SET search_path that use extension operators (e.g. pgvector <=>), plus
# schema-qualified function-body references (pgplex/pgschema#399).
#
# Upstream publishes no checksums file, so the sha256 of each release binary
# is pinned below and verified before install. Renovate no longer proposes
# pgschema updates (it cannot update the checksum ARGs, so auto-bumps always
# failed the build). Bump deliberately instead:
#   scripts/bump-pgschema.sh <version>
ARG PGSCHEMA_VERSION=1.14.0
ARG PGSCHEMA_SHA256_AMD64=4454e4be42984368d2443265c7b433994d5fd86a5bb311192053126afd23979f
ARG PGSCHEMA_SHA256_ARM64=f94f7b0a46d996d93d2fb2a9fb0d089e5b144b776ea47a26770d78962b2a2f25
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl && rm -rf /var/lib/apt/lists/* \
    && ARCH=$(dpkg --print-architecture) \
    && if [ "$ARCH" = "amd64" ]; then PGSCHEMA_ARCH="linux-amd64"; PGSCHEMA_SHA256="$PGSCHEMA_SHA256_AMD64"; \
    elif [ "$ARCH" = "arm64" ]; then PGSCHEMA_ARCH="linux-arm64"; PGSCHEMA_SHA256="$PGSCHEMA_SHA256_ARM64"; \
    else echo "Unsupported architecture: $ARCH" && exit 1; fi \
    && curl -fsSL "https://github.com/pgplex/pgschema/releases/download/v${PGSCHEMA_VERSION}/pgschema-${PGSCHEMA_VERSION}-${PGSCHEMA_ARCH}" -o /tmp/pgschema \
    && echo "${PGSCHEMA_SHA256}  /tmp/pgschema" | sha256sum -c - \
    && install -m 0755 /tmp/pgschema /usr/local/bin/pgschema


# ------------------------------------------------------------------------------
# Stage 3b: Prepare writable runtime directories.
#
# base-debian12:nonroot runs as uid/gid 65532, but the image runs as uid 1000
# (the uid the historical Debian image used, so bind mounts keep working), and
# distroless has no shell, so we cannot `mkdir`/`chown` inside the runtime
# stage itself. We create the runtime dirs here with the right owner and copy
# them into the runtime stage. Without this, a named or anonymous volume
# mounted on /app/storage is root-owned, the LocalStorage.Health probe cannot
# write .health_check, and validateStorageHealth aborts startup (see
# cmd/fluxbase/main.go).
# ------------------------------------------------------------------------------
FROM debian:bookworm-slim@sha256:734a72b3d6142a71993b4bc580ca01d8ca687f77a2c422d96a961d3376b179bc AS runtime-dirs
RUN mkdir -p /appdir/storage /appdir/config /appdir/data /appdir/logs \
    && chown -R 1000:1000 /appdir


# ------------------------------------------------------------------------------
# Stage 3c: Native libraries for the distroless runtime
#
# Debian is just the package source: the server binary, the OCR tools and every
# library they need are collected into a staging root
# (deploy/docker/stage-natives.sh), except the libraries the distroless base
# already ships.
# ------------------------------------------------------------------------------
FROM debian:bookworm-slim@sha256:734a72b3d6142a71993b4bc580ca01d8ca687f77a2c422d96a961d3376b179bc AS natives

ARG WITH_OCR=true
ARG WITH_VIPS=true

# The same runtime packages the historical Debian image installed, minus the
# shell tools.
RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    set -eu; \
    rm -f /etc/apt/apt.conf.d/docker-clean; \
    pkgs="libstdc++6"; \
    if [ "$WITH_OCR" = true ]; then pkgs="$pkgs tesseract-ocr tesseract-ocr-eng libtesseract5 liblept5 poppler-utils"; fi; \
    if [ "$WITH_VIPS" = true ]; then pkgs="$pkgs libvips"; fi; \
    apt-get update; \
    apt-get install -y --no-install-recommends $pkgs; \
    rm -rf /var/lib/apt/lists/*

COPY --from=go-builder /build/fluxbase-server /work/fluxbase-server
# The distroless base's own libraries: they are never staged over.
COPY --from=gcr.io/distroless/base-debian12:nonroot@sha256:7f0c72cd138b442ae0deeb69c08b1acf5525439ba251a49ad93c320a061567e5 \
    /usr/lib /base/usr/lib
COPY deploy/docker/stage-natives.sh /stage-natives.sh

# Roots beyond what ldd finds in the server binary: programs the server
# executes, data directories, and libraries that are only dlopen'ed.
RUN set -eu; \
    roots="$(ldd /work/fluxbase-server | awk '{ if ($2 == "=>") print $3; else if ($1 ~ /^\//) print $1 }' | grep -E '^/' | tr '\n' ' ')"; \
    if [ "$WITH_OCR" = true ]; then roots="$roots /usr/bin/tesseract /usr/bin/pdftoppm $(echo /usr/share/tesseract-ocr/*/tessdata)"; fi; \
    if [ "$WITH_VIPS" = true ]; then roots="$roots $(echo /usr/lib/*-linux-gnu/vips-modules-*)"; fi; \
    # shellcheck disable=SC2086
    sh /stage-natives.sh /opt/natives /base $roots


# ------------------------------------------------------------------------------
# Stage 4: Production Runtime Image (distroless, glibc CGO binary)
#
#   docker build -t fluxbase:latest .
#
# OCR, image transforms, Deno and pgschema are included; WITH_OCR=false and
# WITH_VIPS=false drop the media stacks at build time. There is no shell or
# package manager inside the container: `docker exec <ctr> sh` and `curl`
# inside the container are not available, so health checks use the built-in
# `fluxbase-server healthcheck` (as the image's HEALTHCHECK does). It runs as
# uid 1000, the uid the historical Debian image used, so bind-mounted storage
# keeps working.
# ------------------------------------------------------------------------------
FROM gcr.io/distroless/base-debian12:nonroot@sha256:7f0c72cd138b442ae0deeb69c08b1acf5525439ba251a49ad93c320a061567e5 AS runtime-full

ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown

LABEL maintainer="Fluxbase Team" \
      description="Fluxbase - Production-Ready Backend-as-a-Service (distroless, no shell)" \
      version="${VERSION}" \
      commit="${COMMIT}" \
      build-date="${BUILD_DATE}" \
      org.opencontainers.image.variant="full"

WORKDIR /app

COPY --from=go-builder /build/fluxbase-server /usr/local/bin/fluxbase-server
COPY --from=deno-bin /deno /usr/local/bin/deno
COPY --from=pgschema-fetcher /usr/local/bin/pgschema /usr/local/bin/pgschema
COPY --from=natives /opt/natives/ /

# Seed writable runtime directories owned by uid/gid 1000 (see runtime-dirs).
# --chown is load-bearing: without it the COPY landed root-owned and the
# storage volume was unwritable for the runtime user.
COPY --from=runtime-dirs --chown=1000:1000 /appdir/storage /app/storage
COPY --from=runtime-dirs --chown=1000:1000 /appdir/config  /app/config
COPY --from=runtime-dirs --chown=1000:1000 /appdir/data    /app/data
COPY --from=runtime-dirs --chown=1000:1000 /appdir/logs    /app/logs

# Same uid/gid as the historical Debian image, so bind-mounted storage keeps
# working.
USER 1000:1000

# deno needs libgcc_s.so.1, which the distroless base does not ship. Take the
# one library from the builder (same Debian release, so the glibc it was built
# against matches). The glob keeps the path architecture-neutral; /lib is on
# the loader's default search path.
COPY --from=go-builder /usr/lib/*-linux-gnu/libgcc_s.so.1 /lib/
# Fail the build instead of shipping an image whose function runtime cannot
# start. Exec form: distroless has no shell. Runs as the image's user.
RUN ["/usr/local/bin/deno", "--version"]

ENV HOME=/tmp \
    TMPDIR=/tmp \
    FLUXBASE_SERVER_ADDRESS=:8080 \
    FLUXBASE_DEBUG=false \
    FLUXBASE_LOGGING_CONSOLE_LEVEL=info \
    FLUXBASE_DATABASE_MAX_CONNECTIONS=25 \
    FLUXBASE_DATABASE_MIN_CONNECTIONS=5

EXPOSE 8080

# Built-in liveness probe: distroless has no shell or wget, so the server
# checks itself (`fluxbase-server healthcheck` GETs /livez over loopback).
# Kubernetes readiness should still hit GET /health for dependency-aware gating.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["fluxbase-server", "healthcheck"]

VOLUME ["/app/storage", "/app/config", "/app/logs"]

ENTRYPOINT ["fluxbase-server"]
