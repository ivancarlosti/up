package services

import (
	"testing"
	"time"

	"github.com/ivancarlosti/up/internal/models"
)

func TestNotificationPoolWindow(t *testing.T) {
	cases := []struct {
		name string
		n    *models.Notification
		want time.Duration
	}{
		{
			name: "non smtp channels never pool",
			n:    &models.Notification{Type: models.NotificationWebhook},
			want: 0,
		},
		{
			name: "smtp without config never pools",
			n:    &models.Notification{Type: models.NotificationSMTP},
			want: 0,
		},
		{
			name: "zero disables the pool",
			n: &models.Notification{Type: models.NotificationSMTP,
				Config: models.NotificationConfig{SMTP: &models.SMTPConfig{}}},
			want: 0,
		},
		{
			name: "negative disables the pool",
			n: &models.Notification{Type: models.NotificationSMTP,
				Config: models.NotificationConfig{SMTP: &models.SMTPConfig{PoolWindowSeconds: -5}}},
			want: 0,
		},
		{
			name: "positive seconds become a duration",
			n: &models.Notification{Type: models.NotificationSMTP,
				Config: models.NotificationConfig{SMTP: &models.SMTPConfig{PoolWindowSeconds: 45}}},
			want: 45 * time.Second,
		},
		{
			name: "an oversized window is clamped",
			n: &models.Notification{Type: models.NotificationSMTP,
				Config: models.NotificationConfig{SMTP: &models.SMTPConfig{PoolWindowSeconds: 999999}}},
			want: time.Duration(models.MaxNotificationPoolSeconds) * time.Second,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := notificationPoolWindow(tc.n); got != tc.want {
				t.Errorf("notificationPoolWindow() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNotifiableEventOnlyDefinitiveStates(t *testing.T) {
	cases := []struct {
		status models.AggregateStatus
		event  models.NotificationEvent
		ok     bool
	}{
		{models.AggregateUp, models.EventUp, true},
		{models.AggregateDown, models.EventDown, true},
		{models.AggregateDegraded, models.EventDown, true},
		{models.AggregatePending, "", false},
		{models.AggregateUnknown, "", false},
		{models.AggregateMaintenance, "", false},
	}
	for _, tc := range cases {
		event, ok := notifiableEvent(tc.status)
		if event != tc.event || ok != tc.ok {
			t.Errorf("notifiableEvent(%q) = (%q, %v), want (%q, %v)",
				tc.status, event, ok, tc.event, tc.ok)
		}
	}
}
