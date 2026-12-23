package services

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ivancarlosti/up/internal/config"
	"github.com/ivancarlosti/up/internal/models"
)

// EvaluateAndNotify is the heart of the notification pipeline. It is called by
// the scheduler right after a heartbeat is stored and it:
//
//  1. merges the votes of every online node into a single status;
//  2. compares it with the shared monitor_state row to detect a transition;
//  3. honours the re-notification interval to avoid notification spam;
//  4. applies the notification_sender strategy (PRIMARY_ONLY / ANY_WITH_LOCK);
//  5. dispatches the event and records the outcome.
//
// Because the state row lives in the shared database, two nodes observing the
// same transition produce a single notification.
func (s *ClusterService) EvaluateAndNotify(ctx context.Context, monitorID uint) error {
	var monitor models.Monitor
	if err := s.db.WithContext(ctx).First(&monitor, monitorID).Error; err != nil {
		return err
	}

	status, votes, err := s.Evaluate(ctx, &monitor)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	detail, latency, nodeID, important := s.latestDetail(ctx, monitorID)

	var state models.MonitorState
	err = s.db.WithContext(ctx).First(&state, monitorID).Error
	switch {
	case err == gorm.ErrRecordNotFound:
		state = models.MonitorState{MonitorID: monitorID, Status: models.AggregateUnknown, ChangedAt: now}
	case err != nil:
		return err
	}

	previous := state.Status

	// A heartbeat that is not the monitor's definitive verdict (a manual
	// "check now" that bypassed a retry policy) must not open or close an
	// incident: a single failing probe would alert while the monitor's own
	// policy would still be retrying. It still refreshes the "last check"
	// display and the live badge, and the next scheduled verdict decides what
	// happens to the incident.
	if !important {
		state.LastMessage = detail
		state.LastLatency = latency
		state.LastCheckAt = &now
		state.UpdatedAt = now
		if err := s.saveStateDisplay(ctx, &state); err != nil {
			return err
		}
		if publishStatus(previous, status) {
			s.publish("monitor.status", map[string]any{
				"monitor_id": monitor.ID,
				"status":     status,
				"previous":   previous,
				"changed":    false,
				"votes":      votes,
				"message":    detail,
				"latency_ms": latency,
				"checked_at": now,
			})
		}
		return nil
	}

	transition := previous != "" && previous != models.AggregateUnknown && previous != status

	notify := transition
	if !notify && (status == models.AggregateDown || status == models.AggregateDegraded) &&
		previous != "" && previous != models.AggregateUnknown {
		// The incident is already established and this node is not reporting a change:
		// it may still owe an alert, in two different ways.
		switch {
		case state.NotifiedAt == nil:
			// THIS node has never reported this incident. That is what happens when the
			// duty moves: the previous owner alerted, this one never did, and without this
			// branch the new owner would stay silent for the whole outage — measured in the
			// lab, where the survivor logged nothing after the owner was killed. It also
			// covers a monitor created while it was already failing, which used to stay
			// silent until it recovered and failed again.
			//
			// It cannot become a storm: dispatching sets NotifiedAt, after which the resend
			// rule below takes over.
			notify = true
		default:
			// The owner re-notifies while the monitor keeps the same status, at the
			// larger of the monitor's interval and the largest interval of the linked
			// channels: a channel that asks to repeat more often than its monitor does
			// is finally honoured (models.EffectiveResendInterval).
			notify = shouldResend(monitor.ResendIntervalSeconds, s.channelResendInterval(ctx, monitor.ID), *state.NotifiedAt, now)
		}
	}

	// dispatched is true only when the incident ended up being reported by this
	// node: only then may the notification bookkeeping advance (see
	// stateUpdateColumns).
	dispatched := false
	if notify && s.notifications != nil {
		event, notifiable := notifiableEvent(status)
		if !notifiable {
			// pending / unknown / maintenance: the monitor has no verdict to alert
			// about. The transition is still saved below (and observed by the status
			// pages), but it must not page as a synthetic DOWN or UP.
			s.log.Debug("status transition is not notifiable",
				"monitor_id", monitor.ID, "from", previous, "to", status)
		} else {
			allowed, claimErr := s.claimNotification(ctx, monitor.ID, event)
			if claimErr != nil {
				s.log.Error("could not claim the notification", "monitor_id", monitor.ID, "error", claimErr)
			} else if allowed {
				logs := s.notifications.Dispatch(ctx, &monitor, event, status, detail, latency, nodeID)
				s.log.Info("notification event processed",
					"monitor_id", monitor.ID, "monitor", monitor.Name,
					"from", previous, "to", status, "channels", len(logs))
				// The clock only advances when a channel was actually attempted. With no
				// link, with an inactive channel or with an event the links opted out of,
				// Dispatch returns nothing, and marking the incident as reported would keep
				// it silent for the whole outage: the operator who links a channel while the
				// monitor is down must get the alert on the next check, not never.
				dispatched = len(logs) > 0
				if dispatched {
					state.Notified = status
					state.NotifiedAt = &now
				} else {
					s.log.Warn("no notification channel accepted the event",
						"monitor_id", monitor.ID, "monitor", monitor.Name,
						"from", previous, "to", status, "event", event)
				}
			}
		}
	}

	if previous != status {
		state.ChangedAt = now
		s.log.Info("monitor status changed", "monitor_id", monitor.ID, "monitor", monitor.Name,
			"from", previous, "to", status)
	}
	state.Status = status
	state.LastMessage = detail
	state.LastLatency = latency
	state.LastCheckAt = &now
	state.UpdatedAt = now

	if err := s.saveState(ctx, &state, dispatched); err != nil {
		return err
	}

	// The public status pages watch the same transition. Their incidents are
	// separate from the alert bookkeeping: a page with no channel still owes its
	// subscribers a mail, and a page that is not subscribed costs one indexed
	// lookup here.
	if (transition || (isDownStatus(status) && (previous == "" || previous == models.AggregateUnknown))) && s.subscriptions != nil {
		if err := s.subscriptions.ObserveTransition(ctx, monitorID, previous, status, now); err != nil {
			s.log.Warn("could not update the status page subscription incidents",
				"monitor_id", monitorID, "from", previous, "to", status, "error", err)
		}
	}

	if publishStatus(previous, status) {
		s.publish("monitor.status", map[string]any{
			"monitor_id": monitor.ID,
			"status":     status,
			"previous":   previous,
			"changed":    previous != status,
			"votes":      votes,
			"message":    detail,
			"latency_ms": latency,
			"checked_at": now,
		})
	}
	return nil
}

// publishStatus reports whether the live badge of a monitor has to be told about
// this verdict at all.
//
// The dashboard builds its rows from the listing and only applies the events it
// receives, so an event that repeats the status the page already shows changes
// nothing while costing a message per check: one per check of every monitor, all
// the time (30 events/s at 1822 monitors with a 60 s interval), each one making
// the client re-derive its counters over the whole list. A verdict that differs
// from the stored one is published, and so is the first verdict of a monitor,
// where previous is empty or unknown.
func publishStatus(previous, status models.AggregateStatus) bool {
	return previous != status
}

// claimNotification implements the notification_sender strategy:
//
//	PRIMARY_ONLY : only the primary node is allowed to send.
//	ANY_WITH_LOCK: any node can send, but a unique insert on
//	               (monitor_id, event, bucket) elects a single sender.
func (s *ClusterService) claimNotification(ctx context.Context, monitorID uint, event models.NotificationEvent) (bool, error) {
	return s.claimEvent(ctx, monitorID, event, time.Now().UTC().Unix()/models.NotificationLockWindowSeconds)
}

// channelResendInterval returns the largest re-notification interval configured on
// the channels linked to a monitor, or 0 when it cannot be read.
//
// It is only called on the resend path of EvaluateAndNotify: a transition must not
// pay for an extra query, while an established incident is re-evaluated at most
// once per claim window anyway.
func (s *ClusterService) channelResendInterval(ctx context.Context, monitorID uint) int {
	if s.notifications == nil {
		return 0
	}
	return s.notifications.MaxResendInterval(ctx, monitorID)
}

// ClaimCertificateEvent elects the node that sends a certificate notification.
//
// The bucket is the day (and not the 60 second window used by the status
// events): the reminder is daily, and the unique index of the lock table is what
// keeps a single node sending it when several nodes watch the same certificate.
func (s *ClusterService) ClaimCertificateEvent(ctx context.Context, monitorID uint, event models.NotificationEvent, day int64) (bool, error) {
	return s.claimEvent(ctx, monitorID, event, day)
}

// ClaimExpiryEvent elects the node that sends a domain expiration notification.
// It shares the certificate implementation: both are daily buckets on the same
// lock table (the (monitor_id, event, bucket) unique index keeps them apart).
func (s *ClusterService) ClaimExpiryEvent(ctx context.Context, monitorID uint, event models.NotificationEvent, day int64) (bool, error) {
	return s.claimEvent(ctx, monitorID, event, day)
}

// ClaimDailyJob elects the single node that runs the daily expiry job, using a
// dedicated lock row (monitor_id 0 is not a real monitor). Without it every node
// of a cluster would perform the same registry lookups once a day.
func (s *ClusterService) ClaimDailyJob(ctx context.Context, job string, day int64) (bool, error) {
	return s.claimEvent(ctx, 0, models.NotificationEvent(job), day)
}

// claimEvent implements the sender election for an explicit bucket.
func (s *ClusterService) claimEvent(ctx context.Context, monitorID uint, event models.NotificationEvent, bucket int64) (bool, error) {
	settings, err := s.Settings(ctx)
	if err != nil {
		return false, err
	}
	if s.Federated() {
		return s.claimEventFederated(ctx, monitorID, event, bucket, settings)
	}
	if settings.NotificationSender == models.NotificationSenderPrimaryOnly {
		primary := s.IsPrimary(ctx)
		if !primary {
			s.log.Debug("notification skipped: this node is not the primary", "monitor_id", monitorID)
		}
		return primary, nil
	}

	lock := models.NotificationLock{
		MonitorID: monitorID,
		Event:     event,
		Bucket:    bucket,
		NodeID:    s.cfg.NodeID,
		CreatedAt: time.Now().UTC(),
	}
	result := s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&lock)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 1 {
		return true, nil
	}
	s.log.Debug("notification already dispatched by another node",
		"monitor_id", monitorID, "event", event, "bucket", bucket)
	return false, nil
}

// OwnsMonitorNotification reports whether this node is the one that may send a
// notification (or a status page subscription mail) for a monitor, using the
// same election as the alert path.
//
// The status page mailer asks this before claiming a notice: a subscriber row is
// federated, so every node holds it, and without the election every node would
// mail the same incident.
func (s *ClusterService) OwnsMonitorNotification(ctx context.Context, monitorID uint) (bool, error) {
	settings, err := s.Settings(ctx)
	if err != nil {
		return false, err
	}
	owner, err := s.notificationOwner(ctx, monitorID, settings.NotificationSender)
	if err != nil {
		return false, err
	}
	if owner == "" {
		return false, nil
	}
	return owner == s.cfg.NodeID, nil
}

// claimEventFederated elects the sender from this node's own view and de-duplicates
// locally.
//
// The shared unique index cannot elect anybody without a shared table, so ownership is
// DERIVED: the leader, a rendezvous hash over the monitor uuid, or the node that created
// the monitor. A node that is not the owner returns without writing anything — the
// election must be free of side effects for the nodes that lose it, because they will
// ask again on every evaluation pass.
//
// The owner then keeps its OWN lock row: the table stops being the cluster-wide
// guarantee and becomes a per-node one, which is what stops the owner itself from
// sending twice inside one window.
func (s *ClusterService) claimEventFederated(ctx context.Context, monitorID uint, event models.NotificationEvent, bucket int64, settings *models.ClusterSettings) (bool, error) {
	owner, err := s.notificationOwner(ctx, monitorID, settings.NotificationSender)
	if err != nil {
		return false, err
	}
	if owner == "" {
		// Nobody is settled yet (a cluster that is still starting): nobody alerts, which
		// is the safe direction. The next pass will find an owner.
		s.log.Debug("notification skipped: no settled node to own it", "monitor_id", monitorID)
		return false, nil
	}
	if owner != s.cfg.NodeID {
		s.log.Debug("notification skipped: another node owns this monitor",
			"monitor_id", monitorID, "owner", owner, "this_node", s.cfg.NodeID)
		return false, nil
	}

	lock := models.NotificationLock{
		MonitorID: monitorID,
		Event:     event,
		Bucket:    bucket,
		NodeID:    s.cfg.NodeID,
		CreatedAt: time.Now().UTC(),
	}
	result := s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&lock)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 1 {
		return true, nil
	}
	s.log.Debug("notification already dispatched for this window",
		"monitor_id", monitorID, "event", event, "bucket", bucket)
	return false, nil
}

// notificationOwner decides which node sends for a monitor, from the local view only.
func (s *ClusterService) notificationOwner(ctx context.Context, monitorID uint, strategy models.NotificationSenderStrategy) (string, error) {
	// PRIMARY_ONLY keeps its meaning in both modes: "primary" IS the derived leader when
	// there is no shared row.
	if strategy == models.NotificationSenderPrimaryOnly {
		return s.leaderNodeID(ctx), nil
	}

	candidates := s.settledNodeIDs(ctx)
	if len(candidates) == 0 {
		return "", nil
	}

	switch s.cfg.ClusterNotifyElection {
	case config.NotifyElectionHash:
		identity, err := s.monitorIdentity(ctx, monitorID)
		if err != nil {
			return "", err
		}
		if identity.UUID == "" {
			return candidates[0], nil
		}
		return models.RendezvousOwner(identity.UUID, candidates), nil

	case config.NotifyElectionOrigin:
		identity, err := s.monitorIdentity(ctx, monitorID)
		if err != nil {
			return "", err
		}
		if identity.OriginNodeID == "" {
			return s.leaderNodeID(ctx), nil
		}
		// The origin keeps the duty even while it is down: that is the documented price
		// of this mode (no duplicates from a split view, alerting for its monitors stops
		// while it is away), so there is deliberately no fallback here.
		return identity.OriginNodeID, nil

	default: // leader
		return s.leaderNodeID(ctx), nil
	}
}

// monitorIdentity reads the two fields the election needs from a monitor.
func (s *ClusterService) monitorIdentity(ctx context.Context, monitorID uint) (struct {
	UUID         string
	OriginNodeID string
}, error) {
	var identity struct {
		UUID         string
		OriginNodeID string
	}
	err := s.db.WithContext(ctx).Model(&models.Monitor{}).
		Select("uuid", "origin_node_id").Where("id = ?", monitorID).Scan(&identity).Error
	if err != nil {
		return identity, ErrInternal(err)
	}
	return identity, nil
}

// PurgeExpiredLocks deletes the notification de-duplication rows that no node can
// claim any more.
//
// The unique index keeps the table correct without this; the prune keeps it
// small. It used to grow for the whole life of the deployment: the only delete
// was the one running when a monitor is deleted, so every transition (and every
// re-notification) left a row behind forever.
//
// The cut-off is created_at, never bucket - see
// models.NotificationLockRetentionHours for why.
func (s *ClusterService) PurgeExpiredLocks(ctx context.Context, before time.Time) (int64, error) {
	result := s.db.WithContext(ctx).Where("created_at < ?", before).Delete(&models.NotificationLock{})
	if result.Error != nil {
		return 0, ErrInternal(result.Error)
	}
	return result.RowsAffected, nil
}

// shouldResend tells whether an incident that was already reported owes a new
// alert, now that `now` is later than the moment it was reported.
//
// The effective interval is the larger of the monitor's and of the channel's, so a
// channel configured to repeat more often than its monitor does is honoured (see
// models.EffectiveResendInterval). An interval of 0 means "notify on transitions
// only" and never repeats.
func shouldResend(monitorSeconds, channelSeconds int, notifiedAt, now time.Time) bool {
	interval := models.EffectiveResendInterval(monitorSeconds, channelSeconds)
	return interval > 0 && now.Sub(notifiedAt) >= time.Duration(interval)*time.Second
}

// stateUpdateColumns is the pure core of saveState: it lists the columns the
// upsert refreshes.
//
// The notification bookkeeping (notified, notified_at) is advanced only by the
// node that actually dispatched the notification. Without that distinction the
// loser of a claim writes back the values it read *before* the winner committed:
// with resend_interval_seconds > 0 the resend clock is then rewound and the same
// incident is alerted again earlier than configured.
//
// The rest of the columns stay last-writer-wins: two nodes evaluating the same
// shared votes compute the same aggregated status, so whichever write lands last
// the value is equivalent.
func stateUpdateColumns(dispatched bool) []string {
	columns := []string{
		"status", "changed_at", "last_message", "last_latency", "last_check_at", "updated_at",
	}
	if dispatched {
		columns = append(columns, "notified", "notified_at")
	}
	return columns
}

// saveState upserts the aggregated monitor state.
func (s *ClusterService) saveState(ctx context.Context, state *models.MonitorState, dispatched bool) error {
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "monitor_id"}},
		DoUpdates: clause.AssignmentColumns(stateUpdateColumns(dispatched)),
	}).Create(state).Error
}

// stateDisplayColumns is the subset of the state a heartbeat refreshes when it
// is not a definitive verdict: the "last check" display moves, but the incident
// bookkeeping (status, changed_at, notified*) is left to the policy verdict.
func stateDisplayColumns() []string {
	return []string{"last_message", "last_latency", "last_check_at", "updated_at"}
}

// saveStateDisplay upserts only the display columns of the aggregated monitor
// state, so a manual "check now" shows up in the UI without its non-definitive
// verdict opening or closing an incident.
func (s *ClusterService) saveStateDisplay(ctx context.Context, state *models.MonitorState) error {
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "monitor_id"}},
		DoUpdates: clause.AssignmentColumns(stateDisplayColumns()),
	}).Create(state).Error
}

// latestDetail returns the newest heartbeat details of a monitor, together with
// whether that heartbeat is a definitive verdict (see models.Heartbeat.Important).
// A monitor with no heartbeat reports important=true so the caller keeps its
// normal behavior.
func (s *ClusterService) latestDetail(ctx context.Context, monitorID uint) (string, int64, string, bool) {
	var hb models.Heartbeat
	if err := s.db.WithContext(ctx).
		Where("monitor_id = ?", monitorID).
		Order("id DESC").
		First(&hb).Error; err != nil {
		return "", 0, s.cfg.NodeID, true
	}
	return hb.Message, hb.LatencyMS, hb.NodeID, hb.Important
}

// States returns the aggregated state of every monitor (used by the public API
// and the status pages summary).
func (s *ClusterService) States(ctx context.Context) (map[uint]models.MonitorState, error) {
	var states []models.MonitorState
	if err := s.db.WithContext(ctx).Find(&states).Error; err != nil {
		return nil, ErrInternal(err)
	}
	out := make(map[uint]models.MonitorState, len(states))
	for _, state := range states {
		out[state.MonitorID] = state
	}
	return out, nil
}
