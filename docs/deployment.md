# Deployment Guide

Complete guide for deploying GOMSGGW.

---

## Prerequisites

- Docker & Docker Compose
- PostgreSQL (or use included container)
- Carrier API credentials (Telnyx, Twilio, OneVoicePlus/Telus, etc.)

---

## Quick Start

```bash
# Clone
git clone https://github.com/sagostin/gomsggw.git
cd gomsggw

# Configure
cp sample.env .env
# Edit .env with your settings

# Build & Run
./build.sh
docker-compose up -d
```

---

## Environment Configuration

### Required Variables

```bash
# Encryption (REQUIRED - generate a 32-char random string)
ENCRYPTION_KEY=your-32-character-encryption-key

# Admin API Key
API_KEY=your-admin-api-key

# PostgreSQL
POSTGRES_HOST=postgres
POSTGRES_USER=smsgw
POSTGRES_PASSWORD=your-secure-password
POSTGRES_DB=smsgw
```

### Server Ports

```bash
# Web API
WEB_LISTEN=0.0.0.0:3000

# SMPP (for Zultys, legacy clients)
SMPP_LISTEN=0.0.0.0:2775

# MM4 (for MMS)
MM4_LISTEN=0.0.0.0:2566

# Prometheus metrics
PROMETHEUS_LISTEN=:2550
PROMETHEUS_PATH=/metrics
```

### Carrier Configuration

> [!NOTE]
> Carriers are managed via the REST API, not environment variables. Use the CLI tool or `POST /carriers` to add carriers (twilio, telnyx, onevoiceplus) after initial startup. See [API Reference](api_reference.md) for the request shape.

### Timeout and Retry Behavior

```bash
WEBHOOK_TIMEOUT_SECS=10
SMPP_TIMEOUT_SECS=30
```

Webhook timeout and SMPP keepalive timeout are honored. Retry-count, retry-delay, MM4-timeout, and sender-notification variables are loaded but do not tune the current generic router, which retries up to three times with a ten-second sleep.

### MMS Configuration

```bash
# Public base URL — REQUIRED for outbound MMS. The gateway embeds this
# in absolute media URLs (e.g. https://sms.example.com/media/<token>) that
# carriers fetch. Use the public host-mapped URL, not an unpublished container port.
# Switch to https://your-public-host after configuring the TLS reverse proxy.
SERVER_ADDRESS=http://your-public-host

# Media transcoding temp directory
TRANSCODE_TEMP_PATH=./transcode

# MM4 settings
MM4_ORIGINATOR_SYSTEM=system@your-domain.com
MM4_MSG_ID_HOST=your-domain.com
MM4_DEBUG=false
```

### Logging

```bash
# Loki (optional; sample.env enables it, so disable unless configured)
LOKI_ENABLED=false
LOKI_URL=http://loki:3100/loki/api/v1/push
LOKI_USERNAME=
LOKI_PASSWORD=

# Debug mode
DEBUG=false
```

---

## Docker Compose

### docker-compose.yml

This is the current `docker-compose.yml` in the repo root:

```yaml
version: '3.8'

services:
  postgres:
    image: postgres:17-alpine
    container_name: gomsggw-db
    env_file:
      - .env
    environment:
      - POSTGRES_USER=${POSTGRES_USER}
      - POSTGRES_PASSWORD=${POSTGRES_PASSWORD}
      - POSTGRES_DB=${POSTGRES_DB}
    volumes:
      - ./postgres_data:/var/lib/postgresql/data
    ports:
      - "5432:5432"
    restart: always
    networks:
      - gomsggw-network
    healthcheck:
      test: [ "CMD-SHELL", "pg_isready -U ${POSTGRES_USER} -d ${POSTGRES_DB}" ]
      interval: 10s
      timeout: 5s
      retries: 5

  gomsggw:
    image: gomsggw:latest
    container_name: gomsggw
    env_file:
      - .env
    restart: always
    depends_on:
      postgres:
        condition: service_healthy
    networks:
      - gomsggw-network
    ports:
      - "80:3000" # Web API
      - "2775:2775" # SMPP
      - "2566:2566" # MM4
    environment:
      - SERVER_ID=gomsggw1
      - POSTGRES_HOST=postgres

  admin-ui:
    build:
      context: ./admin-ui
    container_name: gomsggw-admin-ui
    restart: always
    depends_on:
      - gomsggw
    networks:
      - gomsggw-network
    ports:
      - "8080:80" # Admin control panel → http://<host>:8080/ui/
    environment:
      # In-stack: nginx inside this container proxies the admin API to the gateway
      - GATEWAY_URL=http://gomsggw:3000

networks:
  gomsggw-network:
    # Explicit name so admin-ui/docker-compose.yml (standalone mode) can
    # attach to the same network externally.
    name: gomsggw-network
    driver: bridge

volumes:
  postgres_data:
```

The `admin-ui` service builds the Vue 3 admin control panel from `admin-ui/` and serves it on port 8080 (path `/ui/`), with the admin API proxied in-stack to the gateway — no CORS configuration required. From the host, the gateway API is `http://localhost` because host port `80` maps to container port `3000`; direct-binary/default access uses `http://localhost:3000`. See [admin-ui/README.md](../admin-ui/README.md) and [Caddyfile.example](../Caddyfile.example) for TLS fronting options.

> [!NOTE]
> **Prometheus port (2550) is intentionally not exposed** in the default compose file. Prometheus scrapes the gateway's metrics endpoint over `gomsggw-network`. To scrape from your host, add `- "2550:2550"` to the `gomsggw` service `ports:` list and then use `http://localhost:2550/metrics`; do not use that host URL with the unmodified Compose file.

> [!WARNING]
> The default compose file publishes the PostgreSQL port (`5432:5432`) on the host. For production, remove that line and let the gateway reach the database over the internal `gomsggw-network` only.

### Build & Run

```bash
# Build image
./build.sh

# Start services
docker-compose up -d

# View logs
docker-compose logs -f gomsggw

# Stop
docker-compose down
```

---

## Initial Setup

Follow [Admin Onboarding](admin_onboarding.md) for the complete portal/API workflow. The required order is:

1. Start services and verify `/health`.
2. Add a supported carrier with name equal to its backend type (`twilio`, `telnyx`, or `onevoiceplus`).
3. Create the client, configure settings separately, and add numbers.
4. Configure the carrier callback with the generated carrier UUID and verify with controlled traffic.

Do not use the older CLI examples with a blank Telnyx password. Supply every field for a usable carrier and put the actual API key in Telnyx's `password`. Blank required fields are rejected with `400`.

---

## Zultys Configuration

On the Zultys MX system:

| Setting | Value |
|---------|-------|
| SMPP Host | `gateway-ip` |
| SMPP Port | `2775` |
| System ID | Client username from gateway |
| Password | Client password from gateway |
| Bind Type | Transceiver |

---

## Bicom Configuration

On Bicom PBXware:

1. Create a web client in the gateway with `api_format: bicom` and `auth_method: bearer`.
2. Configure PBXware SMS Connector:
   - **Webhook URL**: the gateway's externally reachable `/messages/send` URL, using the public host-mapped origin (or `http://gomsggw:3000/messages/send` only from the Compose network)
   - **Auth Token**: `base64(username:password)`
   - **Inbound URL**: Your PBXware /smsservice/connector endpoint

---

## Health Checks

```bash
# API health (root Compose maps host port 80 to gateway port 3000)
curl http://localhost/health

# Connection stats
curl -u admin:API_KEY http://localhost/stats

# Direct-binary/default API alternative: http://localhost:3000

# Prometheus metrics, only after publishing 2550:2550 or from the private network
curl http://localhost:2550/metrics
```

---

## Troubleshooting

### SMPP Connection Issues

```bash
# Check SMPP is listening
nc -zv gateway-ip 2775

# Check logs for bind attempts
docker-compose logs gomsggw | grep HandleBind
```

### Webhook Failures

```bash
# Check logs for webhook errors
docker-compose logs gomsggw | grep webhook
```

### Database Issues

```bash
# Check PostgreSQL connection
docker-compose exec postgres psql -U smsgw -c "SELECT 1"
```

## Upgrading an existing install to the admin portal release

New installs can skip this. For a gateway that already has message history, do these before deploying. Take a backup first (`scripts/backup.sh`).

### 1. Check per-number limits: they start being enforced

Before this release, per-number limits never applied. The usage query for them used MySQL syntax that fails on Postgres, and the limit check skipped any limit whose query failed. Client-wide limits were unaffected. Now per-number limits work, so a number with an old or low limit starts rejecting outbound messages as soon as you deploy. List the numbers that have one:

```sql
SELECT c.username, n.number, s.sms_burst_limit, s.sms_daily_limit, s.sms_monthly_limit,
       s.mms_burst_limit, s.mms_daily_limit, s.mms_monthly_limit
FROM number_settings s
JOIN client_numbers n ON n.id = s.number_id
JOIN clients c ON c.id = n.client_id
WHERE GREATEST(s.sms_burst_limit, s.sms_daily_limit, s.sms_monthly_limit,
               s.mms_burst_limit, s.mms_daily_limit, s.mms_monthly_limit) > 0;
```

Set a limit to `0` to fall back to the client's limit.

### 2. Pre-create the message indexes on a large table

On startup the gateway adds a `status` column and seven indexes to `msg_record_db_items`. Startup creates them in a way that blocks new message rows from being written until it finishes. On a table with millions of rows that can stall messages and delay startup, possibly long enough for a health check to restart the container. Create them beforehand without blocking. Startup skips any index that already exists with the same name. Run each statement on its own, not inside a transaction (Postgres won't run `CONCURRENTLY` in one):

```sql
ALTER TABLE msg_record_db_items ADD COLUMN IF NOT EXISTS status varchar(16) NOT NULL DEFAULT 'sent';
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_msg_record_db_items_to ON msg_record_db_items ("to");
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_msg_record_db_items_from ON msg_record_db_items ("from");
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_msg_record_db_items_received_timestamp ON msg_record_db_items (received_timestamp);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_msg_record_db_items_log_id ON msg_record_db_items (log_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_msg_record_db_items_carrier_msg_id ON msg_record_db_items (carrier_msg_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_msg_client_time ON msg_record_db_items (client_id, received_timestamp);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_msg_status_time ON msg_record_db_items (status, received_timestamp);
```

Adding the `status` column with a default is a quick change on Postgres 11 and later. Existing rows read as `sent`.

### 3. Behaviour changes to tell people about

- **`GET /messages/history` (client API):** now includes failed and rejected messages, with `status` and `status_reason` fields. An integration that treats every row as delivered will miscount.
- **Grafana and raw SQL:** queries on `msg_record_db_items` that count rows now include failures. Add `status NOT IN ('failed','rejected')` to count only messages that went out.
- **Limit counting:** failed and rejected messages no longer count toward limits. That includes messages a carrier later reports as undelivered.
- **Twilio:** when `SERVER_ADDRESS` is set, sends ask Twilio for delivery reports at the carrier's `/inbound/{uuid}` URL. This replaces any status callback set on the Twilio messaging service.
- **`GET /carriers`:**
  - no longer returns `username` or `password`
  - adds `uuid`, `profile_id`, `inbound_url`, `number_count`, `status` and `health`
  - returns `[]` instead of `null` when empty
- **`POST /carriers`:**
  - rejects types other than `telnyx`, `twilio` and `onevoiceplus` before saving anything
  - requires `username` only for Twilio
- **Admin changes are recorded:** every admin `POST`/`PUT`/`PATCH`/`DELETE` is written to `admin_audit_logs`. Secrets in request bodies are redacted.

### 4. Growing tables

`admin_audit_logs` and `session_events` have no automatic cleanup. `session_events` grows fastest: MM4 opens a session per picture message, so it can record a connect and a disconnect for nearly every MMS. Trim them on a schedule if needed, for example:

```sql
DELETE FROM session_events WHERE created_at < now() - interval '90 days';
DELETE FROM admin_audit_logs WHERE created_at < now() - interval '1 year';
```

## Backup & Recovery

Backups are local-only by default; FTP offsite upload is opt-in. Schedule
`scripts/backup.sh` with cron or a systemd timer, and layer borg (or similar)
on top of the completed runs for offsite copies.

See [Backup & Restore Guide](backup.md) for setup, scheduling, borg, and
restore procedures.

---

## Production Considerations

After deployment, continue with [Admin Onboarding](admin_onboarding.md) for carrier/client/number provisioning and [Direct Integration](direct_integration.md) for web-client verification.

1. **Use HTTPS** - Put behind nginx/traefik with TLS
2. **Firewall** - Restrict SMPP/MM4 to known IPs
3. **Backups** - Schedule `scripts/backup.sh` locally, then replicate `completed/` offsite (borg recommended; FTP is opt-in and plaintext)
4. **Monitoring** - Export Prometheus metrics to Grafana
5. **Log aggregation** - Set `LOKI_ENABLED=true` only when a Loki service is configured; `sample.env` enables it by default
