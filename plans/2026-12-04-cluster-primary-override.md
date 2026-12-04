# Cluster - move the primary role from the UI

## Context

`nodes` is the cluster registry and it lives in the shared database. `NODE_ID` is the
node **identity**: the display name can change for free, the identity cannot.

`database.ClaimSelf` gives `is_primary = true` **only when the table has no primary at
all** (`internal/database/noderow.go`, the `primaries == 0` branch). An installation
that ran without clustering already has one row (primary). Changing `NODE_ID` when
clustering is turned on therefore inserts a *second* row, as secondary:

```
node_id      name            is_primary  status
up-node-1    Primary Node    true        offline   <- the ghost, still the primary
br01         br01            false       online    <- this node, shown as Secondary
```

Nothing ever promotes an existing row: `Leave()` promotes only when the row being
removed was the primary, and `Sweep()` only flips `status` to offline. The UI offers no
per-node action (the "Leave cluster" button always posts an empty body = "leave
myself"). The reported symptom is exactly this table, and the consequences are not
cosmetic:

- `ClusterService.IsPrimary` returns false, so the page and the header say Secondary;
- monitors with `run_on=primary` run on no node (`scheduler.go` / `workers.go` filter by
  `IsPrimary`), so they never probe and stay `pending`;
- with `notification_sender=PRIMARY_ONLY` `claimEvent` returns false everywhere, so no
  alert is sent at all.

## Goal

Let the operator repair the cluster from Admin > Cluster, without SQL and without
knowing the ghost's `node_id`:

1. `POST /api/cluster/primary` moves the role to any node (default: this node), in one
   locked transaction shared with `ClaimSelf`.
2. Per-row actions in *Registered nodes*: **Make primary** and **Remove node**
   (the latter reuses the existing leave endpoint, which already auto-promotes).
3. A warning banner when the primary is offline while this node is online, with a
   one-click promotion.
4. Federated mode refuses the call: there the leader is derived, not stored.
5. Documentation: renaming `NODE_ID` creates a new node, and how to move the role.

## Steps

1. `internal/database/noderow.go`: pure `primaryPlan(nodes, targetID)` (who holds the
   role, who to demote, whether anything changes) plus `SetPrimary(ctx, db, nodeID,
   log)` inside a transaction that reuses `lockPrimaryClaim`.
2. `internal/services/cluster_primary.go`: `ClusterService.SetPrimary(ctx, nodeID)`
   with the guards (cluster disabled, federated, unknown node) and `publish`.
3. `internal/handlers/cluster.go` + `router_admin.go`: `clusterSetPrimary` on
   `POST /api/cluster/primary` (session + dashboard IP filter, same group as leave).
4. `internal/i18n/errors.go`: `ERR_CLUSTER_PRIMARY_DERIVED`, added to `AllCodes`.
5. Frontend: `setClusterPrimary` in `api-admin.ts`, `mode` on the `ClusterStatus` type,
   the row actions and the warning banner in `AdminClusterView.vue`, `ConfirmDialog`
   for the removal, new keys in all 7 locales.
6. Docs: `docs/clustering.md` (new subsection + troubleshooting row), `docs/api.md`.
7. Tests: `primaryPlan` table test (`internal/database/noderow_test.go`), refusal tests
   without a database (`internal/services/cluster_primary_test.go`), plus an opt-in
   integration test on `UP_SCRATCH_DSN` for the transaction.

## Risks

- **Two primaries.** The promotion runs inside `lockPrimaryClaim`, the same mutex as
  `ClaimSelf`, and demotes before promoting, so a concurrent boot cannot produce two
  rows with the flag. `reconcilePrimaries` still heals a pre-existing inconsistency.
- **Removing a live node** is allowed on purpose: it re-registers on its next boot (as a
  secondary). The confirm dialog says so.
- **Federated mode** must refuse: writing `is_primary` there is ignored by `IsPrimary`,
  so a silent no-op would be worse than an error.
- **No automatic failover** in this iteration. The banner and the button keep the
  operator in control of `run_on=primary` probes and `PRIMARY_ONLY` delivery; an
  automatic promotion can be a follow-up behind its own flag.
