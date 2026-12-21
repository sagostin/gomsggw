# Data Models

Complete reference for all database entities in GOMSGGW.

---

## Entity Relationship

```mermaid
erDiagram
    Client ||--o{ ClientNumber : has
    Client ||--o| ClientSettings : has
    Client ||--o{ TenantAPIKey : has
    Client ||--o{ BatchJob : submits
    ClientNumber ||--o| NumberSettings : has
    TenantAPIKey ||--o{ APIKeyNumber : scopes
    APIKeyNumber }o--|| ClientNumber : references
    Client ||--o{ MsgRecordDBItem : generates
```

`ClientNumber.carrier` stores a carrier name string, not a database foreign key. API-key number restrictions reference number IDs, while the global uniqueness of `ClientNumber.number` applies across clients.

---

## Client

Represents a messaging client (legacy or web).

| Field | Type | Description |
|-------|------|-------------|
| `id` | uint | Primary key |
| `username` | string | Unique username (SMPP System ID / API username) |
| `password` | string | Encrypted password (never returned in API) |
| `name` | string | Display name |
| `address` | string | Client address (IP or hostname) - required for legacy |
| `type` | string | `"legacy"` or `"web"` |
| `timezone` | string | IANA timezone for limit period calculation (default: UTC) |
| `log_privacy` | bool | Stored preference; current logging paths do not consistently enforce redaction |
| `settings` | *ClientSettings | Client settings (limits, webhooks) |
| `numbers` | []ClientNumber | Associated phone numbers |

### Address Field

For legacy clients, the `address` field is used for:
- **MM4 Delivery**: Resolve hostname to IP for MMS delivery
- **MM4 Inbound**: Verify source of incoming MMS messages

The current SMPP bind handler does not use this field as a source-IP ACL. Restrict SMPP network access externally.

Supports both IP addresses (`192.168.1.10`) and hostnames (`pbx.example.com`). Hostnames are resolved at runtime.

### Example

```json
{
  "id": 1,
  "username": "zultys_mx",
  "name": "Zultys MX PBX",
  "type": "legacy",
  "address": "pbx.zultys.local",
  "timezone": "America/Vancouver",
  "settings": {...},
  "numbers": [...]
}
```

---

## ClientSettings

Settings applicable to all client types.

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `id` | uint | - | Primary key |
| `client_id` | uint | - | Foreign key to Client |
| **Auth & Format** ||||
| `auth_method` | string | basic | `basic` or `bearer` (how client authenticates) |
| `api_format` | string | generic | `generic`, `bicom`, or `telnyx` (request/response structure) |
| **Web-specific** ||||
| `disable_message_splitting` | bool | false | Stored; no current runtime consumer |
| `webhook_retries` | int | 3 | Stored; not consulted by current generic retry logic |
| `webhook_timeout_secs` | int | 10 | Positive values override global webhook timeout |
| `include_raw_segments` | bool | false | Stored; not included by current webhook construction |
| `default_webhook` | string | - | Fallback webhook URL |
| **SMS Limits** ||||
| `sms_burst_limit` | int64 | 0 | Per minute (0 = unlimited) |
| `sms_daily_limit` | int64 | 0 | Per day (0 = unlimited) |
| `sms_monthly_limit` | int64 | 0 | Per month (0 = unlimited) |
| **MMS Limits** ||||
| `mms_burst_limit` | int64 | 0 | Per minute (0 = unlimited) |
| `mms_daily_limit` | int64 | 0 | Per day (0 = unlimited) |
| `mms_monthly_limit` | int64 | 0 | Per month (0 = unlimited) |
| **Limit Behavior** ||||
| `limit_both` | bool | false | Persisted inbound+outbound preference; current enforcement call sites remain outbound-only |

### Authentication Methods

| auth_method | Header Format |
|-------------|---------------|
| `basic` | `Authorization: Basic <base64(username:password)>` |
| `bearer` | `Authorization: Bearer <base64(username:password)>` |

### API Formats

| api_format | Description |
|------------|-------------|
| `generic` | Standard format with optional `client_id` field |
| `bicom` | Bicom PBXware native format with `media_urls` |
| `telnyx` | Telnyx-style nested `data.payload` format with media URLs |

### Example

```json
{
  "id": 1,
  "client_id": 2,
  "api_format": "bicom",
  "sms_daily_limit": 10000,
  "mms_daily_limit": 1000,
  "limit_both": false,
  "default_webhook": "https://bicom.local/smsservice/connector"
}
```

---

## ClientNumber

Phone numbers associated with clients.

| Field | Type | Description |
|-------|------|-------------|
| `id` | uint | Primary key |
| `client_id` | uint | Foreign key to Client |
| `number` | string | Digits after creation-time normalization; full E.164 length is not validated |
| `carrier` | string | Carrier name for outbound routing |
| `tag` | string | Organizational tag |
| `group` | string | Number grouping |
| `ignore_stop_cmd_sending` | bool | Skip automatic STOP message handling |
| `webhook` | string | Number-specific webhook URL |
| `settings` | *NumberSettings | Per-number settings (overrides) |

### Number Normalization

Numbers are normalized on creation:
- `+1-250-555-1234` → `12505551234`
- Leading `+` stripped
- Non-digit characters removed
- Full E.164 length is not validated by the direct management API

The admin portal accepts 10–15 digit inputs, truncates 12–15 digit normalized values to their final 11, and rejects longer inputs.

---

## NumberSettings

Per-number configuration that overrides ClientSettings.

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `id` | uint | - | Primary key |
| `number_id` | uint | - | Foreign key to ClientNumber |
| **SMS Limits** (0 = use client setting) ||||
| `sms_burst_limit` | int64 | 0 | Per minute |
| `sms_daily_limit` | int64 | 0 | Per day |
| `sms_monthly_limit` | int64 | 0 | Per month |
| **MMS Limits** (0 = use client setting) ||||
| `mms_burst_limit` | int64 | 0 | Per minute |
| `mms_daily_limit` | int64 | 0 | Per day |
| `mms_monthly_limit` | int64 | 0 | Per month |
| **Limit Behavior** ||||
| `limit_both` | bool | false | Persisted inbound+outbound preference; current enforcement remains outbound-only |
| **Auto-Reply** ||||
| `auto_reply_enabled` | bool | false | Master per-number auto-reply flag (honours global `AUTO_REPLY_ENABLED` env) |
| `auto_reply_message` | string | "" | Custom reply body. Empty falls back to `AUTO_REPLY_DEFAULT_MESSAGE` env. |
| `auto_reply_cooldown_secs` | int | 60 | Per `(from, to)` cooldown; zero/negative values resolve to 60, not no cooldown |
| **Email Delivery** ||||
| `email_delivery_enabled` | bool | false | Per-number email flag; effective delivery also requires the global master and SMTP configuration |
| `email_delivery_addresses` | string | "" | Comma-separated recipient list |
| `email_delivery_mode` | string | both | `both` preserves normal endpoint delivery; `email_only` suppresses it |

### Auto-Reply Resolution

For each inbound (carrier→client or client→client) whose destination number is
configured:

1. If `AUTO_REPLY_ENABLED=false` (env), auto-reply is fully off.
2. If `auto_reply_enabled=false` on the number's settings, skip.
3. Use `auto_reply_message` if set; otherwise `AUTO_REPLY_DEFAULT_MESSAGE`.
4. If neither yields a body, skip (logged at warn).
5. If `IgnoreStopCmdSending=true` on the destination number, skip auto-reply
   and its own suppression. Normal endpoint delivery proceeds unless
   independently suppressed by effective `email_only` delivery.
6. Otherwise, unless the same-number loop guard applies, suppress normal
   endpoint delivery and attempt the auto-reply via the destination number's
   configured carrier. Suppression still applies when cooldown or carrier
   failure prevents the reply.

Cooldown is per `(from, to)` pair; defaults to 60s.

### Limit Resolution Priority

1. **NumberSettings** (if > 0) replaces the corresponding client limit
2. **ClientSettings** applies when the number limit is zero
3. **Unlimited** when the effective limit is zero

The limits are not independent cumulative caps. Current checks return early if no client settings row exists. Enforcement calls are outbound-only, but client-level accounting has no direction filter.

---

## Carrier

Carrier configuration for outbound routing.

| Field | Type | Description |
|-------|------|-------------|
| `id` | uint | Primary key |
| `name` | string | Unique carrier identifier |
| `type` | string | Carrier type: `"telnyx"`, `"twilio"`, `"onevoiceplus"` |
| `username` | string | Plaintext API credential/identifier (e.g., Account SID or account label) |
| `password` | string | Encrypted API credentials (e.g., API secret, Auth Token) |
| `uuid` | string | Internal UUID for inbound webhook routing |
| `profile_id` | string | Carrier-specific ID (e.g., Telnyx `messaging_profile_id`) |

---

## MsgRecordDBItem

Message tracking with enhanced metadata.

### Core Fields

| Field | Type | Description |
|-------|------|-------------|
| `id` | uint | Primary key |
| `client_id` | uint | Client that owns this message |
| `to` | string | Destination number |
| `from` | string | Source number |
| `received_timestamp` | time | When message was received |
| `type` | string | `"sms"` or `"mms"` |
| `carrier` | string | Carrier used |
| `internal` | bool | Is client-to-client (not via carrier) |
| `log_id` | string | Correlation ID for all segments |
| `server_id` | string | Gateway instance ID |

### Enhanced Tracking Fields

| Field | Type | Description |
|-------|------|-------------|
| `direction` | string | `"inbound"` or `"outbound"` |
| `from_client_type` | string | `"legacy"`, `"web"`, or `"carrier"` |
| `to_client_type` | string | `"legacy"`, `"web"`, or `"carrier"` |
| `delivery_method` | string | `"smpp"`, `"mm4"`, `"webhook"`, `"carrier_api"` |

### SMS-Specific Fields

| Field | Type | Description |
|-------|------|-------------|
| `encoding` | string | `"gsm7"`, `"ucs2"`, `"ascii"` |
| `total_segments` | int | Total segments (all share same LogID) |
| `original_bytes_length` | int | Original SMS message byte length |

### MMS-Specific Fields

| Field | Type | Description |
|-------|------|-------------|
| `original_size_bytes` | int | Total media size before transcoding |
| `transcoded_size_bytes` | int | Total media size after transcoding |
| `media_count` | int | Number of media attachments |
| `transcoding_performed` | bool | Whether transcoding was applied |

### Delivery Outcome Fields

| Field | Type | Description |
|-------|------|-------------|
| `status` | string | `sent`, `delivered`, `failed`, `rejected`. Rows from before this column existed are `sent` |
| `status_reason` | string | Why it failed or was rejected (for example `SMPP send failed: ... (gave up after 3 retries)`, `carrier: delivery_failed: 40008 Undeliverable`) |
| `retry_count` | int | Retries before the final outcome |
| `failover_client_id` | uint | The client that actually received it, when SMPP failover was used |
| `carrier_msg_id` | string | The carrier's message ID, used to match delivery reports |
| `updated_at` | time | Last status change |

`failed` and `rejected` rows are excluded from usage and limit counts.

Indexes:
- `(client_id, received_timestamp)`
- `received_timestamp`
- `from`, `to`
- `log_id`
- `carrier_msg_id`
- `(status, received_timestamp)`

On a large existing table, the first start after upgrading builds these indexes. That can take a while and blocks writes to `msg_record_db_items` until it finishes.

---

## SessionEvent

Persisted SMPP/MM4 connect and disconnect history (`session_events`), returned by `GET /admin/sessions`.

| Field | Type | Description |
|-------|------|-------------|
| `id` | uint | Primary key |
| `client_id` | uint | Client, if the username is known |
| `username` | string | Client username |
| `protocol` | string | `smpp` or `mm4` |
| `event` | string | `connect` or `disconnect` |
| `ip` | string | Remote address (SMPP only) |
| `server_id` | string | Gateway instance that saw it |
| `created_at` | time | When it happened |

---

## TenantAPIKey

API keys scoped to a client for external application authentication.

| Field | Type | Description |
|-------|------|-------------|
| `id` | uint | Primary key |
| `client_id` | uint | Foreign key to Client |
| `name` | string | Human label (e.g., "CSV Import App") |
| `key_hash` | string | SHA-256 hash of the raw key (unique) |
| `key_prefix` | string | First 16 chars for identification |
| `scopes` | string | Comma-separated: `send`, `batch`, `usage` |
| `rate_limit` | int | HTTP requests per minute; 0 disables the per-key limiter, while client message quotas still apply |
| `active` | bool | Whether the key is active (default: true) |
| `expires_at` | *time | Optional expiration timestamp |
| `last_used_at` | *time | Updated on each authentication |
| `created_at` | time | Creation timestamp |
| `allowed_numbers` | []APIKeyNumber | Number-level scoping (empty = all) |

---

## APIKeyNumber

Join table scoping an API key to specific client numbers.

| Field | Type | Description |
|-------|------|-------------|
| `id` | uint | Primary key |
| `api_key_id` | uint | Foreign key to TenantAPIKey |
| `number_id` | uint | Foreign key to ClientNumber |
| `number` | string | Denormalized copy of the stored client number, normally digits-only; no independent E.164 validation |

---

## BatchJob

Tracks a batch message sending job.

| Field | Type | Description |
|-------|------|-------------|
| `id` | string | UUID primary key |
| `client_id` | uint | Foreign key to Client |
| `api_key_id` | *uint | Foreign key to TenantAPIKey (if used) |
| `status` | string | `pending`, `processing`, `completed`, `failed` |
| `total_count` | int | Total messages in batch |
| `sent_count` | int | Successfully queued messages |
| `failed_count` | int | Failed messages |
| `from_number` | string | Source number for all messages |
| `errors` | text | JSON array of per-message errors |
| `webhook_url` | string | Completion webhook URL |
| `throttle_per_second` | int | Messages per second rate |
| `created_at` | time | Job creation time |
| `completed_at` | *time | Job completion time |

---

## Security

### Encryption

Sensitive fields are encrypted at rest using AES-256:
- `Client.password`
- `Carrier.password`

`Carrier.username` and `Client.username` are stored in plaintext. Client and carrier passwords are decrypted into memory for runtime reuse.

> [!NOTE]
> `Client.username` is stored in plaintext since it's used as the authentication identifier and lookup key.

> [!NOTE]
> API keys are **SHA-256 hashed** at rest — the raw key is never stored. See [API Keys](./api_keys.md).

Encryption key is set via `ENCRYPTION_KEY` environment variable.

### Password Handling

- Passwords are encrypted before database storage
- Decrypted into memory on load for client/webhook and carrier authentication
- Management responses construct redacted objects and omit passwords; the `Client.Password` model field itself is tagged `json:"password"`, so response-specific redaction is the safeguard

