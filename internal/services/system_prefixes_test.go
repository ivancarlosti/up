package services

import (
	"context"
	"testing"
	"time"
)

// TestAgentPrefixIndexAnswersFromMemory pins the filter: a stored prefix is known
// while the set is fresh, an unknown one is not, and invalidating forgets only the
// load time - the set stays usable until the reload happens.
func TestAgentPrefixIndexAnswersFromMemory(t *testing.T) {
	var index agentPrefixIndex
	index.store([]string{"abcdef", "ghijkl"}, time.Now())

	if fresh, known, degraded := index.lookup("abcdef"); !fresh || !known || degraded {
		t.Fatalf("fresh=%v known=%v degraded=%v, want true/true/false", fresh, known, degraded)
	}
	if _, known, _ := index.lookup("zzzzzz"); known {
		t.Error("an unknown prefix must not be reported as known")
	}

	index.invalidate()
	fresh, known, _ := index.lookup("abcdef")
	if fresh {
		t.Error("an invalidated set must ask the database again")
	}
	if !known {
		t.Error("invalidation must not empty the set before the reload")
	}
}

// TestAgentPrefixIndexGoesStaleAfterTheTTL is the bound of a system created by a
// peer: nothing invalidates the set here, so the TTL is what eventually admits its
// agent.
func TestAgentPrefixIndexGoesStaleAfterTheTTL(t *testing.T) {
	var index agentPrefixIndex
	index.store([]string{"abcdef"}, time.Now().Add(-agentPrefixTTL-time.Second))
	if fresh, _, _ := index.lookup("abcdef"); fresh {
		t.Fatal("a set older than the TTL must be reloaded")
	}
}

// TestAgentPrefixIndexGivesUpOnAnEmptyPrefix is the fail open rule: a row stored
// before token_prefix existed carries an empty value, and refusing it would take a
// working machine offline to save a query.
func TestAgentPrefixIndexGivesUpOnAnEmptyPrefix(t *testing.T) {
	var index agentPrefixIndex
	index.store([]string{"abcdef", ""}, time.Now())
	_, _, degraded := index.lookup("abcdef")
	if !degraded {
		t.Fatal("an empty prefix must disable the filter")
	}
	service := &SystemService{}
	service.prefixes.store([]string{"abcdef", ""}, time.Now())
	if !service.KnownAgentPrefix(context.Background(), "zzzzzz") {
		t.Error("a degraded filter must accept every prefix")
	}
}

// TestKnownAgentPrefixWithoutATable is the same rule for a failure to read: a node
// that cannot see the table lets the handshake decide instead of refusing every
// agent.
func TestKnownAgentPrefixWithoutATable(t *testing.T) {
	service := &SystemService{}
	if service.KnownAgentPrefix(context.Background(), "abcdef") != true {
		t.Error("a stale set that cannot be reloaded must fail open")
	}
	if service.KnownAgentPrefix(context.Background(), "") != false {
		t.Error("a request without a token must be refused")
	}
}

// TestKnownAgentPrefixRefusesAMissOnAFreshSet is the cheap refusal the endpoint
// relies on: no socket, no query, just a lookup in the set it already has.
func TestKnownAgentPrefixRefusesAMissOnAFreshSet(t *testing.T) {
	service := &SystemService{}
	service.prefixes.store([]string{"abcdef"}, time.Now())
	if service.KnownAgentPrefix(context.Background(), "zzzzzz") {
		t.Error("a miss on a fresh set is final")
	}
	if !service.KnownAgentPrefix(context.Background(), "abcdef") {
		t.Error("a stored prefix must be accepted")
	}
}
