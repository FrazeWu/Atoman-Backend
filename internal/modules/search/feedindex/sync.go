package feedindex

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"atoman/internal/platform/meilisearch"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	defaultBatchSize    = 500
	defaultPollInterval = 60 * time.Second
	maxSummaryRunes     = 400
	lookbackOnColdStart = 15 * time.Minute
)

// Document represents a single feed_items record in Meilisearch.
type Document struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Summary         string `json:"summary"`
	Author          string `json:"author"`
	SourceID        string `json:"source_id"`
	SourceTitle     string `json:"source_title"`
	SourceType      string `json:"source_type"`
	SourceHidden    bool   `json:"source_hidden"`
	ImageURL        string `json:"image_url"`
	Href            string `json:"href"`
	PublishedAtUnix int64  `json:"published_at_unix"`
	Deleted         bool   `json:"deleted"`
}

// FeedIndexSettings returns the slim Meilisearch settings for feed_items.
// Disabling indexing-time prefixes, per-word positions, and summary typos
// keeps the LMDB footprint compact on single-node hosts with CJK content.
func FeedIndexSettings() meilisearch.IndexSettings {
	return meilisearch.IndexSettings{
		SearchableAttributes: []string{"title", "author", "summary"},
		FilterableAttributes: []string{"source_type", "source_hidden", "deleted", "source_id"},
		SortableAttributes:   []string{"published_at_unix"},
		DisplayedAttributes:  []string{"id", "source_id", "title", "source_title", "summary", "image_url", "href", "published_at_unix"},
		ProximityPrecision:   "byAttribute",
		PrefixSearch:         "disabled",
		TypoTolerance: &meilisearch.TypoToleranceSettings{
			DisableOnAttributes: []string{"summary"},
		},
	}
}

func settingsMatch(current, desired meilisearch.IndexSettings) bool {
	if current.PrefixSearch != desired.PrefixSearch || current.ProximityPrecision != desired.ProximityPrecision {
		return false
	}
	if !slices.Equal(current.SearchableAttributes, desired.SearchableAttributes) ||
		!slices.Equal(current.DisplayedAttributes, desired.DisplayedAttributes) ||
		!slices.Equal(current.SortableAttributes, desired.SortableAttributes) {
		return false
	}
	currFilter := slices.Clone(current.FilterableAttributes)
	wantFilter := slices.Clone(desired.FilterableAttributes)
	slices.Sort(currFilter)
	slices.Sort(wantFilter)
	if !slices.Equal(currFilter, wantFilter) {
		return false
	}
	var currNoTypo, wantNoTypo []string
	if current.TypoTolerance != nil {
		currNoTypo = current.TypoTolerance.DisableOnAttributes
	}
	if desired.TypoTolerance != nil {
		wantNoTypo = desired.TypoTolerance.DisableOnAttributes
	}
	return slices.Equal(currNoTypo, wantNoTypo)
}

func EnsureFeedIndex(ctx context.Context, client *meilisearch.Client, index string) error {
	created, err := client.EnsureIndexWithCreated(ctx, index, "id")
	if err != nil {
		return fmt.Errorf("ensure meilisearch index %q: %w", index, err)
	}
	desired := FeedIndexSettings()
	if !created {
		current, err := client.GetSettings(ctx, index)
		if err == nil && settingsMatch(current, desired) {
			return nil
		}
	}
	if err := client.UpdateSettings(ctx, index, desired); err != nil {
		return fmt.Errorf("update meilisearch settings %q: %w", index, err)
	}
	return nil
}

type Cursor struct {
	UpdatedAt time.Time
	ID        uuid.UUID
}

type feedRow struct {
	ID            uuid.UUID
	UpdatedAt     time.Time
	DeletedAt     *time.Time
	FeedSourceID  uuid.UUID
	Title         string
	Summary       string
	Author        string
	ImageURL      string
	PublishedAt   *time.Time
	SourceTitle   string
	SourceType    string
	SourceHidden  bool
	SourceDeleted bool
}

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max])
}

func rowToDocument(row feedRow) Document {
	var publishedUnix int64
	if row.PublishedAt != nil && !row.PublishedAt.IsZero() {
		publishedUnix = row.PublishedAt.UTC().Unix()
	}
	return Document{
		ID:              row.ID.String(),
		Title:           strings.TrimSpace(row.Title),
		Summary:         truncateRunes(row.Summary, maxSummaryRunes),
		Author:          strings.TrimSpace(row.Author),
		SourceID:        row.FeedSourceID.String(),
		SourceTitle:     strings.TrimSpace(row.SourceTitle),
		SourceType:      strings.TrimSpace(row.SourceType),
		SourceHidden:    row.SourceHidden || row.SourceDeleted,
		ImageURL:        strings.TrimSpace(row.ImageURL),
		Href:            "/feed/item/" + row.ID.String(),
		PublishedAtUnix: publishedUnix,
		Deleted:         row.DeletedAt != nil || row.SourceDeleted,
	}
}

// SyncBatch advances from cursor by at most batchSize rows and pushes active
// documents to Meilisearch while batch-deleting soft-deleted or non-public rows.
func SyncBatch(ctx context.Context, db *gorm.DB, client *meilisearch.Client, index string, cursor Cursor, batchSize int) (next Cursor, processed int, err error) {
	if batchSize <= 0 {
		batchSize = defaultBatchSize
	}
	var rows []feedRow
	query := db.WithContext(ctx).Table("feed_items AS i").
		Select(`i.id, i.updated_at, i.deleted_at, i.feed_source_id,
			COALESCE(i.title, '') AS title,
			COALESCE(i.summary, '') AS summary,
			COALESCE(i.author, '') AS author,
			COALESCE(i.image_url, '') AS image_url,
			i.published_at,
			COALESCE(f.title, '') AS source_title,
			COALESCE(f.source_type, '') AS source_type,
			COALESCE(f.hidden, false) AS source_hidden,
			(f.deleted_at IS NOT NULL) AS source_deleted`).
		Joins("LEFT JOIN feed_sources f ON f.id = i.feed_source_id")
	if !cursor.UpdatedAt.IsZero() {
		query = query.Where("(i.updated_at > ?) OR (i.updated_at = ? AND i.id > ?)", cursor.UpdatedAt, cursor.UpdatedAt, cursor.ID)
	}
	if err := query.Order("i.updated_at ASC, i.id ASC").Limit(batchSize).Scan(&rows).Error; err != nil {
		return cursor, 0, err
	}
	if len(rows) == 0 {
		return cursor, 0, nil
	}
	upserts := make([]Document, 0, len(rows))
	deletes := make([]string, 0)
	for _, row := range rows {
		doc := rowToDocument(row)
		if doc.Deleted || doc.SourceHidden || doc.SourceType != "external_rss" {
			deletes = append(deletes, doc.ID)
		} else {
			upserts = append(upserts, doc)
		}
	}
	if len(upserts) > 0 {
		if err := client.UpsertDocuments(ctx, index, upserts); err != nil {
			return cursor, 0, err
		}
	}
	if len(deletes) > 0 {
		if err := client.DeleteDocuments(ctx, index, deletes); err != nil {
			return cursor, 0, err
		}
	}
	last := rows[len(rows)-1]
	return Cursor{UpdatedAt: last.UpdatedAt, ID: last.ID}, len(rows), nil
}

// StartFeedSyncWorker runs incremental feed_items -> Meilisearch synchronization
// on the background workerDB pool. Cold starts begin 15 minutes in the past so
// startup never scans the full table; run cmd/search_reindex for initial backfill.
func StartFeedSyncWorker(ctx context.Context, db *gorm.DB, cfg meilisearch.Config) <-chan struct{} {
	done := make(chan struct{})
	if !cfg.Enabled() || db == nil {
		close(done)
		return done
	}
	client, err := meilisearch.NewClient(cfg)
	if err != nil {
		log.Printf("WARN: meilisearch sync worker disabled: %v", err)
		close(done)
		return done
	}
	go func() {
		defer close(done)
		initCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		indexReady := false
		if err := EnsureFeedIndex(initCtx, client, cfg.FeedIndex); err != nil {
			log.Printf("WARN: meilisearch index init failed (will retry on ticks): %v", err)
		} else {
			indexReady = true
			log.Printf("Meilisearch feed sync worker started (index=%s)", cfg.FeedIndex)
		}
		cancel()

		cursor := Cursor{UpdatedAt: time.Now().UTC().Add(-lookbackOnColdStart)}
		ticker := time.NewTicker(defaultPollInterval)
		defer ticker.Stop()

		runPass := func() {
			if !indexReady {
				initCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				err := EnsureFeedIndex(initCtx, client, cfg.FeedIndex)
				cancel()
				if err != nil {
					log.Printf("WARN: meilisearch ensure index failed: %v", err)
					return
				}
				indexReady = true
			}
			for ctx.Err() == nil {
				batchCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
				next, count, err := SyncBatch(batchCtx, db, client, cfg.FeedIndex, cursor, defaultBatchSize)
				cancel()
				if err != nil {
					log.Printf("WARN: meilisearch feed sync batch failed: %v", err)
					return
				}
				cursor = next
				if count < defaultBatchSize {
					return
				}
			}
		}

		runPass()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runPass()
			}
		}
	}()
	return done
}
