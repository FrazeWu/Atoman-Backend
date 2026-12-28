// newsletter_worker 把 newsletter 专用收件账号里的新邮件转成订阅文章。
// 一次运行处理一批未读邮件后退出，由 systemd timer 每 2 分钟触发。
package main

import (
	"atoman/internal/app"
	"atoman/internal/config"
	"atoman/internal/modules/newsletter"
	"context"
	"encoding/json"
	"log"
	"os"
	"time"
)

func main() {
	if os.Getenv("NEWSLETTER_ENABLED") != "1" {
		log.Fatal("Newsletter worker disabled")
	}
	if os.Getenv("DATABASE_URL") == "" || os.Getenv("DATABASE_TYPE") == "" {
		log.Fatal("Database configuration unavailable")
	}
	db, err := app.OpenDB(config.DBConfig{Type: os.Getenv("DATABASE_TYPE"), URL: os.Getenv("DATABASE_URL")})
	if err != nil {
		log.Fatal("Database unavailable")
	}
	sql, err := db.DB()
	if err != nil {
		log.Fatal("Database session unavailable")
	}
	defer sql.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	box, err := newsletter.NewJMAPMailboxFromEnv(ctx)
	if err != nil {
		log.Fatalf("Newsletter mailbox unavailable: %v", err)
	}
	processor := newsletter.NewProcessor(db, newsletter.NewService(db, newsletter.DomainFromEnv()), box)
	report, err := processor.RunOnce(ctx)
	if err != nil {
		log.Fatalf("Newsletter run failed: %v", err)
	}
	_ = json.NewEncoder(os.Stdout).Encode(report)
}
