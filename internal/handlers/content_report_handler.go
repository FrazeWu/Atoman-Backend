package handlers

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"atoman/internal/middleware"
	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/httpx"
	"atoman/internal/platform/ratelimit"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var (
	contentReportLimiterOnce sync.Once
	contentReportLimiter     *ratelimit.Limiter
)

func sharedContentReportLimiter() *ratelimit.Limiter {
	contentReportLimiterOnce.Do(func() {
		contentReportLimiter = ratelimit.NewFromEnv()
	})
	return contentReportLimiter
}

var validContentReportTargets = map[string]struct{}{
	"debate_topic":    {},
	"debate_entry":    {},
	"video":           {},
	"podcast_episode": {},
	"music_album":     {},
	"music_song":      {},
	"music_playlist":  {},
}

var validContentReportReasons = map[string]struct{}{
	"spam":           {},
	"harassment":     {},
	"hate":           {},
	"sexual":         {},
	"violence":       {},
	"misinformation": {},
	"copyright":      {},
	"other":          {},
}

type CreateContentReportInput struct {
	TargetType string    `json:"target_type" binding:"required"`
	TargetID   uuid.UUID `json:"target_id" binding:"required"`
	Reason     string    `json:"reason" binding:"required"`
	Note       string    `json:"note"`
}

type ResolveContentReportInput struct {
	Decision       string `json:"decision" binding:"required"`
	ResolutionNote string `json:"resolution_note"`
}

// SetupContentReportRoutes registers unified content moderation report routes.
func SetupContentReportRoutes(router *gin.Engine, db *gorm.DB) {
	reports := router.Group("/api/v1/reports")
	reports.Use(middleware.AuthMiddleware())
	{
		reports.POST("", CreateContentReport(db))
	}

	admin := router.Group("/api/v1/admin/reports")
	admin.Use(middleware.AuthMiddleware())
	admin.Use(middleware.AdminMiddleware(db))
	{
		admin.GET("", ListContentReports(db))
		admin.POST("/:id/resolve", ResolveContentReport(db))
	}
}

// CreateContentReport godoc
// @Summary 提交内容举报
// @Description 为辩论、视频、播客或音乐条目提交举报，供管理员审核处理。
// @Tags moderation
// @Accept json
// @Produce json
// @Security BearerAuth
// @Security CookieAuth
// @Param input body CreateContentReportInput true "举报信息"
// @Success 201 {object} model.ContentReport
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 429 {object} ErrorResponse
// @Router /reports [post]
func CreateContentReport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, ok := authctx.Current(c)
		if !ok || user.ID == uuid.Nil {
			httpx.Error(c, apperr.Unauthorized("Login required"))
			return
		}
		if allowed, retryAfter := sharedContentReportLimiter().Allow("content:report:"+user.ID.String(), 20, time.Hour); !allowed {
			seconds := int(math.Ceil(retryAfter.Seconds()))
			if seconds < 1 {
				seconds = 1
			}
			c.Header("Retry-After", strconv.Itoa(seconds))
			httpx.Error(c, apperr.New(http.StatusTooManyRequests, "content.report_rate_limited", "举报过于频繁，请稍后再试", nil))
			return
		}

		var input CreateContentReportInput
		if err := c.ShouldBindJSON(&input); err != nil {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "invalid report payload"))
			return
		}

		targetType := strings.ToLower(strings.TrimSpace(input.TargetType))
		if _, ok := validContentReportTargets[targetType]; !ok {
			httpx.Error(c, apperr.BadRequest("content.invalid_report_target", "unsupported target type"))
			return
		}
		reason := strings.ToLower(strings.TrimSpace(input.Reason))
		if _, ok := validContentReportReasons[reason]; !ok {
			httpx.Error(c, apperr.BadRequest("content.invalid_report_reason", "unsupported report reason"))
			return
		}
		note := strings.TrimSpace(input.Note)
		if len(note) > 1000 {
			note = note[:1000]
		}
		if reason == "other" && note == "" {
			httpx.Error(c, apperr.BadRequest("content.report_note_required", "please provide details for this report"))
			return
		}

		ownerID, err := findContentReportTargetOwner(db, targetType, input.TargetID)
		if err != nil {
			httpx.Error(c, err)
			return
		}
		if ownerID != uuid.Nil && ownerID == user.ID {
			httpx.Error(c, apperr.BadRequest("content.report_own_item", "cannot report your own content"))
			return
		}

		var existing model.ContentReport
		if err := db.Where("target_type = ? AND target_id = ? AND reporter_id = ?", targetType, input.TargetID, user.ID).First(&existing).Error; err == nil {
			httpx.Error(c, apperr.Conflict("content.report_exists", "you already reported this content"))
			return
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			httpx.Error(c, err)
			return
		}

		report := model.ContentReport{
			TargetType: targetType,
			TargetID:   input.TargetID,
			ReporterID: user.ID,
			Reason:     reason,
			Note:       note,
			Status:     "pending",
		}
		if err := db.Create(&report).Error; err != nil {
			httpx.Error(c, err)
			return
		}
		httpx.OK(c, http.StatusCreated, report)
	}
}

func findContentReportTargetOwner(db *gorm.DB, targetType string, targetID uuid.UUID) (uuid.UUID, error) {
	if targetID == uuid.Nil {
		return uuid.Nil, apperr.BadRequest("validation.invalid_request", "target_id is required")
	}
	switch targetType {
	case "debate_topic":
		var row model.Debate
		if err := db.Select("id, user_id").Where("id = ?", targetID).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return uuid.Nil, apperr.NotFound("debate.not_found", "debate topic not found")
			}
			return uuid.Nil, err
		}
		return row.UserID, nil
	case "debate_entry":
		var row model.DebateEntry
		if err := db.Select("id, user_id").Where("id = ?", targetID).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return uuid.Nil, apperr.NotFound("debate.entry_not_found", "debate entry not found")
			}
			return uuid.Nil, err
		}
		return row.UserID, nil
	case "video":
		var row model.Video
		if err := db.Select("id, user_id").Where("id = ?", targetID).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return uuid.Nil, apperr.NotFound("video.not_found", "video not found")
			}
			return uuid.Nil, err
		}
		return row.UserID, nil
	case "podcast_episode":
		var row model.PodcastEpisode
		if err := db.Select("id, post_id").Where("id = ?", targetID).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return uuid.Nil, apperr.NotFound("podcast.not_found", "podcast episode not found")
			}
			return uuid.Nil, err
		}
		if row.PostID != uuid.Nil {
			var post model.Post
			if err := db.Select("id, user_id").Where("id = ?", row.PostID).First(&post).Error; err == nil {
				return post.UserID, nil
			}
		}
		return uuid.Nil, nil
	case "music_album":
		var row model.Album
		if err := db.Select("id").Where("id = ?", targetID).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return uuid.Nil, apperr.NotFound("music.album_not_found", "album not found")
			}
			return uuid.Nil, err
		}
		return uuid.Nil, nil
	case "music_song":
		var row model.Song
		if err := db.Select("id").Where("id = ?", targetID).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return uuid.Nil, apperr.NotFound("music.song_not_found", "song not found")
			}
			return uuid.Nil, err
		}
		return uuid.Nil, nil
	case "music_playlist":
		var row model.Playlist
		if err := db.Select("id, user_id").Where("id = ?", targetID).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return uuid.Nil, apperr.NotFound("music.playlist_not_found", "playlist not found")
			}
			return uuid.Nil, err
		}
		return row.UserID, nil
	default:
		return uuid.Nil, apperr.BadRequest("content.invalid_report_target", "unsupported target type")
	}
}

// ListContentReports godoc
// @Summary 获取内容举报列表（管理员）
// @Tags moderation
// @Produce json
// @Security BearerAuth
// @Security CookieAuth
// @Param status query string false "状态：pending/upheld/rejected/all"
// @Param target_type query string false "内容类型"
// @Success 200 {array} model.ContentReport
// @Router /admin/reports [get]
func ListContentReports(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, pageSize := httpx.PageParams(c)
		q := db.Model(&model.ContentReport{})
		status := strings.ToLower(strings.TrimSpace(c.Query("status")))
		if status != "" && status != "all" {
			q = q.Where("status = ?", status)
		}
		if targetType := strings.ToLower(strings.TrimSpace(c.Query("target_type"))); targetType != "" {
			q = q.Where("target_type = ?", targetType)
		}
		var total int64
		if err := q.Count(&total).Error; err != nil {
			httpx.Error(c, err)
			return
		}
		var items []model.ContentReport
		if err := q.Order("created_at DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
			httpx.Error(c, err)
			return
		}
		httpx.List(c, items, page, pageSize, total)
	}
}

// ResolveContentReport godoc
// @Summary 处理内容举报（管理员）
// @Tags moderation
// @Accept json
// @Produce json
// @Security BearerAuth
// @Security CookieAuth
// @Param id path string true "举报 UUID"
// @Param input body ResolveContentReportInput true "处理决定"
// @Success 200 {object} model.ContentReport
// @Router /admin/reports/{id}/resolve [post]
func ResolveContentReport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		reviewer, ok := authctx.Current(c)
		if !ok || reviewer.ID == uuid.Nil {
			httpx.Error(c, apperr.Unauthorized("Login required"))
			return
		}
		id, ok := httpx.UUIDParam(c, "id")
		if !ok {
			return
		}
		var input ResolveContentReportInput
		if err := c.ShouldBindJSON(&input); err != nil {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "decision is required"))
			return
		}
		decision := strings.ToLower(strings.TrimSpace(input.Decision))
		if decision != "upheld" && decision != "rejected" {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "decision must be upheld or rejected"))
			return
		}
		report, err := ApplyContentReportDecision(db, reviewer.ID, id, decision, input.ResolutionNote, false)
		if err != nil {
			httpx.Error(c, err)
			return
		}
		httpx.OK(c, http.StatusOK, report)
	}
}

// ApplyContentReportDecision closes a content report as "upheld" or "rejected".
// With closeSiblings, the other pending reports on the same target get the same decision.
func ApplyContentReportDecision(db *gorm.DB, reviewerID, reportID uuid.UUID, decision, note string, closeSiblings bool) (model.ContentReport, error) {
	var report model.ContentReport
	if err := db.Where("id = ?", reportID).First(&report).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return model.ContentReport{}, apperr.NotFound("content.report_not_found", "report not found")
		}
		return model.ContentReport{}, err
	}
	updates := map[string]any{
		"status":          decision,
		"reviewer_id":     reviewerID,
		"reviewed_at":     time.Now().UTC(),
		"resolution_note": strings.TrimSpace(note),
	}
	if err := db.Model(&report).Updates(updates).Error; err != nil {
		return model.ContentReport{}, err
	}
	if closeSiblings {
		if err := db.Model(&model.ContentReport{}).
			Where("target_type = ? AND target_id = ? AND status = ? AND id <> ?", report.TargetType, report.TargetID, "pending", reportID).
			Updates(updates).Error; err != nil {
			return model.ContentReport{}, err
		}
	}
	if err := db.Where("id = ?", reportID).First(&report).Error; err != nil {
		return model.ContentReport{}, err
	}
	return report, nil
}
