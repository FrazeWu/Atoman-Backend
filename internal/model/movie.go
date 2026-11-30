package model

import "github.com/google/uuid"

const (
	MovieKindFilm      = "movie"
	MovieKindSeries    = "tv"
	MovieStatusDraft   = "draft"
	MovieStatusActive  = "active"
	MovieStatusRetired = "retired"
	MovieStatusMerged  = "merged"
)

// MovieWork stores catalog metadata, never a playable media file.
type MovieWork struct {
	Base
	Kind             string               `json:"kind" gorm:"type:varchar(8);not null;index;check:chk_movie_kind,kind IN ('movie','tv')"`
	Title            string               `json:"title" gorm:"not null"`
	LocalizedTitle   *MovieLocalizedTitle `json:"localized_title,omitempty" gorm:"-"`
	OriginalTitle    string               `json:"original_title,omitempty"`
	Description      string               `json:"description,omitempty" gorm:"type:text"`
	ReleaseYear      *int                 `json:"release_year,omitempty" gorm:"index"`
	ReleaseDate      string               `json:"release_date,omitempty" gorm:"type:varchar(10)"`
	RuntimeMinutes   *int                 `json:"runtime_minutes,omitempty"`
	OriginalLanguage string               `json:"original_language,omitempty"`
	Genres           []string             `json:"genres" gorm:"serializer:json;type:jsonb"`
	Countries        []string             `json:"countries" gorm:"serializer:json;type:jsonb"`
	PosterURL        string               `json:"poster_url,omitempty"`
	LifecycleStatus  string               `json:"lifecycle_status" gorm:"not null;default:'draft';index;check:chk_movie_status,lifecycle_status IN ('draft','active','retired','merged')"`
	RedirectTo       *uuid.UUID           `json:"-" gorm:"type:uuid;index"`
}

func (MovieWork) TableName() string { return "movie_works" }

type MovieCategory struct {
	Base
	WorkID   uuid.UUID `json:"work_id" gorm:"type:uuid;not null;uniqueIndex:idx_movie_work_category,priority:1"`
	Work     MovieWork `json:"-" gorm:"foreignKey:WorkID;constraint:OnDelete:RESTRICT"`
	Category string    `json:"category" gorm:"type:varchar(20);not null;index;uniqueIndex:idx_movie_work_category,priority:2;check:chk_movie_category,category IN ('movie','series','animation','documentary','variety','other')"`
}

func (MovieCategory) TableName() string { return "movie_categories" }

type MovieAlias struct {
	Base
	WorkID uuid.UUID `json:"work_id" gorm:"type:uuid;not null;uniqueIndex:idx_movie_work_alias,priority:1"`
	Work   MovieWork `json:"-" gorm:"foreignKey:WorkID;constraint:OnDelete:RESTRICT"`
	Title  string    `json:"title" gorm:"not null;uniqueIndex:idx_movie_work_alias,priority:2"`
}

func (MovieAlias) TableName() string { return "movie_aliases" }

type MovieSeason struct {
	Base
	WorkID          uuid.UUID `json:"work_id" gorm:"type:uuid;not null;uniqueIndex:idx_movie_work_season,priority:1"`
	Work            MovieWork `json:"-" gorm:"foreignKey:WorkID;constraint:OnDelete:RESTRICT"`
	Number          int       `json:"number" gorm:"not null;uniqueIndex:idx_movie_work_season,priority:2;check:chk_movie_season_number,number >= 0"`
	Title           string    `json:"title,omitempty"`
	Description     string    `json:"description,omitempty" gorm:"type:text"`
	ReleaseDate     string    `json:"release_date,omitempty" gorm:"type:varchar(10)"`
	PosterURL       string    `json:"poster_url,omitempty"`
	LifecycleStatus string    `json:"lifecycle_status" gorm:"not null;default:'draft';index;check:chk_movie_season_status,lifecycle_status IN ('draft','active','retired','merged')"`
}

func (MovieSeason) TableName() string { return "movie_seasons" }

type MovieEpisode struct {
	Base
	SeasonID        uuid.UUID   `json:"season_id" gorm:"type:uuid;not null;uniqueIndex:idx_movie_season_episode,priority:1"`
	Season          MovieSeason `json:"-" gorm:"foreignKey:SeasonID;constraint:OnDelete:RESTRICT"`
	Number          int         `json:"number" gorm:"not null;uniqueIndex:idx_movie_season_episode,priority:2;check:chk_movie_episode_number,number >= 0"`
	Title           string      `json:"title,omitempty"`
	ReleaseDate     string      `json:"release_date,omitempty" gorm:"type:varchar(10)"`
	RuntimeMinutes  *int        `json:"runtime_minutes,omitempty"`
	LifecycleStatus string      `json:"lifecycle_status" gorm:"not null;default:'draft';index;check:chk_movie_episode_status,lifecycle_status IN ('draft','active','retired','merged')"`
}

func (MovieEpisode) TableName() string { return "movie_episodes" }

type MoviePerson struct {
	Base
	Name            string `json:"name" gorm:"not null"`
	OriginalName    string `json:"original_name,omitempty"`
	Biography       string `json:"biography,omitempty" gorm:"type:text"`
	PortraitURL     string `json:"portrait_url,omitempty"`
	LifecycleStatus string `json:"lifecycle_status" gorm:"not null;default:'draft';index;check:chk_movie_person_status,lifecycle_status IN ('draft','active','retired','merged')"`
}

func (MoviePerson) TableName() string { return "movie_people" }

type MovieCredit struct {
	Base
	WorkID       uuid.UUID   `json:"work_id" gorm:"type:uuid;not null;uniqueIndex:idx_movie_credit,priority:1"`
	Work         MovieWork   `json:"-" gorm:"foreignKey:WorkID;constraint:OnDelete:RESTRICT"`
	PersonID     uuid.UUID   `json:"person_id" gorm:"type:uuid;not null;index;uniqueIndex:idx_movie_credit,priority:2"`
	Person       MoviePerson `json:"person" gorm:"foreignKey:PersonID;constraint:OnDelete:RESTRICT"`
	Role         string      `json:"role" gorm:"type:varchar(64);not null;uniqueIndex:idx_movie_credit,priority:3"`
	Character    string      `json:"character,omitempty" gorm:"not null;default:'';uniqueIndex:idx_movie_credit,priority:4"`
	DisplayOrder int         `json:"display_order" gorm:"not null;default:0"`
}

func (MovieCredit) TableName() string { return "movie_credits" }

// MovieExternalWorkID separates provider namespaces (TMDB movie and tv IDs overlap).
type MovieExternalWorkID struct {
	Base
	WorkID     uuid.UUID `json:"work_id" gorm:"type:uuid;not null;index"`
	Work       MovieWork `json:"-" gorm:"foreignKey:WorkID;constraint:OnDelete:RESTRICT"`
	Provider   string    `json:"provider" gorm:"type:varchar(32);not null;uniqueIndex:idx_movie_external_work_id,priority:1"`
	Namespace  string    `json:"namespace" gorm:"type:varchar(32);not null;uniqueIndex:idx_movie_external_work_id,priority:2"`
	ExternalID string    `json:"external_id" gorm:"type:varchar(128);not null;uniqueIndex:idx_movie_external_work_id,priority:3"`
	SourceURL  string    `json:"source_url,omitempty"`
}

func (MovieExternalWorkID) TableName() string { return "movie_external_work_ids" }
