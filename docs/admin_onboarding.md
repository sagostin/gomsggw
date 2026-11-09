# How to Provision and Manage Clients in the Admin Portal

This guide explains how an operator provisions a customer, assigns numbers, issues credentials, and verifies the setup in GOMSGGW.

> **Source verification:** statically reviewed against commit `050eecc2968d96d4e6003de82472e22676f8fb38` on 2026-11-09. It describes current implemented behavior, including portal limitations. No live carrier delivery was tested.

---

## 1. Understand the provisioning model

In GOMSGGW, a **Client** is the tenant boundary. To onboard a new tenant, create a client; do not look for a separate Tenant, Organization, User, or Membership screen.

A client owns:

- Its username and password.
- Its settings and usage limits.
- Its assigned numbers and number-specific settings.
- Its tenant API keys.
- Its legacy failover relationships.

There are no individual administrator accounts, role-based permissions, tenant administrator logins, invitations, MFA challenges, or organization memberships in the current application. Every portal operator uses the same gateway-wide admin master key and can manage every client.

### Choose the client type

| Client type | Choose it when | Customer connection | Machine credential |
|-------------|----------------|---------------------|--------------------|
| `web` | An application, integration platform, or modern PBX will use HTTP | REST API for outbound messages; webhook for inbound messages | Client username/password or tenant API keys |
| `legacy` | Existing PBX equipment will use SMPP for SMS and MM4 for MMS | SMPP/MM4 sessions | Client username/password for SMPP; source IP/hostname identification for MM4 |

A legacy client is rejected from the REST messaging API even if an API key is created for it. New SMPP binds reject `web` clients. The MM4 server has no equivalent client-type check: a `web` client with a matching configured address can be identified and hold MM4 sessions, so do not use client type as an MM4 access restriction.

### Know what tags and groups do

Number **Tag** and **Group** values are free-form metadata. They can be included in generic webhook payloads and usage responses. They do **not** create tenant isolation, apply shared configuration, select routes, or provide group quotas.

Use separate clients for separate credential/routing boundaries. Use a number-specific webhook when a particular number must deliver to a different endpoint.

### Credentials and responsibilities

| Credential | Owner | Purpose | Important boundary |
|------------|-------|---------|--------------------|
| Admin master `API_KEY` | Gateway operator | Authenticates every management API and portal action | Global administrative access; never give it to a customer application |
| Client username/password | One client | Authenticates client Basic/Bearer REST calls, SMPP binds, and outbound client webhooks | Reusable across that client's integrations; not a one-way password hash because the gateway must reuse it |
| Tenant API key | One application belonging to a web client | Authenticates REST messaging, usage/history, and batch calls according to scopes | Raw key is shown once and stored as a SHA-256 hash |
| Carrier credentials | Gateway operator | Authenticates outbound carrier API calls and, for Twilio, carrier media downloads | Global carrier configuration, not customer-owned |

### How the pieces fit together

```text
Operator                    GOMSGGW                       External system
   |                           |                                  |
   |-- admin master key ------>|                                  |
   |-- create client/numbers -->|                                  |
   |                           |-- carrier API ------------------->| Carrier
   |                           |<-- inbound carrier callback ------|
   |                           |                                  |
   |                           |-- webhook ------------------------>| Web client app
   |                           |<-- REST send ----------------------|
   |                           |                                  |
   |                           |<-- SMPP/MM4 ---------------------->| Legacy PBX
   |                           |-- SMPP/MM4 ----------------------->|
```

Adding a number in the portal creates a **local assignment** only. It does not buy, port, inventory, synchronize, or release a DID at the carrier.

---

## 2. Prerequisites

Complete the infrastructure setup in [Deployment](deployment.md) and the required environment setup in [Configuration](configuration.md) before provisioning customers.

| Requirement | Why it is needed |
|-------------|------------------|
| Running gateway and PostgreSQL | Stores and serves all provisioning records |
| Non-empty `ENCRYPTION_KEY` | Required at gateway startup for credential encryption |
| Non-empty admin `API_KEY` | Required for every management request; an empty value makes admin requests fail |
| Admin portal URL | Browser access to the Vue admin application |
| Carrier account and credentials | Required for carrier-side delivery |
| Carrier-side provisioned sender numbers | The gateway does not purchase or port numbers |
| Public gateway base URL | Required for carrier callbacks and public MMS media URLs |
| `SERVER_ADDRESS` reachable by carriers | Used to construct public `/media/{token}` URLs for MMS |
| Customer webhook or PBX | Required for end-to-end delivery verification |
| Optional SMTP configuration | Required only for per-number email delivery |

For direct-binary MMS installations, install the transcoding dependencies described in [Transcoding](transcoding.md). The supplied Docker image includes FFmpeg.

### URLs used in this guide

The examples use these environment variables:

```bash
export MSGGW_BASE_URL="https://gateway.example.com"
export MSGGW_API_KEY="replace-with-the-admin-master-key"
```

Replace the values for your environment. Common local layouts are:

| Deployment | Gateway API | Admin portal |
|------------|-------------|--------------|
| Root Docker Compose, from the host | `http://localhost` because host port `80` maps to container port `3000` | `http://localhost:8080/ui/` |
| Direct binary using the default listen address | `http://localhost:3000` | Depends on how the portal is hosted |
| Another container on the Compose network | `http://gomsggw:3000` | `http://admin-ui/ui/` where applicable |

The bundled admin-panel proxy forwards management paths such as `/clients`, `/carriers`, `/numbers`, and `/stats`. It does **not** proxy `/messages`; customer REST integrations must target the gateway API.

The reserved domains, IP addresses, and phone numbers in this guide are examples. Do not use them for live sends.

---

## 3. Connect to the admin portal

1. Open the portal, normally at `/ui/` on its host.
2. On **GOMSGGW Admin**, review **Gateway API URL**:
   - Leave it blank when using the bundled same-origin nginx proxy.
   - Otherwise enter the gateway API origin, such as `https://gateway.example.com`, without a trailing path.
3. Enter the admin master key in **Admin master key**.
4. Optional: use **Show** to inspect the value, then **Hide** it again.
5. Click **Connect**.

The portal trims the URL and trailing slashes, stores the URL and key in `sessionStorage`, and calls `GET /stats` to test the connection. Successful validation opens **Dashboard**, or the originally requested protected page.

The key is cleared when the browser tab closes. **Disconnect** only removes the local browser state and returns to the connect screen; it does not call a server logout endpoint. There is no server-issued portal session or session-expiry timer.

Common connection results:

| Message or behavior | Cause and action |
|---------------------|------------------|
| `Admin master key is required.` | Enter a non-whitespace key |
| `Unauthorized — check the admin master key` | The key is wrong, or the request did not reach the intended gateway |
| `Network error — is the gateway reachable?` | Check the URL, DNS, TLS, portal proxy, and network path |
| `Request failed (500)` while connecting | Commonly caused by an empty gateway `API_KEY`; configure a non-empty key and restart |

After a later `401`, the portal does not automatically disconnect. Verify the key, then use **Disconnect** and reconnect if necessary.

---

## 4. Add a carrier

A carrier must exist before one of its names can be assigned to a number. Perform carrier-side account, credential, DID, and callback work separately from the local portal record.

### Supported carrier configuration

| Backend type | Local `Name` to use | Credential mapping | Portal support |
|--------------|---------------------|--------------------|----------------|
| `twilio` | `twilio` | **Account SID** as username; **Auth Token** as password | Yes |
| `telnyx` | `telnyx` | Password is the Telnyx API key used as the outbound Bearer token; a non-empty username is still required by the management API | Portal form has misleading labels; direct API is recommended |
| `onevoiceplus` | `onevoiceplus` | Password is the `X-TELUS-SDF-Developer-Key`; a non-empty username is still required | Direct admin API only |

Use the exact local name shown above. Outbound route registration uses each handler's fixed type name (`twilio`, `telnyx`, or `onevoiceplus`), while number assignment looks up the configured carrier name. A custom name such as `telnyx_prod` can therefore fail outbound route resolution even after restart.

> [!WARNING]
> Do not select `bandwidth` or `plivo`. The portal offers them, but the backend has no handlers for those types. Avoid experimental submissions: the current carrier-create path can write a database row before rejecting an unknown type.

The portal fields **SMS size limit (bytes)** and **MMS size limit (bytes)** are submitted but have no corresponding backend carrier fields. Do not rely on them to persist or enforce carrier limits.

### Option A: add Twilio in the portal

1. Open **Carriers**.
2. Click **Add carrier**.
3. Enter:
   - **Name**: `twilio`
   - **Type**: `twilio`
   - **Account SID**: the Twilio Account SID
   - **Auth Token**: the Twilio Auth Token
4. Leave the ineffective size-limit fields at their defaults or ignore them.
5. Click **Create carrier**.
6. Confirm the `twilio` row appears in the carrier table.

The management API checks for non-empty name, type, username, and password, but currently does not stop processing after a validation error. For a supported carrier type, blank credentials can therefore still create a database row and register the carrier even while an error is reported. Always provide all four fields. After an accidental blank-field submission, inspect for and repair any unintended row through the controlled out-of-band carrier-repair procedure. Create/list responses do not expose usable credentials or the callback UUID: they emit `username`, `password`, and `uuid` as empty strings, while `profile_id` is always omitted from current create/list responses, including when supplied during creation.

### Option B: add Telnyx or OneVoicePlus through the admin API

Use direct API creation when you need Telnyx `profile_id`, OneVoicePlus, or credential labels that match the backend.

Telnyx example:

```bash
curl -X POST "${MSGGW_BASE_URL}/carriers" \
  -u "apikey:${MSGGW_API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "telnyx",
    "type": "telnyx",
    "username": "telnyx-account",
    "password": "replace-with-telnyx-api-key",
    "profile_id": "replace-with-telnyx-messaging-profile-id"
  }'
```

OneVoicePlus example:

```bash
curl -X POST "${MSGGW_BASE_URL}/carriers" \
  -u "apikey:${MSGGW_API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "onevoiceplus",
    "type": "onevoiceplus",
    "username": "onevoiceplus-account",
    "password": "replace-with-onevoiceplus-developer-key"
  }'
```

The non-empty `username` values above satisfy a current management-API requirement; the Telnyx and OneVoicePlus outbound handlers use the password for authentication. Replace every placeholder before submitting. Expected success is `201 Created` with non-empty `id`, `name`, and `type`, plus `username`, `password`, and `uuid` emitted as empty strings. `profile_id` is always omitted from current create/list responses, including when supplied during creation.

### Restart for outbound carrier routing

After adding a carrier, restart the gateway before expecting outbound SMS, MMS, or auto-reply routing to use it:

```bash
docker compose restart gomsggw
```

Use the equivalent service-manager command for a non-Docker deployment.

Startup populates the outbound router's carrier route list. **Reload carriers** rebuilds carrier lookup maps but does not rebuild that route list, so reload alone is not sufficient for a newly added carrier. Restarting interrupts live protocol sessions and in-memory work; schedule it accordingly.

### Configure the carrier inbound callback

The public callback path is:

```text
POST ${MSGGW_BASE_URL}/inbound/{carrier-uuid}
```

`{carrier-uuid}` is a generated database identifier, not the carrier name or type. Current create/list responses emit it as an empty string, and the portal's **UUID** column therefore displays `—`.

Until that API limitation is fixed, an operator with read-only database access can retrieve the value:

```sql
SELECT uuid FROM carriers WHERE name = 'telnyx';
```

Change the carrier name as needed. Then configure the carrier's inbound message callback as an HTTPS URL such as:

```text
https://gateway.example.com/inbound/REPLACE_WITH_CARRIER_UUID
```

Do not invent a UUID or copy the carrier's `id`. The callback route is public and currently performs no Twilio signature, Telnyx signature, shared-secret, or source-IP verification. Use appropriate external network/proxy controls where your carrier and deployment support them.

### Carrier lifecycle limitations

There is no carrier edit, credential rotation, deletion, deactivation, or connection-test operation in the current portal or management API. Do not treat **Reload carriers** as an outbound credential-rotation procedure. Plan any out-of-band carrier repair as a separate database/change-control runbook with a gateway restart and verified backup.

---

## 5. Create a client

The following example creates a web client named `acme_app`. For a legacy client, choose `legacy` and also provide the PBX IP address or hostname.

1. Open **Clients**.
2. Click **Create client**.
3. Complete the form:

| Field | Purpose | Example |
|-------|---------|---------|
| **Username** | Unique client identity used for authentication and routing | `acme_app` |
| **Password** | Client credential; blank submission generates a 24-character password | Leave blank to use the one-time copy panel |
| **Display name** | Human-friendly customer label | `Acme Corp` |
| **Type** | Selects REST/webhook versus SMPP/MM4 behavior | `web (REST API/Webhooks)` |
| **Address (IP or hostname)** | Required for legacy clients; used by MM4 identification/delivery | Web: blank; legacy: `192.0.2.10` |

4. Click **Create client**.
5. If you left the password blank, use **Copy** in the generated-password panel and store it in your secret manager before clicking **Done**.
6. Confirm the success toast and the new row in **Clients**.

Leaving the password blank at submission is the reliable way to get the post-create one-time copy panel. Clicking **Generate** first only fills the visible password input; copy that value yourself before submitting because successful creation then closes the modal without the special result panel.

The backend requires a non-empty username and password. A legacy client also requires an address. The portal does not enforce password strength beyond its generator, so supply a strong secret if entering your own.

> [!NOTE]
> A legacy address is **not** a current SMPP source-IP ACL. The SMPP bind handler checks credentials and client type but does not compare the source IP to this field. Restrict SMPP network access with a firewall or security group. MM4 does use the address for source-IP identification and delivery.

The client becomes available in memory immediately; no client reload is required after ordinary portal creation.

### Direct creation when timezone is required

The portal does not expose `timezone` or `log_privacy`. Direct `POST /clients` accepts both at creation time. The client timezone controls daily and monthly quota boundaries; the model default is `UTC`.

```bash
curl -X POST "${MSGGW_BASE_URL}/clients" \
  -u "apikey:${MSGGW_API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{
    "username": "acme_app",
    "password": "replace-with-a-strong-client-password",
    "name": "Acme Corp",
    "type": "web",
    "timezone": "America/Vancouver"
  }'
```

There is no supported core-client PATCH field for changing timezone later. `POST /clients` also returns `timezone:""` even when a timezone was supplied, so verify the persisted value with `GET /clients` rather than using the create response as confirmation. Do not rely on `log_privacy` as an effective redaction control in the current runtime.

### Edit a client or change its password

1. Open **Clients** and select the client row.
2. Use **Edit client** to change **Display name**, **Type**, or **Address**, then click **Save**.
3. Use **Change password** to set a new client password, then click **Update password**.
4. If you left **New password** blank, copy the generated value before clicking **Done**.
5. Update every customer system that uses the old password, including webhook verification and SMPP configuration.

Username is not editable. Changing type changes the allowed integration model; plan customer reconfiguration rather than treating it as a transparent migration. Existing protocol sessions are not forcibly disconnected by a password change.

---

## 6. Configure client settings

Open **Clients → `<username>` → Settings**, adjust the values, and click **Save settings**.

### API and authentication

| Field | Portal default | What it does |
|-------|----------------|--------------|
| **API format** | `generic` | Selects REST request parsing and outbound webhook format: `generic`, `bicom (PBXware)`, or `telnyx` |
| **Auth method** | `basic` | Selects whether client-credential REST calls use Basic or Bearer Base64 credentials; tenant API keys bypass this method check |

For Bicom Bearer client authentication, set both **API format** to `bicom (PBXware)` and **Auth method** to `bearer`.

Outbound webhook authentication follows the API format, not this REST client-auth setting: generic and Telnyx-style webhooks use Basic client credentials; Bicom webhooks use Bearer Base64 client credentials.

### Webhooks and current setting limitations

| Field | Portal default | Current behavior |
|-------|----------------|------------------|
| **Default webhook URL** | Blank | Used for inbound delivery when the destination number has no number-specific webhook |
| **Retries** | `3` | Stored, but not consulted by current generic retry logic |
| **Timeout (seconds)** | `10` | Positive values override the global webhook timeout; zero falls back to global configuration |
| **Include raw segments in webhook payload** | Off | Stored, but not consumed by current webhook payload construction |
| **Disable message splitting (web→web only)** | Off | Stored, but no current runtime consumer was found |

After Go's default redirect handling, a failed webhook request or final response status of `300` or higher enters the generic router retry path. That path currently retries up to three times with a ten-second sleep; the **Retries** field and retry environment variables do not tune it. There is no portal test-webhook button or delivery-history screen.

Settings-load failures are silently replaced by defaults or embedded settings in the portal. After a network error, do not assume the displayed values are confirmed server state. Reload the page and verify with `GET /clients/{id}/settings` before saving again.

### Usage limits

The six **Usage limits (0 = unlimited)** fields apply at client level:

- SMS burst, daily, and monthly.
- MMS burst, daily, and monthly.

Burst is a rolling one-minute window. Daily and monthly periods use the client timezone. A non-zero number-level limit replaces the client limit for the same message type and period; the two are not independent caps.

The **Apply limits to inbound too** option is persisted, but current enforcement call sites check outbound traffic only. Do not rely on it to enable an inbound enforcement call.

Checks being outbound-only does **not** mean accounting is outbound-only. Client-level usage and enforcement queries have no direction filter, so recorded inbound traffic can consume a client-level limit during a later outbound check even when `limit_both=false`. Client totals in `/messages/usage` have the same behavior; the per-number usage display separately counts outbound records only. Create a client settings row before relying on any quota enforcement, including number-only limits.

See [Usage Limits](usage_limits.md) for the detailed model and [Direct Integration](direct_integration.md#7-verify-usage-and-history) for verification.

---

## 7. Assign numbers to the client

Complete carrier setup and the required gateway restart first.

1. Open **Clients → `<username>` → Numbers**.
2. Click **Add numbers**.
3. Select the **Carrier** whose local name matches the number's outbound route.
4. Optional: enter a **Tag** and **Group** to apply to every number in this batch.
5. Enter numbers separated by commas or newlines.
6. Review the valid/invalid count and any displayed 10-digit-prefix or over-length rewrites. Punctuation-only normalization is not included in the rewrite list; inspect the normalized values in the submission results and final **Numbers** rows.
7. Click **Add `<N>` number(s)**.
8. Review each row's `added`, `skipped`, or `failed` result.
9. Confirm the new rows and carrier assignments in **Numbers (N)**.

Example input using reserved fictional NANP numbers:

```text
+12025550100
+12025550101
```

### Portal normalization and partial success

The portal parser:

- Removes non-digit characters.
- Accepts entries containing 10 through 15 digits before normalization.
- Prefixes `1` to a 10-digit entry.
- Keeps an 11-digit entry unchanged.
- Keeps only the **last 11 digits** of an entry longer than 11 digits.
- Marks entries outside the 10–15 digit range invalid.
- Submits valid entries sequentially even when other entries are invalid.

Numbers already present are skipped. Other backend failures are shown per number, so a bulk operation can be partially successful. Review every result instead of assuming the batch was atomic.

> [!WARNING]
> Although the field says `E.164 OK`, the portal is NANP-oriented and truncates normalized values longer than 11 digits. Use the direct admin API when you must preserve such a number, and inspect the stored result. The direct API strips non-digits but does not perform full E.164 length validation.

Direct API example:

```bash
curl -X POST "${MSGGW_BASE_URL}/clients/1/numbers" \
  -u "apikey:${MSGGW_API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{
    "number": "+12025550100",
    "carrier": "telnyx",
    "tag": "support",
    "group": "acme-main"
  }'
```

Replace client ID `1` with the actual client ID. Expected success is `201 Created` with `id`, `client_id`, `number`, and `carrier`. Submitted `tag`, `group`, or `webhook` values are not echoed as confirmation; their response fields contain zero values. Verify persisted metadata with `GET /clients/{id}/numbers`. Numbers are globally unique across all clients, not only within the selected client.

### Edit a number

1. In the number row, click **Edit**.
2. Change **Carrier**, **Tag**, **Group**, or **Number-specific webhook URL**.
3. Click **Save**.
4. Confirm the updated row and test the affected route.

The phone number and owning client are not editable. A number-specific webhook takes precedence over the client default webhook. Carrier changes through this update route are not validated against the registered carrier list, so verify the selected value carefully.

The Auto-reply and Email pills in the number table show stored flags, not proof of effective runtime delivery. Open the corresponding modal to inspect effective status.

### Delete or move a number

**Delete** removes the local number assignment after confirmation. It does not release the DID at the carrier. There is no deactivate/reactivate state.

There is no atomic move-to-another-client operation. Delete-and-re-add is non-atomic and does not preserve the number ID or its related assignments as one operation. Before attempting it, export the configuration, revoke or recreate affected API-key restrictions, coordinate routing downtime, and verify the result. Number deletion does not clean up API-key scope join rows automatically.

---

## 8. Issue and rotate tenant API keys

Use tenant API keys for external applications instead of sharing the admin master key or the main client password. Only web clients can use the REST messaging APIs.

1. Add the client's numbers first.
2. Open **Clients → `<username>` → API Keys**.
3. Click **Create API key**.
4. Complete the form:

| Field | Purpose | Current behavior |
|-------|---------|------------------|
| **Key name** | Human label for the integration | Blank becomes `API Key` |
| **Scopes** | Permission set: `send`, `batch`, `usage` | All are selected by default; at least one is required by the portal |
| **Rate limit (req/min, 0 = client limit)** | Optional per-key HTTP request limit | Positive values apply a process-local one-minute limiter; zero disables the per-key HTTP limiter, while client message quotas still apply |
| **Expires in days (0 = never)** | Optional expiry | Zero or a negative value means no expiry |
| **Restrict to numbers** | Optional sender allowlist | No selection permits every number owned by this client |

5. Click **Create key**.
6. Copy the displayed raw `gw_live_...` key immediately and store it securely.
7. Click **Done**.
8. Verify the prefix, scopes, number count, expiry, and `active` status in the table.

The raw key cannot be recovered later. Only its SHA-256 hash is stored. An expired key is rejected during authentication even if the table still shows its stored status as `active`.

Number restrictions apply to the `from` number for single sends and batches. They are not a general read/operation partition: usage and history cover the whole client, and a key with batch scope can list or control other batch jobs belonging to that same client.

### Rotate a key

There is no edit, reactivate, regenerate, or guided rotate operation.

1. Create a new key with the required scopes and number restrictions.
2. Store the new raw key and deploy it to the application.
3. Verify the application with the new key.
4. In the old key's row, click **Revoke** and confirm.
5. Confirm the old key shows `revoked` and can no longer authenticate.

Revocation is immediate and cannot be undone through the portal. The revoked record remains visible; it is not a hard delete. If a raw key is lost, create a replacement rather than trying to recover it.

For endpoint and scope details, see [API Keys](api_keys.md) and [Direct Integration](direct_integration.md).

---

## 9. Configure optional delivery features

### Legacy SMPP failover

The **Failover** tab is visible for every client, but implemented failover resolution is for legacy SMPP delivery. It is not webhook or MM4 failover.

1. Create at least one other legacy client and connect its SMPP session.
2. Open the primary client and select **Failover**.
3. Click **Add failover**.
4. Select **Fallback client (legacy clients only)**.
5. Set **Priority (lower = tried first)** and click **Add failover**.
6. Verify **Enabled** and **Online** in the table.

Priority edits save when the inline input changes. Clicking the `enabled` or `disabled` pill takes effect immediately without confirmation. **Remove** asks for confirmation. To change the fallback client itself, remove and recreate the relationship.

**Online** means the fallback has an active SMPP session. It does not report MM4, webhook, or general application health. Failover changes automatically reload clients and numbers; no manual reload is required.

### Per-number auto-reply

Prerequisites outside the portal:

1. Set `AUTO_REPLY_ENABLED=true`.
2. Optionally set `AUTO_REPLY_DEFAULT_MESSAGE` as the fallback body.
3. Restart/recreate the gateway so it rereads the environment.

Then:

1. Open **Clients → `<username>` → Numbers**.
2. Click **Auto-reply** in the number row.
3. Review **Master switch (env)**, **Effective enabled**, **Suppressed by STOP**, and any environment fallback.
4. Select **Enable auto-reply for this number**.
5. Enter a custom **Reply message**, or leave it blank to use the environment fallback.
6. Set **Cooldown (seconds, 0 = none)**. Despite that label, the current runtime and resolved-status endpoint treat zero or a negative value as the 60-second default, not as no cooldown. The portal default is 60; use a positive value to choose a different interval.
7. Click **Save auto-reply**.
8. Reopen the modal and confirm **Effective enabled** is `yes`.

When auto-reply is effective and STOP suppression is not set, normal endpoint delivery is suppressed. This suppression still applies when cooldown prevents a reply or when the carrier send fails, unless the same-number loop guard applies. **Effective enabled** is a configuration gate, not proof that a particular inbound produced a reply. With `ignore_stop_cmd_sending=true`, auto-reply and its own endpoint-delivery suppression are skipped. Normal endpoint delivery then proceeds unless independently suppressed by an effective `email_only` configuration. MMS inbound uses an SMS reply. Cooldown state is process-local and resets on restart.

Use **Bulk auto-reply (N)** to apply the same values sequentially to selected numbers. Review per-number results because bulk application is not atomic. See [Number Management](number_management.md#per-number-auto-reply) for detailed behavior.

### Per-number email delivery

Prerequisites outside the portal:

1. Set `EMAIL_DELIVERY_ENABLED=true`.
2. Configure at least `SMTP_HOST` and `SMTP_FROM`, plus the port, credentials, and TLS mode required by your SMTP service.
3. Restart/recreate the gateway.

Then:

1. Open **Clients → `<username>` → Numbers**.
2. Click **Email** in the number row.
3. Review **Master switch (env)**, **SMTP configured (env)**, and **Effective enabled**.
4. Select **Enable email delivery for this number**.
5. Enter comma-separated **Recipients**.
6. Choose:
   - **Email + normal endpoint** (`both`) to preserve webhook/SMPP/MM4 delivery.
   - **Email only** (`email_only`) to suppress normal endpoint delivery.
7. Click **Save email delivery**.
8. Reopen the modal and confirm **Effective enabled** is `yes`.

Email sending is asynchronous and has no retry or portal test-email button. Email processing runs before auto-reply suppression. See [Number Management](number_management.md#per-number-email-delivery).

### Direct API-only number controls

The portal does not expose per-number SMS/MMS limits or `ignore_stop_cmd_sending`.

Find the number ID:

```bash
curl -u "apikey:${MSGGW_API_KEY}" \
  "${MSGGW_BASE_URL}/clients/1/numbers"
```

Set number limits with the actual ID:

```bash
curl -X PUT "${MSGGW_BASE_URL}/numbers/42/settings" \
  -u "apikey:${MSGGW_API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{
    "sms_burst_limit": 10,
    "sms_daily_limit": 500,
    "sms_monthly_limit": 5000,
    "mms_burst_limit": 2,
    "mms_daily_limit": 50,
    "mms_monthly_limit": 500,
    "limit_both": false
  }'
```

A zero number limit inherits the corresponding client limit. Create client settings before relying on number-only limits: the current limit check returns early when no client settings row exists. Use non-negative values; this endpoint does not validate ranges. The persisted `limit_both` flag does not currently enable inbound enforcement.

To change STOP suppression, include `ignore_stop_cmd_sending` in `PUT /clients/{client_id}/numbers/{number_id}`. The same endpoint also accepts number-level auto-reply and email fields, but the dedicated settings routes provide clearer resolved-status verification.

---

## 10. Verify the setup

The portal verifies configuration and live legacy sessions, but it has no test-SMS, test-MMS, test-webhook, test-email, or failover-drill action.

### Configuration checklist

- [ ] `GET /health` returns `200` without authentication.
- [ ] Portal **Connect** succeeds with the intended admin key.
- [ ] **Carriers** contains only supported carriers with exact route-compatible names.
- [ ] The gateway was restarted after carrier creation.
- [ ] The carrier has the correct `/inbound/{carrier-uuid}` callback configured externally.
- [ ] **Clients** shows the correct username, type, display name, and number count.
- [ ] **Settings** shows the intended API format, auth method, webhook, timeout, and limits after a fresh load.
- [ ] **Numbers** shows the exact normalized digits and carrier for every assignment.
- [ ] The carrier account shows that each DID is provisioned externally.
- [ ] Web-client raw API keys are stored in a secret manager and have least-privilege scopes.
- [ ] Optional auto-reply/email modals report **Effective enabled: yes**, not merely a stored `on` pill.

Useful admin reads:

```bash
curl -u "apikey:${MSGGW_API_KEY}" "${MSGGW_BASE_URL}/clients"
curl -u "apikey:${MSGGW_API_KEY}" "${MSGGW_BASE_URL}/clients/1/numbers"
curl -u "apikey:${MSGGW_API_KEY}" "${MSGGW_BASE_URL}/clients/1/settings"
curl -u "apikey:${MSGGW_API_KEY}" "${MSGGW_BASE_URL}/carriers"
```

There is no `GET /clients/{id}` endpoint. Use `GET /clients` and select the client, or use the nested resources above.

### Web client verification

1. Call `GET /messages/usage` with a key that has `usage` scope; expect `200` and the correct client username.
2. Confirm a key without that scope receives `403`.
3. Confirm an unowned or disallowed `from` number receives `403` when sending.
4. Send a controlled message only with an approved carrier sandbox/test number. Generic success is `202` with `{"status":"queued","id":"..."}`.
5. Inspect carrier-side status and message history. `202 queued` is not proof of carrier acceptance or handset delivery.
6. Send an approved inbound test and verify the customer webhook receives the expected format and credentials, then returns `2xx`.

Follow [Direct Integration](direct_integration.md) for exact requests and webhook behavior.

### Legacy verification

1. Configure the PBX with SMPP host, port `2775` by default, username, password, and transceiver bind as required by the PBX.
2. Set the gateway MM4 listener explicitly with `MM4_LISTEN`; the supplied `sample.env` and Compose layout use port `2566`, but the backend does not default an unset `MM4_LISTEN` to 2566. For gateway-to-PBX MM4 delivery, the gateway always dials the client's configured **Address** on TCP port `25`; this destination port is separate from `MM4_LISTEN` and is not configurable per client. Configure the PBX listener and firewall accordingly.
3. Open **Clients → `<username>` → Legacy Status** and click **Refresh**.
4. Verify the SMPP and MM4 cards separately.
5. Open **Dashboard → Refresh** and check whether the client appears under **Connected clients**, **Partially connected**, or **Not connected**.
6. Run controlled inbound and outbound message tests from the PBX/carrier environment.

The dashboard does not poll automatically. **Connected clients** means both protocols are present for a legacy client; **Web clients** only confirms that web-type records exist, not that their applications are healthy.

---

## 11. Maintenance and lifecycle

### Reload versus restart

| Change | Required action |
|--------|-----------------|
| Ordinary client, number, settings, API-key, or failover portal change | No general restart; verify the saved state |
| Out-of-band client/number database change | **Dashboard → Reload clients + carriers**, or `POST /clients/reload` and `POST /carriers/reload` as appropriate |
| New carrier for outbound routing | Restart the gateway |
| Carrier handler/credential replacement | Restart after the controlled out-of-band change; reload alone does not rebuild outbound routes |
| Auto-reply master/default or SMTP environment change | Restart/recreate the gateway to reread environment values |
| Media cleanup | Automatic at startup and every 15 minutes; stored media expires after seven days |

In-memory queues, auto-reply cooldowns, API-key request windows, and in-flight batch workers are process-local. Restart can interrupt or strand active work. Persistent batch jobs are not automatically resumed by a worker reconciliation process.

### Passwords and credentials

- Change a client password through **Change password**, then update all customer systems.
- Rotate tenant API keys with create-new → deploy → verify → revoke-old.
- Never use the admin master key in a customer application.
- Admin master-key and carrier-credential rotation require a separate controlled deployment/database runbook; there is no portal rotation workflow.
- Client and carrier passwords are reversibly encrypted for runtime reuse, not stored as one-way password hashes. Protect the encryption key and database backups accordingly.

### Backup and repair

Follow [Backup & Restore](backup.md) before destructive changes or out-of-band repair. There is no carrier DID reconciliation, orphaned-record reconciler, or automated queue recovery workflow.

### Offboarding

There is no client or number deactivate/reactivate operation.

1. Stop customer traffic and carrier callbacks through controlled external changes.
2. Revoke active tenant API keys.
3. Disable relevant auto-reply, email delivery, and failover relationships.
4. Export required configuration/history and take a verified backup.
5. Remove number assignments only after coordinating carrier-side DID handling.
6. Delete the client only as the final destructive step.

Client deletion is non-transactional and does not explicitly clean up every related API-key, failover, batch, message-history, or media record. Do not describe it as complete erasure. Review remaining records under your retention and privacy procedures.

---

## 12. Troubleshooting

| Symptom | Likely cause | Action |
|---------|--------------|--------|
| Portal says `Unauthorized — check the admin master key` | Wrong master key or wrong gateway | Reconnect with the correct `API_KEY`; check the configured gateway URL |
| Portal says `Network error — is the gateway reachable?` | Bad URL, proxy gap, DNS/TLS/network failure | Verify the gateway origin and bundled proxy; use the gateway API URL for direct cross-origin access |
| Admin API returns `500 Internal Server Error` before provisioning | Gateway `API_KEY` is unset | Configure a non-empty admin key and restart |
| Client create returns `Username and Password are required` | Blank username, or blank password submitted directly to the API | Supply both; the portal generates a password only when its own blank-password workflow is used |
| Legacy client create requires an address | Missing required legacy address | Enter the PBX IP/hostname; this is required even though it is not an SMPP ACL |
| SMPP bind works from an unexpected IP | No SMPP source-IP ACL is implemented | Enforce source restrictions at the firewall/security group |
| Carrier create reports an error or blank-field validation problem | The current handler continues after validation and can still persist supported carriers | Always provide all fields; inspect for and repair an unintended row through the controlled carrier-repair procedure |
| `unknown carrier type` | Unsupported type such as `bandwidth` or `plivo` | Use only `twilio`, `telnyx`, or `onevoiceplus`; inspect for a partially inserted row before retrying |
| Carrier UUID column shows `—` | Create/list responses emit `uuid:""` | Retrieve the stored UUID through read-only database access; do not use the numeric carrier ID |
| Number add reports an unknown carrier | Carrier missing or local name mismatch | Create/reload the carrier and use its exact configured name |
| New carrier cannot send outbound | Outbound route list was built before creation, or a custom name does not match the handler name | Use name = type and restart the gateway |
| Bulk number add partially succeeds | Entries are submitted sequentially | Review each `added`/`skipped`/`failed` row and retry only failed entries after correction |
| International number was shortened | Portal keeps only the last 11 digits for longer input | Use direct API creation and verify stored digits |
| Number edit accepts an invalid carrier | Update route does not validate carrier existence | Correct the assignment and test routing |
| Settings appear to revert or show defaults | Settings load failed silently | Reload and verify with `GET /clients/{id}/settings` before saving |
| Webhook is not called | Neither number webhook nor client default is configured, or destination routing is wrong | Verify the number's owning client and webhook precedence, then inspect gateway logs |
| Webhook returns success but is retried | After redirects, the final response status was `300` or higher, or the request failed | Return a `2xx` response within the effective timeout; current generic retries are fixed, not configured by the Retries field |
| API key is rejected | Wrong raw key, revoked key, or expired key | Create a replacement; raw keys cannot be recovered and expired keys may still display `active` |
| API key gets `403` for an endpoint | Missing `send`, `batch`, or `usage` scope | Issue a new key with the required scope; scopes cannot be edited in place |
| API key cannot use an assigned sender | Number is outside its allowlist | Create a key with the correct number restrictions, or no restrictions for all client numbers |
| Legacy client gets `Legacy clients must use SMPP protocol, not REST API` | REST access attempted by a legacy client | Use SMPP/MM4 or provision a separate web client |
| `429 rate_limit_exceeded` | Per-key request limit or client/number message quota reached | Check the response's limit fields and `/messages/usage`; distinguish HTTP request limiting from message quotas |
| Auto-reply pill is `on` but no reply is sent | Master off, no effective message, STOP suppression, or carrier route failure | Open the modal and check effective status; verify environment and carrier restart |
| Email pill is `on` but no email arrives | Master off, SMTP incomplete, invalid recipients, or external SMTP failure | Check effective status and logs; email has no retry or test button |
| Failover remains offline | Fallback has no active SMPP session | Connect the fallback PBX; Failover Online does not measure MM4 or webhooks |
| Dashboard data looks stale | No automatic polling | Click **Refresh**; use **Reload clients + carriers** only for configuration reloads, not as a live-session refresh substitute |

---

## 13. Related documentation

- [Direct Integration](direct_integration.md): customer REST and webhook setup after provisioning.
- [Web Clients](web_clients.md): web payload and format reference.
- [Legacy Clients](legacy_clients.md): SMPP/MM4 integration details.
- [API Keys](api_keys.md): credential format, scopes, and lifecycle.
- [Number Management](number_management.md): number metadata, limits, auto-reply, and email.
- [Usage Limits](usage_limits.md): quota periods and limit resolution.
- [Batch Sending](batch_sending.md): asynchronous bulk messaging.
- [API Reference](api_reference.md): endpoint reference.
- [Configuration](configuration.md) and [Deployment](deployment.md): infrastructure prerequisites.
- [Backup & Restore](backup.md): backup and recovery procedures.
