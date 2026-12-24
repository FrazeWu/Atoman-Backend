package debate

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type debateTestContext struct {
	db      *gorm.DB
	service *Service
	owner   authctx.CurrentUser
	editor  authctx.CurrentUser
	admin   authctx.CurrentUser
}

func newDebateTestContext(t *testing.T) debateTestContext {
	t.Helper()
	db := testdb.Open(t)
	testdb.Migrate(t, db,
		&model.User{}, &model.Debate{}, &model.DebateFollow{}, &model.Notification{}, &model.NotificationMute{}, &model.Revision{}, &model.ContentProtection{},
		&model.DebateConclusionEvent{}, &model.DebateRevisionReference{}, &model.DebateRelation{}, &model.DebateVote{}, &model.ContentReference{},
		&model.Post{}, &model.ForumCategory{}, &model.ForumTopic{}, &model.FeedSource{}, &model.FeedItem{},
		&model.Artist{}, &model.Album{}, &model.Song{}, &model.Playlist{}, &model.PodcastEpisode{},
		&model.Video{}, &model.TimelinePerson{}, &model.TimelineEvent{}, &model.Channel{}, &model.Collection{},
		&model.DiscussionTarget{}, &model.CommentEntry{},
	)
	users := []model.User{
		{UUID: uuid.New(), Username: "owner", Email: "owner@example.com", Password: "hash", Role: authctx.RoleUser, IsActive: true},
		{UUID: uuid.New(), Username: "editor", Email: "editor@example.com", Password: "hash", Role: authctx.RoleUser, IsActive: true},
		{UUID: uuid.New(), Username: "admin", Email: "admin@example.com", Password: "hash", Role: authctx.RoleAdmin, IsActive: true},
	}
	require.NoError(t, db.Create(&users).Error)
	return debateTestContext{
		db: db, service: NewService(db),
		owner:  authctx.CurrentUser{ID: users[0].UUID, Username: users[0].Username, Role: users[0].Role},
		editor: authctx.CurrentUser{ID: users[1].UUID, Username: users[1].Username, Role: users[1].Role},
		admin:  authctx.CurrentUser{ID: users[2].UUID, Username: users[2].Username, Role: users[2].Role},
	}
}

func createDebateForTest(t *testing.T, ctx debateTestContext, title, content string) DebateDTO {
	t.Helper()
	created, err := ctx.service.CreateDebate(ctx.owner, CreateDebateRequest{Title: title, Description: "summary", Content: content, Tags: []string{"tag"}})
	require.NoError(t, err)
	return created
}

func TestCreateDebateCreatesCurrentVersionOneInOneTransaction(t *testing.T) {
	ctx := newDebateTestContext(t)
	created := createDebateForTest(t, ctx, "Topic", "Body")

	require.Equal(t, model.DebateStatusActive, created.Status)
	require.NotNil(t, created.CurrentRevisionID)
	var revision model.Revision
	require.NoError(t, ctx.db.First(&revision, "id = ?", *created.CurrentRevisionID).Error)
	require.Equal(t, 1, revision.VersionNumber)
	require.Equal(t, "creation", revision.EditType)
	require.Equal(t, "approved", revision.Status)
	require.True(t, revision.IsCurrent)
	require.Equal(t, ctx.owner.ID, revision.EditorID)
}

func TestListDebatesUsesIDAsStableTieBreakerForCreatedAt(t *testing.T) {
	ctx := newDebateTestContext(t)
	createdAt := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	lowerID := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	higherID := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	debates := []model.Debate{
		{Base: model.Base{ID: lowerID, CreatedAt: createdAt, UpdatedAt: createdAt}, UserID: ctx.owner.ID, Title: "Lower", Status: model.DebateStatusActive},
		{Base: model.Base{ID: higherID, CreatedAt: createdAt, UpdatedAt: createdAt}, UserID: ctx.owner.ID, Title: "Higher", Status: model.DebateStatusActive},
	}
	require.NoError(t, ctx.db.Create(&debates).Error)

	items, total, err := ctx.service.ListDebates(ListDebatesQuery{Page: 1, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, items, 1)
	require.Equal(t, higherID, items[0].ID)
}

func TestSaveWikiStoresConcludedDebateReferenceInUnifiedReferences(t *testing.T) {
	ctx := newDebateTestContext(t)
	source := createDebateForTest(t, ctx, "Source", "body")
	target := createDebateForTest(t, ctx, "Target", "body")
	setConclusionForTest(t, ctx.db, source.ID, model.DebateVoteYes)

	content := "See @debate:" + source.ID.String() + ":support"
	saved, err := ctx.service.SaveWiki(ctx.editor, target.ID, SaveWikiRequest{
		Title: "Target", Content: content, EditSummary: "cite conclusion", BaseRevisionID: *target.CurrentRevisionID,
	})
	require.NoError(t, err)
	require.Len(t, saved.References, 1)
	require.Equal(t, "debate", saved.References[0].Target.Type)
	require.Equal(t, source.ID, saved.References[0].Target.ID)
	require.NotNil(t, saved.References[0].Relation)
	require.Equal(t, "support", saved.References[0].Relation.Stance)

	var stored model.ContentReference
	require.NoError(t, ctx.db.First(&stored, "source_type = ? AND source_id = ?", "debate_revision", *saved.CurrentRevisionID).Error)
	require.Equal(t, "content", stored.SourceField)
	require.Equal(t, source.ID, stored.TargetID)

	var extension model.DebateRevisionReference
	require.NoError(t, ctx.db.First(&extension, "revision_id = ?", *saved.CurrentRevisionID).Error)
	require.Equal(t, stored.ID, extension.ContentReferenceID)
}

func TestCreateAndSaveWikiValidateTitleSummaryAndOptimisticLock(t *testing.T) {
	ctx := newDebateTestContext(t)
	_, err := ctx.service.CreateDebate(ctx.owner, CreateDebateRequest{Title: "@post:" + uuid.NewString(), Content: "Body"})
	requireAppError(t, err, "debate.title_reference", 400)

	created := createDebateForTest(t, ctx, "Topic", "Body")
	_, err = ctx.service.SaveWiki(ctx.editor, created.ID, SaveWikiRequest{Title: "Edited", Description: "New", Content: "Body 2", Tags: []string{"new"}, EditSummary: "", BaseRevisionID: *created.CurrentRevisionID})
	requireAppError(t, err, "validation.invalid_request", 400)

	saved, err := ctx.service.SaveWiki(ctx.editor, created.ID, SaveWikiRequest{Title: "Edited", Description: "New", Content: "Body 2", Tags: []string{"new"}, EditSummary: "Improve", BaseRevisionID: *created.CurrentRevisionID})
	require.NoError(t, err)
	require.Equal(t, "Edited", saved.Title)
	require.NotEqual(t, created.CurrentRevisionID, saved.CurrentRevisionID)

	var revisions []model.Revision
	require.NoError(t, ctx.db.Where("content_type = ? AND content_id = ?", debateContentType, created.ID).Order("version_number").Find(&revisions).Error)
	require.Len(t, revisions, 2)
	require.False(t, revisions[0].IsCurrent)
	require.True(t, revisions[1].IsCurrent)
	require.Equal(t, revisions[0].ID, *revisions[1].PreviousRevisionID)
	require.Equal(t, 2, revisions[1].VersionNumber)

	_, err = ctx.service.SaveWiki(ctx.owner, created.ID, SaveWikiRequest{Title: "Conflict", EditSummary: "Old base", BaseRevisionID: *created.CurrentRevisionID})
	var appErr *apperr.AppError
	require.ErrorAs(t, err, &appErr)
	require.Equal(t, "debate.edit_conflict", appErr.Code)
	require.Equal(t, created.CurrentRevisionID.String(), fmt.Sprint(appErr.Details["base_revision_id"]))
	require.Equal(t, saved.CurrentRevisionID.String(), fmt.Sprint(appErr.Details["current_revision_id"]))
}

func TestWikiProtectionAndArchiveRules(t *testing.T) {
	ctx := newDebateTestContext(t)
	created := createDebateForTest(t, ctx, "Topic", "Body")
	expires := time.Now().Add(time.Hour)
	require.NoError(t, ctx.service.SetProtection(ctx.admin, created.ID, ProtectionRequest{ProtectionLevel: "full", Reason: "locked", ExpiresAt: &expires}))

	_, err := ctx.service.SaveWiki(ctx.editor, created.ID, SaveWikiRequest{Title: "Blocked", EditSummary: "edit", BaseRevisionID: *created.CurrentRevisionID})
	requireAppError(t, err, "debate.protected", 403)
	adminSaved, err := ctx.service.SaveWiki(ctx.admin, created.ID, SaveWikiRequest{Title: "Admin edit", Description: "summary", Content: "body", EditSummary: "admin", BaseRevisionID: *created.CurrentRevisionID})
	require.NoError(t, err)

	archived, err := ctx.service.ArchiveDebate(ctx.admin, created.ID)
	require.NoError(t, err)
	require.Equal(t, model.DebateStatusArchived, archived.Status)
	_, err = ctx.service.SaveWiki(ctx.admin, created.ID, SaveWikiRequest{Title: "No", EditSummary: "archived", BaseRevisionID: *adminSaved.CurrentRevisionID})
	requireAppError(t, err, "debate.archived", 409)
	_, err = ctx.service.ArchiveDebate(ctx.owner, created.ID)
	requireAppError(t, err, "debate.admin_required", 403)
}

func TestSaveWikiLocksDebatesInStableOrder(t *testing.T) {
	ctx := newDebateTestContext(t)
	low := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	middle := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	high := uuid.MustParse("00000000-0000-0000-0000-000000000003")
	seedDebateWithID(t, ctx, low, "Low")
	seedDebateWithID(t, ctx, middle, "Middle")
	target := seedDebateWithID(t, ctx, high, "Target")
	setConclusionForTest(t, ctx.db, low, model.DebateVoteYes)
	setConclusionForTest(t, ctx.db, middle, model.DebateVoteYes)
	locked := captureLockedDebateIDs(t, ctx.db)

	_, err := ctx.service.SaveWiki(ctx.editor, high, SaveWikiRequest{
		Title: "Target", Content: "@debate:" + middle.String() + ":support @debate:" + low.String() + ":support",
		EditSummary: "ordered locks", BaseRevisionID: *target.CurrentRevisionID,
	})
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{low, middle, high}, *locked)
}

func TestReconfirmLocksDebatesBeforeRelationInStableOrder(t *testing.T) {
	ctx := newDebateTestContext(t)
	sourceID := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	targetID := uuid.MustParse("00000000-0000-0000-0000-000000000003")
	seedDebateWithID(t, ctx, sourceID, "Source")
	target := seedDebateWithID(t, ctx, targetID, "Target")
	setConclusionForTest(t, ctx.db, sourceID, model.DebateVoteYes)
	relation := insertRelationForTest(t, ctx.db, sourceID, targetID, model.DebateRelationSupport, *target.CurrentRevisionID)
	require.NoError(t, ctx.db.Model(&relation).Update("status", model.DebateRelationStale).Error)
	locked := captureLockedDebateIDs(t, ctx.db)

	_, err := ctx.service.ReconfirmReference(ctx.editor, targetID, relation.ID, ReconfirmReferenceRequest{
		BaseRevisionID: *target.CurrentRevisionID, EditSummary: "reconfirm",
	})
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{sourceID, targetID}, *locked)
}

func TestProtectionMutationsLockDebate(t *testing.T) {
	ctx := newDebateTestContext(t)
	created := createDebateForTest(t, ctx, "Protected", "body")

	locked := captureLockedDebateIDs(t, ctx.db)
	require.NoError(t, ctx.service.SetProtection(ctx.admin, created.ID, ProtectionRequest{ProtectionLevel: "full"}))
	require.Equal(t, []uuid.UUID{created.ID}, *locked)

	locked = captureLockedDebateIDs(t, ctx.db)
	require.NoError(t, ctx.service.DeleteProtection(ctx.admin, created.ID))
	require.Equal(t, []uuid.UUID{created.ID}, *locked)
}

func TestRevertAndReconfirmRejectMissingBaseRevision(t *testing.T) {
	ctx := newDebateTestContext(t)
	created := createDebateForTest(t, ctx, "Topic", "body")
	revision, err := ctx.service.GetRevision(created.ID, *created.CurrentRevisionID)
	require.NoError(t, err)

	_, err = ctx.service.RevertRevision(ctx.editor, created.ID, revision.ID, RevertRevisionRequest{EditSummary: "revert"})
	requireAppError(t, err, "validation.invalid_request", 400)
	_, err = ctx.service.ReconfirmReference(ctx.editor, created.ID, uuid.New(), ReconfirmReferenceRequest{EditSummary: "reconfirm"})
	requireAppError(t, err, "validation.invalid_request", 400)
}

func TestArchiveMakesActiveOutboundRelationsUnavailable(t *testing.T) {
	ctx := newDebateTestContext(t)
	source := createDebateForTest(t, ctx, "Source", "source")
	target := createDebateForTest(t, ctx, "Target", "target")
	setConclusionForTest(t, ctx.db, source.ID, model.DebateVoteYes)
	relation := insertRelationForTest(t, ctx.db, source.ID, target.ID, model.DebateRelationSupport, *target.CurrentRevisionID)

	_, err := ctx.service.ArchiveDebate(ctx.admin, source.ID)
	require.NoError(t, err)
	var stored model.DebateRelation
	require.NoError(t, ctx.db.First(&stored, "id = ?", relation.ID).Error)
	require.Equal(t, model.DebateRelationUnavailable, stored.Status)
}

func TestRevisionListReadDiffAndRevert(t *testing.T) {
	ctx := newDebateTestContext(t)
	created := createDebateForTest(t, ctx, "One", "Body 1")
	second, err := ctx.service.SaveWiki(ctx.editor, created.ID, SaveWikiRequest{Title: "Two", Description: "summary 2", Content: "Body 2", Tags: []string{"two"}, EditSummary: "second", BaseRevisionID: *created.CurrentRevisionID})
	require.NoError(t, err)

	revisions, err := ctx.service.ListRevisions(created.ID)
	require.NoError(t, err)
	require.Len(t, revisions, 2)
	one, err := ctx.service.GetRevision(created.ID, revisions[1].ID)
	require.NoError(t, err)
	require.Equal(t, "One", one.Snapshot.Title)
	diff, err := ctx.service.DiffRevisions(created.ID, revisions[0].ID, revisions[1].ID)
	require.NoError(t, err)
	require.True(t, diff.Changes["title"].Changed)
	require.True(t, diff.Changes["description"].Changed)
	require.True(t, diff.Changes["content"].Changed)
	require.True(t, diff.Changes["tags"].Changed)

	reverted, err := ctx.service.RevertRevision(ctx.editor, created.ID, revisions[1].ID, RevertRevisionRequest{BaseRevisionID: *second.CurrentRevisionID, EditSummary: "restore"})
	require.NoError(t, err)
	require.Equal(t, "One", reverted.Title)
	current, err := ctx.service.GetRevision(created.ID, *reverted.CurrentRevisionID)
	require.NoError(t, err)
	require.Equal(t, 3, current.VersionNumber)
	require.Equal(t, "revert", current.EditType)
}

func TestDebateReferencesProjectRelationsRejectConflictAndCycle(t *testing.T) {
	ctx := newDebateTestContext(t)
	a := createDebateForTest(t, ctx, "A", "A")
	b := createDebateForTest(t, ctx, "B", "B")
	setConclusionForTest(t, ctx.db, a.ID, model.DebateVoteYes)
	setConclusionForTest(t, ctx.db, b.ID, model.DebateVoteNo)

	refB := "@debate:" + b.ID.String() + ":support"
	a2, err := ctx.service.SaveWiki(ctx.editor, a.ID, SaveWikiRequest{Title: "A", Description: "summary", Content: refB + " and " + refB, EditSummary: "cite B twice", BaseRevisionID: *a.CurrentRevisionID})
	require.NoError(t, err)
	require.Len(t, a2.References, 2)
	var relations []model.DebateRelation
	require.NoError(t, ctx.db.Find(&relations).Error)
	require.Len(t, relations, 1)
	require.Equal(t, b.ID, relations[0].SourceDebateID)
	require.Equal(t, a.ID, relations[0].TargetDebateID)
	revision, err := ctx.service.GetRevision(a.ID, *a2.CurrentRevisionID)
	require.NoError(t, err)
	require.Len(t, revision.References, 2)
	require.Equal(t, "B", revision.References[0].Title)

	_, err = ctx.service.SaveWiki(ctx.editor, a.ID, SaveWikiRequest{Title: "A", Content: refB + " @debate:" + b.ID.String() + ":oppose", EditSummary: "conflict", BaseRevisionID: *a2.CurrentRevisionID})
	requireAppError(t, err, "debate.reference_conflict", 409)

	_, err = ctx.service.SaveWiki(ctx.editor, b.ID, SaveWikiRequest{Title: "B", Content: "@debate:" + a.ID.String() + ":support", EditSummary: "cycle", BaseRevisionID: *b.CurrentRevisionID})
	var appErr *apperr.AppError
	require.ErrorAs(t, err, &appErr)
	require.Equal(t, "debate.reference_cycle", appErr.Code)
	require.NotEmpty(t, appErr.Details["path"])
}

func TestSaveWikiRollsBackRevisionDebateAndRelationsWhenReferenceSnapshotFails(t *testing.T) {
	ctx := newDebateTestContext(t)
	oldSource := createDebateForTest(t, ctx, "Old source", "old")
	newSource := createDebateForTest(t, ctx, "New source", "new")
	setConclusionForTest(t, ctx.db, oldSource.ID, model.DebateVoteYes)
	setConclusionForTest(t, ctx.db, newSource.ID, model.DebateVoteNo)
	target := createDebateForTest(t, ctx, "Target", "body")
	oldRaw := "@debate:" + oldSource.ID.String() + ":support"
	before, err := ctx.service.SaveWiki(ctx.editor, target.ID, SaveWikiRequest{Title: "Before", Content: oldRaw, EditSummary: "old ref", BaseRevisionID: *target.CurrentRevisionID})
	require.NoError(t, err)
	require.Len(t, before.References, 1)

	injected := errors.New("injected reference snapshot failure")
	callback := "test:fail-debate-reference-create"
	require.NoError(t, ctx.db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "debate_revision_references" {
			tx.AddError(injected)
		}
	}))
	t.Cleanup(func() { _ = ctx.db.Callback().Create().Remove(callback) })
	newRaw := "@debate:" + newSource.ID.String() + ":oppose"
	_, err = ctx.service.SaveWiki(ctx.editor, target.ID, SaveWikiRequest{Title: "After", Content: newRaw, EditSummary: "new ref", BaseRevisionID: *before.CurrentRevisionID})
	require.ErrorIs(t, err, injected)
	require.NoError(t, ctx.db.Callback().Create().Remove(callback))

	var stored model.Debate
	require.NoError(t, ctx.db.First(&stored, "id = ?", target.ID).Error)
	require.Equal(t, "Before", stored.Title)
	require.Equal(t, oldRaw, stored.Content)
	require.Equal(t, before.CurrentRevisionID, stored.CurrentRevisionID)
	var revisions []model.Revision
	require.NoError(t, ctx.db.Where("content_type = ? AND content_id = ?", debateContentType, target.ID).Order("version_number").Find(&revisions).Error)
	require.Len(t, revisions, 2)
	require.True(t, revisions[1].IsCurrent)
	var refs []model.DebateRevisionReference
	require.NoError(t, ctx.db.Find(&refs).Error)
	require.Len(t, refs, 1)
	require.Equal(t, oldSource.ID, refs[0].ResourceID)
	var relations []model.DebateRelation
	require.NoError(t, ctx.db.Where("target_debate_id = ?", target.ID).Find(&relations).Error)
	require.Len(t, relations, 1)
	require.Equal(t, oldSource.ID, relations[0].SourceDebateID)
	require.Equal(t, *before.CurrentRevisionID, relations[0].TargetRevisionID)
}

func TestStaleReferencesCanBeInheritedAndReconfirmed(t *testing.T) {
	ctx := newDebateTestContext(t)
	source := createDebateForTest(t, ctx, "Source", "source")
	target := createDebateForTest(t, ctx, "Target", "target")
	firstEvent := setConclusionForTest(t, ctx.db, source.ID, model.DebateVoteYes)
	raw := "@debate:" + source.ID.String() + ":support"
	target2, err := ctx.service.SaveWiki(ctx.editor, target.ID, SaveWikiRequest{Title: "Target", Content: raw, EditSummary: "cite", BaseRevisionID: *target.CurrentRevisionID})
	require.NoError(t, err)
	require.Len(t, target2.References, 1)
	relationID := *target2.References[0].RelationID
	require.NoError(t, ctx.db.Model(&model.DebateRelation{}).Where("id = ?", relationID).Update("status", model.DebateRelationStale).Error)
	require.NoError(t, ctx.db.Model(&model.Debate{}).Where("id = ?", source.ID).Update("status", model.DebateStatusArchived).Error)

	inherited, err := ctx.service.SaveWiki(ctx.editor, target.ID, SaveWikiRequest{Title: "Target updated", Content: raw, EditSummary: "copy stale", BaseRevisionID: *target2.CurrentRevisionID})
	require.NoError(t, err)
	require.Equal(t, model.DebateRelationStale, inherited.References[0].State)
	_, err = ctx.service.SaveWiki(ctx.editor, target.ID, SaveWikiRequest{Title: "Target", Content: raw + " " + raw, EditSummary: "new invalid", BaseRevisionID: *inherited.CurrentRevisionID})
	requireAppError(t, err, "debate.reference_unavailable", 400)

	require.NoError(t, ctx.db.Model(&model.Debate{}).Where("id = ?", source.ID).Update("status", model.DebateStatusActive).Error)
	latestEvent := setConclusionForTest(t, ctx.db, source.ID, model.DebateVoteNo)
	reconfirmed, err := ctx.service.ReconfirmReference(ctx.editor, target.ID, relationID, ReconfirmReferenceRequest{BaseRevisionID: *inherited.CurrentRevisionID, EditSummary: "refresh source"})
	require.NoError(t, err)
	require.NotEqual(t, inherited.CurrentRevisionID, reconfirmed.CurrentRevisionID)
	var relation model.DebateRelation
	require.NoError(t, ctx.db.First(&relation, "id = ?", relationID).Error)
	require.Equal(t, model.DebateRelationActive, relation.Status)
	require.Equal(t, latestEvent.ID, relation.SourceConclusionEventID)
	require.NotEqual(t, firstEvent.ID, relation.SourceConclusionEventID)
}

func TestGetDebateGraphTreeAndGraphViews(t *testing.T) {
	ctx := newDebateTestContext(t)
	root := createDebateForTest(t, ctx, "Root", "root")
	support := createDebateForTest(t, ctx, "Support", "support")
	oppose := createDebateForTest(t, ctx, "Oppose", "oppose")
	far := createDebateForTest(t, ctx, "Far", "far")
	for _, item := range []DebateDTO{support, oppose, far} {
		setConclusionForTest(t, ctx.db, item.ID, model.DebateVoteYes)
	}
	insertRelationForTest(t, ctx.db, support.ID, root.ID, model.DebateRelationSupport, *root.CurrentRevisionID)
	insertRelationForTest(t, ctx.db, oppose.ID, root.ID, model.DebateRelationOppose, *root.CurrentRevisionID)
	insertRelationForTest(t, ctx.db, far.ID, support.ID, model.DebateRelationSupport, *support.CurrentRevisionID)

	tree, err := ctx.service.GetDebateGraph(root.ID, "tree", 1)
	require.NoError(t, err)
	require.Len(t, tree.Nodes, 2)
	require.Len(t, tree.Relations, 1)
	require.Equal(t, []uuid.UUID{support.ID}, tree.ExpandableNodeIDs)
	graph, err := ctx.service.GetDebateGraph(root.ID, "graph", 1)
	require.NoError(t, err)
	require.Len(t, graph.Nodes, 3)
	require.Len(t, graph.Relations, 2)
}

func TestGetDebateGraphBoundsNodesAndDatabaseQueries(t *testing.T) {
	ctx := newDebateTestContext(t)
	root := createDebateForTest(t, ctx, "High degree root", "root")
	children := make([]model.Debate, maxDebateGraphNodes+5)
	for i := range children {
		children[i] = model.Debate{UserID: ctx.owner.ID, Title: fmt.Sprintf("Child %03d", i)}
	}
	require.NoError(t, ctx.db.Create(&children).Error)
	relations := make([]model.DebateRelation, 0, len(children))
	for _, child := range children {
		relations = append(relations, model.DebateRelation{
			SourceDebateID: child.ID, TargetDebateID: root.ID, Stance: model.DebateRelationSupport,
			TargetRevisionID: uuid.New(), SourceConclusionEventID: uuid.New(), Status: model.DebateRelationActive,
		})
	}
	require.NoError(t, ctx.db.Create(&relations).Error)

	var queryCount atomic.Int64
	callbackName := "test:debate-graph-query-count-" + uuid.NewString()
	require.NoError(t, ctx.db.Callback().Query().Before("gorm:query").Register(callbackName, func(*gorm.DB) {
		queryCount.Add(1)
	}))
	t.Cleanup(func() { _ = ctx.db.Callback().Query().Remove(callbackName) })

	graph, err := ctx.service.GetDebateGraph(root.ID, "graph", 2)
	require.NoError(t, err)
	require.Len(t, graph.Nodes, maxDebateGraphNodes)
	require.Len(t, graph.Relations, maxDebateGraphNodes-1)
	require.True(t, graph.HasMore)
	require.LessOrEqual(t, queryCount.Load(), int64(12), "graph queries should be bounded by depth, not degree")

	queryCount.Store(0)
	second, err := ctx.service.GetDebateGraph(root.ID, "graph", 2)
	require.NoError(t, err)
	for i := range graph.Nodes {
		require.Equal(t, graph.Nodes[i].ID, second.Nodes[i].ID)
	}
	for i := range graph.Relations {
		require.Equal(t, graph.Relations[i].ID, second.Relations[i].ID)
	}
}

func setConclusionForTest(t *testing.T, db *gorm.DB, debateID uuid.UUID, direction string) model.DebateConclusionEvent {
	t.Helper()
	event := model.DebateConclusionEvent{DebateID: debateID, Direction: direction, YesVotes: 8, NoVotes: 2, TotalVotes: 10}
	require.NoError(t, db.Create(&event).Error)
	require.NoError(t, db.Model(&model.Debate{}).Where("id = ?", debateID).Updates(map[string]any{"conclusion_type": direction, "current_conclusion_event_id": event.ID}).Error)
	return event
}

func insertRelationForTest(t *testing.T, db *gorm.DB, sourceID, targetID uuid.UUID, stance string, revisionID uuid.UUID) model.DebateRelation {
	t.Helper()
	var source model.Debate
	require.NoError(t, db.First(&source, "id = ?", sourceID).Error)
	relation := model.DebateRelation{SourceDebateID: sourceID, TargetDebateID: targetID, Stance: stance, TargetRevisionID: revisionID, SourceConclusionEventID: *source.CurrentConclusionEventID, Status: model.DebateRelationActive}
	require.NoError(t, db.Create(&relation).Error)
	return relation
}

func requireAppError(t *testing.T, err error, code string, status int) {
	t.Helper()
	require.Error(t, err)
	var appErr *apperr.AppError
	require.True(t, errors.As(err, &appErr))
	require.Equal(t, code, appErr.Code)
	require.Equal(t, status, appErr.HTTPStatus)
}

func seedDebateWithID(t *testing.T, ctx debateTestContext, id uuid.UUID, title string) DebateDTO {
	t.Helper()
	debate := model.Debate{Base: model.Base{ID: id}, UserID: ctx.owner.ID, Title: title, Content: title, Status: model.DebateStatusActive}
	require.NoError(t, ctx.db.Create(&debate).Error)
	snapshot, err := json.Marshal(DebateSnapshot{Title: title, Content: title, Tags: []string{}})
	require.NoError(t, err)
	revision := model.Revision{ContentType: debateContentType, ContentID: debate.ID, VersionNumber: 1, ContentSnapshot: snapshot, EditorID: ctx.owner.ID, EditSummary: "Created", EditType: "creation", Status: "approved", IsCurrent: true}
	require.NoError(t, ctx.db.Create(&revision).Error)
	require.NoError(t, ctx.db.Model(&debate).Update("current_revision_id", revision.ID).Error)
	debate.CurrentRevisionID = &revision.ID
	return DebateDTO{Debate: debate}
}

func captureLockedDebateIDs(t *testing.T, db *gorm.DB) *[]uuid.UUID {
	t.Helper()
	locked := []uuid.UUID{}
	callback := "test:capture_locked_debates:" + uuid.NewString()
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Clauses["FOR"]; !ok {
			return
		}
		if debate, ok := tx.Statement.Dest.(*model.Debate); ok && debate.ID != uuid.Nil {
			locked = append(locked, debate.ID)
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove(callback) })
	return &locked
}

func TestDebateContentCitationsAndValidation(t *testing.T) {
	ctx := newDebateTestContext(t)
	prior := createDebateForTest(t, ctx, "前置命题", "先决内容")
	setConclusionForTest(t, ctx.db, prior.ID, model.DebateVoteYes)

	publishedAt := time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)
	feed := model.FeedSource{SourceType: "external_rss", Provider: "rss", Hash: "debate-feed-hash", Title: "Tech Daily"}
	require.NoError(t, ctx.db.Create(&feed).Error)
	article := model.FeedItem{
		FeedSourceID: feed.ID,
		GUID:         "debate-article-guid",
		Title:        "核心报告",
		Summary:      "<p>摘要正文</p>",
		PublishedAt:  publishedAt,
		FetchedAt:    publishedAt,
	}
	require.NoError(t, ctx.db.Create(&article).Error)
	articleRaw := "@article:" + article.ID.String()
	debateRaw := "@debate:" + prior.ID.String() + ":support"
	content := "依据 " + articleRaw + " 并支持 " + debateRaw

	created := createDebateForTest(t, ctx, "引用检验辩题", content)
	require.Len(t, created.References, 2)
	require.Equal(t, "article", created.References[0].Target.Type)
	require.Nil(t, created.References[0].Relation)
	require.True(t, created.References[0].Target.Available)
	require.Equal(t, "核心报告", created.References[0].Target.Label)
	require.Equal(t, "摘要正文", created.References[0].Target.Excerpt)
	require.Equal(t, "Tech Daily", created.References[0].Target.SourceName)
	require.NotNil(t, created.References[0].Target.PublishedAt)

	require.Equal(t, "debate", created.References[1].Target.Type)
	require.NotNil(t, created.References[1].Relation)
	require.Equal(t, model.DebateRelationSupport, created.References[1].Relation.Stance)

	rev, err := ctx.service.GetRevision(created.ID, *created.CurrentRevisionID)
	require.NoError(t, err)
	require.Len(t, rev.References, 2)
	require.Equal(t, "article", rev.References[0].Target.Type)
	require.Nil(t, rev.References[0].Relation)
	require.Equal(t, "核心报告", rev.References[0].Target.Label)

	relationID := rev.References[1].Relation.ID
	require.NoError(t, ctx.db.Model(&model.DebateRelation{}).Where("id = ?", relationID).Update("status", model.DebateRelationStale).Error)
	setConclusionForTest(t, ctx.db, prior.ID, model.DebateVoteNo)
	reconfirmed, err := ctx.service.ReconfirmReference(ctx.editor, created.ID, relationID, ReconfirmReferenceRequest{
		BaseRevisionID: *created.CurrentRevisionID,
		EditSummary:    "reconfirm with citation",
	})
	require.NoError(t, err)
	require.Len(t, reconfirmed.References, 2)
	require.Equal(t, "article", reconfirmed.References[0].Target.Type)
	require.Nil(t, reconfirmed.References[0].Relation)
	require.Equal(t, model.DebateRelationActive, reconfirmed.References[1].Relation.State)

	require.NoError(t, ctx.db.Delete(&model.FeedItem{}, "id = ?", article.ID).Error)
	afterDelete, err := ctx.service.GetDebate(created.ID)
	require.NoError(t, err)
	require.Len(t, afterDelete.References, 2)
	require.Equal(t, "article", afterDelete.References[0].Target.Type)
	require.False(t, afterDelete.References[0].Target.Available)

	edited, err := ctx.service.SaveWiki(ctx.editor, created.ID, SaveWikiRequest{
		Title:          "引用检验辩题",
		Description:    "summary",
		Content:        content + "（保留失效引用）",
		Tags:           []string{"tag"},
		BaseRevisionID: *reconfirmed.CurrentRevisionID,
		EditSummary:    "keep unavailable article ref",
	})
	require.NoError(t, err)
	require.Len(t, edited.References, 2)
	require.False(t, edited.References[0].Target.Available)

	reverted, err := ctx.service.RevertRevision(ctx.editor, created.ID, *created.CurrentRevisionID, RevertRevisionRequest{
		BaseRevisionID: *edited.CurrentRevisionID,
		EditSummary:    "revert to v1",
	})
	require.NoError(t, err)
	require.Len(t, reverted.References, 2)
	require.False(t, reverted.References[0].Target.Available)

	_, err = ctx.service.CreateDebate(ctx.owner, CreateDebateRequest{
		Title:   "缺失引用",
		Content: "@article:" + uuid.NewString(),
	})
	requireAppError(t, err, "debate.reference_unavailable", 400)

	otherArticle := model.FeedItem{
		FeedSourceID: feed.ID,
		GUID:         "debate-title-article",
		Title:        "标题检验文章",
		PublishedAt:  publishedAt,
		FetchedAt:    publishedAt,
	}
	require.NoError(t, ctx.db.Create(&otherArticle).Error)
	_, err = ctx.service.CreateDebate(ctx.owner, CreateDebateRequest{
		Title:   "禁止在标题引用 @article:" + otherArticle.ID.String(),
		Content: "正文无引用",
	})
	requireAppError(t, err, "debate.title_reference", 400)

	plain, err := ctx.service.CreateDebate(ctx.owner, CreateDebateRequest{
		Title:   "纯背景引用",
		Content: "@debate:" + prior.ID.String(),
	})
	require.NoError(t, err)
	require.Len(t, plain.References, 1)
	require.Nil(t, plain.References[0].Relation)
	require.Equal(t, "debate", plain.References[0].Target.Type)
	require.True(t, plain.References[0].Target.Available)
	graph, err := ctx.service.GetDebateGraph(plain.ID, "graph", 1)
	require.NoError(t, err)
	require.Empty(t, graph.Relations)

	_, err = ctx.service.CreateDebate(ctx.owner, CreateDebateRequest{
		Title:   "无效立场",
		Content: "@debate:" + prior.ID.String() + ":neutral",
	})
	requireAppError(t, err, "debate.reference_invalid", 400)
}

func TestBareDebateReferenceRejectsSelfAndArchivedDebate(t *testing.T) {
	ctx := newDebateTestContext(t)
	self := createDebateForTest(t, ctx, "Self", "Body")
	archived := createDebateForTest(t, ctx, "Archived", "Body")
	require.NoError(t, ctx.db.Model(&model.Debate{}).Where("id = ?", archived.ID).Update("status", model.DebateStatusArchived).Error)

	_, err := ctx.service.SaveWiki(ctx.owner, self.ID, SaveWikiRequest{
		Title:          self.Title,
		Description:    self.Description,
		Content:        "@debate:" + self.ID.String(),
		Tags:           self.Tags,
		EditSummary:    "self ref",
		BaseRevisionID: *self.CurrentRevisionID,
	})
	requireAppError(t, err, "debate.reference_self", 400)

	_, err = ctx.service.CreateDebate(ctx.owner, CreateDebateRequest{
		Title:   "Archived Bare Ref",
		Content: "@debate:" + archived.ID.String(),
	})
	requireAppError(t, err, "debate.reference_unavailable", 400)
}

func TestDebateDetailAndListIncludeStructuredStats(t *testing.T) {
	ctx := newDebateTestContext(t)
	require.NoError(t, ctx.db.AutoMigrate(&model.DebateEntry{}, &model.DebateEvidenceVote{}, &model.DebateChallenge{}))
	d1 := createDebateForTest(t, ctx, "With Stats", "Body 1")
	d2 := createDebateForTest(t, ctx, "Empty Stats", "Body 2")

	entries := []model.DebateEntry{
		{DebateID: d1.ID, UserID: ctx.owner.ID, EntryType: model.DebateEntryTypeClaim, Stance: model.DebateEntryStanceSupport, Content: "Claim 1", Status: model.DebateEntryStatusActive},
		{DebateID: d1.ID, UserID: ctx.owner.ID, EntryType: model.DebateEntryTypeClaim, Stance: model.DebateEntryStanceOppose, Content: "Claim 2", Status: model.DebateEntryStatusActive},
		{DebateID: d1.ID, UserID: ctx.owner.ID, EntryType: model.DebateEntryTypeEvidence, Stance: model.DebateEntryStanceSupport, Content: "Ev active 1", Status: model.DebateEntryStatusActive},
		{DebateID: d1.ID, UserID: ctx.owner.ID, EntryType: model.DebateEntryTypeEvidence, Stance: model.DebateEntryStanceOppose, Content: "Ev active 2", Status: model.DebateEntryStatusActive},
		{DebateID: d1.ID, UserID: ctx.owner.ID, EntryType: model.DebateEntryTypeEvidence, Stance: model.DebateEntryStanceSupport, Content: "Ev rejected", Status: model.DebateEntryStatusRejected},
		{DebateID: d1.ID, UserID: ctx.owner.ID, EntryType: model.DebateEntryTypeRebuttal, Stance: model.DebateEntryStanceOppose, Content: "Rebuttal 1", Status: model.DebateEntryStatusActive},
	}
	require.NoError(t, ctx.db.Create(&entries).Error)
	evVote := model.DebateEvidenceVote{DebateID: d1.ID, UserID: ctx.owner.ID, Rating: model.DebateEvidenceRatingSufficient}
	require.NoError(t, ctx.db.Create(&evVote).Error)

	detail, err := ctx.service.GetDebate(d1.ID)
	require.NoError(t, err)
	require.NotNil(t, detail.Stats)
	require.Equal(t, 2, detail.Stats.ClaimCount)
	require.Equal(t, 2, detail.Stats.ActiveEvidenceCount)
	require.Equal(t, 1, detail.Stats.RebuttalCount)
	require.Equal(t, 1, detail.Stats.EvidenceSufficient)
	require.False(t, detail.Stats.EvidenceWeak)

	rawList, _, err := ctx.service.ListDebates(ListDebatesQuery{Page: 1, PageSize: 20})
	require.NoError(t, err)
	dtoItems := make([]DebateListItemDTO, len(rawList))
	for i := range rawList {
		dtoItems[i] = DebateListItemDTO{Debate: rawList[i]}
	}
	list, err := ctx.service.AttachListStats(dtoItems)
	require.NoError(t, err)
	byID := make(map[uuid.UUID]DebateListItemDTO, len(list))
	for _, item := range list {
		byID[item.ID] = item
	}
	require.NotNil(t, byID[d1.ID].Stats)
	require.Equal(t, 2, byID[d1.ID].Stats.ActiveEvidenceCount)
	require.False(t, byID[d1.ID].Stats.EvidenceWeak)
	require.NotNil(t, byID[d2.ID].Stats)
	require.Equal(t, 0, byID[d2.ID].Stats.ClaimCount)
	require.Equal(t, 0, byID[d2.ID].Stats.ActiveEvidenceCount)
	require.True(t, byID[d2.ID].Stats.EvidenceWeak)
}
