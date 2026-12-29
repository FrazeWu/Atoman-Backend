package clipping

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"atoman/internal/middleware"
	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/httpx"
	"atoman/internal/platform/ratelimit"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// 保证 swag 能解析返回类型。
var _ model.WebClipping

type Handler struct {
	service *Service
	limiter *ratelimit.Limiter
}

// RegisterRoutes 注册摘录接口，group 应为 /api/v1/clippings。
func RegisterRoutes(group *gin.RouterGroup, service *Service) {
	h := &Handler{service: service, limiter: ratelimit.NewFromEnv()}
	group.Use(middleware.AuthMiddleware())
	group.GET("", h.list)
	group.POST("", h.create)
	group.DELETE("/:id", h.delete)
}

// create godoc
// @Summary 新建摘录
// @Description 保存一段划线原文与可选笔记。feed_item_id 与 url 至少填一个；feed_item_id 必须是当前用户能读的条目。原文最多 2000 字，前后文各保留 40 字。每人每天最多 500 条。
// @Tags clippings
// @Accept json
// @Produce json
// @Param input body CreateInput true "摘录内容"
// @Success 201 {object} model.WebClipping
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Failure 429 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/clippings [post]
func (h *Handler) create(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	var input CreateInput
	if err := c.ShouldBindJSON(&input); err != nil {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "请求格式不正确"))
		return
	}
	if h.limiter != nil {
		if allowed, _ := h.limiter.Allow("clipping-create:"+user.ID.String(), DailyLimit, 24*time.Hour); !allowed {
			httpx.Error(c, apperr.New(http.StatusTooManyRequests, "clipping.limit", "今天摘录太多了，明天再试", nil))
			return
		}
	}
	clip, err := h.service.Create(user, input)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, clip)
}

// list godoc
// @Summary 我的摘录
// @Description 只返回当前用户自己的摘录，按创建时间倒序。
// @Tags clippings
// @Produce json
// @Param feed_item_id query string false "只看某篇文章的摘录"
// @Param page query int false "页码"
// @Param page_size query int false "每页数量，最多 100"
// @Success 200 {array} model.WebClipping
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/clippings [get]
func (h *Handler) list(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	query := ListQuery{Page: 1, PageSize: 20}
	if raw := strings.TrimSpace(c.Query("feed_item_id")); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "文章编号不正确"))
			return
		}
		query.FeedItemID = &id
	}
	if page, err := strconv.Atoi(c.Query("page")); err == nil && page > 0 {
		query.Page = page
	}
	if size, err := strconv.Atoi(c.Query("page_size")); err == nil && size > 0 {
		query.PageSize = min(size, 100)
	}
	clips, total, err := h.service.List(user, query)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.List(c, clips, query.Page, query.PageSize, total)
}

// delete godoc
// @Summary 删除摘录
// @Tags clippings
// @Produce json
// @Param id path string true "摘录 UUID"
// @Success 200 {object} map[string]bool
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/clippings/{id} [delete]
func (h *Handler) delete(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "摘录编号不正确"))
		return
	}
	if err := h.service.Delete(user, id); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"deleted": true})
}
