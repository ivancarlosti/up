// This file holds an OPT-IN integration check of the two-phase deletion of a
// system (SystemService.Delete, see system_write.go and docs/database.md §5): the
// configuration leaves in one short transaction, the history is deleted after the
// commit in chunks, and a machine that was not asked about keeps its rows. The
// last part pins the peer path (deleteSystemRow + purgeSystemHistoryRows): the
// configuration and the cursor stay atomic, and the samples leave afterwards in
// chunks instead of holding the sync transaction for minutes.
//
// It is skipped unless UP_SCRATCH_DSN points at a MariaDB/MySQL database. Every row
// it writes lives inside a transaction that is rolled back at the end. The usual way
// to run it:
//
//	docker run --rm -d --name up-system-delete -p 127.0.0.1:3310:3306 \
//	  -e MARIADB_ROOT_PASSWORD=verify -e MARIADB_DATABASE=up \
//	  -e MARIADB_USER=up -e MARIADB_PASSWORD=verify mariadb:11
//	UP_SCRATCH_DSN='up:verify@tcp(127.0.0.1:3310)/up?charset=utf8mb4&parseTime=true&loc=UTC' \
//	  go test ./internal/services/ -run 'TestSystemDeleteLive|TestOrphanHistoryLive' -v
//	docker rm -f up-system-delete
//
// Why it needs a real engine: the whole point of the change is the SQL - a bounded
// `DELETE ... LIMIT` chunk loop, the split between the rows that stay in the
// transaction and the rows that do not, and a goroutine whose statements only the
// engine sees. None of that is exercised by a pure helper, and all of it fails at
// runtime.
package services

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/ivancarlosti/up/internal/config"
	"github.com/ivancarlosti/up/internal/models"
)

// migrateSystemTables creates the tables a deletion touches, taken from the very
// two lists the deletion walks: a model moved from one list to the other is
// covered either way.
func migrateSystemTables(t *testing.T, db *gorm.DB) {
	t.Helper()
	toMigrate := []any{&models.System{}}
	toMigrate = append(toMigrate, systemLinkModels...)
	toMigrate = append(toMigrate, systemHistoryModels...)
	if err := db.AutoMigrate(toMigrate...); err != nil {
		t.Fatalf("migrating the tables the check needs: %v", err)
	}
}

// TestSystemDeleteLive pins the two phases of the deletion of a machine.
func TestSystemDeleteLive(t *testing.T) {
	tx := scratchTx(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	migrateSystemTables(t, tx)
	systems := NewSystemService(tx, &config.Config{}, log)

	suffix := time.Now().UTC().Format("20060102150405.000000")
	target := &models.System{Name: "zz-delete-a-" + suffix, UUID: uuid.NewString()}
	other := &models.System{Name: "zz-delete-b-" + suffix, UUID: uuid.NewString()}
	for _, system := range []*models.System{target, other} {
		if err := tx.Create(system).Error; err != nil {
			t.Fatalf("creating the system %s: %v", system.Name, err)
		}
	}

	now := time.Now().UTC()
	// One row in every bounded table of the machine that is deleted, and one sample
	// of the machine that is not: the purge has to be scoped.
	bounded := []any{
		&models.SystemContainer{SystemID: target.ID, Name: "web"},
		&models.SystemSmart{SystemID: target.ID, Complete: true, CollectedAt: now},
		&models.SystemLease{SystemID: target.ID, NodeID: "node-a", ExpiresAt: now.Add(time.Minute)},
		&models.SystemAlert{SystemID: target.ID, Metric: models.SystemAlertCPU, Enabled: true, Threshold: 90},
		&models.SystemNotification{SystemID: target.ID, NotificationID: 1, OnThreshold: true},
		&models.SystemMetric{SystemID: other.ID, CreatedAt: now},
		&models.SystemContainerMetric{SystemID: other.ID, Name: "web", CreatedAt: now},
	}
	for _, row := range bounded {
		if err := tx.Create(row).Error; err != nil {
			t.Fatalf("storing a %T: %v", row, err)
		}
	}
	// More samples than a single chunk, so the background purge has to loop.
	samples := make([]models.SystemMetric, 0, systemHistoryChunk+250)
	for i := 0; i < systemHistoryChunk+250; i++ {
		samples = append(samples, models.SystemMetric{
			SystemID: target.ID, CPU: float64(i % 100),
			CreatedAt: now.Add(-time.Duration(i) * time.Minute),
		})
	}
	if err := tx.CreateInBatches(samples, 1000).Error; err != nil {
		t.Fatalf("storing %d samples: %v", len(samples), err)
	}
	containerSamples := make([]models.SystemContainerMetric, 0, 10)
	for i := 0; i < 10; i++ {
		containerSamples = append(containerSamples, models.SystemContainerMetric{
			SystemID: target.ID, Name: "web",
			CreatedAt: now.Add(-time.Duration(i) * time.Minute),
		})
	}
	if err := tx.CreateInBatches(containerSamples, 10).Error; err != nil {
		t.Fatalf("storing the container samples: %v", err)
	}

	if err := systems.Delete(ctx, target.ID); err != nil {
		t.Fatalf("deleting the system: %v", err)
	}
	// Phase one is done when Delete returns: everything the operator can see is
	// gone, so no listing, chart or alert waits for the samples.
	if left := countRows(t, tx, &models.System{}, "id = ?", target.ID); left != 0 {
		t.Fatal("the system row survived the deletion")
	}
	for _, model := range systemLinkModels {
		if left := countRows(t, tx, model, "system_id = ?", target.ID); left != 0 {
			t.Fatalf("%d rows of %T survived the deletion, want none", left, model)
		}
	}
	if left := countRows(t, tx, &models.System{}, "id = ?", other.ID); left != 1 {
		t.Fatal("the deletion removed another system")
	}

	// Phase two runs after the commit, in chunks, in the background: wait for it
	// (a few thousand samples, and the purge is bounded by
	// systemHistoryPurgeTimeout, so this is seconds at most).
	deadline := time.Now().Add(time.Minute)
	for {
		left := countRows(t, tx, &models.SystemMetric{}, "system_id = ?", target.ID) +
			countRows(t, tx, &models.SystemContainerMetric{}, "system_id = ?", target.ID)
		if left == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d history rows survived the chunked purge", left)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if left := countRows(t, tx, &models.SystemMetric{}, "system_id = ?", other.ID); left != 1 {
		t.Fatalf("the purge of one system left %d samples of another, want 1", left)
	}
	if left := countRows(t, tx, &models.SystemContainerMetric{}, "system_id = ?", other.ID); left != 1 {
		t.Fatalf("the purge of one system left %d container samples of another, want 1", left)
	}

	// The peer path keeps the configuration and the sync cursor atomic, and defers
	// the samples to the same chunked purge (applySystem queues it after commit).
	if err := tx.Transaction(func(inner *gorm.DB) error {
		return deleteSystemRow(inner, other.ID)
	}); err != nil {
		t.Fatalf("removing the bounded rows of a peer-deleted system: %v", err)
	}
	if left := countRows(t, tx, &models.System{}, "id = ?", other.ID); left != 0 {
		t.Fatalf("%d system rows survived the peer delete, want none", left)
	}
	if left := countRows(t, tx, &models.SystemMetric{}, "system_id = ?", other.ID); left != 1 {
		t.Fatalf("the peer delete must leave the history for the deferred purge, got %d", left)
	}
	purgeSystemHistoryRows(context.Background(), tx, log, other.ID)
	if left := countRows(t, tx, &models.SystemMetric{}, "system_id = ?", other.ID); left != 0 {
		t.Fatalf("%d samples survived the deferred purge, want none", left)
	}
	if left := countRows(t, tx, &models.SystemContainerMetric{}, "system_id = ?", other.ID); left != 0 {
		t.Fatalf("%d container samples survived the deferred purge, want none", left)
	}
}
