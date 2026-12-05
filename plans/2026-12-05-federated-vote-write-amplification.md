# Stop the vote loop from rewriting `peer_votes` on every tick

## Context

A 3-node federated cluster with 1799 monitors writes **480 statements per second**
into `br01up.peer_votes`: the whole table (3598 rows = 1799 monitors × 2 peers) is
overwritten every ~7 s, the table burns 35.5 M auto-increment ids, and the database
sits at **35–42 % of one core** with **68 queries over 500 ms per 5 minutes**.

The load is not a retry storm. It is the designed cadence:

| quantity | value | where |
| --- | --- | --- |
| monitors × peers | 1799 × 2 = **3598 rows** | `peer_votes` |
| vote tick | `CLUSTER_SYNC_SECONDS / 2` = **7.5 s** | `scheduler/maintenance.go` |
| statements/s | 3598 / 7.5 = **479.7** | matches the measured 480 |

Five separate defects turn that cadence into amplification:

1. **Surrogate auto-increment primary key.** `models.PeerVote` is keyed by `ID`
   with a unique index on `(monitor_uuid, node_id)`. InnoDB allocates an
   auto-increment value *before* it knows the row is a duplicate, so every
   redundant `INSERT … ON DUPLICATE KEY UPDATE` burns an id (~41 M/day at this
   rate). The clustered index is on `id`, so each cycle appends 3598 leaf entries
   at the right edge of the B-tree and deletes 3598 rows from the middle: 3598
   logical rows of storage churn for 3598 rows of data.
2. **One statement (one autocommit transaction) per vote row.** `storeVotes`
   loops over the payload, so a cycle is 3598 round trips instead of 8.
3. **Unbounded read on the alert path.** `ClusterService.peerVotes` is `Find(&votes)`
   with no `WHERE` at all — the whole table — and `EvaluateAll` runs it once per
   stored heartbeat, i.e. ~30×/s at 1799 monitors ÷ 60 s: ~108 000 rows/s read per
   node, for every node.
4. **`ServeVotes` reads the heartbeat history.** One correlated
   `ORDER BY h2.id DESC LIMIT 1` subquery per monitor over `heartbeats`, a shape
   this repository already documents as catastrophic in `node_state.go` — over
   `idx_hb_monitor_node (monitor_id, node_id, created_at)`, which cannot supply
   `id` order. This is the 500 ms slow-log entry.
5. **Votes are hard-tied to `CLUSTER_SYNC_SECONDS / 2`.** There is no way to say
   "configuration every 5 minutes, verdicts every 30 seconds", so an operator who
   raises the interval to cut the load also starves the vote feed.

Raising `CLUSTER_SYNC_SECONDS` alone does damp the write rate (300 → 24
upserts/s), but it is **unsafe**: `voteWindow` is `max(2 × interval, 120 s)` and
`AggregateVotes` discards anything older than it, while a stored vote's age at the
end of a cycle is `tick + interval`. The invariant is `tick + interval < window`,
which for a 60 s monitor means `SYNC < 120`. At 300 s the votes go stale for ~30 s
of every 150 s cycle; `total` shrinks to the votes that survived, and
`ALL_NODES_FAIL` returns **Down when `down == total`** — one genuinely failing node
plus two healthy-but-stale votes produces a **false DOWN and a real alert**.
Trading a load problem for a false-page problem is not a fix.

## Goal

- `peer_votes` is keyed by its natural key, so a repeated sync never allocates an
  id and never moves a row in the clustered index.
- A cycle costs a handful of statements, not one per vote.
- The read paths are bounded by the batch being evaluated and by the node, not by
  the table.
- The vote cadence is independent of the configuration cadence, and is clamped so
  it can never violate the freshness invariant — which is what makes
  `CLUSTER_SYNC_SECONDS=300` a *supported* configuration instead of a trap.
- No protocol change, no payload change, no change to the aggregation rules.
- Existing deployments migrate in place, idempotently, without losing a row.

## Steps

### Phase 0 — operative, no code (do this today, on the running cluster)

`CLUSTER_SYNC_SECONDS=60`, not 300. It is the largest value that keeps the
invariant without a rebuild (`30 + 60 < 120`), and it already takes 480 → 120
upserts/s. Disable the dead agent `ICCBrasil--iccsa03.us` (it fails its handshake
133×/5 min; `systems.enabled=false` stops `Authenticate` early) — noise, not the
cause, but it hides real ones. Baseline before/after:

```sql
SELECT AUTO_INCREMENT FROM information_schema.TABLES
 WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'peer_votes';
SHOW GLOBAL STATUS LIKE 'Com_insert';
SELECT COUNT(*) FROM peer_votes;
```

### Phase 1 — schema: the natural key

`models.PeerVote` loses `ID`; `(monitor_uuid, node_id)` becomes the primary key and
the redundant `idx_peer_votes` unique index goes away. Nothing reads `PeerVote.ID`.

A new pass `narrowPeerVotePrimaryKey` (`internal/database/peer_vote_key.go`, wired
next to `widenLighthousePrimaryKey`) migrates an existing table, because
`AutoMigrate` only ever adds what is missing and never rewrites a primary key:

1. skip when the key is already the pair (fresh installs);
2. `MODIFY id … NOT NULL` — an auto-increment column must lead a key, so it is
   defused first;
3. one `ALTER` that drops the unique index, drops the old key, adds the pair as
   the key and drops the column.

The index and the key change in the *same* statement on purpose: between them the
pair would otherwise be unkeyed, and the pull loop keeps writing. Dropping the
unique index loses nothing, because it already guarantees one row per pair.

### Phase 2 — write path: one statement per peer per cycle

`storeVotes` builds one multi-row `INSERT … ON DUPLICATE KEY UPDATE` per chunk of
500 rows (8 statements/cycle instead of 3598, still autocommit). The `VALUES()`
form with an `IF(VALUES(checked_at) >= checked_at, …)` guard per mutable column
keeps the MariaDB behaviour the rest of the codebase already relies on
(`monitorNodeStateUpsert`) and stops a concurrent pull (the loop and
`POST /api/cluster/sync/now`) from moving a row backwards. A failed chunk falls
back to per-row so one unusable verdict cannot drop a whole peer's feed.

### Phase 3 — read paths

- `peerVotes(ctx, uuids, since)` filters with
  `monitor_uuid IN (…) AND checked_at >= ?`; `EvaluateAll` passes the UUIDs of the
  batch it is about to aggregate and the `maxWindow` it already computes.
- `ServeVotes` reads `monitor_node_states` — the row that already holds the answer
  per (monitor, node) and is maintained on every check — instead of walking the
  heartbeat history. No index is added: `node_id` is a constant in that query and
  the join drives from `monitors`, so the `(monitor_id, node_id)` key is an eq_ref
  on both columns (EXPLAIN on the reference schema). An index on `node_id` alone was
  measured and rejected — it would be a write on a table every check updates.

### Phase 4 — decouple the cadences

`CLUSTER_SYNC_VOTES_SECONDS` (0 = derive), resolved by `SyncVoteInterval()` as
`CLUSTER_SYNC_SECONDS / 2` clamped to `[1 s, 60 s]`. The 60 s ceiling is the
correctness guard, not a preference: it keeps `tick + interval < window` for the
default 60 s monitor whatever the operator sets for the configuration pull. An
operator value above it is clamped and explained in the log. The same number is
printed in the boot summary so it is never a guess.

### Phase 5 — housekeeping

`pruneVotes` moves from the 7.5 s vote tick to `purgeRetention` (6 h), where every
other retention policy lives: it was a `DELETE … WHERE fetched_at < ?` full scan
with no index, every 7.5 s, to expire rows kept for 24 h.

### Phase 6 — docs, tests, verification

`docs/database.md` (the `peer_votes` row and the auto-increment note),
`docs/clustering-modes.md` (the cadence table and the invariant, with the
false-DOWN consequence), `docker/.env.example`, plus a pure-function test for the
chunk/statement builder (no database needed, matching the style of
`sync_manifest_test.go`).

Verification on the reference cluster:

```sql
SHOW INDEX FROM peer_votes;                                  -- PK = (monitor_uuid, node_id)
SELECT AUTO_INCREMENT FROM information_schema.TABLES
 WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'peer_votes';  -- no auto column any more
SHOW GLOBAL STATUS LIKE 'Com_insert';                        -- flat between samples
EXPLAIN <the ServeVotes query>;                              -- eq_ref on PRIMARY (monitor_id,node_id)
```


## Risks

- **The migration rebuilds a 3598-row table.** Seconds, and `peer_votes` is a cache
  of other nodes' verdicts (re-fetched on the next tick), so nothing is lost even if
  it is interrupted. It must run before rolling back to a build whose model still
  expects `id`, which is why the pass is idempotent and keeps the old key until the
  pair exists.
- **Multi-row upsert raises `max_allowed_packet` and deadlock surface.** 500 rows ×
  ~600 bytes is well under the 4 MB floor of every supported server; a deadlock is
  retried by the fallback path and, worst case, costs one cycle of freshness.
- **The clustered index now orders by (monitor_uuid, node_id).** Every write is an
  in-place update of a clustered row; a *new* (monitor, peer) pair still inserts.
  That is the intent: 3598 unchanged votes cost 3598 row updates, not 3598 new ids.
- **`ServeVotes` now depends on `monitor_node_states` being maintained.** It is
  written by the same code that writes `heartbeats`, so the two cannot disagree;
  the freshness filter that already exists retires a node that stopped probing after
  a `run_on` change, so no stale eligibility is published.
- **A clamped vote interval surprises an operator who set 300.** It is logged
  explicitly at boot with the reason, and the configuration pull they actually
  wanted to slow down still runs every 300 s.

## Out of scope (reviewed, deliberately not changed)

`run_on` (all = 3× probes and 3× `EvaluateAndNotify`), `failure_strategy`
(`ALL_NODES_FAIL` is the tolerant default, `ANY_NODE_FAILS` turns one dropped vote
into a page, `QUORUM` degrades), `node_unavailable_strategy` (`IGNORE` hides a silent
peer), `CLUSTER_NOTIFY_ELECTION`, `CLUSTER_LEADER_SETTLE_SECONDS`, per-monitor
`resend_interval_seconds` and heartbeat retention. They interact with the timings
above but each changes *behaviour* rather than load, and each needs an operator
decision of its own.
