package database

import (
	"fmt"
	"log/slog"

	"gorm.io/gorm"
)

// peerVoteTable is the cache of the verdicts the other nodes publish.
const peerVoteTable = "peer_votes"

// peerVoteLegacyIndex is the unique index the surrogate key made redundant.
const peerVoteLegacyIndex = "idx_peer_votes"

// narrowPeerVotePrimaryKey replaces the surrogate key of peer_votes with the
// natural one, (monitor_uuid, node_id).
//
// Why it is needed: the table carried an auto-increment `id` plus a unique index on
// the pair. MySQL allocates the auto-increment value before it knows the row is a
// duplicate, so every pull - which rewrites all 1799 monitors × 2 peers, twice per
// sync interval - burned 3598 ids on rows that already existed (35.5 M on the
// reference deployment). The clustered index was on `id` as well, so the churn was
// not only logical: each cycle appended 3598 entries at the right edge of the
// B-tree and deleted 3598 from the middle, which is what a table of 3598 rows was
// doing to a whole core.
//
// Why it is spelled out here: AutoMigrate only ever ADDS what is missing. It never
// rewrites the primary key of a table that already exists, so the key has to be
// replaced by hand - the same reason widenLighthousePrimaryKey exists.
//
// The pass is idempotent: it does nothing once the key is the pair, which is the
// state a fresh install is created in. Dropping the unique index loses no row,
// because that index already guarantees at most one row per pair.
func narrowPeerVotePrimaryKey(db *gorm.DB, log *slog.Logger) error {
	if !db.Migrator().HasTable(peerVoteTable) {
		return nil
	}
	columns, err := primaryKeyColumns(db, peerVoteTable)
	if err != nil {
		return err
	}
	if len(columns) == 2 && columns[0] == "monitor_uuid" && columns[1] == "node_id" {
		return nil
	}

	// An auto-increment column must be the leading column of a key, so it has to be
	// defused while the old key still holds it. Removing AUTO_INCREMENT is a
	// metadata-only change; doing it in the same statement as the DROP COLUMN is
	// order dependent inside the ALTER pipeline and fails on MariaDB.
	if err := db.Exec(fmt.Sprintf(
		"ALTER TABLE %s MODIFY id bigint unsigned NOT NULL", peerVoteTable)).Error; err != nil {
		return fmt.Errorf("removing the auto increment of %s: %w", peerVoteTable, err)
	}

	// The unique index and the key change together on purpose: between the two the
	// pair would be unkeyed, and the pull loop keeps writing to this table while the
	// migration runs. A table without a key would let a duplicate pair in.
	statement := fmt.Sprintf(
		"ALTER TABLE %s DROP INDEX %s, DROP PRIMARY KEY, ADD PRIMARY KEY (monitor_uuid, node_id), DROP COLUMN id",
		peerVoteTable, peerVoteLegacyIndex)
	if !db.Migrator().HasIndex(peerVoteTable, peerVoteLegacyIndex) {
		statement = fmt.Sprintf(
			"ALTER TABLE %s DROP PRIMARY KEY, ADD PRIMARY KEY (monitor_uuid, node_id), DROP COLUMN id",
			peerVoteTable)
	}
	if err := db.Exec(statement).Error; err != nil {
		return fmt.Errorf("keying %s by its natural key: %w", peerVoteTable, err)
	}

	after, err := primaryKeyColumns(db, peerVoteTable)
	if err != nil {
		return err
	}
	log.Info("replaced the primary key of the stored verdicts",
		"table", peerVoteTable, "from", columns, "to", after)
	return nil
}
