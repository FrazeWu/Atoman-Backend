package blog

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"atoman/internal/feedlanguage"
	"atoman/internal/model"
	"atoman/internal/modules/lifecycle"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/contentguard"
	"atoman/internal/platform/httpx"
	"atoman/internal/platform/indexnow"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// getSEOPost godoc
// @Summary 获取公开文章 SEO 元数据
// @Description 仅返回已发布且公开的文章元数据，不计入阅读数。
// @Tags blog
// @Produce json
// @Param id path string true "文章 UUID"
// @Success 200 {object} SEOPostResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Router /api/v1/blog/seo/posts/{id} [get]
func (h *Handler) getSEOPost(c *gin.Context) {
	postID, err := parsePostID(c.Param("id"))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	post, err := h.service.GetSEOPost(postID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, post)
}

// listSEOSitemap godoc
// @Summary 获取公开文章站点地图数据
// @Description 返回全部已发布且公开的文章路径及最后修改时间。
// @Tags blog
// @Produce json
// @Success 200 {object} SEOSitemapResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Router /api/v1/blog/seo/sitemap [get]
func (h *Handler) listSEOSitemap(c *gin.Context) {
	items, err := h.service.ListSEOSitemap()
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, items)
}

// listPosts godoc
// @Summary 获取已发布文章列表
// @Description 返回已发布文章，可按用户、频道或合集筛选。
// @Tags blog
// @Produce json
// @Param user_id query string false "用户 UUID"
// @Param channel_id query string false "频道 UUID"
// @Param collection_id query string false "合集 UUID"
// @Param q query string false "搜索标题或摘要"
// @Param view query string false "summary 只返回列表信息，正文按详情接口加载；不传保持完整响应"
// @Param limit query int false "返回数量上限"
// @Success 200 {array} model.Post
// @Failure 500 {object} handlers.ErrorResponse
// @Router /api/v1/blog/posts [get]
func (h *Handler) listPosts(c *gin.Context) {
	page, pageSize := httpx.PageParams(c)
	userID, err := parseOptionalUUID(c.Query("user_id"))
	if err != nil {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "user_id must be a valid uuid"))
		return
	}
	channelID, err := parseOptionalUUID(c.Query("channel_id"))
	if err != nil {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "channel_id must be a valid uuid"))
		return
	}
	collectionID, err := parseOptionalUUID(c.Query("collection_id"))
	if err != nil {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "collection_id must be a valid uuid"))
		return
	}
	var canonicalCollectionID *uuid.UUID
	if collectionID != nil {
		resolved, err := canonicalBlogCollectionID(h.service.db, *collectionID)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				httpx.List(c, []BlogContentListItemDTO{}, page, pageSize, 0)
				return
			}
			httpx.Error(c, err)
			return
		}
		canonicalCollectionID = &resolved
	}
	query := canonicalBlogPostsQuery(h.service.db, c.Query("view") == "summary").Where("posts.status = ?", "published")
	query = ApplyPublishedPostListVisibility(query, currentViewerID(c))

	if userID != nil {
		query = query.Where("posts.author_id = ?", *userID)
	}
	if channelID != nil {
		query = query.Where("posts.channel_id = ?", *channelID)
	}
	if canonicalCollectionID != nil {
		query = query.Where("memberships.collection_id = ?", *canonicalCollectionID)
		query = query.Order("memberships.position ASC")
	} else if channelID != nil {
		query = query.Order("blog_extensions.pinned DESC, COALESCE(posts.published_at, posts.created_at) DESC, posts.id DESC")
	} else {
		query = query.Order("COALESCE(posts.published_at, posts.created_at) DESC, posts.id DESC")
	}
	if q := strings.TrimSpace(c.Query("q")); q != "" {
		searchLike := "%" + q + "%"
		query = query.Where("(LOWER(posts.title) LIKE LOWER(?) OR LOWER(posts.summary) LIKE LOWER(?) OR LOWER(blog_extensions.content) LIKE LOWER(?))", searchLike, searchLike, searchLike)
	}

	var total int64
	if err := query.Session(&gorm.Session{}).Distinct("posts.id").Count(&total).Error; err != nil {
		httpx.Error(c, err)
		return
	}
	var canonicalRows []canonicalBlogPostRow
	if err := query.Offset(httpx.Offset(page, pageSize)).Limit(pageSize).Find(&canonicalRows).Error; err != nil {
		httpx.Error(c, err)
		return
	}
	contents, err := hydrateCanonicalBlogContents(h.service.db, canonicalRows)
	if err != nil {
		httpx.Error(c, err)
		return
	}

	postDTOs, err := h.service.blogContentDTOs(h.service.db, contents, currentViewerID(c))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	type postEngagementCount struct {
		PostID         uuid.UUID `gorm:"column:post_id"`
		LikesCount     int64     `gorm:"column:likes_count"`
		CommentsCount  int64     `gorm:"column:comments_count"`
		BookmarksCount int64     `gorm:"column:bookmarks_count"`
	}
	postIDs := make([]uuid.UUID, 0, len(contents))
	for _, post := range contents {
		postIDs = append(postIDs, post.ID)
	}
	countsByPostID := make(map[uuid.UUID]postEngagementCount, len(postIDs))
	if len(postIDs) > 0 {
		var counts []postEngagementCount
		if err := h.service.db.Table("content_entries AS posts").Select(`posts.id AS post_id,
			(SELECT COUNT(*) FROM likes WHERE likes.target_type = 'post' AND likes.target_id = posts.id AND likes.deleted_at IS NULL) AS likes_count,
			COALESCE((SELECT targets.comment_count FROM discussion_targets AS targets WHERE targets.kind = 'blog_post' AND targets.resource_id = posts.id AND targets.deleted_at IS NULL LIMIT 1), 0) AS comments_count,
			(SELECT COUNT(*) FROM bookmarks WHERE bookmarks.content_id = posts.id AND bookmarks.deleted_at IS NULL) AS bookmarks_count`).
			Where("posts.id IN ?", postIDs).Scan(&counts).Error; err != nil {
			httpx.Error(c, err)
			return
		}
		for _, count := range counts {
			countsByPostID[count.PostID] = count
		}
	}
	items := make([]BlogContentListItemDTO, 0, len(contents))
	for index, post := range contents {
		count := countsByPostID[post.ID]
		items = append(items, BlogContentListItemDTO{
			BlogContentDTO: postDTOs[index], LikesCount: count.LikesCount,
			CommentsCount: count.CommentsCount, BookmarksCount: count.BookmarksCount,
		})
	}

	httpx.CachedList(c, items, page, pageSize, total, 30, 120, 300)
}

func ApplyPublishedPostListVisibility(query *gorm.DB, viewerID *uuid.UUID) *gorm.DB {
	if viewerID == nil {
		return query.Where("(posts.visibility = ? OR posts.visibility = ?)", "", "public")
	}

	subscribedChannelIDs := query.Session(&gorm.Session{NewDB: true}).
		Table("feed_sources").
		Select("feed_sources.source_id").
		Joins("JOIN subscriptions ON subscriptions.feed_source_id = feed_sources.id").
		Where("subscriptions.user_id = ?", *viewerID).
		Where("feed_sources.source_type = ?", "internal_channel").
		Where("feed_sources.deleted_at IS NULL AND subscriptions.deleted_at IS NULL")

	return query.Where(
		"(posts.visibility = ? OR posts.visibility = ? OR posts.author_id = ? OR (posts.visibility = ? AND posts.channel_id IN (?)))",
		"", "public", *viewerID, "followers", subscribedChannelIDs,
	)
}

// listRecommendedPosts godoc
// @Summary 获取博客综合推荐
// @Tags blog
// @Produce json
// @Param mode query string false "推荐模式" Enums(hot,featured,discover)
// @Param q query string false "搜索标题、摘要或正文"
// @Param page query int false "页码"
// @Param page_size query int false "每页数量"
// @Success 200 {array} RecommendationItemDTO
// @Router /api/v1/blog/recommend/posts [get]
func (h *Handler) listRecommendedPosts(c *gin.Context) {
	mode, err := parseRecommendationMode(c.DefaultQuery("mode", "hot"))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	page, pageSize := httpx.PageParams(c)
	items, total, err := h.service.RecommendPostsByMode(mode, currentViewerID(c), page, pageSize, c.Query("q"))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.CachedList(c, items, page, pageSize, total, 30, 120, 300)
}

// listRelatedPosts godoc
// @Summary blog 接口
// @Tags blog
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/blog/posts/{p}/related [get]
// listRelatedPosts godoc
// @Summary 获取文章相关推荐
// @Description 按当前文章的频道和作者优先返回可阅读的公开文章。
// @Tags blog
// @Produce json
// @Param id path string true "文章 UUID"
// @Param limit query int false "返回数量上限" default(6)
// @Success 200 {array} RecommendationItemDTO
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Router /api/v1/blog/posts/{id}/related [get]
func (h *Handler) listRelatedPosts(c *gin.Context) {
	postID, err := parsePostID(c.Param("id"))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "6"))
	items, err := h.service.RelatedPosts(postID, currentViewerID(c), limit)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.CachedOK(c, items, 30, 120, 300)
}

// getPost godoc
// @Summary blog 接口
// @Tags blog
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/blog/posts/{p} [get]
// getPost godoc
// @Summary 获取文章详情
// @Description 返回指定文章；未发布文章（草稿或定时发布）仅作者本人可查看。
// @Tags blog
// @Produce json
// @Param id path string true "文章 UUID"
// @Success 200 {object} BlogContentDTO
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Router /api/v1/blog/posts/{id} [get]
func (h *Handler) getPost(c *gin.Context) {
	postID, err := parsePostID(c.Param("id"))
	if err != nil {
		httpx.Error(c, err)
		return
	}

	contents, err := LoadCanonicalBlogContents(h.service.db, canonicalBlogPostsQuery(h.service.db).Where("posts.id = ?", postID))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			httpx.Error(c, apperr.NotFound("blog.post_not_found", "Post not found"))
			return
		}
		httpx.Error(c, err)
		return
	}
	if len(contents) == 0 {
		httpx.Error(c, apperr.NotFound("blog.post_not_found", "Post not found"))
		return
	}
	post := contents[0]

	viewerID := currentViewerID(c)
	if post.Status != "published" {
		if viewerID == nil || post.UserID != *viewerID {
			httpx.Error(c, apperr.Forbidden("blog.post_forbidden", "You don't have permission to view this unpublished post"))
			return
		}
	} else {
		allowed, err := CanViewPublishedBlogContent(h.service.db, viewerID, post)
		if err != nil {
			httpx.Error(c, err)
			return
		}
		if !allowed {
			httpx.Error(c, apperr.Forbidden("blog.post_forbidden", "You don't have permission to view this post"))
			return
		}
	}

	likesCount, err := h.service.CountPostLikes(post.ID)
	if err != nil {
		httpx.Error(c, err)
		return
	}

	liked := false
	if viewerID != nil {
		var likedCount int64
		if err := h.service.db.Model(&model.Like{}).
			Where("user_id = ? AND target_type = ? AND target_id = ?", *viewerID, "post", post.ID).
			Count(&likedCount).Error; err != nil {
			httpx.Error(c, err)
			return
		}
		liked = likedCount > 0
	}
	var commentsCount int64
	if err := h.service.db.Model(&model.DiscussionTarget{}).
		Select("COALESCE(MAX(comment_count), 0)").
		Where("kind = ? AND resource_id = ?", "blog_post", post.ID).
		Scan(&commentsCount).Error; err != nil {
		httpx.Error(c, err)
		return
	}
	var bookmarksCount int64
	if err := h.service.db.Model(&model.Bookmark{}).Where("content_id = ?", post.ID).Count(&bookmarksCount).Error; err != nil {
		httpx.Error(c, err)
		return
	}
	var channelFollowersCount int64
	if post.ChannelID != nil {
		if err := h.service.db.Model(&model.Subscription{}).
			Joins("JOIN feed_sources ON feed_sources.id = subscriptions.feed_source_id").
			Where("feed_sources.source_type = ? AND feed_sources.source_id = ?", "internal_channel", *post.ChannelID).
			Count(&channelFollowersCount).Error; err != nil {
			httpx.Error(c, err)
			return
		}
	}

	postDTO, err := h.service.blogContentDTOs(h.service.db, []BlogContent{post}, viewerID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.CachedOK(c, struct {
		BlogContentDTO
		Liked                 bool  `json:"liked"`
		LikesCount            int64 `json:"likes_count"`
		CommentsCount         int64 `json:"comments_count"`
		BookmarksCount        int64 `json:"bookmarks_count"`
		ChannelFollowersCount int64 `json:"channel_followers_count"`
	}{
		BlogContentDTO:        postDTO[0],
		Liked:                 liked,
		LikesCount:            likesCount,
		CommentsCount:         commentsCount,
		BookmarksCount:        bookmarksCount,
		ChannelFollowersCount: channelFollowersCount,
	}, 30, 120, 300)
}

func currentViewerID(c *gin.Context) *uuid.UUID {
	user, ok := authctx.Current(c)
	if !ok || user.ID == uuid.Nil {
		return nil
	}
	return &user.ID
}

func CanViewPublishedPost(db *gorm.DB, viewerID *uuid.UUID, post model.Post) (bool, error) {
	return CanViewPublishedBlogContent(db, viewerID, BlogContent{
		UserID:     post.UserID,
		ChannelID:  post.ChannelID,
		Visibility: post.Visibility,
	})
}

func CanViewPublishedBlogContent(db *gorm.DB, viewerID *uuid.UUID, post BlogContent) (bool, error) {
	switch post.Visibility {
	case "", "public":
		return true, nil
	case "private":
		return viewerID != nil && post.UserID == *viewerID, nil
	case "followers":
		if viewerID == nil {
			return false, nil
		}
		if post.UserID == *viewerID {
			return true, nil
		}
		if post.ChannelID == nil {
			return false, nil
		}
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte("internal_channel:"+post.ChannelID.String())))
		var source model.FeedSource
		if err := db.Where("hash = ?", hash).First(&source).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return false, nil
			}
			return false, err
		}
		var sub model.Subscription
		if err := db.Where("user_id = ? AND feed_source_id = ?", *viewerID, source.ID).First(&sub).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return false, nil
			}
			return false, err
		}
		return true, nil
	default:
		return false, nil
	}
}

// createPost godoc
// @Summary 创建文章
// @Description 使用模块化博客服务创建文章。
// @Tags blog
// @Accept json
// @Produce json
// @Param input body CreatePostRequest true "文章输入"
// @Success 201 {object} BlogContentDTO
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/blog/posts [post]
func (h *Handler) createPost(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}

	var req CreatePostRequest
	if err := bindJSON(c, &req); err != nil {
		httpx.Error(c, err)
		return
	}

	created, err := h.service.CreateBlogContent(user, req)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	content, err := loadCanonicalBlogContent(h.service.db, created.ID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	postDTOs, err := h.service.blogContentDTOs(h.service.db, []BlogContent{content}, &user.ID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, postDTOs[0])
}

// listPostVersions godoc
// @Summary blog 接口
// @Tags blog
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/blog/posts/{p}/versions [get]
// listPostVersions godoc
// @Summary 获取文章版本历史
// @Tags blog
// @Produce json
// @Param id path string true "文章 UUID"
// @Success 200 {array} BlogContentVersionDTO
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/blog/posts/{id}/versions [get]
func (h *Handler) listPostVersions(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	postID, err := parsePostID(c.Param("id"))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	versions, err := h.service.ListPostVersions(user, postID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, versions)
}

// restorePostVersion godoc
// @Summary blog 接口
// @Tags blog
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/blog/posts/{p}/versions/{p}/restore [post]
// restorePostVersion godoc
// @Summary 恢复文章版本
// @Tags blog
// @Produce json
// @Param id path string true "文章 UUID"
// @Param version path int true "版本号"
// @Success 200 {object} BlogContentDTO
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/blog/posts/{id}/versions/{version}/restore [post]
func (h *Handler) restorePostVersion(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	postID, err := parsePostID(c.Param("id"))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	version, err := strconv.Atoi(c.Param("version"))
	if err != nil || version < 1 {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "version must be a positive integer"))
		return
	}
	restored, err := h.service.RestoreBlogContentVersion(user, postID, version)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	content, err := loadCanonicalBlogContent(h.service.db, restored.ID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	postDTOs, err := h.service.blogContentDTOs(h.service.db, []BlogContent{content}, &user.ID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, postDTOs[0])
}

// updatePost godoc
// @Summary blog 接口
// @Tags blog
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/blog/posts/{p} [put]
// updatePost godoc
// @Summary PUT /blog/posts/{id}
// @Tags blog
// @Success 200 {object} map[string]interface{}
// @Failure 401 "Unauthorized"
// @Router /api/v1/blog/posts/{id} [put]
func (h *Handler) updatePost(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}

	postID, err := parsePostID(c.Param("id"))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	var req postInput
	if err := bindJSON(c, &req); err != nil {
		httpx.Error(c, err)
		return
	}
	if visibility := strings.TrimSpace(req.Visibility); visibility != "" {
		if _, ok := allowedPostVisibilities[visibility]; !ok {
			httpx.Error(c, apperr.BadRequest("blog.invalid_visibility", "visibility is invalid"))
			return
		}
	}
	post, err := loadCanonicalBlogContent(h.service.db, postID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			httpx.Error(c, apperr.NotFound("blog.post_not_found", "Post not found"))
			return
		}
		httpx.Error(c, err)
		return
	}
	if post.UserID != user.ID {
		httpx.Error(c, apperr.Forbidden("blog.post_forbidden", "You don't have permission to update this post"))
		return
	}
	wasPublished := post.Status == "published"
	wasPublic := isPublicPostState(post.Status, post.Visibility)
	effectiveStatus := post.Status
	if req.Status == "published" || req.Status == "draft" {
		effectiveStatus = req.Status
	}
	effectiveChannelID := uuid.Nil
	if post.ChannelID != nil {
		effectiveChannelID = *post.ChannelID
	}
	if req.ChannelID != nil {
		channelID, err := uuid.Parse(strings.TrimSpace(*req.ChannelID))
		if err != nil {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "Invalid channel UUID"))
			return
		}
		if effectiveChannelID != uuid.Nil && channelID != effectiveChannelID {
			httpx.Error(c, apperr.BadRequest("studio.cross_channel_move_not_supported", "Content cannot be moved between channels"))
			return
		}
		effectiveChannelID = channelID
	}
	requestedCollectionID := post.CollectionID
	collectionChanged := false
	if req.CollectionID != nil {
		collectionID, err := uuid.Parse(strings.TrimSpace(*req.CollectionID))
		if err != nil {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "Invalid collection UUID"))
			return
		}
		requestedCollectionID = &collectionID
		collectionChanged = post.CollectionID == nil || *post.CollectionID != collectionID
	}
	shouldResolveCollection := req.CollectionID != nil || (!wasPublished && effectiveStatus == "published")
	if shouldResolveCollection && post.CollectionConflict && req.CollectionID == nil {
		httpx.Error(c, apperr.Conflict("studio.collection_conflict", "Choose one collection before publishing"))
		return
	}
	var collection *model.ContentCollection
	if shouldResolveCollection {
		collection, err = resolveBlogCollection(h.service.db, user.ID, effectiveChannelID, requestedCollectionID, effectiveStatus == "published")
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				httpx.Error(c, apperr.BadRequest("studio.invalid_collection_scope", "Collection must belong to the selected channel"))
				return
			}
			httpx.Error(c, err)
			return
		}
	}
	if effectiveStatus == "published" {
		if err := h.ensurePublishChannelAllowed(&effectiveChannelID); err != nil {
			httpx.Error(c, err)
			return
		}
	}
	guardText := req.Title + "\n" + req.Summary + "\n" + req.Content
	var guardDecision contentguard.Decision
	if effectiveStatus == "published" {
		decision, err := contentguard.Enforce(c.Request.Context(), contentguard.ScopeBlog, guardText)
		if err != nil {
			httpx.Error(c, err)
			return
		}
		if !wasPublished {
			if err := contentguard.CheckNewAccount(c.Request.Context(), user.ID, contentguard.ActionBlogPublish); err != nil {
				httpx.Error(c, err)
				return
			}
		}
		guardDecision = decision
	}

	entryUpdates := map[string]any{
		"title": strings.TrimSpace(req.Title), "summary": strings.TrimSpace(req.Summary),
		"cover_url": strings.TrimSpace(req.CoverURL), "visibility": normalizeBlogVisibility(req.Visibility),
		"status": effectiveStatus, "scheduled_at": nil,
	}
	if req.Status != "published" && req.Status != "draft" {
		delete(entryUpdates, "status")
		delete(entryUpdates, "scheduled_at")
	}
	if effectiveStatus == "published" && post.PublishedAt == nil {
		entryUpdates["published_at"] = time.Now().UTC()
	}
	if req.Status == "draft" {
		entryUpdates["published_at"] = post.PublishedAt
	}
	languageCode := feedlanguage.Detect(strings.Join([]string{req.Title, req.Summary, req.Content}, " "))
	extensionUpdates := map[string]any{"content": req.Content}
	if languageCode != "" {
		extensionUpdates["language_code"] = languageCode
	}

	if err := h.service.db.Transaction(func(tx *gorm.DB) error {
		entryQuery := tx.Model(&model.ContentEntry{}).Where("id = ?", postID)
		if req.BaseUpdatedAt != nil {
			entryQuery = entryQuery.Where("updated_at = ?", req.BaseUpdatedAt.UTC())
		}
		updateResult := entryQuery.Updates(entryUpdates)
		if updateResult.Error != nil {
			return updateResult.Error
		}
		if req.BaseUpdatedAt != nil && updateResult.RowsAffected == 0 {
			return apperr.Conflict("blog.post_conflict", "This article was updated in another session. Refresh before saving again")
		}
		if err := tx.Model(&model.ContentBlogExtension{}).Where("content_id = ?", postID).Updates(extensionUpdates).Error; err != nil {
			return err
		}
		if req.Tags != nil {
			if err := syncBlogTags(tx, postID, *req.Tags); err != nil {
				return err
			}
		}
		if shouldResolveCollection {
			if err := tx.Where("content_id = ?", postID).Delete(&model.ContentCollectionMembership{}).Error; err != nil {
				return err
			}
			if collection != nil {
				var maxPosition int
				if collectionChanged || post.CollectionID == nil {
					if err := tx.Model(&model.ContentCollectionMembership{}).Where("collection_id = ?", collection.ID).
						Select("COALESCE(MAX(position), -1)").Scan(&maxPosition).Error; err != nil {
						return err
					}
				} else {
					maxPosition = post.CollectionPosition - 1
				}
				if err := tx.Create(&model.ContentCollectionMembership{ContentID: postID, CollectionID: collection.ID, Position: maxPosition + 1}).Error; err != nil {
					return err
				}
			}
		}
		content, err := loadCanonicalBlogContent(tx, postID)
		if err != nil {
			return err
		}
		if err := h.service.syncBlogContentMediaAssets(tx, content.ID, content.UserID, content.CoverURL, content.Content); err != nil {
			return err
		}
		if _, err := h.service.syncBlogContentReferences(tx, content); err != nil {
			return err
		}
		if content.Status == "published" {
			if err := saveBlogContentVersion(tx, content, user.ID); err != nil {
				return err
			}
			if !wasPublished {
				return lifecycle.NewService(tx).EnqueuePublication("blog", postID)
			}
		}
		return nil
	}); err != nil {
		httpx.Error(c, err)
		return
	}
	content, err := loadCanonicalBlogContent(h.service.db, postID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	postDTOs, err := h.service.blogContentDTOs(h.service.db, []BlogContent{content}, &user.ID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	// deletePost godoc
	// @Summary DELETE /blog/posts/{id}
	// @Tags blog
	// @Success 200 {object} map[string]interface{}
	// @Failure 401 "Unauthorized"
	// @Router /api/v1/blog/posts/{id} [delete]
	if wasPublic || isPublicPostState(content.Status, content.Visibility) {
		indexnow.NotifyPaths(seoPostPath(content.ID))
	}
	contentguard.Flag(c.Request.Context(), guardDecision, contentguard.ScopeBlog, "post", postID, user.ID, guardText)
	httpx.OK(c, http.StatusOK, postDTOs[0])
}

// deletePost godoc
// @Summary blog 接口
// @Tags blog
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/blog/posts/{p} [delete]
// deletePost godoc
// @Summary blog 接口
// @Tags blog
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/blog/posts/{id} [delete]
func (h *Handler) deletePost(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	postID, err := parsePostID(c.Param("id"))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	post, err := loadCanonicalBlogContent(h.service.db, postID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			httpx.Error(c, apperr.NotFound("blog.post_not_found", "Post not found"))
			return
		}
		httpx.Error(c, err)
		return
	}
	if post.UserID != user.ID {
		httpx.Error(c, apperr.Forbidden("blog.post_forbidden", "You don't have permission to delete this post"))
		return
	}
	if err := h.service.db.Transaction(func(tx *gorm.DB) error {
		if err := h.service.references.RemoveSource(tx, "post", post.ID); err != nil {
			return err
		}
		if err := cleanupBlogContentRelations(tx, post.ID); err != nil {
			return err
		}
		if err := tx.Where("content_id = ?", post.ID).Delete(&model.ContentMediaAsset{}).Error; err != nil {
			return err
		}
		if err := tx.Where("content_id = ?", post.ID).Delete(&model.ContentCollectionMembership{}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&model.ContentBlogExtension{}, "content_id = ?", post.ID).Error; err != nil {
			return err
		}
		if err := tx.Delete(&model.ContentPostExtension{}, "content_id = ?", post.ID).Error; err != nil {
			return err
			// unpublishPost godoc
			// @Summary POST /blog/posts/{id}/unpublish
			// @Tags blog
			// @Success 200 {object} map[string]interface{}
			// @Failure 401 "Unauthorized"
			// @Router /api/v1/blog/posts/{id}/unpublish [post]
			// publishPost godoc
			// @Summary POST /blog/posts/{id}/publish
			// @Tags blog
			// @Success 200 {object} map[string]interface{}
			// @Failure 401 "Unauthorized"
			// @Router /api/v1/blog/posts/{id}/publish [post]
		}
		return tx.Delete(&model.ContentEntry{}, "id = ?", post.ID).Error
	}); err != nil {
		httpx.Error(c, err)
		return
	}
	// unpublishPost godoc
	// @Summary blog 接口
	// @Tags blog
	// @Success 200 {object} map[string]interface{}
	// @Failure 401 {object} map[string]interface{}
	// @Router /api/v1/blog/posts/{id}/unpublish [post]
	// publishPost godoc
	// @Summary blog 接口
	// @Tags blog
	// @Success 200 {object} map[string]interface{}
	// @Failure 401 {object} map[string]interface{}
	// @Router /api/v1/blog/posts/{id}/publish [post]
	if isPublicPostState(post.Status, post.Visibility) {
		indexnow.NotifyPaths(seoPostPath(post.ID))
	}
	httpx.OK(c, http.StatusOK, gin.H{"message": "ok"})
}

// publishPost godoc
// @Summary blog 接口
// @Tags blog
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/blog/posts/{p}/publish [post]
func (h *Handler) publishPost(c *gin.Context) { h.updatePostStatus(c, "published") }

// unpublishPost godoc
// @Summary blog 接口
// @Tags blog
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/blog/posts/{p}/unpublish [post]
func (h *Handler) unpublishPost(c *gin.Context) { h.updatePostStatus(c, "draft") }

func cleanupBlogContentRelations(tx *gorm.DB, contentID uuid.UUID) error {
	for _, query := range []struct {
		model any
		where string
		args  []any
	}{
		{&model.ContentBlogTag{}, "content_id = ?", []any{contentID}},
		{&model.ContentBlogVersion{}, "content_id = ?", []any{contentID}},
		{&model.ContentBlogDraft{}, "content_id = ?", []any{contentID}},
		{&model.Bookmark{}, "content_id = ?", []any{contentID}},
		{&model.PostRating{}, "content_id = ?", []any{contentID}},
		{&model.BlogRecommendationFeedback{}, "content_id = ?", []any{contentID}},
		{&model.ContentLifecycleEvent{}, "content_type = ? AND content_id = ?", []any{"blog", contentID}},
		{&model.ContentProgress{}, "content_type = ? AND content_id = ?", []any{"blog", contentID}},
		{&model.ContentPublicationEvent{}, "content_type = ? AND content_id = ?", []any{"blog", contentID}},
		{&model.BlogPublishSchedule{}, "content_id = ?", []any{contentID}},
		{&model.ContentNotificationPreference{}, "source_type = ? AND source_id = ?", []any{"blog_post", contentID}},
		{&model.Like{}, "target_type = ? AND target_id = ?", []any{"post", contentID}},
		{&model.Notification{}, "source_type = ? AND source_id = ?", []any{"content_publication", contentID}},
	} {
		if err := tx.Where(query.where, query.args...).Delete(query.model).Error; err != nil {
			return err
		}
	}
	var targetIDs []uuid.UUID
	if err := tx.Model(&model.DiscussionTarget{}).Where("kind = ? AND resource_id = ?", "blog_post", contentID).Pluck("id", &targetIDs).Error; err != nil {
		return err
	}
	if len(targetIDs) > 0 {
		// reorderCollectionPosts godoc
		// @Summary PUT /blog/collections/{id}/posts/order
		// @Tags blog
		// @Success 200 {object} map[string]interface{}
		// @Failure 401 "Unauthorized"
		// @Router /api/v1/blog/collections/{id}/posts/order [put]
		// unpinPost godoc
		// @Summary POST /blog/posts/{id}/unpin
		// @Tags blog
		// @Success 200 {object} map[string]interface{}
		// @Failure 401 "Unauthorized"
		// @Router /api/v1/blog/posts/{id}/unpin [post]
		// pinPost godoc
		// @Summary POST /blog/posts/{id}/pin
		// @Tags blog
		// @Success 200 {object} map[string]interface{}
		// @Failure 401 "Unauthorized"
		// @Router /api/v1/blog/posts/{id}/pin [post]
		var commentIDs []uuid.UUID
		if err := tx.Model(&model.CommentEntry{}).Where("target_id IN ?", targetIDs).Pluck("id", &commentIDs).Error; err != nil {
			return err
		}
		if len(commentIDs) > 0 {
			for _, item := range []any{&model.CommentMention{}, &model.CommentAttachment{}, &model.CommentLike{}, &model.CommentReport{}, &model.CommentTimeAnchor{}} {
				// reorderCollectionPosts godoc
				// @Summary blog 接口
				// @Tags blog
				// @Success 200 {object} map[string]interface{}
				// @Failure 401 {object} map[string]interface{}
				// @Router /api/v1/blog/collections/{id}/posts/order [put]
				// unpinPost godoc
				// @Summary blog 接口
				// @Tags blog
				// @Success 200 {object} map[string]interface{}
				// @Failure 401 {object} map[string]interface{}
				// @Router /api/v1/blog/posts/{id}/unpin [post]
				// pinPost godoc
				// @Summary blog 接口
				// @Tags blog
				// @Success 200 {object} map[string]interface{}
				// @Failure 401 {object} map[string]interface{}
				// @Router /api/v1/blog/posts/{id}/pin [post]
				if err := tx.Where("comment_id IN ?", commentIDs).Delete(item).Error; err != nil {
					return err
				}
			}
			if err := tx.Where("target_id IN ?", targetIDs).Delete(&model.CommentEntry{}).Error; err != nil {
				return err
			}
			if err := tx.Where("target_id IN ?", targetIDs).Delete(&model.CommentPublishRecord{}).Error; err != nil {
				return err
			}
		}
		if err := tx.Where("id IN ?", targetIDs).Delete(&model.DiscussionTarget{}).Error; err != nil {
			return err
		}
	}
	return nil
}

// pinPost godoc
// @Summary blog 接口
// @Tags blog
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/blog/posts/{p}/pin [post]
func (h *Handler) pinPost(c *gin.Context) { h.updatePostPin(c, true) }

// unpinPost godoc
// @Summary blog 接口
// @Tags blog
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/blog/posts/{p}/unpin [post]
func (h *Handler) unpinPost(c *gin.Context) { h.updatePostPin(c, false) }

// reorderCollectionPosts godoc
// @Summary blog 接口
// @Tags blog
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/blog/collections/{p}/posts/order [put]
func (h *Handler) reorderCollectionPosts(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}

	collectionID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "collection_id must be a valid UUID"))
		return
	}

	var req reorderCollectionPostsInput
	if err := bindJSON(c, &req); err != nil {
		httpx.Error(c, err)
		return
	}
	if len(req.PostIDs) == 0 {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "post_ids is required"))
		return
	}

	collection, err := h.service.repo.GetCollection(collectionID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			httpx.Error(c, apperr.NotFound("blog.collection_not_found", "Collection not found"))
			return
		}
		httpx.Error(c, err)
		return
	}
	if collection.Channel == nil || collection.Channel.UserID == nil || *collection.Channel.UserID != user.ID {
		httpx.Error(c, apperr.Forbidden("blog.collection_forbidden", "You don't have permission to reorder this collection"))
		return
	}

	postIDs := make([]uuid.UUID, 0, len(req.PostIDs))
	seen := make(map[uuid.UUID]struct{}, len(req.PostIDs))
	for _, raw := range req.PostIDs {
		postID, err := uuid.Parse(strings.TrimSpace(raw))
		if err != nil {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "post_ids must contain valid UUIDs"))
			return
		}
		if _, exists := seen[postID]; exists {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "post_ids must be unique"))
			return
		}
		seen[postID] = struct{}{}
		postIDs = append(postIDs, postID)
	}

	if err := h.service.reorderCollectionPosts(collection, postIDs, user.ID); err != nil {
		httpx.Error(c, err)
		return
	}

	httpx.OK(c, http.StatusOK, gin.H{"message": "ok"})
}

func (h *Handler) updatePostStatus(c *gin.Context, status string) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	postID, err := parsePostID(c.Param("id"))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	post, err := loadCanonicalBlogContent(h.service.db, postID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			httpx.Error(c, apperr.NotFound("blog.post_not_found", "Post not found"))
			return
		}
		httpx.Error(c, err)
		return
	}
	if post.UserID != user.ID && !authctx.RoleAtLeast(user.Role, authctx.RoleAdmin) {
		httpx.Error(c, apperr.Forbidden("blog.post_forbidden", "You don't have permission to modify this post"))
		return
	}
	if status == "published" && post.ChannelID != nil {
		if err := h.ensurePublishChannelAllowed(post.ChannelID); err != nil {
			httpx.Error(c, err)
			return
		}
	}
	wasPublished, wasPublic := post.Status == "published", isPublicPostState(post.Status, post.Visibility)
	guardText := post.Title + "\n" + post.Summary + "\n" + post.Content
	var guardDecision contentguard.Decision
	if status == "published" && !wasPublished {
		decision, err := contentguard.Enforce(c.Request.Context(), contentguard.ScopeBlog, guardText)
		if err != nil {
			httpx.Error(c, err)
			return
		}
		if err := contentguard.CheckNewAccount(c.Request.Context(), post.UserID, contentguard.ActionBlogPublish); err != nil {
			httpx.Error(c, err)
			return
		}
		guardDecision = decision
	}
	if err := h.service.db.Transaction(func(tx *gorm.DB) error {
		updates := map[string]any{"status": status, "scheduled_at": nil}
		if status == "published" && post.PublishedAt == nil {
			updates["published_at"] = time.Now().UTC()
		}
		if err := tx.Model(&model.ContentEntry{}).Where("id = ?", postID).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.BlogPublishSchedule{}).Where("content_id = ? AND status NOT IN ?", postID, []string{"published", "cancelled"}).Updates(map[string]any{"status": "cancelled", "cancelled_at": time.Now().UTC(), "lease_token": "", "lease_until": nil}).Error; err != nil {
			return err
		}
		content, err := loadCanonicalBlogContent(tx, postID)
		if err != nil {
			return err
		}
		if _, err := h.service.syncBlogContentReferences(tx, content); err != nil {
			return err
		}
		if status == "published" && !wasPublished {
			if err := saveBlogContentVersion(tx, content, user.ID); err != nil {
				return err
			}
			return lifecycle.NewService(tx).EnqueuePublication("blog", postID)
		}
		return nil
	}); err != nil {
		httpx.Error(c, err)
		return
	}
	post, err = loadCanonicalBlogContent(h.service.db, postID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	contentguard.Flag(c.Request.Context(), guardDecision, contentguard.ScopeBlog, "post", postID, post.UserID, guardText)
	if wasPublic || isPublicPostState(post.Status, post.Visibility) {
		indexnow.NotifyPaths(seoPostPath(post.ID))
	}
	httpx.OK(c, http.StatusOK, gin.H{"message": "ok"})
}

func (h *Handler) updatePostPin(c *gin.Context, pinned bool) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	postID, err := parsePostID(c.Param("id"))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	post, err := loadCanonicalBlogContent(h.service.db, postID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			httpx.Error(c, apperr.NotFound("blog.post_not_found", "Post not found"))
			return
		}
		httpx.Error(c, err)
		return
	}
	if post.UserID != user.ID {
		httpx.Error(c, apperr.Forbidden("blog.post_forbidden", "You don't have permission to modify this post"))
		return
	}
	if err := h.service.db.Model(&model.ContentBlogExtension{}).Where("content_id = ?", postID).Update("pinned", pinned).Error; err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"message": "ok"})
}

func (h *Handler) ensurePublishChannelAllowed(channelID *uuid.UUID) error {
	if channelID == nil || *channelID == uuid.Nil {
		return nil
	}
	channel, err := h.service.repo.GetChannel(*channelID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return apperr.NotFound("blog.channel_not_found", "Channel not found")
	}
	if err != nil {
		return err
	}
	if isChannelBanned(channel) {
		return apperr.Forbidden("blog.channel_banned", "Banned channel cannot publish posts")
	}
	return nil
}

func isPublicPostState(status, visibility string) bool {
	return status == "published" && (visibility == "" || visibility == "public")
}

func parsePostID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, apperr.BadRequest("validation.invalid_request", "postId must be a valid UUID")
	}
	return id, nil
}

func bindJSON(c *gin.Context, dst any) error {
	if err := c.ShouldBindJSON(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return apperr.BadRequest("validation.invalid_request", "request body must not be empty")
		}
		return apperr.BadRequest("validation.invalid_request", "request body must be valid JSON")
	}
	return nil
}

func normalizeBlogVisibility(raw string) string {
	switch strings.TrimSpace(raw) {
	case "followers", "private":
		return strings.TrimSpace(raw)
	default:
		return "public"
	}
}

func parseOptionalUUID(raw string) (*uuid.UUID, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := uuid.Parse(trimmed)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}
