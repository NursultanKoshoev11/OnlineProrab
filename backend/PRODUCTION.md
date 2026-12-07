# STROY Backend Production Checklist

This checklist tracks the minimum work required before a real public release.

## Required environment variables

- `APP_ENV=production`
- `HTTP_ADDR=:8080`
- `DATABASE_URL=postgres://...?sslmode=verify-full`
- Production PostgreSQL must present a certificate whose SAN matches the database hostname in `DATABASE_URL`; install its trusted CA at `/etc/onlineprorab/postgres-ca.crt` on the API host. The production Compose file mounts this CA read-only into the API container.
- `JWT_SECRET=<strong random secret>`
- `ACCESS_TOKEN_TTL_MINUTES=60`
- `CORS_ALLOWED_ORIGINS=https://stroy.com.kg`
- `TRUSTED_PROXY_CIDRS=<reverse proxy source IP or narrow CIDR>`
- `STORAGE_DRIVER=s3`
- `S3_REGION=<bucket-region>`
- `S3_BUCKET=<private-bucket>`
- `S3_DELETION_LEDGER_BUCKET=<separate-private-bucket>`
- `API_LOG_GROUP=/onlineprorab/production/api` (CloudFormation `ApiLogGroupName` output)
- `S3_BACKUP_BUCKET=<separate-private-backup-archive-bucket>` for encrypted S3 backup archives
- `BACKUP_AGE_RECIPIENTS_FILE=<public-age-recipient-list>` for encrypted S3 backups
- `BACKUP_AGE_IDENTITY_FILE=<restore-only-private-age-identity>` for encrypted restore
- AWS credentials from an IAM workload role, or `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` (plus `AWS_SESSION_TOKEN` for temporary credentials)
- `UPLOAD_DIR=/data/uploads` (legacy volume used by the migration tool)
- `MAX_UPLOAD_MB=10`
- `APP_MIN_SUPPORTED_VERSION` (default empty) is the oldest mobile release the API still serves, for example `1.0.8`. `GET /api/v1/app/version` publishes it, cached for five minutes, and the app compares it with its own version at startup: a build below the floor is replaced by a single "Нужно обновить приложение" screen with a button to the store. Leave it empty — the normal state — and nobody is ever asked to update. Set it only to retire a build that can no longer work with the server, raise it one release at a time, and never set it to a version that is not yet live in both stores, because that locks out every user at once. The app fails open: no signal, a timeout, an unreadable answer or a version it cannot parse all leave the app working.

O!Dengi payments remain disabled unless `OBANK_ENABLED=true`. Never put merchant credentials in the mobile app or website JavaScript. Live customer payments require live merchant credentials, the bank-confirmed production API URL, and `OBANK_TEST=false`. The documented, account-restricted sandbox verification mode may temporarily run on the production API; follow [`OBANK.md`](OBANK.md) and disable it immediately after testing.
- `SMS_PROVIDER=twilio` or `nikita`; supply that provider's credentials below.
- `SMS_DAILY_LIMIT` (default 300) caps login SMS delivered through the provider in any 24 hours; reaching it logs `sms_daily_limit_reached` (ERROR) and returns 503. Provider failures log `sms_delivery_failed`.
- Login SMS go only to Kyrgyz **mobile** numbers: `+996` followed by nine digits whose three-digit operator block is one of the 60 blocks allocated to Beeline, O! and MEGA (`backend/internal/phone/kyrgyz.go`). A landline number has nine digits too and can never receive an SMS, so the block list is the only thing that keeps the provider balance from being spent on messages that never arrive; a foreign number costs several times as much and the service has no customers abroad. Both are refused with 400 before anything is sent, and the same rule gates project invitations, because an invitee who cannot receive a code can never accept.
- `SMS_EXTRA_MOBILE_BLOCKS` (default empty) adds three-digit blocks to that list, for example `SMS_EXTRA_MOBILE_BLOCKS=991,992`. The regulator allocates a new block once or twice a year, and this setting makes one work after a restart instead of after a release. Every number turned away for an unknown block logs `sms_non_mobile_block_rejected` with the block and no subscriber number, so a missing allocation shows up in the logs rather than in a complaint.
- For Twilio: `TWILIO_ACCOUNT_SID`, `TWILIO_API_KEY_SID`, `TWILIO_API_KEY_SECRET`, and exactly one of `TWILIO_FROM` or `TWILIO_MESSAGING_SERVICE_SID`.
- For Nikita: `NIKITA_LOGIN`, `NIKITA_PASSWORD`, and `NIKITA_SENDER`; `NIKITA_API_URL` must be `https://smspro.nikita.kg/api/message` in staging/production.

Generate `JWT_SECRET` with `openssl rand -hex 32` and store it directly in the host's secret configuration. The API refuses missing secrets, known placeholders, short values, low observed byte entropy, repeated patterns, and long sequential character runs in staging and production.
Malformed boolean/integer settings and values that overflow duration or upload-size conversions stop startup with a sanitized configuration error; the process does not panic or echo the rejected value into logs.

## Staging environment

- Set `APP_ENV=staging` explicitly. Staging does not load values from a local `.env` file.
- Use a `DATABASE_URL` with `sslmode=verify-full` in staging and production; the API rejects connections that do not verify every database host's certificate and hostname.
- Set `STORAGE_DRIVER=s3`, `S3_REGION`, `S3_BUCKET`, and `S3_DELETION_LEDGER_BUCKET` for Amazon S3. The uploads and deletion ledger buckets must be separate. The application uses AWS SDK region-based endpoints and the standard AWS credential chain; custom S3 endpoints are not supported. Prefer an IAM role for the workload. For a host without AWS workload identity, use a dedicated, least-privilege IAM access key injected through `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`; never put credentials in the image or source control. Readiness checks the database and both buckets.
- Provision separate private uploads, deletion-ledger, and backup-archive buckets per environment with [`onlineprorab-storage.yaml`](../deploy/aws/onlineprorab-storage.yaml), following [`deploy/aws/README.md`](../deploy/aws/README.md). The template enables all S3 Block Public Access settings, Bucket owner enforced object ownership, SSE-S3 encryption, and HTTPS-only bucket access, and cleanup of incomplete multipart uploads after seven days. Attach `ApplicationStoragePolicyArn` to the API role; it permits app object access, multipart aborts, and tombstone writes only. Attach `BackupWriterPolicyArn` to the scheduled backup runner, and `BackupArchiveReadPolicyArn`, `StorageRecoveryPolicyArn`, and `DeletionJournalReadPolicyArn` to a separate recovery identity. The recovery policy can append object tombstones during restore before deleting queued upload objects.
- The API serves objects only after its existing project authorization check and never publishes object URLs or public ACLs. If using SSE-KMS instead of the template's SSE-S3 default, the KMS key policy must also allow the workload principal to use the key.
- Leave S3 versioning disabled until account deletion permanently removes every noncurrent version within the applicable deletion window. S3 delete markers alone do not erase old versions. If versioning is enabled later, configure and verify a lifecycle rule that permanently expires noncurrent versions.
- Configure `SMS_PROVIDER=twilio` or `SMS_PROVIDER=nikita` with valid provider credentials. Staging startup fails closed if SMS is unavailable. In staging and production, `NIKITA_API_URL` is restricted to `https://smspro.nikita.kg/api/message`; SMS clients refuse redirects so provider secrets or login codes cannot be replayed to another host.
- If staging must be tested without sending SMS, configure `STAGING_TEST_SMS_PHONE` and `STAGING_TEST_SMS_CODE` together. The fixed code is accepted only for that normalized phone in `APP_ENV=staging`, is never returned by the API, and is rejected in production. Other phones still require a working SMS provider.
- Keep the staging database and upload volume separate from production. Do not reuse production data for test-code login.
- Keep `DEV_SMS_CODE_ENABLED`, `REVIEW_ONLY_MODE`, and `NIKITA_TEST_MODE` disabled. The staging Compose file pins them off even if the host environment tries to enable them.
- Set `CORS_ALLOWED_ORIGINS` to the exact HTTPS origins used by the staging client.
- The API adds `Strict-Transport-Security: max-age=31536000` in staging and production. The HTTPS-terminating proxy must preserve this response header so browsers receive it over TLS.
- Set `TRUSTED_PROXY_CIDRS` to the exact IP addresses or narrow CIDRs of proxies that connect to the API container. The API trusts `X-Forwarded-For` only when `RemoteAddr` belongs to one of these networks; direct requests cannot spoof the limiter's client IP.
- SMS request quotas are 6 attempts per phone per hour, plus 30 per client IP per hour. Code verification is limited to 10 attempts per phone and 30 per client IP per 15 minutes. These counters include failed delivery/verification attempts and reserve each request before it reaches the SMS provider or code handler.
- Login abuse records retain the normalized phone number and client IP for 7 days. SMS-code records are retained until 24 hours after expiry. The API prunes these records every 6 hours in batches; a failed or timed-out cleanup is retried within 15 minutes, and a large backlog is drained over successive batches.

For local development, the fixed `dev_code` response is disabled by default. To opt in, set `DEV_SMS_CODE_ENABLED=true` and bind `HTTP_ADDR` to `127.0.0.1` or `localhost`.

## Production readiness status

### Done

- The private AWS storage stack, EC2 IAM policies, S3 upload migration, and verified PostgreSQL TLS are provisioned. The production Compose configuration connects through the existing `stroy_default` network and mounts the PostgreSQL CA from `/etc/onlineprorab/postgres-ca.crt`. Keep the original upload volume until the restore drill is complete.
- Repository-side deployment hardening: every API deploy is gated on an encrypted pre-deployment backup (`onlineprorab-backup.service`); Go formatting, vet and race tests run on a GitHub-hosted runner instead of the production runner; deploy, recovery and rescue workflows keep SSH keys in a per-job `$RUNNER_TEMP` directory and share the `production-api` concurrency group; old releases and unused `stroy-api:<sha>` images are pruned after a successful deploy; `restore.sh` restores PostgreSQL in a single transaction, refuses to run while an API container is up, and swaps local uploads with renames; staging containers and services use `-staging` names so they cannot replace production containers on `stroy_default`.

### Pending

1. Verify CloudWatch receives JSON logs from the production API. The log group retains events for 30 days. Confirm the SNS subscription so error and missed-backup alerts reach the operator.
2. Install and enable the daily encrypted S3 backup timer on the production runner, confirm its missed-backup alarm, and complete a PostgreSQL + S3 restore drill in staging with a dedicated recovery uploads bucket and database. Keep the age identity in the separate recovery secret store and use encrypted local backup storage.
3. Complete an auth-to-project smoke test with the configured production SMS provider.
4. Run mobile release builds and test the full flow on real Android and iOS devices.
5. Keep deletion-ledger read access restricted to recovery operators, then run the S3 restore drill below to verify tombstones remove accounts, file metadata, and queued upload objects before traffic resumes.
6. Before live O!Dengi payments, obtain merchant credentials and the confirmed live API URL, complete staging payment/callback reconciliation, and approve refund terms and the store-billing approach.

### External setup still required

These items live outside the repository and cannot be verified by CI:

- External uptime monitoring for `https://api.stroy.com.kg/health` and `/ready` (CloudWatch Logs cannot detect a host outage).
- The Caddy configuration is not in the repository. Caddy must join both `stroy_default` (API `stroy-api:8080`, billing `stroy-obank-billing`) and `stroy-website_default` (website `stroy-website:80`), and must preserve the API's HSTS header. Keep a reviewed copy of the Caddyfile with the server runbook.
- The sudoers rule that lets the deploy user run exactly `/usr/bin/systemctl start --wait onlineprorab-backup.service` (see the pre-deployment backup section); without it every deploy fails closed.
- Restrict the Firebase API keys (Android/iOS app and API restrictions) and enable Firebase App Check.
- Review S3 Block Public Access at the account level and audit the IAM roles/users attached to the API, backup and recovery identities against the least-privilege policies from the storage stack.
- `REVIEW_ONLY_MODE` must be `false` (and a real `SMS_PROVIDER` configured) before the public launch.

## Application logs

- Staging and production write one JSON record per event to standard output. HTTP request records include request ID, method, the matched route pattern, status, response bytes, and duration; path values, request bodies, query strings, and client IP addresses are omitted.
- Startup, SMS, storage, database, and HTTP 5xx failures use the JSON `ERROR` level with stable event names and separate fields; expected retries and partial-provider results use `WARN`. Alert rules can filter on `level` and the event name instead of parsing formatted log text.
- Development keeps readable text logs.
- Production Compose sends JSON container logs to the environment's CloudWatch log group with non-blocking delivery, so CloudWatch backpressure does not block API stdout. Docker may drop new log messages if its 4 MB per-container buffer fills during a prolonged CloudWatch outage. CloudWatch retains production log events for 30 days by default; set `ApiLogRetentionDays` explicitly when deploying if a different approved retention period is required. A metric filter counts `ERROR` records and sends an SNS email when at least one arrives in a five-minute window. Keep an independent external check for `/health` and `/ready`, since missing API logs are not treated as an application error.

## PostgreSQL and uploaded-file backups

`scripts/backup.sh` backs up PostgreSQL and the upload files. Set `APP_ENV=production`, `STORAGE_DRIVER=s3`, `S3_REGION`, `S3_BUCKET`, `S3_DELETION_LEDGER_BUCKET`, `S3_BACKUP_BUCKET`, `BACKUP_METRIC_NAMESPACE` from the CloudFormation `BackupMetricNamespace` output, and `BACKUP_AGE_RECIPIENTS_FILE`; the script rejects local-storage backups for staging/production. The host must have the AWS CLI, age, and AWS credentials from its standard credential chain. Attach `BackupWriterPolicyArn`, which grants read-only access to uploaded objects, write access under `snapshots/` and `uploads/` in the separate archive bucket with listing limited to the `uploads/` prefix, and metric writes limited to the environment's CloudWatch namespace. An environment created before the uploads mirror existed needs its stack updated, or the backup fails with AccessDenied. The uploaded objects are never copied onto the backup host. They are mirrored inside S3 with a server-side `s3 sync` into `s3://$S3_BACKUP_BUCKET/uploads/`, and the snapshot records which keys existed at that moment in a `uploads.manifest` file of `<size> <key>` lines. The script writes `snapshot.tar.age`, which encrypts the database dump, that manifest, and their checksums to the public age recipients, then uploads only that encrypted snapshot and its own `MANIFEST` to a unique `s3://$S3_BACKUP_BUCKET/snapshots/<timestamp-host-pid>/` path. Downloading the whole uploads bucket and archiving it in `BACKUP_DIR` is what the earlier format did, and because `BACKUP_DIR` is a small tmpfs it put a hard ceiling of a few hundred megabytes on total uploads: past it the backup failed, and a failed backup blocks every deploy. The mirror removes that ceiling and makes each run incremental. The mirror deliberately never deletes, so a snapshot stays restorable after the files it names are gone from the live bucket; its lifecycle rule expires only superseded versions. It publishes a success heartbeat only after both archive objects upload; failure to publish the heartbeat makes the service fail. The storage stack alarms and emails after two consecutive 24-hour periods without a heartbeat. Production stack creation requires `BackupAlertEmail`; confirm its SNS subscription before enabling the timer. Keep the matching private identity only in a separate restore secret store. Plaintext staging files exist temporarily while the snapshot is assembled, so put `BACKUP_DIR` on encrypted storage with operator-only access. Local-storage backup remains an unencrypted development path. S3 lifecycle rules retain current archive snapshots for `BackupArchiveRetentionDays` (180 days by default) and expire old object versions after 30 additional days. Deletion tombstones have no expiration rule, so deleted accounts and files remain protected from resurrection by every retained backup.

The repository includes a systemd scheduler in [`deploy/systemd`](../deploy/systemd). It runs every six hours (02:00, 08:00, 14:00 and 20:00 UTC) with up to 15 minutes of jitter and catches up once after host downtime, so losing the host loses at most about six hours of data. Keep `RETENTION_DAYS` low enough that the local encrypted copies fit the backup tmpfs; each snapshot is now a database dump plus a key list rather than a copy of every upload, so it is a few megabytes. The API deployment workflow installs the matching backup and path-validation scripts into each managed release so the timer follows the current release symlink. The service runs as the unprivileged `onlineprorab-backup` account, uses a private environment file, and allows writes only to its private state directory and the encrypted backup directory. Install the AWS CLI, `age`, `postgresql-client` with a `pg_dump` version compatible with the production server, `tar`, `coreutils`, and `acl` on the runner. Give that host network access to PostgreSQL and an AWS identity limited to `BackupWriterPolicyArn`; when colocating the runner with the API, use a dedicated least-privilege IAM user for the backup service instead of adding backup permissions to the API role.

Create `/etc/onlineprorab/backup.env` from [`deploy/systemd/backup.env.example`](../deploy/systemd/backup.env.example), replace all placeholders, and keep it root-owned with mode 0600. It sets `APP_ENV=production` and `STORAGE_DRIVER=s3`; set `DEPLOY_PATH` to the exact canonical API deployment root configured as `API_DEPLOY_PATH`, and set the production database URL, actual S3 bucket names, and `BACKUP_METRIC_NAMESPACE` from the CloudFormation outputs. Do not set `BACKUP_DIR` or `UPLOAD_DIR`; the systemd service pins these paths to its encrypted backup mount and private state directory. Include `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` only when using the dedicated IAM user; do not copy the API's broader credentials. Install the public age recipients file as root-owned and readable by the backup group. Keep the matching private age identity in a separate recovery secret store.

Create the `onlineprorab-backup` system account. Grant it search-only access to the deployment root and releases directory, then set a default read/traverse ACL on new releases so it can read the deployed scripts without joining the Docker-capable deploy group. For example, after setting `DEPLOY_PATH` to the configured root, run `setfacl -m u:onlineprorab-backup:--x "$DEPLOY_PATH" "$DEPLOY_PATH/releases"` and `setfacl -m d:u:onlineprorab-backup:r-x "$DEPLOY_PATH/releases"` before the next API deployment. Mount an encrypted filesystem at `/var/backups` before creating `/var/backups/onlineprorab`; make that directory owned by the backup account and mode 0700. Confirm `/var/backups` is a mount point and `findmnt -T /var/backups/onlineprorab` reports the intended encrypted filesystem before enabling the timer. The unit requires the mount and is skipped if `/var/backups` is not mounted. It uses `/var/lib/onlineprorab-backup/empty-uploads` only to satisfy the script's path checks because S3 mode reads uploaded files from S3. Install the two unit files from `deploy/systemd` into `/etc/systemd/system`, run `systemctl daemon-reload`, start `onlineprorab-backup.service` once, and confirm the encrypted snapshot and manifest reached the archive bucket and that the CloudWatch heartbeat was emitted. Confirm the SNS email subscription, then enable `onlineprorab-backup.timer` with `systemctl enable --now onlineprorab-backup.timer`. Review failures with `journalctl -u onlineprorab-backup.service`; the CloudWatch alarm covers missed daily S3 backups while external monitoring covers API health and errors.

**Pre-deployment backup (required before every API deploy).** The API applies schema migrations on startup and an image rollback does not undo them, so `deploy-remote.sh` runs `sudo -n /usr/bin/systemctl start --wait onlineprorab-backup.service` (bounded to 30 minutes) before it replaces the running container. It checks that the unit finished with `Result=success` and `ConditionResult=yes`, and it aborts the deploy without touching the running release otherwise. Rollbacks skip this step. Before merging a release that includes this gate, install the backup unit as described above and grant the deploy user exactly this one command, for example with `visudo -f /etc/sudoers.d/stroy-deploy-backup`:

```text
<deploy-user> ALL=(root) NOPASSWD: /usr/bin/systemctl start --wait onlineprorab-backup.service
```

Verify it as the deploy user with `sudo -n /usr/bin/systemctl start --wait onlineprorab-backup.service` and confirm a new encrypted snapshot reached the archive bucket. Without this rule every API deployment fails closed.

The daily timer runs online: `pg_dump` captures a consistent database snapshot, then the script syncs the S3 uploads bucket. Random upload keys and the permanent deletion journal/outbox protect deleted accounts and files from being restored during that gap. An upload committed after the database snapshot may leave an extra unreferenced object in the archive; the API cannot serve objects without matching database metadata. If an exact cross-store point-in-time archive is required, quiesce API writes and the storage-deletion worker for a manually run backup. During restore, account tombstones delete file metadata first; database deletion-outbox paths are copied into the permanent object journal and removed from S3 before the restore command succeeds. Copy completed encrypted snapshots to an independent protected location. The restore identity should not be available to the backup host; keep a recovery copy outside the deployment account and test it periodically.

Generate the private identity on the recovery system, protect it as a secret, and copy only the public recipient file to the backup host:

```bash
age-keygen -o /secure/recovery/onlineprorab-backup.agekey
age-keygen -y /secure/recovery/onlineprorab-backup.agekey \
  > /etc/onlineprorab/backup-age-recipients.txt
chmod 600 /secure/recovery/onlineprorab-backup.agekey
```

Keep old private identities until every backup encrypted to their recipients has expired. A recipient file can contain several public keys during key rotation so new snapshots remain decryptable by both recovery identities.

```bash
STORAGE_DRIVER=s3 \
APP_ENV=production \
S3_REGION=us-east-1 \
S3_BUCKET=onlineprorab-staging-uploads \
S3_DELETION_LEDGER_BUCKET=onlineprorab-staging-deletions \
S3_BACKUP_BUCKET=onlineprorab-staging-backups \
BACKUP_AGE_RECIPIENTS_FILE=/etc/onlineprorab/backup-age-recipients.txt \
BACKUP_DIR=/var/backups/onlineprorab \
UPLOAD_DIR=/tmp/onlineprorab-unused-uploads \
sh backend/scripts/backup.sh
```

Replace the example bucket names with the CloudFormation stack outputs. Restore with `CONFIRM_RESTORE=YES`, `CONFIRM_S3_TARGET_BUCKET` set to the exact `S3_BUCKET` target name, `S3_BACKUP_BUCKET`, both target bucket settings, `BACKUP_AGE_IDENTITY_FILE`, and the archive URI printed by the backup command. The typed bucket confirmation helps catch a restore pointed at the wrong uploads bucket. The restore host needs AWS CLI, age, Python 3, `psql`, and PostgreSQL client tools. It downloads and decrypts the snapshot into private staging directories, validates every tombstone from the separate ledger, restores the database, brings the uploads bucket to the mirror's contents and then removes every object the snapshot's manifest does not name (that is what makes it a point in time), deletes tombstoned S3 keys in batches, then replays account and file deletions before the API can serve traffic. It refuses to continue if the mirror has lost an object the snapshot needs, or if a restored object differs in size. Use encrypted scratch storage for temporary decrypted files. `pg_restore` runs with `--clean --if-exists --single-transaction --exit-on-error`, so a failed restore leaves the database unchanged. Stop every API instance and storage worker first: the script refuses to run while a `stroy-api` container (or, if `COMPOSE_PROJECT` is set, an `api` service of that Compose project) is running. Set `ALLOW_RUNNING_API=YES` (or pass `--allow-running-api` before the backup path) only when `DATABASE_URL` and the storage target are a dedicated recovery copy, or when Docker is not available on the restore host after you have verified manually that the API is stopped. For local storage the restored uploads are extracted into a sibling directory and swapped into `UPLOAD_DIR` with renames; if `UPLOAD_DIR` is a mount point the script falls back to replacing its contents in place. and use a dedicated recovery uploads bucket/database when validating a restore. Attach `BackupArchiveReadPolicyArn`, `StorageRecoveryPolicyArn`, and `DeletionJournalReadPolicyArn` to the recovery identity. Keep the API stopped while validating, then point its `S3_BUCKET` setting at the restored bucket before starting it. Existing unencrypted S3 backups require an explicit `ALLOW_UNENCRYPTED_RESTORE=YES` override and should be used only for an approved legacy recovery.

```bash
CONFIRM_RESTORE=YES \
CONFIRM_S3_TARGET_BUCKET=onlineprorab-staging-recovery \
APP_ENV=production \
STORAGE_DRIVER=s3 \
S3_REGION=us-east-1 \
S3_BUCKET=onlineprorab-staging-recovery \
S3_DELETION_LEDGER_BUCKET=onlineprorab-staging-deletions \
S3_BACKUP_BUCKET=onlineprorab-staging-backups \
BACKUP_AGE_IDENTITY_FILE=/run/secrets/onlineprorab-backup-age-identity \
UPLOAD_DIR=/tmp/onlineprorab-restore-target \
sh backend/scripts/restore.sh s3://onlineprorab-staging-backups/snapshots/20261014T120000Z-backup-host-1234/
```

## File-storage migration and rollback

The API stores only the object key in PostgreSQL; public file responses continue
to pass through the authenticated API. Before cutover, set the S3 environment
values, back up PostgreSQL and the existing upload volume, and stop the API so
uploads cannot race the copy. Build the new image without starting the API, then
copy and SHA-256-verify every active file row against the private bucket:

```bash
docker build --pull --file backend/Dockerfile --tag stroy-api:storage-migration backend
API_IMAGE=stroy-api:storage-migration docker compose --env-file /opt/stroy-api/.env -f backend/docker-compose.prod.yml run --rm --no-deps \
  --entrypoint /app/storage-migrate api -direction=local-to-s3
```

Set `UPLOADS_VOLUME_NAME` to the exact name of the existing Docker volume if
the current deployment used a different Compose project name. The default is
`onlineprorab_uploads`; Docker must mount the same volume that currently holds
the uploads before the migration command starts.

The migration command refuses missing active source files, streams each object
between stores, verifies the destination size and digest, and keeps the local
volume unchanged. It does not buffer whole objects in memory or write migration
copies to host temporary storage. It migrates historical files even when they
exceed the current API upload limit. Large objects use sequential S3 multipart
upload; one-pass requests use SigV4 `UNSIGNED-PAYLOAD`, so HTTPS-only bucket
policies are required and the completed copy is SHA-256 verified on readback.
The migration command requires AWS access to `S3_BUCKET` and the configured
`S3_DELETION_LEDGER_BUCKET` name needed to initialize the S3 client. Its
migration role needs object read/write access to the uploads bucket; it does
not write deletion tombstones. After it reports success, start the API and test
a real authenticated upload, download, and deletion in staging before
production cutover. Use the same command with `-direction=s3-to-local` to
rehydrate active objects into the mounted local volume before rolling back to a
pre-S3 API image.
Keep the volume and database backups until the S3 backup/restore test and rollback
window have passed.

## Account deletion

- Authenticated app deletion: `DELETE /api/v1/account` with a Bearer token.
- Public deletion flow: `/account-deletion` requests an SMS challenge and verifies it through `POST /api/v1/account/deletion/verify`. That endpoint does not create or update a user and does not accept project invitations; it issues a ten-minute `account:delete` token that is accepted only by the account deletion endpoint. The public flow then calls `DELETE /api/v1/account`.
- The endpoint deletes the user, owned projects, sessions, support requests, and user-uploaded files. Protected API requests verify that the account still exists, so deletion also revokes outstanding access JWTs immediately instead of waiting for token expiry. It writes an account tombstone to the separate S3 deletion ledger before committing, and S3 object deletion records a tombstone before removing the object. Files are removed from storage after the transaction commits. A background worker processes queued object deletions and retries failures with bounded exponential backoff. Restore replays ledger tombstones after snapshot data is restored and before traffic resumes, so older snapshots do not reintroduce deleted users or file metadata. Per the retention decision, tombstones do not expire so separately retained and offline backups remain covered. A tombstone keeps only an account UUID or object storage path and deletion timestamp; it contains no name, phone number, or other profile fields. Treat those identifiers as retained personal data: the API can write but cannot read the ledger, and read access stays restricted to recovery operators.

## Local smoke test

Run this from the repository root; the root compose file starts the API and PostgreSQL services.

```bash
docker compose up --build
curl http://localhost:8080/health
curl http://localhost:8080/ready
```

Expected responses:

- `/health` returns `200 OK` when the HTTP server is alive.
- `/ready` returns `200 OK` only when the database connection is healthy.

## Support integrations

Support tickets are always stored in PostgreSQL. Delivery to Telegram and WhatsApp is optional until the provider credentials are configured.

- `SUPPORT_TELEGRAM_BOT_TOKEN`
- `SUPPORT_TELEGRAM_CHAT_ID`
- `SUPPORT_TELEGRAM_URL` (optional deep link shown in the app)
- `SUPPORT_WHATSAPP_ACCESS_TOKEN`
- `SUPPORT_WHATSAPP_PHONE_NUMBER_ID`
- `SUPPORT_WHATSAPP_TO`
- `SUPPORT_WHATSAPP_URL` (optional deep link shown in the app)

Inject these values through the deployment secret store or environment, never commit them to Git. Until a channel is configured, `POST /api/v1/support/tickets` returns `delivery_status=not_configured` while preserving the ticket for later processing.


## Temporary Google Play review-only mode

Until the SMS provider is connected, closed testing can use a single dedicated review phone:

- `APP_ENV=production`
- `REVIEW_ONLY_MODE=true`
- `REVIEW_SMS_PHONE=+996...` (or `REVIEW_SMS_PHONES=+996..., +996...` for a small explicit allowlist)
- `REVIEW_SMS_CODE=<six-digit-secret>`
- leave `SMS_PROVIDER` empty only for this temporary mode

The placeholder above is not a usable code. Keep the actual review phone(s) and code in the deployment secret store; never commit either value. The fixed code is accepted only for the explicitly configured phone allowlist. Other phone numbers receive an SMS-unavailable response and cannot sign in. Do not use a universal code for all numbers. Disable `REVIEW_ONLY_MODE` and configure the real SMS provider before a public release.

## GitHub Actions API deployment

Backend Production Deploy runs automatically for backend changes merged to main after the production storage cutover is complete. A `verify` job on a GitHub-hosted runner performs gofmt, vet and race tests against a throwaway PostgreSQL service and validates the production Compose configuration; only after it passes does the `deploy` job on the self-hosted `stroy-prod` runner build the revision-tagged image. The production runner never runs the test suite or a test database. SSH uses a pinned known_hosts file written, together with the deploy key, to a per-job directory under `$RUNNER_TEMP` that is deleted at the end of the job; nothing is written to the runner account's `~/.ssh`. The FCM service-account JSON is streamed over SSH into a mode-0600 file in `/tmp`, which `deploy-remote.sh` checks for ownership, installs as `.fcm_service_account.json` (0600) and deletes. The deployment waits for the API container readiness check, probes the public account-deletion endpoint, and restores the prior managed release if either check fails. A push before cutover reports that the deploy is waiting and leaves the active API unchanged. A confirmed manual dispatch remains available for recovery.

Create the production-api GitHub Environment, restrict it to main, and add these variables:

- API_DEPLOY_HOST
- API_DEPLOY_USER
- API_DEPLOY_PATH
- API_DEPLOY_COMPOSE_PROJECT

Add Environment secrets API_DEPLOY_SSH_KEY and API_DEPLOY_KNOWN_HOSTS. Never add application runtime secrets to GitHub; the workflow reads the API .env file already on the host. The .env file must be a regular file owned by the deployment account with mode 0600 or stricter. The deploy root must already exist as a canonical directory.

Configure the repository Actions variable `API_STORAGE_CUTOVER_COMPLETE=false`. Set it to `true` only after production S3 is provisioned, PostgreSQL and uploads are backed up, uploads are migrated and checksum-verified, and rollback has been rehearsed.

The deployment account needs Docker Engine, Docker Compose v2 with support for --wait and --pull never, and Python 3 for private configuration comparison. Set API_DEPLOY_COMPOSE_PROJECT to the current API service project so Compose replaces only that service. The production Compose file publishes no host port: the API only exposes 8080 on the `stroy_default` Docker network, where the HTTPS reverse proxy reaches it as `stroy-api:8080`.

Set the repository Actions variable API_STORAGE_CUTOVER_COMPLETE only after the storage deployment instructions above are complete, including database/upload backups, S3 migration, checksum verification, and a rollback procedure rehearsed in staging. After it is set, backend changes merged to main deploy automatically and signed mobile store builds can run. Use the confirmed manual dispatch only for a recovery deployment.

For an existing S3-ready API container that predates the workflow, the first deployment adopts its running image as the rollback baseline. The running container must be the sole api service in the configured Compose project, and its STORAGE_DRIVER, S3_REGION, S3_BUCKET, and S3_DELETION_LEDGER_BUCKET must match the host .env settings. The deploy directory is managed by the workflow under releases/<revision> with a current symlink. Do not set the cutover variable while the active API still uses local storage.

After a successful deploy, `deploy-remote.sh` prunes the release history: it keeps the active release, the release recorded in its `previous-release` file (the rollback target), `releases/baseline`, and the five most recent releases, removes every other `releases/<sha>` directory, and deletes the matching `stroy-api:<sha>` image only when no container (running or stopped) still uses it. Pruning is best effort and never fails or rolls back a deploy that already succeeded.

### Recovery and rescue workflows

Backend Production Recovery and Backend Production Rescue share the `production-api` concurrency group with the deploy workflow, so they queue behind a running deploy instead of racing it. If a deploy run is stuck, cancel it in GitHub Actions first; otherwise the recovery waits until the deploy job times out (45 minutes). A newly queued run in the group replaces any older *pending* run in the same group.

Recovery restores the release that `current` points to (or, if the pointer is missing, the validated `previous-release` of the newest release). Rescue additionally terminates stuck `docker compose` clients and can restart the deploy user's rootless Docker daemon.

**Break-glass privileged Docker restart (risk).** If the rootless daemon cannot recover, Rescue can restart the host's `docker.service` by starting a container through the rootful socket `/var/run/docker.sock` with `--privileged --pid=host --volume /:/host:rw` and running `chroot /host systemctl restart docker.service`. That container has full root control of the host. It works only because the runner account can reach the rootful Docker socket, which is itself equivalent to root on the host: anyone who can push a workflow that runs on the `stroy-prod` runner, or who compromises that runner account, can do the same. This step now runs only when the workflow is dispatched with `allow_privileged_docker_restart=true` (default `false`); without it, Rescue stops and asks for a manual host-level restart. Prefer restarting Docker manually over SSH as an administrator. Long term, remove the runner account's access to the rootful socket and replace this path with a narrowly scoped sudoers rule (for example only `systemctl restart docker.service`).
