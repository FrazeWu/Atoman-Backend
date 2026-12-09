package migrations

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RunShortNoteTagsMigration creates short_note_tags table and indexes, and backfills tags from existing notes.
func RunShortNoteTagsMigration(db *gorm.DB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS short_note_tags (
			short_note_id uuid NOT NULL,
			name varchar(48) NOT NULL,
			created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (short_note_id, name)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_short_note_tags_name ON short_note_tags (name);`,
		`CREATE INDEX IF NOT EXISTS idx_short_note_tags_created_at ON short_note_tags (created_at);`,
	}
	for _, stmt := range statements {
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("execute short note tags migration %q: %w", stmt, err)
		}
	}

	// Backfill existing short notes
	type shortNoteRow struct {
		ID        uuid.UUID
		Content   string
		CreatedAt time.Time
	}
	var rows []shortNoteRow
	if err := db.Table("short_notes").Where("deleted_at IS NULL").Select("id, content, created_at").Find(&rows).Error; err != nil {
		return nil
	}

	re := regexp.MustCompile(`(?:^|\s)#([\p{L}\p{N}_-]+)`)
	type tagInsert struct {
		ShortNoteID uuid.UUID `gorm:"column:short_note_id"`
		Name        string    `gorm:"column:name"`
		CreatedAt   time.Time `gorm:"column:created_at"`
	}
	var inserts []tagInsert
	for _, row := range rows {
		matches := re.FindAllStringSubmatch(row.Content, -1)
		seen := map[string]struct{}{}
		for _, m := range matches {
			if len(m) < 2 {
				continue
			}
			tag := strings.ToLower(strings.TrimSpace(m[1]))
			if tag == "" || utf8.RuneCountInString(tag) > 48 {
				continue
			}
			if _, ok := seen[tag]; !ok {
				seen[tag] = struct{}{}
				inserts = append(inserts, tagInsert{
					ShortNoteID: row.ID,
					Name:        tag,
					CreatedAt:   row.CreatedAt,
				})
			}
		}
	}
	if len(inserts) > 0 {
		_ = db.Table("short_note_tags").Clauses(clause.OnConflict{DoNothing: true}).Create(&inserts)
	}
	return nil
}
