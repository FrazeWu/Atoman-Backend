package lifecycle

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"atoman/internal/model"
	contentmodule "atoman/internal/modules/content"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/indexnow"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Service struct{ db *gorm.DB }

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

const publicationProcessingTimeout = 5 * time.Minute

const (
	blogScheduleLeaseDuration = 2 * time.Minute
	blogScheduleFailureAfter  = 24 * time.Hour
)

type EventInput struct {
	Module        string    `json:"module"`
	ContentID     uuid.UUID `json:"content_id"`
	Event         string    `json:"event"`
	Source        string    `json:"source"`
	SessionID     string    `json:"session_id"`
	ClientEventID string    `json:"client_event_id"`
	PositionSec   int       `json:"position_sec"`
	DurationSec   int       `json:"duration_sec"`
	Progress      float64   `json:"progress"`
}

type ProgressInput struct {
	Module      string    `json:"module"`
	ContentID   uuid.UUID `json:"content_id"`
	PositionSec int       `json:"position_sec"`
	DurationSec int       `json:"duration_sec"`
	Progress    float64   `json:"progress"`
	Completed   bool      `json:"completed"`
	Source      string    `json:"source"`
}

type ContinueItem struct {
	ContentID   uuid.UUID `json:"content_id"`
	Module      string    `json:"module"`
	Title       string    `json:"title"`
	Path        string    `json:"path"`
	CoverURL    string    `json:"cover_url"`
	PositionSec int       `json:"position_sec"`
	DurationSec int       `json:"duration_sec"`
	Progress    float64   `json:"progress"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type NotificationPreferenceInput struct {
	SourceType string    `json:"source_type"`
	SourceID   uuid.UUID `json:"source_id"`
	Mode       string    `json:"mode"`
}

type ScheduleInput struct {
	Module    string    `json:"module"`
	ContentID uuid.UUID `json:"content_id"`
	PublishAt time.Time `json:"publish_at"`
	Timezone  string    `json:"timezone"`
}

type ScheduleResult struct {
	Module    string    `json:"module"`
	ContentID uuid.UUID `json:"content_id"`
	Status    string    `json:"status"`
	PublishAt time.Time `json:"publish_at"`
}

type BlogScheduleStatus struct {
	ContentID   uuid.UUID  `json:"content_id"`
	Status      string     `json:"status"`
	PublishAt   time.Time  `json:"publish_at"`
	Timezone    string     `json:"timezone"`
	Attempts    int        `json:"attempts"`
	NextRunAt   time.Time  `json:"next_run_at"`
	LastError   string     `json:"last_error,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	CancelledAt *time.Time `json:"cancelled_at,omitempty"`
}

type contentSummary struct {
	Module, Title, Path, CoverURL, Status, Visibility string
	ContentID, ChannelID, OwnerID                     uuid.UUID
	CollectionIDs                                     []uuid.UUID
	DurationSec                                       int
}

var allowedEvents = map[string]bool{
	"impression": true, "open": true, "engaged": true, "complete": true,
	"like": true, "comment": true, "bookmark": true, "share": true, "follow": true,
}

func (s *Service) RecordEvent(user authctx.CurrentUser, input EventInput) error {
	input.Module = normalizeModule(input.Module)
	input.Event = strings.TrimSpace(strings.ToLower(input.Event))
	if !allowedEvents[input.Event] {
		return apperr.BadRequest("lifecycle.invalid_event", "event is not supported")
	}
	content, err := s.resolveContent(input.Module, input.ContentID)
	if err != nil {
		return err
	}
	if content.Status != "published" {
		return apperr.NotFound("lifecycle.content_not_found", "Content not found")
	}
	allowed, err := s.canRecordContentEvent(user, content)
	if err != nil {
		return err
	}
	if !allowed {
		return apperr.NotFound("lifecycle.content_not_found", "Content not found")
	}
	clientEventID := strings.TrimSpace(input.ClientEventID)
	if clientEventID == "" {
		clientEventID = uuid.NewString()
	}
	var userID *uuid.UUID
	if user.ID != uuid.Nil {
		id := user.ID
		userID = &id
	}
	event := model.ContentLifecycleEvent{
		UserID: userID, ChannelID: content.ChannelID, ContentType: input.Module, ContentID: input.ContentID,
		Event: input.Event, Source: normalizeSource(input.Source), SessionID: strings.TrimSpace(input.SessionID),
		ClientEventID: clientEventID, PositionSec: max(0, input.PositionSec), DurationSec: max(0, input.DurationSec),
		Progress: clampProgress(input.Progress),
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "client_event_id"}}, DoNothing: true}).Create(&event)
		if result.Error != nil || result.RowsAffected == 0 || input.Event != "open" || input.Module != "blog" || user.ID == content.OwnerID {
			return result.Error
		}
		return tx.Model(&model.ContentBlogExtension{}).Where("content_id = ?", input.ContentID).
			UpdateColumn("view_count", gorm.Expr("view_count + ?", 1)).Error
	})
}

const maxLifecycleBatchSize = 50

// RecordEventsBatch persists up to maxLifecycleBatchSize lifecycle events in a
// single transaction while reusing visibility and deduplication rules.
func (s *Service) RecordEventsBatch(user authctx.CurrentUser, inputs []EventInput) (int, error) {
	if len(inputs) == 0 || len(inputs) > maxLifecycleBatchSize {
		return 0, apperr.BadRequest("lifecycle.invalid_batch", fmt.Sprintf("events must contain between 1 and %d items", maxLifecycleBatchSize))
	}
	type contentCacheKey struct {
		module    string
		contentID uuid.UUID
	}
	type cachedContent struct {
		summary contentSummary
		allowed bool
	}
	resolved := make(map[contentCacheKey]cachedContent, len(inputs))
	events := make([]model.ContentLifecycleEvent, 0, len(inputs))
	openCountsByBlogID := make(map[uuid.UUID]int)

	var userID *uuid.UUID
	if user.ID != uuid.Nil {
		id := user.ID
		userID = &id
	}

	for _, raw := range inputs {
		module := normalizeModule(raw.Module)
		eventName := strings.TrimSpace(strings.ToLower(raw.Event))
		if !allowedEvents[eventName] {
			return 0, apperr.BadRequest("lifecycle.invalid_event", "event is not supported")
		}
		key := contentCacheKey{module: module, contentID: raw.ContentID}
		cached, ok := resolved[key]
		if !ok {
			summary, err := s.resolveContent(module, raw.ContentID)
			if err != nil {
				var appErr *apperr.AppError
				if errors.As(err, &appErr) && appErr.HTTPStatus == 404 {
					resolved[key] = cachedContent{allowed: false}
					continue
				}
				return 0, err
			}
			allowed := summary.Status == "published"
			if allowed {
				allowed, err = s.canRecordContentEvent(user, summary)
				if err != nil {
					return 0, err
				}
			}
			cached = cachedContent{summary: summary, allowed: allowed}
			resolved[key] = cached
		}
		if !cached.allowed {
			continue
		}
		clientEventID := strings.TrimSpace(raw.ClientEventID)
		if clientEventID == "" {
			clientEventID = uuid.NewString()
		}
		events = append(events, model.ContentLifecycleEvent{
			UserID: userID, ChannelID: cached.summary.ChannelID, ContentType: module, ContentID: raw.ContentID,
			Event: eventName, Source: normalizeSource(raw.Source), SessionID: strings.TrimSpace(raw.SessionID),
			ClientEventID: clientEventID, PositionSec: max(0, raw.PositionSec), DurationSec: max(0, raw.DurationSec),
			Progress: clampProgress(raw.Progress),
		})
	}
	if len(events) == 0 {
		return 0, nil
	}

	err := s.db.Transaction(func(tx *gorm.DB) error {
		for index := range events {
			event := events[index]
			result := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "client_event_id"}}, DoNothing: true}).Create(&event)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				continue
			}
			if event.Event == "open" && event.ContentType == "blog" {
				summary := resolved[contentCacheKey{module: "blog", contentID: event.ContentID}].summary
				if user.ID != summary.OwnerID {
					openCountsByBlogID[event.ContentID]++
				}
			}
		}
		for contentID, delta := range openCountsByBlogID {
			if err := tx.Model(&model.ContentBlogExtension{}).Where("content_id = ?", contentID).
				UpdateColumn("view_count", gorm.Expr("view_count + ?", delta)).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(events), nil
}

func (s *Service) canRecordContentEvent(user authctx.CurrentUser, content contentSummary) (bool, error) {
	if user.ID == content.OwnerID {
		return true, nil
	}
	switch content.Visibility {
	case "public":
		return true, nil
	case "private":
		return false, nil
	case "followers", "subscribers":
		if user.ID == uuid.Nil {
			return false, nil
		}
		var subscriptionCount int64
		if content.ChannelID != uuid.Nil {
			if err := s.db.Model(&model.Subscription{}).
				Joins("JOIN feed_sources ON feed_sources.id = subscriptions.feed_source_id").
				Where("subscriptions.user_id = ? AND feed_sources.source_type = ? AND feed_sources.source_id = ?", user.ID, "internal_channel", content.ChannelID).
				Count(&subscriptionCount).Error; err != nil {
				return false, err
			}
		}
		if subscriptionCount > 0 {
			return true, nil
		}
		var followCount int64
		if err := s.db.Model(&model.Follow{}).
			Where("follower_id = ? AND following_id = ?", user.ID, content.OwnerID).
			Count(&followCount).Error; err != nil {
			return false, err
		}
		return followCount > 0, nil
	default:
		return false, nil
	}
}

func (s *Service) SaveProgress(user authctx.CurrentUser, input ProgressInput) (model.ContentProgress, error) {
	if user.ID == uuid.Nil {
		return model.ContentProgress{}, apperr.Unauthorized("Login required")
	}
	input.Module = normalizeModule(input.Module)
	content, err := s.resolveProgressContent(user, input.Module, input.ContentID)
	if err != nil {
		return model.ContentProgress{}, err
	}
	if content.Status != "published" {
		return model.ContentProgress{}, apperr.NotFound("lifecycle.content_not_found", "Content not found")
	}
	allowed, err := s.canRecordContentEvent(user, content)
	if err != nil {
		return model.ContentProgress{}, err
	}
	if !allowed {
		return model.ContentProgress{}, apperr.NotFound("lifecycle.content_not_found", "Content not found")
	}
	progress := clampProgress(input.Progress)
	completed := input.Completed || progress >= 0.95
	var channelID *uuid.UUID
	if content.ChannelID != uuid.Nil {
		id := content.ChannelID
		channelID = &id
	}
	record := model.ContentProgress{
		UserID: user.ID, ChannelID: channelID, ContentType: input.Module, ContentID: input.ContentID,
		PositionSec: max(0, input.PositionSec), DurationSec: max(0, input.DurationSec), Progress: progress,
		Completed: completed, Source: normalizeSource(input.Source),
	}
	err = s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "content_type"}, {Name: "content_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"channel_id", "position_sec", "duration_sec", "progress", "completed", "source", "updated_at"}),
	}).Create(&record).Error
	if err != nil {
		return model.ContentProgress{}, err
	}
	record = model.ContentProgress{}
	if err := s.db.Where("user_id = ? AND content_type = ? AND content_id = ?", user.ID, input.Module, input.ContentID).First(&record).Error; err != nil {
		return model.ContentProgress{}, err
	}
	return record, nil
}

func (s *Service) ListContinue(user authctx.CurrentUser, module string, limit int) ([]ContinueItem, error) {
	if user.ID == uuid.Nil {
		return nil, apperr.Unauthorized("Login required")
	}
	module = normalizeModule(module)
	if limit < 1 || limit > 50 {
		limit = 12
	}
	var rows []model.ContentProgress
	if err := s.db.Where("user_id = ? AND content_type = ? AND completed = ? AND progress > 0", user.ID, module, false).
		Order("updated_at DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]ContinueItem, 0, len(rows))
	for _, row := range rows {
		content, err := s.resolveProgressContent(user, module, row.ContentID)
		if err != nil || content.Status != "published" {
			continue
		}
		allowed, err := s.canRecordContentEvent(user, content)
		if err != nil || !allowed {
			continue
		}
		items = append(items, ContinueItem{
			ContentID: row.ContentID, Module: module, Title: content.Title, Path: content.Path, CoverURL: content.CoverURL,
			PositionSec: row.PositionSec, DurationSec: row.DurationSec, Progress: row.Progress, UpdatedAt: row.UpdatedAt,
		})
	}
	return items, nil
}

func (s *Service) GetProgress(user authctx.CurrentUser, module string, contentID uuid.UUID) (*model.ContentProgress, error) {
	if user.ID == uuid.Nil {
		return nil, apperr.Unauthorized("Login required")
	}
	module = normalizeModule(module)
	content, err := s.resolveProgressContent(user, module, contentID)
	if err != nil {
		return nil, err
	}
	allowed, err := s.canRecordContentEvent(user, content)
	if err != nil {
		return nil, err
	}
	if content.Status != "published" || !allowed {
		return nil, apperr.NotFound("lifecycle.content_not_found", "Content not found")
	}
	var progress model.ContentProgress
	err = s.db.Where("user_id = ? AND content_type = ? AND content_id = ?", user.ID, module, contentID).First(&progress).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &progress, nil
}

func (s *Service) SaveNotificationPreference(user authctx.CurrentUser, input NotificationPreferenceInput) (model.ContentNotificationPreference, error) {
	if user.ID == uuid.Nil {
		return model.ContentNotificationPreference{}, apperr.Unauthorized("Login required")
	}
	if input.SourceType != "internal_user" && input.SourceType != "internal_channel" && input.SourceType != "internal_collection" {
		return model.ContentNotificationPreference{}, apperr.BadRequest("lifecycle.invalid_source", "source_type is invalid")
	}
	if input.SourceID == uuid.Nil {
		return model.ContentNotificationPreference{}, apperr.BadRequest("validation.invalid_request", "source_id is required")
	}
	if input.Mode != "feed_only" && input.Mode != "all" && input.Mode != "daily" {
		return model.ContentNotificationPreference{}, apperr.BadRequest("lifecycle.invalid_notification_mode", "mode is invalid")
	}
	var exists int64
	switch input.SourceType {
	case "internal_user":
		exists = 0
		if err := s.db.Model(&model.User{}).Where("uuid = ?", input.SourceID).Count(&exists).Error; err != nil {
			return model.ContentNotificationPreference{}, err
		}
	case "internal_channel":
		if err := s.db.Model(&model.Channel{}).Where("id = ?", input.SourceID).Count(&exists).Error; err != nil {
			return model.ContentNotificationPreference{}, err
		}
	case "internal_collection":
		if err := s.db.Model(&model.ContentCollection{}).Where("id = ?", input.SourceID).Count(&exists).Error; err != nil {
			return model.ContentNotificationPreference{}, err
		}
	}
	if exists == 0 {
		return model.ContentNotificationPreference{}, apperr.NotFound("lifecycle.source_not_found", "notification source not found")
	}
	record := model.ContentNotificationPreference{UserID: user.ID, SourceType: input.SourceType, SourceID: input.SourceID, Mode: input.Mode}
	err := s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "source_type"}, {Name: "source_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"mode", "updated_at"}),
	}).Create(&record).Error
	if err != nil {
		return model.ContentNotificationPreference{}, err
	}
	if err := s.db.Where("user_id = ? AND source_type = ? AND source_id = ?", user.ID, input.SourceType, input.SourceID).First(&record).Error; err != nil {
		return model.ContentNotificationPreference{}, err
	}
	return record, nil
}

func (s *Service) ListNotificationPreferences(user authctx.CurrentUser) ([]model.ContentNotificationPreference, error) {
	if user.ID == uuid.Nil {
		return nil, apperr.Unauthorized("Login required")
	}
	var preferences []model.ContentNotificationPreference
	if err := s.db.Where("user_id = ?", user.ID).Order("updated_at DESC").Find(&preferences).Error; err != nil {
		return nil, err
	}
	return preferences, nil
}

func (s *Service) EnqueuePublication(module string, contentID uuid.UUID) error {
	module = normalizeModule(module)
	content, err := s.resolveContent(module, contentID)
	if err != nil {
		return err
	}
	if content.Status != "published" {
		return apperr.BadRequest("lifecycle.content_not_published", "Content is not published")
	}
	event := model.ContentPublicationEvent{ChannelID: content.ChannelID, OwnerID: content.OwnerID, ContentType: module, ContentID: contentID, Status: "pending"}
	return s.db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "content_type"}, {Name: "content_id"}}, DoNothing: true}).Create(&event).Error
}

func (s *Service) GetBlogSchedule(user authctx.CurrentUser, contentID uuid.UUID) (BlogScheduleStatus, error) {
	if user.ID == uuid.Nil {
		return BlogScheduleStatus{}, apperr.Unauthorized("Login required")
	}
	content, err := s.resolveContent("blog", contentID)
	if err != nil {
		return BlogScheduleStatus{}, err
	}
	if content.OwnerID != user.ID && !authctx.RoleAtLeast(user.Role, authctx.RoleAdmin) {
		return BlogScheduleStatus{}, apperr.Forbidden("lifecycle.content_forbidden", "You do not have permission to view this schedule")
	}
	var schedule model.BlogPublishSchedule
	if err := s.db.Where("content_id = ?", contentID).First(&schedule).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return BlogScheduleStatus{}, apperr.NotFound("lifecycle.schedule_not_found", "Schedule not found")
		}
		return BlogScheduleStatus{}, err
	}
	return BlogScheduleStatus{ContentID: schedule.ContentID, Status: schedule.Status, PublishAt: schedule.PublishAt, Timezone: schedule.Timezone, Attempts: schedule.Attempts, NextRunAt: schedule.NextRunAt, LastError: schedule.LastError, PublishedAt: schedule.PublishedAt, CancelledAt: schedule.CancelledAt}, nil
}

func (s *Service) ScheduleContent(user authctx.CurrentUser, input ScheduleInput) (ScheduleResult, error) {
	if user.ID == uuid.Nil {
		return ScheduleResult{}, apperr.Unauthorized("Login required")
	}
	input.Module = normalizeModule(input.Module)
	content, err := s.resolveContent(input.Module, input.ContentID)
	if err != nil {
		return ScheduleResult{}, err
	}
	if content.OwnerID != user.ID {
		return ScheduleResult{}, apperr.Forbidden("lifecycle.content_forbidden", "You do not have permission to schedule this content")
	}
	publishAt := input.PublishAt.UTC()
	if !publishAt.After(time.Now().UTC()) {
		return ScheduleResult{}, apperr.BadRequest("lifecycle.invalid_publish_at", "publish_at must be in the future")
	}
	if err := s.validatePublishable(input.Module, input.ContentID, false); err != nil {
		return ScheduleResult{}, err
	}
	switch input.Module {
	case "blog":
		timezone := strings.TrimSpace(input.Timezone)
		if timezone == "" {
			timezone = "UTC"
		}
		if _, err := time.LoadLocation(timezone); err != nil {
			return ScheduleResult{}, apperr.BadRequest("lifecycle.invalid_timezone", "timezone must be a valid IANA time zone")
		}
		if err := s.db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&model.ContentEntry{}).Where("id = ? AND author_id = ?", input.ContentID, user.ID).Updates(map[string]any{"status": "scheduled", "scheduled_at": publishAt}).Error; err != nil {
				return err
			}
			schedule := model.BlogPublishSchedule{ContentID: input.ContentID, AuthorID: user.ID, PublishAt: publishAt, Timezone: timezone, Status: "pending", NextRunAt: publishAt}
			return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "content_id"}}, DoUpdates: clause.Assignments(map[string]any{"publish_at": publishAt, "timezone": timezone, "status": "pending", "lease_token": "", "lease_until": nil, "attempts": 0, "next_run_at": publishAt, "last_error": "", "published_at": nil, "cancelled_at": nil})}).Create(&schedule).Error
		}); err != nil {
			return ScheduleResult{}, err
		}
	case "podcast":
		contentID, err := contentmodule.PodcastContentID(s.db, input.ContentID)
		if err != nil {
			return ScheduleResult{}, contentError(err)
		}
		if err := s.db.Model(&model.ContentEntry{}).Where("id = ? AND author_id = ?", contentID, user.ID).Updates(map[string]any{"status": "scheduled", "scheduled_at": publishAt}).Error; err != nil {
			return ScheduleResult{}, err
		}
	case "video":
		contentID, err := contentmodule.VideoContentID(s.db, input.ContentID)
		if err != nil {
			return ScheduleResult{}, contentError(err)
		}
		if err := s.db.Model(&model.ContentEntry{}).Where("id = ? AND author_id = ?", contentID, user.ID).Updates(map[string]any{"status": "scheduled", "scheduled_at": publishAt}).Error; err != nil {
			return ScheduleResult{}, err
		}
	}
	return ScheduleResult{Module: input.Module, ContentID: input.ContentID, Status: "scheduled", PublishAt: publishAt}, nil
}

func (s *Service) CancelSchedule(user authctx.CurrentUser, module string, contentID uuid.UUID) error {
	if user.ID == uuid.Nil {
		return apperr.Unauthorized("Login required")
	}
	module = normalizeModule(module)
	content, err := s.resolveContent(module, contentID)
	if err != nil {
		return err
	}
	if content.OwnerID != user.ID {
		return apperr.Forbidden("lifecycle.content_forbidden", "You do not have permission to cancel this schedule")
	}
	switch module {
	case "blog":
		now := time.Now().UTC()
		return s.db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&model.ContentEntry{}).Where("id = ? AND author_id = ? AND status = ?", contentID, user.ID, "scheduled").Updates(map[string]any{"status": "draft", "scheduled_at": nil}).Error; err != nil {
				return err
			}
			return tx.Model(&model.BlogPublishSchedule{}).Where("content_id = ? AND author_id = ? AND status IN ?", contentID, user.ID, []string{"pending", "processing"}).Updates(map[string]any{"status": "cancelled", "cancelled_at": now, "lease_token": "", "lease_until": nil}).Error
		})
	case "podcast":
		contentID, err := contentmodule.PodcastContentID(s.db, contentID)
		if err != nil {
			return contentError(err)
		}
		return s.db.Model(&model.ContentEntry{}).Where("id = ? AND status = ?", contentID, "scheduled").Updates(map[string]any{"status": "draft", "scheduled_at": nil}).Error
	case "video":
		canonicalID, err := contentmodule.VideoContentID(s.db, contentID)
		if err != nil {
			return contentError(err)
		}
		return s.db.Model(&model.ContentEntry{}).Where("id = ? AND status = ?", canonicalID, "scheduled").Updates(map[string]any{"status": "draft", "scheduled_at": nil}).Error
	default:
		return apperr.BadRequest("lifecycle.invalid_module", "module must be blog, podcast, or video")
	}
}

func (s *Service) RetryBlogSchedule(user authctx.CurrentUser, contentID uuid.UUID) (BlogScheduleStatus, error) {
	if user.ID == uuid.Nil {
		return BlogScheduleStatus{}, apperr.Unauthorized("Login required")
	}
	content, err := s.resolveContent("blog", contentID)
	if err != nil {
		return BlogScheduleStatus{}, err
	}
	if content.OwnerID != user.ID {
		return BlogScheduleStatus{}, apperr.Forbidden("lifecycle.content_forbidden", "You do not have permission to retry this schedule")
	}
	if err := s.validatePublishable("blog", contentID, true); err != nil {
		return BlogScheduleStatus{}, err
	}

	now := time.Now().UTC()
	var schedule model.BlogPublishSchedule
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("content_id = ? AND author_id = ?", contentID, user.ID).First(&schedule).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperr.NotFound("lifecycle.schedule_not_found", "Schedule not found")
			}
			return err
		}
		if schedule.Status != "failed" {
			return apperr.Conflict("lifecycle.schedule_not_failed", "Schedule is not failed")
		}
		result := tx.Model(&model.BlogPublishSchedule{}).Where("id = ? AND status = ?", schedule.ID, "failed").Updates(map[string]any{
			"status": "pending", "publish_at": now, "next_run_at": now, "attempts": 0, "last_error": "",
			"lease_token": "", "lease_until": nil, "published_at": nil, "cancelled_at": nil,
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return apperr.Conflict("lifecycle.schedule_not_failed", "Schedule is not failed")
		}
		contentUpdate := tx.Model(&model.ContentEntry{}).Where("id = ? AND author_id = ? AND status IN ?", contentID, user.ID, []string{"draft", "scheduled"}).Updates(map[string]any{"status": "scheduled", "scheduled_at": now})
		if contentUpdate.Error != nil {
			return contentUpdate.Error
		}
		if contentUpdate.RowsAffected != 1 {
			return apperr.Conflict("lifecycle.content_not_draft", "Content is no longer a draft")
		}
		return tx.First(&schedule, "id = ?", schedule.ID).Error
	})
	if err != nil {
		return BlogScheduleStatus{}, err
	}
	return BlogScheduleStatus{ContentID: schedule.ContentID, Status: schedule.Status, PublishAt: schedule.PublishAt, Timezone: schedule.Timezone, Attempts: schedule.Attempts, NextRunAt: schedule.NextRunAt, LastError: schedule.LastError, PublishedAt: schedule.PublishedAt, CancelledAt: schedule.CancelledAt}, nil
}

func (s *Service) PublishDueBlogSchedules(now time.Time, limit int) error {
	if limit < 1 || limit > 100 {
		limit = 20
	}
	now = now.UTC()
	var schedules []model.BlogPublishSchedule
	if err := s.db.Where("(status = ? AND next_run_at <= ?) OR (status = ? AND lease_until <= ?)", "pending", now, "processing", now).
		Order("next_run_at ASC").Limit(limit).Find(&schedules).Error; err != nil {
		return err
	}
	for _, schedule := range schedules {
		token := uuid.NewString()
		leaseUntil := now.Add(blogScheduleLeaseDuration)
		claim := s.db.Model(&model.BlogPublishSchedule{}).Where("id = ? AND ((status = ? AND next_run_at <= ?) OR (status = ? AND lease_until <= ?))", schedule.ID, "pending", now, "processing", now).
			Updates(map[string]any{"status": "processing", "lease_token": token, "lease_until": leaseUntil})
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected != 1 {
			continue
		}
		if err := s.publishScheduledBlog(schedule, token, now); err != nil {
			if updateErr := s.retryBlogSchedule(schedule.ID, token, now, err); updateErr != nil {
				return updateErr
			}
		}
	}
	return nil
}

func (s *Service) publishScheduledBlog(schedule model.BlogPublishSchedule, token string, now time.Time) error {
	if err := s.validatePublishable("blog", schedule.ContentID, true); err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var entry model.ContentEntry
		if err := tx.Where("id = ? AND kind = ? AND status = ?", schedule.ContentID, "blog", "scheduled").First(&entry).Error; err != nil {
			return err
		}
		if entry.AuthorID == nil {
			return fmt.Errorf("blog content %s has no author", entry.ID)
		}
		if err := tx.Model(&model.ContentEntry{}).Where("id = ? AND status = ?", entry.ID, "scheduled").Updates(map[string]any{"status": "published", "published_at": now, "scheduled_at": nil}).Error; err != nil {
			return err
		}
		if err := enqueuePublication(tx, "blog", entry.ID, entry.ChannelID, *entry.AuthorID); err != nil {
			return err
		}
		result := tx.Model(&model.BlogPublishSchedule{}).Where("id = ? AND status = ? AND lease_token = ?", schedule.ID, "processing", token).Updates(map[string]any{"status": "published", "published_at": now, "lease_token": "", "lease_until": nil, "last_error": ""})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("blog publish schedule lease lost")
		}
		return nil
	})
}

func (s *Service) retryBlogSchedule(id uuid.UUID, token string, now time.Time, cause error) error {
	var schedule model.BlogPublishSchedule
	if err := s.db.Where("id = ?", id).First(&schedule).Error; err != nil {
		return err
	}
	attempts := schedule.Attempts + 1
	status := "pending"
	deadline := schedule.PublishAt.Add(blogScheduleFailureAfter)
	nextRunAt := now.Add(blogScheduleRetryDelay(attempts))
	if !now.Before(deadline) {
		status = "failed"
		nextRunAt = now
	} else if nextRunAt.After(deadline) {
		nextRunAt = deadline
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.BlogPublishSchedule{}).Where("id = ? AND status = ? AND lease_token = ?", id, "processing", token).Updates(map[string]any{"status": status, "attempts": attempts, "next_run_at": nextRunAt, "last_error": cause.Error(), "lease_token": "", "lease_until": nil})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("blog publish schedule lease lost")
		}
		if status != "failed" {
			return nil
		}
		return tx.Model(&model.ContentEntry{}).Where("id = ? AND status = ?", schedule.ContentID, "scheduled").Updates(map[string]any{"status": "draft", "scheduled_at": nil}).Error
	})
}

func blogScheduleRetryDelay(attempt int) time.Duration {
	delays := []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour, 12 * time.Hour}
	if attempt < 1 {
		return delays[0]
	}
	if attempt >= len(delays) {
		return delays[len(delays)-1]
	}
	return delays[attempt-1]
}

func (s *Service) PublishDue(now time.Time, limit int) error {
	if limit < 1 || limit > 100 {
		limit = 20
	}
	now = now.UTC()
	remaining := limit
	var episodes []model.PodcastEpisode
	podcastQuery := contentmodule.PodcastQuery(s.db).
		Where("posts.status = ? AND posts.scheduled_at IS NOT NULL AND posts.scheduled_at <= ?", "scheduled", now).
		Order("posts.scheduled_at ASC").Limit(remaining)
	episodes, err := contentmodule.LoadPodcastEpisodes(s.db, podcastQuery)
	if err != nil {
		return err
	}
	for _, episode := range episodes {
		if err := s.validatePublishable("podcast", episode.ID, true); err != nil {
			continue
		}
		contentID, err := contentmodule.PodcastContentID(s.db, episode.ID)
		if err != nil {
			return contentError(err)
		}
		if err := s.db.Transaction(func(tx *gorm.DB) error {
			update := tx.Model(&model.ContentEntry{}).Where("id = ? AND status = ?", contentID, "scheduled").
				Updates(map[string]any{"status": "published", "published_at": now, "scheduled_at": nil})
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				// Canceled or already published since the candidate query.
				return nil
			}
			return enqueuePublication(tx, "podcast", episode.ID, episode.ChannelID, episode.Post.UserID)
		}); err != nil {
			return err
		}
	}

	var videos []model.Video
	videoQuery := contentmodule.VideoQuery(s.db).
		Where("posts.status = ? AND posts.scheduled_at IS NOT NULL AND posts.scheduled_at <= ?", "scheduled", now).
		Order("posts.scheduled_at ASC").Limit(remaining)
	videos, err = contentmodule.LoadVideos(s.db, videoQuery)
	if err != nil {
		return err
	}
	for _, video := range videos {
		if err := s.validatePublishable("video", video.ID, true); err != nil {
			continue
		}
		if video.StorageType == "local" && strings.HasPrefix(video.VideoURL, "/uploads/") && video.ProcessingStatus != "ready" {
			continue
		}
		contentID, err := contentmodule.VideoContentID(s.db, video.ID)
		if err != nil {
			return contentError(err)
		}
		if err := s.db.Transaction(func(tx *gorm.DB) error {
			update := tx.Model(&model.ContentEntry{}).Where("id = ? AND status = ?", contentID, "scheduled").
				Updates(map[string]any{"status": "published", "published_at": now, "scheduled_at": nil})
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				// Canceled or already published since the candidate query.
				return nil
			}
			if video.ChannelID == nil {
				return fmt.Errorf("video %s has no channel", video.ID)
			}
			return enqueuePublication(tx, "video", video.ID, *video.ChannelID, video.UserID)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) validatePublishable(module string, contentID uuid.UUID, requireProcessing bool) error {
	switch module {
	case "blog":
		var entry model.ContentEntry
		if err := s.db.Where("id = ? AND kind = ?", contentID, "blog").First(&entry).Error; err != nil {
			return contentError(err)
		}
		var extension model.ContentBlogExtension
		if err := s.db.First(&extension, "content_id = ?", contentID).Error; err != nil {
			return contentError(err)
		}
		var membershipCount int64
		if err := s.db.Model(&model.ContentCollectionMembership{}).Where("content_id = ?", contentID).Count(&membershipCount).Error; err != nil {
			return err
		}
		if strings.TrimSpace(entry.Title) == "" || strings.TrimSpace(extension.Content) == "" || membershipCount == 0 {
			return apperr.BadRequest("lifecycle.publish_check_failed", "Blog title, content, and collection are required")
		}
	case "podcast":
		episode, err := contentmodule.LoadPodcastEpisode(s.db, contentmodule.PodcastQuery(s.db).Where("episodes.episode_id = ?", contentID))
		if err != nil {
			return contentError(err)
		}
		if episode.Post == nil || strings.TrimSpace(episode.Post.Title) == "" || strings.TrimSpace(episode.AudioURL) == "" || !postHasResolvedCollection(*episode.Post) {
			return apperr.BadRequest("lifecycle.publish_check_failed", "Podcast title, audio, and collection are required")
		}
	case "video":
		video, err := contentmodule.LoadVideo(s.db, contentmodule.VideoQuery(s.db).Where("videos.video_id = ?", contentID))
		if err != nil {
			return contentError(err)
		}
		if strings.TrimSpace(video.Title) == "" || strings.TrimSpace(video.VideoURL) == "" || video.CollectionID == nil || video.CollectionConflict {
			return apperr.BadRequest("lifecycle.publish_check_failed", "Video title, source, and collection are required")
		}
		if requireProcessing && video.StorageType == "local" && strings.HasPrefix(video.VideoURL, "/uploads/") && video.ProcessingStatus != "ready" {
			return apperr.Conflict("lifecycle.content_processing", "Video processing must finish before publishing")
		}
	default:
		return apperr.BadRequest("lifecycle.invalid_module", "module must be blog, podcast, or video")
	}
	return nil
}

func (s *Service) ValidatePublishable(module string, contentID uuid.UUID) error {
	return s.validatePublishable(normalizeModule(module), contentID, true)
}

func (s *Service) ValidatePublishableWithoutProcessing(module string, contentID uuid.UUID) error {
	return s.validatePublishable(normalizeModule(module), contentID, false)
}

func postHasResolvedCollection(post model.Post) bool {
	return post.CollectionID != nil && !post.CollectionConflict
}

func enqueuePublication(tx *gorm.DB, module string, contentID, channelID, ownerID uuid.UUID) error {
	event := model.ContentPublicationEvent{ChannelID: channelID, OwnerID: ownerID, ContentType: module, ContentID: contentID, Status: "pending"}
	return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "content_type"}, {Name: "content_id"}}, DoNothing: true}).Create(&event).Error
}

func (s *Service) DispatchPendingPublications(limit int) error {
	if limit < 1 || limit > 100 {
		limit = 20
	}
	now := time.Now().UTC()
	processingExpiredAt := now.Add(-publicationProcessingTimeout)
	claimed := 0
	var cursor *model.ContentPublicationEvent
	for claimed < limit {
		query := s.db.Where("status = ? OR (status = ? AND updated_at < ?)", "pending", "processing", processingExpiredAt)
		if cursor != nil {
			query = query.Where("created_at > ? OR (created_at = ? AND id > ?)", cursor.CreatedAt, cursor.CreatedAt, cursor.ID)
		}
		var events []model.ContentPublicationEvent
		if err := query.Order("created_at ASC, id ASC").Limit(limit - claimed).Find(&events).Error; err != nil {
			return err
		}
		if len(events) == 0 {
			return nil
		}
		for _, event := range events {
			cursor = &event
			claim := s.db.Model(&model.ContentPublicationEvent{}).Where(
				"id = ? AND lease_version = ? AND (status = ? OR (status = ? AND updated_at < ?))",
				event.ID, event.LeaseVersion, "pending", "processing", processingExpiredAt,
			).Updates(map[string]any{"status": "processing", "lease_version": gorm.Expr("lease_version + 1")})
			if claim.Error != nil {
				return claim.Error
			}
			if claim.RowsAffected != 1 {
				continue
			}
			claimed++
			event.LeaseVersion++
			if err := s.dispatchPublication(event); err != nil {
				updates := map[string]any{"status": "pending", "attempts": event.Attempts + 1, "last_error": err.Error()}
				var appErr *apperr.AppError
				if errors.As(err, &appErr) && appErr.Code == "lifecycle.content_not_found" {
					updates["status"] = "failed"
				}
				if err := s.updatePublicationState(event, updates); err != nil {
					return err
				}
				continue
			}
			if err := s.updatePublicationState(event, map[string]any{"status": "delivered", "dispatched_at": &now, "last_error": ""}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) updatePublicationState(event model.ContentPublicationEvent, updates map[string]any) error {
	return s.db.Model(&model.ContentPublicationEvent{}).
		Where("id = ? AND status = ? AND lease_version = ?", event.ID, "processing", event.LeaseVersion).
		Updates(updates).Error
}

func (s *Service) dispatchPublication(event model.ContentPublicationEvent) error {
	content, err := s.resolveContent(event.ContentType, event.ContentID)
	if err != nil {
		return err
	}
	if content.Status != "published" || content.Visibility == "private" {
		return nil
	}

	hasFollows := model.HasTableCached(s.db, &model.Follow{})
	cursor := uuid.Nil
	for {
		owned, err := s.renewPublicationLease(event)
		if err != nil {
			return err
		}
		if !owned {
			return nil // A newer worker reclaimed this event during processing.
		}
		recipients, err := s.publicationRecipientBatch(event, content, cursor, hasFollows)
		if err != nil {
			return err
		}
		if len(recipients) == 0 {
			break
		}
		owned, err = s.writePublicationNotificationBatch(event, content, recipients)
		if err != nil {
			return err
		}
		if !owned {
			return nil // Old workers may not write after a new lease is acquired.
		}
		cursor = recipients[len(recipients)-1]
		if len(recipients) < publicationNotificationBatchSize {
			break
		}
	}

	// Keep the lease live when the last batch was empty or took a long time.
	owned, err := s.renewPublicationLease(event)
	if err != nil {
		return err
	}
	if !owned {
		return nil
	}
	if content.Visibility == "" || content.Visibility == "public" {
		indexnow.NotifyPaths(content.Path)
	}
	return nil
}

func (s *Service) resolveContent(module string, id uuid.UUID) (contentSummary, error) {
	if id == uuid.Nil {
		return contentSummary{}, apperr.BadRequest("validation.invalid_request", "content_id is required")
	}
	switch normalizeModule(module) {
	case "blog":
		var entry model.ContentEntry
		if err := s.db.Where("id = ? AND kind = ?", id, "blog").First(&entry).Error; err != nil {
			return contentSummary{}, contentError(err)
		}
		var extension model.ContentBlogExtension
		if err := s.db.First(&extension, "content_id = ?", entry.ID).Error; err != nil {
			return contentSummary{}, contentError(err)
		}
		if entry.AuthorID == nil {
			return contentSummary{}, apperr.NotFound("lifecycle.content_not_found", "Content not found")
		}
		return contentSummary{Module: "blog", ContentID: id, ChannelID: entry.ChannelID, OwnerID: *entry.AuthorID, Title: entry.Title, Path: "/posts/post/" + id.String(), CoverURL: entry.CoverURL, Status: entry.Status, Visibility: entry.Visibility}, nil
	case "podcast":
		episode, err := contentmodule.LoadPodcastEpisode(s.db, contentmodule.PodcastQuery(s.db).Where("episodes.episode_id = ?", id))
		if err != nil {
			return contentSummary{}, contentError(err)
		}
		if episode.Post == nil {
			return contentSummary{}, apperr.NotFound("lifecycle.content_not_found", "Content not found")
		}
		return contentSummary{Module: "podcast", ContentID: id, ChannelID: episode.ChannelID, OwnerID: episode.Post.UserID, Title: episode.Post.Title, Path: "/podcasts/episode/" + id.String(), CoverURL: episode.EpisodeCoverURL, Status: episode.Post.Status, Visibility: episode.Post.Visibility, DurationSec: episode.DurationSec}, nil
	case "video":
		video, err := contentmodule.LoadVideo(s.db, contentmodule.VideoQuery(s.db).Where("videos.video_id = ?", id))
		if err != nil {
			return contentSummary{}, contentError(err)
		}
		if video.ChannelID == nil {
			return contentSummary{}, apperr.NotFound("lifecycle.content_not_found", "Content not found")
		}
		canonicalID, err := contentmodule.VideoContentID(s.db, id)
		if err != nil {
			return contentSummary{}, contentError(err)
		}
		var collectionIDs []uuid.UUID
		if err := s.db.Model(&model.ContentCollectionMembership{}).Where("content_id = ?", canonicalID).Pluck("collection_id", &collectionIDs).Error; err != nil {
			return contentSummary{}, err
		}
		return contentSummary{Module: "video", ContentID: id, ChannelID: *video.ChannelID, OwnerID: video.UserID, Title: video.Title, Path: "/videos/watch/" + id.String(), CoverURL: video.ThumbnailURL, Status: video.Status, Visibility: video.Visibility, CollectionIDs: collectionIDs, DurationSec: video.DurationSec}, nil
	default:
		return contentSummary{}, apperr.BadRequest("lifecycle.invalid_module", "module must be blog, podcast, or video")
	}
}

// moduleFeedItem 是订阅文章的进度模块。它只用于阅读进度，不参与生命周期事件、通知和发布流程。
const moduleFeedItem = "feed_item"

// resolveProgressContent 在 resolveContent 的基础上支持订阅文章；其他调用方不受影响。
// 私有来源（newsletter）只对订阅了它的用户可见，记为该用户自己的内容。
func (s *Service) resolveProgressContent(user authctx.CurrentUser, module string, id uuid.UUID) (contentSummary, error) {
	if normalizeModule(module) != moduleFeedItem {
		return s.resolveContent(module, id)
	}
	if id == uuid.Nil {
		return contentSummary{}, apperr.BadRequest("validation.invalid_request", "content_id is required")
	}
	var item model.FeedItem
	err := s.db.Joins("JOIN feed_sources ON feed_sources.id = feed_items.feed_source_id").
		Preload("FeedSource").
		First(&item, "feed_items.id = ? AND feed_sources.hidden = ? AND feed_sources.deleted_at IS NULL", id, false).Error
	if err != nil {
		return contentSummary{}, contentError(err)
	}
	if item.FeedSource == nil {
		return contentSummary{}, apperr.NotFound("lifecycle.content_not_found", "Content not found")
	}
	summary := contentSummary{
		Module: moduleFeedItem, ContentID: id, Title: item.Title, Path: "/item/" + id.String(),
		CoverURL: item.ImageURL, Status: "published", Visibility: "public",
	}
	kind := item.FeedSource.Kind()
	if kind.IsExternal() {
		return summary, nil
	}
	if !kind.IsPrivate() || user.ID == uuid.Nil {
		return contentSummary{}, apperr.NotFound("lifecycle.content_not_found", "Content not found")
	}
	if kind == model.SourceTypeSavedPage {
		// 已保存网页只属于来源的所有者，订阅关系不授予访问。
		if item.FeedSource.SourceID == nil || *item.FeedSource.SourceID != user.ID {
			return contentSummary{}, apperr.NotFound("lifecycle.content_not_found", "Content not found")
		}
	} else {
		var subscribed int64
		if err := s.db.Model(&model.Subscription{}).
			Where("user_id = ? AND feed_source_id = ?", user.ID, item.FeedSourceID).
			Count(&subscribed).Error; err != nil {
			return contentSummary{}, err
		}
		if subscribed == 0 {
			return contentSummary{}, apperr.NotFound("lifecycle.content_not_found", "Content not found")
		}
	}
	summary.Visibility = "private"
	summary.OwnerID = user.ID
	return summary, nil
}

func normalizeModule(value string) string { return strings.TrimSpace(strings.ToLower(value)) }
func normalizeSource(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	if value == "" {
		return "direct"
	}
	return value
}
func clampProgress(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}
func contentError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return apperr.NotFound("lifecycle.content_not_found", "Content not found")
	}
	return fmt.Errorf("resolve content: %w", err)
}
