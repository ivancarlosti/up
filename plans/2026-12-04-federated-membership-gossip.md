# Federated membership gossip (learn nodes from a peer's ping)

## Context

In a three node federated cluster the node added **second** never learns the node
added **third**: `us01` joined `br01` when the cluster had two members, and
`br02` joined afterwards. `br01` and `br02` see all three nodes; `us01` sees two.

The cause is the membership model, not a configuration mistake:

- `nodes` is **not** a synchronised entity (`models.SyncedEntities`,
  `internal/models/sync_payload.go`), and `docs/clustering-modes.md` §22.18 says a
  peer is registered **by joining**, not by configuration;
- the registry is mirrored **once**, inside the outbound join
  (`ClusterService.Join`, `internal/services/cluster_join.go`), from the status
  payload the primary answers with;
- `RegisterNode` (`internal/services/cluster_register.go`) stores the joiner in the
  **primary's own** registry and never tells the other nodes;
- an inbound signed request from a node this node does not know updates **zero
  rows**: `notePeerSeen` (`internal/services/cluster_peers.go`) is an `UPDATE`, it
  never inserts;
- `peerTargets` (`internal/services/cluster_peers.go`) is the single fan-out list
  behind the ping loop, `PullPeers`, the vote aggregation, the systems federation
  and `GET /api/cluster/sync/status`, and it reads the local `nodes` table.

Consequences on `us01` — all silent, none of them visible in a peer table:

1. it never pulls `br02`'s configuration (monitors, groups, pages, channels,
   templates) and `sync/status` does not even list `br02`;
2. `CLUSTER_SYNC_PUSH` cannot compensate: `POST /api/cluster/sync/now` from `br02`
   is rejected as an unknown peer (`SyncService.RequestPull`);
3. the vote denominator is `2` instead of `3` (`ANY_NODE_FAILS`,
   `ALL_NODES_FAIL`, `QUORUM`), so the reported status depends on **which**
   dashboard you look at;
4. hardware (Beszel) reads from `br02` never reach `us01`;
5. with `NOTIFY_ELECTION=hash` the candidate ring differs per node, which risks a
   duplicated or an ownerless alert.

The only workaround today is to re-run the join on `us01` (it re-mirrors the
primary's *current* registry), and to remember to do it on **every existing node**
each time a node is added. That is not a cluster, it is a checklist.

## Goal

A node added to a federated cluster becomes visible to **every** other node
without a manual re-join, on the traffic the cluster already sends, with no new
endpoint and no protocol break:

- the ping response carries the peer's own registry (additive JSON field);
- the receiver **inserts** the members it does not know yet — never updates a
  member it already has, so a peer cannot re-point another node's URL;
- a node an operator removed locally stays removed (a removal has to be durable,
  or the next ping undoes it).

Out of scope (documented as a known limitation): the *inbound-only* node, i.e. a
node that can only receive signed requests and never pings. It is already blind to
the members it never joined through, and closing that needs the caller's `api_url`
inside the signature input — a protocol version bump, deliberately not smuggled
into this change.

## Steps

1. `internal/models/sync.go`: add `SyncForgottenNode` (local, never synchronised)
   as the tombstone of a local removal; `internal/database/database.go`: add it to
   `MigrationModels()`.
2. `internal/services/cluster_peers.go`:
   - `RegistryNode` + `PingResponse.Nodes` (additive, `omitempty`, no
     `ProtocolVersion` bump — same rule as the additive entities of §22);
   - `ClusterService.RegistryView`: the membership this node publishes;
   - `registryToLearn` (pure, unit-tested): self excluded, unknown only, URL
     validated by `clusterPrimaryURL` (the join guard), de-duplicated, capped;
   - `learnPeers`: `INSERT … ON CONFLICT DO NOTHING` for `nodes` **and**
     `sync_peers` (never overwrite), `cluster.nodes` event, one log line;
   - `recordPeerSuccess` calls it **only** when the peer is `online` (a protocol or
     mode mismatch must not teach anything).
3. `internal/handlers/sync.go`: fill `Nodes` in the ping answer.
4. `RemoveNode` writes a `sync_forgotten_nodes` row; `RegisterNode` and `Join`
   clear it for a node that comes back through the operator-driven handshake.
5. Tests: pure `registryToLearn` table (`cluster_registry_test.go`) — self,
   unknown, already known, forgotten, invalid URL, duplicate, cap.
6. Docs: `docs/clustering-modes.md` §9 (registry gossip), §19 (D12 removal
   tombstone), §21 (the peer table now fills by itself), §22.20 (deviation);
   `docs/development.md` §11 (the "one node sees fewer nodes" symptom and its fix).

## Risks

- **Registry poisoning.** Only an authenticated peer can teach anything, the URL
  goes through the same validator as the join, inserts never overwrite, and the
  learned node is only trusted after it answers a signed ping itself (a peer
  without the cluster key cannot produce that answer). Residual: an impostor
  injected over a plain-HTTP peer sits in the registry in `error` state — the same
  trust level the peer itself already has.
- **Removal undone by the next ping.** Mitigated by the tombstone of step 1/4; a
  node that comes back has to join again, which is the existing rule.
- **Payload growth.** One small object per node (tens at most), inside the 1 MiB
  `peerMaxResponseBytes` cap; `peerMaxRegistryNodes` bounds the work per ping.
- **Older peers.** They ignore the field (additive) and simply keep the old
  behaviour with this node until they are upgraded; the version is not bumped.
