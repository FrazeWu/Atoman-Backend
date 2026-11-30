package reputation

import (
	"atoman/internal/model"
	ratingpolicy "atoman/internal/rating"
	"gorm.io/gorm"
)

type CatalogRatingSource uint8

const (
	CatalogRatingBooks CatalogRatingSource = iota
	CatalogRatingMovies
)

func CatalogWeightedRatingQuery(db *gorm.DB, source CatalogRatingSource) *gorm.DB {
	table := "book_ratings"
	if source == CatalogRatingMovies {
		table = "movie_ratings"
	}
	votes := db.Table(table+" AS r").
		Joins(`JOIN "Users" AS u ON u.uuid = r.user_id AND u.is_active = true AND u.deleted_at IS NULL`).
		Where("r.deleted_at IS NULL AND r.score BETWEEN ? AND ?", ratingpolicy.MinimumScore, ratingpolicy.MaximumScore)
	weight := "CAST(? AS double precision)"
	args := []any{InitialQuality / 100}
	// This also allows isolated catalog deployments/tests before reputation is enabled.
	// Avoid querying absent tables inside a transaction: PostgreSQL would abort it.
	if db.Migrator().HasTable(&model.ReputationRun{}) && db.Migrator().HasTable(&model.UserReputationSnapshot{}) {
		latest := db.Model(&model.ReputationRun{}).Select("id").
			Where("status = ? AND published_at IS NOT NULL", model.ReputationRunPublished).
			Order("published_at DESC, id DESC").Limit(1)
		votes = votes.Joins("LEFT JOIN user_reputation_snapshots AS reputation ON reputation.user_id = r.user_id AND reputation.run_id = (?) AND reputation.deleted_at IS NULL", latest)
		weight = "LEAST(1.0, GREATEST(0.0, COALESCE(reputation.evaluation_weight, ?)))"
	}
	votes = votes.Select("r.work_id, r.score, "+weight+" AS evaluation_weight", args...)
	return db.Table("(?) AS votes", votes).Select(`votes.work_id,
AVG(votes.score) AS rating_score, COUNT(*) AS rating_count,
SUM(votes.score * votes.evaluation_weight) / NULLIF(SUM(votes.evaluation_weight), 0) AS weighted_rating_score`).
		Group("votes.work_id")
}

func FinishCatalogRating(raw float64, weighted *float64, count int64) (float64, *float64, bool, int) {
	active := count >= BlogMinimumRatingCount && weighted != nil
	raw = ratingpolicy.RoundAverage(raw)
	if weighted != nil {
		v := ratingpolicy.RoundAverage(*weighted)
		weighted = &v
	}
	return raw, weighted, active, BlogMinimumRatingCount
}
