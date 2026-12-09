package blog

import (
	"time"

	"atoman/internal/model"

	"github.com/google/uuid"
)

// BlogCollection is the canonical runtime projection of a content collection.
type BlogCollection struct {
	ID          uuid.UUID      `json:"id"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	ChannelID   uuid.UUID      `json:"channel_id"`
	Channel     *model.Channel `json:"channel,omitempty"`
	CreatedBy   *uuid.UUID     `json:"created_by,omitempty"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	CoverURL    string         `json:"cover_url"`
	IsDefault   bool           `json:"is_default"`
}

// BlogContent is the canonical runtime projection of a blog content entry.
// BlogContent is the canonical runtime projection of a blog content entry.
type BlogContent struct {
	ID                   uuid.UUID
	CreatedAt            time.Time
	UpdatedAt            time.Time
	UserID               uuid.UUID
	User                 *model.User
	ChannelID            *uuid.UUID
	Channel              *model.Channel
	CollectionID         *uuid.UUID
	Collection           *BlogCollection
	Collections          []BlogCollection
	CollectionPosition   int
	CollectionConflict   bool
	Title                string
	Content              string
	Summary              string
	LanguageCode         string
	CoverURL             string
	Status               string
	Visibility           string
	Pinned               bool
	ScheduledAt          *time.Time
	PublishedAt          *time.Time
	ViewCount            int64
	BookmarksCount       int64
	RatingScore          float64
	RatingCount          int64
	ViewerRating         *int
	WeightedRatingScore  *float64
	WeightedRatingCount  int
	WeightedRatingActive bool
	Tags                 []string
}
