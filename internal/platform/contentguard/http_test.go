package contentguard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRuleRoutesRejectAnonymousRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	router := gin.New()
	RegisterRoutes(router.Group("/api/v1"), db, New(db))
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/content-guard/rules"},
		{http.MethodPost, "/api/v1/admin/content-guard/rules"},
		{http.MethodPut, "/api/v1/admin/content-guard/rules/00000000-0000-0000-0000-000000000001"},
		{http.MethodDelete, "/api/v1/admin/content-guard/rules/00000000-0000-0000-0000-000000000001"},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(c.method, c.path, nil))
		require.Equal(t, http.StatusUnauthorized, w.Code, c.method+" "+c.path)
	}
}

func TestRuleCRUDValidatesAuditsAndInvalidatesCache(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.ContentGuardRule{}, &model.ContentGuardFlag{}, &model.AuditLog{})
	admin := authctx.CurrentUser{ID: uuid.New(), Username: "admin", Role: authctx.RoleAdmin}
	guard := New(db)
	h := &handler{db: db, guard: guard}
	router := gin.New()
	router.Use(func(c *gin.Context) { authctx.SetCurrentUser(c, admin); c.Next() })
	g := router.Group("/rules")
	g.GET("", h.list)
	g.POST("", h.create)
	g.PUT("/:id", h.update)
	g.DELETE("/:id", h.remove)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	require.Equal(t, http.StatusBadRequest, do(http.MethodPost, "/rules", `{"pattern":"(","match_type":"regex","level":"block"}`).Code)
	require.Equal(t, http.StatusBadRequest, do(http.MethodPost, "/rules", `{"pattern":"x","level":"nope"}`).Code)

	// Warm the cache, then create: the new rule must apply immediately.
	require.Equal(t, "", levelOf(t, guard, "badword here"))
	w := do(http.MethodPost, "/rules", `{"pattern":"badword","level":"block"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created struct {
		Data model.ContentGuardRule `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.Equal(t, LevelBlock, levelOf(t, guard, "badword here"))

	w = do(http.MethodPut, "/rules/"+created.Data.ID.String(), `{"pattern":"badword","level":"block","enabled":false}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "", levelOf(t, guard, "badword here"))

	require.Equal(t, http.StatusNoContent, do(http.MethodDelete, "/rules/"+created.Data.ID.String(), "").Code)
	var audits int64
	require.NoError(t, db.Model(&model.AuditLog{}).Where("action LIKE ?", "contentguard.rule.%").Count(&audits).Error)
	require.EqualValues(t, 3, audits)
	require.Equal(t, http.StatusNotFound, do(http.MethodDelete, "/rules/"+created.Data.ID.String(), "").Code)
}

func levelOf(t *testing.T, g *Guard, text string) string {
	t.Helper()
	d, err := g.Check(t.Context(), ScopeForum, text)
	require.NoError(t, err)
	return d.Level
}
