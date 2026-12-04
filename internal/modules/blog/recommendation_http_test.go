package blog

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
)

func TestBlogRecommendationsWithoutPersonalizationUseLatestLabelAndOrder(t *testing.T) {
	service, db, user := newBlogHTTPTestService(t)
	channel, err := service.CreateDefaultChannelForUser(user.ID, "Alice")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	older := time.Now().UTC().Add(-48 * time.Hour)
	newer := older.Add(24 * time.Hour)
	posts := []model.Post{
		{
			UserID: user.ID, ChannelID: &channel.ID, Title: "较早的热门文章", Content: "旧文章内容",
			Status: "published", Visibility: "public", PublishedAt: &older, ViewCount: 10000,
		},
		{
			UserID: user.ID, ChannelID: &channel.ID, Title: "最新文章", Content: "新文章内容",
			Status: "published", Visibility: "public", PublishedAt: &newer,
		},
	}
	for index := range posts {
		if err := db.Create(&posts[index]).Error; err != nil {
			t.Fatalf("create post: %v", err)
		}
	}
	preference := model.BlogRecommendationPreference{UserID: user.ID, Enabled: true}
	if err := db.Create(&preference).Error; err != nil {
		t.Fatalf("create recommendation preference: %v", err)
	}
	if err := db.Model(&preference).Update("enabled", false).Error; err != nil {
		t.Fatalf("disable personalization: %v", err)
	}

	for _, viewer := range []struct {
		name    string
		current *authctx.CurrentUser
	}{
		{name: "anonymous"},
		{name: "personalization_disabled", current: &user},
	} {
		for _, mode := range []string{"hot", "featured", "discover"} {
			t.Run(viewer.name+"/"+mode, func(t *testing.T) {
				response := httptest.NewRecorder()
				router := newBlogHTTPRouter(service, viewer.current)
				router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/blog/recommend/posts?mode="+mode+"&page=1&page_size=20", nil))
				if response.Code != http.StatusOK {
					t.Fatalf("expected 200, got %d: %s", response.Code, response.Body.String())
				}
				var body struct {
					Data []RecommendationItemDTO `json:"data"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
					t.Fatalf("decode response: %v", err)
				}
				if len(body.Data) != 2 || body.Data[0].ID != posts[1].ID.String() || body.Data[1].ID != posts[0].ID.String() {
					t.Fatalf("expected latest-first order regardless of views, got %#v", body.Data)
				}
				for _, item := range body.Data {
					if item.ScoreLabel != "最新发布" {
						t.Fatalf("expected latest label instead of timestamp score, got %q", item.ScoreLabel)
					}
				}
			})
		}
	}
}
