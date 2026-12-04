package services

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/ivancarlosti/up/internal/models"
)

// orphanHistoryTable is a history table that grows with the age of the entity that
// owns it, described by the column that points at the owner and the table the owner
// lives in.
//
// These are the tables a two-phase delete can leave behind: the configuration is
// removed by a request (or applied from a peer) and the history is removed
// afterwards, chunk by chunk, so an interruption - a restart, a panic, a timeout -
// leaves rows whose owner is gone.
type orphanHistoryTable struct {
	model  any
	column string
	parent string
}

// monitorOrphanHistory are the history tables of a monitor. A row they hold for a
// monitor id that `monitors` no longer has is unreachable: the dashboard, the
// charts, the rollups and the uptime maths all start from the monitor row.
var monitorOrphanHistory = []orphanHistoryTable{
	{&models.Heartbeat{}, "monitor_id", "monitors"},
	{&models.HeartbeatRollup{}, "monitor_id", "monitors"},
	{&models.LighthouseRun{}, "monitor_id", "monitors"},
}

// systemOrphanHistory are the history tables of a machine, the two that make a
// deletion slow: one sample per minute, and one per container per minute.
var systemOrphanHistory = []orphanHistoryTable{
	{&models.SystemMetric{}, "system_id", "systems"},
	{&models.SystemContainerMetric{}, "system_id", "systems"},
}

// ReapOrphanHistory removes the monitor history whose monitor no longer exists and
// reports how many rows it deleted.
//
// The maintenance loop calls it at boot and every six hours (see purgeRetention).
// The age based purge (Purge) only drops the rows older than the retention, so the
// rows an interrupted deletion left behind would wait for the retention period -
// forever when the retention is 0 (keep everything).
func (s *StatsService) ReapOrphanHistory(ctx context.Context) (int64, error) {
	return reapOrphanHistory(ctx, s.db, monitorOrphanHistory)
}

// ReapOrphanHistory removes the machine history whose machine no longer exists.
//
// It is the safety net of the two-phase deletion of SystemService.Delete: a purge
// that was interrupted (a restart, a timeout, a database error) leaves nothing that
// records "this id still has samples", so nothing would collect them once they are
// too recent for the retention purge.
func (s *SystemService) ReapOrphanHistory(ctx context.Context) (int64, error) {
	deleted, err := reapOrphanHistory(ctx, s.db, systemOrphanHistory)
	if err != nil {
		return deleted, fmt.Errorf("reaping the history of deleted systems: %w", err)
	}
	return deleted, nil
}

// reapOrphanHistory deletes, chunk by chunk, the rows of the given tables whose
// owner no longer exists, and returns how many it deleted.
//
// The shape is a single table DELETE with an anti-join subquery, because that is
// the shape MySQL lets us bound: a multi table DELETE (LEFT JOIN parent ... WHERE
// parent.id IS NULL, which is what reapOrphanNodeStates uses at boot) cannot carry
// a LIMIT, so it holds its locks for as long as the table is big.
//
// `NOT IN` is safe here because the column it compares is the primary key of the
// parent, so it is never NULL: a NULL would make the comparison unknown for every
// row and the statement would delete nothing. The owner column is also the leading
// column of an index on every one of these tables, so a pass that finds no orphan
// is an index-only scan per table. An empty parent table means every history row is
// an orphan, which is the right answer - it is how the history of a deleted entity
// is collected when the retention is 0 (keep everything).
func reapOrphanHistory(ctx context.Context, db *gorm.DB, tables []orphanHistoryTable) (int64, error) {
	var deleted int64
	for _, table := range tables {
		condition := fmt.Sprintf("%s NOT IN (SELECT id FROM %s)", table.column, table.parent)
		count, err := deleteInChunks(ctx, db, table.model, purgeChunk, condition)
		deleted += count
		if err != nil {
			return deleted, fmt.Errorf("reaping the orphans of %T: %w", table.model, err)
		}
	}
	return deleted, nil
}
