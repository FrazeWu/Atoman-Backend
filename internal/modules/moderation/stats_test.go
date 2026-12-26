package moderation

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestResolveRecordsFirstReportTimeAndStatsAverageIt(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.AuditLog{}, &model.ContentGuardFlag{}, &model.CommunityGuideline{}, &model.ModerationPublicLog{})
	reportID := uuid.New()
	first := time.Now().Add(-90 * time.Minute)
	src := &fakeSource{kind: "alpha", items: []QueueItem{{ReportID: reportID, FirstReportedAt: first}}}
	svc := NewService(db, src)
	actor := authctx.CurrentUser{ID: uuid.New(), Role: authctx.RoleAdmin}
	ctx := context.Background()

	require.NoError(t, svc.Resolve(ctx, actor, "alpha", reportID, ResolveInput{Action: ActionHide}))
	// An item the source no longer lists still resolves, just without a handling time.
	require.NoError(t, svc.Resolve(ctx, actor, "alpha", uuid.New(), ResolveInput{Action: ActionReject}))

	stats, err := svc.Stats(ctx, time.Now())
	require.NoError(t, err)
	require.EqualValues(t, 2, stats.ResolvedWeek)
	require.NotNil(t, stats.AvgHandlingSeconds)
	require.InDelta(t, 90*60, *stats.AvgHandlingSeconds, 5)
}

func TestStatsCountsTodayWeekAndRuleHitsAndIgnoresAppealsAndOldEntries(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.AuditLog{}, &model.ContentGuardFlag{})
	svc := NewService(db)
	now := time.Date(2027, 3, 10, 12, 0, 0, 0, statsLocation)
	add := func(action string, at time.Time) {
		row := model.AuditLog{Action: action, EntityType: "report", Metadata: "{}"}
		require.NoError(t, db.Create(&row).Error)
		require.NoError(t, db.Model(&row).UpdateColumn("created_at", at).Error)
	}
	add("moderation.forum.hide", now.Add(-time.Hour))            // today
	add("moderation.comment.uphold", now.Add(-3*time.Hour))      // today
	add("moderation.forum.reject", now.Add(-26*time.Hour))       // this week, not today
	add("moderation.forum.appeal_approved", now.Add(-time.Hour)) // appeal: not counted
	add("moderation.forum.hide", now.Add(-9*24*time.Hour))       // too old
	add("forum.moderation.hide", now.Add(-time.Hour))            // other audit action: not counted
	flag := func(at time.Time) {
		f := model.ContentGuardFlag{Scope: "forum", TargetType: "topic", TargetID: uuid.New(), RuleID: uuid.New(), UserID: uuid.New(), Status: "pending"}
		require.NoError(t, db.Create(&f).Error)
		require.NoError(t, db.Model(&f).UpdateColumn("created_at", at).Error)
	}
	flag(now.Add(-2 * time.Hour))
	flag(now.Add(-6 * 24 * time.Hour))
	flag(now.Add(-10 * 24 * time.Hour))

	stats, err := svc.Stats(context.Background(), now)
	require.NoError(t, err)
	require.EqualValues(t, 2, stats.ResolvedToday)
	require.EqualValues(t, 3, stats.ResolvedWeek)
	require.Nil(t, stats.AvgHandlingSeconds, "no entry recorded a first report time")
	require.EqualValues(t, 2, stats.RuleHitsWeek)
}

func TestStatsRouteRejectsAnonymousRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	router := gin.New()
	RegisterRoutes(router.Group("/api/v1"), db, NewService(db))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/moderation/stats", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)
}
