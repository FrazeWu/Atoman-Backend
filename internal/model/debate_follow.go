package model

import "github.com/google/uuid"

// DebateFollow records that a user wants in-site updates for a debate.
// Rows are hard-deleted on unfollow so the unique index never blocks re-following.
type DebateFollow struct {
	Base
	UserID   uuid.UUID `json:"user_id" gorm:"type:uuid;not null;uniqueIndex:idx_debate_follow_user_debate,priority:1"`
	DebateID uuid.UUID `json:"debate_id" gorm:"type:uuid;not null;uniqueIndex:idx_debate_follow_user_debate,priority:2;index"`
}

func (DebateFollow) TableName() string { return "debate_follows" }
