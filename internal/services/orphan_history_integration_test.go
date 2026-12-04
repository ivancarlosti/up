// This file holds an OPT-IN integration check of the orphan history reaper
// (internal/services/orphan_history.go): the history of a monitor or a machine that
// no longer exists is collected by the maintenance loop, chunk by chunk, while the
// history of an entity that does exist is untouched.
//
// It is the safety net of the two-phase deletion: a purge interrupted between the
// configuration and the history leaves rows nothing else would collect (the retention
// purges are age based, so they would wait for the retention period - forever when it
// is 0). See docs/database.md §5.
//
// It is skipped unless UP_SCRATCH_DSN points at a MariaDB/MySQL database. Every row
// it writes lives inside a transaction that is rolled back at the end. The usual way
// to run it:
//
//	docker run --rm -d --name up-orphans -p 127.0.0.1:3311:3306 \
//	  -e MARIADB_ROOT_PASSWORD=verify -e MARIADB_DATABASE=up \
//	  -e MARIADB_USER=up -e MARIADB_PASSWORD=verify mariadb:11
//	UP_SCRATCH_DSN='up:verify@tcp(127.0.0.1:3311)/up?charset=utf8mb4&parseTime=true&loc=UTC' \
//	  go test ./internal/services/ -run TestOrphanHistoryLive -v
//	docker rm -f up-orphans
//
// Why it needs a real engine: the reaper is one SQL statement per table - a single
// table `DELETE ... NOT IN (SELECT id ...) LIMIT n`, the only anti-join shape MySQL
// lets us bound. A unit test could only restate the string; the engine is what proves
// that it is accepted and that it selects the right rows.
package services

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ivancarlosti/up/internal/config"
	"github.com/ivancarlosti/up/internal/models"
)

// TestOrphanHistoryLive pins the reaper of both families of history.
func TestOrphanHistoryLive(t *testing.T) {
	tx := scratchTx(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	// The tables the reaper walks, taken from the very lists it uses.
	toMigrate := []any{&models.Monitor{}, &models.System{}}
	for _, table := range monitorOrphanHistory {
		toMigrate = append(toMigrate, table.model)
	}
	for _, table := range systemOrphanHistory {
		toMigrate = append(toMigrate, table.model)
	}
	if err := tx.AutoMigrate(toMigrate...); err != nil {
		t.Fatalf("migrating the tables the check needs: %v", err)
	}

	// An id no monitor and no machine has: its history is what an interrupted
	// deletion leaves behind.
	orphanID := uint(999999)
	if left := countRows(t, tx, &models.Monitor{}, "id = ?", orphanID); left != 0 {
		t.Fatalf("the scratch database already has a monitor %d: run the check on an empty one", orphanID)
	}
	if left := countRows(t, tx, &models.System{}, "id = ?", orphanID); left != 0 {
		t.Fatalf("the scratch database already has a system %d: run the check on an empty one", orphanID)
	}

	suffix := time.Now().UTC().Format("20060102150405.000000")
	monitor := &models.Monitor{Name: "zz-orphan-" + suffix, Type: models.MonitorTypeHTTP, IntervalSeconds: 60, Active: true}
	if err := tx.Create(monitor).Error; err != nil {
		t.Fatalf("creating the monitor: %v", err)
	}
	system := &models.System{Name: "zz-orphan-" + suffix, UUID: uuid.NewString()}
	if err := tx.Create(system).Error; err != nil {
		t.Fatalf("creating the system: %v", err)
	}

	now := time.Now().UTC()
	// The history of the entities that do exist: one row per table of the reaper.
	live := []any{
		&models.Heartbeat{MonitorID: monitor.ID, NodeID: "node-a", Status: models.StatusUp, LatencyMS: 10, CreatedAt: now},
		&models.HeartbeatRollup{MonitorID: monitor.ID, BucketAt: now, Up: 1, Total: 1},
		&models.LighthouseRun{MonitorID: monitor.ID, RanAt: now},
		&models.SystemMetric{SystemID: system.ID, CreatedAt: now},
		&models.SystemContainerMetric{SystemID: system.ID, Name: "web", CreatedAt: now},
	}
	for _, row := range live {
		if err := tx.Create(row).Error; err != nil {
			t.Fatalf("storing a %T: %v", row, err)
		}
	}
	// The history of an entity that is gone: more heartbeats than one chunk, so the
	// reaper has to loop, plus one row in every other table it walks.
	orphans := make([]models.Heartbeat, 0, purgeChunk+10)
	for i := 0; i < purgeChunk+10; i++ {
		orphans = append(orphans, models.Heartbeat{
			MonitorID: orphanID, NodeID: "node-a", Status: models.StatusUp,
			LatencyMS: int64(i % 100), CreatedAt: now.Add(-time.Duration(i) * time.Minute),
		})
	}
	if err := tx.CreateInBatches(orphans, 1000).Error; err != nil {
		t.Fatalf("storing %d orphan heartbeats: %v", len(orphans), err)
	}
	orphanRows := []any{
		&models.HeartbeatRollup{MonitorID: orphanID, BucketAt: now, Up: 1, Total: 1},
		&models.LighthouseRun{MonitorID: orphanID, RanAt: now},
		&models.SystemMetric{SystemID: orphanID, CreatedAt: now},
		&models.SystemContainerMetric{SystemID: orphanID, Name: "web", CreatedAt: now},
	}
	for _, row := range orphanRows {
		if err := tx.Create(row).Error; err != nil {
			t.Fatalf("storing an orphan %T: %v", row, err)
		}
	}

	stats := NewStatsService(tx)
	deleted, err := stats.ReapOrphanHistory(ctx)
	if err != nil {
		t.Fatalf("reaping the monitor history: %v", err)
	}
	// The chunked heartbeats, the rollup and the lighthouse run.
	if want := int64(purgeChunk + 10 + 2); deleted != want {
		t.Fatalf("the reaper deleted %d monitor rows, want %d", deleted, want)
	}

	systems := NewSystemService(tx, &config.Config{}, log)
	deleted, err = systems.ReapOrphanHistory(ctx)
	if err != nil {
		t.Fatalf("reaping the machine history: %v", err)
	}
	if want := int64(2); deleted != want {
		t.Fatalf("the reaper deleted %d machine rows, want %d", deleted, want)
	}

	// The rows of the entities that exist are exactly where they were, and the rows
	// of the entity that is gone are all gone.
	for _, check := range []struct {
		model any
		owner string
		id    uint
		want  int64
	}{
		{&models.Heartbeat{}, "monitor_id", monitor.ID, 1},
		{&models.HeartbeatRollup{}, "monitor_id", monitor.ID, 1},
		{&models.LighthouseRun{}, "monitor_id", monitor.ID, 1},
		{&models.Heartbeat{}, "monitor_id", orphanID, 0},
		{&models.HeartbeatRollup{}, "monitor_id", orphanID, 0},
		{&models.LighthouseRun{}, "monitor_id", orphanID, 0},
		{&models.SystemMetric{}, "system_id", system.ID, 1},
		{&models.SystemContainerMetric{}, "system_id", system.ID, 1},
		{&models.SystemMetric{}, "system_id", orphanID, 0},
		{&models.SystemContainerMetric{}, "system_id", orphanID, 0},
	} {
		if left := countRows(t, tx, check.model, check.owner+" = ?", check.id); left != check.want {
			t.Fatalf("%T of %s %d: %d rows left, want %d", check.model, check.owner, check.id, left, check.want)
		}
	}

	// A second pass finds nothing: a healthy install pays one index scan per table
	// and no write, which is what makes the six hourly cadence affordable.
	if deleted, err := stats.ReapOrphanHistory(ctx); err != nil || deleted != 0 {
		t.Fatalf("the second monitor pass deleted %d rows (err %v), want none", deleted, err)
	}
	if deleted, err := systems.ReapOrphanHistory(ctx); err != nil || deleted != 0 {
		t.Fatalf("the second machine pass deleted %d rows (err %v), want none", deleted, err)
	}
}
