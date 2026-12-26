package moderation

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type failingSource struct{ fakeSource }

func (f *failingSource) Resolve(_ context.Context, _ authctx.CurrentUser, id uuid.UUID, _ ResolveInput) error {
	return apperr.NotFound("moderation.report_not_found", "Report not found")
}

func TestBatchResolvesEachItemAndKeepsGoingAfterAFailure(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.AuditLog{})
	good := &fakeSource{kind: "alpha"}
	bad := &failingSource{fakeSource{kind: "beta"}}
	svc := NewService(db, good, bad)
	actor := authctx.CurrentUser{ID: uuid.New(), Role: authctx.RoleAdmin}
	a, b, c := uuid.New(), uuid.New(), uuid.New()

	results, err := svc.Batch(context.Background(), actor, []BatchItem{
		{Kind: "alpha", ReportID: a}, {Kind: "beta", ReportID: b}, {Kind: "alpha", ReportID: c},
		{Kind: "alpha", ReportID: a}, {Kind: "missing", ReportID: uuid.New()},
	}, ResolveInput{Action: ActionHide, Reason: "垃圾号"})
	require.NoError(t, err)
	require.Len(t, results, 4, "the duplicate is skipped")
	require.True(t, results[0].OK)
	require.False(t, results[1].OK)
	require.Equal(t, "moderation.report_not_found", results[1].Code)
	require.True(t, results[2].OK, "later items still run after a failure")
	require.False(t, results[3].OK)
	require.Equal(t, "moderation.kind_not_found", results[3].Code)
	require.Equal(t, []uuid.UUID{a, c}, good.resolved)

	var audits int64
	require.NoError(t, db.Model(&model.AuditLog{}).Where("action = ?", "moderation.alpha.hide").Count(&audits).Error)
	require.EqualValues(t, 2, audits, "each success is audited on its own")
}

func TestBatchRejectsEmptyOversizedAndInvalidRequests(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.AuditLog{})
	svc := NewService(db, &fakeSource{kind: "alpha"})
	actor := authctx.CurrentUser{ID: uuid.New(), Role: authctx.RoleAdmin}
	ctx := context.Background()

	_, err := svc.Batch(ctx, actor, nil, ResolveInput{Action: ActionHide})
	require.Error(t, err)
	tooMany := make([]BatchItem, MaxBatchItems+1)
	for i := range tooMany {
		tooMany[i] = BatchItem{Kind: "alpha", ReportID: uuid.New()}
	}
	_, err = svc.Batch(ctx, actor, tooMany, ResolveInput{Action: ActionHide})
	require.Error(t, err)
	_, err = svc.Batch(ctx, actor, tooMany[:MaxBatchItems], ResolveInput{Action: ActionHide})
	require.NoError(t, err, "exactly 50 is allowed")
	_, err = svc.Batch(ctx, actor, tooMany[:1], ResolveInput{Action: "explode"})
	require.Error(t, err)
}

func TestFootprintListsRecentContentAndMarksPendingReports(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.ForumCategory{}, &model.ForumTopic{}, &model.ForumReport{},
		&model.CommentEntry{}, &model.ShortNote{}, &model.ShortNoteReport{}, &model.AuditLog{},
		&model.ContentEntry{}, &model.DebateEntry{})
	admin, users := makeUsers(t, db)
	spammer, other := users[1], users[2]
	_ = admin
	category := model.ForumCategory{Name: "General", Color: "#111111"}
	require.NoError(t, db.Create(&category).Error)
	topic := model.ForumTopic{UserID: spammer.UUID, CategoryID: category.ID, Title: "广告帖", Content: "买买买"}
	require.NoError(t, db.Create(&topic).Error)
	oldTopic := model.ForumTopic{UserID: spammer.UUID, CategoryID: category.ID, Title: "很久以前", Content: "x"}
	require.NoError(t, db.Create(&oldTopic).Error)
	require.NoError(t, db.Model(&oldTopic).UpdateColumn("created_at", time.Now().Add(-40*24*time.Hour)).Error)
	otherTopic := model.ForumTopic{UserID: other.UUID, CategoryID: category.ID, Title: "别人的", Content: "x"}
	require.NoError(t, db.Create(&otherTopic).Error)
	note := model.ShortNote{UserID: spammer.UUID, Content: "加我微信"}
	require.NoError(t, db.Create(&note).Error)
	report := model.ForumReport{UserID: other.UUID, TargetType: "topic", TargetID: topic.ID, Reason: "spam", Status: "open"}
	require.NoError(t, db.Create(&report).Error)

	svc := NewService(db, NewForumSource(db, nil), NewShortNoteSource(db))
	items, err := svc.Footprint(context.Background(), spammer.UUID)
	require.NoError(t, err)
	require.Len(t, items, 2, "only the user's items from the last 30 days")
	byTarget := map[uuid.UUID]FootprintItem{}
	for _, it := range items {
		byTarget[it.TargetID] = it
	}
	require.Equal(t, KindForum, byTarget[topic.ID].ReportKind)
	require.NotNil(t, byTarget[topic.ID].ReportID)
	require.Equal(t, report.ID, *byTarget[topic.ID].ReportID)
	require.Equal(t, "广告帖", byTarget[topic.ID].Title)
	require.Nil(t, byTarget[note.ID].ReportID, "an item without a report has no handle")
	require.Equal(t, KindShortNote, byTarget[note.ID].Kind)
}

func TestBatchAndFootprintRoutesRejectAnonymousRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	router := gin.New()
	RegisterRoutes(router.Group("/api/v1"), db, NewService(db))
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/admin/moderation/batch"},
		{http.MethodGet, "/api/v1/admin/moderation/users/00000000-0000-0000-0000-000000000001/footprint"},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(c.method, c.path, nil))
		require.Equal(t, http.StatusUnauthorized, w.Code, c.method+" "+c.path)
	}
}

func TestQueueItemsCarryTheReportedContentAuthor(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.ForumCategory{}, &model.ForumTopic{}, &model.ForumReport{},
		&model.CommentEntry{}, &model.ShortNote{}, &model.ShortNoteReport{}, &model.AuditLog{},
		&model.ContentEntry{}, &model.DebateEntry{})
	_, users := makeUsers(t, db)
	author, reporter := users[1], users[2]
	category := model.ForumCategory{Name: "General", Color: "#111111"}
	require.NoError(t, db.Create(&category).Error)
	topic := model.ForumTopic{UserID: author.UUID, CategoryID: category.ID, Title: "广告帖", Content: "x"}
	require.NoError(t, db.Create(&topic).Error)
	note := model.ShortNote{UserID: author.UUID, Content: "加我"}
	require.NoError(t, db.Create(&note).Error)
	require.NoError(t, db.Create(&model.ForumReport{UserID: reporter.UUID, TargetType: "topic", TargetID: topic.ID, Reason: "spam", Status: "open"}).Error)
	require.NoError(t, db.Create(&model.ShortNoteReport{ShortNoteID: note.ID, ReporterID: reporter.UUID, Reason: "spam", Status: "pending"}).Error)

	svc := NewService(db, NewForumSource(db, nil), NewShortNoteSource(db))
	page, err := svc.Queue(context.Background(), "", "", "", 20)
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	for _, it := range page.Items {
		require.NotNil(t, it.AuthorID, it.Kind)
		require.Equal(t, author.UUID, *it.AuthorID)
	}
}
