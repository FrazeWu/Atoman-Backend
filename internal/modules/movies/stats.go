package movies

import (
	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"context"
	"github.com/google/uuid"
	"strconv"
)

type WatchStats struct {
	Want               int64        `json:"want"`
	Watching           int64        `json:"watching"`
	Watched            int64        `json:"watched"`
	YearWatched        int64        `json:"year_watched"`
	RatingDistribution []ScoreCount `json:"rating_distribution" gorm:"-"`
	Genres             []GenreCount `json:"genres" gorm:"-"`
}
type ScoreCount struct {
	Score int   `json:"score"`
	Count int64 `json:"count"`
}
type GenreCount struct {
	Genre string `json:"genre"`
	Count int64  `json:"count"`
}

func (s *Service) Statistics(ctx context.Context, user uuid.UUID, year int) (WatchStats, error) {
	result := WatchStats{RatingDistribution: []ScoreCount{}, Genres: []GenreCount{}}
	if year < 1 || year > 9999 {
		return result, apperr.BadRequest("movies.invalid_year", "Invalid year")
	}
	db := s.db.WithContext(ctx)
	if err := activeUser(db, user); err != nil {
		return result, err
	}
	base := db.Table("movie_watches AS a").Joins("JOIN movie_works w ON w.id = a.work_id AND w.deleted_at IS NULL AND w.lifecycle_status = 'active'").Where("a.deleted_at IS NULL AND a.user_id = ?", user)
	if err := base.Select("COUNT(*) FILTER (WHERE a.status = 'want') AS want, COUNT(*) FILTER (WHERE a.status = 'watching') AS watching, COUNT(*) FILTER (WHERE a.status = 'watched') AS watched, COUNT(*) FILTER (WHERE a.status = 'watched' AND SUBSTRING(a.watched_on,1,4) = ?) AS year_watched", strconv.Itoa(year)).Scan(&result).Error; err != nil {
		return result, err
	}
	if err := db.Model(&model.MovieRating{}).Where("user_id = ?", user).Select("score,COUNT(*) AS count").Group("score").Order("score ASC").Scan(&result.RatingDistribution).Error; err != nil {
		return result, err
	}
	err := db.Table("movie_watches AS a").Joins("JOIN movie_works w ON w.id = a.work_id AND w.deleted_at IS NULL AND w.lifecycle_status = 'active'").Joins("CROSS JOIN LATERAL jsonb_array_elements_text(CASE WHEN jsonb_typeof(w.genres) = 'array' THEN w.genres ELSE '[]'::jsonb END) AS genre(value)").Where("a.deleted_at IS NULL AND a.user_id = ? AND a.status = 'watched' AND SUBSTRING(a.watched_on,1,4) = ?", user, strconv.Itoa(year)).Select("genre.value AS genre, COUNT(*) AS count").Group("genre.value").Order("count DESC, genre.value ASC").Limit(20).Scan(&result.Genres).Error
	return result, err
}

type PopularMovie struct {
	model.MovieWork
	RatingCount int64 `json:"rating_count"`
}

func (s *Service) Popular(ctx context.Context, kind string, limit, offset int) ([]PopularMovie, error) {
	f, err := normalizeFilter(CatalogFilter{Kind: kind, Limit: limit, Offset: offset})
	rows := []PopularMovie{}
	if err != nil {
		return rows, err
	}
	db := s.db.WithContext(ctx).Table("movie_works w").Joins("JOIN (SELECT r.work_id, COUNT(*) AS rating_count FROM movie_ratings r JOIN \"Users\" u ON u.uuid = r.user_id AND u.deleted_at IS NULL AND u.is_active = true WHERE r.deleted_at IS NULL AND r.updated_at >= NOW() - INTERVAL '30 days' GROUP BY r.work_id) recent ON recent.work_id = w.id").Where("w.deleted_at IS NULL AND w.lifecycle_status = 'active'")
	if f.Kind != "" {
		db = db.Where("w.kind = ?", f.Kind)
	}
	err = db.Select("w.*, recent.rating_count").Order("recent.rating_count DESC,w.id ASC").Limit(f.Limit).Offset(f.Offset).Scan(&rows).Error
	return rows, err
}
