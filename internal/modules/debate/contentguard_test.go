package debate

import (
	"testing"

	"atoman/internal/model"
	"atoman/internal/platform/contentguard/guardtest"

	"github.com/stretchr/testify/require"
)

func TestCreateEntryBlocksAndFlagsByContentGuard(t *testing.T) {
	ctx := newStructuredDebateContext(t)
	guardtest.Install(t, ctx.db)
	topic := createDebateForTest(t, ctx, "Guarded", "Body")

	_, err := ctx.service.CreateEntry(ctx.owner, topic.ID, CreateDebateEntryRequest{
		EntryType: model.DebateEntryTypeClaim, Stance: model.DebateEntryStanceSupport, Title: "Claim", Content: "has blockword",
	})
	require.Error(t, err)

	entry, err := ctx.service.CreateEntry(ctx.owner, topic.ID, CreateDebateEntryRequest{
		EntryType: model.DebateEntryTypeClaim, Stance: model.DebateEntryStanceSupport, Title: "Claim", Content: "has reviewword",
	})
	require.NoError(t, err)
	flags := guardtest.Flags(t, ctx.db, "debate_entry")
	require.Len(t, flags, 1)
	require.Equal(t, entry.ID, flags[0].TargetID)
}
