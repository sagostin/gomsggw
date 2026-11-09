# Number Management

This document covers number organization, tagging, and metadata in GOMSGGW. For end-to-end client and number provisioning, see [Admin Onboarding](admin_onboarding.md).

## Overview

Each `ClientNumber` in GOMSGGW can be enriched with organizational metadata. This is useful for reporting and for passing downstream customer identifiers to generic-format webhook consumers. Tags and groups do not create tenant isolation, shared configuration, routing decisions, or group quotas; use separate clients for credential/routing boundaries.

```mermaid
graph TD
    C[Client: Reseller Inc]
    
    subgraph "Tenant A Numbers"
        N1["15551111111<br/>tag: sales<br/>group: tenant_a"]
        N2["15551111112<br/>tag: support<br/>group: tenant_a"]
    end
    
    subgraph "Tenant B Numbers"
        N3["15552222221<br/>tag: sales<br/>group: tenant_b"]
        N4["15552222222<br/>tag: marketing<br/>group: tenant_b"]
    end
    
    C --> N1
    C --> N2
    C --> N3
    C --> N4
```

---

## Tagging

The `Tag` field provides arbitrary categorization for individual numbers.

### Purpose

- Identify numbers for organizational purposes
- Enable filtering and reporting
- Pass metadata to webhook consumers

### Usage Examples

```json
{
  "number": "15551234567",
  "tag": "department:sales"
}
```

```json
{
  "number": "15551234568",
  "tag": "campaign:summer_2026"
}
```

```json
{
  "number": "15551234569",
  "tag": "region:us-east"
}
```

### Tag Format

Tags are free-form strings. We recommend using a consistent format such as:
- `key:value` format (e.g., `department:sales`)
- Hierarchical format (e.g., `org/team/project`)
- Simple identifiers (e.g., `primary`, `backup`)

### Generic Webhook Integration

Tags and groups are included only in generic-format webhook payloads delivered to web clients. Bicom and Telnyx-style webhook payloads omit them:

```json
{
  "id": "msg_123",
  "from": "+15559876543",
  "to": "+15551234567",
  "text": "Customer inquiry",
  "tag": "department:sales",
  "group": "tenant_a",
  "timestamp": "2026-01-06T12:00:00Z"
}
```

This allows the receiving application to route or categorize messages based on the tag.

---

## Number Groups

The `Group` field enables logical clustering of numbers.

### Purpose

- Organize numbers by tenant or customer for reporting
- Pass free-form metadata to generic-format webhook consumers
- Include group labels in usage responses

Groups are labels only. They do not apply shared configuration, provide group-based limits, or isolate tenants.

### Multi-Tenant Example

A reseller client managing multiple downstream tenants:

| Number | Group | Description |
|--------|-------|-------------|
| `15551111111` | `tenant_acme` | ACME Corp main line |
| `15551111112` | `tenant_acme` | ACME Corp support |
| `15552222221` | `tenant_globex` | Globex sales |
| `15552222222` | `tenant_globex` | Globex marketing |

### API Usage

When adding a number (use client ID):

```bash
curl -X POST "http://localhost:3000/clients/5/numbers" \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{
    "number": "15551111111",
    "carrier": "telnyx",
    "group": "tenant_acme",
    "tag": "main_line",
    "webhook": "https://reseller.com/webhooks/acme"
  }'
```

### Per-Number Webhook Routing

Different numbers can have different webhook URLs. Assign those URLs explicitly; the group label itself does not select a route:

```
tenant_acme → https://reseller.com/webhooks/acme
tenant_globex → https://reseller.com/webhooks/globex
```

This enables the reseller to route messages to tenant-specific endpoints through each number's explicit `webhook` field, not through the group value itself.

---

For portal-based number assignment and lifecycle, see [Admin Onboarding](admin_onboarding.md#7-assign-numbers-to-the-client).

## Per-Number Carrier Mapping

Each number explicitly maps to a carrier for outbound routing.

### Purpose

- Route different numbers through different carriers
- Optimize for cost, coverage, or capabilities
- Support number portability scenarios

### Number Normalization

The direct management API removes the leading `+` and all non-digit characters. It does not enforce full E.164 length validation. The admin portal separately accepts 10–15 digit inputs, prefixes `1` to 10 digits, truncates 12–15 digit inputs to their final 11, and rejects longer inputs; see [Admin Onboarding](admin_onboarding.md#7-assign-numbers-to-the-client).

### Example Configuration

| Number | Carrier | Reason |
|--------|---------|--------|
| `15551111111` | `telnyx` | Best rates for US-West |
| `15552222222` | `twilio` | Better MMS support |
| `15553333333` | `telnyx` | Toll-free via Telnyx |

### Carrier Selection

When sending a message:
1. The gateway looks up the source number
2. The carrier field determines the upstream provider
3. The message is dispatched via that carrier's API

---

## Per-Number Webhooks

Web clients can configure webhooks at the number level.

### Purpose

- Route inbound messages to different endpoints per number
- Support multi-tenant webhook routing
- Enable number-specific message handling

### Configuration

```json
{
  "number": "15551234567",
  "webhook": "https://app.example.com/webhooks/dept-sales"
}
```

### Webhook Selection Logic

1. Check if the destination `ClientNumber` has a `WebHook` URL
2. If set, deliver to that URL
3. If not set, fall back to client's `default_webhook` from ClientSettings
4. Error if neither configured

---

## Per-Number Limits

Numbers can have individual limits via `NumberSettings` that override `ClientSettings`.

### Hierarchy

```
NumberSettings (if > 0)
     ↓
ClientSettings
     ↓
Unlimited
```

### Example

| Entity | Limit | Effect |
|--------|-------|--------|
| Client.Settings.sms_daily_limit | 10000 | Used when the number's corresponding limit is zero |
| Number.Settings.sms_daily_limit | 500 | Replaces the 10000 client limit for this number's daily SMS check |
| Number (no settings) | 0 | Inherits client limit (10k shared) |

### Configuration

Configure number-specific limits (use number ID):

```bash
curl -X PUT "http://localhost:3000/numbers/7/settings" \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{
    "sms_daily_limit": 500,
    "mms_daily_limit": 50,
    "limit_both": false
  }'
```

### Enforcement

For each message type and period, the gateway selects one effective limit:

1. A positive number limit replaces the corresponding client limit.
2. Otherwise, the client limit applies.
3. A zero effective limit means unlimited.

The client limit is not checked again as an additional cap after a number override. Current enforcement calls are outbound-only, but client-level accounting has no direction filter. Checks return early when no client settings row exists, so create client settings before relying on number-only limits.

See [Usage Limits](./usage_limits.md) for detailed limit enforcement logic.

---

## Per-Number Auto-Reply

Lets a single destination number auto-respond to inbound messages with a
configurable body. Classic use case: a law firm whose public number "does not
accept text messages — please call us instead."

> **Operator tooling**: the Python manager (`scripts/main.py`) exposes this as
> menu items `j` (show) and `k` (configure). The `q` quick-flow also prompts
> to configure auto-reply on every freshly added number.

### Behavior

- Fires on **carrier→client** inbound AND **client→client** inbound whose
  destination number is configured.
- With `ignore_stop_cmd_sending=true`, auto-reply and its own suppression are
  skipped. Normal endpoint delivery proceeds unless independently suppressed
  by effective `email_only` delivery.
- Otherwise, effective auto-reply suppresses normal endpoint delivery even
  when cooldown prevents a reply or the carrier send fails, unless the
  same-number loop guard applies.
- The auto-reply is sent via the **destination number's configured carrier**
  (the same carrier that would normally send outbound from that number).
- For MMS inbound, the auto-reply is sent as an **SMS** (auto-MMS is unreliable
  across carriers; an SMS rejection note is the practical fallback).
- Events are logged under the `Router.AutoReply` log category:
  - `InboundAttempt` — captures the original message.
  - `WouldAutoReply` / `SendingAutoReply` / `AutoReplySent` — captures the reply path.

### Required Setup

1. Set `AUTO_REPLY_ENABLED=true` in the environment (master switch — feature
   is fully off if this is missing or false).
2. Optionally set `AUTO_REPLY_DEFAULT_MESSAGE` to a global fallback body.
3. Per-number: enable auto-reply and (optionally) provide a custom message
   via `PUT /numbers/{id}/auto-reply`.

### Example: Law Firm "We Don't Accept Texts"

```bash
# 1. Enable the feature globally
AUTO_REPLY_ENABLED=true

# 2. Configure the destination number (id=42) with a custom reply
curl -X PUT http://gateway:3000/numbers/42/auto-reply \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{
    "enabled": true,
    "message": "This number does not accept text messages. Please call us at 250-555-0100. — Smith & Co Law",
    "cooldown_secs": 60
  }'
```

After this, when auto-reply is effective, STOP is not set, and the same-number loop guard does not apply, normal client delivery is suppressed. A sender may still receive no reply when cooldown applies or the carrier send fails; check logs rather than treating configuration as proof of each reply.

### Full Curl Sequence (find → configure → verify)

```bash
# 0. Master switch in .env (already set in step 1 above)
AUTO_REPLY_ENABLED=true
AUTO_REPLY_DEFAULT_MESSAGE="This number does not accept text messages. Please call us instead."

# 1. Find the number's DB id (note the "id" field in each array entry)
curl -u admin:$API_KEY http://gateway:3000/clients/7/numbers | jq '.[] | {id, number, settings}'

# 2. Enable + customize on the specific number (id=42)
curl -X PUT http://gateway:3000/numbers/42/auto-reply \
  -u admin:$API_KEY -H "Content-Type: application/json" \
  -d '{"enabled":true,"message":"Custom reply for this number","cooldown_secs":60}'

# 3. Verify (returns effective_enabled / effective_message after merging env)
curl -u admin:$API_KEY http://gateway:3000/numbers/42/auto-reply
```

### Same config via `PUT /clients/{id}/numbers/{number_id}`

```bash
curl -X PUT http://gateway:3000/clients/7/numbers/42 \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{
    "auto_reply_enabled": true,
    "auto_reply_message": "This number does not accept text messages. Please call us instead.",
    "auto_reply_cooldown_secs": 60
  }'
```

### Inspect Effective Config

```bash
curl http://gateway:3000/numbers/42/auto-reply \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)"
```

Returns `effective_enabled` and `effective_message` after merging the per-number
settings with the env vars — useful for verifying the configuration gate without sending a
test SMS. It does not prove that a particular inbound will produce a reply; outside the same-number loop guard, cooldown and carrier failures can still prevent it while normal delivery remains suppressed.

### STOP Semantics

If the destination number has `ignore_stop_cmd_sending=true`, auto-reply and its own suppression are skipped; normal endpoint delivery proceeds unless independently suppressed by effective `email_only` delivery. Otherwise, effective auto-reply suppresses normal endpoint delivery even if cooldown or carrier failure prevents the reply, unless the same-number loop guard applies.

### Cooldown

`auto_reply_cooldown_secs` defaults to 60 seconds. The current runtime treats zero and negative values as the 60-second default despite the portal label saying `0 = none`; use a positive value to choose an interval. Cooldown is a per `(from, to)` throttle and resets on restart.

---

## Per-Number Email Delivery

Delivers inbound SMS/MMS to one or more email addresses, in addition to — or
instead of — the normal client endpoint. Classic use case: an ops inbox that
mirrors (or replaces) webhook delivery for a specific number.

> **Admin portal**: client → Numbers tab → **Email** button per row. The Email
> column pill shows `off` / `on` / `only` at a glance.

### Behavior

- Fires on **carrier→client** inbound AND **client→client** inbound whose
  destination number is configured.
- The email is sent from a **fire-and-forget goroutine** — normal delivery is
  never blocked, and send failures are **logged, not retried**.
- Delivery mode controls interaction with the normal endpoint:
  - `both` (default) — email AND webhook / SMPP / MM4 delivery.
  - `email_only` — email only; normal endpoint delivery is suppressed.
- MMS media is attached to the email (MIME multipart). Media that exists only
  as a remote URL is included as a link in the body instead.
- Interaction with auto-reply on the same number: the email hook runs first,
  so the email is always sent; auto-reply then governs reply/suppression as
  usual.
- All events are logged under the `Router.EmailDelivery` log category:
  `Sent`, `SendFailed`, `BuildFailed`, `SuppressedEndpointDelivery`.

### Required Setup

1. Set `EMAIL_DELIVERY_ENABLED=true` in the environment (master switch —
   feature is fully off if this is missing or false).
2. Configure the SMTP server: `SMTP_HOST` and `SMTP_FROM` are required;
   `SMTP_PORT` (default 587), `SMTP_USERNAME` / `SMTP_PASSWORD` (optional
   auth), `SMTP_TLS_MODE` — `starttls` (default), `tls` (implicit TLS, e.g.
   port 465), or `none` (plaintext, only for trusted internal relays) — and
   `SMTP_TLS_INSECURE` (skip certificate verification — testing only). The
   legacy `SMTP_STARTTLS=false` maps to `SMTP_TLS_MODE=tls`.
3. Per-number: enable email delivery, set recipients, and choose a mode via
   `PUT /numbers/{id}/email-delivery`.

### Example

```bash
# 1. Enable the feature globally + SMTP server
EMAIL_DELIVERY_ENABLED=true
SMTP_HOST=smtp.example.com
SMTP_PORT=587
SMTP_FROM=gateway@example.com

# 2. Configure the destination number (id=42)
curl -X PUT http://gateway:3000/numbers/42/email-delivery \
  -u admin:$API_KEY -H "Content-Type: application/json" \
  -d '{"enabled":true,"addresses":"ops@example.com, alerts@example.com","mode":"both"}'

# 3. Verify (returns effective_enabled after merging master switch × SMTP
#    config × per-number settings)
curl -u admin:$API_KEY http://gateway:3000/numbers/42/email-delivery
```

The same fields (`email_delivery_enabled`, `email_delivery_addresses`,
`email_delivery_mode`) are also accepted by `PUT /numbers/{id}/settings` and
`PUT /clients/{id}/numbers/{number_id}`.

---

## Best Practices

### Tagging Strategy

- Use consistent naming conventions
- Document your tag schema
- Consider using prefixed formats (`key:value`)

### Group Organization

- Create groups that map to your business structure
- Use meaningful, descriptive group names
- Consider future scaling when naming groups

### Webhook Management

- Use HTTPS endpoints exclusively
- Verify the client Basic/Bearer Authorization scheme and credential documented in [Direct Integration](direct_integration.md#authentication-to-your-endpoint)
- Design for idempotency (handle duplicate deliveries)

### Number Limits

- Remember that a positive number limit replaces the corresponding client limit rather than adding another cap
- Create client settings before relying on number-only limits
- Monitor usage via `/messages/usage`, not the live-session stats endpoint
