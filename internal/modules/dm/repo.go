package dm

import (
	"errors"
	"time"

	"atoman/internal/model"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Repo struct{ db *gorm.DB }

type ResolvedTarget struct {
	Ref         TargetRef
	OwnerUserID uuid.UUID
}

type ConversationAccess struct {
	Conversation   model.DMConversation
	ChannelOwnerID uuid.UUID
}

func NewRepo(db *gorm.DB) *Repo { return &Repo{db: db} }

func (r *Repo) Transaction(fn func(*Repo) error) error {
	return r.db.Transaction(func(tx *gorm.DB) error { return fn(NewRepo(tx)) })
}

func (r *Repo) ResolveTarget(target TargetRef) (ResolvedTarget, error) {
	switch target.Type {
	case model.DMPartyUser:
		var user model.User
		if err := r.db.First(&user, "uuid = ?", target.ID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ResolvedTarget{}, ErrTargetNotFound
			}
			return ResolvedTarget{}, err
		}
		return ResolvedTarget{Ref: target, OwnerUserID: user.UUID}, nil
	case model.DMPartyChannel:
		var channel model.Channel
		if err := r.db.First(&channel, "id = ?", target.ID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ResolvedTarget{}, ErrTargetNotFound
			}
			return ResolvedTarget{}, err
		}
		if channel.UserID == nil {
			return ResolvedTarget{}, ErrTargetNotFound
		}
		return ResolvedTarget{Ref: target, OwnerUserID: *channel.UserID}, nil
	default:
		return ResolvedTarget{}, ErrTargetNotFound
	}
}

func (r *Repo) FindConversation(first, second TargetRef) (model.DMConversation, error) {
	first, second, err := NormalizeParties(first, second)
	if err != nil {
		return model.DMConversation{}, err
	}
	var conversation model.DMConversation
	err = r.db.Where("participant_a_type = ? AND participant_a = ? AND participant_b_type = ? AND participant_b = ?", first.Type, first.ID, second.Type, second.ID).First(&conversation).Error
	return conversation, err
}

func (r *Repo) FindOrCreateConversation(first, second TargetRef) (model.DMConversation, error) {
	if conversation, err := r.FindConversation(first, second); err == nil {
		return conversation, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return model.DMConversation{}, err
	}
	first, second, err := NormalizeParties(first, second)
	if err != nil {
		return model.DMConversation{}, err
	}
	conversation := model.DMConversation{ParticipantAType: first.Type, ParticipantA: first.ID, ParticipantBType: second.Type, ParticipantB: second.ID}
	result := r.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&conversation)
	if result.Error != nil {
		return model.DMConversation{}, result.Error
	}
	if result.RowsAffected == 0 {
		return r.FindConversation(first, second)
	}
	return conversation, nil
}

func (r *Repo) GetConversationForActor(conversationID, actorUserID uuid.UUID) (ConversationAccess, error) {
	return r.getConversationForActor(conversationID, actorUserID, true)
}

func (r *Repo) GetConversationForActorReadOnly(conversationID, actorUserID uuid.UUID) (ConversationAccess, error) {
	return r.getConversationForActor(conversationID, actorUserID, false)
}

func (r *Repo) getConversationForActor(conversationID, actorUserID uuid.UUID, lock bool) (ConversationAccess, error) {
	var conversation model.DMConversation
	db := r.db
	if lock {
		db = db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	query := db.First(&conversation, "id = ?", conversationID)
	if query.Error != nil {
		if errors.Is(query.Error, gorm.ErrRecordNotFound) {
			return ConversationAccess{}, ErrConversationForbidden
		}
		return ConversationAccess{}, query.Error
	}
	access := ConversationAccess{Conversation: conversation}
	if conversation.ParticipantBType == model.DMPartyChannel {
		resolved, err := r.ResolveTarget(TargetRef{Type: model.DMPartyChannel, ID: conversation.ParticipantB})
		if err != nil {
			return ConversationAccess{}, err
		}
		access.ChannelOwnerID = resolved.OwnerUserID
	}
	if _, err := ResolveSender(actorUserID, conversation, access.ChannelOwnerID); err != nil {
		return ConversationAccess{}, err
	}
	return access, nil
}

func (r *Repo) CreateMessage(message *model.DMMessage) (model.DMMessage, bool, error) {
	result := r.db.Clauses(clause.OnConflict{DoNothing: true}).Create(message)
	if result.Error != nil {
		return model.DMMessage{}, false, result.Error
	}
	if result.RowsAffected > 0 {
		return *message, true, nil
	}
	existing, err := r.FindMessageByClientID(message.ActorUserID, message.ClientMessageID)
	if err != nil {
		return model.DMMessage{}, false, err
	}
	return existing, false, nil
}

func (r *Repo) RecipientPermission(recipient TargetRef) (string, error) {
	switch recipient.Type {
	case model.DMPartyUser:
		settings := model.UserSettings{UserID: recipient.ID}
		if err := r.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&settings).Error; err != nil {
			return "", err
		}
		if err := r.db.First(&settings, "user_id = ?", recipient.ID).Error; err != nil {
			return "", err
		}
		if settings.DMPermission == "" {
			return model.DMPermissionOneBeforeReply, nil
		}
		return settings.DMPermission, nil
	case model.DMPartyChannel:
		settings := model.DMChannelSettings{ChannelID: recipient.ID}
		if err := r.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&settings).Error; err != nil {
			return "", err
		}
		if err := r.db.First(&settings, "channel_id = ?", recipient.ID).Error; err != nil {
			return "", err
		}
		if settings.Permission == "" {
			return model.DMPermissionOneBeforeReply, nil
		}
		return settings.Permission, nil
	default:
		return "", ErrTargetNotFound
	}
}

func (r *Repo) IsFollowing(followerID, followingID uuid.UUID) (bool, error) {
	var count int64
	err := r.db.Model(&model.Follow{}).Where("follower_id = ? AND following_id = ?", followerID, followingID).Count(&count).Error
	return count > 0, err
}

func (r *Repo) IsBlocked(firstUserID, secondUserID uuid.UUID) (bool, error) {
	var count int64
	err := r.db.Model(&model.UserBlock{}).Where("(blocker_id = ? AND blocked_id = ?) OR (blocker_id = ? AND blocked_id = ?)", firstUserID, secondUserID, secondUserID, firstUserID).Count(&count).Error
	return count > 0, err
}

func (r *Repo) HasBlockedUser(blockerID, blockedID uuid.UUID) (bool, error) {
	var count int64
	err := r.db.Model(&model.UserBlock{}).Where("blocker_id = ? AND blocked_id = ?", blockerID, blockedID).Count(&count).Error
	return count > 0, err
}

func (r *Repo) CountMessagesFromSender(conversationID uuid.UUID, sender SenderIdentity) (int64, error) {
	var count int64
	err := r.db.Model(&model.DMMessage{}).Where("conversation_id = ? AND sender_type = ? AND sender_id = ?", conversationID, sender.SenderType, sender.SenderID).Count(&count).Error
	return count, err
}

func (r *Repo) CountActorMessagesSince(actorID uuid.UUID, since time.Time) (int64, error) {
	var count int64
	err := r.db.Model(&model.DMMessage{}).Where("actor_user_id = ? AND created_at >= ?", actorID, since).Count(&count).Error
	return count, err
}

func (r *Repo) CountActorInitiatedTargetsSince(actorID uuid.UUID, since time.Time) (int64, error) {
	var count int64
	err := r.db.Raw(`
		SELECT COUNT(*)
		FROM dm_conversations conversation
		WHERE EXISTS (
			SELECT 1 FROM dm_messages message
			WHERE message.conversation_id = conversation.id
				AND message.actor_user_id = ?
				AND message.created_at >= ?
				AND NOT EXISTS (
					SELECT 1 FROM dm_messages earlier
					WHERE earlier.conversation_id = message.conversation_id
						AND (earlier.created_at < message.created_at OR (earlier.created_at = message.created_at AND earlier.id < message.id))
				)
		)
	`, actorID, since).Scan(&count).Error
	return count, err
}

func (r *Repo) LockActor(actorID uuid.UUID) error {
	var user model.User
	return r.db.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, "uuid = ?", actorID).Error
}

func (r *Repo) BlockUser(blockerID, blockedID uuid.UUID) error {
	return r.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.UserBlock{BlockerID: blockerID, BlockedID: blockedID}).Error
}

func (r *Repo) UnblockUser(blockerID, blockedID uuid.UUID) error {
	return r.db.Where("blocker_id = ? AND blocked_id = ?", blockerID, blockedID).Delete(&model.UserBlock{}).Error
}

func (r *Repo) OtherUserForConversation(access ConversationAccess, actorID uuid.UUID) (uuid.UUID, error) {
	conversation := access.Conversation
	if conversation.ParticipantBType == model.DMPartyChannel {
		if actorID == conversation.ParticipantA {
			return access.ChannelOwnerID, nil
		}
		if actorID == access.ChannelOwnerID {
			return conversation.ParticipantA, nil
		}
		return uuid.Nil, ErrConversationForbidden
	}
	if actorID == conversation.ParticipantA {
		return conversation.ParticipantB, nil
	}
	if actorID == conversation.ParticipantB {
		return conversation.ParticipantA, nil
	}
	return uuid.Nil, ErrConversationForbidden
}

func (r *Repo) IsConversationBlockedForActor(conversation model.DMConversation, actorID uuid.UUID) (bool, error) {
	access := ConversationAccess{Conversation: conversation}
	if conversation.ParticipantBType == model.DMPartyChannel {
		resolved, err := r.ResolveTarget(TargetRef{Type: model.DMPartyChannel, ID: conversation.ParticipantB})
		if err != nil {
			return false, err
		}
		access.ChannelOwnerID = resolved.OwnerUserID
	}
	otherUserID, err := r.OtherUserForConversation(access, actorID)
	if err != nil {
		return false, err
	}
	return r.HasBlockedUser(actorID, otherUserID)
}

func (r *Repo) UnreadCountsForConversations(actorID uuid.UUID, conversations []model.DMConversation) (map[uuid.UUID]int64, error) {
	counts := make(map[uuid.UUID]int64, len(conversations))
	if len(conversations) == 0 {
		return counts, nil
	}

	ids := make([]uuid.UUID, 0, len(conversations))
	byID := make(map[uuid.UUID]model.DMConversation, len(conversations))
	for _, conversation := range conversations {
		ids = append(ids, conversation.ID)
		byID[conversation.ID] = conversation
	}

	type countRow struct {
		ConversationID uuid.UUID
		SenderType     string
		SenderID       uuid.UUID
		Count          int64
	}
	var rows []countRow
	if err := r.db.Model(&model.DMMessage{}).
		Select("conversation_id, sender_type, sender_id, COUNT(*) AS count").
		Where("conversation_id IN ? AND read_at IS NULL", ids).
		Group("conversation_id, sender_type, sender_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}

	for _, row := range rows {
		conversation := byID[row.ConversationID]
		unread := row.SenderType == model.DMPartyUser && row.SenderID != actorID
		if conversation.ParticipantBType == model.DMPartyChannel {
			unread = (conversation.ParticipantA == actorID && row.SenderType == model.DMPartyChannel) ||
				(conversation.ParticipantA != actorID && row.SenderType == model.DMPartyUser)
		}
		if unread {
			counts[row.ConversationID] += row.Count
		}
	}
	return counts, nil
}

func (r *Repo) BlockedStatesForConversations(actorID uuid.UUID, conversations []model.DMConversation) (map[uuid.UUID]bool, error) {
	states := make(map[uuid.UUID]bool, len(conversations))
	if len(conversations) == 0 {
		return states, nil
	}

	channelIDs := make([]uuid.UUID, 0)
	for _, conversation := range conversations {
		if conversation.ParticipantBType == model.DMPartyChannel {
			channelIDs = append(channelIDs, conversation.ParticipantB)
		}
	}
	channelOwners := make(map[uuid.UUID]uuid.UUID, len(channelIDs))
	if len(channelIDs) > 0 {
		var channels []model.Channel
		if err := r.db.Select("id", "user_id").Where("id IN ?", channelIDs).Find(&channels).Error; err != nil {
			return nil, err
		}
		for _, channel := range channels {
			if channel.UserID != nil {
				channelOwners[channel.ID] = *channel.UserID
			}
		}
	}

	otherByConversation := make(map[uuid.UUID]uuid.UUID, len(conversations))
	otherIDs := make([]uuid.UUID, 0, len(conversations))
	for _, conversation := range conversations {
		access := ConversationAccess{Conversation: conversation}
		if conversation.ParticipantBType == model.DMPartyChannel {
			ownerID, ok := channelOwners[conversation.ParticipantB]
			if !ok {
				return nil, ErrTargetNotFound
			}
			access.ChannelOwnerID = ownerID
		}
		otherID, err := r.OtherUserForConversation(access, actorID)
		if err != nil {
			return nil, err
		}
		otherByConversation[conversation.ID] = otherID
		otherIDs = append(otherIDs, otherID)
	}

	var blocks []model.UserBlock
	if err := r.db.Select("blocked_id").Where("blocker_id = ? AND blocked_id IN ?", actorID, otherIDs).Find(&blocks).Error; err != nil {
		return nil, err
	}
	blockedUsers := make(map[uuid.UUID]struct{}, len(blocks))
	for _, block := range blocks {
		blockedUsers[block.BlockedID] = struct{}{}
	}
	for conversationID, otherID := range otherByConversation {
		_, states[conversationID] = blockedUsers[otherID]
	}
	return states, nil
}

func (r *Repo) FindMessageByClientID(actorUserID, clientMessageID uuid.UUID) (model.DMMessage, error) {
	var message model.DMMessage
	err := r.db.Where("actor_user_id = ? AND client_message_id = ?", actorUserID, clientMessageID).First(&message).Error
	return message, err
}

func (r *Repo) FindMessage(messageID uuid.UUID) (model.DMMessage, error) {
	var message model.DMMessage
	if err := r.db.First(&message, "id = ?", messageID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return model.DMMessage{}, ErrMessageNotFound
		}
		return model.DMMessage{}, err
	}
	return message, nil
}

func (r *Repo) FindImage(imageID uuid.UUID) (model.DMImage, error) {
	var image model.DMImage
	if err := r.db.First(&image, "id = ?", imageID).Error; err != nil {
		return model.DMImage{}, err
	}
	return image, nil
}

func (r *Repo) FindReportByMessageReporter(messageID, reporterID uuid.UUID) (model.DMMessageReport, error) {
	var report model.DMMessageReport
	if err := r.db.Where("message_id = ? AND reporter_user_id = ?", messageID, reporterID).First(&report).Error; err != nil {
		return model.DMMessageReport{}, err
	}
	return report, nil
}

func (r *Repo) CreateReport(report *model.DMMessageReport) (bool, error) {
	result := r.db.Clauses(clause.OnConflict{DoNothing: true}).Create(report)
	return result.RowsAffected > 0, result.Error
}

func (r *Repo) ListPendingReports(cursor *Cursor, limit int) ([]model.DMMessageReport, error) {
	db := r.db.Where("status = ?", model.DMReportPending)
	if cursor != nil {
		db = db.Where("created_at < ? OR (created_at = ? AND id < ?)", cursor.At, cursor.At, cursor.ID)
	}
	var reports []model.DMMessageReport
	if err := db.Order("created_at DESC, id DESC").Limit(limit + 1).Find(&reports).Error; err != nil {
		return nil, err
	}
	return reports, nil
}

func (r *Repo) LockPendingReport(reportID uuid.UUID) (model.DMMessageReport, error) {
	var report model.DMMessageReport
	if err := r.db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND status = ?", reportID, model.DMReportPending).First(&report).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return model.DMMessageReport{}, ErrPermissionDenied
		}
		return model.DMMessageReport{}, err
	}
	return report, nil
}

func (r *Repo) ReviewReport(reportID, reviewerID uuid.UUID, status string, reviewedAt time.Time) error {
	return r.db.Model(&model.DMMessageReport{}).Where("id = ? AND status = ?", reportID, model.DMReportPending).Updates(map[string]any{
		"status":              status,
		"reviewed_by_user_id": reviewerID,
		"reviewed_at":         reviewedAt,
	}).Error
}

func (r *Repo) LockUsableImage(actorUserID, imageID uuid.UUID) (model.DMImage, error) {
	var image model.DMImage
	err := r.db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND uploaded_by_user_id = ?", imageID, actorUserID).First(&image).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return model.DMImage{}, ErrImageInvalid
		}
		return model.DMImage{}, err
	}
	var used int64
	if err := r.db.Model(&model.DMMessage{}).Where("image_id = ?", imageID).Count(&used).Error; err != nil {
		return model.DMImage{}, err
	}
	if used != 0 {
		return model.DMImage{}, ErrImageInvalid
	}
	return image, nil
}

func (r *Repo) FindReadableImage(actorUserID, imageID uuid.UUID) (model.DMImage, error) {
	var image model.DMImage
	if err := r.db.First(&image, "id = ?", imageID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return model.DMImage{}, ErrImageInvalid
		}
		return model.DMImage{}, err
	}
	if image.UploadedByUserID == actorUserID {
		return image, nil
	}
	var message model.DMMessage
	if err := r.db.Where("image_id = ?", imageID).First(&message).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return model.DMImage{}, ErrConversationForbidden
		}
		return model.DMImage{}, err
	}
	if _, err := r.GetConversationForActor(message.ConversationID, actorUserID); err != nil {
		return model.DMImage{}, err
	}
	return image, nil
}

func (r *Repo) UpdateConversationPreview(conversationID uuid.UUID, preview string) error {
	return r.db.Model(&model.DMConversation{}).Where("id = ?", conversationID).Updates(map[string]any{"last_message_at": gorm.Expr("CURRENT_TIMESTAMP"), "last_message_preview": preview}).Error
}

func (r *Repo) ListOwnedChannels(userID uuid.UUID) ([]model.Channel, error) {
	var channels []model.Channel
	err := r.db.Where("user_id = ?", userID).Order("name ASC, id ASC").Find(&channels).Error
	return channels, err
}

// LoadParties resolves the display data for a set of DM parties in batches.
// Keeping this lookup batched avoids one query per conversation in the inbox.
func (r *Repo) LoadParties(refs ...TargetRef) (map[TargetRef]PartyDTO, error) {
	parties := make(map[TargetRef]PartyDTO, len(refs))
	userIDs := make([]uuid.UUID, 0, len(refs))
	channelIDs := make([]uuid.UUID, 0, len(refs))
	seenUsers := make(map[uuid.UUID]struct{}, len(refs))
	seenChannels := make(map[uuid.UUID]struct{}, len(refs))
	for _, ref := range refs {
		switch ref.Type {
		case model.DMPartyUser:
			if ref.ID != uuid.Nil {
				if _, seen := seenUsers[ref.ID]; !seen {
					seenUsers[ref.ID] = struct{}{}
					userIDs = append(userIDs, ref.ID)
				}
			}
		case model.DMPartyChannel:
			if ref.ID != uuid.Nil {
				if _, seen := seenChannels[ref.ID]; !seen {
					seenChannels[ref.ID] = struct{}{}
					channelIDs = append(channelIDs, ref.ID)
				}
			}
		}
	}
	if len(userIDs) > 0 {
		var users []model.User
		if err := r.db.Select("uuid", "username", "display_name", "avatar_url").Where("uuid IN ?", userIDs).Find(&users).Error; err != nil {
			return nil, err
		}
		for _, user := range users {
			ref := TargetRef{Type: model.DMPartyUser, ID: user.UUID}
			parties[ref] = PartyDTO{Type: ref.Type, ID: ref.ID, Name: model.DisplayNameOrUsername(user.DisplayName, user.Username), AvatarURL: user.AvatarURL}
		}
	}
	if len(channelIDs) > 0 {
		var channels []model.Channel
		if err := r.db.Select("id", "name", "cover_url").Where("id IN ?", channelIDs).Find(&channels).Error; err != nil {
			return nil, err
		}
		for _, channel := range channels {
			ref := TargetRef{Type: model.DMPartyChannel, ID: channel.ID}
			parties[ref] = PartyDTO{Type: ref.Type, ID: ref.ID, Name: channel.Name, AvatarURL: channel.CoverURL}
		}
	}
	return parties, nil
}

func (r *Repo) AuthorizeMailbox(actorID uuid.UUID, mailbox TargetRef) error {
	switch mailbox.Type {
	case model.DMPartyUser:
		if mailbox.ID != actorID {
			return ErrConversationForbidden
		}
		return nil
	case model.DMPartyChannel:
		var channel model.Channel
		if err := r.db.Where("id = ? AND user_id = ?", mailbox.ID, actorID).First(&channel).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrConversationForbidden
			}
			return err
		}
		return nil
	default:
		return ErrConversationForbidden
	}
}

func (r *Repo) ListMailboxConversations(actorID uuid.UUID, mailbox TargetRef, cursor *Cursor, limit int) ([]model.DMConversation, error) {
	db := r.db.Model(&model.DMConversation{})
	if mailbox.Type == model.DMPartyUser {
		db = db.Where("(participant_b_type = ? AND (participant_a = ? OR participant_b = ?)) OR (participant_b_type = ? AND participant_a = ?)", model.DMPartyUser, actorID, actorID, model.DMPartyChannel, actorID)
	} else {
		db = db.Where("participant_b_type = ? AND participant_b = ?", model.DMPartyChannel, mailbox.ID)
	}
	if cursor != nil {
		if cursor.Null {
			db = db.Where("last_message_at IS NULL AND id < ?", cursor.ID)
		} else {
			db = db.Where("last_message_at IS NULL OR (last_message_at < ?) OR (last_message_at = ? AND id < ?)", cursor.At, cursor.At, cursor.ID)
		}
	}
	var conversations []model.DMConversation
	err := db.Order("last_message_at DESC NULLS LAST, id DESC").Limit(limit + 1).Find(&conversations).Error
	return conversations, err
}

func (r *Repo) ListMessages(conversationID uuid.UUID, before *Cursor, limit int) ([]model.DMMessage, error) {
	db := r.db.Where("conversation_id = ?", conversationID)
	if before != nil {
		db = db.Where("(created_at < ?) OR (created_at = ? AND id < ?)", before.At, before.At, before.ID)
	}
	var messages []model.DMMessage
	err := db.Order("created_at DESC, id DESC").Limit(limit + 1).Find(&messages).Error
	return messages, err
}

func (r *Repo) CountUnreadForConversation(actorID uuid.UUID, conversation model.DMConversation) (int64, error) {
	db := r.db.Model(&model.DMMessage{}).Where("conversation_id = ? AND read_at IS NULL", conversation.ID)
	if conversation.ParticipantBType == model.DMPartyChannel {
		if conversation.ParticipantA == actorID {
			db = db.Where("sender_type = ?", model.DMPartyChannel)
		} else {
			db = db.Where("sender_type = ?", model.DMPartyUser)
		}
	} else {
		db = db.Where("sender_type = ? AND sender_id != ?", model.DMPartyUser, actorID)
	}
	var count int64
	return count, db.Count(&count).Error
}

func (r *Repo) CountUnreadForMailbox(actorID uuid.UUID, mailbox TargetRef) (int64, error) {
	var total int64
	if mailbox.Type == model.DMPartyUser {
		err := r.db.Model(&model.DMMessage{}).
			Joins("JOIN dm_conversations ON dm_conversations.id = dm_messages.conversation_id").
			Where("dm_messages.deleted_at IS NULL AND dm_conversations.deleted_at IS NULL AND dm_messages.read_at IS NULL").
			Where(`(
				(dm_conversations.participant_b_type = ? AND (dm_conversations.participant_a = ? OR dm_conversations.participant_b = ?) AND dm_messages.sender_type = ? AND dm_messages.sender_id != ?)
				OR
				(dm_conversations.participant_b_type = ? AND dm_conversations.participant_a = ? AND dm_messages.sender_type = ?)
			)`,
				model.DMPartyUser, actorID, actorID, model.DMPartyUser, actorID,
				model.DMPartyChannel, actorID, model.DMPartyChannel,
			).
			Count(&total).Error
		return total, err
	}
	if mailbox.Type != model.DMPartyChannel || mailbox.ID == uuid.Nil {
		return 0, nil
	}
	err := r.db.Model(&model.DMMessage{}).
		Joins("JOIN dm_conversations ON dm_conversations.id = dm_messages.conversation_id").
		Where("dm_messages.deleted_at IS NULL AND dm_conversations.deleted_at IS NULL AND dm_messages.read_at IS NULL").
		Where("dm_conversations.participant_b_type = ? AND dm_conversations.participant_b = ?", model.DMPartyChannel, mailbox.ID).
		Where("((dm_conversations.participant_a = ? AND dm_messages.sender_type = ?) OR (dm_conversations.participant_a != ? AND dm_messages.sender_type = ?))",
			actorID, model.DMPartyChannel, actorID, model.DMPartyUser,
		).
		Count(&total).Error
	return total, err
}

func (r *Repo) CountUnreadDM(actorID uuid.UUID) (int64, error) {
	total, err := r.CountUnreadForMailbox(actorID, TargetRef{Type: model.DMPartyUser, ID: actorID})
	if err != nil {
		return 0, err
	}
	mailboxes, err := r.ListOwnedChannels(actorID)
	if err != nil {
		return 0, err
	}
	if len(mailboxes) == 0 {
		return total, nil
	}
	channelIDs := make([]uuid.UUID, 0, len(mailboxes))
	for _, mailbox := range mailboxes {
		channelIDs = append(channelIDs, mailbox.ID)
	}
	var channelTotal int64
	if err := r.db.Model(&model.DMMessage{}).
		Joins("JOIN dm_conversations ON dm_conversations.id = dm_messages.conversation_id").
		Where("dm_messages.deleted_at IS NULL AND dm_conversations.deleted_at IS NULL AND dm_messages.read_at IS NULL").
		Where("dm_conversations.participant_b_type = ? AND dm_conversations.participant_b IN ?", model.DMPartyChannel, channelIDs).
		Where("((dm_conversations.participant_a = ? AND dm_messages.sender_type = ?) OR (dm_conversations.participant_a != ? AND dm_messages.sender_type = ?))",
			actorID, model.DMPartyChannel, actorID, model.DMPartyUser,
		).
		Count(&channelTotal).Error; err != nil {
		return 0, err
	}
	return total + channelTotal, nil
}

func (r *Repo) MarkConversationRead(actorID uuid.UUID, conversation model.DMConversation, readAt time.Time) error {
	db := r.db.Model(&model.DMMessage{}).Where("conversation_id = ? AND read_at IS NULL", conversation.ID)
	if conversation.ParticipantBType == model.DMPartyChannel {
		if conversation.ParticipantA == actorID {
			db = db.Where("sender_type = ?", model.DMPartyChannel)
		} else {
			db = db.Where("sender_type = ?", model.DMPartyUser)
		}
	} else {
		db = db.Where("sender_type = ? AND sender_id != ?", model.DMPartyUser, actorID)
	}
	return db.Update("read_at", readAt).Error
}
