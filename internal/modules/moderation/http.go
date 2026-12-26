package moderation

import (
	"net/http"
	"strconv"
	"time"

	"atoman/internal/middleware"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/httpx"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Handler struct{ service *Service }

func RegisterRoutes(group *gin.RouterGroup, db *gorm.DB, service *Service) {
	h := &Handler{service: service}
	admin := group.Group("/admin/moderation")
	admin.Use(middleware.AuthMiddleware(), middleware.AdminMiddleware(db))
	admin.GET("/queue", h.queue)
	admin.GET("/counts", h.counts)
	admin.GET("/stats", h.stats)
	admin.POST("/queue/:kind/:reportID/resolve", h.resolve)
	admin.POST("/batch", h.batch)
	admin.GET("/users/:id/footprint", h.footprint)
}

// queue godoc
// @Summary 统一审核队列
// @Description 管理员接口。合并各模块待处理举报，同一目标的多条举报合并为一项；按优先级、最近举报时间排序，游标分页。
// @Tags admin
// @Produce json
// @Param kind query string false "举报类别"
// @Param status query string false "状态，目前只支持 pending"
// @Param cursor query string false "上一页返回的 next_cursor"
// @Param page_size query int false "每页数量，默认 20，最大 100"
// @Success 200 {object} QueueResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/moderation/queue [get]
func (h *Handler) queue(c *gin.Context) {
	pageSize := 0
	if raw := c.Query("page_size"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "page_size must be a positive integer"))
			return
		}
		pageSize = n
	}
	page, err := h.service.Queue(c.Request.Context(), c.Query("kind"), c.Query("status"), c.Query("cursor"), pageSize)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	httpx.OK(c, http.StatusOK, page)
}

// counts godoc
// @Summary 审核队列各类待处理数
// @Tags admin
// @Produce json
// @Success 200 {object} CountsResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/moderation/counts [get]
func (h *Handler) counts(c *gin.Context) {
	counts, err := h.service.Counts(c.Request.Context())
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	httpx.OK(c, http.StatusOK, gin.H{"counts": counts})
}

// QueueResponse wraps one page of the queue in the standard data envelope.
type QueueResponse struct {
	Data QueuePage `json:"data"`
}

// CountsResponse wraps the pending count per kind.
type CountsResponse struct {
	Data struct {
		Counts map[string]int64 `json:"counts"`
	} `json:"data"`
}

// ResolveResponse confirms a resolution.
type ResolveResponse struct {
	Data struct {
		Resolved bool `json:"resolved"`
	} `json:"data"`
}

// ResolveBody is the decision submitted for a queue item.
type ResolveBody struct {
	Action      Action     `json:"action"`
	Reason      string     `json:"reason"`
	GuidelineID *uuid.UUID `json:"guideline_id,omitempty"`
}

// resolve godoc
// @Summary 处置审核队列中的一项
// @Description 管理员接口。调用对应模块已有的处置逻辑，并关闭同一目标的全部待处理举报；写入审计日志 moderation.<kind>.<action>。
// @Tags admin
// @Accept json
// @Produce json
// @Param kind path string true "举报类别"
// @Param reportID path string true "队列项的 report_id"
// @Param body body ResolveBody true "处置"
// @Success 200 {object} ResolveResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/moderation/queue/{kind}/{reportID}/resolve [post]
func (h *Handler) resolve(c *gin.Context) {
	actor, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	reportID, ok := httpx.UUIDParam(c, "reportID")
	if !ok {
		return
	}
	var body ResolveBody
	if !httpx.BindRequiredJSON(c, &body) {
		return
	}
	err := h.service.Resolve(c.Request.Context(), actor, c.Param("kind"), reportID, ResolveInput{
		Action: body.Action, Reason: body.Reason, GuidelineID: body.GuidelineID,
	})
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"resolved": true})
}

// BatchBody is a decision applied to many queue items.
type BatchBody struct {
	Items       []BatchItem `json:"items"`
	Action      Action      `json:"action"`
	Reason      string      `json:"reason"`
	GuidelineID *uuid.UUID  `json:"guideline_id,omitempty"`
}

// BatchResponse wraps the per-item outcomes.
type BatchResponse struct {
	Data struct {
		Results []BatchResult `json:"results"`
	} `json:"data"`
}

// FootprintResponse wraps a user's recent public content.
type FootprintResponse struct {
	Data struct {
		Items []FootprintItem `json:"items"`
	} `json:"data"`
}

// batch godoc
// @Summary 批量处置审核队列
// @Description 管理员接口。单次最多 50 项，按顺序逐项调用 Resolve，返回逐项结果；个别失败不回滚其他项。
// @Tags admin
// @Accept json
// @Produce json
// @Param body body BatchBody true "批量处置"
// @Success 200 {object} BatchResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/moderation/batch [post]
func (h *Handler) batch(c *gin.Context) {
	actor, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	var body BatchBody
	if !httpx.BindRequiredJSON(c, &body) {
		return
	}
	results, err := h.service.Batch(c.Request.Context(), actor, body.Items, ResolveInput{
		Action: body.Action, Reason: body.Reason, GuidelineID: body.GuidelineID,
	})
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"results": results})
}

// footprint godoc
// @Summary 用户近 30 天公开内容
// @Description 管理员接口。列出该用户近 30 天在论坛、评论、博客、短话、辩论中的公开内容，并标出带有待处理举报的项，便于一次处置。
// @Tags admin
// @Produce json
// @Param id path string true "用户 UUID"
// @Success 200 {object} FootprintResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/moderation/users/{id}/footprint [get]
func (h *Handler) footprint(c *gin.Context) {
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	items, err := h.service.Footprint(c.Request.Context(), id)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	httpx.OK(c, http.StatusOK, gin.H{"items": items})
}

// StatsResponse wraps the dashboard summary.
type StatsResponse struct {
	Data Stats `json:"data"`
}

// stats godoc
// @Summary 审核看板统计
// @Description 管理员接口。今日与近 7 天已处理数、平均处理耗时（从首次举报到处置）、近 7 天关键词待审命中数。
// @Tags admin
// @Produce json
// @Success 200 {object} StatsResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/moderation/stats [get]
func (h *Handler) stats(c *gin.Context) {
	out, err := h.service.Stats(c.Request.Context(), time.Now())
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	httpx.OK(c, http.StatusOK, out)
}
