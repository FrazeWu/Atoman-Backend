package movies

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/storage"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Service struct {
	db          *gorm.DB
	posterStore storage.ObjectWriter
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

type CatalogFilter struct {
	Query     string
	Order     string
	Kind      string
	Category  string
	Genre     string
	HasPoster bool
	Country   string
	Year      int
	Limit     int
	Offset    int
}

type CatalogPage struct {
	Items  []model.MovieWork `json:"items"`
	Total  int64             `json:"total"`
	Limit  int               `json:"limit"`
	Offset int               `json:"offset"`
}

type WorkDetail struct {
	model.MovieWork
	Categories      []model.MovieCategory `json:"categories"`
	Aliases         []model.MovieAlias    `json:"aliases"`
	Seasons         []model.MovieSeason   `json:"seasons"`
	Credits         []model.MovieCredit   `json:"credits"`
	Sources         []PublicMovieSource   `json:"sources"`
	BangumiSubjects []BangumiSubjectRef   `json:"bangumi_subjects"`
}

func validCategory(c string) bool {
	switch c {
	case "", "movie", "series", "animation", "documentary", "variety", "other":
		return true
	}
	return false
}

func normalizeFilter(f CatalogFilter) (CatalogFilter, error) {
	f.Query = strings.TrimSpace(f.Query)
	if f.Order != "" && f.Order != "featured" {
		return f, apperr.BadRequest("movies.invalid_filter", "Invalid catalog order")
	}
	f.Genre = strings.ToLower(strings.TrimSpace(f.Genre))
	f.Country = strings.ToUpper(strings.TrimSpace(f.Country))
	if len([]rune(f.Genre)) > 48 || (f.Country != "" && (len(f.Country) != 2 || f.Country[0] < 'A' || f.Country[0] > 'Z' || f.Country[1] < 'A' || f.Country[1] > 'Z')) || f.Year < 0 || f.Year > 9999 {
		return f, apperr.BadRequest("movies.invalid_filter", "Invalid genre, country or year")
	}
	if len([]rune(f.Query)) > 200 || (f.Kind != "" && f.Kind != model.MovieKindFilm && f.Kind != model.MovieKindSeries) || !validCategory(f.Category) || f.Offset < 0 || f.Limit < 0 || f.Limit > 100 {
		return f, apperr.BadRequest("movies.invalid_filter", "Invalid movie catalog filter")
	}
	if f.Limit == 0 {
		f.Limit = 20
	}
	return f, nil
}

// Escape SQL LIKE metacharacters so search treats user input as literal text.
func likePattern(s string) string {
	return "%" + strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(s) + "%"
}

func (s *Service) List(ctx context.Context, f CatalogFilter) (CatalogPage, error) {
	f, err := normalizeFilter(f)
	if err != nil {
		return CatalogPage{}, err
	}
	page := CatalogPage{Items: []model.MovieWork{}, Limit: f.Limit, Offset: f.Offset}
	base := s.db.WithContext(ctx).Model(&model.MovieWork{}).Where("movie_works.lifecycle_status = ?", model.MovieStatusActive)
	if f.Kind != "" {
		base = base.Where("movie_works.kind = ?", f.Kind)
	}
	if f.Category != "" {
		base = base.Where("EXISTS (SELECT 1 FROM movie_categories mc WHERE mc.work_id = movie_works.id AND mc.deleted_at IS NULL AND mc.category = ?)", f.Category)
	}
	if f.Year > 0 {
		base = base.Where("movie_works.release_year = ?", f.Year)
	}
	if f.Genre != "" {
		v, _ := json.Marshal([]string{f.Genre})
		base = base.Where("movie_works.genres @> CAST(? AS jsonb)", string(v))
	}
	if f.HasPoster {
		base = base.Where("COALESCE(movie_works.poster_url, '') <> ''")
	}
	if f.Country != "" {
		v, _ := json.Marshal([]string{f.Country})
		base = base.Where("movie_works.countries @> CAST(? AS jsonb)", string(v))
	}
	if f.Query != "" {
		p := likePattern(f.Query)
		base = base.Where("(movie_works.title ILIKE ? OR movie_works.original_title ILIKE ? OR EXISTS (SELECT 1 FROM movie_aliases ma WHERE ma.work_id = movie_works.id AND ma.deleted_at IS NULL AND ma.title ILIKE ?) OR "+LocalizedTitleSearch+" OR EXISTS (SELECT 1 FROM movie_credits mc JOIN movie_people mp ON mp.id = mc.person_id AND mp.deleted_at IS NULL AND mp.lifecycle_status = ? WHERE mc.work_id = movie_works.id AND mc.deleted_at IS NULL AND (mp.name ILIKE ? OR mp.original_name ILIKE ?)))", p, p, p, p, p, p, model.MovieStatusActive, p, p)
	}
	if err := base.Count(&page.Total).Error; err != nil {
		return page, err
	}
	if f.Order == "featured" && f.Query == "" {
		// Put actually released, well documented works first. This is a
		// catalog-quality order, not an imported rating or popularity score.
		base = base.Order("CASE WHEN movie_works.release_year<=EXTRACT(YEAR FROM CURRENT_DATE) THEN 0 ELSE 1 END")
		base = base.Order("CASE WHEN COALESCE(movie_works.poster_url, '') <> '' THEN 0 ELSE 1 END").
			Order("CASE WHEN COALESCE(movie_works.description, '') <> '' THEN 0 ELSE 1 END")
		base = base.Order("CASE WHEN movie_works.id IN (SELECT work_id FROM movie_zhwiki_titles UNION SELECT work_id FROM movie_bangumi_matches WHERE match_status='work_match' AND chinese_title<>'') THEN 0 ELSE 1 END")
	}
	err = base.Order("movie_works.release_year DESC NULLS LAST, movie_works.id ASC").Limit(f.Limit).Offset(f.Offset).Find(&page.Items).Error
	if err == nil {
		err = attachLocalizedTitles(s.db.WithContext(ctx), page.Items)
	}
	return page, err
}

func (s *Service) Detail(ctx context.Context, id uuid.UUID) (WorkDetail, error) {
	result := WorkDetail{Categories: []model.MovieCategory{}, Aliases: []model.MovieAlias{}, Seasons: []model.MovieSeason{}, Credits: []model.MovieCredit{}, Sources: []PublicMovieSource{}}
	db := s.db.WithContext(ctx)
	if err := db.Where("id = ? AND lifecycle_status = ?", id, model.MovieStatusActive).First(&result.MovieWork).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return result, apperr.NotFound("movies.work_not_found", "Movie work not found")
		}
		return result, err
	}
	if err := db.Where("work_id = ?", id).Order("category ASC").Find(&result.Categories).Error; err != nil {
		return result, err
	}
	if err := db.Where("work_id = ?", id).Order("title ASC").Find(&result.Aliases).Error; err != nil {
		return result, err
	}
	if result.Kind == model.MovieKindSeries {
		if err := db.Where("work_id = ? AND lifecycle_status = ?", id, model.MovieStatusActive).Order("number ASC").Find(&result.Seasons).Error; err != nil {
			return result, err
		}
	}
	var sourceRows []model.MovieExternalWorkID
	if err := db.Where("work_id = ?", id).Order("provider ASC,namespace ASC,external_id ASC").Find(&sourceRows).Error; err != nil {
		return result, err
	}
	result.Sources = publicMovieSources(sourceRows)
	err := db.Model(&model.MovieCredit{}).
		Joins("JOIN movie_people AS p ON p.id = movie_credits.person_id AND p.deleted_at IS NULL AND p.lifecycle_status = ?", model.MovieStatusActive).
		Preload("Person", "lifecycle_status = ?", model.MovieStatusActive).Where("movie_credits.work_id = ?", id).
		Order("movie_credits.display_order ASC, movie_credits.id ASC").Find(&result.Credits).Error
	if err == nil {
		works := []model.MovieWork{result.MovieWork}
		err = attachLocalizedTitles(db, works)
		result.MovieWork = works[0]
	}
	if err == nil {
		result.BangumiSubjects, err = s.bangumiSubjects(ctx, id)
	}
	return result, err
}
