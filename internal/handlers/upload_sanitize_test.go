package handlers

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func TestSanitizeUploadedImageStripsJPEGMetadata(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 120, G: 80, B: 200, A: 255})
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	// Inject a fake EXIF APP1 segment right after SOI (FF D8)
	b := raw.Bytes()
	exifPayload := []byte("Exif\x00\x00FAKE_GPS_SECRET")
	segLen := len(exifPayload) + 2
	var withExif bytes.Buffer
	withExif.Write(b[:2])
	withExif.Write([]byte{0xFF, 0xE1, byte(segLen >> 8), byte(segLen)})
	withExif.Write(exifPayload)
	withExif.Write(b[2:])

	sanitized, size, replaced, err := sanitizeUploadedImage(bytes.NewReader(withExif.Bytes()), "image/jpeg")
	if err != nil {
		t.Fatalf("sanitizeUploadedImage failed: %v", err)
	}
	if !replaced || size <= 0 {
		t.Fatalf("expected jpeg to be re-encoded, replaced=%v size=%d", replaced, size)
	}
	out, err := io.ReadAll(sanitized)
	if err != nil {
		t.Fatalf("read sanitized: %v", err)
	}
	if bytes.Contains(out, []byte("FAKE_GPS_SECRET")) {
		t.Fatalf("expected EXIF payload to be stripped from JPEG")
	}
}

func TestSanitizeUploadedImageReencodesPNG(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var raw bytes.Buffer
	if err := png.Encode(&raw, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	sanitized, size, replaced, err := sanitizeUploadedImage(bytes.NewReader(raw.Bytes()), "image/png")
	if err != nil {
		t.Fatalf("sanitizeUploadedImage png failed: %v", err)
	}
	if !replaced || size <= 0 || sanitized == nil {
		t.Fatalf("expected png to be re-encoded")
	}
}

func TestCheckUserUploadRateAndQuotaEnforcesDailyBytesWithoutDB(t *testing.T) {
	gin.SetMode(gin.TestMode)
	uid := uuid.New()
	c1, _ := gin.CreateTestContext(httptest.NewRecorder())
	if !checkUserUploadRateAndQuota(c1, nil, uid, "test.media", 60, 1024, 700) {
		t.Fatalf("expected first upload within daily byte budget to pass")
	}
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	if checkUserUploadRateAndQuota(c2, nil, uid, "test.media", 60, 1024, 400) {
		t.Fatalf("expected second upload exceeding 24h byte quota to be rejected")
	}
	if w2.Code != http.StatusTooManyRequests {
		t.Fatalf("expected HTTP 429 on byte quota exceeded, got %d", w2.Code)
	}
}
