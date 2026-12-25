package moderation

import (
	"context"
	"testing"

	"atoman/internal/model"
	"atoman/internal/testdb"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestAutoFlagSourceGroupsAndResolvesAllFlagsOnATarget(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.ContentGuardRule{}, &model.ContentGuardFlag{})
	admin, users := makeUsers(t, db)
	target, other := uuid.New(), uuid.New()
	rule := uuid.New()
	for _, id := range []uuid.UUID{target, target, other} {
		require.NoError(t, db.Create(&model.ContentGuardFlag{
			Scope: "forum", TargetType: "topic", TargetID: id, RuleID: rule, UserID: users[1].UUID, Snapshot: "snap", Status: "pending",
		}).Error)
	}
	source := NewAutoFlagSource(db)
	ctx := context.Background()

	items, err := source.ListPending(ctx, Filter{Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, AutoKeywordReason, items[0].TopReason)
	n, err := source.CountPending(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)

	var reportID uuid.UUID
	for _, it := range items {
		if it.TargetID == target {
			reportID = it.ReportID
		}
	}
	require.Error(t, source.Resolve(ctx, admin, reportID, ResolveInput{Action: ActionHide}))
	require.NoError(t, source.Resolve(ctx, admin, reportID, ResolveInput{Action: ActionUphold, Reason: "ok"}))

	var upheld int64
	require.NoError(t, db.Model(&model.ContentGuardFlag{}).Where("target_id = ? AND status = ?", target, "upheld").Count(&upheld).Error)
	require.EqualValues(t, 2, upheld)
	n, err = source.CountPending(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Error(t, source.Resolve(ctx, admin, reportID, ResolveInput{Action: ActionReject}))
}
