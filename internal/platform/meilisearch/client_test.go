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
	var indexExists bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenPaths = append(seenPaths, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/health":
			_, _ = w.Write([]byte(`{"status":"available"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/indexes/feed_items_v2":
			if !indexExists {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"code":"index_not_found","message":"missing"}`))
				return
			}
			_, _ = w.Write([]byte(`{"uid":"feed_items_v2","primaryKey":"id"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/indexes":
			indexExists = true
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"taskUid":1}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/indexes/feed_items_v2/settings":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"taskUid":2}`))
		case r.Method == http.MethodGet && (r.URL.Path == "/tasks/1" || r.URL.Path == "/tasks/2"):
			_, _ = w.Write([]byte(`{"uid":1,"status":"succeeded"}`))
		case r.URL.Path == "/indexes/feed_items_v2/documents":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"taskUid":3}`))
		case r.URL.Path == "/indexes/feed_items_v2/documents/delete-batch":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"taskUid":4}`))
		case r.URL.Path == "/indexes/feed_items_v2/search":
			var req SearchRequest
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			require.Equal(t, "中国", req.Q)
			_, _ = w.Write([]byte(`{"hits":[{"id":"1"}],"estimatedTotalHits":1,"processingTimeMs":2}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, err := NewClient(Config{URL: server.URL, APIKey: "secret-master-key", FeedIndex: "feed_items_v2"})
	require.NoError(t, err)
	ctx := context.Background()

	require.NoError(t, client.Health(ctx))
	require.Equal(t, "Bearer secret-master-key", seenAuth)
	created, err := client.EnsureIndexWithCreated(ctx, "feed_items_v2", "id")
	require.NoError(t, err)
	require.True(t, created)
	// Calling again must short-circuit on GET without enqueueing POST /indexes.
	created, err = client.EnsureIndexWithCreated(ctx, "feed_items_v2", "id")
	require.NoError(t, err)
	require.False(t, created)
	postCount := 0
	for _, entry := range seenPaths {
		if entry == "POST /indexes" {
			postCount++
		}
	}
	require.Equal(t, 1, postCount)
	require.NoError(t, client.UpdateSettings(ctx, "feed_items_v2", IndexSettings{SearchableAttributes: []string{"title"}, PrefixSearch: "disabled"}))
	require.NoError(t, client.UpsertDocuments(ctx, "feed_items_v2", []map[string]any{{"id": "1", "title": "中国"}}))
	require.NoError(t, client.DeleteDocuments(ctx, "feed_items_v2", []string{"2"}))

	res, err := client.Search(ctx, "feed_items_v2", SearchRequest{Q: "中国", Limit: 10})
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
