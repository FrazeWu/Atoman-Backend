package model

import (
	"time"

	"github.com/google/uuid"
)

// ContentReport stores user moderation reports across debate topics, videos,
// podcast episodes, and music catalog entries or playlists.
type ContentReport struct {
	Base
	TargetType     string     `json:"target_type" gorm:"type:varchar(32);not null;index;uniqueIndex:uq_content_report_user,priority:1"`
	TargetID       uuid.UUID  `json:"target_id" gorm:"type:uuid;not null;index;uniqueIndex:uq_content_report_user,priority:2"`
	ReporterID     uuid.UUID  `json:"reporter_id" gorm:"type:uuid;not null;index;uniqueIndex:uq_content_report_user,priority:3"`
	Reason         string     `json:"reason" gorm:"type:varchar(64);not null"`
	Note           string     `json:"note" gorm:"type:text;not null;default:''"`
	Status         string     `json:"status" gorm:"type:varchar(32);not null;default:'pending';index"`
	ReviewerID     *uuid.UUID `json:"reviewer_id,omitempty" gorm:"type:uuid;index"`
	ReviewedAt     *time.Time `json:"reviewed_at,omitempty"`
	ResolutionNote string     `json:"resolution_note,omitempty" gorm:"type:text;not null;default:''"`
}

func (ContentReport) TableName() string { return "content_reports" }
