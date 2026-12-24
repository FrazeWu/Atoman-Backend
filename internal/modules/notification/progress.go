package notification

import (
	"atoman/internal/model"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RecipientNotice describes one event that is delivered to several users, such as
// the followers of a debate. It is created inside the caller's transaction.
type RecipientNotice struct {
	Type       string
	SourceType string
	SourceID   uuid.UUID
	ActorID    *uuid.UUID
	Recipients []uuid.UUID
	Meta       model.NotificationMeta

	// AggregationKey keeps at most one unread notification per recipient and key.
	// A later event updates that row through Merge instead of creating another one.
	AggregationKey string
	Merge          func(existing, incoming model.NotificationMeta) model.NotificationMeta

	// A recipient who muted (MuteSourceType, MuteSourceID) is skipped.
	MuteSourceType string
	MuteSourceID   uuid.UUID
}

// CreateForRecipients writes the notifications and returns the IDs of the rows that were
// created or updated, so the caller can publish them after the transaction commits.
// The actor and duplicate recipients are skipped.
func CreateForRecipients(tx *gorm.DB, notice RecipientNotice) ([]uuid.UUID, error) {
	recipients := uniqueRecipients(notice.Recipients, notice.ActorID)
	if len(recipients) == 0 {
		return nil, nil
	}
	if notice.MuteSourceType != "" && notice.MuteSourceID != uuid.Nil {
		var muted []uuid.UUID
		if err := tx.Model(&model.NotificationMute{}).
			Where("user_id IN ? AND source_type = ? AND source_id = ?", recipients, notice.MuteSourceType, notice.MuteSourceID).
			Pluck("user_id", &muted).Error; err != nil {
			return nil, err
		}
		recipients = withoutRecipients(recipients, muted)
	}

	ids := make([]uuid.UUID, 0, len(recipients))
	for _, recipientID := range recipients {
		id, err := createForRecipient(tx, notice, recipientID)
		if err != nil {
			return nil, err
		}
		if id != uuid.Nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func createForRecipient(tx *gorm.DB, notice RecipientNotice, recipientID uuid.UUID) (uuid.UUID, error) {
	if notice.AggregationKey != "" {
		var existing model.Notification
		err := tx.Where("recipient_id = ? AND aggregation_key = ? AND read_at IS NULL", recipientID, notice.AggregationKey).
			Limit(1).Find(&existing).Error
		if err != nil {
			return uuid.Nil, err
		}
		if existing.ID != uuid.Nil {
			meta := notice.Meta
			if notice.Merge != nil {
				meta = notice.Merge(existing.Meta, notice.Meta)
			}
			updates := map[string]any{"meta": meta}
			if notice.ActorID != nil {
				updates["actor_id"] = *notice.ActorID
			}
			if err := tx.Model(&existing).Updates(updates).Error; err != nil {
				return uuid.Nil, err
			}
			return existing.ID, nil
		}
		created := model.Notification{
			RecipientID: recipientID, ActorID: notice.ActorID, Type: notice.Type,
			SourceType: notice.SourceType, SourceID: notice.SourceID,
			AggregationKey: notice.AggregationKey, Meta: notice.Meta,
		}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&created)
		if result.Error != nil {
			return uuid.Nil, result.Error
		}
		if result.RowsAffected == 0 {
			return uuid.Nil, nil
		}
		return created.ID, nil
	}

	created := model.Notification{
		RecipientID: recipientID, ActorID: notice.ActorID, Type: notice.Type,
		SourceType: notice.SourceType, SourceID: notice.SourceID, Meta: notice.Meta,
	}
	// No conflict target: any unique index that already covers this notification makes the insert a no-op.
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&created)
	if result.Error != nil {
		return uuid.Nil, result.Error
	}
	if result.RowsAffected == 0 {
		return uuid.Nil, nil
	}
	return created.ID, nil
}

// PublishCreated loads the notifications with their actor and hands each one to the publisher.
// It is meant to run after the creating transaction has committed.
func PublishCreated(db *gorm.DB, publisher NotificationPublisher, ids []uuid.UUID) {
	if publisher == nil || len(ids) == 0 {
		return
	}
	var notifications []model.Notification
	if err := db.Preload("Actor").Where("id IN ?", ids).Find(&notifications).Error; err != nil {
		return
	}
	for i := range notifications {
		notification := notifications[i]
		publisher(notification.RecipientID, &notification)
	}
}

func uniqueRecipients(recipients []uuid.UUID, actorID *uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]struct{}, len(recipients))
	out := make([]uuid.UUID, 0, len(recipients))
	for _, id := range recipients {
		if id == uuid.Nil || (actorID != nil && id == *actorID) {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func withoutRecipients(recipients, excluded []uuid.UUID) []uuid.UUID {
	skip := make(map[uuid.UUID]struct{}, len(excluded))
	for _, id := range excluded {
		skip[id] = struct{}{}
	}
	out := recipients[:0:0]
	for _, id := range recipients {
		if _, ok := skip[id]; !ok {
			out = append(out, id)
		}
	}
	return out
}
