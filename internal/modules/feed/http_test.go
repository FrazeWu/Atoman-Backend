package feed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/authsession"
	feedservice "atoman/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type timelineUpdatesHandlerResponse struct {
	HasUpdates bool      `json:"has_updates"`
	CheckedAt  time.Time `json:"checked_at"`
}

func signedFeedHTTPTokenForTest(t *testing.T, db *gorm.DB, user authctx.CurrentUser) string {
	t.Helper()
	if err := db.AutoMigrate(&model.AuthSession{}); err != nil {
		t.Fatalf("migrate auth sessions: %v", err)
	}
	credentials, err := authsession.New(db).Create(user.ID, authsession.KindAPI)
	if err != nil {
		t.Fatalf("create api auth session: %v", err)
	}
	return credentials.Token
}

func TestGetExploreFeedHandlerAllowsAnonymousPublicRead(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, _, _ := newFeedTestService(t)

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/explore?sort=popular", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected anonymous public read to return 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []TimelineItemDTO `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 {
		t.Fatalf("expected public explore items, got body %s", rr.Body.String())
	}
	for _, privateField := range []string{`"email"`, `"password"`, `"auth_version"`} {
		if strings.Contains(rr.Body.String(), privateField) {
			t.Fatalf("public explore response includes private field %s: %s", privateField, rr.Body.String())
		}
	}
}

func TestSubscribedFeedHandlerPriorityInboxExposesReason(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)
	var subscription model.Subscription
	if err := db.Joins("JOIN feed_sources ON feed_sources.id = subscriptions.feed_source_id").
		Where("subscriptions.user_id = ? AND feed_sources.source_type = ?", user.ID, "external_rss").
		First(&subscription).Error; err != nil {
		t.Fatalf("find external subscription: %v", err)
	}
	if err := db.Model(&subscription).Update("priority", "high").Error; err != nil {
		t.Fatalf("set subscription priority: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/timeline?source_type=external_rss&sort=priority&page=2&limit=100", nil)
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("priority inbox status=%d body=%s", rr.Code, rr.Body.String())
	}
	var response struct {
		Data []struct {
			PriorityReason string `json:"priority_reason"`
			IsRead         bool   `json:"is_read"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode priority inbox: %v", err)
	}
	if len(response.Data) != 1 || response.Data[0].PriorityReason != "subscription_priority_high" || response.Data[0].IsRead {
		t.Fatalf("unexpected priority inbox response: %#v", response.Data)
	}
}

func TestSyncSubscriptionHandlerReturnsStructuredResult(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)
	var source model.FeedSource
	if err := db.Where("source_type = ?", "external_rss").First(&source).Error; err != nil {
		t.Fatalf("find external source: %v", err)
	}
	var subscription model.Subscription
	if err := db.Where("user_id = ? AND feed_source_id = ?", user.ID, source.ID).First(&subscription).Error; err != nil {
		t.Fatalf("find external subscription: %v", err)
	}
	service.syncSource = func(_ context.Context, _ *gorm.DB, got model.FeedSource) (feedservice.RSSSyncResult, error) {
		return feedservice.RSSSyncResult{FeedSourceID: got.ID, FetchedItems: 4, NewItems: 2, SyncedAt: time.Now().UTC()}, nil
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/feed/subscriptions/%s/sync", subscription.ID), nil)
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("sync subscription status=%d body=%s", rr.Code, rr.Body.String())
	}
	var payload struct {
		Data SubscriptionSyncResult `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode sync response: %v", err)
	}
	if !payload.Data.Success || payload.Data.SubscriptionID != subscription.ID || payload.Data.NewItems != 2 {
		t.Fatalf("unexpected sync response: %#v", payload.Data)
	}
}

func TestSyncSubscriptionHandlerReturnsStructuredFeedFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)
	var source model.FeedSource
	if err := db.Where("source_type = ?", "external_rss").First(&source).Error; err != nil {
		t.Fatalf("find external source: %v", err)
	}
	var subscription model.Subscription
	if err := db.Where("user_id = ? AND feed_source_id = ?", user.ID, source.ID).First(&subscription).Error; err != nil {
		t.Fatalf("find external subscription: %v", err)
	}
	syncedAt := time.Date(2026, 7, 20, 4, 0, 0, 0, time.UTC)
	service.syncSource = func(_ context.Context, _ *gorm.DB, got model.FeedSource) (feedservice.RSSSyncResult, error) {
		return feedservice.RSSSyncResult{
			FeedSourceID: got.ID,
			FetchedItems: 2,
			NewItems:     1,
			SyncedAt:     syncedAt,
		}, errors.New("source unavailable")
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/feed/subscriptions/%s/sync", subscription.ID), nil)
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("sync subscription status=%d body=%s", rr.Code, rr.Body.String())
	}
	var payload struct {
		Data SubscriptionSyncResult `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode sync response: %v", err)
	}
	if payload.Data.Success || payload.Data.SubscriptionID != subscription.ID || payload.Data.Error != "source unavailable" || payload.Data.FetchedItems != 2 || payload.Data.NewItems != 1 || !payload.Data.SyncedAt.Equal(syncedAt) {
		t.Fatalf("unexpected failed sync response: %#v", payload.Data)
	}

	var refreshed model.Subscription
	if err := db.First(&refreshed, "id = ?", subscription.ID).Error; err != nil {
		t.Fatalf("reload subscription: %v", err)
	}
	if refreshed.HealthStatus != "error" || refreshed.ErrorMessage != "source unavailable" || refreshed.LastChecked == nil {
		t.Fatalf("unexpected failed sync state: %#v", refreshed)
	}
}

func TestHealthCheckHandlerUsesSubscriptionSyncPipeline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)
	var source model.FeedSource
	if err := db.Where("source_type = ?", "external_rss").First(&source).Error; err != nil {
		t.Fatalf("find external source: %v", err)
	}
	if err := db.Model(&source).Update("rss_url", "http://127.0.0.1:1/feed.xml").Error; err != nil {
		t.Fatalf("set test source URL: %v", err)
	}
	var subscription model.Subscription
	if err := db.Where("user_id = ? AND feed_source_id = ?", user.ID, source.ID).First(&subscription).Error; err != nil {
		t.Fatalf("find external subscription: %v", err)
	}

	called := 0
	service.syncSource = func(_ context.Context, _ *gorm.DB, got model.FeedSource) (feedservice.RSSSyncResult, error) {
		called++
		return feedservice.RSSSyncResult{FeedSourceID: got.ID, FetchedItems: 2, NewItems: 1, SyncedAt: time.Now().UTC()}, nil
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/feed/subscriptions/%s/health", subscription.ID), nil)
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("health check status=%d body=%s", rr.Code, rr.Body.String())
	}
	if called != 1 {
		t.Fatalf("health check must use the subscription sync pipeline, called=%d", called)
	}
	var payload FeedHealthCheckResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode health response: %v", err)
	}
	if payload.SubscriptionID != subscription.ID.String() || payload.HealthStatus != "healthy" || payload.ErrorMessage != "" || payload.LastChecked == "" {
		t.Fatalf("unexpected health response: %#v", payload)
	}
}

func TestCheckAllSubscriptionsHealthUsesBoundedSyncPipeline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)
	var source model.FeedSource
	if err := db.Where("source_type = ?", "external_rss").First(&source).Error; err != nil {
		t.Fatalf("find external source: %v", err)
	}
	if err := db.Model(&source).Update("rss_url", "http://127.0.0.1:1/feed.xml").Error; err != nil {
		t.Fatalf("set test source URL: %v", err)
	}

	called := 0
	service.syncSource = func(_ context.Context, _ *gorm.DB, got model.FeedSource) (feedservice.RSSSyncResult, error) {
		called++
		return feedservice.RSSSyncResult{FeedSourceID: got.ID, FetchedItems: 3, NewItems: 2, SyncedAt: time.Now().UTC()}, nil
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/feed/subscriptions/health/check-all", nil)
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("health check all status=%d body=%s", rr.Code, rr.Body.String())
	}
	if called != 1 {
		t.Fatalf("bulk health check must use the bounded sync pipeline, called=%d", called)
	}
	var payload FeedHealthCheckListResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode health list response: %v", err)
	}
	if payload.CheckedCount != 1 || len(payload.Results) != 1 || payload.Results[0].HealthStatus != "healthy" || payload.Results[0].LastChecked == "" {
		t.Fatalf("unexpected health list response: %#v", payload)
	}
}

func TestSyncAllSubscriptionsHandlerReturnsSummary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)
	service.syncSource = func(_ context.Context, _ *gorm.DB, source model.FeedSource) (feedservice.RSSSyncResult, error) {
		return feedservice.RSSSyncResult{FeedSourceID: source.ID, FetchedItems: 3, NewItems: 1, SyncedAt: time.Now().UTC()}, nil
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/feed/subscriptions/sync-all", nil)
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("sync all status=%d body=%s", rr.Code, rr.Body.String())
	}
	var payload struct {
		Data SubscriptionSyncSummary `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode sync all response: %v", err)
	}
	if payload.Data.Total != 1 || payload.Data.Succeeded != 1 || payload.Data.Failed != 0 || payload.Data.NewItems != 1 {
		t.Fatalf("unexpected sync all response: %#v", payload.Data)
	}
}

func TestGetExploreSourcesHandlerAllowsAnonymousPublicRead(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, _, _ := newFeedTestService(t)

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/explore/sources?page=1&limit=20", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected anonymous source explore to return 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []struct {
			ID                string `json:"id"`
			Title             string `json:"title"`
			SubscriptionCount int64  `json:"subscription_count"`
			Category          string `json:"category"`
			RecentItems       []struct {
				ID    string `json:"id"`
				Title string `json:"title"`
			} `json:"recent_items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 {
		t.Fatalf("expected source explore items, got body %s", rr.Body.String())
	}
	if len(payload.Data[0].RecentItems) == 0 {
		t.Fatalf("expected source explore item previews, got body %s", rr.Body.String())
	}
	if payload.Data[0].RecentItems[0].Title == "" {
		t.Fatalf("expected source explore preview title, got body %s", rr.Body.String())
	}
	if payload.Data[0].Category == "" {
		t.Fatalf("expected source explore category, got body %s", rr.Body.String())
	}
}

func TestGetExploreSourcesHandlerMarksSourcesSubscribedForAuthenticatedUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)
	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/explore/sources?page=1&limit=20", nil)
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected authenticated source explore to return 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var payload struct {
		Data []struct {
			Subscribed bool `json:"subscribed"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 || !payload.Data[0].Subscribed {
		t.Fatalf("expected subscribed source row, got %s", rr.Body.String())
	}
}

func TestGetExploreSourcesHandlerFiltersByCategory(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, _ := newFeedTestService(t)

	newsSource := model.FeedSource{
		SourceType:   "external_rss",
		RssURL:       "https://category-http-news.example.com/feed.xml",
		Hash:         "category-http-news-source-hash",
		Title:        "HTTP Category News",
		Category:     "news",
		HealthStatus: "healthy",
	}
	if err := db.Create(&newsSource).Error; err != nil {
		t.Fatalf("create news source: %v", err)
	}
	now := time.Now().UTC()
	if err := db.Create(&model.FeedItem{
		FeedSourceID: newsSource.ID,
		GUID:         "category-http-news-item",
		Title:        "HTTP Category News Item",
		Link:         "https://category-http-news.example.com/item",
		PublishedAt:  now,
		FetchedAt:    now,
	}).Error; err != nil {
		t.Fatalf("create news item: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/explore/sources?page=1&limit=20&category=news", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected category source explore to return 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []struct {
			ID       string `json:"id"`
			Category string `json:"category"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 {
		t.Fatalf("expected category source explore items, got body %s", rr.Body.String())
	}
	for _, row := range payload.Data {
		if row.Category != "news" {
			t.Fatalf("expected only news category rows, got body %s", rr.Body.String())
		}
	}
}

func TestGetExploreSourcesHandlerFiltersBySearchQuery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, _ := newFeedTestService(t)

	source := model.FeedSource{
		SourceType:   "external_rss",
		RssURL:       "https://search.example.com/feed.xml",
		Hash:         "search-http-source-hash",
		Title:        "Unique Search Source",
		Category:     "blog",
		HealthStatus: "healthy",
	}
	if err := db.Create(&source).Error; err != nil {
		t.Fatalf("create search source: %v", err)
	}
	now := time.Now().UTC()
	if err := db.Create(&model.FeedItem{
		FeedSourceID: source.ID,
		GUID:         "search-http-item",
		Title:        "Search item",
		Link:         "https://search.example.com/item",
		PublishedAt:  now,
		FetchedAt:    now,
	}).Error; err != nil {
		t.Fatalf("create search item: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/explore/sources?page=1&limit=20&q=unique%20search", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected search source explore to return 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var payload struct {
		Data []struct {
			Title string `json:"title"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) != 1 || payload.Data[0].Title != "Unique Search Source" {
		t.Fatalf("expected one matching source, got %s", rr.Body.String())
	}
}

func TestGetExploreSourcesHandlerFiltersByLanguage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, _ := newFeedTestService(t)
	now := time.Now().UTC()
	for _, source := range []model.FeedSource{
		{
			SourceType:   "external_rss",
			RssURL:       "https://language-en.example.com/feed.xml",
			Hash:         "language-en-source-hash",
			Title:        "English Language Source",
			Category:     "blog",
			LanguageCode: "en",
			HealthStatus: "healthy",
		},
		{
			SourceType:   "external_rss",
			RssURL:       "https://language-zh.example.com/feed.xml",
			Hash:         "language-zh-source-hash",
			Title:        "中文语言来源",
			Category:     "blog",
			LanguageCode: "zh",
			HealthStatus: "healthy",
		},
	} {
		if err := db.Create(&source).Error; err != nil {
			t.Fatalf("create language source: %v", err)
		}
		if err := db.Create(&model.FeedItem{
			FeedSourceID: source.ID,
			GUID:         source.Hash + "-item",
			Title:        source.Title + " item",
			Link:         source.RssURL + "/item",
			PublishedAt:  now,
			FetchedAt:    now,
		}).Error; err != nil {
			t.Fatalf("create language item: %v", err)
		}
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/explore/sources?page=1&limit=20&language=en", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected language source explore to return 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var payload struct {
		Data []struct {
			Title        string `json:"title"`
			LanguageCode string `json:"language_code"`
		} `json:"data"`
		Meta struct {
			Total int64 `json:"total"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	for _, row := range payload.Data {
		if row.LanguageCode != "en" {
			t.Fatalf("expected only English sources, got %s", rr.Body.String())
		}
	}
	if payload.Meta.Total == 0 || len(payload.Data) == 0 {
		t.Fatalf("expected English source results, got %s", rr.Body.String())
	}
}
func TestFeedPreferencesPersistPerUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newFeedHandlerTestDB(t)
	if err := db.AutoMigrate(&model.FeedPreference{}); err != nil {
		t.Fatalf("migrate feed preferences: %v", err)
	}
	firstUser := seedFeedTestUser(t, db)
	secondUser := seedFeedTestUser(t, db)

	router := gin.New()
	feed := router.Group("/api/v1/feed")
	feed.PUT("/preferences", withFeedAuth(firstUser.UUID, UpdateFeedPreferences(db)))
	feed.GET("/preferences/first", withFeedAuth(firstUser.UUID, GetFeedPreferences(db)))
	feed.GET("/preferences/second", withFeedAuth(secondUser.UUID, GetFeedPreferences(db)))

	update := httptest.NewRequest(http.MethodPut, "/api/v1/feed/preferences", strings.NewReader(`{"hidden_keywords":["广告","剧透"]}`))
	update.Header.Set("Content-Type", "application/json")
	updateResponse := httptest.NewRecorder()
	router.ServeHTTP(updateResponse, update)
	if updateResponse.Code != http.StatusOK {
		t.Fatalf("expected preference update 200, got %d: %s", updateResponse.Code, updateResponse.Body.String())
	}

	firstResponse := httptest.NewRecorder()
	router.ServeHTTP(firstResponse, httptest.NewRequest(http.MethodGet, "/api/v1/feed/preferences/first", nil))
	if !strings.Contains(firstResponse.Body.String(), "广告") || !strings.Contains(firstResponse.Body.String(), "剧透") {
		t.Fatalf("expected saved keywords, got %s", firstResponse.Body.String())
	}
	secondResponse := httptest.NewRecorder()
	router.ServeHTTP(secondResponse, httptest.NewRequest(http.MethodGet, "/api/v1/feed/preferences/second", nil))
	if secondResponse.Code != http.StatusOK || strings.Contains(secondResponse.Body.String(), "广告") {
		t.Fatalf("expected isolated default preferences, got %d: %s", secondResponse.Code, secondResponse.Body.String())
	}
}

func TestBatchSubscribeFeedSourcesReportsCreatedReusedMissingAndIsolatesUsers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newFeedHandlerTestDB(t)
	firstUser := seedFeedTestUser(t, db)
	secondUser := seedFeedTestUser(t, db)
	source := model.FeedSource{SourceType: "external_rss", RssURL: "https://batch.example.com/feed.xml", Hash: "batch-source-" + uuid.NewString(), Title: "Batch source"}
	if err := db.Create(&source).Error; err != nil {
		t.Fatalf("create source: %v", err)
	}
	missingID := uuid.New()

	router := gin.New()
	feed := router.Group("/api/v1/feed")
	feed.POST("/batch/first", withFeedAuth(firstUser.UUID, BatchSubscribeFeedSources(db)))
	feed.POST("/batch/second", withFeedAuth(secondUser.UUID, BatchSubscribeFeedSources(db)))
	requestFor := func(path string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"source_ids":["%s","%s"]}`, source.ID, missingID)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}

	first := requestFor("/api/v1/feed/batch/first")
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"created":1`) || !strings.Contains(first.Body.String(), missingID.String()) {
		t.Fatalf("expected created and missing IDs, got %d: %s", first.Code, first.Body.String())
	}
	reused := requestFor("/api/v1/feed/batch/first")
	if reused.Code != http.StatusOK || !strings.Contains(reused.Body.String(), `"reused_ids"`) {
		t.Fatalf("expected reused ID for same user, got %d: %s", reused.Code, reused.Body.String())
	}
	second := requestFor("/api/v1/feed/batch/second")
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), `"created":1`) {
		t.Fatalf("expected separate subscription for another user, got %d: %s", second.Code, second.Body.String())
	}
}

func TestGetSubscribedFeedHandlerAllowsPublicReadByFeedSourceID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, _ := newFeedTestService(t)

	var feedItem model.FeedItem
	if err := db.Where("title = ?", "Feed item").First(&feedItem).Error; err != nil {
		t.Fatalf("find feed item: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/timeline?feed_source_id="+feedItem.FeedSourceID.String(), nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected public source timeline to return 200, got %d with body %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []TimelineItemDTO `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) != 1 {
		t.Fatalf("expected exactly one source timeline item, got %d with body %s", len(payload.Data), rr.Body.String())
	}
	if payload.Data[0].Type != "feed_item" || payload.Data[0].FeedItem == nil {
		t.Fatalf("expected a feed item payload, got %#v", payload.Data[0])
	}
	if payload.Data[0].FeedItem.FeedSourceID != feedItem.FeedSourceID {
		t.Fatalf("expected feed source %s, got %s", feedItem.FeedSourceID, payload.Data[0].FeedItem.FeedSourceID)
	}
}

func TestGetPublicFeedBySourceIDSupportsPaginationSearchAndSort(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, _ := newFeedTestService(t)

	var source model.FeedSource
	if err := db.Where("rss_url = ?", "https://example.com/feed.xml").First(&source).Error; err != nil {
		t.Fatalf("find feed source: %v", err)
	}
	baseTime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	extra := []model.FeedItem{
		{FeedSourceID: source.ID, GUID: "hist-1", Title: "Alpha Archive", Summary: "early essay", Link: "https://example.com/a", PublishedAt: baseTime, FetchedAt: baseTime},
		{FeedSourceID: source.ID, GUID: "hist-2", Title: "Charlie Archive", Summary: "middle essay", Link: "https://example.com/c", PublishedAt: baseTime.Add(24 * time.Hour), FetchedAt: baseTime},
		{FeedSourceID: source.ID, GUID: "hist-3", Title: "Bravo Note", Summary: "later essay", Link: "https://example.com/b", PublishedAt: baseTime.Add(48 * time.Hour), FetchedAt: baseTime},
	}
	for i := range extra {
		if err := db.Create(&extra[i]).Error; err != nil {
			t.Fatalf("create extra item %d: %v", i, err)
		}
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	fetch := func(query string) ([]TimelineItemDTO, int64) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/timeline?feed_source_id="+source.ID.String()+"&"+query, nil)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("query %s returned %d: %s", query, rr.Code, rr.Body.String())
		}
		var payload struct {
			Data []TimelineItemDTO `json:"data"`
			Meta struct {
				Total int64 `json:"total"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode %s: %v", query, err)
		}
		return payload.Data, payload.Meta.Total
	}

	oldest, total := fetch("sort=oldest&page=1&page_size=2")
	if total != 4 || len(oldest) != 2 || oldest[0].FeedItem.Title != "Alpha Archive" || oldest[1].FeedItem.Title != "Charlie Archive" {
		t.Fatalf("unexpected oldest page 1: total=%d items=%#v", total, oldest)
	}
	oldestPage2, _ := fetch("sort=oldest&page=2&page_size=2")
	if len(oldestPage2) != 2 || oldestPage2[0].FeedItem.Title != "Bravo Note" {
		t.Fatalf("unexpected oldest page 2: items=%#v", oldestPage2)
	}

	byTitle, _ := fetch("sort=title&page=1&page_size=3")
	if len(byTitle) != 3 || byTitle[0].FeedItem.Title != "Alpha Archive" || byTitle[1].FeedItem.Title != "Bravo Note" || byTitle[2].FeedItem.Title != "Charlie Archive" {
		t.Fatalf("unexpected title sort: items=%#v", byTitle)
	}

	filtered, filteredTotal := fetch("q=Archive&sort=oldest")
	if filteredTotal != 2 || len(filtered) != 2 || filtered[0].FeedItem.Title != "Alpha Archive" || filtered[1].FeedItem.Title != "Charlie Archive" {
		t.Fatalf("unexpected search result: total=%d items=%#v", filteredTotal, filtered)
	}
}

func TestGetSubscribedFeedHandlerReturnsPostEngagementCounts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)

	var post model.Post
	if err := db.Where("title = ?", "Post item").First(&post).Error; err != nil {
		t.Fatalf("find subscribed post: %v", err)
	}
	if err := db.Create(&model.Like{UserID: user.ID, TargetType: "post", TargetID: post.ID}).Error; err != nil {
		t.Fatalf("create post like: %v", err)
	}
	if err := db.Create(&model.DiscussionTarget{
		Kind: "blog_post", ResourceID: post.ID, ResourceKey: post.ID.String(), CommentCount: 1, RootCount: 1,
	}).Error; err != nil {
		t.Fatalf("create discussion target: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/timeline?page=1&limit=20", nil)
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected subscribed timeline to return 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []struct {
			Type string `json:"type"`
			Post *struct {
				ID            uuid.UUID `json:"id"`
				Title         string    `json:"title"`
				Status        string    `json:"status"`
				LikesCount    int64     `json:"likes_count"`
				CommentsCount int64     `json:"comments_count"`
			} `json:"post"`
			FeedItem *struct {
				Title string `json:"title"`
				Link  string `json:"link"`
			} `json:"feed_item"`
		} `json:"data"`
		Meta struct {
			CheckedAt time.Time `json:"checked_at"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if payload.Meta.CheckedAt.IsZero() {
		t.Fatal("expected timeline response to include a server checked_at cursor")
	}

	var foundPost bool
	var foundExternalItem bool
	for _, item := range payload.Data {
		if item.Post != nil && item.Post.ID == post.ID {
			foundPost = true
			if item.Post.Title != post.Title || item.Post.Status != post.Status {
				t.Fatalf("expected original post fields to remain unchanged, got %#v", item.Post)
			}
			if item.Post.LikesCount != 1 || item.Post.CommentsCount != 1 {
				t.Fatalf("expected post engagement 1/1, got %d/%d: %s", item.Post.LikesCount, item.Post.CommentsCount, rr.Body.String())
			}
		}
		if item.Type == "feed_item" && item.FeedItem != nil && item.FeedItem.Title == "Feed item" {
			foundExternalItem = item.FeedItem.Link == "https://example.com/items/1"
		}
	}
	if !foundPost || !foundExternalItem {
		t.Fatalf("expected subscribed post and unchanged external feed item, got %s", rr.Body.String())
	}
}

func TestTimelineUpdatesHandlerReturnsBaselineAndSubscribedRSSUpdates(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)
	var subscription model.Subscription
	if err := db.Joins("JOIN feed_sources ON feed_sources.id = subscriptions.feed_source_id").
		Where("subscriptions.user_id = ? AND feed_sources.source_type = ?", user.ID, "external_rss").
		First(&subscription).Error; err != nil {
		t.Fatalf("find external subscription: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	token := signedFeedHTTPTokenForTest(t, db, user)
	baselineReq := httptest.NewRequest(http.MethodGet, "/api/v1/feed/timeline/updates", nil)
	baselineReq.Header.Set("Authorization", "Bearer "+token)
	baselineRecorder := httptest.NewRecorder()
	router.ServeHTTP(baselineRecorder, baselineReq)
	if baselineRecorder.Code != http.StatusOK {
		t.Fatalf("baseline status=%d body=%s", baselineRecorder.Code, baselineRecorder.Body.String())
	}
	var baseline struct {
		Data timelineUpdatesHandlerResponse `json:"data"`
	}
	if err := json.Unmarshal(baselineRecorder.Body.Bytes(), &baseline); err != nil {
		t.Fatalf("decode baseline: %v", err)
	}
	if baseline.Data.HasUpdates || baseline.Data.CheckedAt.IsZero() {
		t.Fatalf("unexpected baseline response: %#v", baseline.Data)
	}

	if err := db.Create(&model.FeedItem{
		FeedSourceID: subscription.FeedSourceID,
		GUID:         "timeline-update-item",
		Title:        "Timeline update item",
		Link:         "https://example.com/items/timeline-update",
		FetchedAt:    baseline.Data.CheckedAt.Add(time.Second),
	}).Error; err != nil {
		t.Fatalf("create fresh feed item: %v", err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/feed/timeline/updates?since="+baseline.Data.CheckedAt.Format(time.RFC3339Nano), nil)
	request.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("updates status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Data timelineUpdatesHandlerResponse `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode updates: %v", err)
	}
	if !payload.Data.HasUpdates || payload.Data.CheckedAt.IsZero() {
		t.Fatalf("unexpected updates response: %#v", payload.Data)
	}
}

func TestGetSubscribedBlogFeedRejectsExternalFeedSourceID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, _ := newFeedTestService(t)
	var source model.FeedSource
	if err := db.Where("source_type = ?", "external_rss").First(&source).Error; err != nil {
		t.Fatalf("find external source: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/timeline?content_type=blog&feed_source_id="+source.ID.String(), nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d with body %s", rr.Code, rr.Body.String())
	}
	var payload struct {
		Data  []TimelineItemDTO `json:"data"`
		Total int64             `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if payload.Total != 0 || len(payload.Data) != 0 {
		t.Fatalf("expected blog mode to exclude external feed source, got %s", rr.Body.String())
	}
}

func TestTimelineWriteHandlersRequireAndAcceptRealAuthMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)

	var feedItem model.FeedItem
	if err := db.Where("title = ?", "Feed item").First(&feedItem).Error; err != nil {
		t.Fatalf("find feed item: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	body := []byte(`{"feed_item_ids":["` + feedItem.ID.String() + `"]}`)
	unauthReq := httptest.NewRequest(http.MethodPost, "/api/v1/feed/timeline/mark-read", bytes.NewReader(body))
	unauthReq.Header.Set("Content-Type", "application/json")
	unauthRR := httptest.NewRecorder()
	router.ServeHTTP(unauthRR, unauthReq)
	if unauthRR.Code != http.StatusUnauthorized {
		t.Fatalf("expected unauthenticated mark-read to return 401, got %d with body %s", unauthRR.Code, unauthRR.Body.String())
	}

	authReq := httptest.NewRequest(http.MethodPost, "/api/v1/feed/timeline/mark-read", bytes.NewReader(body))
	authReq.Header.Set("Content-Type", "application/json")
	authReq.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	authRR := httptest.NewRecorder()
	router.ServeHTTP(authRR, authReq)
	if authRR.Code != http.StatusOK {
		t.Fatalf("expected authenticated mark-read to return 200, got %d with body %s", authRR.Code, authRR.Body.String())
	}

	var count int64
	if err := db.Model(&model.FeedItemRead{}).Where("user_id = ? AND feed_item_id = ?", user.ID, feedItem.ID).Count(&count).Error; err != nil {
		t.Fatalf("count feed item read: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected mark-read to persist one read record, got %d", count)
	}
}

func TestReadingListHandlerUsesUnifiedPagedResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)

	var feedItem model.FeedItem
	if err := db.Where("title = ?", "Feed item").First(&feedItem).Error; err != nil {
		t.Fatalf("find feed item: %v", err)
	}
	if err := db.Create(&model.ReadingListItem{UserID: user.ID, TargetType: "feed_item", TargetID: feedItem.ID, CreatedAt: time.Now().UTC()}).Error; err != nil {
		t.Fatalf("create reading list item: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/reading-list?page=1&limit=20", nil)
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected reading-list to return 200, got %d with body %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []model.ReadingListItem `json:"data"`
		Meta struct {
			Total int64 `json:"total"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if payload.Meta.Total != 1 || len(payload.Data) != 1 {
		t.Fatalf("expected one unified reading list item, got total=%d len=%d body=%s", payload.Meta.Total, len(payload.Data), rr.Body.String())
	}
}

func TestReadingListHandlerTogglesAndListsInternalPostTargets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)
	var post model.Post
	if err := db.Where("status = ?", "published").First(&post).Error; err != nil {
		t.Fatalf("find published post: %v", err)
	}
	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	token := signedFeedHTTPTokenForTest(t, db, user)

	toggle := func() *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"target_type": "post", "target_id": post.ID})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/feed/reading-list", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr
	}

	first := toggle()
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"saved":true`) {
		t.Fatalf("expected post to be saved, got %d %s", first.Code, first.Body.String())
	}
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/feed/reading-list?page=1&page_size=20", nil)
	listReq.Header.Set("Authorization", "Bearer "+token)
	listRR := httptest.NewRecorder()
	router.ServeHTTP(listRR, listReq)
	if listRR.Code != http.StatusOK {
		t.Fatalf("list reading list: %d %s", listRR.Code, listRR.Body.String())
	}
	var payload struct {
		Data []model.ReadingListItem `json:"data"`
	}
	if err := json.Unmarshal(listRR.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(payload.Data) != 1 || payload.Data[0].TargetType != "post" || payload.Data[0].TargetID != post.ID || payload.Data[0].Post == nil || payload.Data[0].Post.ID != post.ID {
		t.Fatalf("expected hydrated post target, got %s", listRR.Body.String())
	}

	second := toggle()
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), `"saved":false`) {
		t.Fatalf("expected post to be removed, got %d %s", second.Code, second.Body.String())
	}
}

func TestRecordReadEventHandlerPersistsSourceReadEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	body := []byte(`{"source_type":"external_rss","source_id":"source-1","event_type":"original_click"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/feed/events/read", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected record read event to return 200, got %d with body %s", rr.Code, rr.Body.String())
	}

	var count int64
	if err := db.Model(&model.SourceReadEvent{}).
		Where("source_type = ? AND source_id = ? AND event_type = ?", "external_rss", "source-1", "original_click").
		Count(&count).Error; err != nil {
		t.Fatalf("count source read events: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected one source read event, got %d", count)
	}
}

func TestGetSubscribedFeedHandlerUsesOptionalAuthForSourceFilter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)

	var subscription model.Subscription
	if err := db.Joins("JOIN feed_sources ON feed_sources.id = subscriptions.feed_source_id").
		Where("subscriptions.user_id = ? AND feed_sources.source_type = ?", user.ID, "external_rss").
		First(&subscription).Error; err != nil {
		t.Fatalf("find external subscription: %v", err)
	}

	signed := signedFeedHTTPTokenForTest(t, db, user)

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/timeline?source_id="+subscription.ID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+signed)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d with body %s", http.StatusOK, rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []TimelineItemDTO `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) != 1 {
		t.Fatalf("expected one subscribed source item, got %d with body %s", len(payload.Data), rr.Body.String())
	}
	if payload.Data[0].Type != "feed_item" || payload.Data[0].FeedItem == nil || payload.Data[0].FeedItem.Title != "Feed item" {
		t.Fatalf("expected external feed item, got %#v", payload.Data[0])
	}
}

func TestGetSubscribedFeedHandlerParsesUnreadOnlyFilter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)

	var feedItem model.FeedItem
	if err := db.Where("title = ?", "Feed item").First(&feedItem).Error; err != nil {
		t.Fatalf("find feed item: %v", err)
	}
	if err := db.Create(&model.FeedItemRead{
		UserID:     user.ID,
		FeedItemID: feedItem.ID,
		ReadAt:     time.Now().UTC(),
	}).Error; err != nil {
		t.Fatalf("mark feed item read: %v", err)
	}

	signed := signedFeedHTTPTokenForTest(t, db, user)

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/timeline?unread_only=true", nil)
	req.Header.Set("Authorization", "Bearer "+signed)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d with body %s", http.StatusOK, rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []TimelineItemDTO `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	for _, item := range payload.Data {
		if item.Type == "feed_item" && item.FeedItem != nil && item.FeedItem.ID == feedItem.ID {
			t.Fatalf("expected unread_only to exclude read feed item, got body %s", rr.Body.String())
		}
	}
}

func TestGetSubscribedFeedHandlerRejectsInvalidSourceAndGroupIDs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, _, _ := newFeedTestService(t)

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	for _, rawURL := range []string{
		"/api/v1/feed/timeline?source_id=not-a-uuid",
		"/api/v1/feed/timeline?group_id=not-a-uuid",
	} {
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)

		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d with body %s", rawURL, rr.Code, rr.Body.String())
		}
	}
}

func TestQueryFromContextAcceptsCreatorContentTypes(t *testing.T) {
	for _, contentType := range []string{"blog", "podcast", "video"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/feed/timeline?content_type="+contentType, nil)
		query, err := queryFromContext(c)
		if err != nil {
			t.Fatalf("parse %s query: %v", contentType, err)
		}
		if query.ContentType != contentType {
			t.Fatalf("expected %s content type, got %q", contentType, query.ContentType)
		}
	}
}

func TestGetSubscribedFeedHandlerRejectsUnsupportedContentType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, _, _ := newFeedTestService(t)
	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	for _, contentType := range []string{"bolg", "music"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/timeline?content_type="+contentType, nil)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for content_type=%s, got %d with body %s", contentType, rr.Code, rr.Body.String())
		}
	}
}

func TestGetSubscribedFeedHandlerParsesSearchQuery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/timeline?q=Feed+item", nil)
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d with body %s", http.StatusOK, rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []TimelineItemDTO `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 {
		t.Fatalf("expected search results for q, got body %s", rr.Body.String())
	}
	for _, item := range payload.Data {
		if item.Type == "feed_item" && item.FeedItem != nil && item.FeedItem.Title == "Feed item" {
			return
		}
	}
	t.Fatalf("expected Feed item result for q, got %#v", payload.Data)
}

func TestGetSubscribedFeedHandlerSearchMatchesFeedItemContentHTML(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)

	var feedItem model.FeedItem
	if err := db.Where("title = ?", "Feed item").First(&feedItem).Error; err != nil {
		t.Fatalf("find feed item: %v", err)
	}
	if err := db.Model(&feedItem).Updates(map[string]any{
		"reader_html":   "<p>reader body phrase for search</p>",
		"reader_source": "feed",
		"summary":       "short summary only",
	}).Error; err != nil {
		t.Fatalf("update feed item body: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/timeline?q=reader+body+phrase", nil)
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d with body %s", http.StatusOK, rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []TimelineItemDTO `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 {
		t.Fatalf("expected search results for reader_html, got body %s", rr.Body.String())
	}
	for _, item := range payload.Data {
		if item.Type == "feed_item" && item.FeedItem != nil && item.FeedItem.ID == feedItem.ID {
			return
		}
	}
	t.Fatalf("expected reader_html search to return feed item %s, got %#v", feedItem.ID, payload.Data)
}

func TestFeedRecommendationModeValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, _, _ := newFeedTestService(t)

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	for _, rawURL := range []string{
		"/api/v1/feed/recommend/articles?mode=invalid",
		"/api/v1/feed/recommend/channels?mode=nope",
	} {
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)

		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d with body %s", rawURL, rr.Code, rr.Body.String())
		}
	}
}

func TestFeedRecommendationRandomModeIsAccepted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, _, _ := newFeedTestService(t)

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	for _, rawURL := range []string{
		"/api/v1/feed/recommend/articles?mode=random",
		"/api/v1/feed/recommend/channels?mode=random",
	} {
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("expected random mode to be accepted for %s, got %d with body %s", rawURL, rr.Code, rr.Body.String())
		}
	}
}

func TestFeedRecommendationThemesReturnsCategoryThemes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, _, _ := newFeedTestService(t)

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/recommend/themes?category=blog", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected themes endpoint to return 200, got %d with body %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []struct {
			ID          string `json:"id"`
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 {
		t.Fatalf("expected blog themes, got body %s", rr.Body.String())
	}
	if payload.Data[0].ID == "" || payload.Data[0].Label == "" || payload.Data[0].Description == "" {
		t.Fatalf("expected theme dto fields, got body %s", rr.Body.String())
	}
}

func TestFeedRecommendationArticlesReturnsData(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, _ := newFeedTestService(t)

	var post model.Post
	if err := db.Preload("Channel").Where("title = ?", "Post item").First(&post).Error; err != nil {
		t.Fatalf("find post: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/recommend/articles?mode=hot", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected article recommendation to return 200, got %d with body %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []struct {
			ID          string `json:"id"`
			Title       string `json:"title"`
			Summary     string `json:"summary"`
			ContentType string `json:"content_type"`
			ImageURL    string `json:"image_url"`
			TargetPath  string `json:"target_path"`
			ScoreLabel  string `json:"score_label"`
		} `json:"data"`
		Meta struct {
			Total int64 `json:"total"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 {
		t.Fatalf("expected article recommendations, got body %s", rr.Body.String())
	}
	first := payload.Data[0]
	if first.ID == "" || first.Title == "" || first.TargetPath == "" || first.ScoreLabel == "" || first.ContentType == "" {
		t.Fatalf("expected lightweight article dto fields, got body %s", rr.Body.String())
	}
	foundInternalPost := false
	for _, item := range payload.Data {
		if item.TargetPath == "/posts/post/"+post.ID.String() {
			foundInternalPost = true
			break
		}
	}
	if !foundInternalPost {
		t.Fatalf("expected article target path %s somewhere in result, got body %s", "/posts/post/"+post.ID.String(), rr.Body.String())
	}
	if payload.Meta.Total == 0 {
		t.Fatalf("expected article recommendation meta total, got body %s", rr.Body.String())
	}
}

func TestFeedRecommendationArticlesExcludeNonPublicBlogPosts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, _ := newFeedTestService(t)

	var publicPost model.Post
	if err := db.Where("title = ?", "Post item").First(&publicPost).Error; err != nil {
		t.Fatalf("find public post: %v", err)
	}
	hidden := model.Post{
		UserID:     publicPost.UserID,
		ChannelID:  publicPost.ChannelID,
		Title:      "private recommendation candidate",
		Content:    "private body",
		Status:     "published",
		Visibility: "private",
	}
	if err := db.Create(&hidden).Error; err != nil {
		t.Fatalf("create private post: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/feed/recommend/articles?mode=hot", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("expected recommendation request to return 200, got %d: %s", response.Code, response.Body.String())
	}

	var payload struct {
		Data []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	for _, item := range payload.Data {
		if item.ID == hidden.ID.String() || item.Title == hidden.Title {
			t.Fatalf("private post must not appear in recommendations: %s", response.Body.String())
		}
	}
}

func TestFeedRecommendationArticlesFiltersByCategoryAndTheme(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, _ := newFeedTestService(t)

	aiSource := model.FeedSource{
		SourceType:   "external_rss",
		RssURL:       "https://ai.example.com/feed.xml",
		Hash:         "recommend-ai-source-hash",
		Title:        "AI Weekly",
		Category:     "blog",
		HealthStatus: "healthy",
	}
	if err := db.Create(&aiSource).Error; err != nil {
		t.Fatalf("create ai source: %v", err)
	}
	newsSource := model.FeedSource{
		SourceType:   "external_rss",
		RssURL:       "https://news.example.com/feed.xml",
		Hash:         "recommend-news-source-hash",
		Title:        "World News",
		Category:     "news",
		HealthStatus: "healthy",
	}
	if err := db.Create(&newsSource).Error; err != nil {
		t.Fatalf("create news source: %v", err)
	}
	now := time.Now().UTC()
	for _, item := range []model.FeedItem{
		{
			FeedSourceID:       aiSource.ID,
			GUID:               "recommend-ai-item",
			Title:              "AI model release",
			Summary:            "Large model tools and agents",
			ReaderQualityScore: 60,
			Link:               "https://ai.example.com/model-release",
			PublishedAt:        now,
			FetchedAt:          now,
		},
		{
			FeedSourceID:       newsSource.ID,
			GUID:               "recommend-news-item",
			Title:              "Global market update",
			Summary:            "Macroeconomic headline",
			ReaderQualityScore: 60,
			Link:               "https://news.example.com/market-update",
			PublishedAt:        now.Add(-time.Minute),
			FetchedAt:          now.Add(-time.Minute),
		},
	} {
		if err := db.Create(&item).Error; err != nil {
			t.Fatalf("create feed item: %v", err)
		}
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/recommend/articles?mode=hot&category=blog&theme=ai", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected article recommendation filter to return 200, got %d with body %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []struct {
			Title       string `json:"title"`
			ContentType string `json:"content_type"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 {
		t.Fatalf("expected filtered article recommendations, got body %s", rr.Body.String())
	}
	for _, item := range payload.Data {
		if item.ContentType != "blog" {
			t.Fatalf("expected only blog article recommendations, got body %s", rr.Body.String())
		}
		if strings.Contains(item.Title, "Global market update") {
			t.Fatalf("expected theme filter to exclude non-ai article, got body %s", rr.Body.String())
		}
	}
}

func TestFeedRecommendationArticlesIncludesExternalFeedItems(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, _ := newFeedTestService(t)

	clearFeedCanonicalBlogContent(t, db)

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/recommend/articles?mode=hot", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected article recommendation to return 200, got %d with body %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []struct {
			ID          string `json:"id"`
			Title       string `json:"title"`
			ContentType string `json:"content_type"`
			TargetPath  string `json:"target_path"`
			ScoreLabel  string `json:"score_label"`
		} `json:"data"`
		Meta struct {
			Total int64 `json:"total"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 {
		t.Fatalf("expected external feed items to appear in article recommendations, got body %s", rr.Body.String())
	}
	if payload.Data[0].ID == "" || payload.Data[0].Title == "" || payload.Data[0].TargetPath == "" || payload.Data[0].ScoreLabel == "" || payload.Data[0].ContentType == "" {
		t.Fatalf("expected lightweight recommendation dto fields, got body %s", rr.Body.String())
	}
	if payload.Meta.Total == 0 {
		t.Fatalf("expected article recommendation meta total, got body %s", rr.Body.String())
	}
}

func TestFeedRecommendationChannelsReturnsData(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)

	var channel model.Channel
	if err := db.Where("slug = ?", "alice-channel").First(&channel).Error; err != nil {
		t.Fatalf("find channel: %v", err)
	}
	if err := db.Where("source_type = ? AND source_id = ?", "internal_channel", channel.ID).Delete(&model.FeedSource{}).Error; err != nil {
		t.Fatalf("delete channel feed source: %v", err)
	}
	deletedChannel := model.Channel{
		UserID: &user.ID,
		Name:   "Deleted Channel",
		Slug:   "deleted-channel",
	}
	if err := db.Create(&deletedChannel).Error; err != nil {
		t.Fatalf("create deleted channel: %v", err)
	}
	deletedPost := model.Post{
		UserID:     user.ID,
		ChannelID:  &deletedChannel.ID,
		Title:      "Deleted channel post",
		Content:    "deleted channel content",
		Status:     "published",
		Visibility: "public",
	}
	if err := db.Create(&deletedPost).Error; err != nil {
		t.Fatalf("create deleted channel post: %v", err)
	}
	if err := db.Delete(&deletedChannel).Error; err != nil {
		t.Fatalf("soft delete channel: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	// 精选仅包含编辑目录的 RSS；内部频道契约在热门模式下验证。
	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/recommend/channels?mode=hot", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected channel recommendation to return 200, got %d with body %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []struct {
			ID          string `json:"id"`
			Title       string `json:"title"`
			Summary     string `json:"summary"`
			ContentType string `json:"content_type"`
			ImageURL    string `json:"image_url"`
			TargetPath  string `json:"target_path"`
			ScoreLabel  string `json:"score_label"`
		} `json:"data"`
		Meta struct {
			Total int64 `json:"total"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 {
		t.Fatalf("expected channel recommendations, got body %s", rr.Body.String())
	}
	first := payload.Data[0]
	if first.ID == "" || first.Title == "" || first.TargetPath == "" || first.ScoreLabel == "" || first.ContentType == "" {
		t.Fatalf("expected lightweight channel dto fields, got body %s", rr.Body.String())
	}
	foundInternalChannel := false
	for _, item := range payload.Data {
		if item.TargetPath == "/channels/"+channel.Slug {
			foundInternalChannel = true
		}
		if item.TargetPath == "/channels/"+deletedChannel.Slug {
			t.Fatalf("soft-deleted channel appeared in recommendations: %s", rr.Body.String())
		}
	}
	if !foundInternalChannel {
		t.Fatalf("expected channel target path %s somewhere in result, got body %s", "/channels/"+channel.Slug, rr.Body.String())
	}
	var recreatedSource model.FeedSource
	if err := db.Where("source_type = ? AND source_id = ?", "internal_channel", channel.ID).First(&recreatedSource).Error; err != nil {
		t.Fatalf("expected recommendation to recreate missing channel feed source: %v", err)
	}
	if payload.Meta.Total == 0 {
		t.Fatalf("expected channel recommendation meta total, got body %s", rr.Body.String())
	}
}

func TestFeedRecommendationChannelsIncludePreviewAndStats(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)

	var channel model.Channel
	if err := db.Where("slug = ?", "alice-channel").First(&channel).Error; err != nil {
		t.Fatalf("find channel: %v", err)
	}
	if err := db.Model(&channel).Update("description", "关注模型、工具、应用与研究动态").Error; err != nil {
		t.Fatalf("update channel description: %v", err)
	}

	otherUser := model.User{Username: "bob", Email: "bob@example.com", Password: "hash", Role: authctx.RoleUser, DisplayName: "Bob", IsActive: true}
	if err := db.Create(&otherUser).Error; err != nil {
		t.Fatalf("create other user: %v", err)
	}
	var channelSource model.FeedSource
	if err := db.Where("source_type = ? AND source_id = ?", "internal_channel", channel.ID).First(&channelSource).Error; err != nil {
		t.Fatalf("find channel source: %v", err)
	}
	if err := db.Create(&model.Subscription{UserID: otherUser.UUID, FeedSourceID: channelSource.ID, Title: channel.Name}).Error; err != nil {
		t.Fatalf("create second channel subscription: %v", err)
	}

	if err := db.Exec("INSERT INTO source_read_events (id, source_type, source_id, event_type, created_at) VALUES (?, ?, ?, ?, ?), (?, ?, ?, ?, ?)",
		uuid.New(), "internal_channel", channel.ID.String(), "detail_open", time.Now().Add(-2*time.Hour).UTC(),
		uuid.New(), "internal_channel", channel.ID.String(), "detail_open", time.Now().Add(-1*time.Hour).UTC(),
	).Error; err != nil {
		t.Fatalf("seed channel read events: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/recommend/channels?mode=hot", nil)
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected channel recommendation to return 200, got %d with body %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []struct {
			TargetPath           string `json:"target_path"`
			Description          string `json:"description"`
			UpdateFrequencyLabel string `json:"update_frequency_label"`
			BookmarkCount        int64  `json:"bookmark_count"`
			ReadCount            int64  `json:"read_count"`
			RecentItems          []struct {
				Title string `json:"title"`
			} `json:"recent_items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 {
		t.Fatalf("expected channel recommendations, got body %s", rr.Body.String())
	}

	var target *struct {
		TargetPath           string `json:"target_path"`
		Description          string `json:"description"`
		UpdateFrequencyLabel string `json:"update_frequency_label"`
		BookmarkCount        int64  `json:"bookmark_count"`
		ReadCount            int64  `json:"read_count"`
		RecentItems          []struct {
			Title string `json:"title"`
		} `json:"recent_items"`
	}
	for i := range payload.Data {
		if payload.Data[i].TargetPath == "/channels/"+channel.Slug {
			target = &payload.Data[i]
			break
		}
	}
	if target == nil {
		t.Fatalf("expected internal channel recommendation, got body %s", rr.Body.String())
	}
	if target.Description == "" {
		t.Fatalf("expected channel description, got body %s", rr.Body.String())
	}
	if target.UpdateFrequencyLabel == "" {
		t.Fatalf("expected update frequency label, got body %s", rr.Body.String())
	}
	if target.BookmarkCount < 2 {
		t.Fatalf("expected internal channel bookmark count >= 2, got body %s", rr.Body.String())
	}
	if target.ReadCount < 2 {
		t.Fatalf("expected internal channel read count >= 2, got body %s", rr.Body.String())
	}
	if len(target.RecentItems) == 0 || target.RecentItems[0].Title == "" {
		t.Fatalf("expected channel recent items, got body %s", rr.Body.String())
	}
}

func TestFeedRecommendationChannelsFiltersByCategoryAndTheme(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, _ := newFeedTestService(t)

	podcastSource := model.FeedSource{
		SourceType:   "external_rss",
		RssURL:       "https://podcast.example.com/feed.xml",
		Hash:         "recommend-podcast-source-hash",
		Title:        "Startup Podcast",
		Category:     "podcast",
		HealthStatus: "healthy",
	}
	if err := db.Create(&podcastSource).Error; err != nil {
		t.Fatalf("create podcast source: %v", err)
	}
	videoSource := model.FeedSource{
		SourceType:   "external_rss",
		RssURL:       "https://video.example.com/feed.xml",
		Hash:         "recommend-video-source-hash",
		Title:        "Cinema Video",
		Category:     "video",
		HealthStatus: "healthy",
	}
	if err := db.Create(&videoSource).Error; err != nil {
		t.Fatalf("create video source: %v", err)
	}
	now := time.Now().UTC()
	for _, item := range []model.FeedItem{
		{
			FeedSourceID:  podcastSource.ID,
			GUID:          "recommend-podcast-item",
			Title:         "Founder interview",
			Summary:       "Startup operators talk funding",
			Link:          "https://podcast.example.com/founder-interview",
			PublishedAt:   now,
			FetchedAt:     now,
			EnclosureType: "audio/mpeg",
		},
		{
			FeedSourceID:  videoSource.ID,
			GUID:          "recommend-video-item",
			Title:         "Movie trailer",
			Summary:       "Cinema release preview",
			Link:          "https://video.example.com/movie-trailer",
			PublishedAt:   now.Add(-time.Minute),
			FetchedAt:     now.Add(-time.Minute),
			EnclosureType: "video/mp4",
		},
	} {
		if err := db.Create(&item).Error; err != nil {
			t.Fatalf("create feed item: %v", err)
		}
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/recommend/channels?mode=hot&category=podcast&theme=startup", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected channel recommendation filter to return 200, got %d with body %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []struct {
			Title       string `json:"title"`
			ContentType string `json:"content_type"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 {
		t.Fatalf("expected filtered channel recommendations, got body %s", rr.Body.String())
	}
	for _, item := range payload.Data {
		if item.ContentType != "podcast" {
			t.Fatalf("expected only podcast channel recommendations, got body %s", rr.Body.String())
		}
		if strings.Contains(item.Title, "Cinema Video") {
			t.Fatalf("expected theme filter to exclude non-startup channel, got body %s", rr.Body.String())
		}
	}
}

func TestFeedRecommendationExternalChannelsIncludePreviewAndStats(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)

	var source model.FeedSource
	if err := db.Where("source_type = ?", "external_rss").First(&source).Error; err != nil {
		t.Fatalf("find external source: %v", err)
	}
	now := time.Now().UTC()
	for i, title := range []string{"Newest feed title", "Second feed title", "Third feed title"} {
		item := model.FeedItem{
			FeedSourceID: source.ID,
			GUID:         fmt.Sprintf("preview-guid-%d", i),
			Title:        title,
			Link:         fmt.Sprintf("https://example.com/preview/%d", i),
			PublishedAt:  now.Add(-time.Duration(i) * 24 * time.Hour),
			FetchedAt:    now.Add(-time.Duration(i) * 24 * time.Hour),
		}
		if err := db.Create(&item).Error; err != nil {
			t.Fatalf("create preview item: %v", err)
		}
	}
	secondUser := model.User{Username: "charlie", Email: "charlie@example.com", Password: "hash", Role: authctx.RoleUser, DisplayName: "Charlie", IsActive: true}
	if err := db.Create(&secondUser).Error; err != nil {
		t.Fatalf("create second user: %v", err)
	}
	if err := db.Create(&model.Subscription{UserID: secondUser.UUID, FeedSourceID: source.ID, Title: source.Title}).Error; err != nil {
		t.Fatalf("create second external subscription: %v", err)
	}

	if err := db.Exec("INSERT INTO source_read_events (id, source_type, source_id, event_type, created_at) VALUES (?, ?, ?, ?, ?), (?, ?, ?, ?, ?), (?, ?, ?, ?, ?)",
		uuid.New(), "external_rss", source.ID.String(), "detail_open", now.Add(-3*time.Hour),
		uuid.New(), "external_rss", source.ID.String(), "original_click", now.Add(-2*time.Hour),
		uuid.New(), "external_rss", source.ID.String(), "original_click", now.Add(-1*time.Hour),
	).Error; err != nil {
		t.Fatalf("seed external source read events: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/recommend/channels?mode=hot", nil)
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected external channel recommendation to return 200, got %d with body %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []struct {
			Title                string `json:"title"`
			Description          string `json:"description"`
			UpdateFrequencyLabel string `json:"update_frequency_label"`
			BookmarkCount        int64  `json:"bookmark_count"`
			ReadCount            int64  `json:"read_count"`
			RecentItems          []struct {
				Title string `json:"title"`
			} `json:"recent_items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 {
		t.Fatalf("expected channel recommendations, got body %s", rr.Body.String())
	}

	var target *struct {
		Title                string `json:"title"`
		Description          string `json:"description"`
		UpdateFrequencyLabel string `json:"update_frequency_label"`
		BookmarkCount        int64  `json:"bookmark_count"`
		ReadCount            int64  `json:"read_count"`
		RecentItems          []struct {
			Title string `json:"title"`
		} `json:"recent_items"`
	}
	for i := range payload.Data {
		if payload.Data[i].Title == source.Title {
			target = &payload.Data[i]
			break
		}
	}
	if target == nil {
		t.Fatalf("expected external source recommendation, got body %s", rr.Body.String())
	}
	if target.BookmarkCount < 2 {
		t.Fatalf("expected external source bookmark count >= 2, got body %s", rr.Body.String())
	}
	if target.ReadCount < 3 {
		t.Fatalf("expected external source read count >= 3, got body %s", rr.Body.String())
	}
	if target.UpdateFrequencyLabel == "" {
		t.Fatalf("expected external source update frequency label, got body %s", rr.Body.String())
	}
	if len(target.RecentItems) < 3 {
		t.Fatalf("expected external source recent items, got body %s", rr.Body.String())
	}
}

func TestFeedRecommendationChannelsIncludesExternalSources(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, _ := newFeedTestService(t)

	clearFeedCanonicalBlogContent(t, db)

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/recommend/channels?mode=hot", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected channel recommendation to return 200, got %d with body %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []struct {
			ID          string `json:"id"`
			Title       string `json:"title"`
			ContentType string `json:"content_type"`
			TargetPath  string `json:"target_path"`
			ScoreLabel  string `json:"score_label"`
		} `json:"data"`
		Meta struct {
			Total int64 `json:"total"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Data) == 0 {
		t.Fatalf("expected external sources to appear in channel recommendations, got body %s", rr.Body.String())
	}
	if payload.Data[0].ID == "" || payload.Data[0].Title == "" || payload.Data[0].TargetPath == "" || payload.Data[0].ScoreLabel == "" || payload.Data[0].ContentType == "" {
		t.Fatalf("expected lightweight recommendation dto fields, got body %s", rr.Body.String())
	}
	if payload.Meta.Total == 0 {
		t.Fatalf("expected channel recommendation meta total, got body %s", rr.Body.String())
	}
}

func TestFeedRecommendationChannelsDeduplicatesMirroredInternalAndRSSSources(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, _ := newFeedTestService(t)

	var channel model.Channel
	if err := db.Where("slug = ?", "alice-channel").First(&channel).Error; err != nil {
		t.Fatalf("find internal channel: %v", err)
	}

	mirror := model.FeedSource{
		SourceType: "external_rss",
		RssURL:     "https://mirror.example.com/alice.xml",
		Hash:       "alice-channel-rss-mirror",
		Title:      channel.Name,
		Category:   "blog",
	}
	if err := db.Create(&mirror).Error; err != nil {
		t.Fatalf("create mirrored RSS source: %v", err)
	}
	publishedAt := time.Now().UTC()
	for index, title := range []string{"Post item", "Channel post", "Collection post"} {
		item := model.FeedItem{
			FeedSourceID: mirror.ID,
			GUID:         fmt.Sprintf("alice-channel-mirror-%d", index),
			Title:        title,
			Link:         fmt.Sprintf("https://mirror.example.com/posts/%d", index),
			PublishedAt:  publishedAt.Add(-time.Duration(index) * time.Hour),
			FetchedAt:    publishedAt,
		}
		if err := db.Create(&item).Error; err != nil {
			t.Fatalf("create mirrored RSS item: %v", err)
		}
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/recommend/channels?mode=hot", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected channel recommendations to return 200, got %d with body %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Data []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"data"`
		Meta struct {
			Total int64 `json:"total"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	matching := 0
	for _, item := range payload.Data {
		if item.Title == channel.Name {
			matching++
		}
	}
	if matching != 1 {
		t.Fatalf("expected one recommendation for mirrored source %q, got %d in %+v", channel.Name, matching, payload.Data)
	}
	if payload.Meta.Total != int64(len(payload.Data)) {
		t.Fatalf("expected deduplicated total %d, got %d", len(payload.Data), payload.Meta.Total)
	}
}

func TestMarkUnreadHandlerDeletesReadRecord(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)

	var feedItem model.FeedItem
	if err := db.Where("title = ?", "Feed item").First(&feedItem).Error; err != nil {
		t.Fatalf("find feed item: %v", err)
	}
	if err := db.Create(&model.FeedItemRead{UserID: user.ID, FeedItemID: feedItem.ID, ReadAt: time.Now().UTC()}).Error; err != nil {
		t.Fatalf("create feed item read: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)

	body := []byte(`{"feed_item_ids":["` + feedItem.ID.String() + `"]}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/feed/timeline/mark-unread", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected mark-unread to return 200, got %d with body %s", rr.Code, rr.Body.String())
	}
	var count int64
	if err := db.Model(&model.FeedItemRead{}).Where("user_id = ? AND feed_item_id = ?", user.ID, feedItem.ID).Count(&count).Error; err != nil {
		t.Fatalf("count feed item reads: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected mark-unread to delete read record, got %d", count)
	}
}

func TestSubscriptionReadHandlersScopeItemsToOwnedSubscription(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)

	var subscription model.Subscription
	if err := db.Where("user_id = ?", user.ID).First(&subscription).Error; err != nil {
		t.Fatalf("find subscription: %v", err)
	}
	items := []model.FeedItem{
		{FeedSourceID: subscription.FeedSourceID, GUID: "subscription-read-1", Title: "First", PublishedAt: time.Now().UTC(), FetchedAt: time.Now().UTC()},
		{FeedSourceID: subscription.FeedSourceID, GUID: "subscription-read-2", Title: "Second", PublishedAt: time.Now().UTC(), FetchedAt: time.Now().UTC()},
	}
	if err := db.Create(&items).Error; err != nil {
		t.Fatalf("create feed items: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	request := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr
	}

	readPath := fmt.Sprintf("/api/v1/feed/subscriptions/%s/mark-read", subscription.ID)
	if rr := request(http.MethodPost, readPath); rr.Code != http.StatusOK {
		t.Fatalf("mark subscription read status=%d body=%s", rr.Code, rr.Body.String())
	}
	var readCount int64
	if err := db.Model(&model.FeedItemRead{}).Where("user_id = ? AND feed_item_id IN ?", user.ID, []uuid.UUID{items[0].ID, items[1].ID}).Count(&readCount).Error; err != nil {
		t.Fatalf("count subscription reads: %v", err)
	}
	if readCount != 2 {
		t.Fatalf("expected both subscription items marked read, got %d", readCount)
	}

	unreadPath := fmt.Sprintf("/api/v1/feed/subscriptions/%s/mark-unread", subscription.ID)
	if rr := request(http.MethodPost, unreadPath); rr.Code != http.StatusOK {
		t.Fatalf("mark subscription unread status=%d body=%s", rr.Code, rr.Body.String())
	}
	if err := db.Model(&model.FeedItemRead{}).Where("user_id = ? AND feed_item_id IN ?", user.ID, []uuid.UUID{items[0].ID, items[1].ID}).Count(&readCount).Error; err != nil {
		t.Fatalf("count subscription reads after unread: %v", err)
	}
	if readCount != 0 {
		t.Fatalf("expected subscription items marked unread, got %d", readCount)
	}
}

func TestSubscriptionReadHandlersRejectForeignSubscription(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)
	other := model.User{Username: "feed-foreign", Email: "feed-foreign@example.com", Password: "hash", Role: authctx.RoleUser, IsActive: true}
	if err := db.Create(&other).Error; err != nil {
		t.Fatalf("create other user: %v", err)
	}
	var subscription model.Subscription
	if err := db.Where("user_id = ?", user.ID).First(&subscription).Error; err != nil {
		t.Fatalf("find subscription: %v", err)
	}
	subscription.ID = uuid.New()
	subscription.UserID = other.UUID
	if err := db.Create(&subscription).Error; err != nil {
		t.Fatalf("create foreign subscription: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/feed/subscriptions/%s/mark-read", subscription.ID), nil)
	req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected foreign subscription to return 404, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestListSubscriptionDiagnosticsReturnsOwnedRSSHistory(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)
	if err := db.AutoMigrate(&model.FeedSourceDiagnostic{}); err != nil {
		t.Fatalf("migrate source diagnostics: %v", err)
	}
	var source model.FeedSource
	if err := db.Where("source_type = ?", "external_rss").First(&source).Error; err != nil {
		t.Fatalf("find external source: %v", err)
	}
	var subscription model.Subscription
	if err := db.Where("user_id = ? AND feed_source_id = ?", user.ID, source.ID).First(&subscription).Error; err != nil {
		t.Fatalf("find external subscription: %v", err)
	}

	recoveredAt := time.Date(2026, 8, 27, 10, 0, 0, 0, time.UTC)
	if err := db.Create(&[]model.FeedSourceDiagnostic{
		{
			FeedSourceID: source.ID,
			Kind:         "rss_fetch_recovered",
			ErrorCode:    "request_failed",
			Message:      "RSS fetch recovered",
			AttemptCount: 3,
			RecoveredAt:  &recoveredAt,
			Base:         model.Base{CreatedAt: recoveredAt},
		},
		{
			FeedSourceID: source.ID,
			Kind:         "rss_fetch_failure",
			ErrorCode:    "http_429",
			Message:      "feed returned HTTP 429",
			AttemptCount: 4,
			Base:         model.Base{CreatedAt: recoveredAt.Add(time.Minute)},
		},
		{
			FeedSourceID: source.ID,
			Kind:         "reused",
			Message:      "full text reused",
			Base:         model.Base{CreatedAt: recoveredAt.Add(2 * time.Minute)},
		},
	}).Error; err != nil {
		t.Fatalf("create diagnostics: %v", err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	request := func(currentUser authctx.CurrentUser) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/feed/subscriptions/%s/diagnostics", subscription.ID), nil)
		req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, currentUser))
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr
	}

	rr := request(user)
	if rr.Code != http.StatusOK {
		t.Fatalf("list diagnostics status=%d body=%s", rr.Code, rr.Body.String())
	}
	var payload struct {
		Data []struct {
			Kind         string     `json:"kind"`
			ErrorCode    string     `json:"error_code"`
			AttemptCount int        `json:"attempt_count"`
			RecoveredAt  *time.Time `json:"recovered_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode diagnostics response: %v", err)
	}
	if len(payload.Data) != 2 || payload.Data[0].Kind != "rss_fetch_failure" || payload.Data[0].ErrorCode != "http_429" || payload.Data[0].AttemptCount != 4 || payload.Data[1].Kind != "rss_fetch_recovered" || payload.Data[1].RecoveredAt == nil {
		t.Fatalf("unexpected diagnostics response: %#v", payload.Data)
	}

	other := model.User{Username: "diagnostics-other", Email: "diagnostics-other@example.com", Password: "hash", Role: authctx.RoleUser, IsActive: true}
	if err := db.Create(&other).Error; err != nil {
		t.Fatalf("create other user: %v", err)
	}
	if rr := request(authctx.CurrentUser{ID: other.UUID, Username: other.Username, Role: authctx.RoleUser}); rr.Code != http.StatusNotFound {
		t.Fatalf("expected foreign diagnostics request to return 404, got %d: %s", rr.Code, rr.Body.String())
	}
}
