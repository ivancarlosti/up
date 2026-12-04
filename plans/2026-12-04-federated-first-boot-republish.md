# Publish the pre-existing configuration on the boot that makes a node federated

## Context

A node that switches to `CLUSTER_MODE=federated` keeps every row it already had,
but those rows were written by a build that had no outbox: `uuid`,
`origin_node_id` and `revision` are stamped on them by the boot backfill
(`internal/database/backfill.go`), while `sync_objects` and `sync_outbox` stay
empty, because `SyncEmitter` is only ever called from a write path — create
(`monitor.go`) and update (`monitor_write.go`) — and only when the mode is
already federated.

The two paths a peer can use to obtain a full configuration are enumerated from
`sync_objects` alone: `ServeManifest` (the per-entity checksum) and
`ServeSnapshot` (the rows). So a node with 1799 monitors and no `sync_objects`
reports **0 rows** for `monitor` in its manifest, exactly like the empty node
joining it. `reconcilePeer` compares the two checksums, finds them equal and
`continue`s: nothing is pulled, ever, and no amount of waiting or
`POST /api/cluster/sync/now` changes that, because both sides agree that there is
nothing to send.

Measured on the reference deployment (`br01` → `us01`): 1799 `monitors`,
**0** `sync_objects`; a monitor created *after* the switch replicated normally,
which is what pinned the cause to the missing initial publication rather than to
config, URLs or signatures.

`docs/clustering-modes.md` item 7 ("The empty node bootstraps itself: 0 rows
against N") is only true for rows that were published. That sentence is what this
plan corrects, in the code and in the document.

## Goal

A node publishes the configuration it already holds as part of the boot that puts
it in federated mode, so a peer's first sync carries it. Specifically:

- No manual re-save of 1799 monitors (`Admin → Monitors → add a tag → remove it`).
- All synchronised entities, not only monitors: groups, memberships, templates,
  status pages, subscribers, channels, channel links, systems and system links.
- Idempotent: the second boot publishes nothing, and a row that arrived from a
  peer is never republished.
- No schema change, no new environment variable, no protocol change.
- Reuses the existing emitters, so the payload on the wire is exactly what a save
  from the UI would have produced (same builders, same revisions, same origins).
- Reachable on demand from the Admin → Cluster page, so a republish never
  requires a restart.

## Steps

1. **`internal/services/sync_bootstrap.go`** (new) — the pass itself.
   - `PublishExistingConfiguration(ctx, db, cfg, log) (PublishReport, error)`:
     no-op unless `cfg.SyncEnabled()` or when the `sync_objects` table is missing.
   - `publishSteps(cfg)` returns the ordered steps (entities first, relations
     last), with the channel entity and its links gated by
     `cfg.SyncEntityEnabled(models.EntityNotification)`: a link to a channel the
     peer will never receive can only become a pending link it can never resolve.
   - Each step selects its work with a **left anti-join on `sync_objects`**, so
     "already published" needs no marker table:
     `monitors t LEFT JOIN sync_objects so ON so.uuid = t.uuid WHERE so.uuid IS NULL`.
     A tombstone counts as published: a deleted identity must not be resurrected
     by a boot.
   - Relations have no `uuid` of their own (the identity is a hash of the two
     ends, `models.LinkEntityUUID`), so their step selects the pairs, computes
     the identity and keeps the pairs `sync_objects` does not hold yet.
   - `publishEach` publishes one entity in transactions of at most
     `publishBatchSize` (200) emits, so 1799 monitors never become one long lock,
     and an interrupted pass simply resumes on the next boot.
   - `PublishReport` carries one counter per entity; `Total()` is what the admin
     endpoint returns and what the log line prints.
2. **`cmd/server/main.go`** — new boot step `sync_publish`, after `backfill`
   (the uuids must exist) and after `monitor_groups` (whose tombstones must be in
   place), reusing `boot.PhaseBackfilling` for the same reason as the other data
   backfills: no new locale sentence, honest progress.
3. **`internal/services/sync_bootstrap.go`** — `(*SyncService).PublishExisting`,
   the method the admin endpoint calls (a nil `Sync` means the feature is not
   wired, which the handler reports as `503`).
4. **`internal/handlers/sync.go`** — `syncPublish` (`POST /api/cluster/sync/publish`,
   session auth) returning the report; **`router_admin.go`** — the route.
5. **Tests.**
   - `internal/services/sync_bootstrap_test.go` (pure, no database): the order of
     the steps, every entity before its relations, a `shared` node with an empty
     plan, the channel opt-out, and that `PublishReport.set` has a field for every
     entity the plan can produce.
   - `internal/services/sync_bootstrap_integration_test.go` (opt-in,
     `UP_SCRATCH_DSN`, `scratchTx`): rows written with the emitter off become
     `sync_objects`/`sync_outbox` rows with a payload, every relation included,
     and the second pass publishes zero.
6. **Frontend** — `Admin → Cluster → Synchronisation` gains a "Publish existing
   configuration" action (`api.publishExisting`, `PublishReport`), with the report
   in the toast; 7 locale files.
7. **Docs** — `docs/clustering-modes.md` item 7 rewritten around the boot pass,
   plus the admin endpoint in the §11 table and in §21; `docs/api.md` §7 row.

## Risks

- **Outbox burst.** ~1.8k monitors plus their relations is a few thousand rows.
  A peer drains them at `CLUSTER_SYNC_BATCH` (500) per page, at most
  `maxPullPagesPerPeer` (20) pages per 15 s tick, and the cursor is persisted per
  batch (`sync_apply.go`), so it catches up in about a minute; the "stopped
  pulling after the page cap" warning may appear once, by design.
- **Two installs that both already hold data** now genuinely merge (union). That
  is the documented join semantics; nothing is overwritten, because a conflict
  requires the same uuid on both sides and these uuids exist on one side only.
- **Revision and `updated_at` are not touched.** The emitters re-read the row and
  publish its current revision, so a peer applies it as an ordinary revision-1
  change and no conflict is logged. Rewriting the rows (the "touch everything"
  alternative) would have made both nodes believe every row was edited.
- **Rows deleted before the switch** leave no tombstone: the peer simply never
  hears about them, which is the same outcome as today (nothing to resurrect).
- **A node returning from `shared` to `federated`** republishes the rows it
  created in between. That is intended: they were never published either.
- The pass is not a substitute for the healing pass: it publishes what this node
  holds, it does not compare with a peer. Divergence stays `reconcilePeer`'s job.
