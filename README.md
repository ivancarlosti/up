<div align="center">

<img src="web/public/logo.svg" alt="Up" width="96" height="96" />

# Up

**Minimalist, cluster-ready uptime monitoring.**

One Go binary - hosts its own Vue 3 dashboard, writes to your external
MariaDB/MySQL, watches HTTP(s), Keyword, TCP, DNS, SSL and WebSocket targets, keeps
an eye on the expiration of the certificates and domains behind them, and runs as a
cluster of nodes that vote on the real status.

<!-- buttons -->
[![Stars](https://img.shields.io/github/stars/ivancarlosti/up?label=⭐%20Stars&color=gold&style=flat)](https://github.com/ivancarlosti/up/stargazers)
[![Watchers](https://img.shields.io/github/watchers/ivancarlosti/up?label=Watchers&style=flat&color=red)](https://github.com/sponsors/ivancarlosti)
[![Forks](https://img.shields.io/github/forks/ivancarlosti/up?label=Forks&style=flat&color=ff69b4)](https://github.com/sponsors/ivancarlosti)
[![Downloads](https://img.shields.io/github/downloads/ivancarlosti/up/total?label=Downloads&color=success)](https://github.com/ivancarlosti/up/releases)
[![GitHub commit activity](https://img.shields.io/github/commit-activity/m/ivancarlosti/up?label=Activity)](https://github.com/ivancarlosti/up/pulse)
[![GitHub Issues](https://img.shields.io/github/issues/ivancarlosti/up?label=Issues&color=orange)](https://github.com/ivancarlosti/up/issues)  
[![License](https://img.shields.io/github/license/ivancarlosti/up?label=License)](LICENSE)
[![GitHub last commit](https://img.shields.io/github/last-commit/ivancarlosti/up?label=Last%20Commit)](https://github.com/ivancarlosti/up/commits)
[![Security](https://img.shields.io/badge/Security-View%20Here-purple)](https://github.com/ivancarlosti/up/security)
[![Code of Conduct](https://img.shields.io/badge/Code%20of%20Conduct-2.1-4baaaa)](https://github.com/ivancarlosti/up?tab=coc-ov-file)
<!-- endbuttons -->

</div>

## Features

| Feature | Description |
|---|---|
| **Monitors** | HTTP(s) (method, encoding, body, headers, basic/bearer auth, redirects, cache buster, accepted status codes, ignore TLS), HTTP(s) Keyword (invert, case sensitive), TCP (send/expect), DNS (A/AAAA/CNAME/MX/TXT/NS/SOA through a chosen resolver, invert check), SSL (a raw TLS handshake, with an optional SNI) and WebSocket (a `ws://`/`wss://` upgrade with the same headers and credentials, plus an optional send/expect frame exchange); every probe follows the address family chosen for it - the dialer's own choice by default (`auto`), an IPv4/IPv6 rotation that catches a path the other family hides (`alternate`) or a hard pin to one family |
| **Scheduling** | one worker per monitor, per-monitor interval, timeout, retries with a `pending` phase and a re-notification interval |
| **Dashboard** | actionable summary boxes (status counters plus *certificates expiring in 7 days* and *domains expiring in 30 days or expired*) that filter the **shared sortable monitors table** (name, type, group, tags, status, interval, uptime over a selectable period, certificate/domain expiry and a bucketed heartbeat sparkline), live status via WebSocket, per-node breakdown and a monitor detail with statistics and an event log |
| **Uptime window & history** | one global period (24 h / 7 d / 14 d / 30 d) drives the dashboard, the monitors table, the detail page and the heartbeat sparkline, with a per status page override; heartbeat history is pruned by a configurable retention (**180 days by default**, `0` = never) with a preview and a *purge now* button in Admin > Settings |
| **Groups & clones** | named groups of monitors (a search-and-pick member editor, filter, shallow/deep clone), monitor clone, template clone, status page clone, groups drive the status pages |
| **Templates & bulk** | reusable monitor templates of **every type** (`http`, `keyword`, `tcp`, `dns`, `ssl`, `websocket`), add monitors by pasting `name,target[,type,...]` (per row report, duplicates skipped, a row can override the type of its template), a bulk edit with a diff preview and monitors that **follow** a template (editing it pushes the defaults to every linked monitor; groups and tags stay untouched) |
| **Certificates** | a `ssl` type plus certificate watching on any https or `wss://` monitor: validity badge on the dashboard/detail/admin list, free-form warn thresholds (default `30,14,7,1`) and daily `cert_expiring`/`cert_expired` reminders |
| **Domain expiration** | registry watching for the monitor's domain: RDAP first, per-TLD WHOIS parsers (Admin > TLD/SSL expiration, pre-filled with a verified built-in table for the TLDs without RDAP) and a manual date for the TLDs that publish none (one date per registrable domain, applied the moment it is saved and independent of the watch switch); free-form warn thresholds (default `30,14,7,1`) and daily `domain_expiring`/`domain_expired` reminders |
| **Expiry scheduling** | one daily, configurable-time check for certificates and domains, **deduplicated by target** (many monitors on the same host/domain = one lookup) with an admin rate limit per registry, a target list and a per-target *check now* |
| **Web performance** | opt-in Google Lighthouse scoring (performance, accessibility, best practices, SEO plus the Core Web Vitals) for `http`/`keyword` monitors through the **PageSpeed Insights API** (no browser in the image, no new dependency): configurable cadences per monitor (**hourly, 6 h, 12 h, daily or weekly on a chosen weekday**), runs **deduplicated by url + strategy**, mobile, desktop or **both** per monitor (and per template; *both* measures the page twice and keeps a score per run), a 30-day run history with a chart on the *Web performance* admin page and a per-monitor *measure now*. The key is optional (`LIGHTHOUSE_API_KEY` or Admin > Settings) — see the *Web performance* section of [docs/monitors.md](docs/monitors.md) |
| **Notifications** | SMTP, Webhook, Slack, Discord and Telegram through the [shoutrrr](https://github.com/nicholas-fedor/shoutrrr) engine, custom webhook body template, the tags and groups of the monitor in the payload and in the message bodies, an optional **SMTP alert pool** (combine monitors that fail within a configurable window into one e-mail per recipient), delivery history, test button |
| **Public status pages** | per-slug public pages with groups, theme, monitor selection, a drag-and-drop **page order** (manual, alphabetical or by type, per section) that also orders the members of a linked group, per-page toggles (uptime, charts, tags) and two independent **opt-in expiry badges** (certificate, domain), plus a shields.io style README badge |
| **Authentication** | `none`, single `account` (with optional reCAPTCHA) or `keycloak` OIDC (Authorization Code + PKCE) with an e-mail/domain allow list |
| **Systems (hardware)** | CPU, memory, root filesystem, disk I/O, network, load, temperature and containers of every machine, plus **S.M.A.R.T.** disk health, reported by the regular [Beszel](https://github.com/henrygd/beszel) agent (the agent dials Up, nothing is linked into the server). One sample a minute, downsampled charts (1 h to 30 d), per container history, one sidebar entry with *Systems*, *All containers* and *S.M.A.R.T.* tabs. Ownership is a lease: exactly one node polls an agent, and the lease moves when that node stops reporting heartbeats. Every machine has **alert rules** covering the whole Beszel catalogue (down, CPU, memory, swap, disk, the three load averages, temperature, bandwidth, GPU, unhealthy containers, failing disks: threshold + sustained window, or a plain count for the last two), with a **global default set** in Admin > Settings, *copy from another monitor* and *reset to defaults*, and the channels of its own choice, with one toggle per event. The read half is also on the public API (`/api/v1/systems*`, bearer token, read scope) for scripts that have no session. See [hardware-monitoring.md](docs/hardware-monitoring.md) |
| **Cluster** | two modes. **`shared`** (default): several nodes on the same external database, join with a private key, node liveness (offline after 2 min), `ANY_NODE_FAILS` / `ALL_NODES_FAIL` / `QUORUM` voting and `PRIMARY_ONLY` / `ANY_WITH_LOCK` notification sender. **`federated`**: one database per node, the configuration, the votes and the notification ownership synchronised over the signed peer API (`CLUSTER_PEER_API`), with a derived leader, a notification election (`leader`/`hash`/`origin`), `run_on=some`, opt-in channel/settings/session-secret sync and push. See [clustering.md](docs/clustering.md) and [clustering-modes.md](docs/clustering-modes.md) |
| **Public REST API** | scoped bearer tokens (`read`/`write`), IP allow/deny rules, rate limiting |
| **i18n & theme** | en-US, pt-BR, es-MX, fr-FR, zh-CN, hi-IN, ar-SA (with RTL), light/dark/system and a 12/24-hour clock preference, with configurable defaults for new visitors |

## Quick start (Docker + external MariaDB)

```bash
cp docker/.env.example docker/.env     # set APP_URL and the DB credentials

docker compose -f docker/docker-compose.yml up -d
docker compose -f docker/docker-compose.yml logs -f up
```

The compose file uses `ghcr.io/ivancarlosti/up:latest` and reaches your database
through `host.docker.internal` (`extra_hosts: host.docker.internal:host-gateway`).
**This file declares no database service**: Up connects to an external
MariaDB/MySQL (the bundle described below is the self-contained alternative).

The published port follows `APP_PORT` in `docker/.env`: `APP_PORT=3000` publishes
`3000:3000` (default) and `APP_PORT=8080` publishes `8080:8080`. To keep the
container on 3000 but publish another host port, set the optional `HOST_PORT`
(for example `HOST_PORT=80` -> `80:3000`). See
[docs/development.md](docs/development.md#changing-the-published-port).

The default compose network has IPv6 enabled (`enable_ipv6: true` with a ULA
subnet), so a monitor or registry lookup that only answers over IPv6 is reachable
from inside the container whenever the Docker host has IPv6 connectivity. Docker
gives the container an IPv6 address and default route and masquerades the ULA
range to the host's IPv6; the IPv4 subnet is still allocated automatically, so
nothing changes on a host without IPv6.

`docker/docker-compose-host.yml` is an optional alternative (Linux engines only)
when the container should use the **host network** (`network_mode: host`)
directly: the container then uses the host's interfaces, routes and resolver -
IPv6 included - as long as the host itself has IPv6. There `APP_PORT` is the
host port, `HOST_PORT` no longer applies, and `DB_HOST` must be where the host
sees the database (`127.0.0.1` when it runs on the same machine).

Database prerequisites:

```sql
CREATE DATABASE up CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER 'up'@'%' IDENTIFIED BY 'secret';
GRANT ALL PRIVILEGES ON up.* TO 'up'@'%';
```

Open `http://<host>:3000`, sign in with `ACCOUNT_LOGIN` / `ACCOUNT_PASSWORD` and
create your first monitor.

## Quick start (Docker bundle with MariaDB included)

`docker/docker-compose-bundle.yml` is the same application plus a MariaDB
container, for a machine that has no database server yet. Inside a compose
network a container is reached by its **service name**, so `DB_HOST` must be the
name of the database service declared there (`mariadb`):

```bash
cp docker/.env.example docker/.env
sed -i 's/^DB_HOST=.*/DB_HOST=mariadb/' docker/.env     # the bundled DB service

docker compose -f docker/docker-compose-bundle.yml up -d
docker compose -f docker/docker-compose-bundle.yml logs -f up
```

The database files live in the `mariadb_data` volume, so they survive restarts;
`docker compose -f docker/docker-compose-bundle.yml down -v` deletes them along
with every monitor, heartbeat and setting. All four compose files are
alternatives: they read the same `docker/.env` and use the same container name
(`up`). Like `docker-compose.yml`, the bundle network is IPv6-enabled, so
IPv6-only targets work from the `up` container when the host has IPv6.

For this bundle on the **host network** instead (Linux engines only), use
`docker/docker-compose-host-bundle.yml`: same volume, but the database is
published on `127.0.0.1:${DB_HOST_PORT:-3306}` and `DB_HOST` must be `127.0.0.1`,
because a host-network container does not resolve the `mariadb` service name.

## Quick start (from source)

```bash
# Go 1.27.5 and Node 26 are required (see docs/development.md for installs)
export PATH="$HOME/.local/go/bin:$HOME/.local/node-v26.15.0-linux-x64/bin:$PATH"

cp docker/.env.example .env
sed -i 's/host.docker.internal/127.0.0.1/' .env

(cd web && npm ci && npm run build)    # once: fills web/dist (embedded)
go run ./cmd/server                    # http://localhost:3000
```

Working on the frontend or on the Go code? [docs/development.md](docs/development.md)
has the toolchain, the hot-reload dev server (`npm run dev`) and the contributor
workflow.

## Configuration

Everything is environment driven; `docker/.env.example` is the complete
reference and the server refuses to start with an incomplete or invalid setup
(printing every problem at once).

The essentials:

```env
APP_URL=https://up.example.com         # canonical public URL
APP_TRUST_PROXY=true                   # behind Traefik/Nginx/Caddy/Cloudflare
APP_PORT=3000                          # inside the container AND published on the host
# HOST_PORT=80                         # optional: publish a different host port

DB_HOST=host.docker.internal           # external database, never in compose
# DB_HOST=mariadb                      # bundled database (docker-compose-bundle.yml)
# DB_HOST=127.0.0.1                    # host-network files: database on the Docker host
DB_PORT=3306
DB_DATABASE=up
DB_USERNAME=up
DB_PASSWORD=secret
DB_SSL=false

AUTH_METHOD=account                    # none | account | keycloak
ACCOUNT_LOGIN=admin@example.com
ACCOUNT_PASSWORD=admin123

DEFAULT_LOCALE=en-US                   # en-US | pt-BR | es-MX | fr-FR | zh-CN | hi-IN | ar-SA
DEFAULT_THEME=system                   # system | light | dark

CLUSTER_ENABLED=false
CLUSTER_MODE=shared                    # shared (same database) | federated (one database per node)
CLUSTER_PEER_API=false                 # signed node to node API + ping loop (required by federated)
NODE_ID=up-node-1
NODE_NAME=Primary Node
CLUSTER_PRIVATE_KEY=                   # generated on the first boot

# retention
# HEARTBEAT_RETENTION_DAYS=30          # fallback of a deployment that never opened Admin > Settings, where the live value defaults to 180 days (0 = never purge)
# NOTIFICATION_LOG_RETENTION_DAYS=90   # prune the delivery history (environment only, disabled by default)
# LIGHTHOUSE_RETENTION_DAYS=30         # fallback of the web performance history retention (Admin > Settings, defaults to 30 days, 0 = keep forever)

# web performance (optional)
# LIGHTHOUSE_API_KEY=                  # seeds the PageSpeed Insights key; the Admin > Settings field wins once it is filled
```

`LOG_LEVEL` (`debug` | `info` | `warn` | `error`) drives Up's own logging. To
silence gin's `[GIN-debug] Running in "debug" mode` warning as well, add
`GIN_MODE=release`: gin reads it from the process environment before the config
loader runs, so it belongs in `docker/.env` (compose `env_file`) — or exported in
the shell when running the binary directly.

### Network egress (WHOIS, RDAP, DNS)

The expiry job talks to the registries directly, so the container needs:

| Port | Used for |
|---|---|
| **TCP 43** | WHOIS: `whois.iana.org` and the per-TLD registry servers |
| **TCP 443** | RDAP (`data.iana.org`, `rdap.org`, the registry bases), `www.googleapis.com` (the optional Lighthouse web performance job) and your HTTPS monitors |
| **UDP/TCP 53** | DNS |

Two things are worth knowing when a look-up fails:

* **The compose network has IPv6 enabled, but the container can only use it when
  the Docker host has IPv6 connectivity.** Both `docker-compose.yml` and
  `docker-compose-bundle.yml` declare an IPv6-enabled network (`enable_ipv6:
  true`, ULA subnet `fd00:7570::/64`), so Docker gives the container an IPv6
  address and default route and masquerades it to the host's IPv6 (IPv6
  forwarding and `ip6tables` must be available on the host; the default on
  current Linux engines). If the host itself has no IPv6, or the container is
  attached to an IPv4-only network, every registry — or CDN or firewall — that
  answers only over IPv6 becomes unreachable: the symptom is the IPv4 dial of
  the other family timing out after the whole `timeout_seconds` (`dial tcp
  52.37.99.5:43: i/o timeout`). The app cannot work around that and does not
  pretend to: it dials both families on its own (Go's happy eyeballs) and, when
  the dial fails, the error lists every resolved address with its own error — an
  address family cannot create a route.
* An egress firewall that only allows 80/443 breaks WHOIS (port 43) while RDAP
  keeps working, which looks like "the rule for this TLD is wrong".

When the host has IPv6 but the container should use the host's network stack
directly — or the engine/bridge cannot carry IPv6 — run one of the
**host-network** variants (Linux engines only). They use the host's interfaces
and IPv6 route:

| File | Database |
|---|---|
| [docker/docker-compose-host.yml](docker/docker-compose-host.yml) | external, `DB_HOST=127.0.0.1` (or wherever the host reaches it) |
| [docker/docker-compose-host-bundle.yml](docker/docker-compose-host-bundle.yml) | bundled MariaDB, published on `127.0.0.1:${DB_HOST_PORT:-3306}` |

```bash
sed -i 's/^DB_HOST=.*/DB_HOST=127.0.0.1/' docker/.env
docker compose -f docker/docker-compose-host.yml up -d        # or -host-bundle.yml
```

Both replace `docker-compose.yml` / `docker-compose-bundle.yml`: they drop
`ports`, `extra_hosts` and the compose network, so the server listens on the
host's `APP_PORT` directly (`HOST_PORT` no longer applies) and
`host.docker.internal` does not resolve — the database is reached where the
*host* sees it.

Enabling IPv6 in the engine is the alternative that also covers every other
container (`/etc/docker/daemon.json`: `{"ipv6": true, "fixed-cidr-v6":
"fd00::/80", "ip6tables": true}`, then restart Docker), at the cost of touching
the configuration of the whole host.
Docker Desktop: Settings > Resources > Network > Enable IPv6 (its host networking
does not carry the host's IPv6 route, so there the daemon-wide option is the one
that works).

A failed look-up is self-describing: the error lists every resolved address with
its own error and, when the unreachable addresses are the IPv6 ones, it names the
route to check. `docker/.env.example` carries the same note with the recipes
used to confirm the route from inside the container.

## Public API and status pages

```bash
# create a read-only token (Admin > Security, or the API)
TOKEN=$(curl -s -b cookies.txt -X POST https://up.example.com/api/tokens \
  -H 'Content-Type: application/json' \
  -d '{"name":"ci","scopes":["read"],"expires_in_days":90}' | jq -r .token)

curl -H "Authorization: Bearer $TOKEN" https://up.example.com/api/v1/status
```

```markdown
![status](https://up.example.com/api/public/status/main/badge.svg)
```

## Documentation

| Document | Content |
|---|---|
| [architecture.md](docs/architecture.md) | components, boot sequence, heartbeat lifecycle, concurrency, where to change what |
| [database.md](docs/database.md) | connection, complete DDL, queries, indexes, migrations, retention |
| [monitors.md](docs/monitors.md) | every monitor type and option, retries, upside down mode |
| [notifications.md](docs/notifications.md) | SMTP, Webhook, Slack, Discord, Telegram, template variables, delivery log, troubleshooting |
| [authentication.md](docs/authentication.md) | `none`/`account`/`keycloak`, sessions, allow list, reCAPTCHA |
| [api.md](docs/api.md) | every endpoint with examples and the error code catalogue |
| [public-api.md](docs/public-api.md) | tokens, scopes and recipes for the `/api/v1` surface |
| [status-pages.md](docs/status-pages.md) | public status pages and badges |
| [security.md](docs/security.md) | IP rules, rate limiting, tokens, secrets inventory |
| [clustering.md](docs/clustering.md) | topology, join flow, liveness, voting and sender strategies |
| [hardware-monitoring.md](docs/hardware-monitoring.md) | systems, containers and S.M.A.R.T.: agent setup, security model, ownership and failover |
| [clustering-modes.md](docs/clustering-modes.md) | cluster modes: `shared` vs `federated` (one database per node), sync protocol, identity, voting, notification election |
| [reverse-proxy.md](docs/reverse-proxy.md) | Traefik, Nginx, Caddy, Cloudflare Tunnel, WebSocket notes |
| [i18n.md](docs/i18n.md) | languages, resolution order, adding a language |
| [development.md](docs/development.md) | toolchain, local setup, image build, contributor workflow and troubleshooting |

## Screenshots

Every image below comes from a seeded local instance - nothing is edited
afterwards, and the `Live` badge is the real WebSocket connection (regenerate them
with `npm run seed:demo && npm run shots:readme` in `web/`, see
[docs/development.md](docs/development.md#61-screenshots-and-layout-checks)).
The two hardware screens are the exception on the *data* side: their samples are
written by that fixture, because no agent runs on the machine that takes the
screenshots.

| ![dashboard](docs/screenshots/1-dashboard.png) | 
|:--:| 
| *Main dashboard panel: counters, status, uptime and heartbeat bars*
(benchmark: 7 seconds to load 1600 monitors) |

| ![monitor groups](docs/screenshots/2-monitorgroups.png) | 
|:--:| 
| *Monitor groups: named collections of monitors, reused by status pages* |

| ![monitor templates](docs/screenshots/3-monitortemplates.png) | 
|:--:| 
| *Monitor templates* |

| ![notifications](docs/screenshots/4-notifications.png) | 
|:--:| 
| *Notification channels and delivery history* |

| ![expiration](docs/screenshots/5-tldsslexpiration.png) | 
|:--:| 
| *TLD and SSL expiration: the daily job settings and the WHOIS parsers for TLDs without RDAP* |

| ![status pages](docs/screenshots/6-statuspages.png) | 
|:--:| 
| *Status pages* |

| ![security](docs/screenshots/7-security.png) | 
|:--:| 
| *Security: public API tokens and the IP allow/deny list* |

| ![cluster](docs/screenshots/8-cluster.png) | 
|:--:| 
| *Cluster: this node, the join flow and the registered nodes* |

| ![settings](docs/screenshots/9-settings.png) | 
|:--:| 
| *Settings* |

| ![monitor detail](docs/screenshots/10-monitordetail.png) | 
|:--:| 
| *Monitor detail: uptime, response time, latency chart, cluster votes and recent events* |

| ![public status page](docs/screenshots/11-statuspage.png) | 
|:--:| 
| *Public status page* |

| ![systems](docs/screenshots/12-systems.png) | 
|:--:| 
| *Systems: CPU, memory, disk and network of every machine an agent reports, plus the containers and the S.M.A.R.T. health of the disks* |

| ![system detail](docs/screenshots/13-systemdetail.png) | 
|:--:| 
| *System detail: the 24 h charts of one machine, its containers (with the chart of each one) and the SMART attributes of every disk* |

## License

MIT - see [LICENSE](LICENSE).

<!-- footer -->
---

## 🧑‍💻 Consulting and technical support
* For personal support and queries, please submit a new issue to have it addressed.
* For commercial related questions, please [**contact me**][ivancarlos] for consulting costs.

[cc]: https://docs.github.com/en/communities/setting-up-your-project-for-healthy-contributions/adding-a-code-of-conduct-to-your-project
[contributing]: https://docs.github.com/en/articles/setting-guidelines-for-repository-contributors
[security]: https://docs.github.com/en/code-security/getting-started/adding-a-security-policy-to-your-repository
[support]: https://docs.github.com/en/articles/adding-support-resources-to-your-project
[it]: https://docs.github.com/en/communities/using-templates-to-encourage-useful-issues-and-pull-requests/configuring-issue-templates-for-your-repository#configuring-the-template-chooser
[prt]: https://docs.github.com/en/communities/using-templates-to-encourage-useful-issues-and-pull-requests/creating-a-pull-request-template-for-your-repository
[funding]: https://docs.github.com/en/articles/displaying-a-sponsor-button-in-your-repository
[ivancarlos]: https://ivancarlos.me
