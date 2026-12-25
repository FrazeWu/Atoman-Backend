package migrations

import "gorm.io/gorm"

// RunOraclePerfMigration adds missing query indexes for Oracle Bone plate and
// inscription lookups and persists plate dimensions on oracle_documents so
// metadata endpoints avoid opening rubbing archives just to read image headers.
func RunOraclePerfMigration(db *gorm.DB) error {
	if err := db.Exec(`
ALTER TABLE oracle_documents ADD COLUMN IF NOT EXISTS width integer NOT NULL DEFAULT 0;
ALTER TABLE oracle_documents ADD COLUMN IF NOT EXISTS height integer NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS oracle_samples_entry_sentence ON oracle_samples(entry_id, sentence_id) WHERE sentence_id <> '';
CREATE INDEX IF NOT EXISTS oracle_samples_doc_entry ON oracle_samples(document_id, entry_id) WHERE document_id <> '';
CREATE INDEX IF NOT EXISTS oracle_sentences_document ON oracle_sentences(document_id);
`).Error; err != nil {
		return err
	}
	return nil
}
