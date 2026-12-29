package services

import (
	"testing"
	"time"

	"github.com/ivancarlosti/up/internal/models"
)

// TestBuildStatusHistoryTransitionsAndIncidents pins the folding of heartbeats
// into the up/down transitions and incidents of the detail page and the report:
// consecutive checks of the same status collapse into one run, a recovery
// closes the incident with its duration and failed check count, and an outage
// still open at the end of the period is reported as ongoing.
func TestBuildStatusHistoryTransitionsAndIncidents(t *testing.T) {
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	minute := func(n int) time.Time { return base.Add(time.Duration(n) * time.Minute) }
	points := []statusPoint{
		{ID: 1, Status: models.StatusUp, CreatedAt: minute(0)},
		{ID: 2, Status: models.StatusUp, CreatedAt: minute(1)},
		{ID: 3, Status: models.StatusDown, CreatedAt: minute(2)},
		{ID: 4, Status: models.StatusDown, CreatedAt: minute(3)},
		{ID: 5, Status: models.StatusDown, CreatedAt: minute(4)},
		{ID: 6, Status: models.StatusUp, CreatedAt: minute(5)},
		{ID: 7, Status: models.StatusUp, CreatedAt: minute(6)},
		{ID: 8, Status: models.StatusDown, CreatedAt: minute(7)},
	}

	got := buildStatusHistory(points, minute(0), minute(8))
	if len(got.transitions) != 3 {
		t.Fatalf("%d transitions, want 3", len(got.transitions))
	}
	first := got.transitions[0]
	if first.transition.From != "up" || first.transition.To != "down" || first.transition.Checks != 2 ||
		first.transition.DurationSeconds != 120 || first.heartbeatID != 3 {
		t.Errorf("first transition = %+v (id %d), want up->down after 2 checks / 120s", first.transition, first.heartbeatID)
	}
	second := got.transitions[1]
	if second.transition.From != "down" || second.transition.To != "up" || second.transition.Checks != 3 ||
		second.transition.DurationSeconds != 180 || second.heartbeatID != 6 {
		t.Errorf("recovery transition = %+v (id %d), want down->up after 3 failed checks / 180s", second.transition, second.heartbeatID)
	}
	if len(got.incidents) != 2 {
		t.Fatalf("%d incidents, want 2", len(got.incidents))
	}
	firstIncident := got.incidents[0].incident
	if firstIncident.Ongoing || firstIncident.RecoveredAt == nil || firstIncident.FailedChecks != 3 ||
		firstIncident.DurationSeconds != 180 {
		t.Errorf("first incident = %+v, want recovered after 3 failed checks / 180s", firstIncident)
	}
	openIncident := got.incidents[1].incident
	if !openIncident.Ongoing || openIncident.RecoveredAt != nil || openIncident.FailedChecks != 1 ||
		openIncident.DurationSeconds != 60 {
		t.Errorf("ongoing incident = %+v, want open for 60s with one failed check", openIncident)
	}
	if got.summary.Transitions != 3 || got.summary.Outages != 2 || got.summary.FailedChecks != 4 ||
		got.summary.DowntimeSeconds != 240 || got.summary.LongestOutageSeconds != 180 ||
		got.summary.AverageRecoverySeconds != 180 || got.summary.Checks != 8 {
		t.Errorf("summary = %+v", got.summary)
	}
	if got.currentStatus != "down" || got.currentSince == nil || !got.currentSince.Equal(minute(7)) {
		t.Errorf("current = %q since %v, want down since %s", got.currentStatus, got.currentSince, minute(7))
	}
	if len(got.timeline) != reportTimelineSlots {
		t.Fatalf("timeline has %d slots, want %d", len(got.timeline), reportTimelineSlots)
	}
	hasDown := false
	for _, slot := range got.timeline {
		if slot.Status == "down" {
			hasDown = true
			break
		}
	}
	if !hasDown {
		t.Error("the timeline must mark the slots that saw a failed check as down")
	}
}

// TestBuildStatusHistoryStartsDownAndIgnoresNonUpDown checks the two edge cases
// of the state machine: an outage that was already in progress at the first
// heartbeat still has a start, and pending/maintenance checks never open an
// up/down transition on their own.
func TestBuildStatusHistoryStartsDownAndIgnoresNonUpDown(t *testing.T) {
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	minute := func(n int) time.Time { return base.Add(time.Duration(n) * time.Minute) }
	points := []statusPoint{
		{ID: 10, Status: models.StatusDown, CreatedAt: minute(0)},
		{ID: 11, Status: models.StatusDown, CreatedAt: minute(1)},
		{ID: 12, Status: models.StatusPending, CreatedAt: minute(2)},
		{ID: 13, Status: models.StatusMaintenance, CreatedAt: minute(3)},
		{ID: 14, Status: models.StatusUp, CreatedAt: minute(4)},
	}

	got := buildStatusHistory(points, minute(0), minute(5))
	if len(got.transitions) != 1 {
		t.Fatalf("%d transitions, want 1 (down -> up)", len(got.transitions))
	}
	transition := got.transitions[0].transition
	if transition.From != "down" || transition.To != "up" || transition.PreviousSince != minute(0) ||
		transition.DurationSeconds != 240 || transition.Checks != 2 {
		t.Errorf("transition = %+v", transition)
	}
	if len(got.incidents) != 1 || got.incidents[0].incident.StartedAt != minute(0) ||
		got.incidents[0].incident.DurationSeconds != 240 || got.incidents[0].incident.FailedChecks != 2 {
		t.Errorf("incident = %+v", got.incidents)
	}
	if got.summary.Checks != 5 {
		t.Errorf("checks = %d, want 5 (every check counts toward the summary)", got.summary.Checks)
	}
	if got.currentStatus != "up" || got.currentSince == nil || !got.currentSince.Equal(minute(4)) {
		t.Errorf("current = %q since %v, want up since %s", got.currentStatus, got.currentSince, minute(4))
	}
}

// TestBuildStatusHistoryEmpty pins the empty period: no transitions, no
// incidents, no current status and no timeline to draw.
func TestBuildStatusHistoryEmpty(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	got := buildStatusHistory(nil, now.Add(-time.Hour), now)
	if len(got.transitions) != 0 || len(got.incidents) != 0 || got.currentStatus != "" ||
		got.currentSince != nil || got.timeline != nil {
		t.Errorf("empty history = %+v", got)
	}
	if got.summary != (models.TransitionSummary{}) {
		t.Errorf("empty summary = %+v", got.summary)
	}
}

// TestStatusHistoryBuilderRuns pins the run-based fold the database query feeds:
// the same sequence of heartbeats reduced to consecutive runs must produce the
// same transitions, incidents and summary as the one-by-one entry point.
func TestStatusHistoryBuilderRuns(t *testing.T) {
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	minute := func(n int) time.Time { return base.Add(time.Duration(n) * time.Minute) }
	points := []statusPoint{
		{ID: 1, Status: models.StatusUp, CreatedAt: minute(0)},
		{ID: 2, Status: models.StatusUp, CreatedAt: minute(1)},
		{ID: 3, Status: models.StatusDown, CreatedAt: minute(2)},
		{ID: 4, Status: models.StatusDown, CreatedAt: minute(3)},
		{ID: 5, Status: models.StatusDown, CreatedAt: minute(4)},
		{ID: 6, Status: models.StatusUp, CreatedAt: minute(5)},
		{ID: 7, Status: models.StatusDown, CreatedAt: minute(6)},
	}
	fromPoints := buildStatusHistory(points, minute(0), minute(8))

	builder := newStatusHistoryBuilder(minute(0), minute(8))
	builder.addRun(statusRun{Status: models.StatusUp, StartedAt: minute(0), LastAt: minute(1), Checks: 2, FirstID: 1})
	builder.addRun(statusRun{Status: models.StatusDown, StartedAt: minute(2), LastAt: minute(4), Checks: 3, FirstID: 3})
	builder.addRun(statusRun{Status: models.StatusUp, StartedAt: minute(5), LastAt: minute(5), Checks: 1, FirstID: 6})
	builder.addRun(statusRun{Status: models.StatusDown, StartedAt: minute(6), LastAt: minute(6), Checks: 1, FirstID: 7})
	fromRuns := builder.finish()

	if len(fromRuns.transitions) != len(fromPoints.transitions) || len(fromRuns.incidents) != len(fromPoints.incidents) {
		t.Fatalf("runs produced %d transitions / %d incidents, points %d / %d",
			len(fromRuns.transitions), len(fromRuns.incidents), len(fromPoints.transitions), len(fromPoints.incidents))
	}
	for i := range fromPoints.transitions {
		if fromRuns.transitions[i].transition != fromPoints.transitions[i].transition ||
			fromRuns.transitions[i].heartbeatID != fromPoints.transitions[i].heartbeatID {
			t.Errorf("transition %d differs: runs=%+v points=%+v", i, fromRuns.transitions[i], fromPoints.transitions[i])
		}
	}
	if fromRuns.summary != fromPoints.summary {
		t.Errorf("summary differs: runs=%+v points=%+v", fromRuns.summary, fromPoints.summary)
	}
	if fromRuns.currentStatus != fromPoints.currentStatus ||
		(fromRuns.currentSince != nil) != (fromPoints.currentSince != nil) ||
		(fromRuns.currentSince != nil && !fromRuns.currentSince.Equal(*fromPoints.currentSince)) {
		t.Errorf("current differs: runs=%q/%v points=%q/%v",
			fromRuns.currentStatus, fromRuns.currentSince, fromPoints.currentStatus, fromPoints.currentSince)
	}
}
