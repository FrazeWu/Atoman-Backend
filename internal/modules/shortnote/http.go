package shortnote

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/httpx"
	"atoman/internal/platform/ratelimit"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type Handler struct {
	service       *Service
	createLimiter *ratelimit.Limiter
	reportLimiter *ratelimit.Limiter
}

func RegisterRoutes(group *gin.RouterGroup, service *Service) {
	h := &Handler{
		service:       service,
		createLimiter: ratelimit.NewFromEnv(),
		reportLimiter: ratelimit.NewFromEnv(),
	}
	group.GET("", h.list)
	group.GET("/topics/trending", h.trendingTopics)
	group.GET("/:id", h.get)
	group.POST("", h.create)
	group.PUT("/:id", h.update)
	group.DELETE("/:id", h.delete)
	group.POST("/:id/like", h.like)
	group.DELETE("/:id/like", h.unlike)
	group.PUT("/:id/vote", h.setVote)
	group.DELETE("/:id/vote", h.clearVote)
	group.POST("/:id/reports", h.report)
}

// list godoc
// @Summary 获取短笺列表
// @Description 返回公开短笺，可按作者、话题标签或热门排序筛选。
// @Tags shortnote
// @Produce json
// @Param user_id query string false "用户 UUID"
// @Param tag query string false "话题标签名称（如 设计规范）"
// @Param sort query string false "排序方式（recent | hot）"
// @Param page query int false "页码"
// @Param page_size query int false "每页数量"
// @Success 200 {array} NoteDTO
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Router /api/v1/short-notes [get]
func (h *Handler) list(c *gin.Context) {
	page, pageSize := httpx.PageParams(c)
	var authorID *uuid.UUID
	if rawUserID := c.Query("user_id"); rawUserID != "" {
		parsedUserID, err := uuid.Parse(rawUserID)
		if err != nil {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "user_id must be a valid uuid"))
			return
		}
		authorID = &parsedUserID
	}
	tag := strings.TrimSpace(c.Query("tag"))
	sort := strings.TrimSpace(c.Query("sort"))
	user, _ := authctx.Current(c)
	items, total, err := h.service.List(page, pageSize, user.ID, authorID, tag, sort)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.List(c, items, page, pageSize, total)
}

// trendingTopics godoc
// @Summary 获取热门短笺话题
// @Description 返回使用频次最高的话题标签。
// @Tags shortnote
// @Produce json
// @Param limit query int false "返回条数"
// @Success 200 {array} TrendingTopicDTO
// @Router /api/v1/short-notes/topics/trending [get]
func (h *Handler) trendingTopics(c *gin.Context) {
	limit := 10
	if rawLimit := c.Query("limit"); rawLimit != "" {
		if val, err := strconv.Atoi(rawLimit); err == nil && val > 0 && val <= 50 {
			limit = val
		}
	}
	topics, err := h.service.TrendingTopics(limit)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, topics)
}

// get godoc
// @Summary short-notes 接口
// @Tags short-notes
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/short-notes/{p} [get]
func (h *Handler) get(c *gin.Context) {
	user, _ := authctx.Current(c)
	note, err := h.service.Get(noteID(c), user.ID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, note)
}

func (h *Handler) create(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	if h.createLimiter != nil {
		if allowed, retryAfter := h.createLimiter.Allow("shortnote:create:"+user.ID.String(), 20, 10*time.Minute); !allowed {
			seconds := int(math.Ceil(retryAfter.Seconds()))
			if seconds < 1 {
				seconds = 1
			}
			c.Header("Retry-After", strconv.Itoa(seconds))
			httpx.Error(c, apperr.New(http.StatusTooManyRequests, "shortnote.rate_limited", "发布过于频繁，请稍后再试", nil))
			return
		}
	}
	var input noteInput
	if err := c.ShouldBindJSON(&input); err != nil {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "request body must be valid JSON"))
		return
	}
	note, err := h.service.Create(user, input)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, note)
}

// update godoc
// @Summary short-notes 接口
// @Tags short-notes
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/short-notes/{p} [put]
// update godoc
// @Summary PUT /short-notes/{id}
// @Tags short-notes
// @Success 200 {object} map[string]interface{}
// @Failure 401 "Unauthorized"
// @Router /api/v1/short-notes/{id} [put]
func (h *Handler) update(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	var input noteInput
	if err := c.ShouldBindJSON(&input); err != nil {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "request body must be valid JSON"))
		return
	}
	note, err := h.service.Update(user, noteID(c), input)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, note)
}

// delete godoc
// @Summary short-notes 接口
// @Tags short-notes
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/short-notes/{p} [delete]
// delete godoc
// @Summary DELETE /comments/{comment_id}
// @Tags comments
// @Success 200 {object} map[string]interface{}
// @Failure 401 "Unauthorized"
// @Router /api/v1/comments/{comment_id} [delete]
// @Summary DELETE /short-notes/{id}
// @Tags comments
// @Success 200 {object} map[string]interface{}
// @Failure 401 "Unauthorized"
// @Router /api/v1/short-notes/{id} [delete]
func (h *Handler) delete(c *gin.Context) {
	user, ok := authctx.Current(c)
	// setVote godoc
	// @Summary PUT /short-notes/{id}/vote
	// @Tags short-notes
	// @Success 200 {object} map[string]interface{}
	// @Failure 401 "Unauthorized"
	// @Router /api/v1/short-notes/{id}/vote [put]
	// unlike godoc
	// @Summary DELETE /comments/{comment_id}/like
	// @Tags comments
	// @Success 200 {object} map[string]interface{}
	// @Failure 401 "Unauthorized"
	// @Router /api/v1/comments/{comment_id}/like [delete]
	// @Summary DELETE /short-notes/{id}/like
	// @Tags comments
	// @Success 200 {object} map[string]interface{}
	// @Failure 401 "Unauthorized"
	// @Router /api/v1/short-notes/{id}/like [delete]
	// like godoc
	// @Summary PUT /comments/{comment_id}/like
	// @Tags comments
	// @Success 200 {object} map[string]interface{}
	// @Failure 401 "Unauthorized"
	// @Router /api/v1/comments/{comment_id}/like [put]
	// @Summary POST /short-notes/{id}/like
	// @Tags comments
	// @Success 200 {object} map[string]interface{}
	// @Failure 401 "Unauthorized"
	// @Router /api/v1/short-notes/{id}/like [post]
	if !ok {
		// clearVote godoc
		// @Summary DELETE /short-notes/{id}/vote
		// @Tags short-notes
		// @Success 200 {object} map[string]interface{}
		// @Failure 401 "Unauthorized"
		// @Router /api/v1/short-notes/{id}/vote [delete]
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	if err := h.service.Delete(user, noteID(c)); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"message": "ok"})
}

// like godoc
// @Summary short-notes 接口
// @Tags short-notes
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/short-notes/{p}/like [post]
// setVote godoc
// @Summary short-notes 接口
// @Tags short-notes
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/short-notes/{id}/vote [put]
// unlike godoc
// @Summary comments 接口
// @Tags comments
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/comments/{comment_id}/like [delete]
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/short-notes/{id}/like [delete]
// like godoc
// @Summary comments 接口
// @Tags comments
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/comments/{comment_id}/like [put]
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/short-notes/{id}/like [post]
func (h *Handler) like(c *gin.Context) { h.toggleLike(c, true) }

// unlike godoc
// @Summary short-notes 接口
// @Tags short-notes
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/short-notes/{p}/like [delete]
func (h *Handler) unlike(c *gin.Context) { h.toggleLike(c, false) }

func (h *Handler) toggleLike(c *gin.Context, liked bool) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	if err := h.service.ToggleLike(user, noteID(c), liked); err != nil {
		httpx.Error(c, err)
		// clearVote godoc
		// @Summary short-notes 接口
		// @Tags short-notes
		// @Success 200 {object} map[string]interface{}
		// @Failure 401 {object} map[string]interface{}
		// @Router /api/v1/short-notes/{id}/vote [delete]
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"message": "ok"})
}

// setVote godoc
// @Summary short-notes 接口
// @Tags short-notes
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/short-notes/{p}/vote [put]
func (h *Handler) setVote(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	var input voteInput
	if err := c.ShouldBindJSON(&input); err != nil {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "request body must be valid JSON"))
		return
	}
	note, err := h.service.SetVote(user, noteID(c), input.Direction)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, note)
}

// clearVote godoc
// @Summary short-notes 接口
// @Tags short-notes
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/short-notes/{p}/vote [delete]
func (h *Handler) clearVote(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	note, err := h.service.SetVote(user, noteID(c), "none")
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, note)
}

func noteID(c *gin.Context) uuid.UUID {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return uuid.Nil
	}
	return id
}
