package timelines

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"atoman/internal/middleware"
	"atoman/internal/platform/authctx"
)

func viewerUUID(c *gin.Context) uuid.UUID {
	if u, ok := authctx.Current(c); ok && u.ID != uuid.Nil {
		return u.ID
	}
	if raw, ok := c.Get("user_id"); ok {
		if id, ok := raw.(uuid.UUID); ok {
			return id
		}
	}
	return uuid.Nil
}

func writeServiceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case errors.Is(err, ErrForbidden):
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
	case errors.Is(err, ErrBadInput), errors.Is(err, errInvalidURL), errors.Is(err, errInvalidCalendar):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "时间线操作失败"})
	}
}

// RegisterRoutes mounts the general-purpose timeline organizing module on /api/v1/timeline.
func RegisterRoutes(g *gin.RouterGroup, s *Service) {
	pub := g.Group("")
	pub.Use(middleware.OptionalAuthMiddleware())

	pub.GET("/templates", listTemplates())
	pub.GET("/chinese-era", lookupChineseEra(s))
	pub.GET("/link-search", searchLinks(s))
	pub.GET("/boards", listBoards(s))
	pub.GET("/boards/:id", getBoard(s))
	pub.GET("/boards/:id/export", exportBoard(s))

	auth := g.Group("")
	auth.Use(middleware.AuthMiddleware())

	auth.POST("/boards", createBoard(s))
	auth.POST("/boards/import", importBoard(s))
	auth.POST("/boards/from-history/:collectionId", fromHistoryCollectionHandler(s))
	auth.PUT("/boards/:id", updateBoard(s))
	auth.DELETE("/boards/:id", deleteBoard(s))
	auth.POST("/boards/:id/duplicate", duplicateBoard(s))
	auth.POST("/boards/:id/quick-import", quickImportHandler(s))

	auth.POST("/boards/:id/lanes", createLane(s))
	auth.PUT("/boards/:id/lanes/reorder", reorderLanes(s))
	auth.PUT("/lanes/:laneId", updateLane(s))
	auth.DELETE("/lanes/:laneId", deleteLane(s))

	auth.POST("/boards/:id/nodes", createNode(s))
	auth.PUT("/boards/:id/nodes/reorder", reorderNodes(s))
	auth.PUT("/nodes/:nodeId", updateNode(s))
	auth.DELETE("/nodes/:nodeId", deleteNode(s))

	auth.POST("/boards/:id/edges", createEdge(s))
	auth.PUT("/edges/:edgeId", updateEdge(s))
	auth.DELETE("/edges/:edgeId", deleteEdge(s))

	auth.POST("/nodes/:nodeId/links", createLink(s))
	auth.DELETE("/links/:linkId", deleteLink(s))

	auth.POST("/boards/:id/entities", createEntityHandler(s))
	auth.PUT("/entities/:entityId", updateEntityHandler(s))
	auth.DELETE("/entities/:entityId", deleteEntityHandler(s))
	auth.POST("/nodes/:nodeId/entities", bindNodeEntityHandler(s))
	auth.DELETE("/node-entities/:bindingId", deleteNodeEntityHandler(s))
}

func listTemplates() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"data": BuiltinTemplates()})
	}
}

func lookupChineseEra(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw := strings.TrimSpace(c.Query("year"))
		y, err := strconv.Atoi(raw)
		if err != nil || y == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请提供有效的非零年份"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": s.LookupChineseEra(y)})
	}
}

func searchLinks(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		kind := c.Query("kind")
		q := c.Query("q")
		limit, _ := strconv.Atoi(c.Query("limit"))
		items, err := s.SearchLinkTargets(kind, q, limit)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": items})
	}
}

func listBoards(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, _ := strconv.Atoi(c.Query("page"))
		limit, _ := strconv.Atoi(c.Query("limit"))
		items, total, err := s.ListBoards(ListBoardsParams{
			Scope:    strings.ToLower(strings.TrimSpace(c.Query("scope"))),
			Search:   c.Query("search"),
			AxisMode: c.Query("axis_mode"),
			ViewerID: viewerUUID(c),
			Page:     page,
			Limit:    limit,
		})
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": items, "total": total})
	}
}

func getBoard(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "时间线 ID 无效"})
			return
		}
		detail, err := s.GetBoardDetail(id, viewerUUID(c), strings.TrimSpace(c.Query("share_token")))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": detail})
	}
}

func exportBoard(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "时间线 ID 无效"})
			return
		}
		format := strings.ToLower(strings.TrimSpace(c.Query("format")))
		token := strings.TrimSpace(c.Query("share_token"))
		if format == "markdown" || format == "md" {
			md, err := s.ExportBoardMarkdown(id, viewerUUID(c), token)
			if err != nil {
				writeServiceError(c, err)
				return
			}
			c.Header("Content-Type", "text/markdown; charset=utf-8")
			c.String(http.StatusOK, md)
			return
		}
		payload, err := s.ExportBoardJSON(id, viewerUUID(c), token)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": payload})
	}
}

func createBoard(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid := viewerUUID(c)
		if uid == uuid.Nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
			return
		}
		var in CreateBoardInput
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
			return
		}
		detail, err := s.CreateBoard(uid, in)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"data": detail})
	}
}

func importBoard(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid := viewerUUID(c)
		if uid == uuid.Nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
			return
		}
		var payload BoardExportPayload
		if err := c.ShouldBindJSON(&payload); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "JSON 导入格式无效"})
			return
		}
		detail, err := s.ImportBoardJSON(uid, payload)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"data": detail})
	}
}

func updateBoard(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid := viewerUUID(c)
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "时间线 ID 无效"})
			return
		}
		var in UpdateBoardInput
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
			return
		}
		detail, err := s.UpdateBoard(id, uid, in)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": detail})
	}
}

func deleteBoard(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "时间线 ID 无效"})
			return
		}
		if err := s.DeleteBoard(id, viewerUUID(c)); err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}

func duplicateBoard(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid := viewerUUID(c)
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "时间线 ID 无效"})
			return
		}
		detail, err := s.DuplicateBoard(id, uid, strings.TrimSpace(c.Query("share_token")))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"data": detail})
	}
}

func createLane(s *Service) gin.HandlerFunc {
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
			Title       string `json:"title"`
			Description string `json:"description"`
			Color       string `json:"color"`
			SortOrder   *int   `json:"sort_order"`
		}
		if err := c.ShouldBindJSON(&in); err != nil || strings.TrimSpace(in.Title) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请填写轨道名称"})
			return
		}
		var maxOrder int
		_ = s.db.Model(&TimelineBoardLane{}).Select("COALESCE(MAX(sort_order), 0)").Where("board_id = ?", boardID).Scan(&maxOrder).Error
		order := maxOrder + 1
		if in.SortOrder != nil {
			order = *in.SortOrder
		}
		lane := TimelineBoardLane{
			ID:          uuid.New(),
			BoardID:     boardID,
			Title:       strings.TrimSpace(in.Title),
			Description: strings.TrimSpace(in.Description),
			Color:       fallbackString(strings.TrimSpace(in.Color), "#2563eb"),
			SortOrder:   order,
		}
		if err := s.db.Create(&lane).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, boardID)
		c.JSON(http.StatusCreated, gin.H{"data": lane})
	}
}

func updateLane(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		laneID, err := uuid.Parse(c.Param("laneId"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "轨道 ID 无效"})
			return
		}
		var lane TimelineBoardLane
		if err := s.db.First(&lane, "id = ?", laneID).Error; err != nil {
			writeServiceError(c, ErrNotFound)
			return
		}
		if _, err := s.loadBoardForOwner(lane.BoardID, viewerUUID(c)); err != nil {
			writeServiceError(c, err)
			return
		}
		var in struct {
			Title       *string `json:"title"`
			Description *string `json:"description"`
			Color       *string `json:"color"`
			SortOrder   *int    `json:"sort_order"`
			Collapsed   *bool   `json:"collapsed"`
		}
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
			return
		}
		if in.Title != nil && strings.TrimSpace(*in.Title) != "" {
			lane.Title = strings.TrimSpace(*in.Title)
		}
		if in.Description != nil {
			lane.Description = strings.TrimSpace(*in.Description)
		}
		if in.Color != nil && strings.TrimSpace(*in.Color) != "" {
			lane.Color = strings.TrimSpace(*in.Color)
		}
		if in.SortOrder != nil {
			lane.SortOrder = *in.SortOrder
		}
		if in.Collapsed != nil {
			lane.Collapsed = *in.Collapsed
		}
		if err := s.db.Save(&lane).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, lane.BoardID)
		c.JSON(http.StatusOK, gin.H{"data": lane})
	}
}

func deleteLane(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		laneID, err := uuid.Parse(c.Param("laneId"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "轨道 ID 无效"})
			return
		}
		var lane TimelineBoardLane
		if err := s.db.First(&lane, "id = ?", laneID).Error; err != nil {
			writeServiceError(c, ErrNotFound)
			return
		}
		if _, err := s.loadBoardForOwner(lane.BoardID, viewerUUID(c)); err != nil {
			writeServiceError(c, err)
			return
		}
		_ = s.db.Model(&TimelineBoardNode{}).Where("lane_id = ?", lane.ID).Update("lane_id", nil).Error
		if err := s.db.Delete(&lane).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, lane.BoardID)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}

func reorderLanes(s *Service) gin.HandlerFunc {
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
			LaneIDs []uuid.UUID `json:"lane_ids"`
		}
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
			return
		}
		err = s.db.Transaction(func(tx *gorm.DB) error {
			for i, lid := range in.LaneIDs {
				if err := tx.Model(&TimelineBoardLane{}).
					Where("id = ? AND board_id = ?", lid, boardID).
					Update("sort_order", i+1).Error; err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, boardID)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}

type nodeMutationInput struct {
	LaneID           *string         `json:"lane_id"`
	ClearLane        bool            `json:"clear_lane"`
	ParentNodeID     *string         `json:"parent_node_id"`
	ClearParent      bool            `json:"clear_parent"`
	AnchorNodeID     *string         `json:"anchor_node_id"`
	ClearAnchor      bool            `json:"clear_anchor"`
	AnchorOffsetDays *int            `json:"anchor_offset_days"`
	NodeKind         *string         `json:"node_kind"`
	Title            *string         `json:"title"`
	Body             *string         `json:"body"`
	CoverURL         *string         `json:"cover_url"`
	Scheduled        *bool           `json:"scheduled"`
	StartValue       json.RawMessage `json:"start_value"`
	EndValue         json.RawMessage `json:"end_value"`
	SortOrder        *int            `json:"sort_order"`
	NarrativeOrder   *int            `json:"narrative_order"`
	Color            *string         `json:"color"`
	Tags             json.RawMessage `json:"tags"`
	Sources          json.RawMessage `json:"sources"`
	CustomFields     json.RawMessage `json:"custom_fields"`
}

func createNode(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		boardID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "时间线 ID 无效"})
			return
		}
		board, err := s.loadBoardForOwner(boardID, viewerUUID(c))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		var in nodeMutationInput
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
			return
		}
		if in.Title == nil || strings.TrimSpace(*in.Title) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请填写节点标题"})
			return
		}
		cfg, _ := ParseCalendarConfig(board.AxisMode, board.CalendarConfig)
		var laneID *uuid.UUID
		if in.LaneID != nil && strings.TrimSpace(*in.LaneID) != "" {
			parsed, err := uuid.Parse(strings.TrimSpace(*in.LaneID))
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "轨道 ID 无效"})
				return
			}
			laneID = &parsed
		}
		sources, err := sanitizeSources(in.Sources)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		startRaw := normalizeJSONObject(in.StartValue)
		var endRaw json.RawMessage
		if len(in.EndValue) > 0 && string(in.EndValue) != "null" && string(in.EndValue) != "{}" {
			endRaw = normalizeJSONObject(in.EndValue)
		}
		startKey := ComputeSortKey(board.AxisMode, cfg, startRaw)
		endKey := ComputeSortKey(board.AxisMode, cfg, endRaw)
		scheduled := startKey != nil
		if in.Scheduled != nil {
			scheduled = *in.Scheduled
		}
		var maxOrder int
		_ = s.db.Model(&TimelineBoardNode{}).Select("COALESCE(MAX(sort_order), 0)").Where("board_id = ?", boardID).Scan(&maxOrder).Error
		order := maxOrder + 1
		if in.SortOrder != nil {
			order = *in.SortOrder
		}
		kind := NodeEvent
		if in.NodeKind != nil {
			kind = normalizeNodeKind(*in.NodeKind)
		}
		var parentID *uuid.UUID
		if in.ParentNodeID != nil && strings.TrimSpace(*in.ParentNodeID) != "" {
			parsed, err := uuid.Parse(strings.TrimSpace(*in.ParentNodeID))
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "父节点 ID 无效"})
				return
			}
			parentID = &parsed
		}
		var anchorID *uuid.UUID
		anchorOffset := 0
		if in.AnchorOffsetDays != nil {
			anchorOffset = *in.AnchorOffsetDays
		}
		if in.AnchorNodeID != nil && strings.TrimSpace(*in.AnchorNodeID) != "" {
			parsed, err := uuid.Parse(strings.TrimSpace(*in.AnchorNodeID))
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "锚点节点 ID 无效"})
				return
			}
			anchorID = &parsed
			var anchor TimelineBoardNode
			if err := s.db.First(&anchor, "id = ? AND board_id = ?", parsed, boardID).Error; err == nil {
				if shifted, ok := shiftTimePointDays(board.AxisMode, cfg, anchor.StartValue, anchorOffset); ok {
					startRaw = shifted
					startKey = ComputeSortKey(board.AxisMode, cfg, startRaw)
					scheduled = true
				}
			}
		}
		narrativeOrder := order
		if in.NarrativeOrder != nil {
			narrativeOrder = *in.NarrativeOrder
		}
		node := TimelineBoardNode{
			ID:               uuid.New(),
			BoardID:          boardID,
			LaneID:           laneID,
			ParentNodeID:     parentID,
			AnchorNodeID:     anchorID,
			AnchorOffsetDays: anchorOffset,
			NodeKind:         kind,
			Title:            strings.TrimSpace(*in.Title),
			Body:             derefString(in.Body),
			CoverURL:         sanitizeCover(derefString(in.CoverURL)),
			Scheduled:        scheduled,
			StartValue:       startRaw,
			EndValue:         endRaw,
			StartSortKey:     startKey,
			EndSortKey:       endKey,
			SortOrder:        order,
			NarrativeOrder:   narrativeOrder,
			Color:            strings.TrimSpace(derefString(in.Color)),
			Tags:             sanitizeStringSliceJSON(in.Tags),
			Sources:          sources,
			CustomFields:     normalizeJSONObject(in.CustomFields),
		}
		if err := s.db.Create(&node).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		EnrichNodeDisplay(board, cfg, &node)
		touchBoard(s.db, boardID)
		c.JSON(http.StatusCreated, gin.H{"data": node})
	}
}

func updateNode(s *Service) gin.HandlerFunc {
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
		board, err := s.loadBoardForOwner(node.BoardID, viewerUUID(c))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		var in nodeMutationInput
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
			return
		}
		cfg, _ := ParseCalendarConfig(board.AxisMode, board.CalendarConfig)
		if in.ClearLane {
			node.LaneID = nil
		} else if in.LaneID != nil {
			raw := strings.TrimSpace(*in.LaneID)
			if raw == "" {
				node.LaneID = nil
			} else {
				parsed, err := uuid.Parse(raw)
				if err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"error": "轨道 ID 无效"})
					return
				}
				node.LaneID = &parsed
			}
		}
		if in.NodeKind != nil {
			node.NodeKind = normalizeNodeKind(*in.NodeKind)
		}
		if in.Title != nil {
			t := strings.TrimSpace(*in.Title)
			if t == "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "节点标题不能为空"})
				return
			}
			node.Title = t
		}
		if in.Body != nil {
			node.Body = *in.Body
		}
		if in.CoverURL != nil {
			node.CoverURL = sanitizeCover(*in.CoverURL)
		}
		if len(in.StartValue) > 0 {
			node.StartValue = normalizeJSONObject(in.StartValue)
			node.StartSortKey = ComputeSortKey(board.AxisMode, cfg, node.StartValue)
		}
		if len(in.EndValue) > 0 {
			if string(in.EndValue) == "null" || string(in.EndValue) == "{}" {
				node.EndValue = nil
				node.EndSortKey = nil
			} else {
				node.EndValue = normalizeJSONObject(in.EndValue)
				node.EndSortKey = ComputeSortKey(board.AxisMode, cfg, node.EndValue)
			}
		}
		if in.Scheduled != nil {
			node.Scheduled = *in.Scheduled
		}
		if in.SortOrder != nil {
			node.SortOrder = *in.SortOrder
		}
		if in.NarrativeOrder != nil {
			node.NarrativeOrder = *in.NarrativeOrder
		}
		if in.ClearParent {
			node.ParentNodeID = nil
		} else if in.ParentNodeID != nil {
			raw := strings.TrimSpace(*in.ParentNodeID)
			if raw == "" {
				node.ParentNodeID = nil
			} else {
				parsed, err := uuid.Parse(raw)
				if err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"error": "父节点 ID 无效"})
					return
				}
				if err := s.checkParentCycle(board.ID, node.ID, parsed); err != nil {
					writeServiceError(c, err)
					return
				}
				node.ParentNodeID = &parsed
			}
		}
		anchorChanged := false
		if in.ClearAnchor {
			node.AnchorNodeID = nil
			node.AnchorOffsetDays = 0
		} else {
			if in.AnchorOffsetDays != nil {
				node.AnchorOffsetDays = *in.AnchorOffsetDays
				anchorChanged = true
			}
			if in.AnchorNodeID != nil {
				raw := strings.TrimSpace(*in.AnchorNodeID)
				if raw == "" {
					node.AnchorNodeID = nil
				} else {
					parsed, err := uuid.Parse(raw)
					if err != nil {
						c.JSON(http.StatusBadRequest, gin.H{"error": "锚点节点 ID 无效"})
						return
					}
					if err := s.checkAnchorCycle(board.ID, node.ID, parsed); err != nil {
						writeServiceError(c, err)
						return
					}
					node.AnchorNodeID = &parsed
					anchorChanged = true
				}
			}
		}
		if len(in.CustomFields) > 0 {
			node.CustomFields = normalizeJSONObject(in.CustomFields)
		}
		if anchorChanged && node.AnchorNodeID != nil {
			var anchor TimelineBoardNode
			if err := s.db.First(&anchor, "id = ? AND board_id = ?", *node.AnchorNodeID, board.ID).Error; err == nil {
				if shifted, ok := shiftTimePointDays(board.AxisMode, cfg, anchor.StartValue, node.AnchorOffsetDays); ok {
					node.StartValue = shifted
					node.StartSortKey = ComputeSortKey(board.AxisMode, cfg, shifted)
					node.Scheduled = true
				}
			}
		}
		if in.Color != nil {
			node.Color = strings.TrimSpace(*in.Color)
		}
		if len(in.Tags) > 0 {
			node.Tags = sanitizeStringSliceJSON(in.Tags)
		}
		if len(in.Sources) > 0 {
			sources, err := sanitizeSources(in.Sources)
			if err != nil {
				writeServiceError(c, err)
				return
			}
			node.Sources = sources
		}
		if err := s.db.Save(&node).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		if len(in.StartValue) > 0 || anchorChanged {
			s.recomputeAnchoredNodes(board, cfg)
		}
		EnrichNodeDisplay(board, cfg, &node)
		touchBoard(s.db, board.ID)
		c.JSON(http.StatusOK, gin.H{"data": node})
	}
}

func deleteNode(s *Service) gin.HandlerFunc {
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
		if err := s.db.Delete(&node).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, node.BoardID)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}

func reorderNodes(s *Service) gin.HandlerFunc {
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
			Items []struct {
				ID             uuid.UUID `json:"id"`
				LaneID         *string   `json:"lane_id"`
				Scheduled      *bool     `json:"scheduled"`
				SortOrder      *int      `json:"sort_order"`
				NarrativeOrder *int      `json:"narrative_order"`
			} `json:"items"`
		}
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
			return
		}
		err = s.db.Transaction(func(tx *gorm.DB) error {
			for _, it := range in.Items {
				updates := map[string]any{}
				if it.SortOrder != nil {
					updates["sort_order"] = *it.SortOrder
				}
				if it.NarrativeOrder != nil {
					updates["narrative_order"] = *it.NarrativeOrder
				}
				if it.Scheduled != nil {
					updates["scheduled"] = *it.Scheduled
				}
				if it.LaneID != nil {
					raw := strings.TrimSpace(*it.LaneID)
					if raw == "" {
						updates["lane_id"] = nil
					} else if parsed, err := uuid.Parse(raw); err == nil {
						updates["lane_id"] = parsed
					}
				}
				if len(updates) == 0 {
					continue
				}
				if err := tx.Model(&TimelineBoardNode{}).Where("id = ? AND board_id = ?", it.ID, boardID).Updates(updates).Error; err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, boardID)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}

func createEdge(s *Service) gin.HandlerFunc {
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
			SourceNodeID uuid.UUID `json:"source_node_id"`
			TargetNodeID uuid.UUID `json:"target_node_id"`
			RelationType string    `json:"relation_type"`
			Label        string    `json:"label"`
			Note         string    `json:"note"`
		}
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
			return
		}
		if in.SourceNodeID == uuid.Nil || in.TargetNodeID == uuid.Nil || in.SourceNodeID == in.TargetNodeID {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请选择两个不同的节点"})
			return
		}
		rel := strings.TrimSpace(in.RelationType)
		if _, ok := ValidRelationTypes[rel]; !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": "关系类型无效"})
			return
		}
		edge := TimelineBoardEdge{
			ID:           uuid.New(),
			BoardID:      boardID,
			SourceNodeID: in.SourceNodeID,
			TargetNodeID: in.TargetNodeID,
			RelationType: rel,
			Label:        strings.TrimSpace(in.Label),
			Note:         strings.TrimSpace(in.Note),
		}
		if err := s.db.Create(&edge).Error; err != nil {
			c.JSON(http.StatusConflict, gin.H{"error": "该关系已存在或节点无效"})
			return
		}
		touchBoard(s.db, boardID)
		c.JSON(http.StatusCreated, gin.H{"data": edge})
	}
}

func updateEdge(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		edgeID, err := uuid.Parse(c.Param("edgeId"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "关系 ID 无效"})
			return
		}
		var edge TimelineBoardEdge
		if err := s.db.First(&edge, "id = ?", edgeID).Error; err != nil {
			writeServiceError(c, ErrNotFound)
			return
		}
		if _, err := s.loadBoardForOwner(edge.BoardID, viewerUUID(c)); err != nil {
			writeServiceError(c, err)
			return
		}
		var in struct {
			RelationType *string `json:"relation_type"`
			Label        *string `json:"label"`
			Note         *string `json:"note"`
		}
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
			return
		}
		if in.RelationType != nil {
			rel := strings.TrimSpace(*in.RelationType)
			if _, ok := ValidRelationTypes[rel]; !ok {
				c.JSON(http.StatusBadRequest, gin.H{"error": "关系类型无效"})
				return
			}
			edge.RelationType = rel
		}
		if in.Label != nil {
			edge.Label = strings.TrimSpace(*in.Label)
		}
		if in.Note != nil {
			edge.Note = strings.TrimSpace(*in.Note)
		}
		if err := s.db.Save(&edge).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, edge.BoardID)
		c.JSON(http.StatusOK, gin.H{"data": edge})
	}
}

func deleteEdge(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		edgeID, err := uuid.Parse(c.Param("edgeId"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "关系 ID 无效"})
			return
		}
		var edge TimelineBoardEdge
		if err := s.db.First(&edge, "id = ?", edgeID).Error; err != nil {
			writeServiceError(c, ErrNotFound)
			return
		}
		if _, err := s.loadBoardForOwner(edge.BoardID, viewerUUID(c)); err != nil {
			writeServiceError(c, err)
			return
		}
		if err := s.db.Delete(&edge).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, edge.BoardID)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}

func createLink(s *Service) gin.HandlerFunc {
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
			TargetKind string `json:"target_kind"`
			TargetID   string `json:"target_id"`
			Title      string `json:"title"`
			Subtitle   string `json:"subtitle"`
			URL        string `json:"url"`
		}
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
			return
		}
		kind := strings.TrimSpace(in.TargetKind)
		if !ValidLinkKinds[kind] {
			c.JSON(http.StatusBadRequest, gin.H{"error": "关联类型无效"})
			return
		}
		safeURL, ok := normalizeSafeURL(in.URL)
		if !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": errInvalidURL.Error()})
			return
		}
		title := strings.TrimSpace(in.Title)
		if title == "" {
			title = safeURL
		}
		if title == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请填写关联标题"})
			return
		}
		link := TimelineBoardLink{
			ID:         uuid.New(),
			BoardID:    node.BoardID,
			NodeID:     node.ID,
			TargetKind: kind,
			TargetID:   strings.TrimSpace(in.TargetID),
			Title:      title,
			Subtitle:   strings.TrimSpace(in.Subtitle),
			URL:        safeURL,
		}
		if err := s.db.Create(&link).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, node.BoardID)
		c.JSON(http.StatusCreated, gin.H{"data": link})
	}
}

func deleteLink(s *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		linkID, err := uuid.Parse(c.Param("linkId"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "关联 ID 无效"})
			return
		}
		var link TimelineBoardLink
		if err := s.db.First(&link, "id = ?", linkID).Error; err != nil {
			writeServiceError(c, ErrNotFound)
			return
		}
		if _, err := s.loadBoardForOwner(link.BoardID, viewerUUID(c)); err != nil {
			writeServiceError(c, err)
			return
		}
		if err := s.db.Delete(&link).Error; err != nil {
			writeServiceError(c, err)
			return
		}
		touchBoard(s.db, link.BoardID)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}

func touchBoard(db *gorm.DB, boardID uuid.UUID) {
	_ = db.Model(&TimelineBoard{}).Where("id = ?", boardID).Update("updated_at", db.NowFunc()).Error
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
