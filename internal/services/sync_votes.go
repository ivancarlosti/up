package services

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ivancarlosti/up/internal/i18n"
	"github.com/ivancarlosti/up/internal/models"
)

// votesRetention bounds how long a fetched verdict is kept.
//
// It is a STORAGE bound, not a correctness one: freshness is decided by the monitor's
// own freshness window when the vote is merged (see voteWindow), exactly as it is for
// a local heartbeat. The row survives a while longer only so that "this peer stopped
// reporting" can be told apart from "this peer reported this long ago".
const votesRetention = 24 * time.Hour

// voteUpsertChunk is how many verdicts one statement carries.
//
// A pull rewrites the whole table (1 799 monitors × 2 peers), so a statement per row
// was 3 598 round trips per cycle at a 7.5 s cadence: 480 statements a second to
// store data that, for the most part, had not changed. 500 rows keeps the statement
// around 300 KB - well inside the smallest max_allowed_packet this deployment
// accepts - and turns a cycle into a handful of statements.
const voteUpsertChunk = 500

// voteUpsertColumns is the column order of every vote statement: the INSERT list,
// the row placeholders and the argument list in upsertVotes all follow it.
var voteUpsertColumns = []string{
	"monitor_uuid", "node_id", "status", "latency_ms",
	"message", "important", "checked_at", "fetched_at",
}

// voteUpsertUpdate is the ON DUPLICATE KEY UPDATE clause of the chunked upsert.
//
// Two things are deliberate. VALUES() is the same trade-off nodeStateSeedQuery and
// rollupBackfillQuery document: deprecated in MySQL 8.0.20+, never replaced in
// MariaDB, and the only portable spelling of "the row that was just inserted" - the
// per-row guard below cannot be written by passing the values twice, because one
// statement carries 500 rows and the clause is evaluated once per row.
//
// And every column is only replaced when the incoming checked_at is at least the
// stored one, so an out of order write (two pulls of the same peer overlapping, a
// clock that stepped back) cannot move a verdict backwards. `checked_at` is the
// fifth assignment on purpose: the comparisons above it still read the stored value,
// and its own comparison reads the value it is about to overwrite.
const voteUpsertUpdate = `
	ON DUPLICATE KEY UPDATE
		status     = IF(VALUES(checked_at) >= peer_votes.checked_at, VALUES(status), peer_votes.status),
		latency_ms = IF(VALUES(checked_at) >= peer_votes.checked_at, VALUES(latency_ms), peer_votes.latency_ms),
		message    = IF(VALUES(checked_at) >= peer_votes.checked_at, VALUES(message), peer_votes.message),
		important  = IF(VALUES(checked_at) >= peer_votes.checked_at, VALUES(important), peer_votes.important),
		checked_at = IF(VALUES(checked_at) >= peer_votes.checked_at, VALUES(checked_at), peer_votes.checked_at),
		fetched_at = IF(VALUES(checked_at) >= peer_votes.checked_at, VALUES(fetched_at), peer_votes.fetched_at)`

// voteUpsertStatement builds the upsert for a chunk of `rows` verdicts.
//
// One statement per chunk, keyed by (monitor_uuid, node_id): the primary key is the
// pair, so a verdict that was already stored is an in-place update of its row and
// never a new row, which is what used to burn the auto-increment counter.
func voteUpsertStatement(rows int) string {
	if rows < 1 {
		rows = 1
	}
	row := "(" + strings.Repeat("?,", len(voteUpsertColumns)-1) + "?)"
	placeholders := make([]string, 0, rows)
	for i := 0; i < rows; i++ {
		placeholders = append(placeholders, row)
	}
	return "INSERT INTO peer_votes (" + strings.Join(voteUpsertColumns, ", ") + ") VALUES " +
		strings.Join(placeholders, ",") + voteUpsertUpdate
}

// ServeVotes answers GET /api/cluster/sync/votes: the verdicts of THIS node only.
//
// Only what is still fresh by this node's own window is published. The receiver
// applies the same rule again, so a vote that goes stale in transit is dropped there,
// and the payload stays proportional to the monitors that matter.
func (s *SyncService) ServeVotes(ctx context.Context) (*models.SyncVotesResponse, error) {
	if !s.Enabled() {
		return nil, ErrForbidden(i18n.CodeClusterDisabled, "synchronisation is not enabled on this node")
	}
	response := &models.SyncVotesResponse{
		NodeID:          s.cfg.NodeID,
		ProtocolVersion: models.ProtocolVersion,
		ServerTime:      time.Now().UTC(),
		Votes:           []models.PeerVotePayload{},
	}

	// The verdicts of THIS node, from the per node state table: it already holds the
	// newest check of every (monitor, node) pair - it is what the voting of a shared
	// cluster reads - so the vote endpoint does not have to reconstruct it from the
	// history.
	//
	// The cost is one primary key probe per monitor: the key is (monitor_id,
	// node_id), the node is a constant here and the join drives from `monitors`, so
	// the lookup is an eq_ref on both columns (EXPLAIN on the reference schema). No
	// extra index is involved, which matters because this table is written by every
	// check.
	//
	// It used to be different: one correlated `ORDER BY h2.id DESC LIMIT 1` subquery
	// per monitor over `heartbeats`, on an index that cannot supply `id` order, which
	// range-scanned and sorted the history of every monitor in the installation (the
	// same shape node_state.go documents as taking half a minute). That was the 500 ms
	// slow-log entry, and every peer paid it once per pull.
	var rows []struct {
		UUID            string                 `gorm:"column:uuid"`
		IntervalSeconds int                    `gorm:"column:interval_seconds"`
		Status          models.HeartbeatStatus `gorm:"column:status"`
		LatencyMS       int64                  `gorm:"column:latency_ms"`
		Message         string                 `gorm:"column:message"`
		Important       bool                   `gorm:"column:important"`
		CheckedAt       time.Time              `gorm:"column:checked_at"`
	}
	if err := s.db.WithContext(ctx).Raw(`
		SELECT m.uuid AS uuid, m.interval_seconds AS interval_seconds, s.status AS status,
		       s.latency_ms AS latency_ms, s.message AS message, s.important AS important,
		       s.checked_at AS checked_at
		  FROM monitor_node_states s
		  JOIN monitors m ON m.id = s.monitor_id
		 WHERE s.node_id = ?`, s.cfg.NodeID).Scan(&rows).Error; err != nil {
		return nil, ErrInternal(err)
	}

	now := time.Now().UTC()
	for _, row := range rows {
		window := voteWindow(&models.Monitor{IntervalSeconds: row.IntervalSeconds})
		if now.Sub(row.CheckedAt) > window {
			continue
		}
		response.Votes = append(response.Votes, models.PeerVotePayload{
			MonitorUUID: row.UUID,
			Status:      row.Status.String(),
			LatencyMS:   row.LatencyMS,
			Message:     row.Message,
			Important:   row.Important,
			CheckedAt:   row.CheckedAt,
		})
	}
	return response, nil
}

// PullVotes fetches every peer's verdicts and stores them.
//
// It runs more often than the configuration pull (half the sync interval) because a
// verdict is only useful while it is fresh: one that arrives after its window closed
// is worth nothing at all.
func (s *SyncService) PullVotes(ctx context.Context) {
	if !s.Enabled() {
		return
	}
	peers, err := s.cluster.peerTargets(ctx)
	if err != nil {
		s.log.Warn("could not list the peers to fetch votes from", "error", err)
		return
	}
	if len(peers) == 0 {
		return
	}

	var wg sync.WaitGroup
	for _, peer := range peers {
		wg.Add(1)
		go func(peer models.Node) {
			defer wg.Done()
			response, err := s.fetchVotes(ctx, peer)
			if err != nil {
				// A peer that cannot answer the vote endpoint must not stop the pull: its
				// monitors simply count as "no verdict from that node", which is exactly
				// what the unavailable-node strategy is for.
				s.log.Debug("could not fetch the votes of a peer", "peer", peer.NodeID, "error", err)
				return
			}
			if response.ProtocolVersion != models.ProtocolVersion {
				s.log.Warn("a peer answers the votes endpoint with another protocol version",
					"peer", peer.NodeID, "protocol_version", response.ProtocolVersion)
				return
			}
			if err := s.storeVotes(ctx, peer.NodeID, response.Votes); err != nil {
				s.log.Warn("could not store the votes of a peer", "peer", peer.NodeID, "error", err)
			}
		}(peer)
	}
	wg.Wait()
}

// storeVotes replaces this node's stored view of a peer's verdicts.
//
// A verdict is a snapshot, so the row is overwritten rather than appended to. A status
// this build does not understand is skipped with a warning instead of being mapped to
// "unknown": reporting a healthy monitor as unknown because a peer speaks a newer
// vocabulary would be a worse failure than ignoring that one verdict.
//
// The verdicts travel in chunks of voteUpsertChunk rows in ONE statement each. The
// pull rewrites every monitor of every peer, so a statement per row meant thousands
// of round trips and, on a table with a surrogate key, thousands of burns of the
// auto-increment counter per cycle - see
// plans/2026-12-05-federated-vote-write-amplification.md.
func (s *SyncService) storeVotes(ctx context.Context, peerNodeID string, votes []models.PeerVotePayload) error {
	if len(votes) == 0 {
		return nil
	}
	now := time.Now().UTC()
	entries := make([]models.PeerVote, 0, len(votes))
	for _, vote := range votes {
		if vote.MonitorUUID == "" {
			continue
		}
		status, err := models.ParseHeartbeatStatus(vote.Status)
		if err != nil {
			s.log.Warn("ignoring a verdict with an unknown status",
				"peer", peerNodeID, "monitor_uuid", vote.MonitorUUID, "status", vote.Status)
			continue
		}
		entries = append(entries, models.PeerVote{
			MonitorUUID: vote.MonitorUUID,
			NodeID:      peerNodeID,
			Status:      status,
			LatencyMS:   vote.LatencyMS,
			Message:     vote.Message,
			Important:   vote.Important,
			CheckedAt:   vote.CheckedAt,
			FetchedAt:   now,
		})
	}
	if len(entries) == 0 {
		return nil
	}

	for start := 0; start < len(entries); start += voteUpsertChunk {
		end := min(start+voteUpsertChunk, len(entries))
		if err := s.upsertVotes(ctx, entries[start:end]); err != nil {
			// One verdict the engine refuses (a message past the column size, a
			// timestamp it cannot parse) must not cost the peer its whole feed, so
			// the chunk is retried row by row and only a row that fails there is
			// reported.
			s.log.Warn("storing a batch of verdicts failed, retrying one by one",
				"peer", peerNodeID, "votes", end-start, "error", err)
			for i := start; i < end; i++ {
				if err := s.upsertVotes(ctx, entries[i:i+1]); err != nil {
					return fmt.Errorf("storing a verdict from %s: %w", peerNodeID, err)
				}
			}
		}
	}
	s.log.Debug("stored the verdicts of a peer", "peer", peerNodeID, "votes", len(entries))
	return nil
}

// voteUpsertArgs flattens a chunk into the argument list voteUpsertStatement
// expects: the same column order, row after row.
//
// It is a separate function because the two must agree exactly - a statement with
// more placeholders than arguments is a runtime error on every pull - and because a
// pure function can be tested without a database (see sync_votes_test.go).
func voteUpsertArgs(votes []models.PeerVote) []any {
	args := make([]any, 0, len(votes)*len(voteUpsertColumns))
	for _, vote := range votes {
		args = append(args,
			vote.MonitorUUID, vote.NodeID, vote.Status, vote.LatencyMS,
			vote.Message, vote.Important, vote.CheckedAt, vote.FetchedAt)
	}
	return args
}

// upsertVotes writes one chunk of verdicts in a single statement.
func (s *SyncService) upsertVotes(ctx context.Context, votes []models.PeerVote) error {
	if len(votes) == 0 {
		return nil
	}
	return s.db.WithContext(ctx).Exec(voteUpsertStatement(len(votes)), voteUpsertArgs(votes)...).Error
}

// fetchVotes pulls the verdicts of one peer.
func (s *SyncService) fetchVotes(ctx context.Context, peer models.Node) (*models.SyncVotesResponse, error) {
	var out models.SyncVotesResponse
	if err := s.cluster.peerRequest(ctx, peer, "/api/cluster/sync/votes", "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PruneVotes removes the verdicts past the retention.
//
// It runs from the retention pass (Scheduler.purgeRetention), not from the pull loop:
// it deletes by `fetched_at`, which no index covers, so on the 7.5 s vote tick it was
// a full scan every 7.5 s to expire rows this function keeps for a whole day.
func (s *SyncService) PruneVotes(ctx context.Context) (int64, error) {
	before := time.Now().UTC().Add(-votesRetention)
	result := s.db.WithContext(ctx).Where("fetched_at < ?", before).Delete(&models.PeerVote{})
	if result.Error != nil {
		return 0, ErrInternal(result.Error)
	}
	return result.RowsAffected, nil
}
