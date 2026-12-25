package migrations

import "gorm.io/gorm"

// RunOracleGlossesMigration creates the additive dictionary gloss table for
// Oracle Bone deciphered characters. Rows are imported explicitly by
// cmd/import_oracle_glosses from openly licensed sources.
func RunOracleGlossesMigration(db *gorm.DB) error {
	return db.Exec(`
CREATE TABLE IF NOT EXISTS oracle_glosses (
  char text PRIMARY KEY,
  gloss text NOT NULL,
  full_text text NOT NULL,
  pinyin text NOT NULL DEFAULT '',
  fanqie text NOT NULL DEFAULT '',
  radical text NOT NULL DEFAULT '',
  volume text NOT NULL DEFAULT '',
  middle_chinese text NOT NULL DEFAULT '',
  phonology_pos text NOT NULL DEFAULT '',
  old_chinese text NOT NULL DEFAULT '',
  variant_of text NOT NULL DEFAULT '',
  source text NOT NULL CHECK (source IN ('shuowen','kangxi','unihan')),
  license text NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);
`).Error
}
