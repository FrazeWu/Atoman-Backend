package meilisearch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClientHealthEnsureUpsertSearchAndAuthHeader(t *testing.T) {
	var seenAuth string
	var seenPaths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenPaths = append(seenPaths, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"status":"available"}`))
		case "/indexes":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"taskUid":1}`))
		case "/indexes/feed_items_v1/settings":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"taskUid":2}`))
		case "/indexes/feed_items_v1/documents":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"taskUid":3}`))
		case "/indexes/feed_items_v1/documents/delete-batch":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"taskUid":4}`))
		case "/indexes/feed_items_v1/search":
			var req SearchRequest
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			require.Equal(t, "中国", req.Q)
			_, _ = w.Write([]byte(`{"hits":[{"id":"1"}],"estimatedTotalHits":1,"processingTimeMs":2}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, err := NewClient(Config{URL: server.URL, APIKey: "secret-master-key", FeedIndex: "feed_items_v1"})
	require.NoError(t, err)
	ctx := context.Background()

	require.NoError(t, client.Health(ctx))
	require.Equal(t, "Bearer secret-master-key", seenAuth)
	require.NoError(t, client.EnsureIndex(ctx, "feed_items_v1", "id"))
	require.NoError(t, client.UpdateSettings(ctx, "feed_items_v1", IndexSettings{SearchableAttributes: []string{"title"}}))
	require.NoError(t, client.UpsertDocuments(ctx, "feed_items_v1", []map[string]any{{"id": "1", "title": "中国"}}))
	require.NoError(t, client.DeleteDocuments(ctx, "feed_items_v1", []string{"2"}))

	res, err := client.Search(ctx, "feed_items_v1", SearchRequest{Q: "中国", Limit: 10})
	require.NoError(t, err)
	require.EqualValues(t, 1, res.EstimatedTotalHits)
	require.Len(t, res.Hits, 1)
}

func TestClientRedactsAPIKeyInErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"invalid_api_key","message":"bad key secret-key-xyz"}`))
	}))
	defer server.Close()

	client, err := NewClient(Config{URL: server.URL, APIKey: "secret-key-xyz"})
	require.NoError(t, err)
	err = client.Health(context.Background())
	require.Error(t, err)
	require.NotContains(t, err.Error(), "secret-key-xyz")
	require.Contains(t, err.Error(), "[REDACTED]")
}

func TestFeedSearchBackendDefaultsToPostgres(t *testing.T) {
	t.Setenv("FEED_SEARCH_BACKEND", "")
	require.Equal(t, "postgres", FeedSearchBackend())
	t.Setenv("FEED_SEARCH_BACKEND", "meilisearch")
	require.Equal(t, "meilisearch", FeedSearchBackend())
	t.Setenv("FEED_SEARCH_BACKEND", "unknown")
	require.Equal(t, "postgres", FeedSearchBackend())
}
