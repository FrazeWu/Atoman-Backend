package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"atoman/internal/model"
	timelinecore "atoman/internal/timeline"
)

func addHistoricalYears(year, delta int) int {
	if year == 0 {
		year = 1
	}
	astro := timelinecore.YearToAstro(year) + int64(delta)
	if astro <= 0 {
		return int(astro - 1)
	}
	return int(astro)
}

func resolveYearWindowRange(year, window int) (int, int) {
	if year == 0 {
		year = -632
	}
	if window < 0 {
		window = 0
	}
	if window > 500 {
		window = 500
	}
	return addHistoricalYears(year, -window), addHistoricalYears(year, window)
}

// GetTimelineGeoLayers godoc
// @Summary 获取历史地理图层元数据
// @Tags timeline
// @Produce json
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/map/layers [get]
func GetTimelineGeoLayers(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !db.Migrator().HasTable(&model.TimelineGeoLayer{}) {
			c.JSON(http.StatusOK, gin.H{"data": []model.TimelineGeoLayer{}})
			return
		}
		var layers []model.TimelineGeoLayer
		if err := db.Order("sort_order ASC").Find(&layers).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "加载地理图层失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": layers})
	}
}

type MapSnapshotPlaceDTO struct {
	ID              uuid.UUID `json:"id"`
	CanonicalName   string    `json:"canonical_name"`
	ActiveName      string    `json:"active_name"`
	ModernName      string    `json:"modern_name"`
	ModernAdminPath string    `json:"modern_admin_path"`
	PlaceType       string    `json:"place_type"`
	Latitude        float64   `json:"latitude"`
	Longitude       float64   `json:"longitude"`
}

type MapSnapshotTrajectoryDTO struct {
	PersonID uuid.UUID                `json:"person_id"`
	Name     string                   `json:"name"`
	PolityID *uuid.UUID               `json:"polity_id,omitempty"`
	ColorHex string                   `json:"color_hex"`
	Stops    []FusedTrajectoryStopDTO `json:"stops"`
}

type MapSnapshotGeoFeatureDTO struct {
	ID            uuid.UUID       `json:"id"`
	LayerID       uuid.UUID       `json:"layer_id"`
	LayerKind     string          `json:"layer_kind"`
	PolityID      *uuid.UUID      `json:"polity_id,omitempty"`
	Name          string          `json:"name"`
	ModernName    string          `json:"modern_name,omitempty"`
	ValidFromYear int             `json:"valid_from_year"`
	ValidToYear   int             `json:"valid_to_year"`
	ColorHex      string          `json:"color_hex"`
	GeometryType  string          `json:"geometry_type"`
	Geometry      json.RawMessage `json:"geometry"`
	ChangeNote    string          `json:"change_note,omitempty"`
	Protection    string          `json:"protection_level"`
	Sources       json.RawMessage `json:"sources"`
}

// GetTimelineMapSnapshot godoc
// @Summary 获取指定年份及时间窗的历史地图全量快照
// @Description 按单年精确查询有效政权疆域、先秦古水系、古今地名当期名称、时间窗内定位事件、叠加人物融合轨迹与当年变迁摘要。
// @Tags timeline
// @Produce json
// @Param year query int false "中心年份（默认 -632）"
// @Param window query int false "时间窗口（默认 5 年，0 为仅当年）"
// @Param categories query string false "逗号分隔事件分类"
// @Param person_ids query string false "逗号分隔人物 UUID"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/map/snapshot [get]
func GetTimelineMapSnapshot(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		year := -632
		if yRaw := strings.TrimSpace(c.Query("year")); yRaw != "" {
			if parsed, err := strconv.Atoi(yRaw); err == nil && parsed != 0 {
				year = parsed
			}
		}
		window := 5
		if wRaw := strings.TrimSpace(c.Query("window")); wRaw != "" {
			if parsed, err := strconv.Atoi(wRaw); err == nil && parsed >= 0 {
				window = parsed
			}
		}
		minY, maxY := resolveYearWindowRange(year, window)

		var layers []model.TimelineGeoLayer
		layerKindByID := map[uuid.UUID]string{}
		if db.Migrator().HasTable(&model.TimelineGeoLayer{}) {
			_ = db.Order("sort_order ASC").Find(&layers).Error
			for _, l := range layers {
				layerKindByID[l.ID] = l.LayerKind
			}
		}

		territories := make([]MapSnapshotGeoFeatureDTO, 0)
		waterways := make([]MapSnapshotGeoFeatureDTO, 0)
		yearChanges := make([]string, 0)

		if db.Migrator().HasTable(&model.TimelineGeoFeature{}) {
			var feats []model.TimelineGeoFeature
			_ = db.Where("valid_from_year <= ? AND valid_to_year >= ?", year, year).Order("name ASC").Find(&feats).Error
			for _, f := range feats {
				kind := layerKindByID[f.LayerID]
				dto := MapSnapshotGeoFeatureDTO{
					ID:            f.ID,
					LayerID:       f.LayerID,
					LayerKind:     kind,
					PolityID:      f.PolityID,
					Name:          f.Name,
					ModernName:    f.ModernName,
					ValidFromYear: f.ValidFromYear,
					ValidToYear:   f.ValidToYear,
					ColorHex:      f.ColorHex,
					GeometryType:  f.GeometryType,
					Geometry:      safeRawJSON([]byte(f.GeoJSONText), "{}"),
					ChangeNote:    f.ChangeNote,
					Protection:    f.ProtectionLevel,
					Sources:       safeRawJSON(f.SourcesJSON, "[]"),
				}
				if kind == "waterway" {
					waterways = append(waterways, dto)
				} else {
					territories = append(territories, dto)
					if f.ValidFromYear == year && strings.TrimSpace(f.ChangeNote) != "" {
						yearChanges = append(yearChanges, f.Name+"："+f.ChangeNote)
					} else if f.ValidToYear == year {
						yearChanges = append(yearChanges, f.Name+"于该年发生疆域调整或兼并")
					}
				}
			}
		}

		places := make([]MapSnapshotPlaceDTO, 0)
		if db.Migrator().HasTable(&model.TimelinePlace{}) {
			var placeRows []model.TimelinePlace
			_ = db.Where("redirect_to IS NULL").Order("canonical_name ASC").Find(&placeRows).Error
			namesByPlace := map[uuid.UUID][]model.TimelinePlaceName{}
			if db.Migrator().HasTable(&model.TimelinePlaceName{}) {
				var pns []model.TimelinePlaceName
				_ = db.Find(&pns).Error
				for _, pn := range pns {
					namesByPlace[pn.PlaceID] = append(namesByPlace[pn.PlaceID], pn)
				}
			}
			for _, p := range placeRows {
				active := p.CanonicalName
				for _, pn := range namesByPlace[p.ID] {
					if pn.ValidFromYear != nil && year < *pn.ValidFromYear {
						continue
					}
					if pn.ValidToYear != nil && year > *pn.ValidToYear {
						continue
					}
					if !pn.IsModern && strings.TrimSpace(pn.Name) != "" {
						active = pn.Name
						break
					}
				}
				places = append(places, MapSnapshotPlaceDTO{
					ID:              p.ID,
					CanonicalName:   p.CanonicalName,
					ActiveName:      active,
					ModernName:      p.ModernName,
					ModernAdminPath: p.ModernAdminPath,
					PlaceType:       p.PlaceType,
					Latitude:        p.Latitude,
					Longitude:       p.Longitude,
				})
			}
		}

		// Events inside [minY, maxY] with coordinates
		evQuery := db.Model(&model.TimelineEvent{}).Where("is_public = ? AND redirect_to IS NULL AND latitude IS NOT NULL AND longitude IS NOT NULL", true)
		minK, maxK := timelinecore.YearRangeToSortKeys(&minY, &maxY)
		if minK != nil && maxK != nil {
			evQuery = evQuery.Where("start_sort_key BETWEEN ? AND ?", *minK, *maxK)
		}
		if catCSV := strings.TrimSpace(c.Query("categories")); catCSV != "" {
			rawCats := strings.Split(catCSV, ",")
			cats := make([]string, 0, len(rawCats))
			for _, rc := range rawCats {
				if norm, ok := timelinecore.NormalizeCategory(rc); ok {
					cats = append(cats, norm)
				}
			}
			if len(cats) > 0 {
				evQuery = evQuery.Where("category IN ?", cats)
			}
		}
		var evs []model.TimelineEvent
		_ = evQuery.Order("start_sort_key ASC").Limit(200).Find(&evs).Error
		for _, ev := range evs {
			if ev.StartYear == year {
				yearChanges = append(yearChanges, timelinecore.FormatYearCN(year)+" · "+ev.Title)
			}
		}

		// Optional overlaid person trajectories
		trajColors := []string{"#7a3e65", "#2f7671", "#2563eb", "#b45309", "#be123c"}
		trajectories := make([]MapSnapshotTrajectoryDTO, 0)
		if pCSV := strings.TrimSpace(c.Query("person_ids")); pCSV != "" {
			parts := strings.Split(pCSV, ",")
			for idx, rawID := range parts {
				if pid, err := uuid.Parse(strings.TrimSpace(rawID)); err == nil {
					var per model.TimelinePerson
					if err := db.First(&per, "id = ? AND is_public = ?", pid, true).Error; err == nil {
						if per.RedirectTo != nil {
							var tgt model.TimelinePerson
							if err := db.First(&tgt, "id = ?", *per.RedirectTo).Error; err == nil {
								per = tgt
							}
						}
						_ = db.Where("person_id = ?", per.ID).Order("start_sort_key ASC, date ASC").Find(&per.Locations).Error
						_, fused := buildPersonFusedTrajectory(db, per)
						trajectories = append(trajectories, MapSnapshotTrajectoryDTO{
							PersonID: per.ID,
							Name:     per.Name,
							PolityID: per.PolityID,
							ColorHex: trajColors[idx%len(trajColors)],
							Stops:    fused,
						})
					}
				}
			}
		}

		regnalInfo := timelinecore.LookupYearRegnalInfo(year)

		c.JSON(http.StatusOK, gin.H{
			"data": gin.H{
				"year":         year,
				"year_label":   timelinecore.FormatYearCN(year),
				"ganzhi":         regnalInfo.GanZhi,
				"regnal_notes":   regnalMatchLabels(regnalInfo.Matches),
				"regnal_details": regnalInfo.Matches,
				"window":         window,
				"range_start":  minY,
				"range_end":    maxY,
				"layers":       layers,
				"territories":  territories,
				"waterways":    waterways,
				"places":       places,
				"events":       timelineEventsFromModels(evs),
				"trajectories": trajectories,
				"year_changes": yearChanges,
			},
		})
	}
}

type PlaceTracePolityHit struct {
	FeatureID     uuid.UUID  `json:"feature_id"`
	PolityID      *uuid.UUID `json:"polity_id,omitempty"`
	Name          string     `json:"name"`
	ColorHex      string     `json:"color_hex"`
	ValidFromYear int        `json:"valid_from_year"`
	ValidToYear   int        `json:"valid_to_year"`
	ChangeNote    string     `json:"change_note,omitempty"`
}

// TraceTimelinePlace godoc
// @Summary 点地溯源：查询任意经纬度的历代政权沿革、古今地名、同期事件与经过人物
// @Tags timeline
// @Produce json
// @Param lat query number true "纬度"
// @Param lng query number true "经度"
// @Param year query int false "关注年份"
// @Param radius_km query number false "检索半径（公里，默认 90）"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/places/trace [get]
func TraceTimelinePlace(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		lat, latErr := strconv.ParseFloat(c.Query("lat"), 64)
		lng, lngErr := strconv.ParseFloat(c.Query("lng"), 64)
		if latErr != nil || lngErr != nil || lat < -90 || lat > 90 || lng < -180 || lng > 180 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请提供合法的经纬度坐标"})
			return
		}
		radiusKm := 90.0
		if rStr := strings.TrimSpace(c.Query("radius_km")); rStr != "" {
			if r, err := strconv.ParseFloat(rStr, 64); err == nil && r > 0 && r <= 1000 {
				radiusKm = r
			}
		}

		// 1. Historical polities containing this coordinate across time
		history := make([]PlaceTracePolityHit, 0)
		if db.Migrator().HasTable(&model.TimelineGeoFeature{}) {
			pgSchema := postgisSchemaName(db)
			var hits []model.TimelineGeoFeature
			usedPostGIS := false
			if pgSchema != "" && hasTimelineColumn(db, "timeline_geo_features", "feature_geom") {
				err := db.Model(&model.TimelineGeoFeature{}).
					Joins("JOIN timeline_geo_layers ON timeline_geo_layers.id = timeline_geo_features.layer_id").
					Where("timeline_geo_layers.layer_kind = ?", "polity_territory").
					Where(pgSchema+".ST_Contains(timeline_geo_features.feature_geom, "+pgSchema+".ST_SetSRID("+pgSchema+".ST_MakePoint(?, ?), 4326))", lng, lat).
					Order("timeline_geo_features.valid_from_year ASC").
					Find(&hits).Error
				if err == nil {
					usedPostGIS = true
				}
			}
			if !usedPostGIS {
				var allTerritories []model.TimelineGeoFeature
				if db.Migrator().HasTable(&model.TimelineGeoLayer{}) {
					_ = db.Model(&model.TimelineGeoFeature{}).
						Joins("JOIN timeline_geo_layers ON timeline_geo_layers.id = timeline_geo_features.layer_id").
						Where("timeline_geo_layers.layer_kind = ?", "polity_territory").
						Order("timeline_geo_features.valid_from_year ASC").
						Find(&allTerritories).Error
				} else {
					_ = db.Order("valid_from_year ASC").Find(&allTerritories).Error
				}
				for _, f := range allTerritories {
					if timelinecore.PointInGeoJSON(lat, lng, f.GeoJSONText) {
						hits = append(hits, f)
					}
				}
			}
			for _, f := range hits {
				history = append(history, PlaceTracePolityHit{
					FeatureID:     f.ID,
					PolityID:      f.PolityID,
					Name:          f.Name,
					ColorHex:      f.ColorHex,
					ValidFromYear: f.ValidFromYear,
					ValidToYear:   f.ValidToYear,
					ChangeNote:    f.ChangeNote,
				})
			}
		}

		// 2. Nearby Ancient & Modern Places
		type nearbyPlace struct {
			Place      model.TimelinePlace `json:"place"`
			DistanceKm float64             `json:"distance_km"`
		}
		nearbyPlaces := make([]nearbyPlace, 0)
		if db.Migrator().HasTable(&model.TimelinePlace{}) {
			var places []model.TimelinePlace
			_ = db.Where("redirect_to IS NULL").Find(&places).Error
			for i := range places {
				dist := timelinecore.HaversineKm(lat, lng, places[i].Latitude, places[i].Longitude)
				if dist <= radiusKm {
					if db.Migrator().HasTable(&model.TimelinePlaceName{}) {
						_ = db.Where("place_id = ?", places[i].ID).Order("valid_from_year ASC").Find(&places[i].Names).Error
					}
					nearbyPlaces = append(nearbyPlaces, nearbyPlace{Place: places[i], DistanceKm: float64(int(dist*10)) / 10})
				}
			}
			sort.Slice(nearbyPlaces, func(i, j int) bool { return nearbyPlaces[i].DistanceKm < nearbyPlaces[j].DistanceKm })
			if len(nearbyPlaces) > 6 {
				nearbyPlaces = nearbyPlaces[:6]
			}
		}

		// 3. Nearby Historical Events
		var nearbyEvents []model.TimelineEvent
		var allEvents []model.TimelineEvent
		_ = db.Where("is_public = ? AND redirect_to IS NULL AND latitude IS NOT NULL AND longitude IS NOT NULL", true).Order("start_sort_key ASC").Find(&allEvents).Error
		for _, ev := range allEvents {
			if timelinecore.HaversineKm(lat, lng, *ev.Latitude, *ev.Longitude) <= radiusKm {
				nearbyEvents = append(nearbyEvents, ev)
			}
		}
		if len(nearbyEvents) > 15 {
			nearbyEvents = nearbyEvents[:15]
		}

		// 4. Nearby Passing Persons
		type nearbyPerson struct {
			PersonID  uuid.UUID `json:"person_id"`
			Name      string    `json:"name"`
			PlaceName string    `json:"place_name"`
			Year      int       `json:"year"`
		}
		passingPersons := make([]nearbyPerson, 0)
		if db.Migrator().HasTable(&model.PersonLocation{}) {
			var locs []model.PersonLocation
			_ = db.Preload("Person").Order("start_sort_key ASC").Find(&locs).Error
			seenPerson := map[uuid.UUID]bool{}
			for _, l := range locs {
				if timelinecore.HaversineKm(lat, lng, l.Latitude, l.Longitude) <= radiusKm {
					if l.Person != nil && !seenPerson[l.PersonID] {
						seenPerson[l.PersonID] = true
						passingPersons = append(passingPersons, nearbyPerson{
							PersonID:  l.PersonID,
							Name:      l.Person.Name,
							PlaceName: l.PlaceName,
							Year:      l.StartYear,
						})
					}
				}
			}
		}

		c.JSON(http.StatusOK, gin.H{
			"data": gin.H{
				"latitude":        lat,
				"longitude":       lng,
				"polity_history":  history,
				"nearby_places":   nearbyPlaces,
				"nearby_events":   timelineEventsFromModels(nearbyEvents),
				"passing_persons": passingPersons,
			},
		})
	}
}

type UpdateGeoFeatureInput struct {
	GeoJSONText   string                `json:"geojson" binding:"required"`
	EffectiveMode string                `json:"effective_mode"` // current / split_from_year / custom
	SplitYear     *int                  `json:"split_year"`
	ValidFromYear *int                  `json:"valid_from_year"`
	ValidToYear   *int                  `json:"valid_to_year"`
	ChangeNote    string                `json:"change_note"`
	ChangeSummary string                `json:"change_summary" binding:"required"`
	Sources       []TimelineSourceInput `json:"sources" binding:"required"`
}

// UpdateTimelineGeoFeature godoc
// @Summary 在线修订政权疆域多边形边界
// @Description 支持边界合法性校验、按年份区间切分版本与保存修订前后图形对比快照。
// @Tags timeline
// @Accept json
// @Produce json
// @Param id path string true "地理要素 UUID"
// @Param input body UpdateGeoFeatureInput true "边界修订输入"
// @Success 200 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/map/features/{id} [put]
func UpdateTimelineGeoFeature(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, role, ok := currentTimelineUser(c)
		if !ok || !checkTimelineWriteRateLimit(c, userID) {
			return
		}
		var feat model.TimelineGeoFeature
		if err := db.First(&feat, "id = ?", c.Param("id")).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到该地图边界要素"})
			return
		}
		if !enforceProtectionLock(c, feat.ProtectionLevel, role) {
			return
		}

		var input UpdateGeoFeatureInput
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
			c.JSON(http.StatusBadRequest, gin.H{"error": "请填写边界修改原因"})
			return
		}

		geomType, canonicalJSON, err := timelinecore.ValidateGeoJSONPolygonOrMulti(input.GeoJSONText)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "边界轮廓不合法：" + err.Error()})
			return
		}
		if pgSchema := postgisSchemaName(db); pgSchema != "" {
			var valid bool
			if err := db.Raw(`SELECT `+pgSchema+`.ST_IsValid(`+pgSchema+`.ST_GeomFromGeoJSON(?))`, canonicalJSON).Scan(&valid).Error; err == nil && !valid {
				c.JSON(http.StatusBadRequest, gin.H{"error": "边界图形存在自相交或拓扑异常，请调整节点后重试"})
				return
			}
		}

		beforeGeo := feat.GeoJSONText
		mode := strings.TrimSpace(strings.ToLower(input.EffectiveMode))
		if mode == "" {
			mode = "current"
		}

		if mode == "split_from_year" && input.SplitYear != nil && *input.SplitYear > feat.ValidFromYear && *input.SplitYear <= feat.ValidToYear {
			splitY := *input.SplitYear
			prevEnd := addHistoricalYears(splitY, -1)
			var resulting model.TimelineGeoFeature
			err := db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Model(&feat).Update("valid_to_year", prevEnd).Error; err != nil {
					return err
				}
				resulting = model.TimelineGeoFeature{
					UserID:          userID,
					LayerID:         feat.LayerID,
					Name:            feat.Name,
					ModernName:      feat.ModernName,
					PolityID:        feat.PolityID,
					PlaceID:         feat.PlaceID,
					ValidFromYear:   splitY,
					ValidToYear:     feat.ValidToYear,
					ColorHex:        feat.ColorHex,
					GeometryType:    geomType,
					GeoJSONText:     canonicalJSON,
					PropertiesJSON:  feat.PropertiesJSON,
					ChangeNote:      strings.TrimSpace(input.ChangeNote),
					SourcesJSON:     sourcesJSON,
					ProtectionLevel: "open",
				}
				if resulting.ChangeNote == "" {
					resulting.ChangeNote = reason
				}
				if err := tx.Create(&resulting).Error; err != nil {
					return err
				}
				syncGeoJSONGeomIfPostGIS(tx, "timeline_geo_features", "feature_geom", resulting.ID, canonicalJSON)
				_ = recordEntityRevision(tx, "geo_feature", resulting.ID, resulting.Name, userID, "edit", reason, sourcesJSON, resulting, beforeGeo, canonicalJSON, nil, nil)
				return nil
			})
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "切分并保存边界失败"})
				return
			}
			c.JSON(http.StatusOK, gin.H{"data": resulting})
			return
		}

		updates := map[string]any{
			"geometry_type": geomType,
			"geo_json_text": canonicalJSON,
			"sources_json":  sourcesJSON,
		}
		if strings.TrimSpace(input.ChangeNote) != "" {
			updates["change_note"] = strings.TrimSpace(input.ChangeNote)
		}
		if mode == "custom" && input.ValidFromYear != nil && input.ValidToYear != nil && *input.ValidFromYear != 0 && *input.ValidToYear >= *input.ValidFromYear {
			updates["valid_from_year"] = *input.ValidFromYear
			updates["valid_to_year"] = *input.ValidToYear
		}
		if err := db.Model(&feat).Updates(updates).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "保存疆域边界失败"})
			return
		}
		syncGeoJSONGeomIfPostGIS(db, "timeline_geo_features", "feature_geom", feat.ID, canonicalJSON)
		db.First(&feat, "id = ?", feat.ID)
		_ = recordEntityRevision(db, "geo_feature", feat.ID, feat.Name, userID, "edit", reason, sourcesJSON, feat, beforeGeo, canonicalJSON, nil, nil)
		c.JSON(http.StatusOK, gin.H{"data": feat})
	}
}

type AdminImportGeoJSONInput struct {
	LayerID       uuid.UUID       `json:"layer_id" binding:"required"`
	ValidFromYear int             `json:"valid_from_year" binding:"required"`
	ValidToYear   int             `json:"valid_to_year" binding:"required"`
	FeatureCol    json.RawMessage `json:"feature_collection" binding:"required"`
}

// AdminImportTimelineGeoLayer godoc
// @Summary 管理员导入 QGIS GeoJSON 图层要素
// @Tags timeline
// @Accept json
// @Produce json
// @Param input body AdminImportGeoJSONInput true "GeoJSON 导入输入"
// @Success 201 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/admin/geo-layers/import [post]
func AdminImportTimelineGeoLayer(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, role, ok := currentTimelineUser(c)
		if !ok || !canEditTimelineProtected(role) {
			c.JSON(http.StatusForbidden, gin.H{"error": "仅限管理员导入底图图层"})
			return
		}
		var input AdminImportGeoJSONInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		var fc struct {
			Features []struct {
				Properties map[string]any  `json:"properties"`
				Geometry   json.RawMessage `json:"geometry"`
			} `json:"features"`
		}
		if err := json.Unmarshal(input.FeatureCol, &fc); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "GeoJSON FeatureCollection 解析失败"})
			return
		}
		imported := 0
		for _, item := range fc.Features {
			typ, canonical, err := timelinecore.ValidateGeoJSONPolygonOrMulti(string(item.Geometry))
			if err != nil {
				continue
			}
			name, _ := item.Properties["name"].(string)
			if strings.TrimSpace(name) == "" {
				name = "未命名政权区划"
			}
			color, _ := item.Properties["color"].(string)
			if strings.TrimSpace(color) == "" {
				color = "#5b4b8a"
			}
			note, _ := item.Properties["note"].(string)
			srcJSON, _ := json.Marshal([]TimelineSourceInput{{Title: "历史地理矢量底图导入", SourceType: "atlas"}})
			feat := model.TimelineGeoFeature{
				UserID:          userID,
				LayerID:         input.LayerID,
				Name:            strings.TrimSpace(name),
				ValidFromYear:   input.ValidFromYear,
				ValidToYear:     input.ValidToYear,
				ColorHex:        color,
				GeometryType:    typ,
				GeoJSONText:     canonical,
				ChangeNote:      strings.TrimSpace(note),
				SourcesJSON:     srcJSON,
				ProtectionLevel: "open",
			}
			if err := db.Create(&feat).Error; err == nil {
				syncGeoJSONGeomIfPostGIS(db, "timeline_geo_features", "feature_geom", feat.ID, canonical)
				imported++
			}
		}
		c.JSON(http.StatusCreated, gin.H{"data": gin.H{"imported_count": imported}})
	}
}

// Read-only bounded in-memory tile cache proxy (strictly allowlisted tiles).
const (
	tileCacheMaxEntries = 4096
	tileCacheTTL        = 24 * time.Hour
	tileCacheControl    = "public, max-age=604800, s-maxage=2592000, stale-while-revalidate=86400"
)

type tileCacheEntry struct {
	contentType string
	data        []byte
	expiresAt   time.Time
}

type tileInflightCall struct {
	done  chan struct{}
	entry tileCacheEntry
	ok    bool
}

var tileProxyCache = struct {
	mu       sync.Mutex
	entries  map[string]tileCacheEntry
	inflight map[string]*tileInflightCall
}{
	entries:  make(map[string]tileCacheEntry),
	inflight: make(map[string]*tileInflightCall),
}

var (
	tileProxyHTTPClient = &http.Client{
		Timeout: 8 * time.Second,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			MaxIdleConns:          128,
			MaxIdleConnsPerHost:   64,
			MaxConnsPerHost:       64,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 6 * time.Second,
			ForceAttemptHTTP2:     true,
		},
	}
	tileWarmupOnce sync.Once
)

func buildTileUpstreamURL(style string, z, x, y int) (string, int) {
	switch style {
	case "satellite":
		return "https://services.arcgisonline.com/ArcGIS/rest/services/World_Imagery/MapServer/tile/" + strconv.Itoa(z) + "/" + strconv.Itoa(y) + "/" + strconv.Itoa(x), http.StatusOK
	case "satellite-labels":
		return "https://services.arcgisonline.com/ArcGIS/rest/services/Reference/World_Boundaries_and_Places/MapServer/tile/" + strconv.Itoa(z) + "/" + strconv.Itoa(y) + "/" + strconv.Itoa(x), http.StatusOK
	case "relief":
		return "https://services.arcgisonline.com/ArcGIS/rest/services/World_Topo_Map/MapServer/tile/" + strconv.Itoa(z) + "/" + strconv.Itoa(y) + "/" + strconv.Itoa(x), http.StatusOK
	case "physical":
		return "https://services.arcgisonline.com/ArcGIS/rest/services/World_Physical_Map/MapServer/tile/" + strconv.Itoa(z) + "/" + strconv.Itoa(y) + "/" + strconv.Itoa(x), http.StatusOK
	case "modern":
		return "https://basemaps.cartocdn.com/rastertiles/voyager/" + strconv.Itoa(z) + "/" + strconv.Itoa(x) + "/" + strconv.Itoa(y) + ".png", http.StatusOK
	case "terrain-dem":
		if z > 15 {
			return "", http.StatusNoContent
		}
		return "https://s3.amazonaws.com/elevation-tiles-prod/terrarium/" + strconv.Itoa(z) + "/" + strconv.Itoa(x) + "/" + strconv.Itoa(y) + ".png", http.StatusOK
	default:
		return "", http.StatusNotFound
	}
}

func fetchOrCacheTimelineTile(ctx context.Context, cacheKey, upstream string) (tileCacheEntry, bool) {
	now := time.Now()
	tileProxyCache.mu.Lock()
	if cached, hit := tileProxyCache.entries[cacheKey]; hit && now.Before(cached.expiresAt) {
		tileProxyCache.mu.Unlock()
		return cached, true
	}
	if call, running := tileProxyCache.inflight[cacheKey]; running {
		tileProxyCache.mu.Unlock()
		select {
		case <-call.done:
			return call.entry, call.ok
		case <-ctx.Done():
			return tileCacheEntry{}, false
		}
	}
	call := &tileInflightCall{done: make(chan struct{})}
	tileProxyCache.inflight[cacheKey] = call
	tileProxyCache.mu.Unlock()

	defer func() {
		tileProxyCache.mu.Lock()
		delete(tileProxyCache.inflight, cacheKey)
		tileProxyCache.mu.Unlock()
		close(call.done)
	}()

	fetchCtx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, upstream, nil)
	if err != nil {
		return tileCacheEntry{}, false
	}
	req.Header.Set("User-Agent", "AtomanTimelineAtlas/1.0")
	resp, err := tileProxyHTTPClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return tileCacheEntry{}, false
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil || len(body) == 0 {
		return tileCacheEntry{}, false
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "image/png"
	}
	entry := tileCacheEntry{
		contentType: ct,
		data:        body,
		expiresAt:   time.Now().Add(tileCacheTTL),
	}

	tileProxyCache.mu.Lock()
	if len(tileProxyCache.entries) >= tileCacheMaxEntries {
		evictNow := time.Now()
		removed := 0
		for k, v := range tileProxyCache.entries {
			if evictNow.After(v.expiresAt) || removed < tileCacheMaxEntries/4 {
				delete(tileProxyCache.entries, k)
				removed++
			}
		}
	}
	tileProxyCache.entries[cacheKey] = entry
	tileProxyCache.mu.Unlock()

	call.entry = entry
	call.ok = true
	return entry, true
}

func startTimelineTileWarmup() {
	if os.Getenv("ATOMAN_DISABLE_TILE_WARMUP") == "1" || os.Getenv("GO_ENV") == "test" {
		return
	}
	tileWarmupOnce.Do(func() {
		go func() {
			type tileCoord struct {
				style   string
				z, x, y int
			}
			var targets []tileCoord
			// Global overview satellite tiles z=0..2 (1 + 4 + 16 = 21 tiles)
			for z := 0; z <= 2; z++ {
				n := 1 << uint(z)
				for x := 0; x < n; x++ {
					for y := 0; y < n; y++ {
						targets = append(targets, tileCoord{"satellite", z, x, y})
					}
				}
			}
			// Core East Asia satellite & reference labels at z=3 (18 tiles)
			for x := 5; x <= 7; x++ {
				for y := 2; y <= 4; y++ {
					targets = append(targets, tileCoord{"satellite", 3, x, y})
					targets = append(targets, tileCoord{"satellite-labels", 3, x, y})
				}
			}

			sem := make(chan struct{}, 6)
			for _, t := range targets {
				upstream, status := buildTileUpstreamURL(t.style, t.z, t.x, t.y)
				if status != http.StatusOK || upstream == "" {
					continue
				}
				cacheKey := t.style + "/" + strconv.Itoa(t.z) + "/" + strconv.Itoa(t.x) + "/" + strconv.Itoa(t.y)
				sem <- struct{}{}
				go func(k, u string) {
					defer func() { <-sem }()
					_, _ = fetchOrCacheTimelineTile(context.Background(), k, u)
				}(cacheKey, upstream)
			}
		}()
	})
}

// ProxyTimelineMapTile godoc
// @Summary 只读地图底图与高程瓦片缓存代理
// @Tags timeline
// @Produce octet-stream
// @Param style path string true "底图风格 satellite / satellite-labels / relief / physical / modern / terrain-dem"
// @Param z path int true "缩放级别"
// @Param x path int true "瓦片 X"
// @Param y path int true "瓦片 Y"
// @Success 200
// @Router /api/v1/timeline/tiles/{style}/{z}/{x}/{y} [get]
func ProxyTimelineMapTile() gin.HandlerFunc {
	startTimelineTileWarmup()
	return func(c *gin.Context) {
		style := strings.TrimSpace(c.Param("style"))
		zStr := c.Param("z")
		xStr := c.Param("x")
		yStr := strings.TrimSpace(c.Param("y"))
		for _, ext := range []string{".png", ".jpeg", ".jpg"} {
			yStr = strings.TrimSuffix(yStr, ext)
		}

		z, zErr := strconv.Atoi(zStr)
		x, xErr := strconv.Atoi(xStr)
		y, yErr := strconv.Atoi(yStr)
		maxCoord := 1 << uint(max(0, min(z, 20)))
		if zErr != nil || xErr != nil || yErr != nil || z < 0 || z > 19 || x < 0 || y < 0 || x >= maxCoord || y >= maxCoord {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的瓦片坐标"})
			return
		}

		upstream, status := buildTileUpstreamURL(style, z, x, y)
		if status != http.StatusOK || upstream == "" {
			c.Status(status)
			return
		}

		cacheKey := style + "/" + strconv.Itoa(z) + "/" + strconv.Itoa(x) + "/" + strconv.Itoa(y)
		etag := `"` + cacheKey + `"`
		if strings.TrimSpace(c.GetHeader("If-None-Match")) == etag {
			c.Header("Cache-Control", tileCacheControl)
			c.Header("ETag", etag)
			c.Status(http.StatusNotModified)
			return
		}

		entry, ok := fetchOrCacheTimelineTile(c.Request.Context(), cacheKey, upstream)
		if !ok {
			// Graceful fallback so offline/restricted networks never treat missing external raster tiles as hard page errors.
			c.Status(http.StatusNoContent)
			return
		}

		c.Header("Cache-Control", tileCacheControl)
		c.Header("ETag", etag)
		c.Data(http.StatusOK, entry.contentType, entry.data)
	}
}
