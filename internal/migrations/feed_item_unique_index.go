package migrations

import (
	"fmt"

	"gorm.io/gorm"
)

func RunFeedItemUniqueIndex(db *gorm.DB) error {
	if !db.Migrator().HasTable("feed_items") {
		return nil
	}

	if hasValidNamedIndexes(db, "feed_items", []string{
		"idx_feed_items_source_guid",
		"idx_feed_items_source_link",
	}, true) {
		return nil
	}

	if err := deduplicateFeedItems(db); err != nil {
		return err
	}

	if err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_feed_items_source_guid
		ON feed_items (feed_source_id, guid)`).Error; err != nil {
		return err
	}
	return db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_feed_items_source_link
		ON feed_items (feed_source_id, link)
		WHERE link <> ''`).Error
}

func hasValidNamedIndexes(db *gorm.DB, table string, names []string, requireUnique bool) bool {
	if len(names) == 0 {
		return true
	}
	switch db.Dialector.Name() {
	case "postgres":
		var count int64
		uniqueClause := ""
		if requireUnique {
			uniqueClause = "AND ix.indisunique"
		}
		err := db.Raw(`
			SELECT count(*)
			FROM pg_index ix
			JOIN pg_class i ON i.oid = ix.indexrelid
			JOIN pg_class t ON t.oid = ix.indrelid
			JOIN pg_namespace n ON n.oid = t.relnamespace
			WHERE n.nspname = current_schema()
			  AND t.relname = ?
			  AND i.relname IN ?
			  `+uniqueClause+`
			  AND ix.indisvalid
			  AND ix.indisready
		`, table, names).Scan(&count).Error
		return err == nil && count == int64(len(names))
	case "sqlite":
		var count int64
		err := db.Raw(`
			SELECT count(*)
			FROM sqlite_master
			WHERE type = 'index'
			  AND tbl_name = ?
			  AND name IN ?
		`, table, names).Scan(&count).Error
		return err == nil && count == int64(len(names))
	default:
		return false
	}
}

func deduplicateFeedItems(db *gorm.DB) error {
	switch db.Dialector.Name() {
	case "postgres":
		if err := db.Exec(`
DELETE FROM feed_items fi
USING (
  SELECT ctid
  FROM (
    SELECT ctid,
           ROW_NUMBER() OVER (
             PARTITION BY feed_source_id, guid
             ORDER BY created_at DESC, id DESC
           ) AS row_num
    FROM feed_items
  ) ranked
  WHERE ranked.row_num > 1
) duplicates
WHERE fi.ctid = duplicates.ctid;
`).Error; err != nil {
			return err
		}
		return db.Exec(`
DELETE FROM feed_items fi
USING (
  SELECT ctid
  FROM (
    SELECT ctid,
           ROW_NUMBER() OVER (
             PARTITION BY feed_source_id, link
             ORDER BY created_at DESC, id DESC
           ) AS row_num
    FROM feed_items
    WHERE link <> ''
  ) ranked
  WHERE ranked.row_num > 1
) duplicates
WHERE fi.ctid = duplicates.ctid;
`).Error
	case "sqlite":
		if err := db.Exec(`
DELETE FROM feed_items
WHERE rowid IN (
  SELECT rowid
  FROM (
    SELECT rowid,
           ROW_NUMBER() OVER (
             PARTITION BY feed_source_id, guid
             ORDER BY created_at DESC, id DESC
           ) AS row_num
    FROM feed_items
  )
  WHERE row_num > 1
);
`).Error; err != nil {
			return err
		}
		return db.Exec(`
DELETE FROM feed_items
WHERE rowid IN (
  SELECT rowid
  FROM (
    SELECT rowid,
           ROW_NUMBER() OVER (
             PARTITION BY feed_source_id, link
             ORDER BY created_at DESC, id DESC
           ) AS row_num
    FROM feed_items
    WHERE link <> ''
  )
  WHERE row_num > 1
);
`).Error
	default:
		return fmt.Errorf("unsupported dialect for feed item dedupe: %s", db.Dialector.Name())
	}
}
