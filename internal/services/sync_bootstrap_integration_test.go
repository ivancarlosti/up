// This file holds an OPT-IN integration check of the boot pass that publishes the
// configuration a node already had when it became federated
// (sync_bootstrap.go, plans/2026-12-04-federated-first-boot-republish.md): the rows
// written before the switch end up in sync_objects and sync_outbox, every relation
// included, with the payload the write path would have produced, and a second pass
// publishes nothing at all.
//
// It is skipped unless UP_SCRATCH_DSN points at a MariaDB/MySQL database and it runs
// inside a transaction that is rolled back at the end. The usual way to run it:
//
//	docker run --rm -d --name up-bootstrap-verify -p 127.0.0.1:3309:3306 \
//	  -e MARIADB_ROOT_PASSWORD=root -e MARIADB_DATABASE=up mariadb:11
//	UP_SCRATCH_DSN='root:root@tcp(127.0.0.1:3309)/up?charset=utf8mb4&parseTime=true&loc=UTC' \
//	  go test ./internal/services/ -run TestPublishExistingConfigurationLive -v
//	docker rm -f up-bootstrap-verify
//
// Why it needs a real engine: the pass is SQL (a left anti-join per entity table, one
// identity lookup per batch, a join per relation table) and the emitters write inside
// transactions of their own. Only a real engine shows that the anti-join really
// selects "never published" rather than "published", which is the difference between
// a first sync that carries the configuration and one that carries nothing.
package services

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ivancarlosti/up/internal/config"
	"github.com/ivancarlosti/up/internal/models"
)

// TestPublishExistingConfigurationLive pins the bootstrap pass end to end.
func TestPublishExistingConfigurationLive(t *testing.T) {
	tx := scratchTx(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	// AutoMigrate only ever adds what is absent, so this is safe on a scratch
	// database that already holds the schema.
	if err := tx.AutoMigrate(
		&models.Monitor{}, &models.MonitorGroup{}, &models.MonitorGroupMember{},
		&models.MonitorTemplate{}, &models.StatusPage{}, &models.StatusPageSubscriber{},
		&models.StatusPageMonitor{}, &models.StatusPageGroupLink{},
		&models.Notification{}, &models.MonitorNotification{},
		&models.System{}, &models.SystemAlert{}, &models.SystemNotification{},
		&models.SyncObject{}, &models.SyncOutbox{},
	); err != nil {
		t.Fatalf("creating the tables: %v", err)
	}

	suffix := time.Now().UTC().Format("20060102150405.000000")

	// The pre-federated state: rows written by a build that had no outbox. They are
	// inserted directly (no service, so no emitter), exactly like a release that
	// predates federated mode wrote them, with the uuid and the revision its boot
	// backfill stamped.
	template := &models.MonitorTemplate{Name: "zz-bootstrap-template-" + suffix, Type: models.MonitorTypeHTTP}
	group := &models.MonitorGroup{Name: "zz-bootstrap-group-" + suffix}
	monitor := &models.Monitor{
		Name:            "zz-bootstrap-monitor-" + suffix,
		Type:            models.MonitorTypeHTTP,
		IntervalSeconds: 300,
		TimeoutSeconds:  10,
	}
	page := &models.StatusPage{Slug: "zz-bootstrap-page-" + suffix, Title: "Bootstrap " + suffix}
	channel := &models.Notification{Name: "zz-bootstrap-channel-" + suffix, Type: models.NotificationWebhook}
	system := &models.System{UUID: uuid.NewString(), Name: "zz-bootstrap-system-" + suffix, Host: "10.0.0.1"}

	for _, row := range []any{template, group, monitor, page, channel, system} {
		if err := tx.Create(row).Error; err != nil {
			t.Fatalf("creating %T: %v", row, err)
		}
	}
	// The monitor follows the template: the reference travels as a uuid and must
	// arrive resolved.
	if err := tx.Model(&models.Monitor{}).Where("id = ?", monitor.ID).
		UpdateColumn("template_uuid", template.UUID).Error; err != nil {
		t.Fatalf("linking the template: %v", err)
	}

	subscriber := &models.StatusPageSubscriber{StatusPageID: page.ID, Email: "zz-" + suffix + "@example.com"}
	if err := tx.Create(subscriber).Error; err != nil {
		t.Fatalf("creating the subscriber: %v", err)
	}
	if err := tx.Create(&models.MonitorGroupMember{MonitorID: monitor.ID, GroupID: group.ID}).Error; err != nil {
		t.Fatalf("linking the group: %v", err)
	}
	if err := tx.Create(&models.MonitorNotification{MonitorID: monitor.ID, NotificationID: channel.ID}).Error; err != nil {
		t.Fatalf("linking the channel: %v", err)
	}
	if err := tx.Create(&models.SystemNotification{
		SystemID: system.ID, NotificationID: channel.ID,
		OnDown: true, OnUp: true, OnThreshold: false, OnRecovered: true,
	}).Error; err != nil {
		t.Fatalf("linking the system channel: %v", err)
	}

	// Nothing is published yet: this is the state the problem was measured in.
	var published int64
	if err := tx.Model(&models.SyncObject{}).Where("uuid = ?", monitor.UUID).Count(&published).Error; err != nil {
		t.Fatalf("counting the objects: %v", err)
	}
	if published != 0 {
		t.Fatalf("the monitor is already in sync_objects: the fixture is not pre-federated")
	}

	cfg := &config.Config{
		NodeID:                   "verify",
		ClusterMode:              config.ClusterModeFederated,
		ClusterSyncNotifications: true,
	}
	report, err := PublishExistingConfiguration(ctx, tx, cfg, log)
	if err != nil {
		t.Fatalf("publishing: %v", err)
	}

	want := []struct{ entity, uuid string }{
		{models.EntityMonitorTemplate, template.UUID},
		{models.EntityMonitorGroup, group.UUID},
		{models.EntityMonitor, monitor.UUID},
		{models.EntityStatusPage, page.UUID},
		{models.EntityStatusPageSubscriber, subscriber.UUID},
		{models.EntityNotification, channel.UUID},
		{models.EntitySystem, system.UUID},
		{models.EntityMonitorGroupMember, models.MonitorGroupMemberUUID(monitor.UUID, group.UUID)},
		{models.EntityMonitorNotification, models.MonitorNotificationUUID(monitor.UUID, channel.UUID)},
		{models.EntitySystemNotification, models.SystemNotificationUUID(system.UUID, channel.UUID)},
	}
	for _, expected := range want {
		var object models.SyncObject
		if err := tx.Where("uuid = ?", expected.uuid).First(&object).Error; err != nil {
			t.Fatalf("%s %s was not published: %v", expected.entity, expected.uuid, err)
		}
		if object.Entity != expected.entity {
			t.Fatalf("%s is published as %q", expected.uuid, object.Entity)
		}
		if object.Payload == "" {
			t.Fatalf("%s is published without a payload: a snapshot could not describe it", expected.entity)
		}
		if object.Revision != 1 {
			t.Fatalf("%s is published at revision %d: a pre-federated row is a first publication",
				expected.entity, object.Revision)
		}
		if object.OriginNodeID != cfg.NodeID {
			t.Fatalf("%s is published with origin %q, want %q", expected.entity, object.OriginNodeID, cfg.NodeID)
		}
		var changes int64
		if err := tx.Model(&models.SyncOutbox{}).
			Where("uuid = ? AND entity = ? AND action = ?", expected.uuid, expected.entity, models.ActionUpsert).
			Count(&changes).Error; err != nil {
			t.Fatalf("counting the outbox rows of %s: %v", expected.entity, err)
		}
		if changes != 1 {
			t.Fatalf("%s has %d outbox rows, want exactly 1", expected.entity, changes)
		}
	}

	// The report names what moved, per entity: it is what the admin endpoint and the
	// boot log show, and a pass that published rows while reporting zero would hide
	// the problem it just fixed.
	if report.Monitors < 1 || report.MonitorGroups < 1 || report.MonitorTemplates < 1 ||
		report.StatusPages < 1 || report.StatusPageSubscribers < 1 || report.Notifications < 1 ||
		report.Systems < 1 || report.MonitorGroupMembers < 1 || report.MonitorNotifications < 1 ||
		report.SystemNotifications < 1 {
		t.Fatalf("the report does not describe what was published: %+v", report)
	}

	// The payload is the one the write path builds, with uuids where the row holds
	// ids: the peer applies a row it can resolve, not one that names a template by a
	// local id it does not have.
	var monitorObject models.SyncObject
	if err := tx.Where("uuid = ?", monitor.UUID).First(&monitorObject).Error; err != nil {
		t.Fatalf("reading the published monitor: %v", err)
	}
	var payload models.MonitorPayload
	if err := json.Unmarshal([]byte(monitorObject.Payload), &payload); err != nil {
		t.Fatalf("decoding the monitor payload: %v", err)
	}
	if payload.Name != monitor.Name || payload.TemplateUUID != template.UUID {
		t.Fatalf("the payload does not describe the row: %+v", payload)
	}

	// The emitter stamps the origin of the version it publishes, so the row itself now
	// says who produced the version the peer is about to receive.
	var stored models.Monitor
	if err := tx.First(&stored, monitor.ID).Error; err != nil {
		t.Fatalf("re-reading the monitor: %v", err)
	}
	if stored.OriginNodeID != cfg.NodeID {
		t.Fatalf("the monitor origin is %q, want %q", stored.OriginNodeID, cfg.NodeID)
	}

	// Idempotent by construction: the second boot finds nothing, publishes nothing and
	// does not grow the outbox, which is what makes the pass safe on every boot.
	var outboxBefore int64
	if err := tx.Model(&models.SyncOutbox{}).Count(&outboxBefore).Error; err != nil {
		t.Fatalf("counting the outbox: %v", err)
	}
	again, err := PublishExistingConfiguration(ctx, tx, cfg, log)
	if err != nil {
		t.Fatalf("publishing twice: %v", err)
	}
	if again.Total() != 0 {
		t.Fatalf("the second pass published %d rows: %+v", again.Total(), again)
	}
	var outboxAfter int64
	if err := tx.Model(&models.SyncOutbox{}).Count(&outboxAfter).Error; err != nil {
		t.Fatalf("counting the outbox: %v", err)
	}
	if outboxAfter != outboxBefore {
		t.Fatalf("the second pass appended %d outbox rows", outboxAfter-outboxBefore)
	}
}
