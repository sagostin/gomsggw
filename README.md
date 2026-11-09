# GOMSGGW Messaging Gateway

A high-performance multi-protocol messaging gateway bridging **SMPP/MM4** (legacy clients) and **REST API/Webhooks** (web clients) with unified message routing, usage limits, and comprehensive logging.

---

## Quick Start

```bash
git clone https://github.com/sagostin/gomsggw.git
cd gomsggw
cp sample.env .env
# Edit .env with your settings (see Configuration below)
./build.sh
docker-compose up -d
```

> If you run the binary directly (e.g. `./gomsggw` outside Docker), the Go binary auto-loads `.env` from the working directory via `godotenv`. Set the variables however you like (systemd unit, k8s ConfigMap, etc.) and skip the `.env` file.

---

## Features

### Multi-Protocol Support

| Protocol | Direction | Use Case |
|----------|-----------|----------|
| SMPP | Bidirectional | Zultys MX, legacy PBX |
| MM4 | Bidirectional | MMS via legacy |
| REST API | Outbound | Web apps, Bicom PBXware |
| Webhooks | Inbound | Web apps, Bicom PBXware |

### Client Types

| Feature | Legacy | Web |
|---------|--------|-----|
| Protocol | SMPP/MM4 | REST/Webhook |
| Auth | SMPP Bind | HTTP Basic/Bearer or tenant API key |
| Message Splitting | Protocol-based | Webhook splitting setting is stored but not currently enforced |
| API Format | N/A | generic, bicom, telnyx |
| Use Case | Zultys MX | Bicom PBXware, Web Apps |

### Additional Features

- **Usage Limits** - Burst/daily/monthly quotas (SMS & MMS) with timezone support
- **Number Organization** - Tags and groups for metadata, reporting, usage responses, and generic-format webhook payloads
- **Per-Number Auto-Reply** - Configurable auto-response on inbound (SMS + MMS) with STOP respect and per-texter cooldown
- **Per-Number Email Delivery** - Deliver inbound SMS/MMS to email recipients asynchronously, alongside or instead of the normal endpoint
- **MMS Transcoding** - Automatic media optimization for carrier limits
- **Enhanced Logging** - Client types, delivery methods, segment tracking
- **Webhook Timeout** - Per-client timeout override; the current generic retry path is fixed at three retries with a ten-second delay

---

## Integration Examples

### Zultys MX (SMPP/Legacy)

```bash
# Create legacy client (address required for MM4 identification/delivery;
# use external firewall rules to restrict SMPP source IPs)
curl -X POST http://gateway:3000/clients \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{"username":"zultys","password":"smpp_pass","type":"legacy","name":"Zultys MX","address":"192.168.1.100"}'

# Add number
curl -X POST http://gateway:3000/clients/1/numbers \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{"number":"+12505551234","carrier":"telnyx"}'
```

**Zultys SMPP Settings**: Host: `gateway-ip`, Port: `2775`, System ID: `zultys`, Bind: Transceiver

### Bicom PBXware (REST API)

```bash
# Create web client
curl -X POST http://gateway:3000/clients \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{"username":"bicom","password":"api_key","type":"web","name":"Bicom PBXware","timezone":"America/Vancouver"}'

# Configure Bicom format, Bearer client auth, and webhook
curl -X PUT http://gateway:3000/clients/2/settings \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{"api_format":"bicom","auth_method":"bearer","default_webhook":"https://bicom.local/smsservice/connector"}'

# Assign a different number to this client (numbers are globally unique)
curl -X POST http://gateway:3000/clients/2/numbers \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{"number":"+12025550101","carrier":"telnyx"}'

# Send SMS with Bearer Base64 client credentials
curl -X POST http://gateway:3000/messages/send \
  -H "Authorization: Bearer $(echo -n 'bicom:api_key' | base64)" \
  -H "Content-Type: application/json" \
  -d '{"from":"+12025550101","to":"+12025550199","text":"Hello!"}'
```

### Per-Number Auto-Reply (Bounce)

Configure a specific number to auto-respond on inbound — and suppress the
inbound from normal client delivery. Classic use case: a number that "doesn't
accept text messages, please call us instead."

```bash
# 1. Master switch in .env
AUTO_REPLY_ENABLED=true
AUTO_REPLY_DEFAULT_MESSAGE="This number does not accept text messages. Please call us instead."

# 2. Find the number's DB id (note the "id" field in each array entry)
curl -u admin:$API_KEY http://gateway:3000/clients/7/numbers | jq '.[] | {id, number, settings}'

# 3. Enable + customize on the specific number
curl -X PUT http://gateway:3000/numbers/42/auto-reply \
  -u admin:$API_KEY -H "Content-Type: application/json" \
  -d '{"enabled":true,"message":"Please call 250-555-0100 — we do not accept texts.","cooldown_secs":60}'

# 4. Verify (effective_* reflects master × per-number × STOP merge)
curl -u admin:$API_KEY http://gateway:3000/numbers/42/auto-reply
```

Or use the interactive Python manager (`scripts/main.py`) — menu items `j` to
show and `k` to configure. The `q` quick-flow also prompts to set auto-reply
on every newly added number.

See [docs/number_management.md](docs/number_management.md#per-number-auto-reply)
for full behavior, STOP semantics, and cooldown details.

### Per-Number Email Delivery

Deliver inbound SMS/MMS to one or more email addresses, either **in addition
to** the normal endpoint (`both`) or **instead of** it (`email_only`). Email
sends run in a fire-and-forget goroutine — delivery to the normal endpoint is
never blocked, and failures are logged, not retried. MMS media is attached to
the email; URL-only media is included as a link.

```bash
# 1. Master switch + SMTP server in .env
EMAIL_DELIVERY_ENABLED=true
SMTP_HOST=smtp.example.com
SMTP_PORT=587
SMTP_USERNAME=        # optional
SMTP_PASSWORD=        # optional
SMTP_FROM=gateway@example.com
SMTP_TLS_MODE=starttls    # starttls (default) | tls (implicit) | none (plaintext relay)

# 2. Enable + customize on the specific number
curl -X PUT http://gateway:3000/numbers/42/email-delivery \
  -u admin:$API_KEY -H "Content-Type: application/json" \
  -d '{"enabled":true,"addresses":"ops@example.com, alerts@example.com","mode":"both"}'

# 3. Verify (effective_* reflects master × SMTP config × per-number merge)
curl -u admin:$API_KEY http://gateway:3000/numbers/42/email-delivery
```

Also configurable in the admin portal: client → Numbers tab → **Email** button
per row.

---

## API Endpoints

> The full request/response shapes live in [docs/api_reference.md](docs/api_reference.md). The tables below are an at-a-glance index of every route the gateway exposes.

### Admin Endpoints (API_KEY auth)

| Method | Endpoint | Description |
|--------|----------|-------------|
| GET | `/health` | Health check (no auth) |
| GET | `/stats` | Connection stats |
| GET | `/clients` | List all clients |
| POST | `/clients` | Create client |
| PATCH | `/clients/{id}` | Update client name, type, or address |
| DELETE | `/clients/{id}` | Delete a client |
| PATCH | `/clients/{id}/password` | Update client password |
| GET | `/clients/{id}/numbers` | List client numbers |
| POST | `/clients/{id}/numbers` | Add number to client |
| PUT | `/clients/{id}/numbers/{number_id}` | Update number |
| DELETE | `/clients/{id}/numbers/{number_id}` | Remove number |
| GET | `/clients/{id}/settings` | Get client settings |
| PUT | `/clients/{id}/settings` | Update client settings |
| GET | `/clients/{id}/failovers` | List client failovers |
| POST | `/clients/{id}/failovers` | Add failover |
| PUT | `/clients/{id}/failovers/{failover_id}` | Update failover |
| DELETE | `/clients/{id}/failovers/{failover_id}` | Remove failover |
| GET | `/clients/{id}/legacy-status` | Legacy (SMPP + MM4) session status + failovers |
| POST | `/clients/{id}/api-keys` | Create tenant API key |
| GET | `/clients/{id}/api-keys` | List tenant API keys |
| DELETE | `/clients/{id}/api-keys/{key_id}` | Revoke tenant API key |
| GET | `/numbers/{id}/settings` | Get number settings |
| PUT | `/numbers/{id}/settings` | Update number settings |
| GET | `/numbers/{id}/auto-reply` | Get resolved auto-reply config |
| PUT | `/numbers/{id}/auto-reply` | Update auto-reply config (creates settings lazily) |
| GET | `/numbers/{id}/email-delivery` | Get resolved email-delivery config |
| PUT | `/numbers/{id}/email-delivery` | Update email-delivery config (creates settings lazily) |
| GET | `/carriers` | List carriers |
| POST | `/carriers` | Add carrier |
| POST | `/clients/reload` | Reload clients from DB |
| POST | `/carriers/reload` | Reload carriers |

### Public Carrier Callbacks (no admin auth)

| Method | Endpoint | Description |
|--------|----------|-------------|
| POST | `/inbound/{carrier}` | Carrier inbound webhook using the generated carrier UUID (Telnyx/Twilio/OVP); no signature verification is currently implemented |

### Web Client Endpoints (client auth or API key)

| Method | Endpoint | Description |
|--------|----------|-------------|
| POST | `/messages/send` | Send SMS/MMS |
| POST | `/messages` | Alias of `/messages/send` (Bicom compatibility) |
| GET | `/messages/usage` | Check quota usage |
| GET | `/messages/history` | Paginated message history |
| POST | `/messages/batch` | Submit a batch job |
| POST | `/messages/batch/check` | Pre-check batch against limits |
| GET | `/messages/batch` | List recent batch jobs |
| GET | `/messages/batch/{id}` | Get batch job status |
| GET | `/messages/batch/{id}/messages` | List messages in a batch |
| POST | `/messages/batch/{id}/cancel` | Cancel a batch job |
| DELETE | `/messages/batch/{id}/messages/{msg_id}` | Cancel a single batch message |

### Media (public)

| Method | Endpoint | Description |
|--------|----------|-------------|
| GET | `/media/{token}` | Retrieve MMS media by UUID access token |

---

## Configuration

### Required Environment Variables

```bash
# Security (REQUIRED)
ENCRYPTION_KEY=your-32-character-key-here
API_KEY=your-admin-api-key

# Server Ports
WEB_LISTEN=0.0.0.0:3000
SMPP_LISTEN=0.0.0.0:2775
MM4_LISTEN=0.0.0.0:2566

# PostgreSQL
POSTGRES_HOST=postgres
POSTGRES_PORT=5432
POSTGRES_USER=smsgw
POSTGRES_PASSWORD=your-secure-password
POSTGRES_DB=smsgw
```

### Timeout and Retry Behavior

```bash
WEBHOOK_TIMEOUT_SECS=10
SMPP_TIMEOUT_SECS=30
```

The current runtime honors webhook timeout and SMPP keepalive timeout settings. `WEBHOOK_RETRIES`, `WEBHOOK_RETRY_DELAY_SECS`, `SMPP_RETRIES`, `MM4_RETRIES`, `MM4_TIMEOUT_SECS`, and `NOTIFY_SENDER_ON_FAILURE` are loaded but do not control the generic router retry path. That path currently performs up to three retries with a ten-second sleep.

See [sample.env](sample.env) for all available options.

---

## CLI Management Tool

```bash
cd scripts
pip install requests
# Root Compose from the host: export MSGGW_BASE_URL=http://localhost
# Direct binary/default listener:
export MSGGW_BASE_URL=http://localhost:3000
export MSGGW_API_KEY=your-api-key
python main.py
```

Interactive menu for managing carriers, clients, and numbers. See [scripts/README.md](scripts/README.md).

---

## Admin Control Panel (Web UI)

A Vue 3 + Vite admin portal lives in [admin-ui/](admin-ui/) and covers core carrier, client, number, API-key, failover, and session administration. The CLI and portal have some feature differences: the CLI includes batch-job inspection, while the portal includes email-delivery configuration. You only need the gateway URL and the `API_KEY` master key for the portal.

**Alongside the gateway (same compose stack):** the root `docker-compose.yml` includes the `admin-ui` service — `docker compose up -d --build` brings it up at `http://<host>:8080/ui/` with the API proxied in-stack.

**Standalone:** `docker compose -f admin-ui/docker-compose.yml up -d --build` (attaches to the shared `gomsggw-network`).

**Behind Caddy with TLS:** see [Caddyfile.example](Caddyfile.example) for either fronting the container or serving the static build directly.

If you host the panel on a different origin entirely, the gateway allows cross-origin browser calls by default (`CORS_ALLOWED_ORIGINS=*`, see [configuration](docs/configuration.md)). See [admin-ui/README.md](admin-ui/README.md).

---

## Testing

Unit tests cover the pure-function surface of the gateway (encryption, rate-limit resolution, SMPP conversation ordering, batch template rendering, CSV parsing, MMS URL helpers, GSM-7 validation, etc.). They run with no external dependencies — no PostgreSQL or network required.

```bash
make test            # quick run with -race
make test-verbose    # see every subtest
```

The `Makefile` runs the root package only; `migration/` has a pre-existing duplicate-`main` build conflict and `scripts/` contains an unrelated main, so both are excluded.

---

## Documentation

| Document | Description |
|----------|-------------|
| [Architecture](docs/architecture.md) | System design and message flow |
| [Admin Onboarding](docs/admin_onboarding.md) | Portal-first tenant/client and number provisioning |
| [Direct Integration](docs/direct_integration.md) | Web-client REST/webhook setup and verification |
| [API Reference](docs/api_reference.md) | Complete endpoint documentation |
| [Deployment](docs/deployment.md) | Docker setup & production config |
| [Configuration](docs/configuration.md) | All environment variables |
| [Data Models](docs/data_models.md) | Database schemas |
| [Web Clients](docs/web_clients.md) | REST API / Bicom integration |
| [Legacy Clients](docs/legacy_clients.md) | SMPP / Zultys integration |
| [Usage Limits](docs/usage_limits.md) | Quota management |
| [Number Management](docs/number_management.md) | Tags, groups, per-number settings |
| [Transcoding](docs/transcoding.md) | MMS media optimization |
| [Migration](docs/migration.md) | Database migration guide |

---

## Security

- **Passwords encrypted** at rest using AES-256
- **Admin endpoints** protected by `API_KEY`
- **Client endpoints** use Basic/Bearer auth
- **SMPP network restrictions** must be enforced externally; the current bind handler does not validate source IP against the client address
- **MM4 client identification** uses the legacy client address for source-IP matching
- **Carrier inbound callbacks** are public and currently do not verify carrier signatures
- **CORS** for browser callers defaults to any origin (`CORS_ALLOWED_ORIGINS=*`) — the `API_KEY` still gates access; restrict it when exposing the admin API to the internet
- Usernames stored in plaintext (used as lookup key)

---

## License

See `LICENSE.md` file.
