package movies

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"atoman/internal/model"
	"atoman/internal/modules/reputation"
	"atoman/internal/platform/apperr"
	"atoman/internal/rating"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type RatingSummary struct {
	WorkID              uuid.UUID `json:"target_id"`
	RatingScore         float64   `json:"rating_score"`
	RatingCount         int64     `json:"rating_count"`
	WeightedRatingScore *float64  `json:"weighted_rating_score"`
	RatingActive        bool      `json:"rating_active"`
	MinimumRatingCount  int       `json:"minimum_rating_count"`
	ViewerRating        *int      `json:"viewer_rating,omitempty"`
}

func (s *Service) target(db *gorm.DB, id uuid.UUID, kind string) error {
	var count int64
	var err error
	switch kind {
	case "work":
		err = db.Model(&model.MovieWork{}).Where("id = ? AND lifecycle_status = ?", id, model.MovieStatusActive).Count(&count).Error
	case "season":
		err = db.Model(&model.MovieSeason{}).Joins("JOIN movie_works w ON w.id = movie_seasons.work_id AND w.deleted_at IS NULL AND w.lifecycle_status = ? AND w.kind = ?", model.MovieStatusActive, model.MovieKindSeries).Where("movie_seasons.id = ? AND movie_seasons.lifecycle_status = ?", id, model.MovieStatusActive).Count(&count).Error
	default:
		return apperr.BadRequest("movies.invalid_target", "Invalid rating target")
	}
	if err != nil {
		return err
	}
	if count == 0 {
		return apperr.NotFound("movies.target_not_found", "Movie or season not found")
	}
	return nil
}
func activeUser(db *gorm.DB, id uuid.UUID) error {
	if id == uuid.Nil {
		return apperr.Unauthorized("Login required")
	}
	var count int64
	if err := db.Model(&model.User{}).Where("uuid = ? AND is_active = true", id).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return apperr.Forbidden("movies.account_inactive", "An active account is required")
	}
	return nil
}

func (s *Service) loadRating(db *gorm.DB, id, user uuid.UUID) (RatingSummary, error) {
	r := RatingSummary{WorkID: id}
	if err := db.Table("(?) AS ratings", reputation.CatalogWeightedRatingQuery(db, reputation.CatalogRatingMovies)).Where("ratings.work_id = ?", id).Scan(&r).Error; err != nil {
		return r, err
	}
	r.RatingScore, r.WeightedRatingScore, r.RatingActive, r.MinimumRatingCount = reputation.FinishCatalogRating(r.RatingScore, r.WeightedRatingScore, r.RatingCount)
	if user != uuid.Nil {
		var vote model.MovieRating
		err := db.Where("work_id = ? AND user_id = ?", id, user).First(&vote).Error
		if err == nil {
			r.ViewerRating = &vote.Score
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return r, err
		}
	}
	return r, nil
}
func (s *Service) GetRating(ctx context.Context, id uuid.UUID, kind string, user uuid.UUID) (RatingSummary, error) {
	var r RatingSummary
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.target(tx, id, kind); err != nil {
			return err
		}
		var err error
		r, err = s.loadRating(tx, id, user)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return r, err
}
func (s *Service) SetRating(ctx context.Context, id uuid.UUID, kind string, user uuid.UUID, score *int) (RatingSummary, error) {
	var r RatingSummary
	if score != nil && !rating.ValidScore(*score) {
		return r, apperr.BadRequest("movies.invalid_score", rating.ScoreRangeMessage)
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := activeUser(tx, user); err != nil {
			return err
		}
		if err := s.target(tx, id, kind); err != nil {
			return err
		}
		if score == nil {
			if err := tx.Where("user_id = ? AND work_id = ?", user, id).Delete(&model.MovieRating{}).Error; err != nil {
				return err
			}
		} else {
			vote := model.MovieRating{UserID: user, WorkID: id, Score: *score}
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}, {Name: "work_id"}}, DoUpdates: clause.Assignments(map[string]any{"score": *score, "deleted_at": nil, "updated_at": time.Now().UTC()})}).Create(&vote).Error; err != nil {
				return err
			}
		}
		var err error
		r, err = s.loadRating(tx, id, user)
		return err
	})
	return r, err
}

type RankingItem struct {
	RatingSummary
	Title     string `json:"title"`
	PosterURL string `json:"poster_url"`
	Kind      string `json:"kind"`
}
type RankingPage struct {
	Items []RankingItem `json:"items"`
	Total int64         `json:"total"`
}

func (s *Service) Ranking(ctx context.Context, kind string, year, limit, offset int) (RankingPage, error) {
	f, err := normalizeFilter(CatalogFilter{Kind: kind, Year: year, Limit: limit, Offset: offset})
	p := RankingPage{Items: []RankingItem{}}
	if err != nil {
		return p, err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Table("(?) AS ratings", reputation.CatalogWeightedRatingQuery(tx, reputation.CatalogRatingMovies)).Joins("JOIN movie_works w ON w.id = ratings.work_id AND w.deleted_at IS NULL AND w.lifecycle_status = ?", model.MovieStatusActive).Where("ratings.rating_count >= ? AND ratings.weighted_rating_score IS NOT NULL", reputation.BlogMinimumRatingCount)
		if f.Kind != "" {
			q = q.Where("w.kind = ?", f.Kind)
		}
		if f.Year > 0 {
			q = q.Where("w.release_year = ?", f.Year)
		}
		if err := q.Count(&p.Total).Error; err != nil {
			return err
		}
		if err := q.Select("ratings.*, w.title, w.poster_url, w.kind").Order("ratings.weighted_rating_score DESC, ratings.rating_count DESC, ratings.work_id ASC").Limit(f.Limit).Offset(f.Offset).Scan(&p.Items).Error; err != nil {
			return err
		}
		for i := range p.Items {
			r := &p.Items[i]
			r.RatingScore, r.WeightedRatingScore, r.RatingActive, r.MinimumRatingCount = reputation.FinishCatalogRating(r.RatingScore, r.WeightedRatingScore, r.RatingCount)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return p, err
}

type WatchInput struct {
	Status    string   `json:"status"`
	WatchedOn string   `json:"watched_on"`
	Tags      []string `json:"tags"`
	Public    bool     `json:"public"`
}

func (s *Service) SaveWatch(ctx context.Context, id, user uuid.UUID, in WatchInput) (model.MovieWatch, error) {
	r := model.MovieWatch{UserID: user, WorkID: id, Status: in.Status, WatchedOn: in.WatchedOn, Tags: in.Tags, Public: in.Public}
	if in.Status != "want" && in.Status != "watching" && in.Status != "watched" {
		return r, apperr.BadRequest("movies.invalid_status", "Invalid watch status")
	}
	if in.WatchedOn != "" {
		if _, err := time.Parse("2006-01-02", in.WatchedOn); err != nil || in.Status != "watched" {
			return r, apperr.BadRequest("movies.invalid_date", "Invalid watched date")
		}
	}
	if len(in.Tags) > 20 {
		return r, apperr.BadRequest("movies.invalid_tags", "Too many tags")
	}
	for _, t := range in.Tags {
		if len([]rune(t)) > 40 {
			return r, apperr.BadRequest("movies.invalid_tags", "Tag too long")
		}
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := activeUser(tx, user); err != nil {
			return err
		}
		if err := s.target(tx, id, "work"); err != nil {
			return err
		}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}, {Name: "work_id"}}, DoUpdates: clause.AssignmentColumns([]string{"status", "watched_on", "tags", "public", "updated_at", "deleted_at"})}).Create(&r).Error; err != nil {
			return err
		}
		r = model.MovieWatch{}
		return tx.Where("user_id = ? AND work_id = ?", user, id).Take(&r).Error
	})
	return r, err
}

type WatchItem struct {
	model.MovieWatch
	Title     string `json:"title"`
	PosterURL string `json:"poster_url"`
}

func (s *Service) Watches(ctx context.Context, user uuid.UUID) ([]WatchItem, error) {
	rows := []WatchItem{}
	db := s.db.WithContext(ctx)
	if err := activeUser(db, user); err != nil {
		return rows, err
	}
	err := db.Model(&model.MovieWatch{}).Select("movie_watches.*, w.title, w.poster_url").Joins("JOIN movie_works w ON w.id = movie_watches.work_id AND w.deleted_at IS NULL AND w.lifecycle_status = ?", model.MovieStatusActive).Where("movie_watches.user_id = ?", user).Order("movie_watches.updated_at DESC").Limit(500).Scan(&rows).Error
	return rows, err
}
func (s *Service) DeleteWatch(ctx context.Context, id, user uuid.UUID) error {
	db := s.db.WithContext(ctx)
	if err := activeUser(db, user); err != nil {
		return err
	}
	return db.Where("user_id = ? AND work_id = ?", user, id).Delete(&model.MovieWatch{}).Error
}

type ReviewInput struct {
	Body    string `json:"body"`
	Spoiler bool   `json:"spoiler"`
	Public  bool   `json:"public"`
}

func (s *Service) SaveReview(ctx context.Context, id, user uuid.UUID, kind string, in ReviewInput) (model.MovieReview, error) {
	r := model.MovieReview{UserID: user, WorkID: id, Body: strings.TrimSpace(in.Body), Spoiler: in.Spoiler, Public: in.Public}
	if r.Body == "" || len([]rune(r.Body)) > 350 {
		return r, apperr.BadRequest("movies.invalid_review", "Review must be 1–350 characters")
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := activeUser(tx, user); err != nil {
			return err
		}
		if err := s.target(tx, id, kind); err != nil {
			return err
		}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}, {Name: "work_id"}}, DoUpdates: clause.AssignmentColumns([]string{"body", "spoiler", "public", "updated_at", "deleted_at"})}).Create(&r).Error; err != nil {
			return err
		}
		r = model.MovieReview{}
		return tx.Where("user_id = ? AND work_id = ?", user, id).Take(&r).Error
	})
	return r, err
}
func (s *Service) Reviews(ctx context.Context, id, user uuid.UUID, kind string) ([]model.MovieReview, error) {
	rows := []model.MovieReview{}
	db := s.db.WithContext(ctx)
	if err := s.target(db, id, kind); err != nil {
		return rows, err
	}
	q := db.Model(&model.MovieReview{}).Joins("JOIN \"Users\" u ON u.uuid = movie_reviews.user_id AND u.is_active = true AND u.deleted_at IS NULL").Where("movie_reviews.work_id = ?", id)
	if user == uuid.Nil {
		q = q.Where("movie_reviews.public = true")
	} else {
		q = q.Where("(movie_reviews.public = true OR movie_reviews.user_id = ?)", user)
	}
	err := q.Order("movie_reviews.updated_at DESC").Limit(100).Find(&rows).Error
	return rows, err
}
func (s *Service) DeleteReview(ctx context.Context, id, user uuid.UUID) error {
	db := s.db.WithContext(ctx)
	if err := activeUser(db, user); err != nil {
		return err
	}
	return db.Where("user_id = ? AND work_id = ?", user, id).Delete(&model.MovieReview{}).Error
}
