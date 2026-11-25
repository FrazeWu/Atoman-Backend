package model

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// TimelinePolity represents a historical state, dynasty, or polity.
type TimelinePolity struct {
	Base
	UserID          uuid.UUID       `json:"user_id" gorm:"type:uuid;not null;index"`
	User            *User           `json:"user,omitempty" gorm:"foreignKey:UserID;references:UUID"`
	Name            string          `json:"name" gorm:"not null;index"`
	PolityType      string          `json:"polity_type" gorm:"not null;default:'state'"` // dynasty / state / regime / confederation
	StartYear       int             `json:"start_year" gorm:"not null;index"`
	EndYear         int             `json:"end_year" gorm:"not null;index"`
	CapitalPlaceID  *uuid.UUID      `json:"capital_place_id,omitempty" gorm:"type:uuid;index"`
	ColorHex        string          `json:"color_hex" gorm:"not null;default:'#5b4b8a'"`
	Description     string          `json:"description" gorm:"type:text"`
	SourcesJSON     json.RawMessage `json:"sources" gorm:"type:jsonb;not null;default:'[]'" swaggertype:"array,object"`
	ProtectionLevel string          `json:"protection_level" gorm:"not null;default:'open';index"`
	RedirectTo      *uuid.UUID      `json:"redirect_to,omitempty" gorm:"type:uuid;index"`
	ImportBatchID   *uuid.UUID      `json:"import_batch_id,omitempty" gorm:"type:uuid;index"`
}

func (TimelinePolity) TableName() string { return "timeline_polities" }

type TimelinePolityAlias struct {
	Base
	PolityID uuid.UUID `json:"polity_id" gorm:"type:uuid;not null;index"`
	Alias    string    `json:"alias" gorm:"not null;index"`
}

func (TimelinePolityAlias) TableName() string { return "timeline_polity_aliases" }

// TimelinePlace represents a canonical historical/modern location entry in the public gazetteer.
type TimelinePlace struct {
	Base
	UserID          uuid.UUID       `json:"user_id" gorm:"type:uuid;not null;index"`
	User            *User           `json:"user,omitempty" gorm:"foreignKey:UserID;references:UUID"`
	CanonicalName   string          `json:"canonical_name" gorm:"not null;index"`
	ModernName      string          `json:"modern_name" gorm:"not null;index"`
	ModernAdminPath string          `json:"modern_admin_path" gorm:"not null;default:''"`
	PlaceType       string          `json:"place_type" gorm:"not null;default:'settlement'"` // capital / settlement / pass / battlefield / river / region
	Latitude        float64         `json:"latitude" gorm:"not null"`
	Longitude       float64         `json:"longitude" gorm:"not null"`
	Description     string          `json:"description" gorm:"type:text"`
	SourcesJSON     json.RawMessage `json:"sources" gorm:"type:jsonb;not null;default:'[]'" swaggertype:"array,object"`
	ProtectionLevel string          `json:"protection_level" gorm:"not null;default:'open';index"`
	RedirectTo      *uuid.UUID      `json:"redirect_to,omitempty" gorm:"type:uuid;index"`
	ImportBatchID   *uuid.UUID      `json:"import_batch_id,omitempty" gorm:"type:uuid;index"`
	Names           []TimelinePlaceName `json:"names,omitempty" gorm:"-"`
}

func (TimelinePlace) TableName() string { return "timeline_places" }

// TimelinePlaceName stores period-specific names for a place (古今地名异名对照).
type TimelinePlaceName struct {
	Base
	PlaceID       uuid.UUID       `json:"place_id" gorm:"type:uuid;not null;index"`
	Name          string          `json:"name" gorm:"not null;index"`
	EraLabel      string          `json:"era_label" gorm:"not null;default:''"`
	PolityID      *uuid.UUID      `json:"polity_id,omitempty" gorm:"type:uuid;index"`
	ValidFromYear *int            `json:"valid_from_year,omitempty"`
	ValidToYear   *int            `json:"valid_to_year,omitempty"`
	IsModern      bool            `json:"is_modern" gorm:"default:false"`
	SourcesJSON   json.RawMessage `json:"sources" gorm:"type:jsonb;not null;default:'[]'" swaggertype:"array,object"`
}

func (TimelinePlaceName) TableName() string { return "timeline_place_names" }

// TimelineAlternativeDate stores disputed or alternative chronological attributions.
type TimelineAlternativeDate struct {
	Base
	TargetKind      string          `json:"target_kind" gorm:"not null;index:idx_alt_date_target"` // event / person_birth / person_death
	TargetID        uuid.UUID       `json:"target_id" gorm:"type:uuid;not null;index:idx_alt_date_target"`
	Label           string          `json:"label" gorm:"not null"` // 如：《竹书纪年》说
	StartYear       int             `json:"start_year" gorm:"not null"`
	StartMonth      *int            `json:"start_month,omitempty"`
	StartDay        *int            `json:"start_day,omitempty"`
	StartSeason     string          `json:"start_season,omitempty"`
	StartPrecision  string          `json:"start_precision" gorm:"not null;default:'year'"`
	StartCirca      bool            `json:"start_circa" gorm:"default:false"`
	CalendarText    string          `json:"calendar_text,omitempty"`
	EndYear         *int            `json:"end_year,omitempty"`
	SourcesJSON     json.RawMessage `json:"sources" gorm:"type:jsonb;not null;default:'[]'" swaggertype:"array,object"`
}

func (TimelineAlternativeDate) TableName() string { return "timeline_alternative_dates" }

// TimelineEventRelation stores directed causal / predecessor relationships between events.
type TimelineEventRelation struct {
	Base
	UserID        uuid.UUID       `json:"user_id" gorm:"type:uuid;not null"`
	SourceEventID uuid.UUID       `json:"source_event_id" gorm:"type:uuid;not null;index"`
	TargetEventID uuid.UUID       `json:"target_event_id" gorm:"type:uuid;not null;index"`
	RelationType  string          `json:"relation_type" gorm:"not null;default:'causes'"` // causes / precedes / triggers / relates_to
	Description   string          `json:"description,omitempty" gorm:"type:text"`
	SourcesJSON   json.RawMessage `json:"sources" gorm:"type:jsonb;not null;default:'[]'" swaggertype:"array,object"`
}

func (TimelineEventRelation) TableName() string { return "timeline_event_relations" }

// TimelineEventParticipant links persons or polities to historical events.
type TimelineEventParticipant struct {
	Base
	EventID         uuid.UUID  `json:"event_id" gorm:"type:uuid;not null;index"`
	ParticipantKind string     `json:"participant_kind" gorm:"not null;index"` // person / polity
	ParticipantID   uuid.UUID  `json:"participant_id" gorm:"type:uuid;not null;index"`
	Role            string     `json:"role" gorm:"not null;default:''"`
}

func (TimelineEventParticipant) TableName() string { return "timeline_event_participants" }

// TimelinePersonAlias stores alternate names, courtesy names, posthumous titles, and honorifics.
type TimelinePersonAlias struct {
	Base
	PersonID  uuid.UUID `json:"person_id" gorm:"type:uuid;not null;index"`
	Alias     string    `json:"alias" gorm:"not null;index"`
	AliasType string    `json:"alias_type" gorm:"not null;default:'other'"` // given / courtesy / posthumous / title / other
}

func (TimelinePersonAlias) TableName() string { return "timeline_person_aliases" }

// TimelineCollection represents a curated multi-track historical timeline board.
type TimelineCollection struct {
	Base
	UserID          uuid.UUID                 `json:"user_id" gorm:"type:uuid;not null;index"`
	User            *User                     `json:"user,omitempty" gorm:"foreignKey:UserID;references:UUID"`
	Slug            string                    `json:"slug" gorm:"uniqueIndex"`
	Title           string                    `json:"title" gorm:"not null"`
	Subtitle        string                    `json:"subtitle,omitempty" gorm:"default:''"`
	Summary         string                    `json:"summary,omitempty" gorm:"type:text"`
	CoverYearStart  *int                      `json:"cover_year_start,omitempty"`
	CoverYearEnd    *int                      `json:"cover_year_end,omitempty"`
	DefaultViewMode string                    `json:"default_view_mode" gorm:"not null;default:'lanes'"` // lanes / chronicle / causal
	Featured        bool                      `json:"featured" gorm:"default:false;index"`
	SourcesJSON     json.RawMessage           `json:"sources" gorm:"type:jsonb;not null;default:'[]'" swaggertype:"array,object"`
	ProtectionLevel string                    `json:"protection_level" gorm:"not null;default:'open';index"`
	ImportBatchID   *uuid.UUID                `json:"import_batch_id,omitempty" gorm:"type:uuid;index"`
	Tracks          []TimelineCollectionTrack `json:"tracks,omitempty" gorm:"-"`
}

func (TimelineCollection) TableName() string { return "timeline_collections" }

// TimelineCollectionTrack defines one swimlane in a curated collection (manual or dynamic filter or person life track).
type TimelineCollectionTrack struct {
	Base
	CollectionID uuid.UUID                `json:"collection_id" gorm:"type:uuid;not null;index"`
	Title        string                   `json:"title" gorm:"not null"`
	TrackKind    string                   `json:"track_kind" gorm:"not null;default:'manual'"` // manual / dynamic / person
	PersonID     *uuid.UUID               `json:"person_id,omitempty" gorm:"type:uuid"`
	PolityID     *uuid.UUID               `json:"polity_id,omitempty" gorm:"type:uuid"`
	ColorHex     string                   `json:"color_hex" gorm:"not null;default:'#2563eb'"`
	FilterJSON   json.RawMessage          `json:"filter_json" gorm:"type:jsonb;not null;default:'{}'" swaggertype:"object"`
	SortOrder    int                      `json:"sort_order" gorm:"not null;default:0"`
	Items        []TimelineCollectionItem `json:"items,omitempty" gorm:"-"`
}

func (TimelineCollectionTrack) TableName() string { return "timeline_collection_tracks" }

// TimelineCollectionItem binds a curated event into a track with optional curator commentary.
type TimelineCollectionItem struct {
	Base
	CollectionID uuid.UUID      `json:"collection_id" gorm:"type:uuid;not null;index"`
	TrackID      uuid.UUID      `json:"track_id" gorm:"type:uuid;not null;index"`
	EventID      uuid.UUID      `json:"event_id" gorm:"type:uuid;not null;index"`
	CuratorNote  string         `json:"curator_note,omitempty" gorm:"type:text"`
	SortOrder    int            `json:"sort_order" gorm:"not null;default:0"`
	Event        *TimelineEvent `json:"event,omitempty" gorm:"-"`
}

func (TimelineCollectionItem) TableName() string { return "timeline_collection_items" }

// TimelineEntityRevision stores full version snapshots across all public timeline wiki entities.
type TimelineEntityRevision struct {
	Base
	TargetKind     string          `json:"target_kind" gorm:"not null;index:idx_tl_entity_rev_target"` // event / person / place / polity / collection / geo_feature
	TargetID       uuid.UUID       `json:"target_id" gorm:"type:uuid;not null;index:idx_tl_entity_rev_target"`
	TargetTitle    string          `json:"target_title" gorm:"not null;default:''"`
	VersionNumber  int             `json:"version_number" gorm:"not null;default:1"`
	EditorID       uuid.UUID       `json:"editor_id" gorm:"type:uuid;not null;index"`
	Editor         *User           `json:"editor,omitempty" gorm:"foreignKey:EditorID;references:UUID"`
	EditType       string          `json:"edit_type" gorm:"not null;default:'edit'"` // create / edit / revert / merge / import
	ChangeSummary  string          `json:"change_summary" gorm:"type:text;not null;default:''"`
	SourcesJSON    json.RawMessage `json:"sources" gorm:"type:jsonb;not null;default:'[]'" swaggertype:"array,object"`
	SnapshotJSON   json.RawMessage `json:"snapshot_json" gorm:"type:jsonb;not null;default:'{}'" swaggertype:"object"`
	BeforeGeoJSON  string          `json:"before_geojson,omitempty" gorm:"column:before_geojson;type:text"`
	AfterGeoJSON   string          `json:"after_geojson,omitempty" gorm:"column:after_geojson;type:text"`
	RevertedFromID *uuid.UUID      `json:"reverted_from_id,omitempty" gorm:"type:uuid"`
	ImportBatchID  *uuid.UUID      `json:"import_batch_id,omitempty" gorm:"type:uuid;index"`
}

func (TimelineEntityRevision) TableName() string { return "timeline_entity_revisions" }

// TimelineDuplicateReport records community flags for duplicate entries pending admin merge.
type TimelineDuplicateReport struct {
	Base
	ReporterID     uuid.UUID  `json:"reporter_id" gorm:"type:uuid;not null"`
	Reporter       *User      `json:"reporter,omitempty" gorm:"foreignKey:ReporterID;references:UUID"`
	TargetKind     string     `json:"target_kind" gorm:"not null;index"` // event / person / place / polity
	SourceEntityID uuid.UUID  `json:"source_entity_id" gorm:"type:uuid;not null;index"`
	TargetEntityID uuid.UUID  `json:"target_entity_id" gorm:"type:uuid;not null;index"`
	Reason         string     `json:"reason" gorm:"type:text;not null"`
	Status         string     `json:"status" gorm:"not null;default:'open';index"` // open / merged / dismissed
	ReviewedBy     *uuid.UUID `json:"reviewed_by,omitempty" gorm:"type:uuid"`
}

func (TimelineDuplicateReport) TableName() string { return "timeline_duplicate_reports" }

// TimelineMergeLog records completed admin lossless merges (with redirect_to preserved).
type TimelineMergeLog struct {
	Base
	TargetKind     string     `json:"target_kind" gorm:"not null"`
	SourceEntityID uuid.UUID  `json:"source_entity_id" gorm:"type:uuid;not null;index"`
	TargetEntityID uuid.UUID  `json:"target_entity_id" gorm:"type:uuid;not null;index"`
	MergedBy       uuid.UUID  `json:"merged_by" gorm:"type:uuid;not null"`
	Reason         string     `json:"reason" gorm:"type:text"`
	MergedAt       time.Time  `json:"merged_at"`
}

func (TimelineMergeLog) TableName() string { return "timeline_merge_logs" }

// TimelineImportBatch tracks each structured user batch import for audit & one-click rollback.
type TimelineImportBatch struct {
	Base
	UserID       uuid.UUID       `json:"user_id" gorm:"type:uuid;not null;index"`
	User         *User           `json:"user,omitempty" gorm:"foreignKey:UserID;references:UUID"`
	Title        string          `json:"title" gorm:"not null"`
	Format       string          `json:"format" gorm:"not null;default:'json'"` // json / csv
	Status       string          `json:"status" gorm:"not null;default:'committed';index"` // committed / rolled_back
	SummaryJSON  json.RawMessage `json:"summary" gorm:"type:jsonb;not null;default:'{}'" swaggertype:"object"`
	CreatedIDsJSON json.RawMessage `json:"created_ids_json" gorm:"type:jsonb;not null;default:'{}'" swaggertype:"object"`
	RolledBackAt *time.Time      `json:"rolled_back_at,omitempty"`
	RolledBackBy *uuid.UUID      `json:"rolled_back_by,omitempty" gorm:"type:uuid"`
}

func (TimelineImportBatch) TableName() string { return "timeline_import_batches" }
