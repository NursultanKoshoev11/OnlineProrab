# Watchdog

A Telegram bot that watches production and answers questions about it. It runs
as its own container from the API image (`/app/watchdog`), so it is always the
code that is live, and it keeps running when the API is the thing that broke.

## What it reports by itself

Every minute it runs these checks:

| Check | Fails when |
| --- | --- |
| `API (внутри)` | `http://stroy-api:8080/health` does not answer 200 |
| `API готовность` | `/ready` does not answer 200 — the database or S3 is unreachable |
| `API (снаружи)` | `https://api.stroy.com.kg/health` does not answer — Caddy, DNS or TLS |
| `Сайт` | `https://stroy.com.kg/` does not answer |
| `Диск` | the root filesystem is over 85% full |
| `Память` | less than 10% of RAM is available |
| `Контейнеры` | an expected container is missing, stopped or unhealthy |
| `База данных` | a ping fails, or a trivial query takes over 2 seconds |
| `Бэкап` | the last successful backup is older than 8 hours |

A check has to fail twice in a row before anything is sent, so a single
timeout does not wake anybody. While something is broken it repeats once every
6 hours, and it reports recovery with how long the outage lasted.

At 09:00 (Asia/Bishkek) it sends the daily summary — the same text as
`/stats`.

## Commands

| Command | Answer |
| --- | --- |
| `/status` | every check, failures first, with the timestamp |
| `/stats` | users, projects, expenses, subscriptions, support tickets |
| `/containers` | every container Docker knows about, with its state |
| `/mute 2h` | stop alerting for a while (`30m`, `2h`, `1d`; default 1 hour) |
| `/unmute` | start alerting again |
| `/help` | the list above |

Messages from any other chat are ignored silently, so the bot cannot be driven
by whoever finds its username.

**Who reads the chat.** Telegram gives a token's updates to a single
long-poll reader, and that reader is the access bot (`/app/accessbot`), which
grants subscriptions. So the watchdog does not read the chat at all: the
access bot forwards the commands it does not own to the watchdog's report
endpoint and relays the answer, which keeps one bot for everything. There
`/status` means a client's access, so the stack goes by `/server`; the
watchdog answers to both names.

The watchdog polls Telegram itself only when `ALERT_TELEGRAM_BOT_TOKEN` is set
and differs from `SUPPORT_TELEGRAM_BOT_TOKEN` — that is, when it has a bot of
its own. With the shared token it alerts and sends the daily summary without
reading. If a conflict shows up anyway, it gives up after three attempts
rather than fighting another reader.

### The report endpoint

`cmd/watchdog` serves `GET /report?cmd=<command>&arg=<argument>` on `:8081`,
never published outside the Docker network. It answers in plain text with the
HTML stripped, because the access bot sends plain text; `&format=html` keeps
the tags. An unknown command is a 404, which is how the access bot asks
whether a command belongs here.

## Configuration

The container needs a bot token and a chat id. It falls back to
`SUPPORT_TELEGRAM_BOT_TOKEN` / `SUPPORT_TELEGRAM_CHAT_ID`, which already exist
on the host for support tickets; set `ALERT_TELEGRAM_BOT_TOKEN` and
`ALERT_TELEGRAM_CHAT_ID` to use a separate bot or chat instead. Without either
pair the process exits immediately rather than pretending to watch.

Everything else has a default and is overridable through the host's `.env`:

| Variable | Default |
| --- | --- |
| `WATCHDOG_INTERVAL` | `60s` |
| `WATCHDOG_FAILURES_BEFORE_ALERT` | `2` |
| `WATCHDOG_REPEAT` | `6h` |
| `WATCHDOG_DIGEST_HOUR` | `9` (set outside 0–23 to turn the summary off) |
| `WATCHDOG_CONTAINERS` | `stroy-api,stroy-postgres,stroy-caddy,stroy-website,stroy-obank-billing` |
| `WATCHDOG_DISK_MAX_PERCENT` | `85` |
| `WATCHDOG_MEMORY_MIN_PERCENT` | `10` |
| `WATCHDOG_BACKUP_MARKER` | `/host-backup/last-success` (empty disables the check) |
| `WATCHDOG_BACKUP_MAX_AGE` | `8h` |
| `DOCKER_GROUP_ID` | `986` — the host's `docker` group, needed to read the socket |

## What it is allowed to touch

- `/var/run/docker.sock` read-only, to list containers. The socket is
  powerful, so the container drops every capability, runs read-only with
  `no-new-privileges`, and does nothing else with it.
- `/var/log` read-only, mounted at `/host-root`, only so `statfs` can report
  the root filesystem's free space. Any path on that filesystem would do; a
  log directory is the least interesting one to expose.
- `/var/lib/onlineprorab-backup` read-only, to read the backup marker.
- `/etc/onlineprorab/postgres-ca.crt` read-only: the database URL uses
  `sslmode=verify-full`, so without the CA file there is no connection at all.
- The database, through a pool of at most two connections, with read-only
  count queries.

## Backup marker

`backend/scripts/backup.sh` writes `BACKUP_SUCCESS_MARKER` when a backup
finishes, and the systemd unit points it at
`/var/lib/onlineprorab-backup/last-success`. A run that dies halfway leaves
the marker stale, which is exactly the failure the CloudWatch alarm was meant
to catch and which used to arrive only by email.

## Deploying

`deploy-remote.sh` recreates the watchdog after the API release is committed.
It cannot fail a deployment: a monitoring container that will not start is
worth a line in the log, never a rollback of a healthy API.

To check it by hand on the host:

```sh
docker logs --tail 50 stroy-watchdog
docker compose --project-name api-production --env-file /opt/stroy-api/.env \
  --file /opt/stroy-api/current/backend/docker-compose.prod.yml ps watchdog
```
