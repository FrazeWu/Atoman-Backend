package migrations

import (
	"fmt"

	"gorm.io/gorm"
)

// RunContentProgressChannelNullableMigration 放宽 content_progress.channel_id：订阅文章没有频道。
// 只放宽约束，不改动已有数据；重复执行无副作用。
func RunContentProgressChannelNullableMigration(db *gorm.DB) error {
	if !db.Migrator().HasTable("content_progress") {
		return nil
	}
	if err := db.Exec("ALTER TABLE content_progress ALTER COLUMN channel_id DROP NOT NULL").Error; err != nil {
		return fmt.Errorf("allow content_progress.channel_id to be null: %w", err)
	}
	return nil
}
