package moderation

import (
	"context"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/modules/blog"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type blogFixture struct {
	db     *gorm.DB
	source *BlogSource
	svc    *Service
	admin  authctx.CurrentUser
	post   model.ContentEntry
	users  []model.User
}

func newBlogFixture(t *testing.T, postStatus string) blogFixture {
	t.Helper()
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.Channel{}, &model.ContentEntry{}, &model.BlogPostReport{}, &model.AuditLog{})
	users := []model.User{
		{UUID: uuid.New(), Username: "admin", Email: "admin@example.com", Password: "x", Role: authctx.RoleAdmin, IsActive: true},
		{UUID: uuid.New(), Username: "r1", Email: "r1@example.com", Password: "x", Role: authctx.RoleUser, IsActive: true},
		{UUID: uuid.New(), Username: "r2", Email: "r2@example.com", Password: "x", Role: authctx.RoleUser, IsActive: true},
	}
	require.NoError(t, db.Create(&users).Error)
	channel := model.Channel{Name: "ch", Slug: "ch-" + uuid.NewString()[:8], UserID: &users[0].UUID}
	require.NoError(t, db.Create(&channel).Error)
	post := model.ContentEntry{AuthorID: &users[0].UUID, ChannelID: channel.ID, Kind: "blog", Title: "Reported post", Summary: "summary text", Status: postStatus, Visibility: "public"}
	require.NoError(t, db.Create(&post).Error)
	source := NewBlogSource(db, blog.NewService(db))
	return blogFixture{
		db: db, source: source, svc: NewService(db, source), post: post, users: users,
		admin: authctx.CurrentUser{ID: users[0].UUID, Username: "admin", Role: authctx.RoleAdmin},
	}
}

func (f blogFixture) report(t *testing.T, reporter model.User, reason string, at time.Time) model.BlogPostReport {
	t.Helper()
	r := model.BlogPostReport{ContentID: f.post.ID, ReporterID: reporter.UUID, Reason: reason, Status: "pending"}
	require.NoError(t, f.db.Create(&r).Error)
	require.NoError(t, f.db.Model(&r).UpdateColumn("created_at", at).Error)
	return r
}

func (f blogFixture) postStatus(t *testing.T) string {
	t.Helper()
	var p model.ContentEntry
	require.NoError(t, f.db.First(&p, "id = ?", f.post.ID).Error)
	return p.Status
}

func TestBlogSourceMergesReportsPerPost(t *testing.T) {
	f := newBlogFixture(t, "published")
	base := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	f.report(t, f.users[1], "spam", base)
	last := f.report(t, f.users[2], "spam", base.Add(time.Hour))

	items, err := f.source.ListPending(context.Background(), Filter{Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, last.ID, items[0].ReportID)
	require.Equal(t, "Reported post", items[0].TargetTitle)
	require.Equal(t, "summary text", items[0].TargetExcerpt)
	require.Equal(t, 2, items[0].ReporterCount)
	n, err := f.source.CountPending(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

func TestBlogResolveRemoveArchivesAndClosesAllReports(t *testing.T) {
	f := newBlogFixture(t, "published")
	f.report(t, f.users[1], "spam", time.Now().Add(-time.Hour))
	last := f.report(t, f.users[2], "spam", time.Now())

	require.NoError(t, f.svc.Resolve(context.Background(), f.admin, KindBlogPost, last.ID, ResolveInput{Action: ActionRemove, Reason: "违规"}))
	require.Equal(t, "archived", f.postStatus(t))
	var pending int64
	require.NoError(t, f.db.Model(&model.BlogPostReport{}).Where("status = ?", "pending").Count(&pending).Error)
	require.Zero(t, pending)
	var upheld int64
	require.NoError(t, f.db.Model(&model.BlogPostReport{}).Where("status = ?", "upheld").Count(&upheld).Error)
	require.EqualValues(t, 2, upheld)
}

func TestBlogResolveRejectRepublishesAPostHiddenByReports(t *testing.T) {
	f := newBlogFixture(t, "moderated_hidden")
	report := f.report(t, f.users[1], "spam", time.Now())

	require.NoError(t, f.svc.Resolve(context.Background(), f.admin, KindBlogPost, report.ID, ResolveInput{Action: ActionReject}))
	require.Equal(t, "published", f.postStatus(t))
	var stored model.BlogPostReport
	require.NoError(t, f.db.First(&stored, "id = ?", report.ID).Error)
	require.Equal(t, "rejected", stored.Status)
}

func TestBlogResolveRejectDoesNotRepublishAnArchivedPost(t *testing.T) {
	f := newBlogFixture(t, "archived")
	report := f.report(t, f.users[1], "spam", time.Now())
	require.NoError(t, f.svc.Resolve(context.Background(), f.admin, KindBlogPost, report.ID, ResolveInput{Action: ActionReject}))
	require.Equal(t, "archived", f.postStatus(t))
}

func TestBlogResolveRequiresAdmin(t *testing.T) {
	f := newBlogFixture(t, "published")
	report := f.report(t, f.users[1], "spam", time.Now())
	user := authctx.CurrentUser{ID: f.users[1].UUID, Role: authctx.RoleUser}
	require.Error(t, f.svc.Resolve(context.Background(), user, KindBlogPost, report.ID, ResolveInput{Action: ActionReject}))
	require.Equal(t, "published", f.postStatus(t))
}
