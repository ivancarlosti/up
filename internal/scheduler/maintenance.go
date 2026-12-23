package scheduler

import (
	"context"
	"time"

	"github.com/ivancarlosti/up/internal/models"
)

// StartMaintenance launches the background housekeeping loops:
//
//   - node liveness ping (every 30s) so the cluster knows this node is alive;
//   - node liveness sweep (every 30s) marking late/offline nodes;
//   - worker reconciliation (every SCHEDULER_RECONCILE_SECONDS, default 30s); it
//     compares the running workers with the monitors this node must run, which
//     is how a monitor created on another node starts being checked here;
//   - the expiry job (ticked every minute, run once a day at the configured
//     time): it refreshes the deduplicated TLS certificate and domain
//     registrations with a single lookup per target and sends the reminders that
//     are due (see services.ExpiryService).
//   - the web performance job (ticked every minute too, run once a day at its own
//     configured time): it scores the page of every measuring monitor with the
//     deduplicated target of each run (see services.LighthouseService).
//   - the status page subscription mailer (every 30s): it delivers the due down
//     and recovery mails of the public pages, one elected sender per monitor (see
//     services.StatusPageSubscriptionService).
//   - retention (every 6h): heartbeats when HEARTBEAT_RETENTION_DAYS > 0,
//     notification de-duplication locks always, delivery history when
//     NOTIFICATION_LOG_RETENTION_DAYS > 0.
func (s *Scheduler) StartMaintenance(ctx context.Context) {
	ping := time.NewTicker(30 * time.Second)
	sweep := time.NewTicker(30 * time.Second)
	reconcile := time.NewTicker(s.reconcileInterval())
	// The expiry job ticks every minute and decides for itself whether the
	// configured time of day has been reached: a daily certificate/domain check
	// must not depend on a process that happens to be up at 03:00.
	expiry := time.NewTicker(time.Minute)
	// The web performance job ticks the same way (its own clock and timezone,
	// default 04:00 UTC). Every monitor picks its own cadence (hourly to
	// weekly), so a tick only measures the monitors that are due — and it never
	// blocks the loop, see the case below.
	lighthouseTick := time.NewTicker(time.Minute)
	retention := time.NewTicker(6 * time.Hour)
	// The subscription mailer runs often: a down mail must leave close to its
	// configured delay, and a recovery mail is immediate.
	subscriptionTick := time.NewTicker(30 * time.Second)
	// The SMTP notification pool wakes more often than the other loops: its
	// window is configured in seconds, and a batch must leave close to its due
	// moment. The flush itself is a cheap query when nothing is due.
	poolTick := time.NewTicker(5 * time.Second)
	// The hardware alert sweep: 30 s is twice the smallest window a rule can set,
	// so the down edge of a machine that stopped reporting leaves close to the
	// minute the operator configured.
	alertTick := time.NewTicker(30 * time.Second)

	// The pull loop only exists when this node synchronises with peers. A nil
	// channel blocks forever, which is exactly what "no loop" means inside a
	// select.
	var pullC <-chan time.Time
	var pull *time.Ticker
	var votesC <-chan time.Time
	var votes *time.Ticker
	if s.sync != nil && s.sync.Enabled() {
		pull = time.NewTicker(s.sync.NextSyncTick())
		pullC = pull.C
		// The verdicts have their own cadence, clamped so a vote can never age out
		// of the aggregation window before it is used (see SyncService.NextVoteTick):
		// the configuration can be pulled every few minutes while the peer verdicts
		// stay fresh.
		votes = time.NewTicker(s.sync.NextVoteTick())
		votesC = votes.C
		s.log.Info("federated synchronisation started",
			"node_id", s.cfg.NodeID,
			"every", s.sync.NextSyncTick(),
			"votes_every", s.sync.NextVoteTick())
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer ping.Stop()
		defer sweep.Stop()
		defer reconcile.Stop()
		defer expiry.Stop()
		defer lighthouseTick.Stop()
		defer retention.Stop()
		defer subscriptionTick.Stop()
		defer poolTick.Stop()
		defer alertTick.Stop()
		if pull != nil {
			defer pull.Stop()
		}
		if votes != nil {
			defer votes.Stop()
		}

		// Run both cluster tasks once at boot so the nodes table is accurate
		// before the first dashboard request.
		if err := s.cluster.Ping(ctx); err != nil {
			s.log.Warn("node liveness ping failed", "error", err)
		}
		// The peer rows say who answers over HTTP; the local row above only says
		// that this process is alive.
		s.cluster.PingPeers(ctx)
		if err := s.cluster.Sweep(ctx); err != nil {
			s.log.Warn("node liveness sweep failed", "error", err)
		}
		s.purgeRetention(ctx)
		// The retention policy lives in the settings table (Admin > Settings),
		// with HEARTBEAT_RETENTION_DAYS as a fallback: report the effective value
		// so an operator can tell what the housekeeping loop will do.
		if days := s.retentionDays(); days > 0 {
			s.log.Info("heartbeat retention active", "days", days)
		} else {
			s.log.Info("heartbeat retention disabled: the history is kept forever")
		}
		// Make the daily schedule visible from the first seconds: the job is silent
		// until its time comes (a once-a-day cadence on a one-minute ticker), which
		// otherwise reads like a job that never runs.
		if s.expiry != nil {
			settings := s.expiry.Settings()
			s.log.Info("expiry job scheduled",
				"check_time", settings.CheckTime,
				"timezone", settings.CheckTimezone,
				"next_run", models.NextDailyRun(time.Now().UTC(), settings.CheckTime, settings.CheckTimezone).Format(time.RFC3339),
				"rdap", settings.RDAPEnabled,
				"whois", settings.WHOISEnabled)
		}
		// The same visibility for the web performance job: it reports its own
		// schedule (the default cadence; each monitor can pick its own) and
		// whether it is switched off.
		if s.lighthouse != nil {
			settings := s.lighthouse.Settings()
			if settings.Enabled {
				s.log.Info("lighthouse job scheduled",
					"check_time", settings.CheckTime,
					"timezone", settings.CheckTimezone,
					"interval", settings.Interval,
					"weekday", settings.Weekday,
					"next_run", s.lighthouse.NextRun(time.Now().UTC()).Format(time.RFC3339),
					"api_key", settings.APIKey != "")
			} else {
				s.log.Info("lighthouse job disabled: no page is measured")
			}
		}
		// The first pull happens right after the boot, so a node that was restarted
		// catches up without waiting a whole interval.
		if s.sync != nil {
			s.sync.PullPeers(ctx)
			s.sync.PullVotes(ctx)
		}
		// A long lived certificate must not wait for its first evaluation: the
		// pass ages what is already stored (no socket) and sends any due reminder.
		if s.expiry != nil {
			if err := s.expiry.Evaluate(ctx); err != nil {
				s.log.Warn("expiry evaluation failed", "error", err)
			}
		}

		for {
			select {
			case <-ctx.Done():
				return
			case <-ping.C:
				if err := s.cluster.Ping(ctx); err != nil {
					s.log.Warn("node liveness ping failed", "error", err)
				}
				s.cluster.PingPeers(ctx)
			case <-sweep.C:
				if err := s.cluster.Sweep(ctx); err != nil {
					s.log.Warn("node liveness sweep failed", "error", err)
				}
			case <-reconcile.C:
				if err := s.reload(ctx); err != nil {
					s.log.Error("could not reconcile the monitors", "error", err)
				}
			case <-expiry.C:
				if s.expiry != nil {
					if err := s.expiry.RunDue(ctx, time.Now().UTC()); err != nil {
						s.log.Error("could not run the expiry job", "error", err)
					}
				}
			case <-lighthouseTick.C:
				// The tick never blocks the loop: a run queues behind the
				// limiter (one API call a minute) and can easily outlast the
				// tick, so it is handed to a goroutine that skips itself while
				// the previous run is still working.
				if s.lighthouse != nil {
					go func(moment time.Time) {
						if err := s.lighthouse.RunDue(ctx, moment); err != nil {
							s.log.Error("could not run the lighthouse job", "error", err)
						}
					}(time.Now().UTC())
				}
			case <-subscriptionTick.C:
				// Same pattern as the lighthouse run: an SMTP server can take
				// longer than the tick, and a second pass would duplicate work.
				if s.statusSubscriptions != nil && s.subscriptionRunMu.TryLock() {
					go func(moment time.Time) {
						defer s.subscriptionRunMu.Unlock()
						if err := s.statusSubscriptions.RunDue(ctx, moment); err != nil {
							s.log.Error("could not run the status page subscription mailer", "error", err)
						}
					}(time.Now().UTC())
				}
			case <-poolTick.C:
				if s.notifications != nil && s.poolRunMu.TryLock() {
					go func(moment time.Time) {
						defer s.poolRunMu.Unlock()
						if err := s.notifications.RunPoolDue(ctx, moment); err != nil {
							s.log.Error("could not run the smtp notification pool", "error", err)
						}
					}(time.Now().UTC())
				}
			case <-retention.C:
				s.purgeRetention(ctx)
			case <-alertTick.C:
				// Same pattern as the subscription mailer: a sweep talks to the
				// database for every machine, so a slow one skips the next tick
				// instead of piling up.
				if s.systemAlerts != nil && s.alertRunMu.TryLock() {
					go func(moment time.Time) {
						defer s.alertRunMu.Unlock()
						s.systemAlerts.Sweep(ctx)
					}(time.Now().UTC())
				}
			case <-pullC:
				s.sync.PullPeers(ctx)
			case <-votesC:
				s.sync.PullVotes(ctx)
			}
		}
	}()
}

// retentionDays resolves the heartbeat retention policy: the shared setting
// wins, HEARTBEAT_RETENTION_DAYS is the fallback of a deployment that never
// opened Admin > Settings. 0 means "never purge".
func (s *Scheduler) retentionDays() int {
	if s.settings != nil {
		return s.settings.HeartbeatRetentionDays()
	}
	if s.cfg.HeartbeatRetentionDays > 0 {
		return s.cfg.HeartbeatRetentionDays
	}
	return models.DefaultHeartbeatRetentionDays
}

// purge applies the heartbeat retention policy.
func (s *Scheduler) purge(ctx context.Context) {
	days := s.retentionDays()
	if days <= 0 {
		return
	}
	before := time.Now().UTC().AddDate(0, 0, -days)
	deleted, err := s.stats.Purge(ctx, before)
	if err != nil {
		s.log.Error("heartbeat retention purge failed", "error", err)
		return
	}
	if deleted > 0 {
		s.log.Info("heartbeat retention purge finished",
			"deleted", deleted, "older_than_days", days)
	}
}

// purgeRetention applies every retention policy of the tables that grow over
// time, and collects the history whose entity no longer exists. It runs at boot
// and then every six hours.
func (s *Scheduler) purgeRetention(ctx context.Context) {
	now := time.Now().UTC()

	if s.retentionDays() > 0 {
		s.purge(ctx)
	}

	// The hardware history (the agent samples) follows its own policy: it is a
	// different table with a different cadence, and 0 means "never purge" there
	// too.
	if s.systems != nil {
		switch _, err := s.systems.PurgeHistory(ctx); {
		case err != nil:
			s.log.Error("hardware history purge failed", "error", err)
		}
	}

	// The de-duplication locks are always pruned: a lock is meaningless after
	// its own window, and nothing else ever removed it, so the table used to
	// grow for the whole life of the deployment.
	before := now.Add(-models.NotificationLockRetentionHours * time.Hour)
	switch deleted, err := s.cluster.PurgeExpiredLocks(ctx, before); {
	case err != nil:
		s.log.Error("notification lock purge failed", "error", err)
	case deleted > 0:
		s.log.Info("notification lock purge finished", "deleted", deleted)
	}

	// The delivery history is opt-in: it is information the operator may want
	// to keep.
	if s.cfg.NotificationLogRetentionDays > 0 && s.notifications != nil {
		before := now.AddDate(0, 0, -s.cfg.NotificationLogRetentionDays)
		switch deleted, err := s.notifications.PurgeOlderThan(ctx, before); {
		case err != nil:
			s.log.Error("notification log retention purge failed", "error", err)
		case deleted > 0:
			s.log.Info("notification log retention purge finished",
				"deleted", deleted, "older_than_days", s.cfg.NotificationLogRetentionDays)
		}
	}

	// Processed SMTP pool batches only exist to keep the delivery crash-safe,
	// so a day after sending they are pure hygiene.
	if s.notifications != nil {
		if deleted, err := s.notifications.PurgePoolOlderThan(ctx, now.Add(-24*time.Hour)); err != nil {
			s.log.Error("notification pool purge failed", "error", err)
		} else if deleted > 0 {
			s.log.Info("notification pool purge finished", "deleted", deleted)
		}
	}

	// The web performance history is bounded by its own retention (default 30
	// days, 0 = keep forever).
	if s.lighthouse != nil {
		if days := s.lighthouse.RetentionDays(); days > 0 {
			switch deleted, err := s.lighthouse.Purge(ctx); {
			case err != nil:
				s.log.Error("lighthouse retention purge failed", "error", err)
			case deleted > 0:
				s.log.Info("lighthouse retention purge finished", "deleted", deleted, "older_than_days", days)
			}
		}
	}

	// The synchronisation outbox keeps the changes a peer may still need, and the
	// conflict log and dead letters keep the history of what went wrong. Older than the
	// retention both are pruned; a peer whose cursor points before the pruned region is
	// reconciled from the snapshots instead, and the conflict log is history rather
	// than state.
	if s.sync != nil && s.sync.Enabled() {
		before := now.AddDate(0, 0, -s.cfg.ClusterSyncTombstoneDays)
		switch deleted, err := s.sync.PruneOutbox(ctx, before); {
		case err != nil:
			s.log.Error("outbox prune failed", "error", err)
		case deleted > 0:
			s.log.Info("outbox prune finished",
				"deleted", deleted, "older_than_days", s.cfg.ClusterSyncTombstoneDays)
		}
		switch deleted, err := s.sync.PruneSyncHistory(ctx, before); {
		case err != nil:
			s.log.Error("sync history prune failed", "error", err)
		case deleted > 0:
			s.log.Info("sync history prune finished",
				"deleted", deleted, "older_than_days", s.cfg.ClusterSyncTombstoneDays)
		}
		// The verdicts of the peers are a cache of the last few minutes, kept for a
		// day only so "this peer stopped reporting" stays distinguishable from "it
		// reported this long ago". This pass is where they expire; the pull loop
		// used to sweep them on every tick.
		switch deleted, err := s.sync.PruneVotes(ctx); {
		case err != nil:
			s.log.Error("stored verdict prune failed", "error", err)
		case deleted > 0:
			s.log.Info("stored verdict prune finished", "deleted", deleted)
		}
	}

	// None of the purges above covers the history of an entity that no longer
	// exists: they are all age based, so a row whose entity is gone survives until
	// it is old enough - forever when the retention is 0 (keep everything). That is
	// the residue of a deletion that was interrupted between the configuration and
	// the history, and it is invisible: no listing, no chart and no alert resolves
	// the id it names. Collecting it here keeps the tables from carrying rows nobody
	// can reach and from charging them to every retention pass.
	if s.stats != nil {
		switch deleted, err := s.stats.ReapOrphanHistory(ctx); {
		case err != nil:
			s.log.Error("reaping the heartbeats of deleted monitors failed", "error", err)
		case deleted > 0:
			s.log.Info("removed the history of deleted monitors", "deleted", deleted)
		}
	}
	if s.systems != nil {
		switch deleted, err := s.systems.ReapOrphanHistory(ctx); {
		case err != nil:
			s.log.Error("reaping the history of deleted systems failed", "error", err)
		case deleted > 0:
			s.log.Info("removed the history of deleted systems", "deleted", deleted)
		}
	}
}
