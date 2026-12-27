package feed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"atoman/internal/model"
	"atoman/internal/platform/llm"
	"atoman/internal/testdb"
)

type summaryFakeLLM struct {
	output string
	calls  int
}

func (f *summaryFakeLLM) Summarize(_ context.Context, m string, _ llm.Request) (llm.Result, error) {
	f.calls++
	return llm.Result{Text: f.output, Model: m, InputTokens: 100, OutputTokens: 30}, nil
}

func summaryArticleHTML() string {
	long := strings.Repeat("这是一段用来测试摘要的正文内容。", 8)
	return "<div><p>" + long + "</p><ul><li>" + long + "</li></ul><p>" + long + "</p></div>"
}

func TestExtractSummaryParagraphsNumbersLeafBlocks(t *testing.T) {
	got := extractSummaryParagraphs(`<div><h2>标题</h2><p>第一段 <b>加粗</b></p><script>x()</script><ul><li>项一</li><li>项二</li></ul><p>  </p></div>`)
	want := []string{"标题", "第一段 加粗", "项一", "项二"}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i, w := range want {
		if got[i].Text != w || got[i].ID != i+1 {
			t.Fatalf("paragraph %d = %+v, want %q", i, got[i], w)
		}
	}
}

func TestParseSummaryPointsDropsInvalid(t *testing.T) {
	raw := "```json\n" + `{"points":[
		{"text":"好","paragraph_ids":[1,2,2]},
		{"text":"越界","paragraph_ids":[9]},
		{"text":"无引用","paragraph_ids":[]},
		{"text":"","paragraph_ids":[1]}]}` + "\n```"
	points := parseSummaryPoints(raw, 3, SummaryKindKeypoints)
	if len(points) != 1 || points[0].Text != "好" || len(points[0].ParagraphIDs) != 2 {
		t.Fatalf("points = %+v", points)
	}
	if parseSummaryPoints("not json", 3, SummaryKindShort) != nil {
		t.Fatal("expected nil for non-JSON output")
	}
}

func TestFeedItemSummaryGenerateCacheAndInvalidate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service, db, user := newFeedTestService(t)
	testdb.Migrate(t, db, &model.FeedItemSummary{}, &model.AuditLog{})
	fake := &summaryFakeLLM{output: `{"points":[{"text":"要点一","paragraph_ids":[1]},{"text":"伪造引用","paragraph_ids":[99]}]}`}
	cfg := llm.Config{Enabled: true, Model: llm.DefaultSummaryModel, DailyTokenBudget: 1_000_000, Timeout: time.Second}
	service.SetLLM(llm.NewService(cfg, fake, llm.NewMemoryBudget(), db))

	var item model.FeedItem
	if err := db.Where("title = ?", "Feed item").First(&item).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&item).Update("feed_content_html", summaryArticleHTML()).Error; err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	RegisterRoutes(router.Group("/api/v1/feed"), service)
	token := "Bearer " + signedFeedHTTPTokenForTest(t, db, user)
	do := func(method string) (int, FeedItemSummaryResponse) {
		req := httptest.NewRequest(method, "/api/v1/feed/items/"+item.ID.String()+"/summary?kind=keypoints", nil)
		req.Header.Set("Authorization", token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var body struct {
			Data FeedItemSummaryResponse `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body.Data
	}

	if code, _ := do(http.MethodGet); code != http.StatusNotFound {
		t.Fatalf("GET before generate = %d", code)
	}
	code, first := do(http.MethodPost)
	if code != http.StatusOK || len(first.Points) != 1 || first.Points[0].ParagraphIDs[0] != 1 || first.Variant != "rss" {
		t.Fatalf("POST = %d %+v", code, first)
	}
	if code, _ := do(http.MethodPost); code != http.StatusOK || fake.calls != 1 {
		t.Fatalf("second POST should hit cache: code=%d calls=%d", code, fake.calls)
	}
	if code, got := do(http.MethodGet); code != http.StatusOK || len(got.Points) != 1 {
		t.Fatalf("GET after generate = %d %+v", code, got)
	}

	// 正文变化后，旧摘要失效。
	if err := db.Model(&item).Update("feed_content_html", strings.Replace(summaryArticleHTML(), "测试", "改写", 1)).Error; err != nil {
		t.Fatal(err)
	}
	if code, _ := do(http.MethodGet); code != http.StatusNotFound {
		t.Fatalf("GET after content change = %d", code)
	}
}

func TestFeedItemSummaryUnavailableAndShort(t *testing.T) {
	service, db, user := newFeedTestService(t)
	testdb.Migrate(t, db, &model.FeedItemSummary{})
	var item model.FeedItem
	if err := db.Where("title = ?", "Feed item").First(&item).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&item).Update("feed_content_html", summaryArticleHTML()).Error; err != nil {
		t.Fatal(err)
	}
	// 未启用模型时返回 503 类错误。
	_, err := service.GenerateItemSummary(context.Background(), user, item.ID, SummaryKindShort)
	if err == nil || !strings.Contains(err.Error(), "摘要") {
		t.Fatalf("err = %v", err)
	}
	// 内容过短。
	if err := db.Model(&item).Update("feed_content_html", "<p>太短</p>").Error; err != nil {
		t.Fatal(err)
	}
	cfg := llm.Config{Enabled: true, Model: llm.DefaultSummaryModel, DailyTokenBudget: 1_000_000, Timeout: time.Second}
	service.SetLLM(llm.NewService(cfg, &summaryFakeLLM{}, llm.NewMemoryBudget(), nil))
	if _, err := service.GenerateItemSummary(context.Background(), user, item.ID, SummaryKindShort); err == nil || !strings.Contains(err.Error(), "较短") {
		t.Fatalf("short err = %v", err)
	}
	if _, err := service.GetItemSummary(item.ID, "bogus"); err == nil {
		t.Fatal("expected invalid kind error")
	}
}
