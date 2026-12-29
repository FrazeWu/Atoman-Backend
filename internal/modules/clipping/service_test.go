package clipping

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"atoman/internal/middleware"
	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/authsession"
	"atoman/internal/testdb"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type clipHarness struct {
	db       *gorm.DB
	router   *gin.Engine
	owner    model.User
	stranger model.User
	ownerTok string
	otherTok string
}

func token(t *testing.T, db *gorm.DB, user model.User) string {
	t.Helper()
	credentials, err := authsession.New(db).Create(user.UUID, authsession.KindAPI)
	if err != nil {
		t.Fatal(err)
	}
	return "Bearer " + credentials.Token
}

func newClipHarness(t *testing.T) clipHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	middleware.SetAuthDB(db)
	t.Cleanup(func() { middleware.SetAuthDB(nil) })
	testdb.Migrate(t, db, &model.User{}, &model.AuthSession{}, &model.FeedSource{}, &model.SubscriptionGroup{}, &model.Subscription{}, &model.FeedItem{}, &model.WebClipping{})
	owner := model.User{Username: "clip-owner", Email: "clip-owner@example.com", Password: "hash", Role: authctx.RoleUser, DisplayName: "Owner", IsActive: true}
	stranger := model.User{Username: "clip-stranger", Email: "clip-stranger@example.com", Password: "hash", Role: authctx.RoleUser, DisplayName: "Stranger", IsActive: true}
	for _, u := range []*model.User{&owner, &stranger} {
		if err := db.Create(u).Error; err != nil {
			t.Fatal(err)
		}
	}
	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/clippings"), NewService(db))
	return clipHarness{db: db, router: router, owner: owner, stranger: stranger, ownerTok: token(t, db, owner), otherTok: token(t, db, stranger)}
}

func (h clipHarness) do(method, path, tok, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", tok)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func (h clipHarness) savedPage(t *testing.T, owner model.User, title string) model.FeedItem {
	t.Helper()
	ownerID := owner.UUID
	source := model.FeedSource{SourceType: model.SourceTypeSavedPage, SourceID: &ownerID, Provider: "saved_page", Hash: "clip-src-" + owner.Username, Title: "已保存网页"}
	if err := h.db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	item := model.FeedItem{FeedSourceID: source.ID, GUID: "saved:" + title, Title: title, Link: "https://93.184.216.34/" + owner.Username}
	if err := h.db.Create(&item).Error; err != nil {
		t.Fatal(err)
	}
	return item
}

func TestClippingsArePrivateToTheirAuthor(t *testing.T) {
	h := newClipHarness(t)
	item := h.savedPage(t, h.owner, "主人的网页")

	rec := h.do(http.MethodPost, "/api/v1/clippings", h.ownerTok, `{"feed_item_id":"`+item.ID.String()+`","quote":"  这是一段摘录  ","note":"想法","prefix":"`+strings.Repeat("前", 60)+`","color":"yellow"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Data model.WebClipping `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	clip := created.Data
	if clip.Quote != "这是一段摘录" || clip.PageURL != item.Link || clip.PageTitle != "主人的网页" || len([]rune(clip.Prefix)) != MaxContextRunes {
		t.Fatalf("clip = %+v", clip)
	}
	if rec := h.do(http.MethodPost, "/api/v1/clippings", h.ownerTok, `{"url":"https://example.com/x","quote":"任意网页摘录"}`); rec.Code != http.StatusCreated {
		t.Fatalf("url clip = %d %s", rec.Code, rec.Body.String())
	}

	// 陌生人不能拿别人的已保存网页做摘录，也就无法借摘录读出标题和地址。
	if rec := h.do(http.MethodPost, "/api/v1/clippings", h.otherTok, `{"feed_item_id":"`+item.ID.String()+`","quote":"偷看"}`); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "主人的网页") {
		t.Fatalf("stranger clip on private item = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodGet, "/api/v1/clippings", h.otherTok, ""); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "摘录") {
		t.Fatalf("stranger list = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodGet, "/api/v1/clippings?feed_item_id="+item.ID.String(), h.otherTok, ""); strings.Contains(rec.Body.String(), "这是一段摘录") {
		t.Fatalf("stranger filtered list leaks: %s", rec.Body.String())
	}
	if rec := h.do(http.MethodDelete, "/api/v1/clippings/"+clip.ID.String(), h.otherTok, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("stranger delete = %d", rec.Code)
	}
	if rec := h.do(http.MethodGet, "/api/v1/clippings", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous list = %d", rec.Code)
	}

	rec = h.do(http.MethodGet, "/api/v1/clippings?feed_item_id="+item.ID.String(), h.ownerTok, "")
	if !strings.Contains(rec.Body.String(), "这是一段摘录") || strings.Contains(rec.Body.String(), "任意网页摘录") || !strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("owner filtered list = %s", rec.Body.String())
	}
	if rec := h.do(http.MethodGet, "/api/v1/clippings?page_size=1", h.ownerTok, ""); !strings.Contains(rec.Body.String(), `"total":2`) || !strings.Contains(rec.Body.String(), `"has_more":true`) {
		t.Fatalf("owner paged list = %s", rec.Body.String())
	}
	if rec := h.do(http.MethodDelete, "/api/v1/clippings/"+clip.ID.String(), h.ownerTok, ""); rec.Code != http.StatusOK {
		t.Fatalf("owner delete = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodDelete, "/api/v1/clippings/"+clip.ID.String(), h.ownerTok, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("second delete = %d", rec.Code)
	}
}

func TestClippingValidation(t *testing.T) {
	h := newClipHarness(t)
	cases := map[string]string{
		"empty quote":  `{"url":"https://example.com","quote":"  "}`,
		"long quote":   `{"url":"https://example.com","quote":"` + strings.Repeat("字", MaxQuoteRunes+1) + `"}`,
		"long note":    `{"url":"https://example.com","quote":"a","note":"` + strings.Repeat("字", MaxNoteRunes+1) + `"}`,
		"bad color":    `{"url":"https://example.com","quote":"a","color":"red"}`,
		"bad url":      `{"url":"javascript:alert(1)","quote":"a"}`,
		"no target":    `{"quote":"a"}`,
		"missing item": `{"feed_item_id":"` + uuid.NewString() + `","quote":"a"}`,
		"userinfo url": `{"url":"https://u:p@example.com","quote":"a"}`,
	}
	for name, body := range cases {
		rec := h.do(http.MethodPost, "/api/v1/clippings", h.ownerTok, body)
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if rec := h.do(http.MethodPost, "/api/v1/clippings", h.ownerTok, `{"url":"https://example.com","quote":"`+strings.Repeat("字", MaxQuoteRunes)+`"}`); rec.Code != http.StatusCreated {
		t.Fatalf("2000-rune quote must be accepted: %d", rec.Code)
	}
}
