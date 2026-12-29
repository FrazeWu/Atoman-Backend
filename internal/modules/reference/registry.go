package reference

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"atoman/internal/model"
	contentmodule "atoman/internal/modules/content"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Registry struct {
	db *gorm.DB
}

func NewRegistry(db *gorm.DB) *Registry { return &Registry{db: db} }

func (r *Registry) ResolveUsername(viewer Viewer, username string) (Target, error) {
	_ = viewer
	var user model.User
	if err := r.db.Where("LOWER(username) = LOWER(?) AND is_active = ?", strings.TrimSpace(username), true).First(&user).Error; err != nil {
		return Target{}, targetError(err)
	}
	label := strings.TrimSpace(user.DisplayName)
	if label == "" {
		label = user.Username
	}
	return Target{Type: TargetTypeUser, ID: user.UUID, Label: label, Subtitle: "@" + user.Username, Module: "blog", Path: "/users/" + user.Username, Available: true}, nil
}

func (r *Registry) ResolveUserID(viewer Viewer, id uuid.UUID) (Target, error) {
	_ = viewer
	var user model.User
	if err := r.db.Where("is_active = ?", true).First(&user, "uuid = ?", id).Error; err != nil {
		return Target{}, targetError(err)
	}
	label := strings.TrimSpace(user.DisplayName)
	if label == "" {
		label = user.Username
	}
	return Target{Type: TargetTypeUser, ID: user.UUID, Label: label, Subtitle: "@" + user.Username, Module: "blog", Path: "/users/" + user.Username, Available: true}, nil
}

func (r *Registry) Resolve(viewer Viewer, targetType string, id uuid.UUID) (Target, error) {
	if id == uuid.Nil || !IsSupportedResourceType(targetType) {
		return Target{}, ErrTargetUnavailable
	}
	switch targetType {
	case "post":
		var row struct {
			ID          uuid.UUID  `gorm:"column:id"`
			Title       string     `gorm:"column:title"`
			Summary     string     `gorm:"column:summary"`
			Content     string     `gorm:"column:content"`
			AuthorID    *uuid.UUID `gorm:"column:author_id"`
			ChannelID   *uuid.UUID `gorm:"column:channel_id"`
			PublishedAt *time.Time `gorm:"column:published_at"`
			CreatedAt   time.Time  `gorm:"column:created_at"`
			Status      string     `gorm:"column:status"`
			Visible     string     `gorm:"column:visibility"`
		}
		query := r.db.Table("content_entries").Where("content_entries.kind = ? AND content_entries.status = ? AND content_entries.deleted_at IS NULL", "blog", "published")
		ownerColumn := "content_entries.author_id"
		if !contentmodule.CurrentMediaSchema(r.db).ContentEntryTable {
			query = r.db.Model(&model.Post{}).Where("posts.status = ? AND posts.deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM podcast_episodes WHERE podcast_episodes.post_id = posts.id AND podcast_episodes.deleted_at IS NULL)", "published")
			ownerColumn = "posts.user_id"
			if viewer.UserID == uuid.Nil {
				query = query.Where("posts.visibility = ?", "public")
			} else {
				query = query.Where("posts.visibility = ? OR "+ownerColumn+" = ?", "public", viewer.UserID)
			}
			if err := query.Select("posts.id, posts.title, posts.summary, posts.content, posts.user_id AS author_id, posts.channel_id, posts.published_at, posts.created_at, posts.status, posts.visibility").First(&row, "posts.id = ?", id).Error; err != nil {
				return Target{}, targetError(err)
			}
			t := target(targetType, row.ID, row.Title, "blog", "/post/"+row.ID.String())
			t.Excerpt = firstReferenceExcerpt(160, row.Summary, row.Content)
			t.SourceName = r.postSourceName(row.ChannelID, row.AuthorID)
			t.PublishedAt = timePtrOrFallback(row.PublishedAt, row.CreatedAt)
			return t, nil
		}
		if !contentmodule.CurrentMediaSchema(r.db).ContentEntryAuthor {
			query = query.Joins("LEFT JOIN posts AS legacy_posts ON legacy_posts.id = content_entries.id AND legacy_posts.deleted_at IS NULL")
			ownerColumn = "legacy_posts.user_id"
		}
		if viewer.UserID == uuid.Nil {
			query = query.Where("content_entries.visibility = ?", "public")
		} else {
			query = query.Where("content_entries.visibility = ? OR "+ownerColumn+" = ?", "public", viewer.UserID)
		}
		if err := query.Select("content_entries.id, content_entries.title, content_entries.summary, "+ownerColumn+" AS author_id, content_entries.channel_id, content_entries.published_at, content_entries.created_at, content_entries.status, content_entries.visibility").First(&row, "content_entries.id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		t := target(targetType, row.ID, row.Title, "blog", "/post/"+row.ID.String())
		t.Excerpt = referenceExcerpt(row.Summary, 160)
		if t.Excerpt == "" && model.HasTableCached(r.db, &model.ContentBlogExtension{}) {
			var ext struct {
				Content string `gorm:"column:content"`
			}
			if err := r.db.Table("content_blog_extensions").Select("content").Where("content_id = ?", row.ID).Limit(1).Scan(&ext).Error; err == nil {
				t.Excerpt = referenceExcerpt(ext.Content, 160)
			}
		}
		t.SourceName = r.postSourceName(row.ChannelID, row.AuthorID)
		t.PublishedAt = timePtrOrFallback(row.PublishedAt, row.CreatedAt)
		return t, nil
	case "short_note":
		var row model.ShortNote
		if err := r.db.Preload("User").First(&row, "short_notes.id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		t := target(targetType, row.ID, row.Content, "blog", "/posts/notes/"+row.ID.String())
		t.SourceName = publicUserDisplayName(row.User)
		t.Excerpt = referenceExcerpt(row.Content, 160)
		t.PublishedAt = nonZeroTimePtr(row.CreatedAt)
		return t, nil
	case "thread":
		var row model.ForumTopic
		if err := r.visibleForumTopics(r.db.Model(&model.ForumTopic{}), viewer).Preload("User").Preload("Category").First(&row, "forum_topics.id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		t := target(targetType, row.ID, row.Title, "forum", "/topic/"+row.ID.String())
		categoryName := ""
		if row.Category != nil {
			categoryName = strings.TrimSpace(row.Category.Name)
		}
		authorName := publicUserDisplayName(row.User)
		switch {
		case categoryName != "" && authorName != "":
			t.SourceName = categoryName + " · " + authorName
		case categoryName != "":
			t.SourceName = categoryName
		default:
			t.SourceName = authorName
		}
		t.Excerpt = referenceExcerpt(row.Content, 160)
		t.PublishedAt = nonZeroTimePtr(row.CreatedAt)
		return t, nil
	case "debate":
		var row model.Debate
		if err := r.db.Preload("User").First(&row, "id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		t := target(targetType, row.ID, row.Title, "debate", "/"+row.ID.String())
		t.SourceName = publicUserDisplayName(row.User)
		t.Excerpt = firstReferenceExcerpt(160, row.Description, row.Content)
		t.PublishedAt = nonZeroTimePtr(row.CreatedAt)
		return t, nil
	case "feed":
		var row model.FeedSource
		if err := r.db.Where("hidden = ? AND source_type NOT IN ?", false, model.PrivateSourceTypes()).First(&row, "id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		return target(targetType, row.ID, row.Title, "feed", "/?source_id="+row.ID.String()), nil
	case "article":
		var row model.FeedItem
		if err := r.db.Preload("FeedSource").Joins("JOIN feed_sources ON feed_sources.id = feed_items.feed_source_id AND feed_sources.deleted_at IS NULL AND feed_sources.hidden = ? AND feed_sources.source_type NOT IN ?", false, model.PrivateSourceTypes()).First(&row, "feed_items.id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		t := target(targetType, row.ID, row.Title, "feed", "/item/"+row.ID.String())
		if row.FeedSource != nil && strings.TrimSpace(row.FeedSource.Title) != "" {
			t.SourceName = strings.TrimSpace(row.FeedSource.Title)
		} else {
			t.SourceName = strings.TrimSpace(row.Author)
		}
		t.Excerpt = firstReferenceExcerpt(160, row.Summary, row.ReaderHTML, row.FeedContentHTML)
		t.PublishedAt = nonZeroTimePtr(row.PublishedAt)
		if t.PublishedAt == nil {
			t.PublishedAt = nonZeroTimePtr(row.FetchedAt)
		}
		return t, nil
	case "artist":
		var row model.Artist
		query := visibleMusicWikiEntries(r.db.Model(&model.Artist{}), viewer, "created_by").Where("redirect_to IS NULL")
		if err := query.First(&row, "id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		return target(targetType, row.ID, row.Name, "music", "/artist/"+row.ID.String()), nil
	case "album":
		var row model.Album
		if err := visibleMusicWikiEntries(r.db.Model(&model.Album{}), viewer, "uploaded_by").First(&row, "id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		return target(targetType, row.ID, row.Title, "music", "/album/"+row.ID.String()), nil
	case "song":
		var row model.Song
		if err := visibleMusicWikiEntries(r.db.Model(&model.Song{}), viewer, "uploaded_by").First(&row, "id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		path := "/song/" + row.ID.String()
		return target(targetType, row.ID, row.Title, "music", path), nil
	case "playlist":
		var row model.Playlist
		query := r.db.Where("is_public = ?", true)
		if viewer.UserID != uuid.Nil {
			query = r.db.Where("is_public = ? OR user_id = ?", true, viewer.UserID)
		}
		if err := query.First(&row, "id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		return target(targetType, row.ID, row.Name, "music", "/playlist/"+row.ID.String()), nil
	case "podcast":
		var row model.Channel
		query := visiblePodcastChannels(r.db, r.db, viewer)
		if err := query.First(&row, "id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		return target(targetType, row.ID, row.Name, "podcast", "/show/"+row.Slug), nil
	case "episode":
		episode, err := contentmodule.LoadPodcastEpisode(r.db, contentmodule.PodcastQuery(r.db).Where("episodes.episode_id = ?", id))
		if err != nil {
			return Target{}, targetError(err)
		}
		if episode.Post == nil || episode.Post.Status != "published" || !podcastReferenceVisible(episode.Post, viewer) {
			return Target{}, ErrTargetUnavailable
		}
		return target(targetType, episode.ID, episode.Post.Title, "podcast", "/episode/"+episode.ID.String()), nil
	case "video":
		video, err := contentmodule.LoadVideo(r.db, contentmodule.VideoQuery(r.db).Where("videos.video_id = ?", id))
		if err != nil || video.Status != "published" || !videoReferenceVisible(video, viewer) {
			return Target{}, ErrTargetUnavailable
		}
		return target(targetType, video.ID, video.Title, "video", "/videos/watch/"+video.ID.String()), nil
	case "person":
		var row model.TimelinePerson
		query := visiblePublicOwned(r.db, viewer)
		if err := query.First(&row, "id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		if row.RedirectTo != nil {
			var redirected model.TimelinePerson
			if err := visiblePublicOwned(r.db, viewer).First(&redirected, "id = ?", *row.RedirectTo).Error; err == nil {
				row = redirected
			}
		}
		t := target(targetType, row.ID, row.Name, "timeline", "/person/"+row.ID.String())
		t.Excerpt = firstReferenceExcerpt(160, row.Bio)
		return t, nil
	case "event":
		var row model.TimelineEvent
		query := visiblePublicOwned(r.db, viewer)
		if err := query.First(&row, "id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		if row.RedirectTo != nil {
			var redirected model.TimelineEvent
			if err := visiblePublicOwned(r.db, viewer).First(&redirected, "id = ?", *row.RedirectTo).Error; err == nil {
				row = redirected
			}
		}
		t := target(targetType, row.ID, row.Title, "timeline", "/?event="+row.ID.String())
		if strings.TrimSpace(row.Source) != "" {
			t.SourceName = strings.TrimSpace(row.Source)
		} else {
			t.SourceName = strings.TrimSpace(row.Location)
		}
		t.Excerpt = firstReferenceExcerpt(160, row.Description, row.Content)
		t.PublishedAt = nonZeroTimePtr(row.EventDate)
		return t, nil
	case "timeline_collection":
		var row model.TimelineCollection
		if err := r.db.First(&row, "id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		t := target(targetType, row.ID, row.Title, "timeline", "/?collection="+row.ID.String())
		t.Excerpt = firstReferenceExcerpt(160, row.Subtitle, row.Summary)
		return t, nil
	case "timeline_place":
		var row model.TimelinePlace
		if err := r.db.First(&row, "id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		if row.RedirectTo != nil {
			var redirected model.TimelinePlace
			if err := r.db.First(&redirected, "id = ?", *row.RedirectTo).Error; err == nil {
				row = redirected
			}
		}
		t := target(targetType, row.ID, row.CanonicalName+" · 今"+row.ModernName, "timeline", "/gazetteer?place="+row.ID.String())
		t.Excerpt = firstReferenceExcerpt(160, row.Description, row.ModernAdminPath)
		return t, nil
	case "timeline_polity":
		var row model.TimelinePolity
		if err := r.db.First(&row, "id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		if row.RedirectTo != nil {
			var redirected model.TimelinePolity
			if err := r.db.First(&redirected, "id = ?", *row.RedirectTo).Error; err == nil {
				row = redirected
			}
		}
		t := target(targetType, row.ID, row.Name, "timeline", "/gazetteer?polity="+row.ID.String())
		t.Excerpt = firstReferenceExcerpt(160, row.Description)
		return t, nil
	case "channel":
		var row model.Channel
		if err := visibleBlogChannels(r.db, r.db, viewer).First(&row, "channels.id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		return target(targetType, row.ID, row.Name, "blog", "/channel/"+row.Slug), nil
	case "collection":
		if !contentmodule.CurrentMediaSchema(r.db).ContentCollectionTable {
			var row model.Collection
			if err := r.db.First(&row, "collections.id = ?", id).Error; err != nil {
				return Target{}, targetError(err)
			}
			return target(targetType, row.ID, row.Name, "blog", "/collection/"+row.ID.String()), nil
		}
		var row model.ContentCollection
		if err := r.db.First(&row, "content_collections.id = ?", id).Error; err != nil {
			return Target{}, targetError(err)
		}
		return target(targetType, row.ID, row.Name, "blog", "/collection/"+row.ID.String()), nil
	case "comment":
		return r.resolveComment(viewer, id)
	default:
		return Target{}, ErrTargetUnavailable
	}
}

func (r *Registry) Search(viewer Viewer, targetType, query string, limit int) ([]Target, error) {
	if limit < 1 {
		limit = 10
	}
	if limit > 20 {
		limit = 20
	}
	if targetType == TargetTypeUser {
		return r.searchUserTargets(query, limit)
	}
	if !IsSupportedResourceType(targetType) {
		return nil, ErrTargetUnavailable
	}
	if targetType == "comment" {
		ids, err := r.searchResourceIDs(viewer, targetType, strings.TrimSpace(query), limit)
		if err != nil {
			return nil, err
		}
		items := make([]Target, 0, len(ids))
		for _, id := range ids {
			resolved, err := r.Resolve(viewer, targetType, id)
			if err == nil {
				items = append(items, resolved)
			}
		}
		return items, nil
	}
	return r.searchResourceTargets(viewer, targetType, strings.TrimSpace(query), limit)
}

type searchTargetRow struct {
	ID          uuid.UUID  `gorm:"column:id"`
	Label       string     `gorm:"column:label"`
	Subtitle    string     `gorm:"column:subtitle"`
	CoverURL    string     `gorm:"column:cover_url"`
	Username    string     `gorm:"column:username"`
	Slug        string     `gorm:"column:slug"`
	ContentType string     `gorm:"column:content_type"`
	AlbumID     *uuid.UUID `gorm:"column:album_id"`
}

func (r *Registry) searchUserTargets(query string, limit int) ([]Target, error) {
	like := searchContainsPattern(query)
	var rows []searchTargetRow
	searchQuery := r.db.Model(&model.User{}).
		Select("uuid AS id, display_name AS label, username").
		Where("is_active = ? AND (LOWER(username) LIKE ? ESCAPE '\\' OR LOWER(display_name) LIKE ? ESCAPE '\\')", true, like, like)
	searchQuery = applySearchRanking(searchQuery, []string{"users.username", "users.display_name"}, query)
	if err := searchQuery.Order("LOWER(username) ASC").Limit(limit).Scan(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]Target, 0, len(rows))
	for _, row := range rows {
		label := strings.TrimSpace(row.Label)
		if label == "" {
			label = row.Username
		}
		items = append(items, target(TargetTypeUser, row.ID, label, "blog", "/users/"+row.Username))
		items[len(items)-1].Subtitle = "@" + row.Username
	}
	return items, nil
}

func (r *Registry) searchResourceTargets(viewer Viewer, targetType, search string, limit int) ([]Target, error) {
	like := searchContainsPattern(search)
	fullUUID, prefixUUID := inspectUUIDQuery(search)
	var exactUUID uuid.UUID
	if fullUUID {
		exactUUID, _ = uuid.Parse(strings.TrimSpace(search))
	}
	var query *gorm.DB
	switch targetType {
	case "post":
		if !contentmodule.CurrentMediaSchema(r.db).ContentEntryTable {
			query = r.db.Model(&model.Post{}).
				Where("posts.status = ? AND posts.deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM podcast_episodes WHERE podcast_episodes.post_id = posts.id AND podcast_episodes.deleted_at IS NULL) AND LOWER(posts.title) LIKE ? ESCAPE '\\'", "published", like).
				Select("posts.id, posts.title AS label")
			if viewer.UserID == uuid.Nil {
				query = query.Where("posts.visibility = ?", "public")
			} else {
				query = query.Where("posts.visibility = ? OR posts.user_id = ?", "public", viewer.UserID)
			}
			break
		}
		query = r.db.Table("content_entries AS posts").
			Where("posts.kind = ? AND posts.status = ? AND posts.deleted_at IS NULL AND LOWER(posts.title) LIKE ? ESCAPE '\\'", "blog", "published", like).
			Select("posts.id, posts.title AS label")
		var ownerColumn string
		query, ownerColumn = withContentEntryOwner(query, r.db, "posts")
		if viewer.UserID == uuid.Nil {
			query = query.Where("posts.visibility = ?", "public")
		} else {
			query = query.Where("posts.visibility = ? OR "+ownerColumn+" = ?", "public", viewer.UserID)
		}
	case "short_note":
		query = r.db.Model(&model.ShortNote{}).
			Where("LOWER(short_notes.content) LIKE ? ESCAPE '\\'", like).
			Select("short_notes.id, short_notes.content AS label")
	case "thread":
		query = r.visibleForumTopics(r.db.Model(&model.ForumTopic{}), viewer).
			Where("LOWER(forum_topics.title) LIKE ? ESCAPE '\\'", like).
			Select("forum_topics.id, forum_topics.title AS label")
	case "debate":
		query = r.db.Model(&model.Debate{}).
			Where("LOWER(debates.title) LIKE ? ESCAPE '\\'", like).
			Select("debates.id, debates.title AS label")
	case "feed":
		query = r.db.Model(&model.FeedSource{}).
			Where("feed_sources.hidden = ? AND feed_sources.source_type NOT IN ? AND LOWER(feed_sources.title) LIKE ? ESCAPE '\\'", false, model.PrivateSourceTypes(), like).
			Select("feed_sources.id, feed_sources.title AS label")
	case "article":
		query = r.db.Model(&model.FeedItem{}).
			Joins("JOIN feed_sources ON feed_sources.id = feed_items.feed_source_id AND feed_sources.deleted_at IS NULL AND feed_sources.hidden = ? AND feed_sources.source_type NOT IN ?", false, model.PrivateSourceTypes()).
			Where("LOWER(feed_items.title) LIKE ? ESCAPE '\\'", like).
			Select("feed_items.id, feed_items.title AS label")
	case "artist":
		query = visibleMusicWikiEntries(r.db.Model(&model.Artist{}), viewer, "created_by").
			Where("redirect_to IS NULL AND LOWER(name) LIKE ? ESCAPE '\\'", like).
			Select("id, name AS label")
	case "album":
		query = visibleMusicWikiEntries(r.db.Model(&model.Album{}), viewer, "uploaded_by")
		if fullUUID {
			query = query.Where("(LOWER(title) LIKE ? ESCAPE '\\' OR id = ?)", like, exactUUID)
		} else if prefixUUID {
			query = query.Where("(LOWER(title) LIKE ? ESCAPE '\\' OR CAST(id AS text) LIKE ? ESCAPE '\\')", like, searchPrefixPattern(search))
		} else {
			query = query.Where("LOWER(title) LIKE ? ESCAPE '\\'", like)
		}
		query = query.Select("id, title AS label, cover_url")
	case "song":
		query = visibleMusicWikiEntries(r.db.Model(&model.Song{}), viewer, "uploaded_by")
		if fullUUID {
			query = query.Where("(LOWER(title) LIKE ? ESCAPE '\\' OR id = ?)", like, exactUUID)
		} else if prefixUUID {
			query = query.Where("(LOWER(title) LIKE ? ESCAPE '\\' OR CAST(id AS text) LIKE ? ESCAPE '\\')", like, searchPrefixPattern(search))
		} else {
			query = query.Where("LOWER(title) LIKE ? ESCAPE '\\'", like)
		}
		query = query.Select("id, title AS label, cover_url, album_id")
	case "playlist":
		query = r.db.Model(&model.Playlist{}).
			Where("LOWER(music_playlists.name) LIKE ? ESCAPE '\\'", like)
		if viewer.UserID == uuid.Nil {
			query = query.Where("music_playlists.is_public = ?", true)
		} else {
			query = query.Where("music_playlists.is_public = ? OR music_playlists.user_id = ?", true, viewer.UserID)
		}
		query = query.Select("music_playlists.id, music_playlists.name AS label")
	case "podcast":
		query = visiblePodcastChannels(r.db, r.db.Model(&model.Channel{}).Where("LOWER(channels.name) LIKE ? ESCAPE '\\'", like), viewer).
			Select("channels.id, channels.name AS label, channels.slug")
	case "episode":
		query = contentmodule.PodcastQuery(r.db).
			Where("posts.status = ? AND LOWER(posts.title) LIKE ? ESCAPE '\\'", "published", like).
			Select("episodes.episode_id AS id, posts.title AS label")
		if viewer.UserID == uuid.Nil {
			query = query.Where("posts.visibility IN ?", []string{"", "public"})
		} else {
			query = query.Where("posts.visibility IN ? OR "+contentmodule.PodcastAuthorColumn(r.db)+" = ?", []string{"", "public"}, viewer.UserID)
		}
	case "video":
		query = contentmodule.VideoQuery(r.db)
		if fullUUID {
			query = query.Where("posts.status = ? AND (LOWER(posts.title) LIKE ? ESCAPE '\\' OR videos.video_id = ? OR posts.id = ?)", "published", like, exactUUID, exactUUID)
		} else if prefixUUID {
			query = query.Where("posts.status = ? AND (LOWER(posts.title) LIKE ? ESCAPE '\\' OR CAST(videos.video_id AS text) LIKE ? ESCAPE '\\' OR CAST(posts.id AS text) LIKE ? ESCAPE '\\')", "published", like, searchPrefixPattern(search), searchPrefixPattern(search))
		} else {
			query = query.Where("posts.status = ? AND LOWER(posts.title) LIKE ? ESCAPE '\\'", "published", like)
		}
		query = query.Select("videos.video_id AS id, posts.title AS label, videos.thumbnail_url AS cover_url")
		if viewer.UserID == uuid.Nil {
			query = query.Where("posts.visibility IN ?", []string{"", "public"})
		} else {
			query = query.Where("posts.visibility IN ? OR "+contentmodule.VideoAuthorColumn(r.db)+" = ?", []string{"", "public"}, viewer.UserID)
		}
	case "person":
		if r.db.Migrator().HasTable(&model.TimelinePersonAlias{}) {
			var aliasIDs []uuid.UUID
			_ = r.db.Model(&model.TimelinePersonAlias{}).Where("LOWER(alias) LIKE ? ESCAPE '\\'", like).Pluck("person_id", &aliasIDs).Error
			base := visiblePublicOwned(r.db.Model(&model.TimelinePerson{}).Where("redirect_to IS NULL"), viewer)
			if len(aliasIDs) > 0 {
				query = base.Where("LOWER(timeline_persons.name) LIKE ? ESCAPE '\\' OR timeline_persons.id IN ?", like, aliasIDs)
			} else {
				query = base.Where("LOWER(timeline_persons.name) LIKE ? ESCAPE '\\'", like)
			}
			query = query.Select("timeline_persons.id, timeline_persons.name AS label")
		} else {
			query = visiblePublicOwned(r.db.Model(&model.TimelinePerson{}).Where("redirect_to IS NULL AND LOWER(timeline_persons.name) LIKE ? ESCAPE '\\'", like), viewer).
				Select("timeline_persons.id, timeline_persons.name AS label")
		}
	case "event":
		query = visiblePublicOwned(r.db.Model(&model.TimelineEvent{}).Where("redirect_to IS NULL AND LOWER(timeline_events.title) LIKE ? ESCAPE '\\'", like), viewer).
			Select("timeline_events.id, timeline_events.title AS label")
	case "timeline_collection":
		query = r.db.Model(&model.TimelineCollection{}).Where("LOWER(timeline_collections.title) LIKE ? ESCAPE '\\'", like).
			Select("timeline_collections.id, timeline_collections.title AS label")
	case "timeline_place":
		query = r.db.Model(&model.TimelinePlace{}).Where("redirect_to IS NULL AND (LOWER(timeline_places.canonical_name) LIKE ? ESCAPE '\\' OR LOWER(timeline_places.modern_name) LIKE ? ESCAPE '\\')", like, like).
			Select("timeline_places.id, timeline_places.canonical_name AS label")
	case "timeline_polity":
		query = r.db.Model(&model.TimelinePolity{}).Where("redirect_to IS NULL AND LOWER(timeline_polities.name) LIKE ? ESCAPE '\\'", like).
			Select("timeline_polities.id, timeline_polities.name AS label")
	case "channel":
		query = visibleBlogChannels(r.db, r.db.Model(&model.Channel{}), viewer).
			Where("LOWER(channels.name) LIKE ? ESCAPE '\\' OR LOWER(channels.slug) LIKE ? ESCAPE '\\'", like, like).
			Select("channels.id, channels.name AS label, channels.slug")
	case "collection":
		if !contentmodule.CurrentMediaSchema(r.db).ContentCollectionTable {
			query = r.db.Model(&model.Collection{}).
				Where("LOWER(collections.name) LIKE ? ESCAPE '\\'", like).
				Select("collections.id, collections.name AS label, collections.content_type")
			break
		}
		query = r.db.Model(&model.ContentCollection{}).
			Where("LOWER(content_collections.name) LIKE ? ESCAPE '\\'", like).
			Select("content_collections.id, content_collections.name AS label")
	default:
		return nil, ErrTargetUnavailable
	}

	var rankingColumns []string
	var idColumns []string
	switch targetType {
	case "post", "episode":
		rankingColumns = []string{"posts.title"}
	case "video":
		rankingColumns = []string{"posts.title"}
		idColumns = []string{"videos.video_id", "posts.id"}
	case "short_note":
		rankingColumns = []string{"short_notes.content"}
	case "thread":
		rankingColumns = []string{"forum_topics.title"}
	case "debate":
		rankingColumns = []string{"debates.title"}
	case "feed":
		rankingColumns = []string{"feed_sources.title"}
	case "article":
		rankingColumns = []string{"feed_items.title"}
	case "artist":
		rankingColumns = []string{"artists.name"}
	case "album":
		rankingColumns = []string{"albums.title"}
		idColumns = []string{"id"}
	case "song":
		rankingColumns = []string{"songs.title"}
		idColumns = []string{"id"}
	case "playlist":
		rankingColumns = []string{"music_playlists.name"}
	case "podcast":
		rankingColumns = []string{"channels.name"}
	case "person":
		rankingColumns = []string{"timeline_persons.name"}
	case "event":
		rankingColumns = []string{"timeline_events.title"}
	case "timeline_collection":
		rankingColumns = []string{"timeline_collections.title"}
	case "timeline_place":
		rankingColumns = []string{"timeline_places.canonical_name", "timeline_places.modern_name"}
	case "timeline_polity":
		rankingColumns = []string{"timeline_polities.name"}
	case "channel":
		rankingColumns = []string{"channels.name", "channels.slug"}
	case "collection":
		rankingColumns = []string{"content_collections.name"}
	}
	var orderColumn string
	switch targetType {
	case "post":
		orderColumn = "posts.created_at"
	case "article":
		orderColumn = "feed_items.created_at"
	case "episode":
		orderColumn = "episodes.created_at"
	case "video":
		orderColumn = "videos.created_at"
	default:
		orderColumn = "created_at"
	}
	query = applySearchRankingWithIDs(query, idColumns, rankingColumns, search)
	var rows []searchTargetRow
	if err := query.Order(orderColumn + " DESC").Limit(limit).Scan(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]Target, 0, len(rows))
	for _, row := range rows {
		module, path := searchTargetLocation(targetType, row)
		t := target(targetType, row.ID, row.Label, module, path)
		if row.Subtitle != "" {
			t.Subtitle = row.Subtitle
		}
		if row.CoverURL != "" {
			t.CoverURL = row.CoverURL
		}
		items = append(items, t)
	}
	return items, nil
}

func searchTargetLocation(targetType string, row searchTargetRow) (string, string) {
	switch targetType {
	case "post":
		return "blog", "/post/" + row.ID.String()
	case "short_note":
		return "blog", "/posts/notes/" + row.ID.String()
	case "thread":
		return "forum", "/topic/" + row.ID.String()
	case "debate":
		return "debate", "/" + row.ID.String()
	case "feed":
		return "feed", "/?source_id=" + row.ID.String()
	case "article":
		return "feed", "/item/" + row.ID.String()
	case "artist", "album", "song", "playlist":
		module := "music"
		path := "/" + targetType + "/" + row.ID.String()
		return module, path
	case "podcast":
		return "podcast", "/show/" + row.Slug
	case "episode":
		return "podcast", "/episode/" + row.ID.String()
	case "video":
		return "video", "/videos/watch/" + row.ID.String()
	case "person":
		return "timeline", "/person/" + row.ID.String()
	case "event":
		return "timeline", "/?event=" + row.ID.String()
	case "timeline_collection":
		return "timeline", "/?collection=" + row.ID.String()
	case "timeline_place":
		return "timeline", "/gazetteer?place=" + row.ID.String()
	case "timeline_polity":
		return "timeline", "/gazetteer?polity=" + row.ID.String()
	case "channel":
		return "blog", "/channel/" + row.Slug
	case "collection":
		return collectionTarget(model.Collection{Base: model.Base{ID: row.ID}, ContentType: row.ContentType})
	default:
		return "", ""
	}
}

func podcastReferenceVisible(post *model.Post, viewer Viewer) bool {
	if post.Visibility == "" || post.Visibility == "public" {
		return true
	}
	return viewer.UserID != uuid.Nil && post.UserID == viewer.UserID
}

func videoReferenceVisible(video model.Video, viewer Viewer) bool {
	if video.Visibility == "" || video.Visibility == "public" {
		return true
	}
	return viewer.UserID != uuid.Nil && video.UserID == viewer.UserID
}

func visibleMusicWikiEntries(db *gorm.DB, viewer Viewer, ownerColumn string) *gorm.DB {
	if viewer.UserID != uuid.Nil {
		return db.Where("(lifecycle_status = ? OR (lifecycle_status = ? AND "+ownerColumn+" = ?))", model.MusicLifecycleActive, model.MusicLifecycleDraft, viewer.UserID)
	}
	return db.Where("lifecycle_status = ?", model.MusicLifecycleActive)
}

func (r *Registry) searchResourceIDs(viewer Viewer, targetType, search string, limit int) ([]uuid.UUID, error) {
	like := searchContainsPattern(search)
	var query *gorm.DB
	idColumn := "id"
	createdAtColumn := "created_at"
	switch targetType {
	case "post":
		if !contentmodule.CurrentMediaSchema(r.db).ContentEntryTable {
			query = r.db.Model(&model.Post{}).Where("LOWER(posts.title) LIKE ? ESCAPE '\\' AND posts.status = ? AND posts.deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM podcast_episodes WHERE podcast_episodes.post_id = posts.id AND podcast_episodes.deleted_at IS NULL)", like, "published")
			if viewer.UserID == uuid.Nil {
				query = query.Where("posts.visibility = ?", "public")
			} else {
				query = query.Where("posts.visibility = ? OR posts.user_id = ?", "public", viewer.UserID)
			}
			idColumn = "posts.id"
			createdAtColumn = "posts.created_at"
			break
		}
		query = r.db.Table("content_entries AS content_entries").Where("content_entries.kind = ? AND content_entries.status = ? AND content_entries.deleted_at IS NULL AND LOWER(content_entries.title) LIKE ? ESCAPE '\\'", "blog", "published", like)
		var ownerColumn string
		query, ownerColumn = withContentEntryOwner(query, r.db, "content_entries")
		if viewer.UserID == uuid.Nil {
			query = query.Where("content_entries.visibility = ?", "public")
		} else {
			query = query.Where("content_entries.visibility = ? OR "+ownerColumn+" = ?", "public", viewer.UserID)
		}
		idColumn = "content_entries.id"
		createdAtColumn = "content_entries.created_at"
	case "short_note":
		query = r.db.Model(&model.ShortNote{}).Where("LOWER(content) LIKE ? ESCAPE '\\'", like)
	case "thread":
		query = r.visibleForumTopics(r.db.Model(&model.ForumTopic{}), viewer).Where("LOWER(title) LIKE ? ESCAPE '\\'", like)
	case "debate":
		query = r.db.Model(&model.Debate{}).Where("LOWER(title) LIKE ? ESCAPE '\\'", like)
	case "feed":
		query = r.db.Model(&model.FeedSource{}).Where("hidden = ? AND source_type NOT IN ? AND LOWER(title) LIKE ? ESCAPE '\\'", false, model.PrivateSourceTypes(), like)
	case "article":
		query = r.db.Model(&model.FeedItem{}).Joins("JOIN feed_sources ON feed_sources.id = feed_items.feed_source_id AND feed_sources.deleted_at IS NULL AND feed_sources.hidden = ? AND feed_sources.source_type NOT IN ?", false, model.PrivateSourceTypes()).Where("LOWER(feed_items.title) LIKE ? ESCAPE '\\'", like)
		idColumn = "feed_items.id"
		createdAtColumn = "feed_items.created_at"
	case "artist":
		query = visibleMusicWikiEntries(r.db.Model(&model.Artist{}), viewer, "created_by").
			Where("redirect_to IS NULL AND LOWER(name) LIKE ? ESCAPE '\\'", like)
	case "album":
		query = visibleMusicWikiEntries(r.db.Model(&model.Album{}), viewer, "uploaded_by").Where("LOWER(title) LIKE ? ESCAPE '\\'", like)
	case "song":
		query = visibleMusicWikiEntries(r.db.Model(&model.Song{}), viewer, "uploaded_by").Where("LOWER(title) LIKE ? ESCAPE '\\'", like)
	case "playlist":
		query = r.db.Model(&model.Playlist{}).Where("LOWER(name) LIKE ? ESCAPE '\\'", like).Where("is_public = ?", true)
		if viewer.UserID != uuid.Nil {
			query = r.db.Model(&model.Playlist{}).Where("LOWER(name) LIKE ? ESCAPE '\\'", like).Where("is_public = ? OR user_id = ?", true, viewer.UserID)
		}
	case "podcast":
		query = visiblePodcastChannels(r.db, r.db.Model(&model.Channel{}).Where("LOWER(name) LIKE ? ESCAPE '\\'", like), viewer)
	case "episode":
		query = contentmodule.PodcastQuery(r.db).Where("posts.status = ? AND LOWER(posts.title) LIKE ? ESCAPE '\\'", "published", like)
		if viewer.UserID == uuid.Nil {
			query = query.Where("posts.visibility IN ?", []string{"", "public"})
		} else {
			query = query.Where("posts.visibility IN ? OR "+contentmodule.PodcastAuthorColumn(r.db)+" = ?", []string{"", "public"}, viewer.UserID)
		}
		idColumn = "episodes.episode_id"
		createdAtColumn = "episodes.created_at"
	case "video":
		query = contentmodule.VideoQuery(r.db).Where("posts.status = ? AND LOWER(posts.title) LIKE ? ESCAPE '\\'", "published", like)
		if viewer.UserID == uuid.Nil {
			query = query.Where("posts.visibility IN ?", []string{"", "public"})
		} else {
			query = query.Where("posts.visibility IN ? OR "+contentmodule.VideoAuthorColumn(r.db)+" = ?", []string{"", "public"}, viewer.UserID)
		}
		idColumn = "videos.video_id"
		createdAtColumn = "videos.created_at"
	case "person":
		query = visiblePublicOwned(r.db.Model(&model.TimelinePerson{}).Where("redirect_to IS NULL AND LOWER(name) LIKE ? ESCAPE '\\'", like), viewer)
	case "event":
		query = visiblePublicOwned(r.db.Model(&model.TimelineEvent{}).Where("redirect_to IS NULL AND LOWER(title) LIKE ? ESCAPE '\\'", like), viewer)
	case "timeline_collection":
		query = r.db.Model(&model.TimelineCollection{}).Where("LOWER(title) LIKE ? ESCAPE '\\'", like)
	case "timeline_place":
		query = r.db.Model(&model.TimelinePlace{}).Where("redirect_to IS NULL AND (LOWER(canonical_name) LIKE ? ESCAPE '\\' OR LOWER(modern_name) LIKE ? ESCAPE '\\')", like, like)
	case "timeline_polity":
		query = r.db.Model(&model.TimelinePolity{}).Where("redirect_to IS NULL AND LOWER(name) LIKE ? ESCAPE '\\'", like)
	case "channel":
		query = visibleBlogChannels(r.db, r.db.Model(&model.Channel{}), viewer).
			Where("LOWER(channels.name) LIKE ? ESCAPE '\\' OR LOWER(channels.slug) LIKE ? ESCAPE '\\'", like, like)
	case "collection":
		if !contentmodule.CurrentMediaSchema(r.db).ContentCollectionTable {
			query = r.db.Model(&model.Collection{}).Where("LOWER(collections.name) LIKE ? ESCAPE '\\'", like)
			idColumn = "collections.id"
			createdAtColumn = "collections.created_at"
			break
		}
		query = r.db.Model(&model.ContentCollection{}).Where("LOWER(content_collections.name) LIKE ? ESCAPE '\\'", like)
		idColumn = "content_collections.id"
		createdAtColumn = "content_collections.created_at"
	case "comment":
		query = r.db.Model(&model.CommentEntry{}).Where("status = ? AND LOWER(content) LIKE ? ESCAPE '\\'", "active", like)
	}
	if query == nil {
		return nil, ErrTargetUnavailable
	}
	var ids []uuid.UUID
	if err := query.Order(createdAtColumn+" DESC").Limit(limit).Pluck(idColumn, &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

func (r *Registry) resolveComment(viewer Viewer, id uuid.UUID) (Target, error) {
	var row model.CommentEntry
	if err := r.db.Where("status IN ?", []string{"active", "auto_folded"}).First(&row, "id = ?", id).Error; err != nil {
		return Target{}, targetError(err)
	}
	var discussion model.DiscussionTarget
	if err := r.db.First(&discussion, "id = ?", row.TargetID).Error; err != nil {
		return Target{}, targetError(err)
	}
	targetType, ok := referenceTypeForDiscussionKind(discussion.Kind)
	if !ok {
		return Target{}, ErrTargetUnavailable
	}
	parent, err := r.Resolve(viewer, targetType, discussion.ResourceID)
	if err != nil {
		return Target{}, err
	}
	path := parent.Path
	rootID := row.ID
	if row.RootID != nil {
		rootID = *row.RootID
	}
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	path += separator + "comment_id=" + row.ID.String() + "#comment-" + rootID.String()
	return target("comment", row.ID, truncatedLabel(row.Content), parent.Module, path), nil
}

func referenceTypeForDiscussionKind(kind string) (string, bool) {
	switch kind {
	case "blog_post":
		return "post", true
	case "short_note":
		return "short_note", true
	case "forum_topic":
		return "thread", true
	case "debate":
		return "debate", true
	case "feed_article":
		return "article", true
	case "music_artist":
		return "artist", true
	case "music_album":
		return "album", true
	case "music_song":
		return "song", true
	case "podcast_episode":
		return "episode", true
	case "video":
		return "video", true
	case "timeline_person":
		return "person", true
	case "timeline_event":
		return "event", true
	default:
		return "", false
	}
}

func visiblePublicOwned(query *gorm.DB, viewer Viewer) *gorm.DB {
	if viewer.UserID == uuid.Nil {
		return query.Where("is_public = ?", true)
	}
	return query.Where("is_public = ? OR user_id = ?", true, viewer.UserID)
}

func visiblePodcastChannels(db *gorm.DB, query *gorm.DB, viewer Viewer) *gorm.DB {
	capabilities := contentmodule.CurrentMediaSchema(db)
	if !capabilities.ContentEntryTable || !capabilities.ContentEpisodeExtensionTable {
		visibility := "p.visibility IN ?"
		args := []interface{}{[]string{"", "public"}}
		if viewer.UserID != uuid.Nil {
			visibility = "(p.visibility IN ? OR p.user_id = ?)"
			args = append(args, viewer.UserID)
		}
		return query.Where(`EXISTS (
			SELECT 1 FROM posts p
			JOIN podcast_episodes pe ON pe.post_id = p.id
			WHERE p.channel_id = channels.id AND p.deleted_at IS NULL AND p.status = 'published' AND `+visibility+`
		)`, args...)
	}

	visibility := "p.visibility IN ?"
	args := []interface{}{[]string{"", "public"}}
	authorColumn := "p.author_id"
	legacyJoin := ""
	legacyPostIDColumn := "pe.legacy_post_id"
	if !capabilities.ContentEpisodeExtensionLegacyID {
		legacyPostIDColumn = "p.id"
	}
	if !capabilities.ContentEntryAuthor {
		legacyJoin = "LEFT JOIN posts legacy_p ON legacy_p.id = " + legacyPostIDColumn + " AND legacy_p.deleted_at IS NULL"
		authorColumn = "legacy_p.user_id"
	}
	if viewer.UserID != uuid.Nil {
		visibility = "(p.visibility IN ? OR " + authorColumn + " = ?)"
		args = append(args, viewer.UserID)
	}
	return query.Where(`EXISTS (
		SELECT 1 FROM content_entries p
		JOIN content_episode_extensions pe ON pe.content_id = p.id
		`+legacyJoin+`
		WHERE p.channel_id = channels.id AND p.deleted_at IS NULL AND p.status = 'published' AND `+visibility+`
	)`, args...)
}

func visibleBlogChannels(db *gorm.DB, query *gorm.DB, viewer Viewer) *gorm.DB {
	capabilities := contentmodule.CurrentMediaSchema(db)
	if !capabilities.ContentEntryTable {
		visibility := "p.visibility = ?"
		args := []interface{}{"public"}
		if viewer.UserID != uuid.Nil {
			visibility = "(p.visibility = ? OR p.user_id = ?)"
			args = append(args, viewer.UserID)
		}
		return query.Where(`EXISTS (
			SELECT 1 FROM posts p
			WHERE p.channel_id = channels.id
				AND p.deleted_at IS NULL
				AND p.status = 'published'
				AND NOT EXISTS (
					SELECT 1 FROM podcast_episodes pe
					WHERE pe.post_id = p.id AND pe.deleted_at IS NULL
				)
				AND `+visibility+`
		)`, args...)
	}

	visibility := "p.visibility = ?"
	args := []interface{}{"public"}
	authorColumn := "p.author_id"
	legacyJoin := ""
	if !capabilities.ContentEntryAuthor {
		legacyJoin = "LEFT JOIN posts legacy_p ON legacy_p.id = p.id AND legacy_p.deleted_at IS NULL"
		authorColumn = "legacy_p.user_id"
	}
	if viewer.UserID != uuid.Nil {
		visibility = "(p.visibility = ? OR " + authorColumn + " = ?)"
		args = append(args, viewer.UserID)
	}
	return query.Where(`EXISTS (
		SELECT 1 FROM content_entries p
		`+legacyJoin+`
		WHERE p.channel_id = channels.id
			AND p.deleted_at IS NULL
			AND p.kind = 'blog'
			AND p.status = 'published'
			AND `+visibility+`
	)`, args...)
}

func (r *Registry) visibleForumTopics(query *gorm.DB, viewer Viewer) *gorm.DB {
	if !model.HasTableCached(r.db, &model.ForumCategoryPermission{}) {
		return query
	}
	if viewer.UserID != uuid.Nil {
		var user model.User
		if err := r.db.Select("role").First(&user, "uuid = ?", viewer.UserID).Error; err == nil && (user.Role == "admin" || user.Role == "owner") {
			return query
		}
	}
	base := `NOT EXISTS (
		SELECT 1 FROM forum_category_permissions fcp
		WHERE fcp.category_id = forum_topics.category_id AND fcp.deleted_at IS NULL
	)`
	if viewer.UserID == uuid.Nil {
		return query.Where(base)
	}
	allowed := `EXISTS (
		SELECT 1 FROM forum_category_permissions fcp
		JOIN forum_group_members fgm ON fgm.group_id = fcp.group_id AND fgm.deleted_at IS NULL
		WHERE fcp.category_id = forum_topics.category_id AND fcp.can_view = ?
			AND fcp.deleted_at IS NULL AND fgm.user_id = ?
	)`
	return query.Where("("+base+" OR "+allowed+")", true, viewer.UserID)
}

func collectionTarget(row model.Collection) (string, string) {
	switch row.ContentType {
	case "video":
		return "video", "/?collection_id=" + row.ID.String()
	case "podcast":
		return "podcast", "/?collection_id=" + row.ID.String()
	default:
		return "blog", "/collection/" + row.ID.String()
	}
}

func escapedSearchTerm(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var builder strings.Builder
	builder.Grow(len(value))
	for _, character := range value {
		switch character {
		case '\\', '%', '_':
			builder.WriteByte('\\')
		}
		builder.WriteRune(character)
	}
	return builder.String()
}

func searchContainsPattern(value string) string {
	return "%" + escapedSearchTerm(value) + "%"
}

func searchPrefixPattern(value string) string {
	return escapedSearchTerm(value) + "%"
}

func inspectUUIDQuery(value string) (isFullUUID bool, isPrefix bool) {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if len(trimmed) == 0 {
		return false, false
	}
	if _, err := uuid.Parse(trimmed); err == nil {
		return true, false
	}
	if len(trimmed) >= 4 {
		validHex := true
		for _, r := range trimmed {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || r == '-') {
				validHex = false
				break
			}
		}
		if validHex {
			return false, true
		}
	}
	return false, false
}

func withContentEntryOwner(query *gorm.DB, db *gorm.DB, alias string) (*gorm.DB, string) {
	if contentmodule.CurrentMediaSchema(db).ContentEntryAuthor {
		return query, alias + ".author_id"
	}
	legacyAlias := "legacy_" + alias
	query = query.Joins("LEFT JOIN posts AS " + legacyAlias + " ON " + legacyAlias + ".id = " + alias + ".id AND " + legacyAlias + ".deleted_at IS NULL")
	return query, legacyAlias + ".user_id"
}

func applySearchRanking(query *gorm.DB, columns []string, value string) *gorm.DB {
	return applySearchRankingWithIDs(query, nil, columns, value)
}

func applySearchRankingWithIDs(query *gorm.DB, idColumns []string, columns []string, value string) *gorm.DB {
	exact := strings.ToLower(strings.TrimSpace(value))
	if exact == "" || (len(columns) == 0 && len(idColumns) == 0) {
		return query
	}
	prefix := searchPrefixPattern(value)
	fullUUID, prefixUUID := inspectUUIDQuery(value)
	var exactUUID uuid.UUID
	if fullUUID {
		exactUUID, _ = uuid.Parse(exact)
	}

	parts := make([]string, 0, len(idColumns)+len(columns)*2+1)
	args := make([]interface{}, 0, len(idColumns)+len(columns)*2)

	if fullUUID && len(idColumns) > 0 {
		for _, col := range idColumns {
			parts = append(parts, "WHEN "+col+" = ? THEN 0")
			args = append(args, exactUUID)
		}
	}

	for _, column := range columns {
		parts = append(parts, "WHEN LOWER(COALESCE("+column+", '')) = ? THEN 1")
		args = append(args, exact)
		parts = append(parts, "WHEN LOWER(COALESCE("+column+", '')) LIKE ? ESCAPE '\\' THEN 2")
		args = append(args, prefix)
	}

	if prefixUUID && len(idColumns) > 0 {
		for _, col := range idColumns {
			parts = append(parts, "WHEN CAST("+col+" AS text) LIKE ? ESCAPE '\\' THEN 3")
			args = append(args, prefix)
		}
	}

	parts = append(parts, "ELSE 4 END ASC")
	return query.Order(gorm.Expr("CASE "+strings.Join(parts, " "), args...))
}

func target(targetType string, id uuid.UUID, label, module, path string) Target {
	return Target{Type: targetType, ID: id, Label: strings.TrimSpace(label), Module: module, Path: path, Available: true}
}

func targetError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrTargetUnavailable
	}
	return err
}

func truncatedLabel(content string) string {
	runes := []rune(strings.TrimSpace(content))
	if len(runes) <= 60 {
		return string(runes)
	}
	return fmt.Sprintf("%s...", string(runes[:60]))
}

var referenceHTMLTagPattern = regexp.MustCompile(`<[^>]*>`)

func referenceExcerpt(raw string, maxRunes int) string {
	cleaned := strings.Join(strings.Fields(referenceHTMLTagPattern.ReplaceAllString(raw, " ")), " ")
	if cleaned == "" {
		return ""
	}
	if maxRunes <= 0 {
		maxRunes = 160
	}
	runes := []rune(cleaned)
	if len(runes) <= maxRunes {
		return cleaned
	}
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}

func firstReferenceExcerpt(maxRunes int, candidates ...string) string {
	for _, candidate := range candidates {
		if excerpt := referenceExcerpt(candidate, maxRunes); excerpt != "" {
			return excerpt
		}
	}
	return ""
}

func publicUserDisplayName(user *model.User) string {
	if user == nil {
		return ""
	}
	if name := strings.TrimSpace(user.DisplayName); name != "" {
		return name
	}
	return strings.TrimSpace(user.Username)
}

func nonZeroTimePtr(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	copyValue := value
	return &copyValue
}

func timePtrOrFallback(primary *time.Time, fallback time.Time) *time.Time {
	if primary != nil && !primary.IsZero() {
		copyValue := *primary
		return &copyValue
	}
	return nonZeroTimePtr(fallback)
}

func (r *Registry) postSourceName(channelID, authorID *uuid.UUID) string {
	if channelID != nil && *channelID != uuid.Nil && model.HasTableCached(r.db, &model.Channel{}) {
		var channel model.Channel
		if err := r.db.Select("name").First(&channel, "id = ?", *channelID).Error; err == nil {
			if name := strings.TrimSpace(channel.Name); name != "" {
				return name
			}
		}
	}
	if authorID != nil && *authorID != uuid.Nil && model.HasTableCached(r.db, &model.User{}) {
		var user model.User
		if err := r.db.Select("display_name, username").First(&user, "uuid = ?", *authorID).Error; err == nil {
			return publicUserDisplayName(&user)
		}
	}
	return ""
}
