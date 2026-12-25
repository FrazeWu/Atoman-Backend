package model

import (
	"time"

	"github.com/google/uuid"
)

const (
	ModerationAppealPending  = "pending"
	ModerationAppealApproved = "approved"
	ModerationAppealRejected = "rejected"
)

// ModerationAppeal is an author's appeal against a moderation decision on their own content.
// Blog posts and books keep their own appeal tables and are adapted into the same queue.
type ModerationAppeal struct {
	Base
	Kind        string     `json:"kind" gorm:"type:varchar(32);not null;index;uniqueIndex:uq_moderation_appeal_pending,priority:1,where:status = 'pending' AND deleted_at IS NULL"`
	TargetType  string     `json:"target_type" gorm:"type:varchar(32);not null"`
	TargetID    uuid.UUID  `json:"target_id" gorm:"type:uuid;not null;index;uniqueIndex:uq_moderation_appeal_pending,priority:2,where:status = 'pending' AND deleted_at IS NULL"`
	AppellantID uuid.UUID  `json:"appellant_id" gorm:"type:uuid;not null;index;uniqueIndex:uq_moderation_appeal_pending,priority:3,where:status = 'pending' AND deleted_at IS NULL"`
	Body        string     `json:"body" gorm:"type:text;not null"`
	Status      string     `json:"status" gorm:"type:varchar(16);not null;default:'pending';index"`
	ReviewerID  *uuid.UUID `json:"reviewer_id,omitempty" gorm:"type:uuid"`
	ReviewNote  string     `json:"review_note" gorm:"type:text;not null;default:''"`
	ReviewedAt  *time.Time `json:"reviewed_at,omitempty"`
}

func (ModerationAppeal) TableName() string { return "moderation_appeals" }
