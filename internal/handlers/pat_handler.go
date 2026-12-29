package handlers

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"atoman/internal/middleware"
	"atoman/internal/model"
	"atoman/internal/platform/audit"
	"atoman/internal/platform/authsession"
	"atoman/internal/platform/pat"
	"atoman/internal/platform/ratelimit"
	"atoman/internal/platform/requestmeta"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// CreatePersonalAccessTokenInput creates a personal access token.
type CreatePersonalAccessTokenInput struct {
	Name          string   `json:"name" binding:"required" example:"浏览器扩展"`
	Scopes        []string `json:"scopes" binding:"required" example:"feed:read,readlater:write"`
	ExpiresInDays int      `json:"expires_in_days" binding:"required" enums:"30,90,365" example:"90"`
	Password      string   `json:"password" binding:"required"`
}

// PersonalAccessTokenListResponse lists personal access tokens.
type PersonalAccessTokenListResponse struct {
	Tokens          []authsession.PATItem `json:"tokens"`
	AvailableScopes []string              `json:"available_scopes"`
}

// PersonalAccessTokenCreatedResponse returns the plaintext token once.
type PersonalAccessTokenCreatedResponse struct {
	Token string              `json:"token" example:"atp_..."`
	Item  authsession.PATItem `json:"item"`
}

func setupPersonalAccessTokenRoutes(auth *gin.RouterGroup, db *gorm.DB) {
	tokens := auth.Group("/tokens")
	tokens.Use(middleware.AuthMiddleware(), requireWebSession())
	tokens.GET("", ListPersonalAccessTokens(db))
	tokens.POST("", CreatePersonalAccessToken(db))
	tokens.DELETE("/:id", RevokePersonalAccessToken(db))
}

// requireWebSession only lets browser sessions (cookie + CSRF) manage tokens.
// Mobile API sessions and personal access tokens are rejected.
func requireWebSession() gin.HandlerFunc {
	return func(c *gin.Context) {
		session, ok := middleware.CurrentAuthSession(c)
		if !ok || session.Kind != authsession.KindWeb {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "pat.web_session_required", "error": "请在网页端管理访问令牌"})
			return
		}
		c.Next()
	}
}

// ListPersonalAccessTokens godoc
// @Summary 列出访问令牌
// @Description 只接受网页登录会话。返回令牌名称、前缀、权限、创建时间、最近使用时间与过期时间，不返回令牌值。
// @Tags auth
// @Produce json
// @Security CookieAuth
// @Success 200 {object} PersonalAccessTokenListResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Router /api/v1/auth/tokens [get]
func ListPersonalAccessTokens(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID := c.MustGet("user_id").(uuid.UUID)
		items, err := authsession.New(db.WithContext(c.Request.Context())).ListPATs(userID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"code": "pat.list_failed", "error": "无法加载访问令牌"})
			return
		}
		c.JSON(http.StatusOK, PersonalAccessTokenListResponse{Tokens: items, AvailableScopes: pat.Scopes()})
	}
}

// CreatePersonalAccessToken godoc
// @Summary 创建访问令牌
// @Description 只接受网页登录会话（需要 CSRF），并要求重新输入密码。有效期只能是 30、90 或 365 天；每个用户最多 10 个有效令牌。响应中的 token 只返回这一次。
// @Tags auth
// @Accept json
// @Produce json
// @Security CookieAuth
// @Param input body CreatePersonalAccessTokenInput true "令牌信息"
// @Success 201 {object} PersonalAccessTokenCreatedResponse
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 429 {object} ErrorResponse
// @Router /api/v1/auth/tokens [post]
func CreatePersonalAccessToken(db *gorm.DB) gin.HandlerFunc {
	limiter := ratelimit.NewFromEnv()
	return func(c *gin.Context) {
		userID := c.MustGet("user_id").(uuid.UUID)
		var input CreatePersonalAccessTokenInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": "validation.invalid_request", "error": "请填写名称、权限、有效期和密码"})
			return
		}
		name := strings.TrimSpace(input.Name)
		if name == "" || len([]rune(name)) > 64 {
			c.JSON(http.StatusBadRequest, gin.H{"code": "pat.name_invalid", "error": "名称需为 1–64 个字"})
			return
		}
		scopes, ok := pat.NormalizeScopes(input.Scopes)
		if !ok {
			c.JSON(http.StatusBadRequest, gin.H{"code": "pat.scopes_invalid", "error": "请选择有效的权限"})
			return
		}
		if !pat.ValidExpiryDays(input.ExpiresInDays) {
			c.JSON(http.StatusBadRequest, gin.H{"code": "pat.expiry_invalid", "error": "有效期只能选 30、90 或 365 天"})
			return
		}
		if !allowAuthRequest(c, limiter, "pat-create:user:"+userID.String(), 10, 15*time.Minute) {
			return
		}
		ctxDB := db.WithContext(c.Request.Context())
		var user model.User
		if err := ctxDB.Select("uuid", "password").First(&user, "uuid = ?", userID).Error; err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"code": "auth.invalid_token", "error": "登录状态已失效"})
			return
		}
		if user.Password == "" {
			c.JSON(http.StatusBadRequest, gin.H{"code": "auth.password_not_set", "error": "请先设置密码"})
			return
		}
		if bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(input.Password)) != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"code": "auth.password_mismatch", "error": "密码不正确"})
			return
		}
		info := requestmeta.FromGin(c)
		created, err := authsession.New(ctxDB).CreatePAT(userID, authsession.PATInput{
			Name:     name,
			Scopes:   scopes,
			TTL:      time.Duration(input.ExpiresInDays) * 24 * time.Hour,
			Metadata: authSessionMetadata(info),
		})
		switch {
		case errors.Is(err, authsession.ErrTooManyPATs):
			c.JSON(http.StatusConflict, gin.H{"code": "pat.limit_reached", "error": "最多保留 10 个访问令牌，请先撤销不用的令牌"})
			return
		case err != nil:
			c.JSON(http.StatusInternalServerError, gin.H{"code": "pat.create_failed", "error": "创建访问令牌失败"})
			return
		}
		recordPATAudit(ctxDB, userID, "pat.create", created.Item, info)
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusCreated, PersonalAccessTokenCreatedResponse{Token: created.Token, Item: created.Item})
	}
}

// RevokePersonalAccessToken godoc
// @Summary 撤销访问令牌
// @Description 只接受网页登录会话（需要 CSRF）。撤销后立即失效。
// @Tags auth
// @Produce json
// @Security CookieAuth
// @Param id path string true "令牌 ID"
// @Success 204 "成功"
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Router /api/v1/auth/tokens/{id} [delete]
func RevokePersonalAccessToken(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID := c.MustGet("user_id").(uuid.UUID)
		tokenID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusNotFound, gin.H{"code": "pat.not_found", "error": "访问令牌不存在"})
			return
		}
		ctxDB := db.WithContext(c.Request.Context())
		item, err := authsession.New(ctxDB).RevokeUserPAT(userID, tokenID)
		if err != nil {
			c.JSON(http.StatusNotFound, gin.H{"code": "pat.not_found", "error": "访问令牌不存在"})
			return
		}
		recordPATAudit(ctxDB, userID, "pat.revoke", item, requestmeta.FromGin(c))
		c.Status(http.StatusNoContent)
	}
}

func recordPATAudit(db *gorm.DB, userID uuid.UUID, action string, item authsession.PATItem, info requestmeta.Info) {
	tokenID := item.ID
	if err := audit.Record(db, audit.Entry{
		ActorID:    &userID,
		Action:     action,
		EntityType: "auth_session",
		EntityID:   &tokenID,
		Metadata: map[string]any{
			"token_id":  tokenID.String(),
			"name":      item.Name,
			"scopes":    item.Scopes,
			"ip_prefix": info.IPPrefix,
		},
	}); err != nil {
		log.Printf("[Auth] failed to record %s: %v", action, err)
	}
}
