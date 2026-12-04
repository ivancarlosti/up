package handlers

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/ivancarlosti/up/internal/api"
	"github.com/ivancarlosti/up/internal/i18n"
	"github.com/ivancarlosti/up/internal/middleware"
	"github.com/ivancarlosti/up/internal/models"
	"github.com/ivancarlosti/up/internal/services"
	"github.com/ivancarlosti/up/internal/version"
)

// processStartedAt is used to report how long this node has been running. A peer
// that just restarted is a peer whose view of the world is fresh, which is worth
// knowing when a sync looks odd.
var processStartedAt = time.Now().UTC()

// syncNow answers a signed peer request (POST /api/cluster/sync/now): a peer is telling
// this node that it has published changes, so this node pulls from it right away instead
// of waiting for the next cycle.
//
// Only a peer this node already knows is accepted, and the pull targets that peer's own
// registered URL — never one taken from the request.
func (h *Container) syncNow(c *gin.Context) {
	caller, _ := c.Get(middleware.CtxPeerNode)
	nodeID, _ := caller.(string)
	if err := h.Sync.RequestPull(c.Request.Context(), nodeID); err != nil {
		api.WriteServiceError(c, err)
		return
	}
	api.OK(c, gin.H{"accepted": true, "node_id": h.Cfg.NodeID})
}

// syncPing answers a signed peer request (GET /api/cluster/sync/ping).
//
// The middleware has already authenticated the caller, so the handler only
// reports who this node is and which protocol it speaks. The payload is
// deliberately small: the peer uses it for liveness, for the settle time and to
// detect a protocol or mode mismatch.
func (h *Container) syncPing(c *gin.Context) {
	// The registry travels with the ping: it is what lets a node that joined
	// before the newest member learn it without a manual re-join
	// (docs/clustering-modes.md §9). Nil-safe, because the handler must answer
	// even on a node where the cluster service was not wired.
	var nodes []services.RegistryNode
	if h.Cluster != nil {
		nodes = h.Cluster.RegistryView(c.Request.Context())
	}
	api.OK(c, services.PingResponse{
		NodeID:          h.Cfg.NodeID,
		NodeName:        h.Cfg.NodeName,
		APIURL:          h.Cfg.AppURL,
		Version:         version.Readable(),
		ProtocolVersion: models.ProtocolVersion,
		Mode:            h.Cfg.ClusterMode,
		ClusterEnabled:  h.Cfg.ClusterEnabled,
		UptimeSeconds:   int64(time.Since(processStartedAt).Seconds()),
		ServerTime:      time.Now().UTC(),
		Nodes:           nodes,
	})
}

// syncSettings answers a signed peer request with the whitelisted settings (and the
// session secret when its own opt-in is on).
func (h *Container) syncSettings(c *gin.Context) {
	response, err := h.Sync.ServeSettings(c.Request.Context())
	if err != nil {
		api.WriteServiceError(c, err)
		return
	}
	api.OK(c, response)
}

// syncVotes answers a signed peer request (GET /api/cluster/sync/votes) with THIS
// node's own verdicts per monitor.
//
// It carries only what this node measured: the receiver merges it with its own
// heartbeats and with the other peers' verdicts, which is what keeps the failure
// strategies meaningful without a shared heartbeats table.
func (h *Container) syncVotes(c *gin.Context) {
	response, err := h.Sync.ServeVotes(c.Request.Context())
	if err != nil {
		api.WriteServiceError(c, err)
		return
	}
	api.OK(c, response)
}

// syncManifest answers a signed peer request with this node's entity checksums.
func (h *Container) syncManifest(c *gin.Context) {
	response, err := h.Sync.ServeManifest(c.Request.Context())
	if err != nil {
		api.WriteServiceError(c, err)
		return
	}
	api.OK(c, response)
}

// syncSnapshot answers a signed peer request with one page of an entity.
func (h *Container) syncSnapshot(c *gin.Context) {
	page, _ := strconv.Atoi(strings.TrimSpace(c.Query("page")))
	size, _ := strconv.Atoi(strings.TrimSpace(c.Query("size")))

	response, err := h.Sync.ServeSnapshot(c.Request.Context(), strings.TrimSpace(c.Query("entity")), page, size)
	if err != nil {
		api.WriteServiceError(c, err)
		return
	}
	api.OK(c, response)
}

// syncChanges answers a signed peer request: the outbox rows the caller has not
// seen yet (GET /api/cluster/sync/changes?since=&limit=).
func (h *Container) syncChanges(c *gin.Context) {
	since, _ := strconv.ParseInt(strings.TrimSpace(c.Query("since")), 10, 64)
	limit, _ := strconv.Atoi(strings.TrimSpace(c.Query("limit")))

	response, err := h.Sync.ServeChanges(c.Request.Context(), since, limit)
	if err != nil {
		api.WriteServiceError(c, err)
		return
	}
	api.OK(c, response)
}

// syncStatus is the local admin view of the peer table
// (GET /api/cluster/sync/status, session authenticated).
//
// It exists because in federated mode the dashboard shows a per-node view: a
// stalled peer or a rejected signature is otherwise invisible, and the mode
// becomes undebuggable.
func (h *Container) syncStatus(c *gin.Context) {
	report, err := h.Cluster.PeerStatusReport(c.Request.Context())
	if err != nil {
		api.WriteServiceError(c, err)
		return
	}
	api.OK(c, report)
}

// syncPublish republishes the configuration this node already holds
// (POST /api/cluster/sync/publish, session authenticated).
//
// It is the manual form of the boot pass of the same name. The rows written while
// this node was not federated have no outbox entry, and because the peer's manifest
// is enumerated from the outbox, an empty one makes this node look like an empty
// node and nothing is ever pulled (see services.PublishExistingConfiguration).
// Before this endpoint existed the only way out was to re-save every record through
// the UI, or to restart the node.
//
// It publishes what this node holds; it does not compare with a peer. It publishes
// nothing that the outbox already describes, so calling it twice is harmless, and
// the report says which entity was missing if anything moved.
func (h *Container) syncPublish(c *gin.Context) {
	if h.Sync == nil {
		api.WriteError(c, http.StatusServiceUnavailable, i18n.CodeClusterDisabled,
			"the synchronisation is not wired")
		return
	}
	report, err := h.Sync.PublishExisting(c.Request.Context())
	if err != nil {
		api.WriteServiceError(c, err)
		return
	}
	api.OK(c, report)
}
