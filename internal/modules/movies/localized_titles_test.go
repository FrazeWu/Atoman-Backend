package movies

import (
	"atoman/internal/migrations"
	"atoman/internal/model"
	"atoman/internal/testdb"
	"context"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestLocalizedTitlesSearchAndProvenance(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, migrations.RunMoviesCatalogMigration(db))
	w := model.MovieWork{Kind: "movie", Title: "Canonical title", LifecycleStatus: model.MovieStatusActive}
	hidden := model.MovieWork{Kind: "movie", Title: "Hidden title", LifecycleStatus: model.MovieStatusDraft}
	require.NoError(t, db.Create(&w).Error)
	require.NoError(t, db.Create(&hidden).Error)
	require.NoError(t, db.Create(&model.MovieZhWikiTitle{WorkID: w.ID, QID: "Q123", PageID: 321, ArticleTitle: "中文名称 (电影)", DisplayTitle: "中文名称", SourceURL: "https://example.invalid", SourceLicense: "test", SnapshotDate: "20261101"}).Error)
	require.NoError(t, db.Create(&model.MovieZhWikiTitle{WorkID: hidden.ID, QID: "Q456", PageID: 654, ArticleTitle: "中文名称", DisplayTitle: "中文名称", SourceURL: "https://example.invalid", SourceLicense: "test", SnapshotDate: "20261101"}).Error)
	require.NoError(t, db.Create(&model.MovieBangumiMatch{BangumiID: 123, WorkID: w.ID, QID: "Q123", Kind: "movie", MatchStatus: "work_match", MatchReason: "fixture", SourceTitle: "简体名称", ChineseTitle: "简体名称", SourceURL: "https://bgm.tv/subject/123", SourceLicense: "test", ArchiveVersion: "fixture"}).Error)
	require.NoError(t, db.Create(&model.MovieBangumiMatch{BangumiID: 124, WorkID: w.ID, QID: "Q123", Kind: "movie", MatchStatus: "review", MatchReason: "fixture", SourceTitle: "不公开的候选", ChineseTitle: "不公开的候选", SourceURL: "https://bgm.tv/subject/124", SourceLicense: "test", ArchiveVersion: "fixture"}).Error)
	s := NewService(db)
	for _, q := range []string{"中文名称", "简体名称"} {
		p, e := s.List(context.Background(), CatalogFilter{Query: q})
		require.NoError(t, e)
		require.Len(t, p.Items, 1)
		require.Equal(t, w.ID, p.Items[0].ID)
		require.Equal(t, "Canonical title", p.Items[0].Title)
		require.NotNil(t, p.Items[0].LocalizedTitle)
		require.Equal(t, "简体名称", p.Items[0].LocalizedTitle.Title)
		require.Equal(t, "https://bgm.tv/subject/123", p.Items[0].LocalizedTitle.SourceURL)
	}
	p, e := s.List(context.Background(), CatalogFilter{Query: "不公开的候选"})
	require.NoError(t, e)
	require.Empty(t, p.Items)
	d, e := s.Detail(context.Background(), w.ID)
	require.NoError(t, e)
	require.Equal(t, "Canonical title", d.Title)
	require.NotNil(t, d.LocalizedTitle)
}
