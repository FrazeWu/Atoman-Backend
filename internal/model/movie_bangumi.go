package model

import (
	"github.com/google/uuid"
	"time"
)

// MovieBangumiMatch is private, source-specific metadata. Never treat
// series_reference as an authoritative season ID or automatically publish
// source text under the canonical catalog's CC0 terms.
type MovieBangumiMatch struct {
	BangumiID         int64     `json:"-" gorm:"primaryKey;autoIncrement:false"`
	WorkID            uuid.UUID `json:"-" gorm:"type:uuid;not null;index:idx_movie_bangumi_work"`
	Work              MovieWork `json:"-" gorm:"foreignKey:WorkID;constraint:OnDelete:RESTRICT"`
	QID               string    `json:"-" gorm:"column:qid;not null"`
	Kind              string    `json:"-" gorm:"type:varchar(8);not null;check:chk_movie_bangumi_kind,kind IN ('movie','tv')"`
	MatchStatus       string    `json:"-" gorm:"not null;index:idx_movie_bangumi_status;check:chk_movie_bangumi_status,match_status IN ('work_match','series_reference','review')"`
	MatchReason       string    `json:"-" gorm:"not null"`
	SourceTitle       string    `json:"-" gorm:"not null"`
	OriginalTitle     string    `json:"-" gorm:"not null;default:''"`
	ChineseTitle      string    `json:"-" gorm:"not null;default:''"`
	SourceReleaseDate string    `json:"-" gorm:"not null;default:''"`
	SourceSummary     string    `json:"-" gorm:"type:text;not null;default:''"`
	EpisodeCount      int       `json:"-" gorm:"not null;default:0;check:chk_movie_bangumi_episodes,episode_count >= 0"`
	CreditCount       int       `json:"-" gorm:"not null;default:0;check:chk_movie_bangumi_credits,credit_count >= 0"`
	SourceURL         string    `json:"-" gorm:"not null"`
	SourceLicense     string    `json:"-" gorm:"not null"`
	ArchiveVersion    string    `json:"-" gorm:"not null"`
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

func (MovieBangumiMatch) TableName() string { return "movie_bangumi_matches" }
