# Up - Development

> Everything needed to run, test and extend Up locally. The toolchain used by
> this machine is documented here so another agent can reproduce the setup
> without guessing.

## 1. Toolchain

| Tool | Version used | Why |
|---|---|---|
| Go | **1.27.5** | `github.com/nicholas-fedor/shoutrrr` requires `go 1.27`; `go.mod` pins the patched toolchain (latest 1.27.x stdlib fixes included) |
| Node.js | **26.15.0 LTS** | Vite 8 / vue-i18n 11 / vue-router 5 require modern Node |
| Docker | 29.x + Compose v2 | image build and end-to-end testing |
| MariaDB | 12.3.4 (container) | the database is always external |
| python3 + PIL | optional tooling | icon generation (`favicon.ico`) |

Installation without `sudo` (everything under `~/.local`, the pattern already
used on this machine):

```bash
# Go 1.27.5
cd /tmp
curl -fsSLO https://dl.google.com/go/go1.27.5.linux-amd64.tar.gz
echo "174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91  go1.27.5.linux-amd64.tar.gz" | sha256sum -c -
mkdir -p ~/.local && tar -C ~/.local -xzf go1.27.5.linux-amd64.tar.gz
grep -q 'local/go/bin' ~/.bashrc || printf '\n# Go 1.27.5\nexport PATH="$HOME/.local/go/bin:$PATH"\n' >> ~/.bashrc

# Node 26.15.0 LTS
curl -fsSLO https://nodejs.org/dist/v26.15.0/node-v26.15.0-linux-x64.tar.xz
echo "8cca2e7a67e8e7d21ba7929638b18c5ad1c77a3229c1105b687dd1522b7c3fc6  node-v26.15.0-linux-x64.tar.xz" | sha256sum -c -
tar -C ~/.local -xJf node-v26.15.0-linux-x64.tar.xz
grep -q 'node-v26.15.0-linux-x64' ~/.bashrc || printf '\n# Node.js 26.15.0 LTS\nexport PATH="$HOME/.local/node-v26.15.0-linux-x64/bin:$PATH"\n' >> ~/.bashrc

# verify
export PATH="$HOME/.local/go/bin:$HOME/.local/node-v26.15.0-linux-x64/bin:$PATH"
go version && node -v && npm -v
```

## 2. Database for local development

There is no database service in `docker/docker-compose.yml` (by design), so a
disposable container is used for development and tests — or the bundle file,
which declares that container itself (set `DB_HOST=mariadb`, see section 3):

```bash
docker compose -f docker/docker-compose-bundle.yml up -d   # app + MariaDB
```

```bash
docker run -d --name up-dev-mariadb \
  -e MARIADB_ROOT_PASSWORD=root -e MARIADB_DATABASE=up \
  -e MARIADB_USER=up -e MARIADB_PASSWORD=secret \
  -p 3306:3306 \
  --health-cmd='healthcheck.sh --connect --innodb_initialized' \
  --health-interval=5s --health-timeout=5s --health-retries=20 \
  mariadb:12.3.4

# wait for readiness
until docker exec up-dev-mariadb healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1; do sleep 2; done
docker exec up-dev-mariadb mariadb -u up -psecret up -e 'SELECT VERSION();'
```

## 3. Environment files

| File | Used by | `DB_HOST` |
|---|---|---|
| `docker/.env` | `docker compose -f docker/docker-compose.yml up` | `host.docker.internal` |
| `docker/.env` | `docker compose -f docker/docker-compose-bundle.yml up` | `mariadb` (the DB service name) |
| `docker/.env` | `docker compose -f docker/docker-compose-host.yml up` | `127.0.0.1`, or wherever the host reaches the database |
| `docker/.env` | `docker compose -f docker/docker-compose-host-bundle.yml up` | `127.0.0.1` (the port published by `DB_HOST_PORT`) |
| `.env` (repository root, git-ignored) | `go run ./cmd/server` | `127.0.0.1` |
| `docker/.env.example` | the canonical reference (all variables) | `host.docker.internal` |

> `docker/.env` is used twice: `env_file` injects it into the container and Compose
> also interpolates the compose file with it (that is how `APP_PORT` drives the
> published port). The root `.env` is only read by the Go binary itself.

```bash
cp docker/.env.example .env          # local backend
sed -i 's/host.docker.internal/127.0.0.1/' .env
```

## 4. Running the backend

```bash
export PATH="$HOME/.local/go/bin:$PATH"
cd /home/ivan/Documents/Git/up
go run ./cmd/server            # reads .env, migrates, seeds, starts the scheduler
```

Useful flags/behaviours:

- `LOG_LEVEL=debug` enables GORM SQL logging and verbose scheduler logs.
- `GIN_MODE=release` silences gin's `[GIN-debug] Running in "debug" mode`
  warning. gin reads it from the process environment in its package `init`,
  before `main()` parses `.env`, so export it in the shell (`GIN_MODE=release go
  run ./cmd/server`); a line inside `.env` alone is parsed too late for this
  host run. With compose the variable comes from `docker/.env` (`env_file`) and
  does reach the container's process environment.
- The server refuses to start with an invalid `.env` and prints every problem at
  once (exit code 2).
- `GET /api/health` is the quickest smoke test; `GET /api/settings` proves the
  SPA bootstrap data is reachable without a session.
- Without a frontend build the embedded SPA shows a placeholder page; build it
  (next section) to see the real UI.

## 5. Running the frontend

```bash
export PATH="$HOME/.local/node-v26.15.0-linux-x64/bin:$PATH"
cd web
npm ci                 # install exactly the locked versions
npm run dev            # http://localhost:5173, proxies /api (and the WS) to :3000
npm run build          # writes web/dist (embedded by the Go binary)
npm run typecheck      # vue-tsc --noEmit (strict)
```

- The Docker build uses `npm ci` + `npm run build`; the committed
  `package-lock.json` is the source of truth.
- `web/dist/index.html` is a committed placeholder so `go build` works before
  the first frontend build. `web/dist` is otherwise git-ignored.
- `VITE_API_TARGET` overrides the dev proxy target (e.g.
  `VITE_API_TARGET=http://localhost:3000`).

## 6. Tests and static checks

```bash
cd /home/ivan/Documents/Git/up
export PATH="$HOME/.local/go/bin:$PATH"

go build ./...          # compile everything
go vet ./...            # static analysis
go test ./...           # unit tests (checkers, aggregation, IP rules, notify, expiry, sync)
go test ./internal/services -run AggregateVotes -v
gofmt -l .              # formatting check (empty output = clean)

cd web && npm run typecheck && npm run build

# boot smoke test: loads the built bundle in headless Chrome, fails on any
# JavaScript error raised while starting up and checks that #app rendered
npm run smoke
npm run smoke -- --url https://up.example.com   # against a running instance
```

> `npm run smoke` needs a Chrome/Chromium binary (set `CHROME_BIN` if it is not on
> the `PATH`). It exists because `curl /` answers 200 even when the SPA never
> mounts, so a blank page can ship unnoticed - exactly what happened once with the
> theme store. The default run serves `dist/` through `vite preview`; without a
> backend the `/api/*` calls fail and the app falls back to the login screen,
> which is enough to catch a broken boot.
>
> The driver lives in `web/scripts/browser.mjs`: it talks to Chrome through the
> DevTools Protocol over the `WebSocket` client built into Node 26, so there is no
> dependency to install. Every launch picks its own debugging port, so a Chrome
> left over from a crashed run is never attached to (and its profile, with the
> `localStorage` of the previous run, never reused). `web/scripts/smoke.mjs` is
> the small client of it.
>
> Two more checks use the same driver. `npm run check:i18n` compiles every message
> of every locale with vue-i18n (a `{{.Event}}` placeholder in a translated string
> is a message compilation error, and rendering it takes the whole page down: the
> webhook body help did exactly that). `npm run e2e:notifications` walks the
> notification channel dialog in a real browser: it switches through the
> Slack/Discord/Telegram forms (each one must render its own fields), then saves,
> edits and deletes a webhook channel, so it needs a running instance **and
> writes to the database** (`npm run e2e:notifications -- --url
> http://localhost:3000`).
>
> Every one of them creates and deletes its own fixtures, so they run one after
> the other against the same instance and none of them needs rows to be there
> first.
>
> `npm run e2e:groups` does the same for the monitor groups: it creates two
> monitors of its own and a group with both of them as members, clones the group
> shallow and deep, renames it, deletes it through the rows of the sortable groups
> table and clones a monitor from the monitor list, cleaning up everything it
> created (it also writes to the database).
>
> `npm run e2e:status-page-groups` proves the membership promise: it creates its
> own monitors plus the group and the page, and checks that a public page that
> includes a group shows a monitor added to the group **without editing the
> page**, while the row of the admin status pages table opens the dialog that
> lists the group and publishes a third monitor picked in its search box.
>
> `npm run e2e:status-page-order` covers the page order: it creates three
> monitors, a group with two of them and a page with the third one plus that group,
> opens the real dialog, moves a group member up with the arrow of the **Page order**
> panel, saves, and then checks that the row landed in the database as an
> *order-only* row at the position the panel showed and that the public page renders
> the block in that order. It also proves the two halves the server owns:
> `alphabetical` sorts the block by name while the manual positions survive,
> switching back to `manual` restores them, and an id that is not on the page is
> refused with `400`.
>
> `npm run e2e:templates` drives the templates page and both bulk flows: create a
> template, add two monitors by pasting `name,url` in the bulk dialog (with a row
> interval override), preview the bulk edit and apply it, checking that the
> targets survive. It reads the *Monitors* column of the table and compares it
> with the `monitor_count` the API reports for the template (the monitors that
> follow its `template_uuid`), so the column cannot drift from the rows. It then
> links the template twice through the dialog: once to every monitor of the type
> and once to the monitors of one group it creates on the fly, checking that the
> second run words the warning and the preview differently and that the follower
> left outside the selection ends up with its link cleared and **nothing else**
> changed (the row, its address, its schedule, its state and its groups survive).
> It also cleans up after itself.
>
> `npm run e2e:table-sort` covers the widget the three admin tables share
> (`SortHeader.vue` plus `lib/table-sort.ts`) instead of a single page: it seeds
> three rows per table (monitor groups, monitor templates and status pages)
> through the API, clicks a header in both directions and compares the order of
> the rows, reloads to prove the choice is remembered **per table**, and types a
> filter term to check the *shown of total* counter and the message of the empty
> state. The expected column labels come from `web/src/locales`, so a renamed
> column fails here instead of passing silently. It writes to the database and
> cleans up after itself.
>
> `npm run e2e:certificates` starts the local helper `go run ./tools/tls-lab`
> (a valid and an expired certificate), creates a `ssl` monitor through the real
> form with the certificate switches on, checks the validity badge and the API
> payload, and kills the helper at the end.
>
> `npm run e2e:domain-expiry` covers the domain watch and the admin expiry page:
> it creates two monitors with the domain watch on and a **manual date** (no
> registry is contacted, so the suite stays hermetic), runs the daily job, checks
> the derived registrable domain, the badge, the deduplicated target list, the
> per-target refresh, the WHOIS rule tester against a pasted response and the
> sortable columns of the monitors table. It cleans up the monitors and the rule
> it created.
>
> `npm run e2e:backfill` checks the synchronisation identity that federated
> clustering uses: it creates two monitors and asserts that every monitor,
> status page, group and template carries a well formed and **distinct** `uuid`
> with `revision >= 1`, that a new row gets its identity from the model's
> `BeforeCreate` hook, and that `/api/cluster/status` reports `mode: "shared"`
> (see [clustering-modes.md](clustering-modes.md)). It needs a running
> instance and writes to the database.
>
> `npm run e2e:cluster-federated` checks the federated mode itself, so unlike every
> other script **it needs two running nodes**, both with `CLUSTER_MODE=federated`,
> `CLUSTER_PEER_API=true` and a completed join:
>
> ```bash
> npm run e2e:cluster-federated -- --url http://localhost:3000 --peer-url http://localhost:3002
> ```
>
> It asserts that both nodes report the federated mode and see each other online,
> that an unsigned peer call is refused, that a monitor created on one node reaches
> the other with the same `uuid`, that an edit made on the second node converges
> back on the first with an advanced `revision`, and that a deletion arrives as a
> tombstone instead of resurrecting. See §9.2 below for the federated rig.
>
> Every script here drives Chrome over the DevTools Protocol through the
> `WebSocket` client built into Node 22.12+ (`web/package.json` declares that
> engine): on an older Node they fail with a bare `WebSocket is not defined`.
>
> `npm run e2e:dashboard-load` is the odd one out: it is not a pass/fail suite but
> a **measurement**. It seeds (or, with `--reuse`, reuses) an installation with
> `--monitors N`, waits for every monitor to have a verdict, then loads the
> dashboard twice — once with the live feed and once with it taken away — and
> prints the server TTFB, the gzip payload, the time to the first painted row, the
> main-thread long tasks and the WebSocket event rate. It finishes by scrolling
> from the top to the bottom and reporting how many rows it reached, which is what
> keeps a paged table honest. Read
> [../plans/2026-10-31-dashboard-render-performance.md](../plans/2026-10-31-dashboard-render-performance.md)
> for the before/after numbers it produced at 1 822 monitors:
>
> ```bash
> npm run e2e:dashboard-load -- --url http://localhost:3000 --monitors 1822 --keep
> npm run e2e:dashboard-load -- --url http://localhost:3000 --monitors 1822 --reuse --label after
> ```
>
> A fixture that was seeded in one batch checks in bursts (one per interval), so
> an event rate of 0 in a short pass means "no burst landed inside it", not "the
> feed is broken": raise `--settle` to cover a full burst, or spread the intervals
> as the plan describes.


### 6.1 Screenshots and layout checks

```bash
cd web
npm run shots                                   # http://localhost:3000 -> /tmp/up-shots
npm run shots -- --url http://localhost:3000 --out /tmp/up-shots
npm run shots -- --url http://localhost:3000 --only dashboard
```

`npm run shots` walks the dashboard, `/systems`, the monitor detail and every
admin page at three profiles (1600x1000 light, 1440x900 dark, 390x844 phone),
writes one PNG per combination and prints the real time badge it saw on each of
them. It fails with a non-zero exit code when a page overflows horizontally
(`scrollWidth` > `innerWidth`), which is the kind of bug a screenshot alone does
not reveal: a grid child without `min-w-0`, a table that is too wide, a Card
without `overflow-hidden`. It only reads, so any running instance works - but it
does **not** sign in, so on an instance with `AUTH_METHOD=account` every route
lands on the login page and the run proves nothing (all rows read `cards=1`,
`badge=""`). Point it at a no-auth instance of the same database instead:

```bash
# a throwaway instance with no authentication, next to the dev database
AUTH_METHOD=none APP_PORT=3010 APP_URL=http://localhost:3010 /tmp/up-ui
curl -s localhost:3010/api/auth/session   # -> "authenticated": true
npm run shots -- --url http://localhost:3010
```

The badge column is also a regression test: it must read `Live` on **every**
page, including the monitor detail. It once said `Reconnecting…` as soon as you
left the dashboard, because the socket was opened and closed by `DashboardView`
while the badge is global (`App.vue` owns it now).

#### The README set (`npm run shots:readme`)

`docs/screenshots/` is produced by a second, opinionated runner. It needs a
*seeded* instance, because three of the thirteen paths only exist once the data
does (the monitor detail, the public status page and the system detail), so it
seeds, waits for the data to settle and then shoots:

```bash
cd web
npm run seed:demo      # 16 monitors, 4 groups, 4 templates, 4 channels, 2 status pages, 2 systems
npm run shots:readme   # -> docs/screenshots/{1-dashboard…13-systemdetail}.png
```

Two things about the hardware half of that fixture:

- **No agent runs.** `seed-demo.mjs` creates the systems through the API (token,
  KEY hint and identity are real) and writes the samples of the last 24 h, the
  containers and the SMART report straight into the history tables. A system
  reads `up` while its last sample is younger than three polls (3 min), so the
  fixture writes the hardware rows **last** and the screenshots have to be taken
  right after it: `done - take the screenshots now` is the line that says so. An
  older run shows two `Down` badges, which is the honest state of a machine whose
  agent is not running.
- **`npm run shots` covers `/systems` too**, so a table that overflows on a phone
  fails the layout check even though only the README set has the seeded rows.

Run `seed:demo` against a **fresh** database: it creates rather than reconciles,
so it refuses a database that already holds monitors unless you pass `--force`
("the data of this instance is disposable"). Reset it the way the container
entrypoint does, as `root`: `mariadb -uroot -proot`. Three things are easy to get
wrong:

- **`localhost`, not `127.0.0.1`.** Both scripts default to `http://localhost:3000`
  because that is the `APP_URL` the instance booted with. The hub only accepts the
  `APP_URL` origin (`ws.NewHub(log, []string{cfg.AppURL})`, `cmd/server/app.go`),
  so browsing the same instance over `127.0.0.1` leaves the badge stuck at
  `Reconnecting…` and `shots:readme` fails its badge assertion. For the same
  reason an IP rule written for `localhost` must hold both `127.0.0.1/32` and
  `::1/128`: this platform resolves it to the IPv6 loopback.
- **The fixture is deliberately mixed.** `seed-demo.mjs` keeps two rows off the
  happy path so the counters read up/down/paused instead of all green:
  `Cache cluster (Redis)` (a closed port) is `down`, and `Legacy portal` is paused
  after creation, so it reports `maintenance`.
- **Statuses lag.** `POST /check` returns before the heartbeat is stored and a
  failing probe is retried, so `seed-demo.mjs` polls for up to 30 s until no row
  is `pending` and both non-green statuses hold, printing
  `! <name> reads X, expected Y` instead of finishing early.

Security checks (see `docs/security.md` §10 for the last audit results):

```bash
# reachability-aware scan of the shipped code
go install golang.org/x/vuln/cmd/govulncheck@latest
govulncheck ./...

# dependency advisories for the frontend
cd web && npm audit

# container image (OS packages + the Go binary)
docker run --rm -v /var/run/docker.sock:/var/run/docker.sock \
  aquasec/trivy:latest image --severity HIGH,CRITICAL --ignore-unfixed \
  ghcr.io/ivancarlosti/up:latest
```

## 7. Building and running the image

```bash
# VERSION and COMMIT are stamped into the binary (-ldflags) and shown by
# /api/version, Admin > About and the "starting Up" log line; the CI passes them
# from the release tag (see .github/workflows/build.yml).
docker build \
  --build-arg VERSION="$(git describe --tags --always)" \
  --build-arg COMMIT="$(git rev-parse --short HEAD)" \
  -t ghcr.io/ivancarlosti/up:latest .
docker compose -f docker/docker-compose.yml up -d
docker compose -f docker/docker-compose.yml logs -f up
docker compose -f docker/docker-compose.yml down
```

Without `--build-arg` the binary reports `dev` / `unknown` (the Dockerfile
defaults), which is what a plain `docker build .` produces.

Validate the compose files without starting them (the bundle declares the
MariaDB service as well, so its `environment` block shows the credentials it
will boot with):

```bash
docker compose -f docker/docker-compose.yml config
docker compose -f docker/docker-compose-bundle.yml config
docker compose -f docker/docker-compose-host.yml config
docker compose -f docker/docker-compose-host-bundle.yml config
```

### Changing the published port

`APP_PORT` (in `docker/.env`) is the port the container listens on **and** the port
published on the host, because `docker/docker-compose.yml` interpolates it out of
the same `.env` file (Compose reads the `.env` of the *project directory*, which is
`docker/` when you use `-f docker/docker-compose.yml`). Nothing else needs to be
edited:

```bash
# 1) container + host on 8080
sed -i 's/^APP_PORT=.*/APP_PORT=8080/' docker/.env
docker compose -f docker/docker-compose.yml up -d
curl -s localhost:8080/api/health          # {"status":"ok",...}

# 2) different host port, container stays on 3000
#    (optional HOST_PORT variable, defaults to APP_PORT)
printf 'HOST_PORT=80\n' >> docker/.env     # APP_PORT=3000 remains
docker compose -f docker/docker-compose.yml up -d
curl -s localhost:80/api/health

# 3) one-off override without touching the file
APP_PORT=9090 docker compose -f docker/docker-compose.yml up -d

# inspect what Compose resolved
docker compose -f docker/docker-compose.yml config | grep -A3 ports:
docker compose -f docker/docker-compose.yml config --environment | grep APP_PORT
```

Notes:

- The image `HEALTHCHECK` already uses `${APP_PORT}`, so `docker inspect` keeps
  reporting `healthy` on any port.
- `EXPOSE 3000` in the Dockerfile is only metadata (it documents the default and
  does not restrict the published port).
- `APP_URL` must match the address you actually browse to (scheme + host + port),
  otherwise redirects, CORS and notification links point to the wrong place.
- On a Compose version without nested defaults (`${A:-${B:-3000}}`), replace the
  `ports` line in `docker/docker-compose.yml` with
  `"${APP_PORT:-3000}:${APP_PORT:-3000}"` and use `APP_PORT` alone.
- `docker/docker-compose-bundle.yml` interpolates the same way (same `docker/`
  project directory, same `.env`), so `APP_PORT` / `HOST_PORT` behave there too
  and the example commands above only need the file name changed.
- The host-network files have no `ports` block at all: the container binds
  `APP_PORT` on the host itself, so that value **is** the host port and
  `HOST_PORT` is ignored (see *IPv6 egress and host network* below).

### The bundle: Up plus its own MariaDB

`docker/docker-compose-bundle.yml` adds a `mariadb:12.3.4` service for machines
without a database server. It is an alternative to `docker-compose.yml`, not a
replacement: both read `docker/.env` and use the same container name (`up`), so
running one means stopping the other.

```bash
sed -i 's/^DB_HOST=.*/DB_HOST=mariadb/' docker/.env   # the compose service name
docker compose -f docker/docker-compose-bundle.yml up -d
docker compose -f docker/docker-compose-bundle.yml logs -f up

docker compose -f docker/docker-compose-bundle.yml ps     # up + up-mariadb healthy
docker exec up-mariadb mariadb -u up -psecret up -e 'SHOW TABLES;'

# destructive: also deletes the mariadb_data volume with every heartbeat
docker compose -f docker/docker-compose-bundle.yml down -v
```

- `DB_HOST` must be `mariadb` (the service name): inside a compose network every
  container is reachable by the name of its service, while
  `host.docker.internal` would send the connection to the Docker host (where no
  database is listening in this scenario).
- `DB_DATABASE`, `DB_USERNAME` and `DB_PASSWORD` are reused as
  `MARIADB_DATABASE` / `MARIADB_USER` / `MARIADB_PASSWORD`, so the app and the
  database cannot drift apart; `DB_ROOT_PASSWORD` (optional, defaults to `root`)
  is the root password of that container.
- The database is not published on the host by default: `Up` reaches it over the
  compose network. Uncomment the `ports` block of the `mariadb` service (and set
  the optional `DB_HOST_PORT`) only when a client on the host has to connect.
- Data lives in the `mariadb_data` volume; `down` keeps it, `down -v` erases it.

### IPv6 egress and host network

Both default files above declare an IPv6-enabled compose network (`up` with
`enable_ipv6: true` and the ULA subnet `fd00:7570::/64`), so monitors and registry
lookups can reach targets that only answer over IPv6 whenever the Docker host has
IPv6 connectivity. Docker gives the container an IPv6 address and default route
and masquerades the ULA range to the host's IPv6; IPv6 forwarding/ip6tables must
be available on the host (the default on current Linux engines). The IPv4 subnet
is still allocated automatically, so a host without IPv6 loses nothing except the
IPv6 route. The failure mode and its diagnostics are in *Network egress* of the
README.

The two host-network files remain an optional alternative — the files above with
`network_mode: host`, so the container shares the host's interfaces, routes and
resolver, IPv6 included, and binds `APP_PORT` directly. They need IPv6 on the
host itself and are for Linux engines (Docker Desktop's host networking does not
carry the host's IPv6 route).

| File | Database | `DB_HOST` |
|---|---|---|
| `docker/docker-compose-host.yml` | external | `127.0.0.1`, or wherever the host reaches it |
| `docker/docker-compose-host-bundle.yml` | `mariadb:12.3.4` published on `127.0.0.1:${DB_HOST_PORT:-3306}` | `127.0.0.1` |

```bash
cp docker/.env.example docker/.env                       # if it does not exist yet
sed -i 's/^DB_HOST=.*/DB_HOST=127.0.0.1/' docker/.env     # the host sees the DB here
docker compose -f docker/docker-compose-host.yml up -d    # or -host-bundle.yml
docker compose -f docker/docker-compose-host.yml logs -f up
curl -s localhost:3000/api/health
```

- Neither `host.docker.internal` nor a compose **service name** resolves on the
  host network: `DB_HOST` must be where the *host* sees the database. In the host
  bundle that is the port published on `127.0.0.1`, while `mariadb` itself stays
  on the default bridge network (`docker exec up-mariadb ...` is unchanged).
- `DB_PORT` has to be the published port: it defaults to `3306` on both sides, so
  only a custom `DB_HOST_PORT` has to be repeated in `DB_PORT`.
- No `ports` block: `APP_PORT` is the host port, `HOST_PORT` is ignored, and the
  port has to be free on the host.
- Both bundles share the `mariadb_data` volume, so switching between them keeps
  every monitor, heartbeat and setting.

## 8. Notification sinks for testing

```bash
# SMTP sink (Mailpit): SMTP on 1025, web UI on http://localhost:8025
docker run -d --name up-dev-mailpit -p 1025:1025 -p 8025:8025 axllent/mailpit

# Webhook sink (a tiny Python logger on 0.0.0.0:1080)
python3 - <<'PY'
from http.server import BaseHTTPRequestHandler, HTTPServer
class H(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def _h(self):
        n = int(self.headers.get('content-length') or 0)
        print(f"[{self.command}] {self.path} BODY={self.rfile.read(n).decode()}", flush=True)
        self.send_response(200); self.end_headers(); self.wfile.write(b'ok')
    do_GET = do_POST = do_PUT = do_PATCH = _h
HTTPServer(('0.0.0.0', 1080), H).serve_forever()
PY
```

> A container must reach these services as `host.docker.internal:1025` and
> `http://host.docker.internal:1080/hook`; the sink must listen on `0.0.0.0`.
> From a `go run` backend, `127.0.0.1` is correct.

Inspect what arrived:

```bash
curl -s localhost:8025/api/v1/messages | python3 -m json.tool | head -20
tail -5 /tmp/up-webhook-sink.log
```

The chat channels have no local equivalent: Slack, Discord and Telegram are
validated with **Admin > Notifications > Test**, which posts to the real API and
stores the returned error in the delivery log (see `docs/notifications.md` §6).

## 9. Two node cluster in three commands

```bash
docker network create up-test
docker run -d --name up-node1 --network up-test --add-host host.docker.internal:host-gateway \
  -p 3000:3000 --env-file docker/.env \
  -e CLUSTER_ENABLED=true -e NODE_ID=up-node-1 -e NODE_NAME='Primary Node' \
  -e APP_URL=http://up-node1:3000 ghcr.io/ivancarlosti/up:latest

docker run -d --name up-node2 --network up-test --add-host host.docker.internal:host-gateway \
  -p 3002:3000 --env-file docker/.env \
  -e CLUSTER_ENABLED=true -e NODE_ID=up-node-2 -e NODE_NAME='Node 2' \
  -e APP_URL=http://up-node2:3000 ghcr.io/ivancarlosti/up:latest

# join (key from GET /api/cluster/private-key on node 1)
curl -c c2.txt -X POST localhost:3002/api/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"admin@example.com","password":"admin123"}'
curl -b c2.txt -X POST localhost:3002/api/cluster/join -H 'Content-Type: application/json' \
  -d '{"primary_url":"http://up-node1:3000","private_key":"<key>","node_id":"up-node-2","node_name":"Node 2"}'

# health of the cluster
curl -s -b c1.txt localhost:3000/api/cluster/status | python3 -m json.tool | head -30
```

> The cluster commands above use plain `docker run`, so the container side of
> `-p` must stay equal to `APP_PORT` (3000 by default): `-p 3002:3000` publishes the
> second node on 3002 while it still listens on 3000 internally, and `APP_URL` must
> stay `http://up-node2:3000` (the port other nodes reach it on).

### 9.1 Watching the sync identity migration (and proving it is idempotent)

`database.Backfill` runs on every boot and is idempotent **by construction**: each
of its statements selects only the rows that are still missing a value, so the
second run matches nothing. To watch it work — or to check a real upgrade — point
an instance at a database that already holds rows and boot it twice:

```bash
docker run -d --name up-backfill-check -e MARIADB_ROOT_PASSWORD=root \
  -e MARIADB_DATABASE=up -p 3307:3306 mariadb:12.3.4

export DB_HOST=127.0.0.1 DB_PORT=3307 DB_DATABASE=up \
       DB_USERNAME=root DB_PASSWORD=root APP_URL=http://localhost:3005

go run ./cmd/server   # first boot: "sync identity backfilled" with the counts per table
go run ./cmd/server   # second boot: "sync identity backfill: nothing to do"
```

Then check the invariants by hand:

```sql
SELECT COUNT(*) AS rows_total, COUNT(DISTINCT uuid) AS uuid_total,
       SUM(uuid IS NULL) AS uuid_missing FROM monitors;   -- uuid_total = rows_total, uuid_missing = 0
```

> A `uuid` column declared `NOT NULL` + `uniqueIndex` fails on this upgrade with
> `Duplicate entry '' for key 'idx_monitors_uuid'`, because every pre-existing row
> holds an empty string. The column is nullable for exactly that reason (MySQL does
> not compare NULLs in a unique index); the `BeforeCreate` hook fills it for every
> row the application creates. See [database.md](database.md) and
> [clustering-modes.md](clustering-modes.md).

### 9.2 Two node FEDERATED cluster (one database each)

The script `npm run e2e:cluster-federated` needs two nodes with **separate**
databases, both in federated mode. The shared-database rig of §9 is not enough:

```bash
docker network create up-federated
docker run -d --name up-db1 --network up-federated \
  -e MARIADB_ROOT_PASSWORD=root -e MARIADB_DATABASE=up \
  -e MARIADB_USER=up -e MARIADB_PASSWORD=secret mariadb:12.3.4
docker run -d --name up-db2 --network up-federated \
  -e MARIADB_ROOT_PASSWORD=root -e MARIADB_DATABASE=up \
  -e MARIADB_USER=up -e MARIADB_PASSWORD=secret mariadb:12.3.4

docker run -d --name up-fed1 --network up-federated -p 3000:3000 --env-file docker/.env \
  -e DB_HOST=up-db1 -e DB_DATABASE=up -e DB_USERNAME=up -e DB_PASSWORD=secret \
  -e CLUSTER_ENABLED=true -e CLUSTER_MODE=federated -e CLUSTER_PEER_API=true \
  -e NODE_ID=up-node-1 -e NODE_NAME='Primary Node' -e APP_URL=http://up-fed1:3000 \
  ghcr.io/ivancarlosti/up:latest

docker run -d --name up-fed2 --network up-federated -p 3002:3000 --env-file docker/.env \
  -e DB_HOST=up-db2 -e DB_DATABASE=up -e DB_USERNAME=up -e DB_PASSWORD=secret \
  -e CLUSTER_ENABLED=true -e CLUSTER_MODE=federated -e CLUSTER_PEER_API=true \
  -e NODE_ID=up-node-2 -e NODE_NAME='Node 2' -e APP_URL=http://up-fed2:3000 \
  ghcr.io/ivancarlosti/up:latest

# join node 2 to node 1 (key from GET /api/cluster/private-key on node 1)
curl -c c2.txt -X POST localhost:3002/api/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"admin@example.com","password":"admin123"}'
curl -b c2.txt -X POST localhost:3002/api/cluster/join -H 'Content-Type: application/json' \
  -d '{"primary_url":"http://up-fed1:3000","private_key":"<key>","node_id":"up-node-2","node_name":"Node 2"}'

# both nodes must report mode "federated" and see the peer online
curl -s -b c2.txt localhost:3002/api/cluster/sync/status | python3 -m json.tool | head -30
```

> `-e DB_HOST=...` overrides the `DB_HOST=host.docker.internal` of `docker/.env`,
> which is what gives each node its own database. The nodes register the peer by
> **joining**; there is no peer-URL environment variable. `CLUSTER_PRIVATE_KEY` is
> generated on the first boot and carried to the joining node by the join, so it
> only needs to be set everywhere when you want it fixed in advance.
>
> A node that **already had data** when it was switched to `federated` publishes it
> on the boot that follows (`sync_publish`, see
> [clustering-modes.md](clustering-modes.md) §20 item 7): those rows were written by a
> build with no outbox, and without that pass the peer would read an empty manifest
> and never pull anything. The same pass runs on demand from Admin → Cluster
> (`POST /api/cluster/sync/publish`).
>
> A **third** node only has to join the primary: the members a node does not know
> arrive on the ping of a peer that knows them
> ([clustering-modes.md](clustering-modes.md) §9.1), so the older nodes do not have
> to be re-joined one by one. The line `learned a cluster node from a peer` in the
> log of the node that learned it is the proof; removing a node is remembered per
> node, so a deliberate removal is not taught back.

```bash
cd web && npm run build
npm run e2e:cluster-federated -- --url http://localhost:3000 --peer-url http://localhost:3002
```

## 10. Regenerating the icons

The logo is a hand written SVG (`web/public/logo.svg`); the rasterized assets are
derived from it:

```bash
# PNGs (16..512) through resvg-js, installed outside the repo on purpose
npm install --prefix /tmp/up-icons @resvg/resvg-js
NODE_PATH=/tmp/up-icons/node_modules node tools/generate-icons.mjs /path/to/up

# favicon.ico (16/32/48) through Pillow
python3 - <<'PY'
from PIL import Image
sizes = [(16, 16), (32, 32), (48, 48)]
imgs = [Image.open(f'web/public/favicon-{s[0]}.png').convert('RGBA') for s in sizes]
imgs[0].save('web/public/favicon.ico', sizes=sizes, append_images=imgs[1:])
PY
```

## 11. Debugging cheatsheet

| Symptom | Check |
|---|---|
| `Up cannot start: invalid configuration` | the printed list; `docker/.env.example` is the reference |
| The page shows the boot screen for a long time | `curl localhost:8080/api/boot` names the phase, the elapsed time and - when a step is failing - the `attempts` / `next_retry_ms` of the backoff; the `boot completed` log line gives the duration of every step. The screen clears on its own (a 2s → 5s poll), no reload needed. After fixing the cause, the **Try now** button (`POST /api/boot/retry`) skips the wait: the process retries on its own, restarting the container just replays the same sequence |
| `ERR_DB_UNREACHABLE` in the boot screen | the server never answered: `DB_HOST`, `DB_PORT`, the server itself or a firewall. Up retries every 8s and starts serving as soon as it works (`host.docker.internal` for `docker-compose.yml`, `mariadb` for the bundle, `127.0.0.1` for the host-network files) |
| `ERR_DB_CREDENTIALS` in the boot screen | `DB_USERNAME`/`DB_PASSWORD`, and whether the account may connect from the container address (`'up'@'172.17.%'`) |
| `ERR_DB_MISSING` in the boot screen | `DB_DATABASE`: the schema must exist, Up only creates its tables **inside** it (`CREATE DATABASE up`) |
| `ERR_DB_MIGRATION_FAILED` in the boot screen | the account needs `CREATE`/`ALTER`/`INDEX` on the schema; the server log names the failing statement. The step is retried (15s → 5m): a lock timeout clears by itself, a missing grant does not - the code and the statement stay on screen until it does |
| `ERR_BOOT_FAILED` in the boot screen | a step **after** the migration failed and is being retried: the log line `a boot step failed, retrying` names the attempt, the wait and the error, and `detail` carries the raw driver message. Every step is idempotent, so letting the timer run is safe; **Try now** runs the next attempt at once |
| A `502` from the SSO/issuer on every attempt | the step that fetches the OIDC discovery is retried like the others: fix `KEYCLOAK_BASE_URL` or bring the provider up, then use **Try now** (`POST /api/boot/retry`) instead of restarting the container. `/api/health` reports `ERR_BOOT_FAILED` with the provider message until it works |
| The banner says the database connection is broken | an instance that was serving lost its database: `/api/health` is `503` and names the cause; the banner clears by itself when the connection is back |
| Monitor stays `pending` | the worker log line `monitor worker started`; then `GET /api/monitors/:id/heartbeats` |
| No notification | `GET /api/notifications/logs`, then `POST /api/notifications/:id/test` |
| Dashboard not updating live | `GET /api/ws` requires the session cookie; check the reverse proxy upgrade headers |
| Blank page in the browser | the Go binary serves the SPA shell with 200 even when the JavaScript fails: run `npm run smoke -- --url <instance>` (or check the browser console) and look for `[up] unexpected error` / `ReferenceError`. A boot failure is now rendered inside `#app` as well |
| Boot log flooded with SQL | `LOG_LEVEL=debug` raises the GORM logger to `Info` (every statement). Keep `info` outside debugging |
| `[GIN-debug] Running in "debug" mode` despite `LOG_LEVEL=info` | Up switches gin to release only after the database is up, while the bootstrap engine is created earlier. Set `GIN_MODE=release` in `docker/.env` (compose) or export it in the shell; gin reads it from the process environment before the config loader runs |
| `record not found` in the log | only expected when the missing row matters; the normal "does it exist yet?" lookups are silenced through `IgnoreRecordNotFoundError` (`internal/database/database.go`) |
| A federated peer has no monitors (or no groups, pages, channels) although this node has them | the peer is enumerated from `sync_objects`: on THIS node `SELECT entity, COUNT(*) FROM sync_objects GROUP BY entity`. A row that was never published is invisible to the manifest, so the two checksums agree and the peer never pulls. The boot step `sync_publish` publishes them (its duration is in the `boot completed` timings); on a running node use **Admin → Cluster → Publish existing configuration** (`POST /api/cluster/sync/publish`) instead of restarting, and check the peer fills within a minute |
| A federated node lists **fewer nodes** than the cluster has (typically the one added last is missing on the node added before it) | the registry is learned by joining, and the ping teaches a new member (§9.1 of `clustering-modes.md`): `SELECT node_id, api_url, status FROM nodes` on each node, and the log line `learned a cluster node from a peer`. If the row never appears, nothing this node can reach knows the member either — join it again on the node that is missing it (**Admin → Cluster → Join**, primary URL + the primary's private key), which re-mirrors the primary's current registry. A removal is remembered per node (`sync_forgotten_nodes`), so a node taken out on purpose does not come back; joining clears it |
| `web/dist` placeholder still shown | run `npm run build` then rebuild the Go binary (the assets are embedded) |
| First start after an upgrade is slow | the full 30 day rollup rebuild runs in the background once the API serves (`maintenance: "rollups"` in `/api/boot`, `deferred heartbeat rollup rebuild finished` in the log). The window statistics fill in as it goes |

## 12. Conventions for contributors

- Comments and identifiers in **English** (UI strings live only in the locale
  JSON files).
- Business rules belong to `internal/services`; handlers stay thin.
- New API errors need a code in `internal/i18n/errors.go` **and** a translation in
  the three locale files.
- Docker/docs references: keep `docker/.env.example`, `docker/.env` and this
  document in sync when a variable is added.
- `docker/` contains the compose files (`docker-compose.yml`,
  `docker-compose-bundle.yml` and their host-network variants
  `docker-compose-host.yml` / `docker-compose-host-bundle.yml`), `.env` and
  `.env.example`. Any new compose-only variable (like `HOST_PORT`,
  `DB_ROOT_PASSWORD`, `DB_HOST_PORT`) belongs in `.env.example` next to the
  service that reads it.
