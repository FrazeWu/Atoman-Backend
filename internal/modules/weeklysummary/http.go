package weeklysummary

import (
	"net/http"

	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/httpx"

	"github.com/gin-gonic/gin"
)

type Handler struct{ service *Service }

func RegisterRoutes(group *gin.RouterGroup, service *Service) {
	h := &Handler{service: service}
	group.GET("/notifications/weekly", h.get)
}

// get godoc
// @Summary 获取每周站内汇总
// @Description 汇总关注的帖子与辩题的新进展、提到我的内容和我的内容被引用。默认上一完整周，只支持最近 8 周。
// @Tags notifications
// @Produce json
// @Param week query string false "ISO 周，例如 2027-W03"
// @Success 200 {object} handlers.WeeklySummaryResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/notifications/weekly [get]
func (h *Handler) get(c *gin.Context) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	summary, err := h.service.Get(user, c.Query("week"))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	httpx.OK(c, http.StatusOK, summary)
}
