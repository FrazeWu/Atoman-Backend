package blog

import (
	"testing"

	"atoman/internal/platform/contentguard/guardtest"

	"github.com/stretchr/testify/require"
)

func TestPublishBlocksAndFlagsByContentGuard(t *testing.T) {
	service, db, user := newBlogHTTPTestService(t)
	guardtest.Install(t, db)
	channel, collection := createOwnedChannelAndCollection(t, service, user, "Guarded")
	req := func(title, body, status string) CreatePostRequest {
		return CreatePostRequest{ChannelID: channel.ID, CollectionID: collection.ID, Title: title, Content: body, Status: status, Visibility: "public"}
	}

	_, err := service.CreatePost(user, req("t", "blockword", "published"))
	require.Error(t, err)

	// Drafts are not checked.
	_, err = service.CreatePost(user, req("d", "blockword", "draft"))
	require.NoError(t, err)

	post, err := service.CreatePost(user, req("t2", "reviewword", "published"))
	require.NoError(t, err)
	flags := guardtest.Flags(t, db, "post")
	require.Len(t, flags, 1)
	require.Equal(t, post.ID, flags[0].TargetID)
}
