package music

import (
	"atoman/internal/modules/feed"
	"atoman/internal/platform/cachex"
	"net/http"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"gorm.io/gorm"
)

type cachedMusicRecommendationPage struct {
	Items []feed.RecommendationItemDTO `json:"items"`
	Total int64                        `json:"total"`
}

type Service struct {
	db                          *gorm.DB
	repo                        *Repo
	s3                          *s3.Client
	remoteMediaHTTPClient       *http.Client
	albumImportMultipart        albumImportMultipartStore
	assetUploadMultipart        albumImportMultipartStore
	albumLinkSuggestions        AlbumLinkSuggestionProvider
	albumImportMetadataEnricher AlbumImportMetadataEnricher
	applePreviewHTTPClient      *http.Client
	applePreviewBaseURL         string
	lyricsSaveMu                sync.Mutex
	lyricsVoteMu                sync.Mutex
	metadataResults             *cachex.Cache[AlbumImportMetadataResult]
	recommendationPages         *cachex.Cache[cachedMusicRecommendationPage]
}

func NewService(db *gorm.DB) *Service {
	return &Service{
		db:                     db,
		repo:                   NewRepo(db),
		applePreviewHTTPClient: &http.Client{Timeout: 8 * time.Second},
		remoteMediaHTTPClient:  &http.Client{Timeout: 15 * time.Second},
		applePreviewBaseURL:    "https://itunes.apple.com/lookup",
		metadataResults:        cachex.New[AlbumImportMetadataResult](cachex.FromEnv(), "atoman:music:metadata:v1", 30*time.Minute, 30*time.Minute),
		recommendationPages:    cachex.New[cachedMusicRecommendationPage](nil, "atoman:music:recommend:v1", 60*time.Second, 3*time.Minute),
	}
}

func NewServiceWithS3(db *gorm.DB, s3Client *s3.Client) *Service {
	service := NewService(db)
	service.s3 = s3Client
	service.albumImportMultipart = newS3AlbumImportMultipartStore(s3Client)
	service.assetUploadMultipart = newS3PublicMusicMultipartStore(s3Client)
	return service
}

// WithAlbumLinkSuggestionProvider enables MusicBrainz-backed album suggestions.
// The provider is optional so catalog reads remain available without external metadata.
func (s *Service) WithAlbumLinkSuggestionProvider(provider AlbumLinkSuggestionProvider) *Service {
	s.albumLinkSuggestions = provider
	return s
}

func (s *Service) WithAlbumImportMetadataEnricher(enricher AlbumImportMetadataEnricher) *Service {
	s.albumImportMetadataEnricher = enricher
	return s
}

func normalizeMusicRecommendationPage(page int, pageSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}
