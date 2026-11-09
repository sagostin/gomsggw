# How to Integrate a Web Client with the REST API and Webhooks

This guide explains how an application integrates with an already-provisioned GOMSGGW `web` client to send SMS/MMS, receive inbound webhooks, and verify usage and history.

> **Source verification:** statically reviewed against commit `050eecc2968d96d4e6003de82472e22676f8fb38` on 2026-11-09. Examples are illustrative and use placeholders. No live carrier delivery was tested.

---

## 1. Choose the correct integration model

| Model | Audience | Use it for | Do not use it for |
|-------|----------|------------|-------------------|
| Admin portal/management API | Gateway operator | Creating carriers, clients, numbers, settings, and tenant API keys | Customer message traffic |
| Web-client REST/webhooks | Application integrator | Authenticated sending, receiving, usage/history, and batches | Global administration |
| Legacy SMPP/MM4 | PBX/legacy integrator | Existing SMPP/MM4 equipment | REST calls with a `legacy` client |

A **Client** is the tenant boundary. Your application receives credentials belonging to one client; it does not receive a tenant admin portal account. The current application has no customer user accounts, tenant memberships, or tenant-scoped admin login.

Explicitly provision the client with `type=web`. Non-empty client types other than `web` receive `403 Legacy clients must use SMPP protocol, not REST API`, even when the credential is a valid tenant API key. A blank legacy type is currently not rejected by this middleware check, so do not rely on a blank type as a supported integration configuration.

For provisioning, follow [Admin Onboarding](admin_onboarding.md). For payload-format reference material, see [Web Clients](web_clients.md).

---

## 2. Understand credentials and routing

### Credential types

| Credential | Used by your application? | Purpose |
|------------|---------------------------|---------|
| Admin master `API_KEY` | **No** | Global administration only. Never embed it in a customer application |
| Client username/password | Optionally | Authenticates Basic or Bearer client-credential REST calls; also used by the gateway when calling your webhook |
| Tenant API key | Recommended | Authenticates your application with scopes, optional sender restrictions, optional request limit, and optional expiry |
| Carrier credentials | **No** | Managed by the gateway operator for upstream carrier APIs |

Tenant API keys use this header:

```text
Authorization: Bearer gw_live_<64 hexadecimal characters>
```

The raw key is returned only at creation. The gateway stores its SHA-256 hash. If the key is lost, issue a replacement; it cannot be recovered.

### Message flow

```text
Outbound from your application

Your app -- HTTPS + client credential/API key --> GOMSGGW
                                                   |
                                                   +--> destination belongs to another client
                                                   |       +--> that client's webhook or SMPP/MM4
                                                   |
                                                   +--> no destination client
                                                           +--> source number's carrier


Inbound to your application

Carrier -- public /inbound/{carrier-uuid} --> GOMSGGW
                                                 |
                                                 +--> destination number's webhook
                                                 |       or client default webhook
                                                 |
                                                 +--> generic/Bicom/Telnyx-style POST
                                                       + client username/password auth
```

The gateway selects the source number's configured carrier when the destination does not belong to a local client. It selects a number-specific webhook first and the client's default webhook second when the destination belongs to your web client.

Destination lookup and number-specific webhook matching are substring-based, not strict E.164 equality: a normalized destination containing a stored number can select that number's client and webhook. Keep stored numbers complete, globally unique, and strictly validated to avoid ambiguous routing.

Optional delivery features run before normal webhook delivery. Effective auto-reply handling can suppress the normal webhook, and `email_delivery_mode=email_only` suppresses the normal endpoint entirely. Include these settings in routing verification.

---

## 3. Prerequisites

Ask the gateway operator to complete and verify the following:

- [ ] A `web` client exists with the correct `api_format`, `auth_method`, and timezone.
- [ ] At least one number is assigned to that client.
- [ ] Each sender number has the intended carrier and is provisioned at that carrier. The local carrier name exactly matches its backend type: `twilio`, `telnyx`, or `onevoiceplus`; a custom name such as `telnyx_prod` will not resolve outbound routes even after restart.
- [ ] The gateway was restarted after any new carrier was added.
- [ ] The default webhook and/or number-specific webhook points to your HTTPS endpoint.
- [ ] Auto-reply and email-delivery settings are understood: effective auto-reply or `email_only` can suppress normal webhook delivery.
- [ ] The carrier's public `/inbound/{carrier-uuid}` callback is configured.
- [ ] `SERVER_ADDRESS` is publicly reachable when carriers need to retrieve MMS media.
- [ ] You received a client username/password or, preferably, a tenant API key with only the required scopes.
- [ ] You know the exact stored sender digits and the number IDs used for any key restrictions.

Your application must provide:

- Secret storage for credentials.
- HTTPS for production REST and webhook traffic.
- A webhook handler that verifies the expected Authorization header, parses the selected format, and returns `2xx`.
- Idempotent message processing so retries do not create duplicate side effects.
- Approved non-billable carrier resources for end-to-end tests.

Set your local environment using values supplied by the operator:

```bash
export MSGGW_BASE_URL="https://gateway.example.com"
export MSGGW_CLIENT_USERNAME="acme_app"
export MSGGW_CLIENT_PASSWORD="replace-with-client-password"
export MSGGW_TENANT_KEY="replace-with-raw-gw_live-key"
```

Use only the credential variables needed by your chosen examples. The bundled admin-panel URL is not automatically a messaging API URL: its nginx proxy does not forward `/messages`.

---

## 4. Authenticate requests

### Client Basic authentication

When the client's **Auth method** is `basic`, send `base64(username:password)` in HTTP Basic authentication. `curl -u` constructs the header for you:

```bash
curl -u "${MSGGW_CLIENT_USERNAME}:${MSGGW_CLIENT_PASSWORD}" \
  "${MSGGW_BASE_URL}/messages/usage"
```

### Client Bearer authentication

When the client's **Auth method** is `bearer`, the token is still Base64-encoded `username:password`; it is not the bare password:

```bash
CLIENT_BEARER_TOKEN="$({ printf '%s' "${MSGGW_CLIENT_USERNAME}:${MSGGW_CLIENT_PASSWORD}" | base64; } | tr -d '\n')"

curl -H "Authorization: Bearer ${CLIENT_BEARER_TOKEN}" \
  "${MSGGW_BASE_URL}/messages/usage"
```

For a Bicom integration using client credentials, configure both `api_format=bicom` and `auth_method=bearer`. API format and auth method are independent settings.

### Tenant API-key authentication

```bash
curl -H "Authorization: Bearer ${MSGGW_TENANT_KEY}" \
  "${MSGGW_BASE_URL}/messages/usage"
```

API-key authentication resolves the owning client and bypasses the client's Basic/Bearer `auth_method` check. It still enforces key validity, scopes, sender restrictions, and any per-key request limit.

### Settings and their effects

| Setting | REST request effect | Outbound webhook effect |
|---------|---------------------|-------------------------|
| `auth_method=basic` | Client credentials must use Basic | Does not select webhook auth |
| `auth_method=bearer` | Client credentials must use Bearer Base64 | Does not select webhook auth |
| `api_format=generic` | Parses generic request JSON | Generic payload; Basic client credentials |
| `api_format=bicom` | Parses Bicom request JSON | Bicom payload; Bearer Base64 client credentials |
| `api_format=telnyx` | Parses nested Telnyx-style request JSON | Telnyx-style payload; Basic client credentials |

A wrong client-auth method returns `401` with `Client requires basic authentication` or `Client requires bearer authentication`.

### API-key scopes

| Scope | Permitted endpoints |
|-------|---------------------|
| `send` | `POST /messages/send`, `POST /messages` |
| `usage` | `GET /messages/usage`, `GET /messages/history` |
| `batch` | `POST /messages/batch`, `POST /messages/batch/check`, all batch list/detail/item reads, and batch/item cancellation |

A missing scope returns `403`, for example:

```json
{"error":"API key does not have 'send' scope"}
```

`batch` scope is sufficient for batch submission; `send` is not additionally required. Scopes are not validated against a server allowlist at key creation, so use only the three implemented values.

### Request limits and sender restrictions

- A positive API-key `rate_limit` applies a process-local sliding one-minute HTTP request limit. Exceeding it returns `429` with `error=rate_limit_exceeded` and a `rate_limit` field.
- Zero and negative `rate_limit` values disable the per-key HTTP limiter. Client and number message quotas still apply separately.
- Only positive `expires_in_days` values set expiry, at `N × 24 hours` from creation. Zero and negative values create a non-expiring key. The management API does not validate these ranges.
- An empty allowed-number list permits every number owned by the parent client.
- A non-empty list restricts the `from` number for single sends and batches.
- Number restrictions do **not** partition usage/history by key or number. Those endpoints expose the parent client's data.
- Batch list/detail/cancel operations are scoped to the parent client, not to the API key that created each job. A key with batch scope can affect other jobs for that client.

Use separate clients when you need a stronger credential/data boundary.

---

## 5. Send SMS and MMS

Use either endpoint; they share the same handler:

```text
POST /messages/send
POST /messages
```

### Generic request fields

| Field | Required | Behavior |
|-------|----------|----------|
| `to` | Yes | Destination address; empty values return `400`. Other malformed non-empty destinations are not synchronously rejected and can fail after a success response, so validate E.164 format in the application |
| `from` | Usually | May be omitted only when the client owns exactly one number |
| `text` | No | SMS text. In the current REST MMS-with-files path, accompanying text is discarded before routing, and Telnyx/Twilio carrier MMS payloads use an empty body; do not rely on MMS captions |
| `media` | No | Non-empty media input selects MMS processing |
| `client_id` | No | If non-zero, it must match the authenticated client |

A provided `from` must belong to the authenticated client after optional leading-`+` normalization. Otherwise the gateway returns `403 You do not own the 'from' number`. API-key sender restrictions are checked separately.

### Send an SMS with an API key

```bash
curl -X POST "${MSGGW_BASE_URL}/messages/send" \
  -H "Authorization: Bearer ${MSGGW_TENANT_KEY}" \
  -H "Content-Type: application/json" \
  -d '{
    "from": "+12025550100",
    "to": "+12025550199",
    "text": "Your example verification message"
  }'
```

Replace both numbers with approved test values. The sender must be assigned to your client; the reserved example numbers are not for live sending.

Generic and Telnyx-style success returns `202 Accepted`:

```json
{
  "status": "queued",
  "id": "example-message-uuid"
}
```

The actual `id` is a UUID used for the queued message. `202 queued` confirms asynchronous acceptance by the gateway. It does not confirm carrier acceptance, final delivery, or handset receipt.

Bicom success instead returns `200 OK`:

```json
{"status":"success","message":""}
```

### Media fields

Each generic `media` item supports:

| Field | Purpose |
|-------|---------|
| `url` | Remote media URL; the gateway fetches it with a 30-second timeout |
| `content` | Base64-encoded inline file content |
| `content_type` | MIME type, such as `image/jpeg` |
| `filename` | Filename used in downstream processing |

Provide either `url` or `content` for each item. Remote fetches must return HTTP `200`; invalid inline Base64 and failed remote fetches return `400`. Remote media must be retrievable by a bare gateway GET without custom request headers. Use inline Base64 or an appropriately authorized URL, such as a pre-signed URL, when the source is protected.

MMS example using a remote URL:

```bash
curl -X POST "${MSGGW_BASE_URL}/messages/send" \
  -H "Authorization: Bearer ${MSGGW_TENANT_KEY}" \
  -H "Content-Type: application/json" \
  -d '{
    "from": "+12025550100",
    "to": "+12025550199",
    "text": "Example MMS",
    "media": [
      {
        "url": "https://app.example.com/media/photo.jpg",
        "content_type": "image/jpeg",
        "filename": "photo.jpg"
      }
    ]
  }'
```

Replace the example media URL with a reachable, authorized test file. The current fetch path does not restrict destination hosts or cap the downloaded body before transcoding, so submit only trusted media URLs. Keep source files within the implemented 10 MiB per-file transcode input limit.

Current code encodes JPEG as JPEG. PNG, HEIC/HEIF, and other decoded images enter PNG processing, but oversized PNG output falls back to JPEG bytes while retaining `image/png` metadata and a `.png` filename. Audio is converted to MP3. The active video path produces 3GP with H.263 video and copied audio (`c:a=copy`); an AMR-NB branch exists in the helper but is not selected by the current caller. Oversize, format, and transcoding failures can occur **after** the REST call returns success; they are logged and the current error path enqueues a reverse error SMS rather than returning synchronous media-error JSON. Monitor gateway logs and receiver events rather than treating the initial response as transcoding success.

For carrier-facing and Bicom media links, the gateway stores media under a public UUID access token with seven-day expiry. Protect source media and treat generated `/media/{token}` links as bearer URLs.

### Bicom and Telnyx-style requests

Bicom uses flat `from`, `to`, `text`, and optional `media_urls`:

```json
{
  "from": "+12025550100",
  "to": "+12025550199",
  "text": "Example from Bicom",
  "media_urls": ["https://app.example.com/media/photo.jpg"]
}
```

Telnyx-style requests use nested fields:

```json
{
  "data": {
    "payload": {
      "from": {"phone_number": "+12025550100"},
      "to": [{"phone_number": "+12025550199"}],
      "text": "Example Telnyx-style message",
      "media": [
        {
          "url": "https://app.example.com/media/photo.jpg",
          "content_type": "image/jpeg"
        }
      ]
    }
  }
}
```

Only the first Telnyx-style `to` entry is used. See [Web Clients](web_clients.md) for the broader format overview.

---

## 6. Receive inbound webhooks

### Webhook selection

For a destination number owned by your client, the gateway selects:

1. The number's `webhook` value.
2. The client's `default_webhook` when the number value is blank.
3. No delivery when both are blank; the gateway logs the missing webhook.

Tags and groups do not select the endpoint.

### Authentication to your endpoint

The gateway authenticates with the **client username/password**, not a tenant API key:

| API format | Authorization header sent to your webhook |
|------------|-------------------------------------------|
| `generic` | `Basic base64(client_username:client_password)` |
| `bicom` | `Bearer base64(client_username:client_password)` |
| `telnyx` | `Basic base64(client_username:client_password)` |

Verify the exact expected value in your application and use HTTPS to protect it. A tenant API-key rotation does not change this webhook credential. A client password change does, so coordinate webhook verifier updates with password changes.

### Generic SMS payload

```json
{
  "id": "example-message-uuid",
  "from": "+12025550199",
  "to": "+12025550100",
  "text": "Example inbound message",
  "timestamp": "2026-01-06T12:00:00Z",
  "type": "sms",
  "tag": "support",
  "group": "acme-main"
}
```

`tag` and `group` appear only when non-empty on the matched destination number.

### Generic MMS payload

For Twilio/Telnyx inbound messages containing both text and media, the gateway emits an empty-text MMS event and separate SMS event(s) sharing the same log ID. Telnyx emits one SMS event; Twilio splits longer bodies into rune-aware 140-byte SMS events. A representative MMS event is:

```json
{
  "id": "example-message-uuid",
  "from": "+12025550199",
  "to": "+12025550100",
  "text": "",
  "timestamp": "2026-01-06T12:00:00Z",
  "type": "mms",
  "media": [
    {
      "filename": "photo.jpg",
      "content_type": "image/jpeg"
    }
  ]
}
```

Generic media entries contain `filename` and `content_type`. The `base64` member is included only when encoded media data is already populated; these carrier-inbound paths supply raw content, so `base64` is omitted. Do not implement receivers around one combined text-plus-Base64-MMS event.

### Bicom and Telnyx-style webhook differences

- Bicom payloads contain `from`, `to`, `text`, and, when MMS media storage succeeds, `media_urls`. They do not use the generic `id`, `timestamp`, `type`, `tag`, or `group` fields.
- Telnyx-style payloads contain `data.event_type=message.received` and `data.payload` with `id`, `from.phone_number`, a `to` array, `text`, `type`, and `received_at`.
- Current Telnyx-style webhook construction does not include media items.

### Response, timeout, and retries

Return a `2xx` response after durably accepting the event. After Go's default redirect handling, a final response status of `300` or higher is treated as failure. Network/request errors also enter the generic retry path.

A positive client `webhook_timeout_secs` overrides the global webhook timeout. Zero uses global configuration.

The current generic retry path performs up to three retries with a ten-second sleep. The client `webhook_retries` field and retry environment variables do not change that behavior. Design your handler to be idempotent and avoid performing slow downstream work before acknowledging receipt.

There is no portal test-webhook button or built-in webhook delivery-history interface. Use your own receiver logs plus gateway logs and message history.

---

## 7. Verify usage and history

### Usage

Call usage with client credentials or a key that has `usage` scope:

```bash
curl -H "Authorization: Bearer ${MSGGW_TENANT_KEY}" \
  "${MSGGW_BASE_URL}/messages/usage"
```

Expected top-level fields:

| Field | Meaning |
|-------|---------|
| `client` | Client username/type and SMS/MMS burst, daily, and monthly usage/limit/remaining values |
| `numbers` | Per-number daily outbound SMS/MMS usage and number limits, plus optional tag/group |
| `timezone` | Timezone used for daily/monthly period calculations |
| `reset_times` | Calculated informational values: `burst` is response time plus one minute despite rolling accounting, `daily` is current local midnight plus 24 hours (not always next local midnight across DST), and `monthly` uses `AddDate(0,1,0)` |
| `timestamp` | Response timestamp |

Client period `remaining` is `null` when no positive client limit applies. A zero client or effective limit means unlimited. In `numbers[]`, zero means no number-level override and therefore inheritance of the corresponding client limit, not necessarily unlimited. Per-number usage objects expose `current_usage` and `limit`, but no `remaining` member.

Create a `ClientSettings` row before relying on any quota enforcement, including number-only limits. With no client settings row, all limit checks return allowed.

Limit checks are invoked for outbound messages, but client-level usage and enforcement count both inbound and outbound records. Number-level enforcement also lacks a direction filter, although its source-number match limits which inbound rows can count. The `numbers[]` usage display separately counts outbound records only. Inbound traffic can therefore consume a client's nominally outbound quota even when `limit_both=false`. A non-zero number limit replaces the client limit for the same message type and period during enforcement; they are not independent caps.

### History

```bash
curl -H "Authorization: Bearer ${MSGGW_TENANT_KEY}" \
  "${MSGGW_BASE_URL}/messages/history?page=1&per_page=50&direction=outbound&type=sms"
```

Supported query parameters:

| Parameter | Behavior |
|-----------|----------|
| `page` | Defaults to `1`; values below 1 become 1 |
| `per_page` | Defaults to `50`; values below 1 become 50; maximum 200 |
| `from` | Compare the supplied value and that value stripped of one leading `+`; a no-plus query does not match a plus-prefixed stored record |
| `to` | Same matching behavior as `from`; otherwise matching is exact |
| `type` | Filter `sms` or `mms` |
| `direction` | Filter `inbound` or `outbound` |
| `since` | `YYYY-MM-DD` or RFC3339 lower bound; date-only values are midnight UTC |
| `until` | `YYYY-MM-DD` or RFC3339 upper bound; date-only input includes exactly the following midnight UTC because comparison is `<=` |

The response contains `messages`, `total_count`, `page`, and `per_page`. The same pagination values are also exposed as `X-Total-Count`, `X-Page`, and `X-Per-Page` headers. Results are ordered by received timestamp descending and restricted to the authenticated client. Invalid `since`/`until` values are silently ignored rather than rejected.

Within `messages[]`, `id` is the numeric database row ID, while `log_id` correlates a generic/Telnyx single send with its returned UUID. Address fields are named `from_number` and `to_number`. Also expect routing fields such as `carrier`, `internal`, `server_id`, `direction`, `from_client_type`, `to_client_type`, and `delivery_method`.

History contains routing metadata, not message text or media content. Records are created after successful handoff to the destination/carrier path, so a `202 queued` response alone does not guarantee that a history row already exists or that final delivery occurred.

---

## 8. Use batch messaging

Batch operations require `batch` scope when using a tenant API key. The API accepts JSON or multipart CSV submission, with at most 10,000 messages per job. **Batch submission supports SMS only**: there is no media input, and every batch item is routed as SMS.

After creating the job, the gateway starts a background worker and returns `202` with `id`, `status`, and `total_count`:

```bash
curl -X POST "${MSGGW_BASE_URL}/messages/batch" \
  -H "Authorization: Bearer ${MSGGW_TENANT_KEY}" \
  -H "Content-Type: application/json" \
  -d '{
    "from": "+12025550100",
    "text_template": "Hello {{name}}",
    "messages": [
      {"to": "+12025550199", "variables": {"name": "Example"}}
    ]
  }'
```

Use [Batch Sending](batch_sending.md) for CSV format, templates, throttling, status queries, and cancellation. Important current boundaries are:

- A batch item marked `sent` has been written to the router; that does not confirm carrier delivery.
- Batch workers are not resumed by a reconciliation process after a gateway restart.
- The optional batch-completion callback has no authentication or retry and uses a 15-second timeout.
- Cancelling an active batch does not reliably leave the job in `cancelled`: the worker finalizer can overwrite the status with `completed` or `failed` and can still fire the callback. Reconcile actual job/item state rather than treating the cancellation response as a durable terminal-state guarantee.
- Batch jobs and items are client-scoped, not isolated from other API keys belonging to the same client.

---

## 9. Verify the integration

Use a disposable environment or approved carrier test resources. Do not treat the examples' reserved phone numbers as live destinations.

### Credential and authorization checks

- [ ] A valid client credential or tenant key can call an endpoint permitted by its scopes.
- [ ] An invalid, revoked, or expired tenant key receives `401`.
- [ ] A key without `usage` receives `403` for usage/history.
- [ ] A key without `send` receives `403` for single-message sending.
- [ ] An unowned `from` receives `403`.
- [ ] A sender outside the key's allowed-number list receives `403`.
- [ ] Client-credential authentication matches the configured `auth_method`.

### Configuration checks

- [ ] The sender number and carrier exactly match the operator's **Numbers** records.
- [ ] The selected request format matches `api_format`.
- [ ] Your webhook expects the authentication scheme selected by `api_format`, not the REST `auth_method`.
- [ ] Number-specific and default webhook precedence matches your routing design.
- [ ] Your application never logs raw tenant keys or client passwords.

### Controlled message checks

- [ ] Generic/Telnyx-style submission returns `202` with `status=queued` and a UUID `id`; Bicom returns `200` with `status=success`.
- [ ] The destination/carrier path confirms what happened after asynchronous acceptance.
- [ ] `/messages/history` shows any expected post-handoff routing metadata.
- [ ] Your webhook receives the expected payload and returns `2xx` within the effective timeout.
- [ ] A forced webhook failure is safe against duplicate processing when the fixed retry path runs.
- [ ] MMS source media is reachable, authorized, within size limits, and retrievable by any required carrier-facing public URL; asynchronous transcode failure handling is monitored.
- [ ] For inbound text-plus-media, your receiver handles separate SMS event(s) and an MMS event with the same log ID and does not require Base64 media on those carrier-inbound events.
- [ ] Your application validates destination format before submission rather than relying on synchronous gateway validation or strict destination-number matching.

---

## 10. Maintenance and credential rotation

### Rotate a tenant API key

1. Ask the operator for a new key with the required scopes and sender restrictions.
2. Store the new raw key securely and deploy it.
3. Verify permitted calls and negative scope/sender checks.
4. Ask the operator to revoke the old key.
5. Verify the old key receives `401`.

Keys cannot be edited, reactivated, or recovered. Expired keys are rejected even if a management list still displays `active=true`.

### Change a client password

Coordinate both directions:

1. Update your REST Basic/Bearer credential stores.
2. Update webhook Authorization verification to expect the new password.
3. Have the operator change the client password.
4. Verify sending and inbound webhook delivery.

Existing SMPP sessions are not forcibly disconnected by this password workflow, but legacy clients do not use the REST API described here.

### Operational maintenance

- Monitor `/messages/usage` and your own delivery/queue telemetry.
- Treat in-memory queues, request-limit windows, and batch workers as process-local across restarts.
- Expect generated media links to expire after seven days.
- Do not use message history as a final carrier-delivery receipt store; it records routing metadata after successful handoff.

---

## 11. Troubleshooting

| Symptom or response | Cause | Action |
|---------------------|-------|--------|
| `401 Authentication required` | Missing/malformed Authorization header | Use Basic client credentials, Bearer Base64 client credentials, or a raw `gw_live_...` Bearer key |
| `401 Invalid credentials` | Unknown username or wrong client password | Verify the client username/password supplied by the operator |
| `401 Invalid or expired API key` | Wrong, revoked, or expired raw key | Verify the secret or issue a replacement |
| `401 Client requires basic authentication` | Bearer client credentials used while `auth_method=basic` | Use Basic, or have the operator deliberately change the client setting |
| `401 Client requires bearer authentication` | Basic used while `auth_method=bearer` | Send Bearer Base64 `username:password` |
| `403 Legacy clients must use SMPP protocol, not REST API` | Client type is `legacy` | Use SMPP/MM4 or a separate `web` client |
| `403 API key does not have '<scope>' scope` | Key lacks the required permission | Issue a new key with `send`, `usage`, or `batch` as needed |
| `403 You do not own the 'from' number` | Sender is not assigned to the authenticated client | Verify exact stored digits and client ownership |
| `403 API key is not authorized to send from this number` | Sender is outside the key's allowlist | Use an allowed sender or issue a key with corrected restrictions |
| `403 Authenticated client does not match specified client_id` | Generic `client_id` conflicts with authenticated identity | Omit `client_id` or set it to the authenticated client's ID |
| `400 'to' field is required` | Destination missing | Supply `to`; for Telnyx style include at least one `to` array entry |
| `400 'from' field is required when multiple numbers exist` | Sender omitted when the client does not own exactly one number | Supply an owned `from` |
| `400 Invalid base64 content in media` | Inline media is not valid Base64 | Encode the complete file correctly or use an authorized URL |
| `400 Failed to fetch media from URL` | URL did not return `200`, timed out, or could not be read | Verify reachability, response status, TLS, and the 30-second fetch window |
| `429` with `rate_limit` field | Per-key HTTP request limit exceeded | Reduce request rate or request a deliberately higher key limit |
| `429` with `limit_type`, `period`, and `current_usage` | Generic/Telnyx client/number message quota exceeded. Bicom instead returns only `status=error` and a human-readable `message` | Inspect `/messages/usage` and the effective number/client limit; parse the response shape for your API format |
| Send succeeded but no final delivery is visible | `202`/`200 success` is asynchronous acceptance only | Inspect carrier status, gateway logs, and post-handoff history; do not treat queueing as delivery |
| MMS returns success but media processing fails | Transcoding happens asynchronously after acceptance | Check gateway logs and reverse error-SMS events; oversize/format/transcode failures are not synchronous media-error JSON |
| Webhook is never called | Destination ownership/webhook selection is wrong, effective auto-reply suppresses delivery, or `email_only` suppresses the normal endpoint | Verify destination client and webhook precedence, then inspect auto-reply/email settings and substring number matching |
| Webhook receiver returns `401`/`403` | Expected auth scheme or password is wrong | Generic/Telnyx use Basic; Bicom uses Bearer Base64; both use the client password |
| Webhook receives duplicates | Generic retry after failure or timeout | Return `2xx` promptly and make processing idempotent |
| Changing `webhook_retries` has no effect | Setting is persisted but unused by current generic retry logic | Design for the implemented three-retry/ten-second path |
| Bicom webhook lacks generic `id` or `type` | Bicom uses a different payload schema | Parse `from`, `to`, `text`, and optional `media_urls` |
| Telnyx-style MMS webhook has no media array | Current payload builder does not include media | Use a format that exposes the required media behavior, after operator review |
| Batch job stops making progress after restart | Worker reconciliation is not implemented | Inspect job/items and follow an operator recovery procedure; do not assume automatic resume |
| Batch completion callback is missed | Callback has no retry or authentication and may fail externally; cancellation can also be overwritten by worker finalization | Poll batch status and reconcile actual job/item state from the API |

---

## 12. Security and current limitations

- Never give the admin master key to an integration. Use a least-privilege tenant API key.
- Number-restricted keys do not create separate read, history, usage, or batch-control tenants within a client.
- Webhook calls reuse the main client password, not the tenant key.
- Carrier callbacks at `/inbound/{carrier-uuid}` currently have no implemented signature, shared-secret, or source-IP verification. The UUID is a route identifier, not proof of carrier authenticity.
- Public media URLs use random UUID access tokens but no authentication and expire after seven days.
- Generic media and webhook destinations do not include SSRF destination controls; use trusted, operator-reviewed URLs.
- Queueing and batch statuses are not final carrier-delivery receipts.
- Retry counts, raw-segment inclusion, message-splitting controls, and inbound `limit_both` behavior must not be assumed from persisted settings alone; current runtime behavior is described above.

---

## 13. Related documentation

- [Admin Onboarding](admin_onboarding.md): operator provisioning, carrier callbacks, number assignment, and credential issuance.
- [Web Clients](web_clients.md): web-client format overview.
- [API Keys](api_keys.md): key creation and management.
- [Batch Sending](batch_sending.md): complete JSON/CSV batch workflow.
- [Usage Limits](usage_limits.md): limit model and periods.
- [Number Management](number_management.md): number-specific webhooks, auto-reply, and email.
- [API Reference](api_reference.md): endpoint reference.
- [Configuration](configuration.md): gateway environment settings.
