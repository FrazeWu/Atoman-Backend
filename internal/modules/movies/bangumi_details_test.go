package movies

import (
	"atoman/internal/migrations"
	"atoman/internal/model"
	"atoman/internal/testdb"
	"context"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestBangumiSourceDetailIsolation(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, migrations.RunMoviesCatalogMigration(db))
	require.NoError(t, migrations.RunMoviesCatalogMigration(db))
	w := model.MovieWork{Kind: "tv", Title: "Test work", LifecycleStatus: model.MovieStatusActive}
	other := model.MovieWork{Kind: "tv", Title: "Other work", LifecycleStatus: model.MovieStatusActive}
	require.NoError(t, db.Create(&w).Error)
	require.NoError(t, db.Create(&other).Error)
	season := model.MovieSeason{WorkID: w.ID, Number: 1, LifecycleStatus: model.MovieStatusActive}
	require.NoError(t, db.Create(&season).Error)
	ep := model.MovieEpisode{SeasonID: season.ID, Number: 1, LifecycleStatus: model.MovieStatusActive}
	require.NoError(t, db.Create(&ep).Error)
	for _, m := range []model.MovieBangumiMatch{
		{BangumiID: 10, WorkID: w.ID, QID: "Q10", Kind: "tv", MatchStatus: "work_match", MatchReason: "test", SourceTitle: "Test localized", ChineseTitle: "作品", SourceURL: "https://bgm.tv/subject/10", SourceLicense: "test", ArchiveVersion: "test"},
		{BangumiID: 11, WorkID: w.ID, QID: "Q10", Kind: "tv", MatchStatus: "review", MatchReason: "test", SourceTitle: "Hidden candidate", SourceURL: "https://bgm.tv/subject/11", SourceLicense: "test", ArchiveVersion: "test"},
	} {
		m := m
		require.NoError(t, db.Create(&m).Error)
	}
	require.NoError(t, db.Exec("INSERT INTO movie_bangumi_seasons(subject_id,season_id,episode_count) VALUES(10,?,1)", season.ID).Error)
	require.NoError(t, db.Exec("INSERT INTO movie_bangumi_episodes(bangumi_id,subject_id,sort,episode_type,title,episode_id) VALUES(101,10,1,0,'集名',?)", ep.ID).Error)
	require.NoError(t, db.Exec("INSERT INTO movie_bangumi_people(bangumi_id,name,person_kind) VALUES(200,'Source actor',1)").Error)
	require.NoError(t, db.Exec("INSERT INTO movie_bangumi_credits(subject_id,person_id,position,character_id,role) VALUES(10,200,4016,0,'主演')").Error)
	s := NewService(db)
	ctx := context.Background()
	d, e := s.Detail(ctx, w.ID)
	require.NoError(t, e)
	require.Len(t, d.BangumiSubjects, 1)
	require.Equal(t, "作品", d.BangumiSubjects[0].Title)
	v, e := s.BangumiDetails(ctx, w.ID, 10, 0, 0, 20)
	require.NoError(t, e)
	require.Len(t, v.Episodes, 1)
	require.Len(t, v.Credits, 1)
	require.Equal(t, "https://bgm.tv/person/200", v.Credits[0].SourceURL)
	_, e = s.BangumiDetails(ctx, w.ID, 11, 0, 0, 20)
	require.Error(t, e)
	_, e = s.BangumiDetails(ctx, other.ID, 10, 0, 0, 20)
	require.Error(t, e)
	v, e = s.BangumiDetails(ctx, w.ID, 10, 1, 1, 20)
	require.NoError(t, e)
	require.Empty(t, v.Episodes)
	require.Empty(t, v.Credits)
	require.EqualValues(t, 1, v.EpisodeTotal)
	sd, e := s.GetSeason(ctx, w.ID, season.ID)
	require.NoError(t, e)
	require.NotNil(t, sd.BangumiSource)
	require.Len(t, sd.BangumiEpisodes, 1)
	require.Equal(t, "集名", sd.BangumiEpisodes[0].Title)
	require.Empty(t, sd.Episodes[0].Title)
}
