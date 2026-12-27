package feed

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const youtubeOfficialFeedBase = "https://www.youtube.com/feeds/videos.xml"

var (
	youtubeChannelIDPattern  = regexp.MustCompile(`^UC[0-9A-Za-z_-]{22}$`)
	youtubePlaylistIDPattern = regexp.MustCompile(`^(PL|UU|LL|FL|OL)[0-9A-Za-z_-]{11,62}$`)
	// 频道页里 channelId 的几种常见写法。
	youtubeChannelIDInPage = regexp.MustCompile(`(?:"channelId":"|"externalId":"|itemprop="channelId" content="|youtube\.com/channel/)(UC[0-9A-Za-z_-]{22})`)
)

// youtubeHandleResolver 把 @handle 解析成频道 ID。测试里可以替换。
var youtubeHandleResolver = resolveYouTubeHandleChannelID

// youtubeOfficialFeedURL 构造官方 feed 地址，参数只有一个且已转义。
func youtubeOfficialFeedURL(key, value string) string {
	query := url.Values{}
	query.Set(key, value)
	return youtubeOfficialFeedBase + "?" + query.Encode()
}

// youtubeOfficialTarget 为频道、播放列表、旧版用户名和 @handle 生成官方 feed 目标。
// 解析不出来时返回 false，调用方退回 rsshub 模板。
func youtubeOfficialTarget(parts []string, u *url.URL) (autoSubscriptionTarget, bool) {
	switch {
	case len(parts) >= 2 && parts[0] == "channel":
		if youtubeChannelIDPattern.MatchString(parts[1]) {
			return youtubeTarget(youtubeOfficialFeedURL("channel_id", parts[1]), u.String(), "YouTube "+parts[1]), true
		}
	case len(parts) >= 2 && parts[0] == "user":
		if validPlatformSegment(parts[1]) {
			return youtubeTarget(youtubeOfficialFeedURL("user", parts[1]), u.String(), "YouTube "+parts[1]), true
		}
	case (len(parts) == 1 || (len(parts) == 2 && parts[1] == "videos")) && strings.HasPrefix(parts[0], "@"):
		if !validPlatformSegment(parts[0]) {
			return autoSubscriptionTarget{}, false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		if id, err := youtubeHandleResolver(ctx, parts[0]); err == nil && youtubeChannelIDPattern.MatchString(id) {
			return youtubeTarget(youtubeOfficialFeedURL("channel_id", id), u.String(), "YouTube "+parts[0]), true
		}
	case len(parts) == 1 && parts[0] == "playlist":
		if id := strings.TrimSpace(u.Query().Get("list")); youtubePlaylistIDPattern.MatchString(id) {
			return youtubeTarget(youtubeOfficialFeedURL("playlist_id", id), u.String(), "YouTube 播放列表"), true
		}
	}
	return autoSubscriptionTarget{}, false
}

func youtubeTarget(feedURL, siteURL, title string) autoSubscriptionTarget {
	return autoSubscriptionTarget{
		Provider:    "youtube",
		Platform:    "youtube",
		ContentType: "video",
		SourceType:  "external_rss",
		Title:       title,
		RssURL:      feedURL,
		SiteURL:     siteURL,
		Canonical:   normalizeCanonicalFeedURL(feedURL),
		Category:    "video",
	}
}

type youtubeHandleCacheEntry struct {
	channelID string
	expires   time.Time
}

var (
	youtubeHandleCacheMu sync.Mutex
	youtubeHandleCache   = map[string]youtubeHandleCacheEntry{}
)

const (
	youtubeHandleHitTTL  = 24 * time.Hour
	youtubeHandleMissTTL = 10 * time.Minute
	youtubePageMaxBytes  = 2 << 20
)

// resolveYouTubeHandleChannelID 抓取频道页解析频道 ID，结果缓存；失败也短暂缓存，避免反复请求。
func resolveYouTubeHandleChannelID(ctx context.Context, handle string) (string, error) {
	key := strings.ToLower(handle)
	now := time.Now()
	youtubeHandleCacheMu.Lock()
	if entry, ok := youtubeHandleCache[key]; ok && now.Before(entry.expires) {
		youtubeHandleCacheMu.Unlock()
		if entry.channelID == "" {
			return "", errors.New("youtube handle not resolved")
		}
		return entry.channelID, nil
	}
	youtubeHandleCacheMu.Unlock()

	id, err := fetchYouTubeChannelID(ctx, handle)
	entry := youtubeHandleCacheEntry{channelID: id, expires: now.Add(youtubeHandleHitTTL)}
	if err != nil {
		entry = youtubeHandleCacheEntry{expires: now.Add(youtubeHandleMissTTL)}
	}
	youtubeHandleCacheMu.Lock()
	if len(youtubeHandleCache) > 2000 {
		youtubeHandleCache = map[string]youtubeHandleCacheEntry{}
	}
	youtubeHandleCache[key] = entry
	youtubeHandleCacheMu.Unlock()
	return id, err
}

func fetchYouTubeChannelID(ctx context.Context, handle string) (string, error) {
	pageURL := "https://www.youtube.com/" + url.PathEscape(handle)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; AtomanFeedBot/1.0)")
	req.Header.Set("Accept-Language", "en")
	// 欧盟地区会先跳转到同意页，带上同意 cookie 直接取频道页。
	req.Header.Set("Cookie", "SOCS=CAI; CONSENT=YES+1")
	client := &http.Client{
		Timeout: 6 * time.Second,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) >= 3 || !isYouTubeHost(next.URL.Hostname()) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("youtube channel page unavailable")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, youtubePageMaxBytes))
	if err != nil {
		return "", err
	}
	return parseYouTubeChannelID(string(body))
}

func isYouTubeHost(host string) bool {
	host = strings.ToLower(host)
	return host == "youtube.com" || strings.HasSuffix(host, ".youtube.com")
}

func parseYouTubeChannelID(page string) (string, error) {
	match := youtubeChannelIDInPage.FindStringSubmatch(page)
	if len(match) < 2 {
		return "", errors.New("channel id not found")
	}
	return match[1], nil
}

// YouTubeOfficialFeedURLFromRSSHub 把 rsshub 的 YouTube 地址换算成官方 feed 地址。
// 只处理能确定对应关系的频道、播放列表和旧版用户名；@handle 形式的订阅无法换算。
func YouTubeOfficialFeedURLFromRSSHub(rssURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(rssURL))
	if err != nil || u == nil {
		return "", false
	}
	parts := splitURLPath(u)
	if len(parts) != 3 || parts[0] != "youtube" {
		return "", false
	}
	id := parts[2]
	switch parts[1] {
	case "channel":
		if youtubeChannelIDPattern.MatchString(id) {
			return youtubeOfficialFeedURL("channel_id", id), true
		}
	case "playlist":
		if youtubePlaylistIDPattern.MatchString(id) {
			return youtubeOfficialFeedURL("playlist_id", id), true
		}
	case "user":
		if validPlatformSegment(id) && !strings.HasPrefix(id, "@") {
			return youtubeOfficialFeedURL("user", id), true
		}
	}
	return "", false
}
