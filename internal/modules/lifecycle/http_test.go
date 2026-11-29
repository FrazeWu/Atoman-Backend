package lifecycle

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"

	"github.com/gin-gonic/gin"
)

func lifecycleRouter(service *Service, user authctx.CurrentUser) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	group := r.Group("/api/v1/content")
	group.Use(func(c *gin.Context) { authctx.SetCurrentUser(c, user); c.Next() })
	RegisterRoutes(group, service)
	return r
}

func TestLifecycleHTTPRecordsProgressAndListsContinue(t *testing.T) {
	fixture := newLifecycleFixture(t)
	r := lifecycleRouter(fixture.service, fixture.viewer)
	body := `{"module":"blog","content_id":"` + fixture.post.ID.String() + `","progress":0.5,"position_sec":60,"duration_sec":120,"source":"discover"}`
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/content/progress", bytes.NewBufferString(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("save progress: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/content/continue?module=blog", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list continue: %d %s", w.Code, w.Body.String())
	}
	var response struct {
		Data []ContinueItem `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Data) != 1 || response.Data[0].ContentID != fixture.post.ID {
		t.Fatalf("unexpected response: %s", w.Body.String())
	}
}

func TestLifecycleHTTPSchedulesOwnedContent(t *testing.T) {
	fixture := newLifecycleFixture(t)
	if err := fixture.db.Model(&fixture.post).Updates(map[string]any{"status": "draft", "published_at": nil}).Error; err != nil {
		t.Fatal(err)
	}
	r := lifecycleRouter(fixture.service, fixture.owner)
	publishAt := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	body := `{"publish_at":"` + publishAt + `"}`
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/content/blog/"+fixture.post.ID.String()+"/schedule", bytes.NewBufferString(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("schedule: %d %s", w.Code, w.Body.String())
	}
}

func TestLifecycleHTTPRetriesFailedBlogSchedule(t *testing.T) {
	fixture := newLifecycleFixture(t)
	now := time.Now().UTC()
	if err := fixture.db.Model(&model.ContentEntry{}).Where("id = ?", fixture.post.ID).Updates(map[string]any{"status": "scheduled", "published_at": nil, "scheduled_at": now.Add(-time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Create(&model.BlogPublishSchedule{
		ContentID: fixture.post.ID, AuthorID: fixture.owner.ID, PublishAt: now.Add(-time.Hour), Timezone: "UTC",
		Status: "failed", NextRunAt: now.Add(-time.Hour), LastError: "publish unavailable",
	}).Error; err != nil {
		t.Fatal(err)
	}
	r := lifecycleRouter(fixture.service, fixture.owner)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/content/blog/"+fixture.post.ID.String()+"/schedule/retry", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("retry schedule: %d %s", w.Code, w.Body.String())
	}
}

func TestLifecycleHTTPRecordsEventsBatchAndRejectsOversized(t *testing.T) {
	fixture := newLifecycleFixture(t)
	r := lifecycleRouter(fixture.service, fixture.viewer)

	body := `{"events":[` +
		`{"module":"blog","content_id":"` + fixture.post.ID.String() + `","event":"impression","client_event_id":"imp-1","source":"home"},` +
		`{"module":"blog","content_id":"` + fixture.post.ID.String() + `","event":"open","client_event_id":"open-1","source":"home"},` +
		`{"module":"blog","content_id":"` + fixture.post.ID.String() + `","event":"open","client_event_id":"open-1","source":"home"}` +
		`]}`
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/content/events/batch", bytes.NewBufferString(body)))
	if w.Code != http.StatusCreated {
		t.Fatalf("batch events: %d %s", w.Code, w.Body.String())
	}

	var ext model.ContentBlogExtension
	if err := fixture.db.Where("content_id = ?", fixture.post.ID).First(&ext).Error; err != nil {
		t.Fatal(err)
	}
	if ext.ViewCount != 1 {
		t.Fatalf("expected deduplicated blog view_count=1, got %d", ext.ViewCount)
	}

	tooMany := make([]EventInput, maxLifecycleBatchSize+1)
	for i := range tooMany {
		tooMany[i] = EventInput{Module: "blog", ContentID: fixture.post.ID, Event: "impression"}
	}
	raw, _ := json.Marshal(map[string]any{"events": tooMany})
	wOver := httptest.NewRecorder()
	r.ServeHTTP(wOver, httptest.NewRequest(http.MethodPost, "/api/v1/content/events/batch", bytes.NewReader(raw)))
	if wOver.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >50 events, got %d %s", wOver.Code, wOver.Body.String())
	}
}
