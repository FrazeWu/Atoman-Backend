package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/authsession"
	"atoman/internal/platform/ratelimit"
	"atoman/internal/testdb"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type patMiddlewareFixture struct {
	db    *gorm.DB
	user  model.User
	token string
	id    string
}

func newPATMiddlewareFixture(t *testing.T, scopes ...string) patMiddlewareFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	if err := db.AutoMigrate(&model.User{}, &model.AuthSession{}, &model.AuditLog{}); err != nil {
		t.Fatalf("migrate db: %v", err)
	}
	user := seedMiddlewareAuthUser(t, db, model.User{Username: "pat-mw", Email: "pat-mw@example.test", Password: "hash", Role: "admin", IsActive: true})
	created, err := authsession.New(db).CreatePAT(user.UUID, authsession.PATInput{Name: "扩展", Scopes: scopes, TTL: time.Hour})
	if err != nil {
		t.Fatalf("create pat: %v", err)
	}
	SetAuthDB(db)
	SetPATLimiter(ratelimit.New())
	t.Cleanup(func() {
		SetAuthDB(nil)
		SetPATLimiter(nil)
	})
	return patMiddlewareFixture{db: db, user: user, token: created.Token, id: created.Item.ID.String()}
}

func patTestRouter() *gin.Engine {
	r := gin.New()
	ok := func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"user_id": c.MustGet("user_id")}) }
	r.GET("/api/v1/feed/timeline", OptionalAuthMiddleware(), ok)
	r.POST("/api/v1/feed/timeline/mark-read", AuthMiddleware(), ok)
	r.GET("/api/v1/feed/subscriptions", StableAuthMiddleware(), ok)
	r.GET("/api/v1/admin/users", AuthMiddleware(), ok)
	r.GET("/api/v1/blog/posts", OptionalAuthMiddleware(), func(c *gin.Context) { c.Status(http.StatusOK) })
	return r
}

func patRequest(r *gin.Engine, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func patErrorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return body.Error.Code
}

func TestCredentialFromRequestRoutesPATPrefix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for token, kind := range map[string]string{"atp_abc": authsession.KindPAT, "abc": authsession.KindAPI, "ATP_abc": authsession.KindAPI} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		c.Request.Header.Set("Authorization", "Bearer "+token)
		if got := credentialFromRequest(c); got.kind != kind {
			t.Fatalf("token %q routed to %q, want %q", token, got.kind, kind)
		}
	}
}

func TestPATAllowedOnListedRouteWithScope(t *testing.T) {
	fixture := newPATMiddlewareFixture(t, "feed:read", "feed:write")
	r := patTestRouter()
	for _, request := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/feed/timeline"},
		{http.MethodPost, "/api/v1/feed/timeline/mark-read"},
		{http.MethodGet, "/api/v1/feed/subscriptions"},
	} {
		if w := patRequest(r, request.method, request.path, fixture.token); w.Code != http.StatusOK {
			t.Fatalf("%s %s = %d %s", request.method, request.path, w.Code, w.Body.String())
		}
	}
}

func TestPATDeniedOnUnlistedRoutesEvenForAdmins(t *testing.T) {
	fixture := newPATMiddlewareFixture(t, "feed:read", "feed:write", "readlater:write", "content:read", "clip:read", "clip:write")
	r := patTestRouter()
	for _, path := range []string{"/api/v1/admin/users", "/api/v1/blog/posts"} {
		w := patRequest(r, http.MethodGet, path, fixture.token)
		if w.Code != http.StatusForbidden || patErrorCode(t, w) != "pat.route_not_allowed" {
			t.Fatalf("GET %s = %d %s, want 403 pat.route_not_allowed", path, w.Code, w.Body.String())
		}
	}
	var count int64
	fixture.db.Model(&model.AuditLog{}).Where("action = ?", "pat.scope_denied").Count(&count)
	if count != 1 {
		t.Fatalf("scope_denied audit rows = %d, want 1 (throttled per token per hour)", count)
	}
}

func TestPATScopeMissingReturns403(t *testing.T) {
	fixture := newPATMiddlewareFixture(t, "feed:read")
	r := patTestRouter()
	w := patRequest(r, http.MethodPost, "/api/v1/feed/timeline/mark-read", fixture.token)
	if w.Code != http.StatusForbidden || patErrorCode(t, w) != "pat.scope_missing" {
		t.Fatalf("missing scope = %d %s", w.Code, w.Body.String())
	}
	var entry model.AuditLog
	if err := fixture.db.Where("action = ?", "pat.scope_denied").First(&entry).Error; err != nil {
		t.Fatalf("scope_denied must be audited: %v", err)
	}
	if entry.Reason != "scope_missing" || entry.ActorID == nil || *entry.ActorID != fixture.user.UUID {
		t.Fatalf("unexpected audit entry: %#v", entry)
	}
}

func TestPATRouteGuardRejectsBeforeDatabaseLookup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	SetAuthDB(nil)
	r := gin.New()
	r.Use(PATRouteGuard())
	r.GET("/api/v1/public", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/api/v1/feed/timeline", func(c *gin.Context) { c.Status(http.StatusOK) })
	if w := patRequest(r, http.MethodGet, "/api/v1/public", "atp_unknown"); w.Code != http.StatusForbidden {
		t.Fatalf("guard must reject unlisted route, got %d", w.Code)
	}
	if w := patRequest(r, http.MethodGet, "/api/v1/missing", "atp_unknown"); w.Code != http.StatusForbidden {
		t.Fatalf("guard must reject unmatched route, got %d", w.Code)
	}
	if w := patRequest(r, http.MethodGet, "/api/v1/feed/timeline", "atp_unknown"); w.Code != http.StatusOK {
		t.Fatalf("guard must pass listed route, got %d", w.Code)
	}
	if w := patRequest(r, http.MethodGet, "/api/v1/public", "not-a-pat"); w.Code != http.StatusOK {
		t.Fatalf("guard must ignore other credentials, got %d", w.Code)
	}
}

func TestPATInvalidTokenOnListedRouteIsUnauthorized(t *testing.T) {
	newPATMiddlewareFixture(t, "feed:read", "feed:write")
	r := patTestRouter()
	if w := patRequest(r, http.MethodPost, "/api/v1/feed/timeline/mark-read", "atp_invalid"); w.Code != http.StatusUnauthorized {
		t.Fatalf("invalid pat = %d, want 401", w.Code)
	}
}

func TestPATRateLimitsPerTokenAndPerUser(t *testing.T) {
	fixture := newPATMiddlewareFixture(t, "feed:read", "feed:write")
	r := patTestRouter()
	for index := 0; index < 30; index++ {
		if w := patRequest(r, http.MethodPost, "/api/v1/feed/timeline/mark-read", fixture.token); w.Code != http.StatusOK {
			t.Fatalf("write %d = %d", index, w.Code)
		}
	}
	w := patRequest(r, http.MethodPost, "/api/v1/feed/timeline/mark-read", fixture.token)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" || patErrorCode(t, w) != "pat.rate_limited" {
		t.Fatalf("31st write = %d retry-after=%q %s", w.Code, w.Header().Get("Retry-After"), w.Body.String())
	}

	for index := 0; index < 120; index++ {
		if w := patRequest(r, http.MethodGet, "/api/v1/feed/timeline", fixture.token); w.Code != http.StatusOK {
			t.Fatalf("read %d = %d", index, w.Code)
		}
	}
	if w := patRequest(r, http.MethodGet, "/api/v1/feed/timeline", fixture.token); w.Code != http.StatusTooManyRequests {
		t.Fatalf("121st read = %d, want 429", w.Code)
	}

	// Per-user total: fresh tokens cannot exceed 600 reads per minute together.
	sessions := authsession.New(fixture.db)
	reads := 120
	for reads < 600 {
		created, err := sessions.CreatePAT(fixture.user.UUID, authsession.PATInput{Name: "x", Scopes: []string{"feed:read"}, TTL: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		for index := 0; index < 120 && reads < 600; index++ {
			if w := patRequest(r, http.MethodGet, "/api/v1/feed/timeline", created.Token); w.Code != http.StatusOK {
				t.Fatalf("user read %d = %d", reads, w.Code)
			}
			reads++
		}
	}
	created, err := sessions.CreatePAT(fixture.user.UUID, authsession.PATInput{Name: "y", Scopes: []string{"feed:read"}, TTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if w := patRequest(r, http.MethodGet, "/api/v1/feed/timeline", created.Token); w.Code != http.StatusTooManyRequests {
		t.Fatalf("601st user read = %d, want 429", w.Code)
	}
}

func TestPATCountsOncePerRequestAcrossStackedAuthMiddleware(t *testing.T) {
	fixture := newPATMiddlewareFixture(t, "feed:write")
	r := gin.New()
	r.Use(OptionalAuthMiddleware())
	r.POST("/api/v1/feed/timeline/mark-read", AuthMiddleware(), func(c *gin.Context) { c.Status(http.StatusOK) })
	for index := 0; index < 30; index++ {
		if w := patRequest(r, http.MethodPost, "/api/v1/feed/timeline/mark-read", fixture.token); w.Code != http.StatusOK {
			t.Fatalf("write %d = %d (double counted?)", index, w.Code)
		}
	}
}
