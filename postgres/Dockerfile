# Fluxbase Postgres - PostgreSQL with popular extensions pre-installed
# https://github.com/nimbleflux/fluxbase
#
# Build args:
#   POSTGRES_VERSION - Full version (e.g., 19.0)
#   POSTGRES_MAJOR   - Major version (e.g., 19)
#
# Usage:
#   docker build --build-arg POSTGRES_VERSION=19.0 --build-arg POSTGRES_MAJOR=19 -t fluxbase-postgres:19.0 .

ARG POSTGRES_VERSION=18.6@sha256:e3d24f6906d0760bf4da0dae872415391ededefad23fd471c47dc53b0ddf3c42
FROM postgres:${POSTGRES_VERSION}

ARG POSTGRES_MAJOR=18

LABEL org.opencontainers.image.source="https://github.com/nimbleflux/fluxbase"
LABEL org.opencontainers.image.description="PostgreSQL ${POSTGRES_MAJOR} with extensions for Fluxbase"
LABEL org.opencontainers.image.licenses="MIT"

# Upgrade base packages before anything else. FROM freezes one Debian
# snapshot, and the installs below only ADD packages — without this, a
# rebuild bakes in whatever base packages were current when the official
# base image was last pushed, and Debian security point releases
# (xxx+debNNuN) never land until upstream happens to rebuild the tag.
# Runs on every build, release and CI alike.
RUN apt-get update \
    && apt-get upgrade -y \
    && rm -rf /var/lib/apt/lists/*

# Add PGDG repo for latest extension packages
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    curl \
    gnupg \
    && curl -fsSL https://www.postgresql.org/media/keys/ACCC4CF8.asc | gpg --dearmor -o /usr/share/keyrings/pgdg.gpg \
    && echo "deb [signed-by=/usr/share/keyrings/pgdg.gpg] http://apt.postgresql.org/pub/repos/apt $(. /etc/os-release && echo $VERSION_CODENAME)-pgdg main" \
       > /etc/apt/sources.list.d/pgdg.list \
    && rm -rf /var/lib/apt/lists/*

# Add TimescaleDB repository
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    curl \
    gnupg \
    && curl -fsSL https://packagecloud.io/timescale/timescaledb/gpgkey | gpg --dearmor -o /usr/share/keyrings/timescaledb.gpg \
    && echo "deb [signed-by=/usr/share/keyrings/timescaledb.gpg] https://packagecloud.io/timescale/timescaledb/debian/ bookworm main" \
       > /etc/apt/sources.list.d/timescaledb.list \
    && rm -rf /var/lib/apt/lists/*

# Install extension packages (version-specific)
# These extensions require external packages to be installed
RUN apt-get update && apt-get install -y --no-install-recommends \
    # PostGIS - Geospatial support (includes raster, topology, tiger geocoder, address standardizer)
    postgresql-${POSTGRES_MAJOR}-postgis-3 \
    postgresql-${POSTGRES_MAJOR}-postgis-3-scripts \
    # pgvector - Vector similarity search for AI/ML
    postgresql-${POSTGRES_MAJOR}-pgvector \
    # pg_cron - Job scheduling
    postgresql-${POSTGRES_MAJOR}-cron \
    # pgsql-http - HTTP client for PostgreSQL
    postgresql-${POSTGRES_MAJOR}-http \
    # pgTAP - Unit testing framework
    postgresql-${POSTGRES_MAJOR}-pgtap \
    # pgAudit - Audit logging
    postgresql-${POSTGRES_MAJOR}-pgaudit \
    # pg_repack - Table reorganization without locks
    postgresql-${POSTGRES_MAJOR}-repack \
    # pgRouting - Geospatial routing
    postgresql-${POSTGRES_MAJOR}-pgrouting \
    # HypoPG - Hypothetical indexes
    postgresql-${POSTGRES_MAJOR}-hypopg \
    && rm -rf /var/lib/apt/lists/*

# TimescaleDB and RUM lag new PostgreSQL majors upstream; PG19 packages do not
# exist yet. Install them only for majors that ship them — 19 builds are
# missing these two until upstream catches up (bring the packages back here).
RUN apt-get update && apt-get install -y --no-install-recommends \
    timescaledb-2-postgresql-${POSTGRES_MAJOR} \
    postgresql-${POSTGRES_MAJOR}-rum \
    || { [ "${POSTGRES_MAJOR}" = "19" ] \
         && echo "timescaledb/rum: no PostgreSQL ${POSTGRES_MAJOR} packages upstream yet - skipped" \
         || exit 1; } \
    && rm -rf /var/lib/apt/lists/*

# Built-in contrib extensions (no install needed, just CREATE EXTENSION):
# - uuid-ossp       : UUID generation functions
# - pgcrypto        : Cryptographic functions
# - pg_trgm         : Trigram text similarity
# - btree_gin       : GIN index support for btree types
# - btree_gist      : GiST index support for btree types
# - hstore          : Key-value data type
# - ltree           : Hierarchical tree-like data type
# - citext          : Case-insensitive text type
# - unaccent        : Text search dictionary for accent removal
# - pg_stat_statements : Query performance statistics

# Copy initialization scripts
COPY init-scripts/ /docker-entrypoint-initdb.d/
