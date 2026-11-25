package main

import (
	"log"

	"atoman/internal/model"
	timelinecore "atoman/internal/timeline"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func runStartupMaintenance(db *gorm.DB) error {
	db.Exec(`INSERT INTO site_settings (key, value, description, updated_at)
VALUES ('forum.solved_auto_threshold', '10', '回复点赞数达到该值时自动标记为解决方案', NOW())
ON CONFLICT (key) DO NOTHING`)
	db.Exec(`INSERT INTO site_settings (key, value, description, updated_at)
VALUES ('site.module_access', '{"modules":{"feed":{"visible":true,"features":{"subscription.manage":true}},"music":{"visible":true,"features":{"music.submit":true,"music.review":true}},"blog":{"visible":true,"features":{"post.create":true,"channel.manage":true}},"books":{"visible":true,"features":{"books.submit":true,"books.review":true,"books.publish_asset":true}},"forum":{"visible":true,"features":{"topic.create":true,"category.request":true}},"debate":{"visible":true,"features":{"debate.create":true,"debate.edit":true}},"timeline":{"visible":true,"features":{"timeline.edit":true}},"podcast":{"visible":true,"features":{"podcast.publish":true}},"video":{"visible":true,"features":{"video.publish":true}}}}', '模块可见性与功能开放配置', NOW())
ON CONFLICT (key) DO NOTHING`)

	log.Println("Running blog channel field backfill...")
	backfillBlogChannelFields(db)
	log.Println("Running external RSS full text enablement backfill...")
	backfillExternalRSSFullTextEnabled(db)
	log.Println("Running internal RSS feed source backfill...")
	backfillInternalRSSFeedSources(db)
	ensureSoftDeleteColumns(db)
	if err := bootstrapOwnerFromEnv(db); err != nil {
		return err
	}
	var firstUser model.User
	curatorID := uuid.Nil
	if err := db.Order("created_at ASC").First(&firstUser).Error; err == nil {
		curatorID = firstUser.UUID
	}
	if err := timelinecore.EnsureSpringAutumnBaseline(db, curatorID); err != nil {
		log.Printf("WARN: failed to seed Spring & Autumn timeline baseline: %v", err)
	}
	return nil
}
