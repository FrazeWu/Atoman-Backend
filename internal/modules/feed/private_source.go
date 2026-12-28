package feed

import (
	"atoman/internal/model"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// privateItemBlocked 判断条目是否属于私有来源（如 newsletter），且 viewer 不是该来源的订阅者。
// viewer 为 uuid.Nil（未登录）时，私有来源的条目一律视为不可见。
func privateItemBlocked(db *gorm.DB, itemID, viewer uuid.UUID) (bool, error) {
	var count int64
	err := db.Table("feed_items").
		Joins("JOIN feed_sources ON feed_sources.id = feed_items.feed_source_id").
		Where("feed_items.id = ? AND feed_sources.source_type = ?", itemID, model.SourceTypeNewsletter).
		Where("NOT EXISTS (SELECT 1 FROM subscriptions s WHERE s.feed_source_id = feed_sources.id AND s.user_id = ? AND s.deleted_at IS NULL)", viewer).
		Count(&count).Error
	return count > 0, err
}
