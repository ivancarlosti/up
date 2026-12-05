package services

import (
	"sync"
	"time"

	"github.com/ivancarlosti/up/internal/utils"
)

// The agent endpoint is the only place in the API where a stranger can make the
// process hold a socket and a goroutine without a credential
// (plans/2026-12-05-agent-connect-hardening.md). Two bounds keep that from
// becoming a denial of service:
//
//   - a cooldown: a key that keeps failing is refused for a minute, so a broken
//     token or a handshake that never answers cannot be retried in a loop;
//   - a ceiling: the node holds at most SecurityAgentMaxSessions connections,
//     which is what protects the file descriptors when the failures come from a
//     crowd instead of from one key.
//
// Both live in memory on purpose: a shared store would turn every refused
// attempt into a write, which is the cost the guard exists to avoid.
const (
	// agentFailureWindow is how long a failure keeps counting.
	agentFailureWindow = time.Minute
	// agentFailureThreshold is the number of failures inside the window that
	// close a key.
	agentFailureThreshold = 5
	// agentCooldown is how long a closed key is refused. The agent backs off and
	// retries, so a minute costs it a single failed attempt.
	agentCooldown = time.Minute
	// agentGuardKeys bounds the map of failures. It sits far above what a real
	// fleet can produce (machines x networks, and only known token prefixes are
	// counted), so reaching it means someone is rotating prefixes.
	agentGuardKeys = 4096
)

// AgentVerdictKind is the answer of the guard to an attempt.
type AgentVerdictKind int

const (
	// AgentAdmitted means the attempt may proceed: it holds one session slot
	// until the caller releases it.
	AgentAdmitted AgentVerdictKind = iota
	// AgentCoolingDown means this key failed too often too recently.
	AgentCoolingDown
	// AgentAtCapacity means the node already holds its maximum of sessions.
	AgentAtCapacity
)

// AgentVerdict is the decision on an attempt and how long the caller should wait
// before retrying (zero when admitted).
type AgentVerdict struct {
	Kind       AgentVerdictKind
	RetryAfter time.Duration
}

// agentGuard remembers failures per key and counts the live sessions.
//
// The zero value is usable (and bounds nothing) so a service built by a test can
// leave it alone; NewSystemService always installs the configured ceiling.
type agentGuard struct {
	mu          sync.Mutex
	failures    map[string]agentFailures
	sessions    int
	maxSessions int
	// now is injectable so the tests move the clock instead of sleeping.
	now func() time.Time
}

// agentFailures is the record of one key.
type agentFailures struct {
	count int
	first time.Time // start of the window being counted
	until time.Time // end of the cooldown, zero while the key is open
}

// newAgentGuard builds the guard for a node that accepts maxSessions agents.
func newAgentGuard(maxSessions int) agentGuard {
	return agentGuard{maxSessions: maxSessions, now: time.Now}
}

// clock returns the source of time, defaulting to the wall clock.
func (g *agentGuard) clock() time.Time {
	if g.now == nil {
		return time.Now()
	}
	return g.now()
}

// Admit decides whether an attempt may proceed and takes a session slot when it
// may: only an admitted attempt has to be released.
func (g *agentGuard) Admit(key string) AgentVerdict {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clock()
	if failures, ok := g.failures[key]; ok && now.Before(failures.until) {
		return AgentVerdict{Kind: AgentCoolingDown, RetryAfter: failures.until.Sub(now)}
	}
	if g.maxSessions > 0 && g.sessions >= g.maxSessions {
		return AgentVerdict{Kind: AgentAtCapacity}
	}
	g.sessions++
	return AgentVerdict{Kind: AgentAdmitted}
}

// Release gives back a slot taken by an admitted attempt. It is called when the
// session ends, so an agent holds its slot for the whole life of the connection.
func (g *agentGuard) Release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sessions > 0 {
		g.sessions--
	}
}

// Failed records an attempt that did not become a session and closes the key once
// it has failed often enough inside the window. It reports whether this call is
// the one that closed the key, so the caller can log the event once per window
// instead of once per attempt.
func (g *agentGuard) Failed(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clock()
	if g.failures == nil {
		g.failures = make(map[string]agentFailures, agentFailureThreshold)
	}
	failures, ok := g.failures[key]
	if !ok || now.Sub(failures.first) >= agentFailureWindow {
		failures = agentFailures{first: now}
	}
	failures.count++
	closed := false
	if failures.count >= agentFailureThreshold {
		failures.count = 0
		failures.first = now
		failures.until = now.Add(agentCooldown)
		closed = true
	}
	g.failures[key] = failures
	if len(g.failures) > agentGuardKeys {
		g.sweep(now)
	}
	return closed
}

// Succeeded forgets the failures of a key: a machine that connects is not
// punished for what happened before it.
func (g *agentGuard) Succeeded(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.failures, key)
}

// sweep drops the records that no longer matter. If that is not enough - a flood
// rotating keys, each one still inside its window - the whole map is dropped: the
// guard can only refuse what it remembers, so forgetting is the safe failure.
func (g *agentGuard) sweep(now time.Time) {
	for key, failures := range g.failures {
		if now.Before(failures.until) {
			continue
		}
		if now.Sub(failures.first) >= agentFailureWindow {
			delete(g.failures, key)
		}
	}
	if len(g.failures) <= agentGuardKeys {
		return
	}
	g.failures = make(map[string]agentFailures, agentFailureThreshold)
}

// AgentPrefix is the part of a token a cooldown can name without storing it: the
// six characters the row keeps in token_prefix anyway. An empty token yields an
// empty prefix, which still keys the attempt (every tokenless attempt from one
// network shares a budget, which is what a hub being probed should do).
func (s *SystemService) AgentPrefix(token string) string {
	if token == "" {
		return ""
	}
	return tokenPrefix(token)
}

// AgentKey builds the cooldown key of an attempt: one token prefix per network,
// so a broken token cannot spend the budget of the machines that share its
// address, and an address cannot spend the budget of another machine's token.
func (s *SystemService) AgentKey(prefix, clientIP string) string {
	return prefix + "|" + utils.NetworkKey(clientIP)
}

// AdmitAgent applies the cooldown and the ceiling of the agent endpoint.
func (s *SystemService) AdmitAgent(key string) AgentVerdict { return s.guard.Admit(key) }

// ReleaseAgent returns the session slot taken by an admitted attempt.
func (s *SystemService) ReleaseAgent() { s.guard.Release() }

// AgentFailed records an attempt that ended before the session started and logs
// the moment that opens a cooldown: one line per key per window, not one per
// attempt.
func (s *SystemService) AgentFailed(key string) {
	if !s.guard.Failed(key) || s.log == nil {
		return
	}
	s.log.Warn("agent endpoint cooling down after repeated failures",
		"key", key, "failures", agentFailureThreshold, "cooldown", agentCooldown.String())
}

// AgentSucceeded forgets the failures of a key that is now connected.
func (s *SystemService) AgentSucceeded(key string) { s.guard.Succeeded(key) }

