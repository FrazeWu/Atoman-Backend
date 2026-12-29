package model

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// NewsletterInbox 状态。
const (
	NewsletterInboxActive   = "active"
	NewsletterInboxDisabled = "disabled"
)

// NewsletterInbox 是用户用来订阅 newsletter 的专属收件地址。
// 每个用户同一时间只有一个 active 地址，重置后旧地址停用。
type NewsletterInbox struct {
	ID        uuid.UUID `json:"id" gorm:"type:uuid;primaryKey"`
	UserID    uuid.UUID `json:"user_id" gorm:"type:uuid;not null;index;uniqueIndex:idx_newsletter_inboxes_user_active,where:status = 'active'"`
	Address   string    `json:"address" gorm:"type:varchar(160);not null;uniqueIndex"`
	Status    string    `json:"status" gorm:"type:varchar(16);not null;default:'active'"`
	CreatedAt time.Time `json:"created_at"`
}

func (NewsletterInbox) TableName() string { return "newsletter_inboxes" }

func (n *NewsletterInbox) BeforeCreate(*gorm.DB) error {
	if n.ID == uuid.Nil {
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		n.ID = id
	}
	return nil
}

// NewsletterSender 记录每个 newsletter 来源最近一封邮件里的退订链接（List-Unsubscribe），
// 供用户自己打开退订。只存 https 链接。
type NewsletterSender struct {
	FeedSourceID   uuid.UUID `json:"feed_source_id" gorm:"type:uuid;primaryKey"`
	UnsubscribeURL string    `json:"unsubscribe_url" gorm:"type:text;not null;default:''"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (NewsletterSender) TableName() string { return "newsletter_senders" }
