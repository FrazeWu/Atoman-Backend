package handlers

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"atoman/internal/model"
	"atoman/internal/platform/httpx"
)

// GetTimelineRecentChanges godoc
// @Summary 获取时间线全站最近更改
// @Description 返回公共时间线各词条与疆域边界的公开修订流及导入批次，支持按类别筛选。
// @Tags timeline
// @Produce json
// @Param page query int false "页码"
// @Param limit query int false "每页数量"
// @Param kind query string false "类别筛选 all/event/person/place/polity/collection/geo_feature/import"
// @Success 200 {object} TimelinePagedListResponse
// @Router /api/v1/timeline/recent-changes [get]
func GetTimelineRecentChanges(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, limit := httpx.PageParamsWith(c, "limit", 30, 100)
		offset := httpx.Offset(page, limit)
		kind := strings.TrimSpace(strings.ToLower(c.Query("kind")))

		if !db.Migrator().HasTable(&model.TimelineEntityRevision{}) {
			c.JSON(http.StatusOK, gin.H{"data": []TimelineRecentChangeItem{}, "total": 0, "page": page, "limit": limit})
			return
		}

		q := db.Model(&model.TimelineEntityRevision{}).Preload("Editor")
		if kind != "" && kind != "all" {
			q = q.Where("target_kind = ?", kind)
		}

		var total int64
		if err := q.Count(&total).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "加载最近更改失败"})
			return
		}
		var revs []model.TimelineEntityRevision
		if err := q.Order("created_at DESC").Limit(limit).Offset(offset).Find(&revs).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "加载最近更改失败"})
			return
		}

		items := make([]TimelineRecentChangeItem, 0, len(revs))
		for _, r := range revs {
			items = append(items, TimelineRecentChangeItem{
				ID:            r.ID,
				EntryType:     "revision",
				TargetKind:    r.TargetKind,
				KindLabel:     timelineKindLabel(r.TargetKind),
				TargetID:      r.TargetID,
				TargetTitle:   r.TargetTitle,
				VersionNumber: r.VersionNumber,
				EditType:      r.EditType,
				ChangeSummary: r.ChangeSummary,
				Sources:       r.SourcesJSON,
				Editor:        model.PublicUserFromUser(r.Editor),
				HasGeoDiff:    strings.TrimSpace(r.BeforeGeoJSON) != "" || strings.TrimSpace(r.AfterGeoJSON) != "",
				BeforeGeoJSON: r.BeforeGeoJSON,
				AfterGeoJSON:  r.AfterGeoJSON,
				CreatedAt:     r.CreatedAt,
			})
		}

		c.JSON(http.StatusOK, gin.H{
			"data":  items,
			"total": total,
			"page":  page,
			"limit": limit,
		})
	}
}

// GetTimelineEntityRevisions godoc
// @Summary 获取任意公共时间线词条的版本历史
// @Tags timeline
// @Produce json
// @Param kind path string true "词条类型 event/person/place/polity/collection/geo_feature"
// @Param id path string true "词条 UUID"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/entities/{kind}/{id}/revisions [get]
func GetTimelineEntityRevisions(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		kind := strings.TrimSpace(c.Param("kind"))
		targetID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的词条编号"})
			return
		}
		var revs []model.TimelineEntityRevision
		if err := db.Preload("Editor").
			Where("target_kind = ? AND target_id = ?", kind, targetID).
			Order("version_number DESC, created_at DESC").
			Limit(50).
			Find(&revs).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "加载版本历史失败"})
			return
		}
		out := make([]TimelineEntityRevisionDTO, 0, len(revs))
		for _, r := range revs {
			out = append(out, TimelineEntityRevisionDTO{
				TimelineEntityRevision: r,
				Editor:                 model.PublicUserFromUser(r.Editor),
				KindLabel:              timelineKindLabel(r.TargetKind),
				HasGeoDiff:             strings.TrimSpace(r.BeforeGeoJSON) != "" || strings.TrimSpace(r.AfterGeoJSON) != "",
			})
		}
		c.JSON(http.StatusOK, gin.H{"data": out})
	}
}

type RevertEntityRevisionInput struct {
	ChangeSummary string `json:"change_summary"`
}

// RevertTimelineEntityRevision godoc
// @Summary 一键回退词条到指定版本
// @Description 所有已登录用户均可将未开启保护的公共词条或疆域边界回退到指定历史版本并生成新版本记录。
// @Tags timeline
// @Accept json
// @Produce json
// @Param kind path string true "词条类型"
// @Param id path string true "词条 UUID"
// @Param revision_id path string true "修订版本 UUID"
// @Param input body RevertEntityRevisionInput false "回退说明"
// @Success 200 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/entities/{kind}/{id}/revisions/{revision_id}/revert [post]
func RevertTimelineEntityRevision(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, role, ok := currentTimelineUser(c)
		if !ok || !checkTimelineWriteRateLimit(c, userID) {
			return
		}
		kind := strings.TrimSpace(c.Param("kind"))
		targetID, err := uuid.Parse(c.Param("id"))
		revID, revErr := uuid.Parse(c.Param("revision_id"))
		if err != nil || revErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的编号"})
			return
		}
		var rev model.TimelineEntityRevision
		if err := db.First(&rev, "id = ? AND target_kind = ? AND target_id = ?", revID, kind, targetID).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到目标修订版本"})
			return
		}
		var input RevertEntityRevisionInput
		_ = c.ShouldBindJSON(&input)
		reason := strings.TrimSpace(input.ChangeSummary)
		if reason == "" {
			reason = "回退至上一修订状态"
		}

		switch kind {
		case "event":
			var current model.TimelineEvent
			if err := db.First(&current, "id = ?", targetID).Error; err != nil {
				c.JSON(http.StatusNotFound, gin.H{"error": "未找到目标事件"})
				return
			}
			if !enforceProtectionLock(c, current.ProtectionLevel, role) {
				return
			}
			var snap timelineEventDTO
			if err := json.Unmarshal(rev.SnapshotJSON, &snap); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "历史快照解析失败"})
				return
			}
			parsedEventDate, err := parseDateTime(snap.EventDate)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "历史快照时间解析失败"})
				return
			}
			var parsedEndDate *time.Time
			if snap.EndDate != nil && strings.TrimSpace(*snap.EndDate) != "" {
				if parsedEnd, err := parseDateTime(*snap.EndDate); err == nil {
					parsedEndDate = &parsedEnd
				}
			}
			updates := map[string]any{
				"title":               snap.Title,
				"description":         snap.Description,
				"content":             snap.Content,
				"event_date":          parsedEventDate,
				"end_date":            parsedEndDate,
				"start_year":          snap.StartYear,
				"start_month":         snap.StartMonth,
				"start_day":           snap.StartDay,
				"start_season":        snap.StartSeason,
				"start_precision":     snap.StartPrecision,
				"start_circa":         snap.StartCirca,
				"start_calendar_text": snap.StartCalendarText,
				"start_sort_key":      snap.StartSortKey,
				"end_year":            snap.EndYear,
				"end_sort_key":        snap.EndSortKey,
				"location":            snap.Location,
				"place_id":            snap.PlaceID,
				"polity_id":           snap.PolityID,
				"latitude":            snap.Latitude,
				"longitude":           snap.Longitude,
				"source":              snap.Source,
				"sources_json":        safeRawJSON(snap.Sources, string(safeRawJSON(snap.SourcesJSON, "[]"))),
				"category":            snap.Category,
				"tags":                snap.Tags,
			}
			if err := db.Model(&current).Updates(updates).Error; err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "回退失败"})
				return
			}
			syncPointGeomIfPostGIS(db, "timeline_events", "geom", current.ID, snap.Latitude, snap.Longitude)
			db.First(&current, "id = ?", targetID)
			_ = recordEntityRevision(db, "event", current.ID, current.Title, userID, "revert", reason, current.SourcesJSON, current, "", "", &rev.ID, nil)
			c.JSON(http.StatusOK, gin.H{"data": timelineEventFromModel(current)})
			return
		case "person":
			var current model.TimelinePerson
			if err := db.First(&current, "id = ?", targetID).Error; err != nil {
				c.JSON(http.StatusNotFound, gin.H{"error": "未找到目标人物"})
				return
			}
			if !enforceProtectionLock(c, current.ProtectionLevel, role) {
				return
			}
			var snap timelinePersonDTO
			if err := json.Unmarshal(rev.SnapshotJSON, &snap); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "历史快照解析失败"})
				return
			}
			var birthTime, deathTime *time.Time
			if snap.BirthDate != nil && strings.TrimSpace(*snap.BirthDate) != "" {
				if parsedB, err := parseDateTime(*snap.BirthDate); err == nil {
					birthTime = &parsedB
				}
			}
			if snap.DeathDate != nil && strings.TrimSpace(*snap.DeathDate) != "" {
				if parsedD, err := parseDateTime(*snap.DeathDate); err == nil {
					deathTime = &parsedD
				}
			}
			updates := map[string]any{
				"name":                snap.Name,
				"bio":                 snap.Bio,
				"birth_date":          birthTime,
				"death_date":          deathTime,
				"birth_year":          snap.BirthYear,
				"birth_sort_key":      snap.BirthSortKey,
				"death_year":          snap.DeathYear,
				"death_sort_key":      snap.DeathSortKey,
				"polity_id":           snap.PolityID,
				"sources_json":        safeRawJSON(snap.Sources, string(safeRawJSON(snap.SourcesJSON, "[]"))),
				"tags":                snap.Tags,
			}
			if err := db.Model(&current).Updates(updates).Error; err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "回退失败"})
				return
			}
			db.First(&current, "id = ?", targetID)
			_ = recordEntityRevision(db, "person", current.ID, current.Name, userID, "revert", reason, current.SourcesJSON, current, "", "", &rev.ID, nil)
			c.JSON(http.StatusOK, gin.H{"data": timelinePersonFromModel(current)})
			return
		case "place":
			var current model.TimelinePlace
			if err := db.First(&current, "id = ?", targetID).Error; err != nil {
				c.JSON(http.StatusNotFound, gin.H{"error": "未找到目标地名"})
				return
			}
			if !enforceProtectionLock(c, current.ProtectionLevel, role) {
				return
			}
			var snap model.TimelinePlace
			if err := json.Unmarshal(rev.SnapshotJSON, &snap); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "历史快照解析失败"})
				return
			}
			updates := map[string]any{
				"canonical_name":    snap.CanonicalName,
				"modern_name":       snap.ModernName,
				"modern_admin_path": snap.ModernAdminPath,
				"place_type":        snap.PlaceType,
				"latitude":          snap.Latitude,
				"longitude":         snap.Longitude,
				"description":       snap.Description,
				"sources_json":      snap.SourcesJSON,
			}
			if err := db.Model(&current).Updates(updates).Error; err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "回退失败"})
				return
			}
			syncPointGeomIfPostGIS(db, "timeline_places", "geom", current.ID, &snap.Latitude, &snap.Longitude)
			db.First(&current, "id = ?", targetID)
			_ = recordEntityRevision(db, "place", current.ID, current.CanonicalName, userID, "revert", reason, current.SourcesJSON, current, "", "", &rev.ID, nil)
			c.JSON(http.StatusOK, gin.H{"data": current})
			return
		case "polity":
			var current model.TimelinePolity
			if err := db.First(&current, "id = ?", targetID).Error; err != nil {
				c.JSON(http.StatusNotFound, gin.H{"error": "未找到目标政权"})
				return
			}
			if !enforceProtectionLock(c, current.ProtectionLevel, role) {
				return
			}
			var snap model.TimelinePolity
			if err := json.Unmarshal(rev.SnapshotJSON, &snap); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "历史快照解析失败"})
				return
			}
			updates := map[string]any{
				"name":             snap.Name,
				"polity_type":      snap.PolityType,
				"start_year":       snap.StartYear,
				"end_year":         snap.EndYear,
				"capital_place_id": snap.CapitalPlaceID,
				"color_hex":        snap.ColorHex,
				"description":      snap.Description,
				"sources_json":     snap.SourcesJSON,
			}
			if err := db.Model(&current).Updates(updates).Error; err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "回退失败"})
				return
			}
			db.First(&current, "id = ?", targetID)
			_ = recordEntityRevision(db, "polity", current.ID, current.Name, userID, "revert", reason, current.SourcesJSON, current, "", "", &rev.ID, nil)
			c.JSON(http.StatusOK, gin.H{"data": current})
			return
		case "geo_feature":
			var current model.TimelineGeoFeature
			if err := db.First(&current, "id = ?", targetID).Error; err != nil {
				c.JSON(http.StatusNotFound, gin.H{"error": "未找到地理要素"})
				return
			}
			if !enforceProtectionLock(c, current.ProtectionLevel, role) {
				return
			}
			var snap model.TimelineGeoFeature
			if err := json.Unmarshal(rev.SnapshotJSON, &snap); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "历史快照解析失败"})
				return
			}
			beforeGeo := current.GeoJSONText
			updates := map[string]any{
				"name":            snap.Name,
				"modern_name":     snap.ModernName,
				"valid_from_year": snap.ValidFromYear,
				"valid_to_year":   snap.ValidToYear,
				"geo_json_text":   snap.GeoJSONText,
				"change_note":     snap.ChangeNote,
				"sources_json":    snap.SourcesJSON,
			}
			if err := db.Model(&current).Updates(updates).Error; err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "回退失败"})
				return
			}
			syncGeoJSONGeomIfPostGIS(db, "timeline_geo_features", "feature_geom", current.ID, snap.GeoJSONText)
			db.First(&current, "id = ?", targetID)
			_ = recordEntityRevision(db, "geo_feature", current.ID, current.Name, userID, "revert", reason, current.SourcesJSON, current, beforeGeo, current.GeoJSONText, &rev.ID, nil)
			c.JSON(http.StatusOK, gin.H{"data": current})
			return
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "暂不支持该类型的直接回退"})
			return
		}
	}
}

type DuplicateReportInput struct {
	TargetKind     string    `json:"target_kind" binding:"required"`
	SourceEntityID uuid.UUID `json:"source_entity_id" binding:"required"`
	TargetEntityID uuid.UUID `json:"target_entity_id" binding:"required"`
	Reason         string    `json:"reason" binding:"required"`
}

// CreateTimelineDuplicateReport godoc
// @Summary 反馈重复词条并建议合并
// @Tags timeline
// @Accept json
// @Produce json
// @Param input body DuplicateReportInput true "重复反馈"
// @Success 201 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/duplicate-reports [post]
func CreateTimelineDuplicateReport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, ok := currentTimelineUser(c)
		if !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
			return
		}
		var input DuplicateReportInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if input.SourceEntityID == input.TargetEntityID {
			c.JSON(http.StatusBadRequest, gin.H{"error": "待合并的两个词条不能相同"})
			return
		}
		rep := model.TimelineDuplicateReport{
			ReporterID:     userID,
			TargetKind:     strings.TrimSpace(input.TargetKind),
			SourceEntityID: input.SourceEntityID,
			TargetEntityID: input.TargetEntityID,
			Reason:         strings.TrimSpace(input.Reason),
			Status:         "open",
		}
		if err := db.Create(&rep).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "提交重复反馈失败"})
			return
		}
		c.JSON(http.StatusCreated, gin.H{"data": rep})
	}
}

type MergeEntitiesInput struct {
	TargetKind string    `json:"target_kind" binding:"required"` // person / polity / place / event
	SourceID   uuid.UUID `json:"source_id" binding:"required"`
	TargetID   uuid.UUID `json:"target_id" binding:"required"`
	Reason     string    `json:"reason" binding:"required"`
}

// MergeTimelineEntities godoc
// @Summary 管理员无损合并重复时间线词条
// @Tags timeline
// @Accept json
// @Produce json
// @Param input body MergeEntitiesInput true "合并请求"
// @Success 200 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/admin/merge [post]
func MergeTimelineEntities(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, role, ok := currentTimelineUser(c)
		if !ok || !canEditTimelineProtected(role) {
			c.JSON(http.StatusForbidden, gin.H{"error": "仅限管理员或版主执行词条合并"})
			return
		}
		var input MergeEntitiesInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if input.SourceID == input.TargetID {
			c.JSON(http.StatusBadRequest, gin.H{"error": "源词条与目标词条不能相同"})
			return
		}
		kind := strings.TrimSpace(input.TargetKind)
		err := db.Transaction(func(tx *gorm.DB) error {
			switch kind {
			case "person":
				var src, dst model.TimelinePerson
				if err := tx.First(&src, "id = ?", input.SourceID).Error; err != nil {
					return err
				}
				if err := tx.First(&dst, "id = ?", input.TargetID).Error; err != nil {
					return err
				}
				if err := tx.Model(&model.PersonLocation{}).Where("person_id = ?", src.ID).Update("person_id", dst.ID).Error; err != nil {
					return err
				}
				if err := tx.Model(&model.TimelineEventParticipant{}).Where("participant_kind = ? AND participant_id = ?", "person", src.ID).Update("participant_id", dst.ID).Error; err != nil {
					return err
				}
				if err := tx.Model(&model.TimelinePersonAlias{}).Where("person_id = ?", src.ID).Update("person_id", dst.ID).Error; err != nil {
					return err
				}
				if src.Name != "" && !strings.EqualFold(src.Name, dst.Name) {
					_ = tx.Create(&model.TimelinePersonAlias{PersonID: dst.ID, Alias: src.Name, AliasType: "other"}).Error
				}
				if err := tx.Model(&src).Update("redirect_to", dst.ID).Error; err != nil {
					return err
				}
				_ = recordEntityRevision(tx, "person", dst.ID, dst.Name, userID, "merge", "合并重复人物「"+src.Name+"」："+input.Reason, dst.SourcesJSON, dst, "", "", nil, nil)
			case "polity":
				var src, dst model.TimelinePolity
				if err := tx.First(&src, "id = ?", input.SourceID).Error; err != nil {
					return err
				}
				if err := tx.First(&dst, "id = ?", input.TargetID).Error; err != nil {
					return err
				}
				_ = tx.Model(&model.TimelinePolityAlias{}).Where("polity_id = ?", src.ID).Update("polity_id", dst.ID).Error
				_ = tx.Model(&model.TimelineEvent{}).Where("polity_id = ?", src.ID).Update("polity_id", dst.ID).Error
				_ = tx.Model(&model.TimelineGeoFeature{}).Where("polity_id = ?", src.ID).Update("polity_id", dst.ID).Error
				_ = tx.Create(&model.TimelinePolityAlias{PolityID: dst.ID, Alias: src.Name}).Error
				if err := tx.Model(&src).Update("redirect_to", dst.ID).Error; err != nil {
					return err
				}
			case "place":
				var src, dst model.TimelinePlace
				if err := tx.First(&src, "id = ?", input.SourceID).Error; err != nil {
					return err
				}
				if err := tx.First(&dst, "id = ?", input.TargetID).Error; err != nil {
					return err
				}
				_ = tx.Model(&model.TimelinePlaceName{}).Where("place_id = ?", src.ID).Update("place_id", dst.ID).Error
				_ = tx.Model(&model.TimelineEvent{}).Where("place_id = ?", src.ID).Update("place_id", dst.ID).Error
				_ = tx.Create(&model.TimelinePlaceName{PlaceID: dst.ID, Name: src.CanonicalName, EraLabel: "并入异名", SourcesJSON: src.SourcesJSON}).Error
				if err := tx.Model(&src).Update("redirect_to", dst.ID).Error; err != nil {
					return err
				}
			case "event":
				var src, dst model.TimelineEvent
				if err := tx.First(&src, "id = ?", input.SourceID).Error; err != nil {
					return err
				}
				if err := tx.First(&dst, "id = ?", input.TargetID).Error; err != nil {
					return err
				}
				_ = tx.Model(&model.TimelineCollectionItem{}).Where("event_id = ?", src.ID).Update("event_id", dst.ID).Error
				_ = tx.Model(&model.TimelineEventRelation{}).Where("source_event_id = ?", src.ID).Update("source_event_id", dst.ID).Error
				_ = tx.Model(&model.TimelineEventRelation{}).Where("target_event_id = ?", src.ID).Update("target_event_id", dst.ID).Error
				if err := tx.Model(&src).Update("redirect_to", dst.ID).Error; err != nil {
					return err
				}
			default:
				return gorm.ErrInvalidData
			}
			_ = tx.Model(&model.TimelineDuplicateReport{}).
				Where("target_kind = ? AND source_entity_id = ?", kind, input.SourceID).
				Updates(map[string]any{"status": "merged", "reviewed_by": userID}).Error
			return tx.Create(&model.TimelineMergeLog{
				TargetKind:     kind,
				SourceEntityID: input.SourceID,
				TargetEntityID: input.TargetID,
				MergedBy:       userID,
				Reason:         strings.TrimSpace(input.Reason),
				MergedAt:       time.Now(),
			}).Error
		})
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "执行无损合并失败：" + err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"target_kind": kind, "source_id": input.SourceID, "target_id": input.TargetID}, "message": "已无损合并并设置自动跳转"})
	}
}

type TimelineSetProtectionInput struct {
	ProtectionLevel string `json:"protection_level" binding:"required"` // open / protected
}

// SetTimelineProtection godoc
// @Summary 设置时间线词条保护状态
// @Tags timeline
// @Accept json
// @Produce json
// @Param kind path string true "词条类型"
// @Param id path string true "词条 UUID"
// @Param input body TimelineSetProtectionInput true "保护状态"
// @Success 200 {object} MessageResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/admin/protection/{kind}/{id} [put]
func SetTimelineProtection(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		_, role, ok := currentTimelineUser(c)
		if !ok || !canEditTimelineProtected(role) {
			c.JSON(http.StatusForbidden, gin.H{"error": "仅限管理员或版主调整保护状态"})
			return
		}
		var input TimelineSetProtectionInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		lvl := strings.TrimSpace(strings.ToLower(input.ProtectionLevel))
		if lvl != "open" && lvl != "protected" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的保护状态"})
			return
		}
		kind := strings.TrimSpace(c.Param("kind"))
		id := c.Param("id")
		var err error
		switch kind {
		case "event":
			err = db.Model(&model.TimelineEvent{}).Where("id = ?", id).Update("protection_level", lvl).Error
		case "person":
			err = db.Model(&model.TimelinePerson{}).Where("id = ?", id).Update("protection_level", lvl).Error
		case "place":
			err = db.Model(&model.TimelinePlace{}).Where("id = ?", id).Update("protection_level", lvl).Error
		case "polity":
			err = db.Model(&model.TimelinePolity{}).Where("id = ?", id).Update("protection_level", lvl).Error
		case "collection":
			err = db.Model(&model.TimelineCollection{}).Where("id = ?", id).Update("protection_level", lvl).Error
		case "geo_feature":
			err = db.Model(&model.TimelineGeoFeature{}).Where("id = ?", id).Update("protection_level", lvl).Error
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "未知词条类型"})
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "更新保护状态失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "保护状态已更新"})
	}
}
