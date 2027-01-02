package feedindex

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/meilisearch"
	"atoman/internal/testdb"

	"github.com/stretchr/testify/require"
)

func TestSyncBatchUpsertsPublicAndDeletesHiddenOrSoftDeletedItems(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.FeedSource{}, &model.FeedItem{})

	baseTime := time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC)
	pubSource := model.FeedSource{Title: "公开来源", SourceType: "external_rss", Hash: "pub-1"}
	hiddenSource := model.FeedSource{Title: "隐藏来源", SourceType: "external_rss", Hash: "hid-1", Hidden: true}
	privateSource := model.FeedSource{Title: "内部来源", SourceType: "internal_user", Hash: "priv-1"}
	require.NoError(t, db.Create(&pubSource).Error)
	require.NoError(t, db.Create(&hiddenSource).Error)
	require.NoError(t, db.Create(&privateSource).Error)

	visibleItem := model.FeedItem{FeedSourceID: pubSource.ID, GUID: "g1", Title: "可见文章", Summary: "摘要", Author: "作者", PublishedAt: baseTime}
	hiddenItem := model.FeedItem{FeedSourceID: hiddenSource.ID, GUID: "g2", Title: "隐藏文章", PublishedAt: baseTime.Add(time.Second)}
	privateItem := model.FeedItem{FeedSourceID: privateSource.ID, GUID: "g3", Title: "内部文章", PublishedAt: baseTime.Add(2 * time.Second)}
	deletedItem := model.FeedItem{FeedSourceID: pubSource.ID, GUID: "g4", Title: "已删文章", PublishedAt: baseTime.Add(3 * time.Second)}
	require.NoError(t, db.Create(&visibleItem).Error)
	require.NoError(t, db.Create(&hiddenItem).Error)
	require.NoError(t, db.Create(&privateItem).Error)
	require.NoError(t, db.Create(&deletedItem).Error)
	require.NoError(t, db.Delete(&deletedItem).Error)

	var upserted []Document
	var deletedIDs []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/indexes/feed_items_v1/documents":
			require.NoError(t, json.NewDecoder(r.Body).Decode(&upserted))
		case "/indexes/feed_items_v1/documents/delete-batch":
			require.NoError(t, json.NewDecoder(r.Body).Decode(&deletedIDs))
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"taskUid":1}`))
	}))
	defer server.Close()

	client, err := meilisearch.NewClient(meilisearch.Config{URL: server.URL, FeedIndex: "feed_items_v1"})
	require.NoError(t, err)

	next, count, err := SyncBatch(context.Background(), db, client, "feed_items_v1", Cursor{}, 50)
	require.NoError(t, err)
	require.Equal(t, 4, count)
	require.False(t, next.UpdatedAt.IsZero())
	require.Len(t, upserted, 1)
	require.Equal(t, visibleItem.ID.String(), upserted[0].ID)
	require.Equal(t, "公开来源", upserted[0].SourceTitle)
	require.Equal(t, "/feed/item/"+visibleItem.ID.String(), upserted[0].Href)
	require.ElementsMatch(t, []string{hiddenItem.ID.String(), privateItem.ID.String(), deletedItem.ID.String()}, deletedIDs)

	// Re-running from the returned cursor processes zero rows.
	_, count2, err := SyncBatch(context.Background(), db, client, "feed_items_v1", next, 50)
	require.NoError(t, err)
	require.Zero(t, count2)
}

func TestTruncateRunesRespectsUTF8Boundaries(t *testing.T) {
	require.Equal(t, "你好世", truncateRunes("你好世界测试", 3))
	require.Equal(t, "短文", truncateRunes("  短文  ", 10))
}

func TestFeedIndexSettingsAreSlimAndIncludeSourceID(t *testing.T) {
	settings := FeedIndexSettings()
	require.Equal(t, "disabled", settings.PrefixSearch)
	require.Equal(t, "byAttribute", settings.ProximityPrecision)
	require.Contains(t, settings.DisplayedAttributes, "source_id")
	require.NotNil(t, settings.TypoTolerance)
	require.Equal(t, []string{"summary"}, settings.TypoTolerance.DisableOnAttributes)
	require.True(t, settingsMatch(settings, settings))
}
