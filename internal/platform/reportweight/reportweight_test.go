package reportweight

import (
	"context"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/testdb"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWeightsDefaultForUsersWithoutSnapshotAndUseLatestRun(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.ReputationRun{}, &model.UserReputationSnapshot{})
	ctx := context.Background()
	known, unknown := uuid.New(), uuid.New()

	// No run yet: everyone is the default weight.
	require.InDelta(t, 0.4, Sum(ctx, db, []uuid.UUID{known, unknown}), 1e-9)
	require.False(t, IsEstablished(ctx, db, known))

	now := time.Now()
	old, current := now.Add(-time.Hour), now
	oldRun := model.ReputationRun{Status: model.ReputationRunPublished, QualityAlgorithmVersion: "v", ContributionRuleVersion: "v", WeightAlgorithmVersion: "v", StartedAt: old, PublishedAt: &old}
	newRun := model.ReputationRun{Status: model.ReputationRunPublished, QualityAlgorithmVersion: "v", ContributionRuleVersion: "v", WeightAlgorithmVersion: "v", StartedAt: current, PublishedAt: &current}
	require.NoError(t, db.Create(&oldRun).Error)
	require.NoError(t, db.Create(&newRun).Error)
	require.NoError(t, db.Create(&model.UserReputationSnapshot{RunID: oldRun.ID, UserID: known, QualityState: "active", Quality: 10, EvaluationWeight: 0.1}).Error)
	require.NoError(t, db.Create(&model.UserReputationSnapshot{RunID: newRun.ID, UserID: known, QualityState: "active", Quality: 70, EvaluationWeight: 0.7}).Error)

	w := Weights(ctx, db, []uuid.UUID{known, unknown})
	require.InDelta(t, 0.7, w[known], 1e-9)
	require.InDelta(t, DefaultWeight, w[unknown], 1e-9)
	require.True(t, IsEstablished(ctx, db, known))
	require.False(t, IsEstablished(ctx, db, unknown))
	require.InDelta(t, 0.9, Sum(ctx, db, []uuid.UUID{known, unknown, known}), 1e-9, "duplicates count once")
}

func TestWeightsFallBackWhenTablesAreMissing(t *testing.T) {
	db := testdb.Open(t)
	id := uuid.New()
	require.InDelta(t, DefaultWeight, Weights(context.Background(), db, []uuid.UUID{id})[id], 1e-9)
}

func TestParseIDsSkipsMalformedEntries(t *testing.T) {
	id := uuid.New()
	require.Equal(t, []uuid.UUID{id}, ParseIDs("nope, "+id.String()))
	require.Empty(t, ParseIDs(""))
}
