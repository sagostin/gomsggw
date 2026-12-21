# Admin Portal Review & Roadmap

_Status: proposal · Dec 2026_

## 1. Where the portal is today

The admin UI (`admin-ui/`, Vue 3 + Pinia + Tailwind, ~2.5k LOC) has three pages:

| Page | What it does | Gaps |
|---|---|---|
| **Dashboard** | 4 tiles (clients, carriers, SMPP sessions, MM4 sessions) + lists of fully / partially / not-connected legacy clients and web clients | Shows *connection state only*. No traffic volume, failures, queue depth, carrier health, or limits. No auto-refresh. The same row markup is copy-pasted 3× (`DashboardView.vue`). |
| **Clients / Client detail** | CRUD, password reset, tabs for Numbers, Settings, API Keys, Failover, Legacy Status | No per-client traffic, usage-vs-limit, or recent failures. Detail page calls `listClients()` and filters client-side (no `GET /clients/{id}`). Tab state isn't in the URL. |
| **Carriers** | List + create + reload | Create-only: no edit, credential rotation, delete, or "test credentials". The inbound webhook URL (`/inbound/{carrier}`) isn't shown for copy/paste. No per-carrier stats. |

What's missing overall: **admins can't see any messages.** `/messages/history` and `/messages/usage` exist, but only for client auth. Answering "did +1555… get the text?" means going to Loki/Grafana.

## 2. Backend blockers for troubleshooting

A better UI won't help much until these are fixed, because the data isn't recorded.

1. **Failures aren't persisted.** `MsgRecordChan` is only written on success paths in `router.go`. When `MsgQueueItem.Retry()` gives up after 3 attempts (`msg_queue.go:54`), the message is dropped. Every caller has an empty `if m.Retry(...) {}` block (`router.go:316, 404, 418, 467, 562, 663, 723, 801`), so the TODO about a failure channel was never built. No row, no reason, no count.
2. **No delivery status model.** `MsgRecordDBItem` has no `status`, `error`, `retry_count`, `failover_used`, or `updated_at`. Carrier delivery receipts (Telnyx/Twilio status callbacks) aren't tracked. The only DLR request is SMPP `MCDeliveryReceipt` (`sms_server.go:1042`).
3. **msg_records only has an index on `client_id`.** Searching by number, time range, or `log_id` will scan the table once there are many rows.
4. **Retry blocks the calling goroutine.** `Retry()` uses `time.Sleep(10 * time.Second)` before it re-queues. Retry counts and queue depth aren't visible anywhere except the Prometheus `message_retries` gauge.
5. **Single shared master key.** The browser keeps the master `API_KEY` in sessionStorage. There are no named admins and no audit trail of config changes. This has to be solved before any customer-facing portal.

## 3. Roadmap

### Phase 0: Data foundations (backend, unblocks everything else) ✅ done

- [x] **Message status lifecycle** on `msg_records`: `status` (`sent`, `delivered`, `failed`, `rejected`), `status_reason`, `retry_count`, `failover_client_id`, `carrier_msg_id`, `updated_at`. Existing rows default to `sent`.
- [x] **Record terminal failures.** Every give-up path in `router.go` now writes a `failed` row with the reason. Rejections (limits) write a `rejected` row. A message with no carrier configured, or whose carrier isn't loaded, is no longer silently dropped. The existing bounce-to-sender behaviour is unchanged.
- [x] **Carrier delivery reports:** Telnyx `message.finalized`, and Twilio status callbacks (requested when `SERVER_ADDRESS` is set), update the status by `carrier_msg_id`. SMPP DLR mapping isn't done yet.
- [x] **Indexes:** `(client_id, received_timestamp)`, `received_timestamp`, `from`, `to`, `log_id`, `carrier_msg_id`, `(status, received_timestamp)`.
- [x] **In-memory ops state** (`ops.go`): a ring buffer of the last 1000 events, per-carrier send/inbound health, and a count of messages waiting to retry. The channels are unbuffered, so queue depth isn't meaningful and was dropped.
- [x] **Session history:** a `session_events` table records SMPP/MM4 connect and disconnect.
- [x] **Admin endpoints:** `/admin/overview`, `/admin/health`, `/admin/messages`, `/admin/messages/{log_id}`, `/admin/numbers`, `/admin/events` (+ `/stream`), `/admin/sessions`, `GET /clients/{id}`, `GET /clients/{id}/usage`, `PUT`/`DELETE /carriers/{id}`. See [API reference](api_reference.md#admin-portal).
- [ ] Carrier "test credentials" endpoint. Deferred to Phase 3, because it needs carrier-specific API calls.

Fixed along the way:
- Usage queries used MySQL backticks, which Postgres rejects. As a result, **per-number limits were never enforced**, and per-number figures in `/messages/usage` and `/messages/history?from=` failed.
- Carrier create no longer continues after a validation error.
- Carrier create, update, delete and reload now rebuild outbound routes, so no restart is needed.

### Phase 1: Dashboard that answers "is everything OK?" in 5 seconds

- **Health strip** across the top: gateway, DB, SMTP, SMPP listener, MM4 listener, and each carrier as a green/amber/red pill with "last success X ago".
- **KPI row** with a window selector (1h / 24h / 7d): sent, received, failed, failure %, MMS transcoded, retries. Each has a sparkline and a delta vs the previous period.
- **Traffic chart** (stacked by SMS/MMS, in/out) and a **failures-by-reason** breakdown.
- **"Needs attention" list**, ranked:
  - legacy clients that were connected recently and dropped
  - carriers with a rising error rate
  - clients over 80% of their daily/monthly limit
  - failing webhooks
  - API keys expiring within 7 days
- **One connections table** replaces the three duplicated lists. It gets status filter chips (All / Connected / Partial / Offline / Web), sorting, and "connected since" / "last seen".
- **Auto-refresh** every 15–30s, with a "updated Ns ago" indicator and pause.

### Phase 2: Troubleshooting tools

- ✅ **Message explorer** (new top-level page): a filterable table. Clicking a row opens a detail drawer with:
  - the timeline: received → routed → attempt 1/2/3 → failover → delivered / failed
  - encoding and segments
  - MMS original vs transcoded size
  - the client and carrier involved
  - a **deep link to Loki/Grafana by `log_id`**
  - *(Done at `/ui/messages`. Filters live in the URL, so a view can be shared. Search takes a full phone number or a log ID; a log ID opens its message. The dashboard's failure reasons and failing clients, and a client's recent failures, link straight in. The timeline is the stored record plus any live events still in memory, so per-attempt steps only show for recent messages. Added a `reason` filter to `GET /admin/messages`.)*
- ✅ **Global search / ⌘K** in the header: paste a number, client name, or `log_id` and jump to it.
  - *(Done. ⌘K / Ctrl K or `/` opens it. Matches clients, numbers (3+ digits, tag or group) and pages; a full number or a log ID offers a jump to its messages. Searches the client list in the browser, so there's no new endpoint. The header now wraps on phones instead of overflowing.)*
- ✅ **Number diagnostics panel** ("why didn't this arrive?"). For a number it checks:
  - Is it assigned, and to whom?
  - Is it STOP-suppressed?
  - Has it hit a limit?
  - Is the owning client online?
  - What is the failover state?
  - What are its last 10 messages?
  - *(Done as the "Check a number" page (`/ui/check`), reached from global search, a Check button on each number and the message detail panel. Gives a verdict for messages to and from the number, then each check in the order the router applies it: assignment, auto-reply and email-only (both hold back inbound delivery), webhook or SMPP session plus failovers, MM4 address, carrier state, limits with usage bars, and recipients who replied STOP in the last 90 days. Also shows the last 10 messages and in-memory gateway events, which are the only trace of messages dropped for unassigned numbers.)*
- ✅ **Test tools:** send a test SMS/MMS from a chosen number, ping a web client's webhook and show the response code and latency, and test a carrier's credentials.
  - *(Done for SMS; MMS isn't included yet. A "Try it" panel on the Check a number page sends a real test text through the normal router (same limits, carrier and records) and follows it to its outcome, and pings the webhook the router would use with an empty GET, so nothing reaches the customer's system. "Test credentials" on each carrier calls a read-only endpoint (Telnyx balance and messaging profile, Twilio account status). OneVoicePlus has no read-only endpoint, so its check sends an empty request that can't be a valid message and reads the key's acceptance from the error. Every test is in the audit log.)*
- ✅ **Live event tail** (SSE) filterable by client, carrier, and level. Useful while on the phone with a customer.
  - *(Done as the Live page (`/ui/live`), also linked as "Watch live" from a client's Overview and the Check a number page. Filters: client, carrier, phone number, text or log ID, problems only, and event kinds. They're in the URL so a filtered view can be shared. Successful messages now appear too; before, only failures, retries and connections were events. They go only to open streams and aren't stored, so the 1000-event history still holds problems. Pause buffers new rows, and the feed reconnects with backoff, filling the gap from history.)*

### Phase 3: Management UX

- ✅ **Clients list:** add online status, messages in 24h, failures in 24h, and usage-vs-limit bars. Add a type filter and sortable columns. *(Done, plus a "Needs attention" filter, phone-number search, and a create flow that hands off credentials and goes straight to adding numbers.)*
- ✅ **Client detail:** a new default **Overview** tab with health, usage meters, a recent failures list, and a connection history timeline. Tab and filter state go in the URL so links can be shared. *(Done, plus a setup checklist, expiring API key warnings, unsaved-change protection in Settings, and delete moved to a type-to-confirm section.)*
- ✅ **Numbers:**
  - search/filter inside the table
  - bulk edit of carrier/tag/group (bulk auto-reply already exists)
  - **move a number to another client**
  - CSV export
  - *(Done, plus bulk move and delete, a per-number "Extras" column, and adding a number owned elsewhere links to its owner. Editing a number now also updates the gateway's number index, so the STOP setting takes effect without a restart.)*
- ✅ **Carriers:** edit and rotate credentials, delete with a "N numbers still use this carrier" guard, a copyable inbound webhook URL, and per-carrier volume and error rate.
  - *(Done, plus moving all of a carrier's numbers to another one, a per-provider add form that asks only for what that provider uses, and a hand-off showing the webhook URL to paste. Fixed: adding an unsupported type (the old form offered Bandwidth and Plivo) saved the row before failing, which broke carrier loading for every carrier on the next reload.)*
- **Batch jobs view** (`BatchJob` already exists): progress, errors, and the client.
- **Reload buttons:** say what they do and show the last reload time.
- **Shared components** to cut duplication and prepare for the customer portal: `StatCard`, `StatusPill`, `DataTable` (sort/filter/paginate), `EmptyState`, `DetailDrawer`, `TimeRangePicker`, `Sparkline`.
- **Privacy:** honour `log_privacy` in the explorer by masking numbers the same way `PartiallyRedactMessage` masks bodies.

### Phase 4: Auth & audit (prerequisite for the customer portal)

- Named admin accounts with short-lived session tokens. The master key stays as a bootstrap/break-glass credential only.
- Roles: `admin`, `support` (read-only, plus test tools), and later `customer`.
- ✅ An **audit log** of every config mutation (who, what, before/after), visible in the UI per client and globally.
  - *(Done early, without named admin accounts. The recorder sits in the admin auth middleware, so every change through the admin API is logged, including failed attempts and routes added later. "Who" is the name typed on the connect screen, sent as the Basic auth username: it's self-declared, not proof of identity, until per-person accounts exist. Secrets in request bodies are redacted. Edits record only the fields that changed, with old and new values. Shown at `/ui/activity` and as "Recent changes" on each client's Overview.)*

## 4. Customer-facing portal (later)

Most of the groundwork already exists. `clientAuthMiddleware`, API-key scopes, `/messages/history`, `/messages/usage`, and batch sending are all tenant-scoped today.

Suggested shape:

- The same Vue app with a separate `/portal` route tree and layout, sharing the Phase 3 components. Admins get "view as customer" for free.
- First release:
  - usage vs limits
  - message history with status, from the Phase 0 data
  - numbers list with self-service auto-reply and email delivery
  - API key self-service
  - webhook config with a "send test"
  - batch sends with progress
- Decisions to make now so this stays cheap:
  - Keep new endpoints tenant-scopable: admin endpoints accept `client_id`, and customer endpoints derive it from auth.
  - Build presentational components that take data as props instead of fetching it themselves.
  - Use one status vocabulary everywhere.

## 5. Suggested first milestone

1. Phase 0: status lifecycle, failure records, indexes, `/admin/messages`, `/admin/overview`, `GET /clients/{id}`.
2. Phase 2: message explorer with Loki deep links.
3. Phase 1: KPI row, health strip, and the unified connections table.

This gives the biggest troubleshooting gain for the effort, and everything after it builds on the same data.

## 6. Open questions

- How long should msg_records be kept, and should old rows be rolled up into daily aggregates for charts?
- Should charts come from the app DB, or should the UI query Prometheus? The app DB is simpler, with no extra dependency and tenant-safe for the portal.
- What is the Grafana/Loki base URL format for deep links? It should be configurable via env.
- Should failed outbound messages trigger a bounce-back to the sender, as the `Retry()` TODO intends, or only be recorded?
