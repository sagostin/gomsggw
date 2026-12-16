# GOMSGGW Manager CLI

Interactive CLI tool for managing carriers, clients, and phone numbers.

> [!TIP]
> There is also a browser-based admin panel in [`admin-ui/`](../admin-ui/README.md) for core carrier, client, number, API-key, failover, and session administration. The CLI additionally exposes batch-job inspection; the portal additionally exposes email-delivery configuration. See [Admin Onboarding](../docs/admin_onboarding.md) for the canonical provisioning workflow and current carrier limitations.

## Backup & Restore Scripts

This directory also contains the backup tooling, which is independent of the
Python CLI below:

| Script | Purpose |
|--------|---------|
| [`backup.sh`](backup.sh) | Dump PostgreSQL + `.env` into a verified, atomically published run directory |
| [`restore.sh`](restore.sh) | List, verify, and restore a run (with an `ENCRYPTION_KEY` mismatch guard) |

Backups are local-only by default; FTP offsite upload is opt-in. See
[Backup & Restore](../docs/backup.md) for configuration, cron/systemd
scheduling, borg integration, and the recovery runbook.

## Setup

```bash
cd scripts
pip install -r requirements.txt
```

(The `requirements.txt` file contains only `requests`; you can also just run `pip install requests`.)

## Configuration

```bash
export MSGGW_BASE_URL="http://your-gateway:3000"
export MSGGW_API_KEY="your-admin-api-key"
```

## Usage

```bash
python main.py
```

## Menu

```
📡 Carriers:
  1) List carriers
  2) Add carrier

📋 Clients:
  3) List clients
  4) Show client details
  5) Create client
  6) Update client settings
  7) Change client password

📞 Numbers:
  8) List client numbers
  9) Add numbers to client
  j) Show auto-reply for a number
  k) Configure auto-reply for a number

🔑 API Keys:
  a) List API keys for client
  b) Create API key for client
  c) Revoke API key

📦 Batch Jobs:
  d) List batch jobs for client
  e) Show batch job detail

🔄 Failover:
  f) List failovers for client
  g) Add failover client
  h) Remove failover
  i) SMPP session status

⚙️ Admin:
  r) Reload all (clients + carriers)
  q) Quick flow: create client → add numbers → reload
  0) Exit
```

## Examples

### Add Telnyx Carrier

The CLI labels do not match the current backend credential mapping. Prefer the direct API procedure in [Admin Onboarding](../docs/admin_onboarding.md#option-b-add-telnyx-or-onevoiceplus-through-the-admin-api), then restart the gateway. If using this CLI flow, provide a non-empty account label for **API Key** and the actual Telnyx API key for **API Secret** despite its optional label:

```
> 2
Carrier Name: telnyx
Carrier Type: 1 (telnyx)
API Key: telnyx-account
API Secret (optional): replace-with-telnyx-api-key
```

### Create Zultys Client (Legacy)

```
> 5
Username: zultys_mx
Password: [auto-generated]
Display Name: Zultys MX PBX
Client Type: 1 (legacy)
Address (IP or hostname, REQUIRED for legacy): 192.0.2.10
```

### Create Bicom Client (Web)

```
> 5
Username: bicom_pbx
Client Type: 2 (web)

In the admin portal, open **Clients → `bicom_pbx` → Settings** and set both **API format** to `bicom (PBXware)` and **Auth method** to `bearer`. The CLI can set the API format and webhook but currently has no `auth_method` prompt.
```

### Add Numbers

```
> 9
Client: zultys_mx
Carrier: telnyx
Numbers: 12505551234, 12505551235
```

## Number Formatting

- Input: `+1-250-555-1234`, `250-555-1234`, `12505551234`
- Output: `12505551234` (11 digits)
