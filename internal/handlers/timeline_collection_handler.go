package handlers

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"atoman/internal/model"
	"atoman/internal/platform/httpx"
	timelinecore "atoman/internal/timeline"
)

type CollectionResolvedEventDTO struct {
	ItemID       *uuid.UUID       `json:"item_id,omitempty"`
	CuratorNote  string           `json:"curator_note,omitempty"`
	AgeAtEvent   *int             `json:"age_at_event,omitempty"`
	Event        timelineEventDTO `json:"event"`
}

type CollectionTrackViewDTO struct {
	model.TimelineCollectionTrack
	PersonName string                       `json:"person_name,omitempty"`
	BirthYear  *int                         `json:"birth_year,omitempty"`
	Events     []CollectionResolvedEventDTO `json:"events"`
}

type CollectionDetailViewDTO struct {
	model.TimelineCollection
	ResolvedTracks []CollectionTrackViewDTO      `json:"resolved_tracks"`
	Relations      []model.TimelineEventRelation `json:"relations"`
	MinYear        int                           `json:"min_year"`
	MaxYear        int                           `json:"max_year"`
}

// GetTimelineCollections godoc
// @Summary 获取专题年表列表
// @Tags timeline
// @Produce json
// @Param page query int false "页码"
// @Param limit query int false "每页数量"
// @Param search query string false "标题搜索"
// @Success 200 {object} TimelinePagedListResponse
// @Router /api/v1/timeline/collections [get]
func GetTimelineCollections(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, limit := httpx.PageParamsWith(c, "limit", 20, 100)
		offset := httpx.Offset(page, limit)
		search := strings.TrimSpace(c.Query("search"))

		q := db.Model(&model.TimelineCollection{}).Preload("User")
		if search != "" {
			pat := handlerContainsPattern(search)
			q = q.Where("LOWER(title) LIKE ? ESCAPE '\\' OR LOWER(subtitle) LIKE ? ESCAPE '\\' OR LOWER(summary) LIKE ? ESCAPE '\\'", pat, pat, pat)
		}
		var total int64
		if err := q.Count(&total).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "加载专题年表失败"})
			return
		}
		var cols []model.TimelineCollection
		if err := q.Order("featured DESC, created_at DESC").Limit(limit).Offset(offset).Find(&cols).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "加载专题年表失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": cols, "total": total, "page": page, "limit": limit})
	}
}

// GetTimelineCollection godoc
// @Summary 获取专题年表完整多轨画布数据
// @Description 解析手动轨道、动态筛选轨道、人物生命年龄标尺轨道以及轨道间事件因果连线。
// @Tags timeline
// @Produce json
// @Param id path string true "专题年表 UUID 或 Slug"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/collections/{id} [get]
func GetTimelineCollection(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := strings.TrimSpace(c.Param("id"))
		var col model.TimelineCollection
		q := db.Preload("User")
		if id, err := uuid.Parse(key); err == nil {
			q = q.Where("id = ?", id)
		} else {
			q = q.Where("slug = ?", key)
		}
		if err := q.First(&col).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到该专题年表"})
			return
		}

		var tracks []model.TimelineCollectionTrack
		if err := db.Where("collection_id = ?", col.ID).Order("sort_order ASC, created_at ASC").Find(&tracks).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "加载专题轨道失败"})
			return
		}

		resolvedTracks := make([]CollectionTrackViewDTO, 0, len(tracks))
		allEventIDSet := map[uuid.UUID]bool{}
		minY, maxY := 999999, -999999

		for _, tr := range tracks {
			view := CollectionTrackViewDTO{
				TimelineCollectionTrack: tr,
				Events:                  []CollectionResolvedEventDTO{},
			}
			var birthYear *int
			if tr.PersonID != nil && *tr.PersonID != uuid.Nil {
				var per model.TimelinePerson
				if err := db.Select("id, name, birth_year").First(&per, "id = ?", *tr.PersonID).Error; err == nil {
					view.PersonName = per.Name
					view.BirthYear = per.BirthYear
					birthYear = per.BirthYear
				}
			}

			switch tr.TrackKind {
			case "dynamic":
				var filter struct {
					PolityID  *uuid.UUID `json:"polity_id"`
					Category  string     `json:"category"`
					YearStart *int       `json:"year_start"`
					YearEnd   *int       `json:"year_end"`
				}
				_ = json.Unmarshal(tr.FilterJSON, &filter)
				eq := db.Model(&model.TimelineEvent{}).Where("is_public = ? AND redirect_to IS NULL", true)
				if filter.PolityID != nil && *filter.PolityID != uuid.Nil {
					eq = eq.Where("polity_id = ?", *filter.PolityID)
				} else if tr.PolityID != nil && *tr.PolityID != uuid.Nil {
					eq = eq.Where("polity_id = ?", *tr.PolityID)
				}
				if filter.Category != "" {
					if cat, ok := timelinecore.NormalizeCategory(filter.Category); ok {
						eq = eq.Where("category = ?", cat)
					}
				}
				minK, maxK := timelinecore.YearRangeToSortKeys(filter.YearStart, filter.YearEnd)
				if minK != nil {
					eq = eq.Where("start_sort_key >= ?", *minK)
				}
				if maxK != nil {
					eq = eq.Where("start_sort_key <= ?", *maxK)
				}
				var matched []model.TimelineEvent
				_ = eq.Order("start_sort_key ASC").Limit(80).Find(&matched).Error
				for _, ev := range matched {
					dto := timelineEventFromModel(ev)
					allEventIDSet[ev.ID] = true
					if ev.StartYear != 0 {
						if ev.StartYear < minY {
							minY = ev.StartYear
						}
						if ev.StartYear > maxY {
							maxY = ev.StartYear
						}
					}
					var age *int
					if birthYear != nil && ev.StartYear != 0 {
						if a, ok := timelinecore.AgeAtYear(*birthYear, ev.StartYear); ok {
							age = &a
						}
					}
					view.Events = append(view.Events, CollectionResolvedEventDTO{
						AgeAtEvent: age,
						Event:      dto,
					})
				}
			case "person":
				var evIDs []uuid.UUID
				if tr.PersonID != nil && *tr.PersonID != uuid.Nil && db.Migrator().HasTable(&model.TimelineEventParticipant{}) {
					_ = db.Model(&model.TimelineEventParticipant{}).
						Where("participant_kind = ? AND participant_id = ?", "person", *tr.PersonID).
						Pluck("event_id", &evIDs).Error
				}
				if len(evIDs) > 0 {
					var matched []model.TimelineEvent
					_ = db.Where("id IN ? AND is_public = ? AND redirect_to IS NULL", evIDs, true).Order("start_sort_key ASC").Find(&matched).Error
					for _, ev := range matched {
						allEventIDSet[ev.ID] = true
						if ev.StartYear != 0 {
							if ev.StartYear < minY {
								minY = ev.StartYear
							}
							if ev.StartYear > maxY {
								maxY = ev.StartYear
							}
						}
						var age *int
						if birthYear != nil && ev.StartYear != 0 {
							if a, ok := timelinecore.AgeAtYear(*birthYear, ev.StartYear); ok {
								age = &a
							}
						}
						view.Events = append(view.Events, CollectionResolvedEventDTO{
							AgeAtEvent: age,
							Event:      timelineEventFromModel(ev),
						})
					}
				}
			default: // manual
				var items []model.TimelineCollectionItem
				_ = db.Where("track_id = ?", tr.ID).Order("sort_order ASC").Find(&items).Error
				evIDs := make([]uuid.UUID, 0, len(items))
				for _, it := range items {
					evIDs = append(evIDs, it.EventID)
				}
				evByID := map[uuid.UUID]model.TimelineEvent{}
				if len(evIDs) > 0 {
					var evs []model.TimelineEvent
					_ = db.Where("id IN ? AND is_public = ?", evIDs, true).Find(&evs).Error
					for _, e := range evs {
						evByID[e.ID] = e
					}
				}
				for _, it := range items {
					ev, ok := evByID[it.EventID]
					if !ok {
						continue
					}
					itemID := it.ID
					allEventIDSet[ev.ID] = true
					if ev.StartYear != 0 {
						if ev.StartYear < minY {
							minY = ev.StartYear
						}
						if ev.StartYear > maxY {
							maxY = ev.StartYear
						}
					}
					var age *int
					if birthYear != nil && ev.StartYear != 0 {
						if a, ok := timelinecore.AgeAtYear(*birthYear, ev.StartYear); ok {
							age = &a
						}
					}
					view.Events = append(view.Events, CollectionResolvedEventDTO{
						ItemID:      &itemID,
						CuratorNote: it.CuratorNote,
						AgeAtEvent:  age,
						Event:       timelineEventFromModel(ev),
					})
				}
				sort.SliceStable(view.Events, func(i, j int) bool {
					return view.Events[i].Event.StartSortKey < view.Events[j].Event.StartSortKey
				})
			}
			resolvedTracks = append(resolvedTracks, view)
		}

		allEventIDs := make([]uuid.UUID, 0, len(allEventIDSet))
		for id := range allEventIDSet {
			allEventIDs = append(allEventIDs, id)
		}
		var relations []model.TimelineEventRelation
		if len(allEventIDs) > 0 && db.Migrator().HasTable(&model.TimelineEventRelation{}) {
			_ = db.Where("source_event_id IN ? AND target_event_id IN ?", allEventIDs, allEventIDs).Find(&relations).Error
		}
		if minY == 999999 && col.CoverYearStart != nil {
			minY = *col.CoverYearStart
		}
		if maxY == -999999 && col.CoverYearEnd != nil {
			maxY = *col.CoverYearEnd
		}
		if minY == 999999 {
			minY = -770
		}
		if maxY == -999999 {
			maxY = -403
		}

		out := CollectionDetailViewDTO{
			TimelineCollection: col,
			ResolvedTracks:     resolvedTracks,
			Relations:          relations,
			MinYear:            minY,
			MaxYear:            maxY,
		}
		c.JSON(http.StatusOK, gin.H{"data": out})
	}
}

type UpsertCollectionInput struct {
	Slug            string                `json:"slug"`
	Title           string                `json:"title" binding:"required"`
	Subtitle        string                `json:"subtitle"`
	Summary         string                `json:"summary"`
	CoverYearStart  *int                  `json:"cover_year_start"`
	CoverYearEnd    *int                  `json:"cover_year_end"`
	DefaultViewMode string                `json:"default_view_mode"`
	Sources         []TimelineSourceInput `json:"sources"`
	ChangeSummary   string                `json:"change_summary"`
}

// CreateTimelineCollection godoc
// @Summary 创建专题年表
// @Tags timeline
// @Accept json
// @Produce json
// @Param input body UpsertCollectionInput true "专题输入"
// @Success 201 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/collections [post]
func CreateTimelineCollection(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, ok := currentTimelineUser(c)
		if !ok || !checkTimelineWriteRateLimit(c, userID) {
			return
		}
		var input UpsertCollectionInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		sourcesJSON, _, err := normalizeTimelineSources(input.Sources, "")
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		slug := strings.TrimSpace(input.Slug)
		if slug == "" {
			slug = "col-" + uuid.NewString()[:8]
		}
		viewMode := strings.TrimSpace(input.DefaultViewMode)
		if viewMode == "" {
			viewMode = "lanes"
		}
		col := model.TimelineCollection{
			UserID:          userID,
			Slug:            slug,
			Title:           strings.TrimSpace(input.Title),
			Subtitle:        strings.TrimSpace(input.Subtitle),
			Summary:         strings.TrimSpace(input.Summary),
			CoverYearStart:  input.CoverYearStart,
			CoverYearEnd:    input.CoverYearEnd,
			DefaultViewMode: viewMode,
			SourcesJSON:     sourcesJSON,
			ProtectionLevel: "open",
		}
		if err := db.Create(&col).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "创建专题年表失败"})
			return
		}
		// Automatically attach a starter manual track so new collections render cleanly at once.
		_ = db.Create(&model.TimelineCollectionTrack{
			CollectionID: col.ID,
			Title:        "主线年表",
			TrackKind:    "manual",
			ColorHex:     "#2563eb",
			SortOrder:    1,
		}).Error
		_ = recordEntityRevision(db, "collection", col.ID, col.Title, userID, "create", "创建专题年表", sourcesJSON, col, "", "", nil, nil)
		c.JSON(http.StatusCreated, gin.H{"data": col})
	}
}

type UpsertTrackInput struct {
	Title      string          `json:"title" binding:"required"`
	TrackKind  string          `json:"track_kind"`
	PersonID   *uuid.UUID      `json:"person_id"`
	PolityID   *uuid.UUID      `json:"polity_id"`
	ColorHex   string          `json:"color_hex"`
	FilterJSON json.RawMessage `json:"filter_json"`
	SortOrder  int             `json:"sort_order"`
}

// UpsertTimelineCollectionTrack godoc
// @Summary 添加专题年表轨道
// @Tags timeline
// @Accept json
// @Produce json
// @Param id path string true "专题 UUID"
// @Param input body UpsertTrackInput true "轨道配置"
// @Success 201 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/collections/{id}/tracks [post]
func UpsertTimelineCollectionTrack(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, role, ok := currentTimelineUser(c)
		if !ok || !checkTimelineWriteRateLimit(c, userID) {
			return
		}
		var col model.TimelineCollection
		if err := db.First(&col, "id = ?", c.Param("id")).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到专题年表"})
			return
		}
		if !enforceProtectionLock(c, col.ProtectionLevel, role) {
			return
		}
		var input UpsertTrackInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		kind := strings.TrimSpace(input.TrackKind)
		if kind == "" {
			kind = "manual"
		}
		color := strings.TrimSpace(input.ColorHex)
		if color == "" {
			color = "#2563eb"
		}
		filter := input.FilterJSON
		if len(filter) == 0 {
			filter = []byte("{}")
		}
		tr := model.TimelineCollectionTrack{
			CollectionID: col.ID,
			Title:        strings.TrimSpace(input.Title),
			TrackKind:    kind,
			PersonID:     input.PersonID,
			PolityID:     input.PolityID,
			ColorHex:     color,
			FilterJSON:   filter,
			SortOrder:    input.SortOrder,
		}
		if err := db.Create(&tr).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "创建轨道失败"})
			return
		}
		c.JSON(http.StatusCreated, gin.H{"data": tr})
	}
}

type UpsertCollectionItemInput struct {
	TrackID     uuid.UUID `json:"track_id" binding:"required"`
	EventID     uuid.UUID `json:"event_id" binding:"required"`
	CuratorNote string    `json:"curator_note"`
	SortOrder   int       `json:"sort_order"`
}

// UpsertTimelineCollectionItem godoc
// @Summary 向专题轨道添加事件与策展批注
// @Tags timeline
// @Accept json
// @Produce json
// @Param id path string true "专题 UUID"
// @Param input body UpsertCollectionItemInput true "条目输入"
// @Success 201 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/collections/{id}/items [post]
func UpsertTimelineCollectionItem(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, role, ok := currentTimelineUser(c)
		if !ok || !checkTimelineWriteRateLimit(c, userID) {
			return
		}
		var col model.TimelineCollection
		if err := db.First(&col, "id = ?", c.Param("id")).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到专题年表"})
			return
		}
		if !enforceProtectionLock(c, col.ProtectionLevel, role) {
			return
		}
		var input UpsertCollectionItemInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		item := model.TimelineCollectionItem{
			CollectionID: col.ID,
			TrackID:      input.TrackID,
			EventID:      input.EventID,
			CuratorNote:  strings.TrimSpace(input.CuratorNote),
			SortOrder:    input.SortOrder,
		}
		if err := db.Create(&item).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "添加专题事件失败"})
			return
		}
		c.JSON(http.StatusCreated, gin.H{"data": item})
	}
}

// DeleteTimelineCollectionItem godoc
// @Summary 从专题轨道移除事件
// @Tags timeline
// @Produce json
// @Param id path string true "专题 UUID"
// @Param item_id path string true "条目 UUID"
// @Success 200 {object} MessageResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/collections/{id}/items/{item_id} [delete]
func DeleteTimelineCollectionItem(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, role, ok := currentTimelineUser(c)
		if !ok || !checkTimelineWriteRateLimit(c, userID) {
			return
		}
		var col model.TimelineCollection
		if err := db.First(&col, "id = ?", c.Param("id")).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到专题年表"})
			return
		}
		if !enforceProtectionLock(c, col.ProtectionLevel, role) {
			return
		}
		if err := db.Where("id = ? AND collection_id = ?", c.Param("item_id"), col.ID).Delete(&model.TimelineCollectionItem{}).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "移除条目失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "已移除"})
	}
}
