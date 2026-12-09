package migrations

import "gorm.io/gorm"

// Additive schema; the corpus is imported explicitly by cmd/import_oracle.
func RunOracleMigration(db *gorm.DB) error {
	return db.Exec(`
CREATE TABLE IF NOT EXISTS oracle_entries (
 id text PRIMARY KEY, origin text NOT NULL CHECK(origin IN ('obimd','hust','unlabeled')), partition text NOT NULL,
 status text NOT NULL, label text NOT NULL, display text NOT NULL, reference_json text NOT NULL,
 image_count integer NOT NULL, occurrence_count integer NOT NULL, document_count integer NOT NULL,
 note text NOT NULL, search_blob text NOT NULL, course_order integer NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS oracle_entries_label ON oracle_entries(label);
CREATE INDEX IF NOT EXISTS oracle_entries_popular ON oracle_entries(occurrence_count DESC,id);
CREATE INDEX IF NOT EXISTS oracle_entries_status ON oracle_entries(status,origin,occurrence_count DESC,id);
CREATE INDEX IF NOT EXISTS oracle_entries_course ON oracle_entries(course_order) WHERE course_order>0;
CREATE TABLE IF NOT EXISTS oracle_samples (
 entry_id text NOT NULL REFERENCES oracle_entries(id), ordinal integer NOT NULL,
 member text NOT NULL DEFAULT '',token_id text NOT NULL DEFAULT '',document_id text NOT NULL DEFAULT '',
 bbox text NOT NULL DEFAULT '',rubbing_name text NOT NULL DEFAULT '',sentence_id text NOT NULL DEFAULT '',
 source_prefix text NOT NULL DEFAULT '',PRIMARY KEY(entry_id,ordinal)
);
CREATE INDEX IF NOT EXISTS oracle_samples_rubbing ON oracle_samples(rubbing_name,entry_id);
CREATE INDEX IF NOT EXISTS oracle_samples_token ON oracle_samples(token_id);
CREATE TABLE IF NOT EXISTS oracle_reference_terms(term text NOT NULL,entry_id text NOT NULL REFERENCES oracle_entries(id),PRIMARY KEY(term,entry_id));
CREATE TABLE IF NOT EXISTS oracle_documents(document_id text PRIMARY KEY,rubbing_name text NOT NULL,rubbing_path text NOT NULL,facsimile_path text NOT NULL);
CREATE TABLE IF NOT EXISTS oracle_sentences(sentence_id text PRIMARY KEY,document_id text NOT NULL,group_category text NOT NULL,token_count integer NOT NULL);
CREATE TABLE IF NOT EXISTS oracle_tokens(token_id text PRIMARY KEY,sentence_id text NOT NULL,token_index integer NOT NULL,order_number integer NOT NULL,label text NOT NULL,sublabel text NOT NULL,bbox text NOT NULL,reference_json text NOT NULL);
CREATE INDEX IF NOT EXISTS oracle_tokens_sentence ON oracle_tokens(sentence_id,order_number,token_index);
CREATE TABLE IF NOT EXISTS oracle_research_candidates(entry_id text PRIMARY KEY REFERENCES oracle_entries(id),rank integer NOT NULL,payload jsonb NOT NULL);
CREATE TABLE IF NOT EXISTS oracle_profiles(user_id uuid PRIMARY KEY,revision bigint NOT NULL CHECK(revision>0),payload jsonb NOT NULL,updated_at timestamptz NOT NULL DEFAULT now());
`).Error
}
