package handlers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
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
const (
	musicCoverMaxSide     = 1024
	musicCoverJPEGQuality = 88
)

func imageIsOpaque(img image.Image) bool {
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return o.Opaque()
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			if a < 0xffff {
				return false
			}
		}
	}
	return true
}

func resizeImageMaxSide(img image.Image, maxSide int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxSide && h <= maxSide || w <= 0 || h <= 0 {
		return img
	}
	var dstW, dstH int
	if w >= h {
		dstW = maxSide
		dstH = int(math.Max(1, math.Round(float64(h)*float64(maxSide)/float64(w))))
	} else {
		dstH = maxSide
		dstW = int(math.Max(1, math.Round(float64(w)*float64(maxSide)/float64(h))))
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	xRatio := float64(w) / float64(dstW)
	yRatio := float64(h) / float64(dstH)
	for dy := 0; dy < dstH; dy++ {
		sy := (float64(dy)+0.5)*yRatio - 0.5
		y0 := int(math.Floor(sy))
		if y0 < 0 {
			y0 = 0
		}
		y1 := y0 + 1
		if y1 >= h {
			y1 = h - 1
		}
		fy := sy - float64(y0)
		if fy < 0 {
			fy = 0
		}
		for dx := 0; dx < dstW; dx++ {
			sx := (float64(dx)+0.5)*xRatio - 0.5
			x0 := int(math.Floor(sx))
			if x0 < 0 {
				x0 = 0
			}
			x1 := x0 + 1
			if x1 >= w {
				x1 = w - 1
			}
			fx := sx - float64(x0)
			if fx < 0 {
				fx = 0
			}
			c00 := color.NRGBAModel.Convert(img.At(b.Min.X+x0, b.Min.Y+y0)).(color.NRGBA)
			c10 := color.NRGBAModel.Convert(img.At(b.Min.X+x1, b.Min.Y+y0)).(color.NRGBA)
			c01 := color.NRGBAModel.Convert(img.At(b.Min.X+x0, b.Min.Y+y1)).(color.NRGBA)
			c11 := color.NRGBAModel.Convert(img.At(b.Min.X+x1, b.Min.Y+y1)).(color.NRGBA)
			lerp := func(v00, v10, v01, v11 uint8) uint8 {
				top := float64(v00)*(1-fx) + float64(v10)*fx
				bot := float64(v01)*(1-fx) + float64(v11)*fx
				return uint8(math.Round(top*(1-fy) + bot*fy))
			}
			dst.SetNRGBA(dx, dy, color.NRGBA{
				R: lerp(c00.R, c10.R, c01.R, c11.R),
				G: lerp(c00.G, c10.G, c01.G, c11.G),
				B: lerp(c00.B, c10.B, c01.B, c11.B),
				A: lerp(c00.A, c10.A, c01.A, c11.A),
			})
		}
	}
	return dst
}

// optimizeMusicCoverUpload sanitizes uploaded music covers, caps dimensions at 1024px,
// and converts opaque PNGs to JPEG (quality 88) whenever doing so shrinks the file by >=10%.
func optimizeMusicCoverUpload(r io.ReadSeeker, contentType string) (io.ReadSeeker, int64, string, bool, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, 0, contentType, false, err
	}
	switch contentType {
	case "image/jpeg":
		img, err := jpeg.Decode(r)
		if err != nil {
			_, seekErr := r.Seek(0, io.SeekStart)
			return r, 0, contentType, false, seekErr
		}
		img = resizeImageMaxSide(img, musicCoverMaxSide)
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: musicCoverJPEGQuality}); err != nil {
			_, seekErr := r.Seek(0, io.SeekStart)
			return r, 0, contentType, false, seekErr
		}
		data := buf.Bytes()
		return bytes.NewReader(data), int64(len(data)), "image/jpeg", true, nil
	case "image/png":
		img, err := png.Decode(r)
		if err != nil {
			_, seekErr := r.Seek(0, io.SeekStart)
			return r, 0, contentType, false, seekErr
		}
		opaque := imageIsOpaque(img)
		img = resizeImageMaxSide(img, musicCoverMaxSide)
		var pngBuf bytes.Buffer
		if err := png.Encode(&pngBuf, img); err != nil {
			_, seekErr := r.Seek(0, io.SeekStart)
			return r, 0, contentType, false, seekErr
		}
		pngData := pngBuf.Bytes()
		if opaque {
			var jpgBuf bytes.Buffer
			if err := jpeg.Encode(&jpgBuf, img, &jpeg.Options{Quality: musicCoverJPEGQuality}); err == nil {
				jpgData := jpgBuf.Bytes()
				baseline := int64(len(pngData))
				if origSize, seekErr := r.Seek(0, io.SeekEnd); seekErr == nil && origSize > 0 && origSize < baseline {
					baseline = origSize
				}
				if int64(len(jpgData)) < baseline*9/10 {
					return bytes.NewReader(jpgData), int64(len(jpgData)), "image/jpeg", true, nil
				}
			}
		}
		return bytes.NewReader(pngData), int64(len(pngData)), "image/png", true, nil
	default:
		return r, 0, contentType, false, nil
	}
}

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
