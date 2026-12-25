package forum

import (
	"testing"

	"atoman/internal/model"
	"atoman/internal/platform/contentguard/guardtest"

	"github.com/stretchr/testify/require"
)

func TestCreateTopicBlocksAndFlagsByContentGuard(t *testing.T) {
	svc, actor, _, _, category := newPermissionTestService(t)
	require.NoError(t, svc.db.AutoMigrate(&model.ContentReference{}, &model.Notification{}))
	guardtest.Install(t, svc.db)

	_, err := svc.CreateTopic(actor, CreateTopicRequest{CategoryID: category.ID, Title: "blockword", Content: "body"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "contentguard.blocked")

	topic, err := svc.CreateTopic(actor, CreateTopicRequest{CategoryID: category.ID, Title: "ok", Content: "has reviewword"})
	require.NoError(t, err)
	flags := guardtest.Flags(t, svc.db, "topic")
	require.Len(t, flags, 1)
	require.Equal(t, topic.ID, flags[0].TargetID)
}
