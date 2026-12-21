package model

import (
	"time"

	"github.com/google/uuid"
)

const (
	DigestFrequencyOff    = "off"
	DigestFrequencyDaily  = "daily"
	DigestFrequencyWeekly = "weekly"
)

// PushSubscription stores a user's Web Push subscription endpoint and RFC 8291 keys.
type PushSubscription struct {
	ID            uuid.UUID  `json:"id" gorm:"type:uuid;default:gen_random_uuid();primaryKey"`
	UserID        uuid.UUID  `json:"-" gorm:"type:uuid;not null;index:idx_push_subscriptions_user"`
	Endpoint      string     `json:"endpoint" gorm:"type:text;not null;uniqueIndex:idx_push_subscriptions_endpoint"`
	P256DH        string     `json:"-" gorm:"column:p256dh;type:varchar(128);not null"`
	Auth          string     `json:"-" gorm:"type:varchar(64);not null"`
	UserAgent     string     `json:"user_agent,omitempty" gorm:"type:varchar(255);not null;default:''"`
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	FailureCount  int        `json:"failure_count" gorm:"not null;default:0"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func (PushSubscription) TableName() string { return "push_subscriptions" }

// NotificationDigestPreference stores a user's scheduled email digest preference.
type NotificationDigestPreference struct {
	UserID    uuid.UUID `json:"-" gorm:"type:uuid;primaryKey"`
	Frequency string    `json:"frequency" gorm:"type:varchar(16);not null;default:'off'"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (NotificationDigestPreference) TableName() string { return "notification_digest_preferences" }

// NotificationDigestRun records idempotent scheduled digest delivery attempts per user and time window.
type NotificationDigestRun struct {
	ID                uuid.UUID  `json:"id" gorm:"type:uuid;default:gen_random_uuid();primaryKey"`
	UserID            uuid.UUID  `json:"-" gorm:"type:uuid;not null;uniqueIndex:idx_notif_digest_run_window,priority:1"`
	Period            string     `json:"period" gorm:"type:varchar(16);not null;uniqueIndex:idx_notif_digest_run_window,priority:2"`
	WindowKey         string     `json:"window_key" gorm:"type:varchar(32);not null;uniqueIndex:idx_notif_digest_run_window,priority:3"`
	Status            string     `json:"status" gorm:"type:varchar(24);not null;index:idx_notif_digest_run_status"`
	Attempts          int        `json:"attempts" gorm:"not null;default:0"`
	FirstAttemptAt    *time.Time `json:"first_attempt_at,omitempty"`
	NextAttemptAt     time.Time  `json:"next_attempt_at" gorm:"not null;index:idx_notif_digest_run_status"`
	LeaseToken        string     `json:"-" gorm:"type:varchar(64);not null;default:''"`
	LeaseUntil        *time.Time `json:"lease_until,omitempty"`
	SentAt            *time.Time `json:"sent_at,omitempty"`
	RecipientEmail    string     `json:"-" gorm:"type:varchar(255);not null;default:''"`
	NotificationCount int        `json:"notification_count" gorm:"not null;default:0"`
	PostCount         int        `json:"post_count" gorm:"not null;default:0"`
	LastError         string     `json:"last_error,omitempty" gorm:"type:varchar(500);not null;default:''"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

func (NotificationDigestRun) TableName() string { return "notification_digest_runs" }
