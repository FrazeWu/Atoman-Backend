package handlers

import (
	"bytes"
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

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var (
	uploadRateLimiterOnce sync.Once
	uploadRateLimiter     *ratelimit.Limiter
)

func sharedUploadRateLimiter() *ratelimit.Limiter {
	uploadRateLimiterOnce.Do(func() {
		uploadRateLimiter = ratelimit.NewFromEnv()
	})
	return uploadRateLimiter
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
// optional 24-hour storage quotas backed by media_assets.
func checkUserUploadRateAndQuota(
	c *gin.Context,
	db *gorm.DB,
	userID uuid.UUID,
	scope string,
	maxPerHour int,
	maxDailyBytes int64,
	incomingBytes int64,
) bool {
	if maxPerHour > 0 {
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

	if db != nil && maxDailyBytes > 0 && userID != uuid.Nil {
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
	}

	return true
}
