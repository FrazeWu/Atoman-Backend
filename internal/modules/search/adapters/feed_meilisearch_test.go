package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"atoman/internal/migrations"
	"atoman/internal/model"
	"atoman/internal/modules/search"
	"atoman/internal/modules/search/feedindex"
	"atoman/internal/platform/meilisearch"
	"atoman/internal/testdb"

	"github.com/stretchr/testify/require"
)

func TestFeedSearchProviderUsesMeilisearchFiltersHiddenSourcesAndFallsBack(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.FeedSource{}, &model.FeedItem{})
	require.NoError(t, migrations.RunFeedShortSearchIndexes(db))

	visibleSource := model.FeedSource{Title: "公开源", SourceType: "external_rss", Hash: "meili-pub"}
	hiddenSource := model.FeedSource{Title: "隐藏源", SourceType: "external_rss", Hash: "meili-hid", Hidden: true}
	require.NoError(t, db.Create(&visibleSource).Error)
	require.NoError(t, db.Create(&hiddenSource).Error)
	item := model.FeedItem{FeedSourceID: visibleSource.ID, GUID: "m-1", Title: "PostgreSQL 回退文章", PublishedAt: time.Now()}
	require.NoError(t, db.Create(&item).Error)

	failMeili := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failMeili {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var req meilisearch.SearchRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		require.Contains(t, req.Filter, `source_type = "external_rss"`)
		require.Contains(t, req.Filter, `source_hidden = false`)
		require.Contains(t, req.Filter, `deleted = false`)
		resp := meilisearch.SearchResponse{
			Hits: []json.RawMessage{
				mustMarshalDoc(t, feedindex.Document{ID: "hit-vis", Title: "Meili 命中", SourceID: visibleSource.ID.String(), SourceTitle: "公开源", Summary: "摘要", Href: "/feed/item/hit-vis"}),
				mustMarshalDoc(t, feedindex.Document{ID: "hit-hid", Title: "Meili 过期隐藏", SourceID: hiddenSource.ID.String(), SourceTitle: "隐藏源", Summary: "应过滤", Href: "/feed/item/hit-hid"}),
			},
			EstimatedTotalHits: 2,
		}
		w.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(w).Encode(resp))
	}))
	defer server.Close()

	client, err := meilisearch.NewClient(meilisearch.Config{URL: server.URL, FeedIndex: "feed_items_v1"})
	require.NoError(t, err)
	fallback := NewPublicProvider(db, "feed", "RSS", PublicType("source", "订阅源"), PublicType("article", "文章"))
	provider := NewFeedSearchProvider(db, fallback, client, "feed_items_v1", true)

	// Active Meilisearch path filters out newly-hidden source via PG cross-check.
	res, err := provider.Search(context.Background(), search.Viewer{}, search.ProviderSearchRequest{
		Scope: search.ScopePublic, Type: "article", Query: "Meili", Sort: "recent", Limit: 10, ExactTotal: true,
	})
	require.NoError(t, err)
	require.Len(t, res.Items, 1)
	require.Equal(t, "hit-vis", res.Items[0].ID)

	// Meilisearch outage transparently falls back to PostgreSQL.
	failMeili = true
	fbRes, err := provider.Search(context.Background(), search.Viewer{}, search.ProviderSearchRequest{
		Scope: search.ScopePublic, Type: "article", Query: "回退", Sort: "relevance", Limit: 10, ExactTotal: true,
	})
	require.NoError(t, err)
	require.Len(t, fbRes.Items, 1)
	require.Equal(t, item.ID.String(), fbRes.Items[0].ID)
}

func mustMarshalDoc(t *testing.T, doc feedindex.Document) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	return raw
}
