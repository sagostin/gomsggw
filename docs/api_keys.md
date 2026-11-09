# API Keys

Tenant-scoped API keys for external application integration with GOMSGGW. For portal issuance and rotation, see [Admin Onboarding](admin_onboarding.md#8-issue-and-rotate-tenant-api-keys); for request authentication, see [Direct Integration](direct_integration.md#tenant-api-key-authentication).

Only `web` clients can use the REST messaging APIs; creating a key for a legacy client does not enable REST access.

---

## Overview

API keys provide a secure way for external applications to authenticate with the
gateway without using client credentials directly. Keys are:

- **Hashed at rest** (SHA-256) — the raw key is only returned once on creation
- **Scoped to specific numbers** (optional) — restrict which numbers an app can send from
- **Scoped by permission** — `send`, `batch`, `usage`
- **Optional independent HTTP rate limit** — a positive value limits requests per minute; zero disables the per-key HTTP limiter, while client message quotas still apply

**Format**: `gw_live_<64 hex chars>` (total ~72 characters)

---

## Creating API Keys

```bash
# Create an API key for client ID 1
curl -X POST http://gateway:3000/clients/1/api-keys \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "CSV Import App",
    "scopes": "send,batch,usage",
    "rate_limit": 0,
    "expires_in_days": 90,
    "allowed_number_ids": [1, 3]
  }'
```

**Response** (201 Created):
```json
{
  "key": "gw_live_a1b2c3d4e5f6...",
  "id": 1,
  "name": "CSV Import App",
  "key_prefix": "gw_live_a1b2c3d4",
  "scopes": "send,batch,usage",
  "rate_limit": 0,
  "active": true,
  "expires_at": "2026-06-05T22:00:00Z",
  "allowed_numbers": [
    {"id": 1, "number_id": 1, "number": "12505551234"},
    {"id": 2, "number_id": 3, "number": "12505555678"}
  ],
  "created_at": "2026-03-07T06:00:00Z"
}
```

> [!CAUTION]
> The raw `key` value is **only returned once**. Store it securely — it cannot be retrieved again.

---

## Using API Keys

Authenticate with the `Authorization: Bearer` header:

```bash
curl -X POST http://gateway:3000/messages/send \
  -H "Authorization: Bearer gw_live_a1b2c3d4e5f6..." \
  -H "Content-Type: application/json" \
  -d '{
    "from": "+12505551234",
    "to": "+14155559876",
    "text": "Hello via API key!"
  }'
```

API keys work with all client-authenticated endpoints according to their scopes:
- `POST /messages/send` and `POST /messages` — require `send` scope
- `GET /messages/usage` and `GET /messages/history` — require `usage` scope
- `POST /messages/batch` and `POST /messages/batch/check` — require `batch` scope
- Batch list/detail/item reads and batch/item cancellation — require `batch` scope

---

## Number Scoping

API keys can optionally be restricted to specific phone numbers:

| `allowed_number_ids` | Behavior |
|---------------------|----------|
| Empty `[]` | Key can send from **any** client number |
| `[1, 3]` | Key can **only** send from number IDs 1 and 3 |

If an API key tries to send from an unauthorized number, the gateway returns `403 Forbidden`.

Number restrictions apply to single-send and batch `from` values. They do not partition usage/history by key or number, and batch list/detail/cancel operations are scoped to the parent client rather than the key that created each job. Use separate clients when those boundaries are required.

---

## Managing API Keys

### List Keys

```bash
curl http://gateway:3000/clients/1/api-keys \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)"
```

### Revoke a Key

```bash
curl -X DELETE http://gateway:3000/clients/1/api-keys/5 \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)"
```

**Response**: `{"message": "API key revoked", "key_id": 5}`

---

## Scopes

| Scope | Permissions |
|-------|-------------|
| `send` | Send individual messages via `POST /messages/send` and `POST /messages` |
| `batch` | Submit/check batches and list, inspect, or cancel batch jobs/items through `/messages/batch*` |
| `usage` | Read usage via `GET /messages/usage` and history via `GET /messages/history` |

Scopes are comma-separated in the `scopes` field: `"send,batch,usage"`.

---

## Key Lifecycle

| Field | Description |
|-------|-------------|
| `active` | Set to `false` on revoke |
| `expires_at` | Optional expiration timestamp |
| `last_used_at` | Updated on each successful authentication |
| `key_prefix` | First 16 chars of the raw key (`gw_live_` + 8 hex chars) — safe to log for identification without leaking the full secret |

### `key_prefix` Example

A raw key returned on creation looks like:

```
gw_live_a1b2c3d4e5f67890fedcba9876543210ffeeddccbbaa99887766554433221100
└──┬──┘ └──────┬──────┘ └─────────────────────┬────────────────────┘
  prefix      prefix (8)                    remaining 56 hex chars
```

The `key_prefix` field stores `gw_live_a1b2c3d4` (16 chars total: the literal `gw_live_` plus the first 8 hex chars of the random part). It's long enough to be unique for log correlation but short enough that it cannot be used to authenticate.

---

## Security

- Keys are **SHA-256 hashed** before storage — the database never contains raw keys
- Key lookup uses an **in-memory hash map** for O(1) performance
- Revoked/expired keys are immediately rejected
- All API key operations are logged with client ID and key prefix
