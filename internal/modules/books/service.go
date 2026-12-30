package books

import (
	"atoman/internal/platform/cachex"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"gorm.io/gorm"
)

// Service owns book authorization and future catalog/import operations.
type Service struct {
	db            *gorm.DB
	bookUpload    bookUploadStore
	bookResources bookUploadStore
	virusScanner  bookVirusScanner
	catalogCounts *cachex.Cache[int64]
}

func NewService(db *gorm.DB) *Service {
	return &Service{db: db, catalogCounts: cachex.New[int64](cachex.FromEnv(), "atoman:books:counts:v3", time.Minute, 10*time.Minute)}
}

func (s *Service) InvalidateCatalog() { s.catalogCounts.Invalidate() }

func (s *Service) WithBookUploadStore(store bookUploadStore) *Service {
	s.bookUpload = store
	return s
}

func (s *Service) WithS3(client *s3.Client) *Service {
	s.bookUpload = newS3BookUploadStore(client)
	s.bookResources = newPrivateBookResourceStore(client)
	return s
}

func (s *Service) WithBookResourceStore(store bookUploadStore) *Service {
	s.bookResources = store
	return s
}

func (s *Service) WithVirusScanner(scanner bookVirusScanner) *Service {
	s.virusScanner = scanner
	return s
}
