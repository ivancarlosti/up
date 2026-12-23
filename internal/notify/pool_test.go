package notify

import (
	"strings"
	"testing"
	"time"
)

func poolSample(name, target string, status string, detail string) Message {
	return Message{
		Event:        "down",
		Status:       status,
		Title:        "[DOWN] " + name,
		MonitorName:  name,
		MonitorType:  "http",
		MonitorURL:   target,
		Message:      detail,
		LatencyMS:    42,
		NodeID:       "up-node-1",
		InstanceURL:  "https://up.example.com",
		DashboardURL: "https://up.example.com/monitors/1",
		Timestamp:    time.Date(2026, 12, 22, 21, 56, 0, 0, time.UTC),
	}
}

func TestNewPoolMessageKeepsSingleAlertUntouched(t *testing.T) {
	one := poolSample("api", "https://api.example.com", "down", "connection refused")
	pooled := NewPoolMessage([]Message{one}, "https://up.example.com")
	if pooled.Title != one.Title || pooled.MonitorName != one.MonitorName {
		t.Fatalf("a single alert must keep its original message, got %+v", pooled)
	}
	if pooled.PooledItems() != nil {
		t.Fatal("a single alert must not be marked as pooled")
	}
}

func TestNewPoolMessageMergesAlertsIntoOneBody(t *testing.T) {
	first := poolSample("api", "https://api.example.com", "down", "connection refused")
	second := poolSample("db", "tcp://db.example.com:5432", "down", `dial tcp: i/o timeout "quoted"`)
	pooled := NewPoolMessage([]Message{first, second}, "https://up.example.com")
	if !strings.Contains(pooled.Title, "2 alerts") {
		t.Fatalf("pooled title should count the alerts, got %q", pooled.Title)
	}
	if !strings.Contains(pooled.Title, "api") || !strings.Contains(pooled.Title, "db") {
		t.Fatalf("pooled title should name the monitors, got %q", pooled.Title)
	}
	if got := len(pooled.PooledItems()); got != 2 {
		t.Fatalf("PooledItems() = %d, want 2", got)
	}
	text := pooled.Text()
	for _, want := range []string{"api", "db", "https://api.example.com", "tcp://db.example.com:5432", "connection refused"} {
		if !strings.Contains(text, want) {
			t.Errorf("pooled text is missing %q:\n%s", want, text)
		}
	}
	html := pooled.HTML()
	for _, want := range []string{"2 alerts", "api", "db", "https://up.example.com/monitors/1"} {
		if !strings.Contains(html, want) {
			t.Errorf("pooled HTML is missing %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, `"quoted"`) {
		t.Error("the HTML body must escape the check detail")
	}
}
