package handlers

import (
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"atoman/internal/model"
	timelinecore "atoman/internal/timeline"
)

// AnalyzeTimelineHeatmap godoc
// @Summary 空间分析一：事件分布热力与分类统计
// @Tags timeline
// @Produce json
// @Param year query int false "中心年份"
// @Param window query int false "时间窗（年）"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/map/analysis/heatmap [get]
func AnalyzeTimelineHeatmap(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		year := -632
		if y, err := strconv.Atoi(strings.TrimSpace(c.Query("year"))); err == nil && y != 0 {
			year = y
		}
		window := 30
		if w, err := strconv.Atoi(strings.TrimSpace(c.Query("window"))); err == nil && w >= 0 {
			window = w
		}
		minY, maxY := resolveYearWindowRange(year, window)
		minK, maxK := timelinecore.YearRangeToSortKeys(&minY, &maxY)

		var evs []model.TimelineEvent
		q := db.Where("is_public = ? AND redirect_to IS NULL AND latitude IS NOT NULL AND longitude IS NOT NULL", true)
		if minK != nil && maxK != nil {
			q = q.Where("start_sort_key BETWEEN ? AND ?", *minK, *maxK)
		}
		_ = q.Order("start_sort_key ASC").Find(&evs).Error

		byCategory := map[string]int{}
		type heatPoint struct {
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
			Weight    int     `json:"weight"`
			Location  string  `json:"location"`
		}
		cellMap := map[string]*heatPoint{}
		for _, ev := range evs {
			byCategory[ev.Category]++
			key := strconv.Itoa(int(math.Round(*ev.Latitude*2))) + ":" + strconv.Itoa(int(math.Round(*ev.Longitude*2)))
			cell, ok := cellMap[key]
			if !ok {
				cell = &heatPoint{Latitude: *ev.Latitude, Longitude: *ev.Longitude, Location: ev.Location}
				cellMap[key] = cell
			}
			cell.Weight++
		}
		points := make([]heatPoint, 0, len(cellMap))
		for _, p := range cellMap {
			points = append(points, *p)
		}
		sort.Slice(points, func(i, j int) bool { return points[i].Weight > points[j].Weight })

		catBreakdown := make([]gin.H, 0, len(timelinecore.FixedCategories))
		for _, cat := range timelinecore.FixedCategories {
			if cnt := byCategory[cat.Key]; cnt > 0 {
				catBreakdown = append(catBreakdown, gin.H{"category": cat.Key, "label": cat.Label, "color": cat.Color, "count": cnt})
			}
		}

		c.JSON(http.StatusOK, gin.H{
			"data": gin.H{
				"total_events":       len(evs),
				"points":             points,
				"category_breakdown": catBreakdown,
				"range_start":        minY,
				"range_end":          maxY,
			},
		})
	}
}

// AnalyzeTimelinePolityTerritory godoc
// @Summary 空间分析二：统计政权疆域版图内的事件、城邑与活动人物
// @Tags timeline
// @Produce json
// @Param feature_id path string true "政权疆域地理要素 UUID"
// @Param year query int false "参考年份"
// @Param window query int false "时间窗"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/map/analysis/polity/{feature_id} [get]
func AnalyzeTimelinePolityTerritory(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var feat model.TimelineGeoFeature
		if err := db.First(&feat, "id = ?", c.Param("feature_id")).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到该疆域版图"})
			return
		}
		minY, maxY := feat.ValidFromYear, feat.ValidToYear
		if yStr := strings.TrimSpace(c.Query("year")); yStr != "" {
			if y, err := strconv.Atoi(yStr); err == nil && y != 0 {
				window := 20
				if w, wErr := strconv.Atoi(strings.TrimSpace(c.Query("window"))); wErr == nil && w >= 0 {
					window = w
				}
				minY, maxY = resolveYearWindowRange(y, window)
			}
		}
		minK, maxK := timelinecore.YearRangeToSortKeys(&minY, &maxY)

		var matchedEvents []model.TimelineEvent
		usedPostGIS := false
		pgSchema := postgisSchemaName(db)
		if pgSchema != "" && hasTimelineColumn(db, "timeline_events", "geom") && hasTimelineColumn(db, "timeline_geo_features", "feature_geom") {
			q := db.Model(&model.TimelineEvent{}).
				Joins("JOIN timeline_geo_features gf ON gf.id = ?", feat.ID).
				Where("timeline_events.is_public = ? AND timeline_events.redirect_to IS NULL AND timeline_events.geom IS NOT NULL", true).
				Where(pgSchema + ".ST_Contains(gf.feature_geom, timeline_events.geom)")
			if minK != nil && maxK != nil {
				q = q.Where("timeline_events.start_sort_key BETWEEN ? AND ?", *minK, *maxK)
			}
			if err := q.Order("timeline_events.start_sort_key ASC").Find(&matchedEvents).Error; err == nil {
				usedPostGIS = true
			}
		}
		if !usedPostGIS {
			var allEv []model.TimelineEvent
			q := db.Where("is_public = ? AND redirect_to IS NULL AND latitude IS NOT NULL AND longitude IS NOT NULL", true)
			if minK != nil && maxK != nil {
				q = q.Where("start_sort_key BETWEEN ? AND ?", *minK, *maxK)
			}
			_ = q.Order("start_sort_key ASC").Find(&allEv).Error
			for _, ev := range allEv {
				if timelinecore.PointInGeoJSON(*ev.Latitude, *ev.Longitude, feat.GeoJSONText) {
					matchedEvents = append(matchedEvents, ev)
				}
			}
		}

		// Places inside boundary
		var insidePlaces []model.TimelinePlace
		if db.Migrator().HasTable(&model.TimelinePlace{}) {
			var allPlaces []model.TimelinePlace
			_ = db.Where("redirect_to IS NULL").Find(&allPlaces).Error
			for _, pl := range allPlaces {
				if timelinecore.PointInGeoJSON(pl.Latitude, pl.Longitude, feat.GeoJSONText) {
					insidePlaces = append(insidePlaces, pl)
				}
			}
		}

		// Persons whose itinerary points fell inside boundary
		personSeen := map[uuid.UUID]string{}
		if db.Migrator().HasTable(&model.PersonLocation{}) {
			var locs []model.PersonLocation
			_ = db.Preload("Person").Find(&locs).Error
			for _, l := range locs {
				if l.Person != nil && timelinecore.PointInGeoJSON(l.Latitude, l.Longitude, feat.GeoJSONText) {
					personSeen[l.PersonID] = l.Person.Name
				}
			}
		}
		activePersons := make([]gin.H, 0, len(personSeen))
		for pid, pname := range personSeen {
			activePersons = append(activePersons, gin.H{"id": pid, "name": pname})
		}

		catCounts := map[string]int{}
		for _, ev := range matchedEvents {
			catCounts[ev.Category]++
		}
		catStats := make([]gin.H, 0)
		for _, cat := range timelinecore.FixedCategories {
			if cnt := catCounts[cat.Key]; cnt > 0 {
				catStats = append(catStats, gin.H{"category": cat.Key, "label": cat.Label, "count": cnt})
			}
		}

		c.JSON(http.StatusOK, gin.H{
			"data": gin.H{
				"feature":            feat,
				"range_start":        minY,
				"range_end":          maxY,
				"events_count":       len(matchedEvents),
				"places_count":       len(insidePlaces),
				"persons_count":      len(activePersons),
				"category_breakdown": catStats,
				"events":             timelineEventsFromModels(matchedEvents),
				"places":             insidePlaces,
				"persons":            activePersons,
			},
		})
	}
}

type AnalyzeRegionInput struct {
	GeoJSON   string `json:"geojson" binding:"required"`
	YearStart *int   `json:"year_start"`
	YearEnd   *int   `json:"year_end"`
}

// AnalyzeTimelineRegion godoc
// @Summary 空间分析三：框选或绘制地理区域自动生成区域编年史
// @Tags timeline
// @Accept json
// @Produce json
// @Param input body AnalyzeRegionInput true "区域多边形与年份区间"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/map/analysis/region [post]
func AnalyzeTimelineRegion(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input AnalyzeRegionInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		_, canonicalGeo, err := timelinecore.ValidateGeoJSONPolygonOrMulti(input.GeoJSON)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "框选区域轮廓不合法：" + err.Error()})
			return
		}

		minK, maxK := timelinecore.YearRangeToSortKeys(input.YearStart, input.YearEnd)
		var matchedEvents []model.TimelineEvent
		usedPostGIS := false
		if pgSchema := postgisSchemaName(db); pgSchema != "" && hasTimelineColumn(db, "timeline_events", "geom") {
			q := db.Model(&model.TimelineEvent{}).
				Where("is_public = ? AND redirect_to IS NULL AND geom IS NOT NULL", true).
				Where(pgSchema+".ST_Intersects(geom, "+pgSchema+".ST_SetSRID("+pgSchema+".ST_GeomFromGeoJSON(?), 4326))", canonicalGeo)
			if minK != nil {
				q = q.Where("start_sort_key >= ?", *minK)
			}
			if maxK != nil {
				q = q.Where("start_sort_key <= ?", *maxK)
			}
			if err := q.Order("start_sort_key ASC").Find(&matchedEvents).Error; err == nil {
				usedPostGIS = true
			}
		}
		if !usedPostGIS {
			var allEv []model.TimelineEvent
			q := db.Where("is_public = ? AND redirect_to IS NULL AND latitude IS NOT NULL AND longitude IS NOT NULL", true)
			if minK != nil {
				q = q.Where("start_sort_key >= ?", *minK)
			}
			if maxK != nil {
				q = q.Where("start_sort_key <= ?", *maxK)
			}
			_ = q.Order("start_sort_key ASC").Find(&allEv).Error
			for _, ev := range allEv {
				if timelinecore.PointInGeoJSON(*ev.Latitude, *ev.Longitude, canonicalGeo) {
					matchedEvents = append(matchedEvents, ev)
				}
			}
		}

		var insidePlaces []model.TimelinePlace
		if db.Migrator().HasTable(&model.TimelinePlace{}) {
			var allPlaces []model.TimelinePlace
			_ = db.Where("redirect_to IS NULL").Find(&allPlaces).Error
			for _, pl := range allPlaces {
				if timelinecore.PointInGeoJSON(pl.Latitude, pl.Longitude, canonicalGeo) {
					insidePlaces = append(insidePlaces, pl)
				}
			}
		}

		c.JSON(http.StatusOK, gin.H{
			"data": gin.H{
				"events_count": len(matchedEvents),
				"places_count": len(insidePlaces),
				"events":       timelineEventsFromModels(matchedEvents),
				"places":       insidePlaces,
			},
		})
	}
}

type AnalyzeEncountersInput struct {
	PersonIDs     []uuid.UUID `json:"person_ids" binding:"required"`
	RadiusKm      float64     `json:"radius_km"`
	YearTolerance int         `json:"year_tolerance"`
}

type EncounterHitDTO struct {
	PersonA     string  `json:"person_a"`
	PersonAID   string  `json:"person_a_id"`
	PersonB     string  `json:"person_b"`
	PersonBID   string  `json:"person_b_id"`
	PlaceA      string  `json:"place_a"`
	PlaceB      string  `json:"place_b"`
	YearA       int     `json:"year_a"`
	YearB       int     `json:"year_b"`
	YearGap     int     `json:"year_gap"`
	DistanceKm  float64 `json:"distance_km"`
	Latitude    float64 `json:"latitude"`
	Longitude   float64 `json:"longitude"`
	SharedEpoch bool    `json:"shared_epoch"`
}

// AnalyzeTimelineEncounters godoc
// @Summary 空间分析四：多人物行迹时空交汇探测
// @Tags timeline
// @Accept json
// @Produce json
// @Param input body AnalyzeEncountersInput true "待探测人物与时空阈值"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/map/analysis/encounters [post]
func AnalyzeTimelineEncounters(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input AnalyzeEncountersInput
		if err := c.ShouldBindJSON(&input); err != nil || len(input.PersonIDs) < 2 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请至少选择 2 位历史人物进行行迹比对"})
			return
		}
		if len(input.PersonIDs) > 6 {
			input.PersonIDs = input.PersonIDs[:6]
		}
		radiusKm := input.RadiusKm
		if radiusKm <= 0 || radiusKm > 500 {
			radiusKm = 80
		}
		tolYears := input.YearTolerance
		if tolYears < 0 {
			tolYears = 2
		}

		type namedStops struct {
			person model.TimelinePerson
			stops  []FusedTrajectoryStopDTO
		}
		series := make([]namedStops, 0, len(input.PersonIDs))
		for _, pid := range input.PersonIDs {
			var per model.TimelinePerson
			if err := db.First(&per, "id = ? AND is_public = ?", pid, true).Error; err != nil {
				continue
			}
			_ = db.Where("person_id = ?", per.ID).Order("start_sort_key ASC, date ASC").Find(&per.Locations).Error
			_, fused := buildPersonFusedTrajectory(db, per)
			series = append(series, namedStops{person: per, stops: fused})
		}

		encounters := make([]EncounterHitDTO, 0)
		for i := 0; i < len(series); i++ {
			for j := i + 1; j < len(series); j++ {
				a, b := series[i], series[j]
				for _, sa := range a.stops {
					for _, sb := range b.stops {
						dist := timelinecore.HaversineKm(sa.Latitude, sa.Longitude, sb.Latitude, sb.Longitude)
						if dist > radiusKm {
							continue
						}
						gap := timelinecore.YearsBetween(sa.StartYear, sb.StartYear)
						if gap < 0 {
							gap = -gap
						}
						encounters = append(encounters, EncounterHitDTO{
							PersonA:     a.person.Name,
							PersonAID:   a.person.ID.String(),
							PersonB:     b.person.Name,
							PersonBID:   b.person.ID.String(),
							PlaceA:      sa.PlaceName,
							PlaceB:      sb.PlaceName,
							YearA:       sa.StartYear,
							YearB:       sb.StartYear,
							YearGap:     gap,
							DistanceKm:  float64(int(dist*10)) / 10,
							Latitude:    (sa.Latitude + sb.Latitude) / 2,
							Longitude:   (sa.Longitude + sb.Longitude) / 2,
							SharedEpoch: gap <= tolYears,
						})
					}
				}
			}
		}

		sort.SliceStable(encounters, func(i, j int) bool {
			if encounters[i].SharedEpoch != encounters[j].SharedEpoch {
				return encounters[i].SharedEpoch
			}
			if encounters[i].YearGap != encounters[j].YearGap {
				return encounters[i].YearGap < encounters[j].YearGap
			}
			return encounters[i].DistanceKm < encounters[j].DistanceKm
		})
		if len(encounters) > 30 {
			encounters = encounters[:30]
		}

		c.JSON(http.StatusOK, gin.H{
			"data": gin.H{
				"radius_km":      radiusKm,
				"year_tolerance": tolYears,
				"encounters":     encounters,
			},
		})
	}
}
