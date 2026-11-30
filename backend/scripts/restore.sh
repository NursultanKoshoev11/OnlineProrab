#!/bin/sh
set -eu

: "${DATABASE_URL:?DATABASE_URL is required}"
: "${CONFIRM_RESTORE:?Set CONFIRM_RESTORE=YES to allow destructive restore}"

if [ "$CONFIRM_RESTORE" != "YES" ]; then
  echo "CONFIRM_RESTORE must equal YES" >&2
  exit 2
fi

STORAGE_DRIVER="${STORAGE_DRIVER:-local}"
APP_ENV="${APP_ENV:-development}"
S3_BACKUP_BUCKET="${S3_BACKUP_BUCKET:-}"
case "$APP_ENV" in
  staging|production)
    if [ "$STORAGE_DRIVER" != "s3" ]; then
      echo "STORAGE_DRIVER=s3 is required for staging and production restores" >&2
      exit 2
    fi
    ;;
esac
case "$STORAGE_DRIVER" in
  local) ;;
  s3)
    : "${S3_REGION:?S3_REGION is required when STORAGE_DRIVER=s3}"
    : "${S3_BUCKET:?S3_BUCKET is required when STORAGE_DRIVER=s3}"
    : "${S3_DELETION_LEDGER_BUCKET:?S3_DELETION_LEDGER_BUCKET is required when STORAGE_DRIVER=s3}"
    if [ "$S3_BUCKET" = "$S3_DELETION_LEDGER_BUCKET" ]; then
      echo "S3_BUCKET and S3_DELETION_LEDGER_BUCKET must be different" >&2
      exit 2
    fi
    if [ "${CONFIRM_S3_TARGET_BUCKET:-}" != "$S3_BUCKET" ]; then
      echo "CONFIRM_S3_TARGET_BUCKET must exactly match S3_BUCKET before an S3 restore" >&2
      exit 2
    fi
    command -v aws >/dev/null 2>&1 || { echo "AWS CLI is required when STORAGE_DRIVER=s3" >&2; exit 127; }
    command -v python3 >/dev/null 2>&1 || { echo "Python 3 is required when STORAGE_DRIVER=s3" >&2; exit 127; }
    command -v psql >/dev/null 2>&1 || { echo "psql is required when STORAGE_DRIVER=s3" >&2; exit 127; }
    ;;
  *) echo "STORAGE_DRIVER must be local or s3" >&2; exit 2 ;;
esac

script_dir="$(CDPATH= cd "$(dirname "$0")" && pwd)"
. "$script_dir/safe-path.sh"
UPLOAD_DIR="$(safe_directory_path "${UPLOAD_DIR:-/data/uploads}" UPLOAD_DIR)"

allow_running_api="${ALLOW_RUNNING_API:-NO}"
if [ "${1:-}" = "--allow-running-api" ]; then
  allow_running_api=YES
  shift
fi
backup_dir="${1:-}"
if [ -z "$backup_dir" ]; then
  echo "usage: restore.sh [--allow-running-api] /path/to/backup-directory or s3://backup-bucket/snapshots/TIMESTAMP/" >&2
  exit 2
fi

# A restore drops and recreates every table and swaps the uploads.  A running
# API would keep writing into the half-restored database, so refuse unless the
# operator explicitly confirms that DATABASE_URL and the storage target are a
# dedicated recovery copy (ALLOW_RUNNING_API=YES or --allow-running-api).
if [ "$allow_running_api" != "YES" ]; then
  if ! command -v docker >/dev/null 2>&1; then
    echo "cannot verify that the API is stopped (docker CLI not found); stop every API instance and rerun with ALLOW_RUNNING_API=YES" >&2
    exit 2
  fi
  if ! running_api="$(docker ps --quiet --filter 'name=^stroy-api$')"; then
    echo "cannot query Docker to verify that the API is stopped; stop every API instance and rerun with ALLOW_RUNNING_API=YES" >&2
    exit 2
  fi
  if [ -n "${COMPOSE_PROJECT:-}" ]; then
    if ! project_api="$(docker ps --quiet --filter "label=com.docker.compose.project=$COMPOSE_PROJECT" --filter 'label=com.docker.compose.service=api')"; then
      echo "cannot query Docker to verify that the API is stopped" >&2
      exit 2
    fi
    running_api="$running_api$project_api"
  fi
  if [ -n "$running_api" ]; then
    echo "an API container is running; stop it before restoring, or set ALLOW_RUNNING_API=YES only when restoring into a dedicated recovery database and bucket" >&2
    exit 2
  fi
fi

command -v pg_restore >/dev/null 2>&1 || { echo "pg_restore is required" >&2; exit 127; }
command -v tar >/dev/null 2>&1 || { echo "tar is required" >&2; exit 127; }
command -v sha256sum >/dev/null 2>&1 || { echo "sha256sum is required" >&2; exit 127; }

staging_parent="$(dirname "$UPLOAD_DIR")"
backup_download_dir="$staging_parent/.onlineprorab-backup-download.$$"
staging_dir="$staging_parent/.onlineprorab-restore.$$"
restore_data_dir="$staging_parent/.onlineprorab-restore-data.$$"
tombstone_stage="$staging_parent/.onlineprorab-tombstones.$$"
cleanup() {
  if [ "${backup_download_created:-0}" -eq 1 ]; then
    rm -rf "$backup_download_dir"
  fi
  if [ "${staging_created:-0}" -eq 1 ]; then
    rm -rf "$staging_dir"
  fi
  if [ "${restore_data_created:-0}" -eq 1 ]; then
    rm -rf "$restore_data_dir"
  fi
  if [ "${tombstone_stage_created:-0}" -eq 1 ]; then
    rm -rf "$tombstone_stage"
  fi
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
umask 077

case "$backup_dir" in
  s3://*)
    if [ "$STORAGE_DRIVER" != "s3" ]; then
      echo "STORAGE_DRIVER=s3 is required to restore an S3 backup URI" >&2
      exit 2
    fi
    : "${S3_BACKUP_BUCKET:?S3_BACKUP_BUCKET is required to restore an S3 backup URI}"
    if [ "$S3_BACKUP_BUCKET" = "$S3_BUCKET" ] || [ "$S3_BACKUP_BUCKET" = "$S3_DELETION_LEDGER_BUCKET" ]; then
      echo "S3_BACKUP_BUCKET must differ from the uploads and deletion ledger buckets" >&2
      exit 2
    fi
    case "$backup_dir" in
      "s3://$S3_BACKUP_BUCKET/"*) ;;
      *) echo "backup URI must use the configured S3_BACKUP_BUCKET" >&2; exit 2 ;;
    esac
    backup_snapshot_path="${backup_dir#s3://$S3_BACKUP_BUCKET/}"
    if ! printf '%s\n' "$backup_snapshot_path" | grep -Eq '^snapshots/[0-9]{8}T[0-9]{6}Z-[A-Za-z0-9-]+-[0-9]+/$'; then
      echo "backup URI must identify one snapshots/TIMESTAMP-HOST-PID/ directory" >&2
      exit 2
    fi
    if [ -e "$backup_download_dir" ] || [ -L "$backup_download_dir" ]; then
      echo "backup download staging path already exists" >&2
      exit 2
    fi
    mkdir -m 700 "$backup_download_dir"
    backup_download_created=1
    archive_prefix="${backup_dir%/}"
    aws --region "$S3_REGION" s3 cp "$archive_prefix/MANIFEST" \
      "$backup_download_dir/MANIFEST" --only-show-errors
    aws --region "$S3_REGION" s3 cp "$archive_prefix/snapshot.tar.age" \
      "$backup_download_dir/snapshot.tar.age" --only-show-errors
    backup_dir="$backup_download_dir"
    ;;
  *)
    if [ ! -d "$backup_dir" ] || [ -L "$backup_dir" ]; then
      echo "backup directory must exist and must not be a symbolic link" >&2
      exit 2
    fi
    backup_dir="$(CDPATH= cd "$backup_dir" && pwd -P)"
    ;;
esac

if [ ! -f "$backup_dir/MANIFEST" ] || [ -L "$backup_dir/MANIFEST" ]; then
  echo "backup is incomplete or unsafe: MANIFEST is missing" >&2
  exit 3
fi

manifest_format="$(awk -F= '$1 == "format_version" { print $2 }' "$backup_dir/MANIFEST")"
# Version 3 keeps the uploads in an S3-side mirror and records which keys the
# snapshot covers, instead of carrying a copy of every file. Older snapshots
# carry the archive, and both stay restorable.
restore_uploads_mode=archive
case "$manifest_format" in
  1)
    if [ "$STORAGE_DRIVER" = "s3" ] && [ "${ALLOW_UNENCRYPTED_RESTORE:-NO}" != "YES" ]; then
      echo "unencrypted S3 backup rejected; set ALLOW_UNENCRYPTED_RESTORE=YES only for an approved legacy restore" >&2
      exit 3
    fi
    for file in database.dump uploads.tar.gz SHA256SUMS; do
      if [ ! -f "$backup_dir/$file" ]; then
        echo "backup is incomplete: missing $file" >&2
        exit 3
      fi
    done
    restore_database_dump="$backup_dir/database.dump"
    restore_uploads_archive="$backup_dir/uploads.tar.gz"
    (
      cd "$backup_dir"
      sha256sum -c SHA256SUMS
    )
    ;;
  2)
    if ! grep -qx 'encryption=age' "$backup_dir/MANIFEST"; then
      echo "unsupported encrypted backup format" >&2
      exit 3
    fi
    if [ ! -f "$backup_dir/snapshot.tar.age" ] || [ -L "$backup_dir/snapshot.tar.age" ]; then
      echo "backup is incomplete or unsafe: snapshot.tar.age is missing" >&2
      exit 3
    fi
    : "${BACKUP_AGE_IDENTITY_FILE:?BACKUP_AGE_IDENTITY_FILE is required for encrypted backups}"
    if [ ! -f "$BACKUP_AGE_IDENTITY_FILE" ] || [ -L "$BACKUP_AGE_IDENTITY_FILE" ]; then
      echo "BACKUP_AGE_IDENTITY_FILE must be a regular, non-symlink file" >&2
      exit 2
    fi
    command -v age >/dev/null 2>&1 || { echo "age is required to restore encrypted backups" >&2; exit 127; }
    mkdir -m 700 "$restore_data_dir"
    restore_data_created=1
    age --decrypt --identity "$BACKUP_AGE_IDENTITY_FILE" \
      --output "$restore_data_dir/snapshot.tar" "$backup_dir/snapshot.tar.age"
    payload_files="$(tar -tf "$restore_data_dir/snapshot.tar" | LC_ALL=C sort)"
    expected_payload_files="$(printf 'SHA256SUMS\ndatabase.dump\nuploads.tar.gz')"
    if [ "$payload_files" != "$expected_payload_files" ]; then
      echo "encrypted backup payload has an unexpected file list" >&2
      exit 4
    fi
    if tar -tvf "$restore_data_dir/snapshot.tar" | awk 'substr($0, 1, 1) != "-" { found = 1 } END { exit !found }'; then
      echo "encrypted backup payload may contain only regular files" >&2
      exit 4
    fi
    tar -C "$restore_data_dir" --no-same-owner --no-same-permissions -xf "$restore_data_dir/snapshot.tar"
    for file in database.dump uploads.tar.gz SHA256SUMS; do
      if [ ! -f "$restore_data_dir/$file" ] || [ -L "$restore_data_dir/$file" ]; then
        echo "encrypted backup payload is incomplete or unsafe: $file" >&2
        exit 4
      fi
    done
    (
      cd "$restore_data_dir"
      sha256sum -c SHA256SUMS
    )
    restore_database_dump="$restore_data_dir/database.dump"
    restore_uploads_archive="$restore_data_dir/uploads.tar.gz"
    ;;
  3)
    if [ "$STORAGE_DRIVER" != "s3" ]; then
      echo "format 3 snapshots keep their uploads in S3; STORAGE_DRIVER=s3 is required" >&2
      exit 3
    fi
    if ! grep -qx 'encryption=age' "$backup_dir/MANIFEST"; then
      echo "unsupported encrypted backup format" >&2
      exit 3
    fi
    : "${S3_BACKUP_BUCKET:?S3_BACKUP_BUCKET is required to restore the uploads mirror}"
    uploads_mirror="$(awk -F= '$1 == "uploads_mirror" { print $2 }' "$backup_dir/MANIFEST")"
    if [ "$uploads_mirror" != "s3://$S3_BACKUP_BUCKET/uploads/" ]; then
      echo "snapshot names a different uploads mirror than S3_BACKUP_BUCKET: $uploads_mirror" >&2
      exit 3
    fi
    if [ ! -f "$backup_dir/snapshot.tar.age" ] || [ -L "$backup_dir/snapshot.tar.age" ]; then
      echo "backup is incomplete or unsafe: snapshot.tar.age is missing" >&2
      exit 3
    fi
    : "${BACKUP_AGE_IDENTITY_FILE:?BACKUP_AGE_IDENTITY_FILE is required for encrypted backups}"
    if [ ! -f "$BACKUP_AGE_IDENTITY_FILE" ] || [ -L "$BACKUP_AGE_IDENTITY_FILE" ]; then
      echo "BACKUP_AGE_IDENTITY_FILE must be a regular, non-symlink file" >&2
      exit 2
    fi
    command -v age >/dev/null 2>&1 || { echo "age is required to restore encrypted backups" >&2; exit 127; }
    mkdir -m 700 "$restore_data_dir"
    restore_data_created=1
    age --decrypt --identity "$BACKUP_AGE_IDENTITY_FILE" \
      --output "$restore_data_dir/snapshot.tar" "$backup_dir/snapshot.tar.age"
    payload_files="$(tar -tf "$restore_data_dir/snapshot.tar" | LC_ALL=C sort)"
    expected_payload_files="$(printf 'SHA256SUMS\ndatabase.dump\nuploads.manifest')"
    if [ "$payload_files" != "$expected_payload_files" ]; then
      echo "encrypted backup payload has an unexpected file list" >&2
      exit 4
    fi
    if tar -tvf "$restore_data_dir/snapshot.tar" | awk 'substr($0, 1, 1) != "-" { found = 1 } END { exit !found }'; then
      echo "encrypted backup payload may contain only regular files" >&2
      exit 4
    fi
    tar -C "$restore_data_dir" --no-same-owner --no-same-permissions -xf "$restore_data_dir/snapshot.tar"
    for file in database.dump uploads.manifest SHA256SUMS; do
      if [ ! -f "$restore_data_dir/$file" ] || [ -L "$restore_data_dir/$file" ]; then
        echo "encrypted backup payload is incomplete or unsafe: $file" >&2
        exit 4
      fi
    done
    (
      cd "$restore_data_dir"
      sha256sum -c SHA256SUMS
    )
    restore_database_dump="$restore_data_dir/database.dump"
    restore_uploads_manifest="$restore_data_dir/uploads.manifest"
    restore_uploads_mode=mirror
    ;;
  *)
    echo "unsupported backup format version" >&2
    exit 3
    ;;
esac

if [ "$restore_uploads_mode" = archive ]; then
if tar -tzf "$restore_uploads_archive" | grep -E '(^/|(^|/)\.\.(/|$))' >/dev/null 2>&1; then
  echo "uploads archive contains unsafe paths" >&2
  exit 4
fi
if tar -tvzf "$restore_uploads_archive" | awk 'substr($0, 1, 1) != "-" && substr($0, 1, 1) != "d" { found = 1 } END { exit !found }'; then
  echo "uploads archive may contain only regular files and directories" >&2
  exit 4
fi

mkdir -m 700 "$staging_dir"
staging_created=1
tar -C "$staging_dir" --no-same-owner --no-same-permissions -xzf "$restore_uploads_archive"
fi

if [ "$STORAGE_DRIVER" = "s3" ]; then
  mkdir -m 700 "$tombstone_stage"
  tombstone_stage_created=1
  aws --region "$S3_REGION" s3 sync "s3://$S3_DELETION_LEDGER_BUCKET/tombstones/" "$tombstone_stage" --only-show-errors
  python3 "$script_dir/apply-deletion-tombstones.py" \
    "$tombstone_stage" "$tombstone_stage/apply.sql" "$tombstone_stage/delete-objects"
fi

if [ -L "$UPLOAD_DIR" ]; then
  echo "UPLOAD_DIR must not be a symbolic link" >&2
  exit 2
fi
mkdir -p "$UPLOAD_DIR"
if [ -L "$UPLOAD_DIR" ]; then
  echo "UPLOAD_DIR must not be a symbolic link" >&2
  exit 2
fi

# A pg_restore newer than the server emits settings the server rejects (for
# example pg_restore 17+ against PostgreSQL 16 sends transaction_timeout), so
# refuse with a clear message before touching the database.
if command -v psql >/dev/null 2>&1; then
  client_major="$(pg_restore --version | sed -n 's/.* \([0-9][0-9]*\)\..*/\1/p' | head -n 1)"
  server_major="$(psql --no-psqlrc --tuples-only --no-align --dbname="$DATABASE_URL" \
    --command="SELECT current_setting('server_version_num')::int / 10000")"
  if [ -n "$client_major" ] && [ -n "$server_major" ] && [ "$client_major" -gt "$server_major" ]; then
    echo "pg_restore $client_major is newer than PostgreSQL server $server_major; install postgresql-client-$server_major and put it first on PATH" >&2
    exit 2
  fi
fi

# --single-transaction makes the drop-and-recreate all-or-nothing: any error
# rolls the database back to its pre-restore state instead of leaving it
# half-cleaned.
pg_restore \
  --clean \
  --if-exists \
  --no-owner \
  --no-privileges \
  --exit-on-error \
  --single-transaction \
  --dbname="$DATABASE_URL" \
  "$restore_database_dump"

case "$STORAGE_DRIVER" in
  local)
    # The extracted uploads already live in a sibling directory on the same
    # filesystem, so swap the directories with renames instead of deleting the
    # live files and copying over them.
    previous_uploads="$staging_parent/.onlineprorab-previous-uploads.$$"
    if [ -e "$previous_uploads" ] || [ -L "$previous_uploads" ]; then
      echo "previous uploads staging path already exists" >&2
      exit 2
    fi
    chmod "$(stat -c '%a' "$UPLOAD_DIR")" "$staging_dir"
    chown "$(stat -c '%u:%g' "$UPLOAD_DIR")" "$staging_dir" 2>/dev/null || true
    if mv "$UPLOAD_DIR" "$previous_uploads" 2>/dev/null; then
      if ! mv "$staging_dir" "$UPLOAD_DIR"; then
        mv "$previous_uploads" "$UPLOAD_DIR"
        echo "could not move restored uploads into place; original uploads were kept" >&2
        exit 5
      fi
      staging_created=0
      rm -rf "$previous_uploads"
    else
      # UPLOAD_DIR is a mount point (e.g. a Docker volume) and cannot be
      # renamed: fall back to replacing its contents in place.
      echo "UPLOAD_DIR cannot be renamed (mount point?); replacing its contents in place" >&2
      find "$UPLOAD_DIR" -mindepth 1 -maxdepth 1 -exec rm -rf {} +
      cp -a "$staging_dir"/. "$UPLOAD_DIR"/
    fi
    ;;
  s3)
    if [ "$restore_uploads_mode" = mirror ]; then
      # Bring the bucket to the mirror's contents, then remove whatever this
      # snapshot does not list. The mirror never deletes, so it holds a superset
      # of every snapshot; the manifest is what makes this a point in time.
      aws --region "$S3_REGION" s3 sync "s3://$S3_BACKUP_BUCKET/uploads/" \
        "s3://$S3_BUCKET" --delete --only-show-errors
      # `s3api list-objects-v2` is unusable on the production host (that AWS
      # CLI build fails with "badly formed help string" for both list-objects
      # commands), so the text listing is the source here too.
      aws --region "$S3_REGION" s3 ls --recursive "s3://$S3_BUCKET" > "$tombstone_stage/restored-listing.txt"
      mkdir -m 700 "$tombstone_stage/prune-objects"
      python3 "$script_dir/s3-prune-plan.py" "$restore_uploads_manifest" "$tombstone_stage/restored-listing.txt" "$tombstone_stage/prune-objects"
      for prune_batch in "$tombstone_stage"/prune-objects/*.json; do
        case "$prune_batch" in *.response.json) continue ;; esac
        [ -f "$prune_batch" ] || continue
        prune_response="${prune_batch%.json}.response.json"
        aws --region "$S3_REGION" s3api delete-objects \
          --bucket "$S3_BUCKET" \
          --delete "file://$prune_batch" \
          --output json > "$prune_response"
        python3 - "$prune_response" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as response_file:
    response = json.load(response_file)
if response.get("Errors"):
    raise SystemExit(f"S3 refused to remove objects outside the snapshot: {response['Errors']}")
PY
      done
    else
      aws --region "$S3_REGION" s3 sync "$staging_dir" "s3://$S3_BUCKET" --delete --only-show-errors
    fi
    psql --no-psqlrc --set=ON_ERROR_STOP=1 --dbname="$DATABASE_URL" --file="$tombstone_stage/apply.sql"
    psql --no-psqlrc --set=ON_ERROR_STOP=1 --tuples-only --no-align --dbname="$DATABASE_URL" \
      --command="SELECT encode(convert_to(storage_path, 'UTF8'), 'hex') FROM file_storage_deletions ORDER BY storage_path" \
      > "$tombstone_stage/pending-storage-deletions.hex"
    python3 "$script_dir/apply-deletion-tombstones.py" --apply-outbox \
      "$tombstone_stage/pending-storage-deletions.hex" \
      "$tombstone_stage/recovery-tombstones" \
      "$tombstone_stage/delete-objects" \
      "$tombstone_stage/complete-outbox.sql"
    if find "$tombstone_stage/recovery-tombstones/objects" -type f -print -quit | grep -q .; then
      aws --region "$S3_REGION" s3 sync \
        "$tombstone_stage/recovery-tombstones/objects" \
        "s3://$S3_DELETION_LEDGER_BUCKET/tombstones/objects/" \
        --only-show-errors
    fi
    for delete_batch in "$tombstone_stage"/delete-objects/*.json; do
      if [ ! -f "$delete_batch" ]; then
        continue
      fi
      response_file="${delete_batch%.json}.response.json"
      aws --region "$S3_REGION" s3api delete-objects \
        --bucket "$S3_BUCKET" \
        --delete "file://$delete_batch" \
        --output json > "$response_file"
      python3 - "$response_file" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as response_file:
    response = json.load(response_file)
if response.get("Errors"):
    raise SystemExit(f"S3 reported failed tombstone object deletions: {response['Errors']}")
PY
    done
    psql --no-psqlrc --set=ON_ERROR_STOP=1 --dbname="$DATABASE_URL" --file="$tombstone_stage/complete-outbox.sql"
    ;;
esac

rm -rf "$staging_dir"
staging_created=0
if [ "${backup_download_created:-0}" -eq 1 ]; then
  rm -rf "$backup_download_dir"
  backup_download_created=0
fi
if [ "${restore_data_created:-0}" -eq 1 ]; then
  rm -rf "$restore_data_dir"
  restore_data_created=0
fi
if [ "${tombstone_stage_created:-0}" -eq 1 ]; then
  rm -rf "$tombstone_stage"
  tombstone_stage_created=0
fi
trap - EXIT HUP INT TERM
echo "restore completed"
