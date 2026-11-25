package model

import (
	"encoding/json"

	"github.com/google/uuid"
)

// TimelineGeoLayer defines a historical map layer (e.g., Spring & Autumn polities, pre-Qin waterways).
type TimelineGeoLayer struct {
	Base
	Slug           string `json:"slug" gorm:"uniqueIndex"`
	Name           string `json:"name" gorm:"not null"`
	LayerKind      string `json:"layer_kind" gorm:"not null;default:'polity_territory'"` // polity_territory / waterway / settlement / coast
	Description    string `json:"description,omitempty" gorm:"type:text"`
	MinYear        int    `json:"min_year" gorm:"not null"`
	MaxYear        int    `json:"max_year" gorm:"not null"`
	DefaultVisible bool   `json:"default_visible" gorm:"default:true"`
	SortOrder      int    `json:"sort_order" gorm:"not null;default:0"`
}

func (TimelineGeoLayer) TableName() string { return "timeline_geo_layers" }

// TimelineGeoFeature represents a temporal-interval GIS feature (Polygon, MultiPolygon, LineString, Point).
type TimelineGeoFeature struct {
	Base
	UserID          uuid.UUID       `json:"user_id" gorm:"type:uuid;not null"`
	LayerID         uuid.UUID       `json:"layer_id" gorm:"type:uuid;not null;index"`
	Name            string          `json:"name" gorm:"not null;index"`
	ModernName      string          `json:"modern_name,omitempty" gorm:"default:''"`
	PolityID        *uuid.UUID      `json:"polity_id,omitempty" gorm:"type:uuid;index"`
	PlaceID         *uuid.UUID      `json:"place_id,omitempty" gorm:"type:uuid;index"`
	ValidFromYear   int             `json:"valid_from_year" gorm:"not null;index"`
	ValidToYear     int             `json:"valid_to_year" gorm:"not null;index"`
	ColorHex        string          `json:"color_hex" gorm:"not null;default:'#5b4b8a'"`
	GeometryType    string          `json:"geometry_type" gorm:"not null"` // Polygon / MultiPolygon / LineString / Point
	GeoJSONText     string          `json:"geojson" gorm:"type:text;not null"`
	PropertiesJSON  json.RawMessage `json:"properties" gorm:"type:jsonb;not null;default:'{}'" swaggertype:"object"`
	ChangeNote      string          `json:"change_note,omitempty" gorm:"type:text"` // 当年变迁摘要
	SourcesJSON     json.RawMessage `json:"sources" gorm:"type:jsonb;not null;default:'[]'" swaggertype:"array,object"`
	ProtectionLevel string          `json:"protection_level" gorm:"not null;default:'open';index"`
}

func (TimelineGeoFeature) TableName() string { return "timeline_geo_features" }
