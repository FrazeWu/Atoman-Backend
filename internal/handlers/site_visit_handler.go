package handlers

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/ratelimit"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	siteVisitBaseline = 640_050
	siteVisitCacheTTL = 15 * time.Second
)

type SiteVisitStats struct {
	Users int64 `json:"users"`
	Total int64 `json:"total"`
	Today int64 `json:"today"`
}

type cachedSiteVisitEntry struct {
	stats     SiteVisitStats
	expiresAt time.Time
}

var (
	siteVisitStatsCache sync.Map
	siteVisitStatsGroup singleflight.Group
	siteVisitLimiterOnce sync.Once
	siteVisitLimiter     *ratelimit.Limiter
)

func sharedSiteVisitLimiter() *ratelimit.Limiter {
	siteVisitLimiterOnce.Do(func() {
		siteVisitLimiter = ratelimit.NewFromEnv()
	})
	return siteVisitLimiter
}

func loadCachedSiteVisitStats(db *gorm.DB) (SiteVisitStats, error) {
	today := time.Now().UTC().Format("2006-01-02")
	var cacheKey any
	if sqlDB, err := db.DB(); err == nil && sqlDB != nil {
		cacheKey = sqlDB
		if raw, ok := siteVisitStatsCache.Load(cacheKey); ok {
			entry := raw.(cachedSiteVisitEntry)
			if time.Now().Before(entry.expiresAt) && entry.stats != (SiteVisitStats{}) {
				return entry.stats, nil
			}
		}
	}

	sfKey := fmt.Sprintf("%p:%s", cacheKey, today)
	val, err, _ := siteVisitStatsGroup.Do(sfKey, func() (any, error) {
		var stats SiteVisitStats
		if err := db.Model(&model.SiteVisitDaily{}).Select("COALESCE(SUM(view_count), 0)").Scan(&stats.Total).Error; err != nil {
			return SiteVisitStats{}, err
		}
		if err := db.Model(&model.SiteVisitDaily{}).Where("date = ?", today).Select("COALESCE(SUM(view_count), 0)").Scan(&stats.Today).Error; err != nil {
			return SiteVisitStats{}, err
		}
		stats.Total += siteVisitBaseline
		if err := db.Unscoped().Model(&model.User{}).Count(&stats.Users).Error; err != nil {
			return SiteVisitStats{}, err
		}
		if cacheKey != nil {
			siteVisitStatsCache.Store(cacheKey, cachedSiteVisitEntry{
				stats:     stats,
				expiresAt: time.Now().Add(siteVisitCacheTTL),
			})
		}
		return stats, nil
	})
	if err != nil {
		return SiteVisitStats{}, err
	}
	return val.(SiteVisitStats), nil
}

// GetSiteVisitStats godoc
// @Summary 获取站点访问统计
// @Description 返回站点累计访问量和 UTC 当日访问量。
// @Tags site
// @Produce json
// @Success 200 {object} SiteVisitStats
// @Failure 500 {object} map[string]string
// @Router /site/visits [get]
func GetSiteVisitStats(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		stats, err := loadCachedSiteVisitStats(db.WithContext(c.Request.Context()))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load site visit stats"})
			return
		}
		c.Header("Cache-Control", "public, max-age=15, stale-while-revalidate=60")
		c.JSON(http.StatusOK, gin.H{"data": stats, "message": "ok"})
	}
}

// RecordSiteVisit godoc
// @Summary 记录一次站点访问
// @Description 增加当前 UTC 日期的站点页面访问量。
// @Tags site
// @Success 204
// @Failure 500 {object} map[string]string
// @Router /site/visits [post]
func RecordSiteVisit(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		clientIP := c.ClientIP()
		if clientIP == "" {
			clientIP = "unknown"
		}
		if allowed, retryAfter := sharedSiteVisitLimiter().Allow("site:visit:"+clientIP, 30, time.Minute); !allowed {
			seconds := int(math.Ceil(retryAfter.Seconds()))
			if seconds < 1 {
				seconds = 1
			}
			c.Header("Retry-After", strconv.Itoa(seconds))
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "too many requests"})
			return
		}
		date := time.Now().UTC().Format("2006-01-02")
		entry := model.SiteVisitDaily{Date: date, ViewCount: 1}
		result := db.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "date"}},
			DoUpdates: clause.Assignments(map[string]any{
				"view_count": gorm.Expr("site_visit_daily.view_count + 1"),
			}),
		}).Create(&entry)
		if result.Error != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to record site visit"})
			return
		}
		c.Status(http.StatusNoContent)
	}
}
