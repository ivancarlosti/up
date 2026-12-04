# Cluster wide systems: federated read-through, chart readouts and sortable tables

## Context

The Systems page (`web/src/views/SystemsView.vue`, `SystemDetailView.vue`) was the
only part of the dashboard that told a different story depending on which node the
operator happened to open: in **federated** mode (`docs/clustering-modes.md` D5) the
samples, the container snapshot and the SMART report live on the node that holds the
agent connection, and a node that does not hold it rendered an empty table.

Two root causes, both in this feature's own code:

1. `SystemService.List`/`Latest` read this node's tables only, and the owner column
   comes from `system_leases` - a **local only** table (it is not a synchronised
   entity). On a node that does not hold the lease there is no row at all, so
   `owner_node` was empty and the existing `remoteHistory` path in
   `system_history.go` - which needs an owner to call - never fired.
2. Nothing carried the *observations* (hostname, OS, CPU model, cores, threads,
   memory, uptime, last sample, last error) or the snapshots between nodes. Only
   `GET /api/cluster/sync/systems/history` existed, and it was unreachable for the
   reason above.

Two smaller UI gaps had no cluster story and are fixed in the same change: the
hardware charts showed a percentage with no absolute numbers next to it (a 71 %
memory chart does not say whether the machine has 8 or 256 GiB), the two container
tables were unsorted and unsortable, and the Systems table could not be ordered by
owner.

## Goal

- Every node shows the same Systems page: name, status, counters, uptime, last
  sample and owner of a machine, whichever node holds its agent.
- The detail page keeps working across the cluster (owner discovery before the
  history read) and gains per-chart readouts: CPU model + cores/threads, memory
  total/used/free and root filesystem total/used/free.
- Both container tables and the Systems table are sortable, remembered per browser
  like every other table of the project (`lib/table-sort.ts`).
- Nothing is replicated that the architecture keeps local: the samples stay on the
  owner (decision D5). A federated read is a **read-through fan out with a 5 s
  cache**, not a new synchronised entity.

## Steps

1. **Models** (`internal/models/system_series.go`): `SystemObservation` (one machine
   as one node sees it: `owned`, identity, uptime, last sample/seen, last error and
   the last stored `SystemMetric`) and `SystemObservationResponse` (protocol version,
   node identity, the list).
2. **Federation service** (`internal/services/system_federation.go`, new):
   - `peerObservations` fans out over `ClusterService.peerTargets` with `errgroup`,
     merges by `uuid` and caches the result for `observationTTL` (5 s);
   - `preferObservation` (the node with the socket wins, then the freshest sample),
     `applyObservation` (observed fields only - name, host, token, fingerprint,
     enabled and uuid are configuration and are never overwritten),
     `mergeOwner` (own lease + socket, then a peer reporting `owned`, then the local
     lease, then the node with the freshest samples);
   - `ListFederated`, `LatestFederated`, `AllContainersFederated`, `SmartFederated`,
     `GetFederated` and `hydrateFederated`; `ServeObservations` for the peer side
     (never recursing);
   - `List` stays a local read, and so does `Get`: `Get` answers the agent handshake
     and must not wait for a peer. `List` gained the `listViews` helper that also
     returns the raw lease resolution, which the federated merge needs.
3. **Peer API** (`internal/handlers/systems_peer.go`, `router.go`):
   `GET /api/cluster/sync/systems/observations`, `/containers` and `/smart`, next to
   the existing `/history`. `SmartReport` gained `system_uuid`, because the numeric
   ids are per database.
4. **Read handlers**: `listSystems`, `systemsOverview`, `allContainers`, `allSmart`
   and the public API's `/api/v1/systems`, `/systems/overview`, `/systems/:id` switch
   to the federated variants.
5. **Frontend**:
   - `MetricChart.vue` gained an optional `details` prop (small readouts under the
     chart); `SystemDetailView.vue` wires the CPU/memory/disk readouts from the
     system row and the newest sample;
   - `lib/container-sort.ts` (new): keys, storage, comparators and two load/toggle
     pairs (the "all containers" table has a `system` column, the machine's own list
     does not);
   - `SortHeader.vue` gained an optional `align` (the numeric columns are right
     aligned) and the Systems/containers headers now carry the same `px-4 py-2`
     padding as the plain `<th>`s;
   - `lib/system-sort.ts` + `SystemTable.vue`: the `owner` key and a sortable Owner
     column;
   - six new `systems.detail*` keys in all seven locales (the `systems` namespace is
     still shipped in English where it has no translation, so the values match).
6. **Docs**: `docs/hardware-monitoring.md` §4 (federated reads and owner discovery),
   §6 (the three peer routes), §7 (no CPU frequency in the protocol; one round trip
   per peer) and §8 (the new tests); one line each in `docs/api.md` and
   `docs/public-api.md`.
7. **Verification**: `go build ./...`, `go vet ./...`, the whole Go suite plus
   `system_federation_test.go` and the new peer route tree test;
   `npm run typecheck && npm run check:i18n && npm run build`.


## Risks

- **Fan out cost.** A page refresh now waits for one signed request per peer (10 s
  timeout each, run concurrently). Mitigated by the 5 s cache and by treating a
  silent peer as "no data" instead of an error, but a cluster with many nodes on a
  slow link pays for it: the alternative (replicating the rows) is exactly what D5
  forbids.
- **Two nodes claiming one machine.** `mergeOwner` prefers the *local* lease when
  this node holds the socket, so a handover in flight can show the old owner for up
  to one refresh; the history path follows the resolved owner and the lease rules
  (`ClaimSystem`) remain the only arbiter.
- **Observation vs configuration.** A wrong `applyObservation` could let a peer
  overwrite the operator's row. The field list is explicit (observed only) and
  pinned by `TestApplyObservationKeepsConfiguration`.
- **Sortable headers are markup.** `SortHeader` renders the `<th>` itself, so a
  column that loses its `px-4 py-2` class silently misaligns the table; the padding
  is passed explicitly on every header of the three tables now.
- **The owner column is a display name.** Sorting by `owner_node_name` (not the id)
  keeps the order readable, but two nodes named the same would tie; the machine name
  breaks the tie, so the order stays stable.

