package model

import (
	"github.com/google/uuid"
	"time"
)

// WorkID is a catalog UUID (work or season); episodes are never rating targets.
type MovieRating struct {
	Base
	UserID uuid.UUID `json:"-" gorm:"type:uuid;not null;uniqueIndex:idx_movie_rating_user_target,priority:1"`
	WorkID uuid.UUID `json:"target_id" gorm:"type:uuid;not null;index;uniqueIndex:idx_movie_rating_user_target,priority:2"`
	Score  int       `json:"score" gorm:"not null;check:chk_movie_rating_score,score BETWEEN 1 AND 10"`
}

func (MovieRating) TableName() string { return "movie_ratings" }

type MovieWatch struct {
	Base
	UserID    uuid.UUID `json:"-" gorm:"type:uuid;not null;uniqueIndex:idx_movie_watch_user_work,priority:1"`
	WorkID    uuid.UUID `json:"work_id" gorm:"type:uuid;not null;index;uniqueIndex:idx_movie_watch_user_work,priority:2"`
	Status    string    `json:"status" gorm:"not null;check:chk_movie_watch_status,status IN ('want','watching','watched')"`
	WatchedOn string    `json:"watched_on,omitempty" gorm:"type:varchar(10)"`
	Tags      []string  `json:"tags" gorm:"serializer:json;type:jsonb"`
	Public    bool      `json:"public" gorm:"not null;default:false"`
}

func (MovieWatch) TableName() string { return "movie_watches" }

type MovieReview struct {
	Base
	UserID  uuid.UUID `json:"user_id" gorm:"type:uuid;not null;uniqueIndex:idx_movie_review_user_work,priority:1"`
	WorkID  uuid.UUID `json:"target_id" gorm:"type:uuid;not null;index;uniqueIndex:idx_movie_review_user_work,priority:2"`
	Body    string    `json:"body" gorm:"type:text;not null"`
	Spoiler bool      `json:"spoiler" gorm:"not null;default:false"`
	Public  bool      `json:"public" gorm:"not null;default:false"`
}

func (MovieReview) TableName() string { return "movie_reviews" }

type MovieList struct {
	Base
	UserID      uuid.UUID   `json:"user_id" gorm:"type:uuid;not null;index"`
	Title       string      `json:"title" gorm:"not null"`
	Description string      `json:"description,omitempty" gorm:"type:text"`
	Public      bool        `json:"public" gorm:"not null;default:false;index"`
	WorkIDs     []uuid.UUID `json:"work_ids" gorm:"serializer:json;type:jsonb"`
}

func (MovieList) TableName() string { return "movie_lists" }

type MovieListBookmark struct {
	Base
	UserID uuid.UUID `json:"-" gorm:"type:uuid;not null;uniqueIndex:idx_movie_list_bookmark,priority:1"`
	ListID uuid.UUID `json:"list_id" gorm:"type:uuid;not null;uniqueIndex:idx_movie_list_bookmark,priority:2"`
}

func (MovieListBookmark) TableName() string { return "movie_list_bookmarks" }

type MovieReviewReport struct {
	Base
	UserID     uuid.UUID  `json:"user_id" gorm:"type:uuid;not null;uniqueIndex:idx_movie_report,priority:1"`
	ReviewID   uuid.UUID  `json:"review_id" gorm:"type:uuid;not null;uniqueIndex:idx_movie_report,priority:2"`
	Reason     string     `json:"reason" gorm:"type:text;not null"`
	Status     string     `json:"status" gorm:"not null;default:'pending'"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
}

func (MovieReviewReport) TableName() string { return "movie_review_reports" }
