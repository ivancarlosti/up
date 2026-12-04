package services

import (
	"context"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/ivancarlosti/up/internal/models"
)

// observationTTL is how long the observations read from the peers are reused.
//
// One refresh of the Systems page asks for the listing, the overview and the
// counters in three requests, and a detail page asks again: without a cache that
// is three fan outs for the same answer. Five seconds is shorter than the one
// minute sample interval, so it can never serve a value the normal refresh would
// not serve as well.
const observationTTL = 5 * time.Second

// observationCache memoises the last fan out to the peers.
type observationCache struct {
	mu     sync.Mutex
	at     time.Time
	byUUID map[string]peerObservation
}

// peerObservation is one machine as a peer reported it, with the identity of the
// node that answered.
type peerObservation struct {
	models.SystemObservation
	NodeID   string
	NodeName string
}

// federated reports whether this node has to read hardware data from its peers.
func (s *SystemService) federated() bool {
	return s.cluster != nil && s.cluster.Federated()
}

// peerObservations returns what every reachable peer knows about the machines it
// has seen, keyed by uuid.
//
// It is a fan out and not a lookup because a node cannot know which peer owns
// which machine: the lease lives on the owner's database (system_leases is not a
// synchronised entity), so asking is how ownership is discovered. A peer that
// does not answer is logged and skipped - the page still renders with the local
// knowledge, which is exactly what a node does on its own.
func (s *SystemService) peerObservations(ctx context.Context) map[string]peerObservation {
	if !s.federated() {
		return nil
	}
	now := time.Now().UTC()
	if cached, ok := s.cachedObservations(now); ok {
		return cached
	}
	nodes, err := s.cluster.peerTargets(ctx)
	if err != nil {
		s.log.Warn("could not list the peers to read the systems from", "error", err)
		return nil
	}
	if len(nodes) == 0 {
		return nil
	}

	var mu sync.Mutex
	merged := make(map[string]peerObservation)
	group, groupCtx := errgroup.WithContext(ctx)
	for _, node := range nodes {
		group.Go(func() error {
			var response models.SystemObservationResponse
			if err := s.cluster.peerRequest(groupCtx, node, "/api/cluster/sync/systems/observations", "", &response); err != nil {
				s.log.Warn("could not read the systems of a peer", "peer", node.NodeID, "error", err)
				return nil
			}
			name := response.NodeName
			if name == "" {
				name = node.Name
			}
			mu.Lock()
			defer mu.Unlock()
			for _, observation := range response.Systems {
				if observation.UUID == "" {
					continue
				}
				if current, seen := merged[observation.UUID]; seen &&
					!preferObservation(observation, current.SystemObservation) {
					continue
				}
				merged[observation.UUID] = peerObservation{
					SystemObservation: observation,
					NodeID:            node.NodeID,
					NodeName:          name,
				}
			}
			return nil
		})
	}
	// A peer that did not answer has already been logged: it must not fail a page
	// that can still be rendered with the data of the other nodes.
	_ = group.Wait()
	s.storeObservations(now, merged)
	return merged
}

// cachedObservations returns the last fan out while it is still fresh.
//
// The map is replaced, never mutated after it is stored, so a caller holding the
// previous one keeps reading a consistent snapshot.
func (s *SystemService) cachedObservations(now time.Time) (map[string]peerObservation, bool) {
	s.observations.mu.Lock()
	defer s.observations.mu.Unlock()
	if s.observations.byUUID == nil || now.Sub(s.observations.at) > observationTTL {
		return nil, false
	}
	return s.observations.byUUID, true
}

// storeObservations records the answer of a fan out.
func (s *SystemService) storeObservations(at time.Time, byUUID map[string]peerObservation) {
	s.observations.mu.Lock()
	defer s.observations.mu.Unlock()
	s.observations.at = at
	s.observations.byUUID = byUUID
}

// preferObservation reports whether candidate answers better than current for the
// same machine: the node that holds the socket always wins, and between two nodes
// that only have old rows the freshest sample does.
func preferObservation(candidate, current models.SystemObservation) bool {
	if candidate.Owned != current.Owned {
		return candidate.Owned
	}
	return observationTime(candidate).After(observationTime(current))
}

// observationTime is the moment an observation describes.
func observationTime(observation models.SystemObservation) time.Time {
	if observation.LastSampleAt != nil {
		return *observation.LastSampleAt
	}
	if observation.LastSeenAt != nil {
		return *observation.LastSeenAt
	}
	return time.Time{}
}

// applyObservation copies the observed fields of a peer's answer onto a local
// row.
//
// Name, host note, token, fingerprint, uuid and the enabled flag are deliberately
// not copied: they are configuration, the operator edited them on one node and
// the synchronisation already carries them. Everything copied here is what the
// machine itself reported, which only the node holding its socket knows.
func applyObservation(system *models.System, observation models.SystemObservation) {
	if observation.Hostname != "" {
		system.Hostname = observation.Hostname
	}
	if observation.OSName != "" {
		system.OSName = observation.OSName
	}
	if observation.Kernel != "" {
		system.Kernel = observation.Kernel
	}
	if observation.Arch != "" {
		system.Arch = observation.Arch
	}
	if observation.CPUModel != "" {
		system.CPUModel = observation.CPUModel
	}
	if observation.Cores > 0 {
		system.Cores = observation.Cores
	}
	if observation.Threads > 0 {
		system.Threads = observation.Threads
	}
	if observation.MemoryTotal > 0 {
		system.MemoryTotal = observation.MemoryTotal
	}
	if observation.AgentVersion != "" {
		system.AgentVersion = observation.AgentVersion
	}
	if observation.SmartInterval > 0 {
		system.SmartInterval = observation.SmartInterval
	}
	// Uptime is a point in time like the sample it arrived with: an older
	// observation must not overwrite the uptime of the newer one.
	newest := laterTime(system.LastSampleAt, observation.LastSampleAt)
	if observation.Uptime > 0 && observation.LastSampleAt != nil && newest == observation.LastSampleAt {
		system.Uptime = observation.Uptime
	}
	system.LastSampleAt = newest
	system.LastSeenAt = laterTime(system.LastSeenAt, observation.LastSeenAt)
	// The owner is the only one that can say "no error": a machine that recovered
	// must stop showing the failure of the node that lost it.
	if observation.Owned || observation.LastError != "" {
		system.LastError = observation.LastError
	}
}

// laterTime returns the newest of two optional moments.
func laterTime(current, candidate *time.Time) *time.Time {
	if candidate == nil {
		return current
	}
	if current == nil || candidate.After(*current) {
		return candidate
	}
	return current
}

// observationOwner turns a peer observation into the ownership of a system.
func observationOwner(observation peerObservation) systemOwner {
	return systemOwner{
		NodeID:   observation.NodeID,
		NodeName: observation.NodeName,
		Valid:    true,
	}
}

// mergeOwner picks the ownership to display between the local lease table and
// what the peers report.
//
// The order of the answers: a lease this node holds with a socket open cannot be
// beaten by a peer; then the node that reports Owned (it has the lease and the
// connection); then the local lease even when its node is not reporting (the
// machine may be down while its owner is healthy); and finally the node that
// merely has the freshest samples, so a machine nobody owns is still readable
// somewhere instead of nowhere.
func (s *SystemService) mergeOwner(local systemOwner, observation peerObservation, seen bool) systemOwner {
	if local.NodeID == s.nodeID() && local.Valid {
		return local
	}
	switch {
	case seen && observation.Owned:
		return observationOwner(observation)
	case local.Valid:
		return local
	case seen:
		return observationOwner(observation)
	default:
		return local
	}
}

// systemIdentity is the local half of a peer answer: the numeric id and the name
// a row read from another node maps onto.
type systemIdentity struct {
	ID   uint
	Name string
}

// systemIndex maps the uuid of every system to its local identity.
//
// Every federated read needs it: the numeric ids are per database, so a row read
// from a peer has to be translated before it can be joined with a local one.
func (s *SystemService) systemIndex(ctx context.Context) (map[string]systemIdentity, error) {
	var rows []struct {
		ID   uint
		UUID string
		Name string
	}
	if err := s.db.WithContext(ctx).Model(&models.System{}).
		Select("id", "uuid", "name").Find(&rows).Error; err != nil {
		return nil, ErrInternal(fmt.Errorf("reading the system identities: %w", err))
	}
	out := make(map[string]systemIdentity, len(rows))
	for _, row := range rows {
		out[row.UUID] = systemIdentity{ID: row.ID, Name: row.Name}
	}
	return out, nil
}

// freshSystem returns a copy of the row with the runtime decoration cleared, so
// the decorate that follows reports the merged answer and not a leftover from the
// local read (the lease this node has may be a stale row of a machine that moved).
func freshSystem(view *SystemView) models.System {
	system := view.System
	system.Status = ""
	system.OwnerNode = ""
	system.OwnerNodeName = ""
	system.Connected = false
	return system
}

// ListFederated returns every system with the runtime state as the whole cluster
// sees it.
//
// The configuration of a system is synchronised, so its row is local; what the
// machine reported (identity, uptime, last sample, last error) and who owns it are
// only known by the node holding its socket, and that is what the peers fill in.
func (s *SystemService) ListFederated(ctx context.Context) ([]SystemView, error) {
	views, local, err := s.listViews(ctx)
	if err != nil {
		return nil, err
	}
	observations := s.peerObservations(ctx)
	if len(observations) == 0 {
		return views, nil
	}
	for i := range views {
		observation, seen := observations[views[i].UUID]
		if !seen {
			continue
		}
		system := freshSystem(&views[i])
		applyObservation(&system, observation.SystemObservation)
		owner := s.mergeOwner(local[views[i].ID], observation, true)
		decorated := s.decorate(&system, owner)
		decorated.Alerts = views[i].Alerts
		if owner.NodeID != s.nodeID() {
			// The socket of a remote owner is the only "connected" this node can
			// report truthfully: it cannot see the connection itself.
			decorated.Connected = observation.Owned
		}
		views[i] = decorated
	}
	return views, nil
}

// LatestFederated returns the most recent sample of every machine, wherever it
// was stored.
//
// A machine another node owns has no local row in system_metrics, so the listing
// would render empty CPU/memory/disk cells and count no threshold breaches. The
// peers answer with their last sample and the newest one wins.
func (s *SystemService) LatestFederated(ctx context.Context) ([]models.SystemMetric, error) {
	rows, err := s.Latest(ctx)
	if err != nil {
		return nil, err
	}
	observations := s.peerObservations(ctx)
	if len(observations) == 0 {
		return rows, nil
	}
	index, err := s.systemIndex(ctx)
	if err != nil {
		return nil, err
	}
	position := make(map[uint]int, len(rows))
	for i := range rows {
		position[rows[i].SystemID] = i
	}
	for uuid, observation := range observations {
		if observation.Latest == nil {
			continue
		}
		identity, ok := index[uuid]
		if !ok {
			continue
		}
		sample := *observation.Latest
		sample.SystemID = identity.ID
		if i, seen := position[identity.ID]; seen {
			if !rows[i].CreatedAt.Before(sample.CreatedAt) {
				continue
			}
			rows[i] = sample
			continue
		}
		position[identity.ID] = len(rows)
		rows = append(rows, sample)
	}
	return rows, nil
}

// AllContainersFederated returns every container of every machine, including the
// ones running on a machine another node owns.
func (s *SystemService) AllContainersFederated(ctx context.Context) ([]models.ContainerRow, error) {
	rows, err := s.AllContainers(ctx)
	if err != nil {
		return nil, err
	}
	if !s.federated() {
		return rows, nil
	}
	index, err := s.systemIndex(ctx)
	if err != nil {
		return nil, err
	}
	position := make(map[string]int, len(rows))
	for i := range rows {
		position[containerKey(rows[i].SystemID, rows[i].Name)] = i
	}
	for _, row := range s.peerContainers(ctx) {
		identity, ok := index[row.SystemUUID]
		if !ok {
			continue
		}
		row.SystemID = identity.ID
		row.SystemName = identity.Name
		key := containerKey(row.SystemID, row.Name)
		if i, seen := position[key]; seen {
			if rows[i].UpdatedAt.After(row.UpdatedAt) {
				continue
			}
			rows[i] = row
			continue
		}
		position[key] = len(rows)
		rows = append(rows, row)
	}
	return rows, nil
}

// containerKey identifies a container across databases (the snapshot tables are
// keyed by system and name).
func containerKey(systemID uint, name string) string {
	return fmt.Sprintf("%d/%s", systemID, name)
}

// peerContainers asks every peer for the containers it holds.
func (s *SystemService) peerContainers(ctx context.Context) []models.ContainerRow {
	nodes, err := s.cluster.peerTargets(ctx)
	if err != nil {
		s.log.Warn("could not list the peers to read the containers from", "error", err)
		return nil
	}
	var mu sync.Mutex
	var out []models.ContainerRow
	group, groupCtx := errgroup.WithContext(ctx)
	for _, node := range nodes {
		group.Go(func() error {
			var rows []models.ContainerRow
			if err := s.cluster.peerRequest(groupCtx, node, "/api/cluster/sync/systems/containers", "", &rows); err != nil {
				s.log.Warn("could not read the containers of a peer", "peer", node.NodeID, "error", err)
				return nil
			}
			mu.Lock()
			defer mu.Unlock()
			out = append(out, rows...)
			return nil
		})
	}
	_ = group.Wait()
	return out
}

// SmartFederated returns the stored SMART reports of every machine, including the
// ones another node owns.
func (s *SystemService) SmartFederated(ctx context.Context) ([]SmartReport, error) {
	reports, err := s.Smart(ctx, 0)
	if err != nil {
		return nil, err
	}
	if !s.federated() {
		return reports, nil
	}
	index, err := s.systemIndex(ctx)
	if err != nil {
		return nil, err
	}
	position := make(map[uint]int, len(reports))
	for i := range reports {
		position[reports[i].SystemID] = i
	}
	for _, report := range s.peerSmart(ctx) {
		identity, ok := index[report.SystemUUID]
		if !ok {
			continue
		}
		report.SystemID = identity.ID
		report.SystemName = identity.Name
		if i, seen := position[identity.ID]; seen {
			if reports[i].CollectedAt.After(report.CollectedAt) {
				continue
			}
			reports[i] = report
			continue
		}
		position[identity.ID] = len(reports)
		reports = append(reports, report)
	}
	return reports, nil
}

// peerSmart asks every peer for the SMART reports it holds.
func (s *SystemService) peerSmart(ctx context.Context) []SmartReport {
	nodes, err := s.cluster.peerTargets(ctx)
	if err != nil {
		s.log.Warn("could not list the peers to read the SMART reports from", "error", err)
		return nil
	}
	var mu sync.Mutex
	var out []SmartReport
	group, groupCtx := errgroup.WithContext(ctx)
	for _, node := range nodes {
		group.Go(func() error {
			var reports []SmartReport
			if err := s.cluster.peerRequest(groupCtx, node, "/api/cluster/sync/systems/smart", "", &reports); err != nil {
				s.log.Warn("could not read the SMART reports of a peer", "peer", node.NodeID, "error", err)
				return nil
			}
			mu.Lock()
			defer mu.Unlock()
			out = append(out, reports...)
			return nil
		})
	}
	_ = group.Wait()
	return out
}

// hydrateFederated fills a system view with what the owning peer reports.
//
// Get is a local read on purpose (it also answers the agent handshake, which must
// never wait for a peer), so the detail page asks the peers here: the lease of a
// machine owned by another node is nowhere in this database, and without this the
// page would show an ownerless machine with no charts at all.
func (s *SystemService) hydrateFederated(ctx context.Context, view *SystemView) {
	if !s.federated() {
		return
	}
	if view.OwnerNode == s.nodeID() && view.Connected {
		// This node holds the socket: its own row is the freshest answer there is.
		return
	}
	observation, seen := s.peerObservations(ctx)[view.UUID]
	if !seen {
		return
	}
	local := systemOwner{NodeID: view.OwnerNode, NodeName: view.OwnerNodeName, Valid: view.OwnerNode != ""}
	owner := s.mergeOwner(local, observation, true)
	system := freshSystem(view)
	applyObservation(&system, observation.SystemObservation)
	decorated := s.decorate(&system, owner)
	decorated.Alerts = view.Alerts
	if owner.NodeID != s.nodeID() {
		decorated.Connected = observation.Owned
	}
	*view = decorated
}

// ServeObservations answers GET /api/cluster/sync/systems/observations.
//
// It reports what THIS node knows and nothing else: it never asks its own peers,
// because a fan out that could recurse would turn one slow node into a slow
// cluster (and, with two peers, into a request loop).
func (s *SystemService) ServeObservations(ctx context.Context) (*models.SystemObservationResponse, error) {
	var rows []models.System
	if err := s.db.WithContext(ctx).Order("name ASC").Find(&rows).Error; err != nil {
		return nil, ErrInternal(fmt.Errorf("listing the systems for a peer: %w", err))
	}
	owners, err := s.ownerIndex(ctx)
	if err != nil {
		return nil, err
	}
	latest, err := s.Latest(ctx)
	if err != nil {
		return nil, err
	}
	bySystem := make(map[uint]*models.SystemMetric, len(latest))
	for i := range latest {
		bySystem[latest[i].SystemID] = &latest[i]
	}
	nodeID := s.nodeID()
	systems := make([]models.SystemObservation, 0, len(rows))
	for i := range rows {
		system := &rows[i]
		owner := owners[system.ID]
		owned := owner.Valid && owner.NodeID == nodeID && s.agents.connected(system.ID)
		if system.LastSampleAt == nil && !owned {
			// This node never saw the machine: an empty observation would only
			// overwrite the fresher one of the node that did.
			continue
		}
		systems = append(systems, models.SystemObservation{
			UUID:          system.UUID,
			Owned:         owned,
			Hostname:      system.Hostname,
			OSName:        system.OSName,
			Kernel:        system.Kernel,
			Arch:          system.Arch,
			CPUModel:      system.CPUModel,
			Cores:         system.Cores,
			Threads:       system.Threads,
			MemoryTotal:   system.MemoryTotal,
			AgentVersion:  system.AgentVersion,
			SmartInterval: system.SmartInterval,
			Uptime:        system.Uptime,
			LastSampleAt:  system.LastSampleAt,
			LastSeenAt:    system.LastSeenAt,
			LastError:     system.LastError,
			Latest:        bySystem[system.ID],
		})
	}
	response := &models.SystemObservationResponse{
		ProtocolVersion: models.ProtocolVersion,
		NodeID:          nodeID,
		Systems:         systems,
	}
	if s.cluster != nil {
		response.NodeName = s.cluster.NodeName()
	}
	return response, nil
}

// GetFederated returns one system with the runtime state as the cluster sees it.
//
// Get itself stays a local read (the agent handshake cannot wait for a peer); this
// is the read the API and the detail page use, where the owner of a machine this
// node does not hold is part of the answer.
func (s *SystemService) GetFederated(ctx context.Context, id uint) (*SystemView, error) {
	view, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	s.hydrateFederated(ctx, view)
	return view, nil
}
