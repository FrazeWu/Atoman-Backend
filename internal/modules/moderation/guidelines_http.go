package moderation

import (
	"net/http"
	"strconv"

	"atoman/internal/middleware"
	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/httpx"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type guidelineHandler struct{ service *GuidelineService }

// RegisterGuidelineRoutes mounts the public guideline and moderation-log routes and the admin editor.
func RegisterGuidelineRoutes(group *gin.RouterGroup, db *gorm.DB, service *GuidelineService) {
	h := &guidelineHandler{service: service}
	group.GET("/guidelines", h.list)
	group.GET("/guidelines/:slug", h.get)
	group.GET("/moderation-log", h.publicLog)
	admin := group.Group("/admin/guidelines")
	admin.Use(middleware.AuthMiddleware(), middleware.AdminMiddleware(db))
	admin.GET("", h.adminList)
	admin.PUT("/:slug", h.save)
}

// GuidelineListResponse wraps the current guidelines.
type GuidelineListResponse struct {
	Data struct {
		Items []model.CommunityGuideline `json:"items"`
	} `json:"data"`
}

// GuidelineResponse wraps one guideline.
type GuidelineResponse struct {
	Data GuidelineDetail `json:"data"`
}

// GuidelineSavedResponse wraps a newly stored version.
type GuidelineSavedResponse struct {
	Data model.CommunityGuideline `json:"data"`
}

// PublicLogResponse wraps one page of the public log.
type PublicLogResponse struct {
	Data PublicLogPage `json:"data"`
}

// list godoc
// @Summary 社区规范列表
// @Description 公开接口。返回每条规范当前生效的版本。
// @Tags moderation
// @Produce json
// @Success 200 {object} GuidelineListResponse
// @Router /api/v1/guidelines [get]
func (h *guidelineHandler) list(c *gin.Context) {
	items, err := h.service.List(c.Request.Context())
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.Header("Cache-Control", "public, max-age=60")
	httpx.OK(c, http.StatusOK, gin.H{"items": items})
}

// get godoc
// @Summary 社区规范详情
// @Description 公开接口。默认返回当前生效版本，version 指定历史版本。
// @Tags moderation
// @Produce json
// @Param slug path string true "规范标识"
// @Param version query int false "版本号"
// @Success 200 {object} GuidelineResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Router /api/v1/guidelines/{slug} [get]
func (h *guidelineHandler) get(c *gin.Context) {
	version := 0
	if raw := c.Query("version"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "version must be a positive integer"))
			return
		}
		version = n
	}
	detail, err := h.service.Get(c.Request.Context(), c.Param("slug"), version)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.Header("Cache-Control", "public, max-age=60")
	httpx.OK(c, http.StatusOK, detail)
}

// publicLog godoc
// @Summary 公开处置记录
// @Description 公开接口。只含处置类别、所依规范和时间，不含用户与内容。游标分页。
// @Tags moderation
// @Produce json
// @Param cursor query string false "上一页返回的 next_cursor"
// @Param page_size query int false "每页数量，默认 20，最大 100"
// @Success 200 {object} PublicLogResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Router /api/v1/moderation-log [get]
func (h *guidelineHandler) publicLog(c *gin.Context) {
	pageSize := 0
	if raw := c.Query("page_size"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "page_size must be a positive integer"))
			return
		}
		pageSize = n
	}
	page, err := h.service.PublicLog(c.Request.Context(), c.Query("cursor"), pageSize)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.Header("Cache-Control", "public, max-age=30")
	httpx.OK(c, http.StatusOK, page)
}

// adminList godoc
// @Summary 社区规范全部版本
// @Description 管理员接口。包含尚未生效的版本。
// @Tags admin
// @Produce json
// @Success 200 {object} GuidelineListResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/guidelines [get]
func (h *guidelineHandler) adminList(c *gin.Context) {
	items, err := h.service.AdminList(c.Request.Context())
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	httpx.OK(c, http.StatusOK, gin.H{"items": items})
}

// save godoc
// @Summary 保存社区规范新版本
// @Description 管理员接口。每次保存生成新版本，旧版本保留。
// @Tags admin
// @Accept json
// @Produce json
// @Param slug path string true "规范标识"
// @Param body body GuidelineInput true "规范内容"
// @Success 200 {object} GuidelineSavedResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/guidelines/{slug} [put]
func (h *guidelineHandler) save(c *gin.Context) {
	actor, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	var body GuidelineInput
	if !httpx.BindRequiredJSON(c, &body) {
		return
	}
	saved, err := h.service.Save(c.Request.Context(), actor.ID, c.Param("slug"), body)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, saved)
}
