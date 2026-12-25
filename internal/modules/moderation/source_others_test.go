package moderation

import (
	"context"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/modules/books"
	"atoman/internal/modules/dm"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func makeUsers(t *testing.T, db *gorm.DB) (authctx.CurrentUser, []model.User) {
	t.Helper()
	users := []model.User{
		{UUID: uuid.New(), Username: "admin", Email: "admin@example.com", Password: "x", Role: authctx.RoleAdmin, IsActive: true},
		{UUID: uuid.New(), Username: "r1", Email: "r1@example.com", Password: "x", Role: authctx.RoleUser, IsActive: true},
		{UUID: uuid.New(), Username: "r2", Email: "r2@example.com", Password: "x", Role: authctx.RoleUser, IsActive: true},
	}
	require.NoError(t, db.Create(&users).Error)
	return authctx.CurrentUser{ID: users[0].UUID, Username: "admin", Role: authctx.RoleAdmin}, users
}

func TestContentSourceMergesAndResolvesAllReportsOnATarget(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.Debate{}, &model.ContentReport{}, &model.AuditLog{})
	admin, users := makeUsers(t, db)
	debate := model.Debate{UserID: users[0].UUID, Title: "Reported debate", Status: model.DebateStatusActive}
	require.NoError(t, db.Create(&debate).Error)
	for i, reporter := range users[1:] {
		r := model.ContentReport{TargetType: "debate_topic", TargetID: debate.ID, ReporterID: reporter.UUID, Reason: "spam", Status: "pending"}
		require.NoError(t, db.Create(&r).Error)
		require.NoError(t, db.Model(&r).UpdateColumn("created_at", time.Date(2027, 1, 1, 10+i, 0, 0, 0, time.UTC)).Error)
	}
	source := NewContentSource(db)
	svc := NewService(db, source)

	items, err := source.ListPending(context.Background(), Filter{Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "Reported debate", items[0].TargetTitle)
	require.Equal(t, 2, items[0].ReporterCount)

	require.Error(t, svc.Resolve(context.Background(), admin, KindContent, items[0].ReportID, ResolveInput{Action: ActionHide}), "no shared hide handling")
	require.NoError(t, svc.Resolve(context.Background(), admin, KindContent, items[0].ReportID, ResolveInput{Action: ActionUphold, Reason: "属实"}))
	var reports []model.ContentReport
	require.NoError(t, db.Find(&reports).Error)
	for _, r := range reports {
		require.Equal(t, "upheld", r.Status)
		require.Equal(t, "属实", r.ResolutionNote)
	}
	n, err := source.CountPending(context.Background())
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestDMSourceResolvesAndDismissesReportsPerMessage(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.DMConversation{}, &model.DMMessage{}, &model.DMMessageReport{}, &model.AuditLog{})
	admin, users := makeUsers(t, db)
	conversation := model.DMConversation{ParticipantAType: model.DMPartyUser, ParticipantA: users[1].UUID, ParticipantBType: model.DMPartyUser, ParticipantB: users[2].UUID}
	require.NoError(t, db.Create(&conversation).Error)
	message := model.DMMessage{ConversationID: conversation.ID, SenderType: model.DMPartyUser, SenderID: users[2].UUID, ActorUserID: users[2].UUID, ClientMessageID: uuid.New(), Content: "bad words"}
	require.NoError(t, db.Create(&message).Error)
	messageID := message.ID
	for i, reporter := range users[1:] {
		r := model.DMMessageReport{MessageID: messageID, ReporterUserID: reporter.UUID, ReportedActorUserID: users[0].UUID, Reason: "harassment", SnapshotContent: "bad words", Status: model.DMReportPending}
		require.NoError(t, db.Create(&r).Error)
		require.NoError(t, db.Model(&r).UpdateColumn("created_at", time.Date(2027, 1, 1, 10+i, 0, 0, 0, time.UTC)).Error)
	}
	source := NewDMSource(db, dm.NewService(dm.NewRepo(db), nil, nil, nil))
	svc := NewService(db, source)

	items, err := source.ListPending(context.Background(), Filter{Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, messageID, items[0].TargetID)
	require.Equal(t, "bad words", items[0].TargetExcerpt)
	require.Equal(t, 2, items[0].ReporterCount)

	require.Error(t, svc.Resolve(context.Background(), admin, KindDM, items[0].ReportID, ResolveInput{Action: ActionRemove}))
	require.NoError(t, svc.Resolve(context.Background(), admin, KindDM, items[0].ReportID, ResolveInput{Action: ActionReject}))
	var reports []model.DMMessageReport
	require.NoError(t, db.Find(&reports).Error)
	for _, r := range reports {
		require.Equal(t, model.DMReportDismissed, r.Status)
	}
}

func TestBookSourceRemovesThePublishedFileAndClosesSiblings(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.PublishedBookAsset{}, &model.BookPublicationReport{}, &model.AuditLog{})
	admin, users := makeUsers(t, db)
	asset := model.PublishedBookAsset{PublicationRequestID: uuid.New(), SourceAssetID: uuid.New(), Format: "epub", ObjectKey: "k", SHA256: "s", Status: model.BookPublicationStatusPublished}
	require.NoError(t, db.Create(&asset).Error)
	for i, reporter := range users[1:] {
		r := model.BookPublicationReport{AssetID: asset.ID, ReporterID: reporter.UUID, Reason: "copyright\nnote", Status: model.BookPublicationReportStatusPending}
		require.NoError(t, db.Create(&r).Error)
		require.NoError(t, db.Model(&r).UpdateColumn("created_at", time.Date(2027, 1, 1, 10+i, 0, 0, 0, time.UTC)).Error)
	}
	source := NewBookSource(db, books.NewService(db))
	svc := NewService(db, source)

	items, err := source.ListPending(context.Background(), Filter{Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "书籍文件 (epub)", items[0].TargetTitle)
	require.Equal(t, "copyright", items[0].TopReason)
	require.Equal(t, 2, items[0].ReporterCount)

	require.Error(t, svc.Resolve(context.Background(), admin, KindBook, items[0].ReportID, ResolveInput{Action: ActionHide}))
	require.NoError(t, svc.Resolve(context.Background(), admin, KindBook, items[0].ReportID, ResolveInput{Action: ActionRemove, Reason: "侵权"}))

	var stored model.PublishedBookAsset
	require.NoError(t, db.First(&stored, "id = ?", asset.ID).Error)
	require.Equal(t, model.BookPublicationStatusRemoved, stored.Status)
	var reports []model.BookPublicationReport
	require.NoError(t, db.Find(&reports).Error)
	for _, r := range reports {
		require.Equal(t, model.BookPublicationReportStatusRemoved, r.Status)
	}
}
