#!/bin/bash
# ==============================================================================
# GOMSGGW Backup Script
#
# Produces a self-contained backup "run" directory containing:
#   - db_<DB>.sql.gz   gzip-compressed PostgreSQL dump
#   - env.env          plaintext copy of .env      (encryption disabled)
#     env.env.enc      AES-256-CBC encrypted copy  (encryption enabled)
#   - MANIFEST.sha256  checksums for the above
#
# Each run is staged in $BACKUP_LOCAL_DIR/tmp/<TIMESTAMP>/ and published with a
# single atomic directory rename into $BACKUP_LOCAL_DIR/completed/<TIMESTAMP>/.
# Consumers (borg, FTP, an operator) therefore only ever observe complete,
# verified artifacts, and the database dump stays paired with the .env it was
# taken with -- which matters because credentials in the dump are encrypted
# with the ENCRYPTION_KEY held in that .env.
#
# Local backups are the default. FTP upload is opt-in.
#
# Configuration (environment variables, or .env in the repository root):
#   PostgreSQL : POSTGRES_HOST, POSTGRES_PORT, POSTGRES_USER, POSTGRES_PASSWORD,
#                POSTGRES_DB
#   Local      : BACKUP_LOCAL_DIR          (default <repo>/backups)
#                BACKUP_RETENTION_DAYS     (default 7; 0 disables pruning)
#                BACKUP_TMP_RETENTION_HOURS (default 24)
#   Encryption : BACKUP_ENCRYPT_ENABLED    (default false)
#                BACKUP_ENCRYPT_KEY        (required when encryption is on)
#   FTP        : BACKUP_FTP_ENABLED        (default false)
#                BACKUP_FTP_HOST, BACKUP_FTP_PORT, BACKUP_FTP_USER,
#                BACKUP_FTP_PASSWORD, BACKUP_FTP_DIR, BACKUP_FTP_DEBUG
#   Dump mode  : BACKUP_PG_MODE            (auto|docker|local; default auto)
#                BACKUP_PG_CONTAINER       (container name for docker mode)
#                BACKUP_PG_CONTAINER_PORT  (default 5432)
#
# Usage:
#   ./backup.sh              # database + .env
#   ./backup.sh --db-only    # database only
#   ./backup.sh --env-only   # .env only
#   ./backup.sh --no-upload  # force-skip FTP upload
#   ./backup.sh --upload     # force FTP upload (overrides BACKUP_FTP_ENABLED)
#   ./backup.sh --help
#
# Exit codes:
#   0  success
#   1  local backup failed (nothing published)
#   2  usage / configuration error
#   3  local backup succeeded but one or more FTP uploads failed
# ==============================================================================

# `set -e` is deliberately omitted: errexit is silently disabled inside any
# function invoked from a conditional, which makes it unreliable for the
# fatal-vs-non-fatal distinction this script needs (local failures must abort,
# FTP failures must not). Every risky command below checks its own status.
set -uo pipefail

# === LOGGING ===

log_info()    { echo "[INFO] $(date '+%Y-%m-%d %H:%M:%S') $*" >&2; }
log_warn()    { echo "[WARN] $(date '+%Y-%m-%d %H:%M:%S') $*" >&2; }
log_error()   { echo "[ERROR] $(date '+%Y-%m-%d %H:%M:%S') $*" >&2; }
log_success() { echo "[SUCCESS] $(date '+%Y-%m-%d %H:%M:%S') $*" >&2; }

usage() {
    sed -n '2,/^# =====/p' "${BASH_SOURCE[0]}" \
        | sed 's/^# \{0,1\}//' \
        | grep -Ev '^=+$'
}

# Accepts true/yes/1/on, case-insensitively. Bash 3.2 safe (no ${var,,}).
is_true() {
    local value
    value="$(printf '%s' "${1:-}" | tr '[:upper:]' '[:lower:]')"
    case "$value" in
        true|yes|1|on) return 0 ;;
        *) return 1 ;;
    esac
}

is_uint() {
    [[ "${1:-}" =~ ^[0-9]+$ ]]
}

# === ARGUMENTS ===

MODE="all"
UPLOAD_OVERRIDE=""

# Parsed before the environment is loaded so `--help` stays quiet.
parse_args() {
    while [[ $# -gt 0 ]]; do
        case "$1" in
            --db-only)   MODE="db" ;;
            --env-only)  MODE="env" ;;
            --no-upload) UPLOAD_OVERRIDE="skip" ;;
            --upload)    UPLOAD_OVERRIDE="force" ;;
            -h|--help)   usage; exit 0 ;;
            *)
                log_error "Unknown argument: $1"
                usage >&2
                exit 2
                ;;
        esac
        shift
    done
}

parse_args "$@"

# === ENVIRONMENT ===

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
ENV_FILE="${ENV_FILE:-$REPO_ROOT/.env}"

if [[ -f "$ENV_FILE" ]]; then
    log_info "Loading environment from: $ENV_FILE"
    # NOTE: .env is sourced as shell. It must contain shell-safe assignments.
    set -a
    # shellcheck disable=SC1090
    if ! source "$ENV_FILE"; then
        set +a
        log_error "Failed to load $ENV_FILE — fix its syntax before retrying"
        exit 1
    fi
    set +a
else
    log_info "No .env file at $ENV_FILE — using environment variables only"
fi

# === CONFIGURATION ===

# PostgreSQL
PG_HOST="${POSTGRES_HOST:-localhost}"
PG_PORT="${POSTGRES_PORT:-5432}"
PG_USER="${POSTGRES_USER:-smsgw}"
PG_PASSWORD="${POSTGRES_PASSWORD:-}"
PG_DATABASE="${POSTGRES_DB:-smsgw}"

# Local storage — defaults to <repo>/backups so a checkout works with no setup.
BACKUP_DIR="${BACKUP_LOCAL_DIR:-$REPO_ROOT/backups}"
RETENTION_DAYS="${BACKUP_RETENTION_DAYS:-7}"
TMP_RETENTION_HOURS="${BACKUP_TMP_RETENTION_HOURS:-24}"

# Encryption (opt-in)
ENCRYPT_ENABLED="${BACKUP_ENCRYPT_ENABLED:-false}"
ENCRYPT_KEY="${BACKUP_ENCRYPT_KEY:-}"

# FTP (opt-in)
FTP_ENABLED="${BACKUP_FTP_ENABLED:-false}"
FTP_HOST="${BACKUP_FTP_HOST:-}"
FTP_PORT="${BACKUP_FTP_PORT:-21}"
FTP_USER="${BACKUP_FTP_USER:-}"
FTP_PASSWORD="${BACKUP_FTP_PASSWORD:-}"
FTP_REMOTE_DIR="${BACKUP_FTP_DIR:-/gomsggw}"
FTP_DEBUG="${BACKUP_FTP_DEBUG:-false}"

# Dump mode
PG_MODE="${BACKUP_PG_MODE:-auto}"
PG_CONTAINER="${BACKUP_PG_CONTAINER:-}"
PG_CONTAINER_PORT="${BACKUP_PG_CONTAINER_PORT:-5432}"

TIMESTAMP="$(date +%Y%m%d_%H%M%S)"
TMP_DIR="$BACKUP_DIR/tmp"
COMPLETED_DIR="$BACKUP_DIR/completed"

# Runtime state
UPLOAD_ENABLED="false"
UPLOAD_FAILED=0
PG_DUMP_MODE=""
PG_DUMP=()
RUN_DIR=""
RUN_FILE_NAMES=()

# Temporary files holding credentials for lftp/curl; removed on exit.
SECRET_FILES=()

cleanup_secrets() {
    local f
    for f in "${SECRET_FILES[@]+"${SECRET_FILES[@]}"}"; do
        [[ -n "$f" ]] && rm -f "$f"
    done
}
trap cleanup_secrets EXIT

# Checksum helper: sha256sum on Linux, shasum -a 256 on macOS/BSD.
if command -v sha256sum >/dev/null 2>&1; then
    CHECKSUM_CMD=(sha256sum)
elif command -v shasum >/dev/null 2>&1; then
    CHECKSUM_CMD=(shasum -a 256)
else
    CHECKSUM_CMD=()
fi

# === VALIDATION ===

validate_config() {
    # A relative BACKUP_LOCAL_DIR resolves against the working directory, which
    # under cron is $HOME — backups would silently land in the wrong place.
    if [[ "$BACKUP_DIR" != /* ]]; then
        log_error "BACKUP_LOCAL_DIR must be an absolute path (got: '$BACKUP_DIR')"
        log_error "Cron runs with a different working directory, so relative paths are rejected."
        return 1
    fi
    if ! is_uint "$RETENTION_DAYS"; then
        log_error "BACKUP_RETENTION_DAYS must be a non-negative integer (got: '$RETENTION_DAYS')"
        return 1
    fi
    if ! is_uint "$TMP_RETENTION_HOURS"; then
        log_error "BACKUP_TMP_RETENTION_HOURS must be a non-negative integer (got: '$TMP_RETENTION_HOURS')"
        return 1
    fi
    if ! is_uint "$PG_PORT"; then
        log_error "POSTGRES_PORT must be numeric (got: '$PG_PORT')"
        return 1
    fi
    if ! is_uint "$PG_CONTAINER_PORT"; then
        log_error "BACKUP_PG_CONTAINER_PORT must be numeric (got: '$PG_CONTAINER_PORT')"
        return 1
    fi
    if ! is_uint "$FTP_PORT"; then
        log_error "BACKUP_FTP_PORT must be numeric (got: '$FTP_PORT')"
        return 1
    fi
    if [[ ${#CHECKSUM_CMD[@]} -eq 0 ]]; then
        log_error "Neither sha256sum nor shasum is available — cannot write a manifest"
        return 1
    fi
    if is_true "$ENCRYPT_ENABLED"; then
        if [[ -z "$ENCRYPT_KEY" ]]; then
            log_error "BACKUP_ENCRYPT_ENABLED=true requires BACKUP_ENCRYPT_KEY to be set"
            return 1
        fi
        if ! command -v openssl >/dev/null 2>&1; then
            log_error "openssl is required for encrypted .env backups but was not found"
            return 1
        fi
    fi
    return 0
}

resolve_upload() {
    case "$UPLOAD_OVERRIDE" in
        skip)  UPLOAD_ENABLED="false" ;;
        force) UPLOAD_ENABLED="true" ;;
        *)
            if is_true "$FTP_ENABLED"; then
                UPLOAD_ENABLED="true"
            else
                UPLOAD_ENABLED="false"
            fi
            ;;
    esac

    if [[ "$UPLOAD_ENABLED" != "true" ]]; then
        return 0
    fi

    if [[ -z "$FTP_HOST" || -z "$FTP_USER" ]]; then
        log_error "FTP upload requested but BACKUP_FTP_HOST and/or BACKUP_FTP_USER are not set"
        return 1
    fi
    if ! command -v lftp >/dev/null 2>&1 && ! command -v curl >/dev/null 2>&1; then
        log_error "FTP upload requested but neither lftp nor curl is available"
        return 1
    fi
    return 0
}

# Resolves the pg_dump invocation into the PG_DUMP array.
resolve_pg_dump() {
    local mode="$PG_MODE"
    local container="$PG_CONTAINER"

    if [[ "$mode" == "auto" ]]; then
        if [[ -n "$container" ]]; then
            mode="docker"
        elif command -v docker >/dev/null 2>&1; then
            container="$(docker ps --format '{{.Names}}' 2>/dev/null \
                | grep -E "^${PG_HOST}\$|^postgres\$|^gomsggw-db\$" | head -1)"
            if [[ -n "$container" ]]; then
                mode="docker"
            else
                mode="local"
            fi
        else
            mode="local"
        fi
    fi

    case "$mode" in
        docker)
            if [[ -z "$container" ]]; then
                log_error "BACKUP_PG_MODE=docker requires BACKUP_PG_CONTAINER"
                return 1
            fi
            if ! command -v docker >/dev/null 2>&1; then
                log_error "BACKUP_PG_MODE=docker but docker is not available"
                return 1
            fi
            # PGPASSWORD must be injected into the container: exporting it on the
            # host does not reach `docker exec`, which would otherwise prompt for
            # a password and hang under cron.
            PG_DUMP=(docker exec -e "PGPASSWORD=$PG_PASSWORD" -i "$container"
                     pg_dump -h localhost -p "$PG_CONTAINER_PORT" -U "$PG_USER")
            PG_DUMP_MODE="docker"
            log_info "Using docker exec for pg_dump (container: $container, port: $PG_CONTAINER_PORT)"
            ;;
        local)
            if ! command -v pg_dump >/dev/null 2>&1; then
                log_error "pg_dump not found in PATH (set BACKUP_PG_MODE=docker, or install postgresql-client)"
                return 1
            fi
            PG_DUMP=(pg_dump -h "$PG_HOST" -p "$PG_PORT" -U "$PG_USER")
            PG_DUMP_MODE="local"
            log_info "Using local pg_dump (host: $PG_HOST:$PG_PORT)"
            ;;
        *)
            log_error "BACKUP_PG_MODE must be auto, docker, or local (got: '$PG_MODE')"
            return 1
            ;;
    esac
    return 0
}

# === BACKUP STEPS ===

backup_database() {
    local dest_dir="$1"
    local out="$dest_dir/db_${PG_DATABASE}.sql.gz"
    local partial="$out.partial"

    if [[ -z "$PG_PASSWORD" ]]; then
        log_error "POSTGRES_PASSWORD is not set — cannot back up database"
        return 1
    fi

    log_info "Backing up PostgreSQL database: $PG_DATABASE"

    if [[ "$PG_DUMP_MODE" == "local" ]]; then
        export PGPASSWORD="$PG_PASSWORD"
    fi

    if ! "${PG_DUMP[@]}" "$PG_DATABASE" | gzip -c > "$partial"; then
        rm -f "$partial"
        unset PGPASSWORD
        log_error "pg_dump failed — no database backup produced"
        return 1
    fi
    unset PGPASSWORD

    if [[ ! -s "$partial" ]]; then
        rm -f "$partial"
        log_error "Database dump is empty — discarding"
        return 1
    fi
    if ! gzip -t "$partial" 2>/dev/null; then
        rm -f "$partial"
        log_error "Database dump failed gzip integrity check — discarding"
        return 1
    fi

    if ! mv "$partial" "$out"; then
        rm -f "$partial"
        log_error "Failed to move database dump into place"
        return 1
    fi
    chmod 600 "$out"
    RUN_FILE_NAMES+=("$(basename "$out")")
    log_success "Database backup created: $(basename "$out")"
    return 0
}

backup_env_file() {
    local dest_dir="$1"
    local out partial

    if [[ ! -f "$ENV_FILE" ]]; then
        log_warn "No .env file at $ENV_FILE — skipping configuration backup"
        return 0
    fi

    if is_true "$ENCRYPT_ENABLED"; then
        out="$dest_dir/env.env.enc"
        partial="$out.partial"
        log_info "Backing up .env (AES-256-CBC encrypted)"
        # Pass the key via the environment rather than argv so it is not visible
        # in `ps` output. -pbkdf2 with default iterations keeps compatibility
        # with backups taken by earlier versions of this script.
        export BACKUP_ENCRYPT_KEY="$ENCRYPT_KEY"
        if ! openssl enc -aes-256-cbc -salt -pbkdf2 \
                -in "$ENV_FILE" \
                -out "$partial" \
                -pass env:BACKUP_ENCRYPT_KEY; then
            unset BACKUP_ENCRYPT_KEY
            rm -f "$partial"
            log_error "Failed to encrypt .env"
            return 1
        fi
        unset BACKUP_ENCRYPT_KEY
        if ! mv "$partial" "$out"; then
            rm -f "$partial"
            log_error "Failed to move encrypted .env into place"
            return 1
        fi
        chmod 600 "$out"
        RUN_FILE_NAMES+=("$(basename "$out")")
        log_success ".env backup created (encrypted): $(basename "$out")"
    else
        out="$dest_dir/env.env"
        log_info "Backing up .env (plaintext)"
        if ! cp "$ENV_FILE" "$out"; then
            log_error "Failed to copy .env"
            return 1
        fi
        chmod 600 "$out"
        RUN_FILE_NAMES+=("$(basename "$out")")
        log_success ".env backup created (plaintext): $(basename "$out")"
    fi
    return 0
}

write_manifest() {
    local dir="$1"
    local manifest="$dir/MANIFEST.sha256"
    local name

    if [[ ${#RUN_FILE_NAMES[@]} -eq 0 ]]; then
        log_error "No artifacts to write into the manifest"
        return 1
    fi

    if ! ( cd "$dir" && "${CHECKSUM_CMD[@]}" "${RUN_FILE_NAMES[@]}" ) > "$manifest"; then
        rm -f "$manifest"
        log_error "Failed to write manifest"
        return 1
    fi
    chmod 600 "$manifest"
    log_info "Manifest written: MANIFEST.sha256 (${#RUN_FILE_NAMES[@]} artifact(s))"
    return 0
}

verify_stage() {
    local dir="$1"
    local name

    for name in "${RUN_FILE_NAMES[@]+"${RUN_FILE_NAMES[@]}"}"; do
        case "$name" in
            *.gz)
                if ! gzip -t "$dir/$name" 2>/dev/null; then
                    log_error "Verification failed: $name is not a valid gzip archive"
                    return 1
                fi
                ;;
        esac
    done

    if ! ( cd "$dir" && "${CHECKSUM_CMD[@]}" -c MANIFEST.sha256 ) >/dev/null 2>&1; then
        log_error "Verification failed: manifest checksums do not match"
        return 1
    fi

    log_info "Verified ${#RUN_FILE_NAMES[@]} artifact(s) against manifest"
    return 0
}

publish_run() {
    local stage_dir="$1"
    local dest="$COMPLETED_DIR/$TIMESTAMP"

    if [[ -e "$dest" ]]; then
        log_error "Run directory already exists: $dest (two runs started in the same second?)"
        return 1
    fi
    # Single rename within the same filesystem: atomic, so a concurrent borg
    # run or FTP upload never observes a half-written run.
    if ! mv "$stage_dir" "$dest"; then
        log_error "Failed to publish run to $dest"
        return 1
    fi
    RUN_DIR="$dest"
    log_success "Backup run published: $RUN_DIR"
    return 0
}

# === FTP UPLOAD ===

make_secret_file() {
    local path
    path="$(mktemp "${TMPDIR:-/tmp}/gomsggw-backup.XXXXXX")" || return 1
    chmod 600 "$path" || { rm -f "$path"; return 1; }
    SECRET_FILES+=("$path")
    printf '%s' "$path"
}

upload_with_lftp() {
    local file="$1"
    local script

    script="$(make_secret_file)" || { log_error "Failed to create temporary lftp script"; return 1; }

    {
        echo "set cmd:fail-exit yes"
        echo "set net:max-retries 2"
        echo "set net:timeout 30"
        if is_true "$FTP_DEBUG"; then
            echo "debug 3"
        fi
        echo "open -u \"$FTP_USER\",\"$FTP_PASSWORD\" -p $FTP_PORT $FTP_HOST"
        echo "mkdir -p $FTP_REMOTE_DIR"
        echo "cd $FTP_REMOTE_DIR"
        echo "put \"$file\""
        echo "bye"
    } > "$script"

    # Credentials live in a mode-600 file rather than argv so they are not
    # exposed through `ps`. Note: lftp parses this file as shell-like text, so
    # passwords containing double quotes or backslashes need escaping.
    if lftp -f "$script" >/dev/null 2>&1; then
        rm -f "$script"
        return 0
    fi
    rm -f "$script"
    return 1
}

upload_with_curl() {
    local file="$1"
    local config

    config="$(make_secret_file)" || { log_error "Failed to create temporary curl config"; return 1; }

    {
        echo "silent"
        echo "show-error"
        echo "fail"
        echo "ftp-create-dirs"
        echo "user = \"$FTP_USER:$FTP_PASSWORD\""
        echo "url = \"ftp://$FTP_HOST:$FTP_PORT$FTP_REMOTE_DIR/\""
        echo "upload-file = \"$file\""
        if is_true "$FTP_DEBUG"; then
            echo "verbose"
        fi
    } > "$config"

    if curl --config "$config" >/dev/null 2>&1; then
        rm -f "$config"
        return 0
    fi
    rm -f "$config"
    return 1
}

upload_to_ftp() {
    local file="$1"
    local filename
    filename="$(basename "$file")"

    log_info "Uploading to FTP: $FTP_HOST:$FTP_PORT$FTP_REMOTE_DIR/$filename"

    if command -v lftp >/dev/null 2>&1; then
        if upload_with_lftp "$file"; then
            log_success "Uploaded: $filename"
            return 0
        fi
        log_error "lftp upload failed for $filename"
        return 1
    fi

    if command -v curl >/dev/null 2>&1; then
        if upload_with_curl "$file"; then
            log_success "Uploaded: $filename"
            return 0
        fi
        log_error "curl upload failed for $filename"
        return 1
    fi

    log_error "No FTP client available (lftp or curl required)"
    return 1
}

upload_run() {
    local name path
    for name in "${RUN_FILE_NAMES[@]+"${RUN_FILE_NAMES[@]}"}"; do
        path="$RUN_DIR/$name"
        if [[ ! -f "$path" ]]; then
            log_error "Expected artifact missing, cannot upload: $path"
            UPLOAD_FAILED=1
            continue
        fi
        if ! upload_to_ftp "$path"; then
            UPLOAD_FAILED=1
        fi
    done
}

# === HOUSEKEEPING ===

cleanup_stale_tmp() {
    [[ -d "$TMP_DIR" ]] || return 0
    if [[ "$TMP_RETENTION_HOURS" -eq 0 ]]; then
        return 0
    fi
    log_info "Removing stale staging directories older than ${TMP_RETENTION_HOURS}h"
    find "$TMP_DIR" -mindepth 1 -maxdepth 1 -type d \
        -mmin +"$((TMP_RETENTION_HOURS * 60))" -exec rm -rf {} + 2>/dev/null || true
}

cleanup_old_backups() {
    if [[ "$RETENTION_DAYS" -eq 0 ]]; then
        log_info "BACKUP_RETENTION_DAYS=0 — keeping all completed runs"
        return 0
    fi

    log_info "Pruning completed runs older than $RETENTION_DAYS days"
    find "$COMPLETED_DIR" -mindepth 1 -maxdepth 1 -type d \
        -mtime +"$RETENTION_DAYS" -exec rm -rf {} + 2>/dev/null || true

    # Legacy flat layout produced by earlier versions of this script.
    find "$BACKUP_DIR" -maxdepth 1 -type f \
        \( -name 'db_*.sql.gz' -o -name 'env_*.enc' -o -name 'env_*.env' \) \
        -mtime +"$RETENTION_DAYS" -delete 2>/dev/null || true
    return 0
}

# === MAIN ===

main() {
    if ! validate_config; then
        exit 2
    fi
    if ! resolve_upload; then
        exit 2
    fi

    log_info "Starting backup (mode: $MODE, local dir: $BACKUP_DIR)"

    if ! mkdir -p "$BACKUP_DIR" "$TMP_DIR" "$COMPLETED_DIR"; then
        log_error "Failed to create backup directories under $BACKUP_DIR"
        exit 1
    fi
    chmod 700 "$BACKUP_DIR" "$TMP_DIR" "$COMPLETED_DIR" 2>/dev/null || true

    local stage_dir="$TMP_DIR/$TIMESTAMP"
    if [[ -e "$stage_dir" ]]; then
        log_error "Staging directory already exists: $stage_dir"
        exit 1
    fi
    if ! mkdir -p "$stage_dir"; then
        log_error "Failed to create staging directory: $stage_dir"
        exit 1
    fi

    local failed=0
    case "$MODE" in
        db)
            resolve_pg_dump || failed=1
            [[ $failed -eq 0 ]] && { backup_database "$stage_dir" || failed=1; }
            ;;
        env)
            backup_env_file "$stage_dir" || failed=1
            ;;
        *)
            resolve_pg_dump || failed=1
            [[ $failed -eq 0 ]] && { backup_database "$stage_dir" || failed=1; }
            backup_env_file "$stage_dir" || failed=1
            ;;
    esac

    if [[ $failed -ne 0 ]]; then
        log_error "Backup failed — discarding staging directory"
        rm -rf "$stage_dir"
        exit 1
    fi

    if [[ ${#RUN_FILE_NAMES[@]} -eq 0 ]]; then
        log_error "Nothing was backed up — discarding staging directory"
        rm -rf "$stage_dir"
        exit 1
    fi

    if ! write_manifest "$stage_dir" || ! verify_stage "$stage_dir" || ! publish_run "$stage_dir"; then
        log_error "Backup failed — discarding staging directory"
        rm -rf "$stage_dir"
        exit 1
    fi

    if [[ "$UPLOAD_ENABLED" == "true" ]]; then
        upload_run
    else
        log_info "FTP upload disabled — backups remain local only"
    fi

    cleanup_stale_tmp
    cleanup_old_backups

    if [[ $UPLOAD_FAILED -ne 0 ]]; then
        log_warn "Backup completed locally, but one or more FTP uploads failed"
        log_warn "Local run is intact at: $RUN_DIR"
        exit 3
    fi

    log_success "Backup completed: $RUN_DIR"
    exit 0
}

main "$@"
