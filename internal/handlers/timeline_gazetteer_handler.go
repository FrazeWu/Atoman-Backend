package handlers

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"atoman/internal/model"
	"atoman/internal/platform/httpx"
)

// ====== Polities ======

// GetTimelinePolities godoc
// @Summary 获取历史政权列表
// @Description 分页返回公开历史政权词条及其别名与存续年代。
// @Tags timeline
// @Produce json
// @Param page query int false "页码"
// @Param limit query int false "每页数量"
// @Param search query string false "政权名称或别名"
// @Success 200 {object} TimelinePagedListResponse
// @Router /api/v1/timeline/polities [get]
func GetTimelinePolities(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, limit := httpx.PageParamsWith(c, "limit", 50, 200)
		offset := httpx.Offset(page, limit)
		search := strings.TrimSpace(c.Query("search"))

		q := db.Model(&model.TimelinePolity{}).Where("redirect_to IS NULL")
		if search != "" {
			pat := handlerContainsPattern(search)
			var aliasIDs []uuid.UUID
			if db.Migrator().HasTable(&model.TimelinePolityAlias{}) {
				_ = db.Model(&model.TimelinePolityAlias{}).Where("LOWER(alias) LIKE ? ESCAPE '\\'", pat).Pluck("polity_id", &aliasIDs).Error
			}
			if len(aliasIDs) > 0 {
				q = q.Where("LOWER(name) LIKE ? ESCAPE '\\' OR LOWER(description) LIKE ? ESCAPE '\\' OR id IN ?", pat, pat, aliasIDs)
			} else {
				q = q.Where("LOWER(name) LIKE ? ESCAPE '\\' OR LOWER(description) LIKE ? ESCAPE '\\'", pat, pat)
			}
		}

		var total int64
		if err := q.Count(&total).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "加载政权列表失败"})
			return
		}
		var items []model.TimelinePolity
		if err := q.Order("start_year ASC, name ASC").Limit(limit).Offset(offset).Find(&items).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "加载政权列表失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": items, "total": total, "page": page, "limit": limit})
	}
}

// GetTimelinePolity godoc
// @Summary 获取历史政权详情
// @Description 返回政权词条详情、别名列表与相关历史事件。
// @Tags timeline
// @Produce json
// @Param id path string true "政权 UUID"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/polities/{id} [get]
func GetTimelinePolity(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var pol model.TimelinePolity
		if err := db.First(&pol, "id = ?", c.Param("id")).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到该政权词条"})
			return
		}
		if pol.RedirectTo != nil {
			var target model.TimelinePolity
			if err := db.First(&target, "id = ?", *pol.RedirectTo).Error; err == nil {
				pol = target
			}
		}
		var aliases []model.TimelinePolityAlias
		_ = db.Where("polity_id = ?", pol.ID).Find(&aliases).Error
		var events []model.TimelineEvent
		_ = db.Where("polity_id = ? AND is_public = ? AND redirect_to IS NULL", pol.ID, true).Order("start_sort_key ASC").Limit(30).Find(&events).Error
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"polity": pol, "aliases": aliases, "events": timelineEventsFromModels(events)}})
	}
}

type UpsertPolityInput struct {
	Name           string                `json:"name" binding:"required"`
	PolityType     string                `json:"polity_type"`
	StartYear      int                   `json:"start_year" binding:"required"`
	EndYear        int                   `json:"end_year" binding:"required"`
	CapitalPlaceID *uuid.UUID            `json:"capital_place_id"`
	ColorHex       string                `json:"color_hex"`
	Description    string                `json:"description"`
	Aliases        []string              `json:"aliases"`
	Sources        []TimelineSourceInput `json:"sources"`
	ChangeSummary  string                `json:"change_summary"`
}

// CreateTimelinePolity godoc
// @Summary 创建历史政权词条
// @Tags timeline
// @Accept json
// @Produce json
// @Param input body UpsertPolityInput true "政权输入"
// @Success 201 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/polities [post]
func CreateTimelinePolity(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, ok := currentTimelineUser(c)
		if !ok || !checkTimelineWriteRateLimit(c, userID) {
			return
		}
		var input UpsertPolityInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if input.StartYear == 0 || input.EndYear == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "历史纪年不能为公元 0 年"})
			return
		}
		sourcesJSON, _, err := normalizeTimelineSources(input.Sources, "")
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		color := strings.TrimSpace(input.ColorHex)
		if color == "" {
			color = "#5b4b8a"
		}
		ptype := strings.TrimSpace(input.PolityType)
		if ptype == "" {
			ptype = "state"
		}
		pol := model.TimelinePolity{
			UserID:          userID,
			Name:            strings.TrimSpace(input.Name),
			PolityType:      ptype,
			StartYear:       input.StartYear,
			EndYear:         input.EndYear,
			CapitalPlaceID:  input.CapitalPlaceID,
			ColorHex:        color,
			Description:     strings.TrimSpace(input.Description),
			SourcesJSON:     sourcesJSON,
			ProtectionLevel: "open",
		}
		if err := db.Create(&pol).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "创建政权词条失败"})
			return
		}
		for _, a := range input.Aliases {
			if t := strings.TrimSpace(a); t != "" {
				_ = db.Create(&model.TimelinePolityAlias{PolityID: pol.ID, Alias: t}).Error
			}
		}
		_ = recordEntityRevision(db, "polity", pol.ID, pol.Name, userID, "create", "创建政权词条", sourcesJSON, pol, "", "", nil, nil)
		c.JSON(http.StatusCreated, gin.H{"data": pol})
	}
}

// UpdateTimelinePolity godoc
// @Summary 更新历史政权词条
// @Tags timeline
// @Accept json
// @Produce json
// @Param id path string true "政权 UUID"
// @Param input body UpsertPolityInput true "政权输入"
// @Success 200 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/polities/{id} [put]
func UpdateTimelinePolity(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, role, ok := currentTimelineUser(c)
		if !ok || !checkTimelineWriteRateLimit(c, userID) {
			return
		}
		var pol model.TimelinePolity
		if err := db.First(&pol, "id = ?", c.Param("id")).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到该政权词条"})
			return
		}
		if !enforceProtectionLock(c, pol.ProtectionLevel, role) {
			return
		}
		var input UpsertPolityInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if input.StartYear == 0 || input.EndYear == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "历史纪年不能为公元 0 年"})
			return
		}
		sourcesJSON, _, err := normalizeTimelineSources(input.Sources, "")
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		reason := strings.TrimSpace(input.ChangeSummary)
		if reason == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "编辑已有词条时请填写修改原因"})
			return
		}
		updates := map[string]any{
			"name":             strings.TrimSpace(input.Name),
			"polity_type":      strings.TrimSpace(input.PolityType),
			"start_year":       input.StartYear,
			"end_year":         input.EndYear,
			"capital_place_id": input.CapitalPlaceID,
			"color_hex":        strings.TrimSpace(input.ColorHex),
			"description":      strings.TrimSpace(input.Description),
			"sources_json":     sourcesJSON,
		}
		if err := db.Model(&pol).Updates(updates).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "更新政权词条失败"})
			return
		}
		if input.Aliases != nil {
			_ = db.Where("polity_id = ?", pol.ID).Delete(&model.TimelinePolityAlias{}).Error
			for _, a := range input.Aliases {
				if t := strings.TrimSpace(a); t != "" {
					_ = db.Create(&model.TimelinePolityAlias{PolityID: pol.ID, Alias: t}).Error
				}
			}
		}
		db.First(&pol, "id = ?", pol.ID)
		_ = recordEntityRevision(db, "polity", pol.ID, pol.Name, userID, "edit", reason, sourcesJSON, pol, "", "", nil, nil)
		c.JSON(http.StatusOK, gin.H{"data": pol})
	}
}

// ====== Ancient & Modern Places (Gazetteer) ======

// GetTimelinePlaces godoc
// @Summary 获取古今地名列表
// @Description 按古地名、今地名、行政区或历代异名联合检索。
// @Tags timeline
// @Produce json
// @Param page query int false "页码"
// @Param limit query int false "每页数量"
// @Param search query string false "地名关键字"
// @Param place_type query string false "地名类型"
// @Success 200 {object} TimelinePagedListResponse
// @Router /api/v1/timeline/places [get]
func GetTimelinePlaces(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, limit := httpx.PageParamsWith(c, "limit", 50, 200)
		offset := httpx.Offset(page, limit)
		search := strings.TrimSpace(c.Query("search"))
		ptype := strings.TrimSpace(c.Query("place_type"))

		q := db.Model(&model.TimelinePlace{}).Where("redirect_to IS NULL")
		if ptype != "" {
			q = q.Where("place_type = ?", ptype)
		}
		if search != "" {
			pat := handlerContainsPattern(search)
			var aliasPlaceIDs []uuid.UUID
			if db.Migrator().HasTable(&model.TimelinePlaceName{}) {
				_ = db.Model(&model.TimelinePlaceName{}).Where("LOWER(name) LIKE ? ESCAPE '\\'", pat).Pluck("place_id", &aliasPlaceIDs).Error
			}
			if len(aliasPlaceIDs) > 0 {
				q = q.Where("LOWER(canonical_name) LIKE ? ESCAPE '\\' OR LOWER(modern_name) LIKE ? ESCAPE '\\' OR LOWER(modern_admin_path) LIKE ? ESCAPE '\\' OR id IN ?", pat, pat, pat, aliasPlaceIDs)
			} else {
				q = q.Where("LOWER(canonical_name) LIKE ? ESCAPE '\\' OR LOWER(modern_name) LIKE ? ESCAPE '\\' OR LOWER(modern_admin_path) LIKE ? ESCAPE '\\'", pat, pat, pat)
			}
		}

		var total int64
		if err := q.Count(&total).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "加载地名列表失败"})
			return
		}
		var places []model.TimelinePlace
		if err := q.Order("canonical_name ASC").Limit(limit).Offset(offset).Find(&places).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "加载地名列表失败"})
			return
		}
		if len(places) > 0 && db.Migrator().HasTable(&model.TimelinePlaceName{}) {
			ids := make([]uuid.UUID, 0, len(places))
			for _, p := range places {
				ids = append(ids, p.ID)
			}
			var names []model.TimelinePlaceName
			if err := db.Where("place_id IN ?", ids).Order("valid_from_year ASC").Find(&names).Error; err == nil {
				byPlace := map[uuid.UUID][]model.TimelinePlaceName{}
				for _, n := range names {
					byPlace[n.PlaceID] = append(byPlace[n.PlaceID], n)
				}
				for i := range places {
					places[i].Names = byPlace[places[i].ID]
				}
			}
		}
		c.JSON(http.StatusOK, gin.H{"data": places, "total": total, "page": page, "limit": limit})
	}
}

// GetTimelinePlace godoc
// @Summary 获取古今地名详情
// @Tags timeline
// @Produce json
// @Param id path string true "地名 UUID"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/places/{id} [get]
func GetTimelinePlace(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var place model.TimelinePlace
		if err := db.First(&place, "id = ?", c.Param("id")).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到该地名词条"})
			return
		}
		if place.RedirectTo != nil {
			var target model.TimelinePlace
			if err := db.First(&target, "id = ?", *place.RedirectTo).Error; err == nil {
				place = target
			}
		}
		_ = db.Where("place_id = ?", place.ID).Order("valid_from_year ASC").Find(&place.Names).Error
		var events []model.TimelineEvent
		_ = db.Where("place_id = ? AND is_public = ? AND redirect_to IS NULL", place.ID, true).Order("start_sort_key ASC").Limit(30).Find(&events).Error
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"place": place, "events": timelineEventsFromModels(events)}})
	}
}

type PlaceNamePeriodInput struct {
	Name          string     `json:"name" binding:"required"`
	EraLabel      string     `json:"era_label"`
	PolityID      *uuid.UUID `json:"polity_id"`
	ValidFromYear *int       `json:"valid_from_year"`
	ValidToYear   *int       `json:"valid_to_year"`
	IsModern      bool       `json:"is_modern"`
}

type UpsertPlaceInput struct {
	CanonicalName   string                 `json:"canonical_name" binding:"required"`
	ModernName      string                 `json:"modern_name" binding:"required"`
	ModernAdminPath string                 `json:"modern_admin_path"`
	PlaceType       string                 `json:"place_type"`
	Latitude        *float64               `json:"latitude" binding:"required,gte=-90,lte=90"`
	Longitude       *float64               `json:"longitude" binding:"required,gte=-180,lte=180"`
	Description     string                 `json:"description"`
	Names           []PlaceNamePeriodInput `json:"names"`
	Sources         []TimelineSourceInput  `json:"sources"`
	ChangeSummary   string                 `json:"change_summary"`
}

// CreateTimelinePlace godoc
// @Summary 创建古今地名词条
// @Tags timeline
// @Accept json
// @Produce json
// @Param input body UpsertPlaceInput true "地名输入"
// @Success 201 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/places [post]
func CreateTimelinePlace(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, ok := currentTimelineUser(c)
		if !ok || !checkTimelineWriteRateLimit(c, userID) {
			return
		}
		var input UpsertPlaceInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		sourcesJSON, _, err := normalizeTimelineSources(input.Sources, "")
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		ptype := strings.TrimSpace(input.PlaceType)
		if ptype == "" {
			ptype = "settlement"
		}
		place := model.TimelinePlace{
			UserID:          userID,
			CanonicalName:   strings.TrimSpace(input.CanonicalName),
			ModernName:      strings.TrimSpace(input.ModernName),
			ModernAdminPath: strings.TrimSpace(input.ModernAdminPath),
			PlaceType:       ptype,
			Latitude:        *input.Latitude,
			Longitude:       *input.Longitude,
			Description:     strings.TrimSpace(input.Description),
			SourcesJSON:     sourcesJSON,
			ProtectionLevel: "open",
		}
		if err := db.Create(&place).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "创建地名失败"})
			return
		}
		syncPointGeomIfPostGIS(db, "timeline_places", "geom", place.ID, &place.Latitude, &place.Longitude)
		for _, n := range input.Names {
			_ = db.Create(&model.TimelinePlaceName{
				PlaceID:       place.ID,
				Name:          strings.TrimSpace(n.Name),
				EraLabel:      strings.TrimSpace(n.EraLabel),
				PolityID:      n.PolityID,
				ValidFromYear: n.ValidFromYear,
				ValidToYear:   n.ValidToYear,
				IsModern:      n.IsModern,
				SourcesJSON:   sourcesJSON,
			}).Error
		}
		_ = recordEntityRevision(db, "place", place.ID, place.CanonicalName, userID, "create", "收录古今地名", sourcesJSON, place, "", "", nil, nil)
		c.JSON(http.StatusCreated, gin.H{"data": place})
	}
}

// UpdateTimelinePlace godoc
// @Summary 更新古今地名词条与坐标
// @Tags timeline
// @Accept json
// @Produce json
// @Param id path string true "地名 UUID"
// @Param input body UpsertPlaceInput true "地名输入"
// @Success 200 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/places/{id} [put]
func UpdateTimelinePlace(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, role, ok := currentTimelineUser(c)
		if !ok || !checkTimelineWriteRateLimit(c, userID) {
			return
		}
		var place model.TimelinePlace
		if err := db.First(&place, "id = ?", c.Param("id")).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到该地名"})
			return
		}
		if !enforceProtectionLock(c, place.ProtectionLevel, role) {
			return
		}
		var input UpsertPlaceInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		sourcesJSON, _, err := normalizeTimelineSources(input.Sources, "")
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		reason := strings.TrimSpace(input.ChangeSummary)
		if reason == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "编辑地名或坐标时请填写修改原因"})
			return
		}
		updates := map[string]any{
			"canonical_name":    strings.TrimSpace(input.CanonicalName),
			"modern_name":       strings.TrimSpace(input.ModernName),
			"modern_admin_path": strings.TrimSpace(input.ModernAdminPath),
			"place_type":        strings.TrimSpace(input.PlaceType),
			"latitude":          *input.Latitude,
			"longitude":         *input.Longitude,
			"description":       strings.TrimSpace(input.Description),
			"sources_json":      sourcesJSON,
		}
		if err := db.Model(&place).Updates(updates).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "更新地名失败"})
			return
		}
		syncPointGeomIfPostGIS(db, "timeline_places", "geom", place.ID, input.Latitude, input.Longitude)
		if input.Names != nil {
			_ = db.Where("place_id = ?", place.ID).Delete(&model.TimelinePlaceName{}).Error
			for _, n := range input.Names {
				_ = db.Create(&model.TimelinePlaceName{
					PlaceID:       place.ID,
					Name:          strings.TrimSpace(n.Name),
					EraLabel:      strings.TrimSpace(n.EraLabel),
					PolityID:      n.PolityID,
					ValidFromYear: n.ValidFromYear,
					ValidToYear:   n.ValidToYear,
					IsModern:      n.IsModern,
					SourcesJSON:   sourcesJSON,
				}).Error
			}
		}
		db.First(&place, "id = ?", place.ID)
		_ = db.Where("place_id = ?", place.ID).Find(&place.Names).Error
		_ = recordEntityRevision(db, "place", place.ID, place.CanonicalName, userID, "edit", reason, sourcesJSON, place, "", "", nil, nil)
		c.JSON(http.StatusOK, gin.H{"data": place})
	}
}
