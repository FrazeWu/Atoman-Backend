package oracle

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"atoman/internal/platform/authctx"
)

func TestExportRequiresAuth(t *testing.T) {
	_, r := setupOracleTestFixture(t)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/oracle/export?scope=metadata", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)

	pw := httptest.NewRecorder()
	r.ServeHTTP(pw, httptest.NewRequest(http.MethodGet, "/oracle/export/packages", nil))
	require.Equal(t, http.StatusUnauthorized, pw.Code)
}

func TestAuthenticatedExportMetadataAndArchive(t *testing.T) {
	svc, _ := setupOracleTestFixture(t)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		authctx.SetCurrentUser(c, authctx.CurrentUser{ID: uuid.New(), Username: "alice", Role: authctx.RoleUser})
		c.Next()
	})
	r.GET("/oracle/export/packages", func(c *gin.Context) {
		send(c, svc.ExportPackages(), nil)
	})
	r.GET("/oracle/export", func(c *gin.Context) {
		scope := c.DefaultQuery("scope", "metadata")
		if !allowed(scope, "metadata", "rubbing", "facsimile", "hust") {
			send(c, nil, invalid("下载范围无效"))
			return
		}
		serveOracleExport(c.Writer, c.Request, svc, scope)
	})

	// Metadata ZIP export
	mw := httptest.NewRecorder()
	r.ServeHTTP(mw, httptest.NewRequest(http.MethodGet, "/oracle/export?scope=metadata", nil))
	require.Equal(t, http.StatusOK, mw.Code)
	require.Equal(t, "application/zip", mw.Header().Get("Content-Type"))
	zr, err := zip.NewReader(bytes.NewReader(mw.Body.Bytes()), int64(mw.Body.Len()))
	require.NoError(t, err)
	names := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		require.NoError(t, err)
		names[f.Name] = string(b)
	}
	require.Contains(t, names, "README.txt")
	require.Contains(t, names["entries.jsonl"], "o:mu")
	require.Contains(t, names["plates.jsonl"], "H20332")
	require.Contains(t, names["inscriptions.jsonl"], "目")

	// Archive ZIP export
	aw := httptest.NewRecorder()
	r.ServeHTTP(aw, httptest.NewRequest(http.MethodGet, "/oracle/export?scope=rubbing", nil))
	require.Equal(t, http.StatusOK, aw.Code)
	require.Greater(t, aw.Body.Len(), 0)

	// Invalid scope rejected
	bw := httptest.NewRecorder()
	r.ServeHTTP(bw, httptest.NewRequest(http.MethodGet, "/oracle/export?scope=../../etc/passwd", nil))
	require.Equal(t, http.StatusBadRequest, bw.Code)
}
