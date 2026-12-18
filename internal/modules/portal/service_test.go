package portal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/testdb"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type memoryHotCache struct {
	mu      sync.Mutex
	values  map[string]string
	getHits int
}

func (cache *memoryHotCache) Get(_ context.Context, key string) (string, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.getHits++
	return cache.values[key], nil
}

func (cache *memoryHotCache) Set(_ context.Context, key, value string, _ time.Duration) error {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.values[key] = value
	return nil
}

func migratePortalHotContentTables(t *testing.T, db *gorm.DB) {
	t.Helper()
	testdb.Migrate(t, db,
		&model.User{}, &model.Channel{}, &model.Post{},
		&model.ContentEntry{}, &model.ContentBlogExtension{}, &model.ContentEpisodeExtension{}, &model.ContentVideoExtension{}, &model.ContentCollectionMembership{},
		&model.Video{}, &model.Artist{}, &model.Album{}, &model.AlbumArtist{},
		&model.ForumCategory{}, &model.ForumTopic{}, &model.ForumGroup{}, &model.ForumCategoryPermission{},
		&model.Debate{}, &model.PodcastEpisode{}, &model.FeedSource{}, &model.FeedItem{}, &model.TimelineEvent{},
	)
}

func TestHotContentCachesRepeatedRequests(t *testing.T) {
	db := testdb.Open(t)
	migratePortalHotContentTables(t, db)

	var queries atomic.Int64
	if err := db.Callback().Query().Before("gorm:query").Register("portal:count_queries", func(*gorm.DB) {
		queries.Add(1)
	}); err != nil {
		t.Fatalf("register query callback: %v", err)
	}

	service := NewService(db)
	if _, err := service.HotContent(4); err != nil {
		t.Fatalf("first HotContent call returned error: %v", err)
	}
	firstQueryCount := queries.Load()
	if firstQueryCount == 0 {
		t.Fatal("expected first HotContent call to query the database")
	}
	if _, err := service.HotContent(4); err != nil {
		t.Fatalf("second HotContent call returned error: %v", err)
	}
	if queries.Load() != firstQueryCount {
		t.Fatalf("expected cached response without new queries, got %d additional queries", queries.Load()-firstQueryCount)
	}
}

func TestHotContentUsesSharedCacheAcrossServiceInstances(t *testing.T) {
	db := testdb.Open(t)
	migratePortalHotContentTables(t, db)
	cache := &memoryHotCache{values: make(map[string]string)}

	first := newServiceWithHotCache(db, cache)
	if _, err := first.HotContent(4); err != nil {
		t.Fatalf("first HotContent call returned error: %v", err)
	}

	second := newServiceWithHotCache(nil, cache)
	if _, err := second.HotContent(4); err != nil {
		t.Fatalf("second HotContent call returned error: %v", err)
	}
	if cache.getHits == 0 {
		t.Fatal("expected shared cache to be read")
	}
}

func TestHotContentSerializesAncientEventsAndCachesResponse(t *testing.T) {
	db := testdb.Open(t)
	migratePortalHotContentTables(t, db)
	owner := model.User{Username: "timeline-owner", Email: "timeline-owner@example.test", Password: "pw", IsActive: true}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatalf("create timeline owner: %v", err)
	}
	updatedAt := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	eventDate := time.Date(-403, time.January, 1, 0, 0, 0, 0, time.UTC)
	event := model.TimelineEvent{
		Base:   model.Base{CreatedAt: updatedAt, UpdatedAt: updatedAt},
		UserID: owner.UUID, Title: "三家分晋", EventDate: eventDate, StartYear: -403, IsPublic: true,
	}
	if err := db.Create(&event).Error; err != nil {
		t.Fatalf("create ancient event: %v", err)
	}

	cache := &memoryHotCache{values: make(map[string]string)}
	for index, service := range []*Service{newServiceWithHotCache(db, cache), newServiceWithHotCache(nil, cache)} {
		router := gin.New()
		RegisterRoutes(router.Group("/api/v1/portal"), service)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/portal/hot?limit=6", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("request %d: expected 200, got %d: %s", index, response.Code, response.Body.String())
		}
		var body struct {
			Data HotResponse `json:"data"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatalf("request %d: expected complete JSON response, got %q: %v", index, response.Body.String(), err)
		}
		if len(body.Data.Featured) != 1 || body.Data.Featured[0].ID != event.ID.String() {
			t.Fatalf("request %d: expected ancient event in spotlight, got %#v", index, body.Data.Featured)
		}
		if len(body.Data.Sections) != 1 || body.Data.Sections[0].Module != "timeline" || len(body.Data.Sections[0].Items) != 1 {
			t.Fatalf("request %d: expected timeline section, got %#v", index, body.Data.Sections)
		}
		for _, item := range []HotItem{body.Data.Featured[0], body.Data.Sections[0].Items[0]} {
			if item.PublishedAt == nil || !item.PublishedAt.Equal(updatedAt) {
				t.Fatalf("request %d: expected content update time %v, got %v", index, updatedAt, item.PublishedAt)
			}
			if item.TargetPath != "/timeline?event="+event.ID.String() {
				t.Fatalf("request %d: unexpected event target %q", index, item.TargetPath)
			}
		}
	}
	if cache.getHits == 0 {
		t.Fatal("expected ancient event response to survive shared cache round trip")
	}
	var stored model.TimelineEvent
	if err := db.First(&stored, "id = ?", event.ID).Error; err != nil {
		t.Fatalf("reload ancient event: %v", err)
	}
	if !stored.EventDate.Equal(eventDate) || stored.StartYear != -403 {
		t.Fatalf("historical date changed: %v / %d", stored.EventDate, stored.StartYear)
	}
}

func TestHotContentRotatesSpotlightBatches(t *testing.T) {
	items := make([]HotItem, 0, 8)
	for index := 0; index < 8; index++ {
		items = append(items, HotItem{ID: fmt.Sprintf("spotlight-%d", index)})
	}
	service := newServiceWithHotCache(nil, nil)
	_, err := service.publicHot.Get(context.Background(), "8", func(context.Context) (hotCachePayload, error) {
		return hotCachePayload{Items: items}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	first, err := service.HotContent(8)
	if err != nil {
		t.Fatalf("load first spotlight batch: %v", err)
	}
	next, err := service.HotContentAtOffset(8, 4)
	if err != nil {
		t.Fatalf("load next spotlight batch: %v", err)
	}

	if len(first.Featured) != 4 || len(next.Featured) != 4 {
		t.Fatalf("expected complete spotlight batches, got first=%d next=%d", len(first.Featured), len(next.Featured))
	}
	if next.FeaturedTotal != 8 {
		t.Fatalf("expected 8 spotlight candidates, got %d", next.FeaturedTotal)
	}

	firstIDs := make(map[string]struct{}, len(first.Featured))
	for _, item := range first.Featured {
		firstIDs[item.ID] = struct{}{}
	}
	for _, item := range next.Featured {
		if _, found := firstIDs[item.ID]; found {
			t.Fatalf("next spotlight batch repeated %q", item.ID)
		}
	}
}

func TestArrangeSpotlightItemsInterleavesModulesBeforeRepeating(t *testing.T) {
	items := []HotItem{
		{ID: "feed-1", Module: "feed", Score: 1000},
		{ID: "feed-2", Module: "feed", Score: 900},
		{ID: "blog-1", Module: "blog", Score: 1},
		{ID: "video-1", Module: "video", Score: 1},
		{ID: "music-1", Module: "music", Score: 1},
	}

	arranged := arrangeSpotlightItems(items)
	wantModules := []string{"blog", "feed", "video", "music"}
	if len(arranged) != len(items) {
		t.Fatalf("expected %d spotlight items, got %d", len(items), len(arranged))
	}
	for index, module := range wantModules {
		if arranged[index].Module != module {
			t.Fatalf("expected module %q at position %d, got %q", module, index, arranged[index].Module)
		}
	}
	if arranged[4].ID != "feed-2" {
		t.Fatalf("expected the second feed item after the first module round, got %q", arranged[4].ID)
	}
}

func TestHotMusicItemsPreserveAlbumMetadata(t *testing.T) {
	artistID := uuid.Must(uuid.NewV7())
	albumID := uuid.Must(uuid.NewV7())
	albums := []model.Album{{
		Base:        model.Base{ID: albumID},
		Title:       "后端专辑",
		HotScore:    99,
		PlayCount:   321,
		ReleaseYear: 2024,
		Artists:     []model.Artist{{Base: model.Base{ID: artistID}, Name: "真实艺人"}},
	}}

	items := hotMusicItems(albums, map[uuid.UUID]int64{albumID: 12})
	if len(items) != 1 {
		t.Fatalf("expected one music item, got %#v", items)
	}
	item := items[0]
	if item.PlayCount != 321 || item.BookmarkCount != 12 {
		t.Fatalf("expected stored music statistics, got %#v", item)
	}
	if len(item.Artists) != 1 || item.Artists[0].ID != artistID.String() || item.Artists[0].Name != "真实艺人" {
		t.Fatalf("expected linked music artist, got %#v", item.Artists)
	}
	if item.PublishedAt == nil || item.PublishedAt.Year() != 2024 {
		t.Fatalf("expected release year to determine portal date, got %#v", item.PublishedAt)
	}
}

func TestBlogAuthorProfileFallsBackToChannelIdentity(t *testing.T) {
	name, username, avatarURL := blogAuthorProfile(blogHotRow{
		ChannelOwnerDisplayName: "频道作者",
		ChannelOwnerUsername:    "channel-owner",
		ChannelCoverURL:         "/channels/owner.png",
	})

	if name != "频道作者" || username != "channel-owner" || avatarURL != "/channels/owner.png" {
		t.Fatalf("expected channel identity fallback, got name=%q username=%q avatar=%q", name, username, avatarURL)
	}
}

func TestFeedSourceIdentityFallsBackToArticleIdentity(t *testing.T) {
	name, imageURL := feedSourceIdentity(model.FeedItem{
		Author:     "订阅作者",
		ImageURL:   "/articles/feed.png",
		FeedSource: &model.FeedSource{},
	})

	if name != "订阅作者" || imageURL != "/articles/feed.png" {
		t.Fatalf("expected article identity fallback, got name=%q image=%q", name, imageURL)
	}
}

func TestHotContentOrdersFeaturedBlogPostsByEngagement(t *testing.T) {
	db := testdb.Open(t)
	migratePortalHotContentTables(t, db)
	testdb.Migrate(t, db, &model.Like{}, &model.DiscussionTarget{})

	userID := uuid.Must(uuid.NewV7())
	if err := db.Create(&model.User{
		UUID:        userID,
		Username:    "reader",
		Email:       "reader@example.com",
		Password:    "pw",
		DisplayName: "Portal reader",
		AvatarURL:   "/avatars/portal-reader.png",
		IsActive:    true,
	}).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}

	channel := model.Channel{UserID: &userID, Name: "Portal blog channel", Slug: "portal-blog-channel"}
	if err := db.Create(&channel).Error; err != nil {
		t.Fatalf("create blog channel: %v", err)
	}
	quiet := model.Post{
		UserID:     userID,
		Title:      "Quiet note",
		Content:    "quiet content",
		Status:     "published",
		Visibility: "public",
	}
	lively := model.Post{
		UserID:     userID,
		Title:      "Lively note",
		Content:    "lively content",
		Status:     "published",
		Visibility: "public",
		Summary:    "A lively post",
		CoverURL:   "/covers/lively.jpg",
	}
	if err := db.Create(&quiet).Error; err != nil {
		t.Fatalf("create quiet post: %v", err)
	}
	if err := db.Create(&lively).Error; err != nil {
		t.Fatalf("create lively post: %v", err)
	}
	for _, post := range []model.Post{quiet, lively} {
		entry := model.ContentEntry{Base: post.Base, ChannelID: channel.ID, Kind: "blog", Title: post.Title, Summary: post.Summary, CoverURL: post.CoverURL, Status: post.Status, Visibility: post.Visibility}
		if err := db.Create(&entry).Error; err != nil {
			t.Fatalf("create canonical portal entry: %v", err)
		}
		if err := db.Create(&model.ContentBlogExtension{ContentID: entry.ID, Content: post.Content}).Error; err != nil {
			t.Fatalf("create canonical portal extension: %v", err)
		}
	}

	if err := db.Create(&model.Like{UserID: userID, TargetType: "post", TargetID: lively.ID}).Error; err != nil {
		t.Fatalf("create like: %v", err)
	}
	if err := db.Create(&model.DiscussionTarget{
		Kind: "blog_post", ResourceID: lively.ID, ResourceKey: lively.ID.String(), CommentCount: 1, RootCount: 1,
	}).Error; err != nil {
		t.Fatalf("create discussion target: %v", err)
	}

	response, err := NewService(db).HotContent(4)
	if err != nil {
		t.Fatalf("HotContent returned error: %v", err)
	}
	if len(response.Featured) == 0 {
		t.Fatal("expected featured items")
	}
	if response.Featured[0].Title != "Lively note" {
		t.Fatalf("expected lively post first, got %q", response.Featured[0].Title)
	}
	if response.Featured[0].Module != "blog" {
		t.Fatalf("expected blog module, got %q", response.Featured[0].Module)
	}
	if response.Featured[0].TargetPath != "/posts/post/"+lively.ID.String() {
		t.Fatalf("unexpected target path: %q", response.Featured[0].TargetPath)
	}
	if response.Featured[0].ImageURL != "/covers/lively.jpg" {
		t.Fatalf("unexpected image URL: %q", response.Featured[0].ImageURL)
	}
	if response.Featured[0].AuthorName != "Portal reader" || response.Featured[0].AuthorUsername != "reader" || response.Featured[0].AuthorAvatarURL != "/avatars/portal-reader.png" {
		t.Fatalf("expected blog author profile, got %#v", response.Featured[0])
	}
}

func TestHotContentReturnsEmptyResponseWhenNoContentExists(t *testing.T) {
	db := testdb.Open(t)
	migratePortalHotContentTables(t, db)

	response, err := NewService(db).HotContent(4)
	if err != nil {
		t.Fatalf("HotContent returned error: %v", err)
	}
	if len(response.Featured) != 0 {
		t.Fatalf("expected no featured items, got %d", len(response.Featured))
	}
	if len(response.Sections) != 0 {
		t.Fatalf("expected no sections, got %d", len(response.Sections))
	}
}

func TestHotContentExcludesForumTopicsFromRestrictedCategories(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db,
		&model.User{},
		&model.ForumCategory{},
		&model.ForumTopic{},
		&model.ForumGroup{},
		&model.ForumCategoryPermission{},
	)
	if err := db.Exec("ALTER TABLE forum_topics ADD COLUMN reply_count integer NOT NULL DEFAULT 0").Error; err != nil {
		t.Fatalf("add forum topic reply count: %v", err)
	}

	publicCategory := model.ForumCategory{Name: "Public"}
	restrictedCategory := model.ForumCategory{Name: "Restricted"}
	group := model.ForumGroup{Name: "Private readers"}
	owner := model.User{Username: "forum-owner", Email: "forum-owner@example.test", Password: "test", IsActive: true}
	for _, record := range []any{&owner, &publicCategory, &restrictedCategory, &group} {
		if err := db.Create(record).Error; err != nil {
			t.Fatalf("create forum fixture: %v", err)
		}
	}
	if err := db.Create(&model.ForumCategoryPermission{
		CategoryID: restrictedCategory.ID,
		GroupID:    group.ID,
		CanView:    true,
	}).Error; err != nil {
		t.Fatalf("create restricted category permission: %v", err)
	}

	publicTopic := model.ForumTopic{
		UserID:     owner.UUID,
		CategoryID: publicCategory.ID,
		Title:      "Public topic",
		Content:    "visible to everyone",
	}
	restrictedTopic := model.ForumTopic{
		UserID:     owner.UUID,
		CategoryID: restrictedCategory.ID,
		Title:      "Restricted topic",
		Content:    "members only",
		ViewCount:  100,
	}
	for _, topic := range []*model.ForumTopic{&publicTopic, &restrictedTopic} {
		if err := db.Create(topic).Error; err != nil {
			t.Fatalf("create forum topic: %v", err)
		}
	}

	response, err := NewService(db).HotContent(4)
	if err != nil {
		t.Fatalf("HotContent returned error: %v", err)
	}
	var forumItems []HotItem
	for _, section := range response.Sections {
		if section.Module == "forum" {
			forumItems = section.Items
			break
		}
	}
	if len(forumItems) != 1 || forumItems[0].ID != publicTopic.ID.String() {
		t.Fatalf("expected only public forum topic, got %#v", forumItems)
	}
}

func TestHotContentExcludesItemsFromUnavailableFeedSources(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.FeedSource{}, &model.FeedItem{})

	visibleSource := model.FeedSource{Title: "Visible feed", CoverURL: "/feeds/visible.png", Hash: "portal-visible-feed"}
	hiddenSource := model.FeedSource{Title: "Hidden feed", Hash: "portal-hidden-feed", Hidden: true}
	deletedSource := model.FeedSource{Title: "Deleted feed", Hash: "portal-deleted-feed"}
	for _, source := range []*model.FeedSource{&visibleSource, &hiddenSource, &deletedSource} {
		if err := db.Create(source).Error; err != nil {
			t.Fatalf("create feed source: %v", err)
		}
	}
	if err := db.Delete(&deletedSource).Error; err != nil {
		t.Fatalf("delete feed source: %v", err)
	}

	now := time.Now().UTC()
	items := []model.FeedItem{
		{FeedSourceID: visibleSource.ID, GUID: "portal-visible-item", Title: "Visible item", PublishedAt: now, FetchedAt: now},
		{FeedSourceID: hiddenSource.ID, GUID: "portal-hidden-item", Title: "Hidden item", PublishedAt: now.Add(time.Minute), FetchedAt: now},
		{FeedSourceID: deletedSource.ID, GUID: "portal-deleted-item", Title: "Deleted item", PublishedAt: now.Add(2 * time.Minute), FetchedAt: now},
	}
	if err := db.Create(&items).Error; err != nil {
		t.Fatalf("create feed items: %v", err)
	}

	response, err := NewService(db).HotContent(4)
	if err != nil {
		t.Fatalf("HotContent returned error: %v", err)
	}
	var feedItems []HotItem
	for _, section := range response.Sections {
		if section.Module == "feed" {
			feedItems = section.Items
			break
		}
	}
	if len(feedItems) != 1 || feedItems[0].ID != items[0].ID.String() {
		t.Fatalf("expected only visible feed item, got %#v", feedItems)
	}
	if feedItems[0].SourceName != "Visible feed" || feedItems[0].SourceImageURL != "/feeds/visible.png" {
		t.Fatalf("expected feed source identity, got %#v", feedItems[0])
	}
}

func TestHotContentExcludesNonPublicMusicAlbums(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.Artist{}, &model.Album{}, &model.AlbumArtist{})

	albums := []model.Album{
		{Title: "Public album", Status: "open", HotScore: 1},
		{Title: "Draft album", Status: "draft", HotScore: 100},
		{Title: "Rejected album", Status: "rejected", HotScore: 200},
	}
	if err := db.Create(&albums).Error; err != nil {
		t.Fatalf("create albums: %v", err)
	}

	response, err := NewService(db).HotContent(4)
	if err != nil {
		t.Fatalf("HotContent returned error: %v", err)
	}
	var musicItems []HotItem
	for _, section := range response.Sections {
		if section.Module == "music" {
			musicItems = section.Items
			break
		}
	}
	if len(musicItems) != 1 || musicItems[0].ID != albums[0].ID.String() {
		t.Fatalf("expected only public album, got %#v", musicItems)
	}
}

func TestHotContentPreservesMusicAlbumMetadata(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.Artist{}, &model.Album{}, &model.AlbumArtist{}, &model.AlbumBookmark{})

	user := model.User{Username: "music-reader", Email: "music-reader@example.test", Password: "pw", IsActive: true}
	artist := model.Artist{Name: "真实艺人"}
	album := model.Album{Title: "后端专辑", Status: "open", HotScore: 99, PlayCount: 321, ReleaseYear: 2024}
	for _, record := range []any{&user, &artist, &album} {
		if err := db.Create(record).Error; err != nil {
			t.Fatalf("create music fixture: %v", err)
		}
	}
	if err := db.Create(&model.AlbumArtist{AlbumID: album.ID, ArtistID: artist.ID}).Error; err != nil {
		t.Fatalf("link album artist: %v", err)
	}
	if err := db.Create(&model.AlbumBookmark{UserID: user.UUID, AlbumID: album.ID}).Error; err != nil {
		t.Fatalf("create album bookmark: %v", err)
	}

	response, err := NewService(db).HotContent(4)
	if err != nil {
		t.Fatalf("HotContent returned error: %v", err)
	}
	var musicItem *HotItem
	for _, section := range response.Sections {
		if section.Module == "music" && len(section.Items) > 0 {
			musicItem = &section.Items[0]
			break
		}
	}
	if musicItem == nil {
		t.Fatal("expected music item")
	}
	if musicItem.PlayCount != 321 || musicItem.BookmarkCount != 1 {
		t.Fatalf("expected stored music statistics, got %#v", musicItem)
	}
	if len(musicItem.Artists) != 1 || musicItem.Artists[0].ID != artist.ID.String() || musicItem.Artists[0].Name != "真实艺人" {
		t.Fatalf("expected linked music artist, got %#v", musicItem.Artists)
	}
}

func TestHotContentUsesReachableTargetPaths(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db,
		&model.User{},
		&model.Channel{},
		&model.Post{},
		&model.ContentEntry{},
		&model.ContentBlogExtension{},
		&model.ContentEpisodeExtension{},
		&model.ContentVideoExtension{},
		&model.ContentCollectionMembership{},
		&model.Video{},
		&model.FeedSource{},
		&model.FeedItem{},
		&model.PodcastEpisode{},
		&model.Artist{},
		&model.Album{},
		&model.AlbumArtist{},
		&model.TimelineEvent{},
	)

	userID := uuid.Must(uuid.NewV7())
	if err := db.Create(&model.User{
		UUID:     userID,
		Username: "owner",
		Email:    "owner@example.com",
		Password: "pw",
		IsActive: true,
	}).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}

	channel := model.Channel{UserID: &userID, Name: "Portal channel", Slug: "portal-channel"}
	if err := db.Create(&channel).Error; err != nil {
		t.Fatalf("create channel: %v", err)
	}

	post := model.Post{
		UserID:     userID,
		Title:      "Podcast post",
		Content:    "content",
		Status:     "published",
		Visibility: "public",
	}
	video := model.Video{
		UserID:      userID,
		Title:       "Portal video",
		Description: "desc",
		Status:      "published",
		Visibility:  "public",
		ViewCount:   42,
	}
	feedSource := model.FeedSource{Title: "Portal feed", Hash: "portal-path-feed"}
	if err := db.Create(&feedSource).Error; err != nil {
		t.Fatalf("create feed source: %v", err)
	}
	feedItem := model.FeedItem{FeedSourceID: feedSource.ID, Title: "Portal feed item", Summary: "summary"}
	album := model.Album{
		Title:    "Portal album",
		Status:   "open",
		HotScore: 12,
	}
	timelineEvent := model.TimelineEvent{
		UserID:    userID,
		Title:     "Portal timeline event",
		EventDate: time.Now(),
		Location:  "Berlin",
		Source:    "Archive",
		IsPublic:  true,
	}
	if err := db.Create(&post).Error; err != nil {
		t.Fatalf("create post: %v", err)
	}
	if err := db.Create(&video).Error; err != nil {
		t.Fatalf("create video: %v", err)
	}
	videoChannel := channel.ID
	videoEntry := model.ContentEntry{
		Base: video.Base, AuthorID: &userID, ChannelID: videoChannel, Kind: "video", Title: video.Title,
		Status: video.Status, Visibility: video.Visibility,
	}
	if err := db.Create(&videoEntry).Error; err != nil {
		t.Fatalf("create canonical video entry: %v", err)
	}
	if err := db.Create(&model.ContentVideoExtension{
		ContentID: videoEntry.ID, VideoID: video.ID, CreatedAt: video.CreatedAt, UpdatedAt: video.UpdatedAt,
		StorageType: video.StorageType, VideoURL: video.VideoURL, ThumbnailURL: video.ThumbnailURL,
		DurationSec: video.DurationSec, ProcessingStatus: video.ProcessingStatus, ViewCount: video.ViewCount,
	}).Error; err != nil {
		t.Fatalf("create canonical video extension: %v", err)
	}
	if err := db.Create(&feedItem).Error; err != nil {
		t.Fatalf("create feed item: %v", err)
	}
	if err := db.Create(&album).Error; err != nil {
		t.Fatalf("create album: %v", err)
	}
	if err := db.Create(&timelineEvent).Error; err != nil {
		t.Fatalf("create timeline event: %v", err)
	}

	episode := model.PodcastEpisode{
		PostID:    post.ID,
		ChannelID: channel.ID,
	}
	if err := db.Create(&episode).Error; err != nil {
		t.Fatalf("create episode: %v", err)
	}
	podcastEntry := model.ContentEntry{
		Base: post.Base, AuthorID: &userID, ChannelID: channel.ID, Kind: "podcast", Title: post.Title,
		Summary: post.Summary, CoverURL: post.CoverURL, Status: post.Status, Visibility: post.Visibility,
	}
	if err := db.Create(&podcastEntry).Error; err != nil {
		t.Fatalf("create canonical podcast entry: %v", err)
	}
	if err := db.Create(&model.ContentEpisodeExtension{
		ContentID: podcastEntry.ID, EpisodeID: episode.ID, LegacyPostID: post.ID,
		CreatedAt: episode.CreatedAt, UpdatedAt: episode.UpdatedAt, AudioURL: episode.AudioURL,
		DurationSec: episode.DurationSec, EpisodeCoverURL: episode.EpisodeCoverURL,
		SeasonNumber: episode.SeasonNumber, EpisodeNumber: episode.EpisodeNumber,
	}).Error; err != nil {
		t.Fatalf("create canonical podcast extension: %v", err)
	}

	response, err := NewService(db).HotContent(6)
	if err != nil {
		t.Fatalf("HotContent returned error: %v", err)
	}

	pathsByModule := map[string][]string{}
	for _, item := range response.Featured {
		pathsByModule[item.Module] = append(pathsByModule[item.Module], item.TargetPath)
	}
	for _, section := range response.Sections {
		for _, item := range section.Items {
			pathsByModule[item.Module] = append(pathsByModule[item.Module], item.TargetPath)
		}
	}

	assertContainsPath(t, pathsByModule["video"], "/videos/watch/"+video.ID.String())
	assertContainsPath(t, pathsByModule["feed"], "/feed/item/"+feedItem.ID.String())
	assertContainsPath(t, pathsByModule["podcast"], "/podcasts/episode/"+episode.ID.String())
	assertContainsPath(t, pathsByModule["music"], "/music/album/"+album.ID.String())
	assertContainsPath(t, pathsByModule["timeline"], "/timeline?event="+timelineEvent.ID.String())
}

func assertContainsPath(t *testing.T, paths []string, expected string) {
	t.Helper()
	for _, path := range paths {
		if path == expected {
			return
		}
	}
	t.Fatalf("expected path %q in %v", expected, paths)
}

func TestHotContentDeduplicatesFeedItems(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.FeedSource{}, &model.FeedItem{})

	primarySource := model.FeedSource{Title: "机核", Hash: "portal-dedup-gcores"}
	mirrorSource := model.FeedSource{Title: "游戏镜像", Hash: "portal-dedup-mirror"}
	blogSource := model.FeedSource{Title: "Wenson的隨筆網站", Hash: "portal-dedup-blog"}
	for _, source := range []*model.FeedSource{&primarySource, &mirrorSource, &blogSource} {
		if err := db.Create(source).Error; err != nil {
			t.Fatalf("create feed source: %v", err)
		}
	}

	base := time.Now().UTC()
	items := []model.FeedItem{
		{
			FeedSourceID: primarySource.ID,
			GUID:         "dup-title-new",
			Title:        "模拟游戏发行商 astragon 参与冬季特卖",
			Link:         "https://www.gcores.com/articles/1001",
			PublishedAt:  base,
			FetchedAt:    base,
		},
		{
			FeedSourceID: mirrorSource.ID,
			GUID:         "dup-title-old",
			Title:        "模拟游戏发行商 astragon 参与冬季特卖",
			Link:         "https://mirror.example.com/articles/1001",
			PublishedAt:  base.Add(-2 * time.Hour),
			FetchedAt:    base,
		},
		{
			FeedSourceID: primarySource.ID,
			GUID:         "dup-url-old",
			Title:        "冬季特卖折扣清单汇总",
			Link:         "https://gcores.com/articles/1001?utm_source=rss",
			PublishedAt:  base.Add(-3 * time.Hour),
			FetchedAt:    base,
		},
		{
			FeedSourceID: blogSource.ID,
			GUID:         "same-source-new",
			Title:        "公知公知，知多少",
			Link:         "https://wenson.example.com/posts/10",
			PublishedAt:  base.Add(-4 * time.Hour),
			FetchedAt:    base,
		},
		{
			FeedSourceID: blogSource.ID,
			GUID:         "same-source-stale",
			Title:        "公知公知，知多少",
			Link:         "https://wenson.example.com/archives/10",
			PublishedAt:  base.Add(-120 * time.Hour),
			FetchedAt:    base,
		},
		{
			FeedSourceID: blogSource.ID,
			GUID:         "distinct-item-3",
			Title:        "獨立獨立，獨立思考",
			Link:         "https://wenson.example.com/posts/11",
			PublishedAt:  base.Add(-121 * time.Hour),
			FetchedAt:    base,
		},
	}
	if err := db.Create(&items).Error; err != nil {
		t.Fatalf("create feed items: %v", err)
	}

	got, err := NewService(db).hotFeedItems(3)
	if err != nil {
		t.Fatalf("hotFeedItems returned error: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 deduplicated items, got %d: %#v", len(got), got)
	}
	wantIDs := []string{items[0].ID.String(), items[3].ID.String(), items[5].ID.String()}
	for i, wantID := range wantIDs {
		if got[i].ID != wantID {
			t.Fatalf("item %d: expected ID %s (%s), got %s (%s)", i, wantID, items[i].Title, got[i].ID, got[i].Title)
		}
	}
}
