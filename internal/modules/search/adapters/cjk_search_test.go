package adapters

import (
	"context"
	"testing"
	"time"

	"atoman/internal/migrations"
	"atoman/internal/model"
	"atoman/internal/modules/music"
	"atoman/internal/modules/search"
	"atoman/internal/testdb"

	"github.com/stretchr/testify/require"
)

func TestMultiTermAndFallbackChineseSearch(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db,
		&model.User{},
		&model.FeedSource{}, &model.FeedItem{},
		&model.TimelineEvent{},
		&model.Artist{}, &model.ArtistAlias{}, &model.Album{}, &model.AlbumArtist{}, &model.Song{}, &model.SongArtist{}, &model.MusicSongLyric{},
	)
	require.NoError(t, migrations.RunFeedShortSearchIndexes(db))
	user := model.User{Username: "cjk-search", Email: "cjk-search@example.test", Password: "hash", IsActive: true}
	require.NoError(t, db.Create(&user).Error)

	now := time.Now().UTC()
	source := model.FeedSource{SourceType: "external_rss", Title: "评论", Hash: "cjk-source"}
	require.NoError(t, db.Create(&source).Error)
	feedMatch := model.FeedItem{
		FeedSourceID: source.ID,
		GUID:         "cjk-1",
		Title:        "中国社保制度分析",
		Summary:      "前导文字。" + "这里讨论长期变化。" + "末尾。",
		PublishedAt:  now,
	}
	feedPartial := model.FeedItem{
		FeedSourceID: source.ID,
		GUID:         "cjk-2",
		Title:        "中国经济展望",
		Summary:      "未提及养老金或缴费。",
		PublishedAt:  now,
	}
	require.NoError(t, db.Create(&feedMatch).Error)
	require.NoError(t, db.Create(&feedPartial).Error)

	// Multi-term AND Chinese query on feed:article.
	feedProvider := NewPublicProvider(db, "feed", "RSS", PublicType("article", "文章", "title", "summary", "author"))
	feedRes, err := feedProvider.Search(context.Background(), search.Viewer{}, search.ProviderSearchRequest{
		Scope: search.ScopePublic, Type: "article", Query: "中国 社保", Sort: "relevance", Limit: 10, ExactTotal: true,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, *feedRes.Total)
	require.Equal(t, feedMatch.ID.String(), feedRes.Items[0].ID)

	// Single-rune feed:article queries skip unindexed scans to avoid cross-module timeouts.
	singleRes, err := feedProvider.Search(context.Background(), search.Viewer{}, search.ProviderSearchRequest{
		Scope: search.ScopePublic, Type: "article", Query: "中", Sort: "relevance", Limit: 10, ExactTotal: true,
	})
	require.NoError(t, err)
	require.Zero(t, *singleRes.Total)
	require.Empty(t, singleRes.Items)

	// Unspaced CJK fallback on timeline:event ("孔子和鲁国" -> "孔子生于鲁国昌平乡").
	ev := model.TimelineEvent{UserID: user.UUID, Title: "孔子生于鲁国昌平乡", EventDate: now, IsPublic: true}
	require.NoError(t, db.Create(&ev).Error)
	tlProvider := NewPublicProvider(db, "timeline", "时间线", PublicType("event", "事件", "title", "description", "content", "location"))
	tlRes, err := tlProvider.Search(context.Background(), search.Viewer{}, search.ProviderSearchRequest{
		Scope: search.ScopePublic, Type: "event", Query: "孔子和鲁国", Sort: "relevance", Limit: 10, ExactTotal: true,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, *tlRes.Total)
	require.Equal(t, ev.ID.String(), tlRes.Items[0].ID)

	// Cross-module ranking + music unspaced fallback ("商业玩法" -> "商业与玩法") + artist+song multi-term.
	artist := model.Artist{Name: "周乘宇", DisplayName: "周乘宇", EntryStatus: "open", LifecycleStatus: "active"}
	require.NoError(t, db.Create(&artist).Error)
	album := model.Album{Title: "商业与玩法", EntryStatus: "open", LifecycleStatus: "active", Artists: []model.Artist{artist}}
	require.NoError(t, db.Create(&album).Error)
	song := model.Song{Title: "黄人至上", AlbumID: &album.ID, Status: "open", LifecycleStatus: "active", Artists: []model.Artist{artist}}
	require.NoError(t, db.Create(&song).Error)

	musicProvider := NewMusicProvider(music.NewService(db))
	albumRes, err := musicProvider.Search(context.Background(), search.Viewer{}, search.ProviderSearchRequest{
		Scope: search.ScopePublic, Type: "album", Query: "商业玩法", Sort: "relevance", Limit: 10, ExactTotal: true,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, *albumRes.Total)
	require.Equal(t, "商业与玩法", albumRes.Items[0].Title)

	songRes, err := musicProvider.Search(context.Background(), search.Viewer{}, search.ProviderSearchRequest{
		Scope: search.ScopePublic, Type: "song", Query: "周乘宇 黄人至上", Sort: "relevance", Limit: 10, ExactTotal: true,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, *songRes.Total)
	require.Equal(t, "黄人至上", songRes.Items[0].Title)

	// Verify exact artist ranks ahead of song subtitle match in grouped search.
	reg := search.NewRegistry()
	require.NoError(t, reg.Register(musicProvider))
	svc := search.NewService(reg)
	grouped, err := svc.SearchGrouped(context.Background(), search.Viewer{}, search.SearchRequest{Query: "周乘宇"})
	require.NoError(t, err)
	require.Equal(t, "artist", grouped.Groups[0].Type)
	require.Equal(t, "周乘宇", grouped.Groups[0].Items[0].Title)
}
