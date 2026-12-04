// This file pins the ORDER and the GATING of the boot pass that publishes the
// configuration a node already had when it became federated
// (sync_bootstrap.go, plans/2026-12-04-federated-first-boot-republish.md).
//
// The pass itself is exercised against a real engine in
// sync_bootstrap_integration_test.go; what is checked here is the part that needs no
// database and that a mistake would make silently wrong rather than loudly broken: a
// relation published before its ends, or a channel published on a node that opted out
// of synchronising the channels.
package services

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"gorm.io/gorm"

	"github.com/ivancarlosti/up/internal/config"
	"github.com/ivancarlosti/up/internal/models"
)

// bootstrapConfig is a node in the requested mode.
func bootstrapConfig(mode string, syncsChannels bool) *config.Config {
	return &config.Config{
		NodeID:                   "up-node-1",
		ClusterMode:              mode,
		ClusterSyncNotifications: syncsChannels,
	}
}

// bootstrapStepEntities lists the entities of the pass, in order.
func bootstrapStepEntities(cfg *config.Config) []string {
	steps := publishSteps(cfg)
	entities := make([]string, 0, len(steps))
	for _, step := range steps {
		entities = append(entities, step.entity)
	}
	return entities
}

// indexOf returns the position of an entity in the plan, or -1.
func indexOf(entities []string, entity string) int {
	for index, candidate := range entities {
		if candidate == entity {
			return index
		}
	}
	return -1
}

// TestPublishStepsPutsTheRowsBeforeTheirRelations pins the order of the pass.
//
// A relation names two rows by uuid, so publishing it first would put a change in
// the outbox that a peer cannot apply until the ends arrive: the receiver parks it in
// sync_pending_links and resolves it later, which works but turns a plain first sync
// into thousands of parked references.
func TestPublishStepsPutsTheRowsBeforeTheirRelations(t *testing.T) {
	entities := bootstrapStepEntities(bootstrapConfig(config.ClusterModeFederated, true))

	pairs := [][2]string{
		{models.EntityMonitor, models.EntityMonitorGroupMember},
		{models.EntityMonitorGroup, models.EntityMonitorGroupMember},
		{models.EntityMonitor, models.EntityMonitorNotification},
		{models.EntityNotification, models.EntityMonitorNotification},
		{models.EntityStatusPage, models.EntityStatusPageSubscriber},
		{models.EntitySystem, models.EntitySystemNotification},
		{models.EntityNotification, models.EntitySystemNotification},
	}
	for _, pair := range pairs {
		first, second := indexOf(entities, pair[0]), indexOf(entities, pair[1])
		if first < 0 {
			t.Fatalf("%s is not in the plan: %v", pair[0], entities)
		}
		if second < 0 {
			t.Fatalf("%s is not in the plan: %v", pair[1], entities)
		}
		if first > second {
			t.Fatalf("%s is published after %s, but it names it", pair[0], pair[1])
		}
	}
}

// TestPublishStepsCoversEverySynchronisedEntity pins that the pass is not narrower
// than the protocol.
//
// A missing entity here is the exact bug the pass exists to fix, one entity at a
// time: the rows of that entity would keep answering an empty manifest for ever. The
// list is spelled out on purpose, so adding an entity to the protocol fails this test
// until it is either published or deliberately skipped.
func TestPublishStepsCoversEverySynchronisedEntity(t *testing.T) {
	entities := bootstrapStepEntities(bootstrapConfig(config.ClusterModeFederated, true))
	want := []string{
		models.EntityMonitor,
		models.EntityMonitorGroup,
		models.EntityMonitorTemplate,
		models.EntityStatusPage,
		models.EntityStatusPageSubscriber,
		models.EntityNotification,
		models.EntitySystem,
		models.EntityMonitorGroupMember,
		models.EntityMonitorNotification,
		models.EntitySystemNotification,
	}
	if len(entities) != len(want) {
		t.Fatalf("the plan publishes %v, want exactly %v", entities, want)
	}
	for _, entity := range want {
		if indexOf(entities, entity) < 0 {
			t.Fatalf("the plan does not publish %s: %v", entity, entities)
		}
	}
}

// TestPublishStepsIsEmptyWithoutAnOutbox pins the shared and standalone nodes.
//
// They have no outbox at all, so a step for them would be work that cannot succeed;
// the pass must answer "nothing to do" before it touches a table.
func TestPublishStepsIsEmptyWithoutAnOutbox(t *testing.T) {
	for _, mode := range []string{config.ClusterModeShared, ""} {
		if steps := publishSteps(bootstrapConfig(mode, true)); len(steps) != 0 {
			t.Fatalf("mode %q has no outbox but the plan has %d steps", mode, len(steps))
		}
	}
}

// TestPublishStepsRespectsTheChannelOptIn pins CLUSTER_SYNC_NOTIFICATIONS=false.
//
// The channel payload carries the credentials, so the entity is opt-in. Its links go
// with it: a link to a channel the peer will never receive can only become a pending
// reference it can never resolve, and the pass would seed thousands of them.
func TestPublishStepsRespectsTheChannelOptIn(t *testing.T) {
	entities := bootstrapStepEntities(bootstrapConfig(config.ClusterModeFederated, false))

	for _, entity := range []string{
		models.EntityNotification,
		models.EntityMonitorNotification,
		models.EntitySystemNotification,
	} {
		if indexOf(entities, entity) >= 0 {
			t.Fatalf("%s is published although the channels are opted out: %v", entity, entities)
		}
	}
	for _, entity := range []string{
		models.EntityMonitor,
		models.EntityMonitorGroup,
		models.EntityMonitorGroupMember,
		models.EntityStatusPage,
		models.EntitySystem,
	} {
		if indexOf(entities, entity) < 0 {
			t.Fatalf("%s must still be published with the channels opted out: %v", entity, entities)
		}
	}
}

// TestPublishReportCountsEveryEntityOfThePlan pins that no counter is missing.
//
// set() is a switch, so an entity added to the plan without a field would publish
// rows and report zero: the operator would see "nothing to publish" on a node that
// just published a thousand rows.
func TestPublishReportCountsEveryEntityOfThePlan(t *testing.T) {
	steps := publishSteps(bootstrapConfig(config.ClusterModeFederated, true))
	var report PublishReport
	for _, step := range steps {
		report.set(step.entity, 1)
	}
	if got := report.Total(); got != len(steps) {
		t.Fatalf("Total() = %d after publishing one row of each of the %d entities: a counter is missing", got, len(steps))
	}
}

// TestPublishExistingConfigurationIsANoOpWithoutAnOutbox pins the guard: a shared
// node, and a caller wired to no database, must be answered without a query.
func TestPublishExistingConfigurationIsANoOpWithoutAnOutbox(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cases := []struct {
		name string
		db   *gorm.DB
		cfg  *config.Config
	}{
		{name: "shared mode", cfg: bootstrapConfig(config.ClusterModeShared, true)},
		{name: "no config", cfg: nil},
		{name: "no database", cfg: bootstrapConfig(config.ClusterModeFederated, true)},
	}
	for _, testCase := range cases {
		report, err := PublishExistingConfiguration(context.Background(), testCase.db, testCase.cfg, log)
		if err != nil {
			t.Fatalf("%s: %v", testCase.name, err)
		}
		if report.Total() != 0 {
			t.Fatalf("%s: published %d rows", testCase.name, report.Total())
		}
	}
}
