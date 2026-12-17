package services

import (
	"strings"
	"testing"
	"time"

	"github.com/ivancarlosti/up/internal/models"
)

// TestSyncEntitiesCoversRowUUIDTargets pins the table behind RowUUID for every
// entity whose local id is resolved to a uuid before emitting a change. The
// system mapping was missing once, which made every save of the hardware alert
// channels fail with "unknown sync entity \"system\"".
func TestSyncEntitiesCoversRowUUIDTargets(t *testing.T) {
	for _, entity := range []string{
		models.EntityMonitor,
		models.EntityMonitorGroup,
		models.EntityMonitorTemplate,
		models.EntityStatusPage,
		models.EntityStatusPageSubscriber,
		models.EntityNotification,
		models.EntitySystem,
	} {
		if syncEntities[entity] == "" {
			t.Errorf("RowUUID(%q) has no table mapping", entity)
		}
	}
}

// TestBuildMonitorPayloadKeepsLocalIdentityOffTheWire pins the one rule that
// makes the protocol safe: a local id never travels. A receiver that received
// `"id":42` would either clash with one of its own rows or, worse, silently
// overwrite an unrelated one.
func TestBuildMonitorPayloadKeepsLocalIdentityOffTheWire(t *testing.T) {
	expiresAt := time.Date(2028, 1, 9, 19, 2, 41, 0, time.UTC)
	monitor := &models.Monitor{
		ID:              42,
		UUID:            "11111111-1111-4111-8111-111111111111",
		Name:            "api",
		Type:            models.MonitorTypeHTTP,
		Active:          true,
		IntervalSeconds: 60,
		TimeoutSeconds:  10,
		OriginNodeID:    "up-node-1",
		Revision:        3,
		NotificationIDs: []uint{7, 8},
		GroupID:         9,
		Status:          models.AggregateDown,
		Uptime24h:       99.5,
		Votes:           []models.NodeVote{{NodeID: "up-node-1", Online: true}},
		LastLatencyMS:   120,
		Config:          models.MonitorConfig{URL: "https://example.com/health"},
		// The expiration watches and the template link must survive the trip: a
		// monitor that arrives without them would silently stop alerting here.
		CertWatch:       true,
		CertWarnDays:    "30,14,7,1",
		DomainWatch:     true,
		DomainNotify:    true,
		DomainWarnDays:  "60,30",
		DomainExpiresAt: &expiresAt,
		TemplateUUID:    "44444444-4444-4444-8444-444444444444",
	}
	payload, err := BuildMonitorPayload(monitor)
	if err != nil {
		t.Fatalf("building the payload: %v", err)
	}
	wire := string(payload)

	for _, forbidden := range []string{
		`"id":42`,
		`"status":"down"`,
		`"votes"`,
		`"uptime_24h"`,
		`"last_latency_ms"`,
		`"group_id"`,
		`"notification_ids"`,
		// The relations are separate entities now: a group or channel list here
		// would give the relation two writers.
		`"group_uuid"`,
		`"notification_uuids"`,
	} {
		if strings.Contains(wire, forbidden) {
			t.Errorf("the payload must not carry %s:\n%s", forbidden, wire)
		}
	}

	for _, required := range []string{
		`"uuid":"11111111-1111-4111-8111-111111111111"`,
		`"revision":3`,
		`"origin_node_id":"up-node-1"`,
		`"url":"https://example.com/health"`,
		`"domain_watch":true`,
		`"domain_notify":true`,
		`"domain_warn_days":"60,30"`,
		`"domain_expires_at":"2028-01-09T19:02:41Z"`,
		`"template_uuid":"44444444-4444-4444-8444-444444444444"`,
	} {
		if !strings.Contains(wire, required) {
			t.Errorf("the payload must carry %s:\n%s", required, wire)
		}
	}
}

// TestBuildMonitorGroupMemberPayload pins the shape of a relation record: it names
// its two ends and nothing else, because its identity is derived from the pair.
func TestBuildMonitorGroupMemberPayload(t *testing.T) {
	payload, err := BuildMonitorGroupMemberPayload("monitor-uuid", "group-uuid")
	if err != nil {
		t.Fatalf("building the payload: %v", err)
	}
	wire := string(payload)
	if !strings.Contains(wire, `"monitor_uuid":"monitor-uuid"`) || !strings.Contains(wire, `"group_uuid":"group-uuid"`) {
		t.Fatalf("a membership payload must name both ends:\n%s", wire)
	}
}

// TestBuildMonitorTemplatePayloadDropsLocalDefaultLinks is the same rule applied
// to the one model that stores local ids inside a JSON column: the template
// defaults hold the channel/group ids that get applied to a new monitor, and
// sending those ids to another node would point at unrelated rows there.
func TestBuildMonitorTemplatePayloadDropsLocalDefaultLinks(t *testing.T) {
	template := &models.MonitorTemplate{
		ID:   5,
		UUID: "22222222-2222-4222-8222-222222222222",
		Name: "standard",
		Type: models.MonitorTypeHTTP,
		Defaults: models.TemplateDefaults{
			IntervalSeconds: 60,
			RunOn:           "all",
			NotificationIDs: []uint{7, 8},
			GroupID:         9,
		},
	}
	payload, err := BuildMonitorTemplatePayload(template, "group-a", []string{"chan-a"})
	if err != nil {
		t.Fatalf("building the payload: %v", err)
	}
	wire := string(payload)

	if strings.Contains(wire, `"notification_ids":[7,8]`) || strings.Contains(wire, `"group_id":9`) {
		t.Errorf("the template defaults must not carry local link ids:\n%s", wire)
	}
	if !strings.Contains(wire, `"notification_uuids":["chan-a"]`) || !strings.Contains(wire, `"group_uuid":"group-a"`) {
		t.Errorf("the template links must travel as uuids:\n%s", wire)
	}
}

// TestBuildNotificationPayloadCarriesTheSecrets guards the deliberate decision
// behind P2-1: the node that owns the send must hold the channel, so the
// credentials do travel (over TLS) and a future refactor must not quietly strip
// them, which would make the leader alert nobody.
func TestBuildNotificationPayloadCarriesTheSecrets(t *testing.T) {
	channel := &models.Notification{
		ID:   3,
		UUID: "33333333-3333-4333-8333-333333333333",
		Name: "ops",
		Type: models.NotificationWebhook,
		Config: models.NotificationConfig{
			Webhook: &models.WebhookConfig{URL: "https://hooks.example.com/secret"},
		},
	}
	payload, err := BuildNotificationPayload(channel)
	if err != nil {
		t.Fatalf("building the payload: %v", err)
	}
	wire := string(payload)

	if strings.Contains(wire, `"id":3`) {
		t.Errorf("the channel payload must not carry a local id:\n%s", wire)
	}
	if strings.Contains(wire, `"monitor_uuids"`) {
		t.Errorf("the channel's links are a separate entity:\n%s", wire)
	}
	if !strings.Contains(wire, "hooks.example.com/secret") {
		t.Errorf("the channel payload must carry its configuration:\n%s", wire)
	}
}
