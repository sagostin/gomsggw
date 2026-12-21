# Configuration Reference

Complete reference for all GOMSGGW configuration options.

## Environment Variables

All configuration is done through environment variables. Create a `.env` file in the project root or set them in your deployment environment.

---

## Required Variables

These variables **must** be set for the gateway to start.

### ENCRYPTION_KEY

**Required**: Yes  
**Type**: String (32 bytes recommended)

Encryption key used for encrypting sensitive data at rest (credentials stored in database).

```bash
ENCRYPTION_KEY=your-32-byte-encryption-key-here
```

> [!CAUTION]
> If you lose this key, you will not be able to decrypt existing credentials. Back it up securely.

---

## Database Configuration

### POSTGRES_HOST

**Default**: `localhost`

PostgreSQL server hostname.

```bash
POSTGRES_HOST=postgres.example.com
```

### POSTGRES_PORT

**Default**: `5432`

PostgreSQL server port.

```bash
POSTGRES_PORT=5432
```

### POSTGRES_USER

**Required**: Yes; no code default
**`sample.env` value**: `smsgw`

Database username.

```bash
POSTGRES_USER=smsgw
```

### POSTGRES_PASSWORD

**Required**: Yes

Database password.

```bash
POSTGRES_PASSWORD=secure_database_password
```

### POSTGRES_DB

**Required**: Yes; no code default
**`sample.env` value**: `smsgw`

Database name.

```bash
POSTGRES_DB=smsgw
```

### POSTGRES_SSLMODE

**Default**: `disable`

PostgreSQL SSL mode. Options: `disable`, `require`, `verify-ca`, `verify-full`.

```bash
POSTGRES_SSLMODE=require
```

### POSTGRES_TIMEZONE

**Default**: `America/Vancouver`

IANA timezone applied to the GORM DSN. Used so that `TIMESTAMPTZ` columns and the limit-period calculations line up with the gateway's intended local time. Set this to match `TZ` on the host if you change the OS timezone.

```bash
POSTGRES_TIMEZONE=America/Vancouver
```

---

## Web Server

### WEB_LISTEN

**Default**: `0.0.0.0:3000`

Address and port for the HTTP API server.

```bash
WEB_LISTEN=0.0.0.0:3000
```

### API_KEY

**Required for administration**: Yes

API key for admin endpoint authentication. The gateway can start without it, but authenticated management requests then return `500 Internal Server Error`.

```bash
API_KEY=your-admin-api-key
```

### CORS_ALLOWED_ORIGINS

**Default**: `*`

Origins allowed to call the API from a browser (e.g. the `admin-ui` control panel). The default `*` lets any browser origin attempt requests — access is still gated by `API_KEY`. Set a comma-separated allowlist to restrict, or `off` to disable CORS headers entirely (breaks browser clients on other origins).

```bash
CORS_ALLOWED_ORIGINS=https://admin.example.com
```

### TRUSTED_PROXIES

**Default**: `10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7`

Comma-separated list of CIDR ranges whose `X-Forwarded-For` headers are trusted for resolving the client IP of incoming requests. Override this if you front the gateway with a proxy on a non-private network.

```bash
TRUSTED_PROXIES=10.0.0.0/8,172.16.0.0/12,192.168.0.0/16
```

---

## Server Identity

### SERVER_ID

**Default**: (empty)

Identifier embedded in log lines and message records (`server_id` column) so multi-instance deployments can attribute traffic to a specific node. If left blank the field is recorded as an empty string.

```bash
SERVER_ID=gateway-east-1
```

### SERVER_ADDRESS

**Default**: (empty)

Public base URL of the gateway. It's used for:
- absolute `/media/{token}` URLs sent to carriers for outbound MMS. If unset, carriers receive relative URLs and media delivery fails.
- the Twilio `StatusCallback` URL (`{SERVER_ADDRESS}/inbound/{carrier uuid}`), so Twilio reports `delivered`/`failed` per message. If unset, no callback is requested and Twilio messages stay `sent`.
- the absolute `inbound_url` shown for each carrier in `GET /carriers`.

Telnyx delivery reports (`message.finalized`) arrive through the messaging profile's webhook, which already points at the carrier's inbound URL.

```bash
SERVER_ADDRESS=https://sms.example.com
```

---

## SMPP Server

### SMPP_LISTEN

**Default**: `0.0.0.0:2775`

Address and port for the SMPP server.

```bash
SMPP_LISTEN=0.0.0.0:2775
```

### SMPP_TLS_ENABLED

**Default**: `false`  
**Status**: ⚠️ Not yet implemented — the Go code does not currently read this variable. The SMPP server listens in plaintext on `SMPP_LISTEN` only. Documented here for forward compatibility.

Enable TLS for SMPP connections.

```bash
SMPP_TLS_ENABLED=true
```

### SMPP_TLS_CERT

**Required if TLS enabled**  
**Status**: ⚠️ Not yet implemented (see `SMPP_TLS_ENABLED`).

Path to TLS certificate file.

```bash
SMPP_TLS_CERT=/etc/ssl/certs/smpp.crt
```

### SMPP_TLS_KEY

**Required if TLS enabled**  
**Status**: ⚠️ Not yet implemented (see `SMPP_TLS_ENABLED`).

Path to TLS private key file.

```bash
SMPP_TLS_KEY=/etc/ssl/private/smpp.key
```

---

## MM4 Server (MMS)

### MM4_LISTEN

**Supplied `sample.env`/Compose value**: `0.0.0.0:2566`
**Required in practice**: set explicitly; the MM4 server has no 2566 fallback in code

Address and port for the MM4 (SMTP) server.

```bash
MM4_LISTEN=0.0.0.0:2566
```

### MM4_DOMAIN

**Default**: System hostname  
**Status**: ⚠️ Not yet implemented — the Go code does not currently read this variable. The MM4 server uses `MM4_ORIGINATOR_SYSTEM` and `MM4_MSG_ID_HOST` (see [Deployment](deployment.md)) for its SMTP greetings and message IDs.

Domain name for MM4 SMTP greetings.

```bash
MM4_DOMAIN=mms.example.com
```

---

## Prometheus Metrics

### PROMETHEUS_LISTEN

**Default**: `0.0.0.0:2550`

Address and port for Prometheus metrics endpoint.

```bash
PROMETHEUS_LISTEN=0.0.0.0:2550
```

### PROMETHEUS_PATH

**Default**: `/metrics`

URL path for metrics endpoint.

```bash
PROMETHEUS_PATH=/metrics
```

---

## Logging

### LOG_LEVEL

**Default**: `info`

Minimum log level. Options: `debug`, `info`, `warn`, `error`.

```bash
LOG_LEVEL=debug
```

### LOG_FORMAT

**Default**: `json`  
**Status**: ⚠️ Not yet implemented — the Go code only reads `LOG_LEVEL` (debug/info/warn/error) and emits structured logrus output. Format switching is not wired up.

Log output format. Options: `json`, `text`.

```bash
LOG_FORMAT=json
```

### LOKI_ENABLED

**Default in `sample.env`**: `true`
**Runtime behavior**: disabled unless explicitly enabled

Enable Loki log shipping. The sample file enables it, so set it to `false` when no Loki service is configured.

```bash
LOKI_ENABLED=true
```

### LOKI_URL

**Required if Loki enabled**

Loki push endpoint URL.

```bash
LOKI_URL=http://loki:3100/loki/api/v1/push
```

### LOKI_JOB

**Default**: `gomsggw`

Loki `job` label attached to every pushed log stream. Use a distinct value per gateway instance when shipping to a shared Loki to make multi-instance filtering easier.

```bash
LOKI_JOB=gomsggw
```

### LOKI_USERNAME / LOKI_PASSWORD

**Default**: (empty)

Optional Basic Auth credentials for Loki. Most local Loki installations leave these unset.

```bash
LOKI_USERNAME=
LOKI_PASSWORD=
```

### LOG_SEARCH_URL_TEMPLATE

**Default**: (empty)

The link template for "view logs" in the admin portal. Every `{log_id}` is replaced with the message's log ID, and the result is returned as `log_link` by `GET /admin/messages/{log_id}`. Point it at Grafana Explore (Loki) or any log search that accepts the ID in the URL. Leave it unset to hide the link.

```bash
LOG_SEARCH_URL_TEMPLATE=https://grafana.example.com/explore?left=%7B%22queries%22:%5B%7B%22expr%22:%22%7Bjob%3D%5C%22gomsggw%5C%22%7D%20%7C%3D%20%5C%22{log_id}%5C%22%22%7D%5D%7D
```

---

## Proxy / Debug

### HAPROXY_PROXY_PROTOCOL

**Default**: `false`

When `true`, the SMPP and MM4 servers honour the HAProxy PROXY protocol on their listening sockets. Enable this if you front the gateway with HAProxy and want the real client IP in logs and MM4 session tracking. The current SMPP bind handler does not enforce `Client.Address` as a source-IP ACL.

```bash
HAPROXY_PROXY_PROTOCOL=true
```

### DEBUG

**Default**: `false`

When `true`, the gateway starts a Go `net/http/pprof` server on `PPROF_LISTEN` for runtime profiling. Should be left off in production unless you are actively capturing profiles.

```bash
DEBUG=false
```

### PPROF_LISTEN

**Default**: `0.0.0.0:42666`

Listen address for the pprof HTTP server (only used when `DEBUG=true`).

```bash
PPROF_LISTEN=0.0.0.0:42666
```

---

## MMS Transcoding

### MMS_MAX_SIZE

**Default**: `614400` (600 KB)  
**Status**: ⚠️ Not yet implemented — the transcoder currently uses hard-coded targets and the `u2takey/ffmpeg-go` Go bindings, which shell out via PATH. This variable is documented for forward compatibility and will become the configurable size cap once the transcoder is refactored to read it.

Target maximum size for MMS content in bytes.

```bash
MMS_MAX_SIZE=614400
```

### MMS_IMAGE_QUALITY

**Default**: `85`  
**Status**: ⚠️ Not yet implemented (see `MMS_MAX_SIZE`).

Initial JPEG quality for image transcoding (1-100).

```bash
MMS_IMAGE_QUALITY=85
```

### MMS_MIN_IMAGE_QUALITY

**Default**: `50`  
**Status**: ⚠️ Not yet implemented (see `MMS_MAX_SIZE`).

Minimum JPEG quality before giving up on size reduction.

```bash
MMS_MIN_IMAGE_QUALITY=50
```

### FFMPEG_PATH

**Default**: `/usr/bin/ffmpeg`  
**Status**: ⚠️ Not yet implemented — the Go code uses the `u2takey/ffmpeg-go` library, which resolves `ffmpeg` from `$PATH`. The Dockerfile installs the Alpine `ffmpeg` package, so a custom path is not currently configurable.

Path to FFmpeg binary for video/audio transcoding.

```bash
FFMPEG_PATH=/usr/local/bin/ffmpeg
```

### TRANSCODER_WORKERS

**Default**: `4`  
**Status**: ⚠️ Not yet implemented — the transcoder runs synchronously in the message-processing path today. Worker pooling is on the roadmap.

Number of concurrent transcoding workers.

```bash
TRANSCODER_WORKERS=8
```

---

## Media Storage

Media files (MMS content) are stored in PostgreSQL using the `MediaFile` table, **not** on the filesystem. Files are automatically cleaned up after 7 days.

### TRANSCODE_TEMP_PATH

**Default**: `./transcode`

Temporary directory for MMS media transcoding operations.

```bash
TRANSCODE_TEMP_PATH=/tmp/gomsggw/transcode
```

> [!NOTE]
> The media retention period is currently hardcoded at 7 days in `media_storage.go`.

---

## Rate Limiting

### DEFAULT_SMS_PERIOD

**Default**: `daily`  
**Status**: ⚠️ Not yet implemented — period is currently set per-client via `ClientSettings`; there is no global default applied at startup.

Default period for SMS limit counting. Options: `hourly`, `daily`, `monthly`.

```bash
DEFAULT_SMS_PERIOD=daily
```

---

## Global Retry Configuration

The generic router currently retries a failed delivery up to three times with a ten-second sleep. Only the timeout settings below affect their documented runtime paths. The retry-count, retry-delay, MM4-timeout, and sender-notification variables are loaded into configuration but are not consumed by the generic router retry logic.

### WEBHOOK_RETRIES

**Default**: `3`
**Status**: ⚠️ Loaded but not used to configure generic webhook retries.

```bash
WEBHOOK_RETRIES=3
```

### WEBHOOK_TIMEOUT_SECS

**Default**: `10`

Webhook request timeout in seconds. A positive per-client `webhook_timeout_secs` overrides this value.

```bash
WEBHOOK_TIMEOUT_SECS=10
```

### WEBHOOK_RETRY_DELAY_SECS

**Default**: `5`
**Status**: ⚠️ Loaded but not used; generic retry sleep is currently ten seconds.

```bash
WEBHOOK_RETRY_DELAY_SECS=5
```

### SMPP_RETRIES

**Default**: `3`
**Status**: ⚠️ Loaded but not used to configure generic router retries.

```bash
SMPP_RETRIES=3
```

### SMPP_TIMEOUT_SECS

**Default**: `30`

SMPP keepalive timeout in seconds.

```bash
SMPP_TIMEOUT_SECS=30
```

### MM4_RETRIES

**Default**: `3`
**Status**: ⚠️ Loaded but not used to configure generic router retries.

```bash
MM4_RETRIES=3
```

### MM4_TIMEOUT_SECS

**Default**: `60`
**Status**: ⚠️ Loaded but not consumed by the current runtime.

```bash
MM4_TIMEOUT_SECS=60
```

### NOTIFY_SENDER_ON_FAILURE

**Default**: `true`
**Status**: ⚠️ Loaded but not consumed by the current generic failure-notification path.

```bash
NOTIFY_SENDER_ON_FAILURE=true
```

---

## Auto-Reply

Per-number automatic reply for inbound messages. When enabled on a number, an
inbound to that number (from a carrier OR from another client) gets an automatic
reply back to the original sender and the inbound itself is suppressed from
normal client delivery.

### AUTO_REPLY_ENABLED

**Default**: `false`  
**Values**: `true` | `false`

Global master switch for the auto-reply feature. When `false`, the feature is
fully off regardless of per-number settings. When `true`, individual numbers
opt in via `NumberSettings.auto_reply_enabled` (see [Data Models](data_models.md)
or `PUT /numbers/{id}/auto-reply`).

```bash
AUTO_REPLY_ENABLED=true
```

### AUTO_REPLY_DEFAULT_MESSAGE

**Default**: `""` (empty — feature is effectively disabled per-number if no
per-number message is set)

Fallback reply body used when a number has `auto_reply_enabled=true` but no
`auto_reply_message` of its own.

```bash
AUTO_REPLY_DEFAULT_MESSAGE=This number does not accept text messages. Please call us instead.
```

See [Number Management](number_management.md) for the end-to-end "we don't
accept texts" setup walkthrough.

---

## Carrier Settings

### TELNYX_API_BASE

**Default**: `https://api.telnyx.com/v2`  
**Status**: ⚠️ Not yet implemented — the base URL is hard-coded in `carrier_telnyx.go`. This variable is documented for forward compatibility.

Base URL for Telnyx API.

```bash
TELNYX_API_BASE=https://api.telnyx.com/v2
```

### TWILIO_API_BASE

**Default**: `https://api.twilio.com/2010-04-01`  
**Status**: ⚠️ Not yet implemented — the base URL is hard-coded in `carrier_twilio.go`. This variable is documented for forward compatibility.

Base URL for Twilio API.

```bash
TWILIO_API_BASE=https://api.twilio.com/2010-04-01
```

---

## Backup Settings

Used only by `scripts/backup.sh` and `scripts/restore.sh` — the gateway binary
never reads these. See [Backup & Restore](backup.md) for procedures,
scheduling, and recovery.

Backups are **local-only by default**; FTP offsite upload is opt-in.

### BACKUP_LOCAL_DIR

**Default**: `<repo>/backups` (resolved relative to the scripts, not the working directory)

Root directory for backups. Each run is staged in `<dir>/tmp/<TIMESTAMP>/` and
published atomically into `<dir>/completed/<TIMESTAMP>/`. Point borg at
`completed/`, never at `tmp/`, and do not set this to a borg repository path.

The default lives inside the application directory so a fresh checkout works
with no setup, and is already excluded by `.gitignore` and `.dockerignore`.

**Must be an absolute path** if set — relative paths are rejected, because
cron runs with a different working directory and would otherwise write backups
somewhere unexpected.

```bash
# unset (default): <repo>/backups
BACKUP_LOCAL_DIR=/var/backups/gomsggw
```

### BACKUP_RETENTION_DAYS

**Default**: `7`

Delete completed runs older than N days. Must be a non-negative integer.
`0` disables pruning entirely — use it when `borg prune` owns retention.

```bash
BACKUP_RETENTION_DAYS=7
```

### BACKUP_TMP_RETENTION_HOURS

**Default**: `24`

Delete staging directories older than N hours, cleaning up after crashed runs.
Set to `0` to disable.

```bash
BACKUP_TMP_RETENTION_HOURS=24
```

### BACKUP_ENCRYPT_ENABLED

**Default**: `false`

Encrypt the `.env` copy inside each run with AES-256-CBC. The database dump is
never encrypted by the script. Leave this off when borg encrypts the
repository.

```bash
BACKUP_ENCRYPT_ENABLED=false
```

### BACKUP_ENCRYPT_KEY

**Required**: only when `BACKUP_ENCRYPT_ENABLED=true`

Passphrase for the encrypted `.env` copy. The script fails fast if encryption
is enabled without a key. Losing this key makes encrypted `.env` backups
unrecoverable.

```bash
BACKUP_ENCRYPT_KEY=your-32-character-key
```

### BACKUP_FTP_ENABLED

**Default**: `false`

Upload each published run to an FTP server. Upload failures are non-fatal — the
local run stays intact and the script exits `3`. Prefer borg, FTPS, or SFTP:
plain FTP sends credentials and backup contents in cleartext.

```bash
BACKUP_FTP_ENABLED=false
```

### BACKUP_FTP_HOST / BACKUP_FTP_PORT / BACKUP_FTP_USER / BACKUP_FTP_PASSWORD / BACKUP_FTP_DIR

**Defaults**: host/user/password empty, port `21`, dir `/gomsggw`

FTP connection details, required only when `BACKUP_FTP_ENABLED=true`. The
script refuses to start if upload is enabled without a host and user.

```bash
BACKUP_FTP_HOST=ftp.example.com
BACKUP_FTP_PORT=21
BACKUP_FTP_USER=backup_user
BACKUP_FTP_PASSWORD=secure_password
BACKUP_FTP_DIR=/gomsggw
```

### BACKUP_FTP_DEBUG

**Default**: `false`

Enable protocol-level FTP logging. Can expose credentials in the log — use
only while diagnosing a connection problem.

```bash
BACKUP_FTP_DEBUG=false
```

### BACKUP_PG_MODE

**Default**: `auto`

How the scripts reach `pg_dump`/`psql`:

| Value | Behaviour |
|-------|-----------|
| `auto` | Uses `BACKUP_PG_CONTAINER` if set; else a running container named `$POSTGRES_HOST`, `postgres`, or `gomsggw-db`; else a local `pg_dump` |
| `docker` | Requires `BACKUP_PG_CONTAINER` |
| `local` | Requires a `pg_dump`/`psql` binary on `PATH` |

```bash
BACKUP_PG_MODE=auto
```

### BACKUP_PG_CONTAINER

**Default**: unset

Container name for `docker` mode, or to pin the container in `auto` mode.

```bash
BACKUP_PG_CONTAINER=gomsggw-db
```

### BACKUP_PG_CONTAINER_PORT

**Default**: `5432`

Port **inside** the container — not the host-mapped port from
`docker-compose.yml`.

```bash
BACKUP_PG_CONTAINER_PORT=5432
```

---

## Sample Configuration

Complete `.env` example:

```bash
# Database
POSTGRES_HOST=postgres
POSTGRES_PORT=5432
POSTGRES_USER=gomsggw
POSTGRES_PASSWORD=super_secure_password_123
POSTGRES_DB=gomsggw
POSTGRES_SSLMODE=disable
POSTGRES_TIMEZONE=America/Vancouver

# Security
ENCRYPTION_KEY=abcdefghijklmnopqrstuvwxyz123456
API_KEY=admin_api_key_here
CORS_ALLOWED_ORIGINS=*

# Services
WEB_LISTEN=0.0.0.0:3000
SMPP_LISTEN=0.0.0.0:2775
MM4_LISTEN=0.0.0.0:2566
SERVER_ID=gateway1
SERVER_ADDRESS=http://your-gateway.example.com:3000

# Proxy / pprof
HAPROXY_PROXY_PROTOCOL=false
# TRUSTED_PROXIES=10.0.0.0/8,172.16.0.0/12,192.168.0.0/16
DEBUG=false
PPROF_LISTEN=0.0.0.0:42666

# Prometheus
PROMETHEUS_LISTEN=0.0.0.0:2550
PROMETHEUS_PATH=/metrics

# Logging
LOG_LEVEL=info
# LOG_FORMAT=json
LOKI_ENABLED=false
LOKI_URL=http://loki:3100/loki/api/v1/push
LOKI_USERNAME=
LOKI_PASSWORD=
LOKI_JOB=gomsggw

# Transcoding (some not yet implemented — see notes above)
TRANSCODE_TEMP_PATH=/tmp/gomsggw/transcode
# MMS_MAX_SIZE=614400
# MMS_IMAGE_QUALITY=85
# TRANSCODER_WORKERS=4
```

---

For operator use of these reload operations, see [Admin Onboarding](admin_onboarding.md#reload-versus-restart).

## Runtime Reload

Some configurations can be reloaded at runtime via the API:

### Reload Clients and Numbers

```bash
POST /clients/reload
```

Reloads all clients and numbers from the database.

### Reload Carriers

```bash
POST /carriers/reload
```

Reloads carriers from the database and rebuilds the outbound carrier routes. Creating, updating or deleting a carrier through the API already does this.

> [!NOTE]
> Core server settings (ports, database connection, encryption key) require a full restart to take effect. Carrier changes do not. See [Admin Onboarding](admin_onboarding.md#reload-versus-restart).
