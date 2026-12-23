package service

import (
	"testing"
	"time"

	"atoman/internal/model"
)

func TestRSSFetchIntervalExpandsOnlyAfterUnchangedResponses(t *testing.T) {
	if got := rssFetchInterval(true, 0); got != 15*time.Minute {
		t.Fatalf("subscribed baseline=%s", got)
	}
	if got := rssFetchInterval(true, 3); got != 2*time.Hour {
		t.Fatalf("subscribed idle interval=%s", got)
	}
	if got := rssFetchInterval(false, 2); got != 24*time.Hour {
		t.Fatalf("unsubscribed idle interval=%s", got)
	}
}

func TestPersistParsedFeedItemsBatchesNewItemsAndUpdatesExistingItems(t *testing.T) {
	db, err := openFullTextWorkerTestDB(t)
	if err != nil {
		t.Fatal(err)
	}

	source := model.FeedSource{SourceType: "external_rss", Hash: "rss-batch-source", RssURL: "https://feeds.example.com/feed.xml", FullTextEnabled: true}
	if err := db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	items := []ExtRSSItem{
		{GUID: "first", Link: "https://feeds.example.com/posts/first", Title: "First", Description: "Original summary"},
		{GUID: "second", Link: "https://feeds.example.com/posts/second", Title: "Second", Description: "Second summary"},
	}
	inserted, err := persistParsedFeedItems(db, source, items, "Example", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if inserted != 2 {
		t.Fatalf("inserted=%d, want 2", inserted)
	}

	items[0].Title = "First updated"
	items[0].Description = "Updated summary"
	inserted, err = persistParsedFeedItems(db, source, items, "Example", "", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if inserted != 0 {
		t.Fatalf("updated batch inserted=%d, want 0", inserted)
	}

	var first model.FeedItem
	if err := db.Where("feed_source_id = ? AND guid = ?", source.ID, "first").First(&first).Error; err != nil {
		t.Fatal(err)
	}
	if first.Title != "First updated" || first.Summary == "Original summary" {
		t.Fatalf("existing item was not refreshed: %+v", first)
	}
}

func TestPersistParsedFeedItemsDeduplicatesDuplicateLinksInBatch(t *testing.T) {
	db, err := openFullTextWorkerTestDB(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_feed_items_source_guid
		ON feed_items (feed_source_id, guid)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_feed_items_source_link
		ON feed_items (feed_source_id, link) WHERE link <> ''`).Error; err != nil {
		t.Fatal(err)
	}

	source := model.FeedSource{SourceType: "external_rss", Hash: "rss-link-dup-batch", RssURL: "https://www.producthunt.com/feed"}
	if err := db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
	items := []ExtRSSItem{
		{GUID: "ph-1", Link: "https://www.producthunt.com/posts/demo", Title: "Demo Old", Description: "Old"},
		{GUID: "ph-2", Link: "https://www.producthunt.com/posts/demo", Title: "Demo New", Description: "New"},
		{GUID: "ph-3", Link: "https://www.producthunt.com/posts/other", Title: "Other", Description: "Other"},
	}
	inserted, err := persistParsedFeedItems(db, source, items, "Product Hunt", "", now)
	if err != nil {
		t.Fatalf("unexpected error on duplicate link batch: %v", err)
	}
	if inserted != 2 {
		t.Fatalf("inserted=%d, want 2", inserted)
	}

	var stored []model.FeedItem
	if err := db.Where("feed_source_id = ?", source.ID).Order("guid ASC").Find(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if len(stored) != 2 {
		t.Fatalf("stored=%d, want 2", len(stored))
	}
	if stored[0].GUID != "ph-2" || stored[0].Title != "Demo New" {
		t.Fatalf("expected latest duplicate-link entry kept, got %+v", stored[0])
	}

	// Simulate an existing guid attempting to move onto a link owned by another row.
	conflictUpdate := []ExtRSSItem{
		{GUID: "ph-3", Link: "https://www.producthunt.com/posts/demo", Title: "Other Updated", Description: "Updated"},
	}
	if _, err := persistParsedFeedItems(db, source, conflictUpdate, "Product Hunt", "", now.Add(time.Minute)); err != nil {
		t.Fatalf("unexpected error when updating guid with link owned by another row: %v", err)
	}
	var other model.FeedItem
	if err := db.Where("feed_source_id = ? AND guid = ?", source.ID, "ph-3").First(&other).Error; err != nil {
		t.Fatal(err)
	}
	if other.Title != "Other Updated" || other.Link != "https://www.producthunt.com/posts/other" {
		t.Fatalf("expected conflicting link update preserved cleanly, got %+v", other)
	}
}
