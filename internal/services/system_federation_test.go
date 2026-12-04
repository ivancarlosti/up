package services

import (
	"log/slog"
	"testing"
	"time"

	"github.com/ivancarlosti/up/internal/config"
	"github.com/ivancarlosti/up/internal/models"
)

// federatedService builds the minimum a federated read needs: the node identity
// the merge rules compare against.
func federatedService(t *testing.T, nodeID string) *SystemService {
	t.Helper()
	return NewSystemService(nil, &config.Config{NodeID: nodeID}, slog.Default())
}

// moment returns a pointer to a fixed instant (the observation fields are
// optional timestamps on purpose: "never seen" is not the zero time).
func moment(at time.Time) *time.Time { return &at }

// TestApplyObservationKeepsConfiguration pins the border between what a machine
// reported and what the operator configured.
//
// A peer knows the CPU model of the machine it talks to, but it does not own the
// name, the host note or the enabled flag: copying those would let the node that
// happens to hold a socket rewrite the configuration the operator saved on
// another node (and the synchronisation would then fight over the row).
func TestApplyObservationKeepsConfiguration(t *testing.T) {
	oldSample := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	newSample := oldSample.Add(time.Hour)
	system := models.System{
		ID:           3,
		UUID:         "uuid-3",
		Name:         "db-01",
		Host:         "10.0.0.14",
		Enabled:      false,
		TokenHash:    "hash",
		Hostname:     "old-hostname",
		LastError:    "connection refused",
		Uptime:       10,
		LastSampleAt: moment(oldSample),
	}
	observation := models.SystemObservation{
		UUID:         "uuid-3",
		Owned:        true,
		Hostname:     "db-01.lan",
		OSName:       "Debian 13",
		Kernel:       "6.12",
		Arch:         "x86_64",
		CPUModel:     "AMD Ryzen 9 5950X",
		Cores:        16,
		Threads:      32,
		MemoryTotal:  64 << 30,
		AgentVersion: "0.21.1",
		Uptime:       3600,
		LastSampleAt: moment(newSample),
	}

	applyObservation(&system, observation)

	if system.Name != "db-01" || system.Host != "10.0.0.14" || system.Enabled || system.TokenHash != "hash" {
		t.Fatalf("the configuration changed: %+v", system)
	}
	if system.Hostname != "db-01.lan" || system.CPUModel != "AMD Ryzen 9 5950X" {
		t.Fatalf("the observed identity was not copied: %+v", system)
	}
	if system.Cores != 16 || system.Threads != 32 || system.MemoryTotal != 64<<30 {
		t.Fatalf("the hardware was not copied: cores=%d threads=%d memory=%d",
			system.Cores, system.Threads, system.MemoryTotal)
	}
	if system.Uptime != 3600 {
		t.Fatalf("uptime = %d, want the observed one", system.Uptime)
	}
	if system.LastSampleAt == nil || !system.LastSampleAt.Equal(newSample) {
		t.Fatalf("last sample = %v, want the newest one", system.LastSampleAt)
	}
	if system.LastError != "" {
		t.Fatalf("last error = %q, want it cleared by the owner", system.LastError)
	}
}

// TestApplyObservationIgnoresOlderSample keeps a stale peer from moving the clock
// of a machine backwards: the listing calls "down" a system whose last sample is
// old, and an old row copied over a new one would fake exactly that.
func TestApplyObservationIgnoresOlderSample(t *testing.T) {
	newSample := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	oldSample := newSample.Add(-time.Hour)
	system := models.System{Uptime: 7200, LastSampleAt: moment(newSample)}

	applyObservation(&system, models.SystemObservation{
		Uptime:       60,
		LastSampleAt: moment(oldSample),
		LastError:    "stale failure",
	})

	if !system.LastSampleAt.Equal(newSample) {
		t.Fatalf("last sample = %v, want the newest one", system.LastSampleAt)
	}
	if system.Uptime != 7200 {
		t.Fatalf("uptime = %d, want the one already stored", system.Uptime)
	}
	if system.LastError != "stale failure" {
		t.Fatalf("last error = %q, want the reported failure", system.LastError)
	}
}

// TestPreferObservation pins which node answers for a machine two nodes have seen.
func TestPreferObservation(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	owned := models.SystemObservation{Owned: true, LastSampleAt: moment(now.Add(-time.Hour))}
	fresh := models.SystemObservation{LastSampleAt: moment(now)}
	stale := models.SystemObservation{LastSampleAt: moment(now.Add(-2 * time.Hour))}
	seenOnly := models.SystemObservation{LastSeenAt: moment(now)}

	cases := []struct {
		name      string
		candidate models.SystemObservation
		current   models.SystemObservation
		want      bool
	}{
		{"the owner wins even with an older sample", owned, fresh, true},
		{"a non owner never beats the owner", fresh, owned, false},
		{"the freshest sample wins", fresh, stale, true},
		{"an older sample loses", stale, fresh, false},
		{"last seen is the tie breaker", seenOnly, stale, true},
	}
	for _, testCase := range cases {
		if got := preferObservation(testCase.candidate, testCase.current); got != testCase.want {
			t.Errorf("%s: preferObservation = %v, want %v", testCase.name, got, testCase.want)
		}
	}
}

// TestMergeOwner pins the ownership a node displays when its own lease table and
// the peers disagree.
func TestMergeOwner(t *testing.T) {
	service := federatedService(t, "us01")
	peer := peerObservation{
		SystemObservation: models.SystemObservation{UUID: "uuid-1", Owned: true},
		NodeID:            "br01",
		NodeName:          "br01",
	}
	quietPeer := peerObservation{
		SystemObservation: models.SystemObservation{UUID: "uuid-1"},
		NodeID:            "br01",
		NodeName:          "br01",
	}
	ownLease := systemOwner{NodeID: "us01", NodeName: "us01", Valid: true}
	peerLease := systemOwner{NodeID: "br01", NodeName: "br01", Valid: true}
	expiredLease := systemOwner{NodeID: "br01", NodeName: "br01"}

	cases := []struct {
		name        string
		local       systemOwner
		observation peerObservation
		seen        bool
		want        string
	}{
		{"the node with the socket keeps it", ownLease, peer, true, "us01"},
		{"the owner reported by a peer beats a stale lease", expiredLease, peer, true, "br01"},
		{"a live lease is kept when no peer claims the machine", peerLease, quietPeer, true, "br01"},
		{"the node with the samples answers when nobody owns it", systemOwner{}, quietPeer, true, "br01"},
		{"nothing is known", systemOwner{}, peerObservation{}, false, ""},
	}
	for _, testCase := range cases {
		got := service.mergeOwner(testCase.local, testCase.observation, testCase.seen)
		if got.NodeID != testCase.want {
			t.Errorf("%s: owner = %q, want %q", testCase.name, got.NodeID, testCase.want)
		}
	}
}
