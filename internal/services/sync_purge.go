package services

import "context"

// syncPurgeKey carries the history purges queued by a sync apply transaction.
//
// A delete applied from a peer cannot remove the samples inside the transaction:
// one machine can have hundreds of thousands of container samples, and a single
// DELETE over them holds locks for minutes while the sync cursor row (which every
// peer request writes) waits behind it. The configuration and the tombstone stay
// in the transaction, so the change is atomic with the cursor; the history is
// deleted after the commit by a background chunked purge, exactly like the local
// delete path (see SystemService.Delete and MonitorService.Delete).
type syncPurgeKey struct{}

type syncPurgeQueue struct {
	systems  []uint
	monitors []uint
}

// withSyncPurgeQueue attaches a fresh purge queue to the apply context.
func withSyncPurgeQueue(ctx context.Context) (context.Context, *syncPurgeQueue) {
	queue := &syncPurgeQueue{}
	return context.WithValue(ctx, syncPurgeKey{}, queue), queue
}

// queueSystemHistoryPurge records a system whose history must be purged once the
// transaction commits. It is a no-op outside a sync apply context.
func queueSystemHistoryPurge(ctx context.Context, id uint) {
	if queue, ok := ctx.Value(syncPurgeKey{}).(*syncPurgeQueue); ok && queue != nil && id != 0 {
		queue.systems = append(queue.systems, id)
	}
}

// queueMonitorHistoryPurge records a monitor whose history must be purged once
// the transaction commits.
func queueMonitorHistoryPurge(ctx context.Context, id uint) {
	if queue, ok := ctx.Value(syncPurgeKey{}).(*syncPurgeQueue); ok && queue != nil && id != 0 {
		queue.monitors = append(queue.monitors, id)
	}
}

// runDeferredPurges starts the background history deletion of the entities an
// applied transaction removed. It must only be called after the transaction
// committed: a rolled-back transaction leaves the entities alive, so their
// history must stay untouched.
func (s *SyncService) runDeferredPurges(ctx context.Context, queue *syncPurgeQueue) {
	if queue == nil {
		return
	}
	for _, id := range queue.systems {
		go purgeSystemHistoryRows(ctx, s.db, s.log, id)
	}
	for _, id := range queue.monitors {
		go purgeMonitorHistoryRows(ctx, s.db, s.log, id)
	}
}
