package model

import (
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"
)

type AuthSession struct {
	ID          uuid.UUID `json:"id" gorm:"type:uuid;primaryKey"`
	UserID      uuid.UUID `json:"user_id" gorm:"type:uuid;not null;index"`
	AuthVersion uint      `json:"-" gorm:"not null;default:0"`
	TokenHash   string    `json:"-" gorm:"size:64;not null;uniqueIndex"`
	CSRFHash    string    `json:"-" gorm:"size:64;not null;default:''"`
	Kind        string    `json:"kind" gorm:"size:16;not null;index"`
	UserAgent   string    `json:"-" gorm:"size:512;not null;default:''"`
	IPAddress   string    `json:"-" gorm:"size:45;not null;default:''"`
	IPPrefix    string    `json:"-" gorm:"size:64;not null;default:''"`
	// Scopes, Name and TokenPrefix are only set for personal access tokens.
	Scopes       pq.StringArray `json:"-" gorm:"type:text[];not null;default:'{}'" swaggertype:"array,string"`
	Name         string         `json:"-" gorm:"size:64;not null;default:''"`
	TokenPrefix  string         `json:"-" gorm:"size:12;not null;default:''"`
	LastActiveAt time.Time      `json:"last_active_at" gorm:"not null;index"`
	ExpiresAt    time.Time      `json:"expires_at" gorm:"not null;index"`
	RevokedAt    *time.Time     `json:"revoked_at" gorm:"index"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

func (AuthSession) TableName() string {
	return "auth_sessions"
}

func (session *AuthSession) BeforeCreate(tx *gorm.DB) error {
	if session.ID != uuid.Nil {
		return nil
	}
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	session.ID = id
	return nil
}
