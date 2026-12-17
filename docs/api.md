# Up - API reference

> Base URL: `APP_URL` (e.g. `https://up.example.com`). Every endpoint lives under
> `/api`. Bodies are JSON; errors use the shape
> `{"code":"ERR_...","message":"..."}` where `code` is stable and translated by
> the frontend.

Every JSON response is gzip-compressed when the request carries
`Accept-Encoding: gzip` (the middleware also answers `Vary: Accept-Encoding`, so a
shared cache keeps the two variants apart). A listing of 1 000 monitors is
megabytes of JSON and arrives at about a tenth of its size. The websocket
handshake and the binary badge are never compressed.

## 1. Authentication summary

| Surface | Credential |
|---|---|
| `/api/auth/*`, `/api/health`, `/api/boot`, `POST /api/boot/retry`, `/api/version`, `/api/settings` | none |
| admin API (`/api/monitors`, ...) | session cookie (`up_session`) or fully open with `AUTH_METHOD=none` |
| `/api/public/*` | none (IP rules scope `public` + rate limit) |
| `/api/v1/*` | `Authorization: Bearer up_<prefix>_<secret>` (scope `read`/`write`) |
| `/api/cluster/join` (node flavour) | `X-Cluster-Key` / body `private_key` |
| `/api/cluster/sync/*` (peer routes) | HMAC-SHA256 signature with the cluster private key (`X-Cluster-Node`, `X-Cluster-Timestamp`, `X-Cluster-Nonce`, `X-Cluster-Signature`) |
| `/api/ws` | session cookie |

Status codes: `200`/`201` success, `204` no content, `400` invalid payload,
`401` not authenticated, `403` forbidden (IP rule, token scope, allow list),
`404` unknown resource or route, `409` conflict, `429` rate limited,
`500` internal, `503` dependency unavailable.

`503` is also the answer of every `/api/*` route that needs the wired services
while the process is still booting (or cannot reach its database at all): the
body carries the boot code of section 11 (`ERR_BOOT_STARTING`,
`ERR_DB_UNREACHABLE`, ...) and `GET /api/boot` reports the phase and the progress
the interface is showing. See "Starting up" in `docs/architecture.md`.

A step that fails is retried by the process itself - the connection every second
up to eight, the later steps with a capped backoff up to five minutes - and
`POST /api/boot/retry` is what makes the next attempt happen immediately. It is
the "try now" button of the boot screen, and it needs no session because the
routes that could authenticate a caller answer `503` until the boot is done.

## 2. Bootstrap and authentication

### `GET /api/health`

```json
{"status":"ok","version":"1.0.0","node_id":"up-node-1","ready":true,"phase":"ready",
 "database":"ok","since":"2026-09-22T18:00:00Z","elapsed_ms":850,"phase_ms":12,
 "time":"2026-09-22T18:00:00Z"}
```

| Field | Meaning |
|---|---|
| `status` | `ok` (serving), `starting` (boot in progress) or `degraded` (something failed) |
| `ready` | `true` once the boot finished and every route is served |
| `phase` | running boot step: `starting`, `connecting`, `migrating`, `backfilling`, `template_auth`, `rollups`, `seeding`, `wiring`, `scheduler`, `ready` |
| `database` | `pending`, `ok`, `unreachable`, `unauthorized`, `missing` or `error` |
| `code` | boot error code of the last failure (section 11), absent while all is well |
| `detail` / `message` | the driver message behind `code` |
| `attempts`, `next_retry_ms` | failed attempts of the step that is retrying (the connection, or a later boot step) and the backoff before the next one |
| `maintenance` | background job still running after the boot (`rollups`) |
| `elapsed_ms`, `phase_ms`, `since` | how long the process has been booting |

`200` only when the boot finished **and** the database still answers a live
`Ping`; `503` otherwise (with `"status":"starting"` before the first failure,
`"status":"degraded"` after one). The container health check and a load balancer
react to the status code, `GET /api/boot` is what the interface reads.

### `GET /api/boot`

The same body as `/api/health`, but it **always answers `200`**: it exists to be
polled by the interface while the API is not usable, so the browser console stays
clean. The `status`, `ready`, `phase` and `code` fields carry the truth.

```json
{"status":"degraded","version":"1.0.0","node_id":"up-node-1","ready":false,"phase":"connecting",
 "database":"unreachable","code":"ERR_DB_UNREACHABLE","attempts":4,"next_retry_ms":8000,
 "detail":"dial tcp 10.0.0.9:3306: connect: connection refused",
 "since":"2026-09-22T18:00:00Z","elapsed_ms":15230,"phase_ms":15230,"time":"2026-09-22T18:00:15Z"}
```

### `POST /api/boot/retry`

Asks the process to retry the boot step that is failing **now**, instead of
waiting for its next scheduled attempt. This is the "try now" button of the boot
screen. No body; the answer is `200` with the very same payload as
`GET /api/boot`, so the caller repaints from it without a second request.

| Case | Answer |
|---|---|
| the boot is retrying a step | `200`, the body of `GET /api/boot` |
| more than 6 calls per minute from one client | `429 ERR_RATE_LIMITED` |
| the boot already finished | `404 ERR_ROUTE_NOT_FOUND` - the route belongs to the engine that answers before the swap, and a finished boot has nothing to nudge |

Nothing runs inside the request: the boot loop wakes up, applies the same
backoff rules as its timer (a click only skips the wait), and reports through
`/api/boot` as usual. No session is needed - no route that could authenticate a
caller answers before the boot is done.

### `GET /api/version`

```json
{"version":"1.0.0","commit":"a7059a2","readable":"1.0.0 (a7059a2)"}
```

### `GET /api/settings`

Public bootstrap payload used by the SPA:

```json
{
  "app_name":"Up", "version":"dev",
  "auth_method":"account", "auth_enabled":true,
  "recaptcha_enabled":false, "recaptcha_client_id":"",
  "default_locale":"en-US", "default_theme":"system",
  "supported_locales":["en-US","pt-BR","es-MX","fr-FR","zh-CN","hi-IN","ar-SA"],
  "supported_themes":["system","light","dark"],
  "cluster_enabled":true, "node_id":"up-node-1", "node_name":"Primary Node"
}
```

### `GET /api/auth/session`

```json
{"authenticated":true,"auth_method":"account","login_enabled":true,"oidc_enabled":false,
 "recaptcha_enabled":false,"recaptcha_client_id":"","instance_url":"https://up.example.com",
 "identity":{"email":"admin@example.com","method":"account"}}
```

### `POST /api/auth/login`

```json
{"email":"admin@example.com","password":"admin123","recaptcha_token":"03AGdBq26..."}
```

Sets the `up_session` cookie. `recaptcha_token` is the reCAPTCHA v3 token the SPA
mints with `grecaptcha.execute(siteKey, {action:"login"})` while submitting; the
server verifies it with the stored secret, refuses an action other than `login`
and refuses a score below the configured minimum (`recaptcha_min_score`, `0.5`
when it was never set). The token is single use and expires after two minutes, so
it cannot be cached by the client. Errors: `401 ERR_AUTH_INVALID_CREDENTIALS`,
`403 ERR_AUTH_METHOD_DISABLED`, `403 ERR_RECAPTCHA_MISSING` (no token sent while
the captcha is on), `403 ERR_RECAPTCHA_FAILED` (validation failed, wrong action or
score too low), `429 ERR_RATE_LIMITED`.

### `POST /api/auth/logout` -> `204`

### `GET /api/auth/oidc/login?redirect=/admin/cluster`

302 to the identity provider (Authorization Code + PKCE, see
`docs/authentication.md`). `?prompt=login` is forwarded to the provider, which
then shows its form again instead of reusing the browser session. The endpoint
still supports it, but the callback error page no longer links it: on Keycloak
it looks confusing and does not behave well. Signing out of the provider session
(`GET /api/auth/oidc/logout` below) is the way out offered there.

### `GET /api/auth/oidc/logout?redirect=/login`

Clears the session, the OIDC state and the ID token cookies, then 302 to the
provider `end_session_endpoint` (RP-initiated logout: `client_id`,
`post_logout_redirect_uri` = `KEYCLOAK_POST_LOGOUT_REDIRECT_URI`, and
`id_token_hint` while the ID token cookie is still valid). Without a discovered
`end_session_endpoint` it redirects to `APP_URL + redirect` instead.

### `GET /api/auth/callback`

Handled by the provider redirect; sets the session cookie and redirects to
`APP_URL + redirect`. Failures render a small HTML page with the error code
(`ERR_CLUSTER_*` style codes, `ERR_AUTH_DOMAIN_NOT_ALLOWED`, ...) and one way
out of the provider session: "Sign out of `<realm>`", which performs the
RP-initiated logout described below.

## 3. Dashboard and monitors

### `GET /api/dashboard`

Query: `search`, `type`, `tag`, `active`.

```json
{
  "monitors": [{ "id": 6, "name": "HTTP Health", "type": "http", "status": "up",
                 "uptime": 99.98, "uptime_hours": 24, "uptime_24h": 99.98,
                 "last_latency_ms": 12, "last_check_at": "...",
                 "heartbeat_bars": ["up", "up", "", "down"],
                 "heartbeats": [{"status":"up","latency_ms":12,"created_at":"..."}],
                 "votes": [{"node_id":"up-node-1","node_name":"Primary Node","status":"up","online":true}],
                 "notification_ids": [1] }],
  "summary": { "total": 5, "up": 4, "down": 1, "degraded": 0, "paused": 0,
               "ws_clients": 2, "cluster": { } }
}
```

`uptime` / `uptime_hours` cover the configured window (Admin > Settings or the
status page override) and `uptime_24h` is the fixed 24 h window. A listing does
not report `uptime_7d` and `uptime_30d`: they stay `0` there, because aggregating
30 days of rollups for every monitor of the page to render none of it was the
largest read of a dashboard load. The single-monitor payloads
(`GET /api/monitors/:id` and `GET /api/v1/monitors/:id`) still report all four
fixed windows. `heartbeat_bars` is the bucketed history drawn
in the monitors table: one status per slot, oldest first, `""` for a slot with no
heartbeat (it is a snapshot, never a live feed). Each slot covers a whole hour of
the selected window - at most 30 of them - plus the hour in progress, and the
counters come from the hourly rollups (`heartbeat_rollups`), so a dashboard load
never reads the heartbeat history itself.

### `GET /api/monitors`

Same payload without the summary; `?decorate=false` skips the runtime fields
(faster, used by pickers).

### `GET /api/monitors/:id`

A single decorated monitor.

### `POST /api/monitors`

Body: `models.Monitor` fields plus `notification_ids` and `group_id`. The type is
one of `http`, `keyword`, `tcp`, `dns`, `ssl`, `websocket`; the certificate
switches `cert_watch`, `cert_notify` and the free form list `cert_warn_days` ride
along.
When `cert_watch` is on, the decorated monitor carries a `certificate` object
(`issuer`, `subject`, `not_after`, `days_left`, `captured_at`), and an incoherent
certificate configuration answers `400 ERR_MONITOR_CERT_INVALID`.

The web performance watch rides along the same way: `lighthouse_enabled` plus
`config.lighthouse_strategy` (`mobile`, `desktop` or `both`, which measures the
page twice) and
`config.lighthouse_interval` (`hourly`, `6h`, `12h`, `daily` or `weekly`; absent
means the job setting applies). It is available on the two HTTP(s) types only, and
an incoherent configuration answers `400 ERR_MONITOR_LIGHTHOUSE_INVALID`. When the
switch is on, the decorated monitor carries a `lighthouse` object (`status`,
`strategy`, `performance`, `accessibility`, `best_practices`, `seo`, the five
vitals, `final_url`, `ran_at`, `fetch_time`) plus a `lighthouses` map with one
entry per measured run (`mobile`, `desktop`); a score the API could not measure is
`null` (never `0`) and a failed run is `status: "error"` with its `message`. Every
stored observation **carries the run that produced it** (`strategy` is `mobile` or
`desktop`, never `both`): the job stamps it from the target, which is why a monitor
measured on `both` holds one entry per run and its history holds one point per run.
On the
*Web performance* listing the same objects also carry the computed `interval` and
`next_run` of the monitor. The job, its schedule (cadence, weekday, time of day,
the shared timezone), the API key and the history are managed by
`/api/admin/lighthouse` (see the admin section).

The domain expiration watch rides along the same way: `domain_watch`,
`domain_notify`, `domain_warn_days` and the optional manual date
`domain_expires_at` (RFC3339 or `null`). When `domain_watch` is on, the decorated
monitor carries a `domain` object (`domain`, `registrar`, `expires_at`, `source`,
`status`, `rdap_status`, `days_left`, `checked_at`); `expires_at` is `null` (never
the zero timestamp) when the lookup read no date, i.e. when `status` is
`not_found`, `unsupported` or `error`. An incoherent configuration answers
`400 ERR_MONITOR_DOMAIN_INVALID`. When the last lookup went through RDAP the
object also carries `rdap_status`, the registry status list the response
advertised (`["active","client transfer prohibited"]`, RFC 9083); it is absent
for a manual date, for a WHOIS lookup and for every failed or empty lookup, none
of which publish a registry status.

`config.ip_family` (`auto` | `alternate` | `ipv4` | `ipv6`, default `auto`;
see `docs/monitors.md`) is the address family of the probe: `auto` leaves the
choice to the dialer (happy eyeballs - IPv6 is tried first when the name has an
AAAA record, the IPv4 fallback then hides a dead IPv6 path), `alternate` flips
between IPv4 and IPv6 on every execution and the explicit values pin one family.
An unknown value answers
`ERR_MONITOR_CONFIG_INVALID` (`config.ip_family must be one of auto, alternate,
ipv4, ipv6`), and an omitted one keeps `auto`, so a client written before the
field existed cannot break the endpoint.

`template_uuid` links the monitor to the template it follows (`template_name` is
filled by the decoration) and must match the template type. Response `201` with
the decorated monitor. Validation errors use
`ERR_MONITOR_CONFIG_INVALID` / `ERR_MONITOR_TYPE_INVALID` / `ERR_MONITOR_TEMPLATE_INVALID` / `ERR_VALIDATION`
(see `docs/monitors.md` for every field).

### `PUT /api/monitors/:id`

Same body as create. Omitting `notification_ids` keeps the current links;
`[]` clears them.

### `DELETE /api/monitors/:id` -> `204`

Removes the monitor, its state rows (per monitor and per node), notification links
and lock rows before answering. The history it owns — heartbeats, hourly rollups and
web performance runs — is deleted in chunks right after, in the background, so the
request returns in milliseconds instead of waiting for the last 180 days of checks to
be removed (see `docs/database.md` §5, *Deleting a monitor*).

### `POST /api/monitors/:id/pause` and `.../resume`

Stop/start the workers of that monitor (the history is preserved).

### `POST /api/monitors/:id/check` -> `202 {"queued":true,"monitor_id":6}`

### `GET /api/monitors/:id/heartbeats?hours=24&limit=500`

```json
[{"id":4821,"monitor_id":6,"node_id":"up-node-1","status":"up","latency_ms":12,
  "status_code":200,"message":"200 OK","important":true,"created_at":"..."}]
```

### `GET /api/monitors/:id/stats?hours=24&limit=60`

```json
{
  "stats": {"monitor_id":6,"hours":24,"up":1420,"down":2,"pending":0,"total":1422,
            "uptime":99.86,"avg_ms":18.4,"min_ms":8,"max_ms":412,"p95_ms":41},
  "series": [{"status":"up","latency_ms":12,"created_at":"...","node_id":"up-node-1"}]
}
```

### `POST /api/monitors/:id/clone` -> `201`

Body (all optional): `{"name": "...", "copy_notifications": true, "copy_group": true}`.
An empty `name` produces `<name> (copy)`; the heartbeat history and the aggregated
state are never copied, so the copy starts clean. The worker of the new monitor
starts on the node that served the request.

## 4. Monitor groups

| Method | Path | Notes |
|---|---|---|
| GET | `/api/monitor-groups` | list with `monitor_ids` and `monitor_count` |
| POST | `/api/monitor-groups` | create (`{"name": "...", "monitor_ids": [6,7]}`) |
| GET | `/api/monitor-groups/:id` | single group |
| PUT | `/api/monitor-groups/:id` | update; omitting `monitor_ids` keeps the members |
| DELETE | `/api/monitor-groups/:id` | delete the group (the monitors stay) |
| PUT | `/api/monitor-groups/:id/monitors` | `{"monitor_ids": [6,7]}` |
| POST | `/api/monitor-groups/:id/clone` | `{"name": "...", "deep": true, "copy_links": true}` |

A monitor belongs to **one** group: the create/update payload takes `group_id`
(omitted = keep the current group, `0` = no group) and the listing filters with
`?group_id=`. Adding a monitor to a group from the group side (the `monitor_ids`
of `PUT /api/monitor-groups/:id/monitors`) MOVES it out of the group it was in.
Names are unique
(`409 ERR_MONITOR_GROUP_INVALID`) and an unknown id answers
`400 ERR_MONITOR_GROUP_INVALID` / `404 ERR_MONITOR_GROUP_NOT_FOUND`.

`deep: true` also clones the monitors of the group (each one with its `(copy)`
name and, with `copy_links`, its channels); without `deep` the copy
starts empty on purpose, so two groups cannot silently share the same monitors.

### Monitor templates and the bulk importer

| Method | Path | Notes |
|---|---|---|
| GET | `/api/monitor-templates` | list with `monitor_count` (how many monitors follow the template) |
| POST | `/api/monitor-templates` | create (`{name, type, config, defaults}`) |
| GET | `/api/monitor-templates/:id` | single template |
| PUT | `/api/monitor-templates/:id` | update (`{name, description, type, config, defaults, propagate}`) |
| DELETE | `/api/monitor-templates/:id` | delete (the monitors stay) |
| POST | `/api/monitor-templates/:id/clone` | duplicate a template: `{name?, copy_channels?, copy_scope?}` (both switches default to `true`; the copy follows no monitor) |
| POST | `/api/monitor-templates/:id/apply` | bulk edit: `{monitor_ids, fields, dry_run}` |
| POST | `/api/monitor-templates/:id/link-all` | attach the monitors in scope: `{scope?, dry_run?}` -> `{monitors, linked, updated, unlinked, dry_run, scope}` |
| POST | `/api/monitors/bulk` | create from a paste: `{text, template_id, group_id?, active?, dry_run?}` |
| GET | `/api/monitors/tags` | the tags in use with their monitor count (`?type=http` to narrow) |
| POST | `/api/monitors/bulk/tags` | tags in bulk: `{monitor_ids?, group_ids?, tag?, add?, remove?, dry_run?}` |

A **template** is a monitor without a target: `type`, `config` and `defaults`
(interval, timeout, retries, re-notification, `run_on`, channels and the
certificate/domain watches; never the groups or the tags). A monitor can **follow**
a template through `template_uuid` (the template's global uuid), and editing the
template pushes its defaults to every follower unless `propagate` is false.
Authentication is never part of a template: `auth_type`, `basic_user`,
`basic_pass` and `bearer_token` are accepted in the payload for compatibility but
stripped on write, stripped again on read, and the apply path keeps the
credentials the monitor already has (two monitors can follow one template with
different users).
`type` is one of `http`, `keyword`, `tcp`, `dns`, `ssl`, `websocket`, and the
defaults must be coherent with it: a `cert_watch` on a type that cannot read a certificate, a
`domain_watch` on a type without a registrable domain, `run_on=node` without a
`node_id` or an out of range `retries_interval_seconds` answer
`400 ERR_MONITOR_TEMPLATE_INVALID` (the same rules a monitor follows).
The `apply` endpoint only writes the fields listed in `fields` (empty = every
default field) and returns the diff per monitor; it **never touches the target**
of a monitor, not even when `config` is applied. `monitor_ids` and an unknown
field answer `400 ERR_MONITOR_TEMPLATE_INVALID`.

`link-all` attaches the monitors in scope to the template and applies the defaults
to them. The scope is `{kind: "type" | "groups" | "tags", group_uuids?:
[<uuid>], tags?: [...]}`: every monitor of the template type, the monitors of
those groups (a monitor is in scope when it belongs to at least one of them) or
the monitors carrying at least one of those tags (whole tag, case insensitive). A
payload without a scope means the type scope, so a client that only sends
`dry_run` counts every monitor of the template type. `groups` and
`tags` are selections by **uuid** and by **whole tag** on purpose: the template is
synchronised between the cluster nodes, where the local ids of the groups differ,
and a substring match on a comma separated column would silently select
`production` along with `prod`.
A run whose scope has an **outside** (groups or tags) is authoritative: the
selection replaces the scope of the template, so the monitors that follow it from
outside stop following it and are reported as `unlinked` (they keep their row,
their target, their groups and their tags; the detach is a normal edit, so their
revision advances and the cluster propagates it). A template trimmed to one group
therefore stops pushing its defaults into the monitors of another, which is what
keeps the scope true — an additive run would re-link them on the next click and
the selection would mean nothing. The scope over **every monitor of the type** has
no outside and detaches nobody.
The scope of a successful run is **stored on the template** (`link_scope`) and
returned, with the groups pruned of the ones that no longer exist; a scope naming
no existing group is a `400 ERR_MONITOR_TEMPLATE_INVALID` instead of a silent run
over the whole type. A `PUT /api/monitor-templates/:id` that does not carry
`link_scope` **keeps** the stored one (the template dialog does not send it), so
only a link run replaces it.
The response is `{monitors, linked, updated, unlinked, dry_run, scope}`:
`monitors` is the size of the scope, `linked` the monitors that did not follow the
template yet, `updated` the monitors the run wrote (a fresh link or a default that
differed), `unlinked` the followers released by an authoritative run and `scope`
the normalized selection that was stored. `dry_run: true` writes nothing at all
(neither the monitors nor the scope) and returns the same counts, which is the
preview the dialog shows.

The **tag vocabulary** (`GET /api/monitors/tags`) answers
`[{tag, monitors}]`, most used first then alphabetical, with `Ops` and `ops`
counted once under the spelling of the first monitor that used it: the tags live in
one comma separated column, so the API has to be the place that splits and counts
them.

`POST /api/monitors/bulk/tags` adds (`add`) and removes (`remove`) tags on a
selection of monitors, and answers
`{selected, updated, unchanged, failed, dry_run, changes: [{monitor_id, name,
tags_before, tags_after, status, error?}]}`. The selection is the **union** of
`monitor_ids`, the monitors of `group_ids` and the monitors carrying `tag` (at
least one of the three is required: an empty selection is never everything). Both
`add` and `remove` may be given at once, which is what a **rename** is (`tag:
"prod"`, `remove: ["prod"]`, `add: ["production"]`), and a run with neither is a
`400 ERR_MONITOR_BULK_INVALID`. A row that already carries exactly those tags is
reported as `unchanged` and **not rewritten** (its revision does not move), a row
that would push the list past the 255 character column fails alone with a message,
and every written row goes through the ordinary monitor edit path (validation,
revision bump, cluster propagation). `dry_run: true` returns the same before/after
without writing.

The **bulk importer** parses `name,target[,type,keyword,tags,interval]` (comma,
semicolon or tab; header, `#` comments and blank lines ignored), validates every
row against the template and answers a per row report. The `type` column accepts
every monitor type (`http`, `keyword`, `tcp`, `dns`, `ssl`, `websocket`); a row
that overrides the type of its template keeps the scheduling defaults and the channels but is
not linked to it (`template_uuid` stays empty), because a template never describes
another probe.

```json
{"parsed":3,"created":2,"dry_run":0,"skipped":1,"failed":0,
 "rows":[{"line":1,"name":"API","status":"created","monitor_id":12},
         {"line":2,"name":"API","status":"duplicate","error":"a monitor with the same name or target already exists"}]}
```

`status` is `dry_run`, `created`, `duplicate`, `invalid` or `failed`; with
`dry_run: true` nothing is written and the report is the preview the UI shows.
See `docs/monitors.md` §8 for the format details.

## 5. Notifications

| Method | Path | Notes |
|---|---|---|
| GET | `/api/notifications` | list with `monitor_ids` and `system_ids` |
| GET | `/api/notifications/:id` | single channel |
| POST | `/api/notifications` | create (see `docs/notifications.md`) |
| PUT | `/api/notifications/:id` | update |
| DELETE | `/api/notifications/:id` | delete links + logs |
| POST | `/api/notifications/:id/test` | immediate test delivery, returns a `NotificationLog` |
| GET | `/api/notifications/logs?limit=100` | delivery history |

### `POST /api/notifications` and `PUT /api/notifications/:id`

Body: the writable fields of `models.Notification` (`name`, `type`, `active`,
`is_default`, `resend_interval_seconds`) plus the `config` block of that type
(see `docs/notifications.md` for every field).

The response-only fields stay out of the request: `created_at`/`updated_at` are
`time.Time`, so echoing them back as an empty string is rejected with
`ERR_INVALID_PAYLOAD`, and the monitor links belong to `notification_ids` on the
monitor (`PUT /api/monitors/:id`), not to this endpoint. Numbers are numbers on
the wire too (`{"port": 587}`, never `{"port": "587"}`: the numeric inputs of the
UI emit strings, the API does not accept them).

The response of both endpoints is the stored channel with the read-only fields
computed, exactly like the two `GET`s: `monitor_ids` and `system_ids` are arrays (`[]` when the
channel is linked to nothing, never `null`) and `created_at`/`updated_at` carry
the persisted timestamps.

Validation problems answer `400` with `ERR_NOTIFICATION_CONFIG_INVALID` and the
offending field in `message` (`config.webhook.url must start with http:// or
https://`, `config.telegram.token must look like <bot id>:<secret>`); the UI
shows that detail next to the translated sentence.

## 6. Status pages

| Method | Path | Notes |
|---|---|---|
| GET | `/api/status-pages` | list with `monitors_count` (explicit + group members) and `groups_count` |
| POST | `/api/status-pages` | create (`monitor_ids` optional) |
| GET | `/api/status-pages/:id` | `{"page": {...}, "monitors": [links], "groups": [links]}` |
| PUT | `/api/status-pages/:id` | update |
| DELETE | `/api/status-pages/:id` | delete |
| POST | `/api/status-pages/:id/clone` | clone (`name`, `slug`, `copy_monitors`, `copy_groups`; the copy always starts with subscriptions off) |
| GET | `/api/status-pages/:id/monitors` | ordered selection |
| PUT | `/api/status-pages/:id/monitors` | `{"monitor_ids":[6,7,8]}` (order = display order) |
| GET | `/api/status-pages/:id/groups` | groups included, in page order |
| PUT | `/api/status-pages/:id/groups` | `{"groups":[{"group_id":1,"display_name":"Edge"}]}` |
| PUT | `/api/status-pages/:id/order` | manual order per section: `{"monitor_ids":[6,7,8]}` — the explicit monitors then each group's members, blocks concatenated; an id that is not on the page is refused; `monitor_order` (`manual`, `alphabetical`, `type`) reorders every block at render time |
| GET | `/api/status-pages/:id/subscribers` | paginated opt-in subscribers (`page`, `size`, `q`) |
| DELETE | `/api/status-pages/:id/subscribers/:subscriber_id` | remove one subscriber (tombstoned on the peers) |
| POST | `/api/public/status/:slug/subscribe` | **public** double opt-in (`email`, `locale`, optional `recaptcha_token`) |
| GET | `/api/public/status/:slug/confirm?token=…` | **public** confirmation link (302 to `/status/<slug>?subscription=confirmed｜invalid`) |
| GET | `/api/public/status/:slug/unsubscribe?token=…` | **public** unsubscribe link (302 to `/status/<slug>?subscription=unsubscribed｜invalid`) |
| GET | `/api/public/status/:slug` | **public** payload rendered by the page |
| GET | `/api/public/status/:slug/badge.svg` | **public** shields.io style badge |

A page renders the union of the explicit `monitor_ids` and the members of the
groups linked to it: adding a monitor to a group publishes it on every page that
includes the group, without editing the page. The public payload carries
`monitors` (the ordered union) and `groups` (the same list split into sections:
one per group plus the monitors that are in no group), so a monitor is never
rendered twice. An unknown `group_id` answers `400 ERR_MONITOR_GROUP_INVALID`.

The subscription fields of a page are `subscription_enabled`,
`subscription_smtp_uuid` (the **uuid** of an SMTP channel) and
`subscription_delay_minutes` (5–1440, multiple of 5, default 10). The public
payload adds the runtime `subscription_available`, which is true only when the
switch is on and the channel exists and is active. The subscribe endpoint is
anti-enumerating (same answer for a new, pending or existing address) and rate
limited to 5 requests/minute per IP. The subscriber listing answers
`{"subscribers":[…],"total":N,"page":1,"size":25}` and includes unsubscribed
rows; the tokens are never part of any API response.

## 7. Cluster

| Method | Path | Notes |
|---|---|---|
| GET | `/api/cluster/status` | node identity, role, key, settings, nodes |
| GET | `/api/cluster/nodes` | node registry |
| POST | `/api/cluster/join` | join/register (see `docs/clustering.md`) |
| POST | `/api/cluster/leave` | `{"node_id":"up-node-2"}` (empty = self) |
| POST | `/api/cluster/primary` | `{"node_id":"br01"}` (empty = self): move the primary role; `409` in federated mode |
| GET | `/api/cluster/settings` | strategies |
| PUT | `/api/cluster/settings` | `{"failure_strategy":"QUORUM","node_unavailable_strategy":"MARK_DEGRADED","notification_sender":"ANY_WITH_LOCK"}` |
| GET | `/api/cluster/private-key` | `{"private_key":"..."}` |
| POST | `/api/cluster/private-key/regenerate` | rotates the key |
| POST | `/api/cluster/heartbeat` | refresh liveness, returns `{"online":[],"offline":[]}` |
| GET | `/api/cluster/sync/status` | federated view of this node: peers, settle state, outbox cursor (`last_change_id`), last manifest result, conflicts and dead letters (session) |
| POST | `/api/cluster/sync/publish` | republish the configuration this node already holds but never emitted (rows written while it was not federated): `{monitors, monitor_groups, monitor_templates, status_pages, status_page_subscribers, notifications, systems, monitor_group_members, monitor_notifications, system_notifications}`, all `0` when there was nothing to publish (session) |

The signed **peer API** is node to node only and is never called by a browser:
`GET /api/cluster/sync/{ping,changes,manifest,snapshot,votes,settings}`,
`GET /api/cluster/sync/systems/{history,observations,containers,smart}` and
`POST /api/cluster/sync/now`, all authenticated with the HMAC headers above. The
routes always answer (a node with `CLUSTER_PEER_API=false` replies `403`, not
`404`). See [clustering-modes.md](clustering-modes.md) §11.

## 8. Settings, tokens and IP rules

| Method | Path | Notes |
|---|---|---|
| GET | `/api/admin/settings` | locale/theme/clock defaults, the global uptime period and the history retention + instance info |
| GET | `/api/admin/recaptcha` | login protection (Google reCAPTCHA **v3**) of the login form and the public subscription form: `{client_id, client_secret, min_score, enabled}` (`enabled` is derived: both keys stored or none; `min_score` is `0.1`-`0.9`, `0.5` when never set) |
| PUT | `/api/admin/recaptcha` | `{"client_id":"6Le...","client_secret":"6Le...","min_score":0.5}` -> the same payload. Both keys or neither, and a threshold inside `0.1`-`0.9` (`400 ERR_VALIDATION`); `min_score` omitted or `0` becomes `0.5`, an empty pair switches the captcha off. Applies to the next request, no restart |
| PUT | `/api/admin/settings` | `{"default_locale":"pt-BR","default_theme":"dark","time_format":"24h","timezone":"America/Sao_Paulo","app_name":"Up","heartbeat_retention_days":90,"uptime_window_hours":168}` -> `204` (`time_format` is `auto`, `12h` or `24h`; `timezone` is an IANA name, shared by the daily certificate/domain and web performance jobs; `uptime_window_hours` is `24`, `168`, `336` or `720`; `heartbeat_retention_days` is `0`-`3650`, `0` = never purge). Every field is optional |
| GET | `/api/admin/maintenance/heartbeats` | `{retention_days, default_days, max_days, total, oldest, newest, would_delete, cutoff?}` |
| POST | `/api/admin/maintenance/heartbeats/purge` | deletes the history older than the retention: `{}` uses the configured days, `{"days": 90}` overrides it -> `{deleted, days, before}` |
| GET | `/api/tokens` | API tokens (never the secret) |
| POST | `/api/tokens` | `{"name":"ci","scopes":["read"],"expires_in_days":30}` -> the plain token **once** |
| PUT | `/api/tokens/:id` | rename / rescope / change expiry |
| POST | `/api/tokens/:id/revoke` | `204` |
| DELETE | `/api/tokens/:id` | `204` |
| GET | `/api/ip-rules` | `{"rules":[],"client_ip":"...","bypassed":false}` |
| POST | `/api/ip-rules` | `{"cidr":"203.0.113.0/24","action":"allow","scope":"dashboard","note":"office"}` |
| PUT | `/api/ip-rules/:id` | update |
| DELETE | `/api/ip-rules/:id` | `204` |

### Daily expiry job (Admin > TLD/SSL expiration)

| Method | Path | Notes |
|---|---|---|
| GET | `/api/admin/expiry` | `{settings, parsers, defaults, last_run_day, next_run}` |
| PUT | `/api/admin/expiry` | job settings: `check_time` (`03:00`), `check_timezone` (IANA, mirrored from the shared `timezone` of `/api/admin/settings`), `rdap_enabled`, `whois_enabled`, `rate_limit_ms`, `timeout_seconds` |
| POST | `/api/admin/expiry/run` | runs the daily check now (deduplicated targets) -> `{ran: true, at}` |
| GET | `/api/admin/expiry/targets` | the deduplicated worklist: `{targets, count}` (no lookup is performed) |
| POST | `/api/admin/expiry/targets/refresh` | refreshes ONE target: `{kind, target}` -> `{ran: true, kind, target, monitors, at}` |
| GET | `/api/admin/expiry/whois-parsers` | the per-TLD rules |
| POST | `/api/admin/expiry/whois-parsers` | `{tld, server, expiry_regex, date_layouts, not_found_pattern, min_interval_ms, enabled, note}` -> `201` |
| PUT | `/api/admin/expiry/whois-parsers/:id` | update |
| DELETE | `/api/admin/expiry/whois-parsers/:id` | `204` |
| POST | `/api/admin/expiry/whois-parsers/test` | runs a candidate rule against a live `domain` or a pasted `raw` response -> `{ok, raw, not_found, expires_at?, days_left?, error?}` |
| POST | `/api/admin/expiry/whois-parsers/reset` | **destructive**: deletes every rule (custom ones included) and installs the built-in table again -> `{parsers, count}` |
| GET | `/api/admin/lighthouse` | web performance job: `{settings, defaults, intervals, weekdays, last_run_day, next_run, retention_days, retention_max, retention_default, stats}` |
| PUT | `/api/admin/lighthouse` | job settings: `enabled`, `check_time` (`04:00`), `check_timezone` (IANA, mirrored from the shared `timezone` of `/api/admin/settings`), `interval` (`weekly`, the cadence of a monitor that carries none), `weekday` (`monday`, anchors the weekly cadence), `rate_limit_ms` (`300000`), `timeout_seconds` (`90`), `api_key`, plus the optional `retention_days` |
| POST | `/api/admin/lighthouse/run` | measures every deduplicated `url + strategy` target now -> `{ran: true, at}` (asynchronous, paced by the job limiter) |
| GET | `/api/admin/lighthouse/monitors` | the monitors that measure their page, with their last observation and its computed `interval` + `next_run`: `{monitors, count, stats, interval_default, retention_days, next_run}` |
| POST | `/api/admin/lighthouse/monitors/:id/run` | measures ONE monitor now (both runs when its strategy is `both`) -> `{ran: true, at, result?, results?}` |
| GET | `/api/admin/lighthouse/monitors/:id/history` | the runs of one monitor, oldest first (the chart data): `{monitor_id, runs, count}`. Optional `?limit=N` keeps the N newest runs (capped at 1000) |
| POST | `/api/admin/lighthouse/purge` | **destructive**: deletes the runs older than `{days}` (the configured retention when omitted) -> `{deleted, days, before}` |

`settings` is the whole configuration in one object; `defaults` is what an empty
install uses, so the UI can offer a "restore defaults" action. Incoherent values
answer `400 ERR_VALIDATION` (bad time, unknown timezone, out of range rate limit
or timeout, an uncompilable regex, a regex without a capture group).

A registry lookup always dials both families (Go's happy eyeballs: the family of
the first resolved address is tried at once and the other one follows 300 ms
later, sharing the one deadline). There is no address family setting on purpose:
the two paths of a registry host are not equivalent — a Docker network is
IPv4-only unless it is created with IPv6 enabled, so a container on an IPv4-only
network has no IPv6 route even when the machine that runs it does, and a registry
that only answers over IPv6 is then unreachable. Pinning the family only replaced
a timeout with an immediate `connect: network is unreachable`; the fix is to give
the container an IPv6 route. Both shipped compose files already enable IPv6 on
their compose network (`enable_ipv6: true` with a ULA subnet), and the host-network
files (`network_mode: host` via `docker-compose-host.yml` /
`docker-compose-host-bundle.yml`) remain alternatives; see "Network egress" in
the README. When a lookup does fail, the error lists **every** resolved address
with its own error (instead of only the family Go tried first), and it names the
route to check when the IPv6 addresses are the unreachable ones.

`GET /api/admin/expiry/whois-parsers` answers the stored rules. A fresh install
starts with the built-in table of `models.DefaultWhoisParsers()` (the TLDs
without RDAP whose registry publishes the expiration over WHOIS), which the boot
seed installs **only when the table is empty**: an edit or a deletion survives
every restart, and the reset endpoint above is the explicit way back.

The `server` field of a rule takes precedence, and the built-in table answers the
same question for the TLDs it knows before the lookup falls back to the
`whois.iana.org` referral — so a seeded TLD never queries IANA.

`date_layouts` holds Go reference layouts separated by `;`; the recommended value
is ISO 8601 (`2006-01-02T15:04:05Z07:00;2006-01-02`) and the common registry
shapes are tried automatically after the configured ones.

Every target of `/api/admin/expiry/targets` looks like:

```json
{
  "kind": "domain",
  "key": "example.com",
  "label": "example.com",
  "domain": "example.com",
  "manual": false,
  "monitors": [{ "id": 4, "name": "site", "status": "ok", "days_left": 42,
                 "expires_at": "2027-05-01T00:00:00Z", "checked_at": "2026-09-24T03:00:00Z",
                 "rdap_status": ["client transfer prohibited"] }],
  "status": "ok", "days_left": 42, "expires_at": "2027-05-01T00:00:00Z",
  "checked_at": "2026-09-24T03:00:00Z", "rdap_status": ["client transfer prohibited"]
}
```

The target summary (`status`, `days_left`, `expires_at`, `checked_at`,
`rdap_status`) is the most urgent observation of its monitors: the smallest
remaining validity among the ones that have a date, or the first reported status
when none has one; `rdap_status` is the registry status list of that same
observation, so it is present on a `domain` target only (never on a
`certificate`, on a manual target or when the lookup fell back to WHOIS).
`kind` is `certificate` (key `host:port|sni`) or `domain`; a `manual` target only
exists because of the date typed in the monitor form. Refreshing an unknown
target answers `404 ERR_NOT_FOUND`, an unknown `kind` or an empty `target`
answers `400 ERR_VALIDATION`, and a node without the job answers `503`.

## 9. Real time channel

`GET /api/ws` (WebSocket, session cookie). Client -> server messages:

```json
{"action":"subscribe","topics":["heartbeat","monitor.","notification.log","cluster."]}
{"action":"ping"}
```

Event types published by the server (envelope
`{"type":"...","payload":{...},"at":"..."}`):

| Type | Payload |
|---|---|
| `heartbeat` | `monitor_id`, `node_id`, `status`, `latency_ms`, `status_code`, `message`, `created_at` |
| `monitor.status` | `monitor_id`, `status`, `previous`, `changed`, `votes`, `message`, `latency_ms`, `checked_at` |
| `monitor.created` / `monitor.updated` / `monitor.deleted` | the monitor or `{id}` |
| `notification.created` / `notification.updated` / `notification.deleted` | the channel |
| `notification.log` | the delivery log entry |
| `cluster.nodes` / `cluster.settings` / `cluster.key` | cluster events |

The hub sends a ping every 25 s and drops clients that do not answer (60 s).

## 10. Public REST API (`/api/v1`)

Requires a bearer token and is documented in full in `docs/public-api.md`:

| Method | Path | Scope |
|---|---|---|
| GET | `/api/v1/status` | read |
| GET | `/api/v1/monitors` | read |
| GET | `/api/v1/monitors/:id` | read |
| GET | `/api/v1/monitors/:id/heartbeats` | read |
| GET | `/api/v1/monitors/:id/uptime` | read |
| POST | `/api/v1/monitors/:id/pause` / `resume` | write |
| GET | `/api/v1/status-pages/:slug` | read |
| POST | `/api/v1/analyze` | read (runs the probes against a target, stores nothing) |
| GET | `/api/v1/systems` | read (hardware monitoring, alerts and one time secrets stripped) |
| GET | `/api/v1/systems/overview` | read |
| GET | `/api/v1/systems/:id` | read |
| GET | `/api/v1/systems/:id/history` | read |
| GET | `/api/v1/systems/:id/metrics` | read |
| GET | `/api/v1/systems/:id/containers` | read |
| GET | `/api/v1/systems/:id/smart` | read |

The hardware monitoring is the one surface that exists twice: the dashboard tree
of section 6 (`/api/systems*`, session authenticated, read **and** write) and the
read only mirror above (`/api/v1/systems*`, bearer token). The two answer the same
payloads; the mirror drops the alert rules and the one time credentials, and the
write half (create, edit, delete, token rotation, alert rules, SMART refresh) is
only in the dashboard tree.

## 11. Error codes

The complete, stable catalogue (also present in `web/src/locales/*.json` under
`errors`):

| Code | HTTP | Meaning |
|---|---|---|
| `ERR_INTERNAL` | 500 | unexpected failure |
| `ERR_VALIDATION` | 400 | invalid field |
| `ERR_INVALID_PAYLOAD` | 400 | malformed JSON body |
| `ERR_NOT_FOUND` | 404 | unknown record |
| `ERR_ALREADY_EXISTS` | 409 | duplicate |
| `ERR_DATABASE` | 500 | database failure |
| `ERR_FORBIDDEN` | 403 | not allowed |
| `ERR_RATE_LIMITED` | 429 | too many requests |
| `ERR_ROUTE_NOT_FOUND` | 404 | unknown API route |
| `ERR_AUTH_REQUIRED` | 401 | no/invalid session |
| `ERR_AUTH_INVALID_CREDENTIALS` | 401 | wrong e-mail or password |
| `ERR_AUTH_RATE_LIMITED` | 429 | too many login attempts |
| `ERR_AUTH_DOMAIN_NOT_ALLOWED` | 403 | e-mail outside `KEYCLOAK_ACCOUNTS` |
| `ERR_RECAPTCHA_FAILED` | 403 | reCAPTCHA v3 token rejected (validation failed, wrong action or score below `recaptcha_min_score`) |
| `ERR_RECAPTCHA_MISSING` | 403 | captcha is enabled and the request carried no `recaptcha_token` |
| `ERR_AUTH_STATE_INVALID` | 400 | expired OIDC state |
| `ERR_AUTH_PROVIDER_ERROR` | 403 | identity provider error |
| `ERR_AUTH_METHOD_DISABLED` | 403 | endpoint not enabled for the configured method |
| `ERR_MONITOR_NOT_FOUND` | 404 | unknown monitor |
| `ERR_MONITOR_TYPE_INVALID` | 400 | unknown monitor type |
| `ERR_MONITOR_CONFIG_INVALID` | 400 | invalid type specific option |
| `ERR_MONITOR_DOMAIN_INVALID` | 400 | invalid domain expiration configuration |
| `ERR_NOTIFICATION_NOT_FOUND` | 404 | unknown channel |
| `ERR_NOTIFICATION_CONFIG_INVALID` | 400 | invalid channel configuration |
| `ERR_NOTIFICATION_SEND_FAILED` | 500 | delivery failed |
| `ERR_CLUSTER_DISABLED` | 403 | clustering disabled on this node |
| `ERR_CLUSTER_KEY_INVALID` | 403 | wrong cluster private key |
| `ERR_CLUSTER_JOIN_FAILED` | 400 | primary unreachable/rejected |
| `ERR_CLUSTER_PRIMARY_IS_SELF` | 409 | the reported primary is this node |
| `ERR_CLUSTER_PRIMARY_DERIVED` | 409 | federated cluster derives its leader (`CLUSTER_LEADER_MODE`) |
| `ERR_CLUSTER_STRATEGY_INVALID` | 400 | unknown strategy |
| `ERR_IP_BLOCKED` | 403 | blocked by an IP rule |
| `ERR_IP_RULE_INVALID` | 400 | invalid CIDR/action/scope |
| `ERR_TOKEN_REQUIRED` | 403 | missing bearer token |
| `ERR_TOKEN_INVALID` | 403 | unknown/mismatched token |
| `ERR_TOKEN_EXPIRED` | 403 | expired or revoked |
| `ERR_TOKEN_SCOPE_INSUFFICIENT` | 403 | scope missing |
| `ERR_STATUS_PAGE_NOT_FOUND` | 404 | unknown slug |
| `ERR_STATUS_PAGE_NOT_PUBLIC` | 403 | page hidden from anonymous visitors |
| `ERR_STATUS_PAGE_SLUG_TAKEN` | 409 | duplicate slug |
| `ERR_SYSTEM_NOT_FOUND` | 404 | unknown system |
| `ERR_SYSTEM_NAME_TAKEN` | 409 | a system with that name already exists |
| `ERR_SYSTEM_AGENT_AUTH` | 403 | the agent presented an unknown token, a token of another machine or a different fingerprint |
| `ERR_SYSTEM_AGENT_BUSY` | 409 | the action needs the agent connection, which another node holds |
| `ERR_BOOT_STARTING` | 503 | the API is up but the boot has not finished (phase in `/api/boot`) |
| `ERR_BOOT_FAILED` | 503 | a boot step failed for another reason (the log names it) |
| `ERR_DB_UNREACHABLE` | 503 | the server never answered: `DB_HOST`, `DB_PORT`, the server or the network |
| `ERR_DB_CREDENTIALS` | 503 | `DB_USERNAME`/`DB_PASSWORD` refused (or the host is not allowed) |
| `ERR_DB_MISSING` | 503 | `DB_DATABASE` does not exist (Up only creates its tables inside it) |
| `ERR_DB_MIGRATION_FAILED` | 503 | the connection works but the automatic migrations failed or lack rights |

The six `ERR_BOOT_*`/`ERR_DB_*` codes are what the SPA turns into the boot screen
(or into the degraded banner once it is serving): they are the only reason it
shows that screen, so a network level failure (a proxy in front of a stopped
process) keeps the normal routing. `database.Backfill*` and the automated
migrations answer with `ERR_DB_MIGRATION_FAILED`, a wrong or missing database
with `ERR_DB_CREDENTIALS`/`ERR_DB_MISSING`; see `internal/boot/classify.go`.

## 12. Conventions

- Timestamps are RFC3339 in UTC (`2026-09-22T18:00:00.123456789Z`).
- Heartbeat `status` is a string (`up`/`down`/`pending`/`maintenance`); the
  aggregated monitor status adds `degraded`/`unknown`.
- `notification_ids` is always present on a monitor (possibly empty), and so is
  `group_id` / `group_name` (`0` and `""` when the monitor belongs to no group).
- The public API masks credentials (`basic_pass`, `bearer_token` -> `***`) unless
  `?include_secrets=true` is passed.
- Monitor templates never return credentials: a template holds neither
  `auth_type` nor `basic_user`/`basic_pass`/`bearer_token` (they belong to the
  monitors, see [monitors.md](monitors.md) §8).
- `Cache-Control: no-store` is set on public status/badge responses.
