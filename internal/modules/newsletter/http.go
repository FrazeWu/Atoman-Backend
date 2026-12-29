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
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Handler struct {
	db           *gorm.DB
	service      *Service
	resetLimiter *ratelimit.Limiter
}

type inboxResponse struct {
	Address *string          `json:"address"`
	Senders []senderResponse `json:"senders"`
}

// senderResponse 是用户订阅中的一个 newsletter 来源；unsubscribe_url 为空表示发件方没有提供退订链接。
type senderResponse struct {
	SourceID       uuid.UUID `json:"source_id"`
	Title          string    `json:"title"`
	UnsubscribeURL string    `json:"unsubscribe_url"`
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
	senders, err := subscribedSenders(h.db, user.ID)
	if err != nil {
		httpx.Error(c, apperr.Internal(err))
		return
	}
	response := toResponse(inbox)
	response.Senders = senders
	httpx.OK(c, http.StatusOK, response)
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
		return inboxResponse{Senders: []senderResponse{}}
	}
	return inboxResponse{Address: &inbox.Address, Senders: []senderResponse{}}
}

// subscribedSenders 列出用户仍在订阅的 newsletter 来源及其退订链接。
func subscribedSenders(db *gorm.DB, userID uuid.UUID) ([]senderResponse, error) {
	senders := []senderResponse{}
	err := db.Table("subscriptions").
		Select("feed_sources.id AS source_id, COALESCE(NULLIF(subscriptions.title, ''), feed_sources.title) AS title, COALESCE(newsletter_senders.unsubscribe_url, '') AS unsubscribe_url").
		Joins("JOIN feed_sources ON feed_sources.id = subscriptions.feed_source_id AND feed_sources.deleted_at IS NULL").
		Joins("LEFT JOIN newsletter_senders ON newsletter_senders.feed_source_id = feed_sources.id").
		Where("subscriptions.user_id = ? AND subscriptions.deleted_at IS NULL AND feed_sources.source_type = ?", userID, model.SourceTypeNewsletter).
		Order("title").
		Scan(&senders).Error
	return senders, err
}
