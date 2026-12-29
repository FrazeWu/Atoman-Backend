package feed

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/service"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 用 IP 字面量避免测试依赖 DNS；该地址是公网地址，能通过 SSRF 检查。
const savedPageTestURL = "https://93.184.216.34/notes/private-page"

type savedPageHarness struct {
	t        *testing.T
	db       *gorm.DB
	router   *gin.Engine
	owner    string
	stranger string
	ownerID  authctx.CurrentUser
	other    authctx.CurrentUser
}

func newSavedPageHarness(t *testing.T) savedPageHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc, db, owner := newFeedTestService(t)
	// 生产库由迁移建立这个唯一索引，保存幂等依赖它。
	if err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_feed_items_source_guid ON feed_items (feed_source_id, guid)`).Error; err != nil {
		t.Fatal(err)
	}
	strangerRow := model.User{Username: "saved-stranger", Email: "saved-stranger@example.com", Password: "hash", Role: authctx.RoleUser, DisplayName: "Stranger", IsActive: true}
	if err := db.Create(&strangerRow).Error; err != nil {
		t.Fatal(err)
	}
	stranger := authctx.CurrentUser{ID: strangerRow.UUID, Username: strangerRow.Username, Role: authctx.RoleUser}
	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), svc)
	return savedPageHarness{
		t: t, db: db, router: router,
		owner:    "Bearer " + signedFeedHTTPTokenForTest(t, db, owner),
		stranger: "Bearer " + signedFeedHTTPTokenForTest(t, db, stranger),
		ownerID:  owner, other: stranger,
	}
}

func (h savedPageHarness) do(method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func (h savedPageHarness) save(token, body string) (SavedPageResponse, *httptest.ResponseRecorder) {
	rec := h.do(http.MethodPost, "/api/v1/feed/saved-pages", token, body)
	var payload struct {
		Data SavedPageResponse `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &payload)
	return payload.Data, rec
}

func TestSavePageIsIdempotentAndJoinsReadingList(t *testing.T) {
	h := newSavedPageHarness(t)
	first, rec := h.save(h.owner, `{"url":"`+savedPageTestURL+`?utm_source=x#top","title":"  私藏网页  "}`)
	if rec.Code != http.StatusCreated || !first.Created || first.Title != "私藏网页" {
		t.Fatalf("first save = %d %s", rec.Code, rec.Body.String())
	}
	if first.Link != savedPageTestURL || first.FullTextStatus != service.FullTextStatusPending {
		t.Fatalf("link/full text = %q %q", first.Link, first.FullTextStatus)
	}
	// 同一网页（不同片段、跟踪参数、末尾斜杠）重复保存返回原条目，且仍在稍后阅读里。
	again, rec := h.save(h.owner, `{"url":"`+savedPageTestURL+`/#other"}`)
	if rec.Code != http.StatusOK || again.Created || again.FeedItemID != first.FeedItemID {
		t.Fatalf("second save = %d %s", rec.Code, rec.Body.String())
	}
	var count int64
	h.db.Model(&model.ReadingListItem{}).Where("user_id = ? AND target_id = ?", h.ownerID.ID, first.FeedItemID).Count(&count)
	if count != 1 {
		t.Fatalf("reading list rows = %d, want 1", count)
	}
	var source model.FeedSource
	if err := h.db.Joins("JOIN feed_items ON feed_items.feed_source_id = feed_sources.id").First(&source, "feed_items.id = ?", first.FeedItemID).Error; err != nil {
		t.Fatal(err)
	}
	if source.SourceType != model.SourceTypeSavedPage || source.SourceID == nil || *source.SourceID != h.ownerID.ID || !source.FullTextEnabled {
		t.Fatalf("source = %+v", source)
	}
	// 保存网页不产生订阅，订阅列表里看不到这个来源。
	var subs int64
	h.db.Model(&model.Subscription{}).Where("feed_source_id = ?", source.ID).Count(&subs)
	if subs != 0 {
		t.Fatalf("saved pages must not create subscriptions, got %d", subs)
	}

	for _, body := range []string{`{"url":"http://127.0.0.1/admin"}`, `{"url":"http://10.0.0.8/x"}`, `{"url":"ftp://93.184.216.34/x"}`, `{"url":"https://user:pw@93.184.216.34/x"}`, `{"url":""}`} {
		if _, rec := h.save(h.owner, body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s must be rejected: %d %s", body, rec.Code, rec.Body.String())
		}
	}
	if _, rec := h.save("", `{"url":"`+savedPageTestURL+`"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous save = %d", rec.Code)
	}
}

func TestSavedPagesAreVisibleOnlyToOwner(t *testing.T) {
	h := newSavedPageHarness(t)
	const title = "仅本人可见的私藏网页"
	saved, rec := h.save(h.owner, `{"url":"`+savedPageTestURL+`","title":"`+title+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("save = %d %s", rec.Code, rec.Body.String())
	}
	// 模拟正文已抓取，确保各列表有可展示的内容。
	if err := h.db.Model(&model.FeedItem{}).Where("id = ?", saved.FeedItemID).Updates(map[string]any{
		"summary": title, "reader_html": "<p>" + title + "</p>", "full_text_status": service.FullTextStatusSuccess,
	}).Error; err != nil {
		t.Fatal(err)
	}
	itemPath := "/api/v1/feed/items/" + saved.FeedItemID.String()
	target := `{"target_type":"feed_item","target_id":"` + saved.FeedItemID.String() + `"}`

	if rec := h.do(http.MethodGet, itemPath, h.owner, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), title) {
		t.Fatalf("owner must read the saved page: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodGet, "/api/v1/feed/reading-list", h.owner, ""); !strings.Contains(rec.Body.String(), title) {
		t.Fatalf("owner reading list must include it: %s", rec.Body.String())
	}

	assertHidden := func(label string) {
		t.Helper()
		if rec := h.do(http.MethodGet, itemPath, h.stranger, ""); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), title) {
			t.Fatalf("%s: stranger item GET = %d %s", label, rec.Code, rec.Body.String())
		}
		if rec := h.do(http.MethodGet, itemPath, "", ""); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: anonymous item GET = %d", label, rec.Code)
		}
		if rec := h.do(http.MethodPost, "/api/v1/feed/reading-list", h.stranger, target); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: stranger reading-list add = %d %s", label, rec.Code, rec.Body.String())
		}
		if rec := h.do(http.MethodPost, "/api/v1/feed/timeline/star", h.stranger, `{"feed_item_id":"`+saved.FeedItemID.String()+`"}`); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: stranger star = %d %s", label, rec.Code, rec.Body.String())
		}
		for _, path := range []string{"/api/v1/feed/reading-list", "/api/v1/feed/stars", "/api/v1/feed/timeline?limit=50"} {
			if rec := h.do(http.MethodGet, path, h.stranger, ""); strings.Contains(rec.Body.String(), title) {
				t.Fatalf("%s: %s leaks the saved page to a stranger: %s", label, path, rec.Body.String())
			}
		}
		for _, path := range []string{
			"/api/v1/feed/explore?limit=50",
			"/api/v1/feed/explore?limit=50&hide_duplicates=true",
			"/api/v1/feed/explore?limit=50&search=" + "私藏",
			"/api/v1/feed/explore?limit=50&source_type=saved_page",
			"/api/v1/feed/rss/recent?limit=50",
			"/api/v1/feed/timeline?limit=50&hide_duplicates=true",
			"/api/v1/feed/recommend/articles?limit=50",
		} {
			for _, token := range []string{"", h.stranger, h.owner} {
				if rec := h.do(http.MethodGet, path, token, ""); strings.Contains(rec.Body.String(), title) {
					t.Fatalf("%s: public list %s exposes the saved page: %s", label, path, rec.Body.String())
				}
			}
		}
		if rec := h.do(http.MethodPut, itemPath+"/rating", h.owner, `{"score":8}`); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: saved pages cannot be rated publicly: %d", label, rec.Code)
		}
	}
	assertHidden("baseline")

	// 订阅关系不授予已保存网页的访问权：即使陌生人有该来源的订阅行，也读不到。
	var source model.FeedSource
	if err := h.db.Joins("JOIN feed_items ON feed_items.feed_source_id = feed_sources.id").First(&source, "feed_items.id = ?", saved.FeedItemID).Error; err != nil {
		t.Fatal(err)
	}
	if rec := h.do(http.MethodPost, "/api/v1/feed/sources/batch-subscribe", h.stranger, `{"source_ids":["`+source.ID.String()+`"]}`); !strings.Contains(rec.Body.String(), `"created":0`) {
		t.Fatalf("strangers must not subscribe to a private source: %d %s", rec.Code, rec.Body.String())
	}
	if err := h.db.Create(&model.Subscription{UserID: h.other.ID, FeedSourceID: source.ID, Title: "x"}).Error; err != nil {
		t.Fatal(err)
	}
	assertHidden("stranger subscribed")
	if rec := h.do(http.MethodGet, "/api/v1/feed/timeline?limit=50", h.owner, ""); strings.Contains(rec.Body.String(), title) {
		t.Fatalf("saved pages live in the reading list, not the timeline: %s", rec.Body.String())
	}
}
