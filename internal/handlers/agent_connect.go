package handlers

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"github.com/ivancarlosti/up/internal/api"
	"github.com/ivancarlosti/up/internal/beszel"
	"github.com/ivancarlosti/up/internal/i18n"
	"github.com/ivancarlosti/up/internal/services"
)

// agentHandshakeTimeout bounds the phase between the upgrade and the session
// handover: authenticate, sign the challenge, receive the fingerprint, bind it.
// It deliberately does not bound a session - Attach runs it on a background
// context - so a value this short cannot truncate a live connection.
//
// The budget is one round trip plus a local ed25519 signature, so 3s is ~15x a
// bad WAN path. The old 30s was a parking lot: an unauthenticated peer that
// never answered held a socket, two goroutines and a query for half a minute,
// and a handful of them per minute was enough to grow the connection count
// without bound (plans/2026-12-05-agent-connect-hardening.md).
const agentHandshakeTimeout = 3 * time.Second

// agentConnect is the endpoint the Beszel agent dials
// (docs/hardware-monitoring.md).
//
// The agent is the client: it opens a WebSocket, presents its token in X-Token and
// its version in X-Beszel, and then waits for the hub to authenticate itself with a
// signature over that token. Nothing about the connection is symmetric with the
// rest of the API, so it has its own handler, its own (absent) IP filter and its
// own upgrade.
//
// The upgrade happens BEFORE the token is authenticated: an agent that answers a
// plain 401 shows the operator "unexpected status" and nothing else, while a
// WebSocket close with a reason ends up verbatim in its log ("invalid token"),
// which is what someone debugging a new machine actually needs.
//
// What runs before the upgrade is only what is cheap: the prefix filter (a lookup
// in an in-memory set), the cooldown and the session ceiling of the guard. They
// refuse an attempt that cannot authenticate or has already failed too often, so a
// flood stops costing a socket at all.
func (h *Container) agentConnect(c *gin.Context) {
	if h.Systems == nil {
		c.String(http.StatusServiceUnavailable, "hardware monitoring is not enabled")
		return
	}
	token := c.GetHeader("X-Token")
	agentVersion := c.GetHeader("X-Beszel")
	clientIP := c.ClientIP()

	// A token whose prefix is not stored here cannot authenticate, so the attempt
	// is refused before the upgrade: an unknown token then costs no socket, no
	// goroutine and no query, which is the whole point of the filter
	// (services/system_prefixes.go). The answer is a plain 401 because there is no
	// WebSocket to close yet, so the agent log shows "unexpected status" instead of
	// a reason - that is why the known prefix case still upgrades.
	prefix := h.Systems.AgentPrefix(token)
	if !h.Systems.KnownAgentPrefix(c.Request.Context(), prefix) {
		h.Log.Debug("agent refused: unknown token prefix", "remote", clientIP)
		api.WriteError(c, http.StatusUnauthorized, i18n.CodeSystemAgentAuth, "unknown agent token")
		return
	}

	// The guard runs before the upgrade, so a key that keeps failing is refused
	// without spending a socket: the cooldown is what turns "retry forever" into
	// "retry in a minute", and the ceiling is what keeps a crowd of keys from
	// exhausting the file descriptors of the process
	// (services/system_guard.go, plans/2026-12-05-agent-connect-hardening.md).
	key := h.Systems.AgentKey(prefix, clientIP)
	switch verdict := h.Systems.AdmitAgent(key); verdict.Kind {
	case services.AgentCoolingDown:
		retryAfter := secondsAtLeastOne(verdict.RetryAfter)
		h.Log.Debug("agent refused: cooling down after repeated failures",
			"remote", clientIP, "retry_after", retryAfter)
		c.Header("Retry-After", strconv.Itoa(retryAfter))
		api.WriteError(c, http.StatusTooManyRequests, i18n.CodeRateLimited,
			"too many failed agent handshakes from this address, retry later")
		return
	case services.AgentAtCapacity:
		h.Log.Warn("agent refused: the hub holds the maximum number of sessions",
			"remote", clientIP, "max_sessions", h.Cfg.SecurityAgentMaxSessions)
		c.Header("Retry-After", "10")
		api.WriteError(c, http.StatusServiceUnavailable, i18n.CodeSystemAgentBusy,
			"the hub holds the maximum number of agent connections")
		return
	}
	defer h.Systems.ReleaseAgent()

	upgrader := websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		// The agent is not a browser: there is no Origin to check, and the token
		// is the only authenticator. A CheckOrigin that rejected it would lock out
		// every agent behind a proxy that forwards the dashboard Origin.
		CheckOrigin: func(*http.Request) bool { return true },
	}
	ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		// Upgrade already wrote the HTTP error.
		h.Log.Debug("agent websocket upgrade failed", "error", err, "remote", c.ClientIP())
		return
	}
	conn := beszel.NewConn(ws, h.Log)
	defer conn.Close("connection finished")

	connCtx, cancel := context.WithTimeout(c.Request.Context(), agentHandshakeTimeout)
	defer cancel()

	system, err := h.Systems.Authenticate(connCtx, token)
	if err != nil {
		h.Systems.AgentFailed(key)
		h.Log.Warn("agent refused", "remote", clientIP, "reason", err)
		conn.Close("invalid token")
		return
	}
	if _, err := beszel.Supported(agentVersion); err != nil {
		h.Systems.AgentFailed(key)
		h.Log.Warn("agent refused: unsupported version",
			"system", system.Name, "agent_version", agentVersion, "minimum", beszel.MinimumAgentVersion)
		conn.Close("agent " + agentVersion + " is older than " + beszel.MinimumAgentVersion)
		return
	}

	signer, err := h.Systems.Signer(connCtx)
	if err != nil {
		h.Log.Error("could not read the host key of the agents", "error", err)
		conn.Close("the server has no host key")
		return
	}
	message, err := conn.Fingerprint(connCtx, token, signer)
	if err != nil {
		h.Systems.AgentFailed(key)
		h.Log.Warn("agent handshake failed", "system", system.Name, "error", err)
		conn.Close("handshake failed: " + err.Error())
		return
	}
	if err := h.Systems.BindFingerprint(connCtx, system, message.Fingerprint, message.Hostname, agentVersion); err != nil {
		h.Systems.AgentFailed(key)
		h.Log.Warn("agent fingerprint refused", "system", system.Name, "error", err)
		conn.Close("fingerprint refused")
		return
	}
	// The identity may have changed with the bind above (the first connection of a
	// machine stores its hostname), so the session starts from a fresh row.
	bound, err := h.Systems.Get(connCtx, system.ID)
	if err != nil {
		conn.Close("the system disappeared")
		return
	}
	h.Systems.AgentSucceeded(key)
	h.Systems.Attach(connCtx, &bound.System, conn)
	// Attach took ownership of the connection: this handler must not close it, so
	// the deferred Close is replaced by waiting for the session to end (which is
	// what keeps the request alive without pinning a goroutine per agent).
	<-conn.Done()
	api.NoContent(c)
}

// secondsAtLeastOne renders a wait for a Retry-After header: a header of 0 would
// tell the agent to retry immediately, which is the opposite of the intent.
func secondsAtLeastOne(wait time.Duration) int {
	seconds := int(wait / time.Second)
	if wait%time.Second != 0 {
		seconds++
	}
	if seconds < 1 {
		return 1
	}
	return seconds
}

// systemHostKey returns the KEY value an operator pastes into the agent.
func (h *Container) systemHostKey(c *gin.Context) {
	if h.Systems == nil {
		api.WriteError(c, http.StatusServiceUnavailable, i18n.CodeValidation, "hardware monitoring is not wired")
		return
	}
	info, err := h.Systems.HostKeyInfo(c.Request.Context())
	if err != nil {
		api.WriteServiceError(c, err)
		return
	}
	api.OK(c, info)
}
