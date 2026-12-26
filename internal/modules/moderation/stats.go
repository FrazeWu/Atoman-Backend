package moderation

import (
	"context"
	"encoding/json"
	"time"
)

// reportActionPattern matches the audit actions written when a queue item is resolved
// ("moderation.<kind>.<action>"); appeal results use an "appeal_" prefix and do not match.
const reportActionPattern = `^moderation\.[a-z_]+\.(uphold|reject|hide|remove|restore)$`

// statsLocation is where "today" starts for the dashboard.
var statsLocation = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}()

// Stats is the moderation dashboard summary beyond the pending counts.
type Stats struct {
	// ResolvedToday counts queue items resolved since local midnight.
	ResolvedToday int64 `json:"resolved_today"`
	// ResolvedWeek counts queue items resolved in the last 7 days.
	ResolvedWeek int64 `json:"resolved_week"`
	// AvgHandlingSeconds is the mean time from first report to resolution over the last 7 days.
	// It is null until resolutions that recorded the first report time exist.
	AvgHandlingSeconds *float64 `json:"avg_handling_seconds"`
	// RuleHitsWeek counts content flagged by review keyword rules in the last 7 days.
	// Block rules reject the write and leave no record, so they are not included.
	RuleHitsWeek int64 `json:"rule_hits_week"`
}

// Stats computes the dashboard summary at the given time.
func (s *Service) Stats(ctx context.Context, now time.Time) (Stats, error) {
	local := now.In(statsLocation)
	dayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, statsLocation)
	weekStart := now.Add(-7 * 24 * time.Hour)
	var out Stats
	db := s.db.WithContext(ctx)
	if err := db.Table("audit_logs").Where("action ~ ? AND created_at >= ? AND deleted_at IS NULL", reportActionPattern, dayStart).Count(&out.ResolvedToday).Error; err != nil {
		return Stats{}, err
	}
	var rows []struct {
		CreatedAt time.Time
		Metadata  string
	}
	if err := db.Table("audit_logs").Select("created_at, metadata").
		Where("action ~ ? AND created_at >= ? AND deleted_at IS NULL", reportActionPattern, weekStart).
		Order("created_at DESC").Limit(5000).Scan(&rows).Error; err != nil {
		return Stats{}, err
	}
	out.ResolvedWeek = int64(len(rows))
	var total float64
	var counted int
	for _, r := range rows {
		var meta struct {
			FirstReportedAt string `json:"first_reported_at"`
		}
		if json.Unmarshal([]byte(r.Metadata), &meta) != nil || meta.FirstReportedAt == "" {
			continue
		}
		first, err := time.Parse(time.RFC3339Nano, meta.FirstReportedAt)
		if err != nil || r.CreatedAt.Before(first) {
			continue
		}
		total += r.CreatedAt.Sub(first).Seconds()
		counted++
	}
	if counted > 0 {
		avg := total / float64(counted)
		out.AvgHandlingSeconds = &avg
	}
	if err := db.Table("content_guard_flags").Where("created_at >= ? AND deleted_at IS NULL", weekStart).Count(&out.RuleHitsWeek).Error; err != nil {
		// The rules tables arrive with a migration; a missing table counts as no hits.
		out.RuleHitsWeek = 0
	}
	return out, nil
}

// firstReportedAt looks up when the item was first reported; false when the item is not in the
// source's first 500 pending entries.
func firstReportedAt(ctx context.Context, src Source, reportID interface{ String() string }) (time.Time, bool) {
	items, err := src.ListPending(ctx, Filter{Limit: 500})
	if err != nil {
		return time.Time{}, false
	}
	for _, it := range items {
		if it.ReportID.String() == reportID.String() {
			return it.FirstReportedAt, !it.FirstReportedAt.IsZero()
		}
	}
	return time.Time{}, false
}
