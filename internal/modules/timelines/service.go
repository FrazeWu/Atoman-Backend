package timelines

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"

	histtl "atoman/internal/timeline"
)

var (
	ErrNotFound  = errors.New("未找到该时间线")
	ErrForbidden = errors.New("无权访问或修改该时间线")
	ErrBadInput  = errors.New("请求参数无效")
)

type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service {
	return &Service{db: db}
}

func newShareToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Service) canRead(board TimelineBoard, viewerID uuid.UUID, shareToken string) bool {
	if board.Visibility == VisibilityPublic {
		return true
	}
	if viewerID != uuid.Nil && board.UserID == viewerID {
		return true
	}
	if board.Visibility == VisibilityUnlisted && board.ShareToken != "" && shareToken != "" && board.ShareToken == shareToken {
		return true
	}
	return false
}

func (s *Service) loadBoardForOwner(boardID, userID uuid.UUID) (TimelineBoard, error) {
	var board TimelineBoard
	if err := s.db.First(&board, "id = ?", boardID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return board, ErrNotFound
		}
		return board, err
	}
	if board.UserID != userID {
		return board, ErrForbidden
	}
	return board, nil
}

func (s *Service) loadBoardForRead(boardID, viewerID uuid.UUID, shareToken string) (TimelineBoard, error) {
	var board TimelineBoard
	if err := s.db.First(&board, "id = ?", boardID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return board, ErrNotFound
		}
		return board, err
	}
	if !s.canRead(board, viewerID, shareToken) {
		return board, ErrForbidden
	}
	return board, nil
}

type ListBoardsParams struct {
	Scope    string // mine | public
	Search   string
	AxisMode string
	ViewerID uuid.UUID
	Page     int
	Limit    int
}

func (s *Service) ListBoards(p ListBoardsParams) ([]BoardSummaryDTO, int64, error) {
	if p.Page < 1 {
		p.Page = 1
	}
	if p.Limit < 1 || p.Limit > 100 {
		p.Limit = 24
	}
	offset := (p.Page - 1) * p.Limit

	q := s.db.Model(&TimelineBoard{})
	switch p.Scope {
	case "mine":
		if p.ViewerID == uuid.Nil {
			return []BoardSummaryDTO{}, 0, nil
		}
		q = q.Where("user_id = ?", p.ViewerID)
	default:
		q = q.Where("visibility = ?", VisibilityPublic)
	}
	if axis := strings.TrimSpace(p.AxisMode); axis != "" {
		q = q.Where("axis_mode = ?", normalizeAxisMode(axis))
	}
	if search := strings.TrimSpace(strings.ToLower(p.Search)); search != "" {
		pat := "%" + escapeLike(search) + "%"
		q = q.Where("LOWER(title) LIKE ? ESCAPE '\\' OR LOWER(description) LIKE ? ESCAPE '\\'", pat, pat)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var boards []TimelineBoard
	if err := q.Order("updated_at DESC").Limit(p.Limit).Offset(offset).Find(&boards).Error; err != nil {
		return nil, 0, err
	}
	if len(boards) == 0 {
		return []BoardSummaryDTO{}, total, nil
	}

	boardIDs := make([]uuid.UUID, 0, len(boards))
	userIDs := make([]uuid.UUID, 0, len(boards))
	seenU := map[uuid.UUID]bool{}
	for i := range boards {
		boardIDs = append(boardIDs, boards[i].ID)
		if !seenU[boards[i].UserID] {
			seenU[boards[i].UserID] = true
			userIDs = append(userIDs, boards[i].UserID)
		}
		if boards[i].UserID != p.ViewerID {
			boards[i].ShareToken = ""
		}
	}

	laneCounts := map[uuid.UUID]int64{}
	var laneRows []struct {
		BoardID uuid.UUID
		Cnt     int64
	}
	_ = s.db.Model(&TimelineBoardLane{}).Select("board_id, COUNT(*) as cnt").Where("board_id IN ?", boardIDs).Group("board_id").Scan(&laneRows).Error
	for _, r := range laneRows {
		laneCounts[r.BoardID] = r.Cnt
	}

	nodeCounts := map[uuid.UUID]int64{}
	var nodeRows []struct {
		BoardID uuid.UUID
		Cnt     int64
	}
	_ = s.db.Model(&TimelineBoardNode{}).Select("board_id, COUNT(*) as cnt").Where("board_id IN ?", boardIDs).Group("board_id").Scan(&nodeRows).Error
	for _, r := range nodeRows {
		nodeCounts[r.BoardID] = r.Cnt
	}

	ownerNames := s.lookupUserNames(userIDs)
	out := make([]BoardSummaryDTO, 0, len(boards))
	for _, b := range boards {
		out = append(out, BoardSummaryDTO{
			TimelineBoard: b,
			OwnerName:     ownerNames[b.UserID],
			LaneCount:     laneCounts[b.ID],
			NodeCount:     nodeCounts[b.ID],
			IsOwner:       p.ViewerID != uuid.Nil && b.UserID == p.ViewerID,
		})
	}
	return out, total, nil
}

func (s *Service) lookupUserNames(ids []uuid.UUID) map[uuid.UUID]string {
	res := map[uuid.UUID]string{}
	if len(ids) == 0 {
		return res
	}
	var rows []struct {
		UUID     uuid.UUID `gorm:"column:uuid"`
		Username string    `gorm:"column:username"`
	}
	_ = s.db.Table("users").Select("uuid, username").Where("uuid IN ?", ids).Scan(&rows).Error
	for _, r := range rows {
		res[r.UUID] = r.Username
	}
	return res
}

type CreateBoardInput struct {
	Title             string          `json:"title"`
	Description       string          `json:"description"`
	TemplateKey       string          `json:"template_key"`
	AxisMode          string          `json:"axis_mode"`
	SecondaryCalendar string          `json:"secondary_calendar"`
	Timezone          string          `json:"timezone"`
	CalendarConfig    json.RawMessage `json:"calendar_config"`
	Visibility        string          `json:"visibility"`
	Tags              json.RawMessage `json:"tags"`
	TagColors         json.RawMessage `json:"tag_colors"`
}

func (s *Service) CreateBoard(userID uuid.UUID, in CreateBoardInput) (BoardDetailDTO, error) {
	tplKey := strings.TrimSpace(in.TemplateKey)
	if tplKey == "" {
		tplKey = "blank"
	}
	tpl, hasTpl := FindTemplate(tplKey)
	if !hasTpl {
		tpl, _ = FindTemplate("blank")
		tplKey = "blank"
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = tpl.Title
	}
	if title == "" {
		return BoardDetailDTO{}, fmt.Errorf("%w: 请填写时间线标题", ErrBadInput)
	}

	axisMode := tpl.AxisMode
	if strings.TrimSpace(in.AxisMode) != "" {
		axisMode = normalizeAxisMode(in.AxisMode)
	}
	secondary := tpl.SecondaryCalendar
	if strings.TrimSpace(in.SecondaryCalendar) != "" {
		secondary = normalizeSecondaryCalendar(in.SecondaryCalendar)
	}
	calRaw := in.CalendarConfig
	if len(calRaw) == 0 || string(calRaw) == "{}" || string(calRaw) == "null" {
		b, _ := json.Marshal(tpl.CalendarConfig)
		calRaw = b
	}
	calCfg, err := ParseCalendarConfig(axisMode, calRaw)
	if err != nil {
		return BoardDetailDTO{}, fmt.Errorf("%w: %v", ErrBadInput, err)
	}
	calBytes, _ := json.Marshal(calCfg)

	vis := normalizeVisibility(in.Visibility)
	token := ""
	if vis == VisibilityUnlisted {
		token = newShareToken()
	}
	tz := strings.TrimSpace(in.Timezone)
	if tz == "" {
		tz = "Asia/Shanghai"
	}

	board := TimelineBoard{
		ID:                uuid.New(),
		UserID:            userID,
		Title:             title,
		Description:       strings.TrimSpace(in.Description),
		TemplateKey:       tplKey,
		AxisMode:          axisMode,
		SecondaryCalendar: secondary,
		Timezone:          tz,
		CalendarConfig:    calBytes,
		Visibility:        vis,
		ShareToken:        token,
		Tags:              sanitizeStringSliceJSON(in.Tags),
		TagColors:         sanitizeTagColorsJSON(in.TagColors),
		FieldDefs:         json.RawMessage(`[]`),
		SavedViews:        json.RawMessage(`[]`),
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&board).Error; err != nil {
			return err
		}
		for i, l := range tpl.Lanes {
			lane := TimelineBoardLane{
				ID:        uuid.New(),
				BoardID:   board.ID,
				Title:     l.Title,
				Color:     l.Color,
				SortOrder: i + 1,
			}
			if err := tx.Create(&lane).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return BoardDetailDTO{}, err
	}
	return s.GetBoardDetail(board.ID, userID, board.ShareToken)
}

func (s *Service) GetBoardDetail(boardID, viewerID uuid.UUID, shareToken string) (BoardDetailDTO, error) {
	board, err := s.loadBoardForRead(boardID, viewerID, shareToken)
	if err != nil {
		return BoardDetailDTO{}, err
	}
	isOwner := viewerID != uuid.Nil && board.UserID == viewerID
	if !isOwner {
		board.ShareToken = ""
	}
	cfg, _ := ParseCalendarConfig(board.AxisMode, board.CalendarConfig)

	var lanes []TimelineBoardLane
	if err := s.db.Where("board_id = ?", board.ID).Order("sort_order ASC, created_at ASC").Find(&lanes).Error; err != nil {
		return BoardDetailDTO{}, err
	}
	var nodes []TimelineBoardNode
	if err := s.db.Where("board_id = ?", board.ID).Order("scheduled DESC, start_sort_key ASC NULLS LAST, sort_order ASC, created_at ASC").Find(&nodes).Error; err != nil {
		return BoardDetailDTO{}, err
	}
	for i := range nodes {
		EnrichNodeDisplay(board, cfg, &nodes[i])
	}
	var edges []TimelineBoardEdge
	if err := s.db.Where("board_id = ?", board.ID).Order("created_at ASC").Find(&edges).Error; err != nil {
		return BoardDetailDTO{}, err
	}
	var links []TimelineBoardLink
	if err := s.db.Where("board_id = ?", board.ID).Order("created_at ASC").Find(&links).Error; err != nil {
		return BoardDetailDTO{}, err
	}
	var entities []TimelineBoardEntity
	if err := s.db.Where("board_id = ?", board.ID).Order("created_at ASC").Find(&entities).Error; err != nil {
		return BoardDetailDTO{}, err
	}
	var nodeEntities []TimelineBoardNodeEntity
	if err := s.db.Where("board_id = ?", board.ID).Order("created_at ASC").Find(&nodeEntities).Error; err != nil {
		return BoardDetailDTO{}, err
	}
	names := s.lookupUserNames([]uuid.UUID{board.UserID})
	return BoardDetailDTO{
		Board:        board,
		OwnerName:    names[board.UserID],
		IsOwner:      isOwner,
		Lanes:        lanes,
		Nodes:        nodes,
		Edges:        edges,
		Links:        links,
		Entities:     entities,
		NodeEntities: nodeEntities,
	}, nil
}

type UpdateBoardInput struct {
	Title                *string         `json:"title"`
	Description          *string         `json:"description"`
	AxisMode             *string         `json:"axis_mode"`
	SecondaryCalendar    *string         `json:"secondary_calendar"`
	Timezone             *string         `json:"timezone"`
	CalendarConfig       json.RawMessage `json:"calendar_config"`
	Visibility           *string         `json:"visibility"`
	RegenerateShareToken bool            `json:"regenerate_share_token"`
	Tags                 json.RawMessage `json:"tags"`
	TagColors            json.RawMessage `json:"tag_colors"`
	FieldDefs            json.RawMessage `json:"field_defs"`
	SavedViews           json.RawMessage `json:"saved_views"`
}

func (s *Service) UpdateBoard(boardID, userID uuid.UUID, in UpdateBoardInput) (BoardDetailDTO, error) {
	board, err := s.loadBoardForOwner(boardID, userID)
	if err != nil {
		return BoardDetailDTO{}, err
	}
	recomputeSortKeys := false
	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
		if t == "" {
			return BoardDetailDTO{}, fmt.Errorf("%w: 标题不能为空", ErrBadInput)
		}
		board.Title = t
	}
	if in.Description != nil {
		board.Description = strings.TrimSpace(*in.Description)
	}
	if in.AxisMode != nil {
		next := normalizeAxisMode(*in.AxisMode)
		if next != board.AxisMode {
			board.AxisMode = next
			recomputeSortKeys = true
		}
	}
	if in.SecondaryCalendar != nil {
		board.SecondaryCalendar = normalizeSecondaryCalendar(*in.SecondaryCalendar)
	}
	if in.Timezone != nil && strings.TrimSpace(*in.Timezone) != "" {
		board.Timezone = strings.TrimSpace(*in.Timezone)
	}
	if len(in.CalendarConfig) > 0 && string(in.CalendarConfig) != "null" {
		cfg, err := ParseCalendarConfig(board.AxisMode, in.CalendarConfig)
		if err != nil {
			return BoardDetailDTO{}, fmt.Errorf("%w: %v", ErrBadInput, err)
		}
		b, _ := json.Marshal(cfg)
		board.CalendarConfig = b
		recomputeSortKeys = true
	}
	if in.Visibility != nil {
		board.Visibility = normalizeVisibility(*in.Visibility)
		if board.Visibility == VisibilityUnlisted && board.ShareToken == "" {
			board.ShareToken = newShareToken()
		}
	}
	if in.RegenerateShareToken {
		board.ShareToken = newShareToken()
	}
	if len(in.Tags) > 0 {
		board.Tags = sanitizeStringSliceJSON(in.Tags)
	}
	if len(in.TagColors) > 0 {
		board.TagColors = sanitizeTagColorsJSON(in.TagColors)
	}
	if len(in.FieldDefs) > 0 {
		board.FieldDefs = sanitizeJSONArray(in.FieldDefs)
	}
	if len(in.SavedViews) > 0 {
		board.SavedViews = sanitizeJSONArray(in.SavedViews)
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(&board).Error; err != nil {
			return err
		}
		if recomputeSortKeys {
			cfg, _ := ParseCalendarConfig(board.AxisMode, board.CalendarConfig)
			var nodes []TimelineBoardNode
			if err := tx.Where("board_id = ?", board.ID).Find(&nodes).Error; err != nil {
				return err
			}
			for _, n := range nodes {
				sk := ComputeSortKey(board.AxisMode, cfg, n.StartValue)
				ek := ComputeSortKey(board.AxisMode, cfg, n.EndValue)
				if err := tx.Model(&TimelineBoardNode{}).Where("id = ?", n.ID).Updates(map[string]any{
					"start_sort_key": sk,
					"end_sort_key":   ek,
				}).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return BoardDetailDTO{}, err
	}
	return s.GetBoardDetail(board.ID, userID, board.ShareToken)
}

func (s *Service) DeleteBoard(boardID, userID uuid.UUID) error {
	board, err := s.loadBoardForOwner(boardID, userID)
	if err != nil {
		return err
	}
	return s.db.Delete(&board).Error
}

func (s *Service) DuplicateBoard(boardID, userID uuid.UUID, shareToken string) (BoardDetailDTO, error) {
	src, err := s.GetBoardDetail(boardID, userID, shareToken)
	if err != nil {
		return BoardDetailDTO{}, err
	}
	return s.importFromPayload(userID, BoardExportPayload{
		Board:        src.Board,
		Lanes:        src.Lanes,
		Nodes:        src.Nodes,
		Edges:        src.Edges,
		Links:        src.Links,
		Entities:     src.Entities,
		NodeEntities: src.NodeEntities,
	}, src.Board.Title+"（副本）")
}

type BoardExportPayload struct {
	Version      int                       `json:"version"`
	Board        TimelineBoard             `json:"board"`
	Lanes        []TimelineBoardLane       `json:"lanes"`
	Nodes        []TimelineBoardNode       `json:"nodes"`
	Edges        []TimelineBoardEdge       `json:"edges"`
	Links        []TimelineBoardLink       `json:"links"`
	Entities     []TimelineBoardEntity     `json:"entities,omitempty"`
	NodeEntities []TimelineBoardNodeEntity `json:"node_entities,omitempty"`
}

func (s *Service) ExportBoardJSON(boardID, viewerID uuid.UUID, shareToken string) (BoardExportPayload, error) {
	detail, err := s.GetBoardDetail(boardID, viewerID, shareToken)
	if err != nil {
		return BoardExportPayload{}, err
	}
	detail.Board.ShareToken = ""
	return BoardExportPayload{
		Version:      2,
		Board:        detail.Board,
		Lanes:        detail.Lanes,
		Nodes:        detail.Nodes,
		Edges:        detail.Edges,
		Links:        detail.Links,
		Entities:     detail.Entities,
		NodeEntities: detail.NodeEntities,
	}, nil
}

func (s *Service) ExportBoardMarkdown(boardID, viewerID uuid.UUID, shareToken string) (string, error) {
	detail, err := s.GetBoardDetail(boardID, viewerID, shareToken)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", detail.Board.Title)
	if detail.Board.Description != "" {
		fmt.Fprintf(&b, "%s\n\n", detail.Board.Description)
	}
	laneTitle := map[uuid.UUID]string{}
	for _, l := range detail.Lanes {
		laneTitle[l.ID] = l.Title
	}
	linksByNode := map[uuid.UUID][]TimelineBoardLink{}
	for _, lk := range detail.Links {
		linksByNode[lk.NodeID] = append(linksByNode[lk.NodeID], lk)
	}

	writeNode := func(n TimelineBoardNode) {
		head := "- "
		if n.StartDisplay != "" {
			head += "**" + n.StartDisplay
			if n.EndDisplay != "" {
				head += " – " + n.EndDisplay
			}
			head += "** "
		}
		if n.ChineseLabel != "" {
			head += fmt.Sprintf("（%s）", n.ChineseLabel)
		}
		head += n.Title
		if n.LaneID != nil && laneTitle[*n.LaneID] != "" {
			head += fmt.Sprintf(" `%s`", laneTitle[*n.LaneID])
		}
		b.WriteString(head + "\n")
		if strings.TrimSpace(n.Body) != "" {
			for _, line := range strings.Split(strings.TrimSpace(n.Body), "\n") {
				b.WriteString("  " + line + "\n")
			}
		}
		var srcs []SourceItem
		_ = json.Unmarshal(n.Sources, &srcs)
		for _, src := range srcs {
			if src.URL != "" {
				fmt.Fprintf(&b, "  - 来源：[%s](%s)\n", src.Title, src.URL)
			} else {
				fmt.Fprintf(&b, "  - 来源：%s\n", src.Title)
			}
		}
		for _, lk := range linksByNode[n.ID] {
			if lk.URL != "" {
				fmt.Fprintf(&b, "  - 关联：[%s](%s)\n", lk.Title, lk.URL)
			} else {
				fmt.Fprintf(&b, "  - 关联：%s\n", lk.Title)
			}
		}
	}

	b.WriteString("## 已排期\n\n")
	backlog := make([]TimelineBoardNode, 0)
	for _, n := range detail.Nodes {
		if n.Scheduled {
			writeNode(n)
		} else {
			backlog = append(backlog, n)
		}
	}
	if len(backlog) > 0 {
		b.WriteString("\n## 暂存箱\n\n")
		for _, n := range backlog {
			writeNode(n)
		}
	}
	return b.String(), nil
}

func (s *Service) ImportBoardJSON(userID uuid.UUID, payload BoardExportPayload) (BoardDetailDTO, error) {
	return s.importFromPayload(userID, payload, "")
}

func (s *Service) importFromPayload(userID uuid.UUID, payload BoardExportPayload, overrideTitle string) (BoardDetailDTO, error) {
	title := strings.TrimSpace(overrideTitle)
	if title == "" {
		title = strings.TrimSpace(payload.Board.Title)
	}
	if title == "" {
		return BoardDetailDTO{}, fmt.Errorf("%w: 导入的时间线缺少标题", ErrBadInput)
	}
	axisMode := normalizeAxisMode(payload.Board.AxisMode)
	calCfg, err := ParseCalendarConfig(axisMode, payload.Board.CalendarConfig)
	if err != nil {
		return BoardDetailDTO{}, fmt.Errorf("%w: %v", ErrBadInput, err)
	}
	calBytes, _ := json.Marshal(calCfg)
	newBoard := TimelineBoard{
		ID:                uuid.New(),
		UserID:            userID,
		Title:             title,
		Description:       strings.TrimSpace(payload.Board.Description),
		TemplateKey:       strings.TrimSpace(payload.Board.TemplateKey),
		AxisMode:          axisMode,
		SecondaryCalendar: normalizeSecondaryCalendar(payload.Board.SecondaryCalendar),
		Timezone:          fallbackString(strings.TrimSpace(payload.Board.Timezone), "Asia/Shanghai"),
		CalendarConfig:    calBytes,
		Visibility:        VisibilityPrivate,
		Tags:              sanitizeStringSliceJSON(payload.Board.Tags),
		TagColors:         sanitizeTagColorsJSON(payload.Board.TagColors),
		FieldDefs:         sanitizeJSONArray(payload.Board.FieldDefs),
		SavedViews:        sanitizeJSONArray(payload.Board.SavedViews),
	}
	if newBoard.TemplateKey == "" {
		newBoard.TemplateKey = "blank"
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&newBoard).Error; err != nil {
			return err
		}
		laneMap := map[uuid.UUID]uuid.UUID{}
		for i, l := range payload.Lanes {
			nl := TimelineBoardLane{
				ID:          uuid.New(),
				BoardID:     newBoard.ID,
				Title:       fallbackString(strings.TrimSpace(l.Title), "未命名轨道"),
				Description: strings.TrimSpace(l.Description),
				Color:       fallbackString(strings.TrimSpace(l.Color), "#2563eb"),
				SortOrder:   i + 1,
				Collapsed:   l.Collapsed,
			}
			laneMap[l.ID] = nl.ID
			if err := tx.Create(&nl).Error; err != nil {
				return err
			}
		}
		nodeMap := map[uuid.UUID]uuid.UUID{}
		for i, n := range payload.Nodes {
			if strings.TrimSpace(n.Title) == "" {
				continue
			}
			sources, err := sanitizeSources(n.Sources)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrBadInput, err)
			}
			var laneID *uuid.UUID
			if n.LaneID != nil {
				if mapped, ok := laneMap[*n.LaneID]; ok {
					laneID = &mapped
				}
			}
			startRaw := normalizeJSONObject(n.StartValue)
			var endRaw json.RawMessage
			if len(n.EndValue) > 0 && string(n.EndValue) != "null" && string(n.EndValue) != "{}" {
				endRaw = normalizeJSONObject(n.EndValue)
			}
			nn := TimelineBoardNode{
				ID:               uuid.New(),
				BoardID:          newBoard.ID,
				LaneID:           laneID,
				AnchorOffsetDays: n.AnchorOffsetDays,
				NodeKind:         normalizeNodeKind(n.NodeKind),
				Title:            strings.TrimSpace(n.Title),
				Body:             n.Body,
				CoverURL:         sanitizeCover(n.CoverURL),
				Scheduled:        n.Scheduled,
				StartValue:       startRaw,
				EndValue:         endRaw,
				StartSortKey:     ComputeSortKey(axisMode, calCfg, startRaw),
				EndSortKey:       ComputeSortKey(axisMode, calCfg, endRaw),
				SortOrder:        i + 1,
				NarrativeOrder:   n.NarrativeOrder,
				Color:            strings.TrimSpace(n.Color),
				Tags:             sanitizeStringSliceJSON(n.Tags),
				Sources:          sources,
				CustomFields:     normalizeJSONObject(n.CustomFields),
			}
			nodeMap[n.ID] = nn.ID
			if err := tx.Create(&nn).Error; err != nil {
				return err
			}
		}
		for _, n := range payload.Nodes {
			newID, ok := nodeMap[n.ID]
			if !ok {
				continue
			}
			updates := map[string]any{}
			if n.ParentNodeID != nil {
				if pid, ok := nodeMap[*n.ParentNodeID]; ok && pid != newID {
					updates["parent_node_id"] = pid
				}
			}
			if n.AnchorNodeID != nil {
				if aid, ok := nodeMap[*n.AnchorNodeID]; ok && aid != newID {
					updates["anchor_node_id"] = aid
				}
			}
			if len(updates) > 0 {
				_ = tx.Model(&TimelineBoardNode{}).Where("id = ?", newID).Updates(updates).Error
			}
		}
		entityMap := map[uuid.UUID]uuid.UUID{}
		for _, ent := range payload.Entities {
			if strings.TrimSpace(ent.Name) == "" {
				continue
			}
			kind := strings.TrimSpace(strings.ToLower(ent.Kind))
			if !ValidEntityKinds[kind] {
				kind = "person"
			}
			ne := TimelineBoardEntity{
				ID:          uuid.New(),
				BoardID:     newBoard.ID,
				Kind:        kind,
				Name:        strings.TrimSpace(ent.Name),
				Description: strings.TrimSpace(ent.Description),
				Color:       fallbackString(strings.TrimSpace(ent.Color), "#2563eb"),
			}
			entityMap[ent.ID] = ne.ID
			if err := tx.Create(&ne).Error; err != nil {
				return err
			}
		}
		for _, b := range payload.NodeEntities {
			nid, okN := nodeMap[b.NodeID]
			eid, okE := entityMap[b.EntityID]
			if !okN || !okE {
				continue
			}
			_ = tx.Create(&TimelineBoardNodeEntity{
				ID:       uuid.New(),
				BoardID:  newBoard.ID,
				NodeID:   nid,
				EntityID: eid,
				Role:     strings.TrimSpace(b.Role),
			}).Error
		}
		for _, e := range payload.Edges {
			srcID, okS := nodeMap[e.SourceNodeID]
			dstID, okD := nodeMap[e.TargetNodeID]
			if !okS || !okD || srcID == dstID {
				continue
			}
			rel := strings.TrimSpace(e.RelationType)
			if _, ok := ValidRelationTypes[rel]; !ok {
				rel = "relates_to"
			}
			ne := TimelineBoardEdge{
				ID:           uuid.New(),
				BoardID:      newBoard.ID,
				SourceNodeID: srcID,
				TargetNodeID: dstID,
				RelationType: rel,
				Label:        strings.TrimSpace(e.Label),
				Note:         strings.TrimSpace(e.Note),
			}
			_ = tx.Create(&ne).Error
		}
		for _, lk := range payload.Links {
			nid, ok := nodeMap[lk.NodeID]
			if !ok || !ValidLinkKinds[lk.TargetKind] {
				continue
			}
			safeURL, okURL := normalizeSafeURL(lk.URL)
			if !okURL {
				continue
			}
			nlk := TimelineBoardLink{
				ID:         uuid.New(),
				BoardID:    newBoard.ID,
				NodeID:     nid,
				TargetKind: lk.TargetKind,
				TargetID:   strings.TrimSpace(lk.TargetID),
				Title:      fallbackString(strings.TrimSpace(lk.Title), safeURL),
				Subtitle:   strings.TrimSpace(lk.Subtitle),
				URL:        safeURL,
			}
			_ = tx.Create(&nlk).Error
		}
		return nil
	})
	if err != nil {
		return BoardDetailDTO{}, err
	}
	return s.GetBoardDetail(newBoard.ID, userID, newBoard.ShareToken)
}

func (s *Service) LookupChineseEra(year int) histtl.EraConversionResult {
	return histtl.LookupYearRegnalInfo(year)
}

// SearchLinkTargets searches public items across Atoman modules for attaching to nodes.
func (s *Service) SearchLinkTargets(kind, query string, limit int) ([]LinkSearchItem, error) {
	if limit < 1 || limit > 25 {
		limit = 12
	}
	q := strings.TrimSpace(strings.ToLower(query))
	if q == "" {
		return []LinkSearchItem{}, nil
	}
	pat := "%" + escapeLike(q) + "%"
	out := make([]LinkSearchItem, 0, limit)

	switch strings.TrimSpace(kind) {
	case "blog_post":
		var rows []struct {
			ID      string `gorm:"column:id"`
			Title   string `gorm:"column:title"`
			Summary string `gorm:"column:summary"`
		}
		_ = s.db.Table("posts").Select("id::text as id, title, summary").
			Where("deleted_at IS NULL AND status = 'published' AND visibility = 'public' AND LOWER(title) LIKE ? ESCAPE '\\'", pat).
			Order("updated_at DESC").Limit(limit).Scan(&rows).Error
		for _, r := range rows {
			out = append(out, LinkSearchItem{TargetKind: "blog_post", TargetID: r.ID, Title: r.Title, Subtitle: r.Summary, URL: "/posts/post/" + r.ID})
		}
	case "music_album":
		var rows []struct {
			ID    string `gorm:"column:id"`
			Title string `gorm:"column:title"`
		}
		_ = s.db.Table("albums").Select("id::text as id, title").
			Where("deleted_at IS NULL AND lifecycle_status = 'active' AND LOWER(title) LIKE ? ESCAPE '\\'", pat).
			Order("updated_at DESC").Limit(limit).Scan(&rows).Error
		for _, r := range rows {
			out = append(out, LinkSearchItem{TargetKind: "music_album", TargetID: r.ID, Title: r.Title, URL: "/music/album/" + r.ID})
		}
	case "music_track":
		var rows []struct {
			ID    string `gorm:"column:id"`
			Title string `gorm:"column:title"`
		}
		_ = s.db.Table("songs").Select("id::text as id, title").
			Where("deleted_at IS NULL AND lifecycle_status = 'active' AND LOWER(title) LIKE ? ESCAPE '\\'", pat).
			Order("updated_at DESC").Limit(limit).Scan(&rows).Error
		for _, r := range rows {
			out = append(out, LinkSearchItem{TargetKind: "music_track", TargetID: r.ID, Title: r.Title, URL: "/music/song/" + r.ID})
		}
	case "book":
		var rows []struct {
			ID    string `gorm:"column:id"`
			Title string `gorm:"column:title"`
		}
		_ = s.db.Table("book_works").Select("id::text as id, title").
			Where("deleted_at IS NULL AND lifecycle_status = 'active' AND LOWER(title) LIKE ? ESCAPE '\\'", pat).
			Order("updated_at DESC").Limit(limit).Scan(&rows).Error
		for _, r := range rows {
			out = append(out, LinkSearchItem{TargetKind: "book", TargetID: r.ID, Title: r.Title, URL: "/books/work/" + r.ID})
		}
	case "movie":
		var rows []struct {
			ID    string `gorm:"column:id"`
			Title string `gorm:"column:title"`
		}
		_ = s.db.Table("movie_works").Select("id::text as id, title").
			Where("deleted_at IS NULL AND lifecycle_status = 'active' AND LOWER(title) LIKE ? ESCAPE '\\'", pat).
			Order("updated_at DESC").Limit(limit).Scan(&rows).Error
		for _, r := range rows {
			out = append(out, LinkSearchItem{TargetKind: "movie", TargetID: r.ID, Title: r.Title, URL: "/movies/work/" + r.ID})
		}
	case "debate":
		var rows []struct {
			ID    string `gorm:"column:id"`
			Title string `gorm:"column:title"`
		}
		_ = s.db.Table("debates").Select("id::text as id, title").
			Where("deleted_at IS NULL AND LOWER(title) LIKE ? ESCAPE '\\'", pat).
			Order("updated_at DESC").Limit(limit).Scan(&rows).Error
		for _, r := range rows {
			out = append(out, LinkSearchItem{TargetKind: "debate", TargetID: r.ID, Title: r.Title, URL: "/debate/" + r.ID})
		}
	case "oracle_entry":
		var rows []struct {
			ID      string `gorm:"column:id"`
			Display string `gorm:"column:display"`
			Label   string `gorm:"column:label"`
		}
		_ = s.db.Table("oracle_entries").Select("id, display, label").
			Where("LOWER(display) LIKE ? ESCAPE '\\' OR LOWER(label) LIKE ? ESCAPE '\\' OR LOWER(id) LIKE ? ESCAPE '\\'", pat, pat, pat).
			Order("occurrence_count DESC").Limit(limit).Scan(&rows).Error
		for _, r := range rows {
			title := strings.TrimSpace(r.Display)
			if title == "" {
				title = r.Label
			}
			out = append(out, LinkSearchItem{TargetKind: "oracle_entry", TargetID: r.ID, Title: title, Subtitle: r.Label, URL: "/oracle/entry?id=" + r.ID + "&n=0"})
		}
	case "history_event":
		var rows []struct {
			ID        string `gorm:"column:id"`
			Title     string `gorm:"column:title"`
			StartYear int    `gorm:"column:start_year"`
		}
		_ = s.db.Table("timeline_events").Select("id::text as id, title, start_year").
			Where("deleted_at IS NULL AND is_public = true AND redirect_to IS NULL AND LOWER(title) LIKE ? ESCAPE '\\'", pat).
			Order("start_sort_key ASC").Limit(limit).Scan(&rows).Error
		for _, r := range rows {
			sub := ""
			if r.StartYear != 0 {
				sub = histtl.FormatYearCN(r.StartYear)
			}
			out = append(out, LinkSearchItem{TargetKind: "history_event", TargetID: r.ID, Title: r.Title, Subtitle: sub, URL: "/history?event=" + r.ID})
		}
	default:
		return []LinkSearchItem{}, nil
	}
	return out, nil
}

func fallbackString(val, fallback string) string {
	if val != "" {
		return val
	}
	return fallback
}

func sanitizeCover(raw string) string {
	safe, ok := normalizeSafeURL(raw)
	if !ok {
		return ""
	}
	return safe
}

func normalizeJSONObject(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(`{}`)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return json.RawMessage(`{}`)
	}
	b, _ := json.Marshal(m)
	return b
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
