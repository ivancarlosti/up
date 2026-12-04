package services

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ivancarlosti/up/internal/i18n"
	"github.com/ivancarlosti/up/internal/models"
	"github.com/ivancarlosti/up/internal/utils"
)

// Peer request tuning.
const (
	// peerRequestTimeout bounds an outbound liveness ping. It is much shorter
	// than the join timeout on purpose: the ping runs every 30 s and a silent
	// peer must not hold the loop.
	peerRequestTimeout = 10 * time.Second
	// peerMaxResponseBytes caps what we read from a peer, so a wrong or hostile
	// endpoint cannot make the node buffer an unbounded answer.
	peerMaxResponseBytes = 1 << 20 // 1 MiB
	// peerMaxRegistryNodes caps how many members a peer's registry may carry and
	// how many of them one ping may teach. A cluster is tens of nodes, never
	// thousands, so the bound is only there to keep a wrong or hostile answer
	// from turning into unbounded work.
	peerMaxRegistryNodes = 128
)

// RegistryNode is one member of a peer's registry, as carried by the ping
// response (PingResponse.Nodes). It carries only what the receiver needs to
// reach the member: the identity, the display name and the URL.
type RegistryNode struct {
	NodeID   string `json:"node_id"`
	NodeName string `json:"node_name"`
	APIURL   string `json:"api_url"`
}

// PingResponse is the payload of GET /api/cluster/sync/ping: who the peer is and
// which protocol it speaks. Per entity counts arrive with the manifest endpoint
// (phase 2), which is where they are actually consumed.
type PingResponse struct {
	NodeID          string    `json:"node_id"`
	NodeName        string    `json:"node_name"`
	APIURL          string    `json:"api_url"`
	Version         string    `json:"version"`
	ProtocolVersion int       `json:"protocol_version"`
	Mode            string    `json:"mode"`
	ClusterEnabled  bool      `json:"cluster_enabled"`
	UptimeSeconds   int64     `json:"uptime_seconds"`
	ServerTime      time.Time `json:"server_time"`
	// Nodes is the membership this node knows (itself included), which is how a
	// node that joined before the newest member learns it without a manual
	// re-join (docs/clustering-modes.md §9).
	//
	// It is additive and does NOT bump ProtocolVersion: an older peer ignores the
	// field and keeps the join-time view it has, and this node only ever INSERTS
	// the members it does not know yet.
	Nodes []RegistryNode `json:"nodes,omitempty"`
}

// AuthenticatePeer verifies an inbound node to node request and, when it is
// valid, refreshes the liveness of the caller.
//
// A correctly signed request is proof that the peer is alive, so liveness works
// in both directions and a node behind a one way firewall is still seen.
func (s *ClusterService) AuthenticatePeer(ctx context.Context, in PeerSignatureInput, presented string) error {
	if !s.cfg.ClusterPeerAPI {
		return ErrForbidden(i18n.CodeClusterDisabled, "the peer API is disabled on this node")
	}
	key, err := s.PrivateKey(ctx)
	if err != nil {
		return err
	}
	// The cause is logged server side; the caller only gets a 403.
	if err := s.peerAuth.Verify(key, in, presented, time.Now().UTC()); err != nil {
		s.log.Warn("rejected a peer request",
			"peer", in.NodeID, "method", in.Method, "target", in.Target, "error", err)
		return err
	}
	s.notePeerSeen(ctx, in.NodeID)
	return nil
}

// notePeerSeen refreshes the liveness of a peer this node just had contact with.
//
// It deliberately does not touch the peer's `nodes.status`: Sweep stays the only
// writer of that column, so the offline/degraded thresholds keep a single owner.
func (s *ClusterService) notePeerSeen(ctx context.Context, nodeID string) {
	if nodeID == "" || nodeID == s.cfg.NodeID {
		return
	}
	now := time.Now().UTC()
	result := s.db.WithContext(ctx).Model(&models.Node{}).
		Where("node_id = ?", nodeID).
		Updates(map[string]any{"last_heartbeat": now, "updated_at": now})
	if result.Error != nil {
		s.log.Warn("could not refresh the peer liveness", "peer", nodeID, "error", result.Error)
	} else if result.RowsAffected == 0 {
		// A correctly signed request from a node this node does not have in its
		// registry: it is not pinged, not pulled from and not counted as a voter.
		// The ping teaches it when THIS node can reach it (§9); a line that repeats
		// every cycle is the signature of a node reachable in one direction only,
		// which still needs a join to be added.
		s.log.Debug("a peer this node does not know contacted it", "peer", nodeID)
	}
	if err := s.db.WithContext(ctx).Model(&models.SyncPeer{}).
		Where("peer_node_id = ?", nodeID).
		Update("last_seen_at", now).Error; err != nil {
		s.log.Warn("could not record the peer sighting", "peer", nodeID, "error", err)
	}
}

// EnsurePeerRow creates the local row of a peer if it is missing, so a node
// registered through the join handshake is tracked from the first ping.
func (s *ClusterService) EnsurePeerRow(ctx context.Context, nodeID, name, apiURL string) error {
	if nodeID == "" || nodeID == s.cfg.NodeID {
		return nil
	}
	row := models.SyncPeer{
		PeerNodeID: nodeID,
		PeerName:   name,
		PeerAPIURL: apiURL,
		Status:     models.PeerStatusUnknown,
		UpdatedAt:  time.Now().UTC(),
	}
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "peer_node_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"peer_name", "peer_api_url", "updated_at"}),
	}).Create(&row).Error
}

// learnPeers stores the members a peer reported that this node does not know yet.
//
// Insert only, never update: a peer may not re-point the URL of a node this node
// already has (that would let any peer redirect the synchronisation of the whole
// cluster), and the node it teaches is only trusted after it answers a signed
// ping itself — which needs the cluster key.
func (s *ClusterService) learnPeers(ctx context.Context, entries []RegistryNode) {
	if len(entries) == 0 {
		return
	}
	known, err := s.knownNodeIDs(ctx, entries)
	if err != nil {
		s.log.Warn("could not read the local registry", "error", err)
		return
	}
	learned := 0
	for _, node := range registryToLearn(s.cfg.NodeID, entries, known) {
		created, err := s.insertLearnedNode(ctx, node)
		if err != nil {
			s.log.Warn("could not store a node learned from a peer",
				"node_id", node.NodeID, "error", err)
			continue
		}
		if !created {
			continue
		}
		learned++
		s.log.Info("learned a cluster node from a peer",
			"node_id", node.NodeID, "name", node.NodeName, "api_url", node.APIURL)
	}
	if learned > 0 {
		// The admin view and the vote aggregation read the registry: it changed.
		s.publish("cluster.nodes", nil)
	}
}

// knownNodeIDs answers "leave this node alone" for the members of a peer's
// registry: the ones registered here, plus the ones removed here.
func (s *ClusterService) knownNodeIDs(ctx context.Context, entries []RegistryNode) (map[string]bool, error) {
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if nodeID := strings.TrimSpace(entry.NodeID); nodeID != "" {
			ids = append(ids, nodeID)
		}
	}
	known := make(map[string]bool, len(ids))
	if len(ids) == 0 {
		return known, nil
	}
	var registered []string
	if err := s.db.WithContext(ctx).Model(&models.Node{}).
		Where("node_id IN ?", ids).Pluck("node_id", &registered).Error; err != nil {
		return nil, err
	}
	for _, nodeID := range registered {
		known[nodeID] = true
	}
	var forgotten []string
	if err := s.db.WithContext(ctx).Model(&models.SyncForgottenNode{}).
		Where("node_id IN ?", ids).Pluck("node_id", &forgotten).Error; err != nil {
		return nil, err
	}
	for _, nodeID := range forgotten {
		known[nodeID] = true
	}
	return known, nil
}

// insertLearnedNode stores one learned member: the registry row and the peer row
// the ping loop walks. Both are insert-only, so a race between two peers teaching
// the same node leaves the first answer untouched.
func (s *ClusterService) insertLearnedNode(ctx context.Context, node RegistryNode) (bool, error) {
	now := time.Now().UTC()
	row := models.Node{
		NodeID:    node.NodeID,
		Name:      node.NodeName,
		APIURL:    node.APIURL,
		Status:    models.NodeStatusOffline,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if result := s.db.WithContext(ctx).
		Clauses(clause.OnConflict{DoNothing: true}).Create(&row); result.Error != nil {
		return false, result.Error
	} else if result.RowsAffected == 0 {
		// A peer taught the same node at the same instant: the first answer stands
		// and there is nothing to announce.
		return false, nil
	}
	peer := models.SyncPeer{
		PeerNodeID: node.NodeID,
		PeerName:   node.NodeName,
		PeerAPIURL: node.APIURL,
		Status:     models.PeerStatusUnknown,
		UpdatedAt:  now,
	}
	if err := s.db.WithContext(ctx).
		Clauses(clause.OnConflict{DoNothing: true}).Create(&peer).Error; err != nil {
		return true, err
	}
	return true, nil
}

// forgetNode records that this node removed another one, so a peer's registry
// cannot teach it back (see models.SyncForgottenNode).
func (s *ClusterService) forgetNode(ctx context.Context, nodeID string) error {
	row := models.SyncForgottenNode{NodeID: nodeID, ForgottenAt: time.Now().UTC()}
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "node_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"forgotten_at"}),
	}).Create(&row).Error
}

// rememberNode clears the removal tombstone of a node that comes back through the
// operator-driven handshake (join).
func (s *ClusterService) rememberNode(ctx context.Context, nodeID string) error {
	if nodeID == "" {
		return nil
	}
	return s.db.WithContext(ctx).
		Where("node_id = ?", nodeID).
		Delete(&models.SyncForgottenNode{}).Error
}

// RegistryView is the membership this node publishes in its ping answer.
//
// In federated mode a node learns the cluster ONCE, by joining: the join mirrors
// the primary's status payload, and nothing else ever refreshes it. A node added
// afterwards is therefore invisible to every node that joined before it — not
// pinged, not pulled from, not counted as a voter, not listed in the peer table —
// which is a silent partition that looks like a healthy cluster on both
// dashboards. Publishing the registry on the ping that already runs every 30 s is
// what closes that gap without a new endpoint and without a protocol bump.
func (s *ClusterService) RegistryView(ctx context.Context) []RegistryNode {
	var nodes []models.Node
	err := s.db.WithContext(ctx).
		Where("api_url IS NOT NULL AND api_url <> ''").
		Order("node_id ASC").
		Limit(peerMaxRegistryNodes).
		Find(&nodes).Error
	if err != nil {
		s.log.Warn("could not build the registry to publish", "error", err)
		return nil
	}
	view := make([]RegistryNode, 0, len(nodes))
	for _, node := range nodes {
		view = append(view, RegistryNode{NodeID: node.NodeID, NodeName: node.Name, APIURL: node.APIURL})
	}
	return view
}

// registryToLearn filters a peer's registry down to the members this node should
// insert: never itself, never a node it already knows, only a URL that passes the
// same guard as the join, de-duplicated, and capped.
//
// "Already knows" carries the registered AND the removed node ids of this node. A
// removed node must not come back through somebody else's registry, or "Remove
// node" would be undone by the next ping; the tombstone is what keeps the two
// apart. Turning an entry down is not an error: an older peer sends nothing, a
// peer with a stale row sends something unusable, and both are normal.
func registryToLearn(selfID string, entries []RegistryNode, known map[string]bool) []RegistryNode {
	out := make([]RegistryNode, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if len(out) >= peerMaxRegistryNodes {
			break
		}
		nodeID := strings.TrimSpace(entry.NodeID)
		if nodeID == "" || nodeID == selfID || known[nodeID] || seen[nodeID] {
			continue
		}
		apiURL := strings.TrimRight(strings.TrimSpace(entry.APIURL), "/")
		// Same grammar as POST /api/cluster/join: the URL comes from a peer, so it
		// can never be gopher://, carry credentials or point at a relay. A URL
		// longer than the column is refused instead of truncated, because a
		// truncated URL silently points somewhere else.
		if !clusterPrimaryURL.MatchString(apiURL) || len(apiURL) > 255 {
			continue
		}
		seen[nodeID] = true
		out = append(out, RegistryNode{
			NodeID:   nodeID,
			NodeName: clipForColumn(entry.NodeName, 150, nodeID),
			APIURL:   apiURL,
		})
	}
	return out
}

// PingPeers performs one signed liveness request per known peer. It runs at boot
// and then on the maintenance ticker, next to the local liveness refresh: the
// local row says "I am alive", the peer rows say "they answer".
func (s *ClusterService) PingPeers(ctx context.Context) {
	if !s.cfg.ClusterPeerAPI {
		return
	}
	nodes, err := s.peerTargets(ctx)
	if err != nil {
		s.log.Warn("could not list the peers to ping", "error", err)
		return
	}
	if len(nodes) == 0 {
		return
	}

	// Concurrent on purpose: a silent peer must not delay the others (the
	// timeout is PeerRequestTimeout on a 30 s loop).
	var wg sync.WaitGroup
	for _, node := range nodes {
		wg.Add(1)
		go func(node models.Node) {
			defer wg.Done()
			s.pingPeer(ctx, node)
		}(node)
	}
	wg.Wait()
}

// peerTargets lists the nodes this node should ping.
// peerByID returns the peer with this node id, reporting whether it is registered.
//
// The outbound request uses the peer's OWN published API URL from the registry, never a
// URL taken from the incoming request: a caller that could name the target could make this
// node fetch from an arbitrary host with the cluster key attached.
func (s *ClusterService) peerByID(ctx context.Context, nodeID string) (models.Node, bool, error) {
	var node models.Node
	err := s.db.WithContext(ctx).
		Where("node_id = ?", nodeID).
		Where("api_url IS NOT NULL AND api_url <> ''").
		First(&node).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return models.Node{}, false, nil
	case err != nil:
		return models.Node{}, false, ErrInternal(err)
	}
	return node, true, nil
}

func (s *ClusterService) peerTargets(ctx context.Context) ([]models.Node, error) {
	var nodes []models.Node
	err := s.db.WithContext(ctx).
		Where("node_id <> ?", s.cfg.NodeID).
		Where("api_url IS NOT NULL AND api_url <> ''").
		Order("node_id ASC").Find(&nodes).Error
	if err != nil {
		return nil, ErrInternal(err)
	}
	return nodes, nil
}

// pingPeer performs one signed request and records the outcome.
func (s *ClusterService) pingPeer(ctx context.Context, node models.Node) {
	response, err := s.fetchPing(ctx, node)
	if err != nil {
		s.recordPeerFailure(ctx, node.NodeID, err)
		return
	}
	s.recordPeerSuccess(ctx, node, response)
}

// touchPeerRegistry refreshes what the local registry knows about a peer's liveness.
//
// It only ever marks a peer ONLINE: an unreachable peer is left to the sweep, whose grace
// and degraded thresholds are the cluster's single definition of "offline". Marking a peer
// offline here would let one failed request shrink the vote denominator immediately, and
// the failure would then be indistinguishable from a real removal.
func (s *ClusterService) touchPeerRegistry(ctx context.Context, nodeID string, now time.Time) {
	if strings.TrimSpace(nodeID) == "" {
		return
	}
	result := s.db.WithContext(ctx).Model(&models.Node{}).
		Where("node_id = ?", nodeID).
		Updates(map[string]any{
			"status":         models.NodeStatusOnline,
			"last_heartbeat": now,
			"updated_at":     now,
		})
	if result.Error != nil {
		s.log.Debug("could not refresh the registry liveness of a peer", "peer", nodeID, "error", result.Error)
	}
}

// peerRequest signs and sends a GET to one peer, decoding the JSON answer into
// out (pass nil to ignore the body).
//
// Every outbound node to node call goes through here so that the signing, the URL
// guard, the redirect refusal and the response cap exist once. Two hand rolled
// clients would eventually diverge, and the divergence would be a security hole
// rather than a bug report.
// peerRequest performs a signed GET against a peer.
func (s *ClusterService) peerRequest(ctx context.Context, node models.Node, path, query string, out any) error {
	return s.peerCall(ctx, http.MethodGet, node, path, query, out)
}

// peerPost performs a signed POST with an empty body, for a request that carries nothing
// but itself (POST /api/cluster/sync/now).
func (s *ClusterService) peerPost(ctx context.Context, node models.Node, path string) error {
	return s.peerCall(ctx, http.MethodPost, node, path, "", nil)
}

// peerCall signs and performs one request against a peer.
func (s *ClusterService) peerCall(ctx context.Context, method string, node models.Node, path, query string, out any) error {
	key, err := s.PrivateKey(ctx)
	if err != nil {
		return err
	}
	target, err := peerURL(node.APIURL, path)
	if err != nil {
		return err
	}
	if query != "" {
		target += "?" + query
	}

	requestCtx, cancel := context.WithTimeout(ctx, peerRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, method, target, nil)
	if err != nil {
		return fmt.Errorf("invalid peer url %q: %w", node.APIURL, err)
	}

	nonce, err := utils.RandomHex(16)
	if err != nil {
		return err
	}
	// The signed target is the request URI as sent - not the path we asked for: a
	// peer published behind a path prefix (http://host/up) sees the prefixed path,
	// and the signature has to match what it computes.
	signed := PeerSignatureInput{
		Method:    method,
		Target:    req.URL.RequestURI(),
		Timestamp: strconv.FormatInt(time.Now().UTC().Unix(), 10),
		Nonce:     nonce,
		NodeID:    s.cfg.NodeID,
	}
	req.Header.Set(HeaderPeerNode, signed.NodeID)
	req.Header.Set(HeaderPeerTimestamp, signed.Timestamp)
	req.Header.Set(HeaderPeerNonce, signed.Nonce)
	req.Header.Set(HeaderPeerSignature, SignPeerRequest(key, signed))

	// The same guards as the join flow: the cluster key must never reach a host
	// the operator did not name, so redirects are reported instead of followed.
	client := &http.Client{
		Timeout:       peerRequestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if s.cfg.ClusterInsecureSkipVerify {
		// Explicit operator opt-in (CLUSTER_INSECURE_SKIP_VERIFY), for a self-signed
		// certificate on a private network. It weakens the transport that carries the
		// cluster key and the channel credentials, which is why the boot logs it loudly
		// and why it is off by default.
		client.Transport = &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // explicit opt-in
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, peerMaxResponseBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("peer answered %s: %s", resp.Status, truncateForLog(string(body), 200))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("peer answered with an unreadable payload: %w", err)
	}
	return nil
}

// fetchPing asks a peer who it is.
func (s *ClusterService) fetchPing(ctx context.Context, node models.Node) (*PingResponse, error) {
	var out PingResponse
	if err := s.peerRequest(ctx, node, "/api/cluster/sync/ping", "", &out); err != nil {
		return nil, err
	}
	if out.NodeID == "" {
		return nil, fmt.Errorf("peer answered with an empty node identity")
	}
	return &out, nil
}

// recordPeerSuccess stores a successful ping: the peer identity and version, the
// moment it became continuously reachable (the settle input) and the liveness.
func (s *ClusterService) recordPeerSuccess(ctx context.Context, node models.Node, response *PingResponse) {
	now := time.Now().UTC()
	previous := s.loadPeerRow(ctx, node.NodeID)

	// The registry entry of the peer is refreshed here, from the liveness this node just
	// observed. In federated mode there is no shared table feeding `nodes.last_heartbeat`,
	// and the registry is otherwise only written by the join: without this the sweep would
	// mark every peer offline after NodeOfflineSeconds, and the vote aggregation, the
	// QUORUM denominator and the admin view would all treat a healthy cluster as
	// partitioned. With it, the existing grace/degraded logic works exactly as it does in
	// shared mode.
	s.touchPeerRegistry(ctx, node.NodeID, now)

	status := models.PeerStatusOnline
	note := ""
	switch {
	case response.ProtocolVersion != models.ProtocolVersion:
		status = models.PeerStatusIncompatible
		note = fmt.Sprintf("protocol version %d, this node speaks %d",
			response.ProtocolVersion, models.ProtocolVersion)
	case response.Mode != s.cfg.ClusterMode:
		status = models.PeerStatusIncompatible
		note = fmt.Sprintf("cluster mode %q, this node runs %q", response.Mode, s.cfg.ClusterMode)
	}

	// OnlineSince is set when the peer becomes reachable and left alone while
	// every exchange succeeds: that is what "continuously online" means, and it
	// is what stops a flapping peer from taking the leader role mid-incident.
	onlineSince := previous.OnlineSince
	if onlineSince == nil {
		onlineSince = &now
	}
	apiURL := strings.TrimSpace(response.APIURL)
	if apiURL == "" {
		apiURL = node.APIURL
	}
	row := models.SyncPeer{
		PeerNodeID:      node.NodeID,
		PeerName:        response.NodeName,
		PeerAPIURL:      apiURL,
		PeerVersion:     response.Version,
		ProtocolVersion: response.ProtocolVersion,
		Status:          status,
		LastSeenAt:      &now,
		LastSuccessAt:   &now,
		OnlineSince:     onlineSince,
		LastError:       note,
		UpdatedAt:       now,
	}
	if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "peer_node_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"peer_name", "peer_api_url", "peer_version", "protocol_version", "status",
			"last_seen_at", "last_success_at", "online_since", "last_error", "updated_at",
		}),
	}).Create(&row).Error; err != nil {
		s.log.Warn("could not store the peer status", "peer", node.NodeID, "error", err)
		return
	}

	// It answered, so its node row is refreshed too (Sweep keeps owning status).
	s.notePeerSeen(ctx, node.NodeID)

	// Logged on a transition only, so a healthy cluster stays quiet.
	if previous.Status != status {
		if status == models.PeerStatusIncompatible {
			s.log.Warn("peer speaks a different protocol, synchronisation with it is off",
				"peer", node.NodeID, "detail", note)
		} else {
			s.log.Info("peer reachable", "peer", node.NodeID, "version", response.Version)
		}
	}

	// The peer's registry is how a node added AFTER this one joined becomes visible
	// here: the membership is otherwise only known from the join handshake (§22.18),
	// so a node that joined before the newest member would never ping it, pull from
	// it or count its vote — a silent partition that looks healthy on both
	// dashboards. Only a compatible peer teaches: a mismatched build is not a source
	// of truth about the cluster.
	if status == models.PeerStatusOnline {
		s.learnPeers(ctx, response.Nodes)
	}
}

// recordPeerFailure stores a failed ping.
//
// It deliberately leaves nodes.last_heartbeat alone: Sweep ages it out with the
// documented thresholds (60 s degraded, 120 s offline), so a single failed ping
// never flaps the peer status or restarts the settle timer prematurely.
func (s *ClusterService) recordPeerFailure(ctx context.Context, nodeID string, cause error) {
	now := time.Now().UTC()
	previous := s.loadPeerRow(ctx, nodeID)

	updates := map[string]any{
		"status":        models.PeerStatusError,
		"last_error":    truncateForLog(cause.Error(), 500),
		"last_error_at": now,
		// The settle timer restarts when the peer comes back.
		"online_since": nil,
		"updated_at":   now,
	}
	if err := s.db.WithContext(ctx).Model(&models.SyncPeer{}).
		Where("peer_node_id = ?", nodeID).Updates(updates).Error; err != nil {
		s.log.Warn("could not store the peer failure", "peer", nodeID, "error", err)
		return
	}
	if previous.Status != models.PeerStatusError {
		s.log.Warn("peer unreachable", "peer", nodeID, "error", cause)
	}
}

// loadPeerRow reads the local row of a peer, returning a zero row when there is
// none yet (first ping) instead of failing.
func (s *ClusterService) loadPeerRow(ctx context.Context, nodeID string) models.SyncPeer {
	var row models.SyncPeer
	if err := s.db.WithContext(ctx).Where("peer_node_id = ?", nodeID).First(&row).Error; err != nil {
		if err != gorm.ErrRecordNotFound {
			s.log.Warn("could not read the peer row", "peer", nodeID, "error", err)
		}
		return models.SyncPeer{}
	}
	return row
}

// peerURL joins the base URL of a peer with an endpoint path.
//
// The base goes through the same validator as the join flow: it must look like
// the URL of a node, so a signed request (which carries the cluster key inside
// the HMAC input) can never be pointed at gopher://, a URL with credentials or a
// relay service.
func peerURL(base, path string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(base), "/")
	if trimmed == "" {
		return "", fmt.Errorf("the peer has no api_url")
	}
	if !clusterPrimaryURL.MatchString(trimmed) {
		return "", fmt.Errorf("invalid peer api_url %q: expected http(s)://host[:port][/path]", base)
	}
	return trimmed + path, nil
}

// clipForColumn shortens a value that is about to be written to a column with a
// fixed size, returning the fallback when there is nothing left. It cuts on runes
// so the value stays valid UTF-8.
func clipForColumn(value string, limit int, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	runes := []rune(value)
	if len(runes) > limit {
		value = string(runes[:limit])
	}
	return value
}

// truncateForLog shortens a message to fit a column or a log line, on rune
// boundaries so the result stays valid UTF-8.
func truncateForLog(value string, limit int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

// PeerKnown reports whether this node knows how to reach another node.
func (s *ClusterService) PeerKnown(ctx context.Context, nodeID string) bool {
	_, ok, err := s.peerByID(ctx, nodeID)
	return err == nil && ok
}

// PeerGet performs a signed GET against another node and decodes the answer.
//
// It is the outbound half of the peer API for the callers that are not the
// synchronisation loop itself (today: the hardware history of a system owned by
// another node). The signature, the timeout and the URL validation are the ones
// every peer call already uses, so a new endpoint cannot come with a weaker one.
func (s *ClusterService) PeerGet(ctx context.Context, nodeID, path, query string, out any) error {
	node, ok, err := s.peerByID(ctx, nodeID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("node %q is not registered", nodeID)
	}
	return s.peerRequest(ctx, node, path, query, out)
}
