package debate

import (
	"strings"
	"unicode/utf8"

	"atoman/internal/model"
	"atoman/internal/modules/notification"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	NotificationTypeEntry     = "debate_entry"
	NotificationTypeChallenge = "debate_challenge"

	notificationSourceDebate    = "debate"
	notificationSourceChallenge = "debate_challenge"
	maxNotificationRecentItems  = 3
	maxNotificationSnippetRunes = 40
)

// SetNotificationPublisher lets the service push notifications to connected clients after commit.
func (s *Service) SetNotificationPublisher(publisher notification.NotificationPublisher) {
	s.notify = publisher
}

func (s *Service) publishNotifications(ids []uuid.UUID) {
	notification.PublishCreated(s.db, s.notify, ids)
}

func debateFollowerIDs(tx *gorm.DB, debateID uuid.UUID) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := tx.Model(&model.DebateFollow{}).Where("debate_id = ?", debateID).Pluck("user_id", &ids).Error
	return ids, err
}

func entrySnippet(entry model.DebateEntry) string {
	text := strings.TrimSpace(entry.Title)
	if text == "" {
		text = strings.Join(strings.Fields(entry.Content), " ")
	}
	if utf8.RuneCountInString(text) > maxNotificationSnippetRunes {
		text = string([]rune(text)[:maxNotificationSnippetRunes]) + "…"
	}
	return text
}

// notifyEntryCreated tells followers about a new claim, evidence or rebuttal.
// Each follower keeps one unread notification per debate whose count and latest entries are updated.
func notifyEntryCreated(tx *gorm.DB, debate model.Debate, entry model.DebateEntry, actorID uuid.UUID) ([]uuid.UUID, error) {
	followers, err := debateFollowerIDs(tx, debate.ID)
	if err != nil {
		return nil, err
	}
	item := map[string]any{"id": entry.ID.String(), "entry_type": entry.EntryType, "snippet": entrySnippet(entry)}
	return notification.CreateForRecipients(tx, notification.RecipientNotice{
		Type:       NotificationTypeEntry,
		SourceType: notificationSourceDebate,
		SourceID:   debate.ID,
		ActorID:    &actorID,
		Recipients: followers,
		Meta: model.NotificationMeta{
			"debate_id":     debate.ID.String(),
			"debate_title":  debate.Title,
			"count":         1,
			"last_entry_id": entry.ID.String(),
			"entries":       []any{item},
		},
		AggregationKey: "debate_progress:" + debate.ID.String(),
		Merge:          mergeEntryProgress(item, entry.ID),
		MuteSourceType: notificationSourceDebate,
		MuteSourceID:   debate.ID,
	})
}

func mergeEntryProgress(item map[string]any, entryID uuid.UUID) func(existing, incoming model.NotificationMeta) model.NotificationMeta {
	return func(existing, incoming model.NotificationMeta) model.NotificationMeta {
		merged := model.NotificationMeta{}
		for key, value := range incoming {
			merged[key] = value
		}
		count := 1
		if number, ok := existing["count"].(float64); ok {
			count = int(number) + 1
		}
		recent := []any{}
		if previous, ok := existing["entries"].([]any); ok {
			recent = append(recent, previous...)
		}
		recent = append(recent, item)
		if len(recent) > maxNotificationRecentItems {
			recent = recent[len(recent)-maxNotificationRecentItems:]
		}
		merged["count"] = count
		merged["entries"] = recent
		merged["last_entry_id"] = entryID.String()
		return merged
	}
}

// notifyChallengeCreated tells the author of the challenged entry. Challenges aimed at a relation
// or reference go to the debate creator.
func notifyChallengeCreated(tx *gorm.DB, debate model.Debate, challenge model.DebateChallenge) ([]uuid.UUID, error) {
	recipient := debate.UserID
	if challenge.TargetType == model.DebateChallengeTargetEntry {
		var authorIDs []uuid.UUID
		if err := tx.Model(&model.DebateEntry{}).Where("id = ? AND debate_id = ?", challenge.TargetID, debate.ID).
			Limit(1).Pluck("user_id", &authorIDs).Error; err != nil {
			return nil, err
		}
		if len(authorIDs) > 0 && authorIDs[0] != uuid.Nil {
			recipient = authorIDs[0]
		}
	}
	actorID := challenge.CreatedBy
	return notification.CreateForRecipients(tx, notification.RecipientNotice{
		Type:       NotificationTypeChallenge,
		SourceType: notificationSourceChallenge,
		SourceID:   challenge.ID,
		ActorID:    &actorID,
		Recipients: []uuid.UUID{recipient},
		Meta: model.NotificationMeta{
			"debate_id":    debate.ID.String(),
			"debate_title": debate.Title,
			"challenge_id": challenge.ID.String(),
			"target_type":  challenge.TargetType,
			"target_id":    challenge.TargetID.String(),
			"reason_code":  challenge.ReasonCode,
		},
		MuteSourceType: notificationSourceDebate,
		MuteSourceID:   debate.ID,
	})
}
