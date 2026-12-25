package moderation

import (
	"net/http"

	"atoman/internal/middleware"
	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/httpx"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type AppealHandler struct{ service *AppealService }

// RegisterAppealRoutes mounts the author-facing and admin appeal routes.
func RegisterAppealRoutes(group *gin.RouterGroup, db *gorm.DB, service *AppealService) {
	h := &AppealHandler{service: service}
	user := group.Group("/moderation/appeals")
	user.Use(middleware.AuthMiddleware())
	user.POST("", h.submit)
	user.GET("/mine", h.mine)
	user.GET("/moderated", h.moderated)

	admin := group.Group("/admin/moderation/appeals")
	admin.Use(middleware.AuthMiddleware(), middleware.AdminMiddleware(db))
	admin.GET("", h.queue)
	admin.GET("/counts", h.counts)
	admin.POST("/:kind/:appealID/resolve", h.resolve)
}

// AppealBody is the appeal an author submits.
type AppealBody struct {
	Kind     string    `json:"kind"`
	TargetID uuid.UUID `json:"target_id"`
	Body     string    `json:"body"`
}

// AppealResponse wraps one appeal.
type AppealResponse struct {
	Data model.ModerationAppeal `json:"data"`
}

// AppealQueueResponse wraps the pending appeals.
type AppealQueueResponse struct {
	Data struct {
		Items []AppealItem `json:"items"`
	} `json:"data"`
}

// AppealCountsResponse wraps the pending appeal count per kind.
type AppealCountsResponse struct {
	Data struct {
		Counts map[string]int64 `json:"counts"`
	} `json:"data"`
}

// ResolveAppealBody is the decision on an appeal.
type ResolveAppealBody struct {
	Decision string `json:"decision"`
	Note     string `json:"note"`
}

// submit godoc
// @Summary 对被处置的内容申诉
// @Description 内容作者对被审核隐藏的短话、论坛帖或评论提交申诉。同一内容同时只保留一条待处理申诉。
// @Tags moderation
// @Accept json
// @Produce json
// @Param body body AppealBody true "申诉"
// @Success 201 {object} AppealResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Failure 409 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/moderation/appeals [post]
func (h *AppealHandler) submit(c *gin.Context) {
	actor, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	var body AppealBody
	if !httpx.BindRequiredJSON(c, &body) {
		return
	}
	appeal, err := h.service.Submit(c.Request.Context(), actor, body.Kind, body.TargetID, body.Body)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, appeal)
}

// mine godoc
// @Summary 我对某内容的最近一次申诉
// @Tags moderation
// @Produce json
// @Param kind query string true "内容类别"
// @Param target_id query string true "内容 UUID"
// @Success 200 {object} AppealResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/moderation/appeals/mine [get]
func (h *AppealHandler) mine(c *gin.Context) {
	actor, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	targetID, err := uuid.Parse(c.Query("target_id"))
	if err != nil || c.Query("kind") == "" {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "kind and target_id are required"))
		return
	}
	appeal, err := h.service.Latest(c.Request.Context(), actor, c.Query("kind"), targetID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	httpx.OK(c, http.StatusOK, appeal)
}

// queue godoc
// @Summary 待处理的申诉
// @Description 管理员接口。合并各类待处理申诉，最早提交的在前，最多 100 条。
// @Tags admin
// @Produce json
// @Param kind query string false "内容类别"
// @Success 200 {object} AppealQueueResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/moderation/appeals [get]
func (h *AppealHandler) queue(c *gin.Context) {
	items, err := h.service.Queue(c.Request.Context(), c.Query("kind"))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	httpx.OK(c, http.StatusOK, gin.H{"items": items})
}

// counts godoc
// @Summary 各类待处理申诉数
// @Tags admin
// @Produce json
// @Success 200 {object} AppealCountsResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/moderation/appeals/counts [get]
func (h *AppealHandler) counts(c *gin.Context) {
	counts, err := h.service.Counts(c.Request.Context())
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	httpx.OK(c, http.StatusOK, gin.H{"counts": counts})
}

// resolve godoc
// @Summary 处理申诉
// @Description 管理员接口。approved 会恢复内容，rejected 保持原处置；结果会通知申诉人。
// @Tags admin
// @Accept json
// @Produce json
// @Param kind path string true "内容类别"
// @Param appealID path string true "申诉 UUID"
// @Param body body ResolveAppealBody true "处理决定"
// @Success 200 {object} ResolveResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/moderation/appeals/{kind}/{appealID}/resolve [post]
func (h *AppealHandler) resolve(c *gin.Context) {
	actor, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	appealID, ok := httpx.UUIDParam(c, "appealID")
	if !ok {
		return
	}
	var body ResolveAppealBody
	if !httpx.BindRequiredJSON(c, &body) {
		return
	}
	if err := h.service.Resolve(c.Request.Context(), actor, c.Param("kind"), appealID, body.Decision, body.Note); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"resolved": true})
}

// AppealCandidatesResponse wraps the author's moderated content.
type AppealCandidatesResponse struct {
	Data struct {
		Items []AppealCandidate `json:"items"`
	} `json:"data"`
}

// moderated godoc
// @Summary 我被审核隐藏的内容
// @Description 列出当前用户被审核隐藏的短话、论坛帖和评论，以及各自最近一次申诉的状态。
// @Tags moderation
// @Produce json
// @Success 200 {object} AppealCandidatesResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/moderation/appeals/moderated [get]
func (h *AppealHandler) moderated(c *gin.Context) {
	actor, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	items, err := h.service.Mine(c.Request.Context(), actor)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	if items == nil {
		items = []AppealCandidate{}
	}
	c.Header("Cache-Control", "private, no-store")
	httpx.OK(c, http.StatusOK, gin.H{"items": items})
}
