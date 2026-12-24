package debate_voting

import (
	"atoman/internal/model"
	"atoman/internal/modules/notification"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	notificationTypeConclusion   = "debate_conclusion"
	notificationSourceConclusion = "debate_conclusion"
	notificationSourceDebate     = "debate"
)

// notifyConclusionChanged tells every follower that the debate's conclusion changed.
func notifyConclusionChanged(tx *gorm.DB, debate model.Debate, event model.DebateConclusionEvent) ([]uuid.UUID, error) {
	var followers []uuid.UUID
	if err := tx.Model(&model.DebateFollow{}).Where("debate_id = ?", debate.ID).Pluck("user_id", &followers).Error; err != nil {
		return nil, err
	}
	return notification.CreateForRecipients(tx, notification.RecipientNotice{
		Type:       notificationTypeConclusion,
		SourceType: notificationSourceConclusion,
		SourceID:   event.ID,
		Recipients: followers,
		Meta: model.NotificationMeta{
			"debate_id":    debate.ID.String(),
			"debate_title": debate.Title,
			"direction":    event.Direction,
			"event_id":     event.ID.String(),
		},
		MuteSourceType: notificationSourceDebate,
		MuteSourceID:   debate.ID,
	})
}
