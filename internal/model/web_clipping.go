package model

import "github.com/google/uuid"

// WebClipping 是用户从网页或订阅文章里划线保存的摘录，只对本人可见。
// 网页内容会变，所以不存锚点，只存原文和前后少量上下文用于重新定位。
type WebClipping struct {
	Base
	UserID     uuid.UUID  `json:"-" gorm:"type:uuid;not null;index"`
	FeedItemID *uuid.UUID `json:"feed_item_id" gorm:"type:uuid;index"`
	PageURL    string     `json:"page_url" gorm:"type:text;not null;default:''"`
	PageTitle  string     `json:"page_title" gorm:"type:text;not null;default:''"`
	Quote      string     `json:"quote" gorm:"type:text;not null"`
	Prefix     string     `json:"prefix" gorm:"type:text;not null;default:''"`
	Suffix     string     `json:"suffix" gorm:"type:text;not null;default:''"`
	Note       string     `json:"note" gorm:"type:text;not null;default:''"`
	Color      string     `json:"color" gorm:"not null;default:'';check:chk_web_clipping_color,color IN ('','yellow','green','blue','pink')"`
	Version    int64      `json:"version" gorm:"not null;default:1"`
}

func (WebClipping) TableName() string { return "web_clippings" }
