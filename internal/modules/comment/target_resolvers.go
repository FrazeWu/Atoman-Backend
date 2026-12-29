package comment

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"strings"

	"atoman/internal/model"
	contentmodule "atoman/internal/modules/content"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	markLabelPinned     = "置顶"
	markLabelBestAnswer = "最佳回答"
)

type databaseTargetResolvers struct {
	db *gorm.DB
}

func NewTargetRegistry(db *gorm.DB) *TargetRegistry {
	resolvers := &databaseTargetResolvers{db: db}
	return &TargetRegistry{resolvers: map[string]TargetResolver{
		TargetKindBlogPost:       targetResolverFunc(resolvers.resolveBlogPost),
		TargetKindShortNote:      targetResolverFunc(resolvers.resolveShortNote),
		TargetKindVideo:          targetResolverFunc(resolvers.resolveVideo),
		TargetKindPodcastEpisode: targetResolverFunc(resolvers.resolvePodcastEpisode),
		TargetKindFeedArticle:    targetResolverFunc(resolvers.resolveFeedArticle),
		TargetKindMusicArtist:    targetResolverFunc(resolvers.resolveMusicArtist),
		TargetKindMusicAlbum:     targetResolverFunc(resolvers.resolveMusicAlbum),
		TargetKindMusicSong:      targetResolverFunc(resolvers.resolveMusicSong),
		TargetKindForumTopic:     targetResolverFunc(resolvers.resolveForumTopic),
		TargetKindDebate:         targetResolverFunc(resolvers.resolveDebate),
		TargetKindTimelineEvent:  targetResolverFunc(resolvers.resolveTimelineEvent),
		TargetKindTimelinePerson: targetResolverFunc(resolvers.resolveTimelinePerson),
		TargetKindBookWork:       targetResolverFunc(resolvers.resolveBookWork),
		TargetKindBookPassage:    targetResolverFunc(resolvers.resolveBookPassage),
		TargetKindBookList:       targetResolverFunc(resolvers.resolveBookList),
	}}
}

func (r *databaseTargetResolvers) resolveShortNote(_ Viewer, resourceID uuid.UUID) (ResolvedTarget, error) {
	var note model.ShortNote
	if err := r.db.First(&note, "id = ?", resourceID).Error; err != nil {
		return ResolvedTarget{}, targetLookupError(TargetKindShortNote, resourceID, err)
	}
	return ownedTarget(TargetKindShortNote, note.ID, note.UserID, true, 0, markLabelPinned), nil
}

func (r *databaseTargetResolvers) resolveBlogPost(viewer Viewer, resourceID uuid.UUID) (ResolvedTarget, error) {
	var entry model.ContentEntry
	if err := r.db.Where("id = ? AND kind = ?", resourceID, "blog").First(&entry).Error; err != nil {
		return ResolvedTarget{}, targetLookupError(TargetKindBlogPost, resourceID, err)
	}
	if entry.AuthorID == nil {
		return ResolvedTarget{}, fmt.Errorf("%w: blog post %s has no author", ErrInvalidTargetResource, resourceID)
	}
	visible, err := r.canViewPublishedContent(viewer, *entry.AuthorID, &entry.ChannelID, entry.Status, entry.Visibility)
	if err != nil {
		return ResolvedTarget{}, err
	}
	return ownedTarget(TargetKindBlogPost, entry.ID, *entry.AuthorID, visible, 0, markLabelPinned), nil
}

func (r *databaseTargetResolvers) resolveVideo(viewer Viewer, resourceID uuid.UUID) (ResolvedTarget, error) {
	video, err := contentmodule.LoadVideo(r.db, contentmodule.VideoQuery(r.db).Where("videos.video_id = ?", resourceID))
	if err != nil {
		return ResolvedTarget{}, targetLookupError(TargetKindVideo, resourceID, err)
	}
	visible, err := r.canViewPublishedContent(viewer, video.UserID, video.ChannelID, video.Status, video.Visibility)
	if err != nil {
		return ResolvedTarget{}, err
	}
	return ownedTarget(TargetKindVideo, video.ID, video.UserID, visible, video.DurationSec, markLabelPinned), nil
}

func (r *databaseTargetResolvers) resolvePodcastEpisode(viewer Viewer, resourceID uuid.UUID) (ResolvedTarget, error) {
	episode, err := contentmodule.LoadPodcastEpisode(r.db, contentmodule.PodcastQuery(r.db).Where("episodes.episode_id = ?", resourceID))
	if err != nil {
		return ResolvedTarget{}, targetLookupError(TargetKindPodcastEpisode, resourceID, err)
	}
	if episode.Post == nil {
		return ResolvedTarget{}, fmt.Errorf("%w: podcast episode %s has no post", ErrInvalidTargetResource, resourceID)
	}
	visible, err := r.canViewPublishedContent(
		viewer,
		episode.Post.UserID,
		episode.Post.ChannelID,
		episode.Post.Status,
		episode.Post.Visibility,
	)
	if err != nil {
		return ResolvedTarget{}, err
	}
	return ownedTarget(
		TargetKindPodcastEpisode,
		episode.ID,
		episode.Post.UserID,
		visible,
		episode.DurationSec,
		markLabelPinned,
	), nil
}

func (r *databaseTargetResolvers) resolveFeedArticle(_ Viewer, resourceID uuid.UUID) (ResolvedTarget, error) {
	var item model.FeedItem
	if err := r.db.Preload("FeedSource").First(&item, "id = ?", resourceID).Error; err != nil {
		return ResolvedTarget{}, targetLookupError(TargetKindFeedArticle, resourceID, err)
	}
	if item.FeedSource == nil {
		return ResolvedTarget{}, fmt.Errorf("%w: feed article %s has no source", ErrInvalidTargetResource, resourceID)
	}
	resourceKey, err := normalizeArticleURL(item.Link)
	if err != nil {
		return ResolvedTarget{}, fmt.Errorf("%w: feed article %s: %v", ErrInvalidTargetResource, resourceID, err)
	}
	return ResolvedTarget{
		Kind:        TargetKindFeedArticle,
		ResourceID:  resourceID,
		ResourceKey: resourceKey,
		// 私有来源的条目不开放公开评论。
		Visible:     !item.FeedSource.Hidden && !item.FeedSource.Kind().IsPrivate(),
	}, nil
}

func (r *databaseTargetResolvers) resolveMusicArtist(_ Viewer, resourceID uuid.UUID) (ResolvedTarget, error) {
	var artist model.Artist
	if err := r.db.First(&artist, "id = ?", resourceID).Error; err != nil {
		return ResolvedTarget{}, targetLookupError(TargetKindMusicArtist, resourceID, err)
	}
	return communityTarget(TargetKindMusicArtist, artist.ID, !isMusicClosed(artist.EntryStatus)), nil
}

func (r *databaseTargetResolvers) resolveMusicAlbum(_ Viewer, resourceID uuid.UUID) (ResolvedTarget, error) {
	var album model.Album
	if err := r.db.First(&album, "id = ?", resourceID).Error; err != nil {
		return ResolvedTarget{}, targetLookupError(TargetKindMusicAlbum, resourceID, err)
	}
	visible := !isMusicClosed(album.EntryStatus) && !isMusicClosed(album.Status)
	return communityTarget(TargetKindMusicAlbum, album.ID, visible), nil
}

func (r *databaseTargetResolvers) resolveMusicSong(_ Viewer, resourceID uuid.UUID) (ResolvedTarget, error) {
	var song model.Song
	if err := r.db.First(&song, "id = ?", resourceID).Error; err != nil {
		return ResolvedTarget{}, targetLookupError(TargetKindMusicSong, resourceID, err)
	}
	target := communityTarget(TargetKindMusicSong, song.ID, !isMusicClosed(song.Status))
	target.DurationSec = song.DurationSec
	return target, nil
}

func (r *databaseTargetResolvers) resolveForumTopic(_ Viewer, resourceID uuid.UUID) (ResolvedTarget, error) {
	var topic model.ForumTopic
	if err := r.db.First(&topic, "id = ?", resourceID).Error; err != nil {
		return ResolvedTarget{}, targetLookupError(TargetKindForumTopic, resourceID, err)
	}
	target := ownedTarget(TargetKindForumTopic, topic.ID, topic.UserID, true, 0, markLabelBestAnswer)
	target.Locked = topic.Closed
	return target, nil
}

func (r *databaseTargetResolvers) resolveDebate(_ Viewer, resourceID uuid.UUID) (ResolvedTarget, error) {
	var debate model.Debate
	if err := r.db.First(&debate, "id = ?", resourceID).Error; err != nil {
		return ResolvedTarget{}, targetLookupError(TargetKindDebate, resourceID, err)
	}
	return ownedTarget(TargetKindDebate, debate.ID, debate.UserID, true, 0, markLabelPinned), nil
}

func (r *databaseTargetResolvers) resolveBookWork(_ Viewer, resourceID uuid.UUID) (ResolvedTarget, error) {
	seen := map[uuid.UUID]bool{}
	for !seen[resourceID] {
		seen[resourceID] = true
		var work model.BookWork
		if err := r.db.Clauses(clause.Locking{Strength: "SHARE"}).First(&work, "id = ?", resourceID).Error; err != nil {
			return ResolvedTarget{}, targetLookupError(TargetKindBookWork, resourceID, err)
		}
		if work.LifecycleStatus == model.BookLifecycleStatusMerged && work.RedirectTo != nil {
			resourceID = *work.RedirectTo
			continue
		}
		if work.LifecycleStatus != model.BookLifecycleStatusActive || work.EditStatus == model.BookEditStatusClosed {
			return ResolvedTarget{}, ErrTargetNotFound
		}
		return communityTarget(TargetKindBookWork, work.ID, true), nil
	}
	return ResolvedTarget{}, ErrTargetNotFound
}

func (r *databaseTargetResolvers) resolveBookList(_ Viewer, resourceID uuid.UUID) (ResolvedTarget, error) {
	var list model.BookList
	if err := r.db.Clauses(clause.Locking{Strength: "SHARE"}).Where("id = ? AND visibility = 'public' AND published_at IS NOT NULL", resourceID).First(&list).Error; err != nil {
		return ResolvedTarget{}, targetLookupError(TargetKindBookList, resourceID, err)
	}
	return ownedTarget(TargetKindBookList, list.ID, list.UserID, true, 0, markLabelPinned), nil
}

func (r *databaseTargetResolvers) resolveTimelineEvent(_ Viewer, resourceID uuid.UUID) (ResolvedTarget, error) {
	var event model.TimelineEvent
	if err := r.db.First(&event, "id = ?", resourceID).Error; err != nil {
		return ResolvedTarget{}, targetLookupError(TargetKindTimelineEvent, resourceID, err)
	}
	return ownedTarget(TargetKindTimelineEvent, event.ID, event.UserID, event.IsPublic, 0, markLabelPinned), nil
}

func (r *databaseTargetResolvers) resolveTimelinePerson(_ Viewer, resourceID uuid.UUID) (ResolvedTarget, error) {
	var person model.TimelinePerson
	if err := r.db.First(&person, "id = ?", resourceID).Error; err != nil {
		return ResolvedTarget{}, targetLookupError(TargetKindTimelinePerson, resourceID, err)
	}
	return ownedTarget(TargetKindTimelinePerson, person.ID, person.UserID, person.IsPublic, 0, markLabelPinned), nil
}

func (r *databaseTargetResolvers) canViewPublishedContent(
	viewer Viewer,
	ownerID uuid.UUID,
	channelID *uuid.UUID,
	status string,
	visibility string,
) (bool, error) {
	if viewerOwns(viewer, ownerID) {
		return true, nil
	}
	if status != "published" {
		return false, nil
	}
	switch visibility {
	case "", "public":
		return true, nil
	case "private":
		return false, nil
	case "followers":
		if viewer.UserID == nil || channelID == nil {
			return false, nil
		}
		return r.isChannelSubscriber(*viewer.UserID, *channelID)
	default:
		return false, nil
	}
}

func (r *databaseTargetResolvers) isChannelSubscriber(userID uuid.UUID, channelID uuid.UUID) (bool, error) {
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("internal_channel:"+channelID.String())))
	var source model.FeedSource
	if err := r.db.Where("hash = ?", hash).First(&source).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("resolve channel subscription source: %w", err)
	}

	var count int64
	if err := r.db.Model(&model.Subscription{}).
		Where("user_id = ? AND feed_source_id = ?", userID, source.ID).
		Count(&count).Error; err != nil {
		return false, fmt.Errorf("resolve channel subscription: %w", err)
	}
	return count > 0, nil
}

func targetLookupError(kind string, resourceID uuid.UUID, err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("%w: %s %s", ErrTargetNotFound, kind, resourceID)
	}
	return fmt.Errorf("resolve %s %s: %w", kind, resourceID, err)
}

func ownedTarget(kind string, resourceID uuid.UUID, ownerID uuid.UUID, visible bool, durationSec int, markLabel string) ResolvedTarget {
	return ResolvedTarget{
		Kind:        kind,
		ResourceID:  resourceID,
		ResourceKey: resourceID.String(),
		OwnerID:     &ownerID,
		Visible:     visible,
		DurationSec: durationSec,
		MarkLabel:   markLabel,
	}
}

func communityTarget(kind string, resourceID uuid.UUID, visible bool) ResolvedTarget {
	return ResolvedTarget{Kind: kind, ResourceID: resourceID, ResourceKey: resourceID.String(), Visible: visible}
}

func viewerOwns(viewer Viewer, ownerID uuid.UUID) bool {
	return viewer.UserID != nil && *viewer.UserID == ownerID
}

func isMusicClosed(status string) bool {
	return strings.ToLower(strings.TrimSpace(status)) == "closed"
}

func normalizeArticleURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.Opaque != "" || parsed.User != nil {
		return "", errors.New("original URL must be an absolute HTTP(S) URL")
	}
	hostname := strings.ToLower(parsed.Hostname())
	if hostname == "" {
		return "", errors.New("original URL must have a hostname")
	}
	port := parsed.Port()
	if (parsed.Scheme == "http" && port == "80") || (parsed.Scheme == "https" && port == "443") {
		port = ""
	}
	switch {
	case port != "":
		parsed.Host = net.JoinHostPort(hostname, port)
	case strings.Contains(hostname, ":"):
		parsed.Host = "[" + hostname + "]"
	default:
		parsed.Host = hostname
	}

	normalizedPath, err := normalizeEscapedPath(parsed.EscapedPath())
	if err != nil {
		return "", err
	}
	cleanPath := path.Clean(normalizedPath)
	if cleanPath == "." {
		cleanPath = "/"
	}
	decodedPath, err := url.PathUnescape(cleanPath)
	if err != nil {
		return "", err
	}
	parsed.Path = decodedPath
	parsed.RawPath = cleanPath
	parsed.Fragment = ""
	parsed.RawFragment = ""
	parsed.ForceQuery = false

	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return "", err
	}
	for key := range query {
		lowerKey := strings.ToLower(key)
		if strings.HasPrefix(lowerKey, "utm_") ||
			lowerKey == "fbclid" ||
			lowerKey == "gclid" ||
			lowerKey == "mc_cid" ||
			lowerKey == "mc_eid" ||
			lowerKey == "ref" ||
			lowerKey == "ref_src" ||
			lowerKey == "source" {
			query.Del(key)
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func normalizeEscapedPath(escapedPath string) (string, error) {
	const upperHex = "0123456789ABCDEF"
	var normalized strings.Builder
	normalized.Grow(len(escapedPath))
	for i := 0; i < len(escapedPath); i++ {
		if escapedPath[i] != '%' {
			normalized.WriteByte(escapedPath[i])
			continue
		}
		if i+2 >= len(escapedPath) {
			return "", errors.New("incomplete percent escape in URL path")
		}
		high, ok := hexValue(escapedPath[i+1])
		if !ok {
			return "", errors.New("invalid percent escape in URL path")
		}
		low, ok := hexValue(escapedPath[i+2])
		if !ok {
			return "", errors.New("invalid percent escape in URL path")
		}
		decoded := high<<4 | low
		if isRFC3986Unreserved(decoded) {
			normalized.WriteByte(decoded)
		} else {
			normalized.WriteByte('%')
			normalized.WriteByte(upperHex[decoded>>4])
			normalized.WriteByte(upperHex[decoded&0x0f])
		}
		i += 2
	}
	return normalized.String(), nil
}

func hexValue(value byte) (byte, bool) {
	switch {
	case value >= '0' && value <= '9':
		return value - '0', true
	case value >= 'a' && value <= 'f':
		return value - 'a' + 10, true
	case value >= 'A' && value <= 'F':
		return value - 'A' + 10, true
	default:
		return 0, false
	}
}

func isRFC3986Unreserved(value byte) bool {
	return value >= 'a' && value <= 'z' ||
		value >= 'A' && value <= 'Z' ||
		value >= '0' && value <= '9' ||
		value == '-' || value == '.' || value == '_' || value == '~'
}
