package main

import (
	"context"
	"flag"
	"log"
	"os"
	"time"

	"atoman/internal/app"
	"atoman/internal/config"
	"atoman/internal/modules/search/feedindex"
	"atoman/internal/platform/meilisearch"

	"github.com/google/uuid"
	"github.com/joho/godotenv"
)

func main() {
	envFile := flag.String("env", ".env.dev", "env file to load")
	batchSize := flag.Int("batch-size", 500, "documents per batch")
	sleepMs := flag.Int("sleep-ms", 100, "delay between batches to limit DB load")
	since := flag.String("since", "", "optional RFC3339 cursor start time")
	flag.Parse()

	if err := godotenv.Load(*envFile); err != nil {
		log.Printf("WARN: load %s: %v", *envFile, err)
	}
	cfg := meilisearch.LoadConfigFromEnv()
	if !cfg.Enabled() {
		log.Fatal("MEILISEARCH_URL is required")
	}
	dbType := os.Getenv("DATABASE_TYPE")
	dbURL := os.Getenv("DATABASE_URL")
	if dbType == "" || dbURL == "" {
		log.Fatal("DATABASE_TYPE and DATABASE_URL are required")
	}
	db, err := app.OpenDB(config.DBConfig{Type: dbType, URL: dbURL, MaxOpenConns: 2, MaxIdleConns: 1})
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	client, err := meilisearch.NewClient(cfg)
	if err != nil {
		log.Fatalf("create meilisearch client: %v", err)
	}
	ctx := context.Background()
	if err := feedindex.EnsureFeedIndex(ctx, client, cfg.FeedIndex); err != nil {
		log.Fatalf("ensure feed index: %v", err)
	}

	var cursor feedindex.Cursor
	if *since != "" {
		parsed, err := time.Parse(time.RFC3339, *since)
		if err != nil {
			log.Fatalf("invalid -since value: %v", err)
		}
		cursor = feedindex.Cursor{UpdatedAt: parsed.UTC(), ID: uuid.Nil}
	}

	total := 0
	for {
		batchCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		next, count, err := feedindex.SyncBatch(batchCtx, db, client, cfg.FeedIndex, cursor, *batchSize)
		cancel()
		if err != nil {
			log.Fatalf("sync failed after %d rows (resume with -since=%s): %v", total, cursor.UpdatedAt.Format(time.RFC3339), err)
		}
		if count == 0 {
			break
		}
		total += count
		cursor = next
		if total%5000 == 0 || count < *batchSize {
			log.Printf("indexed=%d cursor=%s", total, cursor.UpdatedAt.Format(time.RFC3339))
		}
		if count < *batchSize {
			break
		}
		if *sleepMs > 0 {
			time.Sleep(time.Duration(*sleepMs) * time.Millisecond)
		}
	}
	log.Printf("reindex complete: total_scanned=%d index=%s", total, cfg.FeedIndex)
}
