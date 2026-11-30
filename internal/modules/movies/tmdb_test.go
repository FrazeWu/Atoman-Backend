package movies

import (
	"atoman/internal/model"
	"context"
	"fmt"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTMDBImportPostgres(t *testing.T) {
	s, admin, user := newMovieTestService(t)
	ctx := context.Background()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("Authorization") != "Bearer fixture" {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/search/tv":
			fmt.Fprint(w, `{"results":[{"id":5,"name":"Fixture show","adult":false},{"id":7,"name":"Excluded","adult":true}]}`)
		case "/tv/5":
			fmt.Fprint(w, `{"id":5,"name":"Fixture show","original_name":"Fixture","first_air_date":"2024-01-01","genres":[{"id":16}],"origin_country":["CN"],"seasons":[{"season_number":1}],"credits":{"cast":[{"id":44,"name":"Actor","character":"Role"}]},"external_ids":{"imdb_id":"tt123"},"alternative_titles":{"results":[{"title":"Alias"}]},"vote_average":9.9}`)
		case "/tv/5/season/1":
			fmt.Fprint(w, `{"season_number":1,"name":"Season 1","episodes":[{"episode_number":1,"name":"Episode 1"}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	c := &TMDBClient{base: server.URL, token: "fixture", http: server.Client()}
	found, err := c.Search(ctx, "tv", "fixture", 1)
	require.NoError(t, err)
	require.Len(t, found, 1)
	id, err := s.ImportTMDB(ctx, c, "tv", 5, user)
	require.NoError(t, err)
	_, err = s.Detail(ctx, id)
	require.Error(t, err)
	pending, err := s.Pending(ctx, admin)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.NoError(t, s.ReviewProposal(ctx, pending[0].ID, admin, true))
	detail, err := s.Detail(ctx, id)
	require.NoError(t, err)
	require.Len(t, detail.Seasons, 1)
	require.Len(t, detail.Credits, 1)
	season, err := s.GetSeason(ctx, id, detail.Seasons[0].ID)
	require.NoError(t, err)
	require.Len(t, season.Episodes, 1)
	n := requests
	again, err := s.ImportTMDB(ctx, c, "tv", 5, admin)
	require.NoError(t, err)
	require.Equal(t, id, again)
	require.Equal(t, n, requests)
	var votes int64
	require.NoError(t, s.db.Model(&model.MovieRating{}).Count(&votes).Error)
	require.Zero(t, votes)
	require.NoError(t, s.db.Model(&model.MovieWork{}).Where("id = ?", id).Update("title", "Human title").Error)
	_, err = s.ImportTMDB(ctx, c, "tv", 5, admin)
	require.NoError(t, err)
	detail, err = s.Detail(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "Human title", detail.Title)
}
