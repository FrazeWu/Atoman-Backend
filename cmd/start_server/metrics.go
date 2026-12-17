package main

import (
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type httpMetricsCollector struct {
	startedAt        time.Time
	totalRequests    atomic.Uint64
	status2xx        atomic.Uint64
	status3xx        atomic.Uint64
	status4xx        atomic.Uint64
	status5xx        atomic.Uint64
	durationMicroSum atomic.Uint64
}

func newHTTPMetricsCollector() *httpMetricsCollector {
	return &httpMetricsCollector{startedAt: time.Now()}
}

func (m *httpMetricsCollector) middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		elapsedMicro := uint64(time.Since(start).Microseconds())
		m.totalRequests.Add(1)
		m.durationMicroSum.Add(elapsedMicro)

		code := c.Writer.Status()
		switch {
		case code >= 500:
			m.status5xx.Add(1)
		case code >= 400:
			m.status4xx.Add(1)
		case code >= 300:
			m.status3xx.Add(1)
		default:
			m.status2xx.Add(1)
		}
	}
}

func isMetricsRequestAuthorized(c *gin.Context) bool {
	if token := strings.TrimSpace(os.Getenv("METRICS_TOKEN")); token != "" {
		auth := strings.TrimSpace(c.GetHeader("Authorization"))
		if strings.HasPrefix(auth, "Bearer ") {
			provided := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
			if subtle.ConstantTimeCompare([]byte(provided), []byte(token)) == 1 {
				return true
			}
		}
	}
	host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil {
		host = c.Request.RemoteAddr
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

func registerMetricsRoute(r *gin.Engine, db *gorm.DB, collector *httpMetricsCollector) {
	if collector == nil {
		return
	}
	r.GET("/metrics", func(c *gin.Context) {
		if !isMetricsRequestAuthorized(c) {
			c.Status(http.StatusNotFound)
			return
		}
		var openConns, inUseConns, idleConns int
		if db != nil {
			if sqlDB, err := db.DB(); err == nil && sqlDB != nil {
				stats := sqlDB.Stats()
				openConns = stats.OpenConnections
				inUseConns = stats.InUse
				idleConns = stats.Idle
			}
		}
		uptimeSec := int64(time.Since(collector.startedAt).Seconds())
		var b strings.Builder
		b.WriteString("# HELP atoman_http_requests_total Total HTTP requests handled.\n")
		b.WriteString("# TYPE atoman_http_requests_total counter\n")
		fmt.Fprintf(&b, "atoman_http_requests_total %d\n", collector.totalRequests.Load())
		b.WriteString("# HELP atoman_http_requests_status_total HTTP requests by status class.\n")
		b.WriteString("# TYPE atoman_http_requests_status_total counter\n")
		fmt.Fprintf(&b, "atoman_http_requests_status_total{class=\"2xx\"} %d\n", collector.status2xx.Load())
		fmt.Fprintf(&b, "atoman_http_requests_status_total{class=\"3xx\"} %d\n", collector.status3xx.Load())
		fmt.Fprintf(&b, "atoman_http_requests_status_total{class=\"4xx\"} %d\n", collector.status4xx.Load())
		fmt.Fprintf(&b, "atoman_http_requests_status_total{class=\"5xx\"} %d\n", collector.status5xx.Load())
		b.WriteString("# HELP atoman_http_request_duration_microseconds_sum Cumulative HTTP request duration in microseconds.\n")
		b.WriteString("# TYPE atoman_http_request_duration_microseconds_sum counter\n")
		fmt.Fprintf(&b, "atoman_http_request_duration_microseconds_sum %d\n", collector.durationMicroSum.Load())
		b.WriteString("# HELP atoman_db_connections Database pool connections.\n")
		b.WriteString("# TYPE atoman_db_connections gauge\n")
		fmt.Fprintf(&b, "atoman_db_connections{state=\"open\"} %d\n", openConns)
		fmt.Fprintf(&b, "atoman_db_connections{state=\"in_use\"} %d\n", inUseConns)
		fmt.Fprintf(&b, "atoman_db_connections{state=\"idle\"} %d\n", idleConns)
		b.WriteString("# HELP atoman_goroutines Number of active goroutines.\n")
		b.WriteString("# TYPE atoman_goroutines gauge\n")
		fmt.Fprintf(&b, "atoman_goroutines %d\n", runtime.NumGoroutine())
		b.WriteString("# HELP atoman_uptime_seconds Process uptime in seconds.\n")
		b.WriteString("# TYPE atoman_uptime_seconds gauge\n")
		fmt.Fprintf(&b, "atoman_uptime_seconds %d\n", uptimeSec)

		c.Data(http.StatusOK, "text/plain; version=0.0.4; charset=utf-8", []byte(b.String()))
	})
}
