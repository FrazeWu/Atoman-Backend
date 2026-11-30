package migrations

import (
	"atoman/internal/model"
	"gorm.io/gorm"
)

// RunMoviesCatalogMigration is additive and safe to run repeatedly.
func RunMoviesCatalogMigration(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.AutoMigrate(
			&model.MovieWork{}, &model.MovieCategory{}, &model.MovieAlias{},
			&model.MovieSeason{}, &model.MovieEpisode{}, &model.MoviePerson{},
			&model.MovieCredit{}, &model.MovieExternalWorkID{},
			&model.MovieRating{}, &model.MovieWatch{}, &model.MovieReview{}, &model.MovieList{}, &model.MovieListBookmark{}, &model.MovieReviewReport{}, &model.MovieContentReview{}, &model.MoviePersonExternalID{}, &model.MovieBangumiMatch{}, &model.MovieZhWikiTitle{},
		); err != nil {
			return err
		}
		return migrateMoviesBangumiDetails(tx)
	})
}
