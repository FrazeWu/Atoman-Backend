package moderation

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"atoman/internal/testdb"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestQueueRoutesRejectAnonymousRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	router := gin.New()
	RegisterRoutes(router.Group("/api/v1"), db, NewService(db))
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/moderation/queue"},
		{http.MethodGet, "/api/v1/admin/moderation/counts"},
		{http.MethodPost, "/api/v1/admin/moderation/queue/forum/00000000-0000-0000-0000-000000000001/resolve"},
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(c.method, c.path, nil))
		require.Equal(t, http.StatusUnauthorized, response.Code, c.method+" "+c.path)
	}
}

func TestAppealRoutesRejectAnonymousRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	router := gin.New()
	RegisterAppealRoutes(router.Group("/api/v1"), db, NewAppealService(db, nil))
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/moderation/appeals"},
		{http.MethodGet, "/api/v1/moderation/appeals/mine"},
		{http.MethodGet, "/api/v1/moderation/appeals/moderated"},
		{http.MethodGet, "/api/v1/admin/moderation/appeals"},
		{http.MethodGet, "/api/v1/admin/moderation/appeals/counts"},
		{http.MethodPost, "/api/v1/admin/moderation/appeals/forum/00000000-0000-0000-0000-000000000001/resolve"},
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(c.method, c.path, nil))
		require.Equal(t, http.StatusUnauthorized, response.Code, c.method+" "+c.path)
	}
}
