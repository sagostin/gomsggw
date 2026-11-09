# Setup & Interaction Guide

Complete guide for deploying GOMSGGW and interacting with its API key, batch sending, and messaging features.

For current end-to-end workflows, use:

- [Admin Onboarding](admin_onboarding.md) for carriers, clients, numbers, credentials, verification, and maintenance.
- [Direct Integration](direct_integration.md) for web-client REST and webhook integration.

---

## Prerequisites

- **Go 1.22+** compiled gateway binary (or Docker image)
- **PostgreSQL** database
- **Python 3.9+** for the CLI management tool
- Required environment variables (see [Configuration](configuration.md))

---

## Initial Setup

### 1. Environment Variables

```bash
# Database
export POSTGRES_HOST=localhost
export POSTGRES_PORT=5432
export POSTGRES_USER=gateway
export POSTGRES_PASSWORD=your_db_password
export POSTGRES_DB=gomsggw

# Security
export ENCRYPTION_KEY=your-32-byte-encryption-key
export API_KEY=your_admin_api_key

# Web Server and MM4 listener
export WEB_LISTEN=0.0.0.0:3000
export MM4_LISTEN=0.0.0.0:2566

# Optional: Logging (Loki)
export LOKI_ENABLED=false
export LOKI_URL=http://loki:3100/loki/api/v1/push
export LOKI_USERNAME=
export LOKI_PASSWORD=
export LOKI_JOB=gomsggw
```

### 2. Start the Gateway

```bash
# Direct
./gomsggw

# Docker
docker compose up -d
```

The gateway automatically runs database migrations on startup, creating all required tables including `batch_jobs`, `batch_message_items`, `tenant_api_keys`, etc.

### 3. CLI Management Tool

```bash
cd scripts/
pip install -r requirements.txt

# Set admin credentials
# Root Compose from the host: export MSGGW_BASE_URL=http://localhost
# Direct binary/default listener:
export MSGGW_BASE_URL=http://localhost:3000
export MSGGW_API_KEY=your_admin_api_key

# Launch
python main.py
```

---

## Provisioning Workflow

Use [Admin Onboarding](admin_onboarding.md) as the canonical procedure. In summary:

1. Create a supported carrier with its exact route-compatible name (`twilio`, `telnyx`, or `onevoiceplus`).
2. Restart the gateway so outbound carrier routes are registered; a reload alone is insufficient.
3. Create a `web` or `legacy` client and save its credential securely.
4. Configure client settings separately from client creation.
5. Add and verify locally assigned numbers.
6. For a web client, issue a least-privilege tenant API key and save the raw key immediately.
7. Verify the configuration and run controlled customer/carrier tests.

The portal and ordinary client/number APIs update runtime state immediately. Reload is primarily for out-of-band database changes, not a substitute for the carrier restart above.

---

## Interacting with the API

See [Direct Integration](direct_integration.md) for the complete web-client workflow, including response semantics, webhooks, history, and troubleshooting.

### Authentication Methods

| Method | Format | Use Case |
|--------|--------|----------|
| Basic Auth | `Authorization: Basic base64(user:pass)` | Client credentials |
| API Key | `Authorization: Bearer gw_live_...` | External app integration |
| Admin Key | `Authorization: Basic base64(apikey:KEY)` | CLI/admin operations |

Set the tenant key used by the examples below:

```bash
export MSGGW_TENANT_KEY="replace-with-raw-gw_live-key"
```

> [!TIP]
> For day-to-day admin work, use the web-based **admin control panel** in [`admin-ui/`](../admin-ui/README.md) instead of curl or the Python CLI — it takes the gateway URL and the `API_KEY` and covers carriers, clients, numbers, API keys, failovers, and legacy session status.

### Send a Single Message

```bash
curl -X POST http://gateway:3000/messages/send \
  -H "Authorization: Bearer ${MSGGW_TENANT_KEY}" \
  -H "Content-Type: application/json" \
  -d '{
    "from": "+12505551234",
    "to": "+14155559876",
    "text": "Hello from the gateway!"
  }'
```

### Submit a Batch Job

```bash
curl -X POST http://gateway:3000/messages/batch \
  -H "Authorization: Bearer ${MSGGW_TENANT_KEY}" \
  -H "Content-Type: application/json" \
  -d '{
    "from": "+12505551234",
    "text_template": "Hi {{name}}, your code is {{code}}",
    "throttle_per_second": 30,
    "max_retry_mins": 60,
    "webhook_url": "https://myapp.com/batch-done",
    "messages": [
      {"to": "+14155551111", "variables": {"name": "Alice", "code": "A123"}},
      {"to": "+14155552222", "variables": {"name": "Bob", "code": "B456"}}
    ]
  }'
```

### Check Batch Status

```bash
curl http://gateway:3000/messages/batch/{job_id} \
  -H "Authorization: Bearer ${MSGGW_TENANT_KEY}"
```

### List Messages in a Batch

```bash
# All messages
curl http://gateway:3000/messages/batch/{job_id}/messages \
  -H "Authorization: Bearer ${MSGGW_TENANT_KEY}"

# Filter by status
curl "http://gateway:3000/messages/batch/{job_id}/messages?status=queued" \
  -H "Authorization: Bearer ${MSGGW_TENANT_KEY}"
```

### Cancel a Queued Message

```bash
curl -X DELETE http://gateway:3000/messages/batch/{job_id}/messages/{msg_id} \
  -H "Authorization: Bearer ${MSGGW_TENANT_KEY}"
```

Returns `200` if cancelled, `409` if already sent/failed.

### Check Usage

```bash
curl http://gateway:3000/messages/usage \
  -H "Authorization: Bearer ${MSGGW_TENANT_KEY}"
```

---

## API Key Management (Admin)

Admin endpoints require admin authentication (Basic Auth with the admin API key).

### Create Key

```bash
curl -X POST http://gateway:3000/clients/{id}/api-keys \
  -H "Authorization: Basic $(echo -n 'apikey:ADMIN_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "Batch Worker",
    "scopes": "batch,usage",
    "expires_in_days": 90,
    "allowed_number_ids": [1, 3]
  }'
```

### List Keys

```bash
curl http://gateway:3000/clients/{id}/api-keys \
  -H "Authorization: Basic $(echo -n 'apikey:ADMIN_KEY' | base64)"
```

### Revoke Key

```bash
curl -X DELETE http://gateway:3000/clients/{id}/api-keys/{key_id} \
  -H "Authorization: Basic $(echo -n 'apikey:ADMIN_KEY' | base64)"
```

---

## CLI Tool Menu Reference

```
📡 Carriers:        📋 Clients:          📞 Numbers:
  1) List carriers    3) List clients      8) List numbers
  2) Add carrier      4) Show details      9) Add numbers
                      5) Create client     j) Show auto-reply
                      6) Update settings   k) Configure auto-reply
                      7) Change password

🔑 API Keys:        📦 Batch Jobs:       🔄 Failover:
  a) List keys        d) List jobs         f) List failovers
  b) Create key       e) Job detail        g) Add failover
  c) Revoke key                              h) Remove failover
                                             i) SMPP session status

⚙️ Admin:
  r) Reload all (clients + carriers)
  q) Quick flow: create client → add numbers → reload
  0) Exit
```

---

## Scope Reference

| Scope | Endpoints Permitted |
|-------|-------------------|
| `send` | `POST /messages/send`, `POST /messages` |
| `batch` | `POST /messages/batch`, `POST /messages/batch/check`, and all batch list/detail/item reads and cancellation operations |
| `usage` | `GET /messages/usage`, `GET /messages/history` |

Keys without a required scope receive `403 Forbidden`.

---

## Batch Message Flow

```
Submit Job → Process Messages → Retry Queued → Finalize
     │              │                │             │
     │         ┌────┴────┐      ┌────┴────┐   ┌───┴───┐
     │         │  sent   │      │  sent   │   │ count │
     │         │  queued │      │ failed  │   │ stats │
     │         │  failed │      │cancelled│   │webhook│
     │         └─────────┘      └─────────┘   └───────┘
     │
     └── Each message gets a UUID for tracking/cancellation
```

**Status transitions:**
- `pending` → `sent` / `queued` / `failed` / `cancelled`
- `queued` → `sent` / `failed` / `cancelled`
