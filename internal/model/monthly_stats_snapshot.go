package model

import "time"

// MonthlyStatsSnapshot stores the aggregate counts of a finished month.
// Payload holds only site-wide counts, never user identifiers.
type MonthlyStatsSnapshot struct {
	Month      string    `gorm:"primaryKey;size:7"`
	Payload    string    `gorm:"type:jsonb;not null"`
	ComputedAt time.Time `gorm:"not null"`
}

func (MonthlyStatsSnapshot) TableName() string { return "monthly_stats_snapshots" }
