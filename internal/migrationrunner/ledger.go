package migrationrunner

import (
	"fmt"
	"log"
	"os"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const forceAllMigrationsEnv = "ATOMAN_FORCE_ALL_MIGRATIONS"

// SchemaMigration tracks completed named migration steps so subsequent boots
// skip already-applied one-time migrations and full-table backfills.
type SchemaMigration struct {
	Name      string    `gorm:"primaryKey;size:191"`
	Phase     string    `gorm:"primaryKey;size:32"`
	AppliedAt time.Time `gorm:"not null"`
}

func (SchemaMigration) TableName() string {
	return "schema_migrations"
}

type migrationStep struct {
	name string
	run  func(*gorm.DB) error
}

func migrationKey(phase, name string) string {
	return phase + ":" + name
}

func shouldForceAllMigrations() bool {
	return os.Getenv(forceAllMigrationsEnv) == "1"
}

func ensureSchemaMigrationsTable(db *gorm.DB) error {
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		return fmt.Errorf("ensure schema_migrations table: %w", err)
	}
	return nil
}

func loadAppliedMigrations(db *gorm.DB) (map[string]bool, error) {
	var rows []SchemaMigration
	if err := db.Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load schema_migrations: %w", err)
	}
	applied := make(map[string]bool, len(rows))
	for _, row := range rows {
		applied[migrationKey(row.Phase, row.Name)] = true
	}
	return applied, nil
}

func recordAppliedMigration(db *gorm.DB, phase, name string) error {
	entry := SchemaMigration{
		Name:      name,
		Phase:     phase,
		AppliedAt: time.Now().UTC(),
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&entry).Error; err != nil {
		return fmt.Errorf("record schema_migrations entry %s/%s: %w", phase, name, err)
	}
	return nil
}

func runTrackedSteps(db *gorm.DB, phase string, steps []migrationStep, applied map[string]bool, forceAll bool) (ran int, skipped int, err error) {
	for _, step := range steps {
		key := migrationKey(phase, step.name)
		if !forceAll && applied[key] {
			skipped++
			continue
		}
		if err := step.run(db); err != nil {
			return ran, skipped, fmt.Errorf("%s: %w", step.name, err)
		}
		if err := recordAppliedMigration(db, phase, step.name); err != nil {
			return ran, skipped, err
		}
		applied[key] = true
		ran++
	}
	return ran, skipped, nil
}

func logMigrationLedgerSummary(ran, skipped int, forceAll bool) {
	if forceAll {
		log.Printf("migration ledger: ran %d step(s) (forced via %s=1)", ran, forceAllMigrationsEnv)
		return
	}
	log.Printf("migration ledger: ran %d step(s), skipped %d already-applied step(s)", ran, skipped)
}
