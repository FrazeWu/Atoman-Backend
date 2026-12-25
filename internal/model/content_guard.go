package model

import (
	"time"

	"github.com/google/uuid"
)

// ContentGuardRule is one keyword rule applied to user-written content.
type ContentGuardRule struct {
	Base
	Pattern   string     `json:"pattern" gorm:"type:text;not null"`
	MatchType string     `json:"match_type" gorm:"type:varchar(16);not null;default:'literal'"`
	Level     string     `json:"level" gorm:"type:varchar(16);not null;default:'review';index"`
	Scope     string     `json:"scope" gorm:"type:varchar(16);not null;default:'all';index"`
	Enabled   bool       `json:"enabled" gorm:"not null;default:true;index"`
	HitCount  int64      `json:"hit_count" gorm:"not null;default:0"`
	CreatedBy *uuid.UUID `json:"created_by,omitempty" gorm:"type:uuid"`
}

func (ContentGuardRule) TableName() string { return "content_guard_rules" }

// ContentGuardFlag records content that matched a "review" rule and waits in the moderation queue.
type ContentGuardFlag struct {
	Base
	Scope      string     `json:"scope" gorm:"type:varchar(16);not null"`
	TargetType string     `json:"target_type" gorm:"type:varchar(32);not null;index:idx_content_guard_flag_target,priority:1"`
	TargetID   uuid.UUID  `json:"target_id" gorm:"type:uuid;not null;index:idx_content_guard_flag_target,priority:2"`
	RuleID     uuid.UUID  `json:"rule_id" gorm:"type:uuid;not null"`
	UserID     uuid.UUID  `json:"user_id" gorm:"type:uuid;not null;index"`
	Snapshot   string     `json:"snapshot" gorm:"type:text;not null;default:''"`
	Status     string     `json:"status" gorm:"type:varchar(16);not null;default:'pending';index"`
	ReviewerID *uuid.UUID `json:"reviewer_id,omitempty" gorm:"type:uuid"`
	ReviewNote string     `json:"review_note" gorm:"type:text;not null;default:''"`
	ReviewedAt *time.Time `json:"reviewed_at,omitempty"`
}

func (ContentGuardFlag) TableName() string { return "content_guard_flags" }
