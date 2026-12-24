package debate_voting

import (
	"testing"

	"atoman/internal/model"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func conclusionNotifications(t *testing.T, ctx votingTestContext, recipient uuid.UUID) []model.Notification {
	t.Helper()
	var items []model.Notification
	require.NoError(t, ctx.db.Where("recipient_id = ? AND type = ?", recipient, notificationTypeConclusion).Order("created_at ASC").Find(&items).Error)
	return items
}

func voteUntilConclusion(t *testing.T, ctx votingTestContext, direction string, voters int) {
	t.Helper()
	for index := 0; index < voters; index++ {
		_, err := ctx.service.SetVote(ctx.users[index], ctx.debate.ID, direction)
		require.NoError(t, err)
	}
}

func TestConclusionChangeNotifiesFollowersAndPublishesAfterCommit(t *testing.T) {
	ctx := newVotingTestContext(t, 10)
	follower := ctx.users[9]
	require.NoError(t, ctx.db.Create(&model.DebateFollow{UserID: follower.ID, DebateID: ctx.debate.ID}).Error)
	var published []model.Notification
	ctx.service.SetNotificationPublisher(func(recipient uuid.UUID, n *model.Notification) {
		require.Equal(t, recipient, n.RecipientID)
		published = append(published, *n)
	})

	voteUntilConclusion(t, ctx, model.DebateVoteYes, 9)

	var debate model.Debate
	require.NoError(t, ctx.db.First(&debate, "id = ?", ctx.debate.ID).Error)
	require.Equal(t, model.DebateVoteYes, debate.ConclusionType)
	items := conclusionNotifications(t, ctx, follower.ID)
	require.Len(t, items, 1)
	require.Equal(t, "debate_conclusion", items[0].SourceType)
	require.Equal(t, *debate.CurrentConclusionEventID, items[0].SourceID)
	require.Nil(t, items[0].ActorID)
	require.Equal(t, model.DebateVoteYes, items[0].Meta["direction"])
	require.Equal(t, "Vote", items[0].Meta["debate_title"])
	require.Len(t, published, 1)
	require.Equal(t, follower.ID, published[0].RecipientID)
}

func TestConclusionReversalCreatesASecondNotification(t *testing.T) {
	ctx := newVotingTestContext(t, 10)
	follower := ctx.users[9]
	require.NoError(t, ctx.db.Create(&model.DebateFollow{UserID: follower.ID, DebateID: ctx.debate.ID}).Error)

	voteUntilConclusion(t, ctx, model.DebateVoteYes, 8)
	for index := 0; index < 8; index++ {
		_, err := ctx.service.SetVote(ctx.users[index], ctx.debate.ID, model.DebateVoteNo)
		require.NoError(t, err)
	}

	items := conclusionNotifications(t, ctx, follower.ID)
	require.Len(t, items, 2)
	require.Equal(t, model.DebateVoteYes, items[0].Meta["direction"])
	require.Equal(t, model.DebateVoteNo, items[1].Meta["direction"])
}

func TestVotesWithoutAConclusionChangeNotifyNobody(t *testing.T) {
	ctx := newVotingTestContext(t, 10)
	follower := ctx.users[9]
	require.NoError(t, ctx.db.Create(&model.DebateFollow{UserID: follower.ID, DebateID: ctx.debate.ID}).Error)

	voteUntilConclusion(t, ctx, model.DebateVoteYes, 2)
	require.Empty(t, conclusionNotifications(t, ctx, follower.ID))
}

func TestMutedFollowerIsNotNotifiedOfConclusion(t *testing.T) {
	ctx := newVotingTestContext(t, 10)
	follower := ctx.users[9]
	require.NoError(t, ctx.db.Create(&model.DebateFollow{UserID: follower.ID, DebateID: ctx.debate.ID}).Error)
	require.NoError(t, ctx.db.Create(&model.NotificationMute{UserID: follower.ID, SourceType: "debate", SourceID: ctx.debate.ID}).Error)

	voteUntilConclusion(t, ctx, model.DebateVoteYes, 9)
	require.Empty(t, conclusionNotifications(t, ctx, follower.ID))
}
