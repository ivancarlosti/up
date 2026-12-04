// This file holds an OPT-IN integration check of the two retention purges that
// select by date alone, across every owner: the hardware history
// (SystemService.PurgeHistory) and the web performance history
// (LighthouseService.PurgeBefore).
//
// It is the check that the chunking is real. Both deletes used to be one statement
// over the whole table; they now run in chunks of purgeChunk rows, which is what
// keeps a machine that had the retention off for a year from holding one lock over
// millions of rows while every agent poll and every chart read queues behind it.
// A unit test could only restate the SQL string - the engine is what proves the
// `LIMIT` is accepted, that the loop runs the second pass a chunk needs, and that
// the rows inside the window survive.
//
// It is skipped unless UP_SCRATCH_DSN points at a MariaDB/MySQL database. Every row
// it writes lives inside a transaction that is rolled back at the end. The usual way
// to run it:
//
//	docker run --rm -d --name up-retention -p 127.0.0.1:3311:3306 \
//	  -e MARIADB_ROOT_PASSWORD=verify -e MARIADB_DATABASE=up \
//	  -e MARIADB_USER=up -e MARIADB_PASSWORD=verify mariadb:11
//	UP_SCRATCH_DSN='up:verify@tcp(127.0.0.1:3311)/up?charset=utf8mb4&parseTime=true&loc=UTC' \
//	  go test ./internal/services/ -run TestRetentionPurgeLive -v
//	docker rm -f up-retention
//
// See docs/database.md §5.
package services

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/ivancarlosti/up/internal/config"
	"github.com/ivancarlosti/up/internal/models"
)

// TestRetentionPurgeLive pins the two date-only purges: more rows than one chunk
// are deleted, everything inside the window is untouched, and a second pass finds
// nothing left to do.
func TestRetentionPurgeLive(t *testing.T) {
	tx := scratchTx(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	if err := tx.AutoMigrate(&models.SystemMetric{}, &models.SystemContainerMetric{}, &models.LighthouseRun{}); err != nil {
		t.Fatalf("migrating the tables the check needs: %v", err)
	}

	now := time.Now().UTC()
	// The default policy of both purges is 30 days (models.DefaultSystemRetentionDays
	// and models.DefaultLighthouseRetentionDays); the rows are twice that old, so the
	// result does not depend on the clock beyond that.
	before := now.AddDate(0, 0, -30)
	old := now.AddDate(0, 0, -60)
	// One full chunk plus a partial one: the deletion loop has to run twice.
	expired := purgeChunk + 7

	// Rows the scratch database already holds past the cut-off are deleted by the
	// purge as well, so they are part of the expected count: the check states an
	// exact number without requiring an empty database.
	wantMetrics := countRows(t, tx, &models.SystemMetric{}, "created_at < ?", before) +
		countRows(t, tx, &models.SystemContainerMetric{}, "created_at < ?", before)
	wantRuns := countRows(t, tx, &models.LighthouseRun{}, "ran_at < ?", before)

	// Distinct owners, so what survives is checked per family of history.
	const ownerID = uint(999999)
	metrics := make([]models.SystemMetric, 0, expired+1)
	containers := make([]models.SystemContainerMetric, 0, expired+1)
	runs := make([]models.LighthouseRun, 0, expired+1)
	for i := 0; i < expired; i++ {
		at := old.Add(-time.Duration(i) * time.Minute)
		metrics = append(metrics, models.SystemMetric{SystemID: ownerID, CreatedAt: at})
		containers = append(containers, models.SystemContainerMetric{SystemID: ownerID, Name: "web", CreatedAt: at})
		runs = append(runs, models.LighthouseRun{MonitorID: ownerID, RanAt: at})
	}
	// One row inside the window in every table: what neither purge may touch.
	metrics = append(metrics, models.SystemMetric{SystemID: ownerID, CreatedAt: now})
	containers = append(containers, models.SystemContainerMetric{SystemID: ownerID, Name: "web", CreatedAt: now})
	runs = append(runs, models.LighthouseRun{MonitorID: ownerID, RanAt: now})
	for _, batch := range []any{metrics, containers, runs} {
		if err := tx.CreateInBatches(batch, 1000).Error; err != nil {
			t.Fatalf("storing a batch of %T: %v", batch, err)
		}
	}
	wantMetrics += int64(2 * expired)
	wantRuns += int64(expired)

	systems := NewSystemService(tx, &config.Config{}, log)
	deleted, err := systems.PurgeHistory(ctx)
	if err != nil {
		t.Fatalf("purging the hardware history: %v", err)
	}
	if deleted != wantMetrics {
		t.Fatalf("the hardware purge deleted %d rows, want %d", deleted, wantMetrics)
	}

	lighthouse := NewLighthouseService(tx, &config.Config{}, log)
	deleted, err = lighthouse.PurgeBefore(ctx, before)
	if err != nil {
		t.Fatalf("purging the web performance history: %v", err)
	}
	if deleted != wantRuns {
		t.Fatalf("the web performance purge deleted %d rows, want %d", deleted, wantRuns)
	}

	// Nothing past the cut-off is left in either table, and the sample inside the
	// window is still there.
	for _, check := range []struct {
		model any
		owner string
		date  string
	}{
		{&models.SystemMetric{}, "system_id", "created_at"},
		{&models.SystemContainerMetric{}, "system_id", "created_at"},
		{&models.LighthouseRun{}, "monitor_id", "ran_at"},
	} {
		if left := countRows(t, tx, check.model, check.owner+" = ? AND "+check.date+" < ?", ownerID, before); left != 0 {
			t.Fatalf("%T of %d: %d rows past the cut-off survived, want none", check.model, ownerID, left)
		}
		if kept := countRows(t, tx, check.model, check.owner+" = ? AND "+check.date+" >= ?", ownerID, before); kept != 1 {
			t.Fatalf("%T of %d: %d rows inside the window survived, want 1", check.model, ownerID, kept)
		}
	}

	// A second pass finds nothing: the purge is a range scan that ends immediately
	// when the window is empty, which is what makes the six hourly cadence cheap.
	if deleted, err := systems.PurgeHistory(ctx); err != nil || deleted != 0 {
		t.Fatalf("the second hardware pass deleted %d rows (err %v), want none", deleted, err)
	}
	if deleted, err := lighthouse.PurgeBefore(ctx, before); err != nil || deleted != 0 {
		t.Fatalf("the second web performance pass deleted %d rows (err %v), want none", deleted, err)
	}
}
