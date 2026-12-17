package model

import (
	"time"

	"github.com/google/uuid"
)

type ShortNote struct {
	Base
	UserID              uuid.UUID        `json:"user_id" gorm:"type:uuid;not null;index"`
	User                *User            `json:"user,omitempty" gorm:"foreignKey:UserID;references:UUID"`
	Content             string           `json:"content" gorm:"type:text;not null"`
	MediaAttachmentType *string          `json:"media_attachment_type,omitempty" gorm:"type:varchar(32)"`
	MediaAttachmentID   *uuid.UUID       `json:"media_attachment_id,omitempty" gorm:"type:uuid;index"`
	Media               []ShortNoteMedia `json:"media,omitempty" gorm:"foreignKey:ShortNoteID"`
}

func (ShortNote) TableName() string { return "short_notes" }

type ShortNoteMedia struct {
	Base
	ShortNoteID uuid.UUID `json:"short_note_id" gorm:"type:uuid;not null;index"`
	URL         string    `json:"url" gorm:"type:text;not null"`
	Position    int       `json:"position" gorm:"not null"`
}

func (ShortNoteMedia) TableName() string { return "short_note_media" }

type ShortNoteVote struct {
	Base
	ShortNoteID uuid.UUID `json:"short_note_id" gorm:"type:uuid;not null;index;uniqueIndex:idx_short_note_votes_note_user,priority:1,where:deleted_at IS NULL"`
	UserID      uuid.UUID `json:"user_id" gorm:"type:uuid;not null;index;uniqueIndex:idx_short_note_votes_note_user,priority:2,where:deleted_at IS NULL"`
	Direction   string    `json:"direction" gorm:"type:varchar(4);not null;check:chk_short_note_votes_direction,direction IN ('up','down')"`
}

func (ShortNoteVote) TableName() string { return "short_note_votes" }

type ShortNoteRead struct {
	UserID      uuid.UUID `json:"user_id" gorm:"type:uuid;not null;primaryKey;index"`
	ShortNoteID uuid.UUID `json:"short_note_id" gorm:"type:uuid;not null;primaryKey;index"`
	ReadAt      time.Time `json:"read_at"`
}

func (ShortNoteRead) TableName() string { return "short_note_reads" }

// ShortNoteTag 短笺话题关联表（从正文 #话题 自动提取建立索引）
type ShortNoteTag struct {
	ShortNoteID uuid.UUID `json:"short_note_id" gorm:"type:uuid;not null;primaryKey;index"`
	Name        string    `json:"name" gorm:"type:varchar(48);not null;primaryKey;index"`
	CreatedAt   time.Time `json:"created_at" gorm:"index"`
}

func (ShortNoteTag) TableName() string { return "short_note_tags" }

// ShortNoteReport 短笺举报记录表
type ShortNoteReport struct {
	Base
	ShortNoteID uuid.UUID  `json:"short_note_id" gorm:"type:uuid;not null;index;uniqueIndex:uq_short_note_report_user,priority:1"`
	ReporterID  uuid.UUID  `json:"reporter_id" gorm:"type:uuid;not null;index;uniqueIndex:uq_short_note_report_user,priority:2"`
	Reason      string     `json:"reason" gorm:"type:varchar(64);not null"`
	Note        string     `json:"note" gorm:"type:text;not null;default:''"`
	Status      string     `json:"status" gorm:"type:varchar(32);not null;default:'pending';index"`
	ReviewerID  *uuid.UUID `json:"reviewer_id,omitempty" gorm:"type:uuid"`
	ReviewedAt  *time.Time `json:"reviewed_at,omitempty"`
}

func (ShortNoteReport) TableName() string { return "short_note_reports" }
