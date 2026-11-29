package blog

import (
	"context"
	"io"
	"time"

	"atoman/internal/modules/reference"
	"atoman/internal/platform/cachex"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type ExportAssetReader interface {
	ReadExportAsset(context.Context, string, int64) (io.ReadCloser, error)
}

type cachedBlogRecommendationPage struct {
	Items []RecommendationItemDTO `json:"items"`
	Total int64                   `json:"total"`
}

type Service struct {
	db                   *gorm.DB
	repo                 *Repo
	references           *reference.Service
	exportAssets         ExportAssetReader
	publicRecommendations *cachex.Cache[cachedBlogRecommendationPage]
}

func (s *Service) WithExportAssetReader(reader ExportAssetReader) *Service {
	s.exportAssets = reader
	return s
}

func NewService(db *gorm.DB) *Service {
	return &Service{
		db:                    db,
		repo:                  NewRepo(db),
		references:            reference.NewService(db),
		publicRecommendations: cachex.New[cachedBlogRecommendationPage](cachex.FromEnv(), "atoman:blog:recommend:v1", 45*time.Second, 3*time.Minute),
	}
}

func dedupeUUIDs(values []uuid.UUID) []uuid.UUID {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[uuid.UUID]struct{}, len(values))
	result := make([]uuid.UUID, 0, len(values))
	for _, value := range values {
		if value == uuid.Nil {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}
