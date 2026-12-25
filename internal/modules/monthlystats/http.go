package monthlystats

import (
	"net/http"
	"strconv"

	"atoman/internal/middleware"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/httpx"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type Handler struct{ service *Service }

func RegisterRoutes(group *gin.RouterGroup, db *gorm.DB, service *Service) {
	h := &Handler{service: service}
	admin := group.Group("/admin/stats")
	admin.Use(middleware.AuthMiddleware(), middleware.AdminMiddleware(db))
	admin.GET("/monthly", h.get)
}

// get godoc
// @Summary 获取月度聚合统计
// @Description 管理员接口。返回截至 month 的最近 months 个月（新到旧），只含站点级计数，不含用户标识。最早 2026-12，当月实时计算，往月读取快照。
// @Tags admin
// @Produce json
// @Param month query string false "月份，例如 2027-01，默认当月"
// @Param months query int false "返回月数，1 到 12，默认 1"
// @Success 200 {object} handlers.MonthlyStatsResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/stats/monthly [get]
func (h *Handler) get(c *gin.Context) {
	count := 1
	if raw := c.Query("months"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "Invalid months"))
			return
		}
		count = n
	}
	report, err := h.service.Get(c.Query("month"), count)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	httpx.OK(c, http.StatusOK, report)
}
