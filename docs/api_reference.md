# API Reference

Complete reference for all GOMSGGW API endpoints. For task-oriented workflows, see [Admin Onboarding](admin_onboarding.md) and [Direct Integration](direct_integration.md).

---

## Authentication

### Admin Endpoints
Use Basic Auth with `admin:<API_KEY>` (env var `API_KEY`).

```bash
curl -H "Authorization: Basic $(echo -n 'admin:YOUR_API_KEY' | base64)" ...
```

The username part is not checked, but it is recorded: every admin `POST`, `PUT`, `PATCH` and `DELETE` is written to the audit log with the username as the person who made it (`dana:YOUR_API_KEY` records "dana"; `admin` and `apikey` record "admin"). See [GET /admin/audit](#get-adminaudit).

> [!NOTE]
> **Browser clients / CORS:** cross-origin browser calls (e.g. the `admin-ui` control panel) are allowed by default via `CORS_ALLOWED_ORIGINS=*`. Preflight `OPTIONS` requests are answered without auth. Restrict to specific origins or disable with `off` — see [configuration.md](configuration.md#cors_allowed_origins).

### Web Client Endpoints

Authentication method depends on the client's `auth_method` setting:

| auth_method | Header Format |
|-------------|---------------|
| `basic` (default) | `Authorization: Basic <base64(username:password)>` |
| `bearer` | `Authorization: Bearer <base64(username:password)>` |

**Basic Auth Example:**
```bash
curl -H "Authorization: Basic $(echo -n 'client:password' | base64)" ...
```

**Bearer Token Example:**
```bash
curl -H "Authorization: Bearer $(echo -n 'client:password' | base64)" ...
```

### API Key Authentication

External applications can authenticate using tenant API keys:

```bash
curl -H "Authorization: Bearer gw_live_your_api_key_here" ...
```

API keys support number-level scoping and permission scopes (`send`, `batch`, `usage`). See [API Keys](api_keys.md) for setup details.

**Rate Limiting**: API keys with a positive `rate_limit` are enforced at the specified requests-per-minute. Exceeding the limit returns `429 Too Many Requests`. Zero disables the per-key HTTP limiter; client message quotas still apply.

---

## Health & Status

### GET /health
Health check endpoint (no auth required).

**Response**: `200 OK`

---

### GET /stats
Connection statistics (admin auth).

**Response**:
```json
{
  "smpp_connected_clients": 5,
  "smpp_clients": [
    {"username": "client1", "ip_address": "192.168.1.10", "last_seen": "2026-01-06T12:00:00Z"}
  ],
  "mm4_connected_clients": 2,
  "mm4_clients": [
    {"client_id": "mm4_001", "username": "client2", "active_sessions": 1}
  ]
}
```

---

## Carrier Management

### GET /carriers
List all carriers (admin auth).

**Response**:
```json
[
  {
    "id": 1,
    "name": "telnyx",
    "type": "telnyx",
    "uuid": "65f0c0ffee...",
    "profile_id": "40016c5f-...",
    "inbound_url": "https://sms.example.com/inbound/65f0c0ffee...",
    "number_count": 42,
    "status": "ok",
    "health": {
      "name": "telnyx",
      "successes": 1200,
      "failures": 3,
      "last_success_at": "2026-12-18T10:02:11Z",
      "last_failure_at": "2026-12-18T09:40:00Z",
      "last_error": "...",
      "last_inbound_at": "2026-12-18T10:02:30Z",
      "inbound_count": 800,
      "last_status_callback_at": "2026-12-18T10:02:12Z"
    }
  }
]
```

Credentials are never returned. `uuid` is the inbound webhook path. `inbound_url` is absolute when `SERVER_ADDRESS` is set. `number_count` is how many numbers use the carrier. `health` counts outbound sends and inbound webhooks since the gateway started.

`status` is one of:
- `ok`: the latest send succeeded.
- `degraded`: the latest send failed.
- `idle`: no sends since start.
- `down`: the handler isn't loaded.

Use the exact carrier name `twilio`, `telnyx`, or `onevoiceplus` for outbound route compatibility.

---

### POST /carriers
Add a carrier (admin auth).

**Request**:
```json
{
  "name": "telnyx",
  "type": "telnyx",
  "username": "telnyx-account",
  "password": "replace-with-telnyx-api-key",
  "profile_id": "40016c5f-xxxx-xxxx-xxxx-xxxxxxxxxxxx"
}
```

> `profile_id` is optional. For Telnyx, this is the messaging_profile_id.

**OneVoicePlus Example:**
```json
{
  "name": "onevoiceplus",
  "type": "onevoiceplus",
  "username": "onevoiceplus-account",
  "password": "your-X-TELUS-SDF-Developer-Key"
}
```
> For OneVoicePlus, `password` stores the `X-TELUS-SDF-Developer-Key`.

`name`, `type` and `password` are required. `type` must be `telnyx`, `twilio` or `onevoiceplus`; anything else is rejected with `400` before it's saved. `username` is only used by Twilio (the Account SID), where it's required; Telnyx and OneVoicePlus authenticate with `password` alone.

---

### POST /carriers/reload
Reload carriers from the database and rebuild the outbound carrier routes (admin auth). Creating, updating or deleting a carrier through the API already does this, so no restart is needed.

**Response**: `200 OK`

---

### PUT /carriers/{id}
Update a carrier's credentials or profile ID (admin auth). All fields are optional. An empty `password` is ignored. Name and type can't be changed, because numbers reference carriers by name. The new credentials take effect immediately.

```json
{"username": "new-account", "password": "new-secret", "profile_id": "40016c5f-..."}
```

---

### DELETE /carriers/{id}
Delete a carrier (admin auth). Returns `409 Conflict` with `number_count` while any number still uses it.

---

### POST /carriers/{id}/reassign
Move every number that uses this carrier to another carrier (admin auth), for example before deleting it. Numbers keep their clients and settings; the next send goes through the new carrier.

```json
{"to": "telnyx-backup"}
```

**Response**: `{"from": "telnyx", "to": "telnyx-backup", "moved": 17}`. `400` when `to` is missing or is the same carrier, `404` when either carrier doesn't exist.

The numbers must also be set up at the new provider, with its inbound webhook pointing at the gateway, or replies won't arrive.


---

### POST /carriers/{id}/test
Check a carrier's stored credentials without sending a message (admin auth).
- **Telnyx:** reads the account balance, then the messaging profile when one is set.
- **Twilio:** reads the account and reports one that isn't `active`.
- **OneVoicePlus:** has no read-only endpoint, so it sends an empty request that can't be a valid message. `401`/`403` means the key was refused; another `4xx` means it was accepted.

**Response**: `{"ok": true, "detail": "Telnyx accepted the API key.", "latency_ms": 212}`
---

## Client Management

### GET /clients
List all clients (admin auth).

**Response**:
```json
[
  {
    "id": 1,
    "username": "web_client",
    "name": "My App",
    "type": "web",
    "timezone": "America/Vancouver",
    "settings": {
      "sms_daily_limit": 10000,
      "default_webhook": "https://app.com/webhook"
    },
    "numbers": [
      {"number": "12505551234", "carrier": "telnyx", "tag": "support"}
    ]
  }
]
```

---

### POST /clients
Create a client (admin auth).

**Request**:
```json
{
  "username": "my_web_client",
  "password": "secure_api_key",
  "name": "My Web Application",
  "type": "web",
  "timezone": "America/Vancouver",
  "log_privacy": false
}
```

> **Note**: Legacy clients require `address` (IP or hostname).

**Response**:
```json
{"id": 2, "username": "my_web_client", "type": "web"}
```

---

### PATCH /clients/{id}
Update a client's `name`, `type`, or `address` (admin auth). Partial updates are supported. Username, timezone, and log privacy are not editable through this route.

**Request**:
```json
{
  "name": "Renamed Application",
  "type": "web",
  "address": ""
}
```

A legacy client must retain a non-empty address. Type must be `legacy` or `web`.

---

### DELETE /clients/{id}
Delete a client (admin auth). This is destructive and non-transactional. Current cleanup explicitly handles the client, its numbers, and number settings, but does not explicitly remove every related API-key, failover, batch, history, or media record.

---

### PATCH /clients/{id}/password
Update client password (admin auth). Password is write-only and never returned.

**Request**:
```json
{
  "new_password": "new_secure_password"
}
```

**Response**:
```json
{"status": "Password updated successfully"}
```

---

### GET /clients/{id}/numbers
Get all numbers for a client (admin auth).

**Response**:
```json
[
  {
    "id": 1,
    "number": "12505551234",
    "carrier": "telnyx",
    "tag": "sales",
    "group": "west-coast",
    "webhook": "https://app.com/numbers/12505551234",
    "settings": {
      "sms_daily_limit": 1000
    }
  }
]
```

---

### POST /clients/{id}/numbers
Add a number to a client (admin auth).

**Request**:
```json
{
  "number": "+1-250-555-1234",
  "carrier": "telnyx",
  "tag": "support",
  "group": "customer-service",
  "webhook": "https://app.com/inbound"
}
```

> Number creation strips the leading `+` and other non-digit characters (`12505551234`). It does not perform full E.164 length validation. The admin portal separately accepts 10–15 digit inputs and truncates 12–15 digit values to their final 11; inputs longer than 15 digits are invalid. See [Admin Onboarding](admin_onboarding.md#7-assign-numbers-to-the-client).

---

### PUT /clients/{id}/numbers/{number_id}
Update number properties (admin auth). The number must belong to the path client. Partial fields include `carrier`, `tag`, `group`, `webhook`, `ignore_stop_cmd_sending`, auto-reply fields, and email-delivery fields.

**Request**:
```json
{
  "carrier": "telnyx",
  "tag": "support",
  "group": "acme-main",
  "webhook": "https://app.example.com/inbound"
}
```

The phone number and owning client cannot be changed through this route; use the move route below. Carrier existence is not validated on update.

`ignore_stop_cmd_sending` drops the exact SMPP message `Reply STOP to end messages.` when a PBX submits it from this number, and also suppresses auto-replies to it.

---

### POST /clients/{id}/numbers/{number_id}/move
Reassign a number to another client (admin auth). Routing switches immediately; the number keeps its carrier, tag, group, webhook and per-number settings. Message history stays with the old client.

**Request**:
```json
{ "to_client_id": 5 }
```

**Response**:
```json
{
  "number": { "id": 12, "client_id": 5, "number": "12505550002", "carrier": "telnyx" },
  "from_client_id": 1,
  "to_client_id": 5,
  "scoped_api_keys": [{ "id": 3, "name": "production" }]
}
```

`scoped_api_keys` lists the old client's API keys that were limited to this number. Their scope rows are left in place on purpose: removing a key's last scoped number would make it unrestricted. Such keys can no longer send from the number, because sends also check the number belongs to the key's client.

Errors: `400` same client or bad body, `404` client, target client or number (on the path client) not found.

---

### DELETE /clients/{id}/numbers/{number_id}
Remove a local number assignment (admin auth). This does not release the DID at the carrier or clean up API-key scope join rows automatically.

---

### GET /clients/{id}/settings
Get client settings (admin auth). Works for all client types.

**Response**:
```json
{
  "id": 1,
  "client_id": 1,
  "auth_method": "basic",
  "api_format": "generic",
  "disable_message_splitting": false,
  "webhook_retries": 3,
  "webhook_timeout_secs": 10,
  "include_raw_segments": false,
  "default_webhook": "https://app.com/webhook",
  "sms_burst_limit": 0,
  "sms_daily_limit": 10000,
  "sms_monthly_limit": 0,
  "mms_burst_limit": 0,
  "mms_daily_limit": 1000,
  "mms_monthly_limit": 0,
  "limit_both": false
}
```

---

### PUT /clients/{id}/settings
Update client settings (admin auth). Partial updates supported.

**Request**:
```json
{
  "auth_method": "bearer",
  "api_format": "bicom",
  "sms_daily_limit": 25000,
  "mms_daily_limit": 5000,
  "sms_burst_limit": 100,
  "limit_both": false,
  "default_webhook": "https://app.com/new-webhook"
}
```

**auth_method options**: `basic` (default), `bearer`  
**api_format options**: `generic` (default), `bicom`, `telnyx`

`disable_message_splitting`, `webhook_retries`, and `include_raw_segments` are persisted but not consumed by current webhook/retry construction. A positive `webhook_timeout_secs` is honored. The persisted `limit_both` flag does not currently enable inbound enforcement.

**Response**:
```json
{
  "message": "Settings updated",
  "settings": {...}
}
```

---

## Admin Portal

These endpoints back the admin UI's dashboard and troubleshooting tools. They all use admin auth (the master `API_KEY`).

Message counts come from `msg_records`. A client-to-client message has two rows: the sender's `outbound` row and the recipient's `inbound` row. Each row has a delivery `status`:

| Status | Meaning |
|--------|---------|
| `sent` | Handed off to the destination: an SMPP/MM4 session, a webhook, or the carrier API |
| `delivered` | The carrier confirmed delivery (Telnyx `message.finalized`, Twilio status callback) |
| `failed` | Retries were used up, or the carrier reported a failure. `status_reason` says why |
| `rejected` | Refused before delivery, for example a usage limit was exceeded |

`failed` and `rejected` rows don't count toward usage or limits.

### GET /admin/overview
Traffic totals, time series and top problems for a time window.

| Parameter | Description |
|-----------|-------------|
| `window` | `1h`, `6h`, `24h` (default), `7d`, `30d` |

**Response** (abridged):
```json
{
  "window": "24h",
  "bucket_seconds": 1800,
  "totals":   {"total": 1200, "outbound": 700, "inbound": 500, "sms": 1100, "mms": 100,
               "sent": 900, "delivered": 250, "failed": 40, "rejected": 10, "failure_rate": 0.0417},
  "previous": {"total": 1100, "...": "same fields, for the window before"},
  "series": [{"t": "2026-12-18T09:00:00Z", "outbound": 30, "inbound": 20, "failed": 2}],
  "top_failing_clients": [{"client_id": 3, "username": "acme", "name": "Acme", "failures": 12}],
  "top_failure_reasons": [{"reason": "SMPP send failed: ... (gave up after 3 retries)", "count": 9}],
  "carriers": [{"carrier": "telnyx", "total": 600, "failed": 8, "delivered": 250}],
  "live": {"smpp_sessions": 4, "mm4_clients": 3, "retrying": 1, "errors_last_hour": 5}
}
```

`series` has every bucket in the window, including empty ones. `series.failed` counts both failed and rejected rows.

### GET /admin/health
Component health. The top-level `status` is:
- `ok`
- `degraded`: a carrier's latest send failed, or email delivery is enabled without SMTP settings.
- `down`: the database is unreachable.

The response includes:
- `database`: status, ping latency, connections
- `carriers`: status plus `health` as in `GET /carriers`
- `smtp`, `loki`
- SMPP session and MM4 client counts
- `retrying`: messages currently waiting to be retried
- `server_id`, `started_at`, `uptime_seconds`

### GET /admin/messages
Search message records across all clients, newest first.

| Parameter | Description |
|-----------|-------------|
| `client_id` | Owning client |
| `number` | Matches `from` or `to`, with or without `+` |
| `from`, `to` | Match one side |
| `carrier`, `direction`, `type`, `log_id` | Exact match |
| `status` | Comma-separated statuses |
| `reason` | Exact `status_reason`. Present but empty matches rows with no reason |
| `since`, `until` | `YYYY-MM-DD` or RFC3339 |
| `limit` | Default 50, max 200 |
| `before_id` | Cursor: pass the previous response's `next_before_id` |

**Response**: `{"messages": [...], "next_before_id": 1234}`. Each message is a full record plus `client_username` and `client_name`. `next_before_id` is `null` on the last page.

### GET /admin/messages/{log_id}
Everything known about one message: all its `records` in order, recent `events` for it from the live feed, and a `log_link`. `log_link` is built from `LOG_SEARCH_URL_TEMPLATE` and is empty when that isn't set. Returns `404` when there are neither records nor events.

### GET /admin/audit
Recorded admin changes, newest first. Every `POST`, `PUT`, `PATCH` and `DELETE` that passes admin auth is recorded, including ones that fail, after the handler runs. Reads aren't recorded.

| Parameter | Description |
|-----------|-------------|
| `client_id` | Changes to one client, its numbers, keys and failovers |
| `action` | `number` matches every `number.*` action; `number.move` matches one |
| `actor` | Exact username |
| `q` | Text in the summary, target or path |
| `outcome` | `ok` (status below 400) or `failed` |
| `since` | `YYYY-MM-DD` or RFC3339 |
| `limit`, `before_id` | Paging, as for `/admin/messages` |

Each entry has `created_at`, `actor`, `ip`, `method`, `path`, `route` (the template, e.g. `/clients/{id}/numbers/{number_id}`), `action`, `client_id`, `target_label`, `summary`, `status`, and:
- `details`: the request body as JSON. Any field whose name contains a word like `password`, `secret`, `token`, `key`, `auth` or `sid` is replaced with `"[redacted]"`. Response bodies are never stored.
- `changes`: for edits of a client, its settings, a number or a carrier, only the fields that actually changed, as `{"tag":{"from":"front-desk","to":"reception"}}`.

Actions: `client.create|update|password|delete|settings|reload`, `number.add|update|delete|move|settings|auto_reply|email`, `apikey.create|delete`, `failover.create|update|delete`, `carrier.create|update|delete|reload`, and `other` for anything else.

The log is kept until you delete rows from `admin_audit_logs` yourself.

### GET /admin/numbers
Find numbers across all clients.

| Parameter | Description |
|-----------|-------------|
| `q` | At least 3 characters. Digits match anywhere in the number, so formatting like `+1 (555)` is ignored. Text matches tag or group |
| `limit` | Default 50, max 200 |

Each result includes:
- the number, carrier, tag, group and webhook
- `ignore_stop_cmd_sending`
- whether auto-reply and email delivery are actually active, after master switches
- the owning `client`
- `client_online` for legacy clients, which reflects the SMPP session

### GET /admin/events
Recent operational events, newest first: message failures and retries, carrier delivery failures, SMPP/MM4 connects and disconnects. They're kept in memory: the last 1000 since the gateway started, on this instance only.

| Parameter | Description |
|-----------|-------------|
| `level` | `info`, `warn`, `error` |
| `min_level` | `warn` matches warnings and errors |
| `category` | `message`, `session`, `carrier`, `admin` |
| `client_id` | The client an event is about. For a client-to-client message it matches either client (`to_client_id` is the receiver). |
| `log_id`, `carrier` | Exact match |
| `number` | Digits; matches events whose `number` or `peer` (the other party) contains them |
| `q` | Case-insensitive text in the message, client, numbers, carrier or log ID |
| `since_id` | Only events newer than this ID |
| `limit` | Default 100, max 1000 |

### GET /admin/events/stream
A Server-Sent Events stream of new events. It takes the same filters as `/admin/events`, except `since_id` and `limit`. Each event is sent as `event: ops` with JSON `data`, and there's a keepalive comment every 25s.

The stream also carries successful messages ("SMS sent to the webhook", "delivered to the handset"), marked `"traffic": true`. These go only to open streams and are never stored, so normal traffic can't push failures out of the 1000-event history. Pass `traffic=0` to leave them out.

IDs come from one sequence across stored and live-only events. After a reconnect, fetch `/admin/events?since_id=<last stored ID>` to fill the gap; live-only events from while you were disconnected aren't recoverable.

The browser's `EventSource` can't send an `Authorization` header, so read the stream with `fetch()` and a body reader. The response sets `X-Accel-Buffering: no` so nginx doesn't buffer it.

### GET /admin/sessions
SMPP/MM4 connect and disconnect history, newest first. These events are persisted.

| Parameter | Description |
|-----------|-------------|
| `client_id`, `username`, `protocol` | Filters. `protocol` is `smpp` or `mm4` |
| `before_id` | Cursor |
| `limit` | Default 100, max 500 |

For MM4, which opens a short SMTP session per message, `connect` means the client went from no active sessions to one, and `disconnect` means its last session closed.

### GET /admin/clients
Traffic and limit pressure for every client in one call, for the clients list. Clients with no traffic are included with zero counts.

| Parameter | Description |
|-----------|-------------|
| `window` | `1h`, `6h`, `24h` (default), `7d` or `30d` |

```json
{
  "window": "24h",
  "clients": [
    {
      "client_id": 3,
      "messages": 1308,
      "outbound": 654,
      "inbound": 654,
      "failed": 63,
      "last_message_at": "2026-12-21T08:33:17Z",
      "limit_use": { "type": "sms", "period": "daily", "used": 794, "limit": 700, "ratio": 1.13 }
    }
  ]
}
```

- `failed` counts both failed and rejected messages.
- `last_message_at` looks back at most 30 days, and is left out if there is nothing in that time.
- `limit_use` is the client-wide daily or monthly limit with the least room left, counted the way limits are enforced. It is left out when the client has no such limits. Per-number limits are not included.

### GET /clients/{id}
One client, in the same shape as the entries in `GET /clients`.

### GET /clients/{id}/usage
A client's usage against its limits. The body is the same as `GET /messages/usage`.


---

### GET /admin/numbers/{number}/check
Explain what happens to messages to and from one number (admin auth). Formatting in `{number}` is ignored; it must have 7 to 15 digits. It works for unassigned numbers too.

Returns `summary` (`inbound` and `outbound`, each `ok`, `warn` or `critical`) and `checks`, worst first. Each check has `key`, `direction` (`inbound`, `outbound` or `both`), `level` (`ok`, `info`, `warn`, `critical`), `title` and `detail`. Check keys: `assigned`, `auto_reply`, `email`, `endpoint`, `mm4`, `carrier`, `limits` or `limit_<type>_<period>`, `stop`, `stop_text`.

Also returns `client`, `carrier`, `failovers` (in order, with `online`), `limits` (`used`, `limit`, `scope`, `resets`), `opted_out` (recipients blocked after replying STOP, last 90 days), `failed_24h`, the last 10 `messages`, and recent in-memory `events` for the number.

---

### POST /admin/test/webhook
Check that a web client's webhook is reachable (admin auth). Body: `{"client_id": 1, "number": "15550100"}`; `number` is optional. It uses the webhook the router would use: the number's own, else the client's default.

It sends a `GET` with no message, using the client's webhook timeout, and doesn't follow redirects. Any HTTP answer, including `404` or `405`, means the server is reachable.

**Response**: `url`, `source` (`number` or `client`), `reachable`, `status_code`, `latency_ms`, `timeout_secs`, `redirect` (the `Location` of a redirect), the first 512 bytes of `body`, or `error` (DNS, TLS, refused, timed out).

---

### POST /admin/test/send
Send a real test SMS from one of the gateway's numbers (admin auth). Body: `{"from": "15550100", "to": "+16045550000", "text": "..."}`. A 10-digit `to` gets a leading `1`; `text` can be up to 640 characters.

The message goes through the router exactly as if the number's client had sent it, so the same limits, carrier, records and retries apply. It's recorded in the audit log.

**Response**: `202` with `{"log_id", "from", "to", "client_id"}`. Follow the outcome with `GET /admin/messages/{log_id}`.
---

## Web Client Messaging

### POST /messages/send
Send SMS or MMS (client auth).

**SMS Request**:
```json
{
  "from": "+12505551234",
  "to": "+14155559876",
  "text": "Hello from GOMSGGW!"
}
```

**MMS Request**:
```json
{
  "from": "+12505551234",
  "to": "+14155559876",
  "text": "Check out this image",
  "media": [
    {
      "filename": "photo.jpg",
      "content_type": "image/jpeg",
      "content": "<base64-encoded-data>"
    }
  ]
}
```

### Format-Specific Payloads

The expected request format depends on the client's `api_format` setting.

#### Generic Format (default)
```json
{
  "client_id": 2,
  "from": "+12505551234",
  "to": "+14155559876",
  "text": "Hello!",
  "media": [{"filename": "image.jpg", "content": "base64...", "content_type": "image/jpeg"}]
}
```
> `client_id` is optional but validated against auth if provided.

#### Bicom Format
```json
{
  "from": "+12505551234",
  "to": "+14155559876",
  "text": "Hello!",
  "media_urls": ["https://example.com/image.jpg"]
}
```

**Generic/Telnyx-style Success Response** (202 Accepted):
```json
{"status": "queued", "id": "abc123-def456"}
```

**Bicom Success Response** (200 OK):
```json
{"status": "success", "message": ""}
```

`POST /messages` is an alias of `POST /messages/send`. Queueing is asynchronous acceptance, not final carrier delivery.

**Rate Limit Response** (429 Too Many Requests):
```json
{
  "error": "rate_limit_exceeded",
  "message": "SMS daily limit exceeded (500/500)",
  "limit_type": "daily_sms_number",
  "period": "daily",
  "number": "12505551234",
  "current_usage": 500,
  "limit": 500
}
```

> Limit enforcement includes burst (per-minute), daily, and monthly periods for both SMS and MMS, with timezone-aware resets.

---

### GET /messages/usage
Check current usage and limits (client auth).

**Response**:
```json
{
  "client": {
    "username": "web_client",
    "type": "web",
    "sms": {
      "burst":   {"current_usage": 5,  "limit": 10,   "remaining": 5},
      "daily":   {"current_usage": 150, "limit": 1000, "remaining": 850},
      "monthly": {"current_usage": 3500, "limit": 10000, "remaining": 6500}
    },
    "mms": {
      "burst":   {"current_usage": 0, "limit": 5,   "remaining": 5},
      "daily":   {"current_usage": 10, "limit": 100, "remaining": 90},
      "monthly": {"current_usage": 200, "limit": 1000, "remaining": 800}
    }
  },
  "numbers": [
    {
      "number": "12505551234",
      "direction": "outbound",
      "sms": {"current_usage": 50, "limit": 500},
      "mms": {"current_usage": 5, "limit": 50},
      "limit_both": false,
      "tag": "support",
      "group": "customer-service"
    }
  ],
  "timezone": "America/Vancouver",
  "reset_times": {
    "burst":   "2026-01-06T22:29:00Z",
    "daily":   "2026-01-07T08:00:00Z",
    "monthly": "2026-02-01T08:00:00Z"
  },
  "timestamp": "2026-01-06T22:28:04Z"
}
```

> The per-number `direction` field indicates outbound-only usage display. Client-level usage and enforcement accounting are direction-unfiltered; `limit_both` does not add inbound enforcement calls.

---

### GET /messages/history
Retrieve message history for the authenticated client (client or API key auth with `usage` scope).

**Query Parameters**:

| Parameter | Description |
|-----------|-------------|
| `from` | Filter by sender number |
| `to` | Filter by destination number |
| `type` | `sms` or `mms` |
| `direction` | `inbound` or `outbound` |
| `status` | Comma-separated: `sent`, `delivered`, `failed`, `rejected` |
| `since` | Start date (`2026-03-01` or RFC3339) |
| `until` | End date (`2026-03-31` or RFC3339) |
| `page` | Page number (default: 1) |
| `per_page` | Results per page (default: 50, max: 200) |

**Response**:
```json
{
  "messages": [
    {
      "id": 1234,
      "client_id": 1,
      "from_number": "12505551234",
      "to_number": "+14155559876",
      "type": "sms",
      "direction": "outbound",
      "delivery_method": "carrier_api",
      "received_timestamp": "2026-03-07T06:00:00Z",
      "log_id": "abc123-def456",
      "status": "delivered",
      "status_reason": "",
      "retry_count": 0
    }
  ],
  "total_count": 150,
  "page": 1,
  "per_page": 50
}
```

**Response Headers**: `X-Total-Count`, `X-Page`, `X-Per-Page`

---

### GET /clients/{id}/failovers
List failover entries for a client (admin auth).

Each entry identifies a fallback client that the router will try when the primary client's SMPP session is offline. `priority` is ascending — lower numbers are tried first.

**Response**:
```json
[
  {
    "id": 1,
    "primary_client_id": 1,
    "fallback_client_id": 2,
    "priority": 0,
    "enabled": true,
    "fallback_client_name": "Zultys DR",
    "fallback_client_username": "zultys_dr",
    "fallback_online": true
  }
]
```

---

### POST /clients/{id}/failovers
Add a failover entry (admin auth).

**Request**:
```json
{
  "fallback_client_id": 2,
  "priority": 0
}
```

**Response** (201): Returns the created `ClientFailover`. The gateway reloads clients automatically to pick up the new entry.

---

### PUT /clients/{id}/failovers/{failover_id}
Update a failover entry (admin auth). Both fields are optional.

**Request**:
```json
{
  "priority": 5,
  "enabled": false
}
```

---

### DELETE /clients/{id}/failovers/{failover_id}
Remove a failover entry (admin auth). The gateway reloads clients after deletion.

---

### GET /clients/{id}/legacy-status
Get the legacy session status for a client — SMPP bind state, MM4 session state — and the live status of each configured failover (admin auth). MM4 state is aggregated across all source IPs the client has connected from.

**Response**:
```json
{
  "client_id": 1,
  "username": "zultys_mx",
  "online": true,
  "ip": "192.168.1.100",
  "failovers": [
    {
      "client_id": 2,
      "username": "zultys_dr",
      "name": "Zultys DR",
      "priority": 0,
      "online": true
    }
  ],
  "mm4": {
    "online": true,
    "active_sessions": 2,
    "first_connect_at": "2026-08-28T10:00:00Z",
    "last_activity_at": "2026-08-28T12:30:00Z"
  }
}
```

The top-level `online`/`ip` fields describe the SMPP bind; the `mm4` object describes MM4 connectivity.

---

### GET /numbers/{id}/settings
Get the complete per-number settings (admin auth). Response mirrors `NumberSettings`, including the six limit fields, `limit_both`, `auto_reply_enabled`, `auto_reply_message`, `auto_reply_cooldown_secs`, `email_delivery_enabled`, `email_delivery_addresses`, and `email_delivery_mode`. For the six limit fields only, zero means "inherit from the client". If no settings exist, the response contains `message: "No settings configured for this number"`.

---

### PUT /numbers/{id}/settings
Update per-number settings (admin auth). Partial updates are supported. Fields include the six limit fields, `limit_both`, auto-reply fields, and email-delivery fields. A positive number limit replaces the corresponding client limit; zero inherits it. Current checks return early when no client settings row exists. Enforcement calls are outbound-only, but client-level accounting has no direction filter.

---

### GET /numbers/{id}/auto-reply
Get the resolved auto-reply configuration for a number (admin auth). The response merges per-number settings with the gateway-level `AUTO_REPLY_ENABLED` env var. Resolved `cooldown_secs` and runtime cooldown use 60 seconds when the stored value is zero or negative, despite the portal label saying `0 = none`.

**Response**:
```json
{
  "number_id": 42,
  "number": "12505551234",
  "master_enabled": true,
  "enabled": true,
  "effective_enabled": true,
  "message": "This number does not accept text messages. Please call 250-555-0100.",
  "effective_message": "This number does not accept text messages. Please call 250-555-0100.",
  "cooldown_secs": 60,
  "suppressed_by_stop": false,
  "env_default_fallback": "This number does not accept text messages. Please call us instead."
}
```

- `master_enabled` — `AUTO_REPLY_ENABLED` env var. When `false`, `effective_enabled` is `false` regardless of `enabled`.
- `enabled` — per-number flag as stored.
- `effective_enabled` — final configuration gate after requiring the master, stored enablement, a nonempty resolved message, and no STOP suppression. It does not prove each attempted reply is sent.
- `effective_message` — configured body available for an attempted reply. STOP, the same-number loop guard, cooldown, and carrier failure can prevent sending.
- `suppressed_by_stop` — `true` if the destination number has `ignore_stop_cmd_sending=true`; auto-reply and its own suppression are skipped, although effective `email_only` can independently suppress normal delivery. Without STOP and outside the same-number loop guard, effective auto-reply suppresses normal delivery even if cooldown or carrier failure prevents the reply.

---

### PUT /numbers/{id}/auto-reply
Update auto-reply config for a number (admin auth). Creates `NumberSettings` lazily if missing.

**Request**:
```json
{
  "enabled": true,
  "message": "This number does not accept text messages. Please call 250-555-0100. — Smith & Co Law",
  "cooldown_secs": 60
}
```

All fields are optional (partial update).

**Response**:
```json
{
  "message": "Auto-reply settings updated",
  "settings": {
    "enabled": true,
    "message": "This number does not accept text messages. Please call 250-555-0100. — Smith & Co Law",
    "cooldown_secs": 60
  }
}
```

The same fields can also be set via `PUT /clients/{id}/numbers/{number_id}` (`auto_reply_enabled`, `auto_reply_message`, `auto_reply_cooldown_secs`). Use the dedicated auto-reply endpoint to verify resolved master/STOP status.

---

### GET /numbers/{id}/email-delivery
Get resolved email-delivery configuration (admin auth). The response includes `master_enabled`, `smtp_configured`, the stored `enabled`, `effective_enabled`, `addresses`, `effective_addresses`, and `mode`.

Effective delivery requires the global email master, SMTP host/from configuration, per-number enablement, and at least one valid recipient.

---

### PUT /numbers/{id}/email-delivery
Update email delivery (admin auth). Creates `NumberSettings` lazily if missing.

**Request**:
```json
{
  "enabled": true,
  "addresses": "ops@example.com, alerts@example.com",
  "mode": "both"
}
```

All fields are optional. `mode` must be `both` or `email_only`. Email sending is asynchronous and has no retry.

---

## API Key Management

Admin endpoints for managing tenant API keys. See [API Keys](api_keys.md) for full details.

### POST /clients/{id}/api-keys
Create an API key (admin auth).

**Request**:
```json
{
  "name": "CSV Import App",
  "scopes": "send,batch,usage",
  "rate_limit": 0,
  "expires_in_days": 90,
  "allowed_number_ids": [1, 3]
}
```

**Response** (201): Returns the raw key (shown once only), key ID, prefix, and allowed numbers.

---

### GET /clients/{id}/api-keys
List API keys for a client (admin auth).

---

### DELETE /clients/{id}/api-keys/{key_id}
Revoke an API key (admin auth).

---

## Batch Sending

Send messages in bulk. See [Batch Sending](batch_sending.md) for full details.

### POST /messages/batch
Submit a batch job (client or API key auth with `batch` scope).

Accepts JSON or `multipart/form-data` with CSV file.

**JSON Request**:
```json
{
  "from": "+12505551234",
  "text_template": "Hi {{name}}, your code is {{code}}",
  "throttle_per_second": 30,
  "webhook_url": "https://myapp.com/batch-done",
  "messages": [
    {"to": "+14155551111", "variables": {"name": "Alice", "code": "A123"}}
  ]
}
```

**Response** (202 Accepted):
```json
{"id": "uuid", "status": "pending", "total_count": 1}
```

---

### POST /messages/batch/check
Pre-check limits before submitting a batch (client or API key auth with `batch` scope).

**Request**:
```json
{
  "from": "+12505551234",
  "message_count": 500,
  "msg_type": "sms"
}
```

**Response**:
```json
{
  "allowed": true,
  "message_count": 500,
  "msg_type": "sms",
  "from": "12505551234",
  "limits": {
    "burst":   {"current_usage": 5, "limit": 100, "remaining": 95},
    "daily":   {"current_usage": 150, "limit": 1000, "remaining": 850},
    "monthly": {"current_usage": 3500, "limit": 10000, "remaining": 6500}
  },
  "number_limit": {
    "number": "12505551234",
    "current_usage": 50,
    "limit": 500,
    "remaining": 450
  }
}
```

---

### GET /messages/batch/{id}
Get batch job status (client or API key auth with `batch` scope).

---

### GET /messages/batch
List recent batch jobs (client or API key auth with `batch` scope).

**Query Parameters**:

| Parameter | Description |
|-----------|-------------|
| `status` | Filter by job status (`pending`, `processing`, `completed`, etc.) |
| `from` | Filter by from-number |
| `since` | Start date (`2026-03-01` or RFC3339) |
| `until` | End date |
| `page` | Page number (default: 1) |
| `per_page` | Results per page (default: 50, max: 100) |

**Response Headers**: `X-Total-Count`, `X-Page`, `X-Per-Page`

---

### GET /messages/batch/{id}/messages
List all messages in a batch job with per-message statuses. Requires `batch` scope.

**Query Parameters**: `?status=queued`, `?page=1&per_page=100` (max: 500)

**Response Headers**: `X-Total-Count`, `X-Page`, `X-Per-Page`

---

### POST /messages/batch/{id}/cancel
Cancel an entire batch job (client or API key auth with `batch` scope).

Cancels all `pending` and `queued` messages. Returns `409` if the job is already completed/failed/cancelled.

**Response** (200):
```json
{
  "message": "Batch job cancelled",
  "job_id": "uuid",
  "status": "cancelled",
  "cancelled_count": 42,
  "sent_count": 8
}
```

---

### DELETE /messages/batch/{id}/messages/{msg_id}
Cancel a `pending` or `queued` message. Requires `batch` scope. Returns `409` if already sent/failed.

---

## Carrier Webhooks

### POST /inbound/{carrier}
Receive inbound messages from carriers without admin authentication. `{carrier}` is the generated `Carrier.UUID`, not the carrier name, type, or numeric ID.

`GET /carriers` returns each carrier's `uuid` and `inbound_url`. Telnyx delivery reports (`message.finalized`) and Twilio status callbacks arrive on the same route and update message `status`. No Twilio signature, Telnyx signature, shared-secret, or source-IP verification is currently implemented. See [Admin Onboarding](admin_onboarding.md#configure-the-carrier-inbound-callback).

Each supported carrier has its own payload format. The gateway normalizes and routes it.

---

### GET /media/{token}
Retrieve MMS media files using UUID access token.

**Security:**
- Media files are accessed via unguessable UUID tokens, not sequential IDs
- All access attempts are logged with client IP and User-Agent for audit trails
- Tokens expire after 7 days along with the media content

**Example URL:**
```
GET /media/a1b2c3d4-e5f6-7890-abcd-ef1234567890
```

**Response**: Binary file with appropriate Content-Type header.

**Error Responses:**
- `400` - Missing or invalid access token
- `404` - Media file not found or expired

---

## Webhook Delivery (Outbound to Web Clients)

When messages are received for web clients, they're delivered via HTTP POST to the configured webhook.

### Webhook Resolution Order
After optional email/auto-reply processing (which can suppress normal endpoint delivery):
1. Number-specific `webhook` field
2. Client `default_webhook` setting
3. Error if neither configured

Destination client and number matching use substring comparisons rather than strict E.164 equality; keep stored numbers complete and unique.

### Inbound SMS Payload
```json
{
  "id": "msg-abc123",
  "from": "+14155559876",
  "to": "+12505551234",
  "text": "Hello!",
  "type": "sms",
  "timestamp": "2026-01-06T12:00:00Z",
  "tag": "support",
  "group": "customer-service"
}
```

### Inbound MMS Payload
```json
{
  "id": "msg-def456",
  "from": "+14155559876",
  "to": "+12505551234",
  "text": "Check this out!",
  "type": "mms",
  "timestamp": "2026-01-06T12:00:00Z",
  "media": [
    {
      "filename": "image.jpg",
      "content_type": "image/jpeg",
      "base64": "<base64-encoded-data>"
    }
  ]
}
```

### Webhook Authentication
Generic and Telnyx-style webhooks include Basic client credentials:
```
Authorization: Basic <base64(username:password)>
```

Bicom webhooks instead include:
```
Authorization: Bearer <base64(username:password)>
```

Tenant API keys are not used for outbound webhook authentication.

### Expected Response
- `2xx` - Success, message delivered
- After Go's default redirect handling, a final `3xx/4xx/5xx` response or request failure enters the current generic retry path: up to three retries with a ten-second sleep; `webhook_retries` does not tune it

---

## Error Responses

### 400 Bad Request
```json
{"error": "Invalid request body"}
```

### 401 Unauthorized
```json
{"error": "Unauthorized"}
```

### 404 Not Found
```json
{"error": "Client not found"}
```

### 429 Too Many Requests
```json
{
  "error": "rate_limit_exceeded",
  "message": "SMS daily limit exceeded (1000/1000)",
  "limit_type": "daily_sms_client",
  "period": "daily",
  "number": "12505551234",
  "current_usage": 1000,
  "limit": 1000
}
```

### 500 Internal Server Error
```json
{"error": "Internal server error"}
```
