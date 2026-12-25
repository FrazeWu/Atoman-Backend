package moderation

import (
	"context"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/testdb"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestShortNoteSourceHidesNoteAndClosesAllReports(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.ShortNote{}, &model.ShortNoteReport{}, &model.AuditLog{})
	admin, users := makeUsers(t, db)
	note := model.ShortNote{UserID: users[0].UUID, Content: "违规短话"}
	require.NoError(t, db.Create(&note).Error)
	for i, reporter := range users[1:] {
		r := model.ShortNoteReport{ShortNoteID: note.ID, ReporterID: reporter.UUID, Reason: "spam", Status: "pending"}
		require.NoError(t, db.Create(&r).Error)
		require.NoError(t, db.Model(&r).UpdateColumn("created_at", time.Date(2027, 1, 1, 10+i, 0, 0, 0, time.UTC)).Error)
	}
	source := NewShortNoteSource(db)
	svc := NewService(db, source)

	items, err := source.ListPending(context.Background(), Filter{Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, 2, items[0].ReporterCount)
	require.Equal(t, "违规短话", items[0].TargetExcerpt)

	require.Error(t, svc.Resolve(context.Background(), admin, KindShortNote, items[0].ReportID, ResolveInput{Action: ActionRemove}))
	require.NoError(t, svc.Resolve(context.Background(), admin, KindShortNote, items[0].ReportID, ResolveInput{Action: ActionHide}))

	var visible int64
	require.NoError(t, db.Model(&model.ShortNote{}).Where("id = ?", note.ID).Count(&visible).Error)
	require.Zero(t, visible, "hidden note is soft deleted")
	var reports []model.ShortNoteReport
	require.NoError(t, db.Find(&reports).Error)
	for _, r := range reports {
		require.Equal(t, "upheld", r.Status)
		require.NotNil(t, r.ReviewerID)
	}
	n, err := source.CountPending(context.Background())
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestShortNoteSourceRejectKeepsNoteVisible(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.ShortNote{}, &model.ShortNoteReport{}, &model.AuditLog{})
	admin, users := makeUsers(t, db)
	note := model.ShortNote{UserID: users[0].UUID, Content: "正常短话"}
	require.NoError(t, db.Create(&note).Error)
	require.NoError(t, db.Create(&model.ShortNoteReport{ShortNoteID: note.ID, ReporterID: users[1].UUID, Reason: "other", Status: "pending"}).Error)
	source := NewShortNoteSource(db)
	items, err := source.ListPending(context.Background(), Filter{Limit: 10})
	require.NoError(t, err)
	require.NoError(t, NewService(db, source).Resolve(context.Background(), admin, KindShortNote, items[0].ReportID, ResolveInput{Action: ActionReject}))

	var visible int64
	require.NoError(t, db.Model(&model.ShortNote{}).Where("id = ?", note.ID).Count(&visible).Error)
	require.EqualValues(t, 1, visible)
	var report model.ShortNoteReport
	require.NoError(t, db.First(&report).Error)
	require.Equal(t, "rejected", report.Status)
}

func TestMovieReviewSourceRemovesReviewOrRejects(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.MovieReview{}, &model.MovieReviewReport{}, &model.AuditLog{})
	admin, users := makeUsers(t, db)
	removed := model.MovieReview{UserID: users[0].UUID, WorkID: uuid.New(), Body: "恶意影评", Public: true}
	kept := model.MovieReview{UserID: users[1].UUID, WorkID: uuid.New(), Body: "正常影评", Public: true}
	require.NoError(t, db.Create(&removed).Error)
	require.NoError(t, db.Create(&kept).Error)
	for _, reporter := range users[1:] {
		require.NoError(t, db.Create(&model.MovieReviewReport{UserID: reporter.UUID, ReviewID: removed.ID, Reason: "spam", Status: "pending"}).Error)
	}
	require.NoError(t, db.Create(&model.MovieReviewReport{UserID: users[2].UUID, ReviewID: kept.ID, Reason: "other", Status: "pending"}).Error)
	source := NewMovieReviewSource(db)
	svc := NewService(db, source)

	items, err := source.ListPending(context.Background(), Filter{Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 2)
	for _, item := range items {
		action := ActionReject
		if item.TargetID == removed.ID {
			require.Equal(t, 2, item.ReporterCount)
			action = ActionUphold
		}
		require.NoError(t, svc.Resolve(context.Background(), admin, KindMovieReview, item.ReportID, ResolveInput{Action: action}))
	}
	var left int64
	require.NoError(t, db.Model(&model.MovieReview{}).Where("id = ?", removed.ID).Count(&left).Error)
	require.Zero(t, left)
	require.NoError(t, db.Model(&model.MovieReview{}).Where("id = ?", kept.ID).Count(&left).Error)
	require.EqualValues(t, 1, left)
	var pending int64
	require.NoError(t, db.Model(&model.MovieReviewReport{}).Where("status = 'pending'").Count(&pending).Error)
	require.Zero(t, pending)
	require.Error(t, svc.Resolve(context.Background(), admin, KindMovieReview, items[0].ReportID, ResolveInput{Action: ActionHide}))
}
