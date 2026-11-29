package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"atoman/internal/platform/authctx"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestCachedOKPublicAndConditional304(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/items", func(c *gin.Context) {
		CachedOK(c, gin.H{"id": "1"}, 30, 120, 300)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/items", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=30, s-maxage=120, stale-while-revalidate=300" {
		t.Fatalf("unexpected Cache-Control: %q", got)
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header")
	}

	req2 := httptest.NewRequest(http.MethodGet, "/items", nil)
	req2.Header.Set("If-None-Match", etag)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusNotModified {
		t.Fatalf("expected 304, got %d", w2.Code)
	}
	if w2.Body.Len() != 0 {
		t.Fatalf("expected empty body on 304, got %d bytes", w2.Body.Len())
	}
}

func TestCachedOKPrivateWhenAuthenticated(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		authctx.SetCurrentUser(c, authctx.CurrentUser{ID: uuid.New(), Role: "user"})
		c.Next()
	})
	r.GET("/items", func(c *gin.Context) {
		CachedList(c, []string{"a"}, 1, 20, 1, 30, 120, 300)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/items", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "private, no-cache" {
		t.Fatalf("expected private no-cache for authenticated user, got %q", got)
	}
	var payload map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if _, ok := payload["meta"]; !ok {
		t.Fatalf("expected meta field in CachedList response")
	}
}

func TestMatchesIfNoneMatchWeakAndMulti(t *testing.T) {
	if !MatchesIfNoneMatch(`"other", W/"abc123"`, `"abc123"`) {
		t.Fatal("expected weak etag match")
	}
	if !MatchesIfNoneMatch(`*`, `"abc123"`) {
		t.Fatal("expected wildcard match")
	}
	if MatchesIfNoneMatch(`"xyz"`, `"abc123"`) {
		t.Fatal("unexpected mismatch")
	}
}
