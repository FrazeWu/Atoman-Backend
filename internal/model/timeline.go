package model

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// TimelineEvent represents a historical event on the timeline
type TimelineEvent struct {
	Base
	UserID            uuid.UUID       `json:"user_id" gorm:"type:uuid;not null;index"`
	User              *User           `json:"user,omitempty" gorm:"foreignKey:UserID;references:UUID"`
	Title             string          `json:"title" gorm:"not null"`
	Description       string          `json:"description" gorm:"type:text"`
	Content           string          `json:"content" gorm:"type:text"`
	EventDate         time.Time       `json:"event_date" gorm:"not null;index"`
	EndDate           *time.Time      `json:"end_date,omitempty"`
	StartYear         int             `json:"start_year" gorm:"not null;default:0;index"`
	StartMonth        *int            `json:"start_month,omitempty"`
	StartDay          *int            `json:"start_day,omitempty"`
	StartSeason       string          `json:"start_season,omitempty" gorm:"default:''"`
	StartPrecision    string          `json:"start_precision" gorm:"not null;default:'year'"`
	StartCirca        bool            `json:"start_circa" gorm:"default:false"`
	StartCalendarText string          `json:"start_calendar_text,omitempty" gorm:"default:''"`
	StartSortKey      int64           `json:"start_sort_key" gorm:"not null;default:0;index"`
	EndYear           *int            `json:"end_year,omitempty"`
	EndMonth          *int            `json:"end_month,omitempty"`
	EndDay            *int            `json:"end_day,omitempty"`
	EndSeason         string          `json:"end_season,omitempty" gorm:"default:''"`
	EndPrecision      string          `json:"end_precision,omitempty" gorm:"default:''"`
	EndCirca          bool            `json:"end_circa" gorm:"default:false"`
	EndCalendarText   string          `json:"end_calendar_text,omitempty" gorm:"default:''"`
	EndSortKey        *int64          `json:"end_sort_key,omitempty"`
	Location          string          `json:"location" gorm:"not null;default:''"`    // 事件发生地点描述（必填）
	PlaceID           *uuid.UUID      `json:"place_id,omitempty" gorm:"type:uuid;index"`
	PolityID          *uuid.UUID      `json:"polity_id,omitempty" gorm:"type:uuid;index"`
	ParentEventID     *uuid.UUID      `json:"parent_event_id,omitempty" gorm:"type:uuid;index"`
	Latitude          *float64        `json:"latitude,omitempty" gorm:"default:null"` // 地理坐标（可选）
	Longitude         *float64        `json:"longitude,omitempty" gorm:"default:null"`
	Source            string          `json:"source" gorm:"not null;default:''"` // 来源/参考资料（必填）
	SourcesJSON       json.RawMessage `json:"sources,omitempty" gorm:"type:jsonb;default:'[]'" swaggertype:"array,object"`
	Category          string          `json:"category" gorm:"index"`
	Tags              pq.StringArray  `json:"tags" gorm:"type:text[]" swaggertype:"array,string"`
	IsPublic          bool            `json:"is_public" gorm:"default:true"`
	ProtectionLevel   string          `json:"protection_level" gorm:"not null;default:'open';index"`
	RedirectTo        *uuid.UUID      `json:"redirect_to,omitempty" gorm:"type:uuid;index"`
	ImportBatchID     *uuid.UUID      `json:"import_batch_id,omitempty" gorm:"type:uuid;index"`
}

func (TimelineEvent) TableName() string { return "timeline_events" }

// TimelinePerson represents a historical person with a geographic trajectory
type TimelinePerson struct {
	Base
	UserID            uuid.UUID             `json:"user_id" gorm:"type:uuid;not null;index"`
	User              *User                 `json:"user,omitempty" gorm:"foreignKey:UserID;references:UUID"`
	Name              string                `json:"name" gorm:"not null"`
	Bio               string                `json:"bio" gorm:"type:text"`
	BirthDate         *time.Time            `json:"birth_date,omitempty"`
	DeathDate         *time.Time            `json:"death_date,omitempty"`
	BirthYear         *int                  `json:"birth_year,omitempty" gorm:"index"`
	BirthMonth        *int                  `json:"birth_month,omitempty"`
	BirthDay          *int                  `json:"birth_day,omitempty"`
	BirthPrecision    string                `json:"birth_precision,omitempty" gorm:"default:''"`
	BirthCirca        bool                  `json:"birth_circa" gorm:"default:false"`
	BirthCalendarText string                `json:"birth_calendar_text,omitempty" gorm:"default:''"`
	BirthSortKey      *int64                `json:"birth_sort_key,omitempty"`
	DeathYear         *int                  `json:"death_year,omitempty" gorm:"index"`
	DeathMonth        *int                  `json:"death_month,omitempty"`
	DeathDay          *int                  `json:"death_day,omitempty"`
	DeathPrecision    string                `json:"death_precision,omitempty" gorm:"default:''"`
	DeathCirca        bool                  `json:"death_circa" gorm:"default:false"`
	DeathCalendarText string                `json:"death_calendar_text,omitempty" gorm:"default:''"`
	DeathSortKey      *int64                `json:"death_sort_key,omitempty"`
	PolityID          *uuid.UUID            `json:"polity_id,omitempty" gorm:"type:uuid;index"`
	SourcesJSON       json.RawMessage       `json:"sources,omitempty" gorm:"type:jsonb;default:'[]'" swaggertype:"array,object"`
	Tags              pq.StringArray        `json:"tags" gorm:"type:text[]" swaggertype:"array,string"`
	IsPublic          bool                  `json:"is_public" gorm:"default:true"`
	ProtectionLevel   string                `json:"protection_level" gorm:"not null;default:'open';index"`
	RedirectTo        *uuid.UUID            `json:"redirect_to,omitempty" gorm:"type:uuid;index"`
	ImportBatchID     *uuid.UUID            `json:"import_batch_id,omitempty" gorm:"type:uuid;index"`
	Locations         []PersonLocation      `json:"locations,omitempty" gorm:"-"`
	Aliases           []TimelinePersonAlias `json:"aliases,omitempty" gorm:"-"`
}

func (TimelinePerson) TableName() string { return "timeline_persons" }

// PersonLocation records a historical person's location at a specific time
type PersonLocation struct {
	Base
	PersonID          uuid.UUID       `json:"person_id" gorm:"type:uuid;not null;index"`
	Person            *TimelinePerson `json:"person,omitempty" gorm:"foreignKey:PersonID"`
	Date              time.Time       `json:"date" gorm:"not null;index"`
	EndDate           *time.Time      `json:"end_date,omitempty"`
	StartYear         int             `json:"start_year" gorm:"not null;default:0;index"`
	StartMonth        *int            `json:"start_month,omitempty"`
	StartDay          *int            `json:"start_day,omitempty"`
	StartSeason       string          `json:"start_season,omitempty" gorm:"default:''"`
	StartPrecision    string          `json:"start_precision" gorm:"not null;default:'year'"`
	StartCirca        bool            `json:"start_circa" gorm:"default:false"`
	StartCalendarText string          `json:"start_calendar_text,omitempty" gorm:"default:''"`
	StartSortKey      int64           `json:"start_sort_key" gorm:"not null;default:0;index"`
	EndYear           *int            `json:"end_year,omitempty"`
	EndSortKey        *int64          `json:"end_sort_key,omitempty"`
	PlaceName         string          `json:"place_name" gorm:"not null"`
	PlaceID           *uuid.UUID      `json:"place_id,omitempty" gorm:"type:uuid;index"`
	EventID           *uuid.UUID      `json:"event_id,omitempty" gorm:"type:uuid;index"`
	Latitude          float64         `json:"latitude" gorm:"not null"`
	Longitude         float64         `json:"longitude" gorm:"not null"`
	RouteGeoJSON      string          `json:"route_geojson,omitempty" gorm:"column:route_geojson;type:text"`
	Source            string          `json:"source" gorm:"not null;default:''"` // 来源/参考资料（必填）
	SourcesJSON       json.RawMessage `json:"sources,omitempty" gorm:"type:jsonb;default:'[]'" swaggertype:"array,object"`
	Note              string          `json:"note" gorm:"type:text"`
	ImportBatchID     *uuid.UUID      `json:"import_batch_id,omitempty" gorm:"type:uuid;index"`
}

func (PersonLocation) TableName() string { return "person_locations" }

// TimelineRevision stores a snapshot of a TimelineEvent at a given point in time.
type TimelineRevision struct {
	Base
	EventID       uuid.UUID       `json:"event_id" gorm:"type:uuid;not null;index"`
	EditorID      uuid.UUID       `json:"editor_id" gorm:"type:uuid;not null"`
	Editor        *User           `json:"editor,omitempty" gorm:"foreignKey:EditorID;references:UUID"`
	Title         string          `json:"title"`
	Description   string          `json:"description" gorm:"type:text"`
	Content       string          `json:"content" gorm:"type:text"`
	EventDate     string          `json:"event_date"`
	EndDate       string          `json:"end_date"`
	Location      string          `json:"location"`
	Latitude      *float64        `json:"latitude,omitempty"`
	Longitude     *float64        `json:"longitude,omitempty"`
	Source        string          `json:"source"`
	SourcesJSON   json.RawMessage `json:"sources,omitempty" gorm:"type:jsonb;default:'[]'" swaggertype:"array,object"`
	ChangeSummary string          `json:"change_summary,omitempty"`
	Category      string          `json:"category"`
	Tags          pq.StringArray  `json:"tags" gorm:"type:text[]" swaggertype:"array,string"`
	IsPublic      bool            `json:"is_public"`
}

func (TimelineRevision) TableName() string { return "timeline_revisions" }
