# Bounded system delete (and the orphan history reaper)

## Context

Deleting a machine from `/systems` takes minutes. `SystemService.Delete`
(`internal/services/system_write.go`) removes seven per-system tables **inside one
transaction** before answering:

| table | growth |
|---|---|
| `system_metrics` | 1 sample/min/machine -> 1 440 rows/day -> ~43 000 at the 30-day default retention |
| `system_container_metrics` | 1 sample/min/**container** -> ~72 000 rows/day for fifty containers -> ~2.1 M at 30 days (`docs/hardware-monitoring.md` §7) |
| `system_containers`, `system_smart`, `system_leases`, `system_alerts`, `system_notifications` | bounded by design (one per container / report / lease / rule / channel) |

One unbounded `DELETE` over two million rows inside a single transaction holds its
row locks and grows the undo log for minutes. Every `/api/systems*` read and every
agent sample insert queues behind those locks, and the HTTP client gives up long
before the statement ends - so the operator sees an error while the server keeps
deleting. This is the failure already documented and fixed for monitors
(`docs/database.md` §5, *Deleting a monitor*; `internal/services/monitor_write.go`):
bounded rows plus the entity row in a short transaction, history deleted afterwards
in chunks by a goroutine, and the peer-applied delete kept inside the sync
transaction because the cursor must advance atomically.

Monitoring therefore does **not** share the problem any more; it shares only the
residual gap described below, which this plan also closes for it.

The gap: a chunked background purge can be interrupted (process restart, panic,
timeout, database error) and nothing records "entity N still has rows to delete".
The only follow-up today is the age-based retention (`SystemService.PurgeHistory`,
`StatsService.Purge`), so the rows that survive are collected only once they cross
the retention cut-off - up to thirty days later, or never when the retention is
`0`. The rows are invisible (the entity row is gone, so every read is a 404) but
they occupy disk and the retention job's time.

## Goal

- `DELETE /api/systems/:id` answers in milliseconds; the machine disappears from
  every listing, every chart, the alerts and the containers page at once.
- The history is deleted afterwards in bounded chunks, resumably, without ever
  holding a long lock.
- An interrupted purge is healed by the maintenance loop instead of waiting for the
  age-based retention - for systems **and** for monitors.
- No schema change, no new state column, no new scheduler job, no new wiring.

## Steps

1. **`internal/services/system_write.go`** - split the delete in two phases,
   mirroring `MonitorService.Delete`:
   - `systemLinkModels` (bounded: containers, SMART, lease, alert rules, channel
     links) removed by `deleteSystemRow(tx, id)` in the short transaction, together
     with the `systems` row and the existing sync tombstones;
   - `systemHistoryModels` (`system_metrics`, `system_container_metrics`) removed
     afterwards by `purgeSystemHistory`, a goroutine that deletes chunks of
     `systemHistoryChunk = 5000` rows under `systemHistoryPurgeTimeout = 15m` with
     `context.WithoutCancel` (the browser may close; the purge must not die with it);
   - `deleteSystemCascade` keeps the old "everything in this transaction"
     behaviour for the one caller that cannot split the work: `applySystem`.
2. **`internal/services/sync_apply_entities.go`** - `applySystem` uses
   `deleteSystemCascade` instead of its inline loop; behaviour unchanged (the sync
   cursor advances atomically with the deletion).
3. **`internal/services/orphan_history.go`** (new) - `reapOrphanHistory` deletes,
   in `purgeChunk` chunks, the history whose owner no longer exists:
   `heartbeats`, `heartbeat_rollups`, `lighthouse_runs` (parent `monitors`) and
   `system_metrics`, `system_container_metrics` (parent `systems`), via
   `WHERE <owner> NOT IN (SELECT id FROM <parent>)`. Exposed as
   `StatsService.ReapOrphanHistory` and `SystemService.ReapOrphanHistory`.
4. **`internal/scheduler/maintenance.go`** - `purgeRetention` (boot + every six
   hours) calls both reapers after the age-based purges and logs the result.
5. **Tests** (opt-in, `UP_SCRATCH_DSN`, style of `node_state_integration_test.go`):
   - `internal/services/system_delete_integration_test.go`: `deleteSystemRow`
     removes only the bounded rows of the named machine; `purgeSystemHistory`
     removes more than one chunk of samples and leaves another machine untouched.
   - `internal/services/orphan_history_integration_test.go`: orphan history of
     deleted monitors and machines is reaped, live history is not.
6. **Docs** - `docs/database.md` §5 (*Deleting a system*, *Orphans of an
   interrupted deletion*), `docs/hardware-monitoring.md` (the `DELETE` row of the
   API table and a line in the limitations).
7. **Verify** - `go build ./...`, `go vet ./...`, `go test ./internal/...`,
   `gofmt -l .` (through the local `golang:1.27.3` image, the host has no Go), the
   opt-in tests against a scratch MariaDB, then the GitHub security checks.

## Why `NOT IN (SELECT id ...)` is the right shape for the reaper

- MySQL forbids `LIMIT` on a multi-table `DELETE`, so a `LEFT JOIN ... IS NULL`
  cannot be chunked; a single-table delete with a subquery on the *other* table can.
- The owner id is a primary key, so it is never `NULL` - the classic
  `NOT IN` + `NULL` trap cannot fire, and no `COALESCE` is needed.
- Every owner column is the leading column of an existing index, so the anti-join
  is an index-only scan; with no orphans it is one statement per table returning
  zero rows.
- An empty parent table means "every history row is an orphan", which is the
  correct answer and finally collects the history of a deleted entity when the
  retention is `0`.

## Risks

- **Residual rows after an interruption** - until the next maintenance pass
  (six hours at most), and they are unreachable through the API: no listing, no
  chart, no alert resolves the id, and InnoDB never reuses a local id, so a newly
  created machine cannot inherit them.
- **In-flight write** - a probe or agent poll that was already running can store a
  row after the commit; it is orphaned and reaped at the next pass (this race
  predates the change).
- **Reaper cost** - an index scan per history table per pass. Bounded and cheap in
  the healthy case (zero rows), a few seconds on a very large installation, once
  every six hours, inside the maintenance loop that already blocks on the chunked
  retention deletes.
- **Test pitfall** - the purge runs on `s.db`, so the integration test must build
  the service over the scratch transaction to see the seeded rows.
- **Out of scope** - peer-applied deletes stay in one transaction by design.
- **Two more indexes on the history tables** - the date-only index every retention
  purge needs is one more B-tree to maintain on insert. It is the price of a bounded
  delete: the alternative is one statement over the whole history every six hours.

## Follow-up (same work, second commit)

The unbounded purge the first commit left behind is closed here, because it carries
exactly the failure mode of the delete it replaced: `SystemService.PurgeHistory` and
`LighthouseService.PurgeBefore` each issued one `DELETE` over the whole table.

- `system_metrics`, `system_container_metrics` and `lighthouse_runs` gain a date-only
  index (`idx_system_metrics_created_at`, `idx_container_metrics_created_at`,
  `idx_lighthouse_runs_ran_at`) - the reason `heartbeats` already carries
  `idx_hb_created_at`: the existing indexes lead with the owner id, and a cut-off
  that filters by date alone cannot use them.
- Both purges go through `deleteInChunks(..., purgeChunk, ...)`, so the first pass
  over a history that was never pruned is a series of short statements instead of
  one long lock, and an interrupted pass resumes where the next one finds the rows.
- `TestRetentionPurgeLive` (opt-in, `UP_SCRATCH_DSN`) seeds more than one chunk in
  each of the three tables and asserts the exact number deleted, that everything
  inside the window survives and that a second pass deletes nothing.
- `AutoMigrate` adds the indexes on an existing installation with an online
  `ALTER TABLE ... ADD INDEX`; `docs/database.md` §5 and
  `docs/hardware-monitoring.md` §3 say so.

## Verification

```bash
docker run --rm -v "$PWD":/app -v /home/ivan/go/pkg/mod:/go/pkg/mod -w /app \
  -e GOPATH=/go golang:1.27.3 go build ./...
docker run --rm -v "$PWD":/app -v /home/ivan/go/pkg/mod:/go/pkg/mod -w /app \
  -e GOPATH=/go golang:1.27.3 go vet ./...
docker run --rm -v "$PWD":/app -v /home/ivan/go/pkg/mod:/go/pkg/mod -w /app \
  -e GOPATH=/go golang:1.27.3 go test ./internal/...
docker run --rm -v "$PWD":/app -v /home/ivan/go/pkg/mod:/go/pkg/mod -w /app \
  -e GOPATH=/go golang:1.27.3 gofmt -l .
```
