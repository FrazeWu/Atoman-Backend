package oracle

import (
	"encoding/json"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProfileValidation(t *testing.T) {
	require.True(t, validProfile(json.RawMessage(`{"format":"oraclegraph-study-v2","learned":[],"favorites":[],"notes":{"o:a":"test"},"dossiers":{"o:a":{"state":"investigating","claim":"test","evidence":[{"id":"o:a","n":0,"source":"x","kind":"counter","note":"observation"}]}}}`)))
	for _, bad := range []string{
		`{"format":"oraclegraph-study-v2","favorites":[]}`,
		`{"format":"oraclegraph-study-v2","learned":["../../file"],"favorites":[]}`,
		`{"format":"oraclegraph-study-v2","learned":[],"favorites":[],"reviews":{"o:a":{}}}`,
		`{"format":"oraclegraph-study-v2","learned":[],"favorites":[],"dossiers":{"o:a":{"state":"verified","claim":"guess"}}}`,
	} {
		require.False(t, validProfile(json.RawMessage(bad)), bad)
	}
}
func TestPrivateProfileRoutesRequireAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterRoutes(r.Group("/oracle"), NewService(nil, ""))
	for _, method := range []string{"GET", "PUT"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/oracle/profile", nil))
		require.Equal(t, http.StatusUnauthorized, w.Code)
	}
}
