// This file is an OPT-IN check of the federated vote path against a real engine.
//
// It is skipped unless UP_SCRATCH_DSN points at a THROWAWAY MariaDB/MySQL database:
// it drops and recreates `peer_votes` and runs the boot migrations, so pointing it at
// a real installation destroys data. The usual way to run it is a disposable
// container:
//
//	docker run --rm -d --name up-votes-verify -p 127.0.0.1:3307:3306 \
//	  -e MARIADB_ROOT_PASSWORD=verify -e MARIADB_DATABASE=up \
//	  -e MARIADB_USER=up -e MARIADB_PASSWORD=verify mariadb:11
//	UP_SCRATCH_DSN='up:verify@tcp(127.0.0.1:3307)/up?charset=utf8mb4&parseTime=true&loc=UTC' \
//	  go test ./internal/services/ -run TestPeerVotesLive -v
//	docker rm -f up-votes-verify
//
// What it pins that the pure tests cannot: the ALTER sequence that replaces the
// surrogate key of `peer_votes` on a table that already holds rows (and its
// idempotence, because it runs on every boot), the chunked multi-row upsert against
// the engine - placeholder count, argument types, VALUES() semantics - and the
// checked_at guard that stops an out of order pull from moving a verdict backwards.
package services

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/ivancarlosti/up/internal/config"
	"github.com/ivancarlosti/up/internal/database"
	"github.com/ivancarlosti/up/internal/models"
)

// peerVotesLegacyDDL is the table this build has to migrate away from: a surrogate
// auto-increment key with the pair behind a UNIQUE index.
const peerVotesLegacyDDL = "CREATE TABLE `peer_votes` (" +
	"`id` bigint(20) unsigned NOT NULL AUTO_INCREMENT," +
	"`monitor_uuid` varchar(36) NOT NULL," +
	"`node_id` varchar(64) NOT NULL," +
	"`status` bigint(20) NOT NULL," +
	"`latency_ms` bigint(20) DEFAULT NULL," +
	"`message` varchar(500) DEFAULT NULL," +
	"`important` tinyint(1) NOT NULL DEFAULT 0," +
	"`checked_at` datetime(3) DEFAULT NULL," +
	"`fetched_at` datetime(3) DEFAULT NULL," +
	"PRIMARY KEY (`id`)," +
	"UNIQUE KEY `idx_peer_votes` (`monitor_uuid`,`node_id`)" +
	") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4"

func TestPeerVotesLive(t *testing.T) {
	dsn := os.Getenv("UP_SCRATCH_DSN")
	if dsn == "" {
		t.Skip("UP_SCRATCH_DSN is not set")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{
		NowFunc:                func() time.Time { return time.Now().UTC() },
		SkipDefaultTransaction: true,
		Logger:                 gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatalf("connecting: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()

	// --- the migration, on a table that already has the old key and rows ---------
	if err := db.Migrator().DropTable(&models.PeerVote{}); err != nil {
		t.Fatalf("dropping peer_votes: %v", err)
	}
	if err := db.Exec(peerVotesLegacyDDL).Error; err != nil {
		t.Fatalf("creating the legacy table: %v", err)
	}
	seeded := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	if err := db.Exec(`INSERT INTO peer_votes
		(monitor_uuid, node_id, status, latency_ms, message, important, checked_at, fetched_at)
		VALUES (?,?,?,?,?,?,?,?),(?,?,?,?,?,?,?,?)`,
		"aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa", "us01", models.StatusUp, 12, "200 OK", false, seeded, seeded,
		"bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb", "us01", models.StatusDown, 0, "no route", true, seeded, seeded,
	).Error; err != nil {
		t.Fatalf("seeding the legacy table: %v", err)
	}

	if err := database.Migrate(db, logger); err != nil {
		t.Fatalf("migrating: %v", err)
	}

	if db.Migrator().HasColumn(&models.PeerVote{}, "id") {
		t.Fatal("the surrogate id column survived the migration")
	}
	if db.Migrator().HasIndex(&models.PeerVote{}, "idx_peer_votes") {
		t.Fatal("the redundant unique index survived the migration")
	}
	if pk := primaryKeyColumnsFor(t, db); strings.Join(pk, ",") != "monitor_uuid,node_id" {
		t.Fatalf("primary key is (%s), want (monitor_uuid,node_id)", strings.Join(pk, ","))
	}
	var stored int64
	if err := db.Model(&models.PeerVote{}).Count(&stored).Error; err != nil {
		t.Fatalf("counting the migrated rows: %v", err)
	}
	if stored != 2 {
		t.Fatalf("%d rows survived the migration, want 2", stored)
	}

	// The pass runs on every boot: a second one must be a no-op, not an error.
	if err := database.Migrate(db, logger); err != nil {
		t.Fatalf("migrating a second time: %v", err)
	}

	// --- the write path ----------------------------------------------------------
	service := &SyncService{
		db:  db,
		cfg: &config.Config{NodeID: "br01", ClusterMode: config.ClusterModeFederated},
		log: logger,
	}

	chunk := make([]models.PeerVotePayload, 0, voteUpsertChunk+2)
	for i := 0; i < voteUpsertChunk+2; i++ {
		chunk = append(chunk, models.PeerVotePayload{
			MonitorUUID: uuidForVote(i),
			Status:      models.StatusUp.String(),
			LatencyMS:   int64(i),
			Message:     "200 OK",
			CheckedAt:   seeded.Add(time.Minute),
		})
	}
	if err := service.storeVotes(ctx, "us01", chunk); err != nil {
		t.Fatalf("storing %d verdicts: %v", len(chunk), err)
	}
	var written int64
	if err := db.Model(&models.PeerVote{}).Where("node_id = ?", "us01").Count(&written).Error; err != nil {
		t.Fatalf("counting the stored verdicts: %v", err)
	}
	if want := int64(len(chunk) + 2); written != want {
		t.Fatalf("%d verdicts stored, want %d (2 seeded + %d chunked across two statements)",
			written, want, len(chunk))
	}

	// The same snapshot again: every row is replaced in place, nothing is added.
	if err := service.storeVotes(ctx, "us01", chunk); err != nil {
		t.Fatalf("restoring the same verdicts: %v", err)
	}
	var rewritten int64
	if err := db.Model(&models.PeerVote{}).Where("node_id = ?", "us01").Count(&rewritten).Error; err != nil {
		t.Fatalf("counting after the rewrite: %v", err)
	}
	if rewritten != written {
		t.Fatalf("re-storing the same snapshot changed the row count from %d to %d", written, rewritten)
	}

	// An OLDER snapshot must not move a stored verdict backwards: this is the guard
	// that lets two pulls of the same peer overlap.
	stale := []models.PeerVotePayload{{
		MonitorUUID: chunk[0].MonitorUUID,
		Status:      models.StatusDown.String(),
		LatencyMS:   999,
		Message:     "stale",
		CheckedAt:   seeded,
	}}
	if err := service.storeVotes(ctx, "us01", stale); err != nil {
		t.Fatalf("storing an older verdict: %v", err)
	}
	var kept models.PeerVote
	if err := db.Where("monitor_uuid = ? AND node_id = ?", chunk[0].MonitorUUID, "us01").
		First(&kept).Error; err != nil {
		t.Fatalf("reading the verdict back: %v", err)
	}
	if kept.Status != models.StatusUp || kept.Message == "stale" || kept.LatencyMS != 0 {
		t.Fatalf("an older verdict overwrote a newer one: %+v", kept)
	}

	// --- the fresh install ------------------------------------------------------
	// A node that has never stored a verdict must come out of the boot with the same
	// key, so the migration above is a repair and not the definition.
	if err := db.Migrator().DropTable(&models.PeerVote{}); err != nil {
		t.Fatalf("dropping peer_votes for the fresh install: %v", err)
	}
	if err := db.AutoMigrate(&models.PeerVote{}); err != nil {
		t.Fatalf("creating peer_votes from the model: %v", err)
	}
	if err := database.Migrate(db, logger); err != nil {
		t.Fatalf("migrating a fresh install: %v", err)
	}
	if pk := primaryKeyColumnsFor(t, db); strings.Join(pk, ",") != "monitor_uuid,node_id" {
		t.Fatalf("a fresh install was keyed by (%s)", strings.Join(pk, ","))
	}
	// ServeVotes selects the verdicts of ONE node from monitor_node_states. It is a
	// primary key probe per monitor and nothing else: the key is the pair, the node is
	// a constant, so an index on node_id alone would be a write on a table that every
	// check updates, for a lookup the key already answers (EXPLAIN on the reference
	// schema chose the PRIMARY key as a two column eq_ref).
	stateKey, err := db.Raw(`SELECT COLUMN_NAME FROM information_schema.KEY_COLUMN_USAGE
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'monitor_node_states'
		  AND CONSTRAINT_NAME = 'PRIMARY' ORDER BY ORDINAL_POSITION`).Rows()
	if err != nil {
		t.Fatalf("reading the key of monitor_node_states: %v", err)
	}
	var stateColumns []string
	for stateKey.Next() {
		var column string
		if err := stateKey.Scan(&column); err != nil {
			t.Fatalf("scanning the key of monitor_node_states: %v", err)
		}
		stateColumns = append(stateColumns, column)
	}
	stateKey.Close()
	if strings.Join(stateColumns, ",") != "monitor_id,node_id" {
		t.Fatalf("monitor_node_states is keyed by (%s), the vote endpoint needs (monitor_id,node_id)",
			strings.Join(stateColumns, ","))
	}
}

// primaryKeyColumnsFor lists the primary key of peer_votes, in order.
func primaryKeyColumnsFor(t *testing.T, db *gorm.DB) []string {
	t.Helper()
	rows, err := db.Raw(`SELECT COLUMN_NAME FROM information_schema.KEY_COLUMN_USAGE
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'peer_votes' AND CONSTRAINT_NAME = 'PRIMARY'
		ORDER BY ORDINAL_POSITION`).Rows()
	if err != nil {
		t.Fatalf("reading the primary key: %v", err)
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			t.Fatalf("scanning the primary key: %v", err)
		}
		columns = append(columns, column)
	}
	return columns
}

// uuidForVote builds a distinct monitor uuid for the chunk, in the shape the wire
// format uses.
func uuidForVote(i int) string {
	const hex = "0123456789abcdef"
	tail := make([]byte, 12)
	for j := len(tail) - 1; j >= 0; j-- {
		tail[j] = hex[i%16]
		i /= 16
	}
	return "cccccccc-3333-4333-8333-" + string(tail)
}
