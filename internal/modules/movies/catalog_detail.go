package movies

import (
	"context"
	"errors"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type SeasonDetail struct {
	model.MovieSeason
	Episodes        []model.MovieEpisode `json:"episodes"`
	BangumiSource   *BangumiSubjectRef   `json:"bangumi_source,omitempty"`
	BangumiEpisodes []BangumiEpisodeRef  `json:"bangumi_episodes,omitempty"`
}

type PersonDetail struct {
	model.MoviePerson
	Works []model.MovieWork `json:"works"`
}

type PeoplePage struct {
	Items  []model.MoviePerson `json:"items"`
	Total  int64               `json:"total"`
	Limit  int                 `json:"limit"`
	Offset int                 `json:"offset"`
}

func (s *Service) GetSeason(ctx context.Context, workID, seasonID uuid.UUID) (SeasonDetail, error) {
	result := SeasonDetail{Episodes: []model.MovieEpisode{}}
	db := s.db.WithContext(ctx)
	err := db.Model(&model.MovieSeason{}).
		Joins("JOIN movie_works w ON w.id = movie_seasons.work_id AND w.deleted_at IS NULL AND w.lifecycle_status = ? AND w.kind = ?", model.MovieStatusActive, model.MovieKindSeries).
		Where("movie_seasons.id = ? AND movie_seasons.work_id = ? AND movie_seasons.lifecycle_status = ?", seasonID, workID, model.MovieStatusActive).
		First(&result.MovieSeason).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return result, apperr.NotFound("movies.season_not_found", "Season not found")
	}
	if err != nil {
		return result, err
	}
	err = db.Where("season_id = ? AND lifecycle_status = ?", seasonID, model.MovieStatusActive).Order("number ASC").Find(&result.Episodes).Error
	if err == nil {
		err = attachBangumiSeason(db, workID, &result)
	}
	return result, err
}

func (s *Service) ListPeople(ctx context.Context, query string, limit, offset int) (PeoplePage, error) {
	f, err := normalizeFilter(CatalogFilter{Query: query, Limit: limit, Offset: offset})
	if err != nil {
		return PeoplePage{}, err
	}
	result := PeoplePage{Items: []model.MoviePerson{}, Limit: f.Limit, Offset: f.Offset}
	db := s.db.WithContext(ctx).Model(&model.MoviePerson{}).Where("movie_people.lifecycle_status = ?", model.MovieStatusActive)
	if f.Query != "" {
		p := likePattern(f.Query)
		db = db.Where("(movie_people.name ILIKE ? OR movie_people.original_name ILIKE ?)", p, p)
	}
	if err := db.Count(&result.Total).Error; err != nil {
		return result, err
	}
	err = db.Order("movie_people.name ASC, movie_people.id ASC").Limit(f.Limit).Offset(f.Offset).Find(&result.Items).Error
	return result, err
}

func (s *Service) GetPerson(ctx context.Context, id uuid.UUID) (PersonDetail, error) {
	result := PersonDetail{Works: []model.MovieWork{}}
	db := s.db.WithContext(ctx)
	if err := db.Where("id = ? AND lifecycle_status = ?", id, model.MovieStatusActive).First(&result.MoviePerson).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return result, apperr.NotFound("movies.person_not_found", "Person not found")
		}
		return result, err
	}
	err := db.Model(&model.MovieWork{}).Where("movie_works.lifecycle_status = ?", model.MovieStatusActive).
		Where("EXISTS (SELECT 1 FROM movie_credits c WHERE c.work_id = movie_works.id AND c.person_id = ? AND c.deleted_at IS NULL)", id).
		Order("movie_works.release_year DESC NULLS LAST, movie_works.id ASC").Limit(100).Find(&result.Works).Error
	if err == nil {
		err = attachLocalizedTitles(db, result.Works)
	}
	return result, err
}
