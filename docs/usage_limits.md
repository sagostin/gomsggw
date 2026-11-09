# Usage Limits

This document covers SMS/MMS quota management and rate limiting in GOMSGGW. For portal configuration, see [Admin Onboarding](admin_onboarding.md#usage-limits); for API verification, see [Direct Integration](direct_integration.md#7-verify-usage-and-history).

## Overview

GOMSGGW implements a limit system with:
- **Separate SMS and MMS limits**
- **Three time periods**: Burst (rolling one-minute window), Daily, Monthly
- **Number-level overrides**: a positive number limit replaces the client limit for the same type and period
- **Outbound checks with direction-unfiltered client accounting**: checks run for outbound traffic, while client-level usage/enforcement queries count both inbound and outbound records; `limit_both` does not add inbound enforcement calls
- **Timezone-aware**: daily and monthly periods use the client's local timezone

---

## Limit Hierarchy

```mermaid
flowchart TD
    MSG[Outbound Message]
    NS{Positive number limit?}
    NL{Under selected number limit?}
    CS{Positive client limit?}
    CL{Under selected client limit?}
    SEND[Send to Carrier]
    BLOCK[Block Message]

    MSG --> NS
    NS -->|Yes| NL
    NS -->|No| CS
    NL -->|Yes| SEND
    NL -->|No| BLOCK
    CS -->|Yes| CL
    CS -->|No| SEND
    CL -->|Yes| SEND
    CL -->|No| BLOCK
```

For each message type and period, the gateway selects one effective limit: a positive number limit replaces the client limit. It does not then check the client limit as an additional cap. Current enforcement calls are outbound-only, and limit checks return early when the client has no settings row, so create client settings before relying on number-only limits.

---

## Limit Types

### Time Periods

| Period | Field Suffix | Description |
|--------|--------------|-------------|
| **Burst** | `_burst_limit` | Max messages in a rolling one-minute window |
| **Daily** | `_daily_limit` | Max messages per **day** (resets at midnight) |
| **Monthly** | `_monthly_limit` | Max messages per **month** (resets 1st) |

### Message Types

| Type | Fields |
|------|--------|
| **SMS** | `sms_burst_limit`, `sms_daily_limit`, `sms_monthly_limit` |
| **MMS** | `mms_burst_limit`, `mms_daily_limit`, `mms_monthly_limit` |

### Direction

| Setting | Stored value | Current runtime behavior |
|---------|--------------|--------------------------|
| `limit_both: false` | Outbound-only preference (default) | Checks are invoked for outbound messages, but client-level accounting has no direction filter; recorded inbound traffic can consume a later outbound client quota |
| `limit_both: true` | Requests inbound+outbound behavior | Persisted and returned by APIs, but current enforcement call sites still check outbound only |

---

## Configuration

### Client-Level Settings

```bash
# Create client (password required; settings/limits are configured separately)
curl -X POST http://gateway:3000/clients \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{
    "username": "acme_corp",
    "password": "replace-with-a-strong-client-password",
    "name": "ACME Corporation",
    "type": "web",
    "timezone": "America/Vancouver"
  }'

# Response: {"id": 1, ...}

# Configure limits
curl -X PUT http://gateway:3000/clients/1/settings \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{
    "sms_daily_limit": 10000,
    "mms_daily_limit": 1000,
    "sms_burst_limit": 100,
    "limit_both": false
  }'
```

### Number-Level Overrides

```bash
# Add number with settings override
curl -X POST http://gateway:3000/clients/1/numbers \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{
    "number": "+15551234567",
    "carrier": "telnyx"
  }'

# Response: {"id": 5, ...}

# Configure number-specific limits
curl -X PUT http://gateway:3000/numbers/5/settings \
  -H "Authorization: Basic $(echo -n 'admin:API_KEY' | base64)" \
  -H "Content-Type: application/json" \
  -d '{
    "sms_daily_limit": 500,
    "limit_both": false
  }'
```

---

## Timezone Support

Limits reset at midnight in the **client's timezone**:

```json
{
  "username": "acme_corp",
  "timezone": "America/Vancouver"
}
```

- Daily limits reset at 00:00 Pacific Time
- Monthly limits reset on the 1st at 00:00 Pacific Time
- Default timezone: `UTC`

Supported timezones: Any valid IANA timezone (e.g., `America/New_York`, `Europe/London`)

---

## Example Scenarios

### Scenario 1: Daily SMS Limit

```
Client: SalesCo (timezone: America/Vancouver)
├── ClientSettings.sms_daily_limit: 5000
├── Number: 15551111111 (no override)
└── Number: 15552222222 (no override)
```

**Behavior**: Total of 5000 SMS per day, shared across all numbers. Resets at midnight Pacific.

### Scenario 2: Per-Number Limits

```
Client: MarketingInc
├── ClientSettings.sms_daily_limit: 0 (unlimited)
├── Number: 15551111111
│   └── NumberSettings.sms_daily_limit: 1000
└── Number: 15552222222
    └── NumberSettings.sms_daily_limit: 2000
```

**Behavior**: Each number has its own daily cap. No global limit.

### Scenario 3: Burst Rate Limiting

```
Client: HighVolume
├── ClientSettings.sms_burst_limit: 50
├── ClientSettings.sms_daily_limit: 100000
└── Number: 15551111111 (no override)
```

**Behavior**: Max 50 SMS in the rolling one-minute window, up to 100k per day.

### Scenario 4: Persisted Bidirectional Flag

```
Client: SupportLine
├── ClientSettings.sms_daily_limit: 2000
├── ClientSettings.limit_both: true
└── Number: 15551111111
```

**Current behavior**: the flag is stored and returned by APIs, but enforcement calls remain outbound-only. Client-level accounting nevertheless has no direction filter, so inbound records can consume a later outbound client quota even with `limit_both=false`. Do not rely on a consistently isolated direction-specific cap.

---

## Enforcement Points

### Where Limits Are Checked

| Entry Point | Limit Check Type |
|-------------|------------------|
| REST API `/messages/send` | Synchronous check before queueing |
| SMPP `submit_sm` | Asynchronous check via Router after the normal SMPP response |
| Internal routing | Asynchronous check via Router |

> Entry points use `CheckMessageLimits()`, but client-level accounting has no direction filter. Number-only limits also require a client settings row.

### Response on Limit Exceeded

**REST API** (`429 Too Many Requests`):
```json
{
  "error": "rate_limit_exceeded",
  "message": "SMS daily limit exceeded (500/500)",
  "limit_type": "daily_sms_number",
  "period": "daily",
  "number": "+15551234567",
  "current_usage": 500,
  "limit": 500
}
```

**SMPP**: submission returns the normal SMPP response after queueing. Limit rejection occurs asynchronously in the router; a synchronous `0x00000058` policy response is not implemented by the current submission path.

---

## Usage API

Check current usage against limits:

```http
GET /messages/usage
Authorization: Basic <client_credentials>
```

**Response**:
```json
{
  "client": {
    "username": "acme_corp",
    "type": "web",
    "sms": {
      "burst":   {"current_usage": 5,  "limit": 50,   "remaining": 45},
      "daily":   {"current_usage": 4523, "limit": 10000, "remaining": 5477},
      "monthly": {"current_usage": 45000, "limit": 100000, "remaining": 55000}
    },
    "mms": {
      "burst":   {"current_usage": 0, "limit": 10,   "remaining": 10},
      "daily":   {"current_usage": 150, "limit": 1000, "remaining": 850},
      "monthly": {"current_usage": 2500, "limit": 10000, "remaining": 7500}
    }
  },
  "numbers": [
    {
      "number": "15551234567",
      "direction": "outbound",
      "sms": {"current_usage": 523, "limit": 500},
      "mms": {"current_usage": 50, "limit": 100},
      "limit_both": false,
      "tag": "sales"
    }
  ],
  "timezone": "America/Vancouver",
  "reset_times": {
    "burst":   "2026-01-06T15:31:00Z",
    "daily":   "2026-01-07T08:00:00Z",
    "monthly": "2026-02-01T08:00:00Z"
  },
  "timestamp": "2026-01-06T15:30:00Z"
}
```

> The `direction` field indicates that per-number usage display counts outbound messages only. Client-level usage and enforcement accounting have no direction filter, so inbound records can consume a later outbound client quota. The persisted `limit_both` flag does not add inbound enforcement calls.

---

## Best Practices

### Setting Appropriate Limits

1. **Start with daily limits** - Most common use case
2. **Add burst limits** for high-volume clients to prevent carrier throttling
3. **Use monthly limits** for billing-aligned quotas
4. **Buffer 10-20%** headroom for traffic spikes

### Multi-Tenant Limits

1. Use **NumberSettings** for number-specific overrides, remembering that they replace rather than stack with client limits
2. Use separate clients for independent credential/routing boundaries
3. Do not rely on `limit_both: true` for inbound enforcement in the current implementation, and remember that client-level accounting still has no direction filter

### Monitoring

- Track limit violations in logs
- Alert on repeated/sustained limit triggers
- Review usage patterns monthly via `/messages/usage`
