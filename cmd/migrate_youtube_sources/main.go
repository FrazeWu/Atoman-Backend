// migrate_youtube_sources 列出可以从 rsshub 换成 YouTube 官方 feed 的订阅源。
// 只读：不会修改任何数据。确认清单后，再决定是否迁移。
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/joho/godotenv"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"atoman/internal/modules/feed"
)

type row struct {
	ID          string
	Title       string
	RssURL      string
	Subscribers int64
}

func main() {
	if err := godotenv.Load(".env"); err != nil {
		_ = godotenv.Load(".env.dev")
	}
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		log.Fatal("DATABASE_URL must be set")
	}
	db, err := gorm.Open(postgres.Open(dbURL), &gorm.Config{})
	if err != nil {
		log.Fatalf("connect database: %v", err)
	}

	var rows []row
	err = db.Raw(`
		SELECT fs.id::text AS id, fs.title, fs.rss_url,
		       (SELECT COUNT(*) FROM subscriptions s WHERE s.feed_source_id = fs.id AND s.deleted_at IS NULL) AS subscribers
		FROM feed_sources fs
		WHERE fs.deleted_at IS NULL AND fs.source_type = 'external_rss' AND fs.rss_url LIKE '%/youtube/%'
		ORDER BY subscribers DESC, fs.created_at ASC`).Scan(&rows).Error
	if err != nil {
		log.Fatalf("query sources: %v", err)
	}

	convertible, skipped := 0, 0
	fmt.Println("source_id\tsubscribers\tcurrent\tofficial")
	for _, r := range rows {
		official, ok := feed.YouTubeOfficialFeedURLFromRSSHub(r.RssURL)
		if !ok {
			skipped++
			continue
		}
		convertible++
		fmt.Printf("%s\t%d\t%s\t%s\n", r.ID, r.Subscribers, r.RssURL, official)
	}
	fmt.Printf("\n可迁移 %d 个，无法换算 %d 个（例如 @handle 形式）。本命令只读，未修改任何数据。\n", convertible, skipped)
}
