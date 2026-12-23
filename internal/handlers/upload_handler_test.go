package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"atoman/internal/middleware"
	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/session"
	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func multipartUploadBody(t *testing.T, purpose, filename, contentType string, content []byte) (*bytes.Buffer, string) {
	t.Helper()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	if err := writer.WriteField("purpose", purpose); err != nil {
		t.Fatalf("write purpose: %v", err)
	}
	part, err := writer.CreatePart(map[string][]string{
		"Content-Disposition": {`form-data; name="file"; filename="` + filename + `"`},
		"Content-Type":        {contentType},
	})
	if err != nil {
		t.Fatalf("create file part: %v", err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatalf("write file part: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	return body, writer.FormDataContentType()
}

func validPNGBytes() []byte {
	return []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89,
	}
}

func fakeS3ClientForUploadTest(t *testing.T, capturedPath *string, capturedContentType *string) *s3.S3 {
	return fakeS3ClientForUploadTestWithACL(t, capturedPath, capturedContentType, nil)
}

func fakeS3ClientForUploadTestWithACL(t *testing.T, capturedPath *string, capturedContentType *string, capturedACL *string) *s3.S3 {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method != http.MethodPut {
			t.Fatalf("expected S3 PUT or HEAD, got %s", r.Method)
		}
		*capturedPath = r.URL.EscapedPath()
		*capturedContentType = r.Header.Get("Content-Type")
		if capturedACL != nil {
			*capturedACL = r.Header.Get("X-Amz-Acl")
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	sess, err := session.NewSession(&aws.Config{
		Region:           aws.String("us-test-1"),
		Endpoint:         aws.String(server.URL),
		Credentials:      credentials.NewStaticCredentials("access", "secret", ""),
		S3ForcePathStyle: aws.Bool(true),
	})
	if err != nil {
		t.Fatalf("new s3 session: %v", err)
	}
	return s3.New(sess)
}

func TestUploadMusicAssetStoresInS3AndPersistsMediaAsset(t *testing.T) {
	t.Setenv("S3_BUCKET", "atoman-test")
	t.Setenv("S3_URL_PREFIX", "https://cdn.example.com/assets")
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	middleware.SetAuthDB(db)
	testdb.Migrate(t, db, &model.User{}, &model.AuthSession{}, &model.MediaAsset{})
	user := model.User{Username: "alice", Email: "alice@example.com", Password: "hash", Role: "user", IsActive: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}

	var s3Path string
	var s3ContentType string
	r := gin.New()
	SetupUploadRoutes(r, db, fakeS3ClientForUploadTest(t, &s3Path, &s3ContentType))

	body, contentType := multipartUploadBody(t, "music.cover", "avatar.png", "image/png", validPNGBytes())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/uploads", body)
	req.Header.Set("Authorization", "Bearer "+apiAuthTokenForTest(t, db, user))
	req.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data struct {
			ID          string `json:"id"`
			URL         string `json:"url"`
			Key         string `json:"key"`
			ContentType string `json:"content_type"`
			Size        int64  `json:"size"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Data.ID == "" {
		t.Fatalf("expected persisted media asset id: %s", w.Body.String())
	}
	if strings.HasPrefix(resp.Data.URL, "/uploads/") {
		t.Fatalf("upload returned local uploads URL: %s", resp.Data.URL)
	}
	wantKeyPrefix := "music/covers/uploads/users/" + user.UUID.String() + "/"
	if !strings.HasPrefix(resp.Data.Key, wantKeyPrefix) {
		t.Fatalf("expected key prefix %q, got %q", wantKeyPrefix, resp.Data.Key)
	}
	if !strings.HasSuffix(resp.Data.Key, ".png") {
		t.Fatalf("expected key to keep png extension, got %q", resp.Data.Key)
	}
	if resp.Data.URL != "https://cdn.example.com/assets/"+resp.Data.Key {
		t.Fatalf("unexpected URL %q for key %q", resp.Data.URL, resp.Data.Key)
	}
	if resp.Data.ContentType != "image/png" || resp.Data.Size != int64(len(validPNGBytes())) {
		t.Fatalf("unexpected upload metadata: %#v", resp.Data)
	}
	if s3Path != "/atoman-test/"+resp.Data.Key {
		t.Fatalf("expected S3 path to include key, got %q", s3Path)
	}
	if s3ContentType != "image/png" {
		t.Fatalf("expected S3 content type image/png, got %q", s3ContentType)
	}

	var asset model.MediaAsset
	if err := db.First(&asset, "key = ?", resp.Data.Key).Error; err != nil {
		t.Fatalf("load media asset: %v", err)
	}
	if asset.UserID == nil || *asset.UserID != user.UUID || asset.Purpose != "music.cover" || asset.URL != resp.Data.URL {
		t.Fatalf("unexpected persisted media asset: %#v", asset)
	}
}

func TestUploadAssetCompressesOpaqueLargePNGMusicCoverToJPEG(t *testing.T) {
	t.Setenv("S3_BUCKET", "atoman-test")
	t.Setenv("S3_URL_PREFIX", "https://cdn.example.com/assets")
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	middleware.SetAuthDB(db)
	testdb.Migrate(t, db, &model.User{}, &model.AuthSession{}, &model.MediaAsset{})
	user := model.User{Username: "alice-cover", Email: "alice-cover@example.com", Password: "hash", Role: "user", IsActive: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}

	img := image.NewNRGBA(image.Rect(0, 0, 1200, 1200))
	seed := uint32(123456789)
	for y := 0; y < 1200; y++ {
		for x := 0; x < 1200; x++ {
			seed = seed*1664525 + 1013904223
			baseR := x * 240 / 1200
			baseG := y * 240 / 1200
			baseB := ((x + y) * 240) / 2400
			jitter := int(seed >> 28) // 0..15 subtle photographic grain
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(baseR + jitter),
				G: uint8(baseG + jitter),
				B: uint8(baseB + jitter),
				A: 255,
			})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("encode png fixture: %v", err)
	}
	rawPNG := pngBuf.Bytes()

	var s3Path, s3ContentType string
	r := gin.New()
	SetupUploadRoutes(r, db, fakeS3ClientForUploadTest(t, &s3Path, &s3ContentType))
	body, contentType := multipartUploadBody(t, "music.cover", "cover.png", "image/png", rawPNG)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/uploads", body)
	req.Header.Set("Authorization", "Bearer "+apiAuthTokenForTest(t, db, user))
	req.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data struct {
			Key         string `json:"key"`
			ContentType string `json:"content_type"`
			Size        int64  `json:"size"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !strings.HasSuffix(resp.Data.Key, ".jpg") || resp.Data.ContentType != "image/jpeg" || s3ContentType != "image/jpeg" {
		t.Fatalf("expected opaque large PNG to convert to JPEG, got data=%#v s3ContentType=%q", resp.Data, s3ContentType)
	}
	if resp.Data.Size >= int64(len(rawPNG))*9/10 {
		t.Fatalf("expected compressed size < 90%% of %d, got %d", len(rawPNG), resp.Data.Size)
	}
	var asset model.MediaAsset
	if err := db.First(&asset, "key = ?", resp.Data.Key).Error; err != nil {
		t.Fatalf("load media asset: %v", err)
	}
	if asset.ContentType != "image/jpeg" || asset.Size != resp.Data.Size {
		t.Fatalf("unexpected persisted asset metadata: %#v", asset)
	}
}

func TestOptimizeMusicCoverUploadPreservesTransparency(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 1200, 1200))
	for y := 0; y < 1200; y++ {
		for x := 0; x < 1200; x++ {
			a := uint8(255)
			if x < 10 && y < 10 {
				a = 0
			}
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8((x*7 + y*13) % 256),
				G: uint8((x*11 + y*5) % 256),
				B: uint8((x*3 + y*17) % 256),
				A: a,
			})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("encode png fixture: %v", err)
	}
	out, _, nextType, replaced, err := optimizeMusicCoverUpload(bytes.NewReader(pngBuf.Bytes()), "image/png")
	if err != nil {
		t.Fatalf("optimize transparent png: %v", err)
	}
	if !replaced || nextType != "image/png" {
		t.Fatalf("expected transparent PNG to remain image/png, got replaced=%v type=%q", replaced, nextType)
	}
	decoded, err := png.Decode(out)
	if err != nil {
		t.Fatalf("decode optimized png: %v", err)
	}
	if decoded.Bounds().Dx() != 1024 || decoded.Bounds().Dy() != 1024 {
		t.Fatalf("expected resized bounds 1024x1024, got %v", decoded.Bounds())
	}
}

func TestUploadAssetDeletesObjectWhenMediaAssetPersistenceFails(t *testing.T) {
	t.Setenv("S3_BUCKET", "atoman-test")
	t.Setenv("S3_URL_PREFIX", "https://cdn.example.com/assets")
	gin.SetMode(gin.TestMode)

	var putCount, deleteCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			putCount++
			_, _ = io.Copy(io.Discard, r.Body)
		case http.MethodDelete:
			deleteCount++
		default:
			t.Fatalf("unexpected S3 method %s", r.Method)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	sess, err := session.NewSession(&aws.Config{
		Region:           aws.String("us-test-1"),
		Endpoint:         aws.String(server.URL),
		Credentials:      credentials.NewStaticCredentials("access", "secret", ""),
		S3ForcePathStyle: aws.Bool(true),
	})
	if err != nil {
		t.Fatalf("new s3 session: %v", err)
	}

	db := testdb.Open(t) // Inject the database failure after the object has been uploaded.
	if err := db.AutoMigrate(&model.MediaAsset{}); err != nil {
		t.Fatalf("migrate media assets: %v", err)
	}
	callbackName := "test:upload-media-asset-failure-" + uuid.NewString()
	if err := db.Callback().Create().Before("gorm:create").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Table == "media_assets" {
			tx.AddError(errors.New("injected media asset persistence failure"))
		}
	}); err != nil {
		t.Fatalf("register media asset failure callback: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Callback().Create().Remove(callbackName)
	})
	r := gin.New()
	r.POST("/uploads", func(c *gin.Context) {
		authctx.SetCurrentUser(c, authctx.CurrentUser{ID: uuid.New(), Role: authctx.RoleUser})
		UploadAsset(db, s3.New(sess))(c)
	})
	body, contentType := multipartUploadBody(t, "music.cover", "avatar.png", "image/png", validPNGBytes())
	req := httptest.NewRequest(http.MethodPost, "/uploads", body)
	req.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected persistence failure, got %d: %s", w.Code, w.Body.String())
	}
	if putCount != 1 || deleteCount != 1 {
		t.Fatalf("expected one uploaded object to be removed, got put=%d delete=%d", putCount, deleteCount)
	}
}

func TestUploadCommentImageStoresCommentPurposeAndReturnsAssetID(t *testing.T) {
	t.Setenv("S3_BUCKET", "atoman-test")
	t.Setenv("S3_URL_PREFIX", "https://cdn.example.com/assets")
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	middleware.SetAuthDB(db)
	t.Cleanup(func() { middleware.SetAuthDB(nil) })
	testdb.Migrate(t, db, &model.User{}, &model.AuthSession{}, &model.MediaAsset{})
	user := model.User{Username: "commenter", Email: "commenter@example.com", Password: "hash", Role: "user", IsActive: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	var path, contentType string
	r := gin.New()
	SetupUploadRoutes(r, db, fakeS3ClientForUploadTest(t, &path, &contentType))
	body, multipartType := multipartUploadBody(t, "comment.image", "comment.png", "image/png", validPNGBytes())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/uploads", body)
	req.Header.Set("Authorization", "Bearer "+apiAuthTokenForTest(t, db, user))
	req.Header.Set("Content-Type", multipartType)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var response struct {
		Data struct {
			ID  string `json:"id"`
			Key string `json:"key"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Data.ID == "" || !strings.HasPrefix(response.Data.Key, "comments/") {
		t.Fatalf("unexpected comment image response: %s", w.Body.String())
	}
	var asset model.MediaAsset
	if err := db.First(&asset, "id = ?", response.Data.ID).Error; err != nil {
		t.Fatal(err)
	}
	if asset.Purpose != "comment.image" || asset.UserID == nil || *asset.UserID != user.UUID {
		t.Fatalf("unexpected asset: %#v", asset)
	}
}

func TestUploadUserAvatarUsesUserMediaKey(t *testing.T) {
	t.Setenv("S3_BUCKET", "atoman-test")
	t.Setenv("S3_URL_PREFIX", "https://cdn.example.com/assets")
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	middleware.SetAuthDB(db)
	t.Cleanup(func() { middleware.SetAuthDB(nil) })
	testdb.Migrate(t, db, &model.User{}, &model.AuthSession{}, &model.MediaAsset{})
	user := model.User{Username: "avatar-user", Email: "avatar@example.com", Password: "hash", Role: "user", IsActive: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}

	var path, contentType string
	r := gin.New()
	SetupUploadRoutes(r, db, fakeS3ClientForUploadTest(t, &path, &contentType))
	body, multipartType := multipartUploadBody(t, "user.avatar", "avatar.png", "image/png", validPNGBytes())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/uploads", body)
	req.Header.Set("Authorization", "Bearer "+apiAuthTokenForTest(t, db, user))
	req.Header.Set("Content-Type", multipartType)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}

	var response struct {
		Data struct {
			ID  string `json:"id"`
			Key string `json:"key"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	wantKey := "users/avatars/" + user.UUID.String() + "/new"
	if response.Data.Key != wantKey {
		t.Fatalf("expected avatar key %q, got %q", wantKey, response.Data.Key)
	}
	var asset model.MediaAsset
	if err := db.First(&asset, "id = ?", response.Data.ID).Error; err != nil {
		t.Fatal(err)
	}
	if asset.Purpose != "user.avatar" || asset.UserID == nil || *asset.UserID != user.UUID {
		t.Fatalf("unexpected asset: %#v", asset)
	}
}

func TestUniqueUploadFilenameUsesVerifiedImageContentTypeExtension(t *testing.T) {
	if got := uniqueUploadFilename("spoofed.jpg", "image/png"); !strings.HasSuffix(got, ".png") {
		t.Fatalf("expected verified PNG extension, got %q", got)
	}
	if got := uniqueUploadFilename("photo.png", "image/jpeg"); !strings.HasSuffix(got, ".jpg") {
		t.Fatalf("expected verified JPEG extension, got %q", got)
	}
	if got := uniqueUploadFilename("track.custom", "audio/mpeg"); !strings.HasSuffix(got, ".custom") {
		t.Fatalf("expected audio extension preservation, got %q", got)
	}
}

func TestUploadContentMatchesDeclaredAudio(t *testing.T) {
	valid := bytes.NewReader([]byte("ID3\x04\x00\x00audio"))
	if !uploadContentMatchesDeclared(valid, "audio/mpeg") {
		t.Fatal("valid MP3 header was rejected")
	}
	spoofed := bytes.NewReader([]byte("plain text pretending to be audio"))
	if uploadContentMatchesDeclared(spoofed, "audio/mpeg") {
		t.Fatal("spoofed MP3 content was accepted")
	}
	mismatch := bytes.NewReader([]byte("fLaC\x00\x00"))
	if uploadContentMatchesDeclared(mismatch, "audio/mpeg") {
		t.Fatal("FLAC content was accepted as MP3")
	}
}

func TestUploadMusicCoverRejectsSpoofedImageContentType(t *testing.T) {
	t.Setenv("S3_BUCKET", "atoman-test")
	t.Setenv("S3_URL_PREFIX", "https://cdn.example.com/assets")
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	middleware.SetAuthDB(db)
	testdb.Migrate(t, db, &model.User{}, &model.AuthSession{}, &model.MediaAsset{})
	user := model.User{Username: "alice", Email: "alice@example.com", Password: "hash", Role: "user", IsActive: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}

	var s3Path string
	var s3ContentType string
	r := gin.New()
	SetupUploadRoutes(r, db, fakeS3ClientForUploadTest(t, &s3Path, &s3ContentType))

	body, contentType := multipartUploadBody(t, "music.cover", "avatar.png", "image/png", []byte("not really a png"))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/uploads", body)
	req.Header.Set("Authorization", "Bearer "+apiAuthTokenForTest(t, db, user))
	req.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for spoofed image content, got %d: %s", w.Code, w.Body.String())
	}
	if s3Path != "" || s3ContentType != "" {
		t.Fatalf("expected spoofed upload to be rejected before S3, got path=%q contentType=%q", s3Path, s3ContentType)
	}
	var count int64
	if err := db.Model(&model.MediaAsset{}).Count(&count).Error; err != nil {
		t.Fatalf("count media assets: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected no media asset for spoofed upload, got %d", count)
	}
}

func TestUploadMusicAssetRequiresS3Storage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	middleware.SetAuthDB(db)
	testdb.Migrate(t, db, &model.User{}, &model.AuthSession{}, &model.MediaAsset{})
	user := model.User{Username: "alice", Email: "alice@example.com", Password: "hash", Role: "user", IsActive: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}

	r := gin.New()
	SetupUploadRoutes(r, db, nil)

	body, contentType := multipartUploadBody(t, "music.cover", "avatar.png", "image/png", validPNGBytes())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/uploads", body)
	req.Header.Set("Authorization", "Bearer "+apiAuthTokenForTest(t, db, user))
	req.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when S3 is unavailable, got %d: %s", w.Code, w.Body.String())
	}
	if w.Body.String() != `{"code":"storage.unavailable","error":"Storage service is unavailable"}` {
		t.Fatalf("unexpected body: %s", w.Body.String())
	}
	var count int64
	if err := db.Model(&model.MediaAsset{}).Count(&count).Error; err != nil {
		t.Fatalf("count media assets: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected no local media asset fallback, got %d persisted assets", count)
	}
}
