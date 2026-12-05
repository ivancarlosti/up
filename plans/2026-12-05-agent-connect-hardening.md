# Harden `/api/beszel/agent-connect` against handshake floods

## Context

A test installation measured **160 `agent handshake failed` events in 5 minutes**,
each one a `context.DeadlineExceeded` raised at the fingerprint challenge
(`internal/handlers/agent_connect.go:78`). That error can only be reached *after*
`Authenticate` succeeded, so the flood carries **valid agent tokens**: each attempt
upgrades a socket, spends one `SELECT`, and then parks for 30 seconds waiting for a
CBOR answer that never comes.

What one attempt costs today (code-inspected, not measured):

| step | line | cost | who can reach it |
| --- | --- | --- | --- |
| `upgrader.Upgrade` | 45 | 101 + hijacked socket, 2×4 KiB buffers, +1 goroutine | anyone |
| `Authenticate` | 57 | 1 `SELECT … WHERE token_hash = ?` | anyone |
| `Supported` / `Signer` | 63 / 70 | memory, settings cache | valid token |
| `Fingerprint` | 76 | **blocks up to 30 s** | valid token |
| `BindFingerprint` | 82 | 1–2 statements | valid token |
| `Get` | 89 | **4 statements** (`find` + leases + nodes + names + alerts) | valid token |
| `Attach` → `ClaimSystem` | 94 | lease transaction, `publish`, log | valid token |

160 attempts / 5 min × 30 s of parking ≈ **16 concurrent parked sockets and
goroutines** — a rate, not a burst, so scaling it up 10× is free for the attacker.

### Findings that shape the fix

1. **`APP_TRUST_PROXY=false` collapses the per-IP budget into one global bucket.**
   `middleware/security.go:136` calls `SetTrustedProxies(nil)`, so `c.ClientIP()` is
   the proxy address for every agent: the existing
   `RateLimit(SECURITY_PUBLIC_RATE_LIMIT=240, 1m)` on that route is one bucket shared
   by every machine. A flood of 241 attempts/minute makes the *legitimate* agents
   receive `429` before the upgrade and retry forever. This is a configuration fix,
   and it is a prerequisite: without it any per-address defence is fiction.
2. **The upgrade happens before the credential is checked** (line 45 before 57), and
   `Authenticate` does not use `token_prefix` at all, so an unknown token still costs
   a socket, two goroutines and a query.
3. **There is no ceiling on concurrent connections and no memory of failures**: the
   same (token, address) can retry forever and nothing is learned from it.
4. **`Get` after the bind is 4 statements** for a refresh the session does not need.
   Left for a follow-up: it is a happy-path performance win, not flood control.
5. **`ClaimSystem` runs after the challenge**, so a node that will never own the
   system pays for the whole handshake first. Deferred too, because the safe shape
   (a read-only probe) touches the ownership invariant and deserves its own change.

## Goal

Make a garbage handshake cheap, and make a flood bounded:

- an attempt that cannot authenticate costs **no socket, no goroutine, no query**;
- an attempt that never answers is closed in **3 s**, not 30 s;
- one key cannot retry unbounded, and the hub cannot be pushed past
  **`SECURITY_AGENT_MAX_SESSIONS`** connections;
- an agent that fails on a slow network or behind NAT is not punished by its
  neighbours' failures;
- nothing about a legitimate agent changes: same token, same `KEY`, same protocol.

Scope: phases 1–3. Phase 4 (`Get` → one row), phase 5 (ownership probe) and the
token cache (phase 6) are listed under *Deferred* with their reasons.

## Steps

### Phase 0 — operative, no code (on the running server)

1. `docker exec up env | grep APP_TRUST_PROXY`. If it is `false` or empty behind a
   proxy, set `APP_TRUST_PROXY=127.0.0.1` (nginx on the same host as the `net=host`
   container) or the proxy's CIDR, and recreate the container. Confirm
   `trust_proxy=true` in the boot summary. **Nothing else in this plan works as
   intended without it.**
2. Tell a real bug apart from a flood:
   `docker logs up --since 5m | grep 'agent handshake failed' | grep -o 'system=[^ ]*' | sort | uniq -c | sort -rn | head`.
   One repeated name is a machine with a wrong `KEY` or an agent that cannot answer;
   the hardening below is defence in depth, not the cure.
3. Add the edge limits of `docs/reverse-proxy.md` §4.1 (`limit_req` + `limit_conn`
   on `/api/beszel/agent-connect`) and reload nginx.

### Phase 1 — the handshake deadline (`internal/handlers/agent_connect.go`)

A named constant, `agentHandshakeTimeout = 3 * time.Second`, replacing the literal
30 s. It only bounds the pre-session phase: `Attach` runs the session on
`context.Background()` (`services/system_agent.go:100`), so shortening it cannot
truncate a live connection. 3 s is ~15× a bad WAN round trip and the answer to the
challenge is a local ed25519 signature, so an agent that has not answered by then
is not an agent.

### Phase 2 — refuse an unknown token before the upgrade

`services/system_prefixes.go`: an in-memory set of the `token_prefix` values this
node has stored, loaded with one `Pluck("token_prefix")`.

- **Fail open** when a stored row has an empty prefix (a row created before the
  column existed): the filter is then disabled, because `401`-ing a working machine
  is worse than a query.
- A miss on a stale set reloads once (coalesced by a mutex, throttled by the TTL);
  `agentPrefixTTL = 30 s` is also the bound for a row written by a *peer* through
  the sync apply, which does not know this index. A token created on another node
  is therefore accepted within ≤30 s, and the agent retries every 10 s.
- Local writes (`Create`, `RotateToken`, `Delete`) invalidate the set immediately.

The handler answers `401 ERR_SYSTEM_AGENT_AUTH` before `Upgrade`. The informative
WebSocket close reason is kept for *known* prefixes, so "I rotated the token" still
reaches the agent log as `invalid token`; the docs say which of the two an operator
is looking at.


### Phase 3 — per-key cooldown and a global ceiling

`services/system_guard.go`:

| constant | value | why |
| --- | --- | --- |
| `agentFailureWindow` | 1 min | how long a failure counts for |
| `agentFailureThreshold` | 5 | failures inside the window that close the key |
| `agentCooldown` | 1 min | how long a closed key is refused |
| `agentGuardKeys` | 4096 | the map is swept above it: a random-prefix flood cannot grow it |

- Key = `token_prefix + "|" + utils.NetworkKey(clientIP)`, with IPv6 aggregated to
  its **/64** (a single subscriber is routinely handed a whole /64 and rotates
  through it). Only *known* prefixes are counted, so the map stays bounded by
  (machines × addresses).
- `Admit` answers `AgentCoolingDown` (429 + `Retry-After`), `AgentAtCapacity`
  (503 + `Retry-After: 10`) or `AgentAdmitted`; an admitted slot is released by the
  handler's `defer`, i.e. when the session ends.
- `Failed(key)` on every post-admission error, `Succeeded(key)` after `Attach`: a
  healthy agent resets its own key and its cooldown.
- `SECURITY_AGENT_MAX_SESSIONS` (default 200) in `config.go`, `validate.go`,
  `docker/.env.example` and `docs/security.md`. A fully reconnecting fleet needs
  ≈ one slot per machine; at capacity the agent gets 503 and retries in 10 s.

## Deferred (with the reason)

- **`Get` → one row** (`agent_connect.go:89`): saves 4 statements per handshake
  (`find` + `ownerIndex` + `alertIndex`) but changes no flood property. Its own
  `perf(systems)` commit.
- **Ownership probe before the challenge**: the naive move (`ClaimSystem` earlier)
  lets the holder of a leaked token take the lease and lock the real agent out. The
  correct shape is a read-only probe before `Signer`, keeping `ClaimSystem` after
  the bind — a change to the ownership invariant, done on its own.
- **Token LRU cache**: measured against the target after phases 1–3. If a reconnect
  already completes in <100 ms (likely: it saves one of ~8 statements) the cache
  buys little and costs invalidation hooks plus a racy first bind that needs a
  conditional `UPDATE … WHERE fingerprint = ''`.
- **Log amplification**: the failure path logs a `Warn` per attempt. Once the
  cooldown is in place the volume drops with the attempts; if it does not, collapse
  to one line per key per window inside the guard.


## Risks

- **The pre-upgrade `401` loses the agent-side reason** (`unexpected status` instead
  of a close reason). Mitigated: the server logs one line per refusal, the
  known-prefix wrong-token case still upgrades, and both docs name the symptom.
- **A new token can be refused for ≤30 s on a node that did not create it.** The
  agent retries every 10 s, so it self-heals; documented in
  `docs/hardware-monitoring.md`.
- **The ceiling turns a flood into a 503 for legitimate agents.** Strictly better
  than fd/memory exhaustion, and the edge limits are what keep the app from ever
  reaching it.
- **The cooldown can lock one machine out for 60 s** if an attacker replays its
  token from its own address. That is one machine, not the hub, and it is the price
  of learning from failures. With phase 0 unfixed it would hit the proxy's address
  for everyone, which is why phase 0 comes first.
- **`NetworkKey` aggregates IPv6 per /64**: two machines in the same /64 share a
  cooldown. Accepted; a per-machine key on IPv6 is not possible behind privacy
  addresses anyway.
- **A 3 s deadline could truncate a very slow agent.** The budget is one round trip
  plus a local sign; if an operator ever reports truncation it is one constant, and
  deliberately not an environment variable (a knob is how it became 30 s).

## Verification

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.27 \
  sh -c 'go build ./... && go vet ./... && go test ./internal/...'
```

Opt-in end-to-end (see the header of
`internal/handlers/agent_connect_integration_test.go` for the scratch MariaDB):

| check | criterion |
| --- | --- |
| `TestAgentRejectsUnknownPrefixBeforeUpgrade` | `401` and **zero** SQL statements |
| `TestAgentFloodIsClosed` | the 6th attempt from one key answers `429` with `Retry-After` |
| `TestAgentHandshakeDeadline` | a token that never answers is closed in **< 5 s** |
| `TestAgentCapacityAnswers503` | at the cap, a valid agent gets `503` and the hub stays up |

Then, on the running instance: `docker logs up --since 24h | grep -c 'agent
handshake failed'`, `SHOW GLOBAL STATUS LIKE 'Com_select'` flat, and no agent
parked longer than 5 s.

