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
	siteVisitBaseline        = 640_050
	siteVisitCacheTTL        = 15 * time.Second
	siteVisitFlushInterval   = 2 * time.Second
	siteVisitBatchFlushLimit = 25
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

type siteVisitBucketKey struct {
	dbKey string
	date  string
}

type siteVisitPendingBucket struct {
	db    *gorm.DB
	date  string
	count int64
}

type siteVisitBatchBuffer struct {
	mu           sync.Mutex
	pending      map[siteVisitBucketKey]*siteVisitPendingBucket
	flushTimer   *time.Timer
	flushRunning bool
}

var (
	siteVisitStatsCache  sync.Map
	siteVisitStatsGroup  singleflight.Group
	siteVisitLimiterOnce sync.Once
	siteVisitLimiter     *ratelimit.Limiter
	sharedSiteVisits     = &siteVisitBatchBuffer{
		pending: make(map[siteVisitBucketKey]*siteVisitPendingBucket),
	}
)

func sharedSiteVisitLimiter() *ratelimit.Limiter {
	siteVisitLimiterOnce.Do(func() {
		siteVisitLimiter = ratelimit.NewFromEnv()
	})
	return siteVisitLimiter
}

func siteVisitDBKey(db *gorm.DB) string {
	if db == nil {
		return ""
	}
	if sqlDB, err := db.DB(); err == nil && sqlDB != nil {
		return fmt.Sprintf("sqldb:%p", sqlDB)
	}
	return fmt.Sprintf("gorm:%p", db)
}

func applySiteVisitIncrement(db *gorm.DB, date string, delta int64) error {
	if db == nil || delta <= 0 {
		return nil
	}
	entry := model.SiteVisitDaily{Date: date, ViewCount: delta}
	return db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "date"}},
		DoUpdates: clause.Assignments(map[string]any{
			"view_count": gorm.Expr("site_visit_daily.view_count + ?", delta),
		}),
	}).Create(&entry).Error
}

func (b *siteVisitBatchBuffer) enqueue(db *gorm.DB, date string) error {
	if db == nil {
		return nil
	}
	key := siteVisitBucketKey{dbKey: siteVisitDBKey(db), date: date}
	var flushItem *siteVisitPendingBucket

	b.mu.Lock()
	bucket, ok := b.pending[key]
	if !ok {
		bucket = &siteVisitPendingBucket{db: db, date: date}
		b.pending[key] = bucket
	} else {
		bucket.db = db
	}
	bucket.count++
	if bucket.count >= siteVisitBatchFlushLimit {
		flushItem = &siteVisitPendingBucket{db: bucket.db, date: bucket.date, count: bucket.count}
		delete(b.pending, key)
	} else if b.flushTimer == nil && !b.flushRunning {
		b.flushTimer = time.AfterFunc(siteVisitFlushInterval, func() {
			b.FlushAll()
		})
	}
	b.mu.Unlock()

	if flushItem != nil {
		if err := applySiteVisitIncrement(flushItem.db, flushItem.date, flushItem.count); err != nil {
			b.requeue(key, flushItem)
			return err
		}
	}
	return nil
}

func (b *siteVisitBatchBuffer) requeue(key siteVisitBucketKey, item *siteVisitPendingBucket) {
	if item == nil || item.count <= 0 || item.db == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if existing, ok := b.pending[key]; ok {
		existing.count += item.count
	} else {
		b.pending[key] = item
	}
}

func (b *siteVisitBatchBuffer) FlushDB(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	targetKey := siteVisitDBKey(db)
	drained := make(map[siteVisitBucketKey]*siteVisitPendingBucket)

	b.mu.Lock()
	for k, bucket := range b.pending {
		if k.dbKey == targetKey {
			drained[k] = bucket
			delete(b.pending, k)
		}
	}
	if len(b.pending) == 0 && b.flushTimer != nil {
		b.flushTimer.Stop()
		b.flushTimer = nil
	}
	b.mu.Unlock()

	var firstErr error
	for k, item := range drained {
		if err := applySiteVisitIncrement(item.db, item.date, item.count); err != nil {
			b.requeue(k, item)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (b *siteVisitBatchBuffer) FlushAll() error {
	b.mu.Lock()
	b.flushRunning = true
	if b.flushTimer != nil {
		b.flushTimer.Stop()
		b.flushTimer = nil
	}
	drained := b.pending
	b.pending = make(map[siteVisitBucketKey]*siteVisitPendingBucket)
	b.mu.Unlock()

	var firstErr error
	for k, item := range drained {
		if err := applySiteVisitIncrement(item.db, item.date, item.count); err != nil {
			b.requeue(k, item)
			if firstErr == nil {
				firstErr = err
			}
		}
	}

	b.mu.Lock()
	b.flushRunning = false
	if len(b.pending) > 0 && b.flushTimer == nil {
		b.flushTimer = time.AfterFunc(siteVisitFlushInterval, func() {
			b.FlushAll()
		})
	}
	b.mu.Unlock()
	return firstErr
}

// FlushSiteVisits persists all buffered site visit increments to the database.
func FlushSiteVisits() error {
	return sharedSiteVisits.FlushAll()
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

	_ = sharedSiteVisits.FlushDB(db)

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
		if err := sharedSiteVisits.enqueue(db, date); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to record site visit"})
			return
		}
		c.Status(http.StatusNoContent)
	}
}
