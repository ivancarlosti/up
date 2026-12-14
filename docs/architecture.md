# Up - Architecture

> Audience: engineers and AI agents maintaining this repository. This document
explains **what runs where, why it is built this way and which file to touch**
for a given change. It is meant to be readable without opening the code.

## 1. What Up is

Up is a minimalist, cluster-ready uptime monitor:

- **Single binary**: the Go backend embeds the compiled Vue 3 frontend
  (`web/dist`), so the Docker image ships one executable and no web server.
- **External database only**: MariaDB/MySQL lives outside the container
  (`DB_HOST`, default `host.docker.internal`). The compose file never declares a
  database service.
- **IPv6 targets use an IPv6-enabled compose network**: the default compose
  files declare `enable_ipv6: true` with a ULA subnet, so a container can reach a
  target that only answers over IPv6 when the Docker host has IPv6 connectivity.
  The `docker-compose-host*.yml` variants remain optional alternatives that run
  the container with `network_mode: host` on Linux engines, where the database is
  reached at `127.0.0.1` instead of by compose service name
  ([development.md](development.md)).
- **Cluster ready**: two modes chosen with `CLUSTER_MODE`. `shared` (default)
  makes several Up instances share the same database, each running its own
  scheduler and writing its own heartbeats (`node_id`), while the dashboard
  aggregates them ([clustering.md](clustering.md)). `federated` gives every node
  its own database and synchronises the configuration, the votes and the
  notification ownership over a signed peer API
  ([clustering-modes.md](clustering-modes.md)); the synchronisation identity it
  needs (a global `uuid` per row) is in the schema either way.
- **Authentication is environment driven**: `none`, `account` (single account)
  or `keycloak` (OIDC + e-mail/domain allow list).
- **Notifications** use [shoutrrr](https://github.com/nicholas-fedor/shoutrrr) as
  the delivery engine; the UI exposes SMTP, Webhook, Slack, Discord and Telegram.
- **Expiration watches**: beyond the probe, Up watches the TLS certificate of an
  endpoint and the registry registration of a domain (RDAP first, per-TLD WHOIS
  rules, or a manual date). Both are refreshed by one daily, deduplicated job with
  a per-target *check now* (`internal/expiry`, `internal/services/expiry_*.go`).

## 2. Repository layout

```
cmd/server/          entry point (config -> db -> services -> scheduler -> HTTP)
internal/
  api/               JSON response helpers shared by handlers and middlewares
  boot/              boot progress (phase, attempts, classified failures) read by
                     GET /api/boot and the interface
  checkers/          probe engines: HTTP, Keyword, TCP, DNS, SSL, WebSocket
  config/            env loading + validation (fail fast, aggregated report)
  database/          connection with retry, GORM AutoMigrate, first boot seed
  expiry/            expiration engines: RDAP, WHOIS, per-TLD parsing, targets
  handlers/          HTTP layer: routes, payload binding, JSON responses
  i18n/              stable error codes returned by the API
  middleware/        request id, real IP, logging, security headers, CORS,
                     recovery, gzip, IP rules, rate limit, session/token auth
  models/            GORM entities, enums, monitor configuration structs
  notify/            shoutrrr wrapper: SMTP + Webhook + Slack/Discord/Telegram
  scheduler/         per monitor goroutines, retries, maintenance loops
  services/          business rules (monitors, stats, notifications, cluster,
                     status pages, tokens, IP rules, sessions, settings)
  utils/             crypto (HMAC, hashes, tokens), IP/CIDR helpers
  version/           build metadata injected with -ldflags
web/                 Vue 3 + Vite + TypeScript + Tailwind frontend
  embed.go           //go:embed all:dist -> Dist()/Available()
  src/locales/       one JSON bundle per language (en-US is the source)
docker/              docker-compose.yml (external DB), docker-compose-bundle.yml
                     (MariaDB included), their host-network variants
                     docker-compose-host*.yml, .env, .env.example (nothing else)
docs/                this documentation set
Dockerfile           three stages: web build -> go build -> alpine runtime
```

## 3. Boot sequence

The listener opens **before** the database is touched: the embedded SPA is served
from the first millisecond, so a slow start (or a broken database) shows a page
that explains itself instead of a closed port. A `handlerSwitcher`
(`cmd/server/app.go`) is installed as the `http.Server` handler, the bootstrap
engine (`internal/handlers/bootstrap.go`) answers until the wired engine replaces
it atomically, and no connection is ever refused in between.

```mermaid
sequenceDiagram
    participant M as main (cmd/server)
    participant C as config.Load
    participant B as bootstrap engine + boot.State
    participant D as database
    participant A as services
    participant S as scheduler
    participant H as HTTP (gin, wired)

    M->>C: Load() reads .env + environment
    C-->>M: Config or ValidationError (all problems at once)
    M->>B: listen on APP_PORT, answer /api/boot, /api/health, SPA, 503 elsewhere
    M->>D: Connect() with exponential backoff (1s -> 8s), retrying until it works
    Note over M,S: every fallible step runs in a retry loop (15s -> 5m)<br/>POST /api/boot/retry skips the wait
    D->>D: Migrate() AutoMigrate(29 tables), heal legacy indexes
    D->>D: Backfill() sync identity (uuid, origin_node_id, revision)
    D->>D: BackfillTemplateAuth() removes credentials stored in templates
    D->>D: PlanRollups() + RebuildRollups() (heals the last hours)
    D->>D: Seed() settings, session secret, cluster key, node row
    M->>A: build services (settings, stats, monitors, heartbeats, ...)
    A->>A: EnsureSelf() registers this node
    M->>A: OIDC discovery + JWKS (only when AUTH_METHOD=keycloak)
    M->>S: Start() loads active monitors and starts one worker each
    S->>S: StartMaintenance() node ping 30s, peer ping 30s, sweep 30s, retention 6h
    M->>H: Register() routes + embedded SPA + start the WebSocket hub
    M->>B: swap the wired engine in (state.Ready(), "boot completed")
    M->>M: SIGINT/SIGTERM -> graceful shutdown (20s) -> scheduler.Stop()
```

Every step publishes the phase it is in through `internal/boot.State`, which
`GET /api/boot` reports and the interface renders ("Connecting to the database…",
"Rebuilding the hourly statistics…"). Every duration is logged in a single
`boot completed` line (`connect_ms`, `migrate_ms`, `backfill_ms`,
`template_auth_ms`, `rollups_ms`, `seed_ms`, `wiring_ms`, `total_ms`).

Three deliberate changes keep the start short and self-explaining:

- `database.Connect` **retries forever** (1s → 8s backoff) instead of exiting
  after 90 seconds. A process that cannot reach its database is still the only
  thing that can tell an operator why (the classified code, the driver message,
  the attempt counter), and exiting only replaced that page with a restart loop.
- **Every step after the connection is retried as well**, with a capped backoff
  (15s, 30s, 1m, 2m, 4m, then 5m for good). A migration that hit a lock timeout, a
  replica that was briefly read only, or an OIDC discovery that answered `502`
  recovers on its own: the process stays up, `/api/health` stays unhealthy, the
  boot screen keeps naming the failure with its `attempts` / `next_retry_ms`, and
  `POST /api/boot/retry` (the "try now" button) runs the next attempt at once
  instead of waiting for the timer. Retrying is safe by construction: every step
  is idempotent, and the single `*gorm.DB` pool is reused, so no attempt
  reconnects. Progress resets the counters, and once the schema and the data are
  in place a failure in the wiring retries only the wiring - the migrations do
  not run again every five minutes.
- The **full horizon rollup rebuild** (the first start after an upgrade, 30 days
  of raw heartbeats) runs in the background once the API serves, and reports
  `maintenance: "rollups"` meanwhile. It needs no lock: its range ends at the
  current hour, and the live probes only ever write the current hour. The
  trailing heal of a normal boot stays synchronous.

Everything that can fail before the API is wired is classified
(`internal/boot/classify.go`) and answered by the bootstrap engine as `503` with
a stable code (`ERR_DB_UNREACHABLE`, `ERR_DB_CREDENTIALS`, `ERR_DB_MISSING`,
`ERR_DB_MIGRATION_FAILED`, `ERR_BOOT_FAILED`): the browser shows the sentence
that goes with it, in the visitor's language, instead of a blank page. A code
that is being retried travels with the attempt counter and the remaining backoff,
so the page reads as a failure being worked on rather than a frozen one. Missing
variables, an invalid locale or an invalid port still abort with a readable
message before anything is started.

The one goroutine a retry must not leave behind is the WebSocket hub: it is built
with the services but `hub.Run` starts only after the last fallible step of the
wiring (see `cmd/server/app.go`), so an attempt that returns an error starts
nothing. `Hub.Publish` never blocks, so the services may hold the hub before its
loop is running.

## 4. Runtime topology (single node)

```mermaid
flowchart LR
  subgraph Container["Up container (single binary)"]
    SCH[Scheduler - one goroutine per monitor]
    CHK[Checkers - http/keyword/tcp/dns/ssl/websocket]
    SVC[Services layer]
    API[Gin HTTP + embedded SPA]
    WSH[WebSocket hub]
    SCH --> CHK --> SVC
    API --> SVC
    SVC --> WSH
  end
  DB[(MariaDB/MySQL external)]
  SVC <--> DB
  WSH -. live updates .-> BROWSER[Browser dashboard]
  API <--> BROWSER
  SCH --> EXT[Monitored targets]
  SVC --> NOTIF[SMTP, Webhook, Slack, Discord, Telegram]
```

## 5. The lifecycle of one heartbeat

```mermaid
sequenceDiagram
    participant W as worker (scheduler)
    participant CK as checkers.Check
    participant HB as HeartbeatService
    participant DB as Database
    participant CL as ClusterService
    participant NT as NotificationService
    participant WS as WebSocket hub

    W->>CK: Check(monitor) with timeout
    CK-->>W: Result{status, latency, code, message}
    Note over W: retries until the retry budget is exhausted<br/>(a manual Check now preempts the backoff with a single attempt)
    W->>HB: Record(heartbeat) with node_id
    HB->>DB: INSERT heartbeats
    HB->>WS: Publish("heartbeat")
    W->>CL: EvaluateAndNotify(monitorID)
    CL->>DB: read the latest heartbeat per online node
    CL->>CL: merge votes (ANY_NODE_FAILS / ALL_NODES_FAIL / QUORUM)
    CL->>DB: upsert monitor_states (transition detection)
    alt transition or resend interval elapsed
      CL->>CL: claimNotification (PRIMARY_ONLY or database lock)
      CL->>NT: Dispatch(event, status, detail)
      NT->>DB: INSERT notification_logs
    end
    CL->>WS: Publish("monitor.status") only on a change
```

Key idea: **the checker never talks to the notifier**. The scheduler stores a
heartbeat, then the cluster service decides the aggregated status, and that
transition triggers notifications. Single-node and cluster behaviour share the
same code path, and the aggregated state lives in the shared database
(`monitor_states`).

The two live events have different rules on purpose:
`heartbeat` is published after **every** check (it is what keeps the latency and
the "last check" of a row current), while `monitor.status` is published only when
the aggregated verdict **changes** the stored one (`ClusterService.publishStatus`).
A monitor that stays down for a day used to announce it once per check: at 1 822
monitors with a 60 second interval that was ~30 messages per second carrying no
information, each one making every open dashboard recount its summary boxes. The
browser side coalesces what does arrive: `stores/monitors.ts` buffers the events
for 500 ms, applies the last value per monitor and recounts its counters once per
flush.

## 6. Data ownership and synchronisation

| Data | Owner | Shared between nodes? |
|---|---|---|
| `monitors`, `notifications`, links | Any node (admin API) | Yes (same database) |
| `heartbeats` | The node that executed the check (`node_id`) | Yes (aggregated by readers) |
| `monitor_node_states` | The node that executed the check (`node_id`, one row per monitor and node) | Yes (the input of the cross-node voting) |
| `monitor_states` | The node that observed the transition (first writer wins) | Yes (transition de-duplication) |
| `notification_locks` | The node that claimed the event | Yes (single sender election) |
| `nodes`, `cluster_settings` | Primary node (or any admin) | Yes |
| `settings` (locale/theme/session secret/cluster key) | Any node | Yes |
| `ip_rules`, `api_tokens`, `status_pages` | Any node | Yes |
| `monitor_certificates`, `monitor_domains` | The node that ran the daily expiry job (or the probe for a certificate) | Yes, but the observation is node-specific: it is rewritten, never merged |
| `whois_parsers` | Any node (admin API) | Yes (same database); local in `federated` mode |

Because everything lives in the shared database, no message broker, cache or
service discovery is required.

## 7. Concurrency model

- **One goroutine per monitor** (`internal/scheduler/worker.go`). Each worker
  keeps a `time.Ticker` for its own interval plus a `trigger` channel for the
  "check now" action; the first tick is jittered (0-3 s) so a restart does not
  fire every monitor at the same instant.
- **Global concurrency cap** `SCHEDULER_MAX_CONCURRENT` (default 20) enforced by
  a semaphore channel, bounding the number of simultaneous sockets.
- **Expiry job** (ticked every minute, run once a day at the time configured in
  *Admin > TLD/SSL expiration*, `services.ExpiryService`): it refreshes the TLS
  certificates and the domain registrations of the watched targets, with a single
  lookup per **deduplicated** target, and sends the reminders that are due. A
  day-bucket lock elects one node of a cluster. The certificate a probe reads is
  still stored and evaluated immediately (a new monitor pointed at an expired
  certificate warns at once), but the identical rewrites are skipped: the row is
  written at most once a day. At boot an **evaluation-only** pass
  (`ExpiryService.Evaluate`) ages what is already stored without opening a socket,
  so a monitor whose target is unreachable still gets its reminder.
- **Reconciliation** happens through a command channel (`upsert`, `remove`,
  `reload`, `checkNow`) so HTTP handlers never mutate the worker map directly,
  plus a periodic pass (`SCHEDULER_RECONCILE_SECONDS`, default 30 s) that compares
  the running workers with the shared database: a monitor created (or deleted,
  paused, moved with `run_on`) on another node starts (or stops) here without a
  restart. Both paths share one plan (`internal/scheduler/reconcile.go`) and one
  lock, so a monitor never ends up with two goroutines.
- **WebSocket hub** owns the client registry; services publish through the
  `services.EventPublisher` interface, which keeps the service layer free of any
  WebSocket dependency.
- **Shutdown**: the signal context cancels the workers and the maintenance loop,
  then the HTTP server drains (20 s budget).

## 8. Configuration reference

All variables, their defaults and validation rules live in
`docker/.env.example` (the canonical file). Grouped summary:

| Group | Variables |
|---|---|
| App / proxy | `APP_URL`, `APP_TRUST_PROXY`, `APP_PORT` |
| Docker publish (compose only) | `HOST_PORT` (optional; published host port, defaults to `APP_PORT`; ignored by `docker-compose-host*.yml`, which bind `APP_PORT` on the host) |
| Docker bundle (compose only) | `DB_ROOT_PASSWORD` (root password of the bundled MariaDB), `DB_HOST_PORT` (optional; publishes the bundled database on the host, on `127.0.0.1` in `docker-compose-host-bundle.yml`) |
| Database | `DB_HOST`, `DB_PORT`, `DB_DATABASE`, `DB_USERNAME`, `DB_PASSWORD`, `DB_SSL` |
| Auth | `AUTH_METHOD`, `ACCOUNT_LOGIN`, `ACCOUNT_PASSWORD`, `KEYCLOAK_*` |
| Defaults | `DEFAULT_LOCALE`, `DEFAULT_THEME` |
| Cluster | `CLUSTER_ENABLED`, `CLUSTER_MODE` (`shared`\|`federated`), `CLUSTER_PEER_API`, `CLUSTER_LEADER_SETTLE_SECONDS`, `NODE_ID`, `NODE_NAME`, `CLUSTER_PRIVATE_KEY` |
| Cluster (federated sync) | `CLUSTER_LEADER_ELECTION`, `CLUSTER_LEADER_NODE_ID`, `CLUSTER_NOTIFY_ELECTION`, `CLUSTER_SYNC_SECONDS`, `CLUSTER_SYNC_BATCH`, `CLUSTER_SYNC_MANIFEST_SECONDS`, `CLUSTER_SYNC_TOMBSTONE_DAYS`, `CLUSTER_SYNC_NOTIFICATIONS`, `CLUSTER_SYNC_SETTINGS`, `CLUSTER_SYNC_SESSION_SECRET`, `CLUSTER_SYNC_PUSH`, `CLUSTER_INSECURE_SKIP_VERIFY` |
| Tuning (optional) | `LOG_LEVEL`, `GIN_MODE` (framework variable, not validated by Up: gin reads it from the process environment before the config loader, so only a compose `env_file` or an exported shell variable reaches it; `release` silences gin's debug warning), `SCHEDULER_MAX_CONCURRENT`, `SCHEDULER_RECONCILE_SECONDS`, `HEARTBEAT_RETENTION_DAYS`, `NOTIFICATION_LOG_RETENTION_DAYS`, `LIGHTHOUSE_API_KEY`, `LIGHTHOUSE_RETENTION_DAYS`, `SESSION_TTL_HOURS`, `SECURITY_BYPASS_IP_RULES`, `SECURITY_LOGIN_RATE_LIMIT`, `SECURITY_PUBLIC_RATE_LIMIT` |

Validation lives in `internal/config/validate.go`; the aggregated error type is
`config.ValidationError` (printed by `cmd/server/main.go`, exit code 2).

## 9. Error contract

Every failure answers with a stable code that the frontend translates:

```json
{ "code": "ERR_MONITOR_CONFIG_INVALID", "message": "config.url is required for HTTP and Keyword monitors" }
```

- Codes are declared in `internal/i18n/errors.go`.
- Translations live in `web/src/locales/*.json` under the `errors` namespace and
  `web/src/lib/errors.ts` maps one to the other.
- Adding a code means touching both places (and `docs/api.md`); locale parity can
  be verified with the snippet in `docs/i18n.md`.

## 10. Where to change what

| Goal | File(s) |
|---|---|
| Add an environment variable | `internal/config/config.go`, `internal/config/validate.go`, `docker/.env.example`, this document |
| Add a monitor type | `internal/models/enums.go`, `internal/models/monitor_config.go` (+ its `PruneToType`), `internal/checkers/*` (+ the dispatch in `checker.go`), `internal/models/monitor_validate.go`, `internal/models/monitor_template.go` (the template validation mirrors the monitor one), `internal/services/monitor_bulk_create.go` / `monitor_template_apply.go` (target and config switches per type), `internal/expiry/targets.go` and `internal/notify/message.go` (certificate/domain target and notification label), `web/src/lib/types.ts`, `web/src/components/monitors/MonitorForm.vue`, `web/src/components/monitors/MonitorConfigFields.vue`, `web/src/views/DashboardView.vue`, `web/src/views/admin/AdminMonitorTemplatesView.vue`, `web/src/lib/monitor-config.ts` (type aware payload pruning and target rendering), the seven locales, `docs/monitors.md` + `docs/api.md` + this document |
| Add a probe option shared by every type | `internal/models/monitor_config.go` (`Normalize` + **every** branch of `PruneToType`), `internal/models/monitor_validate.go`, `internal/checkers/` (the probe itself), `web/src/lib/types.ts`, `web/src/lib/monitor-config.ts` (`CONFIG_FIELDS`, all six types), `web/src/components/monitors/MonitorConfigFields.vue` (the shared section, used by the monitor and the template form), the seven locales, `docs/monitors.md` + `docs/api.md` |
| Change the aggregation rules | `internal/services/cluster_evaluate.go` (`AggregateVotes`) |
| Change who sends notifications | `internal/services/cluster_notify.go` (`claimNotification`) |
| Add an API endpoint | `internal/handlers/router*.go` (+ handler), `docs/api.md` |
| Add a WHOIS parser / a new expiry source | `internal/expiry/` (engine + `targets.go`), `internal/models/domain.go` (`WhoisParser`), `internal/services/expiry_run.go` / `expiry_targets.go` (worklist), `web/src/views/admin/AdminExpiryView.vue` |
| Change the expiry schedule | `internal/models/domain.go` (`ExpirySettings`, `RunInstant`), `internal/services/expiry_run.go` (`RunDue`) |
| Change notification payloads | `internal/notify/message.go`, `internal/notify/urls.go` |
| Add a UI string | `web/src/locales/*.json` (seven files, one per language) |
| Change monitor validation | `internal/models/monitor_validate.go`, `internal/services/monitor_validate.go` |

## 11. Performance notes

- Heartbeat volume: one row per monitor per interval per node. At 60 s a single
  monitor produces ~1 440 rows/day per node; the retention setting
  (`settings.heartbeat_retention_days`, **180 days by default**, `0` = never) bounds
  growth (purge at boot and every 6 h). `HEARTBEAT_RETENTION_DAYS` is only the
  fallback of a deployment that never opened Admin > Settings.
- The decoration of a listing runs its grouped queries concurrently
  (`errgroup`): `History`, `RecentBars` and `LatestPerNode` (one row per monitor
  and node from `monitor_node_states`, bounded by the vote window), plus one read
  of `monitor_states` for the current status and the last check. It never runs a
  query per heartbeat: the bucketed heartbeat column reads the hourly rollups (one
  row per monitor and whole hour, at most 31 slots), and the uptime window chosen
  in Admin > Settings is computed in the same pass as the fixed 24 h/7 d/30 d
  figures (see the rollup note below). Every datetime bound goes through
  `queryTime`: a nanosecond literal is finer than the `datetime(3)` columns and
  stops being usable as an index range.
- The "latest heartbeat per monitor" query is gone: `MAX(id) GROUP BY
  monitor_id` cannot use the `(monitor_id, created_at)` index and walked the whole
  retention to keep one row per monitor, which is what made the monitors table
  slow once the history grew. The listing reads the `monitor_states` row the
  evaluator upserts on every check, and the list endpoints ask for the aggregated
  status without the per-node votes (`DecorateList`).
- A listing also asks for fewer periods than a single-monitor payload
  (`StatsService.HistoryForListing`): the dashboard renders the selected window
  and the 24 h column, so the 7 d and 30 d figures are left at zero instead of
  being aggregated for every monitor of the page.
- The worker reloads a monitor before every check to read its configuration and
  its `active` flag (`MonitorService.GetConfig`), never the decorated monitor:
  decorating it would read its statistics, bars, certificate, domain, web
  performance runs and links - a dozen queries per check, ~280 per second at 1 000
  monitors checked every minute - to discard them as soon as the probe starts.
- The 24 h/7 d/30 d uptime figures and the window selected in Admin > Settings
  are computed from the hourly `heartbeat_rollups` — at most 720 rows per monitor
  for 30 days — plus the two partial hours of each window (the hour the window
  starts in and the hour in progress), read from the raw table. The server reduces
  the rollups: one plain aggregate per period, one row per monitor, instead of the
  720 rows per monitor the client used to fold (see `docs/database.md` §5). The
  counters, the average of the `up` checks and the min/max are identical to the
  single `SUM(CASE ...)` aggregate this replaces; the rollups are reconciled at
  boot (`database.BackfillHeartbeatRollups`) and purged together with the
  heartbeats they were computed from (`docs/database.md` §5).
- IP rules are cached in memory for 10 s; writes invalidate the cache.
- `notification_locks` rows are tiny and only meaningful for a 60 s window.
