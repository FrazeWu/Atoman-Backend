package model

import "github.com/google/uuid"

type MovieContentReview struct {
	Base
	WorkID    uuid.UUID `json:"target_id" gorm:"type:uuid;not null;uniqueIndex:idx_movie_content_review,priority:1"`
	ContentID uuid.UUID `json:"content_id" gorm:"type:uuid;not null;uniqueIndex:idx_movie_content_review,priority:2"`
	CreatedBy uuid.UUID `json:"created_by" gorm:"type:uuid;not null;index"`
	Spoiler   bool      `json:"spoiler" gorm:"not null;default:false"`
}

func (MovieContentReview) TableName() string { return "movie_content_reviews" }

type MoviePersonExternalID struct {
	Base
	PersonID   uuid.UUID   `json:"person_id" gorm:"type:uuid;not null;index"`
	Person     MoviePerson `json:"-" gorm:"foreignKey:PersonID;constraint:OnDelete:RESTRICT"`
	Provider   string      `json:"provider" gorm:"not null;uniqueIndex:idx_movie_person_external,priority:1"`
	ExternalID string      `json:"external_id" gorm:"not null;uniqueIndex:idx_movie_person_external,priority:2"`
}

func (MoviePersonExternalID) TableName() string { return "movie_person_external_ids" }
