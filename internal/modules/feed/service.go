package feed

import (
	"atoman/internal/platform/llm"
	"atoman/internal/platform/ratelimit"
	"context"

	"atoman/internal/model"
	legacyfeed "atoman/internal/service"
	"golang.org/x/sync/singleflight"

	"gorm.io/gorm"
)

type Service struct {
	db                  *gorm.DB
	repo                *Repo
	syncSource          func(context.Context, *gorm.DB, model.FeedSource) (legacyfeed.RSSSyncResult, error)
	recommendationCache recommendationCache
	recommendationLoads singleflight.Group
	llm                 *llm.Service
	summaryLimiter      *ratelimit.Limiter
}

func NewService(db *gorm.DB) *Service {
	return &Service{
		db:                  db,
		repo:                NewRepo(db),
		syncSource:          legacyfeed.SyncSingleRSSWithResultContext,
		recommendationCache: newRecommendationCacheFromEnv(),
	}
}
