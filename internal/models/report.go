package models

import "time"

// StatusTransition is one up<->down change observed in the heartbeat history of
// a monitor. It is the detailed event the single monitor page and the exported
// report show instead of a feed that repeats the same status on every check.
//
// PreviousSince is when the status the monitor is leaving began, DurationSeconds
// is how long it lasted and Checks is how many heartbeats of that status were
// recorded in the run. On a down -> up transition those three fields describe
// the outage that just ended (its start, its length and the failed checks).
type StatusTransition struct {
	From            string    `json:"from"`
	To              string    `json:"to"`
	At              time.Time `json:"at"`
	PreviousSince   time.Time `json:"previous_since"`
	DurationSeconds int64     `json:"duration_seconds"`
	Checks          int64     `json:"checks"`
	LatencyMS       int64     `json:"latency_ms"`
	StatusCode      int       `json:"status_code"`
	Message         string    `json:"message"`
	NodeID          string    `json:"node_id"`
}

// IncidentFailure aggregates the failed checks of one incident by message and
// status code, so the report can show what actually failed without printing
// every heartbeat of a long outage.
type IncidentFailure struct {
	Message    string    `json:"message"`
	StatusCode int       `json:"status_code"`
	Count      int64     `json:"count"`
	FirstAt    time.Time `json:"first_at"`
	LastAt     time.Time `json:"last_at"`
}

// MonitorIncident is one down period observed in the heartbeat history: from
// the first failed check until the first recovery, or until the end of the
// reported period when it is still open.
type MonitorIncident struct {
	StartedAt          time.Time         `json:"started_at"`
	RecoveredAt        *time.Time        `json:"recovered_at"`
	DurationSeconds    int64             `json:"duration_seconds"`
	Ongoing            bool              `json:"ongoing"`
	FailedChecks       int64             `json:"failed_checks"`
	LatencyMS          int64             `json:"latency_ms"`
	StatusCode         int               `json:"status_code"`
	Message            string            `json:"message"`
	NodeID             string            `json:"node_id"`
	RecoveryLatencyMS  int64             `json:"recovery_latency_ms,omitempty"`
	RecoveryStatusCode int               `json:"recovery_status_code,omitempty"`
	RecoveryMessage    string            `json:"recovery_message,omitempty"`
	RecoveryNodeID     string            `json:"recovery_node_id,omitempty"`
	Failures           []IncidentFailure `json:"failures,omitempty"`
}

// TransitionSummary is the compact reading of a status history: how often the
// monitor changed state, how many outages it had, how long they lasted and how
// many failed checks they produced.
type TransitionSummary struct {
	Transitions            int   `json:"transitions"`
	Outages                int   `json:"outages"`
	DowntimeSeconds        int64 `json:"downtime_seconds"`
	LongestOutageSeconds   int64 `json:"longest_outage_seconds"`
	AverageRecoverySeconds int64 `json:"average_recovery_seconds"`
	FailedChecks           int64 `json:"failed_checks"`
	Checks                 int64 `json:"checks"`
}

// ReportTimelineSlot is one bucket of the compact status timeline drawn at the
// top of the exported report. Status is empty when the bucket saw no heartbeat.
type ReportTimelineSlot struct {
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	Status string    `json:"status"`
}

// MonitorStatusHistory is the payload of GET /api/monitors/:id/transitions and
// the status part of the report export.
type MonitorStatusHistory struct {
	Hours         int                  `json:"hours,omitempty"`
	Since         time.Time            `json:"since"`
	Until         time.Time            `json:"until"`
	CurrentStatus string               `json:"current_status"`
	CurrentSince  *time.Time           `json:"current_since"`
	Summary       TransitionSummary    `json:"summary"`
	Transitions   []StatusTransition   `json:"transitions"`
	Incidents     []MonitorIncident    `json:"incidents"`
	Timeline      []ReportTimelineSlot `json:"timeline,omitempty"`
}

// MonitorReport is the data of the printable report of one monitor over the
// configured heartbeat retention.
type MonitorReport struct {
	RetentionDays int                  `json:"retention_days"`
	Since         time.Time            `json:"since"`
	Until         time.Time            `json:"until"`
	Stats         UptimeStats          `json:"stats"`
	CurrentStatus string               `json:"current_status"`
	CurrentSince  *time.Time           `json:"current_since"`
	Summary       TransitionSummary    `json:"summary"`
	Transitions   []StatusTransition   `json:"transitions"`
	Incidents     []MonitorIncident    `json:"incidents"`
	Timeline      []ReportTimelineSlot `json:"timeline"`
}
