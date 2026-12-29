package services

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"

	"github.com/ivancarlosti/up/internal/models"
)

const (
	// reportTimelineSlots is the number of buckets the compact timeline of the
	// exported report draws over its whole period. One status per slot keeps the
	// bar readable even when the retention spans months (the status bar of the
	// detail page uses the same idea, see planHeartbeatSlots).
	reportTimelineSlots = 120
	// maxIncidentFailures caps the distinct failure messages attached to one
	// incident: a long outage with a changing DNS answer must not turn the report
	// into thousands of rows.
	maxIncidentFailures = 20
	// heartbeatDetailChunk bounds the IN list of the detail lookup of the
	// transition heartbeats.
	heartbeatDetailChunk = 500
)

// statusPoint is the light shape of a heartbeat used to detect status changes:
// it can be read from idx_hb_stats without touching the clustered row, which is
// what keeps a whole retention scan affordable.
type statusPoint struct {
	ID        uint
	Status    models.HeartbeatStatus
	CreatedAt time.Time
	LatencyMS int64
}

type heartbeatDetail struct {
	LatencyMS  int64
	StatusCode int
	Message    string
	NodeID     string
}

type builtTransition struct {
	transition  models.StatusTransition
	heartbeatID uint
}

type builtIncident struct {
	incident            models.MonitorIncident
	startHeartbeatID    uint
	recoveryHeartbeatID uint
}

type builtStatusHistory struct {
	currentStatus string
	currentSince  *time.Time
	summary       models.TransitionSummary
	transitions   []builtTransition // oldest first
	incidents     []builtIncident   // oldest first
	timeline      []models.ReportTimelineSlot
}

// statusHistoryBuilder folds chronological heartbeats into transitions and
// incidents. It is streaming on purpose: the service feeds it row by row from a
// SQL cursor so exporting a long retention never loads every heartbeat into
// memory.
type statusHistoryBuilder struct {
	since time.Time
	until time.Time

	hasStatus    bool
	prevStatus   models.HeartbeatStatus
	prevSince    time.Time
	prevChecks   int64
	openIncident int

	completedDurationSum int64
	completedIncidents   int

	summary     models.TransitionSummary
	transitions []builtTransition
	incidents   []builtIncident

	timeline      []models.ReportTimelineSlot
	timelineRanks []int
	timelineStep  time.Duration
	hasPoints     bool
}

func newStatusHistoryBuilder(since, until time.Time) *statusHistoryBuilder {
	builder := &statusHistoryBuilder{
		since:        since,
		until:        until,
		openIncident: -1,
	}
	if until.After(since) {
		builder.timelineStep = until.Sub(since) / time.Duration(reportTimelineSlots)
	}
	if builder.timelineStep > 0 {
		builder.timeline = make([]models.ReportTimelineSlot, reportTimelineSlots)
		builder.timelineRanks = make([]int, reportTimelineSlots)
		for i := range builder.timeline {
			start := since.Add(time.Duration(i) * builder.timelineStep)
			end := since.Add(time.Duration(i+1) * builder.timelineStep)
			if i == reportTimelineSlots-1 {
				end = until
			}
			builder.timeline[i] = models.ReportTimelineSlot{Start: start, End: end}
		}
	}
	return builder
}

// statusRank orders the statuses inside one timeline slot: a single failed
// check paints the slot as down, exactly like the dashboard heartbeat bars.
func statusRank(status models.HeartbeatStatus) int {
	switch status {
	case models.StatusDown:
		return 4
	case models.StatusPending:
		return 3
	case models.StatusMaintenance:
		return 2
	case models.StatusUp:
		return 1
	default:
		return 0
	}
}

func (b *statusHistoryBuilder) observeTimeline(at time.Time, status models.HeartbeatStatus) {
	if b.timelineStep <= 0 || b.timeline == nil {
		return
	}
	index := int(at.Sub(b.since) / b.timelineStep)
	if index < 0 {
		index = 0
	}
	if index >= len(b.timeline) {
		index = len(b.timeline) - 1
	}
	rank := statusRank(status)
	if rank > b.timelineRanks[index] {
		b.timelineRanks[index] = rank
	}
}

func (b *statusHistoryBuilder) add(point statusPoint) {
	b.hasPoints = true
	b.summary.Checks++
	b.observeTimeline(point.CreatedAt, point.Status)

	// Only up/down checks take part in the status machine: pending and
	// maintenance heartbeats are a different kind of state and must not produce
	// an up/down transition on their own.
	if point.Status != models.StatusUp && point.Status != models.StatusDown {
		return
	}

	if !b.hasStatus {
		b.hasStatus = true
		b.prevStatus = point.Status
		b.prevSince = point.CreatedAt
		b.prevChecks = 1
		if point.Status == models.StatusDown {
			b.incidents = append(b.incidents, builtIncident{
				incident: models.MonitorIncident{
					StartedAt:    point.CreatedAt,
					Ongoing:      true,
					FailedChecks: 1,
				},
				startHeartbeatID: point.ID,
			})
			b.openIncident = len(b.incidents) - 1
		}
		return
	}

	if point.Status == b.prevStatus {
		b.prevChecks++
		if point.Status == models.StatusDown && b.openIncident >= 0 {
			b.incidents[b.openIncident].incident.FailedChecks++
		}
		return
	}

	b.transitions = append(b.transitions, builtTransition{
		transition: models.StatusTransition{
			From:            b.prevStatus.String(),
			To:              point.Status.String(),
			At:              point.CreatedAt,
			PreviousSince:   b.prevSince,
			DurationSeconds: elapsedSeconds(b.prevSince, point.CreatedAt),
			Checks:          b.prevChecks,
		},
		heartbeatID: point.ID,
	})

	switch {
	case b.prevStatus == models.StatusUp && point.Status == models.StatusDown:
		b.incidents = append(b.incidents, builtIncident{
			incident: models.MonitorIncident{
				StartedAt:    point.CreatedAt,
				Ongoing:      true,
				FailedChecks: 1,
			},
			startHeartbeatID: point.ID,
		})
		b.openIncident = len(b.incidents) - 1
	case b.prevStatus == models.StatusDown && point.Status == models.StatusUp && b.openIncident >= 0:
		incident := &b.incidents[b.openIncident]
		recovered := point.CreatedAt
		incident.incident.RecoveredAt = &recovered
		incident.incident.Ongoing = false
		incident.incident.DurationSeconds = elapsedSeconds(incident.incident.StartedAt, recovered)
		incident.recoveryHeartbeatID = point.ID
		b.completedDurationSum += incident.incident.DurationSeconds
		b.completedIncidents++
		b.openIncident = -1
	}

	b.prevStatus = point.Status
	b.prevSince = point.CreatedAt
	b.prevChecks = 1
}

func elapsedSeconds(start, end time.Time) int64 {
	seconds := int64(end.Sub(start).Seconds())
	if seconds < 0 {
		return 0
	}
	return seconds
}

func (b *statusHistoryBuilder) finish() builtStatusHistory {
	out := builtStatusHistory{
		summary:     b.summary,
		transitions: b.transitions,
		incidents:   b.incidents,
	}
	if b.hasStatus {
		out.currentStatus = b.prevStatus.String()
		since := b.prevSince
		out.currentSince = &since
	}

	for i := range out.incidents {
		incident := &out.incidents[i].incident
		if incident.Ongoing && !b.until.IsZero() {
			incident.DurationSeconds = elapsedSeconds(incident.StartedAt, b.until)
		}
		out.summary.FailedChecks += incident.FailedChecks
		out.summary.DowntimeSeconds += incident.DurationSeconds
		if incident.DurationSeconds > out.summary.LongestOutageSeconds {
			out.summary.LongestOutageSeconds = incident.DurationSeconds
		}
	}
	out.summary.Transitions = len(out.transitions)
	out.summary.Outages = len(out.incidents)
	if b.completedIncidents > 0 {
		out.summary.AverageRecoverySeconds = b.completedDurationSum / int64(b.completedIncidents)
	}

	if b.hasPoints && b.timeline != nil {
		out.timeline = b.timeline
		for i, rank := range b.timelineRanks {
			switch rank {
			case 4:
				out.timeline[i].Status = models.StatusDown.String()
			case 3:
				out.timeline[i].Status = models.StatusPending.String()
			case 2:
				out.timeline[i].Status = models.StatusMaintenance.String()
			case 1:
				out.timeline[i].Status = models.StatusUp.String()
			}
		}
	}
	return out
}

// buildStatusHistory is the pure entry point of the folding logic (used by the
// unit tests); the service streams into a builder directly.
func buildStatusHistory(points []statusPoint, since, until time.Time) builtStatusHistory {
	builder := newStatusHistoryBuilder(since, until)
	for _, point := range points {
		builder.add(point)
	}
	return builder.finish()
}

func (b builtStatusHistory) detailIDs() []uint {
	seen := map[uint]bool{}
	ids := make([]uint, 0, len(b.transitions)+2*len(b.incidents))
	add := func(id uint) {
		if id == 0 || seen[id] {
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	for _, transition := range b.transitions {
		add(transition.heartbeatID)
	}
	for _, incident := range b.incidents {
		add(incident.startHeartbeatID)
		add(incident.recoveryHeartbeatID)
	}
	return ids
}

func applyHeartbeatDetails(history *builtStatusHistory, details map[uint]heartbeatDetail) {
	for i := range history.transitions {
		detail, ok := details[history.transitions[i].heartbeatID]
		if !ok {
			continue
		}
		transition := &history.transitions[i].transition
		transition.LatencyMS = detail.LatencyMS
		transition.StatusCode = detail.StatusCode
		transition.Message = detail.Message
		transition.NodeID = detail.NodeID
	}
	for i := range history.incidents {
		incident := &history.incidents[i]
		if detail, ok := details[incident.startHeartbeatID]; ok {
			incident.incident.LatencyMS = detail.LatencyMS
			incident.incident.StatusCode = detail.StatusCode
			incident.incident.Message = detail.Message
			incident.incident.NodeID = detail.NodeID
		}
		if detail, ok := details[incident.recoveryHeartbeatID]; ok {
			incident.incident.RecoveryLatencyMS = detail.LatencyMS
			incident.incident.RecoveryStatusCode = detail.StatusCode
			incident.incident.RecoveryMessage = detail.Message
			incident.incident.RecoveryNodeID = detail.NodeID
		}
	}
}

// Transitions returns the up/down changes and incidents of one monitor over the
// last N hours. It is the payload of the new box of the single monitor page.
func (s *StatsService) Transitions(ctx context.Context, monitorID uint, hours int) (*models.MonitorStatusHistory, error) {
	if hours <= 0 {
		hours = models.DefaultUptimeWindowHours
	}
	until := time.Now().UTC()
	since := until.Add(-time.Duration(hours) * time.Hour)
	history, err := s.statusHistory(ctx, monitorID, since, until, false)
	if err != nil {
		return nil, err
	}
	history.Hours = hours
	return history, nil
}

// Report builds the printable report of one monitor over [since, until]. The
// retention days are carried to the UI so the report names the configured
// period explicitly (0 means the history is kept forever).
func (s *StatsService) Report(ctx context.Context, monitorID uint, since, until time.Time, retentionDays int) (*models.MonitorReport, error) {
	since = queryTime(since)
	until = queryTime(until)
	stats, err := s.WindowRange(ctx, monitorID, since, until)
	if err != nil {
		return nil, err
	}
	history, err := s.statusHistory(ctx, monitorID, since, until, true)
	if err != nil {
		return nil, err
	}
	return &models.MonitorReport{
		RetentionDays: retentionDays,
		Since:         since,
		Until:         until,
		Stats:         *stats,
		CurrentStatus: history.CurrentStatus,
		CurrentSince:  history.CurrentSince,
		Summary:       history.Summary,
		Transitions:   history.Transitions,
		Incidents:     history.Incidents,
		Timeline:      history.Timeline,
	}, nil
}

// OldestHeartbeat returns the timestamp of the oldest heartbeat of a monitor
// (nil when it has none). It answers the report start when the retention is 0
// ("never purge"), where the period is simply all the stored history.
func (s *StatsService) OldestHeartbeat(ctx context.Context, monitorID uint) (*time.Time, error) {
	var oldest sql.NullTime
	if err := s.db.WithContext(ctx).
		Model(&models.Heartbeat{}).
		Where("monitor_id = ?", monitorID).
		Select("MIN(created_at)").
		Scan(&oldest).Error; err != nil {
		return nil, fmt.Errorf("reading the oldest heartbeat: %w", err)
	}
	if !oldest.Valid {
		return nil, nil
	}
	value := oldest.Time
	return &value, nil
}

func (s *StatsService) statusHistory(ctx context.Context, monitorID uint, since, until time.Time, withFailures bool) (*models.MonitorStatusHistory, error) {
	since = queryTime(since)
	until = queryTime(until)
	builder := newStatusHistoryBuilder(since, until)

	// The ORDER BY deliberately leaves out the id tie-break: idx_hb_stats is
	// (monitor_id, created_at, status, latency_ms, id), so ordering by created_at
	// alone streams straight from the covering index. Adding id forced a
	// filesort over the whole retention (millions of rows on high-frequency
	// monitors) before the first row reached Go, which hit the driver read
	// timeout and failed the report with a 500.
	query := `
		SELECT id, status, created_at, latency_ms
		FROM heartbeats
		WHERE monitor_id = ? AND created_at >= ? AND created_at <= ?
		ORDER BY created_at ASC`
	rows, err := s.db.WithContext(ctx).Raw(query, monitorID, since, until).Rows()
	if err != nil {
		return nil, fmt.Errorf("reading the heartbeat history: %w", err)
	}
	for rows.Next() {
		var (
			point     statusPoint
			status    int
			createdAt sql.NullTime
			latency   sql.NullInt64
		)
		if err := rows.Scan(&point.ID, &status, &createdAt, &latency); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scanning the heartbeat history: %w", err)
		}
		if !createdAt.Valid {
			continue
		}
		point.Status = models.HeartbeatStatus(status)
		point.CreatedAt = createdAt.Time
		// latency_ms is nullable in the schema (older rows and some legacy
		// imports carry NULL): a direct Scan into int64 used to fail the whole
		// report on such a row.
		point.LatencyMS = latency.Int64
		builder.add(point)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("reading the heartbeat history: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing the heartbeat history: %w", err)
	}

	built := builder.finish()
	details, err := s.heartbeatDetails(ctx, built.detailIDs())
	if err != nil {
		return nil, err
	}
	applyHeartbeatDetails(&built, details)
	if withFailures && len(built.incidents) > 0 {
		if err := s.attachIncidentFailures(ctx, monitorID, since, until, built.incidents); err != nil {
			return nil, err
		}
	}

	transitions := make([]models.StatusTransition, len(built.transitions))
	for i := range built.transitions {
		transitions[len(built.transitions)-1-i] = built.transitions[i].transition
	}
	incidents := make([]models.MonitorIncident, len(built.incidents))
	for i := range built.incidents {
		incidents[len(built.incidents)-1-i] = built.incidents[i].incident
	}
	return &models.MonitorStatusHistory{
		Since:         since,
		Until:         until,
		CurrentStatus: built.currentStatus,
		CurrentSince:  built.currentSince,
		Summary:       built.summary,
		Transitions:   transitions,
		Incidents:     incidents,
		Timeline:      built.timeline,
	}, nil
}

func (s *StatsService) heartbeatDetails(ctx context.Context, ids []uint) (map[uint]heartbeatDetail, error) {
	out := make(map[uint]heartbeatDetail, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	type detailRow struct {
		ID         uint           `gorm:"column:id"`
		LatencyMS  sql.NullInt64  `gorm:"column:latency_ms"`
		StatusCode sql.NullInt64  `gorm:"column:status_code"`
		Message    sql.NullString `gorm:"column:message"`
		NodeID     sql.NullString `gorm:"column:node_id"`
	}
	for start := 0; start < len(ids); start += heartbeatDetailChunk {
		end := start + heartbeatDetailChunk
		if end > len(ids) {
			end = len(ids)
		}
		var rows []detailRow
		if err := s.db.WithContext(ctx).Raw(
			`SELECT id, latency_ms, status_code, message, node_id FROM heartbeats WHERE id IN ?`,
			ids[start:end],
		).Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("loading the transition heartbeats: %w", err)
		}
		for _, row := range rows {
			out[row.ID] = heartbeatDetail{
				LatencyMS:  row.LatencyMS.Int64,
				StatusCode: int(row.StatusCode.Int64),
				Message:    row.Message.String,
				NodeID:     row.NodeID.String,
			}
		}
	}
	return out, nil
}

type failureAccumulator struct {
	failures []models.IncidentFailure
	index    map[string]int
}

// attachIncidentFailures streams the down heartbeats of the period and folds
// them into the incident they belong to, grouping by message and status code.
func (s *StatsService) attachIncidentFailures(ctx context.Context, monitorID uint, since, until time.Time, incidents []builtIncident) error {
	// Same index order as statusHistory: no id tie-break, so the query walks
	// idx_hb_stats in order instead of sorting the failed checks of the period.
	query := `
		SELECT created_at, status_code, message
		FROM heartbeats
		WHERE monitor_id = ? AND created_at >= ? AND created_at <= ? AND status = ?
		ORDER BY created_at ASC`
	rows, err := s.db.WithContext(ctx).Raw(query, monitorID, since, until, int(models.StatusDown)).Rows()
	if err != nil {
		return fmt.Errorf("reading the failed checks: %w", err)
	}
	defer rows.Close()

	accumulators := make([]failureAccumulator, len(incidents))
	for i := range accumulators {
		accumulators[i].index = map[string]int{}
	}
	incidentIndex := 0
	for rows.Next() {
		var (
			at         sql.NullTime
			statusCode sql.NullInt64
			message    sql.NullString
		)
		if err := rows.Scan(&at, &statusCode, &message); err != nil {
			return fmt.Errorf("scanning the failed checks: %w", err)
		}
		if !at.Valid {
			continue
		}
		atTime := at.Time
		code := int(statusCode.Int64)
		text := message.String
		for incidentIndex < len(incidents) {
			recovered := incidents[incidentIndex].incident.RecoveredAt
			if recovered != nil && !atTime.Before(*recovered) {
				incidentIndex++
				continue
			}
			break
		}
		if incidentIndex >= len(incidents) {
			break
		}
		incident := &incidents[incidentIndex].incident
		if atTime.Before(incident.StartedAt) {
			continue
		}
		key := fmt.Sprintf("%d\x00%s", code, text)
		accumulator := &accumulators[incidentIndex]
		index, ok := accumulator.index[key]
		if !ok {
			accumulator.index[key] = len(accumulator.failures)
			accumulator.failures = append(accumulator.failures, models.IncidentFailure{
				Message:    text,
				StatusCode: code,
				Count:      1,
				FirstAt:    atTime,
				LastAt:     atTime,
			})
			continue
		}
		failure := &accumulator.failures[index]
		failure.Count++
		if atTime.Before(failure.FirstAt) {
			failure.FirstAt = atTime
		}
		if atTime.After(failure.LastAt) {
			failure.LastAt = atTime
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("reading the failed checks: %w", err)
	}

	for i := range incidents {
		failures := accumulators[i].failures
		sort.SliceStable(failures, func(a, b int) bool {
			if failures[a].Count != failures[b].Count {
				return failures[a].Count > failures[b].Count
			}
			return failures[a].FirstAt.Before(failures[b].FirstAt)
		})
		if len(failures) > maxIncidentFailures {
			failures = failures[:maxIncidentFailures]
		}
		incidents[i].incident.Failures = failures
	}
	return nil
}
