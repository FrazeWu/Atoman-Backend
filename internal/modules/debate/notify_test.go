package debate

import (
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func debateNotifications(t *testing.T, ctx debateTestContext, recipient uuid.UUID, notificationType string) []model.Notification {
	t.Helper()
	var items []model.Notification
	require.NoError(t, ctx.db.Where("recipient_id = ? AND type = ?", recipient, notificationType).Order("created_at ASC").Find(&items).Error)
	return items
}

func createEvidenceForTest(t *testing.T, ctx debateTestContext, author authctx.CurrentUser, debateID uuid.UUID) DebateEntryDTO {
	t.Helper()
	person := seedReferencePerson(t, ctx, "Notify Person "+uuid.NewString())
	entry, err := ctx.service.CreateEntry(author, debateID, CreateDebateEntryRequest{
		EntryType: model.DebateEntryTypeEvidence,
		Stance:    model.DebateEntryStanceSupport,
		Content:   "Evidence @person:" + person.ID.String(),
	})
	require.NoError(t, err)
	return entry
}

func TestEntryNotifiesFollowersButNotTheAuthor(t *testing.T) {
	ctx := newStructuredDebateContext(t)
	topic := createDebateForTest(t, ctx, "Notify followers", "body")
	_, err := ctx.service.FollowDebate(ctx.admin, topic.ID)
	require.NoError(t, err)

	entry, err := ctx.service.CreateEntry(ctx.editor, topic.ID, claimRequest())
	require.NoError(t, err)

	ownerItems := debateNotifications(t, ctx, ctx.owner.ID, NotificationTypeEntry)
	require.Len(t, ownerItems, 1)
	require.Equal(t, ctx.editor.ID, *ownerItems[0].ActorID)
	require.Equal(t, "debate", ownerItems[0].SourceType)
	require.Equal(t, topic.ID, ownerItems[0].SourceID)
	require.Equal(t, "debate_progress:"+topic.ID.String(), ownerItems[0].AggregationKey)
	require.Equal(t, entry.ID.String(), ownerItems[0].Meta["last_entry_id"])
	require.Equal(t, "Notify followers", ownerItems[0].Meta["debate_title"])
	require.Len(t, debateNotifications(t, ctx, ctx.admin.ID, NotificationTypeEntry), 1)
	require.Empty(t, debateNotifications(t, ctx, ctx.editor.ID, NotificationTypeEntry), "author is not notified")
}

func TestEntryNotificationsAggregateIntoOneUnreadRow(t *testing.T) {
	ctx := newStructuredDebateContext(t)
	topic := createDebateForTest(t, ctx, "Aggregate", "body")

	for i := 0; i < 5; i++ {
		_, err := ctx.service.CreateEntry(ctx.editor, topic.ID, claimRequest())
		require.NoError(t, err)
	}
	items := debateNotifications(t, ctx, ctx.owner.ID, NotificationTypeEntry)
	require.Len(t, items, 1)
	require.EqualValues(t, 5, items[0].Meta["count"])
	require.Len(t, items[0].Meta["entries"], maxNotificationRecentItems)

	require.NoError(t, ctx.db.Model(&model.Notification{}).Where("id = ?", items[0].ID).Update("read_at", time.Now()).Error)
	_, err := ctx.service.CreateEntry(ctx.editor, topic.ID, claimRequest())
	require.NoError(t, err)
	items = debateNotifications(t, ctx, ctx.owner.ID, NotificationTypeEntry)
	require.Len(t, items, 2, "a new unread row starts after the previous one was read")
	require.EqualValues(t, 1, items[1].Meta["count"])
}

func TestMutedDebateAndUnfollowedUsersAreNotNotified(t *testing.T) {
	ctx := newStructuredDebateContext(t)
	topic := createDebateForTest(t, ctx, "Muted", "body")
	require.NoError(t, ctx.db.Create(&model.NotificationMute{UserID: ctx.owner.ID, SourceType: "debate", SourceID: topic.ID}).Error)

	_, err := ctx.service.CreateEntry(ctx.editor, topic.ID, claimRequest())
	require.NoError(t, err)
	require.Empty(t, debateNotifications(t, ctx, ctx.owner.ID, NotificationTypeEntry), "muted follower")

	require.NoError(t, ctx.db.Where("user_id = ?", ctx.owner.ID).Delete(&model.NotificationMute{}).Error)
	_, err = ctx.service.UnfollowDebate(ctx.owner, topic.ID)
	require.NoError(t, err)
	_, err = ctx.service.CreateEntry(ctx.editor, topic.ID, claimRequest())
	require.NoError(t, err)
	require.Empty(t, debateNotifications(t, ctx, ctx.owner.ID, NotificationTypeEntry), "unfollowed user")
}

func TestEntryNotificationsArePublishedAfterCommit(t *testing.T) {
	ctx := newStructuredDebateContext(t)
	topic := createDebateForTest(t, ctx, "Publish", "body")
	var published []model.Notification
	ctx.service.SetNotificationPublisher(func(recipient uuid.UUID, n *model.Notification) {
		require.Equal(t, recipient, n.RecipientID)
		published = append(published, *n)
	})

	_, err := ctx.service.CreateEntry(ctx.editor, topic.ID, claimRequest())
	require.NoError(t, err)

	require.Len(t, published, 1)
	require.Equal(t, ctx.owner.ID, published[0].RecipientID)
	require.Equal(t, NotificationTypeEntry, published[0].Type)
	require.NotNil(t, published[0].Actor, "actor is preloaded for the client")
}

func TestChallengeNotifiesTheChallengedEntryAuthorOnly(t *testing.T) {
	ctx := newStructuredDebateContext(t)
	topic := createDebateForTest(t, ctx, "Challenge", "body")
	evidenceParent := createEvidenceForTest(t, ctx, ctx.editor, topic.ID)

	challenge, err := ctx.service.CreateChallenge(ctx.admin, topic.ID, CreateChallengeRequest{
		TargetType: model.DebateChallengeTargetEntry,
		TargetID:   evidenceParent.ID,
		ReasonCode: model.DebateChallengeReasonMismatch,
		Rationale:  "does not match the cited source",
	})
	require.NoError(t, err)

	items := debateNotifications(t, ctx, ctx.editor.ID, NotificationTypeChallenge)
	require.Len(t, items, 1)
	require.Equal(t, "debate_challenge", items[0].SourceType)
	require.Equal(t, challenge.ID, items[0].SourceID)
	require.Equal(t, ctx.admin.ID, *items[0].ActorID)
	require.Equal(t, evidenceParent.ID.String(), items[0].Meta["target_id"])
	require.Empty(t, debateNotifications(t, ctx, ctx.owner.ID, NotificationTypeChallenge), "other followers are not told")
	require.Empty(t, debateNotifications(t, ctx, ctx.admin.ID, NotificationTypeChallenge))
}

func TestSelfChallengeCreatesNoNotification(t *testing.T) {
	ctx := newStructuredDebateContext(t)
	topic := createDebateForTest(t, ctx, "Self challenge", "body")
	entry := createEvidenceForTest(t, ctx, ctx.editor, topic.ID)

	_, err := ctx.service.CreateChallenge(ctx.editor, topic.ID, CreateChallengeRequest{
		TargetType: model.DebateChallengeTargetEntry,
		TargetID:   entry.ID,
		ReasonCode: model.DebateChallengeReasonOutdated,
		Rationale:  "my own claim is outdated",
	})
	require.NoError(t, err)
	require.Empty(t, debateNotifications(t, ctx, ctx.editor.ID, NotificationTypeChallenge))
}

func TestEvidenceCardKeepsSnapshotAfterTheCitedContentIsDeleted(t *testing.T) {
	ctx := newStructuredDebateContext(t)
	topic := createDebateForTest(t, ctx, "Snapshot debate", "body")
	person := seedReferencePerson(t, ctx, "Snapshot Person")
	entry, err := ctx.service.CreateEntry(ctx.editor, topic.ID, CreateDebateEntryRequest{
		EntryType: model.DebateEntryTypeEvidence,
		Stance:    model.DebateEntryStanceSupport,
		Content:   "Evidence @person:" + person.ID.String(),
	})
	require.NoError(t, err)

	live, err := ctx.service.loadSingleEntryDTO(topic.ID, entry.ID)
	require.NoError(t, err)
	require.Len(t, live.References, 1)
	require.Equal(t, "ok", live.References[0].Status)

	require.NoError(t, ctx.db.Delete(&model.TimelinePerson{}, "id = ?", person.ID).Error)
	after, err := ctx.service.loadSingleEntryDTO(topic.ID, entry.ID)
	require.NoError(t, err)
	require.Len(t, after.References, 1)
	card := after.References[0]
	require.False(t, card.Available)
	require.Equal(t, "deleted", card.Status)
	require.Equal(t, "Snapshot Person", card.Label, "the title saved when cited is still shown")
	require.NotNil(t, card.CitedAt)
}
