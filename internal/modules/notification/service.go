package notification

import (
	"context"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/webpush"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Service struct {
	db              *gorm.DB
	repo            *Repo
	publisher       NotificationPublisher
	pushDispatcher  *PushDispatcher
	emailConfigured bool
	testPushMu      sync.Mutex
	testPushLast    map[uuid.UUID]time.Time
}

type NotificationPublisher func(uuid.UUID, *model.Notification)

const announcementNotificationType = "site_announcement"

var notificationCategories = [...]string{"like", "interaction", "mention", "reply", "collaboration", "system"}

var notificationTypesByCategory = map[string][]string{
	"like":          {"comment_like", "forum_like"},
	"interaction":   {"comment_marked", "forum_follow", "forum_solved", "debate_challenge", "debate_conclusion"},
	"mention":       {"comment_mention", "forum_mention", "content_mention"},
	"reply":         {"comment_reply", "forum_reply", "forum_topic_comment", "debate_entry"},
	"collaboration": {"collaboration.required"},
}

var knownNotificationTypes = knownTypes()

const (
	maxNotificationPreferences = 100
	maxNotificationEventType   = 64
	maxNotificationSourceType  = 64
	maxNotificationMuteReason  = 255
)

func knownTypes() []string {
	types := make([]string, 0)
	for _, category := range notificationCategories {
		types = append(types, notificationTypesByCategory[category]...)
	}
	return types
}

func categoryForType(notificationType string) string {
	notificationType = strings.TrimSpace(notificationType)
	for category, types := range notificationTypesByCategory {
		for _, knownType := range types {
			if notificationType == knownType {
				return category
			}
		}
	}
	return "system"
}

func NewService(db *gorm.DB) *Service { return &Service{db: db, repo: NewRepo(db)} }

func (s *Service) SetNotificationPublisher(publisher NotificationPublisher) {
	s.publisher = publisher
}

func (s *Service) SetPushDispatcher(dispatcher *PushDispatcher) {
	s.pushDispatcher = dispatcher
}

func (s *Service) SetEmailConfigured(configured bool) {
	s.emailConfigured = configured
}

// Each DB batch is bounded; a site with millions of users must not load
// every recipient or generated notification into one request's memory.
const announcementBatchSize = 250

func (s *Service) PublishAnnouncement(user authctx.CurrentUser, input PublishAnnouncementInput) (int, error) {
	if user.ID == uuid.Nil {
		return 0, apperr.Unauthorized("Login required")
	}
	if !authctx.RoleAtLeast(user.Role, authctx.RoleAdmin) {
		return 0, apperr.Forbidden("notification.announcement_forbidden", "Administrator access required")
	}
	input.Title = strings.TrimSpace(input.Title)
	input.Body = strings.TrimSpace(input.Body)
	input.Path = strings.TrimSpace(input.Path)
	if input.Title == "" || len([]rune(input.Title)) > 120 || input.Body == "" || len([]rune(input.Body)) > 1000 || !validAnnouncementPath(input.Path) {
		return 0, apperr.BadRequest("notification.invalid_announcement", "Announcement content is invalid")
	}

	sourceID := uuid.New()
	actorID := user.ID
	delivered := 0
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		lastUser := uuid.Nil
		for {
			var recipients []uuid.UUID
			query := tx.Model(&model.User{}).Where("is_active = ?", true).
				Order("uuid ASC").Limit(announcementBatchSize)
			if lastUser != uuid.Nil {
				query = query.Where("uuid > ?", lastUser)
			}
			if err := query.Pluck("uuid", &recipients).Error; err != nil {
				return err
			}
			if len(recipients) == 0 {
				return nil
			}
			batch := make([]model.Notification, 0, len(recipients))
			for _, recipientID := range recipients {
				batch = append(batch, model.Notification{
					RecipientID: recipientID, ActorID: &actorID,
					Type: announcementNotificationType, SourceType: announcementNotificationType, SourceID: sourceID,
					Meta: model.NotificationMeta{"title": input.Title, "body": input.Body, "path": input.Path},
				})
			}
			if err := tx.CreateInBatches(&batch, 100).Error; err != nil {
				return err
			}
			delivered += len(batch)
			lastUser = recipients[len(recipients)-1]
		}
	}); err != nil {
		return 0, err // No websocket signal for a rolled-back announcement.
	}

	// Notifications are durable before this point. Realtime websocket
	// signals are best-effort and must not block a large admin request.
	if delivered > 0 && s.publisher != nil {
		go s.pushAnnouncementRealtime(sourceID)
	}
	return delivered, nil
}

func (s *Service) pushAnnouncementRealtime(sourceID uuid.UUID) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	lastID := uuid.Nil
	for {
		var batch []model.Notification
		query := s.db.WithContext(ctx).Where("source_type = ? AND source_id = ?", announcementNotificationType, sourceID).
			Order("id ASC").Limit(announcementBatchSize)
		if lastID != uuid.Nil {
			query = query.Where("id > ?", lastID)
		}
		if err := query.Find(&batch).Error; err != nil {
			log.Printf("WARN: announcement realtime push failed for %s: %v", sourceID, err)
			return
		}
		if len(batch) == 0 {
			return
		}
		for i := range batch {
			s.publisher(batch[i].RecipientID, &batch[i])
		}
		if len(batch) < announcementBatchSize {
			return
		}
		lastID = batch[len(batch)-1].ID
	}
}

func (s *Service) ListAnnouncements(user authctx.CurrentUser, query ListAnnouncementsQuery) ([]AnnouncementDTO, int64, error) {
	if user.ID == uuid.Nil {
		return nil, 0, apperr.Unauthorized("Login required")
	}
	if !authctx.RoleAtLeast(user.Role, authctx.RoleAdmin) {
		return nil, 0, apperr.Forbidden("notification.announcement_forbidden", "Administrator access required")
	}

	query.Search = strings.TrimSpace(query.Search)
	query.Status = strings.TrimSpace(query.Status)
	records, total, err := s.repo.ListAnnouncements(query)
	if err != nil {
		return nil, 0, err
	}
	items := make([]AnnouncementDTO, 0, len(records))
	for _, record := range records {
		item := AnnouncementDTO{
			SourceID:    record.Notification.SourceID.String(),
			Title:       notificationMetaString(record.Notification.Meta, "title"),
			Body:        notificationMetaString(record.Notification.Meta, "body"),
			Path:        notificationMetaString(record.Notification.Meta, "path"),
			PublishedAt: record.PublishedAt,
			Delivered:   record.Delivered,
			Status:      "delivered",
		}
		if record.Notification.Actor != nil {
			item.Actor = &ActorDTO{
				ID:          record.Notification.Actor.UUID.String(),
				Username:    record.Notification.Actor.Username,
				DisplayName: record.Notification.Actor.DisplayName,
				AvatarURL:   record.Notification.Actor.AvatarURL,
			}
		}
		items = append(items, item)
	}
	return items, total, nil
}

func (s *Service) ListNotifications(user authctx.CurrentUser, query ListQuery) ([]NotificationDTO, int64, error) {
	if user.ID == uuid.Nil {
		return nil, 0, apperr.Unauthorized("Login required")
	}
	notifications, total, err := s.repo.ListNotifications(user.ID, normalizeListQuery(query))
	if err != nil {
		return nil, 0, err
	}
	items := make([]NotificationDTO, 0, len(notifications))
	for _, notification := range notifications {
		items = append(items, ToDTO(notification))
	}
	return items, total, nil
}

func (s *Service) GetUnreadCount(user authctx.CurrentUser) (int64, error) {
	if user.ID == uuid.Nil {
		return 0, apperr.Unauthorized("Login required")
	}
	return s.repo.CountUnreadNotifications(user.ID)
}

func (s *Service) GetUnreadCounts(user authctx.CurrentUser) (UnreadCountsDTO, error) {
	if user.ID == uuid.Nil {
		return UnreadCountsDTO{}, apperr.Unauthorized("Login required")
	}
	items := make(map[string]int64, len(notificationCategories)+1)
	for _, category := range notificationCategories {
		items[category] = 0
	}
	counts, err := s.repo.CountUnreadNotificationsByType(user.ID)
	if err != nil {
		return UnreadCountsDTO{}, err
	}
	var total int64
	for _, count := range counts {
		items[categoryForType(count.Type)] += count.Count
		total += count.Count
	}
	dmCount, err := s.repo.CountUnreadDM(user.ID)
	if err != nil {
		return UnreadCountsDTO{}, err
	}
	items["dm"] = dmCount
	total += dmCount
	return UnreadCountsDTO{Total: total, Items: items}, nil
}

func (s *Service) CountSiteUnread(userID uuid.UUID) (int64, error) {
	counts, err := s.GetUnreadCounts(authctx.CurrentUser{ID: userID})
	if err != nil {
		return 0, err
	}
	return counts.Total, nil
}

func (s *Service) MarkRead(user authctx.CurrentUser, notificationID uuid.UUID) error {
	if user.ID == uuid.Nil {
		return apperr.Unauthorized("Login required")
	}
	if notificationID == uuid.Nil {
		return apperr.BadRequest("validation.invalid_request", "notification_id is required")
	}
	updated, err := s.repo.MarkRead(user.ID, notificationID, time.Now())
	if err != nil {
		return err
	}
	if !updated {
		return apperr.NotFound("notification.not_found", "Notification not found")
	}
	return nil
}

func (s *Service) MarkAllRead(user authctx.CurrentUser, query ListQuery) error {
	if user.ID == uuid.Nil {
		return apperr.Unauthorized("Login required")
	}
	return s.repo.MarkAllRead(user.ID, normalizeListQuery(query), time.Now())
}

func (s *Service) SavePreferences(user authctx.CurrentUser, input SavePreferencesInput) ([]model.NotificationPreference, error) {
	if user.ID == uuid.Nil {
		return nil, apperr.Unauthorized("Login required")
	}
	if len(input.Items) == 0 || len(input.Items) > maxNotificationPreferences {
		return nil, apperr.BadRequest("notification.invalid_preference", "Too many notification preferences")
	}
	items := make([]model.NotificationPreference, 0, len(input.Items))
	seen := make(map[string]struct{}, len(input.Items))
	for _, item := range input.Items {
		category := strings.TrimSpace(item.Category)
		eventType := strings.TrimSpace(item.EventType)
		if !validNotificationCategory(category) || !validNotificationType(eventType) || category != categoryForType(eventType) || len(eventType) > maxNotificationEventType {
			return nil, apperr.BadRequest("notification.invalid_preference", "Notification preference is invalid")
		}
		if _, exists := seen[eventType]; exists {
			continue
		}
		seen[eventType] = struct{}{}
		items = append(items, model.NotificationPreference{Category: category, EventType: eventType, Enabled: item.Enabled})
	}
	if len(items) == 0 {
		return nil, apperr.BadRequest("notification.invalid_preference", "Notification preference is invalid")
	}
	if err := s.repo.SavePreferences(user.ID, items); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *Service) ListPreferences(user authctx.CurrentUser) ([]model.NotificationPreference, error) {
	if user.ID == uuid.Nil {
		return nil, apperr.Unauthorized("Login required")
	}
	return s.repo.ListPreferences(user.ID)
}

func (s *Service) CreateMute(user authctx.CurrentUser, input CreateMuteInput) (model.NotificationMute, error) {
	if user.ID == uuid.Nil {
		return model.NotificationMute{}, apperr.Unauthorized("Login required")
	}
	input.SourceType = strings.TrimSpace(input.SourceType)
	input.Reason = strings.TrimSpace(input.Reason)
	if input.SourceType == "" || len(input.SourceType) > maxNotificationSourceType || len(input.Reason) > maxNotificationMuteReason || input.SourceID == uuid.Nil {
		return model.NotificationMute{}, apperr.BadRequest("notification.invalid_mute", "Notification source is invalid")
	}
	mute := model.NotificationMute{UserID: user.ID, SourceType: input.SourceType, SourceID: input.SourceID, Reason: input.Reason}
	if err := s.repo.CreateMute(&mute); err != nil {
		return model.NotificationMute{}, err
	}
	return mute, nil
}

func validAnnouncementPath(path string) bool {
	return path == "" || (strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//"))
}

func notificationMetaString(meta model.NotificationMeta, key string) string {
	value, ok := meta[key].(string)
	if !ok {
		return ""
	}
	return value
}

func validNotificationCategory(category string) bool {
	for _, candidate := range notificationCategories {
		if category == candidate {
			return true
		}
	}
	return false
}

func validNotificationType(notificationType string) bool {
	if notificationType == announcementNotificationType {
		return true
	}
	for _, candidate := range knownNotificationTypes {
		if notificationType == candidate {
			return true
		}
	}
	return false
}

// normalizeListQuery gives an exact notification type precedence over a category.
func normalizeListQuery(query ListQuery) ListQuery {
	query.Type = strings.TrimSpace(query.Type)
	query.Category = strings.TrimSpace(query.Category)
	if query.Type != "" {
		query.Category = ""
	}
	return query
}

func ToDTO(notification model.Notification) NotificationDTO {
	dto := NotificationDTO{
		ID:         notification.ID.String(),
		Type:       notification.Type,
		Category:   categoryForType(notification.Type),
		SourceType: notification.SourceType,
		SourceID:   notification.SourceID.String(),
		Meta:       notification.Meta,
		ReadAt:     notification.ReadAt,
		CreatedAt:  notification.CreatedAt,
	}
	if notification.Actor != nil {
		dto.Actor = &ActorDTO{
			ID:          notification.Actor.UUID.String(),
			Username:    notification.Actor.Username,
			DisplayName: notification.Actor.DisplayName,
			AvatarURL:   notification.Actor.AvatarURL,
		}
	}
	return dto
}

func (s *Service) PushConfig(user authctx.CurrentUser) (PushConfigDTO, error) {
	if user.ID == uuid.Nil {
		return PushConfigDTO{}, apperr.Unauthorized("Login required")
	}
	count, err := s.repo.CountPushSubscriptions(user.ID)
	if err != nil {
		return PushConfigDTO{}, err
	}
	return PushConfigDTO{
		Enabled:           s.pushDispatcher != nil && s.pushDispatcher.Enabled(),
		PublicKey:         s.pushDispatcher.PublicKey(),
		SubscriptionCount: count,
	}, nil
}

func (s *Service) SavePushSubscription(user authctx.CurrentUser, input PushSubscriptionInput, userAgent string) (PushSubscriptionDTO, error) {
	if user.ID == uuid.Nil {
		return PushSubscriptionDTO{}, apperr.Unauthorized("Login required")
	}
	if s.pushDispatcher == nil || !s.pushDispatcher.Enabled() {
		return PushSubscriptionDTO{}, apperr.BadRequest("notification.push_disabled", "浏览器推送当前不可用")
	}
	endpoint := strings.TrimSpace(input.Endpoint)
	p256dh := strings.TrimSpace(input.Keys.P256DH)
	auth := strings.TrimSpace(input.Keys.Auth)
	if err := webpush.ValidateSubscription(webpush.Subscription{Endpoint: endpoint, P256DH: p256dh, Auth: auth}); err != nil {
		return PushSubscriptionDTO{}, apperr.BadRequest("notification.invalid_push_subscription", "推送订阅信息无效")
	}
	ua := strings.TrimSpace(input.UserAgent)
	if ua == "" {
		ua = strings.TrimSpace(userAgent)
	}
	if len([]rune(ua)) > 250 {
		ua = string([]rune(ua)[:250])
	}
	sub := model.PushSubscription{
		UserID:    user.ID,
		Endpoint:  endpoint,
		P256DH:    p256dh,
		Auth:      auth,
		UserAgent: ua,
	}
	if err := s.repo.UpsertPushSubscription(&sub, maxPushSubscriptionsPerUser); err != nil {
		return PushSubscriptionDTO{}, err
	}
	return PushSubscriptionDTO{
		ID:        sub.ID.String(),
		Endpoint:  sub.Endpoint,
		UserAgent: sub.UserAgent,
		CreatedAt: sub.CreatedAt,
	}, nil
}

func (s *Service) DeletePushSubscription(user authctx.CurrentUser, endpoint string) error {
	if user.ID == uuid.Nil {
		return apperr.Unauthorized("Login required")
	}
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return apperr.BadRequest("validation.invalid_request", "endpoint is required")
	}
	if _, err := s.repo.DeletePushSubscription(user.ID, endpoint); err != nil {
		return err
	}
	return nil
}

func (s *Service) SendTestPush(ctx context.Context, user authctx.CurrentUser) (PushTestResultDTO, error) {
	if user.ID == uuid.Nil {
		return PushTestResultDTO{}, apperr.Unauthorized("Login required")
	}
	if s.pushDispatcher == nil || !s.pushDispatcher.Enabled() {
		return PushTestResultDTO{}, apperr.BadRequest("notification.push_disabled", "浏览器推送当前不可用")
	}
	s.testPushMu.Lock()
	if s.testPushLast == nil {
		s.testPushLast = make(map[uuid.UUID]time.Time)
	}
	if last, ok := s.testPushLast[user.ID]; ok && time.Since(last) < 30*time.Second {
		s.testPushMu.Unlock()
		return PushTestResultDTO{}, apperr.New(http.StatusTooManyRequests, "notification.push_test_rate_limited", "操作过于频繁，请稍后再试", nil)
	}
	s.testPushLast[user.ID] = time.Now()
	s.testPushMu.Unlock()

	sent, failed, expired, err := s.pushDispatcher.SendTest(ctx, user.ID)
	if err != nil {
		return PushTestResultDTO{}, err
	}
	return PushTestResultDTO{Sent: sent, Failed: failed, Expired: expired}, nil
}

func (s *Service) GetDigestPreference(user authctx.CurrentUser) (DigestPreferenceDTO, error) {
	if user.ID == uuid.Nil {
		return DigestPreferenceDTO{}, apperr.Unauthorized("Login required")
	}
	pref, err := s.repo.GetDigestPreference(user.ID)
	if err != nil {
		return DigestPreferenceDTO{}, err
	}
	return DigestPreferenceDTO{
		Frequency:       pref.Frequency,
		EmailConfigured: s.emailConfigured,
	}, nil
}

func (s *Service) SaveDigestPreference(user authctx.CurrentUser, input SaveDigestPreferenceInput) (DigestPreferenceDTO, error) {
	if user.ID == uuid.Nil {
		return DigestPreferenceDTO{}, apperr.Unauthorized("Login required")
	}
	freq := strings.ToLower(strings.TrimSpace(input.Frequency))
	if freq != model.DigestFrequencyOff && freq != model.DigestFrequencyDaily && freq != model.DigestFrequencyWeekly {
		return DigestPreferenceDTO{}, apperr.BadRequest("notification.invalid_digest_frequency", "请选择有效的摘要频率")
	}
	pref, err := s.repo.SaveDigestPreference(user.ID, freq)
	if err != nil {
		return DigestPreferenceDTO{}, err
	}
	return DigestPreferenceDTO{
		Frequency:       pref.Frequency,
		EmailConfigured: s.emailConfigured,
	}, nil
}
