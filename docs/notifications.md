# Up - Notifications

> Notifications are delivered by the
> [shoutrrr](https://github.com/nicholas-fedor/shoutrrr) engine. The UI exposes
> five channels - **SMTP**, **Webhook**, **Slack**, **Discord** and
> **Telegram** - and each monitor can be linked to any number of them.

## 1. When a notification is sent

The trigger is a **status transition of the aggregated status**, never the raw
result of a single check:

```mermaid
flowchart LR
  A[heartbeat stored] --> B[aggregate the votes of the online nodes]
  B --> C{"state changed?\n(monitor_states)"}
  C -->|no| D{"resend interval\nelapsed and still down?"}
  C -->|yes| E[elect the sender node]
  D -->|yes| E
  D -->|no| F[do nothing]
  E --> G[deliver to every linked channel]
  G --> H["notification_logs(row per channel)"]
```

- `unknown -> down` (the very first check of a new monitor) **does not** notify:
  the first verdict only initialises `monitor_states`. This avoids a wave of
  alerts when a monitor is created.
- `up -> down`, `down -> up` and `degraded` transitions notify.
- `pending`, `unknown` and `maintenance` are observational states, not verdicts:
  a transition into or out of them does not page as a synthetic DOWN/UP.
- Retries mark the heartbeat `important=false` and notifications are only
  evaluated after the retry budget is exhausted.
- `resend_interval_seconds` exists at the monitor level and at the channel level,
  and the **larger** value wins (`models.EffectiveResendInterval`): a channel can
  ask to repeat more often than its monitor does, never less often. Only the
  channels that can actually receive a "down" alert count (active ones whose link
  has `on_down`), because the interval decides whether *they* are attempted again.
- The re-notification clock (`monitor_states.notified_at`) advances only when at
  least one channel was attempted. An incident evaluated while the monitor has no
  eligible channel therefore stays re-evaluable, so linking a channel while the
  monitor is down sends the alert on the next check (at most one attempt per
  notification-lock window, see `NotificationLockWindowSeconds`). A channel that was
  attempted and **failed** does advance the clock: the error is in the delivery log,
  and re-sending a broken endpoint on every check is what the resend interval is for.

### Certificate and domain events

`cert_expiring`, `cert_expired`, `domain_expiring` and `domain_expired` do not
come from a status transition: they come from the TLS certificate a probe read
(see `docs/monitors.md` §9) or from the registry expiration of the monitor's
domain (see `docs/monitors.md` §10). They are delivered through the same channels
and the same `on_down` link flag, and the transport is deduplicated per day and
per threshold, so several cluster nodes watching the same certificate or domain
produce a single message.

Every message also carries the URL of the page it is about - the monitor detail
for a status event, the expiry worklist for these reminders - see
*Where a notification links to* in §2.

### Hardware alerts (`system_*`)

A machine (see `docs/hardware-monitoring.md`) has its own four events, produced by
the alert rules of that machine rather than by a probe:

| Event | Sent when | Link toggle |
|---|---|---|
| `system_down` | the `down` rule fires: the agent stopped reporting for the listing grace plus the configured minutes | `on_down` |
| `system_up` | that rule recovers (samples resume) and it had fired | `on_up` |
| `system_threshold` | any metric rule crosses its threshold: a numeric rule sustained over its window or a count rule (`container`, `smart`) reaching its threshold | `on_threshold` |
| `system_recovered` | that rule comes back under or below its threshold and it had fired | `on_recovered` |

They are delivered to the channels linked to the **machine**, which is a separate
list from the monitor links: a channel may watch the probes, the boxes or both.
Each link carries the four toggles above, and a channel with the event switched
off is skipped entirely — no delivery and no `notification_logs` row.

The edges are claimed through the rule's latch (`system_alerts.triggered`), so a
cluster sends each of them once even when the agent connection moves between nodes,
and a recovery is only announced when the alert had actually fired.

The payload keeps the shape of a status event (`event`, `monitor`, `type`,
`target`, `status`, `message`, `node`, `timestamp`, `dashboard_url`) and adds the
hardware fields for a consumer that wants to route a box apart from a probe:
`system`, `system_host`, `metric` (`down`, `cpu`, `memory`, `disk`, `container`,
`smart`, ...), `value`, `threshold` (every rule except `down`) and `min_minutes`.

## 2. Channels

### SMTP (e-mail)

| Field | Notes |
|---|---|
| `host`, `port` | e.g. `smtp.example.com:587` |
| `username`, `password` | optional (relay without auth) |
| `from` | envelope sender |
| `to` | one or more addresses, comma separated |
| `secure` | `true` = implicit TLS from the first byte (port 465); `false` = STARTTLS when offered, plain otherwise |
| `use_html` | sends a small HTML table instead of plain text |
| `skip_tls_verify` | accepts self-signed certificates (internal relays) |
| `subject_prefix` | prepended to the subject, default `[Up]` |
| `pool_window_seconds` | `0` (default) sends every alert immediately. A positive value holds alerts for this SMTP channel for that many seconds and delivers the alerts queued in the same window together in **one e-mail** to the same recipients; clamped to `0..3600` |

### SMTP alert pool

An SMTP channel can merge simultaneous failures into one message instead of
sending one e-mail per monitor. Set **Alert pool window (seconds)** on the channel
(a positive value, at most 3600):

1. The first alert opens a window of that many seconds. Every alert for the same
   channel during the window joins the same batch (the window is fixed from the
   first alert, so a continuous stream of failures cannot postpone the mail).
2. When the window closes, the scheduler sends one e-mail to the channel's
   recipients. A batch with one alert keeps the normal subject and body; a batch
   with several alerts uses a subject such as `[3 alerts] api, db, web` and lists
   every alert (monitor, target, status, detail, time and link) in the body.
3. The batch claim is atomic in the database, so only one cluster node sends it.
   Each queued alert produces its own `notification_logs` row with the shared
   delivery result, keeping the history readable per monitor.
4. Channels with `pool_window_seconds: 0` (the default) keep the immediate
   one-alert-per-e-mail behaviour. Test messages always leave immediately. The
   pool works for every event dispatched to the channel (status, certificate,
   domain and hardware alerts) and is scoped per SMTP channel — link the monitors
   that should share a digest to the same channel.

Under the hood the settings are translated into a shoutrrr URL
(`internal/notify/urls.go`):

```
smtp://user:pass@host:port/?fromaddress=up@example.com&toaddresses=a@x,b@y&subject=[Up]%20...&usehtml=yes&encryption=Auto&usestarttls=yes
```

The same channel can be selected by a public status page to send its opt-in
subscription mails ([status-pages.md](status-pages.md) §6). Those messages are
localized per subscriber and addressed one recipient at a time: the channel owns
the server/credentials/sender, `SendSMTPTo` overrides only the recipient and the
subject, and **no `notification_logs` row is written** for them (they are not
monitor alerts, and one row per subscriber would copy the subscriber list into
the delivery history).

### Webhook

| Field | Notes |
|---|---|
| `url` | `http://` or `https://` (plain HTTP sets `disabletls=yes` on the shoutrrr side). The URL reaches the target **unchanged**: a token in the query (`https://target/hook?token=…`) and userinfo Basic auth (`https://user:pass@target/…`) are both delivered, so targets that authenticate through the URL keep working. A query parameter named after a shoutrrr generic setting (`method`, `contenttype`, `template`, `title`, `titlekey`, `messagekey`, `disabletls`) is escaped with the `__` prefix (`format.EscapeKey`) and restored by shoutrrr, so `?method=GET` arrives at the target as `method=GET` while the `method` field keeps controlling the request verb. Parameters prefixed with `@` or `$` are shoutrrr's own syntax for headers and template data: they arrive as request headers (or as template data), not as query parameters |
| `method` | GET, POST, PUT, PATCH, DELETE (default POST) |
| `content_type` | default `application/json` |
| `headers[]` | extra headers (`@Header` query parameters internally); the dialog has a name/value editor for them |
| `body_template` | Go `text/template` rendered by Up before the request; empty means "use the default below", which is what the dialog sends. A value that can carry a quote, a backslash or a newline (`message`, `monitor`, `group`, `node`, ...) has to be rendered with `{{json .Field}}` instead of sitting raw inside a quoted string: see *Escaping* below |

Default body template (applied by the API when `body_template` is empty, so it is
what a channel created from the UI uses):

```json
{
  "event": {{json .Event}},
  "monitor": {{json .MonitorName}},
  "type": {{json .MonitorType}},
  "target": {{json .MonitorURL}},
  "dashboard_url": {{json .DashboardURL}},
  "status": {{json .Status}},
  "message": {{json .Message}},
  "domain_statuses": {{json .DomainStatuses}},
  "domain_statuses_csv": {{json .DomainStatusCSV}},
  "tags": {{json .MonitorTags}},
  "group": {{json .MonitorGroup}},
  "group_id": {{.MonitorGroupID}},
  "latency_ms": {{.LatencyMS}},
  "node": {{json .NodeID}},
  "timestamp": {{json .Timestamp}}
}
```

**Escaping.** Every value of the block goes through the `json` helper instead of
standing raw inside a quoted string. A check detail is quoted Go text
(`keyword "hello" matched (200 - OK)`, `Get "https://x/health": dial tcp ...`) and
a monitor, group or node name is free text, so a raw `"message": "{{.Message}}"`
stops being valid JSON the moment the value holds a double quote, a backslash, a
tab or a newline. The target then refuses the request - the payload never reaches
the workflow, and n8n answers `422 Unprocessable Entity` with `Failed to parse
request body` (§6). A template written by hand has to do the same:
`"message": {{json .Message}}`. For ordinary values the helper renders exactly
the bytes the raw placeholder rendered (`"down"` is still `"down"`), so only the
values that used to break the payload change.

The API fills `body_template` with the block above whenever it is left empty
(`Notification.Normalize`), so this is what a channel created or saved from the
dialog renders. A row with no template at all falls back to
`Message.jsonPayload()`: the same fields plus `instance_url`, `dashboard_url` and
`tags_csv`, which a template can reach through `{{.InstanceURL}}`,
`{{.DashboardURL}}` and `{{.TagsCSV}}`. The group is a single value: `group` and
`group_id` are the group of the monitor (`""` and `0` when it belongs to none).
Adding `group`, `group_id`, `dashboard_url`, `domain_statuses` or
`domain_statuses_csv` to the block only affects the channels created or saved
after the change, with one exception: a channel that still carries a *shipped*
default is upgraded in place (the next two paragraphs), so it picks the new fields
up as soon as the release is running. A template you wrote by hand keeps its lines
verbatim - a channel written before `dashboard_url` existed never renders it until
the line is added by hand - and `domain_statuses` / `domain_statuses_csv` are
`[]`/`""` for every event that is not a domain reminder. The `json` helper changed
what the *shipped* block itself looks like, so a channel that stored an older
default would have kept the raw interpolation forever (the dialog textarea has no
*reset* button and `Normalize` only fills an EMPTY template). That one is repaired
instead of left to the operator: a stored template that is a copy of a default an
older release shipped - the `"message": "{{.Message}}"` block in any of its
historical spellings, whatever its line endings or indentation - is replaced by
the block above when the channel is **read**, when it is **saved** and by a boot
pass (`database.BackfillWebhookBodyTemplates`), so a channel that was created
before the change delivers again right after the upgrade without editing
anything. A template *you* wrote is never rewritten: Up cannot tell which of its
lines were meant as JSON.

Such a hand written template is refused when it is saved: `POST`/`PUT` of a
webhook channel renders it with a check detail that carries a quote, a backslash
and a newline (`notify.BodyTemplateProblem`), and answers
`400 config.webhook.body_template is refused: ...` naming the reason - the byte
that does not parse, or the placeholder that does not exist. A template that
reaches the send path anyway (a channel applied from a peer, a row edited straight
in the database) is refused there as well: `checkWebhookBody`
(`internal/notify/engine.go`) will not send an `application/json` body that is not
valid JSON, and the delivery log carries *the rendered webhook body is not valid
JSON* together with the offset and a short excerpt of the body - the value at
fault is visible without bisecting sixteen placeholders. A body whose
`content_type` is not JSON is never checked: it is the target's business.

### Slack

| Field | Notes |
|---|---|
| `token` | bot token (`xoxb-…`) or incoming webhook token (`hook:T…-B…-X…`) |
| `channel` | channel id (`C0123456789`) or `#channel`; with a webhook token it must be `webhook` |
| `bot_name` | overrides the app name of the message |
| `icon` | emoji (`:satellite:`) or an `https://` image URL |
| `thread_ts` | posts the message as a reply inside that thread (`1712345678.000100`) |

```
slack://xoxb-...@C0123456789?botname=Up&icon=%3Asatellite%3A
```

### Discord

| Field | Notes |
|---|---|
| `webhook_id` | first half of the webhook URL (`discord.com/api/webhooks/<webhook_id>/<token>`) |
| `token` | second half of that URL |
| `username` | overrides the webhook default username |
| `avatar_url` | overrides the webhook avatar |
| `thread_id` | posts the message into that thread |

```
discord://<token>@<webhook_id>?splitlines=no&username=Up
```

`splitlines=no` is forced by Up: shoutrrr would otherwise render one embed per
line of the body, turning a single alert into a stack of messages.

### Telegram

| Field | Notes |
|---|---|
| `token` | bot token from @BotFather, `<bot id>:<secret>` |
| `chats` | one or more chat ids, `@channel` names or `<chat id>:<thread id>` pairs, comma separated |
| `parse_mode` | `None` (default), `Markdown`, `HTML` or `MarkdownV2` |
| `disable_notification` | sends the message silently |
| `disable_preview` | hides the link previews of the URLs in the body |

```
telegram://123456789:AA...@telegram?chats=-1001234567890%2C%40mychannel&notification=yes&parsemode=None&preview=yes
```

`None` (what the UI pre-selects) is the safe choice: shoutrrr then renders the
bold title itself and escapes the body. With a Markdown mode the body travels
verbatim, so the check detail has to be escaped by the operator.

The three chat channels send the same plain text body as SMTP
(`Message.Text()`): the title becomes the Slack header, the Discord embed title
and the Telegram bold first line. The `body_template` of the Webhook channel is
not used by them.

Available template data (the `notify.Message` struct):

| Placeholder | Meaning |
|---|---|
| `{{.Event}}` | `down`, `up`, `test`, `cert_expiring`, `cert_expired`, `domain_expiring` or `domain_expired` |
| `{{.Status}}` | aggregated status (`up`, `down`, `degraded`, `pending`, `maintenance`) |
| `{{.Title}}` | `[DOWN] Monitor name` |
| `{{.MonitorName}}`, `{{.MonitorType}}` | monitor identity |
| `{{.MonitorURL}}` | target (URL, `host:port` or `TYPE name @resolver`) |
| `{{.MonitorDescription}}` | description of the monitor |
| `{{.MonitorTags}}` | tags of the monitor, as an array (`["web","api"]`) |
| `{{.MonitorGroup}}`, `{{.MonitorGroupID}}` | the group of the monitor (name and id; `""` and `0` when it belongs to none) |
| `{{.TagsCSV}}` | the tags as one comma separated string (`web,api`) |
| `{{.DomainStatuses}}` | registry status list of a domain reminder, as an array (`["client transfer prohibited"]`); empty for every other event and for a manual or WHOIS date |
| `{{.DomainStatusCSV}}` | the same registry statuses as one comma separated string (`client transfer prohibited,active`) |
| `{{.Message}}` | check result detail (`200 OK`, `connection refused`, ...) |
| `{{.LatencyMS}}` | latency in milliseconds (number) |
| `{{.NodeID}}` | node that produced the heartbeat |
| `{{.Timestamp}}` | event time (UTC); `{{json .Timestamp}}` renders it as RFC3339 (`2026-11-03T12:30:45.123Z`), the same instant as the `timestamp` of the default payload |
| `{{.InstanceURL}}` | `APP_URL`, the root of the instance (useful to build your own link) |
| `{{.DashboardURL}}` | the page of the instance the alert is about (see *Where a notification links to* below): the monitor detail for a status event, the expiry worklist for a certificate/domain reminder. Empty when `APP_URL` is not set |

### Where a notification links to

Every notification carries the URL of the page that shows the thing it is about,
so an operator (or a chat client that renders links) can jump straight to it
instead of landing on the instance root and searching:

| Notification | `DashboardURL` | Why |
|---|---|---|
| `down`, `up` (and any other status event) | `<APP_URL>/monitors/<id>` | The monitor detail page holds the statistics, the event log and the heartbeats of the alerting monitor - whatever its type is (`http`, `keyword`, `tcp`, `dns`, `ssl`) |
| `cert_expiring`, `cert_expired`, `domain_expiring`, `domain_expired` | `<APP_URL>/admin/expiry` | The reminder is about a *target*: the expiry worklist deduplicates the certificates and the domains, and the same entry can back many monitors, so no single monitor page shows the whole story |
| `test` | `<APP_URL>` | The sample monitor of a test message is not stored, so there is no detail page to open (`/monitors/0` would be a dead link) |
| `system_down`, `system_up`, `system_threshold`, `system_recovered` | `<APP_URL>/systems/<id>` | The machine detail page holds the charts, the containers and the disks of the box the alert is about |

`APP_URL` is the instance origin (`https://br01.up.icc.gg`). It is trimmed of a
trailing slash and the path is appended, so `https://br01.up.icc.gg` and
`https://br01.up.icc.gg/` both produce `https://br01.up.icc.gg/monitors/445`.
With no `APP_URL` the field is empty (the link is simply absent) and
`{{.DashboardURL}}` renders `""` - never a bare path, which a receiver could not
resolve. The plain text and HTML bodies used by SMTP, Slack, Discord and
Telegram print the same URL as a `Dashboard:` line (or an `<a href>` in HTML)
when it is not empty; `{{.InstanceURL}}` stays available for a template that
wants the instance root itself.

Template helpers: `json`, `urlquery`, `upper`, `lower`, `trim`,
`default "fallback" .Value`, plus the builtins of `text/template` (the Slack
example below uses `printf` to build one string out of several fields).

`{{json .Field}}` is the helper a JSON body needs: it marshals the value with
Go's `encoding/json`, so a quoted check detail or a name with a backslash stays
inside one string instead of ending it. Everything the default block renders as a
string uses it (`{{json .Message}}`, `{{json .MonitorName}}`, ...), while the
numeric `group_id` and `latency_ms` stay bare.

`{{.MonitorTags}}` is a slice, so use `{{json .MonitorTags}}` to embed it in a
JSON body or `{{range .MonitorTags}}…{{end}}` to walk it. The group is a plain
string (`{{.MonitorGroup}}`) with its id next to it (`{{.MonitorGroupID}}`). Use
`{{.TagsCSV}}` when a single flat string is easier to consume: it keeps the same
order as the array (a monitor with no tag renders `[]` and `""`, never `null`). The
tags and the group of the monitor
are also listed in the plain text/HTML body used by SMTP, Slack, Discord and
Telegram, when they are not empty, followed by the `Dashboard:` link of the event
when `APP_URL` is set.

`{{.DomainStatuses}}` is the registry status list a `domain_expiring` /
`domain_expired` reminder read from RDAP (RFC 9083: `active`,
`client transfer prohibited`, `inactive`...). It is a slice, so use
`{{json .DomainStatuses}}` in a JSON body or `{{.DomainStatusCSV}}` for the flat
form, exactly like the tags. It is empty when the date came from the monitor form
or from a WHOIS lookup, which publish no registry status. A domain reminder
already carries the same information in human readable form: `{{.Message}}` ends
with a `(status: …)` suffix after the registrar, and the plain text/HTML body used
by SMTP, Slack, Discord and Telegram prints a `Registry:` line when the list is
not empty.

Example: Slack-compatible payload (the `json` helper escapes the whole text, so a
quote or a newline in the title or in the detail cannot break it)

```json
{"text": {{json (printf "%s\nTarget: %s\nDetail: %s" .Title .MonitorURL .Message)}}}
```

Example: adding a shared secret header

```json
{"key":"Authorization","value":"Bearer my-token"}
```

Plus, for example, a dynamic value inside the body (a value that is a constant
per branch can stay inside the quotes; anything that comes from a monitor, a group
or a check detail has to go through `json`):

```json
{
  "event": {{json .Event}},
  "severity": "{{if eq .Event \"down\"}}critical{{else}}info{{end}}"
}
```

## 3. Managing channels

| Action | Endpoint |
|---|---|
| List (with linked monitor ids) | `GET /api/notifications` |
| Read one | `GET /api/notifications/:id` |
| Create | `POST /api/notifications` |
| Update | `PUT /api/notifications/:id` |
| Delete (removes links and logs) | `DELETE /api/notifications/:id` |
| Send a test message | `POST /api/notifications/:id/test` |
| Delivery history | `GET /api/notifications/logs?limit=100` |

Create an SMTP channel:

```bash
curl -b cookies.txt -X POST http://localhost:3000/api/notifications \
  -H 'Content-Type: application/json' -d '{
    "name": "Ops SMTP",
    "type": "smtp",
    "active": true,
    "resend_interval_seconds": 3600,
    "config": {
      "smtp": {
        "host": "smtp.example.com", "port": 587,
        "username": "up@example.com", "password": "secret",
        "from": "up@example.com", "to": "ops@example.com,oncall@example.com",
        "secure": false, "use_html": true, "skip_tls_verify": false,
        "subject_prefix": "[Up]", "pool_window_seconds": 30
      }
    }
  }'
```

Create a webhook channel:

```bash
curl -b cookies.txt -X POST http://localhost:3000/api/notifications \
  -H 'Content-Type: application/json' -d '{
    "name": "Ops Webhook",
    "type": "webhook",
    "active": true,
    "config": {
      "webhook": {
        "url": "https://hooks.example.com/up",
        "method": "POST",
        "content_type": "application/json",
        "headers": [{"key": "X-Source", "value": "up"}],
        "body_template": "{\"alert\":{{json .Event}},\"monitor\":{{json .MonitorName}}}"
      }
    }
  }'
```

Create a Slack channel (bot token):

```bash
curl -b cookies.txt -X POST http://localhost:3000/api/notifications \
  -H 'Content-Type: application/json' -d '{
    "name": "Ops Slack",
    "type": "slack",
    "active": true,
    "config": {
      "slack": {
        "token": "xoxb-...",
        "channel": "C0123456789",
        "bot_name": "Up",
        "icon": ":satellite:",
        "thread_ts": ""
      }
    }
  }'
```

Create a Discord channel (the two halves of the webhook URL):

```bash
curl -b cookies.txt -X POST http://localhost:3000/api/notifications \
  -H 'Content-Type: application/json' -d '{
    "name": "Ops Discord",
    "type": "discord",
    "active": true,
    "config": {
      "discord": {
        "webhook_id": "123456789012345678",
        "token": "abcdefghijklmnopqrstuvwxyz",
        "username": "Up",
        "avatar_url": "",
        "thread_id": ""
      }
    }
  }'
```

Create a Telegram channel (bot token from @BotFather, one or more chats):

```bash
curl -b cookies.txt -X POST http://localhost:3000/api/notifications \
  -H 'Content-Type: application/json' -d '{
    "name": "Ops Telegram",
    "type": "telegram",
    "active": true,
    "config": {
      "telegram": {
        "token": "123456789:AA...",
        "chats": "-1001234567890,@mychannel",
        "parse_mode": "None",
        "disable_notification": false,
        "disable_preview": false
      }
    }
  }'
```

Only the credentials and the destination are mandatory (`slack.token` +
`slack.channel`, `discord.webhook_id` + `discord.token`, `telegram.token` +
`telegram.chats`); every other field is optional. A chat channel can be created
without the matching block only for `smtp`/`webhook`: for the other three the
API answers `config.slack is required for Slack notifications` (and the
equivalents).

Link channels to a monitor through the monitor payload (`notification_ids`), or
with the channel checkboxes of the monitor editor in the UI: that is the **only**
place a link is created (besides the cluster sync). A channel write ignores
`monitor_ids` and `system_ids`, and `GET /api/notifications` computes them from the links, which is
what the "linked monitors" badge on each card counts.

Only the writable fields belong in the body: `name`, `type`, `active`,
`is_default`, `resend_interval_seconds` and `config`. `id`, `created_at`,
`updated_at`, `monitor_ids` and `system_ids` are read-only - sending an empty `created_at` back
is rejected with `ERR_INVALID_PAYLOAD` ("cannot parse ...") - and the numbers stay
numbers (`"port": 587`, never `"587"`). See `docs/api.md` §5.

## 4. Delivery log

Every attempt produces one row in `notification_logs`:

| Column | Meaning |
|---|---|
| `notification_id`, `monitor_id` | who/what |
| `system_id` | the machine a hardware alert was about (`0` for every monitor event) |
| `event` | `down`, `up`, `test`, `cert_expiring`, `cert_expired`, `domain_expiring`, `domain_expired`, `system_down`, `system_up`, `system_threshold` or `system_recovered` |
| `success` | delivery accepted by the endpoint |
| `error` | reason when `success=0` (the shoutrrr error message, whatever the channel) |
| `duration_ms` | time of the attempt |
| `node_id` | cluster node that performed the send |

Query it directly for forensics:

```sql
SELECT created_at, event, notification_id, success, LEFT(error,120) AS error, node_id
FROM notification_logs ORDER BY id DESC LIMIT 20;
```

The history is kept **forever by default**. Set `NOTIFICATION_LOG_RETENTION_DAYS`
to a positive number and the maintenance loop deletes the entries older than that
every six hours. The variable is the only place this policy is read from (the
heartbeat retention works differently: its live value is the shared setting and
the variable is only the fallback of a deployment that never opened
Admin > Settings, see `docs/database.md`).

The notification *de-duplication* rows in `notification_locks` are different:
they are meaningless after their own window (60 s for a status event, the day for
a certificate or domain reminder), so they are pruned automatically after
`models.NotificationLockRetentionHours` (24 h) with no configuration. The prune
compares `created_at`, never `bucket`, because a bucket is a minute window for
status events but a day number for certificate/domain events.

## 5. Testing a channel from the CLI

```bash
echo "notification test: $(curl -s -b cookies.txt -X POST localhost:3000/api/notifications/1/test)"
```

A local SMTP sink (Mailpit) and a webhook sink make this verifiable without any
external service; `docs/development.md` documents both commands. Remember that a
container must use `host.docker.internal` instead of `127.0.0.1` to reach
services running on the Docker host.

A rejected webhook body is reproducible without waiting for a monitor to fail.
Point a throwaway channel at the webhook sink of `docs/development.md` §8, capture
the exact bytes it receives and replay them against the real target:

```bash
# 1. a one-shot receiver on the sink port writes the body it receives
python3 - <<'PY' &
from http.server import BaseHTTPRequestHandler, HTTPServer
class H(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_POST(self):
        n = int(self.headers.get('content-length') or 0)
        open('/tmp/body.json', 'wb').write(self.rfile.read(n))
        self.send_response(200); self.end_headers()
HTTPServer(('127.0.0.1', 1080), H).handle_request()
PY
# 2. fire the channel (URL http://127.0.0.1:1080/hook, or
#    http://host.docker.internal:1080/hook when Up runs in a container)
curl -s -b cookies.txt -X POST localhost:3000/api/notifications/1/test
# 3. does a JSON parser accept the captured bytes?
jq . /tmp/body.json
# 4. replay them against the target (n8n answers 422 "Failed to parse request
#    body" for a body that does not parse, and 200 for one that does)
curl -si -X POST 'https://n8n.example.com/webhook/up' \
  -H 'Content-Type: application/json' --data-binary @/tmp/body.json | head -30
```

If step 3 prints `parse error`, the template interpolates a value raw: render it
with `{{json .Field}}` (§2, *Escaping*). If step 3 parses but step 4 still
answers 4xx, the body is fine and the problem is on the target side (inactive
workflow, wrong path, auth).

The chat channels have no local sink: the *Test* button (and the endpoint above)
talks to the real Slack/Discord/Telegram API, which is exactly what validates a
bot token, a webhook id or a chat id. The delivery log row keeps the API error
verbatim (`invalid token`, `Unknown Channel`, `chat not found`, ...), so a
failing configuration can be diagnosed without reading the application log.

## 6. Common failures

| Log error | Cause |
|---|---|
| `smtp: error connecting to server: dial tcp ... connection refused` | wrong host/port, or `127.0.0.1` from inside a container (use `host.docker.internal`) |
| `smtp: ... x509: certificate signed by unknown authority` | self-signed relay: enable `skip_tls_verify` |
| `smtp: error applying params ...` | unknown parameter sent to the smtp service (a bug: only `title` is forwarded) |
| `the rendered webhook body is not valid JSON (content_type "application/json"): invalid character '…' at byte N, near "…" ...` | Up refused to send it: the template interpolates a value raw and that value carries a quote, a backslash or a newline (a keyword check renders `keyword "hello" matched`). The byte and the excerpt name the value at fault. Render it with `{{json .Field}}` (§2, *Escaping*). A row that stored the default of an older release heals itself (the block is upgraded on read, on save and at boot); a template you wrote by hand is never rewritten and has to be fixed in the dialog |
| `generic: failed to send notification ... server returned unexpected response status code: 422` | the target parsed the body and refused it. With `Content-Type: application/json` this is a body that does not parse: n8n answers `422 Unprocessable Entity` + `Failed to parse request body` (§5 shows how to replay the captured body). A 422 has nothing to do with the token or the URL - an inactive workflow or a wrong path answers 404, an unknown credential 401/403 |
| `generic: failed to send notification ... server returned unexpected response status code` | the webhook answered 4xx/5xx (the status is in the error); with a credential in the URL, check that it is in the query the target expects (`?token=…`) - the whole query is forwarded. Up keeps only the status line: run with `LOG_LEVEL=debug` and shoutrrr logs the `Server response: ...` body the target returned |
| `slack: failed to send slack notification: invalid_auth` | wrong/revoked bot token, or the app was removed from the channel |
| `slack: ... channel_not_found` | `channel` is not the id of a channel the bot can post to (invite the app first) |
| `discord: 404 Not Found` | `webhook_id` or `token` truncated (copy both halves of the webhook URL) |
| `discord: 400 Bad Request` | `thread_id` that does not belong to the webhook channel |
| `telegram: invalid telegram token: ...` | `token` is not `<bot id>:<secret>` (the value from @BotFather, including the colon) |
| `telegram: ... chat not found` | bad `chats` entry, or the bot was never started/added to that chat |
| `telegram: ... can't parse entities` | a Markdown parse mode with unescaped characters in the check detail: use `None` |
| `no notification channel accepted the event` (warning, logged with `channels=0`) | the incident was evaluated with no eligible channel: no link, the channel is disabled, or the link has `on_down` off. Nothing is recorded as reported, so the alert is sent as soon as a channel becomes eligible |
| Notification sent but not received and no log row | the monitor was never linked to the channel (`notification_ids`) |
| `400 config.webhook.body_template is refused: ...` when saving a channel | the template cannot render a parseable body: a value interpolated raw (`"{{.Field}}"`) or a placeholder that does not exist. The message names the byte (§2, *Escaping*); the save is refused instead of storing a channel that would fail every delivery |
