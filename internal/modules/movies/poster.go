package movies

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/storage"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var posterKey = regexp.MustCompile(`^[a-f0-9]{64}\.(jpg|png)$`)

func (s *Service) WithPosterStore(store *s3.Client) *Service {
	if store != nil {
		s.posterStore = store
	}
	return s
}
func validPosterURL(raw string) bool {
	prefix := strings.TrimRight(os.Getenv("S3_URL_PREFIX"), "/") + "/movies/posters/"
	if os.Getenv("S3_URL_PREFIX") == "" || !strings.HasPrefix(raw, prefix) {
		return false
	}
	u, e := url.Parse(raw)
	return e == nil && u.Scheme == "https" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && posterKey.MatchString(strings.TrimPrefix(raw, prefix))
}

type PosterInput struct {
	ImageData       string     `json:"image_data"`
	Credit          string     `json:"credit"`
	RightsConfirmed bool       `json:"rights_confirmed"`
	BaseRevision    *uuid.UUID `json:"base_revision,omitempty"`
}

func decodeMoviePoster(data string) ([]byte, string, error) {
	bad := apperr.BadRequest("movies.invalid_poster", "Poster must be a valid JPEG or PNG, up to 2 MB")
	parts := strings.SplitN(data, ",", 2)
	if len(parts) != 2 || len(parts[1]) > (2<<20)*4/3+8 {
		return nil, "", bad
	}
	mime := strings.TrimPrefix(parts[0], "data:")
	if mime != "image/jpeg;base64" && mime != "image/png;base64" {
		return nil, "", bad
	}
	mime = strings.TrimSuffix(mime, ";base64")
	b, e := base64.StdEncoding.DecodeString(parts[1])
	if e != nil || len(b) == 0 || len(b) > 2<<20 || http.DetectContentType(b) != mime {
		return nil, "", bad
	}
	cfg, format, e := image.DecodeConfig(bytes.NewReader(b))
	if e != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 || int64(cfg.Width)*int64(cfg.Height) > 12000000 {
		return nil, "", bad
	}
	if _, f, e := image.Decode(bytes.NewReader(b)); e != nil || f != format {
		return nil, "", bad
	}
	return b, mime, nil
}
func (s *Service) SavePoster(ctx context.Context, id uuid.UUID, user authctx.CurrentUser, in PosterInput) (RevisionView, error) {
	var empty RevisionView
	db := s.db.WithContext(ctx)
	if e := requireCatalogEditor(db, user); e != nil {
		return empty, e
	}
	if !in.RightsConfirmed || strings.TrimSpace(in.Credit) == "" || len([]rune(in.Credit)) > 1000 {
		return empty, apperr.BadRequest("movies.invalid_poster", "Confirm publication rights and provide source/attribution")
	}
	var w model.MovieWork
	if e := db.Where("id=? AND lifecycle_status=?", id, model.MovieStatusActive).Take(&w).Error; e != nil {
		return empty, e
	}
	var current model.Revision
	e := db.Where("content_type='movie_work' AND content_id=? AND is_current=true", id).Take(&current).Error
	if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
		return empty, e
	}
	if current.ID != uuid.Nil && (in.BaseRevision == nil || *in.BaseRevision != current.ID) {
		return empty, apperr.Conflict("movies.stale_revision", "Reload current metadata before editing")
	}
	if current.ID == uuid.Nil && in.BaseRevision != nil {
		return empty, apperr.Conflict("movies.stale_revision", "Reload current metadata before editing")
	}
	b, mime, e := decodeMoviePoster(in.ImageData)
	if e != nil {
		return empty, e
	}
	if s.posterStore == nil || os.Getenv("S3_BUCKET") == "" {
		return empty, apperr.Wrap(http.StatusServiceUnavailable, "storage.unavailable", "Poster storage unavailable", errors.New("storage not configured"))
	}
	ext := ".jpg"
	if mime == "image/png" {
		ext = ".png"
	}
	hash := sha256.Sum256(b)
	key := "movies/posters/" + hex.EncodeToString(hash[:]) + ext
	posterURL := strings.TrimRight(os.Getenv("S3_URL_PREFIX"), "/") + "/" + key
	if !validPosterURL(posterURL) {
		return empty, apperr.BadRequest("movies.invalid_poster", "Poster storage URL unavailable")
	}
	if e := storage.PutImmutablePublicObject(s.posterStore, os.Getenv("S3_BUCKET"), key, mime, bytes.NewReader(b)); e != nil {
		return empty, apperr.Wrap(http.StatusServiceUnavailable, "storage.unavailable", "Poster storage unavailable", e)
	}
	credit := strings.TrimSpace(in.Credit)
	return s.EditWork(ctx, id, user, MetadataInput{Title: w.Title, OriginalTitle: w.OriginalTitle, Description: w.Description, ReleaseDate: w.ReleaseDate, Source: "更新封面：" + credit, BaseRevision: in.BaseRevision, PosterURL: &posterURL, PosterCredit: &credit})
}
