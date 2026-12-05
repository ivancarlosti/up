package services

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// newTestGuard builds a guard whose clock the test owns: every case below moves
// time by hand instead of sleeping, which is what keeps the thresholds honest.
func newTestGuard(t *testing.T, maxSessions int) (*agentGuard, func(time.Duration)) {
	t.Helper()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	guard := newAgentGuard(maxSessions)
	guard.now = func() time.Time { return now }
	return &guard, func(step time.Duration) { now = now.Add(step) }
}

// failOnce is one refused attempt: the slot of an admitted attempt is given back
// before the failure is recorded, exactly like the handler does.
func failOnce(guard *agentGuard, key string) bool {
	guard.Release()
	return guard.Failed(key)
}

// TestAgentGuardCoolsDownAFailingKey pins the cooldown: the fifth failure inside a
// minute closes the key, the sixth attempt is refused with a wait, and the key is
// usable again once the cooldown expires.
func TestAgentGuardCoolsDownAFailingKey(t *testing.T) {
	guard, advance := newTestGuard(t, 10)
	key := "abcdef|203.0.113.7"

	for attempt := 1; attempt <= agentFailureThreshold; attempt++ {
		if verdict := guard.Admit(key); verdict.Kind != AgentAdmitted {
			t.Fatalf("attempt %d: verdict = %v, want admitted", attempt, verdict.Kind)
		}
		if closed := failOnce(guard, key); closed != (attempt == agentFailureThreshold) {
			t.Fatalf("attempt %d: closed = %v", attempt, closed)
		}
	}
	verdict := guard.Admit(key)
	if verdict.Kind != AgentCoolingDown {
		t.Fatalf("verdict after %d failures = %v, want cooling down", agentFailureThreshold, verdict.Kind)
	}
	if verdict.RetryAfter <= 0 || verdict.RetryAfter > agentCooldown {
		t.Fatalf("retry after = %s, want (0, %s]", verdict.RetryAfter, agentCooldown)
	}

	advance(agentCooldown + time.Second)
	if verdict := guard.Admit(key); verdict.Kind != AgentAdmitted {
		t.Fatalf("verdict after the cooldown = %v, want admitted", verdict.Kind)
	}
}

// TestAgentGuardForgetsAnOldWindow keeps a slow failure rate from being punished:
// four failures now and one an hour later are not five failures in a minute.
func TestAgentGuardForgetsAnOldWindow(t *testing.T) {
	guard, advance := newTestGuard(t, 10)
	key := "abcdef|203.0.113.7"
	for attempt := 0; attempt < agentFailureThreshold-1; attempt++ {
		guard.Admit(key)
		failOnce(guard, key)
	}
	advance(agentFailureWindow + time.Second)
	guard.Admit(key)
	if closed := failOnce(guard, key); closed {
		t.Fatal("a failure after the window must not close the key")
	}
}

// TestAgentGuardSucceededClearsTheRecord is the machine that reconnects: whatever
// happened before the successful handshake is not held against it.
func TestAgentGuardSucceededClearsTheRecord(t *testing.T) {
	guard, _ := newTestGuard(t, 10)
	key := "abcdef|203.0.113.7"
	for attempt := 0; attempt < agentFailureThreshold-1; attempt++ {
		guard.Admit(key)
		failOnce(guard, key)
	}
	guard.Succeeded(key)
	guard.Admit(key)
	if closed := failOnce(guard, key); closed {
		t.Fatal("a key that has connected must start from zero")
	}
}

// TestAgentGuardCapacityRefusesWithoutTakingASlot pins the ceiling: once every
// slot is held, an attempt is refused (503 at the handler) and the refusal does
// not consume a slot, so releasing one is enough to admit the next agent.
func TestAgentGuardCapacityRefusesWithoutTakingASlot(t *testing.T) {
	guard, _ := newTestGuard(t, 2)
	for slot := 0; slot < 2; slot++ {
		if verdict := guard.Admit("abcdef|203.0.113.7"); verdict.Kind != AgentAdmitted {
			t.Fatalf("slot %d: verdict = %v, want admitted", slot, verdict.Kind)
		}
	}
	verdict := guard.Admit("ghijkl|198.51.100.9")
	if verdict.Kind != AgentAtCapacity {
		t.Fatalf("verdict at the ceiling = %v, want at capacity", verdict.Kind)
	}
	if verdict.RetryAfter != 0 {
		t.Errorf("retry after = %s, want the handler's own value", verdict.RetryAfter)
	}
	guard.Release()
	if verdict := guard.Admit("ghijkl|198.51.100.9"); verdict.Kind != AgentAdmitted {
		t.Fatalf("verdict after a release = %v, want admitted", verdict.Kind)
	}
}

// TestAgentGuardDropsTheMapInsteadOfGrowing is the memory bound: a flood rotating
// keys must not turn the guard itself into the leak. Forgetting is the safe
// failure, because the guard can only refuse what it remembers.
func TestAgentGuardDropsTheMapInsteadOfGrowing(t *testing.T) {
	guard, _ := newTestGuard(t, 0)
	for i := 0; i < agentGuardKeys+1; i++ {
		guard.Failed(fmt.Sprintf("prefix%d|203.0.113.7", i))
	}
	if held := len(guard.failures); held > agentGuardKeys {
		t.Fatalf("the guard remembers %d keys, want at most %d", held, agentGuardKeys)
	}
}

// TestAgentGuardIsSafeUnderConcurrency exercises the lock-free path a real flood
// takes: admits, releases and failures from many goroutines at once (run with
// -race).
func TestAgentGuardIsSafeUnderConcurrency(t *testing.T) {
	guard := newAgentGuard(4)
	var wait sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for round := 0; round < 50; round++ {
				if guard.Admit("abcdef|203.0.113.7").Kind == AgentAdmitted {
					guard.Failed("abcdef|203.0.113.7")
					guard.Release()
				}
				guard.Succeeded("ghijkl|203.0.113.7")
			}
		}()
	}
	wait.Wait()
	if guard.sessions < 0 {
		t.Fatalf("sessions = %d, want a non negative count", guard.sessions)
	}
}

// TestAgentKeyNamesTheTokenAndTheNetwork pins the cooldown key: two machines with
// different tokens never share it, and an IPv6 address is aggregated to its /64
// so rotating the address inside the block does not reset the counter.
func TestAgentKeyNamesTheTokenAndTheNetwork(t *testing.T) {
	service := &SystemService{}
	if got, want := service.AgentKey(service.AgentPrefix("abcdef0123456789"), "203.0.113.7"), "abcdef|203.0.113.7"; got != want {
		t.Errorf("key = %q, want %q", got, want)
	}
	if got, want := service.AgentKey(service.AgentPrefix("abcdef0123456789"), "2001:db8:1:2::1"), "abcdef|2001:db8:1:2::/64"; got != want {
		t.Errorf("key = %q, want %q", got, want)
	}
	other := service.AgentKey(service.AgentPrefix("ghijkl0123456789"), "203.0.113.7")
	if other == service.AgentKey(service.AgentPrefix("abcdef0123456789"), "203.0.113.7") {
		t.Error("two tokens from one address must not share a cooldown")
	}
	if prefix := service.AgentPrefix(""); prefix != "" {
		t.Errorf("a missing token must key on the empty prefix, got %q", prefix)
	}
}

