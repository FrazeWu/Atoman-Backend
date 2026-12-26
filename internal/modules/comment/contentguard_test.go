package comment

import (
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"testing"

	"atoman/internal/platform/contentguard/guardtest"

	"github.com/stretchr/testify/require"
)

func TestCreateBlocksAndFlagsByContentGuard(t *testing.T) {
	ctx := newCommentTestContext(t, TargetKindBlogPost, 0)
	guardtest.Install(t, ctx.db)

	_, err := ctx.service.Create(ctx.users[0], ctx.target, CreateCommentInput{Content: "x blockword"})
	require.Error(t, err)

	created, err := ctx.service.Create(ctx.users[0], ctx.target, CreateCommentInput{Content: "x reviewword"})
	require.NoError(t, err)
	flags := guardtest.Flags(t, ctx.db, "comment")
	require.Len(t, flags, 1)
	require.Equal(t, created.ID, flags[0].TargetID)
}

func TestWeightedAutoFoldUsesReporterReputation(t *testing.T) {
	t.Setenv("MODERATION_WEIGHTED_AUTOHIDE", "1")
	ctx := newCommentTestContext(t, TargetKindBlogPost, 0)
	comment := ctx.create(t, 0, "report me", nil)
	status := func() string {
		var entry model.CommentEntry
		require.NoError(t, ctx.db.First(&entry, "id = ?", comment.ID).Error)
		return entry.Status
	}
	report := func(reporter authctx.CurrentUser) {
		require.NoError(t, ctx.service.Report(reporter, comment.ID, ReportInput{Reason: ReportReasonSpam}))
	}

	// Four unrated reporters weigh 0.8, below the 2.0 threshold that replaces "4 people".
	for i := 0; i < 4; i++ {
		report(addCommentUser(t, ctx, authctx.RoleUser))
	}
	require.Equal(t, CommentStatusActive, status())

	now := time.Now()
	run := model.ReputationRun{Status: model.ReputationRunPublished, QualityAlgorithmVersion: "v", ContributionRuleVersion: "v", WeightAlgorithmVersion: "v", StartedAt: now, PublishedAt: &now}
	require.NoError(t, ctx.db.Create(&run).Error)
	var trusted []authctx.CurrentUser
	for i := 0; i < 2; i++ {
		u := addCommentUser(t, ctx, authctx.RoleUser)
		trusted = append(trusted, u)
		require.NoError(t, ctx.db.Create(&model.UserReputationSnapshot{RunID: run.ID, UserID: u.ID, QualityState: "active", Quality: 100, EvaluationWeight: 1.0}).Error)
	}
	report(trusted[0])
	require.Equal(t, CommentStatusActive, status(), "0.8 + 1.0 is still below 2.0")
	report(trusted[1])
	require.Equal(t, CommentStatusAutoFolded, status(), "0.8 + 2.0 crosses the threshold")
}
