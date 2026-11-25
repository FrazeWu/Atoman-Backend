package handlers

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"

	"atoman/internal/model"
	timelinecore "atoman/internal/timeline"
)

const maxImportItemsPerBatch = 200

type ImportPackagePayload struct {
	Title       string                 `json:"title"`
	Format      string                 `json:"format"` // json / csv
	CSVText     string                 `json:"csv_text,omitempty"`
	Places      []ImportPlaceItem      `json:"places"`
	Polities    []ImportPolityItem     `json:"polities"`
	Persons     []ImportPersonItem     `json:"persons"`
	Events      []ImportEventItem      `json:"events"`
	Relations   []ImportRelationItem   `json:"relations"`
	Resolutions map[string]string      `json:"resolutions,omitempty"` // key -> skip / supplement / create_new
}

type ImportPlaceItem struct {
	Key             string                `json:"key"`
	CanonicalName   string                `json:"canonical_name"`
	ModernName      string                `json:"modern_name"`
	ModernAdminPath string                `json:"modern_admin_path"`
	PlaceType       string                `json:"place_type"`
	Latitude        float64               `json:"latitude"`
	Longitude       float64               `json:"longitude"`
	Sources         []TimelineSourceInput `json:"sources"`
}

type ImportPolityItem struct {
	Key        string                `json:"key"`
	Name       string                `json:"name"`
	PolityType string                `json:"polity_type"`
	StartYear  int                   `json:"start_year"`
	EndYear    int                   `json:"end_year"`
	ColorHex   string                `json:"color_hex"`
	Sources    []TimelineSourceInput `json:"sources"`
}

type ImportPersonItem struct {
	Key       string                `json:"key"`
	Name      string                `json:"name"`
	Bio       string                `json:"bio"`
	BirthYear *int                  `json:"birth_year"`
	DeathYear *int                  `json:"death_year"`
	Aliases   []string              `json:"aliases"`
	Tags      []string              `json:"tags"`
	Sources   []TimelineSourceInput `json:"sources"`
}

type ImportEventItem struct {
	Key          string                `json:"key"`
	Title        string                `json:"title"`
	Description  string                `json:"description"`
	Content      string                `json:"content"`
	StartYear    int                   `json:"start_year"`
	StartMonth   *int                  `json:"start_month"`
	StartDay     *int                  `json:"start_day"`
	StartSeason  string                `json:"start_season"`
	Circa        bool                  `json:"circa"`
	CalendarText string                `json:"calendar_text"`
	EndYear      *int                  `json:"end_year"`
	Category     string                `json:"category"`
	Location     string                `json:"location"`
	PlaceKey     string                `json:"place_key"`
	PolityKey    string                `json:"polity_key"`
	Latitude     *float64              `json:"latitude"`
	Longitude    *float64              `json:"longitude"`
	PersonKeys   []string              `json:"person_keys"`
	Tags         []string              `json:"tags"`
	Sources      []TimelineSourceInput `json:"sources"`
}

type ImportRelationItem struct {
	SourceKey    string                `json:"source_key"`
	TargetKey    string                `json:"target_key"`
	RelationType string                `json:"relation_type"`
	Description  string                `json:"description"`
	Sources      []TimelineSourceInput `json:"sources"`
}

type ImportValidationWarning struct {
	Kind      string `json:"kind"` // person_reuse / place_reuse / event_duplicate
	Key       string `json:"key"`
	InputName string `json:"input_name"`
	MatchID   string `json:"match_id"`
	MatchName string `json:"match_name"`
	MatchNote string `json:"match_note"`
}

func parseCSVEventsIntoPackage(raw string) ([]ImportEventItem, []string) {
	r := csv.NewReader(strings.NewReader(strings.TrimSpace(raw)))
	records, err := r.ReadAll()
	if err != nil || len(records) < 2 {
		return nil, []string{"CSV 格式至少需要表头行和 1 条数据行"}
	}
	header := map[string]int{}
	for idx, col := range records[0] {
		header[strings.ToLower(strings.TrimSpace(col))] = idx
	}
	getCol := func(row []string, name string) string {
		if i, ok := header[name]; ok && i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}
	items := make([]ImportEventItem, 0, len(records)-1)
	errs := []string{}
	for rowIdx, row := range records[1:] {
		title := getCol(row, "title")
		yearStr := getCol(row, "start_year")
		srcTitle := getCol(row, "source")
		if srcTitle == "" {
			srcTitle = getCol(row, "source_title")
		}
		year, yErr := strconv.Atoi(yearStr)
		if title == "" || yErr != nil || year == 0 {
			errs = append(errs, fmt.Sprintf("第 %d 行：标题或公元前/后年份无效（不能为 0）", rowIdx+2))
			continue
		}
		var latPtr, lngPtr *float64
		if latV, err := strconv.ParseFloat(getCol(row, "latitude"), 64); err == nil {
			latPtr = &latV
		}
		if lngV, err := strconv.ParseFloat(getCol(row, "longitude"), 64); err == nil {
			lngPtr = &lngV
		}
		var monthPtr *int
		if mV, err := strconv.Atoi(getCol(row, "start_month")); err == nil && mV >= 1 && mV <= 12 {
			monthPtr = &mV
		}
		var sources []TimelineSourceInput
		if srcTitle != "" {
			sources = append(sources, TimelineSourceInput{Title: srcTitle, SourceType: "classical"})
		}
		items = append(items, ImportEventItem{
			Key:         fmt.Sprintf("csv-%d", rowIdx+1),
			Title:       title,
			Description: getCol(row, "description"),
			StartYear:   year,
			StartMonth:  monthPtr,
			Category:    getCol(row, "category"),
			Location:    getCol(row, "location"),
			Latitude:    latPtr,
			Longitude:   lngPtr,
			Sources:     sources,
		})
	}
	return items, errs
}

func validateImportPackage(db *gorm.DB, pkg *ImportPackagePayload) ([]string, []ImportValidationWarning, map[string]uuid.UUID, map[string]uuid.UUID) {
	errs := []string{}
	warnings := []ImportValidationWarning{}
	reusedPersons := map[string]uuid.UUID{}
	reusedPlaces := map[string]uuid.UUID{}

	if strings.TrimSpace(pkg.CSVText) != "" && len(pkg.Events) == 0 {
		csvEvs, csvErrs := parseCSVEventsIntoPackage(pkg.CSVText)
		errs = append(errs, csvErrs...)
		pkg.Events = csvEvs
	}

	totalItems := len(pkg.Places) + len(pkg.Polities) + len(pkg.Persons) + len(pkg.Events)
	if totalItems == 0 {
		errs = append(errs, "导入数据包不能为空")
	}
	if totalItems > maxImportItemsPerBatch {
		errs = append(errs, fmt.Sprintf("单批最多支持 %d 条词条，当前为 %d 条", maxImportItemsPerBatch, totalItems))
	}

	// Validate persons & match against aliases
	for i, per := range pkg.Persons {
		if strings.TrimSpace(per.Name) == "" {
			errs = append(errs, fmt.Sprintf("第 %d 条人物缺少名称", i+1))
		}
		if (per.BirthYear != nil && *per.BirthYear == 0) || (per.DeathYear != nil && *per.DeathYear == 0) {
			errs = append(errs, fmt.Sprintf("人物「%s」生卒年份不能为 0", per.Name))
		}
		if len(per.Sources) == 0 {
			errs = append(errs, fmt.Sprintf("人物「%s」缺少必填史料出处", per.Name))
		}
		var existing model.TimelinePerson
		if err := db.Where("LOWER(name) = LOWER(?) AND redirect_to IS NULL", strings.TrimSpace(per.Name)).First(&existing).Error; err == nil {
			key := per.Key
			if key == "" {
				key = per.Name
			}
			reusedPersons[key] = existing.ID
			warnings = append(warnings, ImportValidationWarning{
				Kind: "person_reuse", Key: key, InputName: per.Name, MatchID: existing.ID.String(), MatchName: existing.Name, MatchNote: "同名公共人物直接关联复用",
			})
		} else if db.Migrator().HasTable(&model.TimelinePersonAlias{}) {
			candidates := append([]string{per.Name}, per.Aliases...)
			for _, cand := range candidates {
				var al model.TimelinePersonAlias
				if err := db.Where("LOWER(alias) = LOWER(?)", strings.TrimSpace(cand)).First(&al).Error; err == nil {
					if err := db.First(&existing, "id = ?", al.PersonID).Error; err == nil {
						key := per.Key
						if key == "" {
							key = per.Name
						}
						reusedPersons[key] = existing.ID
						warnings = append(warnings, ImportValidationWarning{
							Kind: "person_reuse", Key: key, InputName: cand, MatchID: existing.ID.String(), MatchName: existing.Name, MatchNote: "通过别名「" + cand + "」自动命中公共人物",
						})
						break
					}
				}
			}
		}
	}

	// Validate places & match existing gazetteer
	for i, pl := range pkg.Places {
		if strings.TrimSpace(pl.CanonicalName) == "" || strings.TrimSpace(pl.ModernName) == "" {
			errs = append(errs, fmt.Sprintf("第 %d 条地名缺少古地名或今地名", i+1))
		}
		if len(pl.Sources) == 0 {
			errs = append(errs, fmt.Sprintf("地名「%s」缺少必填史料出处", pl.CanonicalName))
		}
		var existing model.TimelinePlace
		if err := db.Where("LOWER(canonical_name) = LOWER(?) AND redirect_to IS NULL", strings.TrimSpace(pl.CanonicalName)).First(&existing).Error; err == nil {
			key := pl.Key
			if key == "" {
				key = pl.CanonicalName
			}
			reusedPlaces[key] = existing.ID
			warnings = append(warnings, ImportValidationWarning{
				Kind: "place_reuse", Key: key, InputName: pl.CanonicalName, MatchID: existing.ID.String(), MatchName: existing.CanonicalName + " · 今" + existing.ModernName, MatchNote: "命中公共地名库，将复用既有坐标",
			})
		}
	}

	// Validate events & check duplicates
	for i, ev := range pkg.Events {
		if strings.TrimSpace(ev.Title) == "" {
			errs = append(errs, fmt.Sprintf("第 %d 条事件缺少标题", i+1))
		}
		if ev.StartYear == 0 || (ev.EndYear != nil && *ev.EndYear == 0) {
			errs = append(errs, fmt.Sprintf("事件「%s」年份不能为公元 0 年", ev.Title))
		}
		if len(ev.Sources) == 0 {
			errs = append(errs, fmt.Sprintf("事件「%s」缺少必填史料出处", ev.Title))
		}
		if _, ok := timelinecore.NormalizeCategory(ev.Category); !ok {
			errs = append(errs, fmt.Sprintf("事件「%s」分类无效（%s）", ev.Title, ev.Category))
		}
		var dup model.TimelineEvent
		if err := db.Where("LOWER(title) = LOWER(?) AND start_year BETWEEN ? AND ? AND redirect_to IS NULL", strings.TrimSpace(ev.Title), ev.StartYear-1, ev.StartYear+1).First(&dup).Error; err == nil {
			key := ev.Key
			if key == "" {
				key = fmt.Sprintf("ev-%d", i+1)
			}
			warnings = append(warnings, ImportValidationWarning{
				Kind: "event_duplicate", Key: key, InputName: ev.Title, MatchID: dup.ID.String(), MatchName: dup.Title, MatchNote: fmt.Sprintf("库内 %s 已有同名事件，可选择跳过、增量补充或仍新建", timelinecore.FormatYearCN(dup.StartYear)),
			})
		}
	}

	return errs, warnings, reusedPersons, reusedPlaces
}

// ValidateTimelineImport godoc
// @Summary 批量导入预检（事件、人物、轨迹与地名）
// @Tags timeline
// @Accept json
// @Produce json
// @Param input body ImportPackagePayload true "导入数据包"
// @Success 200 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/import/validate [post]
func ValidateTimelineImport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		_, _, ok := currentTimelineUser(c)
		if !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
			return
		}
		var pkg ImportPackagePayload
		if err := c.ShouldBindJSON(&pkg); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		errs, warnings, _, _ := validateImportPackage(db, &pkg)
		c.JSON(http.StatusOK, gin.H{
			"data": gin.H{
				"valid":         len(errs) == 0,
				"errors":        errs,
				"warnings":      warnings,
				"parsed_events": pkg.Events,
				"counts": gin.H{
					"places":   len(pkg.Places),
					"polities": len(pkg.Polities),
					"persons":  len(pkg.Persons),
					"events":   len(pkg.Events),
				},
			},
		})
	}
}

// CommitTimelineImport godoc
// @Summary 执行批量导入写入公共时间线
// @Tags timeline
// @Accept json
// @Produce json
// @Param input body ImportPackagePayload true "导入数据包与消重策略"
// @Success 201 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/import/commit [post]
func CommitTimelineImport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, ok := currentTimelineUser(c)
		if !ok || !checkTimelineWriteRateLimit(c, userID) {
			return
		}
		var pkg ImportPackagePayload
		if err := c.ShouldBindJSON(&pkg); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		errs, _, reusedPersons, reusedPlaces := validateImportPackage(db, &pkg)
		if len(errs) > 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": strings.Join(errs, "；"), "errors": errs})
			return
		}

		batchID := uuid.New()
		createdIDs := map[string][]uuid.UUID{"places": {}, "polities": {}, "persons": {}, "events": {}, "relations": {}}
		supplementCount := 0
		skipCount := 0

		err := db.Transaction(func(tx *gorm.DB) error {
			placeByKey := map[string]uuid.UUID{}
			for k, id := range reusedPlaces {
				placeByKey[k] = id
			}
			for _, pl := range pkg.Places {
				key := pl.Key
				if key == "" {
					key = pl.CanonicalName
				}
				if _, reused := placeByKey[key]; reused {
					continue
				}
				srcJSON, _, _ := normalizeTimelineSources(pl.Sources, "")
				item := model.TimelinePlace{
					UserID: userID, CanonicalName: strings.TrimSpace(pl.CanonicalName), ModernName: strings.TrimSpace(pl.ModernName),
					ModernAdminPath: strings.TrimSpace(pl.ModernAdminPath), PlaceType: strings.TrimSpace(pl.PlaceType),
					Latitude: pl.Latitude, Longitude: pl.Longitude, SourcesJSON: srcJSON, ProtectionLevel: "open", ImportBatchID: &batchID,
				}
				if item.PlaceType == "" {
					item.PlaceType = "settlement"
				}
				if err := tx.Create(&item).Error; err != nil {
					return err
				}
				syncPointGeomIfPostGIS(tx, "timeline_places", "geom", item.ID, &item.Latitude, &item.Longitude)
				placeByKey[key] = item.ID
				createdIDs["places"] = append(createdIDs["places"], item.ID)
			}

			polityByKey := map[string]uuid.UUID{}
			for _, pol := range pkg.Polities {
				srcJSON, _, _ := normalizeTimelineSources(pol.Sources, "")
				color := pol.ColorHex
				if color == "" {
					color = "#5b4b8a"
				}
				item := model.TimelinePolity{
					UserID: userID, Name: strings.TrimSpace(pol.Name), PolityType: pol.PolityType,
					StartYear: pol.StartYear, EndYear: pol.EndYear, ColorHex: color, SourcesJSON: srcJSON,
					ProtectionLevel: "open", ImportBatchID: &batchID,
				}
				if err := tx.Create(&item).Error; err != nil {
					return err
				}
				key := pol.Key
				if key == "" {
					key = pol.Name
				}
				polityByKey[key] = item.ID
				createdIDs["polities"] = append(createdIDs["polities"], item.ID)
			}

			personByKey := map[string]uuid.UUID{}
			for k, id := range reusedPersons {
				personByKey[k] = id
			}
			for _, per := range pkg.Persons {
				key := per.Key
				if key == "" {
					key = per.Name
				}
				if _, reused := personByKey[key]; reused {
					continue
				}
				srcJSON, _, _ := normalizeTimelineSources(per.Sources, "")
				item := model.TimelinePerson{
					UserID: userID, Name: strings.TrimSpace(per.Name), Bio: strings.TrimSpace(per.Bio),
					BirthYear: per.BirthYear, DeathYear: per.DeathYear, SourcesJSON: srcJSON, Tags: pq.StringArray(per.Tags),
					IsPublic: true, ProtectionLevel: "open", ImportBatchID: &batchID,
				}
				if err := tx.Create(&item).Error; err != nil {
					return err
				}
				for _, al := range per.Aliases {
					if t := strings.TrimSpace(al); t != "" {
						_ = tx.Create(&model.TimelinePersonAlias{PersonID: item.ID, Alias: t, AliasType: "other"}).Error
					}
				}
				personByKey[key] = item.ID
				createdIDs["persons"] = append(createdIDs["persons"], item.ID)
			}

			eventByKey := map[string]uuid.UUID{}
			for idx, ev := range pkg.Events {
				key := ev.Key
				if key == "" {
					key = fmt.Sprintf("ev-%d", idx+1)
				}
				resolution := pkg.Resolutions[key]
				var dup model.TimelineEvent
				hasDup := tx.Where("LOWER(title) = LOWER(?) AND start_year BETWEEN ? AND ? AND redirect_to IS NULL", strings.TrimSpace(ev.Title), ev.StartYear-1, ev.StartYear+1).First(&dup).Error == nil
				if hasDup && resolution == "skip" {
					eventByKey[key] = dup.ID
					skipCount++
					continue
				}
				srcJSON, legacySrc, _ := normalizeTimelineSources(ev.Sources, "")
				if hasDup && (resolution == "" || resolution == "supplement") {
					// Append new sources into existing event
					var oldSrcs []TimelineSourceInput
					_ = json.Unmarshal(dup.SourcesJSON, &oldSrcs)
					mergedSrcs := append(oldSrcs, ev.Sources...)
					mergedJSON, mergedLegacy, _ := normalizeTimelineSources(mergedSrcs, "")
					_ = tx.Model(&dup).Updates(map[string]any{"sources_json": mergedJSON, "source": mergedLegacy}).Error
					eventByKey[key] = dup.ID
					supplementCount++
					continue
				}

				hd := timelinecore.HistoricalDate{Year: ev.StartYear, Month: ev.StartMonth, Day: ev.StartDay, Season: ev.StartSeason, Circa: ev.Circa, CalendarText: ev.CalendarText}
				_ = hd.Normalize()
				cat, _ := timelinecore.NormalizeCategory(ev.Category)
				loc := strings.TrimSpace(ev.Location)
				if loc == "" {
					loc = "详见史料记录"
				}
				var plIDPtr *uuid.UUID
				if pid, ok := placeByKey[ev.PlaceKey]; ok {
					plIDPtr = &pid
				}
				var polIDPtr *uuid.UUID
				if polID, ok := polityByKey[ev.PolityKey]; ok {
					polIDPtr = &polID
				}
				item := model.TimelineEvent{
					UserID: userID, Title: strings.TrimSpace(ev.Title), Description: strings.TrimSpace(ev.Description),
					Content: ev.Content, EventDate: hd.ToLegacyTime(), StartYear: hd.Year, StartMonth: hd.Month,
					StartDay: hd.Day, StartSeason: hd.Season, StartPrecision: hd.Precision, StartCirca: hd.Circa,
					StartCalendarText: hd.CalendarText, StartSortKey: timelinecore.ComputeSortKey(hd),
					Location: loc, PlaceID: plIDPtr, PolityID: polIDPtr, Latitude: ev.Latitude, Longitude: ev.Longitude,
					Source: legacySrc, SourcesJSON: srcJSON, Category: cat, Tags: pq.StringArray(ev.Tags),
					IsPublic: true, ProtectionLevel: "open", ImportBatchID: &batchID,
				}
				if err := tx.Create(&item).Error; err != nil {
					return err
				}
				syncPointGeomIfPostGIS(tx, "timeline_events", "geom", item.ID, item.Latitude, item.Longitude)
				for _, pk := range ev.PersonKeys {
					if pid, ok := personByKey[pk]; ok {
						_ = tx.Create(&model.TimelineEventParticipant{EventID: item.ID, ParticipantKind: "person", ParticipantID: pid, Role: "参与方"}).Error
					}
				}
				eventByKey[key] = item.ID
				createdIDs["events"] = append(createdIDs["events"], item.ID)
			}

			for _, rel := range pkg.Relations {
				sID, sOk := eventByKey[rel.SourceKey]
				tID, tOk := eventByKey[rel.TargetKey]
				if !sOk || !tOk || sID == tID {
					continue
				}
				srcJSON, _, _ := normalizeTimelineSources(rel.Sources, "批量导入关系")
				rt := rel.RelationType
				if rt == "" {
					rt = "causes"
				}
				item := model.TimelineEventRelation{
					UserID: userID, SourceEventID: sID, TargetEventID: tID, RelationType: rt, Description: rel.Description, SourcesJSON: srcJSON,
				}
				if err := tx.Create(&item).Error; err == nil {
					createdIDs["relations"] = append(createdIDs["relations"], item.ID)
				}
			}

			summaryBytes, _ := json.Marshal(gin.H{
				"created_events": len(createdIDs["events"]), "supplemented": supplementCount,
				"skipped": skipCount, "created_persons": len(createdIDs["persons"]),
				"created_places": len(createdIDs["places"]),
			})
			idsBytes, _ := json.Marshal(createdIDs)
			batchTitle := strings.TrimSpace(pkg.Title)
			if batchTitle == "" {
				batchTitle = fmt.Sprintf("批量导入 %d 条事件与关联资料", len(pkg.Events))
			}
			format := pkg.Format
			if format == "" {
				format = "json"
			}
			batch := model.TimelineImportBatch{
				Base: model.Base{ID: batchID}, UserID: userID, Title: batchTitle, Format: format, Status: "committed",
				SummaryJSON: summaryBytes, CreatedIDsJSON: idsBytes,
			}
			if err := tx.Create(&batch).Error; err != nil {
				return err
			}
			batchSrc, _ := json.Marshal([]TimelineSourceInput{{Title: batchTitle, SourceType: "import"}})
			_ = recordEntityRevision(tx, "import", batch.ID, batch.Title, userID, "import", "批量导入并提交公共时间线", batchSrc, batch, "", "", nil, &batchID)
			return nil
		})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "写入批量导入失败：" + err.Error()})
			return
		}

		c.JSON(http.StatusCreated, gin.H{
			"data": gin.H{
				"batch_id":     batchID,
				"created_ids":  createdIDs,
				"supplemented": supplementCount,
				"skipped":      skipCount,
			},
		})
	}
}

// ListTimelineImportBatches godoc
// @Summary 获取历史导入批次列表
// @Tags timeline
// @Produce json
// @Success 200 {object} TimelineDataResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/import/batches [get]
func ListTimelineImportBatches(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var batches []model.TimelineImportBatch
		_ = db.Preload("User").Order("created_at DESC").Limit(30).Find(&batches).Error
		c.JSON(http.StatusOK, gin.H{"data": batches})
	}
}

// RollbackTimelineImportBatch godoc
// @Summary 一键整批回退导入数据
// @Tags timeline
// @Produce json
// @Param id path string true "导入批次 UUID"
// @Success 200 {object} MessageResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/timeline/import/batches/{id}/rollback [post]
func RollbackTimelineImportBatch(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, role, ok := currentTimelineUser(c)
		if !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
			return
		}
		var batch model.TimelineImportBatch
		if err := db.First(&batch, "id = ?", c.Param("id")).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到该导入批次"})
			return
		}
		if batch.UserID != userID && !canEditTimelineProtected(role) {
			c.JSON(http.StatusForbidden, gin.H{"error": "仅导入者本人或管理员可整批撤销该批次"})
			return
		}
		if batch.Status == "rolled_back" {
			c.JSON(http.StatusConflict, gin.H{"error": "该批次已撤销"})
			return
		}

		var created map[string][]uuid.UUID
		_ = json.Unmarshal(batch.CreatedIDsJSON, &created)
		err := db.Transaction(func(tx *gorm.DB) error {
			if ids := created["relations"]; len(ids) > 0 {
				_ = tx.Where("id IN ?", ids).Delete(&model.TimelineEventRelation{}).Error
			}
			if ids := created["events"]; len(ids) > 0 {
				_ = tx.Where("id IN ?", ids).Delete(&model.TimelineEvent{}).Error
			}
			if ids := created["persons"]; len(ids) > 0 {
				_ = tx.Where("id IN ?", ids).Delete(&model.TimelinePerson{}).Error
			}
			if ids := created["polities"]; len(ids) > 0 {
				_ = tx.Where("id IN ?", ids).Delete(&model.TimelinePolity{}).Error
			}
			if ids := created["places"]; len(ids) > 0 {
				_ = tx.Where("id IN ?", ids).Delete(&model.TimelinePlace{}).Error
			}
			now := time.Now()
			return tx.Model(&batch).Updates(map[string]any{
				"status":         "rolled_back",
				"rolled_back_at": now,
				"rolled_back_by": userID,
			}).Error
		})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "撤销导入批次失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "已撤销整批导入条目"})
	}
}

// ExportTimelineData godoc
// @Summary 开放导出公开历史时间线数据（支持 json / csv / geojson）
// @Tags timeline
// @Produce json
// @Param format query string false "导出格式 json / csv / geojson"
// @Param year_start query int false "起始年份"
// @Param year_end query int false "结束年份"
// @Success 200
// @Router /api/v1/timeline/export [get]
func ExportTimelineData(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		format := strings.TrimSpace(strings.ToLower(c.DefaultQuery("format", "json")))
		var ysPtr, yePtr *int
		if y, err := strconv.Atoi(strings.TrimSpace(c.Query("year_start"))); err == nil && y != 0 {
			ysPtr = &y
		}
		if y, err := strconv.Atoi(strings.TrimSpace(c.Query("year_end"))); err == nil && y != 0 {
			yePtr = &y
		}
		minK, maxK := timelinecore.YearRangeToSortKeys(ysPtr, yePtr)

		q := db.Model(&model.TimelineEvent{}).Where("is_public = ? AND redirect_to IS NULL", true)
		if minK != nil {
			q = q.Where("start_sort_key >= ?", *minK)
		}
		if maxK != nil {
			q = q.Where("start_sort_key <= ?", *maxK)
		}
		var events []model.TimelineEvent
		_ = q.Order("start_sort_key ASC").Limit(500).Find(&events).Error

		switch format {
		case "csv":
			var buf strings.Builder
			w := csv.NewWriter(&buf)
			_ = w.Write([]string{"title", "start_year", "start_month", "category", "location", "latitude", "longitude", "source", "description"})
			for _, ev := range events {
				mStr, latStr, lngStr := "", "", ""
				if ev.StartMonth != nil {
					mStr = strconv.Itoa(*ev.StartMonth)
				}
				if ev.Latitude != nil {
					latStr = strconv.FormatFloat(*ev.Latitude, 'f', 5, 64)
				}
				if ev.Longitude != nil {
					lngStr = strconv.FormatFloat(*ev.Longitude, 'f', 5, 64)
				}
				_ = w.Write([]string{ev.Title, strconv.Itoa(ev.StartYear), mStr, ev.Category, ev.Location, latStr, lngStr, ev.Source, ev.Description})
			}
			w.Flush()
			c.Header("Content-Disposition", `attachment; filename="atoman-timeline-export.csv"`)
			c.Data(http.StatusOK, "text/csv; charset=utf-8", []byte(buf.String()))
		case "geojson":
			features := make([]gin.H, 0)
			for _, ev := range events {
				if ev.Latitude == nil || ev.Longitude == nil {
					continue
				}
				features = append(features, gin.H{
					"type": "Feature",
					"properties": gin.H{
						"id":          ev.ID,
						"title":       ev.Title,
						"start_year":  ev.StartYear,
						"category":    ev.Category,
						"location":    ev.Location,
						"source":      ev.Source,
						"description": ev.Description,
					},
					"geometry": gin.H{
						"type":        "Point",
						"coordinates": []float64{*ev.Longitude, *ev.Latitude},
					},
				})
			}
			c.Header("Content-Disposition", `attachment; filename="atoman-timeline-export.geojson"`)
			c.JSON(http.StatusOK, gin.H{"type": "FeatureCollection", "features": features})
		default:
			c.JSON(http.StatusOK, gin.H{"data": gin.H{"events": timelineEventsFromModels(events)}})
		}
	}
}
