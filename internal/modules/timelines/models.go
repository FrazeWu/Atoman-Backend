package timelines

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	AxisGregorian = "gregorian"
	AxisDatetime  = "datetime"
	AxisSequence  = "sequence"
	AxisCustom    = "custom"

	SecondaryNone    = "none"
	SecondaryChinese = "chinese"

	VisibilityPrivate  = "private"
	VisibilityUnlisted = "unlisted"
	VisibilityPublic   = "public"

	NodeEvent     = "event"
	NodeMilestone = "milestone"
	NodeSpan      = "span"
	NodeEraBand   = "era_band"
)

var ValidRelationTypes = map[string]string{
	"causes":      "因果",
	"triggers":    "触发",
	"precedes":    "先后",
	"relates_to":  "相关",
	"supports":    "佐证",
	"contradicts": "矛盾",
	"responds_to": "回应",
}

var ValidLinkKinds = map[string]bool{
	"blog_post":     true,
	"music_album":   true,
	"music_track":   true,
	"book":          true,
	"movie":         true,
	"debate":        true,
	"oracle_entry":  true,
	"history_event": true,
	"url":           true,
}

type TimelineBoard struct {
	ID                uuid.UUID       `json:"id" gorm:"type:uuid;primaryKey"`
	UserID            uuid.UUID       `json:"user_id" gorm:"type:uuid;not null;index"`
	Title             string          `json:"title" gorm:"not null"`
	Description       string          `json:"description" gorm:"not null;default:''"`
	TemplateKey       string          `json:"template_key" gorm:"not null;default:'blank'"`
	AxisMode          string          `json:"axis_mode" gorm:"not null;default:'gregorian'"`
	SecondaryCalendar string          `json:"secondary_calendar" gorm:"not null;default:'none'"`
	Timezone          string          `json:"timezone" gorm:"not null;default:'Asia/Shanghai'"`
	CalendarConfig    json.RawMessage `json:"calendar_config" gorm:"type:jsonb;not null;default:'{}'"`
	Visibility        string          `json:"visibility" gorm:"not null;default:'private'"`
	ShareToken        string          `json:"share_token,omitempty" gorm:"not null;default:''"`
	Tags              json.RawMessage `json:"tags" gorm:"type:jsonb;not null;default:'[]'"`
	TagColors         json.RawMessage `json:"tag_colors" gorm:"type:jsonb;not null;default:'{}'"`
	FieldDefs         json.RawMessage `json:"field_defs" gorm:"type:jsonb;not null;default:'[]'"`
	SavedViews        json.RawMessage `json:"saved_views" gorm:"type:jsonb;not null;default:'[]'"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
	DeletedAt         gorm.DeletedAt  `json:"-" gorm:"index"`
}

func (TimelineBoard) TableName() string { return "timeline_boards" }

type TimelineBoardLane struct {
	ID          uuid.UUID `json:"id" gorm:"type:uuid;primaryKey"`
	BoardID     uuid.UUID `json:"board_id" gorm:"type:uuid;not null;index"`
	Title       string    `json:"title" gorm:"not null"`
	Description string    `json:"description" gorm:"not null;default:''"`
	Color       string    `json:"color" gorm:"not null;default:'#2563eb'"`
	SortOrder   int       `json:"sort_order" gorm:"not null;default:0"`
	Collapsed   bool      `json:"collapsed" gorm:"not null;default:false"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (TimelineBoardLane) TableName() string { return "timeline_board_lanes" }

type TimelineBoardNode struct {
	ID           uuid.UUID       `json:"id" gorm:"type:uuid;primaryKey"`
	BoardID      uuid.UUID       `json:"board_id" gorm:"type:uuid;not null;index"`
	LaneID           *uuid.UUID      `json:"lane_id,omitempty" gorm:"type:uuid"`
	ParentNodeID     *uuid.UUID      `json:"parent_node_id,omitempty" gorm:"type:uuid"`
	AnchorNodeID     *uuid.UUID      `json:"anchor_node_id,omitempty" gorm:"type:uuid"`
	AnchorOffsetDays int             `json:"anchor_offset_days" gorm:"not null;default:0"`
	NodeKind         string          `json:"node_kind" gorm:"not null;default:'event'"`
	Title            string          `json:"title" gorm:"not null"`
	Body             string          `json:"body" gorm:"not null;default:''"`
	CoverURL         string          `json:"cover_url" gorm:"not null;default:''"`
	Scheduled        bool            `json:"scheduled" gorm:"not null;default:false"`
	StartValue       json.RawMessage `json:"start_value" gorm:"type:jsonb;not null;default:'{}'"`
	EndValue         json.RawMessage `json:"end_value,omitempty" gorm:"type:jsonb"`
	StartSortKey     *float64        `json:"start_sort_key,omitempty"`
	EndSortKey       *float64        `json:"end_sort_key,omitempty"`
	SortOrder        int             `json:"sort_order" gorm:"not null;default:0"`
	NarrativeOrder   int             `json:"narrative_order" gorm:"not null;default:0"`
	Color            string          `json:"color" gorm:"not null;default:''"`
	Tags             json.RawMessage `json:"tags" gorm:"type:jsonb;not null;default:'[]'"`
	Sources          json.RawMessage `json:"sources" gorm:"type:jsonb;not null;default:'[]'"`
	CustomFields     json.RawMessage `json:"custom_fields" gorm:"type:jsonb;not null;default:'{}'"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`

	// Enriched display fields computed from the board's calendar engine
	StartDisplay string `json:"start_display,omitempty" gorm:"-"`
	EndDisplay   string `json:"end_display,omitempty" gorm:"-"`
	ChineseLabel string `json:"chinese_label,omitempty" gorm:"-"`
	WeekdayLabel string `json:"weekday_label,omitempty" gorm:"-"`
}

func (TimelineBoardNode) TableName() string { return "timeline_board_nodes" }

type TimelineBoardEdge struct {
	ID           uuid.UUID `json:"id" gorm:"type:uuid;primaryKey"`
	BoardID      uuid.UUID `json:"board_id" gorm:"type:uuid;not null;index"`
	SourceNodeID uuid.UUID `json:"source_node_id" gorm:"type:uuid;not null;index"`
	TargetNodeID uuid.UUID `json:"target_node_id" gorm:"type:uuid;not null;index"`
	RelationType string    `json:"relation_type" gorm:"not null;default:'causes'"`
	Label        string    `json:"label" gorm:"not null;default:''"`
	Note         string    `json:"note" gorm:"not null;default:''"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (TimelineBoardEdge) TableName() string { return "timeline_board_edges" }

type TimelineBoardLink struct {
	ID         uuid.UUID `json:"id" gorm:"type:uuid;primaryKey"`
	BoardID    uuid.UUID `json:"board_id" gorm:"type:uuid;not null;index"`
	NodeID     uuid.UUID `json:"node_id" gorm:"type:uuid;not null;index"`
	TargetKind string    `json:"target_kind" gorm:"not null"`
	TargetID   string    `json:"target_id" gorm:"not null;default:''"`
	Title      string    `json:"title" gorm:"not null"`
	Subtitle   string    `json:"subtitle" gorm:"not null;default:''"`
	URL        string    `json:"url" gorm:"not null;default:''"`
	CreatedAt  time.Time `json:"created_at"`
}

func (TimelineBoardLink) TableName() string { return "timeline_board_links" }

var ValidEntityKinds = map[string]bool{
	"person":  true,
	"org":     true,
	"place":   true,
	"object":  true,
	"concept": true,
}

type TimelineBoardEntity struct {
	ID          uuid.UUID `json:"id" gorm:"type:uuid;primaryKey"`
	BoardID     uuid.UUID `json:"board_id" gorm:"type:uuid;not null;index"`
	Kind        string    `json:"kind" gorm:"not null;default:'person'"`
	Name        string    `json:"name" gorm:"not null"`
	Description string    `json:"description" gorm:"not null;default:''"`
	Color       string    `json:"color" gorm:"not null;default:'#2563eb'"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (TimelineBoardEntity) TableName() string { return "timeline_board_entities" }

type TimelineBoardNodeEntity struct {
	ID        uuid.UUID `json:"id" gorm:"type:uuid;primaryKey"`
	BoardID   uuid.UUID `json:"board_id" gorm:"type:uuid;not null;index"`
	NodeID    uuid.UUID `json:"node_id" gorm:"type:uuid;not null;index"`
	EntityID  uuid.UUID `json:"entity_id" gorm:"type:uuid;not null;index"`
	Role      string    `json:"role" gorm:"not null;default:''"`
	CreatedAt time.Time `json:"created_at"`
}

func (TimelineBoardNodeEntity) TableName() string { return "timeline_board_node_entities" }

type FieldDef struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Type    string   `json:"type"` // text | number | select | bool | url
	Options []string `json:"options,omitempty"`
}

type SavedView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ViewMode    string `json:"view_mode"`
	OrderMode   string `json:"order_mode,omitempty"`
	LaneFilter  string `json:"lane_filter,omitempty"`
	TagFilter   string `json:"tag_filter,omitempty"`
	RelFilter   string `json:"rel_filter,omitempty"`
	SearchQuery string `json:"search_query,omitempty"`
}

// SourceItem stores lightweight source citations (no evidence grading).
type SourceItem struct {
	Title   string `json:"title"`
	URL     string `json:"url,omitempty"`
	Excerpt string `json:"excerpt,omitempty"`
}

type BoardSummaryDTO struct {
	TimelineBoard
	OwnerName string `json:"owner_name,omitempty"`
	LaneCount int64  `json:"lane_count"`
	NodeCount int64  `json:"node_count"`
	IsOwner   bool   `json:"is_owner"`
}

type BoardDetailDTO struct {
	Board        TimelineBoard             `json:"board"`
	OwnerName    string                    `json:"owner_name,omitempty"`
	IsOwner      bool                      `json:"is_owner"`
	Lanes        []TimelineBoardLane       `json:"lanes"`
	Nodes        []TimelineBoardNode       `json:"nodes"`
	Edges        []TimelineBoardEdge       `json:"edges"`
	Links        []TimelineBoardLink       `json:"links"`
	Entities     []TimelineBoardEntity     `json:"entities"`
	NodeEntities []TimelineBoardNodeEntity `json:"node_entities"`
}

type LinkSearchItem struct {
	TargetKind string `json:"target_kind"`
	TargetID   string `json:"target_id"`
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle,omitempty"`
	URL        string `json:"url"`
}

func normalizeAxisMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case AxisDatetime:
		return AxisDatetime
	case AxisSequence:
		return AxisSequence
	case AxisCustom:
		return AxisCustom
	default:
		return AxisGregorian
	}
}

func normalizeSecondaryCalendar(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case SecondaryChinese:
		return SecondaryChinese
	default:
		return SecondaryNone
	}
}

func normalizeVisibility(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case VisibilityPublic:
		return VisibilityPublic
	case VisibilityUnlisted:
		return VisibilityUnlisted
	default:
		return VisibilityPrivate
	}
}

func normalizeNodeKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case NodeMilestone:
		return NodeMilestone
	case NodeSpan:
		return NodeSpan
	case NodeEraBand:
		return NodeEraBand
	default:
		return NodeEvent
	}
}

func normalizeSafeURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", true
	}
	if strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") {
		return s, true
	}
	parsed, err := url.Parse(s)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	if parsed.Host == "" {
		return "", false
	}
	return s, true
}

func sanitizeSources(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(`[]`), nil
	}
	var items []SourceItem
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	cleaned := make([]SourceItem, 0, len(items))
	for _, it := range items {
		title := strings.TrimSpace(it.Title)
		u := strings.TrimSpace(it.URL)
		excerpt := strings.TrimSpace(it.Excerpt)
		if title == "" && u == "" && excerpt == "" {
			continue
		}
		if u != "" {
			safe, ok := normalizeSafeURL(u)
			if !ok {
				return nil, errInvalidURL
			}
			u = safe
		}
		if title == "" {
			title = u
		}
		cleaned = append(cleaned, SourceItem{Title: title, URL: u, Excerpt: excerpt})
	}
	b, err := json.Marshal(cleaned)
	if err != nil {
		return nil, err
	}
	return b, nil
}

func sanitizeStringSliceJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(`[]`)
	}
	var vals []string
	if err := json.Unmarshal(raw, &vals); err != nil {
		return json.RawMessage(`[]`)
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		t := strings.TrimSpace(v)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return json.RawMessage(`[]`)
	}
	return b
}

func sanitizeTagColorsJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(`{}`)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		return json.RawMessage(`{}`)
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if key != "" && len(val) <= 32 {
			out[key] = val
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}
