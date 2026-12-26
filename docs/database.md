# Up - Database

> MariaDB/MySQL only. `docker/docker-compose.yml` never creates a database
> service: it connects to `DB_HOST` (`host.docker.internal` by default) and
> manages its own schema with GORM `AutoMigrate` on every boot.
>
> `docker/docker-compose-bundle.yml` is the optional self-contained variant: it
> adds a `mariadb:12.3.4` service (volume `mariadb_data`, credentials taken from the
> same `docker/.env`) and is addressed by its compose **service name**, i.e.
> `DB_HOST=mariadb`. Everything below applies to both.
>
> The host-network variants (`docker-compose-host.yml`,
> `docker-compose-host-bundle.yml`) are optional alternatives that run the
> application with `network_mode: host`, so neither `host.docker.internal` nor a
> service name resolves: `DB_HOST` is where the **host** sees the database -
> `127.0.0.1` and the port the host bundle publishes the bundled MariaDB on. The
> default compose files already enable IPv6 on their compose network.

## 1. Connection

| Variable | Default | Notes |
|---|---|---|
| `DB_HOST` | `host.docker.internal` | `127.0.0.1` when the backend runs directly on the host or in a host-network container (`docker/docker-compose-host*.yml`); `mariadb` (the compose service name) with `docker/docker-compose-bundle.yml` |
| `DB_PORT` | `3306` | with `docker-compose-host-bundle.yml`, the port published on `127.0.0.1`, i.e. the same as `DB_HOST_PORT` |
| `DB_PORT` | `3306` | |
| `DB_DATABASE` | `up` | must exist; Up creates the tables, not the schema |
| `DB_USERNAME` | `up` | needs DDL rights (CREATE/ALTER/INDEX/DROP on the schema) |
| `DB_PASSWORD` | `secret` | `@` and `/` must be URL encoded in the DSN |
| `DB_SSL` | `false` | `true` adds `tls=true` to the DSN (requires a valid server certificate) |

The DSN built by `internal/config/helpers.go` is:

```
user:pass@tcp(host:port)/database?charset=utf8mb4&parseTime=true&loc=UTC&timeout=10s&readTimeout=30s&writeTimeout=30s
```

- `parseTime=true` makes the driver return `time.Time` (GORM requirement).
- `loc=UTC` keeps every timestamp in UTC; the UI converts to the browser zone.
- Connection pool: 30 open / 5 idle connections, 30 min max lifetime.
- Boot retries **forever** with an exponential backoff (1 s -> 8 s), so the
  container can start together with its database: the HTTP listener is already
  open, `GET /api/boot` names the phase, and the interface retries on its own. The
  failure is classified (`internal/boot/classify.go`): a refused connection, a
  refused password (`DB_USERNAME`/`DB_PASSWORD`) and a missing schema
  (`DB_DATABASE`) are told apart in the browser, each with the variable to check.

Minimal provisioning on the database server:

```sql
CREATE DATABASE up CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER 'up'@'%' IDENTIFIED BY 'secret';
GRANT ALL PRIVILEGES ON up.* TO 'up'@'%';
FLUSH PRIVILEGES;
```

## 2. Tables at a glance

| Table | Purpose | Rows scale |
|---|---|---|
| `settings` | key/value runtime configuration shared by every node | tiny |
| `monitors` | probe definitions (type specific options in a JSON column) | tens |
| `monitor_notifications` | monitor <-> channel links | tens |
| `monitor_groups` | named collections of monitors (`uuid` + unique name) | tens |
| `monitor_group_members` | monitor <-> group links (a monitor can be in many) | tens |
| `monitor_templates` | reusable monitor blueprints (uuid + unique name) | tens |
| `monitor_certificates` | TLS certificate read by the probe + notification memory | tens |
| `monitor_domains` | registrable domain expiration (manual / RDAP / WHOIS) + notification memory | tens |
| `monitor_lighthouses` | last Lighthouse web performance observation of a monitor, one row per run | one per measuring monitor and run |
| `lighthouse_runs` | the run history the *Web performance* page charts | pruned by `lighthouse_retention_days` |
| `whois_parsers` | per-TLD rules that read an expiry date from a raw WHOIS response | few |
| `monitor_states` | aggregated status per monitor (transition detection, cluster wide) | one per monitor |
| `heartbeats` | one row per check per node (the big table) | millions |
| `heartbeat_rollups` | hourly aggregate of the heartbeats, per monitor: what the uptime and latency windows read | monitors x hours |
| `monitor_node_states` | newest verdict of every node about every monitor, replaced on every check: what the cluster voting reads (derived from `heartbeats`) | monitors x nodes |
| `notifications` | notification channels (SMTP, Webhook, Slack, Discord, Telegram) | few |
| `notification_logs` | delivery history (success/failure + reason); kept forever unless `NOTIFICATION_LOG_RETENTION_DAYS` is set | thousands |
| `notification_locks` | de-duplication lock for ANY_WITH_LOCK; pruned after 24 h | thousands (60 s window) |
| `notification_pool_batches` | SMTP alert pool windows (one per channel and collection window); processed rows pruned after 24 h | few |
| `notification_pool_items` | one queued alert inside a pool batch, with its serialized message | alert bursts |
| `nodes` | cluster members, liveness and role | few |
| `cluster_settings` | failure / node-unavailable / sender strategies (single row) | 1 |
| `sync_peers` | this node's own view of its peers: liveness, `online_since` (the settle input), the outbox cursor and the last manifest result | few |
| `sync_outbox` | the change log of this node (one row per local write to a synchronised entity) | thousands, pruned after `CLUSTER_SYNC_TOMBSTONE_DAYS` |
| `sync_objects` | uuid -> local row mapping, the applied revision and the tombstones | one per synchronised row |
| `sync_conflicts` | a concurrent edit that lost the last-writer-wins merge | few |
| `sync_pending_links` | a reference that arrived before its target (retried, never pruned) | few |
| `sync_dead_letters` | a change that could not be applied, past the attempt cap it is skipped | few |
| `peer_votes` | the latest verdict of each peer per monitor uuid (federated voting input) | nodes x monitors |
| `status_pages` | public status pages | few |
| `status_page_monitors` | monitor selection, manual positions (`sort_order`, per section) and the `order_only` rows that carry a group member's position | tens |
| `status_page_groups` | monitor groups included in a page (membership driven) | tens |
| `api_tokens` | public API bearer tokens (hashed) | few |
| `ip_rules` | allow/deny list by scope | few |

Every table that federated clustering has to synchronise (`monitors`,
`status_pages`, `monitor_groups`, `monitor_templates`) carries three extra
columns: `uuid`, `origin_node_id` and `revision` (see
[clustering-modes.md](clustering-modes.md)). The `uuid` is the global
identity of a row - the auto-increment `id` is only meaningful inside one
database - and `origin_node_id` / `revision` are the two inputs of the
last-writer-wins merge. They are filled by the `BeforeCreate` hook of the model
(`uuid`, `revision`) and by `database.Backfill` (`origin_node_id`). The
synchronisation tables above are created by `AutoMigrate` on **every** install,
but only a node running `CLUSTER_MODE=federated` writes and reads them; in the
default `shared` mode they stay empty.

### Expiration columns and tables

`monitors` gained, next to the certificate switches, the domain counterpart:
`domain_watch`, `domain_notify`, `domain_warn_days` and the nullable
`domain_expires_at` (the manually typed date). The date is a property of the
registrable domain: the write path mirrors it to every monitor of the same domain
and clears the siblings when it is removed, so a domain is always ONE target in
the expiry worklist.

`monitor_domains` mirrors `monitor_certificates`:
`monitor_id` (PK), `domain`, `registrar`, `expires_at`, `source`
(`manual`/`rdap`/`whois`), `status` (`ok`/`not_found`/`unsupported`/`error`),
`error`, `days_left`, `checked_at`, `checked_by_node`, `notified_days` and
`last_notified_day`. The last two are the notification memory and are preserved
by every rewrite, exactly like the certificate table.

`monitors.template_uuid` is the template a monitor follows (the template's uuid,
not its local id, because the row is synchronised) and `monitor_templates.propagate`
says whether editing a template pushes its defaults to the monitors that follow it.
The synchronisation payload carries the template link and the domain switches next
to the certificate ones, so a monitor created on one node behaves the same on the
others (see `internal/models/sync_payload.go`). The web performance switch
(`monitors.lighthouse_enabled`, the strategy and the cadence are
`config.lighthouse_strategy` and `config.lighthouse_interval`) rides along the same
way.

`monitor_lighthouses` and `lighthouse_runs` keep the Google Lighthouse
measurements: the first is the **last** observation of each monitor **per run**
(the primary key is `(monitor_id, strategy)`: a monitor that measures both the
mobile and the desktop run holds two rows, the strategy column alone would not be
unique), the second is the
**history** (`id`, `monitor_id`, `ran_at`, `strategy`, `status`, `message`,
`ran_by_node` plus the four category scores and the five Core Web Vitals). Both
carry the same measurement columns on purpose: what the list shows and what the
chart plots can never disagree. Only the history grows, and only the history is
pruned (default 30 days, `settings.lighthouse_retention_days`, `0` = never). The
scores are observations, so they are **not** part of the synchronisation payload:
each node measures locally, exactly like a heartbeat or a certificate.

`monitor_lighthouses.ran_at` also **is** the schedule of the monitor: the web
performance job derives the next measurement of each monitor from it (its
`config.lighthouse_interval`, default `settings.lighthouse_interval`, anchored at
`settings.lighthouse_check_time`), so no counter, no extra column and no lock row is
needed to survive a restart or a cluster (`settings.lighthouse_last_run_day` is only
reported by the admin page).

`settings` keeps the clock preference of the UI under `time_format` (`auto`,
`12h` or `24h`); it only affects rendering, never a stored timestamp (everything in
the database is UTC). `timezone` is the IANA zone the two daily jobs schedule
their run in: the certificate/domain job and the web performance job share it (see
`internal/services/settings.go`; the per-job `expiry_check_timezone` and
`lighthouse_check_timezone` keys are still written so a node running an older
binary reads the same value, and they are the fallback of an installation that
never opened the field). It also holds the two housekeeping values edited in
Admin > Settings: `heartbeat_retention_days` (how many days of history are kept,
`0` = never, 180 days when the key is absent and `HEARTBEAT_RETENTION_DAYS` is
unset) and `uptime_window_hours` (the global uptime period: `24`, `168`, `336` or
`720`). Both are part of the federated settings whitelist, so a cluster converges
on one policy.

The same table holds the Google reCAPTCHA v3 configuration of the login form and
of the public subscription form: `recaptcha_client_id` (public site key, sent to
the browser), `recaptcha_client_secret` (server side, returned only by the admin
API) and `recaptcha_min_score` (lowest score accepted, written with two decimals
as `0.50`; absent or out of the `0.1`-`0.9` band it is read as `0.5`). The rows
are created by the first save in Admin > Settings > "Login protection" - a
key/value table needs no migration - and an empty pair means the captcha is off.
They are **not** in the federated whitelist: like the other security settings
they are per node, and the `RECAPTCHA_CLIENTID` / `RECAPTCHA_CLIENTSECRET`
environment variables they replaced are gone.

`whois_parsers` stores one rule per TLD: `tld` (unique, e.g. `br` or `com.br`),
`server` (optional registry override), `expiry_regex` (RE2 with a capture group),
`date_layouts` (`;` separated Go layouts), `not_found_pattern`, `min_interval_ms`
(per-registry rate limit override), `enabled` and `note`.

The table is **seeded with `models.DefaultWhoisParsers()` when it is empty** (the
verified registries of the TLDs without RDAP), so a fresh install can watch those
domains without configuration. The guard is "empty table", never "missing row":
an edit or a deletion is respected on every restart, and *reset parsers* in the
admin page is the explicit way back to the built-ins. The table is local to the
node (it has no synchronised entity), which is why the seed is written per node.

`status_pages.show_cert_expiry` and `status_pages.show_domain_expiry` are the
third consumer of the same observations: a public page publishes the certificate
or the domain days-left badge only when the operator turned that switch on (both
default to `false`), and `PublicPayload` strips the object of a switch that is off
from the anonymous payload (`docs/status-pages.md`). The two are separate columns
because the badges are separate facts — a page about uptime publishes the
certificate of a host long before it should publish the registration date of its
domain. The single `show_expiry` column of protocol 1-2 is left in place on an
existing database: `AutoMigrate` never drops a column, and nothing reads or writes
it any more.

`status_pages.monitor_order` and `status_page_monitors.order_only` are the two
halves of the manual order (`docs/status-pages.md` §3.3). The first is the mode
(`manual`, `alphabetical`, `type`); the second distinguishes a row that publishes
a monitor from a row that **only** carries the position of a group member, which is
how one page orders a section it inherits from a group without publishing the
monitor twice. `sort_order` is the position **inside its section** (0..N-1 for the
explicit monitors, 0..M-1 per group), never a page-wide rank: two sections are
never compared.

**Every value that comes from a remote server is clipped before the insert.**
The columns are dimensioned for the widest realistic answer and the observation
is trimmed to fit instead of being rejected: `monitor_certificates.dns_names` is
a `TEXT` (a CDN certificate lists hundreds of subject alternative names, well
past a `varchar(500)`), a heartbeat message is trimmed to 500 characters, and
the domain/registrar/error values are bounded. Without that rule a single
oversized payload fails the whole insert with `Data too long for column` and
costs the observation *and* its notification (this is exactly what happened to a
`*.google.com` certificate before `dns_names` was widened).

## 3. Complete DDL (every table, as MariaDB 11.8 reports it)

The block below is a real `SHOW CREATE TABLE` of a freshly migrated instance
(MariaDB 11.8.9, the default `utf8mb4_uca1400_ai_ci` collation), reproduced with:

    for t in $(docker exec up-mariadb mariadb -u up -psecret up -N -e 'SHOW TABLES;' | sort); do
      docker exec up-mariadb mariadb -u up -psecret up -N -e "SHOW CREATE TABLE `$t`\G" | sed 's/^Create Table: //'
    done

It is the contract the column budgets above refer to: `AutoMigrate` creates every
table on every install (including the synchronisation tables a `federated` node
uses) and adds the columns an older database is missing.

```sql
CREATE TABLE `api_tokens` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `name` varchar(150) NOT NULL,
  `prefix` varchar(24) NOT NULL,
  `token_hash` varchar(64) NOT NULL,
  `scopes` varchar(255) NOT NULL DEFAULT 'read',
  `expires_at` datetime(3) DEFAULT NULL,
  `last_used_at` datetime(3) DEFAULT NULL,
  `last_used_ip` varchar(64) DEFAULT NULL,
  `revoked_at` datetime(3) DEFAULT NULL,
  `created_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_api_tokens_prefix` (`prefix`),
  KEY `idx_api_tokens_token_hash` (`token_hash`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `cluster_settings` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `failure_strategy` varchar(32) NOT NULL DEFAULT 'ALL_NODES_FAIL',
  `node_unavailable_strategy` varchar(32) NOT NULL DEFAULT 'IGNORE',
  `notification_sender` varchar(32) NOT NULL DEFAULT 'ANY_WITH_LOCK',
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`)
) ENGINE=InnoDB AUTO_INCREMENT=2 DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `heartbeats` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `monitor_id` bigint(20) unsigned NOT NULL,
  `node_id` varchar(64) DEFAULT NULL,
  `status` bigint(20) NOT NULL,
  `latency_ms` bigint(20) DEFAULT NULL,
  `status_code` bigint(20) DEFAULT NULL,
  `message` varchar(500) DEFAULT NULL,
  `important` tinyint(1) NOT NULL DEFAULT 0,
  `created_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_hb_monitor_time` (`monitor_id`,`created_at`),
  KEY `idx_hb_monitor_node` (`monitor_id`,`node_id`,`created_at`),
  KEY `idx_hb_stats` (`monitor_id`,`created_at`,`status`,`latency_ms`),
  KEY `idx_hb_created_at` (`created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `heartbeat_rollups` (
  `monitor_id` bigint(20) unsigned NOT NULL,
  `bucket_at` datetime(3) NOT NULL,
  `up` bigint(20) NOT NULL DEFAULT 0,
  `down` bigint(20) NOT NULL DEFAULT 0,
  `pending` bigint(20) NOT NULL DEFAULT 0,
  `maintenance` bigint(20) NOT NULL DEFAULT 0,
  `total` bigint(20) NOT NULL DEFAULT 0,
  `up_latency_sum` bigint(20) NOT NULL DEFAULT 0,
  `up_latency_count` bigint(20) NOT NULL DEFAULT 0,
  `latency_min` bigint(20) NOT NULL DEFAULT 0,
  `latency_max` bigint(20) NOT NULL DEFAULT 0,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`monitor_id`,`bucket_at`),
  KEY `idx_rollup_bucket` (`bucket_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `monitor_node_states` (
  `monitor_id` bigint(20) unsigned NOT NULL,
  `node_id` varchar(64) NOT NULL,
  `status` bigint(20) NOT NULL,
  `latency_ms` bigint(20) DEFAULT NULL,
  `status_code` bigint(20) DEFAULT NULL,
  `message` varchar(500) DEFAULT NULL,
  `important` tinyint(1) NOT NULL DEFAULT 0,
  `checked_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`monitor_id`,`node_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci
```

`idx_hb_created_at` is the only index of `heartbeats` that does not start with
the monitor, and it exists for the three reads that cross every monitor: the
retention purge and its preview (`WHERE created_at < ?`), and the Admin >
Settings card (`MIN`/`MAX(created_at)`). Without it each of them walked the whole
retained history. `AutoMigrate` adds it on an existing installation with an
online `ALTER TABLE ... ADD INDEX`, which does not block the writes of a running
cluster but reads the whole table once: expect the first boot after the upgrade
to wait for it on a multi-gigabyte history.

```sql
CREATE TABLE `ip_rules` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `cidr` varchar(64) NOT NULL,
  `action` varchar(10) NOT NULL,
  `scope` varchar(20) NOT NULL DEFAULT 'all',
  `note` varchar(255) DEFAULT NULL,
  `enabled` tinyint(1) NOT NULL DEFAULT 1,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_ip_rules_action` (`action`),
  KEY `idx_ip_rules_scope` (`scope`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `monitor_certificates` (
  `monitor_id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `subject` varchar(255) DEFAULT NULL,
  `issuer` varchar(255) DEFAULT NULL,
  `serial` varchar(120) DEFAULT NULL,
  `not_before` datetime(3) DEFAULT NULL,
  `not_after` datetime(3) DEFAULT NULL,
  `dns_names` text DEFAULT NULL,
  `days_left` bigint(20) DEFAULT NULL,
  `captured_at` datetime(3) DEFAULT NULL,
  `captured_by_node` varchar(64) DEFAULT NULL,
  `notified_days` varchar(120) DEFAULT NULL,
  `last_notified_day` bigint(20) DEFAULT NULL,
  PRIMARY KEY (`monitor_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `monitor_domains` (
  `monitor_id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `domain` varchar(255) DEFAULT NULL,
  `registrar` varchar(200) DEFAULT NULL,
  `expires_at` datetime(3) DEFAULT NULL,
  `source` varchar(10) DEFAULT NULL,
  `status` varchar(16) DEFAULT NULL,
  `error` varchar(500) DEFAULT NULL,
  `days_left` bigint(20) DEFAULT NULL,
  `checked_at` datetime(3) DEFAULT NULL,
  `checked_by_node` varchar(64) DEFAULT NULL,
  `notified_days` varchar(120) DEFAULT NULL,
  `last_notified_day` bigint(20) DEFAULT NULL,
  PRIMARY KEY (`monitor_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `monitor_group_members` (
  `group_id` bigint(20) unsigned NOT NULL,
  `monitor_id` bigint(20) unsigned NOT NULL,
  `sort_order` bigint(20) NOT NULL DEFAULT 0,
  PRIMARY KEY (`group_id`,`monitor_id`),
  KEY `idx_monitor_group_members_group_id` (`group_id`),
  KEY `idx_monitor_group_members_monitor_id` (`monitor_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `monitor_groups` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `uuid` varchar(36) NOT NULL,
  `origin_node_id` varchar(64) DEFAULT NULL,
  `revision` bigint(20) NOT NULL DEFAULT 1,
  `name` varchar(150) NOT NULL,
  `description` varchar(500) DEFAULT NULL,
  `color` varchar(20) DEFAULT NULL,
  `sort_order` bigint(20) NOT NULL DEFAULT 0,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_monitor_groups_uuid` (`uuid`),
  UNIQUE KEY `idx_monitor_groups_name` (`name`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `monitor_notifications` (
  `monitor_id` bigint(20) unsigned NOT NULL,
  `notification_id` bigint(20) unsigned NOT NULL,
  `on_down` tinyint(1) NOT NULL DEFAULT 1,
  `on_up` tinyint(1) NOT NULL DEFAULT 1,
  PRIMARY KEY (`monitor_id`,`notification_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `monitors` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `uuid` varchar(36) DEFAULT NULL,
  `origin_node_id` varchar(64) DEFAULT NULL,
  `revision` bigint(20) NOT NULL DEFAULT 1,
  `name` varchar(200) NOT NULL,
  `type` varchar(20) NOT NULL,
  `active` tinyint(1) NOT NULL DEFAULT 1,
  `description` varchar(500) DEFAULT NULL,
  `interval_seconds` bigint(20) NOT NULL DEFAULT 60,
  `retries` bigint(20) NOT NULL DEFAULT 0,
  `retries_interval_seconds` bigint(20) NOT NULL DEFAULT 60,
  `timeout_seconds` bigint(20) NOT NULL DEFAULT 10,
  `resend_interval_seconds` bigint(20) NOT NULL DEFAULT 0,
  `upside_down` tinyint(1) NOT NULL DEFAULT 0,
  `run_on` varchar(20) NOT NULL DEFAULT 'all',
  `node_id` varchar(64) DEFAULT NULL,
  `run_on_nodes` varchar(500) DEFAULT NULL,
  `tags` varchar(255) DEFAULT NULL,
  `cert_watch` tinyint(1) NOT NULL DEFAULT 0,
  `cert_notify` tinyint(1) NOT NULL DEFAULT 0,
  `cert_warn_days` varchar(120) DEFAULT NULL,
  `domain_watch` tinyint(1) NOT NULL DEFAULT 0,
  `domain_notify` tinyint(1) NOT NULL DEFAULT 0,
  `domain_warn_days` varchar(120) DEFAULT NULL,
  `domain_expires_at` datetime(3) DEFAULT NULL,
  `template_uuid` varchar(36) DEFAULT NULL,
  `config` longtext CHARACTER SET utf8mb4 COLLATE utf8mb4_bin DEFAULT NULL CHECK (json_valid(`config`)),
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_monitors_uuid` (`uuid`),
  KEY `idx_monitors_type` (`type`),
  KEY `idx_monitors_template_uuid` (`template_uuid`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `monitor_states` (
  `monitor_id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `status` varchar(20) NOT NULL DEFAULT 'unknown',
  `changed_at` datetime(3) DEFAULT NULL,
  `notified` varchar(20) DEFAULT NULL,
  `notified_at` datetime(3) DEFAULT NULL,
  `last_message` varchar(500) DEFAULT NULL,
  `last_latency` bigint(20) DEFAULT NULL,
  `last_check_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`monitor_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `monitor_templates` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `uuid` varchar(36) NOT NULL,
  `origin_node_id` varchar(64) DEFAULT NULL,
  `revision` bigint(20) NOT NULL DEFAULT 1,
  `name` varchar(150) NOT NULL,
  `description` varchar(500) DEFAULT NULL,
  `type` varchar(20) NOT NULL,
  `config` longtext CHARACTER SET utf8mb4 COLLATE utf8mb4_bin DEFAULT NULL CHECK (json_valid(`config`)),
  `defaults` longtext CHARACTER SET utf8mb4 COLLATE utf8mb4_bin DEFAULT NULL CHECK (json_valid(`defaults`)),
  `link_scope` longtext CHARACTER SET utf8mb4 COLLATE utf8mb4_bin DEFAULT NULL CHECK (json_valid(`link_scope`)),
  `propagate` tinyint(1) NOT NULL DEFAULT 1,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_monitor_templates_uuid` (`uuid`),
  UNIQUE KEY `idx_monitor_templates_name` (`name`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

`monitor_templates.link_scope` is the scope of the last "link the monitors to this
template" run (`{kind: "type"|"groups"|"tags", group_uuids?, tags?}`), stored so
the link dialog reopens on the decision the operator made instead of falling back
to "every monitor of this type". The groups are **uuids**, never local ids: the row
is synchronised between the cluster nodes, where the ids of the groups differ and
the uuids do not, so the column travels verbatim inside the template payload and
the scope means the same selection on every node. A row written before the column
existed carries `NULL`, and a template that was never linked carries no scope: the
write path normalizes it to the type scope, and a peer applying a payload without
one **keeps** the scope it already had (it does not wipe it).

`monitor_templates.config` **never carries the HTTP authentication**: `auth_type`,
`basic_user`, `basic_pass` and `bearer_token` are a property of the monitor, so
`models.MonitorTemplate.Normalize` strips them from every write, the `AfterFind`
hook strips them from every read (a peer on an older release cannot hand one back
either) and `applyTemplate` keeps the credentials of the monitor it writes.
`database.BackfillTemplateAuth` removes them from the rows written before the rule
existed: it runs on every boot after the sync identity backfill, only rewrites the
rows that actually store a credential (that is what makes it idempotent) and does
not advance `revision` - every node cleans its own copy, so no change has to
travel.


CREATE TABLE `nodes` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `name` varchar(150) NOT NULL,
  `node_id` varchar(64) NOT NULL,
  `api_url` varchar(255) DEFAULT NULL,
  `private_key_hash` varchar(128) DEFAULT NULL,
  `last_heartbeat` datetime(3) DEFAULT NULL,
  `status` varchar(20) NOT NULL DEFAULT 'offline',
  `is_primary` tinyint(1) NOT NULL DEFAULT 0,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_nodes_node_id` (`node_id`)
) ENGINE=InnoDB AUTO_INCREMENT=2 DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `notification_locks` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `monitor_id` bigint(20) unsigned NOT NULL,
  `event` varchar(24) NOT NULL,
  `bucket` bigint(20) NOT NULL,
  `node_id` varchar(64) DEFAULT NULL,
  `created_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_notification_lock` (`monitor_id`,`event`,`bucket`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `notification_logs` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `notification_id` bigint(20) unsigned NOT NULL,
  `monitor_id` bigint(20) unsigned DEFAULT NULL,
  `event` varchar(24) NOT NULL,
  `success` tinyint(1) NOT NULL DEFAULT 0,
  `error` varchar(1000) DEFAULT NULL,
  `duration_ms` bigint(20) DEFAULT NULL,
  `node_id` varchar(64) DEFAULT NULL,
  `created_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_notification_logs_notification_id` (`notification_id`),
  KEY `idx_notification_logs_monitor_id` (`monitor_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `notifications` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `uuid` varchar(36) DEFAULT NULL,
  `origin_node_id` varchar(64) DEFAULT NULL,
  `revision` bigint(20) NOT NULL DEFAULT 1,
  `name` varchar(150) NOT NULL,
  `type` varchar(20) NOT NULL,
  `active` tinyint(1) NOT NULL DEFAULT 1,
  `is_default` tinyint(1) NOT NULL DEFAULT 0,
  `resend_interval_seconds` bigint(20) NOT NULL DEFAULT 0,
  `config` longtext CHARACTER SET utf8mb4 COLLATE utf8mb4_bin DEFAULT NULL CHECK (json_valid(`config`)),
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_notifications_uuid` (`uuid`),
  KEY `idx_notifications_type` (`type`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `peer_votes` (
  `monitor_uuid` varchar(36) NOT NULL,
  `node_id` varchar(64) NOT NULL,
  `status` bigint(20) NOT NULL,
  `latency_ms` bigint(20) DEFAULT NULL,
  `message` varchar(500) DEFAULT NULL,
  `important` tinyint(1) NOT NULL DEFAULT 0,
  `checked_at` datetime(3) DEFAULT NULL,
  `fetched_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`monitor_uuid`,`node_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `settings` (
  `setting_key` varchar(64) NOT NULL,
  `value` text DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`setting_key`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `status_page_groups` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `status_page_id` bigint(20) unsigned NOT NULL,
  `group_id` bigint(20) unsigned NOT NULL,
  `display_name` varchar(150) DEFAULT NULL,
  `sort_order` bigint(20) NOT NULL DEFAULT 0,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_status_page_group` (`status_page_id`,`group_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `status_page_monitors` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `status_page_id` bigint(20) unsigned NOT NULL,
  `monitor_id` bigint(20) unsigned NOT NULL,
  `display_name` varchar(200) DEFAULT NULL,
  `group_name` varchar(120) DEFAULT NULL,
  `sort_order` bigint(20) NOT NULL DEFAULT 0,
  `show_uptime` tinyint(1) NOT NULL DEFAULT 1,
  `show_chart` tinyint(1) NOT NULL DEFAULT 1,
  `order_only` tinyint(1) NOT NULL DEFAULT 0,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_status_page_monitor` (`status_page_id`,`monitor_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `status_pages` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `uuid` varchar(36) DEFAULT NULL,
  `origin_node_id` varchar(64) DEFAULT NULL,
  `revision` bigint(20) NOT NULL DEFAULT 1,
  `slug` varchar(120) NOT NULL,
  `title` varchar(200) NOT NULL,
  `description` varchar(500) DEFAULT NULL,
  `footer_text` varchar(500) DEFAULT NULL,
  `theme` varchar(20) NOT NULL DEFAULT 'system',
  `is_public` tinyint(1) NOT NULL DEFAULT 1,
  `show_uptime` tinyint(1) NOT NULL DEFAULT 1,
  `show_charts` tinyint(1) NOT NULL DEFAULT 1,
  `show_tags` tinyint(1) NOT NULL DEFAULT 0,
  `show_cert_expiry` tinyint(1) NOT NULL DEFAULT 0,
  `show_domain_expiry` tinyint(1) NOT NULL DEFAULT 0,
  `monitor_order` varchar(20) NOT NULL DEFAULT 'manual',
  `uptime_window_hours` bigint(20) NOT NULL DEFAULT 0,
  `custom_css` text DEFAULT NULL,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_status_pages_slug` (`slug`),
  UNIQUE KEY `idx_status_pages_uuid` (`uuid`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `sync_conflicts` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `entity` varchar(32) NOT NULL,
  `uuid` varchar(36) NOT NULL,
  `kept_origin` varchar(64) DEFAULT NULL,
  `kept_revision` bigint(20) DEFAULT NULL,
  `lost_origin` varchar(64) DEFAULT NULL,
  `lost_revision` bigint(20) DEFAULT NULL,
  `detected_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_sync_conflicts_uuid` (`uuid`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `sync_dead_letters` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `peer_node_id` varchar(64) NOT NULL,
  `change_id` bigint(20) NOT NULL,
  `entity` varchar(32) DEFAULT NULL,
  `uuid` varchar(36) DEFAULT NULL,
  `payload_hash` varchar(64) DEFAULT NULL,
  `attempts` bigint(20) NOT NULL DEFAULT 1,
  `skipped` tinyint(1) NOT NULL DEFAULT 0,
  `last_error` varchar(500) DEFAULT NULL,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_sync_dead_letter` (`peer_node_id`,`change_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `sync_objects` (
  `uuid` varchar(36) NOT NULL,
  `entity` varchar(32) NOT NULL,
  `local_id` bigint(20) unsigned NOT NULL,
  `origin_node_id` varchar(64) DEFAULT NULL,
  `revision` bigint(20) NOT NULL DEFAULT 1,
  `deleted_at` datetime(3) DEFAULT NULL,
  `payload` text DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`uuid`),
  KEY `idx_sync_objects_entity` (`entity`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `sync_outbox` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `entity` varchar(32) NOT NULL,
  `uuid` varchar(36) NOT NULL,
  `action` varchar(10) NOT NULL,
  `origin_node_id` varchar(64) DEFAULT NULL,
  `revision` bigint(20) NOT NULL DEFAULT 1,
  `payload` text DEFAULT NULL,
  `payload_hash` varchar(64) DEFAULT NULL,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_sync_outbox_entity` (`entity`),
  KEY `idx_sync_outbox_uuid` (`uuid`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `sync_peers` (
  `peer_node_id` varchar(64) NOT NULL,
  `peer_name` varchar(150) DEFAULT NULL,
  `peer_api_url` varchar(255) DEFAULT NULL,
  `peer_version` varchar(64) DEFAULT NULL,
  `protocol_version` bigint(20) NOT NULL DEFAULT 0,
  `status` varchar(20) NOT NULL DEFAULT 'unknown',
  `last_seen_at` datetime(3) DEFAULT NULL,
  `last_success_at` datetime(3) DEFAULT NULL,
  `online_since` datetime(3) DEFAULT NULL,
  `last_error` longtext DEFAULT NULL,
  `last_error_at` datetime(3) DEFAULT NULL,
  `last_change_id` bigint(20) NOT NULL DEFAULT 0,
  `last_manifest_at` datetime(3) DEFAULT NULL,
  `last_manifest_ok` tinyint(1) NOT NULL DEFAULT 0,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`peer_node_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `sync_pending_links` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `entity` varchar(32) NOT NULL,
  `uuid` varchar(36) NOT NULL,
  `kind` varchar(32) NOT NULL,
  `missing_uuid` varchar(36) NOT NULL,
  `attempts` bigint(20) NOT NULL DEFAULT 0,
  `last_attempt_at` datetime(3) DEFAULT NULL,
  `created_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_sync_pending_link` (`entity`,`uuid`,`kind`,`missing_uuid`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci

CREATE TABLE `whois_parsers` (
  `id` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  `tld` varchar(80) NOT NULL,
  `server` varchar(190) DEFAULT NULL,
  `expiry_regex` varchar(500) DEFAULT NULL,
  `date_layouts` varchar(255) DEFAULT NULL,
  `not_found_pattern` varchar(255) DEFAULT NULL,
  `min_interval_ms` bigint(20) NOT NULL DEFAULT 0,
  `enabled` tinyint(1) NOT NULL DEFAULT 1,
  `note` varchar(255) DEFAULT NULL,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_whois_parsers_tld` (`tld`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci
```

Notes on the generated DDL:

- `settings.setting_key` is named that way because `key` is a reserved word in
  MySQL/MariaDB and would need backticks in every query.
- `ip_rules.cidr` is pinned with an explicit column tag: the default snake_case
  conversion would produce `c_id_r`.
- `monitors.config` is a JSON column holding one flat `MonitorConfig` struct
  (`internal/models/monitor_config.go`), serialized by GORM with
  `serializer:json`.
- Every timestamp is stored in UTC (`loc=UTC` in the DSN).
- `monitors.uuid` and `status_pages.uuid` are **nullable** while
  `monitor_groups.uuid` and `monitor_templates.uuid` are `NOT NULL`. That is not
  an oversight: the first two columns were added to a table that already had
  rows, and MySQL/MariaDB reject a unique index over several empty strings. A
  NULL is not compared by a unique index, so `AutoMigrate` can add the column and
  the index in one pass, and `database.Backfill` fills the NULLs right after it
  (see [clustering-modes.md](clustering-modes.md)). The `BeforeCreate`
  hook of both models means a row created by the application is never NULL.
- `origin_node_id` and `revision` are appended at the **end** of an existing
  table by `AutoMigrate`, while a fresh install creates them right after `id`.
  The column order has no functional meaning; the DDL above is from a fresh
  install.
- A primary key is the one thing `AutoMigrate` cannot change on a table that
  already exists (it adds missing columns and indexes, never a new key over an old
  one). `monitor_lighthouses` needed exactly that when a monitor became able to
  measure **both** runs, so `database.Migrate` replaces the key with an explicit,
  idempotent `ALTER TABLE ... DROP PRIMARY KEY, ADD PRIMARY KEY (monitor_id,
  strategy)` (`internal/database/lighthouse_strategy.go`). It runs on every boot
  and matches nothing once the key is the new one. `peer_votes` needs the same
  treatment in the opposite direction
  (`internal/database/peer_vote_key.go`): it used to be keyed by a surrogate
  `id` with a `UNIQUE` index on `(monitor_uuid, node_id)`, and the pair is now the
  key.
- **A surrogate `AUTO_INCREMENT` key on a table that is UPSERTed is not free.** MySQL
  allocates the auto-increment value *before* it discovers the row is a duplicate, so
  every redundant `INSERT … ON DUPLICATE KEY UPDATE` burns an id, and with the
  clustered index on `id` the unchanged row is deleted from the middle of the B-tree
  and appended at its right edge. The federated vote loop rewrites
  `nodes × monitors` rows on every tick (3 598 rows every 7.5 s on the reference
  deployment), which burned 35.5 M ids and a whole core. Keying the table by
  `(monitor_uuid, node_id)` makes each write an in-place update; see
  [../plans/2026-12-05-federated-vote-write-amplification.md](../plans/2026-12-05-federated-vote-write-amplification.md).

### 3.1 Synchronisation tables (federated mode)

`AutoMigrate` creates these on **every** instance; only a node running
`CLUSTER_MODE=federated` writes and reads them (see
[clustering-modes.md](clustering-modes.md)).

| Table | Columns |
|---|---|
| `sync_outbox` | `id`, `entity`, `uuid`, `action` (`upsert`/`delete`), `origin_node_id` (the editor), `revision`, `payload` (JSON, null on delete), `payload_hash`, `created_at`, `updated_at` (the version timestamp the merge compares) |
| `sync_objects` | `uuid` (PK), `entity`, `local_id`, `origin_node_id`, `revision`, `deleted_at` (tombstone), `payload` (last applied wire body), `updated_at` |
| `sync_peers` | `peer_node_id` (PK), `peer_name`, `peer_api_url`, `peer_version`, `protocol_version`, `status`, `last_seen_at`, `last_success_at`, `online_since`, `last_change_id`, `last_manifest_at`, `last_manifest_ok`, `last_error`, `last_error_at`, `updated_at` |
| `sync_conflicts` | `id`, `entity`, `uuid`, `kept_origin`, `kept_revision`, `lost_origin`, `lost_revision`, `detected_at` |
| `sync_pending_links` | `entity` + `uuid` + `kind` + `missing_uuid` (unique), the reference that arrived before its target, with `attempts`, `last_attempt_at`, `created_at` |
| `sync_dead_letters` | `peer_node_id` + `change_id` (unique), `entity`, `uuid`, `payload_hash`, `attempts`, `skipped`, `last_error`, `created_at`, `updated_at` |
| `peer_votes` | `monitor_uuid` + `node_id` (composite PK), `status`, `latency_ms`, `message`, `important`, `checked_at`, `fetched_at` |

## 4. `monitors.config` (JSON) fields

| Field | Applies to | Meaning |
|---|---|---|
| `url`, `method`, `encoding`, `body`, `headers[]` | http, keyword | request definition (`headers` is a `[{key,value}]` list) |
| `auth_type`, `basic_user`, `basic_pass`, `bearer_token` | http, keyword | `none` / `basic` / `bearer` |
| `ignore_tls`, `max_redirects`, `cache_buster`, `accepted_status_codes` | http, keyword | TLS bypass, redirect limit (`0` = do not follow), random cache buster parameter, `200-299,301` ranges |
| `keyword`, `invert_keyword`, `case_sensitive` | keyword | response body match options |
| `header_rules` | http, keyword | response header assertions (`present`, `equals`, `contains`, `regex`, `url_host`); optional on http, where it allows header-only checks without a keyword |
| `host`, `port`, `send`, `expect` | tcp | connect, optional payload and expected answer |
| `hostname`, `resolver_server`, `record_type`, `expected_value`, `invert_check` | dns | A/AAAA/CNAME/MX/TXT/NS/SOA query through a chosen resolver |
| `host`, `port`, `server_name`, `ignore_tls` | ssl | TLS handshake target (SNI and unverified chain accepted as documented in `docs/monitors.md`) |
| `ip_family` | every type | address family of the probe: `auto` (default: the dialer's happy eyeballs, IPv6 preferred when the name has an AAAA record), `alternate` (IPv4/IPv6 flipped on every execution) or a hard `ipv4`/`ipv6` pin |

## 5. Queries the application runs

The dashboard avoids N+1 queries; these are the statements behind it.

**Uptime and latency windows** (`internal/services/stats.go`). The 24 h / 7 d /
30 d percentages of the public API and the window selected in Admin > Settings
are still computed in a single pass, but the heartbeats are not scanned any
more: the hourly `heartbeat_rollups` hold the reduction of every elapsed hour,
and only the two partial hours of each window - the hour the window starts in
and the hour in progress - are read from the raw table.

The rollups, at most 720 rows per monitor for 30 days, reduced by the server
before they leave it: one aggregate per period of the call, each over its own
index range (the whole hours inside the period - the partial hour it starts in is
completed by the boundary query below, so its bucket is not read twice):

```sql
SELECT monitor_id, SUM(up) AS up, SUM(total) AS total
FROM heartbeat_rollups
WHERE monitor_id IN (?) AND bucket_at >= ? AND bucket_at < ?
GROUP BY monitor_id;
```

The fixed 24 h period asks for its failure counters and latency figures in the
same pass (`SUM(down)`, `SUM(pending)`, the inputs of the average and
`MIN/MAX(latency_min/max)`), because it is the only period the payload reports
them for.

One query per period is deliberate. A single query with a conditional sum per
period (`SUM(CASE WHEN bucket_at >= ? THEN up ELSE 0 END)`) scans once, but the
server re-converts that bound for every row: on a 1 000 monitor installation with
720 000 buckets the conditional form measured **700 ms** where the same range with
plain aggregates takes **30 ms**. Two to four short index ranges are far cheaper
than one that compares a `DATETIME` parameter hundreds of thousands of times.

The boundary hours, whose ranges are disjoint by construction so a heartbeat can
never be counted twice (one range per window for the hour it starts in, plus the
hour in progress). Each range is aggregated on its own and its `GROUP BY`
reduces it to one row per monitor before anything leaves the server:

```sql
SELECT 0 AS range_index, monitor_id, SUM(...), COUNT(*), MIN(latency_ms), MAX(latency_ms)
FROM heartbeats
WHERE monitor_id IN (?) AND created_at >= ?              -- the hour in progress
GROUP BY monitor_id
UNION ALL
SELECT 1, monitor_id, ...
FROM heartbeats
WHERE monitor_id IN (?) AND created_at >= ? AND created_at < ?   -- the hour a window starts in
GROUP BY monitor_id;
```

The periods and the boundary ranges are folded in Go into one row per monitor -
sums of at most four rows of each - and the latency figures keep the shape of the
aggregate they replace: the average is the one of the `up` checks, rounded to the
four fractional digits MySQL returns for a division, and the minimum and the
maximum cover every heartbeat of the window.

**Bounds are stored precision.** Every datetime bound a window query binds is
floored to the millisecond first (`queryTime` in `internal/services/stats.go`),
because the columns are `datetime(3)`. A bound built from `time.Now()` carries
nanoseconds and reaches the server as `2026-10-01 20:36:27.303124327`: a literal
finer than the column type stops being usable as an index range, and the plan
falls back to whatever index covers the other column alone. On a 5 M heartbeat
fixture the same predicate estimates **4 873 349** rows with a nanosecond bound
and **32 499** with a millisecond one - 17 s against 0.2 s for one dashboard
load. `TestQueryTimeFloorsToStoredPrecision` pins the floor.

Why the numbers are identical: a rollup row is the exact reduction of its hour,
so adding whole hours and completing the partial ones reproduces the single
`SUM/AVG/MIN/MAX` over the raw range. The equivalence is pinned by
`internal/database/rollup_integration_test.go`, which runs both paths against a
real engine and compares them row by row.

Measured on a fixture of one monitor checked every 60 s for 30 days (MariaDB
11.8, 86 400 heartbeats, `SHOW SESSION STATUS` row counters rather than wall
time, so the numbers do not depend on the buffer pool):

| Path | Plan | Rows touched |
|---|---|---|
| Before: raw aggregate, no covering index | `type=ALL` | 86 401 clustered rows (`Handler_read_rnd_next`) |
| Raw aggregate on `idx_hb_stats` | `type=range`, `Using index` | 43 199 index entries, zero row fetch |
| Rollup read, per period (this release) | `type=range`, `key=PRIMARY` | 720 index entries, reduced to one row per monitor |
| Rollup read, before this release (720 rows per monitor to Go) | `type=range`, `key=PRIMARY` | 720 index entries, 720 rows over the wire |
| Boundary hour read | `type=range` | 119 index entries |

**Keeping the rollups true.** Every stored heartbeat folds itself into its
bucket with one `INSERT ... ON DUPLICATE KEY UPDATE` (`up = up + ?`, `total =
total + 1`, `LEAST`/`GREATEST` for the extremes). The increments are additive,
so two nodes of a shared-mode cluster updating the same bucket simply sum. The
boot reconciles the table with the heartbeats (`internal/database/rollup.go`):
the first boot after this release rebuilds the whole 30 day horizon, every later
boot recomputes only the trailing hours. Both writers are idempotent (they write
absolute values, never increments) and both are checked against the raw
aggregate by the integration test.

The full horizon pass is the one step long enough to delay every user (2.4 s for
500 000 heartbeats, measured), so `cmd/server/main.go` asks `PlanRollups` for the
range and, when the table is empty (`RollupPlan.Full`), runs `RebuildRollups` in
the background once the API serves (reported as `maintenance: "rollups"` on
`/api/boot`). It needs no lock: the range ends at the current hour and the live
writes only ever touch the current hour, so the two never meet. A normal boot
heals the last six hours synchronously, before the scheduler starts.

**Current status and last check** (`internal/services/monitor.go`): the newest
heartbeat of a monitor is *not* looked up any more: `heartbeats` is indexed on
`(monitor_id, created_at)`, so a grouped `MAX(id)` could not seek the newest row
of each group and walked the whole retained history to keep one row per monitor.
The listing reads the aggregated row the evaluator already upserts on every check
(`internal/services/cluster_notify.go`):

```sql
SELECT * FROM monitor_states WHERE monitor_id IN (?);
```

**Latest verdict per monitor and node** (cluster voting; `internal/services/node_state.go`).
The newest row of every `(monitor, node)` pair is what the voting compares with the
vote window (`max(2 x interval, 120 s)`, see `voteWindow`), and it used to be read
from the history:

```sql
-- BEFORE (the shape that timed out)
SELECT h.* FROM heartbeats h
JOIN (SELECT monitor_id, node_id, MAX(id) AS max_id
      FROM heartbeats
      WHERE monitor_id IN (?) AND created_at >= ?
      GROUP BY monitor_id, node_id) latest
  ON latest.max_id = h.id;
```

That statement is the story of the 500 on `/api/dashboard`. `heartbeats` carries two
indexes that could answer it and the optimizer picks
`idx_hb_monitor_node (monitor_id, node_id, created_at)` because it also satisfies the
`GROUP BY` — but with the node unconstrained it can only range on `monitor_id`
(`key_len: 8`), so `created_at` degrades to a filter applied while walking **every
check the installation ever stored** for those monitors. The window does not bound
the scan at all; the history does. At 180 days of retention that is hundreds of
millions of index entries, and one monitor on a 12 h interval widens the batch bound
to 24 h without changing the plan.

The answer is one row per monitor and node whatever the age of the installation, so
it now lives in its own table, replaced by every check (`HeartbeatService.Record`,
one `INSERT ... ON DUPLICATE KEY UPDATE` that never moves a row backwards):

```sql
INSERT INTO monitor_node_states
    (monitor_id, node_id, status, latency_ms, status_code, message, important, checked_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
    status     = IF(? >= monitor_node_states.checked_at, ?, monitor_node_states.status),
    ...
    checked_at = IF(? >= monitor_node_states.checked_at, ?, monitor_node_states.checked_at);

-- the read, on a primary key range: one row per monitor and node
SELECT * FROM monitor_node_states WHERE monitor_id IN (?) AND checked_at >= ?;
```

The table is **derived**: it can be rebuilt from `heartbeats` at any time, and the
boot does exactly that (`SeedNodeStates`) so a release that introduces it does not
leave a monitor on a long interval reading `pending` until its next check. The seed
is bounded by the vote window of each monitor and pinned to `idx_hb_monitor_time`,
where `created_at` *is* a range of the index (`key_len: 16`) — the same statement
without the hint walks the history, which is why the hint is there. The retention
policy never prunes it: a heartbeat that expires must not erase what the node last
saw.

**Compact heartbeat bars** (`internal/services/stats_series.go`, one row per
monitor and slot, oldest first; the window follows the global uptime period). The
slots are whole hours - one per hour of the window plus the hour in progress - so
the rollups can answer them, and the cost is bounded by monitors x slots rows
whatever the size of the history:

```sql
SELECT monitor_id,
       FLOOR(TIMESTAMPDIFF(HOUR, ?, bucket_at) / ?) AS bucket,
       SUM(down)                                    AS downs,
       SUM(pending)                                 AS pendings,
       SUM(maintenance)                             AS maintenances,
       SUM(total)                                   AS total
FROM heartbeat_rollups
WHERE bucket_at >= ? AND monitor_id IN (?)
GROUP BY monitor_id, bucket;
```

**Retention** (`settings.heartbeat_retention_days`, executed at boot and every
6 h; the `HEARTBEAT_RETENTION_DAYS` environment variable is only the fallback of
a deployment that never opened Admin > Settings):

```sql
DELETE FROM heartbeat_rollups WHERE bucket_at < ? LIMIT 5000;   -- repeated
DELETE FROM heartbeats WHERE created_at < ? LIMIT 5000;         -- repeated
```

The two statements carry the same cut-off, and the rollups are deleted first: a
rollup outliving the heartbeats it was computed from would keep reporting a
period the retention policy already dropped. Both are repeated until they return
fewer rows than the chunk size. A single `DELETE` looked simpler and was the
wrong shape: on a history that had never been pruned (the first boot after an
upgrade, or a deployment whose retention had been disabled for a while) it is
hundreds of millions of rows in one statement - minutes of undo log growth, one
very long lock, and every probe of every monitor queuing behind it.

**Deleting a monitor** (`internal/services/monitor_write.go`) follows the same
rule, in two phases. One short transaction deletes the bounded rows - the
`monitor_node_states` and `monitor_states` rows, the links, the certificate and
domain observations - and the monitor itself, so the monitor disappears from every
listing at once. The history (`heartbeats`, `heartbeat_rollups`, `lighthouse_runs`)
is deleted after the commit, in chunks, in the background:

```sql
DELETE FROM heartbeats       WHERE monitor_id = ? LIMIT 5000;   -- repeated
DELETE FROM heartbeat_rollups WHERE monitor_id = ? LIMIT 5000;  -- repeated
DELETE FROM lighthouse_runs  WHERE monitor_id = ? LIMIT 5000;   -- repeated
```

It used to be one unbounded `DELETE` inside the same transaction: on a monitor
checked every minute for 180 days that is ~260 000 rows in one statement, holding
its locks for the whole duration while every probe and every dashboard read queued
behind them. The HTTP client gave up at the driver's 30 s `readTimeout` and the
operator saw a 500 while the server kept deleting; the API now answers in
milliseconds. Nothing ties the two phases together (the schema declares no foreign
keys), and the purge is resumable: a row that survives a crash belongs to a monitor
id nobody references, and the orphan reaper collects it at the next maintenance pass
(see *Orphans of an interrupted deletion* below), without waiting for the retention
cut-off. A delete pulled from a peer (`sync_apply.go`) follows the same two
phases: the monitor row, its bounded links and the tombstone stay in the sync
transaction (with the cursor), and the heartbeat history is queued for the same
chunked background purge after the commit.

**Deleting a system** (`internal/services/system_write.go`) is the same two phases
with a heavier tail:

```sql
-- phase one, one transaction
DELETE FROM system_containers        WHERE system_id = ?;
DELETE FROM system_smart             WHERE system_id = ?;
DELETE FROM system_leases            WHERE system_id = ?;
DELETE FROM system_alerts            WHERE system_id = ?;
DELETE FROM system_notifications     WHERE system_id = ?;
DELETE FROM systems                  WHERE id = ?;
-- phase two, after the commit, in the background
DELETE FROM system_metrics           WHERE system_id = ? LIMIT 5000;  -- repeated
DELETE FROM system_container_metrics WHERE system_id = ? LIMIT 5000;  -- repeated
```

Phase one only removes rows whose count is bounded by design - one per container,
one SMART report, one lease, one rule per metric, one link per channel - because
the machine has to leave every listing, chart and alert at once. The samples are
what makes the deletion long: `system_metrics` stores one row a minute (~43 000 at
the 30-day default) and `system_container_metrics` one a minute **per container**
(~2.1M for a machine with fifty containers, see `docs/hardware-monitoring.md` §7).
They are deleted afterwards, in chunks, with no HTTP client waiting; the response
is sent as soon as phase one commits. A delete applied from a peer
(`sync_apply.go`) also keeps only the bounded rows in the transaction that
advances the sync cursor, and queues the samples for the same chunked background
purge after the commit. A single unbounded `DELETE` inside the sync transaction
blocked for minutes on one busy machine (`119k` container samples in production):
the cursor row stayed locked, every peer request and monitor write queued behind
it, and the sync retried the whole delete again and again.

**Orphans of an interrupted deletion** (`internal/services/orphan_history.go`) are
the residue neither phase can promise to finish: a background purge that is
interrupted (a restart, a panic, the 15-minute cap, a database error) leaves rows
that nothing records - and every retention purge is age based, so they would wait
for the retention cut-off (30 or 180 days) and forever when it is `0`. The
maintenance pass (boot + every 6 h) therefore ends with one anti-join per history
table:

```sql
DELETE FROM heartbeats                 WHERE monitor_id NOT IN (SELECT id FROM monitors) LIMIT 5000; -- repeated
DELETE FROM heartbeat_rollups          WHERE monitor_id NOT IN (SELECT id FROM monitors) LIMIT 5000; -- repeated
DELETE FROM lighthouse_runs            WHERE monitor_id NOT IN (SELECT id FROM monitors) LIMIT 5000; -- repeated
DELETE FROM system_metrics             WHERE system_id  NOT IN (SELECT id FROM systems)  LIMIT 5000; -- repeated
DELETE FROM system_container_metrics   WHERE system_id  NOT IN (SELECT id FROM systems)  LIMIT 5000; -- repeated
```

A single-table `DELETE` with a subquery on the parent is the only anti-join MySQL
lets us bound: a multi-table `DELETE ... LEFT JOIN parent ... WHERE parent.id IS
NULL` cannot carry a `LIMIT`, and without one it holds its locks for as long as the
table is big. Every one of those columns is the leading column of an index and the
parent column is a primary key, so it is never `NULL` - the comparison cannot go
unknown and quietly match nothing - which makes a pass over a healthy install one
index-only scan per table that deletes nothing. An **empty** parent table means
every history row is an orphan, which is exactly how the rows of a deleted entity
are collected when the retention is `0`.

**Hardware retention** (`settings.system_retention_days`, executed by the same boot
+ every 6 h pass; the live value defaults to 30 days, `0` = keep forever):

```sql
DELETE FROM system_metrics           WHERE created_at < ? LIMIT 5000;  -- repeated
DELETE FROM system_container_metrics WHERE created_at < ? LIMIT 5000;  -- repeated
```

Both cut-offs filter by date alone, across every machine, which is the one shape
the chart indexes cannot serve - `idx_system_metrics_lookup` and
`idx_container_metrics_lookup` both start with `system_id`. Each table therefore
carries a date-only index (`idx_system_metrics_created_at`,
`idx_container_metrics_created_at`), for the same reason `heartbeats` carries
`idx_hb_created_at`; `AutoMigrate` adds them on an existing installation with an
online `ALTER TABLE ... ADD INDEX`, which keeps the writes flowing but reads the
whole table once. The container snapshots (`system_containers`) and the SMART
report (`system_smart`) are never pruned: they are the latest observation, not
history.

**Web performance retention** (`settings.lighthouse_retention_days`, executed by
the same boot + every 6 h pass; `LIGHTHOUSE_RETENTION_DAYS` is the fallback and
the live value defaults to 30 days, `0` = keep forever):

```sql
DELETE FROM lighthouse_runs WHERE ran_at < ? LIMIT 5000;  -- repeated
```

The cut-off filters by date across every monitor, so it is the one shape
`idx_lighthouse_runs_monitor` (monitor_id, ran_at) cannot serve: the table carries
`idx_lighthouse_runs_ran_at` for it, and `AutoMigrate` adds it to an existing
installation with an online `ALTER TABLE ... ADD INDEX` - the writes keep flowing
while it runs, but the table is read once, so expect the first boot after the
upgrade to wait for it on a large history.

Only the run history is deleted: the current observation of a monitor
(`monitor_lighthouses`) is a state, not a history, and it is removed with the
monitor or when its switch is turned off.

The retention defaults to **180 days** (`0` disables the purge and keeps every
row). Admin > Settings shows the stored count, the age of the oldest heartbeat and
what the current policy would delete, and offers an explicit *purge now* action
(`POST /api/admin/maintenance/heartbeats/purge`).

That card reads `MIN(created_at)` and `MAX(created_at)` (an index seek on
`idx_hb_created_at`) and the number of stored rows. The count is exact while the
table holds fewer than two million rows and InnoDB's own estimate
(`information_schema.TABLES.TABLE_ROWS`) above it: `COUNT(*)` has no index that
answers it without walking the whole table, which is tens of seconds on a
180 day history at 1 000 monitors.

Choosing the window: a monitor stores one row per check **per node**, so a 60 s
interval produces ~1 440 rows/day and a cluster of two nodes doubles that.

### Sizing the server

`innodb_buffer_pool_size` is the setting that decides whether the statistics
answer from memory or from disk. MariaDB ships 128 MB, which is smaller than the
30 day history of a single monitor checked every minute (~43 200 rows, and one
row is far wider than its index entry), so a cold buffer pool turns every
dashboard load into random reads. Give the database as much as the host can
spare - a database-only machine can give two thirds of its RAM; the bundled
MariaDB of `docker/docker-compose-bundle.yml` (and of the host-network
`docker-compose-host-bundle.yml`) takes it from `DB_BUFFER_POOL_SIZE` (default
`256M`), while an external server is tuned on its own:

```sql
SET GLOBAL innodb_buffer_pool_size = 2 * 1024 * 1024 * 1024;   -- 2 GiB
-- persist it in the server configuration ([mysqld] innodb_buffer_pool_size=2G)
```

Measure it rather than guess: `SHOW VARIABLES LIKE 'innodb_buffer_pool_size';`
and `SELECT table_name, data_length, index_length FROM
information_schema.tables WHERE table_schema = DATABASE() ORDER BY
data_length DESC;`. Once the buffer pool holds `heartbeats` and
`heartbeat_rollups`, the window queries are memory reads whatever their plan.
