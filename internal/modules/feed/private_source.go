package feed

import (
	"atoman/internal/model"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// privateItemBlocked 判断条目是否属于私有来源，且 viewer 无权查看。
// newsletter 只对订阅者可见；saved_page 只对所有者（feed_sources.source_id）可见，订阅关系不授予访问。
// viewer 为 uuid.Nil（未登录）时，私有来源的条目一律视为不可见。
func privateItemBlocked(db *gorm.DB, itemID, viewer uuid.UUID) (bool, error) {
	var count int64
	err := db.Table("feed_items").
		Joins("JOIN feed_sources ON feed_sources.id = feed_items.feed_source_id").
		Where("feed_items.id = ? AND feed_sources.source_type IN ?", itemID, model.PrivateSourceTypes()).
		Where("NOT ("+privateSourceViewableSQL+")", model.SourceTypeNewsletter, viewer, model.SourceTypeSavedPage, viewer).
		Count(&count).Error
	return count > 0, err
}

// privateSourceViewableSQL 是 viewer 可查看某个私有来源的条件，参数依次为
// newsletter 类型、viewer、saved_page 类型、viewer。
const privateSourceViewableSQL = `(feed_sources.source_type = ? AND EXISTS (SELECT 1 FROM subscriptions s WHERE s.feed_source_id = feed_sources.id AND s.user_id = ? AND s.deleted_at IS NULL))
	OR (feed_sources.source_type = ? AND COALESCE(feed_sources.source_id = ?, FALSE))`

// FeedItemReadable 判断 viewer 能否读取条目：条目和来源都存在且未隐藏，私有来源时 viewer 有权查看。
// 供其他模块（如摘录）在引用 feed_item 前做同样的可见性检查。
func FeedItemReadable(db *gorm.DB, itemID, viewer uuid.UUID) (bool, error) {
	var count int64
	if err := db.Table("feed_items").
		Joins("JOIN feed_sources ON feed_sources.id = feed_items.feed_source_id").
		Where("feed_items.id = ? AND feed_items.deleted_at IS NULL AND feed_sources.deleted_at IS NULL AND feed_sources.hidden = ?", itemID, false).
		Count(&count).Error; err != nil || count == 0 {
		return false, err
	}
	blocked, err := privateItemBlocked(db, itemID, viewer)
	return !blocked, err
}
