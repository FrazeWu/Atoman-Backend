package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/google/uuid"
	"github.com/joho/godotenv"
	"gorm.io/gorm"

	"atoman/internal/app"
	"atoman/internal/config"
	"atoman/internal/migrationrunner"
	"atoman/internal/model"
	timelinecore "atoman/internal/timeline"
)

func main() {
	envFile := flag.String("env", ".env.dev", "env file to load before migrating")
	seedTimeline := flag.Bool("seed-timeline", true, "idempotently seed Spring & Autumn timeline baseline")
	flag.Parse()

	if err := godotenv.Load(*envFile); err != nil {
		log.Printf("WARN: load %s: %v", *envFile, err)
	}

	dbType := os.Getenv("DATABASE_TYPE")
	if dbType == "" {
		log.Fatal("DATABASE_TYPE is required")
	}
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		log.Fatal("DATABASE_URL is required")
	}

	db, err := app.OpenDB(config.DBConfig{Type: dbType, URL: dbURL})
	if err != nil {
		log.Fatalf("open database: %v", err)
	}

	if err := runMigrations(db); err != nil {
		log.Fatalf("run migrations: %v", err)
	}

	if *seedTimeline {
		if err := seedTimelineBaseline(db); err != nil {
			log.Fatalf("seed timeline baseline: %v", err)
		}
	}

	log.Println("migrations completed")
}

func runMigrations(db *gorm.DB) error {
	if err := migrationrunner.Run(db); err != nil {
		return fmt.Errorf("run migration runner: %w", err)
	}
	return nil
}

func seedTimelineBaseline(db *gorm.DB) error {
	var firstUser model.User
	curatorID := uuid.Nil
	if err := db.Where("role = ?", "admin").Order("created_at ASC").First(&firstUser).Error; err == nil {
		curatorID = firstUser.UUID
	} else if err := db.Order("created_at ASC").First(&firstUser).Error; err == nil {
		curatorID = firstUser.UUID
	}
	if err := timelinecore.EnsureSpringAutumnBaseline(db, curatorID); err != nil {
		return fmt.Errorf("ensure Spring & Autumn baseline: %w", err)
	}
	return nil
}

func migrateSchema(db *gorm.DB) error {
	if err := migrationrunner.MigrateSchema(db); err != nil {
		return fmt.Errorf("migrate schema: %w", err)
	}
	return nil
}
