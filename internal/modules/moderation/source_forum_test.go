package moderation

import (
	"context"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/modules/forum_moderation"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type forumFixture struct {
	db     *gorm.DB
	source *ForumSource
	svc    *Service
	admin  authctx.CurrentUser
	topic  model.ForumTopic
}

func newForumFixture(t *testing.T) forumFixture {
	t.Helper()
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.ForumCategory{}, &model.ForumTopic{}, &model.ForumReport{},
		&model.ForumModeratorAssignment{}, &model.ForumUserModerationAction{}, &model.Notification{}, &model.AuditLog{})
	users := []model.User{
		{UUID: uuid.New(), Username: "admin", Email: "admin@example.com", Password: "x", Role: authctx.RoleAdmin, IsActive: true},
		{UUID: uuid.New(), Username: "r1", Email: "r1@example.com", Password: "x", Role: authctx.RoleUser, IsActive: true},
		{UUID: uuid.New(), Username: "r2", Email: "r2@example.com", Password: "x", Role: authctx.RoleUser, IsActive: true},
	}
	require.NoError(t, db.Create(&users).Error)
	category := model.ForumCategory{Name: "General", Description: "g"}
	require.NoError(t, db.Create(&category).Error)
	topic := model.ForumTopic{UserID: users[0].UUID, CategoryID: category.ID, Title: "Reported topic", Content: "body text"}
	require.NoError(t, db.Create(&topic).Error)
	source := NewForumSource(db, forum_moderation.NewService(db))
	return forumFixture{
		db: db, source: source, svc: NewService(db, source), topic: topic,
		admin: authctx.CurrentUser{ID: users[0].UUID, Username: "admin", Role: authctx.RoleAdmin},
	}
}

func (f forumFixture) report(t *testing.T, reporter string, reason string, at time.Time) model.ForumReport {
	t.Helper()
	var user model.User
	require.NoError(t, f.db.First(&user, "username = ?", reporter).Error)
	r := model.ForumReport{UserID: user.UUID, TargetType: "topic", TargetID: f.topic.ID, Reason: reason, Status: "open"}
	require.NoError(t, f.db.Create(&r).Error)
	require.NoError(t, f.db.Model(&r).UpdateColumn("created_at", at).Error)
	return r
}

func TestForumSourceMergesReportsOnTheSameTopic(t *testing.T) {
	f := newForumFixture(t)
	base := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	first := f.report(t, "r1", "spam", base)
	last := f.report(t, "r2", "spam", base.Add(time.Hour))

	items, err := f.source.ListPending(context.Background(), Filter{Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 1)
	item := items[0]
	require.Equal(t, last.ID, item.ReportID, "the newest report is the handle")
	require.NotEqual(t, first.ID, item.ReportID)
	require.Equal(t, f.topic.ID, item.TargetID)
	require.Equal(t, "Reported topic", item.TargetTitle)
	require.Equal(t, "body text", item.TargetExcerpt)
	require.Equal(t, 2, item.ReporterCount)
	require.Equal(t, "spam", item.TopReason)
	require.True(t, item.FirstReportedAt.Equal(base))
	require.True(t, item.LastReportedAt.Equal(base.Add(time.Hour)))
	require.InDelta(t, 0.4, item.Priority, 1e-9, "no snapshots: 0.2 per reporter")

	n, err := f.source.CountPending(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

func TestForumResolveHidesTopicClosesAllReportsAndAudits(t *testing.T) {
	f := newForumFixture(t)
	base := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	f.report(t, "r1", "spam", base)
	last := f.report(t, "r2", "other", base.Add(time.Minute))

	require.NoError(t, f.svc.Resolve(context.Background(), f.admin, KindForum, last.ID, ResolveInput{Action: ActionHide, Reason: "垃圾内容"}))

	var topic model.ForumTopic
	require.NoError(t, f.db.Unscoped().First(&topic, "id = ?", f.topic.ID).Error)
	require.True(t, topic.DeletedAt.Valid, "hiding a topic soft-deletes it")
	var open int64
	require.NoError(t, f.db.Model(&model.ForumReport{}).Where("status = ?", "open").Count(&open).Error)
	require.Zero(t, open, "reports from both reporters are closed")
	items, err := f.source.ListPending(context.Background(), Filter{Limit: 50})
	require.NoError(t, err)
	require.Empty(t, items)

	var log model.AuditLog
	require.NoError(t, f.db.First(&log, "action = ?", "moderation.forum.hide").Error)
	require.Equal(t, "垃圾内容", log.Reason)
}

func TestForumResolveRejectLeavesTopicVisibleAndRemoveIsUnsupported(t *testing.T) {
	f := newForumFixture(t)
	report := f.report(t, "r1", "spam", time.Now())

	require.Error(t, f.svc.Resolve(context.Background(), f.admin, KindForum, report.ID, ResolveInput{Action: ActionRemove}))
	var stillOpen int64
	require.NoError(t, f.db.Model(&model.ForumReport{}).Where("status = ?", "open").Count(&stillOpen).Error)
	require.EqualValues(t, 1, stillOpen, "an unsupported action changes nothing")

	require.NoError(t, f.svc.Resolve(context.Background(), f.admin, KindForum, report.ID, ResolveInput{Action: ActionReject}))
	var topic model.ForumTopic
	require.NoError(t, f.db.Unscoped().First(&topic, "id = ?", f.topic.ID).Error)
	require.False(t, topic.DeletedAt.Valid)
	require.Error(t, f.svc.Resolve(context.Background(), f.admin, KindForum, uuid.New(), ResolveInput{Action: ActionReject}), "unknown report")
}

func TestForumPriorityWeighsReportersByReputation(t *testing.T) {
	f := newForumFixture(t)
	require.NoError(t, f.db.AutoMigrate(&model.ReputationRun{}, &model.UserReputationSnapshot{}))
	base := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	f.report(t, "r1", "spam", base)
	f.report(t, "r2", "spam", base.Add(time.Hour))
	var r1 model.User
	require.NoError(t, f.db.First(&r1, "username = ?", "r1").Error)
	published := base
	run := model.ReputationRun{Status: model.ReputationRunPublished, QualityAlgorithmVersion: "v", ContributionRuleVersion: "v", WeightAlgorithmVersion: "v", StartedAt: base, PublishedAt: &published}
	require.NoError(t, f.db.Create(&run).Error)
	require.NoError(t, f.db.Create(&model.UserReputationSnapshot{RunID: run.ID, UserID: r1.UUID, QualityState: "active", Quality: 80, EvaluationWeight: 0.8}).Error)

	items, err := f.source.ListPending(context.Background(), Filter{Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.InDelta(t, 1.0, items[0].Priority, 1e-9, "0.8 for r1 plus 0.2 default for r2")
}
