#!/bin/sh
set -eu

: "${DATABASE_URL:?DATABASE_URL is required}"
UPLOAD_DIR="${UPLOAD_DIR:-/data/uploads}"
BACKUP_DIR="${BACKUP_DIR:-/var/backups/onlineprorab}"
RETENTION_DAYS="${RETENTION_DAYS:-14}"
STORAGE_DRIVER="${STORAGE_DRIVER:-local}"
APP_ENV="${APP_ENV:-development}"
S3_BACKUP_BUCKET="${S3_BACKUP_BUCKET:-}"
BACKUP_AGE_RECIPIENTS_FILE="${BACKUP_AGE_RECIPIENTS_FILE:-}"
BACKUP_METRIC_NAMESPACE="${BACKUP_METRIC_NAMESPACE:-}"
# Touched only when a backup finishes. The watchdog reads its timestamp, so a
# run that dies halfway leaves the marker stale and gets reported, which is
# the failure mode that used to pass unnoticed.
BACKUP_SUCCESS_MARKER="${BACKUP_SUCCESS_MARKER:-}"

case "$APP_ENV" in
  staging|production)
    if [ "$STORAGE_DRIVER" != "s3" ]; then
      echo "STORAGE_DRIVER=s3 is required for staging and production backups" >&2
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
    : "${S3_BACKUP_BUCKET:?S3_BACKUP_BUCKET is required when STORAGE_DRIVER=s3}"
    if [ "$S3_BUCKET" = "$S3_BACKUP_BUCKET" ] || \
      [ "$S3_BUCKET" = "$S3_DELETION_LEDGER_BUCKET" ] || \
      [ "$S3_BACKUP_BUCKET" = "$S3_DELETION_LEDGER_BUCKET" ]; then
      echo "S3_BUCKET, S3_DELETION_LEDGER_BUCKET, and S3_BACKUP_BUCKET must be different" >&2
      exit 2
    fi
    : "${BACKUP_AGE_RECIPIENTS_FILE:?BACKUP_AGE_RECIPIENTS_FILE is required when STORAGE_DRIVER=s3}"
    case "$APP_ENV" in
      staging|production)
        : "${BACKUP_METRIC_NAMESPACE:?BACKUP_METRIC_NAMESPACE is required for monitored S3 backups}"
        ;;
    esac
    command -v aws >/dev/null 2>&1 || { echo "AWS CLI is required when STORAGE_DRIVER=s3" >&2; exit 127; }
    command -v age >/dev/null 2>&1 || { echo "age is required for encrypted S3 backups" >&2; exit 127; }
    if [ ! -f "$BACKUP_AGE_RECIPIENTS_FILE" ] || [ -L "$BACKUP_AGE_RECIPIENTS_FILE" ]; then
      echo "BACKUP_AGE_RECIPIENTS_FILE must be a regular, non-symlink file" >&2
      exit 2
    fi
    ;;
  *) echo "STORAGE_DRIVER must be local or s3" >&2; exit 2 ;;
esac

script_dir="$(CDPATH= cd "$(dirname "$0")" && pwd)"
. "$script_dir/safe-path.sh"
UPLOAD_DIR="$(safe_directory_path "$UPLOAD_DIR" UPLOAD_DIR)"
BACKUP_DIR="$(safe_directory_path "$BACKUP_DIR" BACKUP_DIR)"
case "$BACKUP_DIR/" in
  "$UPLOAD_DIR/"* ) echo "BACKUP_DIR and UPLOAD_DIR must be separate directories" >&2; exit 2 ;;
esac
case "$UPLOAD_DIR/" in
  "$BACKUP_DIR/"* ) echo "BACKUP_DIR and UPLOAD_DIR must be separate directories" >&2; exit 2 ;;
esac

case "$RETENTION_DAYS" in
  ''|*[!0-9]*) echo "RETENTION_DAYS must be a non-negative integer" >&2; exit 2 ;;
esac

command -v pg_dump >/dev/null 2>&1 || { echo "pg_dump is required" >&2; exit 127; }
command -v tar >/dev/null 2>&1 || { echo "tar is required" >&2; exit 127; }
command -v sha256sum >/dev/null 2>&1 || { echo "sha256sum is required" >&2; exit 127; }

mkdir -p "$BACKUP_DIR"
timestamp="$(date -u +%Y%m%dT%H%M%SZ)"
final_dir="$BACKUP_DIR/$timestamp"
tmp_dir="$BACKUP_DIR/.${timestamp}.tmp.$$"
if [ -e "$final_dir" ] || [ -L "$final_dir" ]; then
  echo "backup already exists for this timestamp" >&2
  exit 2
fi

cleanup() {
  if [ "${tmp_created:-0}" -eq 1 ]; then
    rm -rf "$tmp_dir"
  fi
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

umask 077
mkdir -m 700 "$tmp_dir"
tmp_created=1

pg_dump \
  --format=custom \
  --no-owner \
  --no-privileges \
  --file="$tmp_dir/database.dump" \
  "$DATABASE_URL"

case "$STORAGE_DRIVER" in
  local)
    if [ -d "$UPLOAD_DIR" ]; then
      if find "$UPLOAD_DIR" ! -type d ! -type f -print -quit | grep -q .; then
        echo "UPLOAD_DIR may contain only regular files and directories" >&2
        exit 2
      fi
      tar -C "$UPLOAD_DIR" -czf "$tmp_dir/uploads.tar.gz" .
    else
      empty_dir="$tmp_dir/empty-uploads"
      mkdir -p "$empty_dir"
      tar -C "$empty_dir" -czf "$tmp_dir/uploads.tar.gz" .
      rmdir "$empty_dir"
    fi
    (
      cd "$tmp_dir"
      sha256sum database.dump uploads.tar.gz > SHA256SUMS
    )
    cat > "$tmp_dir/MANIFEST" <<EOF
created_at_utc=$timestamp
format_version=1
postgres_format=custom
uploads_format=tar.gz
EOF
    ;;
  s3)
    # Uploads are never copied onto this host.
    #
    # They used to be: every run downloaded the whole bucket into BACKUP_DIR and
    # built the archive there. BACKUP_DIR is a 512 MB tmpfs — RAM, so that the
    # plaintext never touches a disk — and the archive is a second copy, so the
    # real ceiling was about 250 MB of uploads. Past it the backup failed, and a
    # failed backup stops deployments, because the deploy refuses to ship a
    # release that may migrate the database without a fresh snapshot. One
    # project's 5 GB quota was enough to reach it.
    #
    # Instead the objects are mirrored inside S3, which the server does without
    # sending anything here, and the snapshot records which keys existed at this
    # moment. Only the database dump is staged, and that is a few megabytes.
    # The mirror deliberately never deletes: a restore takes exactly the keys
    # its own manifest lists, so an older snapshot stays restorable even after
    # the files it names are gone from the live bucket.
    aws --region "$S3_REGION" s3 sync "s3://$S3_BUCKET" \
      "s3://$S3_BACKUP_BUCKET/uploads/" --only-show-errors
    # `s3api list-objects-v2` is unusable on the production host: that build of
    # the AWS CLI fails with "badly formed help string" for both list-objects
    # commands while the rest of it works. `s3 ls --recursive` paginates the
    # same way and prints "date time size key"; the pattern below is anchored
    # on the date, time and size, so everything after them stays the key.
    #
    # One line per object, "<size> <key>", sorted. This is what makes a
    # snapshot a point in time: the objects live in a mirror that never
    # deletes, and the manifest says which of them this snapshot covers.
    aws --region "$S3_REGION" s3 ls --recursive "s3://$S3_BUCKET" > "$tmp_dir/uploads-listing.txt"
    sed -nE 's#^[0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2} +([0-9]+) (.+)$#\1 \2#p' \
      "$tmp_dir/uploads-listing.txt" | grep -v '/$' | LC_ALL=C sort > "$tmp_dir/uploads.manifest"
    # A manifest that came out short would restore some of the uploads and
    # delete the rest, and a pipeline's exit status would not show it, so the
    # count is compared with the listing it was built from.
    listed_objects="$(grep -c -v '/$' "$tmp_dir/uploads-listing.txt" || true)"
    recorded_objects="$(wc -l < "$tmp_dir/uploads.manifest")"
    if [ "${listed_objects:-0}" -ne "${recorded_objects:-0}" ]; then
      echo "uploads manifest covers $recorded_objects of $listed_objects objects; refusing to write a partial snapshot" >&2
      exit 1
    fi
    rm -f "$tmp_dir/uploads-listing.txt"
    (
      cd "$tmp_dir"
      sha256sum database.dump uploads.manifest > SHA256SUMS
      tar -cf snapshot.tar database.dump uploads.manifest SHA256SUMS
    )
    age --encrypt --recipients-file "$BACKUP_AGE_RECIPIENTS_FILE" \
      --output "$tmp_dir/snapshot.tar.age" "$tmp_dir/snapshot.tar"
    rm -f "$tmp_dir/database.dump" "$tmp_dir/uploads.manifest" "$tmp_dir/SHA256SUMS" "$tmp_dir/snapshot.tar"
    cat > "$tmp_dir/MANIFEST" <<EOF
created_at_utc=$timestamp
format_version=3
snapshot_format=tar
encryption=age
uploads_mirror=s3://$S3_BACKUP_BUCKET/uploads/
EOF
    ;;
esac

chmod -R go-rwx "$tmp_dir"
mv "$tmp_dir" "$final_dir"
trap - EXIT HUP INT TERM

backup_reference="$final_dir"
if [ "$STORAGE_DRIVER" = "s3" ]; then
  archive_host="$(hostname 2>/dev/null | tr -cd 'A-Za-z0-9-')"
  [ -n "$archive_host" ] || archive_host=unknown
  archive_id="$timestamp-$archive_host-$$"
  archive_prefix="s3://$S3_BACKUP_BUCKET/snapshots/$archive_id"
  aws --region "$S3_REGION" s3 cp "$final_dir/snapshot.tar.age" \
    "$archive_prefix/snapshot.tar.age" --only-show-errors
  aws --region "$S3_REGION" s3 cp "$final_dir/MANIFEST" \
    "$archive_prefix/MANIFEST" --only-show-errors
  case "$APP_ENV" in
    staging|production)
      backup_metric_data="$(printf '{"MetricName":"BackupSucceeded","Dimensions":[{"Name":"Environment","Value":"%s"}],"Value":1,"Unit":"Count"}' "$APP_ENV")"
      aws --region "$S3_REGION" cloudwatch put-metric-data \
        --namespace "$BACKUP_METRIC_NAMESPACE" \
        --metric-data "$backup_metric_data"
      ;;
  esac
  backup_reference="$archive_prefix/"
fi

for snapshot_dir in "$BACKUP_DIR"/*; do
  [ -d "$snapshot_dir" ] || continue
  [ ! -L "$snapshot_dir" ] || continue
  snapshot_name="${snapshot_dir##*/}"
  case "$snapshot_name" in
    [0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z) ;;
    *) continue ;;
  esac
  find "$snapshot_dir" -maxdepth 0 -mtime "+$RETENTION_DAYS" -exec rm -rf {} \;
done

# The marker is world-readable on purpose: the watchdog container mounts this
# directory read-only and runs as an unprivileged user of its own.
if [ -n "$BACKUP_SUCCESS_MARKER" ]; then
  marker_dir="${BACKUP_SUCCESS_MARKER%/*}"
  if [ "$marker_dir" != "$BACKUP_SUCCESS_MARKER" ] && [ ! -d "$marker_dir" ]; then
    mkdir -p "$marker_dir" || echo "could not create $marker_dir for the backup marker" >&2
  fi
  # Publish only the timestamp. Keep storage identifiers out of the container.
  if date -u '+%Y-%m-%dT%H:%M:%SZ' > "$BACKUP_SUCCESS_MARKER.tmp" &&
     chmod 0644 "$BACKUP_SUCCESS_MARKER.tmp" &&
     mv -f "$BACKUP_SUCCESS_MARKER.tmp" "$BACKUP_SUCCESS_MARKER"; then
    :
  else
    echo "could not write the backup success marker $BACKUP_SUCCESS_MARKER" >&2
    exit 1
  fi
fi

printf '%s\n' "$backup_reference"
