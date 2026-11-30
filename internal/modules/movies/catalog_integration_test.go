package movies

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"atoman/internal/migrations"
	"atoman/internal/model"
	"atoman/internal/testdb"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMoviesCatalogPostgres(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, migrations.RunMoviesCatalogMigration(db))
	require.NoError(t, migrations.RunMoviesCatalogMigration(db))
	year := 2024
	active := model.MovieWork{Genres: []string{"drama"}, Countries: []string{"CN"}, ReleaseYear: &year, Title: "Example series", Kind: model.MovieKindSeries, LifecycleStatus: model.MovieStatusActive}
	draft := model.MovieWork{Title: "Example hidden", Kind: model.MovieKindFilm, LifecycleStatus: model.MovieStatusDraft}
	require.NoError(t, db.Create(&active).Error)
	require.NoError(t, db.Create(&draft).Error)
	require.NoError(t, db.Create(&model.MovieAlias{WorkID: active.ID, Title: "Alternate name"}).Error)
	for _, category := range []string{"series", "animation"} {
		require.NoError(t, db.Create(&model.MovieCategory{WorkID: active.ID, Category: category}).Error)
	}
	first := model.MovieSeason{WorkID: active.ID, Number: 1, LifecycleStatus: model.MovieStatusActive}
	hidden := model.MovieSeason{WorkID: active.ID, Number: 2, LifecycleStatus: model.MovieStatusDraft}
	require.NoError(t, db.Create(&first).Error)
	require.NoError(t, db.Create(&hidden).Error)
	require.NoError(t, db.Create(&model.MovieEpisode{SeasonID: first.ID, Number: 1, LifecycleStatus: model.MovieStatusActive}).Error)
	require.NoError(t, db.Create(&model.MovieEpisode{SeasonID: first.ID, Number: 2, LifecycleStatus: model.MovieStatusDraft}).Error)
	person := model.MoviePerson{Name: "Example actor", LifecycleStatus: model.MovieStatusActive}
	hiddenPerson := model.MoviePerson{Name: "Example secret", LifecycleStatus: model.MovieStatusDraft}
	require.NoError(t, db.Create(&person).Error)
	require.NoError(t, db.Create(&hiddenPerson).Error)
	for _, credit := range []model.MovieCredit{
		{WorkID: active.ID, PersonID: person.ID, Role: "actor"},
		{WorkID: active.ID, PersonID: hiddenPerson.ID, Role: "director"},
		{WorkID: draft.ID, PersonID: person.ID, Role: "actor"},
	} {
		c := credit
		require.NoError(t, db.Create(&c).Error)
	}
	require.NoError(t, db.Create(&model.MovieExternalWorkID{WorkID: active.ID, Provider: "tmdb", Namespace: "tv", ExternalID: "123"}).Error)
	require.NoError(t, db.Create(&model.MovieExternalWorkID{WorkID: draft.ID, Provider: "tmdb", Namespace: "movie", ExternalID: "123"}).Error)
	require.Error(t, db.Create(&model.MovieExternalWorkID{WorkID: draft.ID, Provider: "tmdb", Namespace: "tv", ExternalID: "123"}).Error)

	service := NewService(db)
	ctx := context.Background()
	result, err := service.List(ctx, CatalogFilter{Query: "example"})
	require.NoError(t, err)
	require.EqualValues(t, 1, result.Total)
	require.Equal(t, active.ID, result.Items[0].ID)
	result, err = service.List(ctx, CatalogFilter{Query: "Alternate", Category: "animation"})
	require.NoError(t, err)
	require.EqualValues(t, 1, result.Total)
	result, err = service.List(ctx, CatalogFilter{Query: "Example actor", Genre: "drama", Country: "cn", Year: 2024})
	require.NoError(t, err)
	require.EqualValues(t, 1, result.Total)
	result, err = service.List(ctx, CatalogFilter{Query: "Example secret"})
	require.NoError(t, err)
	require.Zero(t, result.Total)
	result, err = service.List(ctx, CatalogFilter{Query: "%"})
	require.NoError(t, err)
	require.Zero(t, result.Total)
	detail, err := service.Detail(ctx, active.ID)
	require.NoError(t, err)
	require.Len(t, detail.Categories, 2)
	require.Len(t, detail.Seasons, 1)
	require.Len(t, detail.Credits, 1)
	require.Equal(t, person.ID, detail.Credits[0].Person.ID)
	_, err = service.Detail(ctx, draft.ID)
	require.Error(t, err)
	season, err := service.GetSeason(ctx, active.ID, first.ID)
	require.NoError(t, err)
	require.Len(t, season.Episodes, 1)
	_, err = service.GetSeason(ctx, active.ID, hidden.ID)
	require.Error(t, err)
	_, err = service.GetSeason(ctx, draft.ID, first.ID)
	require.Error(t, err)
	profile, err := service.GetPerson(ctx, person.ID)
	require.NoError(t, err)
	require.Len(t, profile.Works, 1)
	_, err = service.GetPerson(ctx, hiddenPerson.ID)
	require.Error(t, err)
	people, err := service.ListPeople(ctx, "Example", 20, 0)
	require.NoError(t, err)
	require.EqualValues(t, 1, people.Total)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterRoutes(r.Group("/api/v1/movies"), service)
	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/api/v1/movies/works?category=animation&year=2024&genre=drama&country=CN", http.StatusOK},
		{"/api/v1/movies/works/" + active.ID.String(), http.StatusOK},
		{"/api/v1/movies/works/" + draft.ID.String(), http.StatusNotFound},
		{"/api/v1/movies/works?limit=abc", http.StatusBadRequest},
		{"/api/v1/movies/works/" + active.ID.String() + "/seasons/" + first.ID.String(), http.StatusOK},
		{"/api/v1/movies/people", http.StatusOK},
		{"/api/v1/movies/people/" + person.ID.String(), http.StatusOK},
		{"/api/v1/movies/people/" + hiddenPerson.ID.String(), http.StatusNotFound},
	} {
		t.Run(tc.path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			r.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, tc.path, nil))
			require.Equal(t, tc.status, recorder.Code, recorder.Body.String())
			require.True(t, json.Valid(recorder.Body.Bytes()))
		})
	}
}
