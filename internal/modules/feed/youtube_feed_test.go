package feed

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

const testYouTubeChannelID = "UCabcdefghijklmnopqrstuv"

func TestYouTubeChannelUsesOfficialFeed(t *testing.T) {
	target, ok := platformSubscriptionTargetURL("https://www.youtube.com/channel/" + testYouTubeChannelID)
	require.True(t, ok)
	require.Equal(t, "youtube", target.Provider)
	require.Equal(t, "youtube", target.Platform)
	require.Equal(t, "video", target.ContentType)
	require.Equal(t, "video", target.Category)
	require.Equal(t, "https://www.youtube.com/feeds/videos.xml?channel_id="+testYouTubeChannelID, target.RssURL)
}

func TestYouTubePlaylistAndLegacyUserUseOfficialFeed(t *testing.T) {
	playlist, ok := platformSubscriptionTargetURL("https://www.youtube.com/playlist?list=PLabcdefghijklmnopqrstuvwxyz012345")
	require.True(t, ok)
	require.Equal(t, "youtube", playlist.Provider)
	require.Equal(t, "https://www.youtube.com/feeds/videos.xml?playlist_id=PLabcdefghijklmnopqrstuvwxyz012345", playlist.RssURL)

	user, ok := platformSubscriptionTargetURL("https://www.youtube.com/user/somechannel")
	require.True(t, ok)
	require.Equal(t, "https://www.youtube.com/feeds/videos.xml?user=somechannel", user.RssURL)
}

func TestYouTubeHandleResolvesThroughResolverAndFallsBackToRSSHub(t *testing.T) {
	original := youtubeHandleResolver
	t.Cleanup(func() { youtubeHandleResolver = original })

	var asked string
	youtubeHandleResolver = func(_ context.Context, handle string) (string, error) {
		asked = handle
		return testYouTubeChannelID, nil
	}
	target, ok := platformSubscriptionTargetURL("https://www.youtube.com/@someone/videos")
	require.True(t, ok)
	require.Equal(t, "@someone", asked)
	require.Equal(t, "youtube", target.Provider)
	require.Equal(t, "https://www.youtube.com/feeds/videos.xml?channel_id="+testYouTubeChannelID, target.RssURL)

	youtubeHandleResolver = func(context.Context, string) (string, error) { return "", errors.New("blocked") }
	fallback, ok := platformSubscriptionTargetURL("https://www.youtube.com/@someone")
	require.True(t, ok)
	require.Equal(t, "rsshub", fallback.Provider)
	require.Equal(t, "https://rsshub.app/youtube/user/@someone", fallback.RssURL)
}

func TestYouTubeMalformedIDsFallBackToRSSHub(t *testing.T) {
	target, ok := platformSubscriptionTargetURL("https://www.youtube.com/channel/UC1234567890")
	require.True(t, ok)
	require.Equal(t, "rsshub", target.Provider)
	require.Equal(t, "https://rsshub.app/youtube/channel/UC1234567890", target.RssURL)
}

func TestParseYouTubeChannelID(t *testing.T) {
	cases := map[string]string{
		`..."channelId":"` + testYouTubeChannelID + `",...`:                                          testYouTubeChannelID,
		`<meta itemprop="channelId" content="` + testYouTubeChannelID + `">`:                         testYouTubeChannelID,
		`<link rel="canonical" href="https://www.youtube.com/channel/` + testYouTubeChannelID + `">`: testYouTubeChannelID,
	}
	for page, want := range cases {
		got, err := parseYouTubeChannelID(page)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	_, err := parseYouTubeChannelID("<html>no channel here</html>")
	require.Error(t, err)
}

func TestYouTubeOfficialFeedURLFromRSSHub(t *testing.T) {
	got, ok := YouTubeOfficialFeedURLFromRSSHub("https://rsshub.app/youtube/channel/" + testYouTubeChannelID)
	require.True(t, ok)
	require.Equal(t, "https://www.youtube.com/feeds/videos.xml?channel_id="+testYouTubeChannelID, got)

	got, ok = YouTubeOfficialFeedURLFromRSSHub("https://rsshub.app/youtube/user/somechannel")
	require.True(t, ok)
	require.Equal(t, "https://www.youtube.com/feeds/videos.xml?user=somechannel", got)

	for _, unsupported := range []string{
		"https://rsshub.app/youtube/user/@handle",
		"https://rsshub.app/youtube/channel/UC123",
		"https://rsshub.app/github/repo/a/b",
		"https://example.com/feed.xml",
	} {
		_, ok := YouTubeOfficialFeedURLFromRSSHub(unsupported)
		require.False(t, ok, unsupported)
	}
}
