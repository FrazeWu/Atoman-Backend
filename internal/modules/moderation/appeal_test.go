package moderation

import (
	"context"
	"testing"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func asUser(u model.User) authctx.CurrentUser {
	return authctx.CurrentUser{ID: u.UUID, Username: u.Username, Role: u.Role}
}

type hiddenNote struct {
	admin  authctx.CurrentUser
	author model.User
	other  model.User
	note   model.ShortNote
}

func newHiddenNote(t *testing.T, db *gorm.DB) hiddenNote {
	t.Helper()
	admin, users := makeUsers(t, db)
	note := model.ShortNote{UserID: users[1].UUID, Content: "被隐藏的短话"}
	require.NoError(t, db.Create(&note).Error)
	require.NoError(t, db.Create(&model.ShortNoteReport{ShortNoteID: note.ID, ReporterID: users[2].UUID, Reason: "spam", Status: "pending"}).Error)
	source := NewShortNoteSource(db)
	items, err := source.ListPending(context.Background(), Filter{Limit: 5})
	require.NoError(t, err)
	require.NoError(t, NewService(db, source).Resolve(context.Background(), admin, KindShortNote, items[0].ReportID, ResolveInput{Action: ActionHide}))
	return hiddenNote{admin: admin, author: users[1], other: users[2], note: note}
}

func appealMigrate(t *testing.T) *gorm.DB {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.ShortNote{}, &model.ShortNoteReport{}, &model.ModerationAppeal{},
		&model.Notification{}, &model.NotificationMute{}, &model.AuditLog{})
	return db
}

func TestShortNoteAppealApprovedRestoresNoteAndNotifiesAuthor(t *testing.T) {
	db := appealMigrate(t)
	f := newHiddenNote(t, db)
	svc := NewAppealService(db, []AppealTarget{NewShortNoteAppealTarget(db)})
	ctx := context.Background()

	_, err := svc.Submit(ctx, asUser(f.other), KindShortNote, f.note.ID, "不是我的")
	require.Error(t, err, "only the owner can appeal")

	mine, err := svc.Mine(ctx, asUser(f.author))
	require.NoError(t, err)
	require.Len(t, mine, 1)
	require.Equal(t, f.note.ID, mine[0].TargetID)
	require.Nil(t, mine[0].Appeal)
	otherMine, err := svc.Mine(ctx, asUser(f.other))
	require.NoError(t, err)
	require.Empty(t, otherMine)

	appeal, err := svc.Submit(ctx, asUser(f.author), KindShortNote, f.note.ID, "这条内容没有违规")
	require.NoError(t, err)
	require.Equal(t, model.ModerationAppealPending, appeal.Status)

	_, err = svc.Submit(ctx, asUser(f.author), KindShortNote, f.note.ID, "再次申诉")
	require.Error(t, err, "a second pending appeal is rejected")

	items, err := svc.Queue(ctx, "")
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, KindShortNote, items[0].Kind)
	require.Equal(t, "被隐藏的短话", items[0].TargetExcerpt)

	require.Error(t, svc.Resolve(ctx, f.admin, KindShortNote, appeal.ID, "maybe", ""))
	require.NoError(t, svc.Resolve(ctx, f.admin, KindShortNote, appeal.ID, AppealApproved, "复核通过"))

	var visible int64
	require.NoError(t, db.Model(&model.ShortNote{}).Where("id = ?", f.note.ID).Count(&visible).Error)
	require.EqualValues(t, 1, visible, "note is public again")
	left, err := svc.Mine(ctx, asUser(f.author))
	require.NoError(t, err)
	require.Empty(t, left, "restored content leaves the moderated list")

	var stored model.ModerationAppeal
	require.NoError(t, db.First(&stored, "id = ?", appeal.ID).Error)
	require.Equal(t, model.ModerationAppealApproved, stored.Status)
	require.Equal(t, "复核通过", stored.ReviewNote)

	var notices []model.Notification
	require.NoError(t, db.Where("recipient_id = ?", f.author.UUID).Find(&notices).Error)
	require.Len(t, notices, 1)
	require.Equal(t, NotificationTypeAppealResult, notices[0].Type)
	require.Equal(t, "approved", notices[0].Meta["decision"])

	var audits int64
	require.NoError(t, db.Model(&model.AuditLog{}).Where("action = ?", "moderation.short_note.appeal_approved").Count(&audits).Error)
	require.EqualValues(t, 1, audits)
}

func TestShortNoteAppealRejectedKeepsNoteHiddenAndAllowsNoRepeatWhilePending(t *testing.T) {
	db := appealMigrate(t)
	f := newHiddenNote(t, db)
	svc := NewAppealService(db, []AppealTarget{NewShortNoteAppealTarget(db)})
	ctx := context.Background()
	appeal, err := svc.Submit(ctx, asUser(f.author), KindShortNote, f.note.ID, "请复核")
	require.NoError(t, err)
	require.NoError(t, svc.Resolve(ctx, f.admin, KindShortNote, appeal.ID, AppealRejected, "维持原判"))
	still, err := svc.Mine(ctx, asUser(f.author))
	require.NoError(t, err)
	require.Len(t, still, 1)
	require.Equal(t, model.ModerationAppealRejected, still[0].Appeal.Status)

	var visible int64
	require.NoError(t, db.Model(&model.ShortNote{}).Where("id = ?", f.note.ID).Count(&visible).Error)
	require.Zero(t, visible)
	latest, err := svc.Latest(ctx, asUser(f.author), KindShortNote, f.note.ID)
	require.NoError(t, err)
	require.Equal(t, model.ModerationAppealRejected, latest.Status)

	counts, err := svc.Counts(ctx)
	require.NoError(t, err)
	require.Zero(t, counts[KindShortNote])
}

func TestAppealRequiresModeratedContentAndSupportedKind(t *testing.T) {
	db := appealMigrate(t)
	_, users := makeUsers(t, db)
	visible := model.ShortNote{UserID: users[1].UUID, Content: "正常短话"}
	require.NoError(t, db.Create(&visible).Error)
	svc := NewAppealService(db, []AppealTarget{NewShortNoteAppealTarget(db)})
	ctx := context.Background()

	_, err := svc.Submit(ctx, asUser(users[1]), KindShortNote, visible.ID, "没被处置也想申诉")
	require.Error(t, err)
	_, err = svc.Submit(ctx, asUser(users[1]), "dm", uuid.New(), "x")
	require.Error(t, err)
	_, err = svc.Submit(ctx, asUser(users[1]), KindShortNote, visible.ID, "   ")
	require.Error(t, err)

	// A note the author deleted is not a moderation decision.
	require.NoError(t, db.Delete(&visible).Error)
	_, err = svc.Submit(ctx, asUser(users[1]), KindShortNote, visible.ID, "自己删的")
	require.Error(t, err)
}

func TestBlogAppealApprovalRepublishesHiddenPost(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.Channel{}, &model.ContentEntry{}, &model.BlogPostAppeal{},
		&model.Notification{}, &model.NotificationMute{}, &model.AuditLog{})
	admin, users := makeUsers(t, db)
	channel := model.Channel{UserID: &users[1].UUID, Name: "c", Slug: "c-" + uuid.NewString()[:8]}
	require.NoError(t, db.Create(&channel).Error)
	author := users[1].UUID
	post := model.ContentEntry{AuthorID: &author, ChannelID: channel.ID, Kind: "blog", Title: "被隐藏的文章", Status: "moderated_hidden", Visibility: "public"}
	require.NoError(t, db.Create(&post).Error)
	appeal := model.BlogPostAppeal{ContentID: post.ID, AuthorID: author, Reason: "请恢复", Status: "pending"}
	require.NoError(t, db.Create(&appeal).Error)
	svc := NewAppealService(db, nil, NewBlogAppealSource(db))
	ctx := context.Background()

	items, err := svc.Queue(ctx, KindBlogPost)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "被隐藏的文章", items[0].TargetTitle)

	require.NoError(t, svc.Resolve(ctx, admin, KindBlogPost, appeal.ID, AppealApproved, ""))
	var stored model.ContentEntry
	require.NoError(t, db.First(&stored, "id = ?", post.ID).Error)
	require.Equal(t, "published", stored.Status)
	var notices int64
	require.NoError(t, db.Model(&model.Notification{}).Where("recipient_id = ? AND type = ?", author, NotificationTypeAppealResult).Count(&notices).Error)
	require.EqualValues(t, 1, notices)
}
