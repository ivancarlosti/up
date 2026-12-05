package services

import (
	"context"
	"sync"
	"time"

	"github.com/ivancarlosti/up/internal/models"
)

// agentPrefixTTL is how long the set of token prefixes is trusted before it is
// read again. It is also the acceptance delay of a system created by a *peer*: the
// sync apply writes token_prefix on a node that does not know this index, so the
// TTL is what eventually lets its agent in. An agent retries every 10s, so a
// machine created on another node connects within half a minute at most.
const agentPrefixTTL = 30 * time.Second

// agentPrefixIndex is the set of the token prefixes stored on this node: the cheap
// filter in front of the upgrade on /api/beszel/agent-connect.
//
// A token whose six character prefix is not in the table cannot authenticate, so
// the connection can be refused before it costs a socket, two goroutines and a
// query - which is exactly what a flood of made up tokens is asking for. The set
// lives in memory: a query per attempt would be the cost the filter exists to
// avoid.
type agentPrefixIndex struct {
	mu       sync.Mutex
	prefixes map[string]struct{}
	loadedAt time.Time
	// degraded disables the filter, and is set when it cannot be trusted: a row
	// stored before token_prefix existed has an empty value, and refusing it would
	// take a working machine offline for the sake of a saved query.
	degraded bool
	// load serialises the reload, so a burst of unknown prefixes costs one query
	// instead of one each.
	load sync.Mutex
}

// lookup answers from the current set without touching the database: whether the
// set is fresh, whether the prefix is in it, and whether the filter is degraded.
func (i *agentPrefixIndex) lookup(prefix string) (fresh, known, degraded bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	_, known = i.prefixes[prefix]
	return time.Since(i.loadedAt) < agentPrefixTTL, known, i.degraded
}

// store replaces the set with what the database returned.
func (i *agentPrefixIndex) store(prefixes []string, at time.Time) {
	set := make(map[string]struct{}, len(prefixes))
	degraded := false
	for _, prefix := range prefixes {
		if prefix == "" {
			degraded = true
			continue
		}
		set[prefix] = struct{}{}
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.prefixes = set
	i.loadedAt = at
	i.degraded = degraded
}

// failOpen leaves the filter off and postpones the next attempt: if the table
// cannot be read, the right answer is to let the handshake decide, not to refuse
// every agent until the database comes back.
func (i *agentPrefixIndex) failOpen(at time.Time) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.degraded = true
	i.loadedAt = at
}

// invalidate forgets the load time, so the next lookup reads the set again. It is
// called by every local write of a token, which is what makes a machine created or
// rotated here connect immediately instead of waiting for the TTL.
func (i *agentPrefixIndex) invalidate() {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.loadedAt = time.Time{}
}

// KnownAgentPrefix reports whether the token prefix may belong to a system on this
// node. A miss on a stale set reloads it once; a miss on a fresh set is a final
// answer, because the only way it can be wrong is a token created on another node
// in the last few seconds.
func (s *SystemService) KnownAgentPrefix(ctx context.Context, prefix string) bool {
	if prefix == "" {
		return false
	}
	_, known, degraded := s.prefixes.lookup(prefix)
	if known || degraded {
		return true
	}
	return s.reloadAgentPrefixes(ctx, prefix)
}

// reloadAgentPrefixes reads the set again and answers the same question. Holding
// load means the callers that arrived together share one query.
func (s *SystemService) reloadAgentPrefixes(ctx context.Context, prefix string) bool {
	s.prefixes.load.Lock()
	defer s.prefixes.load.Unlock()
	// Another attempt may have reloaded while this one waited.
	if fresh, known, degraded := s.prefixes.lookup(prefix); known || degraded || fresh {
		return known || degraded
	}
	if s.db == nil {
		return true
	}
	var prefixes []string
	if err := s.db.WithContext(ctx).Model(&models.System{}).Pluck("token_prefix", &prefixes).Error; err != nil {
		s.prefixes.failOpen(time.Now())
		if s.log != nil {
			s.log.Warn("could not read the agent token prefixes: every token is accepted", "error", err)
		}
		return true
	}
	s.prefixes.store(prefixes, time.Now())
	_, known, degraded := s.prefixes.lookup(prefix)
	return known || degraded
}

// InvalidateAgentPrefixes forgets the prefixes this node knows, so the next agent
// attempt reads them again. It is the hook of Create, RotateToken and Delete.
func (s *SystemService) InvalidateAgentPrefixes() { s.prefixes.invalidate() }
