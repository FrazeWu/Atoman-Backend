package model

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// FeedItemSummary 是按条目共享的摘要，不按用户存储。
// 条目正文变化后 SourceHash 改变，旧摘要不再被读取。
type FeedItemSummary struct {
	ID         uuid.UUID       `json:"id" gorm:"type:uuid;primaryKey"`
	FeedItemID uuid.UUID       `json:"feed_item_id" gorm:"type:uuid;not null;uniqueIndex:idx_feed_item_summaries_unique,priority:1"`
	Kind       string          `json:"kind" gorm:"type:varchar(16);not null;uniqueIndex:idx_feed_item_summaries_unique,priority:2"` // short | keypoints
	Content    json.RawMessage `json:"content" gorm:"type:jsonb;not null" swaggertype:"object"`
	Model      string          `json:"model" gorm:"type:varchar(64);not null"`
	SourceHash string          `json:"source_hash" gorm:"type:varchar(64);not null;uniqueIndex:idx_feed_item_summaries_unique,priority:3"`
	CreatedAt  time.Time       `json:"created_at"`
}

func (FeedItemSummary) TableName() string { return "feed_item_summaries" }

func (s *FeedItemSummary) BeforeCreate(*gorm.DB) error {
	if s.ID == uuid.Nil {
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		s.ID = id
	}
	return nil
}
