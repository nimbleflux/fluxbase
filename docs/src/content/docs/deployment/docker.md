---
title: "Docker Deployment"
description: Deploy Fluxbase using Docker and Docker Compose. Official images with health checks, embedded admin UI, and automatic migrations.
---

Deploy Fluxbase using Docker and Docker Compose for simple production environments and development.

## Overview

Fluxbase provides official Docker images with:

- Multi-stage build for minimal image size
- Non-root user for security
- Health checks built-in
- Admin UI embedded
- Automatic database migrations

**Image Registry**: `ghcr.io/nimbleflux/fluxbase`

## Image Variants

Fluxbase ships two image variants from a single Dockerfile. The **full** image
is the default (the unsuffixed tag); **lite** is opt-in via a `-lite` tag suffix.

| Variant | Tag example | Base | Includes | Download | On disk |
| --- | --- | --- | --- | --- | --- |
| **full** (default) | `:2026.8.7`, `:latest` | `debian:bookworm-slim` | Shell; OCR (Tesseract); image transformations (libvips) | ~185 MB | ~512 MB |
| **lite** | `:2026.8.7-lite`, `:latest-lite` | distroless (`base-debian12`) | None of the above, and no shell | ~95 MB | ~261 MB |

Sizes are for the `linux/amd64` images: "download" is the compressed size
pulled from the registry and "on disk" is the unpacked image. Both variants
include the Deno runtime for edge functions and jobs and `pgschema` for
declarative schemas. Neither includes ffmpeg, wget or unzip; the full image
keeps `curl` for checks and debugging from inside the container. User code
cannot start subprocesses at all, so media work is done in JavaScript (see
[Jobs: image processing](/guides/jobs/#image-processing)).

### Which should I use?

- **full** — the safe default. Use this if you rely on either of: OCR for
  scanned or image-based PDFs in AI knowledge bases, or storage image
  transformations (resize/reformat via libvips). It also has a shell, which
  makes `docker exec` debugging possible.
- **lite** — half the download and a smaller attack surface: no shell, no
  package manager, and none of the image-processing libraries. Best when you
  don't need OCR or image transforms. Missing capabilities self-disable at
  runtime: the service starts normally, logs a warning, `GET
  /api/v1/storage/config/transforms` reports `"enabled": false`, and image-based
  PDFs are rejected with a clear message instead of being indexed empty.

:::caution
`-lite` images published up to and including `2026.12.3` cannot start the Deno
runtime, so every edge function invocation and Deno job on them fails with
`Execution failed: exit status 127` (the image lacked the `libgcc_s.so.1`
shared library; `/health` stayed green). This is fixed in the next release. On
an older `-lite` tag, switch to the full image if you run functions or jobs.
:::

```bash
# Default (full)
docker pull ghcr.io/nimbleflux/fluxbase:latest

# Lite
docker pull ghcr.io/nimbleflux/fluxbase:latest-lite
```

### Health checks

Both images define the same built-in health check, which needs neither a shell
nor wget:

```bash
fluxbase-server healthcheck   # GETs /livez over loopback; exit code 0 when healthy
```

It takes the port from `FLUXBASE_SERVER_ADDRESS` and accepts `-url` and
`-timeout`. Use it for Compose health checks:

```yaml
healthcheck:
  test: ["CMD", "fluxbase-server", "healthcheck"]
```

Kubernetes liveness and readiness probes should be HTTP GETs against `/livez`
and `/health`.

### Building without OCR or image transforms

OCR and libvips account for about a third of the full image. If you build from
source and need neither, they are independent build arguments:

```bash
docker build --build-arg WITH_OCR=false --build-arg WITH_VIPS=false -t fluxbase .
```

This keeps the Debian base (shell included) and gives a ~120 MB download. The
two features then self-disable exactly as they do on lite. The `-lite` tag
(`FLAVOR=lite`, target `runtime-lite`) always builds without them.

### Full capabilities on distroless (build it yourself)

Debian is in the full image for its shell and package manager only. Every
native library the server needs (libvips, Tesseract and their dependencies)
can be collected at build time instead. The `runtime-full-distroless` stage
does that, with the same capabilities as the full image on the same
distroless base as lite:

```bash
make docker-build FLAVOR=distroless
# or
docker build --target runtime-full-distroless -t fluxbase:distroless .
```

| Variant | On disk | Download | Shell and `curl` in the container |
| --- | --- | --- | --- |
| full (Debian) | ~512 MB | ~175 MiB | yes |
| distroless full | ~426 MB | ~152 MiB | no |

It is not published and still experimental: CI builds it and it has been
exercised end to end (OCR ingestion, image transformations, edge functions),
but only on `linux/amd64`. Before choosing it over the full image, check
that nothing in your tooling runs a shell or `curl` inside the container:
use `fluxbase-server healthcheck` for health checks and the HTTP endpoints
for everything else.

## Quick Start

### 1. Pull the Docker Image

```bash
docker pull ghcr.io/nimbleflux/fluxbase:latest
```

### 2. Run with Docker Compose

Create `docker-compose.yml`:

```yaml
services:
  postgres:
    image: ghcr.io/nimbleflux/fluxbase-postgres:18
    container_name: fluxbase-postgres
    environment:
      POSTGRES_USER: fluxbase
      POSTGRES_PASSWORD: your-secure-password
      POSTGRES_DB: fluxbase
    ports:
      - "5432:5432"
    volumes:
      - postgres_data:/var/lib/postgresql
    networks:
      - fluxbase-network
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U fluxbase"]
      interval: 10s
      timeout: 5s
      retries: 5

  fluxbase:
    image: ghcr.io/nimbleflux/fluxbase:latest
    container_name: fluxbase
    depends_on:
      postgres:
        condition: service_healthy
    environment:
      FLUXBASE_DATABASE_HOST: postgres
      FLUXBASE_DATABASE_PORT: 5432
      FLUXBASE_DATABASE_USER: fluxbase
      FLUXBASE_DATABASE_PASSWORD: your-secure-password
      FLUXBASE_DATABASE_DATABASE: fluxbase
      FLUXBASE_AUTH_JWT_SECRET: "CHANGEME-at-least-32-random-characters"
      FLUXBASE_ENCRYPTION_KEY: "CHANGEME-exactly-32-bytes-random"
      FLUXBASE_SECURITY_SETUP_TOKEN: "CHANGEME-secure-random-token"
      FLUXBASE_BASE_URL: http://localhost:8080
      FLUXBASE_DEBUG: "false"
    ports:
      - "8080:8080"
    volumes:
      - ./storage:/app/storage
      - ./config:/app/config
    networks:
      - fluxbase-network
    restart: unless-stopped

volumes:
  postgres_data:

networks:
  fluxbase-network:
    driver: bridge
```

### 3. Start the Services

```bash
docker compose up -d
```

### 4. Verify Deployment

```bash
# Check container status
docker compose ps

# View logs
docker compose logs -f fluxbase

# Check health endpoint
curl http://localhost:8080/health
```

---

## Production Docker Compose

For production, use `docker-compose.yml` with production hardening. Below is a recommended configuration that includes Dragonfly for distributed state:

**Key environment variables for scaling:**

```bash
# Distributed state backend (uses Dragonfly)
FLUXBASE_SCALING_BACKEND=redis
FLUXBASE_SCALING_REDIS_URL=redis://:${DRAGONFLY_PASSWORD}@dragonfly:6379

# Enable scheduler leader election (prevents duplicate cron jobs)
FLUXBASE_SCALING_ENABLE_SCHEDULER_LEADER_ELECTION=true
```

### Production Configuration

Use this enhanced configuration with production hardening:

```yaml
services:
  postgres:
    image: ghcr.io/nimbleflux/fluxbase-postgres:18
    container_name: fluxbase-postgres
    environment:
      POSTGRES_USER: postgres
      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}
      POSTGRES_DB: fluxbase
      POSTGRES_INITDB_ARGS: "-E UTF8 --locale=en_US.UTF-8"
    ports:
      - "127.0.0.1:5432:5432" # Only bind to localhost
    volumes:
      - postgres_data:/var/lib/postgresql
      - ./backups:/backups
    networks:
      - fluxbase-network
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U postgres"]
      interval: 10s
      timeout: 5s
      retries: 5
    restart: unless-stopped
    # Resource limits
    deploy:
      resources:
        limits:
          cpus: "2"
          memory: 4G
        reservations:
          cpus: "1"
          memory: 2G

  # Dragonfly - Redis-compatible in-memory store (25x faster than Redis)
  # Can be replaced with redis:7-alpine if preferred
  dragonfly:
    image: docker.dragonflydb.io/dragonflydb/dragonfly
    container_name: fluxbase-dragonfly
    command: dragonfly --requirepass ${DRAGONFLY_PASSWORD}
    ports:
      - "127.0.0.1:6379:6379"
    volumes:
      - dragonfly_data:/data
    networks:
      - fluxbase-network
    healthcheck:
      test: ["CMD", "redis-cli", "-a", "${DRAGONFLY_PASSWORD}", "ping"]
      interval: 10s
      timeout: 3s
      retries: 5
    restart: unless-stopped

  fluxbase:
    image: ghcr.io/nimbleflux/fluxbase:latest
    container_name: fluxbase
    depends_on:
      postgres:
        condition: service_healthy
      dragonfly:
        condition: service_healthy
    environment:
      # Database
      FLUXBASE_DATABASE_HOST: postgres
      FLUXBASE_DATABASE_PORT: 5432
      FLUXBASE_DATABASE_USER: postgres
      FLUXBASE_DATABASE_PASSWORD: ${POSTGRES_PASSWORD}
      FLUXBASE_DATABASE_DATABASE: fluxbase
      FLUXBASE_DATABASE_SSL_MODE: disable
      FLUXBASE_DATABASE_MAX_CONNECTIONS: 25
      FLUXBASE_DATABASE_MIN_CONNECTIONS: 5

      # Authentication
      FLUXBASE_AUTH_JWT_SECRET: ${JWT_SECRET}  # Must be changed from default
      FLUXBASE_AUTH_JWT_EXPIRY: 15m
      FLUXBASE_AUTH_REFRESH_EXPIRY: 168h

      # Distributed state (Dragonfly/Redis)
      FLUXBASE_SCALING_BACKEND: redis
      FLUXBASE_SCALING_REDIS_URL: redis://:${DRAGONFLY_PASSWORD}@dragonfly:6379

      # Server
      FLUXBASE_BASE_URL: https://api.yourdomain.com
      FLUXBASE_DEBUG: "false"

      # Email (SendGrid example)
      FLUXBASE_EMAIL_ENABLED: "true"
      FLUXBASE_EMAIL_PROVIDER: sendgrid
      FLUXBASE_EMAIL_FROM_ADDRESS: noreply@yourdomain.com
      FLUXBASE_EMAIL_FROM_NAME: "Your App"
      FLUXBASE_EMAIL_SENDGRID_API_KEY: ${SENDGRID_API_KEY}

      # Storage (S3)
      FLUXBASE_STORAGE_PROVIDER: s3
      FLUXBASE_STORAGE_S3_BUCKET: your-bucket
      FLUXBASE_STORAGE_S3_REGION: us-east-1
      FLUXBASE_STORAGE_S3_ACCESS_KEY: ${AWS_ACCESS_KEY}
      FLUXBASE_STORAGE_S3_SECRET_KEY: ${AWS_SECRET_KEY}

      # Rate Limiting
      FLUXBASE_SECURITY_ENABLE_GLOBAL_RATE_LIMIT: "true"

      # Metrics
      FLUXBASE_METRICS_ENABLED: "true"
      FLUXBASE_METRICS_PORT: 9090
    ports:
      - "8080:8080"
      - "127.0.0.1:9090:9090" # Metrics (internal only)
    volumes:
      - ./storage:/app/storage
      - ./config:/app/config
      - ./logs:/app/logs
    networks:
      - fluxbase-network
    restart: unless-stopped
    healthcheck:
      # The server probes its own liveness endpoint (/livez, no database access).
      # Works for both image variants: the lite image ships no shell or wget.
      test: ["CMD", "fluxbase-server", "healthcheck"]
      interval: 30s
      timeout: 5s
      retries: 3
      start_period: 10s
    deploy:
      resources:
        limits:
          cpus: "4"
          memory: 8G
        reservations:
          cpus: "2"
          memory: 4G

  # Nginx reverse proxy with SSL
  nginx:
    image: nginx:alpine
    container_name: fluxbase-nginx
    depends_on:
      - fluxbase
    ports:
      - "80:80"
      - "443:443"
    volumes:
      - ./nginx.conf:/etc/nginx/nginx.conf:ro
      - ./ssl:/etc/nginx/ssl:ro
      - ./nginx-logs:/var/log/nginx
    networks:
      - fluxbase-network
    restart: unless-stopped

volumes:
  postgres_data:
  dragonfly_data:

networks:
  fluxbase-network:
    driver: bridge
```

Create `.env` file:

```bash
# PostgreSQL
POSTGRES_PASSWORD=your-very-secure-postgres-password

# Dragonfly (Redis-compatible)
DRAGONFLY_PASSWORD=your-very-secure-dragonfly-password

# Fluxbase Auth
JWT_SECRET=your-jwt-secret-at-least-32-characters-long

# Email (SendGrid)
SENDGRID_API_KEY=SG.xxxxxxxxxxxxx

# AWS S3 Storage
AWS_ACCESS_KEY=AKIAXXXXXXXXXXXXXXXX
AWS_SECRET_KEY=xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
```

## **Important**: Add `.env` to `.gitignore`!

## Building Custom Images

### Build from Source

> This section covers building the **Docker image** from source. To build a
> **native binary** (no Docker) on macOS or Linux instead, see
> [Building from Source](../../getting-started/building-from-source/).

```bash
# Clone the repository
git clone https://github.com/nimbleflux/fluxbase.git
cd fluxbase

# Build the image
docker build -t fluxbase:custom .

# With build args for versioning
docker build \
  --build-arg VERSION=1.0.0 \
  --build-arg COMMIT=$(git rev-parse HEAD) \
  --build-arg BUILD_DATE=$(date -u +"%Y-%m-%dT%H:%M:%SZ") \
  -t fluxbase:1.0.0 \
  .
```

### Multi-Architecture Build

```bash
# Enable buildx
docker buildx create --use

# Build for multiple platforms
docker buildx build \
  --platform linux/amd64,linux/arm64 \
  -t ghcr.io/nimbleflux/fluxbase:latest \
  --push \
  .
```

---

## Nginx Configuration

Create `nginx.conf`:

```nginx
events {
    worker_connections 1024;
}

http {
    # Rate limiting
    limit_req_zone $binary_remote_addr zone=api_limit:10m rate=10r/s;

    # Upstream Fluxbase
    upstream fluxbase {
        server fluxbase:8080;
        keepalive 32;
    }

    # Redirect HTTP to HTTPS
    server {
        listen 80;
        server_name api.yourdomain.com;
        return 301 https://$host$request_uri;
    }

    # HTTPS Server
    server {
        listen 443 ssl http2;
        server_name api.yourdomain.com;

        # SSL Configuration
        ssl_certificate /etc/nginx/ssl/cert.pem;
        ssl_certificate_key /etc/nginx/ssl/key.pem;
        ssl_protocols TLSv1.2 TLSv1.3;
        ssl_ciphers HIGH:!aNULL:!MD5;
        ssl_prefer_server_ciphers on;

        # Security Headers
        add_header Strict-Transport-Security "max-age=31536000; includeSubDomains" always;
        add_header X-Frame-Options "SAMEORIGIN" always;
        add_header X-Content-Type-Options "nosniff" always;
        add_header X-XSS-Protection "1; mode=block" always;

        # Logging
        access_log /var/log/nginx/access.log;
        error_log /var/log/nginx/error.log;

        # Client body size (for file uploads)
        client_max_body_size 2G;

        # Proxy settings
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # API endpoints
        location / {
            limit_req zone=api_limit burst=20 nodelay;
            proxy_pass http://fluxbase;
        }

        # WebSocket endpoint (realtime)
        location /realtime {
            proxy_pass http://fluxbase;
            proxy_http_version 1.1;
            proxy_set_header Upgrade $http_upgrade;
            proxy_set_header Connection "upgrade";
            proxy_read_timeout 86400;
        }

        # Health check (no rate limit)
        location /health {
            proxy_pass http://fluxbase;
            access_log off;
        }
    }
}
```

---

## Database Backups

### Automated Backup Script

Create `backup.sh`:

```bash
#!/bin/bash

BACKUP_DIR="/backups"
TIMESTAMP=$(date +%Y%m%d_%H%M%S)
FILENAME="fluxbase_backup_${TIMESTAMP}.sql.gz"

# Create backup
docker exec fluxbase-postgres pg_dump \
  -U postgres \
  -d fluxbase \
  -F c \
  | gzip > "${BACKUP_DIR}/${FILENAME}"

# Keep only last 7 days of backups
find ${BACKUP_DIR} -name "fluxbase_backup_*.sql.gz" -mtime +7 -delete

echo "Backup created: ${FILENAME}"
```

Make it executable:

```bash
chmod +x backup.sh
```

### Schedule with Cron

```bash
# Edit crontab
crontab -e

# Add daily backup at 2 AM
0 2 * * * /path/to/backup.sh >> /var/log/fluxbase-backup.log 2>&1
```

### Restore from Backup

```bash
# Stop the application
docker compose stop fluxbase

# Restore database
gunzip -c /backups/fluxbase_backup_20240126_020000.sql.gz | \
  docker exec -i fluxbase-postgres pg_restore \
    -U postgres \
    -d fluxbase \
    --clean

# Start the application
docker compose start fluxbase
```

---

## Monitoring with Prometheus

Add Prometheus to `docker-compose.yml`:

```yaml
prometheus:
  image: prom/prometheus:latest
  container_name: fluxbase-prometheus
  command:
    - "--config.file=/etc/prometheus/prometheus.yml"
    - "--storage.tsdb.path=/prometheus"
  volumes:
    - ./prometheus.yml:/etc/prometheus/prometheus.yml
    - prometheus_data:/prometheus
  ports:
    - "127.0.0.1:9091:9090"
  networks:
    - fluxbase-network
  restart: unless-stopped

grafana:
  image: grafana/grafana:latest
  container_name: fluxbase-grafana
  environment:
    GF_SECURITY_ADMIN_PASSWORD: ${GRAFANA_PASSWORD}
  volumes:
    - grafana_data:/var/lib/grafana
  ports:
    - "3000:3000"
  networks:
    - fluxbase-network
  restart: unless-stopped
```

Create `prometheus.yml`:

```yaml
global:
  scrape_interval: 15s
  evaluation_interval: 15s

scrape_configs:
  - job_name: "fluxbase"
    static_configs:
      - targets: ["fluxbase:9090"]

  - job_name: "postgres"
    static_configs:
      - targets: ["postgres-exporter:9187"]
```

---

## Logging

### Centralized Logging with Loki

```yaml
loki:
  image: grafana/loki:latest
  container_name: fluxbase-loki
  ports:
    - "127.0.0.1:3100:3100"
  volumes:
    - ./loki-config.yml:/etc/loki/local-config.yaml
    - loki_data:/loki
  networks:
    - fluxbase-network
  restart: unless-stopped

promtail:
  image: grafana/promtail:latest
  container_name: fluxbase-promtail
  volumes:
    - /var/log:/var/log
    - ./promtail-config.yml:/etc/promtail/config.yml
    - /var/lib/docker/containers:/var/lib/docker/containers:ro
  networks:
    - fluxbase-network
  restart: unless-stopped
```

---

## Troubleshooting

### Container Won't Start

```bash
# Check logs
docker compose logs fluxbase

# Common issues:
# 1. Database not ready - wait for healthcheck
# 2. Missing environment variables
# 3. Port already in use

# Verify environment variables
docker compose config

# Check port conflicts
sudo netstat -tlnp | grep 8080
```

### Database Connection Failed

```bash
# Test database connectivity
docker exec -it fluxbase-postgres psql -U postgres -d fluxbase

# Check connection from Fluxbase container
docker exec -it fluxbase curl postgres:5432

# Verify network
docker network inspect fluxbase-network
```

### Out of Memory

```bash
# Check container stats
docker stats

# Increase memory limits in docker-compose.yml
deploy:
  resources:
    limits:
      memory: 8G
```

### Slow Performance

1. **Check database indexes**:

   ```sql
   SELECT schemaname, tablename, indexname
   FROM pg_indexes
   WHERE schemaname = 'public';
   ```

2. **Monitor connection pool**:

   ```sql
   SELECT count(*) FROM pg_stat_activity;
   ```

3. **Enable query logging**:
   ```bash
   FLUXBASE_DEBUG=true
   ```

---

## Upgrading

### Check before you upgrade

- **Password-reset links** (`redirect_to`): a request to `POST /api/v1/auth/password/reset` that
  passes a `redirect_to` is now refused with `400 REDIRECT_URL_NOT_ALLOWED` unless its origin is
  the public base URL, an entry of `cors.allowed_origins`, or one of `auth.allowed_redirect_origins`.
  Earlier versions mailed the reset token to any absolute URL. If your front end passes
  `redirect_to`, make sure the origin it is served from is in one of those lists — a front end that
  is already allowed by CORS needs no change. See
  [Password Reset](/guides/authentication#password-reset).

### Rolling Update

```bash
# Pull latest image
docker compose pull fluxbase

# Recreate container with new image
docker compose up -d --no-deps fluxbase

# Check health
curl http://localhost:8080/health
```

### With Downtime

```bash
# Stop all services
docker compose down

# Pull latest images
docker compose pull

# Start services
docker compose up -d

# Verify
docker compose ps
```

### Rollback

```bash
# Use specific version
docker compose stop fluxbase
docker run -d --name fluxbase ghcr.io/nimbleflux/fluxbase:0.0.1
```

---

## Security Best Practices

1. **Use secrets management**:

   ```bash
   # Docker secrets (Swarm mode)
   echo "my-secret" | docker secret create jwt_secret -
   ```

2. **Run as non-root**:

   ```dockerfile
   USER fluxbase  # Already configured in official image
   ```

3. **Limit container capabilities**:

   ```yaml
   cap_drop:
     - ALL
   cap_add:
     - NET_BIND_SERVICE
   ```

4. **Use read-only filesystem**:

   ```yaml
   read_only: true
   tmpfs:
     - /tmp
     - /app/logs
   ```

5. **Scan images for vulnerabilities**:
   ```bash
   docker scan ghcr.io/nimbleflux/fluxbase:latest
   ```

---

## Next Steps

- [Kubernetes Deployment](/deployment/kubernetes/) - Scale with Kubernetes
- [Production Checklist](/deployment/production-checklist/) - Pre-deployment checklist
- [Scaling Guide](/deployment/scaling/) - Optimize performance
