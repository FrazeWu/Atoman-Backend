package migrations

import (
	"fmt"

	"gorm.io/gorm"
)

// pgTrgmOperatorClass enables the pg_trgm extension and returns the
// schema-qualified gin operator class for trigram indexes.
//
// The extension is installed into public explicitly: without a target schema
// PostgreSQL installs extensions into the first entry of the current
// search_path, which under the test harness is a per-test temporary schema.
// The extension would then live and die with that schema, and concurrent
// tests (whose search_path does not include it) could not resolve
// gin_trgm_ops. Pinning public keeps the extension stable, and qualifying
// the operator class keeps the index DDL valid even when the extension was
// already installed somewhere else.
func resolvePgTrgmSchema(db *gorm.DB) (string, error) {
	var extensionSchema string
	if err := db.Raw(`SELECT n.nspname
		FROM pg_extension e
		JOIN pg_namespace n ON n.oid = e.extnamespace
		WHERE e.extname = 'pg_trgm'`).Scan(&extensionSchema).Error; err != nil {
		return "", fmt.Errorf("resolve pg_trgm schema: %w", err)
	}
	return extensionSchema, nil
}

func pgTrgmOperatorClass(db *gorm.DB) (string, error) {
	extensionSchema, err := resolvePgTrgmSchema(db)
	if err != nil {
		return "", err
	}
	if extensionSchema == "" {
		// Serialize extension creation across concurrent test packages/processes
		// to avoid PostgreSQL's "tuple concurrently updated" catalog race.
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext('atoman_create_extension_pg_trgm'))`).Error; err != nil {
				return fmt.Errorf("lock pg_trgm extension creation: %w", err)
			}
			existing, err := resolvePgTrgmSchema(tx)
			if err != nil {
				return err
			}
			if existing != "" {
				extensionSchema = existing
				return nil
			}
			if err := tx.Exec(`CREATE EXTENSION IF NOT EXISTS pg_trgm SCHEMA public`).Error; err != nil {
				return fmt.Errorf("enable pg_trgm extension: %w", err)
			}
			extensionSchema, err = resolvePgTrgmSchema(tx)
			return err
		}); err != nil {
			return "", err
		}
	}
	if extensionSchema == "" {
		return "", fmt.Errorf("resolve pg_trgm schema: extension is not installed")
	}
	return quotePostgresIdentifier(extensionSchema) + ".gin_trgm_ops", nil
}
