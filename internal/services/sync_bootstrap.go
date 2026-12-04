package services

import (
	"context"
	"fmt"
	"log/slog"

	"gorm.io/gorm"

	"github.com/ivancarlosti/up/internal/config"
	"github.com/ivancarlosti/up/internal/models"
)

// publishBatchSize bounds how many rows one transaction of the bootstrap pass
// publishes. The pass exists to hand a few thousand rows to the outbox at once (a
// deployment that predates federated mode), so it must not do that in a single
// transaction: one lock held for the whole table would stall the probes and the
// dashboard, and the peer is going to pull the rows in pages anyway. An
// interrupted pass loses nothing, because the next one is driven by the same
// anti-join and simply finds the rest.
const publishBatchSize = 200

// PublishReport counts what one pass published, per entity.
//
// One counter per entity rather than a total on purpose: an operator who clicks
// "publish" on a node that already looks synchronised needs to see WHICH entity
// was missing (a group, a membership, a status page), not how many rows moved.
type PublishReport struct {
	Monitors              int `json:"monitors"`
	MonitorGroups         int `json:"monitor_groups"`
	MonitorTemplates      int `json:"monitor_templates"`
	StatusPages           int `json:"status_pages"`
	StatusPageSubscribers int `json:"status_page_subscribers"`
	Notifications         int `json:"notifications"`
	Systems               int `json:"systems"`
	MonitorGroupMembers   int `json:"monitor_group_members"`
	MonitorNotifications  int `json:"monitor_notifications"`
	SystemNotifications   int `json:"system_notifications"`
}

// set records how many rows of one entity the pass published.
//
// A switch instead of reflection: the fields are part of the admin API, and a
// missing case has to be a compile time or test time mistake, never a silently
// dropped counter.
func (r *PublishReport) set(entity string, published int) {
	switch entity {
	case models.EntityMonitor:
		r.Monitors = published
	case models.EntityMonitorGroup:
		r.MonitorGroups = published
	case models.EntityMonitorTemplate:
		r.MonitorTemplates = published
	case models.EntityStatusPage:
		r.StatusPages = published
	case models.EntityStatusPageSubscriber:
		r.StatusPageSubscribers = published
	case models.EntityNotification:
		r.Notifications = published
	case models.EntitySystem:
		r.Systems = published
	case models.EntityMonitorGroupMember:
		r.MonitorGroupMembers = published
	case models.EntityMonitorNotification:
		r.MonitorNotifications = published
	case models.EntitySystemNotification:
		r.SystemNotifications = published
	}
}

// Total is the number of rows the pass published.
func (r PublishReport) Total() int {
	return r.Monitors + r.MonitorGroups + r.MonitorTemplates + r.StatusPages +
		r.StatusPageSubscribers + r.Notifications + r.Systems +
		r.MonitorGroupMembers + r.MonitorNotifications + r.SystemNotifications
}

// PublishExistingConfiguration publishes the configuration this node already holds
// but never emitted: the rows that were written while the node was not federated.
//
// The outbox is the ONLY source of what a peer can obtain. A change travels as an
// outbox row, and the two paths that a node uses to repair a divergence -- the
// manifest (per entity checksum) and the snapshot (the rows) -- are enumerated from
// sync_objects, which is written by the emitter, which is called from the write
// paths only (monitor.go, monitor_write.go and their siblings). A row that predates
// federated mode was therefore never published, and nothing about it can ever
// travel: the emitter that would have described it ran in a build where the mode
// was `shared`, and `shared` has no outbox at all.
//
// That is not a cosmetic gap. An install with 1799 monitors and an empty
// sync_objects answers the manifest with `monitor: 0 rows`, which is exactly what a
// freshly installed peer answers, so reconcilePeer compares two equal checksums and
// concludes that the two nodes agree. The peer stays empty for ever, and neither
// waiting nor POST /api/cluster/sync/now can change it: both nodes agree there is
// nothing to send.
//
// This pass is the missing half of the mode switch. It runs at boot, after the
// backfill has stamped uuid / origin_node_id / revision on those rows, and hands
// every one of them to the emitter the write paths use, so the payload a peer
// receives is byte for byte what a save from the UI would have produced. It is
// idempotent by construction rather than by a marker: each step asks which rows
// sync_objects does not hold yet (a left anti-join on the uuid), so a second boot
// finds nothing to do, and a row that arrived from a peer is never republished.
//
// It publishes, it does not compare: making two nodes that BOTH hold data agree is
// the healing pass's job (reconcilePeer and the snapshot pull). This pass only
// makes sure that whatever this node holds is on offer.
//
// It is also reachable on demand (POST /api/cluster/sync/publish), so an operator
// who suspects the outbox is behind never has to restart the node to find out.
func PublishExistingConfiguration(ctx context.Context, db *gorm.DB, cfg *config.Config, log *slog.Logger) (PublishReport, error) {
	var report PublishReport
	if db == nil || cfg == nil || !cfg.SyncEnabled() {
		// Shared and standalone nodes have no outbox: those rows are already read by
		// every node, and publishing them would be noise (see SyncEmitter.Enabled).
		return report, nil
	}
	if !db.Migrator().HasTable(&models.SyncObject{}) {
		// A database that has not been migrated yet: there is nowhere to publish to.
		// The boot runs this step right after migrate, so this only guards a caller
		// that asks too early, and answering "nothing to do" is the honest answer.
		return report, nil
	}

	emitter := NewSyncEmitter(db, cfg, log)
	for _, step := range publishSteps(cfg) {
		published, err := step.run(ctx, db, emitter)
		if err != nil {
			return report, fmt.Errorf("publishing the existing %s rows: %w", step.entity, err)
		}
		report.set(step.entity, published)
	}

	if total := report.Total(); total > 0 {
		log.Info("existing configuration published for the cluster", "rows", total, "published", report)
	} else {
		log.Debug("the cluster outbox already describes the whole configuration")
	}
	return report, nil
}

// PublishExisting is the manual form of the boot step: the same pass, on demand,
// for a node that is already running.
func (s *SyncService) PublishExisting(ctx context.Context) (PublishReport, error) {
	return PublishExistingConfiguration(ctx, s.db, s.cfg, s.log)
}

// publishStep is one entity of the pass.
type publishStep struct {
	// entity names the sync entity the step publishes. It is the report counter,
	// the log and error context, and what the order of the plan is tested on.
	entity string
	// run publishes the rows of that entity the cluster has never been told about
	// and reports how many they were.
	run func(ctx context.Context, db *gorm.DB, e *SyncEmitter) (int, error)
}

// publishSteps is the pass, in order: the rows other rows refer to first, the
// relations last.
//
// The order is not load bearing -- a relation whose end has not arrived waits in
// sync_pending_links and is resolved when it does -- but it is what makes the
// outbox readable while the pass drains: a peer that pages through it sees a
// monitor before the membership that names it, so a failed apply leaves it with
// usable rows rather than with references to nothing.
//
// The channel entities are gated by their opt-in, because their payload carries
// credentials. Their LINKS are gated with them, which is stricter than the
// per-write path: a link to a channel the peer is never going to receive cannot
// become anything but a pending link it can never resolve, and the pass would seed
// thousands of them at once. An install that turns the opt-in on later is picked up
// by the next pass, which finds both the channel and its links missing.
func publishSteps(cfg *config.Config) []publishStep {
	if cfg == nil || !cfg.SyncEnabled() {
		// Shared and standalone nodes have no outbox (docs/clustering-modes.md §4):
		// the plan is empty rather than "every entity, gated off one by one", so a
		// caller cannot run the pass by forgetting the guard.
		return nil
	}
	steps := []publishStep{
		{entity: models.EntityMonitorGroup, run: publishTable("monitor_groups",
			func(ctx context.Context, e *SyncEmitter, tx *gorm.DB, id uint) error {
				return e.EmitMonitorGroup(ctx, tx, id)
			})},
		{entity: models.EntityMonitorTemplate, run: publishTable("monitor_templates",
			func(ctx context.Context, e *SyncEmitter, tx *gorm.DB, id uint) error {
				return e.EmitMonitorTemplate(ctx, tx, id)
			})},
		{entity: models.EntityMonitor, run: publishTable("monitors",
			func(ctx context.Context, e *SyncEmitter, tx *gorm.DB, id uint) error {
				return e.EmitMonitor(ctx, tx, id)
			})},
		{entity: models.EntityStatusPage, run: publishTable("status_pages",
			func(ctx context.Context, e *SyncEmitter, tx *gorm.DB, id uint) error {
				return e.EmitStatusPage(ctx, tx, id)
			})},
		{entity: models.EntityStatusPageSubscriber, run: publishTable("status_page_subscribers",
			func(ctx context.Context, e *SyncEmitter, tx *gorm.DB, id uint) error {
				return e.EmitStatusPageSubscriber(ctx, tx, id)
			})},
	}
	syncsChannels := cfg.SyncEntityEnabled(models.EntityNotification)
	if syncsChannels {
		steps = append(steps, publishStep{entity: models.EntityNotification, run: publishTable("notifications",
			func(ctx context.Context, e *SyncEmitter, tx *gorm.DB, id uint) error {
				return e.EmitNotification(ctx, tx, id)
			})})
	}
	steps = append(steps,
		publishStep{entity: models.EntitySystem, run: publishTable("systems",
			func(ctx context.Context, e *SyncEmitter, tx *gorm.DB, id uint) error {
				return e.EmitSystem(ctx, tx, id)
			})},
		publishStep{entity: models.EntityMonitorGroupMember, run: publishRelations(
			models.EntityMonitorGroupMember,
			fetchMemberships,
			func(row membershipCandidate) string { return row.UUID },
			func(ctx context.Context, e *SyncEmitter, tx *gorm.DB, row membershipCandidate) error {
				return e.EmitMonitorGroupMember(ctx, tx, row.MonitorUUID, row.GroupUUID, true)
			})},
	)
	if syncsChannels {
		steps = append(steps,
			publishStep{entity: models.EntityMonitorNotification, run: publishRelations(
				models.EntityMonitorNotification,
				fetchMonitorNotifications,
				func(row monitorLinkCandidate) string { return row.UUID },
				func(ctx context.Context, e *SyncEmitter, tx *gorm.DB, row monitorLinkCandidate) error {
					return e.EmitMonitorNotification(ctx, tx, row.MonitorUUID, row.NotificationUUID, true)
				})},
			publishStep{entity: models.EntitySystemNotification, run: publishRelations(
				models.EntitySystemNotification,
				fetchSystemNotifications,
				func(row systemLinkCandidate) string { return row.UUID },
				func(ctx context.Context, e *SyncEmitter, tx *gorm.DB, row systemLinkCandidate) error {
					link := models.SystemNotification{
						NotificationID: row.NotificationID,
						OnDown:         row.OnDown,
						OnUp:           row.OnUp,
						OnThreshold:    row.OnThreshold,
						OnRecovered:    row.OnRecovered,
					}
					return e.EmitSystemNotification(ctx, tx, row.SystemUUID, row.NotificationID, &link, true)
				})},
		)
	}
	return steps
}

// ---------------------------------------------------------------------------
// The two shapes of work: a row of its own, or a relation
// ---------------------------------------------------------------------------

// publishTable is the step of an entity that owns its rows: it publishes the ids
// sync_objects does not hold yet, one emit per row.
func publishTable(table string, emit func(ctx context.Context, e *SyncEmitter, tx *gorm.DB, id uint) error) func(context.Context, *gorm.DB, *SyncEmitter) (int, error) {
	return func(ctx context.Context, db *gorm.DB, e *SyncEmitter) (int, error) {
		ids, err := unpublishedIDs(ctx, db, table)
		if err != nil {
			return 0, err
		}
		return publishEach(ctx, db, ids, func(ctx context.Context, tx *gorm.DB, id uint) error {
			return emit(ctx, e, tx, id)
		})
	}
}

// publishRelations is the step of a relation entity: fetch reads the candidates,
// the identities sync_objects already holds are dropped, and emit publishes the
// rest. It cannot select its work with the anti-join publishTable uses, because a
// relation has no uuid of its own to join on (see relationsToPublish).
func publishRelations[T any](entity string,
	fetch func(ctx context.Context, db *gorm.DB) ([]T, error),
	identityOf func(row T) string,
	emit func(ctx context.Context, e *SyncEmitter, tx *gorm.DB, row T) error,
) func(context.Context, *gorm.DB, *SyncEmitter) (int, error) {
	return func(ctx context.Context, db *gorm.DB, e *SyncEmitter) (int, error) {
		rows, err := fetch(ctx, db)
		if err != nil {
			return 0, err
		}
		if len(rows) == 0 {
			return 0, nil
		}
		uuids := make([]string, 0, len(rows))
		for _, row := range rows {
			uuids = append(uuids, identityOf(row))
		}
		published, err := publishedRelations(ctx, db, entity, uuids)
		if err != nil {
			return 0, err
		}
		missing := make([]T, 0, len(rows))
		for _, row := range rows {
			if !published[identityOf(row)] {
				missing = append(missing, row)
			}
		}
		return publishEach(ctx, db, missing, func(ctx context.Context, tx *gorm.DB, row T) error {
			return emit(ctx, e, tx, row)
		})
	}
}

// unpublishedIDs returns the local ids of the rows of a table that sync_objects
// does not hold yet.
//
// A left anti-join, not a NOT IN: the table holds a few thousand rows and the
// condition is one lookup on the uuid primary key. The `uuid <> ”` guard skips a
// row the backfill has not reached, which cannot be published under an identity it
// does not have (and would otherwise be published for ever, under the empty one).
//
// A tombstone counts as published on purpose: a deleted identity must not be
// resurrected by a boot, and its uuid cannot legitimately reappear because uuids
// are generated, never reused.
func unpublishedIDs(ctx context.Context, db *gorm.DB, table string) ([]uint, error) {
	var ids []uint
	err := db.WithContext(ctx).
		Table(table).
		Select(table+".id").
		Joins("LEFT JOIN sync_objects AS so ON so.uuid = "+table+".uuid").
		Where("so.uuid IS NULL").
		Where(table+".uuid IS NOT NULL AND "+table+".uuid <> ''").
		Order(table+".id ASC").
		Pluck(table+".id", &ids).Error
	if err != nil {
		return nil, fmt.Errorf("looking for the %s rows the cluster has never been told about: %w", table, err)
	}
	return ids, nil
}

// publishedRelations reports which of the given relation identities are already in
// sync_objects.
//
// The identity of a relation is a hash of its two ends (models.LinkEntityUUID), so
// no SQL can compute it: the candidates are read with their ends, the identities are
// derived here, and this one indexed lookup per batch says which are already known.
func publishedRelations(ctx context.Context, db *gorm.DB, entity string, uuids []string) (map[string]bool, error) {
	published := make(map[string]bool, len(uuids))
	for start := 0; start < len(uuids); start += publishBatchSize {
		end := start + publishBatchSize
		if end > len(uuids) {
			end = len(uuids)
		}
		var found []string
		if err := db.WithContext(ctx).Model(&models.SyncObject{}).
			Where("entity = ? AND uuid IN ?", entity, uuids[start:end]).
			Pluck("uuid", &found).Error; err != nil {
			return nil, fmt.Errorf("reading the %s relations the cluster already knows: %w", entity, err)
		}
		for _, uuid := range found {
			published[uuid] = true
		}
	}
	return published, nil
}

// publishEach publishes the rows of one entity in transactions of at most
// publishBatchSize emits.
func publishEach[T any](ctx context.Context, db *gorm.DB, rows []T,
	emit func(ctx context.Context, tx *gorm.DB, row T) error) (int, error) {
	published := 0
	for start := 0; start < len(rows); start += publishBatchSize {
		end := start + publishBatchSize
		if end > len(rows) {
			end = len(rows)
		}
		batch := rows[start:end]
		if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			for _, row := range batch {
				if err := emit(ctx, tx, row); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return published, err
		}
		published += len(batch)
	}
	return published, nil
}

// ---------------------------------------------------------------------------
// The candidates of the relation entities
// ---------------------------------------------------------------------------
//
// A relation has no row of its own on the wire: it is identified by a hash of its
// two ends, so the candidates are read with both ends already resolved to uuids.
// Reading a join table is also the only way to be exhaustive: publishing "the
// links of every monitor I just published" would miss a link whose monitor was
// published long ago and whose link was never emitted (a monitor whose group was
// set while the node was still shared, for instance).

// membershipCandidate is one row of monitor_group_members.
type membershipCandidate struct {
	UUID        string
	MonitorUUID string
	GroupUUID   string
}

// monitorLinkCandidate is one row of monitor_notifications.
type monitorLinkCandidate struct {
	UUID             string
	MonitorUUID      string
	NotificationUUID string
}

// systemLinkCandidate is one row of system_notifications, with the per event
// toggles its payload carries.
type systemLinkCandidate struct {
	UUID             string
	SystemUUID       string
	NotificationUUID string
	NotificationID   uint
	OnDown           bool
	OnUp             bool
	OnThreshold      bool
	OnRecovered      bool
}

// fetchMemberships reads the memberships with both ends as uuids.
func fetchMemberships(ctx context.Context, db *gorm.DB) ([]membershipCandidate, error) {
	var rows []struct {
		MonitorUUID string `gorm:"column:monitor_uuid"`
		GroupUUID   string `gorm:"column:group_uuid"`
	}
	if err := db.WithContext(ctx).
		Table("monitor_group_members AS l").
		Select("mo.uuid AS monitor_uuid, g.uuid AS group_uuid").
		Joins("JOIN monitors AS mo ON mo.id = l.monitor_id").
		Joins("JOIN monitor_groups AS g ON g.id = l.group_id").
		Where("mo.uuid IS NOT NULL AND mo.uuid <> ''").
		Where("g.uuid IS NOT NULL AND g.uuid <> ''").
		Order("l.monitor_id ASC, l.group_id ASC").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("reading the monitor memberships: %w", err)
	}
	out := make([]membershipCandidate, 0, len(rows))
	for _, row := range rows {
		out = append(out, membershipCandidate{
			UUID:        models.MonitorGroupMemberUUID(row.MonitorUUID, row.GroupUUID),
			MonitorUUID: row.MonitorUUID,
			GroupUUID:   row.GroupUUID,
		})
	}
	return out, nil
}

// fetchMonitorNotifications reads the monitor-to-channel links with both ends as
// uuids.
func fetchMonitorNotifications(ctx context.Context, db *gorm.DB) ([]monitorLinkCandidate, error) {
	var rows []struct {
		MonitorUUID      string `gorm:"column:monitor_uuid"`
		NotificationUUID string `gorm:"column:notification_uuid"`
	}
	if err := db.WithContext(ctx).
		Table("monitor_notifications AS l").
		Select("mo.uuid AS monitor_uuid, n.uuid AS notification_uuid").
		Joins("JOIN monitors AS mo ON mo.id = l.monitor_id").
		Joins("JOIN notifications AS n ON n.id = l.notification_id").
		Where("mo.uuid IS NOT NULL AND mo.uuid <> ''").
		Where("n.uuid IS NOT NULL AND n.uuid <> ''").
		Order("l.monitor_id ASC, l.notification_id ASC").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("reading the monitor channel links: %w", err)
	}
	out := make([]monitorLinkCandidate, 0, len(rows))
	for _, row := range rows {
		out = append(out, monitorLinkCandidate{
			UUID:             models.MonitorNotificationUUID(row.MonitorUUID, row.NotificationUUID),
			MonitorUUID:      row.MonitorUUID,
			NotificationUUID: row.NotificationUUID,
		})
	}
	return out, nil
}

// fetchSystemNotifications reads the machine-to-channel links with both ends (and
// the four toggles the entity carries) resolved.
func fetchSystemNotifications(ctx context.Context, db *gorm.DB) ([]systemLinkCandidate, error) {
	var rows []struct {
		SystemUUID       string `gorm:"column:system_uuid"`
		NotificationUUID string `gorm:"column:notification_uuid"`
		NotificationID   uint   `gorm:"column:notification_id"`
		OnDown           bool   `gorm:"column:on_down"`
		OnUp             bool   `gorm:"column:on_up"`
		OnThreshold      bool   `gorm:"column:on_threshold"`
		OnRecovered      bool   `gorm:"column:on_recovered"`
	}
	if err := db.WithContext(ctx).
		Table("system_notifications AS l").
		Select("s.uuid AS system_uuid, n.uuid AS notification_uuid, l.notification_id, " +
			"l.on_down, l.on_up, l.on_threshold, l.on_recovered").
		Joins("JOIN systems AS s ON s.id = l.system_id").
		Joins("JOIN notifications AS n ON n.id = l.notification_id").
		Where("s.uuid IS NOT NULL AND s.uuid <> ''").
		Where("n.uuid IS NOT NULL AND n.uuid <> ''").
		Order("l.system_id ASC, l.notification_id ASC").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("reading the system channel links: %w", err)
	}
	out := make([]systemLinkCandidate, 0, len(rows))
	for _, row := range rows {
		out = append(out, systemLinkCandidate{
			UUID:             models.SystemNotificationUUID(row.SystemUUID, row.NotificationUUID),
			SystemUUID:       row.SystemUUID,
			NotificationUUID: row.NotificationUUID,
			NotificationID:   row.NotificationID,
			OnDown:           row.OnDown,
			OnUp:             row.OnUp,
			OnThreshold:      row.OnThreshold,
			OnRecovered:      row.OnRecovered,
		})
	}
	return out, nil
}
