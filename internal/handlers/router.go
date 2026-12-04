// Package handlers contains the HTTP layer: route registration, request
// parsing/validation and JSON responses. All business rules live in the
// services package.
package handlers

import (
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/ivancarlosti/up/internal/boot"
	"github.com/ivancarlosti/up/internal/config"
	"github.com/ivancarlosti/up/internal/middleware"
	"github.com/ivancarlosti/up/internal/models"
	"github.com/ivancarlosti/up/internal/scheduler"
	"github.com/ivancarlosti/up/internal/services"
	"github.com/ivancarlosti/up/internal/ws"
)

// Container carries every dependency the handlers need.
type Container struct {
	Cfg              *config.Config
	Log              *slog.Logger
	DB               *gorm.DB
	Settings         *services.SettingService
	Monitors         *services.MonitorService
	MonitorGroups    *services.MonitorGroupService
	MonitorTemplates *services.MonitorTemplateService
	Certificates     *services.CertificateService
	Domains          *services.DomainService
	WhoisParsers     *services.WhoisParserService
	Expiry           *services.ExpiryService
	Lighthouse       *services.LighthouseService
	// Analysis runs the on-demand probes of POST /api/v1/analyze (nil when the
	// endpoint is not wired; the handler answers 503).
	Analysis      *services.AnalysisService
	Heartbeats    *services.HeartbeatService
	Stats         *services.StatsService
	Notifications *services.NotificationService
	Cluster       *services.ClusterService
	StatusPages   *services.StatusPageService
	// StatusPageSubscriptions owns the opt-in incident mails of the public pages.
	StatusPageSubscriptions *services.StatusPageSubscriptionService
	// Systems is the hardware monitoring service (the Beszel agent hub).
	Systems   *services.SystemService
	Tokens    *services.TokenService
	IPRules   *services.IPRuleService
	Sessions  *services.SessionService
	Scheduler *scheduler.Scheduler
	Hub       *ws.Hub
	// Sync is the federated synchronisation service (nil when it is not wired).
	Sync *services.SyncService
	// SPA serves the embedded frontend (assets and index.html fallback).
	SPA gin.HandlerFunc
	// State is the boot progress of the process (internal/boot). It is what
	// /api/health and /api/boot report, and it stays live after the boot so a
	// database that dies later is visible without restarting.
	State *boot.State
	// OIDC is nil unless AUTH_METHOD=keycloak.
	OIDC *OIDCProvider
}

// Register wires every route into the engine.
func (h *Container) Register(engine *gin.Engine) {
	engine.Use(
		middleware.RequestID(),
		middleware.RealIP(h.Cfg),
		middleware.Logger(h.Log),
		middleware.SecurityHeaders(),
		middleware.Recovery(h.Log),
		middleware.CORS(h.Cfg),
		middleware.Gzip(),
	)
	middleware.TrustedProxyConfig(h.Cfg, engine)

	// Single page application fallback (client side routing).
	engine.NoRoute(h.serveSPA)

	// --- Unauthenticated -------------------------------------------------
	engine.GET("/api/health", h.health)
	engine.GET("/api/boot", h.bootStatus)
	engine.GET("/api/version", h.version)
	engine.GET("/api/settings", h.publicSettings)

	auth := engine.Group("/api/auth")
	auth.GET("/session", h.session)
	auth.POST("/login", middleware.RateLimit(h.Cfg.SecurityLoginRateLimit, time.Minute), h.login)
	auth.POST("/logout", h.logout)
	auth.GET("/oidc/login", h.oidcLogin)
	auth.GET("/oidc/logout", h.oidcLogout)
	auth.GET("/callback", h.oidcCallback)

	// --- Public status pages --------------------------------------------
	public := engine.Group("/api/public",
		middleware.IPFilter(h.IPRules, models.IPRuleScopePublic),
		middleware.RateLimit(h.Cfg.SecurityPublicRateLimit, time.Minute),
	)
	public.GET("/status/:slug", h.publicStatusPage)
	public.GET("/status/:slug/badge.svg", h.publicStatusBadge)
	// The subscription handshake is deliberately tighter than the page itself:
	// the form is the only anonymous endpoint of Up that sends a message on
	// behalf of the visitor, so it gets its own 5 request/minute budget per
	// address instead of sharing the generous page budget.
	public.POST("/status/:slug/subscribe",
		middleware.RateLimit(5, time.Minute), h.subscribeStatusPage)
	public.GET("/status/:slug/confirm", h.confirmStatusPageSubscription)
	public.GET("/status/:slug/unsubscribe", h.unsubscribeStatusPageSubscription)

	// --- Public REST API (bearer token) ---------------------------------
	v1 := engine.Group("/api/v1",
		middleware.IPFilter(h.IPRules, models.IPRuleScopeAPI),
		middleware.RateLimit(h.Cfg.SecurityPublicRateLimit, time.Minute),
	)
	v1.GET("/status", middleware.RequireToken(h.Tokens, models.ScopeRead), h.apiStatus)
	v1.GET("/monitors", middleware.RequireToken(h.Tokens, models.ScopeRead), h.apiListMonitors)
	v1.GET("/monitors/:id", middleware.RequireToken(h.Tokens, models.ScopeRead), h.apiGetMonitor)
	v1.GET("/monitors/:id/heartbeats", middleware.RequireToken(h.Tokens, models.ScopeRead), h.apiMonitorHeartbeats)
	v1.GET("/monitors/:id/uptime", middleware.RequireToken(h.Tokens, models.ScopeRead), h.apiMonitorUptime)
	v1.POST("/monitors/:id/pause", middleware.RequireToken(h.Tokens, models.ScopeWrite), h.apiPauseMonitor)
	v1.POST("/monitors/:id/resume", middleware.RequireToken(h.Tokens, models.ScopeWrite), h.apiResumeMonitor)
	v1.GET("/status-pages/:slug", middleware.RequireToken(h.Tokens, models.ScopeRead), h.publicStatusPage)
	// Hardware monitoring, read only: the machines the Beszel agents report
	// (docs/hardware-monitoring.md). The write half - create, edit, delete, the
	// token rotation, the alert rules and the SMART refresh - stays on the
	// dashboard, where the operator is. The static segments are registered next
	// to the parameter on purpose: gin serves both in one pass, and the route
	// test pins the tree because a clash panics at registration time.
	v1.GET("/systems", middleware.RequireToken(h.Tokens, models.ScopeRead), h.apiListSystems)
	v1.GET("/systems/overview", middleware.RequireToken(h.Tokens, models.ScopeRead), h.apiSystemsOverview)
	v1.GET("/systems/:id", middleware.RequireToken(h.Tokens, models.ScopeRead), h.apiGetSystem)
	v1.GET("/systems/:id/history", middleware.RequireToken(h.Tokens, models.ScopeRead), h.apiSystemHistory)
	v1.GET("/systems/:id/metrics", middleware.RequireToken(h.Tokens, models.ScopeRead), h.apiSystemMetrics)
	v1.GET("/systems/:id/containers", middleware.RequireToken(h.Tokens, models.ScopeRead), h.apiSystemContainers)
	v1.GET("/systems/:id/smart", middleware.RequireToken(h.Tokens, models.ScopeRead), h.apiSystemSmart)
	// On-demand analysis: the probes of a monitor against a target the caller
	// types in, without storing anything (docs/public-api.md). It is a read
	// scope on purpose - it changes no state - even though the node does open an
	// outbound connection, which the documentation spells out.
	v1.POST("/analyze", middleware.RequireToken(h.Tokens, models.ScopeRead), h.apiAnalyze)

	// --- Agent API (Beszel agent, token authenticated) --------------------
	// The agent dials this endpoint and presents its token in the header, so it
	// carries no session and no IP filter: an agent is not a dashboard visitor,
	// and an operator rule that blocks the dashboard must not silence a machine.
	// The rate limit only bounds a broken agent that reconnects in a loop.
	engine.GET("/api/beszel/agent-connect",
		middleware.RateLimit(h.Cfg.SecurityPublicRateLimit, time.Minute),
		h.agentConnect)

	// --- Cluster join ----------------------------------------------------
	// The same path serves two flavors (see docs/clustering.md): node to node
	// registration (authenticated with the cluster private key) and the UI
	// action performed on the joining node (authenticated with the session).
	engine.POST("/api/cluster/join",
		middleware.IPFilter(h.IPRules, models.IPRuleScopeDashboard),
		h.clusterJoin)

	// --- Cluster peer API (signed, node to node) -------------------------
	// Always registered, so a node with the peer API disabled answers a clear
	// 403 instead of a 404 (or worse, the SPA fallback). No IP filter on
	// purpose: a peer is not a dashboard visitor and the HMAC signature is the
	// control (docs/clustering-modes.md, section 11).
	peers := engine.Group("/api/cluster/sync", middleware.RequirePeerKey(h.Cluster))
	peers.GET("/ping", h.syncPing)
	peers.GET("/changes", h.syncChanges)
	peers.GET("/manifest", h.syncManifest)
	peers.GET("/snapshot", h.syncSnapshot)
	peers.GET("/votes", h.syncVotes)
	peers.GET("/settings", h.syncSettings)
	peers.POST("/now", h.syncNow)
	// The hardware history of a system owned by another node: the samples stay
	// local to the owner, and a peer reads them instead of replicating them.
	peers.GET("/systems/history", h.syncSystemHistory)
	// What the owner observed (identity, uptime, last sample, last error) and the
	// snapshots it holds, so every node renders the same listing without
	// replicating the per minute rows.
	peers.GET("/systems/observations", h.syncSystemObservations)
	peers.GET("/systems/containers", h.syncSystemContainers)
	peers.GET("/systems/smart", h.syncSystemSmart)

	h.registerAdmin(engine)
}

// serveSPA serves the embedded frontend.
func (h *Container) serveSPA(c *gin.Context) {
	if h.SPA == nil {
		c.String(503, "the frontend is not embedded in this binary")
		return
	}
	h.SPA(c)
}
