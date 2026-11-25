package handlers

import (
	"errors"
	"net/http"

	"atoman/internal/platform/authctx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"

	"atoman/internal/model"
)

func saveEventRevisionWithSummary(db *gorm.DB, event model.TimelineEvent, editorID uuid.UUID, changeSummary string) {
	endDate := ""
	if event.EndDate != nil {
		endDate = event.EndDate.Format("2006-01-02")
	}
	rev := model.TimelineRevision{
		EventID:       event.ID,
		EditorID:      editorID,
		Title:         event.Title,
		Description:   event.Description,
		Content:       event.Content,
		EventDate:     event.EventDate.Format("2006-01-02"),
		EndDate:       endDate,
		Location:      event.Location,
		Latitude:      event.Latitude,
		Longitude:     event.Longitude,
		Source:        event.Source,
		SourcesJSON:   event.SourcesJSON,
		ChangeSummary: changeSummary,
		Category:      event.Category,
		Tags:          append(pq.StringArray(nil), event.Tags...),
		IsPublic:      event.IsPublic,
	}
	db.Create(&rev)
}

func saveEventRevision(db *gorm.DB, event model.TimelineEvent, editorID uuid.UUID) {
	saveEventRevisionWithSummary(db, event, editorID, "")
}

// GetTimelineEventHistory godoc
// @Summary 获取事件修订历史
// @Description 返回时间线事件的修订快照列表。
// @Tags timeline
// @Produce json
// @Param id path string true "事件 UUID"
// @Success 200 {object} TimelineRevisionListResponse
// @Failure 500 {object} ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/events/{id}/history [get]
func GetTimelineEventHistory(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		viewer, ok := authctx.Current(c)
		if !ok || viewer.ID == uuid.Nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Login required"})
			return
		}
		var event model.TimelineEvent
		if err := db.First(&event, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "Event not found"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch event"})
			return
		}
		isOwner := event.UserID == viewer.ID
		isAdmin := authctx.RoleAtLeast(viewer.Role, authctx.RoleAdmin)
		canSeePrivateHistory := isOwner || isAdmin
		var revisions []model.TimelineRevision
		query := db.Preload("Editor").Where("event_id = ?", id)
		if !event.IsPublic && !canSeePrivateHistory {
			c.JSON(http.StatusNotFound, gin.H{"error": "Event not found"})
			return
		}
		if !canSeePrivateHistory {
			query = query.Where("is_public = ?", true)
		}
		if err := query.Order("created_at DESC").Find(&revisions).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch history"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": timelineRevisionsFromModels(revisions)})
	}
}

// RevertTimelineEvent godoc
// @Summary 回滚时间线事件
// @Description 管理员将时间线事件回滚到指定修订版本。
// @Tags timeline
// @Produce json
// @Param id path string true "事件 UUID"
// @Param revision_id path string true "修订 UUID"
// @Success 200 {object} MessageResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/events/{id}/revert/{revision_id} [post]
func RevertTimelineEvent(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !authctx.RoleAtLeast(c.GetString("role"), authctx.RoleAdmin) {
			c.JSON(http.StatusForbidden, gin.H{"error": "Admin only"})
			return
		}

		id := c.Param("id")
		revID := c.Param("revision_id")

		var rev model.TimelineRevision
		if err := db.First(&rev, "id = ? AND event_id = ?", revID, id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "Revision not found"})
			return
		}

		eventDate, _ := parseDateTime(rev.EventDate)
		updates := map[string]interface{}{
			"title":       rev.Title,
			"description": rev.Description,
			"content":     rev.Content,
			"event_date":  eventDate,
			"location":    rev.Location,
			"latitude":    rev.Latitude,
			"longitude":   rev.Longitude,
			"source":      rev.Source,
			"category":    rev.Category,
			"tags":        rev.Tags,
			"is_public":   rev.IsPublic,
		}
		if rev.EndDate != "" {
			if endDate, err := parseDateTime(rev.EndDate); err == nil {
				updates["end_date"] = endDate
			}
		} else {
			updates["end_date"] = nil
		}

		if err := db.Model(&model.TimelineEvent{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to revert event"})
			return
		}

		c.JSON(http.StatusOK, gin.H{"message": "reverted"})
	}
}
