package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"atoman/internal/model"
	timelinecore "atoman/internal/timeline"
)

type eraConversionItemDTO struct {
	InputYear    int                        `json:"input_year"`
	Year         int                        `json:"year"`
	YearLabel    string                     `json:"year_label"`
	GanZhi       string                     `json:"ganzhi"`
	Matches      []string                   `json:"matches"`
	MatchDetails []timelinecore.RegnalMatch `json:"match_details,omitempty"`
	MatchedBy    string                     `json:"matched_by,omitempty"`
}

func regnalMatchLabels(matches []timelinecore.RegnalMatch) []string {
	labels := make([]string, 0, len(matches))
	for _, m := range matches {
		if strings.TrimSpace(m.Label) != "" {
			labels = append(labels, m.Label)
		}
	}
	return labels
}

func toEraConversionItemDTOs(items []timelinecore.EraConversionResult) []eraConversionItemDTO {
	out := make([]eraConversionItemDTO, 0, len(items))
	for _, item := range items {
		out = append(out, eraConversionItemDTO{
			InputYear:    item.Year,
			Year:         item.Year,
			YearLabel:    item.YearLabel,
			GanZhi:       item.GanZhi,
			Matches:      regnalMatchLabels(item.Matches),
			MatchDetails: item.Matches,
			MatchedBy:    item.MatchedBy,
		})
	}
	return out
}

// ConvertTimelineEra godoc
// @Summary 历法、诸侯纪年与干支纪年换算
// @Tags timeline
// @Produce json
// @Param query query string false "纪年原文或年份（如：鲁僖公二十八年 或 -632）"
// @Param year query int false "直接传入公元年份"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/tools/era-convert [get]
func ConvertTimelineEra() gin.HandlerFunc {
	return func(c *gin.Context) {
		query := strings.TrimSpace(c.Query("query"))
		if yRaw := strings.TrimSpace(c.Query("year")); yRaw != "" && query == "" {
			if y, err := strconv.Atoi(yRaw); err == nil {
				if y == 0 {
					c.JSON(http.StatusBadRequest, gin.H{"error": "历史纪年不存在公元 0 年，公元前 1 年后紧接公元 1 年"})
					return
				}
				c.JSON(http.StatusOK, gin.H{"data": toEraConversionItemDTOs([]timelinecore.EraConversionResult{timelinecore.LookupYearRegnalInfo(y)})})
				return
			}
		}
		if query == "" {
			query = "-632"
		}
		hits, err := timelinecore.ResolveRegnalQuery(query)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": toEraConversionItemDTOs(hits)})
	}
}

// GetTimelineYearCrossSection godoc
// @Summary 同代历史横切面：查看指定年份的同期事件、在世人物及年龄、各政权都城
// @Tags timeline
// @Produce json
// @Param year query int false "目标年份（默认 -632）"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/tools/year-cross-section [get]
func GetTimelineYearCrossSection(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		year := -632
		if y, err := strconv.Atoi(strings.TrimSpace(c.Query("year"))); err == nil && y != 0 {
			year = y
		}

		// Events within ±3 years around target year
		yMin, yMax := resolveYearWindowRange(year, 3)
		minK, maxK := timelinecore.YearRangeToSortKeys(&yMin, &yMax)
		var nearbyEvents []model.TimelineEvent
		if minK != nil && maxK != nil {
			_ = db.Where("is_public = ? AND redirect_to IS NULL AND start_sort_key BETWEEN ? AND ?", true, *minK, *maxK).
				Order("start_sort_key ASC").Limit(30).Find(&nearbyEvents).Error
		}

		// Alive historical figures at `year` with exact age
		type alivePersonDTO struct {
			ID        uuid.UUID `json:"id"`
			Name      string    `json:"name"`
			Age       *int      `json:"age,omitempty"`
			BirthYear *int      `json:"birth_year,omitempty"`
			DeathYear *int      `json:"death_year,omitempty"`
			Bio       string    `json:"bio"`
		}
		var persons []model.TimelinePerson
		_ = db.Where("is_public = ? AND redirect_to IS NULL AND birth_year IS NOT NULL AND birth_year <= ? AND (death_year IS NULL OR death_year >= ?)", true, year, year).
			Order("birth_year ASC").Limit(40).Find(&persons).Error
		alive := make([]alivePersonDTO, 0, len(persons))
		for _, p := range persons {
			var agePtr *int
			if p.BirthYear != nil {
				if age, ok := timelinecore.AgeAtYear(*p.BirthYear, year); ok {
					agePtr = &age
				}
			}
			alive = append(alive, alivePersonDTO{
				ID:        p.ID,
				Name:      p.Name,
				Age:       agePtr,
				BirthYear: p.BirthYear,
				DeathYear: p.DeathYear,
				Bio:       p.Bio,
			})
		}

		// Active polities at `year`
		var activePolities []model.TimelinePolity
		if db.Migrator().HasTable(&model.TimelinePolity{}) {
			_ = db.Where("redirect_to IS NULL AND start_year <= ? AND end_year >= ?", year, year).
				Order("start_year ASC").Find(&activePolities).Error
		}

		regnal := timelinecore.LookupYearRegnalInfo(year)
		c.JSON(http.StatusOK, gin.H{
			"data": gin.H{
				"year":            year,
				"year_label":      timelinecore.FormatYearCN(year),
				"ganzhi":          regnal.GanZhi,
				"regnal_notes":    regnalMatchLabels(regnal.Matches),
				"regnal_details":  regnal.Matches,
				"events":          timelineEventsFromModels(nearbyEvents),
				"alive_persons":   alive,
				"active_polities": activePolities,
			},
		})
	}
}

// GetTimelinePersonGraph godoc
// @Summary 获取历史人物交游关系网图谱数据
// @Tags timeline
// @Produce json
// @Param person_id query string false "中心人物 UUID（留空返回精选人物网络）"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/tools/person-graph [get]
func GetTimelinePersonGraph(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		centerIDStr := strings.TrimSpace(c.Query("person_id"))
		var centerID uuid.UUID
		if id, err := uuid.Parse(centerIDStr); err == nil {
			centerID = id
		}

		var persons []model.TimelinePerson
		_ = db.Where("is_public = ? AND redirect_to IS NULL", true).Order("name ASC").Limit(30).Find(&persons).Error
		personByID := map[uuid.UUID]model.TimelinePerson{}
		for _, p := range persons {
			personByID[p.ID] = p
		}
		if centerID == uuid.Nil && len(persons) > 0 {
			centerID = persons[0].ID
		}

		type graphNode struct {
			ID        string   `json:"id"`
			Name      string   `json:"name"`
			BirthYear *int     `json:"birth_year,omitempty"`
			DeathYear *int     `json:"death_year,omitempty"`
			PolityID  string   `json:"polity_id,omitempty"`
			Bio       string   `json:"bio,omitempty"`
			IsCenter  bool     `json:"is_center"`
		}
		type graphEdge struct {
			ID         string `json:"id"`
			Source     string `json:"source"`
			Target     string `json:"target"`
			Label      string `json:"label"`
			EventID    string `json:"event_id,omitempty"`
			RelationBy string `json:"relation_by"` // co_event / same_polity
		}

		edges := make([]graphEdge, 0)
		connectedIDs := map[uuid.UUID]bool{}
		if centerID != uuid.Nil {
			connectedIDs[centerID] = true
		}

		// Connect persons sharing events
		if db.Migrator().HasTable(&model.TimelineEventParticipant{}) {
			var parts []model.TimelineEventParticipant
			_ = db.Where("participant_kind = ?", "person").Find(&parts).Error
			byEvent := map[uuid.UUID][]model.TimelineEventParticipant{}
			for _, pt := range parts {
				byEvent[pt.EventID] = append(byEvent[pt.EventID], pt)
			}
			seenPair := map[string]bool{}
			for evID, evParts := range byEvent {
				if len(evParts) < 2 {
					continue
				}
				var ev model.TimelineEvent
				_ = db.Select("id, title, start_year").First(&ev, "id = ?", evID).Error
				for i := 0; i < len(evParts); i++ {
					for j := i + 1; j < len(evParts); j++ {
						a, b := evParts[i].ParticipantID, evParts[j].ParticipantID
						if a == b {
							continue
						}
						if centerID != uuid.Nil && a != centerID && b != centerID {
							continue
						}
						pairKey := a.String() + ":" + b.String()
						if a.String() > b.String() {
							pairKey = b.String() + ":" + a.String()
						}
						if seenPair[pairKey] {
							continue
						}
						seenPair[pairKey] = true
						connectedIDs[a] = true
						connectedIDs[b] = true
						edges = append(edges, graphEdge{
							ID:         "co-" + evID.String() + "-" + pairKey,
							Source:     a.String(),
							Target:     b.String(),
							Label:      "同历：" + ev.Title,
							EventID:    evID.String(),
							RelationBy: "co_event",
						})
					}
				}
			}
		}

		// Also link same-polity or close era contemporaries to center person if sparse
		if centerID != uuid.Nil {
			center, ok := personByID[centerID]
			if ok {
				for _, p := range persons {
					if p.ID == centerID || connectedIDs[p.ID] {
						continue
					}
					samePolity := center.PolityID != nil && p.PolityID != nil && *center.PolityID == *p.PolityID
					sameEra := center.BirthYear != nil && p.BirthYear != nil && absInt(*center.BirthYear-*p.BirthYear) <= 40
					if samePolity || (len(edges) < 5 && sameEra) {
						label := "同代人物"
						if samePolity {
							label = "同国君臣/人物"
						}
						connectedIDs[p.ID] = true
						edges = append(edges, graphEdge{
							ID:         "rel-" + centerID.String() + "-" + p.ID.String(),
							Source:     centerID.String(),
							Target:     p.ID.String(),
							Label:      label,
							RelationBy: "same_polity",
						})
					}
				}
			}
		}

		nodes := make([]graphNode, 0, len(connectedIDs))
		for id := range connectedIDs {
			if p, ok := personByID[id]; ok {
				polStr := ""
				if p.PolityID != nil {
					polStr = p.PolityID.String()
				}
				nodes = append(nodes, graphNode{
					ID:        p.ID.String(),
					Name:      p.Name,
					BirthYear: p.BirthYear,
					DeathYear: p.DeathYear,
					PolityID:  polStr,
					Bio:       p.Bio,
					IsCenter:  p.ID == centerID,
				})
			}
		}

		c.JSON(http.StatusOK, gin.H{
			"data": gin.H{
				"center_person_id": centerID,
				"nodes":            nodes,
				"edges":            edges,
			},
		})
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// GetTimelineBacklinks godoc
// @Summary 获取站内引用该时间线词条的反向链接列表
// @Tags timeline
// @Produce json
// @Param target_type query string true "引用资源类型 event / person / timeline_collection / timeline_place / timeline_polity"
// @Param target_id query string true "资源 UUID"
// @Success 200 {object} TimelineDataResponse
// @Router /api/v1/timeline/backlinks [get]
func GetTimelineBacklinks(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		targetType := strings.TrimSpace(c.Query("target_type"))
		targetID, err := uuid.Parse(strings.TrimSpace(c.Query("target_id")))
		if targetType == "" || err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请提供有效的引用类型与资源编号"})
			return
		}
		if !model.HasTableCached(db, &model.ContentReference{}) {
			c.JSON(http.StatusOK, gin.H{"data": []any{}})
			return
		}
		var refs []model.ContentReference
		if err := db.Where("target_type = ? AND target_id = ?", targetType, targetID).Order("created_at DESC").Limit(30).Find(&refs).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询站内引用失败"})
			return
		}

		type backlinkItem struct {
			ID         uuid.UUID `json:"id"`
			SourceType string    `json:"source_type"`
			SourceID   uuid.UUID `json:"source_id"`
			Title      string    `json:"title"`
			Module     string    `json:"module"`
			Path       string    `json:"path"`
			CreatedAt  any       `json:"created_at"`
		}
		hasContentEntries := model.HasTableCached(db, &model.ContentEntry{})
		hasShortNotes := model.HasTableCached(db, &model.ShortNote{})
		out := make([]backlinkItem, 0, len(refs))
		seen := map[string]bool{}
		for _, r := range refs {
			key := r.SourceType + ":" + r.SourceID.String()
			if seen[key] {
				continue
			}
			seen[key] = true
			item := backlinkItem{
				ID:         r.ID,
				SourceType: r.SourceType,
				SourceID:   r.SourceID,
				Title:      r.SourceType,
				CreatedAt:  r.CreatedAt,
			}
			visible := false
			switch r.SourceType {
			case "post":
				var entry model.ContentEntry
				var post model.Post
				if hasContentEntries && db.Select("title").First(&entry, "id = ? AND status = ? AND COALESCE(visibility, '') IN ('', 'public')", r.SourceID, "published").Error == nil {
					item.Title = entry.Title
					item.Module = "博客"
					item.Path = "/blog/post/" + r.SourceID.String()
					visible = true
				} else if db.Select("title").First(&post, "id = ? AND status = ? AND COALESCE(visibility, '') IN ('', 'public')", r.SourceID, "published").Error == nil {
					item.Title = post.Title
					item.Module = "博客"
					item.Path = "/blog/post/" + r.SourceID.String()
					visible = true
				}
			case "short_note":
				if hasShortNotes {
					var note model.ShortNote
					if db.Select("id").First(&note, "id = ?", r.SourceID).Error == nil {
						item.Title = "短记讨论"
						item.Module = "博客短记"
						item.Path = "/blog/posts/notes/" + r.SourceID.String()
						visible = true
					}
				}
			case "thread":
				var topic model.ForumTopic
				if db.Select("title").First(&topic, "id = ?", r.SourceID).Error == nil {
					item.Title = topic.Title
					item.Module = "论坛"
					item.Path = "/forum/topic/" + r.SourceID.String()
					visible = true
				}
			case "debate":
				var deb model.Debate
				if db.Select("title").First(&deb, "id = ? AND status IN ?", r.SourceID, []string{model.DebateStatusActive, model.DebateStatusArchived}).Error == nil {
					item.Title = deb.Title
					item.Module = "辩论"
					item.Path = "/debate/" + r.SourceID.String()
					visible = true
				}
			case "comment":
				item.Title = "评论讨论"
				item.Module = "评论"
				visible = true
			}
			if visible {
				out = append(out, item)
			}
		}
		c.JSON(http.StatusOK, gin.H{"data": out})
	}
}
