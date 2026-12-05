package services

import (
	"strings"
	"testing"
	"time"

	"github.com/ivancarlosti/up/internal/models"
)

// TestVoteUpsertStatementMatchesItsArguments pins the contract between the
// statement and the argument list of the chunked verdict upsert.
//
// The two are built independently - one by string concatenation, the other by
// flattening the rows - and a mismatch is not a compile error: it is a driver error
// on every pull, in a loop that logs a warning and moves on. The count is therefore
// asserted here, for the sizes that matter: one row (the fallback path), a couple
// (the shape a small cluster produces) and a full chunk.
func TestVoteUpsertStatementMatchesItsArguments(t *testing.T) {
	vote := models.PeerVote{
		MonitorUUID: "11111111-1111-4111-8111-111111111111",
		NodeID:      "br01",
		Status:      models.StatusUp,
		LatencyMS:   42,
		Message:     "200 OK",
		Important:   true,
		CheckedAt:   time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
		FetchedAt:   time.Date(2026, 12, 5, 10, 0, 2, 0, time.UTC),
	}

	for _, rows := range []int{1, 2, voteUpsertChunk} {
		batch := make([]models.PeerVote, rows)
		for i := range batch {
			batch[i] = vote
		}
		statement := voteUpsertStatement(rows)
		args := voteUpsertArgs(batch)

		if got, want := strings.Count(statement, "?"), len(args); got != want {
			t.Fatalf("rows=%d: the statement has %d placeholders and the arguments %d", rows, got, want)
		}
		if got, want := len(args), rows*len(voteUpsertColumns); got != want {
			t.Fatalf("rows=%d: %d arguments, want %d", rows, got, want)
		}
	}
}

// TestVoteUpsertStatementKeepsTheGuard checks the two properties the fix relies on:
// the row is identified by the natural key (there is no surrogate `id` to burn) and
// a stale verdict cannot overwrite a newer one.
func TestVoteUpsertStatementKeepsTheGuard(t *testing.T) {
	statement := voteUpsertStatement(2)

	if !strings.Contains(statement, "(monitor_uuid, node_id, status, latency_ms, message, important, checked_at, fetched_at)") {
		t.Fatalf("the statement does not insert the expected columns: %s", statement)
	}
	// The surrogate key is what made every redundant upsert burn an auto-increment
	// value and move a row in the clustered index.
	for _, forbidden := range []string{"peer_votes.id", " id ", "AUTO_INCREMENT"} {
		if strings.Contains(statement, forbidden) {
			t.Fatalf("the statement still mentions the surrogate key (%q): %s", forbidden, statement)
		}
	}
	if !strings.Contains(statement, "ON DUPLICATE KEY UPDATE") {
		t.Fatalf("the statement is not an upsert: %s", statement)
	}
	// Every mutable column is gated on the incoming checked_at being at least the
	// stored one, so an overlapping pull cannot move a verdict backwards.
	for _, column := range []string{"status", "latency_ms", "message", "important", "checked_at", "fetched_at"} {
		guard := "IF(VALUES(checked_at) >= peer_votes.checked_at, VALUES(" + column + ")"
		if !strings.Contains(statement, guard) {
			t.Fatalf("the update of %s is not guarded on checked_at: %s", column, statement)
		}
	}
}
