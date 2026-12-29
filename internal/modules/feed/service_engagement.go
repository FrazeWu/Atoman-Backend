package feed

import (
	"errors"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Service) MarkRead(user authctx.CurrentUser, ids []uuid.UUID) error {
	if user.ID == uuid.Nil {
		return apperr.Unauthorized("Login required")
	}
	return s.repo.MarkRead(user.ID, dedupeUUIDs(ids))
}

func (s *Service) MarkShortNotesRead(user authctx.CurrentUser, ids []uuid.UUID) error {
	if user.ID == uuid.Nil || len(ids) == 0 || !model.HasTableCached(s.db, &model.ShortNoteRead{}) {
		return nil
	}
	now := time.Now().UTC()
	uniqueIDs := dedupeUUIDs(ids)
	rows := make([]model.ShortNoteRead, 0, len(uniqueIDs))
	for _, id := range uniqueIDs {
		rows = append(rows, model.ShortNoteRead{UserID: user.ID, ShortNoteID: id, ReadAt: now})
	}
	if len(rows) == 0 {
		return nil
	}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "short_note_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"read_at"}),
	}).CreateInBatches(&rows, 200).Error
}

func (s *Service) MarkShortNotesUnread(user authctx.CurrentUser, ids []uuid.UUID) error {
	if user.ID == uuid.Nil || len(ids) == 0 || !model.HasTableCached(s.db, &model.ShortNoteRead{}) {
		return nil
	}
	return s.db.Where("user_id = ? AND short_note_id IN ?", user.ID, dedupeUUIDs(ids)).Delete(&model.ShortNoteRead{}).Error
}

func (s *Service) MarkUnread(user authctx.CurrentUser, ids []uuid.UUID) error {
	if user.ID == uuid.Nil {
		return apperr.Unauthorized("Login required")
	}
	return s.repo.DeleteReads(user.ID, dedupeUUIDs(ids))
}

func (s *Service) MarkSubscriptionRead(user authctx.CurrentUser, subscriptionID uuid.UUID) error {
	ids, err := s.subscriptionFeedItemIDs(user, subscriptionID)
	if err != nil {
		return err
	}
	if err := s.repo.MarkRead(user.ID, ids); err != nil {
		return err
	}
	shortNoteIDs, err := s.subscriptionShortNoteIDs(user.ID, subscriptionID)
	if err != nil {
		return err
	}
	if err := s.MarkShortNotesRead(user, shortNoteIDs); err != nil {
		return err
	}
	return s.markSubscribedInternalContentRead(user, &subscriptionID)
}

func (s *Service) MarkSubscriptionUnread(user authctx.CurrentUser, subscriptionID uuid.UUID) error {
	ids, err := s.subscriptionFeedItemIDs(user, subscriptionID)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteReads(user.ID, ids); err != nil {
		return err
	}
	shortNoteIDs, err := s.subscriptionShortNoteIDs(user.ID, subscriptionID)
	if err != nil {
		return err
	}
	return s.MarkShortNotesUnread(user, shortNoteIDs)
}

func (s *Service) subscriptionFeedItemIDs(user authctx.CurrentUser, subscriptionID uuid.UUID) ([]uuid.UUID, error) {
	if user.ID == uuid.Nil {
		return nil, apperr.Unauthorized("Login required")
	}
	if subscriptionID == uuid.Nil {
		return nil, apperr.BadRequest("validation.invalid_request", "subscription id is required")
	}

	var subscription model.Subscription
	if err := s.db.Where("id = ? AND user_id = ?", subscriptionID, user.ID).First(&subscription).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperr.NotFound("feed.subscription_not_found", "Subscription not found")
		}
		return nil, err
	}

	var ids []uuid.UUID
	if err := s.db.Model(&model.FeedItem{}).
		Where("feed_source_id = ?", subscription.FeedSourceID).
		Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

func (s *Service) MarkAllRead(user authctx.CurrentUser) error {
	if user.ID == uuid.Nil {
		return apperr.Unauthorized("Login required")
	}
	ids, err := s.repo.ListSubscribedExternalFeedItemIDs(user.ID)
	if err != nil {
		return err
	}
	if err := s.repo.MarkRead(user.ID, ids); err != nil {
		return err
	}
	if !model.HasTableCached(s.db, &model.ShortNoteRead{}) {
		return s.markSubscribedInternalContentRead(user, nil)
	}
	authorIDs, err := s.subscribedShortNoteAuthorIDs(user.ID)
	if err != nil {
		return err
	}
	notes, err := s.repo.ListPublishedShortNotesByUserIDs(authorIDs)
	if err != nil {
		return err
	}
	noteIDs := make([]uuid.UUID, 0, len(notes))
	for _, note := range notes {
		noteIDs = append(noteIDs, note.ID)
	}
	if err := s.MarkShortNotesRead(user, noteIDs); err != nil {
		return err
	}
	return s.markSubscribedInternalContentRead(user, nil)
}

func (s *Service) markSubscribedInternalContentRead(user authctx.CurrentUser, subscriptionID *uuid.UUID) error {
	if user.ID == uuid.Nil || !model.HasTableCached(s.db, &model.ContentLifecycleEvent{}) {
		return nil
	}

	var subscriptions []model.Subscription
	query := s.db.Preload("FeedSource").Where("user_id = ?", user.ID)
	if subscriptionID != nil {
		query = query.Where("id = ?", *subscriptionID)
	}
	if err := query.Find(&subscriptions).Error; err != nil {
		return err
	}
	userIDs := make([]uuid.UUID, 0)
	channelIDs := make([]uuid.UUID, 0)
	collectionIDs := make([]uuid.UUID, 0)
	for _, subscription := range subscriptions {
		source := subscription.FeedSource
		if source == nil || source.SourceID == nil {
			continue
		}
		switch source.SourceType {
		case "internal_user":
			userIDs = append(userIDs, *source.SourceID)
		case "internal_channel":
			channelIDs = append(channelIDs, *source.SourceID)
		case "internal_collection":
			collectionIDs = append(collectionIDs, *source.SourceID)
		}
	}
	userIDs = dedupeUUIDs(userIDs)
	channelIDs = dedupeUUIDs(channelIDs)
	collectionIDs = dedupeUUIDs(collectionIDs)

	type readTarget struct {
		module    string
		contentID uuid.UUID
		channelID uuid.UUID
	}
	targets := make(map[string]readTarget)
	addTarget := func(module string, contentID uuid.UUID, channelID *uuid.UUID) {
		if contentID == uuid.Nil || channelID == nil || *channelID == uuid.Nil {
			return
		}
		key := module + ":" + contentID.String()
		targets[key] = readTarget{module: module, contentID: contentID, channelID: *channelID}
	}

	for _, contentType := range []string{"blog", "podcast"} {
		userPosts, err := s.repo.ListPublishedPostsByUserIDs(userIDs, contentType)
		if err != nil {
			return err
		}
		channelPosts, err := s.repo.ListPublishedPostsByChannelIDs(channelIDs, contentType)
		if err != nil {
			return err
		}
		collectionPosts, err := s.repo.ListPublishedPostsByCollectionIDs(collectionIDs, contentType)
		if err != nil {
			return err
		}
		posts := dedupePosts(append(append(userPosts, channelPosts...), collectionPosts...))
		if contentType == "blog" {
			for _, post := range posts {
				addTarget("blog", post.ID, post.ChannelID)
			}
			continue
		}
		postIDs := make([]uuid.UUID, 0, len(posts))
		for _, post := range posts {
			postIDs = append(postIDs, post.ID)
		}
		episodes, err := s.repo.ListPodcastEpisodesByPostIDs(postIDs)
		if err != nil {
			return err
		}
		for _, episode := range episodes {
			channelID := episode.ChannelID
			addTarget("podcast", episode.ID, &channelID)
		}
	}

	videos, err := s.repo.ListPublishedVideosByScope(userIDs, channelIDs, collectionIDs, "video")
	if err != nil {
		return err
	}
	for _, video := range dedupeVideos(videos) {
		addTarget("video", video.ID, video.ChannelID)
	}
	if len(targets) == 0 {
		return nil
	}

	userID := user.ID
	events := make([]model.ContentLifecycleEvent, 0, len(targets))
	for _, target := range targets {
		clientEventID := "subscription-inbox-read-" + uuid.NewSHA1(uuid.Nil, []byte(userID.String()+":"+target.module+":"+target.contentID.String())).String()
		events = append(events, model.ContentLifecycleEvent{
			UserID:        &userID,
			ChannelID:     target.channelID,
			ContentType:   target.module,
			ContentID:     target.contentID,
			Event:         "open",
			Source:        "subscription_inbox",
			ClientEventID: clientEventID,
		})
	}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "client_event_id"}},
		DoNothing: true,
	}).Create(&events).Error
}

func (s *Service) MarkAllUnread(user authctx.CurrentUser) error {
	if user.ID == uuid.Nil {
		return apperr.Unauthorized("Login required")
	}
	items, err := s.repo.ListSubscribedExternalFeedItems(user.ID)
	if err != nil {
		return err
	}
	ids := make([]uuid.UUID, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	if err := s.repo.DeleteReads(user.ID, ids); err != nil {
		return err
	}
	if !model.HasTableCached(s.db, &model.ShortNoteRead{}) {
		return nil
	}
	authorIDs, err := s.subscribedShortNoteAuthorIDs(user.ID)
	if err != nil {
		return err
	}
	notes, err := s.repo.ListPublishedShortNotesByUserIDs(authorIDs)
	if err != nil {
		return err
	}
	noteIDs := make([]uuid.UUID, 0, len(notes))
	for _, note := range notes {
		noteIDs = append(noteIDs, note.ID)
	}
	return s.MarkShortNotesUnread(user, noteIDs)
}

func (s *Service) ToggleStar(user authctx.CurrentUser, feedItemID uuid.UUID) (bool, error) {
	if user.ID == uuid.Nil {
		return false, apperr.Unauthorized("Login required")
	}
	if feedItemID == uuid.Nil {
		return false, apperr.BadRequest("validation.invalid_request", "feed_item_id is required")
	}
	if err := s.ensureFeedItemExists(feedItemID); err != nil {
		return false, err
	}
	if blocked, err := privateItemBlocked(s.db, feedItemID, user.ID); err != nil {
		return false, err
	} else if blocked {
		return false, apperr.NotFound("feed.feed_item_not_found", "Feed item not found")
	}
	_, err := s.repo.FindStar(user.ID, feedItemID)
	if err == nil {
		return false, s.repo.DeleteStar(user.ID, feedItemID)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	star := model.FeedItemStar{UserID: user.ID, FeedItemID: feedItemID, StarredAt: time.Now()}
	if err := s.repo.CreateStar(&star); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Service) ToggleReadingList(user authctx.CurrentUser, targetType string, targetID uuid.UUID) (bool, error) {
	if user.ID == uuid.Nil {
		return false, apperr.Unauthorized("Login required")
	}
	if targetID == uuid.Nil {
		return false, apperr.BadRequest("validation.invalid_request", "target_id is required")
	}
	if err := s.ensureReadingListTarget(user, targetType, targetID); err != nil {
		return false, err
	}
	_, err := s.repo.FindReadingListItem(user.ID, targetType, targetID)
	if err == nil {
		return false, s.repo.DeleteReadingListItem(user.ID, targetType, targetID)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	item := model.ReadingListItem{UserID: user.ID, TargetType: targetType, TargetID: targetID, CreatedAt: time.Now()}
	if err := s.repo.CreateReadingListItem(&item); err != nil {
		return false, err
	}
	return true, nil
}

// AddToReadingList 把目标加入稍后阅读；已在列表里时保持不变，重复调用不会移除。
func (s *Service) AddToReadingList(user authctx.CurrentUser, targetType string, targetID uuid.UUID) error {
	if user.ID == uuid.Nil {
		return apperr.Unauthorized("Login required")
	}
	if err := s.ensureReadingListTarget(user, targetType, targetID); err != nil {
		return err
	}
	item := model.ReadingListItem{UserID: user.ID, TargetType: targetType, TargetID: targetID, CreatedAt: time.Now()}
	return s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&item).Error
}

func (s *Service) ensureReadingListTarget(user authctx.CurrentUser, targetType string, targetID uuid.UUID) error {
	switch targetType {
	case "feed_item":
		if err := s.ensureFeedItemExists(targetID); err != nil {
			return err
		}
		if blocked, err := privateItemBlocked(s.db, targetID, user.ID); err != nil {
			return err
		} else if blocked {
			return apperr.NotFound("feed.feed_item_not_found", "Feed item not found")
		}
		return nil
	case "post":
		var entry model.ContentEntry
		if err := s.db.Where("id = ? AND kind = ?", targetID, "blog").First(&entry).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperr.NotFound("blog.post_not_found", "Post not found")
			}
			return err
		}
		if entry.AuthorID == nil {
			return apperr.NotFound("blog.post_not_found", "Post not found")
		}
		if entry.Status != "published" || (entry.Visibility != "public" && entry.Visibility != "" && *entry.AuthorID != user.ID) {
			return apperr.Forbidden("blog.post_forbidden", "You don't have permission to save this post")
		}
		return nil
	default:
		return apperr.BadRequest("validation.invalid_request", "target_type must be feed_item or post")
	}
}

func (s *Service) ListReadingList(user authctx.CurrentUser, query FeedQuery) ([]model.ReadingListItem, int64, error) {
	if user.ID == uuid.Nil {
		return nil, 0, apperr.Unauthorized("Login required")
	}
	page := normalizedPage(query.Page)
	limit := normalizedPageSize(query.PageSize)
	items, err := s.repo.ListReadingListItems(user.ID, limit, (page-1)*limit)
	if err != nil {
		return nil, 0, err
	}
	total, err := s.repo.CountReadingListItems(user.ID)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (s *Service) RemoveReadingListItem(user authctx.CurrentUser, targetType string, targetID uuid.UUID) error {
	if user.ID == uuid.Nil {
		return apperr.Unauthorized("Login required")
	}
	if targetID == uuid.Nil || (targetType != "feed_item" && targetType != "post") {
		return apperr.BadRequest("validation.invalid_request", "valid target_type and target_id are required")
	}
	return s.repo.DeleteReadingListItem(user.ID, targetType, targetID)
}

func (s *Service) RecordContentFeedback(user authctx.CurrentUser, feedItemID uuid.UUID, kind, variant string) (bool, error) {
	if user.ID == uuid.Nil {
		return false, apperr.Unauthorized("Login required")
	}
	allowedKinds := map[string]bool{"missing": true, "layout": true, "image": true, "noise": true}
	if !allowedKinds[kind] {
		return false, apperr.BadRequest("validation.invalid_request", "kind must be missing, layout, image or noise")
	}

	var item model.FeedItem
	if err := s.db.Select("id", "reader_source", "reader_version").First(&item, "id = ?", feedItemID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, apperr.NotFound("feed.feed_item_not_found", "Feed item not found")
		}
		return false, err
	}
	if blocked, err := privateItemBlocked(s.db, feedItemID, user.ID); err != nil {
		return false, err
	} else if blocked {
		return false, apperr.NotFound("feed.feed_item_not_found", "Feed item not found")
	}
	readerSource := FeedReaderVariant(variant)
	if readerSource == "" {
		readerSource = feedReaderVariantFromSource(item.ReaderSource)
	}
	if readerSource != FeedReaderVariantRSS && readerSource != FeedReaderVariantFullText && readerSource != FeedReaderVariantSummary {
		return false, apperr.BadRequest("validation.invalid_request", "variant must be rss, full_text or summary")
	}
	feedback := model.FeedContentFeedback{
		FeedItemID:    feedItemID,
		UserID:        user.ID,
		Kind:          kind,
		ReaderSource:  string(readerSource),
		ReaderVersion: item.ReaderVersion,
	}
	result := s.db.Where("user_id = ? AND feed_item_id = ? AND kind = ?", user.ID, feedItemID, kind).FirstOrCreate(&feedback)
	return result.RowsAffected > 0, result.Error
}

func (s *Service) RecordSourceReadEvent(sourceType string, sourceID string, eventType string) error {
	if sourceType == "" || sourceID == "" || eventType == "" {
		return apperr.BadRequest("validation.invalid_request", "source_type, source_id and event_type are required")
	}
	event := &model.SourceReadEvent{
		SourceType: sourceType,
		SourceID:   sourceID,
		EventType:  eventType,
	}
	return s.repo.CreateSourceReadEvent(event)
}

func (s *Service) readMap(userID uuid.UUID, items []model.FeedItem) (map[uuid.UUID]bool, error) {
	if len(items) > 1024 {
		// A giant IN clause can exhaust PostgreSQL bind-parameter limits.
		// Read the viewer's compact ID set once and intersect it with the scan.
		allReads, err := s.repo.ListReadFeedItemIDs(userID)
		if err != nil {
			return nil, err
		}
		readIDs := make(map[uuid.UUID]bool, len(allReads))
		for _, id := range allReads {
			readIDs[id] = true
		}
		result := make(map[uuid.UUID]bool)
		for _, item := range items {
			if readIDs[item.ID] {
				result[item.ID] = true
			}
		}
		return result, nil
	}
	ids := make([]uuid.UUID, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	reads, err := s.repo.ListReadItems(userID, ids)
	if err != nil {
		return nil, err
	}
	result := make(map[uuid.UUID]bool, len(reads))
	for _, read := range reads {
		result[read.FeedItemID] = true
	}
	return result, nil
}

func (s *Service) ensureFeedItemExists(feedItemID uuid.UUID) error {
	exists, err := s.repo.FeedItemExists(feedItemID)
	if err != nil {
		return err
	}
	if !exists {
		return apperr.NotFound("feed.feed_item_not_found", "Feed item not found")
	}
	return nil
}
