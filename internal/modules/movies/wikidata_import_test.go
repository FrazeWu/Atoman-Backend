package movies

import (
	"atoman/internal/model"
	"context"
	"fmt"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWikidataSeedAndTMDBEnrichment(t *testing.T) {
	s, admin, user := newMovieTestService(t)
	ctx := context.Background()
	year := 2020
	seed := WikidataSeed{QID: "Q123456", Kind: "tv", Title: "Seed title", ReleaseYear: &year, Genres: []string{"drama"}, IMDbID: "tt1234567", TMDBID: "55", People: []WikidataPerson{{QID: "Q123457", Name: "Seed actor", Role: "actor", TMDBID: "77"}}}
	_, _, err := s.ImportWikidata(ctx, seed, user)
	require.Error(t, err)
	id, created, err := s.ImportWikidata(ctx, seed, admin)
	require.NoError(t, err)
	require.True(t, created)
	again, created, err := s.ImportWikidata(ctx, seed, admin)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, id, again)
	var count int64
	require.NoError(t, s.db.Model(&model.MovieWork{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/tv/55":
			fmt.Fprint(w, `{"id":55,"name":"External title","overview":"Supplemental synopsis","first_air_date":"2020-05-01","poster_path":"/poster.jpg","seasons":[{"season_number":1}],"credits":{"cast":[{"id":77,"name":"External actor","character":"Character"}]},"external_ids":{"imdb_id":"tt1234567","wikidata_id":"Q123456"}}`)
		case "/tv/55/season/1":
			fmt.Fprint(w, `{"season_number":1,"name":"Season","episodes":[{"episode_number":1,"name":"Episode"}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	client := &TMDBClient{base: server.URL, token: "fixture", http: server.Client()}
	got, err := s.ImportTMDB(ctx, client, "tv", 55, user)
	require.NoError(t, err)
	require.Equal(t, id, got)
	d, err := s.Detail(ctx, id)
	require.NoError(t, err)
	require.Empty(t, d.Description)
	require.Empty(t, d.Seasons)
	require.Len(t, d.Sources, 3)
	for _, source := range d.Sources {
		if source.Provider == "tmdb" {
			require.False(t, source.Imported)
		}
	}
	got, err = s.ImportTMDB(ctx, client, "tv", 55, admin)
	require.NoError(t, err)
	require.Equal(t, id, got)
	d, err = s.Detail(ctx, id)
	require.NoError(t, err)
	require.Equal(t, seed.Title, d.Title)
	require.Equal(t, "Supplemental synopsis", d.Description)
	require.Equal(t, "2020-05-01", d.ReleaseDate)
	require.Len(t, d.Seasons, 1)
	require.Len(t, d.Credits, 1)
	require.Equal(t, "Character", d.Credits[0].Character)
	require.Equal(t, "Seed actor", d.Credits[0].Person.Name)
	require.Len(t, d.Sources, 3)
	for _, source := range d.Sources {
		if source.Provider == "tmdb" {
			require.True(t, source.Imported)
		}
	}
	ss, err := s.GetSeason(ctx, id, d.Seasons[0].ID)
	require.NoError(t, err)
	require.Len(t, ss.Episodes, 1)
	require.NoError(t, s.db.Model(&model.MovieWork{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	history, err := s.History(ctx, id, "work")
	require.NoError(t, err)
	require.Len(t, history, 2)
	require.True(t, history[0].IsCurrent)
	require.False(t, history[1].IsCurrent)
	seed.Title = "Changed externally"
	got, created, err = s.ImportWikidata(ctx, seed, admin)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, id, got)
	d, err = s.Detail(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "Seed title", d.Title)
	rating, err := s.GetRating(ctx, id, "work", uuid.Nil)
	require.NoError(t, err)
	require.Zero(t, rating.RatingCount)
}
func TestWikidataConflictingIDs(t *testing.T) {
	s, admin, _ := newMovieTestService(t)
	ctx := context.Background()
	first := WikidataSeed{QID: "Q123", Kind: "movie", Title: "First", TMDBID: "10", IMDbID: "tt1234567"}
	second := WikidataSeed{QID: "Q124", Kind: "movie", Title: "Second", TMDBID: "11", IMDbID: "tt1234568"}
	_, _, err := s.ImportWikidata(ctx, first, admin)
	require.NoError(t, err)
	_, _, err = s.ImportWikidata(ctx, second, admin)
	require.NoError(t, err)
	first.TMDBID = "11"
	_, _, err = s.ImportWikidata(ctx, first, admin)
	require.Error(t, err)
	var n int64
	require.NoError(t, s.db.Model(&model.MovieWork{}).Count(&n).Error)
	require.EqualValues(t, 2, n)
}

func TestWikidataHumanRevisionPreservesYear(t *testing.T) {
	s, admin, user := newMovieTestService(t)
	ctx := context.Background()
	year := 1999
	seed := WikidataSeed{QID: "Q987", Kind: "movie", Title: "Original", TMDBID: "987", ReleaseYear: &year}
	id, _, err := s.ImportWikidata(ctx, seed, admin)
	require.NoError(t, err)
	h, err := s.History(ctx, id, "work")
	require.NoError(t, err)
	require.Len(t, h, 1)
	base := h[0].ID
	rev, err := s.Propose(ctx, id, user.ID, MetadataInput{Title: "Human title", BaseRevision: &base})
	require.NoError(t, err)
	require.NoError(t, s.ReviewProposal(ctx, rev.ID, admin, true))
	d, err := s.Detail(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "Human title", d.Title)
	require.Equal(t, &year, d.ReleaseYear)
	seed.Title = "External edit"
	_, created, err := s.ImportWikidata(ctx, seed, admin)
	require.NoError(t, err)
	require.False(t, created)
	d, err = s.Detail(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "Human title", d.Title)
}
