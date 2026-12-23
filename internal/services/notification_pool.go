package services

import (
	"context"
	"encoding/json"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ivancarlosti/up/internal/models"
	"github.com/ivancarlosti/up/internal/notify"
)

// Notification pool timings. The scheduler wakes every few seconds; the claim
// timeout recovers a batch left in "sending" by a process that died mid-delivery.
const (
	notificationPoolClaimTimeout = 10 * time.Minute
	notificationPoolFlushLimit   = 50
)

// notificationPoolWindow returns the configured hold time of an SMTP channel,
// or zero when pooling is disabled (or the channel is not SMTP).
func notificationPoolWindow(notification *models.Notification) time.Duration {
	if notification == nil || notification.Type != models.NotificationSMTP || notification.Config.SMTP == nil {
		return 0
	}
	seconds := models.NormalizeNotificationPoolSeconds(notification.Config.SMTP.PoolWindowSeconds)
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

// enqueuePooled stores one alert in the open window of an SMTP channel.
//
// The notification row is locked while the open batch is looked up/created, so
// two monitors failing at the same instant on two cluster nodes join the same
// window instead of opening two batches. The returned log entry is a synthetic
// acknowledgement (it is not stored in notification_logs): the real delivery
// log rows are written when the batch is actually sent.
func (s *NotificationService) enqueuePooled(ctx context.Context, notification *models.Notification,
	monitorID, systemID uint, event models.NotificationEvent, message notify.Message, nodeID string) (models.NotificationLog, bool) {

	window := notificationPoolWindow(notification)
	if window == 0 {
		return models.NotificationLog{}, false
	}
	encoded, err := json.Marshal(message)
	if err != nil {
		s.log.Warn("could not encode a pooled notification", "notification_id", notification.ID, "error", err)
		return models.NotificationLog{}, false
	}
	now := time.Now().UTC()
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked models.Notification
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, notification.ID).Error; err != nil {
			return err
		}
		var batch models.NotificationPoolBatch
		findErr := tx.Where("notification_id = ? AND status = ? AND due_at > ?",
			notification.ID, models.NotificationPoolPending, now).
			Order("due_at DESC, id DESC").First(&batch).Error
		if findErr == gorm.ErrRecordNotFound {
			batch = models.NotificationPoolBatch{
				NotificationID: notification.ID,
				Status:         models.NotificationPoolPending,
				DueAt:          now.Add(window),
				CreatedAt:      now,
				UpdatedAt:      now,
			}
			if err := tx.Create(&batch).Error; err != nil {
				return err
			}
		} else if findErr != nil {
			return findErr
		}
		item := models.NotificationPoolItem{
			BatchID:        batch.ID,
			NotificationID: notification.ID,
			MonitorID:      monitorID,
			SystemID:       systemID,
			Event:          event,
			MessageJSON:    string(encoded),
			NodeID:         nodeID,
			CreatedAt:      now,
		}
		return tx.Create(&item).Error
	})
	if err != nil {
		s.log.Warn("could not queue a pooled notification", "notification_id", notification.ID, "error", err)
		return models.NotificationLog{}, false
	}
	return models.NotificationLog{
		NotificationID: notification.ID,
		MonitorID:      monitorID,
		SystemID:       systemID,
		Event:          event,
		Success:        true,
		NodeID:         nodeID,
		CreatedAt:      now,
	}, true
}

// RunPoolDue delivers the SMTP batches whose pool window has closed.
//
// It is safe to call on every node: the pending -> sending transition is one
// atomic UPDATE, so only the node that wins the claim sends the e-mail.
func (s *NotificationService) RunPoolDue(ctx context.Context, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	stale := now.Add(-notificationPoolClaimTimeout)
	if err := s.db.WithContext(ctx).Model(&models.NotificationPoolBatch{}).
		Where("status = ? AND claimed_at IS NOT NULL AND claimed_at < ?", models.NotificationPoolSending, stale).
		Updates(map[string]any{
			"status":     models.NotificationPoolPending,
			"claimed_at": nil,
			"updated_at": now,
		}).Error; err != nil {
		return ErrInternal(err)
	}

	var batches []models.NotificationPoolBatch
	if err := s.db.WithContext(ctx).
		Where("status = ? AND due_at <= ?", models.NotificationPoolPending, now).
		Order("due_at ASC, id ASC").Limit(notificationPoolFlushLimit).
		Find(&batches).Error; err != nil {
		return ErrInternal(err)
	}
	for i := range batches {
		if err := s.flushPoolBatch(ctx, &batches[i], now); err != nil {
			s.log.Warn("could not process a notification pool batch",
				"batch_id", batches[i].ID, "notification_id", batches[i].NotificationID, "error", err)
		}
	}
	return nil
}

// flushPoolBatch claims one due batch, renders all its alerts into one SMTP
// message and records one delivery log row per queued alert.
func (s *NotificationService) flushPoolBatch(ctx context.Context, batch *models.NotificationPoolBatch, now time.Time) error {
	claim := s.db.WithContext(ctx).Model(&models.NotificationPoolBatch{}).
		Where("id = ? AND status = ?", batch.ID, models.NotificationPoolPending).
		Updates(map[string]any{
			"status":     models.NotificationPoolSending,
			"claimed_at": now,
			"updated_at": now,
		})
	if claim.Error != nil {
		return claim.Error
	}
	if claim.RowsAffected == 0 {
		return nil
	}

	finish := func(status, lastError string, processedAt time.Time) error {
		return s.db.WithContext(ctx).Model(&models.NotificationPoolBatch{}).Where("id = ?", batch.ID).
			Updates(map[string]any{
				"status":       status,
				"last_error":   trimmed(lastError, 1000),
				"processed_at": processedAt,
				"updated_at":   processedAt,
			}).Error
	}

	var notification models.Notification
	if err := s.db.WithContext(ctx).First(&notification, batch.NotificationID).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return finish(models.NotificationPoolSkipped, "the notification channel no longer exists", now)
		}
		return err
	}
	if notification.Type != models.NotificationSMTP || notification.Config.SMTP == nil {
		return finish(models.NotificationPoolSkipped, "the notification channel is not an smtp channel", now)
	}
	if !notification.Active {
		return finish(models.NotificationPoolSkipped, "the notification channel is disabled", now)
	}

	var items []models.NotificationPoolItem
	if err := s.db.WithContext(ctx).Where("batch_id = ?", batch.ID).Order("id ASC").Find(&items).Error; err != nil {
		return err
	}
	if len(items) == 0 {
		return finish(models.NotificationPoolSent, "", now)
	}

	messages := make([]notify.Message, 0, len(items))
	validItems := make([]models.NotificationPoolItem, 0, len(items))
	for _, item := range items {
		var message notify.Message
		if err := json.Unmarshal([]byte(item.MessageJSON), &message); err != nil {
			s.log.Warn("could not decode a pooled notification item",
				"batch_id", batch.ID, "item_id", item.ID, "error", err)
			continue
		}
		messages = append(messages, message)
		validItems = append(validItems, item)
	}
	if len(messages) == 0 {
		return finish(models.NotificationPoolFailed, "none of the queued alerts could be decoded", now)
	}
	pooled := notify.NewPoolMessage(messages, s.cfg.AppURL)

	started := time.Now()
	sendErr := s.engine.Send(&notification, pooled)
	durationMS := time.Since(started).Milliseconds()
	deliveredAt := time.Now().UTC()

	status := models.NotificationPoolSent
	lastError := ""
	if sendErr != nil {
		status = models.NotificationPoolFailed
		lastError = trimmed(sendErr.Error(), 900)
		s.log.Warn("pooled notification delivery failed",
			"batch_id", batch.ID, "notification_id", notification.ID,
			"alerts", len(validItems), "error", sendErr)
	} else {
		s.log.Info("pooled notification delivered",
			"batch_id", batch.ID, "notification_id", notification.ID,
			"alerts", len(validItems), "duration_ms", durationMS)
	}

	for _, item := range validItems {
		entry := models.NotificationLog{
			NotificationID: notification.ID,
			MonitorID:      item.MonitorID,
			SystemID:       item.SystemID,
			Event:          item.Event,
			Success:        sendErr == nil,
			Error:          lastError,
			DurationMS:     durationMS,
			NodeID:         s.cfg.NodeID,
			CreatedAt:      deliveredAt,
		}
		if dbErr := s.db.WithContext(ctx).Create(&entry).Error; dbErr != nil {
			s.log.Error("could not store the notification log", "error", dbErr)
		}
		s.publish("notification.log", entry)
	}
	if err := finish(status, lastError, deliveredAt); err != nil {
		return ErrInternal(err)
	}
	return nil
}

// PurgePoolOlderThan removes processed pool batches (and their items) that are
// older than before. Pending batches are never removed by the retention job:
// they still have an alert to deliver.
func (s *NotificationService) PurgePoolOlderThan(ctx context.Context, before time.Time) (int64, error) {
	var ids []uint
	if err := s.db.WithContext(ctx).Model(&models.NotificationPoolBatch{}).
		Where("created_at < ? AND status IN ?", before,
			[]string{models.NotificationPoolSent, models.NotificationPoolFailed, models.NotificationPoolSkipped}).
		Pluck("id", &ids).Error; err != nil {
		return 0, ErrInternal(err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if err := s.db.WithContext(ctx).Where("batch_id IN ?", ids).
		Delete(&models.NotificationPoolItem{}).Error; err != nil {
		return 0, ErrInternal(err)
	}
	result := s.db.WithContext(ctx).Where("id IN ?", ids).Delete(&models.NotificationPoolBatch{})
	if result.Error != nil {
		return 0, ErrInternal(result.Error)
	}
	return result.RowsAffected, nil
}
