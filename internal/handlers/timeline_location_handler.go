package handlers

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"atoman/internal/model"
	timelinecore "atoman/internal/timeline"
)

// ====== Location Handlers ======

type CreateLocationInput struct {
	Date         string                `json:"date"`
	EndDate      string                `json:"end_date"`
	StartHist    *HistoricalDateInput  `json:"start_historical"`
	EndHist      *HistoricalDateInput  `json:"end_historical"`
	PlaceName    string                `json:"place_name" binding:"required"`
	PlaceID      *uuid.UUID            `json:"place_id"`
	EventID      *uuid.UUID            `json:"event_id"`
	Latitude     *float64              `json:"latitude" binding:"required,gte=-90,lte=90"`
	Longitude    *float64              `json:"longitude" binding:"required,gte=-180,lte=180"`
	RouteGeoJSON string                `json:"route_geojson"`
	Source       string                `json:"source"`
	Sources      []TimelineSourceInput `json:"sources"`
	Note         string                `json:"note"`
}

// AddPersonLocation godoc
// @Summary 新增人物地点轨迹
// @Description 为指定人物添加一条地点轨迹记录（支持结构化历史时间、自定义路线及必填史料出处）。
// @Tags timeline
// @Accept json
// @Produce json
// @Param id path string true "人物 UUID"
// @Param input body CreateLocationInput true "地点输入"
// @Success 201 {object} PersonLocationResponse
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/persons/{id}/locations [post]
func AddPersonLocation(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, role, ok := currentTimelineUser(c)
		if !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
			return
		}
		if !checkTimelineWriteRateLimit(c, userID) {
			return
		}

		personID := c.Param("id")
		var person model.TimelinePerson
		if err := db.First(&person, "id = ?", personID).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "Person not found"})
			return
		}
		if !enforceProtectionLock(c, person.ProtectionLevel, role) {
			return
		}

		var input CreateLocationInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		hdStart, date, err := parseHistoricalOrLegacyDate(input.StartHist, input.Date, true)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid date format"})
			return
		}
		hdEnd, endDate, endErr := parseHistoricalOrLegacyDate(input.EndHist, input.EndDate, false)
		if endErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid end_date format"})
			return
		}
		sourcesJSON, legacySource, err := normalizeTimelineSources(input.Sources, input.Source)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		pid := person.ID
		if person.RedirectTo != nil {
			pid = *person.RedirectTo
		}
		location := model.PersonLocation{
			PersonID:          pid,
			Date:              date,
			StartYear:         hdStart.Year,
			StartMonth:        hdStart.Month,
			StartDay:          hdStart.Day,
			StartSeason:       hdStart.Season,
			StartPrecision:    hdStart.Precision,
			StartCirca:        hdStart.Circa,
			StartCalendarText: hdStart.CalendarText,
			StartSortKey:      timelinecore.ComputeSortKey(*hdStart),
			PlaceName:         strings.TrimSpace(input.PlaceName),
			PlaceID:           input.PlaceID,
			EventID:           input.EventID,
			Latitude:          *input.Latitude,
			Longitude:         *input.Longitude,
			RouteGeoJSON:      strings.TrimSpace(input.RouteGeoJSON),
			Source:            legacySource,
			SourcesJSON:       sourcesJSON,
			Note:              strings.TrimSpace(input.Note),
		}
		if hdEnd != nil {
			t := endDate
			y := hdEnd.Year
			k := timelinecore.ComputeSortKey(*hdEnd)
			location.EndDate = &t
			location.EndYear = &y
			location.EndSortKey = &k
		}

		if err := db.Create(&location).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create location"})
			return
		}
		syncPointGeomIfPostGIS(db, "person_locations", "geom", location.ID, &location.Latitude, &location.Longitude)
		db.First(&person, "id = ?", pid)
		_ = recordEntityRevision(db, "person", pid, person.Name, userID, "edit", "新增人物行迹点："+location.PlaceName, sourcesJSON, person, "", "", nil, nil)

		c.JSON(http.StatusCreated, gin.H{"data": personLocationFromModel(location)})
	}
}

// UpdatePersonLocation godoc
// @Summary 更新人物地点轨迹
// @Description 已登录用户可协作更新未保护人物的地点轨迹记录。
// @Tags timeline
// @Accept json
// @Produce json
// @Param id path string true "地点记录 UUID"
// @Param input body CreateLocationInput true "地点输入"
// @Success 200 {object} PersonLocationResponse
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/locations/{id} [put]
func UpdatePersonLocation(db *gorm.DB) gin.HandlerFunc {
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
		var location model.PersonLocation
		if err := db.First(&location, "id = ?", id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "Location not found"})
			return
		}

		var person model.TimelinePerson
		if err := db.First(&person, "id = ?", location.PersonID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "Person not found"})
			} else {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch person"})
			}
			return
		}
		if !enforceProtectionLock(c, person.ProtectionLevel, role) {
			return
		}

		var input CreateLocationInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		hdStart, date, err := parseHistoricalOrLegacyDate(input.StartHist, input.Date, true)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid date format"})
			return
		}
		hdEnd, endDate, endErr := parseHistoricalOrLegacyDate(input.EndHist, input.EndDate, false)
		if endErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid end_date format"})
			return
		}
		sourcesJSON, legacySource, err := normalizeTimelineSources(input.Sources, input.Source)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		updates := map[string]interface{}{
			"date":                date,
			"start_year":          hdStart.Year,
			"start_month":         hdStart.Month,
			"start_day":           hdStart.Day,
			"start_season":        hdStart.Season,
			"start_precision":     hdStart.Precision,
			"start_circa":         hdStart.Circa,
			"start_calendar_text": hdStart.CalendarText,
			"start_sort_key":      timelinecore.ComputeSortKey(*hdStart),
			"place_name":          strings.TrimSpace(input.PlaceName),
			"place_id":            input.PlaceID,
			"event_id":            input.EventID,
			"latitude":            *input.Latitude,
			"longitude":           *input.Longitude,
			"route_geojson":       strings.TrimSpace(input.RouteGeoJSON),
			"source":              legacySource,
			"sources_json":        sourcesJSON,
			"note":                strings.TrimSpace(input.Note),
		}
		if hdEnd != nil {
			t := endDate
			y := hdEnd.Year
			k := timelinecore.ComputeSortKey(*hdEnd)
			updates["end_date"] = &t
			updates["end_year"] = &y
			updates["end_sort_key"] = &k
		} else {
			updates["end_date"] = nil
			updates["end_year"] = nil
			updates["end_sort_key"] = nil
		}

		if err := db.Model(&location).Updates(updates).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update location"})
			return
		}
		syncPointGeomIfPostGIS(db, "person_locations", "geom", location.ID, input.Latitude, input.Longitude)
		db.First(&location, "id = ?", location.ID)
		c.JSON(http.StatusOK, gin.H{"data": personLocationFromModel(location)})
	}
}

// DeletePersonLocation godoc
// @Summary 删除人物地点轨迹
// @Description 移除指定人物的一条地点轨迹记录。
// @Tags timeline
// @Produce json
// @Param id path string true "地点记录 UUID"
// @Success 200 {object} MessageResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/locations/{id} [delete]
func DeletePersonLocation(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		var location model.PersonLocation
		if err := db.First(&location, "id = ?", id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "Location not found"})
			return
		}

		var person model.TimelinePerson
		if err := db.First(&person, "id = ?", location.PersonID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "Person not found"})
			} else {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch person"})
			}
			return
		}

		userID, role, ok := currentTimelineUser(c)
		if !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
			return
		}
		if person.UserID != userID && !canEditTimelineProtected(role) {
			c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized"})
			return
		}

		if err := db.Delete(&location).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete location"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "Location deleted"})
	}
}
