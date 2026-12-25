// Package monthlystats computes site-wide monthly aggregate counts for admins.
// It only outputs counts; no per-user records are produced or stored.
package monthlystats

import (
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// FirstMonth is the earliest month exposed; data before it is not reported.
	FirstMonth = "2026-12"
	maxMonths  = 12
)

var monthPattern = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)

// ContentStat is the count of one content kind and how many carry a citation.
type ContentStat struct {
	Count        int64   `json:"count"`
	WithCitation int64   `json:"with_citation"`
	CitationRate float64 `json:"citation_rate"`
}

// ClientErrors aggregates browser errors reported during the month.
type ClientErrors struct {
	Total  int64            `json:"total"`
	ByKind map[string]int64 `json:"by_kind"`
}

// Stats is the aggregate for one calendar month (Asia/Shanghai).
type Stats struct {
	Month            string       `json:"month"`
	Complete         bool         `json:"complete"`
	NewAccounts      int64        `json:"new_accounts"`
	ActivePosters    int64        `json:"active_posters"`
	Posts            ContentStat  `json:"posts"`
	Replies          ContentStat  `json:"replies"`
	ShortNotes       ContentStat  `json:"short_notes"`
	DebateEntries    ContentStat  `json:"debate_entries"`
	NewSubscriptions int64        `json:"new_subscriptions"`
	SourceHealth     float64      `json:"source_health"`
	SourceCount      int64        `json:"source_count"`
	ClientErrors     ClientErrors `json:"client_errors"`
	ComputedAt       time.Time    `json:"computed_at"`
}

// Report is the response: months from newest to oldest.
type Report struct {
	Items []Stats `json:"items"`
}

type Service struct {
	db  *gorm.DB
	now func() time.Time
}

func NewService(db *gorm.DB) *Service { return &Service{db: db, now: time.Now} }

func location() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}

func monthStart(t time.Time) time.Time {
	t = t.In(location())
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, location())
}

// Get returns `count` months ending at `month` (default the current month), newest first.
func (s *Service) Get(month string, count int) (Report, error) {
	current := monthStart(s.now())
	end := current
	if month != "" {
		if !monthPattern.MatchString(month) {
			return Report{}, apperr.BadRequest("validation.invalid_request", "Invalid month")
		}
		parsed, err := time.ParseInLocation("2006-01", month, location())
		if err != nil {
			return Report{}, apperr.BadRequest("validation.invalid_request", "Invalid month")
		}
		end = parsed
	}
	if end.After(current) {
		return Report{}, apperr.BadRequest("validation.invalid_request", "Month is in the future")
	}
	if count <= 0 {
		count = 1
	}
	if count > maxMonths {
		return Report{}, apperr.BadRequest("validation.invalid_request", "Too many months")
	}
	first, _ := time.ParseInLocation("2006-01", FirstMonth, location())
	if end.Before(first) {
		return Report{}, apperr.BadRequest("validation.invalid_request", "Month is before statistics began")
	}
	items := make([]Stats, 0, count)
	for i := 0; i < count; i++ {
		m := end.AddDate(0, -i, 0)
		if m.Before(first) {
			break
		}
		stats, err := s.month(m, current)
		if err != nil {
			return Report{}, err
		}
		items = append(items, stats)
	}
	return Report{Items: items}, nil
}

func (s *Service) month(start, current time.Time) (Stats, error) {
	key := start.Format("2006-01")
	if start.Before(current) {
		var snap model.MonthlyStatsSnapshot
		if err := s.db.Where("month = ?", key).Take(&snap).Error; err == nil {
			var cached Stats
			if json.Unmarshal([]byte(snap.Payload), &cached) == nil {
				return cached, nil
			}
		}
	}
	stats, err := s.compute(start)
	if err != nil {
		return Stats{}, err
	}
	stats.Complete = start.Before(current)
	if stats.Complete {
		payload, err := json.Marshal(stats)
		if err == nil {
			// Best effort: a failed cache write must not fail the read.
			_ = s.db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&model.MonthlyStatsSnapshot{
				Month: key, Payload: string(payload), ComputedAt: stats.ComputedAt,
			}).Error
		}
	}
	return stats, nil
}

func (s *Service) compute(start time.Time) (Stats, error) {
	end := start.AddDate(0, 1, 0)
	stats := Stats{Month: start.Format("2006-01"), ComputedAt: s.now().UTC()}
	scalar := func(dest any, query string, args ...any) error {
		return s.db.Raw(query, args...).Scan(dest).Error
	}
	if err := scalar(&stats.NewAccounts, `SELECT COUNT(*) FROM "Users" WHERE created_at >= ? AND created_at < ? AND deleted_at IS NULL`, start, end); err != nil {
		return Stats{}, err
	}
	if err := scalar(&stats.ActivePosters, `
		SELECT COUNT(*) FROM (
			SELECT user_id AS uid FROM posts WHERE status = 'published' AND deleted_at IS NULL AND created_at >= @s AND created_at < @e
			UNION SELECT author_id FROM comment_entries WHERE status = 'active' AND deleted_at IS NULL AND created_at >= @s AND created_at < @e
			UNION SELECT user_id FROM short_notes WHERE deleted_at IS NULL AND created_at >= @s AND created_at < @e
			UNION SELECT user_id FROM debate_entries WHERE status = 'active' AND deleted_at IS NULL AND created_at >= @s AND created_at < @e
		) u`, map[string]any{"s": start, "e": end}); err != nil {
		return Stats{}, err
	}
	kinds := []struct {
		dest       *ContentStat
		table      string
		where      string
		sourceType string
	}{
		{&stats.Posts, "posts", "status = 'published'", "post"},
		{&stats.Replies, "comment_entries", "status = 'active'", "comment"},
		{&stats.ShortNotes, "short_notes", "TRUE", "short_note"},
		{&stats.DebateEntries, "debate_entries", "status = 'active'", "debate_entry"},
	}
	for _, k := range kinds {
		if err := scalar(&k.dest.Count, fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE %s AND deleted_at IS NULL AND created_at >= ? AND created_at < ?`, k.table, k.where), start, end); err != nil {
			return Stats{}, err
		}
		if err := scalar(&k.dest.WithCitation, fmt.Sprintf(`
			SELECT COUNT(DISTINCT cr.source_id) FROM content_references cr
			JOIN %s t ON t.id = cr.source_id
			WHERE cr.source_type = ? AND cr.target_type <> 'user' AND cr.deleted_at IS NULL
			  AND %s AND t.deleted_at IS NULL AND t.created_at >= ? AND t.created_at < ?`, k.table, qualify(k.where, "t")), k.sourceType, start, end); err != nil {
			return Stats{}, err
		}
		if k.dest.Count > 0 {
			k.dest.CitationRate = float64(k.dest.WithCitation) / float64(k.dest.Count)
		}
	}
	if err := scalar(&stats.NewSubscriptions, `SELECT COUNT(*) FROM subscriptions WHERE created_at >= ? AND created_at < ? AND deleted_at IS NULL`, start, end); err != nil {
		return Stats{}, err
	}
	var health struct{ Total, Healthy int64 }
	if err := scalar(&health, `
		SELECT COUNT(*) AS total,
		       COUNT(*) FILTER (WHERE fetch_consecutive_failures = 0 AND fetch_last_success_at IS NOT NULL) AS healthy
		FROM feed_sources
		WHERE source_type = 'external_rss' AND hidden = FALSE AND deleted_at IS NULL AND last_fetched_at IS NOT NULL`); err != nil {
		return Stats{}, err
	}
	stats.SourceCount = health.Total
	if health.Total > 0 {
		stats.SourceHealth = float64(health.Healthy) / float64(health.Total)
	}
	stats.ClientErrors = ClientErrors{ByKind: map[string]int64{}}
	var rows []struct {
		Kind  string
		Total int64
	}
	// client_error_daily keys days as UTC dates.
	utcFrom, utcTo := start.UTC().Format("2006-01-02"), end.UTC().Format("2006-01-02")
	if err := s.db.Raw(`SELECT kind, COALESCE(SUM(count), 0) AS total FROM client_error_daily WHERE day >= ? AND day < ? GROUP BY kind`, utcFrom, utcTo).Scan(&rows).Error; err != nil {
		return Stats{}, err
	}
	for _, row := range rows {
		stats.ClientErrors.ByKind[row.Kind] = row.Total
		stats.ClientErrors.Total += row.Total
	}
	return stats, nil
}

// qualify prefixes a bare "status = ..." condition with the table alias.
func qualify(where, alias string) string {
	if where == "TRUE" {
		return where
	}
	return alias + "." + where
}
