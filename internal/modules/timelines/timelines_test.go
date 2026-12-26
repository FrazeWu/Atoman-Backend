package timelines

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func openTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	stmts := []string{
		`CREATE TABLE users (uuid TEXT PRIMARY KEY, username TEXT NOT NULL)`,
		`CREATE TABLE timeline_boards (id TEXT PRIMARY KEY, user_id TEXT NOT NULL, title TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', template_key TEXT NOT NULL DEFAULT 'blank', axis_mode TEXT NOT NULL DEFAULT 'gregorian', secondary_calendar TEXT NOT NULL DEFAULT 'none', timezone TEXT NOT NULL DEFAULT 'Asia/Shanghai', calendar_config TEXT NOT NULL DEFAULT '{}', visibility TEXT NOT NULL DEFAULT 'private', share_token TEXT NOT NULL DEFAULT '', tags TEXT NOT NULL DEFAULT '[]', tag_colors TEXT NOT NULL DEFAULT '{}', field_defs TEXT NOT NULL DEFAULT '[]', saved_views TEXT NOT NULL DEFAULT '[]', created_at DATETIME, updated_at DATETIME, deleted_at DATETIME)`,
		`CREATE TABLE timeline_board_lanes (id TEXT PRIMARY KEY, board_id TEXT NOT NULL, title TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', color TEXT NOT NULL DEFAULT '#2563eb', sort_order INTEGER NOT NULL DEFAULT 0, collapsed INTEGER NOT NULL DEFAULT 0, created_at DATETIME, updated_at DATETIME)`,
		`CREATE TABLE timeline_board_nodes (id TEXT PRIMARY KEY, board_id TEXT NOT NULL, lane_id TEXT, parent_node_id TEXT, anchor_node_id TEXT, anchor_offset_days INTEGER NOT NULL DEFAULT 0, node_kind TEXT NOT NULL DEFAULT 'event', title TEXT NOT NULL, body TEXT NOT NULL DEFAULT '', cover_url TEXT NOT NULL DEFAULT '', scheduled INTEGER NOT NULL DEFAULT 0, start_value TEXT NOT NULL DEFAULT '{}', end_value TEXT, start_sort_key REAL, end_sort_key REAL, sort_order INTEGER NOT NULL DEFAULT 0, narrative_order INTEGER NOT NULL DEFAULT 0, color TEXT NOT NULL DEFAULT '', tags TEXT NOT NULL DEFAULT '[]', sources TEXT NOT NULL DEFAULT '[]', custom_fields TEXT NOT NULL DEFAULT '{}', created_at DATETIME, updated_at DATETIME)`,
		`CREATE TABLE timeline_board_edges (id TEXT PRIMARY KEY, board_id TEXT NOT NULL, source_node_id TEXT NOT NULL, target_node_id TEXT NOT NULL, relation_type TEXT NOT NULL DEFAULT 'causes', label TEXT NOT NULL DEFAULT '', note TEXT NOT NULL DEFAULT '', created_at DATETIME, updated_at DATETIME, UNIQUE (board_id, source_node_id, target_node_id, relation_type))`,
		`CREATE TABLE timeline_board_links (id TEXT PRIMARY KEY, board_id TEXT NOT NULL, node_id TEXT NOT NULL, target_kind TEXT NOT NULL, target_id TEXT NOT NULL DEFAULT '', title TEXT NOT NULL, subtitle TEXT NOT NULL DEFAULT '', url TEXT NOT NULL DEFAULT '', created_at DATETIME)`,
		`CREATE TABLE timeline_board_entities (id TEXT PRIMARY KEY, board_id TEXT NOT NULL, kind TEXT NOT NULL DEFAULT 'person', name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', color TEXT NOT NULL DEFAULT '#2563eb', created_at DATETIME, updated_at DATETIME)`,
		`CREATE TABLE timeline_board_node_entities (id TEXT PRIMARY KEY, board_id TEXT NOT NULL, node_id TEXT NOT NULL, entity_id TEXT NOT NULL, role TEXT NOT NULL DEFAULT '', created_at DATETIME, UNIQUE (node_id, entity_id))`,
	}
	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("exec schema: %v", err)
		}
	}
	return db
}

func TestCustomCalendarEngineAndChineseDualDisplay(t *testing.T) {
	negEnd := -1
	posStart := 1
	cfg := CalendarConfig{
		Name:        "星海历",
		HasYearZero: false,
		Eras: []CalendarEra{
			{Name: "旧纪", EndYear: &negEnd, Reverse: true},
			{Name: "星元", StartYear: &posStart},
		},
		Months: []CalendarMonth{
			{Name: "春月", Days: 20},
			{Name: "夏月", Days: 25},
			{Name: "冬月", Days: 30},
		},
		LeapRule: CalendarLeapRule{
			Type:             "every_n",
			Interval:         4,
			TargetMonthIndex: 1,
			ExtraDays:        2,
		},
		Weekdays:        []string{"甲日", "乙日", "丙日", "丁日", "戊日"},
		HoursPerDay:     10,
		MinutesPerHour:  100,
		DisplayTemplate: "{era}{year}年 {monthName}{day}日 {hour}:{minute}",
		ShortTemplate:   "{era}{year}年",
	}
	if err := ValidateCalendarConfig(&cfg); err != nil {
		t.Fatalf("validate custom calendar: %v", err)
	}
	if !cfg.IsLeapYear(4) || cfg.IsLeapYear(3) {
		t.Fatalf("unexpected leap year results")
	}
	if cfg.DaysInYear(4) != 77 || cfg.DaysInYear(3) != 75 {
		t.Fatalf("unexpected days in year: leap=%d normal=%d", cfg.DaysInYear(4), cfg.DaysInYear(3))
	}
	raw := json.RawMessage(`{"year":4,"month":2,"day":10,"hour":5,"minute":30}`)
	formatted := FormatPoint(AxisCustom, cfg, raw)
	if formatted != "星元4年 夏月10日 05:30" {
		t.Fatalf("unexpected formatted custom date: %q", formatted)
	}
	k1 := ComputeSortKey(AxisCustom, cfg, json.RawMessage(`{"year":-1,"month":3,"day":30}`))
	k2 := ComputeSortKey(AxisCustom, cfg, json.RawMessage(`{"year":1,"month":1,"day":1}`))
	if k1 == nil || k2 == nil || *k1 >= *k2 {
		t.Fatalf("expected BCE custom date < CE custom date: %v vs %v", k1, k2)
	}
	// Dual Gregorian + Chinese chronology
	cn := FormatChineseLabel(AxisGregorian, SecondaryChinese, DefaultGregorianCalendar(), json.RawMessage(`{"year":627}`))
	if cn != "唐太宗贞观元年 · 丁亥年" {
		t.Fatalf("unexpected chinese era label: %q", cn)
	}
	cnROC := FormatChineseLabel(AxisGregorian, SecondaryChinese, DefaultGregorianCalendar(), json.RawMessage(`{"year":1914}`))
	if cnROC != "民国三年 · 甲寅年" {
		t.Fatalf("unexpected ROC era label: %q", cnROC)
	}
}

func TestBoardCRUDVisibilityAndExportImport(t *testing.T) {
	db := openTestDB(t)
	ownerID := uuid.New()
	otherID := uuid.New()
	db.Exec(`INSERT INTO users (uuid, username) VALUES (?, ?), (?, ?)`, ownerID.String(), "alice", otherID.String(), "bob")
	svc := NewService(db)

	board, err := svc.CreateBoard(ownerID, CreateBoardInput{
		Title:       "华为争议梳理",
		TemplateKey: "incident_review",
		Visibility:  VisibilityPrivate,
	})
	if err != nil {
		t.Fatalf("create board: %v", err)
	}
	if len(board.Lanes) != 3 {
		t.Fatalf("expected 3 starter lanes, got %d", len(board.Lanes))
	}
	// Non-owner cannot read private board
	if _, err := svc.GetBoardDetail(board.Board.ID, otherID, ""); err != ErrForbidden {
		t.Fatalf("expected ErrForbidden for private board, got %v", err)
	}
	// Switch to unlisted & verify share token access
	unlisted := VisibilityUnlisted
	board, err = svc.UpdateBoard(board.Board.ID, ownerID, UpdateBoardInput{Visibility: &unlisted})
	if err != nil || board.Board.ShareToken == "" {
		t.Fatalf("expected share token on unlisted board: %v", err)
	}
	if _, err := svc.GetBoardDetail(board.Board.ID, otherID, "wrong-token"); err != ErrForbidden {
		t.Fatalf("expected ErrForbidden on wrong token, got %v", err)
	}
	if detail, err := svc.GetBoardDetail(board.Board.ID, otherID, board.Board.ShareToken); err != nil || detail.IsOwner {
		t.Fatalf("expected read-only access with valid share token, err=%v isOwner=%v", err, detail.IsOwner)
	}

	// Verify HTTP route create node + link + unsafe URL rejection
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("user_id", ownerID)
		c.Next()
	})
	r.POST("/api/v1/timeline/boards/:id/nodes", createNode(svc))

	reqBody := `{"title":"节点A","start_value":{"year":2018,"month":12,"day":1,"hour":10,"minute":30},"sources":[{"title":"报道","url":"https://example.com"}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/timeline/boards/"+board.Board.ID.String()+"/nodes", bytes.NewBufferString(reqBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create node failed: %d %s", w.Code, w.Body.String())
	}

	badBody := `{"title":"坏节点","sources":[{"title":"bad","url":"javascript:alert(1)"}]}`
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/timeline/boards/"+board.Board.ID.String()+"/nodes", bytes.NewBufferString(badBody))
	badReq.Header.Set("Content-Type", "application/json")
	bw := httptest.NewRecorder()
	r.ServeHTTP(bw, badReq)
	if bw.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for javascript url, got %d %s", bw.Code, bw.Body.String())
	}

	// Export JSON & import clone
	exp, err := svc.ExportBoardJSON(board.Board.ID, ownerID, "")
	if err != nil {
		t.Fatalf("export json: %v", err)
	}
	imported, err := svc.ImportBoardJSON(otherID, exp)
	if err != nil {
		t.Fatalf("import json: %v", err)
	}
	if len(imported.Nodes) != 1 || imported.Board.Visibility != VisibilityPrivate || imported.Board.UserID != otherID {
		t.Fatalf("unexpected imported board: nodes=%d vis=%s", len(imported.Nodes), imported.Board.Visibility)
	}
	md, err := svc.ExportBoardMarkdown(board.Board.ID, ownerID, "")
	if err != nil || len(md) == 0 {
		t.Fatalf("export markdown failed: %v", err)
	}
}

func TestP1QuickImportCyclesAndAnchors(t *testing.T) {
	db := openTestDB(t)
	ownerID := uuid.New()
	db.Exec(`INSERT INTO users (uuid, username) VALUES (?, ?)`, ownerID.String(), "alice")
	svc := NewService(db)

	b, err := svc.CreateBoard(ownerID, CreateBoardInput{Title: "P1测试", TemplateKey: "blank"})
	if err != nil {
		t.Fatalf("create board: %v", err)
	}
	res, err := svc.QuickImportText(b.Board.ID, ownerID, "# 阶段一\n2020-01-01: 起点事件 #核心\n  补充说明\n2020-01-10 - 2020-02-01: 持续推进 #阶段\n# 阶段二\n- 待定节点 #待办")
	if err != nil || res.CreatedLanes != 2 || res.CreatedNodes != 3 {
		t.Fatalf("quick import unexpected: res=%+v err=%v", res, err)
	}
	detail, err := svc.GetBoardDetail(b.Board.ID, ownerID, "")
	if err != nil || len(detail.Nodes) != 3 {
		t.Fatalf("load detail: %v nodes=%d", err, len(detail.Nodes))
	}

	// Cycle check helpers
	a, c, d := uuid.New(), uuid.New(), uuid.New()
	if !wouldCreateCycle(map[uuid.UUID]uuid.UUID{c: a, d: c}, a, d) {
		t.Fatalf("expected cycle detection a->d->c->a")
	}
	if wouldCreateCycle(map[uuid.UUID]uuid.UUID{c: a}, d, c) {
		t.Fatalf("unexpected false cycle")
	}

	// Anchor shift & cascade
	anchorNode := detail.Nodes[0]
	childNode := detail.Nodes[1]
	db.Model(&TimelineBoardNode{}).Where("id = ?", childNode.ID).Updates(map[string]any{
		"anchor_node_id":     anchorNode.ID,
		"anchor_offset_days": 5,
	})
	cfg, _ := ParseCalendarConfig(detail.Board.AxisMode, detail.Board.CalendarConfig)
	svc.recomputeAnchoredNodes(detail.Board, cfg)
	var shifted TimelineBoardNode
	db.First(&shifted, "id = ?", childNode.ID)
	EnrichNodeDisplay(detail.Board, cfg, &shifted)
	if shifted.StartDisplay != "2020年1月6日" {
		t.Fatalf("expected anchored date 2020年1月6日, got %q", shifted.StartDisplay)
	}
}
