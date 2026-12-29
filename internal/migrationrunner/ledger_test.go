package migrationrunner

import (
	"errors"
	"testing"

	"atoman/internal/testdb"

	"gorm.io/gorm"
)

func TestRunTrackedStepsSkipsAppliedAndRetriesFailed(t *testing.T) {
	db := testdb.Open(t)
	if err := ensureSchemaMigrationsTable(db); err != nil {
		t.Fatalf("ensureSchemaMigrationsTable: %v", err)
	}
	applied, err := loadAppliedMigrations(db)
	if err != nil {
		t.Fatalf("loadAppliedMigrations: %v", err)
	}

	calls := map[string]int{}
	failSecond := true
	steps := []migrationStep{
		{
			name: "step-one",
			run: func(*gorm.DB) error {
				calls["one"]++
				return nil
			},
		},
		{
			name: "step-two",
			run: func(*gorm.DB) error {
				calls["two"]++
				if failSecond {
					return errors.New("boom")
				}
				return nil
			},
		},
	}

	if _, _, err := runTrackedSteps(db, "post_schema", steps, applied, false); err == nil {
		t.Fatal("expected error from step-two")
	}
	if calls["one"] != 1 || calls["two"] != 1 {
		t.Fatalf("unexpected initial calls: %+v", calls)
	}

	// Reload from DB to verify durability across restarts.
	reloaded, err := loadAppliedMigrations(db)
	if err != nil {
		t.Fatalf("reload applied migrations: %v", err)
	}
	failSecond = false
	ran, skipped, err := runTrackedSteps(db, "post_schema", steps, reloaded, false)
	if err != nil {
		t.Fatalf("retry runTrackedSteps: %v", err)
	}
	if ran != 1 || skipped != 1 {
		t.Fatalf("expected ran=1 skipped=1, got ran=%d skipped=%d", ran, skipped)
	}
	if calls["one"] != 1 || calls["two"] != 2 {
		t.Fatalf("expected step-one skipped and step-two retried: %+v", calls)
	}

	// Third run skips both unless forced.
	ran, skipped, err = runTrackedSteps(db, "post_schema", steps, reloaded, false)
	if err != nil {
		t.Fatalf("third runTrackedSteps: %v", err)
	}
	if ran != 0 || skipped != 2 {
		t.Fatalf("expected ran=0 skipped=2, got ran=%d skipped=%d", ran, skipped)
	}

	// Force mode re-runs both without duplicate primary key errors.
	ran, skipped, err = runTrackedSteps(db, "post_schema", steps, reloaded, true)
	if err != nil {
		t.Fatalf("forced runTrackedSteps: %v", err)
	}
	if ran != 2 || skipped != 0 {
		t.Fatalf("expected ran=2 skipped=0, got ran=%d skipped=%d", ran, skipped)
	}
	if calls["one"] != 2 || calls["two"] != 3 {
		t.Fatalf("unexpected calls after force run: %+v", calls)
	}
}

func TestRunRecordsStepsInSchemaMigrations(t *testing.T) {
	db := testdb.Open(t)
	if err := Run(db); err != nil {
		t.Fatalf("first Run() error = %v", err)
	}
	var count int64
	if err := db.Model(&SchemaMigration{}).Count(&count).Error; err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if count == 0 {
		t.Fatal("expected schema_migrations to contain applied steps after Run()")
	}
	if err := Run(db); err != nil {
		t.Fatalf("second Run() error = %v", err)
	}
}
