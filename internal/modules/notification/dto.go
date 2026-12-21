package notification

import (
	"time"

	"atoman/internal/model"

	"github.com/google/uuid"
)

type ListQuery struct {
	Page     int    `json:"page" form:"page"`
	PageSize int    `json:"page_size" form:"page_size"`
	Type     string `json:"type" form:"type"`
	Category string `json:"category" form:"category"`
}

type PreferenceInput struct {
	Category  string `json:"category" binding:"required"`
	EventType string `json:"event_type" binding:"required"`
	Enabled   bool   `json:"enabled"`
}

type SavePreferencesInput struct {
	Items []PreferenceInput `json:"items" binding:"required,min=1,dive"`
}

type CreateMuteInput struct {
	SourceType string    `json:"source_type" binding:"required"`
	SourceID   uuid.UUID `json:"source_id" binding:"required"`
	Reason     string    `json:"reason"`
}

type PublishAnnouncementInput struct {
	Title string `json:"title" binding:"required"`
	Body  string `json:"body" binding:"required"`
	Path  string `json:"path"`
}

type PublishAnnouncementResponse struct {
	Delivered int `json:"delivered"`
}

type ListAnnouncementsQuery struct {
	Page     int    `json:"page" form:"page"`
	PageSize int    `json:"page_size" form:"page_size"`
	Search   string `json:"search" form:"search"`
	Status   string `json:"status" form:"status"`
}

type AnnouncementDTO struct {
	SourceID    string    `json:"source_id"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	Path        string    `json:"path,omitempty"`
	PublishedAt time.Time `json:"published_at"`
	Delivered   int64     `json:"delivered"`
	Status      string    `json:"status"`
	Actor       *ActorDTO `json:"actor,omitempty"`
}

type NotificationDTO struct {
	ID         string                 `json:"id"`
	Type       string                 `json:"type"`
	Category   string                 `json:"category"`
	SourceType string                 `json:"source_type"`
	SourceID   string                 `json:"source_id"`
	Meta       model.NotificationMeta `json:"meta"`
	ReadAt     *time.Time             `json:"read_at,omitempty"`
	CreatedAt  time.Time              `json:"created_at"`
	Actor      *ActorDTO              `json:"actor,omitempty"`
}

type UnreadCountsDTO struct {
	Total int64            `json:"total" example:"8"`
	Items map[string]int64 `json:"items"`
}

type UnreadCountsResponse struct {
	Data UnreadCountsDTO `json:"data"`
}

type ActorDTO struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	AvatarURL   string `json:"avatar_url"`
}

type PushConfigDTO struct {
	Enabled           bool   `json:"enabled"`
	PublicKey         string `json:"public_key,omitempty"`
	SubscriptionCount int64  `json:"subscription_count"`
}

type PushKeysInput struct {
	P256DH string `json:"p256dh" binding:"required"`
	Auth   string `json:"auth" binding:"required"`
}

type PushSubscriptionInput struct {
	Endpoint  string        `json:"endpoint" binding:"required"`
	Keys      PushKeysInput `json:"keys" binding:"required"`
	UserAgent string        `json:"user_agent"`
}

type DeletePushSubscriptionInput struct {
	Endpoint string `json:"endpoint" binding:"required"`
}

type PushSubscriptionDTO struct {
	ID        string    `json:"id"`
	Endpoint  string    `json:"endpoint"`
	UserAgent string    `json:"user_agent,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type PushTestResultDTO struct {
	Sent    int `json:"sent"`
	Failed  int `json:"failed"`
	Expired int `json:"expired"`
}

type DigestPreferenceDTO struct {
	Frequency       string `json:"frequency"`
	EmailConfigured bool   `json:"email_configured"`
}

type SaveDigestPreferenceInput struct {
	Frequency string `json:"frequency" binding:"required"`
}
