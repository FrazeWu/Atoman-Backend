package contentguard

import (
	"net/http"
	"strings"

	"atoman/internal/middleware"
	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/audit"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/httpx"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type handler struct {
	db    *gorm.DB
	guard *Guard
}

// RegisterRoutes mounts the admin rule management routes.
func RegisterRoutes(group *gin.RouterGroup, db *gorm.DB, guard *Guard) {
	h := &handler{db: db, guard: guard}
	admin := group.Group("/admin/content-guard/rules")
	admin.Use(middleware.AuthMiddleware(), middleware.AdminMiddleware(db))
	admin.GET("", h.list)
	admin.POST("", h.create)
	admin.PUT("/:id", h.update)
	admin.DELETE("/:id", h.remove)
}

// RuleBody is the editable part of a rule.
type RuleBody struct {
	Pattern   string `json:"pattern"`
	MatchType string `json:"match_type"`
	Level     string `json:"level"`
	Scope     string `json:"scope"`
	Enabled   *bool  `json:"enabled,omitempty"`
}

// RuleResponse wraps one rule.
type RuleResponse struct {
	Data model.ContentGuardRule `json:"data"`
}

// RuleListResponse wraps all rules.
type RuleListResponse struct {
	Data struct {
		Items []model.ContentGuardRule `json:"items"`
	} `json:"data"`
}

func (b *RuleBody) normalize() error {
	b.Pattern = strings.TrimSpace(b.Pattern)
	if b.MatchType == "" {
		b.MatchType = MatchLiteral
	}
	if b.Level == "" {
		b.Level = LevelReview
	}
	if b.Scope == "" {
		b.Scope = ScopeAll
	}
	if err := ValidatePattern(b.MatchType, b.Pattern); err != nil {
		return err
	}
	if b.Level != LevelBlock && b.Level != LevelReview {
		return apperr.BadRequest("contentguard.invalid_level", "level must be block or review")
	}
	if !IsValidScope(b.Scope) {
		return apperr.BadRequest("contentguard.invalid_scope", "unknown scope")
	}
	return nil
}

// list godoc
// @Summary 关键词规则列表
// @Description 管理员接口。返回全部规则及命中次数。
// @Tags admin
// @Produce json
// @Success 200 {object} RuleListResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/content-guard/rules [get]
func (h *handler) list(c *gin.Context) {
	var rules []model.ContentGuardRule
	if err := h.db.WithContext(c.Request.Context()).Order("created_at DESC, id DESC").Find(&rules).Error; err != nil {
		httpx.Error(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	httpx.OK(c, http.StatusOK, gin.H{"items": rules})
}

// create godoc
// @Summary 新增关键词规则
// @Description 管理员接口。正则无法编译时拒绝保存。
// @Tags admin
// @Accept json
// @Produce json
// @Param body body RuleBody true "规则"
// @Success 201 {object} RuleResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/content-guard/rules [post]
func (h *handler) create(c *gin.Context) {
	actor, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	var body RuleBody
	if !httpx.BindRequiredJSON(c, &body) {
		return
	}
	if err := body.normalize(); err != nil {
		httpx.Error(c, err)
		return
	}
	enabled := body.Enabled == nil || *body.Enabled
	rule := model.ContentGuardRule{
		Pattern: body.Pattern, MatchType: body.MatchType, Level: body.Level, Scope: body.Scope,
		Enabled: enabled, CreatedBy: &actor.ID,
	}
	err := h.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&rule).Error; err != nil {
			return err
		}
		return audit.Record(tx, audit.Entry{ActorID: &actor.ID, Action: "contentguard.rule.create", EntityType: "content_guard_rule", EntityID: &rule.ID, Reason: rule.Pattern})
	})
	if err != nil {
		httpx.Error(c, err)
		return
	}
	h.guard.Invalidate()
	httpx.OK(c, http.StatusCreated, rule)
}

// update godoc
// @Summary 修改关键词规则
// @Tags admin
// @Accept json
// @Produce json
// @Param id path string true "规则 UUID"
// @Param body body RuleBody true "规则"
// @Success 200 {object} RuleResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/content-guard/rules/{id} [put]
func (h *handler) update(c *gin.Context) {
	actor, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	var body RuleBody
	if !httpx.BindRequiredJSON(c, &body) {
		return
	}
	if err := body.normalize(); err != nil {
		httpx.Error(c, err)
		return
	}
	var rule model.ContentGuardRule
	err := h.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&rule, "id = ?", id).Error; err != nil {
			return apperr.NotFound("contentguard.rule_not_found", "Rule not found")
		}
		updates := map[string]any{"pattern": body.Pattern, "match_type": body.MatchType, "level": body.Level, "scope": body.Scope}
		if body.Enabled != nil {
			updates["enabled"] = *body.Enabled
		}
		if err := tx.Model(&rule).Updates(updates).Error; err != nil {
			return err
		}
		return audit.Record(tx, audit.Entry{ActorID: &actor.ID, Action: "contentguard.rule.update", EntityType: "content_guard_rule", EntityID: &rule.ID, Reason: body.Pattern})
	})
	if err != nil {
		httpx.Error(c, err)
		return
	}
	h.guard.Invalidate()
	httpx.OK(c, http.StatusOK, rule)
}

// remove godoc
// @Summary 删除关键词规则
// @Tags admin
// @Produce json
// @Param id path string true "规则 UUID"
// @Success 204
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/admin/content-guard/rules/{id} [delete]
func (h *handler) remove(c *gin.Context) {
	actor, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	err := h.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		result := tx.Where("id = ?", id).Delete(&model.ContentGuardRule{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return apperr.NotFound("contentguard.rule_not_found", "Rule not found")
		}
		return audit.Record(tx, audit.Entry{ActorID: &actor.ID, Action: "contentguard.rule.delete", EntityType: "content_guard_rule", EntityID: &id})
	})
	if err != nil {
		httpx.Error(c, err)
		return
	}
	h.guard.Invalidate()
	c.Status(http.StatusNoContent)
}
