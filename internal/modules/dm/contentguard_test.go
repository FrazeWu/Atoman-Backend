package dm

import (
	"context"
	"testing"

	"atoman/internal/model"
	"atoman/internal/platform/contentguard/guardtest"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestSendBlocksFlagsAndLimitsNewAccountsByContentGuard(t *testing.T) {
	t.Setenv("CONTENTGUARD_NEW_ACCOUNT_DM_CONVERSATIONS_PER_DAY", "1")
	db := newDMPostgresDB(t)
	guardtest.Install(t, db)
	actor := createDMPostgresUser(t, db)
	service := NewService(NewRepo(db), nil, nil, nil)
	newRecipient := func() uuid.UUID {
		id := createDMPostgresUser(t, db)
		require.NoError(t, db.Create(&model.UserSettings{UserID: id, DMPermission: model.DMPermissionAnyone}).Error)
		return id
	}
	first, second := newRecipient(), newRecipient()
	send := func(to uuid.UUID, text string) (MessageDTO, error) {
		return service.SendToTarget(context.Background(), actor, TargetRef{Type: model.DMPartyUser, ID: to}, SendInput{Content: text, ClientMessageID: uuid.New()})
	}

	_, err := send(first, "blockword")
	require.Error(t, err)
	var count int64
	require.NoError(t, db.Model(&model.DMMessage{}).Count(&count).Error)
	require.Zero(t, count)

	msg, err := send(first, "reviewword")
	require.NoError(t, err)
	flags := guardtest.Flags(t, db, "dm_message")
	require.Len(t, flags, 1)
	require.Equal(t, msg.ID, flags[0].TargetID)

	// Existing conversation is not limited; a second new conversation is.
	_, err = send(first, "hello again")
	require.NoError(t, err)
	_, err = send(second, "hello")
	require.Error(t, err)
	require.Contains(t, err.Error(), "contentguard.new_account_limit")
}
