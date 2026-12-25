package moderation

import (
	"context"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/modules/comment"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type commentFixture struct {
	db      *gorm.DB
	source  *CommentSource
	svc     *Service
	admin   authctx.CurrentUser
	comment model.CommentEntry
	users   []model.User
}

func newCommentFixture(t *testing.T) commentFixture {
	t.Helper()
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.MediaAsset{}, &model.ForumCategory{}, &model.ForumTopic{},
		&model.DiscussionTarget{}, &model.CommentEntry{}, &model.CommentMention{}, &model.CommentAttachment{},
		&model.CommentLike{}, &model.CommentReport{}, &model.CommentTimeAnchor{}, &model.CommentPublishRecord{},
		&model.ContentReference{}, &model.Notification{}, &model.AuditLog{}, &model.TimelineRevisionProposal{},
		&model.ReputationRun{}, &model.UserReputationSnapshot{}, &model.MusicContributionEvidence{})
	users := []model.User{
		{UUID: uuid.New(), Username: "admin", Email: "admin@example.com", Password: "x", Role: authctx.RoleAdmin, IsActive: true},
		{UUID: uuid.New(), Username: "r1", Email: "r1@example.com", Password: "x", Role: authctx.RoleUser, IsActive: true},
		{UUID: uuid.New(), Username: "r2", Email: "r2@example.com", Password: "x", Role: authctx.RoleUser, IsActive: true},
	}
	require.NoError(t, db.Create(&users).Error)
	category := model.ForumCategory{Name: "General", Color: "#111111"}
	require.NoError(t, db.Create(&category).Error)
	topic := model.ForumTopic{UserID: users[0].UUID, CategoryID: category.ID, Title: "Topic", Content: "Body"}
	require.NoError(t, db.Create(&topic).Error)
	target := model.DiscussionTarget{Kind: comment.TargetKindForumTopic, ResourceID: topic.ID, ResourceKey: topic.ID.String(), OwnerID: &users[0].UUID, CommentCount: 1, RootCount: 1, NextFloor: 2}
	require.NoError(t, db.Create(&target).Error)
	floor := 1
	entry := model.CommentEntry{TargetID: target.ID, AuthorID: users[1].UUID, FloorNumber: &floor, Content: "a reported comment", ContentHash: "h", Status: comment.CommentStatusActive}
	require.NoError(t, db.Create(&entry).Error)

	service := comment.NewService(db, comment.NewTargetRegistry(db))
	source := NewCommentSource(db, service)
	return commentFixture{
		db: db, source: source, svc: NewService(db, source), comment: entry, users: users,
		admin: authctx.CurrentUser{ID: users[0].UUID, Username: "admin", Role: authctx.RoleAdmin},
	}
}

func (f commentFixture) report(t *testing.T, reporter model.User, reason string, at time.Time) model.CommentReport {
	t.Helper()
	r := model.CommentReport{CommentID: f.comment.ID, ReporterID: reporter.UUID, Reason: reason, Status: comment.ReportStatusPending}
	require.NoError(t, f.db.Create(&r).Error)
	require.NoError(t, f.db.Model(&r).UpdateColumn("created_at", at).Error)
	return r
}

func TestCommentSourceMergesReportsPerComment(t *testing.T) {
	f := newCommentFixture(t)
	base := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	f.report(t, f.users[1], "spam", base)
	last := f.report(t, f.users[2], "spam", base.Add(time.Hour))

	items, err := f.source.ListPending(context.Background(), Filter{Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, last.ID, items[0].ReportID)
	require.Equal(t, f.comment.ID, items[0].TargetID)
	require.Equal(t, "comment", items[0].TargetType)
	require.Equal(t, "a reported comment", items[0].TargetExcerpt)
	require.Equal(t, 2, items[0].ReporterCount)
	require.Equal(t, "spam", items[0].TopReason)
	n, err := f.source.CountPending(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

func TestCommentResolveHideUpholdsEveryReportAndHidesTheComment(t *testing.T) {
	f := newCommentFixture(t)
	base := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	first := f.report(t, f.users[1], "spam", base)
	last := f.report(t, f.users[2], "spam", base.Add(time.Minute))

	require.NoError(t, f.svc.Resolve(context.Background(), f.admin, KindComment, last.ID, ResolveInput{Action: ActionHide, Reason: "垃圾内容"}))

	var entry model.CommentEntry
	require.NoError(t, f.db.First(&entry, "id = ?", f.comment.ID).Error)
	require.Equal(t, comment.CommentStatusModeratorHidden, entry.Status)
	var reports []model.CommentReport
	require.NoError(t, f.db.Find(&reports).Error)
	require.Len(t, reports, 2)
	for _, r := range reports {
		require.Equal(t, comment.ReportStatusUpheld, r.Status, "report %s", r.ID)
		require.NotNil(t, r.ReviewerID)
	}
	_ = first
	var log model.AuditLog
	require.NoError(t, f.db.First(&log, "action = ?", "moderation.comment.hide").Error)
}

func TestCommentResolveRejectKeepsTheCommentAndRejectsReports(t *testing.T) {
	f := newCommentFixture(t)
	report := f.report(t, f.users[1], "spam", time.Now())
	require.NoError(t, f.svc.Resolve(context.Background(), f.admin, KindComment, report.ID, ResolveInput{Action: ActionReject}))

	var entry model.CommentEntry
	require.NoError(t, f.db.First(&entry, "id = ?", f.comment.ID).Error)
	require.Equal(t, comment.CommentStatusActive, entry.Status)
	var stored model.CommentReport
	require.NoError(t, f.db.First(&stored, "id = ?", report.ID).Error)
	require.Equal(t, comment.ReportStatusRejected, stored.Status)
	require.Error(t, f.svc.Resolve(context.Background(), f.admin, KindComment, report.ID, ResolveInput{Action: ActionReject}), "an already resolved report cannot be resolved again")
}
