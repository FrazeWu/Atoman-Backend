package handlers

import (
	"net/http"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"

	"atoman/internal/model"
	"atoman/internal/platform/httpx"
	timelinecore "atoman/internal/timeline"
)

// ====== Person Handlers ======

// GetTimelinePersons godoc
// @Summary 获取时间线人物列表
// @Description 分页返回公开历史人物，支持按习惯称呼与名/字/谥/号别名联合检索。
// @Tags timeline
// @Produce json
// @Param page query int false "页码"
// @Param limit query int false "每页数量"
// @Param search query string false "姓名、名、字、谥号或简介搜索"
// @Param polity_id query string false "所属政权 UUID"
// @Success 200 {object} TimelinePersonListResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/v1/timeline/persons [get]
func GetTimelinePersons(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, limit := httpx.PageParamsWith(c, "limit", 20, 100)
		offset := httpx.Offset(page, limit)

		search := strings.TrimSpace(c.Query("search"))
		polityIDRaw := strings.TrimSpace(c.Query("polity_id"))
		query := db.Model(&model.TimelinePerson{}).Preload("User").Where("is_public = ?", true).Where("redirect_to IS NULL")

		hasAliasTable := db.Migrator().HasTable(&model.TimelinePersonAlias{})
		if polityIDRaw != "" {
			if pid, err := uuid.Parse(polityIDRaw); err == nil {
				query = query.Where("polity_id = ?", pid)
			}
		}

		matchedAliasByPerson := map[uuid.UUID]string{}
		if search != "" {
			pattern := handlerContainsPattern(search)
			if hasAliasTable {
				var aliasHits []model.TimelinePersonAlias
				if err := db.Where("LOWER(alias) LIKE ? ESCAPE '\\'", pattern).Find(&aliasHits).Error; err == nil && len(aliasHits) > 0 {
					hitIDs := make([]uuid.UUID, 0, len(aliasHits))
					for _, hit := range aliasHits {
						if _, ok := matchedAliasByPerson[hit.PersonID]; !ok {
							matchedAliasByPerson[hit.PersonID] = hit.Alias
						}
						hitIDs = append(hitIDs, hit.PersonID)
					}
					query = query.Where(
						"LOWER(name) LIKE ? ESCAPE '\\' OR LOWER(bio) LIKE ? ESCAPE '\\' OR id IN ?",
						pattern, pattern, hitIDs,
					)
				} else {
					query = query.Where("LOWER(name) LIKE ? ESCAPE '\\' OR LOWER(bio) LIKE ? ESCAPE '\\'", pattern, pattern)
				}
			} else {
				query = query.Where("LOWER(name) LIKE ? ESCAPE '\\' OR LOWER(bio) LIKE ? ESCAPE '\\'", pattern, pattern)
			}
		}

		var total int64
		if err := query.Count(&total).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to count persons"})
			return
		}

		var persons []model.TimelinePerson
		if err := query.Order("name ASC").Limit(limit).Offset(offset).Find(&persons).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch persons"})
			return
		}

		dtos := timelinePersonsFromModels(persons)
		if hasAliasTable && len(dtos) > 0 {
			ids := make([]uuid.UUID, 0, len(dtos))
			for _, d := range dtos {
				ids = append(ids, d.ID)
			}
			var allAliases []model.TimelinePersonAlias
			if err := db.Where("person_id IN ?", ids).Find(&allAliases).Error; err == nil {
				grouped := map[uuid.UUID][]model.TimelinePersonAlias{}
				for _, al := range allAliases {
					grouped[al.PersonID] = append(grouped[al.PersonID], al)
				}
				for i := range dtos {
					dtos[i].Aliases = grouped[dtos[i].ID]
					if ma, ok := matchedAliasByPerson[dtos[i].ID]; ok {
						dtos[i].MatchedAlias = ma
					}
				}
			}
		}

		c.JSON(http.StatusOK, gin.H{
			"data":  dtos,
			"total": total,
			"page":  page,
			"limit": limit,
		})
	}
}

// GetTimelinePerson godoc
// @Summary 获取时间线人物详情
// @Description 返回人物习惯称呼、别名、手动地点轨迹与参与历史事件的融合轨迹，支持 redirect_to 自动跳转。
// @Tags timeline
// @Produce json
// @Param id path string true "人物 UUID"
// @Success 200 {object} TimelinePersonResponse
// @Failure 404 {object} ErrorResponse
// @Router /api/v1/timeline/persons/{id} [get]
func GetTimelinePerson(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		var person model.TimelinePerson
		if err := db.Preload("User").First(&person, "id = ? AND is_public = ?", id, true).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "Person not found"})
			return
		}
		var redirectedFrom *uuid.UUID
		if person.RedirectTo != nil {
			var target model.TimelinePerson
			if err := db.Preload("User").First(&target, "id = ? AND is_public = ?", *person.RedirectTo, true).Error; err == nil {
				oldID := person.ID
				redirectedFrom = &oldID
				person = target
			}
		}

		var locations []model.PersonLocation
		if err := db.Where("person_id = ?", person.ID).Order("CASE WHEN start_sort_key > 0 THEN 0 ELSE 1 END ASC, start_sort_key ASC, date ASC").Find(&locations).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch locations"})
			return
		}
		person.Locations = locations

		if db.Migrator().HasTable(&model.TimelinePersonAlias{}) {
			var aliases []model.TimelinePersonAlias
			if err := db.Where("person_id = ?", person.ID).Find(&aliases).Error; err == nil {
				person.Aliases = aliases
			}
		}

		dto := timelinePersonFromModel(person)
		dto.RedirectedFrom = redirectedFrom
		if person.PolityID != nil && db.Migrator().HasTable(&model.TimelinePolity{}) {
			var pol model.TimelinePolity
			if err := db.First(&pol, "id = ?", *person.PolityID).Error; err == nil {
				dto.Polity = &pol
			}
		}
		dto.ParticipatedEvents, dto.Trajectory = buildPersonFusedTrajectory(db, person)

		c.JSON(http.StatusOK, gin.H{"data": dto})
	}
}

func buildPersonFusedTrajectory(db *gorm.DB, person model.TimelinePerson) ([]timelineEventDTO, []FusedTrajectoryStopDTO) {
	stops := make([]FusedTrajectoryStopDTO, 0, len(person.Locations)+8)
	for _, loc := range person.Locations {
		yr := loc.StartYear
		if yr == 0 && !loc.Date.IsZero() {
			yr = loc.Date.Year()
		}
		hd := timelinecore.HistoricalDate{
			Year:         yr,
			Month:        loc.StartMonth,
			Day:          loc.StartDay,
			Season:       loc.StartSeason,
			Precision:    loc.StartPrecision,
			Circa:        loc.StartCirca,
			CalendarText: loc.StartCalendarText,
		}
		if hd.Year == 0 {
			hd.Precision = "year"
		}
		var agePtr *int
		if person.BirthYear != nil && yr != 0 {
			if age, ok := timelinecore.AgeAtYear(*person.BirthYear, yr); ok {
				agePtr = &age
			}
		}
		endDisp := ""
		if loc.EndYear != nil && *loc.EndYear != 0 {
			endDisp = timelinecore.FormatYearCN(*loc.EndYear)
		} else if loc.EndDate != nil && !loc.EndDate.IsZero() {
			endDisp = timelinecore.FormatYearCN(loc.EndDate.Year())
		}
		pidStr := ""
		if loc.PlaceID != nil {
			pidStr = loc.PlaceID.String()
		}
		eidStr := ""
		if loc.EventID != nil {
			eidStr = loc.EventID.String()
		}
		sortKey := loc.StartSortKey
		if sortKey == 0 && yr != 0 {
			sortKey = timelinecore.ComputeSortKey(hd)
		}
		stops = append(stops, FusedTrajectoryStopDTO{
			ID:           loc.ID.String(),
			SourceKind:   "manual",
			EventID:      eidStr,
			PlaceID:      pidStr,
			PlaceName:    loc.PlaceName,
			StartYear:    yr,
			StartSortKey: sortKey,
			DateDisplay:  timelinecore.FormatHistoricalDateCN(hd),
			EndDisplay:   endDisp,
			AgeAtStop:    agePtr,
			Latitude:     loc.Latitude,
			Longitude:    loc.Longitude,
			RouteGeoJSON: loc.RouteGeoJSON,
			Source:       loc.Source,
			Note:         loc.Note,
		})
	}

	var partEvents []model.TimelineEvent
	if db.Migrator().HasTable(&model.TimelineEventParticipant{}) && db.Migrator().HasTable(&model.TimelineEvent{}) {
		var parts []model.TimelineEventParticipant
		if err := db.Where("participant_kind = ? AND participant_id = ?", "person", person.ID).Find(&parts).Error; err == nil && len(parts) > 0 {
			evIDs := make([]uuid.UUID, 0, len(parts))
			roleByEv := make(map[uuid.UUID]string, len(parts))
			for _, pt := range parts {
				evIDs = append(evIDs, pt.EventID)
				roleByEv[pt.EventID] = pt.Role
			}
			if err := db.Where("id IN ? AND is_public = ? AND redirect_to IS NULL", evIDs, true).Order("start_sort_key ASC, event_date ASC").Find(&partEvents).Error; err == nil {
				for _, ev := range partEvents {
					if ev.Latitude == nil || ev.Longitude == nil {
						continue
					}
					yr := ev.StartYear
					if yr == 0 && !ev.EventDate.IsZero() {
						yr = ev.EventDate.Year()
					}
					var agePtr *int
					if person.BirthYear != nil && yr != 0 {
						if age, ok := timelinecore.AgeAtYear(*person.BirthYear, yr); ok {
							agePtr = &age
						}
					}
					hd := timelinecore.HistoricalDate{Year: yr, Month: ev.StartMonth, Day: ev.StartDay, Season: ev.StartSeason, Precision: ev.StartPrecision, Circa: ev.StartCirca}
					pidStr := ""
					if ev.PlaceID != nil {
						pidStr = ev.PlaceID.String()
					}
					note := ev.Description
					if role := strings.TrimSpace(roleByEv[ev.ID]); role != "" {
						note = "身份：" + role + " · " + note
					}
					stops = append(stops, FusedTrajectoryStopDTO{
						ID:           "event-" + ev.ID.String(),
						SourceKind:   "event",
						EventID:      ev.ID.String(),
						PlaceID:      pidStr,
						PlaceName:    ev.Location,
						StartYear:    yr,
						StartSortKey: ev.StartSortKey,
						DateDisplay:  timelinecore.FormatHistoricalDateCN(hd),
						AgeAtStop:    agePtr,
						Latitude:     *ev.Latitude,
						Longitude:    *ev.Longitude,
						Source:       ev.Source,
						Note:         note,
						Title:        ev.Title,
					})
				}
			}
		}
	}

	sort.SliceStable(stops, func(i, j int) bool {
		if stops[i].StartSortKey != stops[j].StartSortKey {
			return stops[i].StartSortKey < stops[j].StartSortKey
		}
		return stops[i].ID < stops[j].ID
	})
	return timelineEventsFromModels(partEvents), stops
}

// GetPersonLocations godoc
// @Summary 获取人物地点轨迹
// @Description 返回某个人物的手动维护地点轨迹列表（按历史时期排序）。
// @Tags timeline
// @Produce json
// @Param id path string true "人物 UUID"
// @Success 200 {object} PersonLocationListResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/v1/timeline/persons/{id}/locations [get]
func GetPersonLocations(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")

		var person model.TimelinePerson
		if err := db.First(&person, "id = ? AND is_public = ?", id, true).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "Person not found"})
			return
		}
		targetID := person.ID
		if person.RedirectTo != nil {
			targetID = *person.RedirectTo
		}

		var locations []model.PersonLocation
		if err := db.Where("person_id = ?", targetID).Order("CASE WHEN start_sort_key > 0 THEN 0 ELSE 1 END ASC, start_sort_key ASC, date ASC").Find(&locations).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch locations"})
			return
		}

		c.JSON(http.StatusOK, gin.H{"data": personLocationsFromModels(locations)})
	}
}

type PersonAliasInput struct {
	Alias     string `json:"alias" binding:"required"`
	AliasType string `json:"alias_type"`
}

type CreatePersonInput struct {
	Name          string                `json:"name" binding:"required"`
	Bio           string                `json:"bio"`
	BirthDate     string                `json:"birth_date"`
	DeathDate     string                `json:"death_date"`
	BirthHist     *HistoricalDateInput  `json:"birth_historical"`
	DeathHist     *HistoricalDateInput  `json:"death_historical"`
	PolityID      *uuid.UUID            `json:"polity_id"`
	Aliases       []PersonAliasInput    `json:"aliases"`
	Sources       []TimelineSourceInput `json:"sources"`
	Source        string                `json:"source"`
	Tags          []string              `json:"tags"`
	ChangeSummary string                `json:"change_summary"`
	IsPublic      *bool                 `json:"is_public"`
}

// CreateTimelinePerson godoc
// @Summary 创建时间线人物
// @Description 创建一个公共时间线人物条目（支持习惯称呼及名、字、谥号别名）。
// @Tags timeline
// @Accept json
// @Produce json
// @Param input body CreatePersonInput true "人物输入"
// @Success 201 {object} TimelinePersonResponse
// @Failure 400 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/persons [post]
func CreateTimelinePerson(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, ok := currentTimelineUser(c)
		if !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
			return
		}
		if !checkTimelineWriteRateLimit(c, userID) {
			return
		}

		var input CreatePersonInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		name := strings.TrimSpace(input.Name)
		if name == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请填写人物习惯称呼"})
			return
		}

		sourcesJSON, _, srcErr := normalizeTimelineSources(input.Sources, input.Source)
		if srcErr != nil && len(input.Sources) > 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": srcErr.Error()})
			return
		}
		if len(sourcesJSON) == 0 {
			sourcesJSON = []byte("[]")
		}

		person := model.TimelinePerson{
			UserID:          userID,
			Name:            name,
			Bio:             strings.TrimSpace(input.Bio),
			PolityID:        input.PolityID,
			SourcesJSON:     sourcesJSON,
			Tags:            pq.StringArray(input.Tags),
			IsPublic:        true,
			ProtectionLevel: "open",
		}

		if hdB, tB, err := parseHistoricalOrLegacyDate(input.BirthHist, input.BirthDate, false); err == nil && hdB != nil {
			person.BirthDate = &tB
			y := hdB.Year
			k := timelinecore.ComputeSortKey(*hdB)
			person.BirthYear = &y
			person.BirthMonth = hdB.Month
			person.BirthDay = hdB.Day
			person.BirthPrecision = hdB.Precision
			person.BirthCirca = hdB.Circa
			person.BirthCalendarText = hdB.CalendarText
			person.BirthSortKey = &k
		} else if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "出生时间格式无效：" + err.Error()})
			return
		}

		if hdD, tD, err := parseHistoricalOrLegacyDate(input.DeathHist, input.DeathDate, false); err == nil && hdD != nil {
			person.DeathDate = &tD
			y := hdD.Year
			k := timelinecore.ComputeSortKey(*hdD)
			person.DeathYear = &y
			person.DeathMonth = hdD.Month
			person.DeathDay = hdD.Day
			person.DeathPrecision = hdD.Precision
			person.DeathCirca = hdD.Circa
			person.DeathCalendarText = hdD.CalendarText
			person.DeathSortKey = &k
		} else if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "去世时间格式无效：" + err.Error()})
			return
		}

		if err := db.Create(&person).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create person"})
			return
		}

		savePersonAliases(db, person.ID, input.Aliases, false)
		db.Preload("User").First(&person, person.ID)
		_ = recordEntityRevision(db, "person", person.ID, person.Name, userID, "create", "创建人物词条", person.SourcesJSON, person, "", "", nil, nil)
		c.JSON(http.StatusCreated, gin.H{"data": timelinePersonFromModel(person)})
	}
}

// UpdateTimelinePerson godoc
// @Summary 更新时间线人物
// @Description 已登录用户均可直接协作编辑未受保护的公共人物资料及别名，并记录修改原因。
// @Tags timeline
// @Accept json
// @Produce json
// @Param id path string true "人物 UUID"
// @Param input body CreatePersonInput true "人物输入"
// @Success 200 {object} TimelinePersonResponse
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/persons/{id} [put]
func UpdateTimelinePerson(db *gorm.DB) gin.HandlerFunc {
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
		var person model.TimelinePerson
		if err := db.First(&person, "id = ?", id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "Person not found"})
			return
		}
		if person.RedirectTo != nil {
			c.JSON(http.StatusConflict, gin.H{"error": "该人物词条已合并，请前往目标词条编辑"})
			return
		}
		if !enforceProtectionLock(c, person.ProtectionLevel, role) {
			return
		}

		var input CreatePersonInput
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		updates := map[string]interface{}{
			"name":      strings.TrimSpace(input.Name),
			"bio":       strings.TrimSpace(input.Bio),
			"polity_id": input.PolityID,
			"tags":      pq.StringArray(input.Tags),
			"is_public": true,
		}
		if sourcesJSON, _, err := normalizeTimelineSources(input.Sources, input.Source); err == nil {
			updates["sources_json"] = sourcesJSON
		}

		if hdB, tB, err := parseHistoricalOrLegacyDate(input.BirthHist, input.BirthDate, false); err == nil && hdB != nil {
			updates["birth_date"] = &tB
			y := hdB.Year
			k := timelinecore.ComputeSortKey(*hdB)
			updates["birth_year"] = &y
			updates["birth_month"] = hdB.Month
			updates["birth_day"] = hdB.Day
			updates["birth_precision"] = hdB.Precision
			updates["birth_circa"] = hdB.Circa
			updates["birth_calendar_text"] = hdB.CalendarText
			updates["birth_sort_key"] = &k
		} else if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "出生时间格式无效：" + err.Error()})
			return
		} else {
			updates["birth_date"] = nil
			updates["birth_year"] = nil
			updates["birth_month"] = nil
			updates["birth_day"] = nil
			updates["birth_precision"] = ""
			updates["birth_circa"] = false
			updates["birth_calendar_text"] = ""
			updates["birth_sort_key"] = nil
		}

		if hdD, tD, err := parseHistoricalOrLegacyDate(input.DeathHist, input.DeathDate, false); err == nil && hdD != nil {
			updates["death_date"] = &tD
			y := hdD.Year
			k := timelinecore.ComputeSortKey(*hdD)
			updates["death_year"] = &y
			updates["death_month"] = hdD.Month
			updates["death_day"] = hdD.Day
			updates["death_precision"] = hdD.Precision
			updates["death_circa"] = hdD.Circa
			updates["death_calendar_text"] = hdD.CalendarText
			updates["death_sort_key"] = &k
		} else if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "去世时间格式无效：" + err.Error()})
			return
		} else {
			updates["death_date"] = nil
			updates["death_year"] = nil
			updates["death_month"] = nil
			updates["death_day"] = nil
			updates["death_precision"] = ""
			updates["death_circa"] = false
			updates["death_calendar_text"] = ""
			updates["death_sort_key"] = nil
		}

		if err := db.Model(&person).Updates(updates).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update person"})
			return
		}
		if input.Aliases != nil {
			savePersonAliases(db, person.ID, input.Aliases, true)
		}

		changeSummary := strings.TrimSpace(input.ChangeSummary)
		if changeSummary == "" {
			changeSummary = "更新人物资料"
		}
		db.Preload("User").First(&person, person.ID)
		if db.Migrator().HasTable(&model.TimelinePersonAlias{}) {
			_ = db.Where("person_id = ?", person.ID).Find(&person.Aliases).Error
		}
		_ = recordEntityRevision(db, "person", person.ID, person.Name, userID, "edit", changeSummary, person.SourcesJSON, person, "", "", nil, nil)
		c.JSON(http.StatusOK, gin.H{"data": timelinePersonFromModel(person)})
	}
}

// DeleteTimelinePerson godoc
// @Summary 删除时间线人物
// @Description 管理员或版主可以软删除人物及其地点轨迹。
// @Tags timeline
// @Produce json
// @Param id path string true "人物 UUID"
// @Success 200 {object} MessageResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/persons/{id} [delete]
func DeleteTimelinePerson(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		var person model.TimelinePerson
		if err := db.First(&person, "id = ?", id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "Person not found"})
			return
		}
		_, role, ok := currentTimelineUser(c)
		if !ok || !canEditTimelineProtected(role) {
			c.JSON(http.StatusForbidden, gin.H{"error": "公共词条仅限管理员或版主删除，如有重复请提交合并建议"})
			return
		}
		db.Where("person_id = ?", id).Delete(&model.PersonLocation{})
		db.Delete(&person)
		c.JSON(http.StatusOK, gin.H{"message": "Person deleted"})
	}
}

func savePersonAliases(db *gorm.DB, personID uuid.UUID, aliases []PersonAliasInput, replace bool) {
	if !db.Migrator().HasTable(&model.TimelinePersonAlias{}) {
		return
	}
	if replace {
		_ = db.Where("person_id = ?", personID).Delete(&model.TimelinePersonAlias{}).Error
	}
	seen := map[string]bool{}
	for _, a := range aliases {
		val := strings.TrimSpace(a.Alias)
		if val == "" || seen[strings.ToLower(val)] {
			continue
		}
		seen[strings.ToLower(val)] = true
		typ := strings.TrimSpace(a.AliasType)
		if typ == "" {
			typ = "other"
		}
		_ = db.Create(&model.TimelinePersonAlias{
			PersonID:  personID,
			Alias:     val,
			AliasType: typ,
		}).Error
	}
}
