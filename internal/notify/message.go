// Package notify wraps the shoutrrr engine and turns an internal Message into
// the payload expected by the SMTP, Webhook, Slack, Discord and Telegram
// channels.
//
// Design notes (see docs/notifications.md):
//   - SMTP is delivered through shoutrrr's "smtp" service.
//   - Webhook is delivered through shoutrrr's "generic" service. Up renders the
//     body with a Go text/template first and hands the result over as the raw
//     request body (shoutrrr sends params["message"] verbatim when no template
//     is configured), so operators get full control over the payload while the
//     transport (method, headers, TLS) stays inside shoutrrr.
//   - Slack, Discord and Telegram are delivered through their shoutrrr services
//     using the same plain text body as SMTP (Message.Text); the message title
//     travels in shoutrrr's "title" parameter.
package notify

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/ivancarlosti/up/internal/models"
)

// Message is the data available to notifiers and to the webhook body template.
type Message struct {
	// Event is "down", "up" or "test".
	Event string
	// Status is the aggregated status (up, down, degraded, pending, unknown).
	Status string
	// Title is a short human readable summary, e.g. "[DOWN] API Gateway".
	Title string
	// Monitor fields.
	MonitorName        string
	MonitorType        string
	MonitorURL         string
	MonitorDescription string
	// MonitorTags is the monitor's tag list, exposed as an array (use
	// {{json .MonitorTags}} or {{range .MonitorTags}}). TagsCSV is the same
	// data as one comma separated string.
	MonitorTags []string
	// DomainStatuses is the RDAP registry status list of the domain a
	// certificate/domain reminder is about ("active", "client transfer
	// prohibited"...). It is empty for every other event and for a manual or a
	// WHOIS lookup, which publish no registry status. DomainStatusCSV is the
	// same data as one comma separated string.
	DomainStatuses []string
	// MonitorGroup is the name of the single group the monitor belongs to, and
	// MonitorGroupID is its id; both are empty when the monitor belongs to no
	// group. They are the only group fields: a monitor belongs to one group, so
	// there is no plural form to keep in step.
	MonitorGroup   string
	MonitorGroupID uint
	// Message is the check result message ("200 - OK", "connection refused"...).
	Message string
	// LatencyMS is the latency of the heartbeat that triggered the event.
	LatencyMS int64
	// NodeID is the cluster node that produced the heartbeat.
	NodeID string
	// Timestamp is the moment of the event (UTC).
	Timestamp time.Time
	// InstanceURL is APP_URL, used to build links inside the notifications.
	InstanceURL string
	// DashboardURL is the page of the instance the notification is about: the
	// detail page of the monitor for a status event (/monitors/<id>), or the
	// expiry worklist for a certificate/domain reminder (/admin/expiry). It is
	// empty when APP_URL is not configured; InstanceURL stays the instance root.
	DashboardURL string
	// TextBody and HTMLBody are rendered bodies supplied by the caller. The
	// status page subscription mails use them to send localized text and HTML;
	// every other caller leaves both empty and keeps the default rendering.
	TextBody string
	HTMLBody string
	// poolItems holds the individual alerts merged into a pooled SMTP mail. It
	// is unexported so the JSON wire payload of a regular Message stays exactly
	// the same; only NewPoolMessage fills it.
	poolItems []Message
	// The hardware monitoring fields. They are empty for every monitor event, and
	// they are what makes the bodies say "System" instead of "Monitor".
	//
	// SystemMetric is the rule that fired (cpu, memory, disk, down),
	// SystemValue its measured average and SystemThreshold the configured limit
	// (0 for the down rule, which has no percentage).
	SystemName       string
	SystemHost       string
	SystemMetric     string
	SystemValue      float64
	SystemThreshold  float64
	SystemMinMinutes int
}

// SPA routes the notifications link to. They mirror web/src/router/index.ts: the
// monitor detail route and the expiry worklist that lists every deduplicated
// certificate/domain target.
const (
	monitorsPathPrefix = "/monitors/"
	// systemsPathPrefix is the hardware detail page: the charts, the containers
	// and the disks of one machine.
	systemsPathPrefix = "/systems/"
	// ExpiryPath is the page that shows the certificates and the domains Up
	// watches, with the monitors that share each of them.
	ExpiryPath = "/admin/expiry"
)

// NewMessage builds the message of a status change.
//
// group is the single group the monitor belongs to (nil when it belongs to none),
// resolved by the caller because a Monitor carries no group name by itself on the
// notification path; it is passed here so every delivery path ends up with the same
// populated payload.
func NewMessage(event models.NotificationEvent, monitor *models.Monitor, status models.AggregateStatus,
	detail string, latencyMS int64, nodeID, instanceURL string, group *models.MonitorGroupRef,
	opts ...MessageOption) Message {
	groupName := ""
	groupID := uint(0)
	if group != nil {
		groupID = group.ID
		groupName = group.Name
	}
	message := Message{
		Event:              string(event),
		Status:             string(status),
		Title:              fmt.Sprintf("[%s] %s", strings.ToUpper(string(event)), monitor.Name),
		MonitorName:        monitor.Name,
		MonitorType:        string(monitor.Type),
		MonitorURL:         MonitorTarget(monitor),
		MonitorDescription: monitor.Description,
		MonitorTags:        monitor.TagList(),
		MonitorGroup:       groupName,
		MonitorGroupID:     groupID,
		Message:            detail,
		LatencyMS:          latencyMS,
		NodeID:             nodeID,
		Timestamp:          time.Now().UTC(),
		InstanceURL:        instanceURL,
		DashboardURL:       DashboardLink(event, monitor.ID, instanceURL),
	}
	// The optional extras are applied last so a caller can decorate the message
	// without NewMessage growing a parameter per event-specific field.
	for _, opt := range opts {
		if opt != nil {
			opt(&message)
		}
	}
	return message
}

// NewPoolMessage merges several alerts into the single message an SMTP pool
// delivers once its window closes. A single queued alert keeps its original
// message byte for byte, so an SMTP channel whose failures do not overlap still
// produces the same subject and body it always did.
func NewPoolMessage(items []Message, instanceURL string) Message {
	if len(items) == 1 {
		return items[0]
	}
	title := "[0 alerts]"
	if len(items) > 0 {
		names := make([]string, 0, len(items))
		seen := map[string]bool{}
		for _, item := range items {
			name := strings.TrimSpace(item.Subject())
			if name == "" {
				name = "monitor"
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
		shown := names
		if len(shown) > 3 {
			shown = append(append([]string{}, shown[:3]...), fmt.Sprintf("+%d more", len(names)-3))
		}
		title = fmt.Sprintf("[%d alerts] %s", len(items), strings.Join(shown, ", "))
	}
	return Message{
		Event:       "pool",
		Status:      "down",
		Title:       title,
		Timestamp:   time.Now().UTC(),
		InstanceURL: instanceURL,
		poolItems:   append([]Message(nil), items...),
	}
}

// PooledItems returns the alerts merged into this message, or nil for a normal
// one-alert message. It is used by the tests and by callers that need to inspect
// a pooled delivery before it is rendered.
func (m Message) PooledItems() []Message {
	if len(m.poolItems) == 0 {
		return nil
	}
	return append([]Message(nil), m.poolItems...)
}

// MessageOption decorates a Message at construction. It is how an event specific
// field (today only the RDAP registry statuses of a domain reminder) reaches the
// payloads without a parameter that every other caller would pass as nil.
type MessageOption func(*Message)

// WithDomainStatuses attaches the registry status list of a domain reminder to
// the message. A non-domain event leaves it empty, and the payloads omit the
// field entirely, so their shape is unchanged.
func WithDomainStatuses(statuses []string) MessageOption {
	return func(m *Message) {
		m.DomainStatuses = trimList(statuses)
	}
}

// DashboardLink returns the page of the instance that shows what a notification
// is about, so an alert links to its own subject instead of the instance root:
//
//   - a status event (down, up) links to the detail page of its monitor
//     (/monitors/<id>), which is where the statistics, the event log and the
//     heartbeats of the alerting monitor live whatever its type is (http, dns,
//     tcp, ...);
//   - a certificate or domain reminder links to the expiry worklist
//     (/admin/expiry), because the notification is about a host or a domain and
//     not about one monitor: the worklist deduplicates the targets, so the same
//     certificate can back many monitors and no single detail page shows them
//     all;
//   - a test message is rendered for a sample monitor that is not stored (id 0),
//     so it keeps the dashboard root - /monitors/0 would be a dead link.
//
// instanceURL is APP_URL; its trailing slash, if any, is tolerated. An empty
// instanceURL yields an empty link rather than a path a receiver could not
// resolve.
func DashboardLink(event models.NotificationEvent, monitorID uint, instanceURL string) string {
	base := strings.TrimRight(strings.TrimSpace(instanceURL), "/")
	if base == "" {
		return ""
	}
	switch event {
	case models.EventCertExpiring, models.EventCertExpired,
		models.EventDomainExpiring, models.EventDomainExpired:
		return base + ExpiryPath
	case models.EventTest:
		return base
	}
	if monitorID == 0 {
		return base
	}
	return base + monitorsPathPrefix + strconv.FormatUint(uint64(monitorID), 10)
}

// Link is the URL a notification should print: the specific page of the event
// when it could be built, the instance root otherwise. It is empty when APP_URL
// is not configured.
func (m Message) Link() string {
	if m.DashboardURL != "" {
		return m.DashboardURL
	}
	return m.InstanceURL
}

// TagsCSV is the monitor's tags as one comma separated string, the flat form of
// MonitorTags ({{.TagsCSV}} in a body template).
func (m Message) TagsCSV() string {
	return joinCSV(m.MonitorTags)
}

// DomainStatusCSV is the registry status list as one comma separated string, the
// flat form of DomainStatuses ({{.DomainStatusCSV}} in a body template). It is
// empty for every event that is not a domain reminder.
func (m Message) DomainStatusCSV() string {
	return joinCSV(m.DomainStatuses)
}

// joinCSV trims and drops the empty values but keeps the caller's order, so the
// flat form lists tags exactly like the array form does. It does not use
// models.JoinList on purpose: that helper sorts its items, and the two forms of
// the same list must not disagree.
func joinCSV(items []string) string {
	return strings.Join(trimList(items), ",")
}

// trimList drops the empty values and trims the rest, keeping the caller's order.
// Both the array field and its flat form go through it, so they cannot disagree.
func trimList(items []string) []string {
	cleaned := make([]string, 0, len(items))
	for _, item := range items {
		if value := strings.TrimSpace(item); value != "" {
			cleaned = append(cleaned, value)
		}
	}
	return cleaned
}

// MonitorTarget returns the probe target in a readable form.
func MonitorTarget(monitor *models.Monitor) string {
	cfg := monitor.Config
	switch monitor.Type {
	case models.MonitorTypeHTTP, models.MonitorTypeKeyword, models.MonitorTypeWebSocket:
		return cfg.URL
	case models.MonitorTypeTCP:
		return fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	case models.MonitorTypeDNS:
		return fmt.Sprintf("%s %s @%s", cfg.RecordType, cfg.Hostname, cfg.ResolverServer)
	case models.MonitorTypeSSL:
		port := cfg.Port
		if port <= 0 {
			port = models.DefaultSSLPort
		}
		return fmt.Sprintf("%s:%d", cfg.Host, port)
	}
	return string(monitor.Type)
}

// RenderBody executes the operator provided webhook body template. An empty
// template falls back to a compact JSON payload.
func (m Message) RenderBody(bodyTemplate string) (string, error) {
	if strings.TrimSpace(bodyTemplate) == "" {
		encoded, err := json.Marshal(m.jsonPayload())
		if err != nil {
			return "", err
		}
		return string(encoded), nil
	}

	tpl, err := template.New("webhook").Option("missingkey=zero").Funcs(templateFuncs()).Parse(bodyTemplate)
	if err != nil {
		return "", fmt.Errorf("parsing the webhook body template: %w", err)
	}
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, m); err != nil {
		return "", fmt.Errorf("rendering the webhook body template: %w", err)
	}
	return buf.String(), nil
}

// jsonPayload is the default webhook body. Tags travel both as an array (what a
// consumer parses) and as a comma separated string (what a human reads in a log
// line); the group is a single value, so group/group_id are the whole of it.
func (m Message) jsonPayload() map[string]any {
	payload := map[string]any{
		"event":   m.Event,
		"monitor": m.MonitorName,
		"type":    m.MonitorType,
		"target":  m.MonitorURL,
		"status":  m.Status,
		"message": m.Message,
		// group and group_id are the single group of the monitor ("" and 0 when
		// it belongs to none).
		"group":        m.MonitorGroup,
		"group_id":     m.MonitorGroupID,
		"tags":         m.MonitorTags,
		"tags_csv":     m.TagsCSV(),
		"latency_ms":   m.LatencyMS,
		"node":         m.NodeID,
		"timestamp":    m.Timestamp.Format(time.RFC3339),
		"instance_url": m.InstanceURL,
		// dashboard_url is the page of the instance the alert is about: the
		// monitor detail for a status event, the expiry worklist for a
		// certificate/domain reminder. Empty when APP_URL is not configured.
		"dashboard_url": m.DashboardURL,
	}
	// The registry statuses only exist for a domain reminder, so the field is
	// added only when there is something to report: the payload of every other
	// event keeps exactly the shape it had before.
	if len(m.DomainStatuses) > 0 {
		payload["domain_statuses"] = m.DomainStatuses
		payload["domain_statuses_csv"] = m.DomainStatusCSV()
	}
	// A hardware alert names the machine and the rule that fired. The monitor
	// keys above carry the same name and host, so a consumer that only knows
	// monitor payloads keeps working; these are the extra fields it can read
	// when it wants to route a box apart from a probe.
	if m.isSystem() {
		payload["system"] = m.SystemName
		payload["system_host"] = m.SystemHost
		payload["metric"] = m.SystemMetric
		payload["value"] = m.SystemValue
		payload["min_minutes"] = m.SystemMinMinutes
		if m.SystemMetric != string(models.SystemAlertDown) {
			payload["threshold"] = m.SystemThreshold
		}
	}
	return payload
}

// templateFuncs are the helpers available inside a webhook body template.
func templateFuncs() template.FuncMap {
	return template.FuncMap{
		"json": func(value any) string {
			encoded, err := json.Marshal(value)
			if err != nil {
				return ""
			}
			return string(encoded)
		},
		"urlquery": url.QueryEscape,
		"upper":    strings.ToUpper,
		"lower":    strings.ToLower,
		"trim":     strings.TrimSpace,
		"default": func(fallback, value string) string {
			if strings.TrimSpace(value) == "" {
				return fallback
			}
			return value
		},
	}
}
