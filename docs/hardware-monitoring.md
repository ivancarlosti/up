# Hardware monitoring (systems, containers, SMART)

Up monitors HTTP endpoints. This document describes the second half of the
product: the **hardware** of the machines themselves - CPU, memory, disks,
network, Docker/Podman containers and S.M.A.R.T. health - shown in the
**Systems** page of the dashboard.

The feature is not a collector written here. It speaks the protocol of the
[Beszel](https://github.com/henrygd/beszel) agent (MIT), so the operator runs the
regular, well tested agent on the machine and Up becomes its hub. Nothing of the
collector (cgo, docker client, smartctl bindings) is linked into the server.

- Package: `internal/beszel` (the protocol, ~700 lines, no other dependency than
  `fxamacker/cbor/v2`).
- Models: `internal/models/system*.go`.
- Services: `internal/services/system*.go`.
- UI: `/systems` (`web/src/views/SystemsView.vue`) and `/systems/:id`.

## 1. How the connection works

```
   machine                                   Up (node A)                 Up (node B)
┌──────────────┐   1. WS /api/beszel/agent-connect   ┌──────────┐        ┌──────────┐
│ beszel-agent │ ──────────────────────────────────► │  handler │        │          │
│              │   2. CheckFingerprint (CBOR)        │  lease   │        │          │
│              │ ◄────────────────────────────────── │  poller  │        │          │
│              │   3. GetData every 60 s             │  ingest  │        │          │
│              │ ◄────────────────────────────────── │          │        │          │
└──────────────┘                                     └──────────┘        └──────────┘
                                                           │                  ▲
                                                           └─── peer API ─────┘
                                                             (history of a system
                                                              this node owns)
```

The agent is the **client**: it dials the hub, so no inbound port is opened on the
monitored machine and a NAT or a dynamic address is not a problem. The exchange is
CBOR over a WebSocket:

1. the agent presents `X-Token` (the system credential) and `X-Beszel` (its
   version);
2. the hub proves it knows the `KEY` the agent was started with, by signing the
   token (ed25519) - the agent refuses every other request until it verifies that
   signature - and asks for the machine fingerprint in the same message;
3. the hub polls `GetData` once a minute, and `GetSmartData` on its own, slower
   cadence.

The wire structs live in `internal/beszel/protocol.go`, `entities.go` and
`containers.go`, with the integer CBOR keys copied from the agent (they are the
contract: renumbering one would make an older agent decode the wrong shape).
Agents **older than 0.18** are refused at the handshake with a readable reason,
because that is the release whose response envelope this build speaks.

### 1.1 What the hub refuses before the handshake

The endpoint is reachable without a credential, so it answers some attempts with
an HTTP status instead of a WebSocket close (`internal/handlers/agent_connect.go`,
`internal/services/system_guard.go` and `system_prefixes.go`):

| Answer | Cause | What the agent log shows |
|---|---|---|
| `401 ERR_SYSTEM_AGENT_AUTH` | the token prefix is stored on no system of this node (it does not exist, or it was deleted) | `unexpected status 401` |
| `429 ERR_RATE_LIMITED` + `Retry-After` | five failures in a minute for that token and network | `unexpected status 429` |
| `503 ERR_SYSTEM_AGENT_BUSY` + `Retry-After: 10` | the node holds `SECURITY_AGENT_MAX_SESSIONS` connections | `unexpected status 503` |

A *known* token that is wrong still upgrades and is closed with `invalid token`,
because that reason is the one an operator needs while rotating credentials. The
handshake has 3 seconds to complete: a machine whose network cannot answer in that
window is refused, and the reason is in the log as `agent handshake failed`.

The prefix filter is fed by this node's own writes, so a system created or rotated
here connects at once. One created on a **peer** is accepted within 30 seconds (the
TTL of the set), which is well inside the 10 second retry of the agent.

## 2. Setting a machine up

1. **Systems → Add system**. The dialog shows two things:
   - the **agent key** (`KEY`), the same for the whole installation;
   - after saving, the **token** - shown once - and a ready to paste
     `docker run` line.

```sh
docker run -d --name up-agent --restart unless-stopped \
  --network host \
  -v /var/run/docker.sock:/var/run/docker.sock:ro \
  -v /var/lib/beszel-agent:/var/lib/beszel-agent \
  -e KEY="ssh-ed25519 AAAA..." \
  -e TOKEN="<the token>" \
  -e HUB_URL="https://up.example.com" \
  henrygd/beszel-agent:0.21.1
```

2. The system appears as **pending**, then as soon as the first sample arrives
   (immediately on connect, then once a minute) as **reporting**.

The token is stored as a SHA-256 hash; the plaintext is shown once and cannot be
recovered (rotating it is a button away). The `KEY` is **derived** from the
cluster private key (`internal/beszel/keys.go`): every node of a cluster therefore
signs with the same key, which is what lets a peer take an agent over after a
failure. Regenerating the cluster key rotates it too, and then every agent has to
be restarted with the new value.

### Security model, stated plainly

- The agent needs `/var/run/docker.sock` to report containers. That is
  **root-equivalent access on the machine it runs on** (the socket is the Docker
  API). Mount it read-only, and do not run the agent on a machine whose Docker
  daemon you would not hand to a monitoring tool.
- The token authenticates the machine; the `KEY` authenticates Up to the machine.
  A leaked token alone is not enough: the fingerprint of the machine is bound on
  the first handshake, so a copy of the token started elsewhere is refused.
- The token travels in a header, so the agent should reach Up over TLS (or a
  private network). The agent's `HUB_HEADERS` covers a proxy that adds
  authentication of its own.

## 3. Data model

| Table | Written by | Meaning |
|---|---|---|
| `systems` | any node (operator edit) + the owner node (the observations) | name, host notes, enabled, token hash, fingerprint, identity of the machine, last sample, last seen, last error, uptime |
| `system_leases` | the node holding the agent connection | who is talking to the agent, until when |
| `system_metrics` | the owner node | one row per minute: CPU, memory, swap, root filesystem, network, disk I/O, the three load averages, GPU, temperature, uptime, container count |
| `system_containers` | the owner node | the latest state of each container (a mirror of the last sample) |
| `system_container_metrics` | the owner node | one row per running container per minute |
| `system_smart` | the owner node | the last SMART report, as the agent sent it (JSON), plus `failed`: how many disks it classified as failing |
| `system_alerts` | any node (operator edit) + the owner node (latch) | one row per machine and metric: `enabled`, `threshold`, `min_minutes`, and the local latch `triggered`/`triggered_at` |
| `system_notifications` | any node (operator edit) | the channels a machine notifies, with one toggle per event (`on_down`, `on_up`, `on_threshold`, `on_recovered`) |

The charts are downsampled **when they are read** (`system_stats.go`): a window is
split into ~240 buckets and the database returns one averaged row per bucket, so a
30 day chart is the same size as a one hour chart and the browser never renders
43 000 points.

The uptime of a machine is stored twice, on purpose: `system_metrics` keeps it with
every sample (the charts), and `systems.uptime` carries the value of the last sample
so the listing can show and sort it with one query instead of a join on the history.
The ingest only writes it when the agent reported one, so a zero there means
"unknown" (a machine that has not answered yet, or a row written by an older node)
and never erases what a previous sample knew. It is an observation, not
configuration, so it does not travel between peers (see §4).

History is pruned by the housekeeping loop (every 6 h) with
`system_retention_days` (default 30 days, `0` = never purge, Admin > Settings). The
samples are deleted in chunks of 5 000 rows, so the first pass of a deployment that
had the retention off for a while does not hold one lock over the whole history;
each table carries a date-only index (`idx_system_metrics_created_at`,
`idx_container_metrics_created_at`) for that statement, which filters by date
across every machine. The container snapshots and the SMART report are never
pruned: they are the latest observation, not history. See `docs/database.md` §5.

## 4. Ownership, failover and clusters

Exactly one node may talk to an agent at a time: two pollers would double every row
and the charts would interleave two histories.

- The node that **accepted** the connection takes the lease (`system_leases`) and
  renews it every 30 s; the lease is valid for 90 s, so one slow database does not
  hand a healthy system away.
- A lease whose **node stopped reporting heartbeats** (the same
  `models.NodeOfflineSeconds` rule the rest of the cluster uses) is stale even
  before it expires, and the next node that sees the agent takes it.
- A clean **shutdown releases the lease** (`application.stop` ->
  `SystemService.CloseAgents`), so a rolling restart hands the agents over at once.
- If a node keeps its socket but loses the lease (it was unreachable for longer
  than the validity), its renew fails and the connection is closed with the reason
  "another node took over this system": writing samples nobody owns is exactly what
  the lease exists to prevent.

The agent retries every 10 s while it has no connection, so it lands on another
node (through the load balancer or DNS) and takes the lease there. That is the whole
failover story for the default dial-out mode.

**Shared mode** (one database for every node) needs nothing else: the lease row is
shared, and the history the owner writes is what every node reads.

**Federated mode** (one database per node) splits the data the same way heartbeats
are split (decision **D5** of `docs/clustering-modes.md`):

- the **configuration** of a system is a synchronised entity (`system`): name, host
  notes, enabled flag, token hash, fingerprint. Every node can therefore show the
  machine and accept its agent if the connection moves;
- the **samples stay local to the owner**, because they are one machine's
  observation of one instant - there is nothing to reconcile;
- the **observations stay local to the owner as well**: the identity of the machine
  (hostname, OS, kernel, CPU model, cores, threads, memory), its uptime, its last
  sample, its last error, the container snapshot and the SMART report. Every other
  node reads them from its peers instead of replicating them:
  `GET /api/cluster/sync/systems/observations` (one entry per machine: who holds it
  and what it reported), `/systems/containers` and `/systems/smart`. The listing,
  the cards and the two tabs read through `ListFederated`, `LatestFederated`,
  `AllContainersFederated` and `SmartFederated` (`system_federation.go`), which merge
  the answers by `uuid` (the numeric ids are per database) and reuse them for 5 s so
  one page refresh is one fan out and not three;
- a node that does not own the system **reads its history from the owner** through
  the signed peer endpoint `GET /api/cluster/sync/systems/history?uuid=&hours=`, and
  the detail page says where the charts came from. A peer that cannot be reached
  never breaks the page: it renders the local knowledge (name, host, owner) with
  empty charts instead of an error;
- **who owns a machine is discovered, not stored**: `system_leases` is not a
  synchronised entity, so a node asks its peers and shows the one that reports the
  lease plus the socket; a machine nobody owns is answered by the node that has the
  freshest sample. `mergeOwner` is the single place those rules live, and a lease
  this node holds with a socket open always wins;
- `Get` and `List` stay **local reads** on purpose: `Get` also answers the agent
  handshake, which must never wait for a peer. The federated variants are the ones
  the API serves, and the fan out never recurses - a peer answers with what it has
  and does not ask its own peers, so a slow node cannot turn one request into a
  cluster wide chain.

A node that just restarted does not steal an agent from a node that has been up for
hours: `ClusterService.CanOwnAgent` applies the same settle time the notification
election uses.

## 5. Alerts

Every machine has one rule per metric. The catalogue lives in
`internal/models/system_alert_spec.go` and is served to the UI
(`SystemAlertsView.Specs`), so the dialog, the API and the evaluator cannot
disagree about a rule: it describes the unit, the domain of the threshold and
whether the rule has a window.

| Rule | Unit | Default | Fires when |
|---|---|---|---|
| `down` | — | 5 min | `now - last_sample_at - SystemDownAfter >= min` — the listing already waits three missed polls (3 min), so the rule adds its own patience on top of that grace |
| `cpu` | % | 80, 5 min | the **average** of `[T - min, T]` is at or above the threshold |
| `memory` | % | 80, 5 min | same, over `mem_pct` |
| `swap` | % | 80, 5 min | same, over `swap_pct` |
| `disk` | % | 85, 5 min | same, over the root filesystem |
| `load` | load | 10, 5 min | same, over the one minute load average |
| `load5` | load | 10, 5 min | same, over the five minute load average |
| `load15` | load | 10, 5 min | same, over the fifteen minute load average |
| `temperature` | °C | 80, 5 min | same, over the hottest sensor of the sample |
| `bandwidth` | MB/s | 80, 5 min | same, over `(net_sent + net_recv)` |
| `gpu` | % | 80, 5 min | same, over `gpu_pct` |
| `container` | containers | 1 | the number of containers whose health is `unhealthy` reaches the threshold |
| `smart` | disks | 1 | the number of disks the last SMART report classified as failing reaches the threshold |

The thresholds and ranges are Beszel's (percentages 1–100, temperature 40–100,
bandwidth 1–250 MB/s, load 0–64). The last two are **state** rules: they count
rows (the container snapshot, the `system_smart.failed` column) and have no
window and no warm-up, so they fire the moment the count reaches the threshold
and recover the moment it drops below. A disk whose status is empty — a USB
bridge the agent could not read — is **not** counted as failing.

The evaluation is **stateless**: nothing but the latch is remembered between two
ticks. It runs in two places, and both are idempotent because an edge is dispatched
only by the caller that wins the latch:

- `EvaluateSample`, on the node that just stored a sample (the live path: a crossing
  is noticed the second it happens);
- `Sweep`, every 30 s on every node (the silent path: a machine that stopped
  reporting produces no sample, so nothing else would ever run; it also releases a
  latch whose samples came back on another node after a failover).

The SMART report is the exception to the "one evaluation per sample" rule: it is
refreshed on its own slow cadence (`SystemSmartRefresh`, ten minutes), so
`RefreshSmart` evaluates the `smart` rule right after storing the report.

A window the history does not cover is **not** an alert (the oldest sample of the
window must be at least 90 % of the window old), and a window with no sample at all
is skipped entirely: a machine that stopped reporting must not "recover" from its CPU
alert just because the average of nothing is zero. Its down rule is the one that
speaks for it.

The latch is claimed with `UPDATE system_alerts SET triggered = 1 … WHERE triggered = 0`
and released the other way, so exactly one node (or one tick) sends the firing edge,
and the state survives a failover without any coordination. The latch is **local**:
it is never synchronised.

An event is sent only when the latch changes, and only to the channels that opted
into it. A channel with the event switched off is skipped entirely — no delivery and
no `notification_logs` row.

| Edge | Event | Toggle |
|---|---|---|
| the down rule fires | `system_down` | `on_down` |
| the machine reports again | `system_up` | `on_up` |
| any threshold or count rule fires (including `container` and `smart`) | `system_threshold` | `on_threshold` |
| it comes back under or below its threshold | `system_recovered` | `on_recovered` |

The Systems page reads the same rules back: its summary boxes are filters built on
them (`High CPU`, `High memory`, `High disk` compare the latest sample with the
threshold of the **enabled** rule, `Alerting` counts the machines with a firing
latch), and the rows are the machines themselves.

### Defaults, copy and reset

The rule set a machine starts with is a **global setting**
(`system_alert_defaults`, Admin > Settings, "Hardware alert defaults"), not a
constant: the built-in values above are only the fallback of the setting and the
seed of a fresh installation. Two consequences worth knowing:

- it travels with the cluster synchronised settings, so every node resets a
  machine to the same rules and a failover never changes what the operator
  configured;
- a rule added by a new build reaches an existing machine through the sweep
  (`ensureAllRules`), which fills the `(system, metric)` pairs the machine has no
  row for with the configured default and never touches a row that exists: an
  edited threshold, a disabled rule and a latch all survive the upgrade.

Per machine, the alerts dialog offers two shortcuts:

| Action | Endpoint | Effect |
|---|---|---|
| Copy from another monitor | `POST /api/systems/:id/alerts/copy` (`{"source_id": n}`) | every rule of the source (its stored ones, the default for those it never had) is written on the target and the target's revision is bumped; the channels of the target are **kept**, and so is its latch |
| Reset to defaults | `POST /api/systems/:id/alerts/reset` | every rule of the global default set is written on the machine; the channels are kept |

Neither clears the latch: the next evaluation releases whatever the new rules no
longer satisfy, and that release is what sends the recovery notification — a
silent clear would drop the mail of a real recovery. The one exception is the
`down` rule switched off: the sweep clears that latch silently, because a machine
we stopped watching did not "come back up".

Not implemented yet (each needs a new ingest column or a different evaluator
shape): battery, failed systemd units, ZFS pool health, CPU iowait/steal, and the
probe side rules (loss, latency, certificate). The catalogue is the extension
point for all of them.

## 6. HTTP API

The dashboard routes are session authenticated (`registerAdmin`); the agent route
is not (the agent has no session).

| Method | Path | Purpose |
|---|---|---|
| GET | `/api/systems` | every machine, decorated with its status and owner node |
| POST | `/api/systems` | create; answers with the one time token and the docker line |
| GET | `/api/systems/overview` | the last sample of every machine (the cards) |
| GET | `/api/systems/agent-key` | the `KEY` value, its fingerprint and the minimum agent version |
| GET/PUT/DELETE | `/api/systems/:id` | read, edit, delete (the configuration at once, the history in the background) |
| POST | `/api/systems/:id/token` | rotate the agent token (answers with the new one) |
| GET | `/api/systems/:id/history?hours=` | the detail page: row + charts + containers + SMART |
| GET | `/api/systems/:id/alerts` | the alert rules of the machine, its channel links, the catalogue (`specs`) and the global defaults |
| PUT | `/api/systems/:id/alerts` | save the rules and the links (one revision, published to the peers) |
| POST | `/api/systems/:id/alerts/copy` | copy the rules of `{"source_id": n}` onto the machine (links kept) |
| POST | `/api/systems/:id/alerts/reset` | restore the global default rules on the machine (links kept) |
| GET | `/api/systems/:id/metrics?hours=` | only the charts |
| GET | `/api/systems/:id/containers` | the containers of the machine |
| GET | `/api/systems/:id/containers/:name/metrics?hours=` | one container's history |
| GET | `/api/systems/:id/smart` | the stored SMART report |
| POST | `/api/systems/:id/smart/refresh` | ask the agent now (owner node only) |
| GET | `/api/systems/containers` | every container of every machine |
| GET | `/api/systems/smart` | every SMART report |
| GET | `/api/beszel/agent-connect` | the WebSocket the agent dials (token in `X-Token`) |
| GET | `/api/cluster/sync/systems/history` | peer API: the history of a system this node owns |
| GET | `/api/cluster/sync/systems/observations` | peer API: every machine this node has seen, with who holds it |
| GET | `/api/cluster/sync/systems/containers` | peer API: the container snapshot this node holds |
| GET | `/api/cluster/sync/systems/smart` | peer API: the SMART reports this node holds |

### The read only mirror on the public API

Seven of those routes exist a second time on the bearer token API, so a script
does not need a session (`docs/public-api.md`): `GET /api/v1/systems`,
`/api/v1/systems/overview`, `/api/v1/systems/:id`, `/api/v1/systems/:id/history`,
`/api/v1/systems/:id/metrics`, `/api/v1/systems/:id/containers` and
`/api/v1/systems/:id/smart`. They answer the same payloads as the dashboard, minus
`alerts` (the threshold rules and their latch) and the one time
`token`/`install_command`/`agent_key`. Everything that changes something - create,
edit, delete, the token rotation, the alert rules, the SMART refresh and the
`/api/systems/containers` + `/api/systems/smart` listings of every machine - is
only here, where a session and its CSRF defences are.

## 7. Limitations worth knowing

- **Poll interval is fixed at 60 s.** The agent's own collector resolves one
  minute, so a shorter interval would re-read a cache. It is
  `models.SystemSampleInterval`, not a setting.
- **SMART needs `smartctl` and the device.** The container image ships it, but the
  device has to be visible inside the container (`--device` or a privileged
  sandbox). Without it the report is simply empty, and the page says so.
- **Container history is per minute per running container.** A machine with fifty
  containers writes 72 000 rows a day; the retention is what keeps that bounded
  (30 days by default, and `0` means never purge).
- **A deletion answers before the history is gone.** The machine disappears from
  every listing, chart and alert when the request returns, but its samples are
  deleted afterwards in chunks of 5 000 rows (bounded by a 15-minute cap). An
  interruption leaves rows of an id nobody references; the maintenance pass (boot
  and every 6 h) reaps them, so nothing has to wait for the retention cut-off. See
  `docs/database.md` §5.
- **No hub-dial (SSH) mode.** Up never dials an agent: only the agent dials Up.
  That is what keeps every node behind NAT friendly, and it is the mode Beszel
  recommends.
- **The identity of a machine is its fingerprint.** Reinstalling the agent with a
  fresh data directory produces a new fingerprint and the handshake is refused
  until the operator rotates the token (which clears the binding).
- **A regenerated cluster key rotates the agent KEY.** Every agent must then be
  restarted with the new value; Admin > Cluster warns about it.
- **An alert is evaluated against the history the node holds.** The samples live
  on the node that owns the agent (decision D5), so the rules of a machine are
  evaluated there; the latch is shared through the database, the samples are not.
- **The window must be covered.** A rule needs the history of its whole window
  before it can fire, so a freshly added machine cannot alert on its first sample.
- **No CPU frequency in the readouts.** The Beszel protocol carries the model name
  and the core/thread counts but no clock, so the CPU card shows those two and not a
  MHz/GHz figure: deriving one from the load average would be a guess dressed as a
  measurement.
- **A federated read is one round trip per peer.** The listing, the cards and the
  containers/SMART tabs read what the other nodes observed (§4), so a page refresh
  waits for the slowest peer of the fan out (bounded by the 10 s peer timeout) and a
  peer that does not answer is skipped, not fatal.
- The `systems` UI strings are shipped in English for the locales that have no
  translation yet (the keys exist everywhere, so the parity check stays green).

## 8. Tests

Unit tests run with the normal suite:

```sh
go test ./internal/beszel/ ./internal/services/ ./internal/handlers/
```

What they pin: the handshake signature verifies with the public half of the
host key (and a foreign key is refused), the CBOR sample decodes into the same
numbers the charts show, the version gate, the token hashing, the status derived
from the freshness of the last sample, the downsampling step of every window, the
federated merge (`system_federation_test.go`: an observation never overwrites the
configuration, the newest sample wins, an older one cannot move the clock back, and
the node with the socket beats a stale lease), and the route tree (a static segment
next to a parameter panics at registration, and a build alone does not catch it -
the signed peer routes of `systems_peer.go` are pinned there too).

Two opt-in integration checks need a MariaDB/MySQL:

```sh
docker run --rm -d --name up-verify -p 127.0.0.1:3307:3306 \
  -e MARIADB_ROOT_PASSWORD=verify -e MARIADB_DATABASE=up \
  -e MARIADB_USER=up -e MARIADB_PASSWORD=verify mariadb:12.3.4
# boot the server once against it, so the schema exists
export UP_SCRATCH_DSN='up:verify@tcp(127.0.0.1:3307)/up?charset=utf8mb4&parseTime=true&loc=UTC'
go test ./internal/services/ -run TestSystemLeaseLive -v
go test ./internal/services/ -run 'TestSystemDeleteLive|TestOrphanHistoryLive|TestRetentionPurgeLive' -v
go test ./internal/handlers/ -run TestAgentEndToEnd -v
docker rm -f up-verify
```

`TestSystemLeaseLive` checks the ownership rules against a real engine (claim,
refusal while a live node holds it, takeover of an expired lease, takeover from a
dead node, release). `TestSystemDeleteLive` and `TestOrphanHistoryLive` pin the
deletion of a machine: the configuration leaves when the request returns, the
samples follow in more than one chunk in the background, another machine keeps its
rows, the peer path deletes everything in one transaction, and the maintenance
reaper collects the history of an id that no longer exists - and only that.
`TestRetentionPurgeLive` seeds more than one chunk of expired samples in each of the
three history tables the retention prunes and asserts the exact number deleted, that
the rows inside the window survive and that a second pass deletes nothing.
`TestAgentEndToEnd` drives the whole chain: a simulated agent
opens the WebSocket, authenticates with the token and the host key, answers a
sample, and the assertions read the stored history, the containers and the SMART
row back through the API service.

## 9. Protocol attribution

The CBOR actions, the request envelope, the sample structs and the fingerprint
handshake are those of [Beszel](https://github.com/henrygd/beszel) by Henry
Wolfe, MIT licensed. The structs here are a hand written mirror of the fields Up
reads (the agent is not a library, and importing it would drag the whole collector
in), with the integer keys kept identical on purpose.
