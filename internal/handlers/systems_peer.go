package handlers

import (
	"github.com/gin-gonic/gin"

	"github.com/ivancarlosti/up/internal/api"
)

// syncSystemObservations answers GET /api/cluster/sync/systems/observations: what
// this node knows about the machines it has seen (identity, uptime, last sample,
// last error and who holds the connection).
//
// It is the read that lets a node that does not own an agent render the listing
// like the node that does, without replicating the per minute samples
// (docs/hardware-monitoring.md).
func (h *Container) syncSystemObservations(c *gin.Context) {
	if h.Systems == nil {
		api.OK(c, map[string]any{"protocol_version": 0, "systems": []any{}})
		return
	}
	response, err := h.Systems.ServeObservations(c.Request.Context())
	if err != nil {
		api.WriteServiceError(c, err)
		return
	}
	api.OK(c, response)
}

// syncSystemContainers answers GET /api/cluster/sync/systems/containers: the
// container snapshot this node holds.
func (h *Container) syncSystemContainers(c *gin.Context) {
	if h.Systems == nil {
		api.OK(c, []any{})
		return
	}
	rows, err := h.Systems.AllContainers(c.Request.Context())
	if err != nil {
		api.WriteServiceError(c, err)
		return
	}
	api.OK(c, rows)
}

// syncSystemSmart answers GET /api/cluster/sync/systems/smart: the SMART reports
// this node holds.
func (h *Container) syncSystemSmart(c *gin.Context) {
	if h.Systems == nil {
		api.OK(c, []any{})
		return
	}
	reports, err := h.Systems.Smart(c.Request.Context(), 0)
	if err != nil {
		api.WriteServiceError(c, err)
		return
	}
	api.OK(c, reports)
}

// syncSystemHistory answers GET /api/cluster/sync/systems/history: the samples
// of one system this node owns, for a peer that does not own it.
//
// It is a signed peer route like the rest of /api/cluster/sync, and it answers
// only for a system this node actually has: a peer that asks the wrong node gets
// a clear 404 instead of an empty chart that looks like a machine that stopped
// reporting.
func (h *Container) syncSystemHistory(c *gin.Context) {
	if h.Systems == nil {
		api.NotFound(c, "ERR_SYSTEM_NOT_FOUND", "hardware monitoring is not enabled on this node")
		return
	}
	uuid := queryString(c, "uuid")
	if uuid == "" {
		api.BadRequest(c, "uuid is required")
		return
	}
	response, err := h.Systems.ServeHistory(c.Request.Context(), uuid, queryInt(c, "hours", 24))
	if err != nil {
		api.WriteServiceError(c, err)
		return
	}
	api.OK(c, response)
}
