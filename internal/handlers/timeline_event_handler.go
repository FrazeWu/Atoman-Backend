package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"

	"atoman/internal/model"
	"atoman/internal/platform/httpx"
	timelinecore "atoman/internal/timeline"
)

// ====== Event Handlers ======

// GetTimelineEvents godoc
// @Summary 获取时间线事件列表
// @Description 分页返回公开时间线事件，支持分类、政权、地名和公元前/后年份范围筛选。
// @Tags timeline
// @Produce json
// @Param page query int false "页码"
// @Param limit query int false "每页数量"
// @Param search query string false "标题、描述、地点或正文搜索"
// @Param category query string false "分类"
// @Param year_start query int false "起始年份（负数表示公元前）"
// @Param year_end query int false "结束年份（负数表示公元前）"
// @Param polity_id query string false "政权 UUID"
// @Param place_id query string false "地名 UUID"
// @Param sort query string false "排序 asc/desc"
// @Param include_relations query bool false "是否附带事件因果关系"
// @Success 200 {object} TimelineEventListResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/v1/timeline/events [get]
func GetTimelineEvents(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, limit := httpx.PageParamsWith(c, "limit", 50, 200)
		offset := httpx.Offset(page, limit)

		category := strings.TrimSpace(c.Query("category"))
		search := strings.TrimSpace(c.Query("search"))
		yearStart := strings.TrimSpace(c.Query("year_start"))
		yearEnd := strings.TrimSpace(c.Query("year_end"))
		polityIDRaw := strings.TrimSpace(c.Query("polity_id"))
		placeIDRaw := strings.TrimSpace(c.Query("place_id"))
		tag := strings.TrimSpace(c.Query("tag"))
		sortDir := strings.ToLower(strings.TrimSpace(c.Query("sort")))
		includeRelationsRaw := strings.TrimSpace(c.Query("include_relations"))
		includeRelations := strings.EqualFold(includeRelationsRaw, "true") || includeRelationsRaw == "1"

		query := db.Model(&model.TimelineEvent{}).Preload("User").Where("is_public = ?", true).Where("redirect_to IS NULL")

		if search != "" {
			pattern := handlerContainsPattern(search)
			query = query.Where(
				"LOWER(title) LIKE ? ESCAPE '\\' OR LOWER(description) LIKE ? ESCAPE '\\' OR LOWER(content) LIKE ? ESCAPE '\\' OR LOWER(location) LIKE ? ESCAPE '\\'",
				pattern, pattern, pattern, pattern,
			)
		}
		if category != "" {
			if normCat, ok := timelinecore.NormalizeCategory(category); ok {
				query = query.Where("(category = ? OR category = ?)", normCat, category)
			} else {
				query = query.Where("category = ?", category)
			}
		}
		if polityIDRaw != "" {
			if pid, err := uuid.Parse(polityIDRaw); err == nil {
				query = query.Where("polity_id = ?", pid)
			}
		}
		if placeIDRaw != "" {
			if pid, err := uuid.Parse(placeIDRaw); err == nil {
				query = query.Where("place_id = ?", pid)
			}
		}
		if tag != "" && db.Dialector.Name() == "postgres" {
			query = query.Where("? = ANY(tags)", tag)
		}

		var ysPtr, yePtr *int
		if yearStart != "" {
			if y, err := strconv.Atoi(yearStart); err == nil && y != 0 {
				ysPtr = &y
			}
		}
		if yearEnd != "" {
			if y, err := strconv.Atoi(yearEnd); err == nil && y != 0 {
				yePtr = &y
			}
		}
		minKey, maxKey := timelinecore.YearRangeToSortKeys(ysPtr, yePtr)
		if minKey != nil {
			query = query.Where("((start_sort_key > 0 AND start_sort_key >= ?) OR (start_sort_key = 0 AND event_date >= ?))",
				*minKey, time.Date(*ysPtr, 1, 1, 0, 0, 0, 0, time.UTC))
		}
		if maxKey != nil {
			query = query.Where("((start_sort_key > 0 AND start_sort_key <= ?) OR (start_sort_key = 0 AND event_date <= ?))",
				*maxKey, time.Date(*yePtr, 12, 31, 23, 59, 59, 0, time.UTC))
		}

		var total int64
		if err := query.Count(&total).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "加载事件总数失败"})
			return
		}

		orderClause := "CASE WHEN start_sort_key > 0 THEN 0 ELSE 1 END ASC, start_sort_key ASC, event_date ASC, timeline_events.id ASC"
		if sortDir == "desc" {
			orderClause = "CASE WHEN start_sort_key > 0 THEN 0 ELSE 1 END ASC, start_sort_key DESC, event_date DESC, timeline_events.id DESC"
		}
		var events []model.TimelineEvent
		if err := query.Order(orderClause).Limit(limit).Offset(offset).Find(&events).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "加载事件列表失败"})
			return
		}

		dtos := timelineEventsFromModels(events)
		if includeRelations && len(dtos) > 0 {
			hydrateEventRelationsBatch(db, dtos)
		}

		c.JSON(http.StatusOK, gin.H{
			"data":  dtos,
			"total": total,
			"page":  page,
			"limit": limit,
		})
	}
}

// GetTimelineEvent godoc
// @Summary 获取时间线事件详情
// @Description 返回单个时间线事件详情，含候选时间、参与人物/政权、因果上下游关系与重定向处理。
// @Tags timeline
// @Produce json
// @Param id path string true "事件 UUID"
// @Success 200 {object} TimelineEventResponse
// @Failure 404 {object} ErrorResponse
// @Router /api/v1/timeline/events/{id} [get]
func GetTimelineEvent(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		var event model.TimelineEvent
		if err := db.Preload("User").First(&event, "id = ? AND is_public = ?", id, true).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到该历史事件"})
			return
		}
		var redirectedFrom *uuid.UUID
		if event.RedirectTo != nil {
			var target model.TimelineEvent
			if err := db.Preload("User").First(&target, "id = ? AND is_public = ?", *event.RedirectTo, true).Error; err == nil {
				oldID := event.ID
				redirectedFrom = &oldID
				event = target
			}
		}

		dto := timelineEventFromModel(event)
		dto.RedirectedFrom = redirectedFrom
		hydrateEventRelationsAndDetails(db, &dto)
		c.JSON(http.StatusOK, gin.H{"data": dto})
	}
}

// CheckTimelineEventDuplicates godoc
// @Summary 检查同名或同年疑似重复事件
// @Description 按事件标题和发生年份检索公共库中可能重复的条目。
// @Tags timeline
// @Produce json
// @Param title query string true "事件标题"
// @Param year query int false "发生年份"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/events/check-duplicates [get]
func CheckTimelineEventDuplicates(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		title := strings.TrimSpace(c.Query("title"))
		yearStr := strings.TrimSpace(c.Query("year"))
		if title == "" {
			c.JSON(http.StatusOK, gin.H{"data": []timelineEventDTO{}})
			return
		}
		pattern := handlerContainsPattern(title)
		q := db.Model(&model.TimelineEvent{}).Where("is_public = ? AND redirect_to IS NULL AND LOWER(title) LIKE ? ESCAPE '\\'", true, pattern)
		if yearStr != "" {
			if y, err := strconv.Atoi(yearStr); err == nil && y != 0 {
				q = q.Where("start_year BETWEEN ? AND ?", y-2, y+2)
			}
		}
		var matches []model.TimelineEvent
		if err := q.Limit(8).Find(&matches).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查重检测失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": timelineEventsFromModels(matches)})
	}
}

type CreateEventParticipantInput struct {
	ParticipantKind string    `json:"participant_kind"`
	ParticipantID   uuid.UUID `json:"participant_id"`
	Role            string    `json:"role"`
}

type CreateEventInput struct {
	Title            string                        `json:"title" binding:"required"`
	Description      string                        `json:"description"`
	Content          string                        `json:"content"`
	EventDate        string                        `json:"event_date"`
	EndDate          string                        `json:"end_date"`
	StartDate        *HistoricalDateInput          `json:"start_date"`
	EndHistorical    *HistoricalDateInput          `json:"end_historical"`
	Location         string                        `json:"location"`
	PlaceID          *uuid.UUID                    `json:"place_id"`
	PolityID         *uuid.UUID                    `json:"polity_id"`
	ParentEventID    *uuid.UUID                    `json:"parent_event_id"`
	Latitude         *float64                      `json:"latitude"`
	Longitude        *float64                      `json:"longitude"`
	Source           string                        `json:"source"`
	Sources          []TimelineSourceInput         `json:"sources"`
	Category         string                        `json:"category"`
	Tags             []string                      `json:"tags"`
	AlternativeDates []AlternativeDateInput        `json:"alternative_dates"`
	Participants     []CreateEventParticipantInput `json:"participants"`
	ChangeSummary    string                        `json:"change_summary"`
	IsPublic         *bool                         `json:"is_public"`
}

// CreateTimelineEvent godoc
// @Summary 创建时间线事件
// @Description 创建公共时间线事件并保存首个修订快照。
// @Tags timeline
// @Accept json
// @Produce json
// @Param input body CreateEventInput true "事件输入"
// @Success 201 {object} TimelineEventResponse
// @Failure 400 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/events [post]
func CreateTimelineEvent(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, ok := currentTimelineUser(c)
		if !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
			return
		}
		if !checkTimelineWriteRateLimit(c, userID) {
			return
		}

		var input CreateEventInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		title := strings.TrimSpace(input.Title)
		if title == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请填写事件标题"})
			return
		}

		hdStart, eventDate, err := parseHistoricalOrLegacyDate(input.StartDate, input.EventDate, true)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		hdEnd, endTime, err := parseHistoricalOrLegacyDate(input.EndHistorical, input.EndDate, false)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		sourcesJSON, legacySource, err := normalizeTimelineSources(input.Sources, input.Source)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		normCategory, okCat := timelinecore.NormalizeCategory(input.Category)
		if !okCat {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请选择有效的事件一级分类"})
			return
		}

		locationText := strings.TrimSpace(input.Location)
		latPtr, lngPtr := input.Latitude, input.Longitude
		if input.PlaceID != nil && db.Migrator().HasTable(&model.TimelinePlace{}) {
			var place model.TimelinePlace
			if err := db.First(&place, "id = ?", *input.PlaceID).Error; err == nil {
				if locationText == "" {
					locationText = place.CanonicalName + " · 今" + place.ModernName
				}
				if latPtr == nil && lngPtr == nil {
					latPtr = &place.Latitude
					lngPtr = &place.Longitude
				}
			}
		}
		if locationText == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请填写事件发生地点或关联古今地名"})
			return
		}
		if (latPtr == nil) != (lngPtr == nil) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "经度与纬度必须同时填写或同时留空"})
			return
		}

		event := model.TimelineEvent{
			UserID:            userID,
			Title:             title,
			Description:       strings.TrimSpace(input.Description),
			Content:           input.Content,
			EventDate:         eventDate,
			StartYear:         hdStart.Year,
			StartMonth:        hdStart.Month,
			StartDay:          hdStart.Day,
			StartSeason:       hdStart.Season,
			StartPrecision:    hdStart.Precision,
			StartCirca:        hdStart.Circa,
			StartCalendarText: hdStart.CalendarText,
			StartSortKey:      timelinecore.ComputeSortKey(*hdStart),
			Location:          locationText,
			PlaceID:           input.PlaceID,
			PolityID:          input.PolityID,
			ParentEventID:     input.ParentEventID,
			Latitude:          latPtr,
			Longitude:         lngPtr,
			Source:            legacySource,
			SourcesJSON:       sourcesJSON,
			Category:          normCategory,
			Tags:              pq.StringArray(input.Tags),
			IsPublic:          true,
			ProtectionLevel:   "open",
		}
		if hdEnd != nil {
			t := endTime
			k := timelinecore.ComputeSortKey(*hdEnd)
			event.EndDate = &t
			event.EndYear = &hdEnd.Year
			event.EndMonth = hdEnd.Month
			event.EndDay = hdEnd.Day
			event.EndSeason = hdEnd.Season
			event.EndPrecision = hdEnd.Precision
			event.EndCirca = hdEnd.Circa
			event.EndCalendarText = hdEnd.CalendarText
			event.EndSortKey = &k
		}

		if err := db.Create(&event).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "创建事件失败"})
			return
		}
		syncPointGeomIfPostGIS(db, "timeline_events", "geom", event.ID, event.Latitude, event.Longitude)
		saveEventSubrecords(db, event.ID, input.AlternativeDates, input.Participants)

		db.Preload("User").First(&event, event.ID)
		saveEventRevisionWithSummary(db, event, userID, input.ChangeSummary)
		_ = recordEntityRevision(db, "event", event.ID, event.Title, userID, "create", "创建事件词条", event.SourcesJSON, event, "", "", nil, nil)
		dto := timelineEventFromModel(event)
		hydrateEventRelationsAndDetails(db, &dto)
		c.JSON(http.StatusCreated, gin.H{"data": dto})
	}
}

// UpdateTimelineEvent godoc
// @Summary 更新时间线事件
// @Description 所有已登录用户均可直接协作完善未受保护的公共时间线事件，并需填写修改原因与史料出处；受保护词条需提交修订建议。
// @Tags timeline
// @Accept json
// @Produce json
// @Param id path string true "事件 UUID"
// @Param input body CreateEventInput true "事件输入"
// @Success 200 {object} TimelineEventResponse
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/events/{id} [put]
func UpdateTimelineEvent(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, role, ok := currentTimelineUser(c)
		if !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
			return
		}
		if !checkTimelineWriteRateLimit(c, userID) {
			return
		}

		id := c.Param("id")
		var event model.TimelineEvent
		if err := db.First(&event, "id = ?", id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到该历史事件"})
			return
		}
		if event.RedirectTo != nil {
			c.JSON(http.StatusConflict, gin.H{"error": "该词条已合并至目标词条，请前往目标词条编辑"})
			return
		}
		if !enforceProtectionLock(c, event.ProtectionLevel, role) {
			return
		}

		var input CreateEventInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		title := strings.TrimSpace(input.Title)
		if title == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请填写事件标题"})
			return
		}

		hdStart, eventDate, err := parseHistoricalOrLegacyDate(input.StartDate, input.EventDate, true)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		hdEnd, endTime, err := parseHistoricalOrLegacyDate(input.EndHistorical, input.EndDate, false)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		sourcesJSON, legacySource, err := normalizeTimelineSources(input.Sources, input.Source)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		normCategory, okCat := timelinecore.NormalizeCategory(input.Category)
		if !okCat {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请选择有效的事件一级分类"})
			return
		}

		locationText := strings.TrimSpace(input.Location)
		latPtr, lngPtr := input.Latitude, input.Longitude
		if input.PlaceID != nil && db.Migrator().HasTable(&model.TimelinePlace{}) {
			var place model.TimelinePlace
			if err := db.First(&place, "id = ?", *input.PlaceID).Error; err == nil && locationText == "" {
				locationText = place.CanonicalName + " · 今" + place.ModernName
			}
		}
		if locationText == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请填写事件发生地点"})
			return
		}
		if (latPtr == nil) != (lngPtr == nil) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "经度与纬度必须同时填写或同时留空"})
			return
		}
		changeSummary := strings.TrimSpace(input.ChangeSummary)
		if changeSummary == "" && len(input.Sources) > 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "编辑已有词条时请简要填写修改原因"})
			return
		}
		if changeSummary == "" {
			changeSummary = "更新事件条目"
		}

		updates := map[string]interface{}{
			"title":               title,
			"description":         strings.TrimSpace(input.Description),
			"content":             input.Content,
			"event_date":          eventDate,
			"start_year":          hdStart.Year,
			"start_month":         hdStart.Month,
			"start_day":           hdStart.Day,
			"start_season":        hdStart.Season,
			"start_precision":     hdStart.Precision,
			"start_circa":         hdStart.Circa,
			"start_calendar_text": hdStart.CalendarText,
			"start_sort_key":      timelinecore.ComputeSortKey(*hdStart),
			"location":            locationText,
			"place_id":            input.PlaceID,
			"polity_id":           input.PolityID,
			"parent_event_id":     input.ParentEventID,
			"latitude":            latPtr,
			"longitude":           lngPtr,
			"source":              legacySource,
			"sources_json":        sourcesJSON,
			"category":            normCategory,
			"tags":                pq.StringArray(input.Tags),
			"is_public":           true,
		}
		if hdEnd != nil {
			t := endTime
			k := timelinecore.ComputeSortKey(*hdEnd)
			updates["end_date"] = &t
			updates["end_year"] = &hdEnd.Year
			updates["end_month"] = hdEnd.Month
			updates["end_day"] = hdEnd.Day
			updates["end_season"] = hdEnd.Season
			updates["end_precision"] = hdEnd.Precision
			updates["end_circa"] = hdEnd.Circa
			updates["end_calendar_text"] = hdEnd.CalendarText
			updates["end_sort_key"] = &k
		} else {
			updates["end_date"] = nil
			updates["end_year"] = nil
			updates["end_month"] = nil
			updates["end_day"] = nil
			updates["end_season"] = ""
			updates["end_precision"] = ""
			updates["end_circa"] = false
			updates["end_calendar_text"] = ""
			updates["end_sort_key"] = nil
		}

		if err := db.Model(&event).Updates(updates).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "更新事件失败"})
			return
		}
		syncPointGeomIfPostGIS(db, "timeline_events", "geom", event.ID, latPtr, lngPtr)
		if input.AlternativeDates != nil || input.Participants != nil {
			replaceEventSubrecords(db, event.ID, input.AlternativeDates, input.Participants)
		}

		db.Preload("User").First(&event, event.ID)
		saveEventRevisionWithSummary(db, event, userID, changeSummary)
		_ = recordEntityRevision(db, "event", event.ID, event.Title, userID, "edit", changeSummary, event.SourcesJSON, event, "", "", nil, nil)
		dto := timelineEventFromModel(event)
		hydrateEventRelationsAndDetails(db, &dto)
		c.JSON(http.StatusOK, gin.H{"data": dto})
	}
}

// DeleteTimelineEvent godoc
// @Summary 删除时间线事件
// @Description 管理员或版主可以软删除时间线事件；普通用户请通过提交重复合并反馈处理。
// @Tags timeline
// @Produce json
// @Param id path string true "事件 UUID"
// @Success 200 {object} MessageResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/events/{id} [delete]
func DeleteTimelineEvent(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		var event model.TimelineEvent
		if err := db.First(&event, "id = ?", id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "Event not found"})
			return
		}
		_, role, ok := currentTimelineUser(c)
		if !ok || !canEditTimelineProtected(role) {
			c.JSON(http.StatusForbidden, gin.H{"error": "公共词条仅限管理员或版主删除，如有重复请提交合并建议"})
			return
		}
		if err := db.Delete(&event).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "删除事件失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "Event deleted"})
	}
}

type UpsertEventRelationInput struct {
	TargetEventID uuid.UUID             `json:"target_event_id" binding:"required"`
	RelationType  string                `json:"relation_type"` // causes / precedes / triggers / relates_to
	Description   string                `json:"description"`
	Sources       []TimelineSourceInput `json:"sources"`
}

// UpsertTimelineEventRelation godoc
// @Summary 建立事件因果或前驱关系
// @Description 在两个历史事件间建立有向因果/前驱连线，自动校验并防止自环与有向环。
// @Tags timeline
// @Accept json
// @Produce json
// @Param id path string true "前置事件 UUID"
// @Param input body UpsertEventRelationInput true "关联参数"
// @Success 201 {object} TimelineDataResponse
// @Failure 400 {object} ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/events/{id}/relations [post]
func UpsertTimelineEventRelation(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, ok := currentTimelineUser(c)
		if !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
			return
		}
		sourceID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的事件编号"})
			return
		}
		var input UpsertEventRelationInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if sourceID == input.TargetEventID {
			c.JSON(http.StatusBadRequest, gin.H{"error": "事件不能与自身建立因果连线"})
			return
		}
		relType := strings.TrimSpace(strings.ToLower(input.RelationType))
		if relType == "" {
			relType = "causes"
		}
		switch relType {
		case "causes", "precedes", "triggers", "relates_to":
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "不支持的关联类型"})
			return
		}
		var count int64
		db.Model(&model.TimelineEvent{}).Where("id IN ?", []uuid.UUID{sourceID, input.TargetEventID}).Count(&count)
		if count < 2 {
			c.JSON(http.StatusNotFound, gin.H{"error": "关联的目标事件不存在"})
			return
		}
		if hasEventCausalCycle(db, sourceID, input.TargetEventID) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "该连线会导致因果闭环，请检查前后时序与因果方向"})
			return
		}
		sourcesJSON, _, _ := normalizeTimelineSources(input.Sources, "用户协编关联")
		rel := model.TimelineEventRelation{
			UserID:        userID,
			SourceEventID: sourceID,
			TargetEventID: input.TargetEventID,
			RelationType:  relType,
			Description:   strings.TrimSpace(input.Description),
			SourcesJSON:   sourcesJSON,
		}
		if err := db.Create(&rel).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "保存因果关系失败"})
			return
		}
		c.JSON(http.StatusCreated, gin.H{"data": rel})
	}
}

// DeleteTimelineEventRelation godoc
// @Summary 删除事件因果或前驱连线
// @Description 移除指定的事件有向关联边。
// @Tags timeline
// @Produce json
// @Param id path string true "前置事件 UUID"
// @Param relation_id path string true "关联 UUID"
// @Success 200 {object} MessageResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/events/{id}/relations/{relation_id} [delete]
func DeleteTimelineEventRelation(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, role, ok := currentTimelineUser(c)
		if !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
			return
		}
		if !checkTimelineWriteRateLimit(c, userID) {
			return
		}
		sourceID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的事件编号"})
			return
		}
		relationID, err := uuid.Parse(c.Param("relation_id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的关联编号"})
			return
		}
		var rel model.TimelineEventRelation
		if err := db.First(&rel, "id = ? AND source_event_id = ?", relationID, sourceID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "未找到该因果关联"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询因果关联失败"})
			return
		}
		var sourceEvent model.TimelineEvent
		if err := db.Select("id, protection_level").First(&sourceEvent, "id = ?", sourceID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "未找到前置事件"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询前置事件失败"})
			return
		}
		if !enforceProtectionLock(c, sourceEvent.ProtectionLevel, role) {
			return
		}
		if rel.UserID != userID && !canEditTimelineProtected(role) {
			c.JSON(http.StatusForbidden, gin.H{"error": "仅关联创建者或版主/管理员可移除该因果关系"})
			return
		}
		if err := db.Delete(&rel).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "删除关联失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "关联已移除"})
	}
}

func hasEventCausalCycle(db *gorm.DB, newSrc, newDst uuid.UUID) bool {
	if !db.Migrator().HasTable(&model.TimelineEventRelation{}) {
		return false
	}
	var all []model.TimelineEventRelation
	if err := db.Find(&all).Error; err != nil {
		return false
	}
	adj := make(map[uuid.UUID][]uuid.UUID)
	for _, r := range all {
		adj[r.SourceEventID] = append(adj[r.SourceEventID], r.TargetEventID)
	}
	// If there is already a path from newDst -> newSrc, adding newSrc -> newDst creates a cycle.
	visited := map[uuid.UUID]bool{newDst: true}
	queue := []uuid.UUID{newDst}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		if curr == newSrc {
			return true
		}
		for _, nxt := range adj[curr] {
			if !visited[nxt] {
				visited[nxt] = true
				queue = append(queue, nxt)
			}
		}
	}
	return false
}

func saveEventSubrecords(db *gorm.DB, eventID uuid.UUID, altDates []AlternativeDateInput, participants []CreateEventParticipantInput) {
	if len(altDates) > 0 && db.Migrator().HasTable(&model.TimelineAlternativeDate{}) {
		for _, ad := range altDates {
			if ad.StartYear == 0 || strings.TrimSpace(ad.Label) == "" {
				continue
			}
			srcJSON, _, _ := normalizeTimelineSources(ad.Sources, ad.Label)
			_ = db.Create(&model.TimelineAlternativeDate{
				TargetKind:     "event",
				TargetID:       eventID,
				Label:          strings.TrimSpace(ad.Label),
				StartYear:      ad.StartYear,
				StartMonth:     ad.StartMonth,
				StartDay:       ad.StartDay,
				StartSeason:    ad.StartSeason,
				StartPrecision: ad.Precision,
				StartCirca:     ad.Circa,
				CalendarText:   strings.TrimSpace(ad.CalendarText),
				EndYear:        ad.EndYear,
				SourcesJSON:    srcJSON,
			}).Error
		}
	}
	if len(participants) > 0 && db.Migrator().HasTable(&model.TimelineEventParticipant{}) {
		for _, p := range participants {
			if p.ParticipantID == uuid.Nil {
				continue
			}
			kind := p.ParticipantKind
			if kind != "polity" {
				kind = "person"
			}
			_ = db.Create(&model.TimelineEventParticipant{
				EventID:         eventID,
				ParticipantKind: kind,
				ParticipantID:   p.ParticipantID,
				Role:            strings.TrimSpace(p.Role),
			}).Error
		}
	}
}

func replaceEventSubrecords(db *gorm.DB, eventID uuid.UUID, altDates []AlternativeDateInput, participants []CreateEventParticipantInput) {
	if altDates != nil && db.Migrator().HasTable(&model.TimelineAlternativeDate{}) {
		_ = db.Where("target_kind = ? AND target_id = ?", "event", eventID).Delete(&model.TimelineAlternativeDate{}).Error
	}
	if participants != nil && db.Migrator().HasTable(&model.TimelineEventParticipant{}) {
		_ = db.Where("event_id = ?", eventID).Delete(&model.TimelineEventParticipant{}).Error
	}
	saveEventSubrecords(db, eventID, altDates, participants)
}

func hydrateEventRelationsAndDetails(db *gorm.DB, dto *timelineEventDTO) {
	if dto == nil {
		return
	}
	if dto.PlaceID != nil && db.Migrator().HasTable(&model.TimelinePlace{}) {
		var p model.TimelinePlace
		if err := db.First(&p, "id = ?", *dto.PlaceID).Error; err == nil {
			dto.Place = &p
		}
	}
	if dto.PolityID != nil && db.Migrator().HasTable(&model.TimelinePolity{}) {
		var pol model.TimelinePolity
		if err := db.First(&pol, "id = ?", *dto.PolityID).Error; err == nil {
			dto.Polity = &pol
		}
	}
	if db.Migrator().HasTable(&model.TimelineAlternativeDate{}) {
		var alts []model.TimelineAlternativeDate
		if err := db.Where("target_kind = ? AND target_id = ?", "event", dto.ID).Find(&alts).Error; err == nil {
			dto.AlternativeDates = alts
		}
	}
	if db.Migrator().HasTable(&model.TimelineEventParticipant{}) {
		var parts []model.TimelineEventParticipant
		if err := db.Where("event_id = ?", dto.ID).Find(&parts).Error; err == nil && len(parts) > 0 {
			for _, pt := range parts {
				name := ""
				if pt.ParticipantKind == "person" {
					var per model.TimelinePerson
					if err := db.Select("name").First(&per, "id = ?", pt.ParticipantID).Error; err == nil {
						name = per.Name
					}
				} else if db.Migrator().HasTable(&model.TimelinePolity{}) {
					var pol model.TimelinePolity
					if err := db.Select("name").First(&pol, "id = ?", pt.ParticipantID).Error; err == nil {
						name = pol.Name
					}
				}
				dto.Participants = append(dto.Participants, TimelineParticipantDTO{
					ID:              pt.ID,
					ParticipantKind: pt.ParticipantKind,
					ParticipantID:   pt.ParticipantID,
					Name:            name,
					Role:            pt.Role,
				})
			}
		}
	}
	if db.Migrator().HasTable(&model.TimelineEventRelation{}) {
		var rels []model.TimelineEventRelation
		if err := db.Where("source_event_id = ? OR target_event_id = ?", dto.ID, dto.ID).Find(&rels).Error; err == nil {
			otherIDs := make([]uuid.UUID, 0, len(rels))
			for _, r := range rels {
				if r.SourceEventID == dto.ID {
					otherIDs = append(otherIDs, r.TargetEventID)
				} else {
					otherIDs = append(otherIDs, r.SourceEventID)
				}
			}
			otherMap := map[uuid.UUID]model.TimelineEvent{}
			if len(otherIDs) > 0 {
				var others []model.TimelineEvent
				if err := db.Select("id, title, start_year").Where("id IN ?", otherIDs).Find(&others).Error; err == nil {
					for _, o := range others {
						otherMap[o.ID] = o
					}
				}
			}
			for _, r := range rels {
				if r.SourceEventID == dto.ID {
					o := otherMap[r.TargetEventID]
					dto.OutgoingLinks = append(dto.OutgoingLinks, TimelineRelationViewDTO{
						ID: r.ID, SourceID: r.SourceEventID, TargetID: r.TargetEventID,
						OtherEventID: r.TargetEventID, OtherTitle: o.Title, OtherYear: o.StartYear,
						RelationType: r.RelationType, Description: r.Description,
					})
				} else {
					o := otherMap[r.SourceEventID]
					dto.IncomingLinks = append(dto.IncomingLinks, TimelineRelationViewDTO{
						ID: r.ID, SourceID: r.SourceEventID, TargetID: r.TargetEventID,
						OtherEventID: r.SourceEventID, OtherTitle: o.Title, OtherYear: o.StartYear,
						RelationType: r.RelationType, Description: r.Description,
					})
				}
			}
		}
	}
	_ = errors.New("")
}

func hydrateEventRelationsBatch(db *gorm.DB, dtos []timelineEventDTO) {
	if len(dtos) == 0 || !db.Migrator().HasTable(&model.TimelineEventRelation{}) {
		return
	}
	eventIDs := make([]uuid.UUID, 0, len(dtos))
	dtoByID := make(map[uuid.UUID]*timelineEventDTO, len(dtos))
	for i := range dtos {
		eventIDs = append(eventIDs, dtos[i].ID)
		dtoByID[dtos[i].ID] = &dtos[i]
	}
	var rels []model.TimelineEventRelation
	if err := db.Where("source_event_id IN ? OR target_event_id IN ?", eventIDs, eventIDs).Find(&rels).Error; err != nil || len(rels) == 0 {
		return
	}
	relatedIDSet := make(map[uuid.UUID]struct{}, len(rels)*2)
	for _, r := range rels {
		relatedIDSet[r.SourceEventID] = struct{}{}
		relatedIDSet[r.TargetEventID] = struct{}{}
	}
	relatedIDs := make([]uuid.UUID, 0, len(relatedIDSet))
	for id := range relatedIDSet {
		relatedIDs = append(relatedIDs, id)
	}
	otherMap := make(map[uuid.UUID]model.TimelineEvent, len(relatedIDs))
	if len(relatedIDs) > 0 {
		var others []model.TimelineEvent
		if err := db.Select("id, title, start_year").Where("id IN ?", relatedIDs).Find(&others).Error; err == nil {
			for _, o := range others {
				otherMap[o.ID] = o
			}
		}
	}
	for _, r := range rels {
		if srcDTO, ok := dtoByID[r.SourceEventID]; ok {
			o := otherMap[r.TargetEventID]
			srcDTO.OutgoingLinks = append(srcDTO.OutgoingLinks, TimelineRelationViewDTO{
				ID: r.ID, SourceID: r.SourceEventID, TargetID: r.TargetEventID,
				OtherEventID: r.TargetEventID, OtherTitle: o.Title, OtherYear: o.StartYear,
				RelationType: r.RelationType, Description: r.Description,
			})
		}
		if dstDTO, ok := dtoByID[r.TargetEventID]; ok {
			o := otherMap[r.SourceEventID]
			dstDTO.IncomingLinks = append(dstDTO.IncomingLinks, TimelineRelationViewDTO{
				ID: r.ID, SourceID: r.SourceEventID, TargetID: r.TargetEventID,
				OtherEventID: r.SourceEventID, OtherTitle: o.Title, OtherYear: o.StartYear,
				RelationType: r.RelationType, Description: r.Description,
			})
		}
	}
}
