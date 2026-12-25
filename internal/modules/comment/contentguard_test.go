package comment

import (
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
