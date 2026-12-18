package models

import (
	"encoding/json"
	"time"
)

// SystemPoint is one point of a hardware chart.
//
// The rows are downsampled when they are read: a 30 day chart asks for one point
// every two hours, so the payload never depends on how much history exists and
// the browser never renders 43 000 points. Its fields are the averages (or the
// maxima, for the values where a peak is what matters) of the bucket.
type SystemPoint struct {
	CreatedAt   time.Time `json:"created_at"`
	CPU         float64   `json:"cpu"`
	MemPct      float64   `json:"mem_pct"`
	MemUsed     uint64    `json:"mem_used"`
	MemTotal    uint64    `json:"mem_total"`
	SwapPct     float64   `json:"swap_pct"`
	DiskPct     float64   `json:"disk_pct"`
	DiskUsed    uint64    `json:"disk_used"`
	DiskTotal   uint64    `json:"disk_total"`
	NetSent     uint64    `json:"net_sent"`
	NetRecv     uint64    `json:"net_recv"`
	DiskRead    uint64    `json:"disk_read"`
	DiskWrite   uint64    `json:"disk_write"`
	LoadAvg     float64   `json:"load_avg"`
	GpuPct      float64   `json:"gpu_pct"`
	Temperature float64   `json:"temperature"`
	Uptime      uint64    `json:"uptime"`
	Containers  int       `json:"containers"`
}

// ContainerPoint is one point of a container chart.
type ContainerPoint struct {
	CreatedAt time.Time `json:"created_at"`
	CPU       float64   `json:"cpu"`
	MemMB     float64   `json:"mem_mb"`
	NetSent   uint64    `json:"net_sent"`
	NetRecv   uint64    `json:"net_recv"`
}

// ContainerRow is one row of the "all containers" page: the snapshot of a
// container plus the name of the system it runs on.
//
// The two extra fields are filled by the SELECT of AllContainers, so they carry
// no `gorm:"-"` (which would tell GORM to skip the column and leave them empty).
type ContainerRow struct {
	SystemContainer
	SystemName string `json:"system_name"`
	SystemUUID string `json:"system_uuid,omitempty"`
}

// SystemHistory is everything the detail page needs in one answer.
//
// It is one payload instead of four because the four are always rendered
// together: four round trips would let the charts disagree with the container
// list for as long as the slowest of them takes.
type SystemHistory struct {
	System     System            `json:"system"`
	Metrics    []SystemPoint     `json:"metrics"`
	Containers []SystemContainer `json:"containers"`
	Smart      json.RawMessage   `json:"smart,omitempty"`
	SmartAt    *time.Time        `json:"smart_at,omitempty"`
	SmartOK    bool              `json:"smart_complete"`
	// ContainerSeries is only filled for a specific container (the detail of one
	// container), so the "all containers" page stays small.
	ContainerSeries []ContainerPoint `json:"container_series,omitempty"`
	// Remote is true when the answer came from the node that owns the agent,
	// instead of from this node's own database.
	Remote bool `json:"remote,omitempty"`
}

// SystemObservation is what ONE node knows about ONE machine right now.
//
// It is the read side of the hardware monitoring in federated mode: the samples
// and the identity of a machine belong to the node that holds its agent
// connection, and every other node asks for this instead of replicating the per
// minute rows (docs/hardware-monitoring.md). It carries observations only - the
// name, the host note, the token and the enabled flag are configuration and stay
// on the node the operator edited them on.
type SystemObservation struct {
	UUID string `json:"uuid"`
	// Owned is true while this node holds a live lease for the agent AND has the
	// socket: it is the node that actually talks to the machine.
	Owned bool `json:"owned"`

	Hostname      string     `json:"hostname,omitempty"`
	OSName        string     `json:"os_name,omitempty"`
	Kernel        string     `json:"kernel,omitempty"`
	Arch          string     `json:"arch,omitempty"`
	CPUModel      string     `json:"cpu_model,omitempty"`
	Cores         int        `json:"cores,omitempty"`
	Threads       int        `json:"threads,omitempty"`
	MemoryTotal   uint64     `json:"memory_total,omitempty"`
	AgentVersion  string     `json:"agent_version,omitempty"`
	SmartInterval int        `json:"smart_interval,omitempty"`
	Uptime        uint64     `json:"uptime"`
	LastSampleAt  *time.Time `json:"last_sample_at,omitempty"`
	LastSeenAt    *time.Time `json:"last_seen_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	// Latest is the last stored sample, so a node that does not own the system
	// can render the CPU/memory/disk of the listing without its own history.
	Latest *SystemMetric `json:"latest,omitempty"`
}

// SystemObservationResponse is the wire form of GET
// /api/cluster/sync/systems/observations: every machine this node has seen.
type SystemObservationResponse struct {
	ProtocolVersion int                 `json:"protocol_version"`
	NodeID          string              `json:"node_id"`
	NodeName        string              `json:"node_name"`
	Systems         []SystemObservation `json:"systems"`
}

// SystemSeriesResponse is the wire form of a history read across the cluster.
//
// It is served by the node that owns the agent connection and consumed by the
// nodes that do not (docs/hardware-monitoring.md): the samples stay local to the
// owner, exactly like the heartbeat stream, and a peer reads them instead of
// replicating them.
type SystemSeriesResponse struct {
	ProtocolVersion int               `json:"protocol_version"`
	UUID            string            `json:"uuid"`
	Hours           int               `json:"hours"`
	Metrics         []SystemPoint     `json:"metrics"`
	Containers      []SystemContainer `json:"containers"`
	Smart           json.RawMessage   `json:"smart,omitempty"`
	SmartAt         *time.Time        `json:"smart_at,omitempty"`
	SmartOK         bool              `json:"smart_complete"`
	// System carries the identity the owner sees (hostname, cores, agent
	// version), which the peers do not have: it is an observation of the machine,
	// not configuration.
	System *System `json:"system,omitempty"`
}
