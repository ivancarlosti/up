package services

import (
	"context"
	"testing"
)

func TestSyncPurgeQueueCollectsOnlyInsideApplyContext(t *testing.T) {
	// Outside a sync apply context queueing is a harmless no-op (a peer apply
	// cannot queue a purge on an unscoped context).
	queueSystemHistoryPurge(context.Background(), 17)
	queueMonitorHistoryPurge(context.Background(), 42)

	ctx, queue := withSyncPurgeQueue(context.Background())
	queueSystemHistoryPurge(ctx, 17)
	queueMonitorHistoryPurge(ctx, 42)
	queueMonitorHistoryPurge(ctx, 0)
	if len(queue.systems) != 1 || queue.systems[0] != 17 {
		t.Fatalf("systems queue = %v, want [17]", queue.systems)
	}
	if len(queue.monitors) != 1 || queue.monitors[0] != 42 {
		t.Fatalf("monitors queue = %v, want [42]", queue.monitors)
	}
}
