package newsletter

import (
	"math"
	"net/http"
	"os"
	"strconv"
	"time"

	"atoman/internal/middleware"
	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/audit"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/httpx"
	"atoman/internal/platform/ratelimit"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type Handler struct {
	db           *gorm.DB
	service      *Service
	resetLimiter *ratelimit.Limiter
}

type inboxResponse struct {
	Address *string `json:"address"`
}

// RegisterRoutes 注册 newsletter 收件地址接口，group 应为 /api/v1/feed/newsletter。
func RegisterRoutes(group *gin.RouterGroup, db *gorm.DB) {
	h := &Handler{db: db, service: NewService(db, DomainFromEnv()), resetLimiter: ratelimit.NewFromEnv()}
	group.Use(middleware.AuthMiddleware())
	group.GET("", h.get)
	group.POST("", h.create)
	group.POST("/reset", h.reset)
}

func enabled() bool { return os.Getenv("NEWSLETTER_ENABLED") == "1" }

func unavailable() *apperr.AppError {
	return apperr.New(http.StatusServiceUnavailable, "newsletter.unavailable", "尚未开放", nil)
}

// get godoc
// @Summary 查看 newsletter 收件地址
// @Tags feed
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Failure 503 {object} map[string]interface{}
// @Router /api/v1/feed/newsletter [get]
func (h *Handler) get(c *gin.Context) {
	user, _ := authctx.Current(c)
	if !enabled() {
		httpx.Error(c, unavailable())
		return
	}
	inbox, err := h.service.ActiveInbox(user.ID)
	if err != nil {
		httpx.Error(c, apperr.Internal(err))
		return
	}
	httpx.OK(c, http.StatusOK, toResponse(inbox))
}

// create godoc
// @Summary 创建 newsletter 收件地址
// @Tags feed
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Failure 503 {object} map[string]interface{}
// @Router /api/v1/feed/newsletter [post]
func (h *Handler) create(c *gin.Context) {
	user, _ := authctx.Current(c)
	if !enabled() {
		httpx.Error(c, unavailable())
		return
	}
	inbox, err := h.service.EnsureInbox(user.ID)
	if err != nil {
		httpx.Error(c, apperr.Internal(err))
		return
	}
	httpx.OK(c, http.StatusOK, toResponse(inbox))
}

// reset godoc
// @Summary 重置 newsletter 收件地址，旧地址立即停用
// @Tags feed
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Failure 429 {object} map[string]interface{}
// @Failure 503 {object} map[string]interface{}
// @Router /api/v1/feed/newsletter/reset [post]
func (h *Handler) reset(c *gin.Context) {
	user, _ := authctx.Current(c)
	if !enabled() {
		httpx.Error(c, unavailable())
		return
	}
	if h.resetLimiter != nil {
		if allowed, retryAfter := h.resetLimiter.Allow("newsletter:reset:"+user.ID.String(), 5, 24*time.Hour); !allowed {
			seconds := int(math.Ceil(retryAfter.Seconds()))
			if seconds < 1 {
				seconds = 1
			}
			c.Header("Retry-After", strconv.Itoa(seconds))
			httpx.Error(c, apperr.New(http.StatusTooManyRequests, "newsletter.rate_limited", "操作过于频繁，请稍后再试", nil))
			return
		}
	}
	inbox, err := h.service.ResetInbox(user.ID)
	if err != nil {
		httpx.Error(c, apperr.Internal(err))
		return
	}
	actor := user.ID
	_ = audit.Record(h.db, audit.Entry{ActorID: &actor, Action: "newsletter.inbox_reset", EntityType: "newsletter_inbox", EntityID: &inbox.ID})
	httpx.OK(c, http.StatusOK, toResponse(inbox))
}

func toResponse(inbox *model.NewsletterInbox) inboxResponse {
	if inbox == nil {
		return inboxResponse{}
	}
	return inboxResponse{Address: &inbox.Address}
}
