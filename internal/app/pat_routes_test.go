package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"atoman/internal/collab"
	"atoman/internal/handlers"
	"atoman/internal/middleware"
	"atoman/internal/model"
	"atoman/internal/platform/authsession"
	"atoman/internal/platform/pat"
	"atoman/internal/platform/ratelimit"
	"atoman/internal/testdb"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var routeParamPattern = regexp.MustCompile(`[:*][A-Za-z0-9_]+`)

type patRouterFixture struct {
	db       *gorm.DB
	user     model.User
	password string
}

func newPATRouterFixture(t *testing.T) patRouterFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	if err := db.AutoMigrate(&model.User{}, &model.AuthSession{}, &model.AuditLog{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	password := "correct-horse"
	hash, err := handlers.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	user := model.User{Username: "pat-router", Email: "pat-router@example.test", Password: hash, Role: "admin", IsActive: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	middleware.SetPATLimiter(ratelimit.New())
	t.Cleanup(func() {
		middleware.SetPATLimiter(nil)
		middleware.SetAuthDB(nil)
	})
	return patRouterFixture{db: db, user: user, password: password}
}

func newPATTestEngine(db *gorm.DB, globalOptionalAuth bool) *gin.Engine {
	r := gin.New()
	if globalOptionalAuth {
		// Production installs OptionalAuthMiddleware globally before the routes.
		r.Use(middleware.OptionalAuthMiddleware())
	}
	RegisterV1Routes(r, db, nil, nil, collab.NewUserHub(), collab.NewHub())
	return r
}

func concretePath(path string) string {
	return routeParamPattern.ReplaceAllStringFunc(path, func(string) string { return uuid.NewString() })
}

func errorCode(body []byte) string {
	var structured struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &structured) == nil && structured.Error.Code != "" {
		return structured.Error.Code
	}
	var flat struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &flat)
	return flat.Code
}

// TestPATDefaultDenyCoversEveryRegisteredRoute walks every route the
// production router registers and asserts a personal access token holding
// every scope is rejected on all routes missing from the pat route table.
func TestPATDefaultDenyCoversEveryRegisteredRoute(t *testing.T) {
	fixture := newPATRouterFixture(t)
	created, err := authsession.New(fixture.db).CreatePAT(fixture.user.UUID, authsession.PATInput{
		Name: "all", Scopes: pat.Scopes(), TTL: 24 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	table := pat.RouteTable()
	for route := range table {
		if strings.Contains(route, "/admin") {
			t.Fatalf("pat route table must never list admin routes: %s", route)
		}
	}

	for _, globalOptionalAuth := range []bool{false, true} {
		r := newPATTestEngine(fixture.db, globalOptionalAuth)
		registered := map[string]bool{}
		checked := 0
		for _, route := range r.Routes() {
			key := route.Method + " " + route.Path
			registered[key] = true
			if _, listed := table[key]; listed {
				continue
			}
			req := httptest.NewRequest(route.Method, concretePath(route.Path), nil)
			req.Header.Set("Authorization", "Bearer "+created.Token)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden || errorCode(w.Body.Bytes()) != "pat.route_not_allowed" {
				t.Fatalf("PAT reached unlisted route %s (global optional auth=%v): %d %s", key, globalOptionalAuth, w.Code, w.Body.String())
			}
			checked++
		}
		t.Logf("global optional auth=%v: %d unlisted routes rejected, %d listed", globalOptionalAuth, checked, len(table))
		if checked < 100 {
			t.Fatalf("walked only %d routes; route enumeration is broken", checked)
		}
		for route := range table {
			if !registered[route] {
				t.Fatalf("pat route table lists %s but the router has no such route", route)
			}
		}
		for route := range table {
			parts := strings.SplitN(route, " ", 2)
			req := httptest.NewRequest(parts[0], concretePath(parts[1]), nil)
			req.Header.Set("Authorization", "Bearer "+created.Token)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if code := errorCode(w.Body.Bytes()); strings.HasPrefix(code, "pat.") {
				t.Fatalf("listed route %s rejected for a token with every scope: %d %s", route, w.Code, w.Body.String())
			}
		}
	}
}

func webSessionRequest(method, path string, body any, web authsession.Credentials, withCSRF bool) *http.Request {
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: middleware.AuthSessionCookieName, Value: web.Token})
	req.Header.Set("Origin", "http://localhost:5173")
	if withCSRF {
		req.Header.Set(middleware.CSRFHeaderName, web.CSRFToken)
	}
	return req
}

func TestPATManagementAPI(t *testing.T) {
	fixture := newPATRouterFixture(t)
	r := newPATTestEngine(fixture.db, true)
	sessions := authsession.New(fixture.db)
	web, err := sessions.Create(fixture.user.UUID, authsession.KindWeb)
	if err != nil {
		t.Fatal(err)
	}
	serve := func(req *http.Request) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	valid := map[string]any{"name": "浏览器扩展", "scopes": []string{"feed:read", "readlater:write"}, "expires_in_days": 90, "password": fixture.password}

	// Re-entering the password is required.
	wrong := map[string]any{"name": "x", "scopes": []string{"feed:read"}, "expires_in_days": 30, "password": "wrong-password"}
	if w := serve(webSessionRequest(http.MethodPost, "/api/v1/auth/tokens", wrong, web, true)); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d %s", w.Code, w.Body.String())
	}
	missing := map[string]any{"name": "x", "scopes": []string{"feed:read"}, "expires_in_days": 30}
	if w := serve(webSessionRequest(http.MethodPost, "/api/v1/auth/tokens", missing, web, true)); w.Code != http.StatusBadRequest {
		t.Fatalf("missing password = %d %s", w.Code, w.Body.String())
	}
	for _, days := range []int{7, 366, 0} {
		bad := map[string]any{"name": "x", "scopes": []string{"feed:read"}, "expires_in_days": days, "password": fixture.password}
		if w := serve(webSessionRequest(http.MethodPost, "/api/v1/auth/tokens", bad, web, true)); w.Code != http.StatusBadRequest {
			t.Fatalf("expiry %d = %d %s", days, w.Code, w.Body.String())
		}
	}
	badScope := map[string]any{"name": "x", "scopes": []string{"admin"}, "expires_in_days": 30, "password": fixture.password}
	if w := serve(webSessionRequest(http.MethodPost, "/api/v1/auth/tokens", badScope, web, true)); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown scope = %d %s", w.Code, w.Body.String())
	}
	// CSRF is required.
	if w := serve(webSessionRequest(http.MethodPost, "/api/v1/auth/tokens", valid, web, false)); w.Code != http.StatusForbidden {
		t.Fatalf("missing csrf = %d %s", w.Code, w.Body.String())
	}

	w := serve(webSessionRequest(http.MethodPost, "/api/v1/auth/tokens", valid, web, true))
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	var created handlers.PersonalAccessTokenCreatedResponse
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.Token, "atp_") || created.Item.TokenPrefix != created.Token[:10] {
		t.Fatalf("unexpected create response: %s", w.Body.String())
	}
	if days := created.Item.ExpiresAt.Sub(created.Item.CreatedAt).Hours() / 24; days < 89.9 || days > 90.1 {
		t.Fatalf("expiry = %.2f days, want 90", days)
	}

	w = serve(webSessionRequest(http.MethodGet, "/api/v1/auth/tokens", nil, web, false))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), created.Token) {
		t.Fatalf("list = %d %s", w.Code, w.Body.String())
	}
	var listed handlers.PersonalAccessTokenListResponse
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil || len(listed.Tokens) != 1 || listed.Tokens[0].Name != "浏览器扩展" {
		t.Fatalf("list body = %s", w.Body.String())
	}

	// Tokens and mobile API sessions cannot manage tokens.
	api, err := sessions.Create(fixture.user.UUID, authsession.KindAPI)
	if err != nil {
		t.Fatal(err)
	}
	for _, bearer := range []string{created.Token, api.Token} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			raw, _ := json.Marshal(valid)
			req := httptest.NewRequest(method, "/api/v1/auth/tokens", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+bearer)
			if w := serve(req); w.Code != http.StatusForbidden {
				t.Fatalf("%s with bearer %s... = %d %s", method, bearer[:4], w.Code, w.Body.String())
			}
		}
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/auth/tokens/"+created.Item.ID.String(), nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		if w := serve(req); w.Code != http.StatusForbidden {
			t.Fatalf("DELETE with bearer = %d %s", w.Code, w.Body.String())
		}
	}

	// The token works on its listed routes.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/reading-list", nil)
	req.Header.Set("Authorization", "Bearer "+created.Token)
	if w := serve(req); strings.HasPrefix(errorCode(w.Body.Bytes()), "pat.") || w.Code == http.StatusUnauthorized {
		t.Fatalf("pat on listed route = %d %s", w.Code, w.Body.String())
	}

	if w := serve(webSessionRequest(http.MethodDelete, "/api/v1/auth/tokens/"+uuid.NewString(), nil, web, true)); w.Code != http.StatusNotFound {
		t.Fatalf("revoke unknown = %d", w.Code)
	}
	if w := serve(webSessionRequest(http.MethodDelete, "/api/v1/auth/tokens/"+created.Item.ID.String(), nil, web, true)); w.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d %s", w.Code, w.Body.String())
	}
	if _, err := sessions.Authenticate(created.Token, authsession.KindPAT); err == nil {
		t.Fatal("revoked token still authenticates")
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/feed/reading-list", nil)
	req.Header.Set("Authorization", "Bearer "+created.Token)
	if w := serve(req); w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked pat on listed route = %d, want 401", w.Code)
	}

	for _, action := range []string{"pat.create", "pat.revoke"} {
		var entry model.AuditLog
		if err := fixture.db.Where("action = ? AND actor_id = ?", action, fixture.user.UUID).First(&entry).Error; err != nil {
			t.Fatalf("missing %s audit: %v", action, err)
		}
		if strings.Contains(entry.Metadata, created.Token) || !strings.Contains(entry.Metadata, created.Item.ID.String()) {
			t.Fatalf("%s audit metadata = %s", action, entry.Metadata)
		}
	}
}
