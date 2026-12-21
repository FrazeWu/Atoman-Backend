package migrations

import (
	"fmt"

	"gorm.io/gorm"
)

// RunVideoHLSMigration adds additive multi-bitrate HLS columns to
// content_video_extensions so original MP4 playback and offline caching stay intact.
func RunVideoHLSMigration(db *gorm.DB) error {
	if db.Dialector.Name() != "postgres" && db.Dialector.Name() != "pgx" {
		return nil
	}
	if !db.Migrator().HasTable("content_video_extensions") {
		return nil
	}
	statements := []string{
		`ALTER TABLE content_video_extensions ADD COLUMN IF NOT EXISTS hls_status VARCHAR(24) NOT NULL DEFAULT 'none'`,
		`ALTER TABLE content_video_extensions ADD COLUMN IF NOT EXISTS hls_master_url TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE content_video_extensions ADD COLUMN IF NOT EXISTS hls_variants JSONB`,
		`ALTER TABLE content_video_extensions ADD COLUMN IF NOT EXISTS hls_error TEXT NOT NULL DEFAULT ''`,
	}
	for _, stmt := range statements {
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("video hls migration: %w", err)
		}
	}
	return nil
}
