package shortnote

import (
	"testing"

	"atoman/internal/model"
	"atoman/internal/platform/contentguard/guardtest"

	"github.com/stretchr/testify/require"
)

func TestCreateBlocksAndFlagsByContentGuard(t *testing.T) {
	service, db, user := newShortNoteHTTPTestService(t)
	guardtest.Install(t, db)

	_, err := service.Create(user, noteInput{Content: "hello blockword"})
	require.Error(t, err)
	var count int64
	require.NoError(t, db.Model(&model.ShortNote{}).Count(&count).Error)
	require.Zero(t, count)

	note, err := service.Create(user, noteInput{Content: "hello reviewword"})
	require.NoError(t, err)
	flags := guardtest.Flags(t, db, "short_note")
	require.Len(t, flags, 1)
	require.Equal(t, note.ID, flags[0].TargetID)
	require.Equal(t, "pending", flags[0].Status)
}
