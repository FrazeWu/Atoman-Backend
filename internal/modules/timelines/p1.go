package timelines

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"atoman/internal/model"
)

func sanitizeJSONArray(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(`[]`)
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return json.RawMessage(`[]`)
	}
	b, err := json.Marshal(arr)
	if err != nil {
		return json.RawMessage(`[]`)
	}
	return b
}

func wouldCreateCycle(parentByID map[uuid.UUID]uuid.UUID, nodeID, candidateParentID uuid.UUID) bool {
	if candidateParentID == nodeID {
		return true
	}
	cur := candidateParentID
	visited := map[uuid.UUID]bool{nodeID: true}
	for cur != uuid.Nil {
		if visited[cur] {
			return true
		}
		visited[cur] = true
		next, ok := parentByID[cur]
		if !ok {
			return false
		}
		cur = next
	}
	return false
}

func (s *Service) checkParentCycle(boardID, nodeID, candidateParentID uuid.UUID) error {
	var rows []struct {
		ID           uuid.UUID
		ParentNodeID *uuid.UUID
	}
	_ = s.db.Model(&TimelineBoardNode{}).Select("id, parent_node_id").Where("board_id = ?", boardID).Scan(&rows).Error
	m := make(map[uuid.UUID]uuid.UUID, len(rows))
	for _, r := range rows {
		if r.ParentNodeID != nil {
			m[r.ID] = *r.ParentNodeID
		}
	}
	if wouldCreateCycle(m, nodeID, candidateParentID) {
		return fmt.Errorf("%w: 父子层级不能形成环路", ErrBadInput)
	}
	return nil
}

func (s *Service) checkAnchorCycle(boardID, nodeID, candidateAnchorID uuid.UUID) error {
	var rows []struct {
		ID           uuid.UUID
		AnchorNodeID *uuid.UUID
	}
	_ = s.db.Model(&TimelineBoardNode{}).Select("id, anchor_node_id").Where("board_id = ?", boardID).Scan(&rows).Error
	m := make(map[uuid.UUID]uuid.UUID, len(rows))
	for _, r := range rows {
		if r.AnchorNodeID != nil {
			m[r.ID] = *r.AnchorNodeID
		}
	}
	if wouldCreateCycle(m, nodeID, candidateAnchorID) {
		return fmt.Errorf("%w: 相对时间锚点不能形成环路", ErrBadInput)
	}
	return nil
}

func shiftTimePointDays(axisMode string, cfg CalendarConfig, raw json.RawMessage, offsetDays int) (json.RawMessage, bool) {
	if len(raw) == 0 || string(raw) == "{}" || string(raw) == "null" {
		return nil, false
	}
	var tp TimePoint
	if err := json.Unmarshal(raw, &tp); err != nil {
		return nil, false
	}
	if axisMode == AxisSequence {
		base := 0.0
		if tp.Seq != nil {
			base = *tp.Seq
		}
		next := base + float64(offsetDays)
		tp.Seq = &next
		b, _ := json.Marshal(tp)
		return b, true
	}
	if tp.Year == nil {
		return nil, false
	}
	y := *tp.Year
	m := 1
	if tp.Month != nil && *tp.Month >= 1 {
		m = *tp.Month
	}
	d := 1
	if tp.Day != nil && *tp.Day >= 1 {
		d = *tp.Day
	}
	if axisMode == AxisGregorian || axisMode == AxisDatetime {
		astro := y
		if y < 0 {
			astro = y + 1
		}
		t := time.Date(astro, time.Month(m), d, 0, 0, 0, 0, time.UTC).AddDate(0, 0, offsetDays)
		ny := t.Year()
		if ny <= 0 {
			ny--
		}
		nm := int(t.Month())
		nd := t.Day()
		tp.Year = &ny
		tp.Month = &nm
		tp.Day = &nd
		b, _ := json.Marshal(tp)
		return b, true
	}
	// Custom calendar day shift
	months := cfg.MonthsForYear(y)
	totalDays := d + offsetDays
	for totalDays > months[minInt(m-1, len(months)-1)].Days {
		totalDays -= months[minInt(m-1, len(months)-1)].Days
		m++
		if m > len(months) {
			y++
			if !cfg.HasYearZero && y == 0 {
				y = 1
			}
			m = 1
			months = cfg.MonthsForYear(y)
		}
	}
	for totalDays < 1 {
		m--
		if m < 1 {
			y--
			if !cfg.HasYearZero && y == 0 {
				y = -1
			}
			months = cfg.MonthsForYear(y)
			m = len(months)
		}
		totalDays += months[m-1].Days
	}
	tp.Year = &y
	tp.Month = &m
	tp.Day = &totalDays
	b, _ := json.Marshal(tp)
	return b, true
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// recomputeAnchoredNodes cascades start_value updates down the anchor tree (BFS, max depth safe).
func (s *Service) recomputeAnchoredNodes(board TimelineBoard, cfg CalendarConfig) {
	var nodes []TimelineBoardNode
	if err := s.db.Where("board_id = ?", board.ID).Find(&nodes).Error; err != nil {
		return
	}
	byID := make(map[uuid.UUID]*TimelineBoardNode, len(nodes))
	children := map[uuid.UUID][]uuid.UUID{}
	for i := range nodes {
		byID[nodes[i].ID] = &nodes[i]
		if nodes[i].AnchorNodeID != nil && *nodes[i].AnchorNodeID != uuid.Nil {
			children[*nodes[i].AnchorNodeID] = append(children[*nodes[i].AnchorNodeID], nodes[i].ID)
		}
	}
	queue := make([]uuid.UUID, 0, len(nodes))
	for _, n := range nodes {
		if n.AnchorNodeID == nil && len(children[n.ID]) > 0 {
			queue = append(queue, n.ID)
		}
	}
	visited := map[uuid.UUID]bool{}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if visited[pid] {
			continue
		}
		visited[pid] = true
		parent := byID[pid]
		for _, cid := range children[pid] {
			child := byID[cid]
			if child == nil || parent == nil {
				continue
			}
			if shifted, ok := shiftTimePointDays(board.AxisMode, cfg, parent.StartValue, child.AnchorOffsetDays); ok {
				sk := ComputeSortKey(board.AxisMode, cfg, shifted)
				child.StartValue = shifted
				child.StartSortKey = sk
				_ = s.db.Model(&TimelineBoardNode{}).Where("id = ?", child.ID).Updates(map[string]any{
					"start_value":    shifted,
					"start_sort_key": sk,
					"scheduled":      true,
				}).Error
			}
			queue = append(queue, cid)
		}
	}
}

// --- Markwhen-style quick text import ---

var (
	reQuickHeading = regexp.MustCompile(`^#{1,3}\s+(.+)$`)
	reQuickTag     = regexp.MustCompile(`#([^\s#]+)`)
	reQuickDated   = regexp.MustCompile(`^(-?\d{1,5})(?:[-/.](\d{1,2})(?:[-/.](\d{1,2}))?)?(?:\s+(\d{1,2}):(\d{1,2}))?(?:\s*[-–~]\s*(-?\d{1,5})(?:[-/.](\d{1,2})(?:[-/.](\d{1,2}))?)?)?\s*[:：]\s*(.+)$`)
	reQuickBullet  = regexp.MustCompile(`^[-*]\s+(.+)$`)
)

type quickImportResult struct {
	CreatedLanes int `json:"created_lanes"`
	CreatedNodes int `json:"created_nodes"`
}

func (s *Service) QuickImportText(boardID, userID uuid.UUID, text string) (quickImportResult, error) {
	board, err := s.loadBoardForOwner(boardID, userID)
	if err != nil {
		return quickImportResult{}, err
	}
	cfg, _ := ParseCalendarConfig(board.AxisMode, board.CalendarConfig)
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")

	var existingLanes []TimelineBoardLane
	_ = s.db.Where("board_id = ?", boardID).Order("sort_order ASC").Find(&existingLanes).Error
	laneByTitle := map[string]uuid.UUID{}
	maxLaneOrder := 0
	for _, l := range existingLanes {
		laneByTitle[strings.ToLower(strings.TrimSpace(l.Title))] = l.ID
		if l.SortOrder > maxLaneOrder {
			maxLaneOrder = l.SortOrder
		}
	}

	var maxNodeOrder int
	_ = s.db.Model(&TimelineBoardNode{}).Select("COALESCE(MAX(sort_order), 0)").Where("board_id = ?", boardID).Scan(&maxNodeOrder).Error
	seqCounter := float64(maxNodeOrder)

	res := quickImportResult{}
	var activeLaneID *uuid.UUID
	var lastNodeID *uuid.UUID
	palette := []string{"#2563eb", "#7c3aed", "#0d9488", "#d97706", "#dc2626", "#db2777"}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		for _, rawLine := range lines {
			trimmed := strings.TrimSpace(rawLine)
			if trimmed == "" {
				continue
			}
			if m := reQuickHeading.FindStringSubmatch(trimmed); m != nil {
				title := strings.TrimSpace(m[1])
				key := strings.ToLower(title)
				if id, ok := laneByTitle[key]; ok {
					lid := id
					activeLaneID = &lid
				} else {
					maxLaneOrder++
					nl := TimelineBoardLane{
						ID:        uuid.New(),
						BoardID:   boardID,
						Title:     title,
						Color:     palette[(maxLaneOrder-1)%len(palette)],
						SortOrder: maxLaneOrder,
					}
					if err := tx.Create(&nl).Error; err != nil {
						return err
					}
					laneByTitle[key] = nl.ID
					lid := nl.ID
					activeLaneID = &lid
					res.CreatedLanes++
				}
				lastNodeID = nil
				continue
			}

			// Indented continuation line appends to previous node body
			if lastNodeID != nil && (strings.HasPrefix(rawLine, "  ") || strings.HasPrefix(rawLine, "\t")) && !reQuickDated.MatchString(trimmed) {
				var cur TimelineBoardNode
				if err := tx.First(&cur, "id = ?", *lastNodeID).Error; err == nil {
					nextBody := strings.TrimSpace(cur.Body + "\n" + trimmed)
					_ = tx.Model(&TimelineBoardNode{}).Where("id = ?", cur.ID).Update("body", nextBody).Error
				}
				continue
			}

			extractTags := func(input string) (string, json.RawMessage) {
				matches := reQuickTag.FindAllStringSubmatch(input, -1)
				tags := make([]string, 0, len(matches))
				for _, tm := range matches {
					tags = append(tags, tm[1])
				}
				clean := strings.TrimSpace(reQuickTag.ReplaceAllString(input, ""))
				tb, _ := json.Marshal(tags)
				return clean, sanitizeStringSliceJSON(tb)
			}

			if m := reQuickDated.FindStringSubmatch(trimmed); m != nil {
				maxNodeOrder++
				y, _ := strconv.Atoi(m[1])
				tp := TimePoint{Year: &y}
				if m[2] != "" {
					mv, _ := strconv.Atoi(m[2])
					tp.Month = &mv
				}
				if m[3] != "" {
					dv, _ := strconv.Atoi(m[3])
					tp.Day = &dv
				}
				if m[4] != "" {
					hv, _ := strconv.Atoi(m[4])
					tp.Hour = &hv
				}
				if m[5] != "" {
					mnv, _ := strconv.Atoi(m[5])
					tp.Minute = &mnv
				}
				startRaw, _ := json.Marshal(tp)
				var endRaw json.RawMessage
				nodeKind := NodeEvent
				if m[6] != "" {
					ey, _ := strconv.Atoi(m[6])
					etp := TimePoint{Year: &ey}
					if m[7] != "" {
						em, _ := strconv.Atoi(m[7])
						etp.Month = &em
					}
					if m[8] != "" {
						ed, _ := strconv.Atoi(m[8])
						etp.Day = &ed
					}
					endRaw, _ = json.Marshal(etp)
					nodeKind = NodeSpan
				}
				title, tags := extractTags(m[9])
				if title == "" {
					continue
				}
				n := TimelineBoardNode{
					ID:             uuid.New(),
					BoardID:        boardID,
					LaneID:         activeLaneID,
					NodeKind:       nodeKind,
					Title:          title,
					Scheduled:      true,
					StartValue:     startRaw,
					EndValue:       endRaw,
					StartSortKey:   ComputeSortKey(board.AxisMode, cfg, startRaw),
					EndSortKey:     ComputeSortKey(board.AxisMode, cfg, endRaw),
					SortOrder:      maxNodeOrder,
					NarrativeOrder: maxNodeOrder,
					Tags:           tags,
					Sources:        json.RawMessage(`[]`),
					CustomFields:   json.RawMessage(`{}`),
				}
				if err := tx.Create(&n).Error; err != nil {
					return err
				}
				nid := n.ID
				lastNodeID = &nid
				res.CreatedNodes++
				continue
			}

			// Bullet or plain line
			candidate := trimmed
			if m := reQuickBullet.FindStringSubmatch(trimmed); m != nil {
				candidate = m[1]
			}
			title, tags := extractTags(candidate)
			if title == "" {
				continue
			}
			maxNodeOrder++
			seqCounter++
			seq := seqCounter
			startRaw := json.RawMessage(`{}`)
			scheduled := false
			if board.AxisMode == AxisSequence {
				startRaw, _ = json.Marshal(TimePoint{Seq: &seq})
				scheduled = true
			}
			n := TimelineBoardNode{
				ID:             uuid.New(),
				BoardID:        boardID,
				LaneID:         activeLaneID,
				NodeKind:       NodeEvent,
				Title:          title,
				Scheduled:      scheduled,
				StartValue:     startRaw,
				StartSortKey:   ComputeSortKey(board.AxisMode, cfg, startRaw),
				SortOrder:      maxNodeOrder,
				NarrativeOrder: maxNodeOrder,
				Tags:           tags,
				Sources:        json.RawMessage(`[]`),
				CustomFields:   json.RawMessage(`{}`),
			}
			if err := tx.Create(&n).Error; err != nil {
				return err
			}
			nid := n.ID
			lastNodeID = &nid
			res.CreatedNodes++
		}
		return nil
	})
	if err != nil {
		return quickImportResult{}, err
	}
	touchBoard(s.db, boardID)
	return res, nil
}

// --- Clone public History Chronicle Collection into a personal Timeline Board ---

func (s *Service) CreateBoardFromHistoryCollection(userID, collectionID uuid.UUID) (BoardDetailDTO, error) {
	var col model.TimelineCollection
	if err := s.db.First(&col, "id = ?", collectionID).Error; err != nil {
		return BoardDetailDTO{}, ErrNotFound
	}
	var tracks []model.TimelineCollectionTrack
	_ = s.db.Where("collection_id = ?", col.ID).Order("sort_order ASC, created_at ASC").Find(&tracks).Error

	cfg := DefaultGregorianCalendar()
	cfgBytes, _ := json.Marshal(cfg)
	newBoard := TimelineBoard{
		ID:                uuid.New(),
		UserID:            userID,
		Title:             col.Title,
		Description:       fallbackString(strings.TrimSpace(col.Summary), strings.TrimSpace(col.Subtitle)),
		TemplateKey:       "history_person",
		AxisMode:          AxisGregorian,
		SecondaryCalendar: SecondaryChinese,
		Timezone:          "Asia/Shanghai",
		CalendarConfig:    cfgBytes,
		Visibility:        VisibilityPrivate,
		Tags:              json.RawMessage(`["纪年导入"]`),
		TagColors:         json.RawMessage(`{"纪年导入":"#7c3aed"}`),
		FieldDefs:         json.RawMessage(`[]`),
		SavedViews:        json.RawMessage(`[]`),
	}

	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&newBoard).Error; err != nil {
			return err
		}
		order := 0
		for ti, tr := range tracks {
			lane := TimelineBoardLane{
				ID:        uuid.New(),
				BoardID:   newBoard.ID,
				Title:     tr.Title,
				Color:     fallbackString(strings.TrimSpace(tr.ColorHex), "#2563eb"),
				SortOrder: ti + 1,
			}
			if err := tx.Create(&lane).Error; err != nil {
				return err
			}
			var items []model.TimelineCollectionItem
			_ = tx.Where("track_id = ?", tr.ID).Order("sort_order ASC").Find(&items).Error
			evIDs := make([]uuid.UUID, 0, len(items))
			for _, it := range items {
				evIDs = append(evIDs, it.EventID)
			}
			if len(evIDs) == 0 {
				continue
			}
			var evs []model.TimelineEvent
			_ = tx.Where("id IN ? AND is_public = ?", evIDs, true).Find(&evs).Error
			evMap := map[uuid.UUID]model.TimelineEvent{}
			for _, e := range evs {
				evMap[e.ID] = e
			}
			for _, it := range items {
				ev, ok := evMap[it.EventID]
				if !ok {
					continue
				}
				order++
				tp := TimePoint{Season: ev.StartSeason, Circa: ev.StartCirca}
				if ev.StartYear != 0 {
					y := ev.StartYear
					tp.Year = &y
				}
				tp.Month = ev.StartMonth
				tp.Day = ev.StartDay
				startRaw, _ := json.Marshal(tp)
				var endRaw json.RawMessage
				kind := NodeEvent
				if ev.EndYear != nil && *ev.EndYear != 0 {
					etp := TimePoint{Year: ev.EndYear, Month: ev.EndMonth, Day: ev.EndDay, Season: ev.EndSeason, Circa: ev.EndCirca}
					endRaw, _ = json.Marshal(etp)
					kind = NodeSpan
				}
				body := strings.TrimSpace(ev.Description)
				if it.CuratorNote != "" {
					body = strings.TrimSpace(body + "\n\n" + it.CuratorNote)
				}
				srcs := json.RawMessage(`[]`)
				if strings.TrimSpace(ev.Source) != "" {
					b, _ := json.Marshal([]SourceItem{{Title: ev.Source}})
					srcs = b
				}
				lid := lane.ID
				node := TimelineBoardNode{
					ID:             uuid.New(),
					BoardID:        newBoard.ID,
					LaneID:         &lid,
					NodeKind:       kind,
					Title:          ev.Title,
					Body:           body,
					Scheduled:      tp.Year != nil,
					StartValue:     startRaw,
					EndValue:       endRaw,
					StartSortKey:   ComputeSortKey(AxisGregorian, cfg, startRaw),
					EndSortKey:     ComputeSortKey(AxisGregorian, cfg, endRaw),
					SortOrder:      order,
					NarrativeOrder: order,
					Tags:           json.RawMessage(`[]`),
					Sources:        srcs,
					CustomFields:   json.RawMessage(`{}`),
				}
				if err := tx.Create(&node).Error; err != nil {
					return err
				}
				link := TimelineBoardLink{
					ID:         uuid.New(),
					BoardID:    newBoard.ID,
					NodeID:     node.ID,
					TargetKind: "history_event",
					TargetID:   ev.ID.String(),
					Title:      ev.Title,
					Subtitle:   ev.Location,
					URL:        "/history?event=" + ev.ID.String(),
				}
				_ = tx.Create(&link).Error
			}
		}
		return nil
	})
	if err != nil {
		return BoardDetailDTO{}, err
	}
	return s.GetBoardDetail(newBoard.ID, userID, "")
}

// --- HTTP Handlers for P1 ---

func quickImportHandler(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		boardID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "时间线 ID 无效"})
			return
		}
		var in struct {
			Text string `json:"text"`
		}
		if err := c.ShouldBindJSON(&in); err != nil || strings.TrimSpace(in.Text) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请粘贴要导入的文本内容"})
			return
		}
		res, err := s.QuickImportText(boardID, viewerUUID(c), in.Text)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"data": res})
	}
}

func fromHistoryCollectionHandler(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid := viewerUUID(c)
		if uid == uuid.Nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
			return
		}
		colID, err := uuid.Parse(c.Param("collectionId"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "专题 ID 无效"})
			return
		}
		detail, err := s.CreateBoardFromHistoryCollection(uid, colID)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"data": detail})
	}
}

func createEntityHandler(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		boardID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "时间线 ID 无效"})
			return
		}
		if _, err := s.loadBoardForOwner(boardID, viewerUUID(c)); err != nil {
			writeServiceError(c, err)
			return
		}
		var in struct {
			Kind        string `json:"kind"`
			Name        string `json:"name"`
			Description string `json:"description"`
			Color       string `json:"color"`
		}
		if err := c.ShouldBindJSON(&in); err != nil || strings.TrimSpace(in.Name) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请填写实体名称"})
			return
		}
		kind := strings.TrimSpace(strings.ToLower(in.Kind))
		if !ValidEntityKinds[kind] {
			kind = "person"
		}
		ent := TimelineBoardEntity{
			ID:          uuid.New(),
			BoardID:     boardID,
			Kind:        kind,
			Name:        strings.TrimSpace(in.Name),
			Description: strings.TrimSpace(in.Description),
			Color:       fallbackString(strings.TrimSpace(in.Color), "#2563eb"),
		}
		if err := s.db.Create(&ent).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, boardID)
		c.JSON(http.StatusCreated, gin.H{"data": ent})
	}
}

func updateEntityHandler(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		entID, err := uuid.Parse(c.Param("entityId"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "实体 ID 无效"})
			return
		}
		var ent TimelineBoardEntity
		if err := s.db.First(&ent, "id = ?", entID).Error; err != nil {
			writeServiceError(c, ErrNotFound)
			return
		}
		if _, err := s.loadBoardForOwner(ent.BoardID, viewerUUID(c)); err != nil {
			writeServiceError(c, err)
			return
		}
		var in struct {
			Kind        *string `json:"kind"`
			Name        *string `json:"name"`
			Description *string `json:"description"`
			Color       *string `json:"color"`
		}
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
			return
		}
		if in.Kind != nil && ValidEntityKinds[strings.TrimSpace(*in.Kind)] {
			ent.Kind = strings.TrimSpace(*in.Kind)
		}
		if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
			ent.Name = strings.TrimSpace(*in.Name)
		}
		if in.Description != nil {
			ent.Description = strings.TrimSpace(*in.Description)
		}
		if in.Color != nil && strings.TrimSpace(*in.Color) != "" {
			ent.Color = strings.TrimSpace(*in.Color)
		}
		if err := s.db.Save(&ent).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, ent.BoardID)
		c.JSON(http.StatusOK, gin.H{"data": ent})
	}
}

func deleteEntityHandler(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		entID, err := uuid.Parse(c.Param("entityId"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "实体 ID 无效"})
			return
		}
		var ent TimelineBoardEntity
		if err := s.db.First(&ent, "id = ?", entID).Error; err != nil {
			writeServiceError(c, ErrNotFound)
			return
		}
		if _, err := s.loadBoardForOwner(ent.BoardID, viewerUUID(c)); err != nil {
			writeServiceError(c, err)
			return
		}
		if err := s.db.Delete(&ent).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, ent.BoardID)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}

func bindNodeEntityHandler(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		nodeID, err := uuid.Parse(c.Param("nodeId"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "节点 ID 无效"})
			return
		}
		var node TimelineBoardNode
		if err := s.db.First(&node, "id = ?", nodeID).Error; err != nil {
			writeServiceError(c, ErrNotFound)
			return
		}
		if _, err := s.loadBoardForOwner(node.BoardID, viewerUUID(c)); err != nil {
			writeServiceError(c, err)
			return
		}
		var in struct {
			EntityID uuid.UUID `json:"entity_id"`
			Role     string    `json:"role"`
		}
		if err := c.ShouldBindJSON(&in); err != nil || in.EntityID == uuid.Nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请选择实体"})
			return
		}
		var ent TimelineBoardEntity
		if err := s.db.First(&ent, "id = ? AND board_id = ?", in.EntityID, node.BoardID).Error; err != nil {
			writeServiceError(c, ErrNotFound)
			return
		}
		var existing TimelineBoardNodeEntity
		if err := s.db.First(&existing, "node_id = ? AND entity_id = ?", node.ID, ent.ID).Error; err == nil {
			existing.Role = strings.TrimSpace(in.Role)
			_ = s.db.Save(&existing).Error
			c.JSON(http.StatusOK, gin.H{"data": existing})
			return
		}
		binding := TimelineBoardNodeEntity{
			ID:       uuid.New(),
			BoardID:  node.BoardID,
			NodeID:   node.ID,
			EntityID: ent.ID,
			Role:     strings.TrimSpace(in.Role),
		}
		if err := s.db.Create(&binding).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, node.BoardID)
		c.JSON(http.StatusCreated, gin.H{"data": binding})
	}
}

func deleteNodeEntityHandler(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		bid, err := uuid.Parse(c.Param("bindingId"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "绑定 ID 无效"})
			return
		}
		var b TimelineBoardNodeEntity
		if err := s.db.First(&b, "id = ?", bid).Error; err != nil {
			writeServiceError(c, ErrNotFound)
			return
		}
		if _, err := s.loadBoardForOwner(b.BoardID, viewerUUID(c)); err != nil {
			writeServiceError(c, err)
			return
		}
		if err := s.db.Delete(&b).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, b.BoardID)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}
