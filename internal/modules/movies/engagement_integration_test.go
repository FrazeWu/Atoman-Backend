package movies

import (
	"atoman/internal/migrations"
	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"
	"context"
	"fmt"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"testing"
	"time"
)

func newMovieTestService(t *testing.T) (*Service, authctx.CurrentUser, authctx.CurrentUser) {
	t.Helper()
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.ReputationRun{}, &model.UserReputationSnapshot{}, &model.Revision{}, &model.ContentEntry{}, &model.ContentBlogExtension{}))
	require.NoError(t, migrations.RunMoviesCatalogMigration(db))
	return NewService(db), movieTestUser(t, db, "admin"), movieTestUser(t, db, "user")
}
func movieTestUser(t *testing.T, db *gorm.DB, role string) authctx.CurrentUser {
	t.Helper()
	name := uuid.NewString()
	u := model.User{Username: name, Email: name + "@example.test", Password: "fixture", Role: role, IsActive: true}
	require.NoError(t, db.Create(&u).Error)
	return authctx.CurrentUser{ID: u.UUID, Username: name, Role: role}
}

func TestMovieEngagementPostgres(t *testing.T) {
	s, admin, user := newMovieTestService(t)
	ctx := context.Background()
	w := model.MovieWork{Kind: "tv", Title: "Fixture", LifecycleStatus: model.MovieStatusActive}
	require.NoError(t, s.db.Create(&w).Error)
	season := model.MovieSeason{WorkID: w.ID, Number: 1, LifecycleStatus: model.MovieStatusActive}
	require.NoError(t, s.db.Create(&season).Error)
	ep := model.MovieEpisode{SeasonID: season.ID, Number: 1, LifecycleStatus: model.MovieStatusActive}
	require.NoError(t, s.db.Create(&ep).Error)
	now := time.Now().UTC()
	run := model.ReputationRun{Status: model.ReputationRunPublished, StartedAt: now, PublishedAt: &now}
	require.NoError(t, s.db.Create(&run).Error)
	require.NoError(t, s.db.Create(&model.UserReputationSnapshot{RunID: run.ID, UserID: user.ID, Quality: 100, EvaluationWeight: 1}).Error)
	ten, two := 10, 2
	r, err := s.SetRating(ctx, w.ID, "work", user.ID, &ten)
	require.NoError(t, err)
	require.False(t, r.RatingActive)
	for i := 0; i < 5; i++ {
		v := movieTestUser(t, s.db, "user")
		r, err = s.SetRating(ctx, w.ID, "work", v.ID, &two)
		require.NoError(t, err)
	}
	require.True(t, r.RatingActive)
	require.EqualValues(t, 6, r.RatingCount)
	require.InDelta(t, 6, *r.WeightedRatingScore, .001)
	rank, err := s.Ranking(ctx, "tv", 0, 20, 0)
	require.NoError(t, err)
	require.Len(t, rank.Items, 1)
	require.Equal(t, w.ID, rank.Items[0].WorkID)
	_, err = s.SetRating(ctx, ep.ID, "season", user.ID, &ten)
	require.Error(t, err)
	r, err = s.SetRating(ctx, season.ID, "season", user.ID, &two)
	require.NoError(t, err)
	require.EqualValues(t, 1, r.RatingCount)
	r, err = s.SetRating(ctx, season.ID, "season", user.ID, nil)
	require.NoError(t, err)
	require.Zero(t, r.RatingCount)
	r, err = s.SetRating(ctx, season.ID, "season", user.ID, &ten)
	require.NoError(t, err)
	require.EqualValues(t, 1, r.RatingCount)
	r, err = s.GetRating(ctx, season.ID, "season", uuid.Nil)
	require.NoError(t, err)
	require.Nil(t, r.ViewerRating)
	watch, err := s.SaveWatch(ctx, w.ID, user.ID, WatchInput{Status: "watching", Tags: []string{"fixture"}})
	require.NoError(t, err)
	updated, err := s.SaveWatch(ctx, w.ID, user.ID, WatchInput{Status: "watched", WatchedOn: "2026-11-29", Public: true})
	require.NoError(t, err)
	require.Equal(t, watch.ID, updated.ID)
	stats, err := s.Statistics(ctx, user.ID, 2026)
	require.NoError(t, err)
	require.EqualValues(t, 1, stats.YearWatched)
	popular, err := s.Popular(ctx, "tv", 20, 0)
	require.NoError(t, err)
	require.Len(t, popular, 1)
	require.Equal(t, w.ID, popular[0].ID)
	rows, err := s.Watches(ctx, user.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NoError(t, s.DeleteWatch(ctx, w.ID, user.ID))
	rows, err = s.Watches(ctx, user.ID)
	require.NoError(t, err)
	require.Empty(t, rows)
	_, err = s.SaveWatch(ctx, w.ID, user.ID, WatchInput{Status: "want"})
	require.NoError(t, err)
	review, err := s.SaveReview(ctx, w.ID, user.ID, "work", ReviewInput{Body: "private", Public: false})
	require.NoError(t, err)
	reviews, err := s.Reviews(ctx, w.ID, admin.ID, "work")
	require.NoError(t, err)
	require.Empty(t, reviews)
	reviews, err = s.Reviews(ctx, w.ID, user.ID, "work")
	require.NoError(t, err)
	require.Len(t, reviews, 1)
	edited, err := s.SaveReview(ctx, w.ID, user.ID, "work", ReviewInput{Body: "public", Public: true, Spoiler: true})
	require.NoError(t, err)
	require.Equal(t, review.ID, edited.ID)
	reviews, err = s.Reviews(ctx, w.ID, uuid.Nil, "work")
	require.NoError(t, err)
	require.Len(t, reviews, 1)
	require.True(t, reviews[0].Spoiler)
	require.NoError(t, s.ReportReview(ctx, review.ID, admin.ID, "fixture"))
	reports, err := s.Reports(ctx, admin)
	require.NoError(t, err)
	require.Len(t, reports, 1)
	require.NoError(t, s.ResolveReport(ctx, reports[0].ID, admin, true))
	reviews, err = s.Reviews(ctx, w.ID, uuid.Nil, "work")
	require.NoError(t, err)
	require.Empty(t, reviews)
	list, err := s.SaveList(ctx, uuid.Nil, user.ID, ListInput{Title: "fixture", WorkIDs: []uuid.UUID{w.ID, w.ID}})
	require.NoError(t, err)
	require.Len(t, list.WorkIDs, 1)
	_, err = s.GetList(ctx, list.ID, admin.ID)
	require.Error(t, err)
	_, err = s.SaveList(ctx, list.ID, admin.ID, ListInput{Title: "forbidden"})
	require.Error(t, err)
	list, err = s.SaveList(ctx, list.ID, user.ID, ListInput{Title: "public", Public: true, WorkIDs: []uuid.UUID{w.ID}})
	require.NoError(t, err)
	require.NoError(t, s.BookmarkList(ctx, list.ID, admin.ID, false))
	urls, err := s.Sitemap(ctx)
	require.NoError(t, err)
	require.Len(t, urls, 2)
	saved, err := s.BookmarkedLists(ctx, admin.ID)
	require.NoError(t, err)
	require.Len(t, saved, 1)
	_, err = s.SaveList(ctx, list.ID, user.ID, ListInput{Title: "private", WorkIDs: []uuid.UUID{w.ID}})
	require.NoError(t, err)
	saved, err = s.BookmarkedLists(ctx, admin.ID)
	require.NoError(t, err)
	require.Empty(t, saved)
}
func TestMovieCommunityPostgres(t *testing.T) {
	s, admin, user := newMovieTestService(t)
	ctx := context.Background()
	id, err := s.SubmitWork(ctx, user.ID, "movie", MetadataInput{Title: "Submitted", Source: "https://example.test/source"})
	require.NoError(t, err)
	_, err = s.Detail(ctx, id)
	require.Error(t, err)
	pending, err := s.Pending(ctx, admin)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.Error(t, s.ReviewProposal(ctx, pending[0].ID, user, true))
	require.NoError(t, s.ReviewProposal(ctx, pending[0].ID, admin, true))
	_, err = s.Detail(ctx, id)
	require.NoError(t, err)
	history, err := s.History(ctx, id, "work")
	require.NoError(t, err)
	require.Len(t, history, 1)
	base := history[0].ID
	a, err := s.Propose(ctx, id, user.ID, MetadataInput{Title: "Edited", BaseRevision: &base})
	require.NoError(t, err)
	b, err := s.Propose(ctx, id, user.ID, MetadataInput{Title: "Stale", BaseRevision: &base})
	require.NoError(t, err)
	require.NoError(t, s.ReviewProposal(ctx, a.ID, admin, true))
	require.Error(t, s.ReviewProposal(ctx, b.ID, admin, true))
	detail, err := s.Detail(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "Edited", detail.Title)
	_ = fmt.Sprint(detail.ID)
}

func TestMovieDirectCatalogEdit(t *testing.T) {
	s, admin, user := newMovieTestService(t)
	ctx := context.Background()
	_, err := s.CreateWork(ctx, user, "movie", MetadataInput{Title: "Rejected"})
	require.Error(t, err)
	fake := user
	fake.Role = authctx.RoleOwner
	_, err = s.CreateWork(ctx, fake, "movie", MetadataInput{Title: "Rejected fake role"})
	require.Error(t, err)
	id, err := s.CreateWork(ctx, admin, "movie", MetadataInput{Title: "Direct create", ReleaseDate: "2020-01-01"})
	require.NoError(t, err)
	d, err := s.Detail(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "Direct create", d.Title)
	require.Len(t, d.Categories, 1)
	h, err := s.History(ctx, id, "work")
	require.NoError(t, err)
	require.Len(t, h, 1)
	base := h[0].ID
	_, err = s.EditWork(ctx, id, user, MetadataInput{Title: "Unauthorized", BaseRevision: &base})
	require.Error(t, err)
	v, err := s.EditWork(ctx, id, admin, MetadataInput{Title: "Saved", ReleaseDate: "2020-01-01", BaseRevision: &base})
	require.NoError(t, err)
	require.True(t, v.IsCurrent)
	_, err = s.EditWork(ctx, id, admin, MetadataInput{Title: "Stale", BaseRevision: &base})
	require.Error(t, err)
	d, err = s.Detail(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "Saved", d.Title)
	pending, err := s.Pending(ctx, admin)
	require.NoError(t, err)
	require.Empty(t, pending)
	h, err = s.History(ctx, id, "work")
	require.NoError(t, err)
	require.Len(t, h, 2)
}

func TestMovieEditableTags(t *testing.T) {
	s, admin, user := newMovieTestService(t)
	ctx := context.Background()
	w := model.MovieWork{Kind: "movie", Title: "Tag fixture", Genres: []string{"drama"}, LifecycleStatus: model.MovieStatusActive}
	require.NoError(t, s.db.Create(&w).Error)
	tags := []string{"drama", " 人生 ", "人生", "THRILLER"}
	in := MetadataInput{Title: w.Title, Genres: &tags}
	_, err := s.EditWork(ctx, w.ID, user, in)
	require.Error(t, err)
	v, err := s.EditWork(ctx, w.ID, admin, in)
	require.NoError(t, err)
	d, err := s.Detail(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, []string{"drama", "人生", "thriller"}, d.Genres)
	page, err := s.List(ctx, CatalogFilter{Genre: "人生"})
	require.NoError(t, err)
	require.EqualValues(t, 1, page.Total)
	rows, err := s.ListTags(ctx, "人生")
	require.NoError(t, err)
	require.Equal(t, []MovieTag{{Name: "人生", Count: 1}}, rows)
	tags = []string{"悬疑"}
	in.BaseRevision = &v.ID
	v, err = s.EditWork(ctx, w.ID, admin, in)
	require.NoError(t, err)
	page, err = s.List(ctx, CatalogFilter{Genre: "人生"})
	require.NoError(t, err)
	require.Zero(t, page.Total)
	tags = []string{}
	in.BaseRevision = &v.ID
	_, err = s.EditWork(ctx, w.ID, admin, in)
	require.NoError(t, err)
	d, err = s.Detail(ctx, w.ID)
	require.NoError(t, err)
	require.Empty(t, d.Genres)
	page, err = s.List(ctx, CatalogFilter{HasPoster: true})
	require.NoError(t, err)
	require.Zero(t, page.Total)
}
