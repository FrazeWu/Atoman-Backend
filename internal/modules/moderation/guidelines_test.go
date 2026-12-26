package moderation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func guidelineDB(t *testing.T) (*GuidelineService, *time.Time) {
	t.Helper()
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.CommunityGuideline{}, &model.ModerationPublicLog{}, &model.AuditLog{})
	now := time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)
	svc := NewGuidelineService(db)
	svc.now = func() time.Time { return now }
	return svc, &now
}

func TestGuidelineVersionsKeepHistoryAndRespectEffectiveDate(t *testing.T) {
	svc, now := guidelineDB(t)
	ctx := context.Background()
	admin := uuid.New()

	v1, err := svc.Save(ctx, admin, "spam", GuidelineInput{Title: "垃圾信息", BodyMD: "第一版"})
	require.NoError(t, err)
	require.Equal(t, 1, v1.Version)
	future := now.Add(48 * time.Hour)
	v2, err := svc.Save(ctx, admin, "spam", GuidelineInput{Title: "垃圾信息", BodyMD: "第二版", EffectiveAt: &future})
	require.NoError(t, err)
	require.Equal(t, 2, v2.Version)

	current, err := svc.Get(ctx, "spam", 0)
	require.NoError(t, err)
	require.Equal(t, "第一版", current.BodyMD, "a future version is not current yet")
	require.Len(t, current.Versions, 1)

	later := now.Add(72 * time.Hour)
	svc.now = func() time.Time { return later }
	current, err = svc.Get(ctx, "spam", 0)
	require.NoError(t, err)
	require.Equal(t, "第二版", current.BodyMD)
	old, err := svc.Get(ctx, "spam", 1)
	require.NoError(t, err)
	require.Equal(t, "第一版", old.BodyMD, "old versions stay readable")
	require.Len(t, current.Versions, 2)

	items, err := svc.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, 2, items[0].Version)
	all, err := svc.AdminList(ctx)
	require.NoError(t, err)
	require.Len(t, all, 2)

	_, err = svc.Get(ctx, "missing", 0)
	require.Error(t, err)
}

func TestGuidelineSaveValidatesInput(t *testing.T) {
	svc, _ := guidelineDB(t)
	ctx := context.Background()
	for _, c := range []struct{ slug, title, body string }{
		{"Bad Slug", "t", "b"}, {"", "t", "b"}, {"ok", "", "b"}, {"ok", "t", "  "}, {"ok", "t", strings.Repeat("长", 50001)},
	} {
		_, err := svc.Save(ctx, uuid.New(), c.slug, GuidelineInput{Title: c.title, BodyMD: c.body})
		require.Error(t, err, c.slug+"/"+c.title)
	}
}

func TestResolveWritesAnonymousPublicLogForUpholdHideRemoveOnly(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.AuditLog{}, &model.CommunityGuideline{}, &model.ModerationPublicLog{})
	guideline := model.CommunityGuideline{Slug: "harassment", Title: "骚扰", BodyMD: "x", Version: 1, EffectiveAt: time.Now().Add(-time.Hour)}
	require.NoError(t, db.Create(&guideline).Error)
	svc := NewService(db, &fakeSource{kind: "alpha"})
	actor := authctx.CurrentUser{ID: uuid.New(), Role: authctx.RoleAdmin}
	ctx := context.Background()

	for _, action := range []Action{ActionUphold, ActionHide, ActionRemove, ActionReject, ActionRestore} {
		in := ResolveInput{Action: action, Reason: "原文不应出现在公开记录"}
		if action == ActionHide {
			in.GuidelineID = &guideline.ID
		}
		require.NoError(t, svc.Resolve(ctx, actor, "alpha", uuid.New(), in))
	}
	var rows []model.ModerationPublicLog
	require.NoError(t, db.Order("created_at ASC, id ASC").Find(&rows).Error)
	require.Len(t, rows, 3, "reject and restore are not public")
	actions := []string{rows[0].Action, rows[1].Action, rows[2].Action}
	require.ElementsMatch(t, []string{"uphold", "hide", "remove"}, actions)
	for _, r := range rows {
		require.Equal(t, "alpha", r.TargetType)
		if r.Action == "hide" {
			require.Equal(t, "harassment", r.GuidelineSlug)
		} else {
			require.Empty(t, r.GuidelineSlug)
		}
	}
}

func TestApprovedAppealAddsRestoredToPublicLog(t *testing.T) {
	db := appealMigrate(t)
	require.NoError(t, db.AutoMigrate(&model.CommunityGuideline{}, &model.ModerationPublicLog{}))
	f := newHiddenNote(t, db)
	svc := NewAppealService(db, []AppealTarget{NewShortNoteAppealTarget(db)})
	ctx := context.Background()
	appeal, err := svc.Submit(ctx, asUser(f.author), KindShortNote, f.note.ID, "没有违规")
	require.NoError(t, err)
	require.NoError(t, svc.Resolve(ctx, f.admin, KindShortNote, appeal.ID, AppealRejected, ""))
	var n int64
	require.NoError(t, db.Model(&model.ModerationPublicLog{}).Where("action = ?", PublicActionRestored).Count(&n).Error)
	require.Zero(t, n, "a rejected appeal restores nothing")

	appeal2, err := svc.Submit(ctx, asUser(f.author), KindShortNote, f.note.ID, "请再看一次")
	require.NoError(t, err)
	require.NoError(t, svc.Resolve(ctx, f.admin, KindShortNote, appeal2.ID, AppealApproved, "通过"))
	require.NoError(t, db.Model(&model.ModerationPublicLog{}).Where("action = ?", PublicActionRestored).Count(&n).Error)
	require.EqualValues(t, 1, n)
}

func TestPublicLogPagesNewestFirstWithoutIdentifiers(t *testing.T) {
	svc, _ := guidelineDB(t)
	ctx := context.Background()
	base := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		row := model.ModerationPublicLog{TargetType: "forum", GuidelineSlug: "spam", Action: "hide"}
		require.NoError(t, svc.db.Create(&row).Error)
		require.NoError(t, svc.db.Model(&row).UpdateColumn("created_at", base.Add(time.Duration(i)*time.Hour)).Error)
	}
	first, err := svc.PublicLog(ctx, "", 2)
	require.NoError(t, err)
	require.Len(t, first.Items, 2)
	require.NotEmpty(t, first.NextCursor)
	require.True(t, first.Items[0].CreatedAt.After(first.Items[1].CreatedAt))
	second, err := svc.PublicLog(ctx, first.NextCursor, 2)
	require.NoError(t, err)
	require.Len(t, second.Items, 2)
	require.True(t, second.Items[0].CreatedAt.Before(first.Items[1].CreatedAt))
	third, err := svc.PublicLog(ctx, second.NextCursor, 2)
	require.NoError(t, err)
	require.Len(t, third.Items, 1)
	require.Empty(t, third.NextCursor)
	_, err = svc.PublicLog(ctx, "garbage", 2)
	require.Error(t, err)

	raw, err := json.Marshal(first.Items[0])
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(raw, &fields))
	require.ElementsMatch(t, []string{"target_type", "guideline_slug", "action", "created_at"}, keysOf(fields))
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestGuidelineRoutesArePublicExceptTheEditor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.CommunityGuideline{}, &model.ModerationPublicLog{})
	router := gin.New()
	RegisterGuidelineRoutes(router.Group("/api/v1"), db, NewGuidelineService(db))
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/api/v1/guidelines", http.StatusOK},
		{http.MethodGet, "/api/v1/guidelines/missing", http.StatusNotFound},
		{http.MethodGet, "/api/v1/moderation-log", http.StatusOK},
		{http.MethodGet, "/api/v1/moderation-log?page_size=0", http.StatusBadRequest},
		{http.MethodGet, "/api/v1/admin/guidelines", http.StatusUnauthorized},
		{http.MethodPut, "/api/v1/admin/guidelines/spam", http.StatusUnauthorized},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(c.method, c.path, nil))
		require.Equal(t, c.want, w.Code, c.method+" "+c.path)
	}
}
