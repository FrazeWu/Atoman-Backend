package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestMetricsRouteAccessControlAndOutput(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	collector := newHTTPMetricsCollector()
	r.Use(collector.middleware())
	r.GET("/ping", func(c *gin.Context) { c.String(http.StatusOK, "pong") })
	registerMetricsRoute(r, nil, collector)

	// Record one 200 request
	wPing := httptest.NewRecorder()
	reqPing := httptest.NewRequest(http.MethodGet, "/ping", nil)
	r.ServeHTTP(wPing, reqPing)
	if wPing.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", wPing.Code)
	}

	// Non-loopback without token should get 404
	wDenied := httptest.NewRecorder()
	reqDenied := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqDenied.RemoteAddr = "203.0.113.10:54321"
	r.ServeHTTP(wDenied, reqDenied)
	if wDenied.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for external metrics request, got %d", wDenied.Code)
	}

	// Loopback request should succeed with Prometheus counters
	wOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqOK.RemoteAddr = "127.0.0.1:54321"
	r.ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for loopback metrics request, got %d", wOK.Code)
	}
	body := wOK.Body.String()
	if !strings.Contains(body, "atoman_http_requests_total") || !strings.Contains(body, `atoman_http_requests_status_total{class="5xx"}`) {
		t.Fatalf("unexpected metrics output:\n%s", body)
	}
}
