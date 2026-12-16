#!/bin/bash
# ==============================================================================
# GOMSGGW Restore Script
#
# Restores a backup "run" produced by scripts/backup.sh.
#
# A run directory contains:
#   db_<DB>.sql.gz   gzip-compressed PostgreSQL dump
#   env.env          plaintext copy of .env      (encryption disabled)
#     env.env.enc    AES-256-CBC encrypted copy  (encryption enabled)
#   MANIFEST.sha256  checksums for the above
#
# IMPORTANT: the database dump and the .env belong together. Client and carrier
# credentials in the dump are encrypted with the ENCRYPTION_KEY held in that
# .env; restoring a dump against a different key leaves those credentials
# undecryptable. Restore both, or restore neither.
#
# Configuration (environment variables, or .env in the repository root):
#   PostgreSQL : POSTGRES_HOST, POSTGRES_PORT, POSTGRES_USER, POSTGRES_PASSWORD,
#                POSTGRES_DB
#   Local      : BACKUP_LOCAL_DIR          (default <repo>/backups)
#   Encryption : BACKUP_ENCRYPT_KEY        (required for env.env.enc)
#   Restore    : BACKUP_PG_MODE            (auto|docker|local; default auto)
#                BACKUP_PG_CONTAINER       (container name for docker mode)
#                BACKUP_PG_CONTAINER_PORT  (default 5432)
#
# Usage:
#   ./restore.sh --list                    # list available runs
#   ./restore.sh --verify <run>            # verify checksums, change nothing
#   ./restore.sh --run <run>               # restore database + .env
#   ./restore.sh --run <run> --db-only     # restore database only
#   ./restore.sh --run <run> --env-only    # restore .env only
#   ./restore.sh --db <file.sql.gz>        # restore an explicit dump
#   ./restore.sh --env <file>              # restore an explicit .env backup
#
# Options:
#   --target-db <name>   restore into this database instead of POSTGRES_DB
#   --env-out <path>     write the restored .env here (default: repository .env)
#   --force              do not prompt for confirmation
#   --help
#
# Exit codes:
#   0  success
#   1  restore failed
#   2  usage / configuration error
#   3  verification failed (nothing was changed)
# ==============================================================================

# `set -e` is deliberately omitted: errexit is silently disabled inside any
# function invoked from a conditional, so failures are checked explicitly.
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

ACTION=""
RUN_ARG=""
DB_FILE=""
ENV_FILE_ARG=""
TARGET_DB=""
ENV_OUT=""
FORCE="false"
RESTORE_DB="true"
RESTORE_ENV="true"

parse_args() {
    while [[ $# -gt 0 ]]; do
        case "$1" in
            --list)       ACTION="list" ;;
            --verify)     ACTION="verify"; RUN_ARG="${2:-}"; shift ;;
            --run)        ACTION="run";    RUN_ARG="${2:-}"; shift ;;
            --db)         ACTION="db";     DB_FILE="${2:-}";  shift ;;
            --env)        ACTION="env";    ENV_FILE_ARG="${2:-}"; shift ;;
            --db-only)    RESTORE_ENV="false" ;;
            --env-only)   RESTORE_DB="false" ;;
            --target-db)  TARGET_DB="${2:-}"; shift ;;
            --env-out)    ENV_OUT="${2:-}"; shift ;;
            --force)      FORCE="true" ;;
            -h|--help)    usage; exit 0 ;;
            *)
                log_error "Unknown argument: $1"
                usage >&2
                exit 2
                ;;
        esac
        shift
    done

    if [[ -z "$ACTION" ]]; then
        log_error "No action given (use --list, --verify, --run, --db, or --env)"
        usage >&2
        exit 2
    fi
    if [[ "$RESTORE_DB" == "false" && "$RESTORE_ENV" == "false" ]]; then
        log_error "--db-only and --env-only are mutually exclusive"
        exit 2
    fi
    case "$ACTION" in
        verify|run)
            if [[ -z "$RUN_ARG" ]]; then
                log_error "--$ACTION requires a run directory or timestamp"
                exit 2
            fi
            ;;
        db)
            if [[ -z "$DB_FILE" ]]; then
                log_error "--db requires a dump file"
                exit 2
            fi
            ;;
        env)
            if [[ -z "$ENV_FILE_ARG" ]]; then
                log_error "--env requires a .env backup file"
                exit 2
            fi
            ;;
    esac
}

# Parsed before the environment is loaded so `--help` stays quiet.
parse_args "$@"

# === ENVIRONMENT ===

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
REPO_ENV="${ENV_FILE:-$REPO_ROOT/.env}"

# The live .env is loaded for connection settings, but its contents are held
# aside so --env can overwrite it without the script reading its own output.
if [[ -f "$REPO_ENV" ]]; then
    log_info "Loading environment from: $REPO_ENV"
    set -a
    # shellcheck disable=SC1090
    if ! source "$REPO_ENV"; then
        set +a
        log_error "Failed to load $REPO_ENV — fix its syntax before retrying"
        exit 2
    fi
    set +a
else
    log_info "No .env file at $REPO_ENV — using environment variables only"
fi

PG_HOST="${POSTGRES_HOST:-localhost}"
PG_PORT="${POSTGRES_PORT:-5432}"
PG_USER="${POSTGRES_USER:-smsgw}"
PG_PASSWORD="${POSTGRES_PASSWORD:-}"
PG_DATABASE="${POSTGRES_DB:-smsgw}"
PG_MODE="${BACKUP_PG_MODE:-auto}"
PG_CONTAINER="${BACKUP_PG_CONTAINER:-}"
PG_CONTAINER_PORT="${BACKUP_PG_CONTAINER_PORT:-5432}"

BACKUP_DIR="${BACKUP_LOCAL_DIR:-$REPO_ROOT/backups}"
COMPLETED_DIR="$BACKUP_DIR/completed"
ENCRYPT_KEY="${BACKUP_ENCRYPT_KEY:-}"

if [[ "$BACKUP_DIR" != /* ]]; then
    log_error "BACKUP_LOCAL_DIR must be an absolute path (got: '$BACKUP_DIR')"
    exit 2
fi

DEST_DB="${TARGET_DB:-$PG_DATABASE}"

PSQL_MODE=""
PSQL=()

if command -v sha256sum >/dev/null 2>&1; then
    CHECKSUM_CMD=(sha256sum)
elif command -v shasum >/dev/null 2>&1; then
    CHECKSUM_CMD=(shasum -a 256)
else
    CHECKSUM_CMD=()
fi

TEMP_FILES=()
cleanup_temps() {
    local f
    for f in "${TEMP_FILES[@]+"${TEMP_FILES[@]}"}"; do
        [[ -n "$f" ]] && rm -f "$f"
    done
}
trap cleanup_temps EXIT

# === HELPERS ===

resolve_run_dir() {
    local arg="$1"
    if [[ -d "$arg" ]]; then
        printf '%s' "$arg"
        return 0
    fi
    if [[ -d "$COMPLETED_DIR/$arg" ]]; then
        printf '%s' "$COMPLETED_DIR/$arg"
        return 0
    fi
    return 1
}

run_db_dump() {
    local dir="$1"
    local f
    for f in "$dir"/db_*.sql.gz "$dir"/db_*.sql; do
        if [[ -f "$f" ]]; then
            printf '%s' "$f"
            return 0
        fi
    done
    return 1
}

# OpenSSL-encrypted payloads start with the literal "Salted__", which lets us
# tell an encrypted .env backup from a plaintext one regardless of extension
# (older backups used .enc for plaintext files).
is_openssl_encrypted() {
    local file="$1"
    local magic
    magic="$(head -c 8 "$file" 2>/dev/null || true)"
    [[ "$magic" == "Salted__" ]]
}

confirm() {
    local prompt="$1"
    local answer
    if [[ "$FORCE" == "true" ]]; then
        return 0
    fi
    if [[ ! -t 0 ]]; then
        log_error "Refusing to proceed without confirmation (stdin is not a terminal)."
        log_error "Re-run with --force if this is intentional."
        return 1
    fi
    printf '%s [type "yes" to continue]: ' "$prompt" >&2
    read -r answer
    [[ "$answer" == "yes" ]]
}

resolve_psql() {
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
            PSQL=(docker exec -e "PGPASSWORD=$PG_PASSWORD" -i "$container"
                  psql -h localhost -p "$PG_CONTAINER_PORT" -U "$PG_USER" -v ON_ERROR_STOP=1)
            PSQL_MODE="docker"
            log_info "Using docker exec for psql (container: $container)"
            ;;
        local)
            if ! command -v psql >/dev/null 2>&1; then
                log_error "psql not found in PATH (set BACKUP_PG_MODE=docker, or install postgresql-client)"
                return 1
            fi
            PSQL=(psql -h "$PG_HOST" -p "$PG_PORT" -U "$PG_USER" -v ON_ERROR_STOP=1)
            PSQL_MODE="local"
            log_info "Using local psql (host: $PG_HOST:$PG_PORT)"
            ;;
        *)
            log_error "BACKUP_PG_MODE must be auto, docker, or local (got: '$PG_MODE')"
            return 1
            ;;
    esac
    return 0
}

psql_run() {
    if [[ "$PSQL_MODE" == "local" ]]; then
        PGPASSWORD="$PG_PASSWORD" "${PSQL[@]}" "$@"
    else
        "${PSQL[@]}" "$@"
    fi
}

# === VERIFICATION ===

verify_run() {
    local dir="$1"
    local manifest="$dir/MANIFEST.sha256"

    if [[ ! -d "$dir" ]]; then
        log_error "Run directory not found: $dir"
        return 1
    fi
    if [[ ${#CHECKSUM_CMD[@]} -eq 0 ]]; then
        log_error "Neither sha256sum nor shasum is available — cannot verify"
        return 1
    fi
    if [[ ! -f "$manifest" ]]; then
        log_warn "No MANIFEST.sha256 in $dir — cannot verify checksums"
        log_warn "This run predates manifest support, or was produced by another tool."
        return 1
    fi

    if ! ( cd "$dir" && "${CHECKSUM_CMD[@]}" -c MANIFEST.sha256 ) >&2; then
        log_error "Checksum verification FAILED for $dir"
        return 1
    fi

    local dump
    dump="$(run_db_dump "$dir")" || dump=""
    if [[ -n "$dump" && "$dump" == *.gz ]]; then
        if ! gzip -t "$dump" 2>/dev/null; then
            log_error "Dump is not a valid gzip archive: $dump"
            return 1
        fi
        log_info "gzip integrity OK: $(basename "$dump")"
    fi

    log_success "Verification passed: $dir"
    return 0
}

# === ENCRYPTION KEY GUARD ===

# Compares the ENCRYPTION_KEY in a restored .env against the live environment.
# A mismatch means client/carrier credentials in the dump cannot be decrypted.
check_encryption_key() {
    local env_file="$1"
    local backup_key current_key

    if [[ ! -f "$env_file" ]]; then
        return 0
    fi

    backup_key="$(grep -E '^[[:space:]]*ENCRYPTION_KEY=' "$env_file" 2>/dev/null \
        | tail -1 | cut -d= -f2- | sed -e 's/^"//' -e 's/"$//' -e "s/^'//" -e "s/'$//")"
    current_key="${ENCRYPTION_KEY:-}"

    if [[ -z "$backup_key" ]]; then
        log_warn "No ENCRYPTION_KEY found in the backup .env."
        return 0
    fi
    if [[ "$backup_key" == "$current_key" ]]; then
        log_info "ENCRYPTION_KEY matches the current environment"
        return 0
    fi

    log_warn "================================================================"
    log_warn "ENCRYPTION_KEY MISMATCH"
    log_warn "  current environment : ${current_key:0:4}...(${#current_key} chars)"
    log_warn "  backup .env         : ${backup_key:0:4}...(${#backup_key} chars)"
    log_warn "Client and carrier credentials in the database dump are encrypted"
    log_warn "with the backup's key. Restoring the dump without also restoring"
    log_warn "this .env leaves those credentials undecryptable."
    log_warn "================================================================"
    return 0
}

# === RESTORE STEPS ===

restore_env() {
    local src="$1"
    local out="${ENV_OUT:-$REPO_ENV}"
    local plain

    if [[ ! -f "$src" ]]; then
        log_error ".env backup not found: $src"
        return 1
    fi

    if is_openssl_encrypted "$src"; then
        if [[ -z "$ENCRYPT_KEY" ]]; then
            log_error "$src is encrypted but BACKUP_ENCRYPT_KEY is not set"
            return 1
        fi
        if ! command -v openssl >/dev/null 2>&1; then
            log_error "openssl is required to decrypt $src"
            return 1
        fi
        log_info "Decrypting $(basename "$src")"
        plain="$(mktemp "${TMPDIR:-/tmp}/gomsggw-restore-env.XXXXXX")" || return 1
        TEMP_FILES+=("$plain")
        export BACKUP_ENCRYPT_KEY="$ENCRYPT_KEY"
        if ! openssl enc -aes-256-cbc -d -pbkdf2 \
                -in "$src" -out "$plain" -pass env:BACKUP_ENCRYPT_KEY; then
            unset BACKUP_ENCRYPT_KEY
            log_error "Decryption failed — wrong BACKUP_ENCRYPT_KEY?"
            return 1
        fi
        unset BACKUP_ENCRYPT_KEY
    else
        log_info "$(basename "$src") is not OpenSSL-encrypted — restoring as plaintext"
        plain="$src"
    fi

    if [[ -f "$out" ]]; then
        local backup_existing="$out.pre-restore"
        if ! cp -p "$out" "$backup_existing"; then
            log_error "Could not save the current .env to $backup_existing"
            return 1
        fi
        log_info "Current .env saved to: $backup_existing"
    fi

    if ! cp "$plain" "$out"; then
        log_error "Failed to write $out"
        return 1
    fi
    chmod 600 "$out"
    log_success ".env restored to: $out"
    check_encryption_key "$plain"
    return 0
}

restore_database() {
    local dump="$1"
    local db="$DEST_DB"

    if [[ ! -f "$dump" ]]; then
        log_error "Dump not found: $dump"
        return 1
    fi
    if [[ -z "$PG_PASSWORD" ]]; then
        log_error "POSTGRES_PASSWORD is not set — cannot restore database"
        return 1
    fi

    log_info "Restoring $(basename "$dump") into database: $db"

    local exists
    exists="$(psql_run -d postgres -At -c \
        "SELECT 1 FROM pg_database WHERE datname = '$db';" 2>/dev/null | head -1)"
    if [[ "$exists" != "1" ]]; then
        log_info "Database $db does not exist — creating it"
        if ! psql_run -d postgres -c "CREATE DATABASE \"$db\";" >&2; then
            log_error "Failed to create database $db"
            return 1
        fi
    fi

    local restore_ok=0
    case "$dump" in
        *.gz)
            if ! gunzip -c "$dump" | psql_run -d "$db" >&2; then
                restore_ok=1
            fi
            ;;
        *)
            if ! psql_run -d "$db" -f "$dump" >&2; then
                restore_ok=1
            fi
            ;;
    esac

    if [[ $restore_ok -ne 0 ]]; then
        log_error "Database restore failed"
        return 1
    fi

    log_success "Database restored into: $db"
    return 0
}

report_row_counts() {
    local db="$DEST_DB"
    local tables=()
    local table count

    # The table list is collected into an array first: `docker exec -i` and
    # psql both attach to stdin, so iterating a here-string while running
    # queries would let them consume the loop's input.
    while IFS= read -r table; do
        [[ -n "$table" ]] && tables+=("$table")
    done < <(psql_run -d "$db" -At -c \
        "SELECT table_name FROM information_schema.tables WHERE table_schema='public' ORDER BY table_name;" \
        2>/dev/null </dev/null)

    if [[ ${#tables[@]} -eq 0 ]]; then
        log_warn "Could not list tables in $db — skipping row counts"
        return 0
    fi

    log_info "Row counts in $db:"
    for table in "${tables[@]}"; do
        count="$(psql_run -d "$db" -At -c "SELECT count(*) FROM \"$table\";" 2>/dev/null </dev/null)"
        printf '    %-32s %s\n' "$table" "${count:-?}" >&2
    done
    return 0
}

# === LIST ===

list_runs() {
    if [[ ! -d "$COMPLETED_DIR" ]]; then
        log_error "No completed runs directory: $COMPLETED_DIR"
        return 1
    fi

    local dir name dump env_backup encrypted size
    local found=0

    printf '%-20s %-10s %-12s %s\n' "RUN" "SIZE" "ENV" "DUMP" >&2
    while IFS= read -r dir; do
        [[ -z "$dir" ]] && continue
        found=1
        name="$(basename "$dir")"
        size="$(du -sh "$dir" 2>/dev/null | cut -f1)"
        dump="$(run_db_dump "$dir" || true)"
        env_backup=""
        if [[ -f "$dir/env.env.enc" ]]; then
            env_backup="$dir/env.env.enc"
        elif [[ -f "$dir/env.env" ]]; then
            env_backup="$dir/env.env"
        fi
        if [[ -n "$env_backup" ]] && is_openssl_encrypted "$env_backup"; then
            encrypted="encrypted"
        elif [[ -n "$env_backup" ]]; then
            encrypted="plaintext"
        else
            encrypted="none"
        fi
        printf '%-20s %-10s %-12s %s\n' \
            "$name" "${size:-?}" "$encrypted" "$(basename "${dump:-none}")" >&2
    done < <(find "$COMPLETED_DIR" -mindepth 1 -maxdepth 1 -type d | sort)

    if [[ $found -eq 0 ]]; then
        log_info "No completed runs found in $COMPLETED_DIR"
    fi
    return 0
}

# === MAIN ===

main() {
    if [[ "$ACTION" == "list" ]]; then
        list_runs
        exit $?
    fi

    local run_dir="" dump="" env_backup=""

    case "$ACTION" in
        verify|run)
            if ! run_dir="$(resolve_run_dir "$RUN_ARG")"; then
                log_error "Run not found: $RUN_ARG (looked in $COMPLETED_DIR)"
                exit 2
            fi
            log_info "Using run: $run_dir"
            ;;
        db)
            dump="$DB_FILE"
            ;;
        env)
            env_backup="$ENV_FILE_ARG"
            ;;
    esac

    if [[ -n "$run_dir" ]]; then
        if ! verify_run "$run_dir"; then
            log_error "Refusing to restore from an unverified run"
            exit 3
        fi
        if [[ "$ACTION" == "verify" ]]; then
            exit 0
        fi
        if [[ "$RESTORE_DB" == "true" ]]; then
            if ! dump="$(run_db_dump "$run_dir")"; then
                log_error "No database dump found in $run_dir"
                exit 2
            fi
        fi
        if [[ "$RESTORE_ENV" == "true" ]]; then
            if [[ -f "$run_dir/env.env.enc" ]]; then
                env_backup="$run_dir/env.env.enc"
            elif [[ -f "$run_dir/env.env" ]]; then
                env_backup="$run_dir/env.env"
            else
                log_warn "No .env backup in $run_dir — skipping configuration restore"
            fi
        fi
    fi

    if [[ "$RESTORE_DB" == "true" && -z "$dump" && "$ACTION" != "env" ]]; then
        log_error "No database dump selected"
        exit 2
    fi

    # Restore .env first: it holds ENCRYPTION_KEY and connection settings, and
    # the key check below is only meaningful once we can read the backup's key.
    if [[ "$RESTORE_ENV" == "true" && -n "$env_backup" ]]; then
        if ! confirm "Overwrite ${ENV_OUT:-$REPO_ENV} with $env_backup?"; then
            log_error "Aborted"
            exit 1
        fi
        if ! restore_env "$env_backup"; then
            exit 1
        fi
    fi

    if [[ "$RESTORE_DB" == "true" && -n "$dump" ]]; then
        if ! resolve_psql; then
            exit 2
        fi
        if ! confirm "Restore $(basename "$dump") into database '$DEST_DB'? Existing objects will be replaced."; then
            log_error "Aborted"
            exit 1
        fi
        if ! restore_database "$dump"; then
            exit 1
        fi
        report_row_counts
    fi

    log_success "Restore completed"
    log_info "Next: restart the gateway and verify (see docs/backup.md#7-verify-the-restore)"
    exit 0
}

main "$@"
