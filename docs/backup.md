# Backup & Restore Guide

How to back up, automate, and restore GOMSGGW.

**Backups are local-only by default.** FTP offsite upload is opt-in, and most
deployments should use [borg](#4-backing-up-with-borg) (or a similar
deduplicating tool) on top of the local runs instead of FTP.

---

## Where Backups Go

By default, backups are written **inside the application directory**:

```
<repo>/backups/                 # BACKUP_LOCAL_DIR default
├── tmp/                        # in-progress runs — never back this up
│   └── 20261216_020000/
└── completed/                  # verified, immutable runs
    └── 20261216_020000/
        ├── db_smsgw.sql.gz
        ├── env.env
        └── MANIFEST.sha256
```

That default needs no setup, works for a non-root cron user, and keeps the
runs next to the `.env` they belong to. `backups/` is already excluded by
`.gitignore` and `.dockerignore`, so runs are never committed and never baked
into the image.

To move them elsewhere (a separate volume, or a path outside the checkout),
set `BACKUP_LOCAL_DIR` to an **absolute** path:

```bash
BACKUP_LOCAL_DIR=/var/backups/gomsggw
```

> [!IMPORTANT]
> Relative paths are rejected. Cron runs with a different working directory
> (`$HOME`), so `BACKUP_LOCAL_DIR=backups` would silently write to the wrong
> place. `backup.sh` fails fast rather than doing that.

---

## What Gets Backed Up

Each run of `scripts/backup.sh` produces one **run directory** containing:

| Artifact | Filename | Notes |
|----------|----------|-------|
| PostgreSQL database | `db_<DB>.sql.gz` | gzip-compressed `pg_dump` output |
| `.env` configuration | `env.env` | plaintext copy (default) |
| `.env` configuration | `env.env.enc` | AES-256-CBC, only when encryption is enabled |
| Checksums | `MANIFEST.sha256` | SHA-256 of every artifact in the run |

A run is staged in `tmp/<TIMESTAMP>/`, verified (gzip integrity + manifest
checksums), then published into `completed/` with a **single atomic directory
rename**. A consumer therefore never observes a half-written run, and an
aborted run leaves nothing behind in `completed/`.

The database dump and the `.env` are deliberately kept in the **same run
directory** — see [the ENCRYPTION_KEY rule](#the-encryption_key-rule).

### Not covered by these backups

| Item | Why |
|------|-----|
| `postgres_data/` raw volume | Covered logically by the `pg_dump` output |
| `transcode/` (`TRANSCODE_TEMP_PATH`) | Regenerable scratch space |
| MMS media | Stored as base64 **inside the database**, so the dump covers it |
| TLS certificates, `Caddyfile` | Managed outside the gateway; back them up separately |
| Logs, Prometheus/Loki data | Not application state |

> [!NOTE]
> `SMPP_TLS_ENABLED`, `SMPP_TLS_CERT`, and `SMPP_TLS_KEY` are documented in
> [Configuration](configuration.md) but are **not implemented** by the gateway,
> so the gateway holds no TLS material of its own.

---

## 1. Configuration

Add to your `.env` (see `sample.env` for the full block):

```bash
# ----------------------
# Local storage
# ----------------------
# Default is <repo>/backups — leave unset to use it.
# Must be absolute if set (relative paths are rejected).
# BACKUP_LOCAL_DIR=/var/backups/gomsggw
BACKUP_RETENTION_DAYS=7        # 0 = never prune (use when borg prunes)
BACKUP_TMP_RETENTION_HOURS=24  # clean up staging dirs left by crashed runs

# ----------------------
# Encryption (optional)
# ----------------------
BACKUP_ENCRYPT_ENABLED=false   # encrypts the .env copy only
# BACKUP_ENCRYPT_KEY=          # required when ENABLED=true

# ----------------------
# FTP offsite (optional, off by default)
# ----------------------
BACKUP_FTP_ENABLED=false
BACKUP_FTP_HOST=
BACKUP_FTP_PORT=21
BACKUP_FTP_USER=
BACKUP_FTP_PASSWORD=
BACKUP_FTP_DIR=/gomsggw

# ----------------------
# Dump mode (optional)
# ----------------------
# auto (default) | docker | local
# BACKUP_PG_MODE=auto
# BACKUP_PG_CONTAINER=gomsggw-db
# BACKUP_PG_CONTAINER_PORT=5432
```

Nothing here is required beyond a working PostgreSQL connection — the same one
the gateway already uses.

> [!IMPORTANT]
> **`.env` is sourced as shell.** `backup.sh` and `restore.sh` do
> `set -a; source .env`, so every line must be a shell-safe assignment. Values
> containing spaces need quotes; lines such as `FOO=$(cmd)` will execute.

### Encryption

`BACKUP_ENCRYPT_ENABLED=false` is the default and is the right setting when
borg (or another encrypted backup tool) protects the repository. Turn it on
only when runs are stored somewhere borg does not cover.

- Only the `.env` copy is encrypted. The database dump is never encrypted by
  this script — rely on borg, filesystem encryption, or physical security.
- An unencrypted `env.env` is written mode `600`; `BACKUP_LOCAL_DIR` and its
  subdirectories are `700`.
- If you lose `BACKUP_ENCRYPT_KEY`, encrypted `.env` backups are unrecoverable.

### Dump mode

| `BACKUP_PG_MODE` | Behaviour |
|------------------|-----------|
| `auto` (default) | Uses `BACKUP_PG_CONTAINER` if set; else looks for a running container named `$POSTGRES_HOST`, `postgres`, or `gomsggw-db`; else falls back to a local `pg_dump` |
| `docker` | Requires `BACKUP_PG_CONTAINER`; runs `pg_dump` via `docker exec` |
| `local` | Requires a `pg_dump` binary on `PATH` |

`BACKUP_PG_CONTAINER_PORT` is the port **inside** the container (default
`5432`), not the host-mapped port in `docker-compose.yml`.

---

## 2. Running a Manual Backup

```bash
./scripts/backup.sh              # database + .env
./scripts/backup.sh --db-only    # database only
./scripts/backup.sh --env-only   # .env only
./scripts/backup.sh --no-upload  # force-skip FTP even if configured
./scripts/backup.sh --upload     # force FTP upload for this run
./scripts/backup.sh --help
```

Exit codes:

| Code | Meaning |
|------|---------|
| `0` | Success |
| `1` | Local backup failed — nothing was published |
| `2` | Usage or configuration error — nothing was attempted |
| `3` | Local backup succeeded, but one or more FTP uploads failed |

Exit `3` is deliberately non-fatal for the local run: the run is already
verified and published in `completed/`.

---

## 3. Automating Backups with Cron

### Step 1 — Make the script executable

```bash
chmod +x /opt/gomsggw/scripts/backup.sh
```

> [!CAUTION]
> `scripts/backup.sh` has historically been committed without the executable
> bit. If a fresh clone fails with `Permission denied`, run the command above
> (and commit the mode change).

### Step 2 — Create the backup directory

With the default location there is nothing to do — `backup.sh` creates
`<repo>/backups/{tmp,completed}` on first run, owned by whoever runs it.

Only if you set `BACKUP_LOCAL_DIR` elsewhere do you need to prepare it:

```bash
sudo mkdir -p /var/backups/gomsggw
sudo chown "$USER:$USER" /var/backups/gomsggw
```

### Step 3 — Decide which user runs the job

The cron user must be able to:

- write to `BACKUP_LOCAL_DIR`;
- read the repository `.env` (the script loads it automatically);
- reach PostgreSQL — and, in `docker` mode, run `docker` commands.

```bash
# only needed for BACKUP_PG_MODE=docker / auto-with-a-container
sudo usermod -aG docker "$USER"
```

Running from `sudo crontab -e` avoids permission problems but gives the job
root privileges; a dedicated user in the `docker` group is preferable.

### Step 4 — Add the cron job

```bash
crontab -e
```

```cron
# cron runs with a minimal PATH; docker, pg_dump, lftp and openssl often live
# outside /usr/bin and /bin.
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

# Failures are emailed here (the script exits non-zero on local failure).
MAILTO=ops@example.com

# Daily at 02:00 — database + .env, local only.
0 2 * * * /opt/gomsggw/scripts/backup.sh >> /var/log/gomsggw-backup.log 2>&1
```

Notes:

- **No `cd` is needed.** The script resolves `.env` relative to its own
  location (`<repo>/scripts/../.env`), so an absolute path is enough. Override
  with `ENV_FILE=/path/to/.env` if your `.env` lives elsewhere.
- **Use absolute paths everywhere.** Cron starts in `$HOME` with no shell
  profile, so `~`, relative paths, and aliases do not resolve.
- **Escape `%` as `\%`** in crontab commands. This bites when a log filename
  includes `date +%Y%m%d`.
- **The log file must be writable** by the cron user:
  ```bash
  sudo touch /var/log/gomsggw-backup.log
  sudo chown "$USER:$USER" /var/log/gomsggw-backup.log
  ```
- **Rotate the log**, otherwise it grows forever:
  ```
  # /etc/logrotate.d/gomsggw-backup
  /var/log/gomsggw-backup.log {
      weekly
      rotate 8
      compress
      missingok
      notifempty
      copytruncate
  }
  ```
- **Do not schedule overlapping runs.** Staging directories make overlap safe
  (each run gets its own `tmp/<TIMESTAMP>/`), but a second run in the same
  second aborts, and concurrent dumps waste I/O.

### Common schedules

| Schedule | Cron expression |
|----------|-----------------|
| Daily at 02:00 | `0 2 * * *` |
| Every 6 hours | `0 */6 * * *` |
| Every 12 hours | `0 0,12 * * *` |
| Weekly (Sunday 03:00) | `0 3 * * 0` |

### Step 5 — Verify it actually ran

```bash
# Did cron fire?
journalctl -u cron --since "today"      # Debian/Ubuntu
journalctl -u crond --since "today"     # RHEL/CentOS/Alma
grep CRON /var/log/syslog | tail        # Debian/Ubuntu (syslog)

# Is the job registered?
crontab -l

# Did a run land?
ls -1 /opt/gomsggw/backups/completed | tail -5
tail -50 /var/log/gomsggw-backup.log
```

A healthy log ends with:

```
[SUCCESS] ... Backup run published: /opt/gomsggw/backups/completed/20261216_020000
[SUCCESS] ... Backup completed: /opt/gomsggw/backups/completed/20261216_020000
```

### Alternative — systemd timer

A timer gives you `journalctl` logging, missed-run catch-up, and guaranteed
serialisation (systemd never runs two instances of the same oneshot unit).

`/etc/systemd/system/gomsggw-backup.service`:

```ini
[Unit]
Description=GOMSGGW backup
After=docker.service
Requires=docker.service

[Service]
Type=oneshot
User=gomsggw
Group=docker
WorkingDirectory=/opt/gomsggw
ExecStart=/opt/gomsggw/scripts/backup.sh
StandardOutput=journal
StandardError=journal
```

`/etc/systemd/system/gomsggw-backup.timer`:

```ini
[Unit]
Description=Daily GOMSGGW backup

[Timer]
OnCalendar=*-*-* 02:00:00
# Run missed jobs after downtime — cron's main weakness.
Persistent=true
# Spread load across hosts/repos.
RandomizedDelaySec=10m
Unit=gomsggw-backup.service

[Install]
WantedBy=timers.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now gomsggw-backup.timer

systemctl list-timers gomsggw-backup.timer   # next run time
sudo systemctl start gomsggw-backup.service  # run it now
journalctl -u gomsggw-backup -n 100 --no-pager
```

---

## 4. Backing Up with Borg

Point borg at `completed/`, never at `tmp/`:

```bash
export BORG_REPO=/var/backups/gomsggw-repo    # keep the repo OUTSIDE <repo>/backups

borg init --encryption=repokey-blake2 "$BORG_REPO"   # once

# after scripts/backup.sh has published a run:
borg create \
  --stats --show-rc \
  "$BORG_REPO::gomsggw-{now:%Y%m%d_%H%M%S}" \
  /opt/gomsggw/backups/completed

borg prune --list --show-rc \
  --keep-daily=7 --keep-weekly=4 --keep-monthly=6 \
  "$BORG_REPO"
```

Recommended settings when borg owns retention:

```bash
BACKUP_RETENTION_DAYS=0        # let `borg prune` decide
BACKUP_ENCRYPT_ENABLED=false   # let borg encrypt the repository
```

Guidelines:

- Keep the borg repository **outside** `BACKUP_LOCAL_DIR`. Do not point
  `BORG_REPO` at `<repo>/backups` (or set `BACKUP_LOCAL_DIR` to the repo path)
  — borg would try to back up its own repository.
- `completed/` is append-only between prunes, so borg deduplicates well: each
  run differs only by the new dump and manifest.
- Because runs are published atomically, a borg job that overlaps a backup run
  sees either the old set of runs or the new one, never a partial run.
- Chain them in one cron entry so a failed backup cannot produce a bogus
  archive:
  ```cron
  0 2 * * * /opt/gomsggw/scripts/backup.sh && borg create ... && borg prune ...
  ```
  If `backup.sh` exits non-zero, `&&` stops the chain.

---

## 5. FTP Offsite Uploads

Disabled by default. Enable only when you have no better offsite option:

```bash
BACKUP_FTP_ENABLED=true
BACKUP_FTP_HOST=ftp.example.com
BACKUP_FTP_PORT=21
BACKUP_FTP_USER=backup_user
BACKUP_FTP_PASSWORD=secure_password
BACKUP_FTP_DIR=/gomsggw
```

When enabled, every artifact in a **published** run is uploaded after the run
is verified. Upload failures are non-fatal: the local run stays intact and the
script exits `3`.

> [!CAUTION]
> Plain FTP sends credentials and backup contents in cleartext. Prefer FTPS,
> SFTP, or borg. `BACKUP_FTP_DEBUG=true` enables protocol-level logging which
> can expose credentials in the cron log — use it only while diagnosing a
> connection problem.

Credentials are passed to `lftp`/`curl` through a mode-`600` temporary file
rather than argv, so they do not appear in `ps` output. Note that `lftp`
parses that file as shell-like text: passwords containing `"` or `\` need
escaping.

Test connectivity:

```bash
lftp -u backup_user,password -p 21 ftp.example.com -e "ls; bye"
```

---

## 6. Restore Procedures

`scripts/restore.sh` mirrors `backup.sh`'s configuration and dump-mode
detection.

```bash
./scripts/restore.sh --list                    # available runs
./scripts/restore.sh --verify <run>            # checksums only, changes nothing
./scripts/restore.sh --run <run>               # database + .env
./scripts/restore.sh --run <run> --db-only
./scripts/restore.sh --run <run> --env-only
./scripts/restore.sh --db <dump.sql.gz>        # explicit file (legacy flat backups)
./scripts/restore.sh --env <env-backup-file>
```

Options: `--target-db <name>` (restore into a scratch database),
`--env-out <path>` (write the `.env` somewhere other than the repository),
`--force` (skip confirmation prompts — required for non-interactive use).

`<run>` accepts either a full path or a timestamp under `completed/`.

Restore **never** proceeds from a run whose manifest does not verify; it exits
`3` and changes nothing. The `.env` is restored before the database, and the
current `.env` is preserved as `<path>.pre-restore`.

### The ENCRYPTION_KEY rule

Client and carrier credentials are stored in the database **encrypted with
`ENCRYPTION_KEY`** (`encrypt.go`). A database dump is therefore only usable
with the `.env` it was taken with.

> [!CAUTION]
> Restoring a dump against a different `ENCRYPTION_KEY` leaves every stored
> client password and carrier credential undecryptable. Restore the `.env` and
> the database from the **same run**, or expect to re-enter all credentials by
> hand.

`restore.sh` compares the two keys and prints a loud `ENCRYPTION_KEY MISMATCH`
warning when they differ.

### Full disaster recovery

1. **Deploy a fresh instance**
   ```bash
   git clone <repo> /opt/gomsggw && cd /opt/gomsggw
   cp sample.env .env    # placeholder; it is replaced in step 3
   ```
2. **Start PostgreSQL only**
   ```bash
   docker compose up -d postgres
   docker compose ps        # wait for healthy
   ```
3. **Restore `.env` and the database from one run**
   ```bash
   ./scripts/restore.sh --run /mnt/recovery/completed/20261216_020000 --force
   ```
   Restore the `.env` first (the script does this automatically) — it carries
   `ENCRYPTION_KEY`, `POSTGRES_*`, and the listener configuration.
4. **Start the gateway**
   ```bash
   docker compose up -d gomsggw
   ```
5. **Verify** — see [below](#7-verify-the-restore).

### Restoring a legacy flat backup

Runs produced before the run-directory layout are flat files
(`db_<DB>_<TS>.sql.gz`, `env_<TS>.enc`). Restore them explicitly:

```bash
./scripts/restore.sh --db backups/db_smsgw_20260315_020000.sql.gz --force
./scripts/restore.sh --env backups/env_20260315_020000.enc --force
```

(Adjust the path if those files predate the move to `<repo>/backups`, e.g.
`/var/backups/gomsggw/...`.)

Old `.enc` files may be **plaintext** — the extension was misleading. The
script inspects the `Salted__` magic header rather than trusting the
extension, so both forms restore correctly.

---

## 7. Verify the Restore

Run these after any restore:

```bash
# 1. Gateway is up
curl -fsS http://localhost:3000/health

# 2. Row counts look sane (restore.sh prints these automatically)
docker compose exec postgres psql -U smsgw -d smsgw \
  -c "SELECT count(*) AS clients FROM clients;" \
  -c "SELECT count(*) AS carriers FROM carriers;" \
  -c "SELECT count(*) AS numbers FROM client_numbers;"

# 3. Credentials actually decrypt — the real test of ENCRYPTION_KEY
./scripts/main.py     # list carriers/clients, or use the admin portal

# 4. End-to-end: send a test message through a known-good number
curl -X POST http://localhost:3000/messages/send \
  -H "Authorization: Basic $(echo -n 'user:pass' | base64)" \
  -H 'Content-Type: application/json' \
  -d '{"from":"+12505551234","to":"+12505551299","text":"restore check"}'
```

If step 3 fails while step 2 succeeds, the `ENCRYPTION_KEY` does not match the
dump — restore the `.env` from the same run.

> [!NOTE]
> A dump taken with a newer `pg_dump` than the target `psql` can fail on
> restore (PostgreSQL 17 dumps include a `\restrict` directive). Match major
> versions, or restore with a client at least as new as the server that
> produced the dump.

---

## 8. Troubleshooting

| Problem | Solution |
|---------|----------|
| `Permission denied` running `backup.sh` | `chmod +x scripts/backup.sh` (see [Step 1](#step-1--make-the-script-executable)) |
| Backup not in `completed/` | Check the log — an aborted run discards its staging directory and publishes nothing |
| `POSTGRES_PASSWORD is not set` | Ensure `.env` is readable by the cron user, or export the variable |
| `pg_dump: connection refused` | Set `POSTGRES_HOST=postgres` (not `localhost`) in Docker, or set `BACKUP_PG_MODE=local` with a reachable host |
| Password prompt / hang under cron | Set `BACKUP_PG_CONTAINER` explicitly and confirm `BACKUP_PG_CONTAINER_PORT` is the in-container port |
| `pg_dump not found in PATH` | Install `postgresql-client`, extend the cron `PATH`, or use `BACKUP_PG_MODE=docker` |
| `BACKUP_ENCRYPT_ENABLED=true requires BACKUP_ENCRYPT_KEY` | Set the key, or disable encryption |
| `FTP upload requested but BACKUP_FTP_HOST ... not set` | Set host and user, or leave `BACKUP_FTP_ENABLED=false` |
| FTP upload fails (exit `3`) | Local run is intact; verify credentials and that the remote directory is creatable |
| `Run directory already exists` | Two runs started in the same second — the second aborts safely; re-run |
| `Checksum verification FAILED` | The run is corrupt; pick another run from `--list` |
| `ENCRYPTION_KEY MISMATCH` warning | Restore the `.env` from the same run, or plan to re-enter credentials |
| `BACKUP_LOCAL_DIR must be an absolute path` | Use an absolute path, or unset it to fall back to `<repo>/backups` |
| Backups not where expected | Default is `<repo>/backups`; check `BACKUP_LOCAL_DIR` and the "Starting backup" log line |
| Cron not running | `crontab -l`, `systemctl status cron`, and check the log path is writable |
| Old runs not pruned | `BACKUP_RETENTION_DAYS` must be a non-negative integer; `0` disables pruning by design |
| Disk filling up | Lower `BACKUP_RETENTION_DAYS`, verify `borg prune` runs, and confirm `tmp/` is being swept |

---

## Related

- [Configuration](configuration.md) — full environment variable reference
- [Deployment](deployment.md) — Docker and production setup
- [Admin Onboarding](admin_onboarding.md#backup-and-repair) — backup before destructive changes
