package model

import (
	"time"

	"github.com/google/uuid"
)

// CommunityGuideline is one version of a community guideline. Older versions stay in the table.
type CommunityGuideline struct {
	Base
	Slug        string     `json:"slug" gorm:"type:varchar(64);not null;uniqueIndex:idx_guideline_slug_version,priority:1"`
	Title       string     `json:"title" gorm:"type:varchar(200);not null"`
	BodyMD      string     `json:"body_md" gorm:"column:body_md;type:text;not null"`
	Version     int        `json:"version" gorm:"not null;uniqueIndex:idx_guideline_slug_version,priority:2"`
	EffectiveAt time.Time  `json:"effective_at" gorm:"not null;index"`
	CreatedBy   *uuid.UUID `json:"-" gorm:"type:uuid"`
}

func (CommunityGuideline) TableName() string { return "community_guidelines" }

// ModerationPublicLog is the anonymous, public record of a moderation decision.
// It holds no user, no content id and no content text.
type ModerationPublicLog struct {
	Base
	TargetType    string `json:"target_type" gorm:"type:varchar(32);not null"`
	GuidelineSlug string `json:"guideline_slug" gorm:"type:varchar(64);not null;default:''"`
	Action        string `json:"action" gorm:"type:varchar(16);not null"`
}

func (ModerationPublicLog) TableName() string { return "moderation_public_log" }
