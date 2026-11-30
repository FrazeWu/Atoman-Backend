package model

import (
	"github.com/google/uuid"
	"time"
)

// MovieZhWikiTitle holds an independently attributed encyclopedia title.
type MovieZhWikiTitle struct {
	WorkID        uuid.UUID `json:"-" gorm:"type:uuid;primaryKey"`
	Work          MovieWork `json:"-" gorm:"foreignKey:WorkID;constraint:OnDelete:RESTRICT"`
	QID           string    `json:"-" gorm:"column:qid;not null;unique"`
	PageID        int64     `json:"-" gorm:"not null;unique;check:chk_movie_zhwiki_page,page_id>0"`
	ArticleTitle  string    `json:"-" gorm:"not null"`
	DisplayTitle  string    `json:"-" gorm:"not null"`
	SourceURL     string    `json:"-" gorm:"not null"`
	SourceLicense string    `json:"-" gorm:"not null"`
	SnapshotDate  string    `json:"-" gorm:"not null"`
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (MovieZhWikiTitle) TableName() string { return "movie_zhwiki_titles" }

// MovieLocalizedTitle is optional display metadata; canonical fields remain unchanged.
type MovieLocalizedTitle struct {
	Title     string `json:"title"`
	Provider  string `json:"provider"`
	SourceURL string `json:"source_url"`
	License   string `json:"license"`
}
