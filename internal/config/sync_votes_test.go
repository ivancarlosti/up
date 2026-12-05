package config

import (
	"strings"
	"testing"
	"time"
)

// TestSyncVoteInterval pins the ceiling that decouples the two cadences.
//
// The number is not a preference: the aggregation drops a vote older than
// max(2 × monitor interval, 120 s), and a stored vote is at least the tick plus one
// peer interval old when it is used. Slowing the configuration pull down must
// therefore NOT slow the vote feed past a minute - a stale vote counts as a MISSING
// vote, and ALL_NODES_FAIL (`down == total`) turns that into a false DOWN. This test
// is the guard on that arithmetic for the combinations an operator can set.
func TestSyncVoteInterval(t *testing.T) {
	cases := []struct {
		name     string
		sync     int
		votes    int
		expected time.Duration
	}{
		// The default: half of the configuration interval, as the loop always did.
		{"default derives from the sync interval", 15, 0, 7 * time.Second},
		{"default follows a slower sync interval", 60, 0, 30 * time.Second},
		// The case this exists for: a 300 s configuration pull is only safe because
		// the votes keep their own, capped, cadence.
		{"a slow sync interval is capped for the votes", 300, 0, 60 * time.Second},
		{"an explicit value wins", 300, 30, 30 * time.Second},
		{"an explicit value is subject to the same ceiling", 300, 600, 60 * time.Second},
		{"a value below the tick is floored", 15, 1, time.Second},
		{"a zero sync interval still ticks", 0, 0, time.Second},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{ClusterSyncSeconds: tc.sync, ClusterSyncVoteSeconds: tc.votes}
			if got := cfg.SyncVoteInterval(); got != tc.expected {
				t.Fatalf("SyncVoteInterval() = %s, want %s", got, tc.expected)
			}
		})
	}
}

// TestValidateClampsSyncVoteSeconds checks that the normalisation keeps the raw field
// inside the same bounds the accessor enforces, so the value an operator reads back
// from the boot summary is the value in use.
//
// The config is deliberately bare - validate() also complains about the unset
// URL/database/locale fields - so only the problems that CONCERN this variable are
// asserted: a clamp is normalisation, never a startup failure.
func TestValidateClampsSyncVoteSeconds(t *testing.T) {
	for _, tc := range []struct{ in, out int }{{-5, 0}, {30, 30}, {600, 60}} {
		cfg := Config{ClusterSyncVoteSeconds: tc.in}
		for _, problem := range cfg.validate() {
			if strings.Contains(problem, "CLUSTER_SYNC_VOTES_SECONDS") {
				t.Fatalf("validate() rejected %d: %s", tc.in, problem)
			}
		}
		if cfg.ClusterSyncVoteSeconds != tc.out {
			t.Fatalf("validate() left CLUSTER_SYNC_VOTES_SECONDS=%d, want %d", cfg.ClusterSyncVoteSeconds, tc.out)
		}
	}
}
