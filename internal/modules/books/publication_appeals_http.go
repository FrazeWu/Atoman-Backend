package books

import (
	"net/http"
	"strings"

	"atoman/internal/platform/apperr"
	"atoman/internal/platform/httpx"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type submitPublicationAppealInput struct {
	Reason string `json:"reason"`
}

type reviewPublicationAppealInput struct {
	Decision string `json:"decision"`
	Note     string `json:"note"`
}

// submitPublicationAppeal godoc
// @Summary 申诉被下架的公共电子书
// @Description 作者对已下架的公共电子书提交申诉。参数可以是投稿请求 ID，也可以是已下架的公共文件 ID。同一文件同时只保留一条待处理申诉。
// @Tags books-assets
// @Accept json
// @Produce json
// @Security BearerAuth
// @Security CookieAuth
// @Param requestId path string true "投稿请求或公共文件 UUID"
// @Param input body submitPublicationAppealInput true "申诉理由"
// @Success 201 {object} BookPublicationAppealDTO
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Failure 409 {object} handlers.ErrorResponse
// @Router /api/v1/books/publication-requests/{requestId}/appeals [post]
func (h *Handler) submitPublicationAppeal(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	user, ok := currentBookUser(c)
	if !ok {
		return
	}
	requestID, ok := parseCatalogID(c, "requestId")
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64*1024)
	var input submitPublicationAppealInput
	if err := c.ShouldBindJSON(&input); err != nil {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "invalid appeal"))
		return
	}
	appeal, err := h.service.SubmitPublicationAppeal(user, requestID, input.Reason)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, appeal)
}

// listMyPublicationAppeals godoc
// @Summary 我的电子书申诉
// @Tags books-assets
// @Produce json
// @Security BearerAuth
// @Security CookieAuth
// @Param request_id query string false "只看某个投稿请求的申诉"
// @Param limit query int false "每页数量，默认 20，最多 50"
// @Param offset query int false "偏移量"
// @Success 200 {object} BookPublicationAppealListResult
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Router /api/v1/books/me/publication-appeals [get]
func (h *Handler) listMyPublicationAppeals(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	user, ok := currentBookUser(c)
	if !ok {
		return
	}
	limit, offset, ok := catalogPaginationParams(c)
	if !ok {
		return
	}
	requestID := uuid.Nil
	if raw := strings.TrimSpace(c.Query("request_id")); raw != "" {
		parsed, err := uuid.Parse(raw)
		if err != nil {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "request_id is invalid"))
			return
		}
		requestID = parsed
	}
	items, total, err := h.service.ListMyPublicationAppeals(c.Request.Context(), user, requestID, limit, offset)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, BookPublicationAppealListResult{Items: items, Total: total, Limit: limit, Offset: offset})
}

// listPublicationAppeals godoc
// @Summary 获取待处理的电子书申诉
// @Description 仅返回待处理、且不是当前审核人自己提交的申诉。版主、管理员和站主可访问。
// @Tags books-admin
// @Produce json
// @Security BearerAuth
// @Security CookieAuth
// @Param limit query int false "每页数量，默认 20，最多 50"
// @Param offset query int false "偏移量"
// @Success 200 {object} BookPublicationAppealListResult
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Router /api/v1/books/admin/publication-appeals [get]
func (h *Handler) listPublicationAppeals(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	user, ok := currentBookUser(c)
	if !ok {
		return
	}
	limit, offset, ok := catalogPaginationParams(c)
	if !ok {
		return
	}
	items, total, err := h.service.ListPublicationAppealReviewQueue(c.Request.Context(), user, limit, offset)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, BookPublicationAppealListResult{Items: items, Total: total, Limit: limit, Offset: offset})
}

// reviewPublicationAppeal godoc
// @Summary 处理电子书申诉
// @Description decision 为 approved 时恢复公共电子书，为 rejected 时驳回申诉。不能处理自己提交的申诉。版主、管理员和站主可访问。
// @Tags books-admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Security CookieAuth
// @Param appealId path string true "申诉 UUID"
// @Param input body reviewPublicationAppealInput true "处理决定"
// @Success 200 {object} BookPublicationAppealDTO
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Failure 409 {object} handlers.ErrorResponse
// @Router /api/v1/books/admin/publication-appeals/{appealId} [put]
func (h *Handler) reviewPublicationAppeal(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	user, ok := currentBookUser(c)
	if !ok {
		return
	}
	appealID, ok := parseCatalogID(c, "appealId")
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64*1024)
	var input reviewPublicationAppealInput
	if err := c.ShouldBindJSON(&input); err != nil {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "invalid appeal decision"))
		return
	}
	appeal, err := h.service.ReviewPublicationAppeal(user, appealID, strings.TrimSpace(input.Decision), input.Note)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, appeal)
}
