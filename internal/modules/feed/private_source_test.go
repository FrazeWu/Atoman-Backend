package feed

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"

	"github.com/gin-gonic/gin"
)

func TestNewsletterItemsAreVisibleOnlyToSubscriber(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, owner := newFeedTestService(t)
	stranger := model.User{Username: "stranger", Email: "stranger@example.com", Password: "hash", Role: authctx.RoleUser, DisplayName: "Stranger", IsActive: true}
	if err := db.Create(&stranger).Error; err != nil {
		t.Fatal(err)
	}
	source := model.FeedSource{SourceType: model.SourceTypeNewsletter, Provider: "newsletter", Hash: "newsletter-private-hash", Title: "周刊"}
	if err := db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Subscription{UserID: owner.ID, FeedSourceID: source.ID, Title: "周刊"}).Error; err != nil {
		t.Fatal(err)
	}
	item := model.FeedItem{FeedSourceID: source.ID, GUID: "<private-1>", Title: "私有来信", PublishedAt: time.Now(), FeedContentHTML: "<p>仅订阅者可见</p>"}
	if err := db.Create(&item).Error; err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	ownerToken := "Bearer " + signedFeedHTTPTokenForTest(t, db, owner)
	strangerToken := "Bearer " + signedFeedHTTPTokenForTest(t, db, authctx.CurrentUser{ID: stranger.UUID, Username: stranger.Username, Role: authctx.RoleUser})
	do := func(method, path, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	itemPath := "/api/v1/feed/items/" + item.ID.String()

	if rec := do(http.MethodGet, itemPath, ownerToken, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "私有来信") {
		t.Fatalf("subscriber should read the item: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodGet, itemPath, strangerToken, ""); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "私有来信") {
		t.Fatalf("other users must not read it: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodGet, itemPath, "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("anonymous visitors must not read it: %d", rec.Code)
	}

	readingList := `{"target_type":"feed_item","target_id":"` + item.ID.String() + `"}`
	if rec := do(http.MethodPost, "/api/v1/feed/reading-list", strangerToken, readingList); rec.Code != http.StatusNotFound {
		t.Fatalf("other users must not save it to their reading list: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/v1/feed/reading-list", ownerToken, readingList); rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
		t.Fatalf("subscriber should save it to the reading list: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPut, itemPath+"/rating", ownerToken, `{"score":8}`); rec.Code != http.StatusNotFound {
		t.Fatalf("newsletter items cannot be rated: %d", rec.Code)
	}

	// 取消订阅后，原订阅者也不能再读。
	if err := db.Where("user_id = ?", owner.ID).Delete(&model.Subscription{}).Error; err != nil {
		t.Fatal(err)
	}
	if rec := do(http.MethodGet, itemPath, ownerToken, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unsubscribed users lose access: %d", rec.Code)
	}
}

func TestNewsletterItemsAppearInSubscriberTimelineOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, owner := newFeedTestService(t)
	stranger := model.User{Username: "stranger2", Email: "stranger2@example.com", Password: "hash", Role: authctx.RoleUser, DisplayName: "Stranger", IsActive: true}
	if err := db.Create(&stranger).Error; err != nil {
		t.Fatal(err)
	}
	source := model.FeedSource{SourceType: model.SourceTypeNewsletter, Provider: "newsletter", Hash: "newsletter-timeline-hash", Title: "周刊"}
	if err := db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Subscription{UserID: owner.ID, FeedSourceID: source.ID, Title: "周刊"}).Error; err != nil {
		t.Fatal(err)
	}
	item := model.FeedItem{FeedSourceID: source.ID, GUID: "<timeline-1>", Title: "时间线来信", PublishedAt: time.Now(), FeedContentHTML: "<p>正文</p>"}
	if err := db.Create(&item).Error; err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	timeline := func(user authctx.CurrentUser) string {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/timeline?limit=50", nil)
		req.Header.Set("Authorization", "Bearer "+signedFeedHTTPTokenForTest(t, db, user))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("timeline = %d %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if body := timeline(owner); !strings.Contains(body, "时间线来信") {
		t.Fatalf("subscriber timeline must include the newsletter item: %s", body)
	}
	if body := timeline(authctx.CurrentUser{ID: stranger.UUID, Username: stranger.Username, Role: authctx.RoleUser}); strings.Contains(body, "时间线来信") {
		t.Fatalf("other users' timelines must not include it: %s", body)
	}
	for _, path := range []string{"/api/v1/feed/explore?limit=50", "/api/v1/feed/rss/recent?limit=50"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), "时间线来信") {
			t.Fatalf("%s must not expose private newsletter items", path)
		}
	}
}
