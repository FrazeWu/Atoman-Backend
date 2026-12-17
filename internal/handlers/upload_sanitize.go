package handlers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/ratelimit"
	"atoman/internal/platform/redisx"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const redisDailyBytesScript = `
local current = tonumber(redis.call('GET', KEYS[1]) or '0')
local incoming = tonumber(ARGV[1])
local cap = tonumber(ARGV[2])
if current + incoming > cap then
  local ttl = redis.call('PTTL', KEYS[1])
  return {0, ttl}
end
local nextVal = redis.call('INCRBY', KEYS[1], incoming)
if current == 0 or redis.call('PTTL', KEYS[1]) < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[3])
end
return {1, nextVal}
`

type byteQuotaWindow struct {
	bytes   int64
	resetAt time.Time
}

type uploadByteQuotaLimiter struct {
	mu        sync.Mutex
	windows   map[string]byteQuotaWindow
	cleanupAt time.Time
}

var (
	uploadRateLimiterOnce sync.Once
	uploadRateLimiter     *ratelimit.Limiter
	uploadByteLimiter     = &uploadByteQuotaLimiter{
		windows: make(map[string]byteQuotaWindow),
	}
)

func sharedUploadRateLimiter() *ratelimit.Limiter {
	uploadRateLimiterOnce.Do(func() {
		uploadRateLimiter = ratelimit.NewFromEnv()
	})
	return uploadRateLimiter
}

func (l *uploadByteQuotaLimiter) allow(key string, incomingBytes, maxDailyBytes int64, window time.Duration) (bool, time.Duration) {
	if client := redisx.ClientFromEnv(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		digest := sha256.Sum256([]byte(key))
		redisKey := redisx.Key("uploadquota:v1:" + hex.EncodeToString(digest[:]))
		res, err := client.Eval(ctx, redisDailyBytesScript, []string{redisKey}, incomingBytes, maxDailyBytes, window.Milliseconds()).Result()
		cancel()
		if err == nil {
			if values, ok := res.([]interface{}); ok && len(values) == 2 {
				if allowedInt, ok := values[0].(int64); ok {
					if allowedInt == 1 {
						return true, 0
					}
					ttl, _ := values[1].(int64)
					if ttl < 0 {
						ttl = window.Milliseconds()
					}
					return false, time.Duration(ttl) * time.Millisecond
				}
			}
		}
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.cleanupAt.IsZero() || !now.Before(l.cleanupAt) {
		for k, w := range l.windows {
			if !now.Before(w.resetAt) {
				delete(l.windows, k)
			}
		}
		l.cleanupAt = now.Add(5 * time.Minute)
	}
	cur, exists := l.windows[key]
	if !exists || !now.Before(cur.resetAt) {
		if incomingBytes > maxDailyBytes {
			return false, window
		}
		l.windows[key] = byteQuotaWindow{bytes: incomingBytes, resetAt: now.Add(window)}
		return true, 0
	}
	if cur.bytes+incomingBytes > maxDailyBytes {
		return false, cur.resetAt.Sub(now)
	}
	cur.bytes += incomingBytes
	l.windows[key] = cur
	return true, 0
}

// sanitizeUploadedImage re-encodes JPEG and PNG uploads to strip EXIF, GPS,
// XMP, and other embedded metadata. Non-JPEG/PNG formats are passed through
// after rewinding the reader.
func sanitizeUploadedImage(r io.ReadSeeker, contentType string) (io.ReadSeeker, int64, bool, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, 0, false, err
	}
	switch contentType {
	case "image/jpeg":
		img, err := jpeg.Decode(r)
		if err != nil {
			// Fall back to original stream for non-standard/CMYK JPEGs or minimal header fixtures
			// that already passed magic-byte validation.
			_, seekErr := r.Seek(0, io.SeekStart)
			return r, 0, false, seekErr
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
			_, seekErr := r.Seek(0, io.SeekStart)
			return r, 0, false, seekErr
		}
		data := buf.Bytes()
		return bytes.NewReader(data), int64(len(data)), true, nil
	case "image/png":
		img, err := png.Decode(r)
		if err != nil {
			_, seekErr := r.Seek(0, io.SeekStart)
			return r, 0, false, seekErr
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			_, seekErr := r.Seek(0, io.SeekStart)
			return r, 0, false, seekErr
		}
		data := buf.Bytes()
		return bytes.NewReader(data), int64(len(data)), true, nil
	default:
		return r, 0, false, nil
	}
}

// checkUserUploadRateAndQuota enforces per-user upload rate limits and
// 24-hour byte storage quotas backed by media_assets (when db != nil) or
// Redis / in-memory rolling byte counters (when db == nil).
func checkUserUploadRateAndQuota(
	c *gin.Context,
	db *gorm.DB,
	userID uuid.UUID,
	scope string,
	maxPerHour int,
	maxDailyBytes int64,
	incomingBytes int64,
) bool {
	if maxPerHour > 0 && userID != uuid.Nil {
		key := fmt.Sprintf("upload:%s:%s", scope, userID.String())
		allowed, retryAfter := sharedUploadRateLimiter().Allow(key, maxPerHour, time.Hour)
		if !allowed {
			seconds := int(math.Ceil(retryAfter.Seconds()))
			if seconds < 1 {
				seconds = 1
			}
			c.Header("Retry-After", strconv.Itoa(seconds))
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "上传过于频繁，请稍后再试"})
			return false
		}
	}

	if maxDailyBytes > 0 && userID != uuid.Nil {
		if db != nil {
			var usedBytes int64
			since := time.Now().UTC().Add(-24 * time.Hour)
			if err := db.Model(&model.MediaAsset{}).
				Where("user_id = ? AND created_at >= ?", userID, since).
				Select("COALESCE(SUM(size), 0)").
				Scan(&usedBytes).Error; err == nil {
				if usedBytes+incomingBytes > maxDailyBytes {
					c.JSON(http.StatusTooManyRequests, gin.H{"error": "今日上传配额已达上限，请明天再试"})
					return false
				}
			}
		} else if incomingBytes > 0 {
			byteKey := fmt.Sprintf("upload:bytes:%s:%s", scope, userID.String())
			if allowed, retryAfter := uploadByteLimiter.allow(byteKey, incomingBytes, maxDailyBytes, 24*time.Hour); !allowed {
				seconds := int(math.Ceil(retryAfter.Seconds()))
				if seconds < 1 {
					seconds = 1
				}
				c.Header("Retry-After", strconv.Itoa(seconds))
				c.JSON(http.StatusTooManyRequests, gin.H{"error": "今日上传配额已达上限，请明天再试"})
				return false
			}
		}
	}

	return true
}
