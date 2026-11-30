package movies

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMovieOfflineRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterRoutes(r.Group("/movies"), NewService(nil))
	paths := map[string]bool{}
	for _, route := range r.Routes() {
		paths[route.Method+" "+route.Path] = true
		require.NotContains(t, route.Path, "/external/")
		require.NotContains(t, route.Path, "/proposals")
	}
	require.True(t, paths["POST /movies/works"])
	require.True(t, paths["PUT /movies/works/:id/metadata"])
	require.True(t, paths["GET /movies/works/:id/revisions"])
	require.True(t, paths["GET /movies/admin/reports"])
	res := httptest.NewRecorder()
	r.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/movies/external/status", nil))
	require.Equal(t, http.StatusNotFound, res.Code)
}
