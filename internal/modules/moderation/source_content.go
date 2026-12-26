package moderation

import (
	"context"

	"atoman/internal/handlers"
	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const KindContent = "content"

// ContentSource adapts reports on debates, videos, podcast episodes and music (content_reports).
type ContentSource struct{ db *gorm.DB }

func NewContentSource(db *gorm.DB) *ContentSource { return &ContentSource{db: db} }

func (s *ContentSource) Kind() string { return KindContent }

func (s *ContentSource) ListPending(ctx context.Context, f Filter) ([]QueueItem, error) {
	var rows []groupedRow
	err := s.db.WithContext(ctx).Raw(`
		SELECT target_type, target_id,
		       (array_agg(id ORDER BY created_at DESC, id DESC))[1] AS report_id,
		       COUNT(DISTINCT reporter_id) AS reporters,
		       string_agg(DISTINCT reporter_id::text, ',') AS reporter_ids,
		       mode() WITHIN GROUP (ORDER BY reason) AS top_reason,
		       MIN(created_at) AS first, MAX(created_at) AS last
		FROM content_reports
		WHERE status = 'pending' AND deleted_at IS NULL
		GROUP BY target_type, target_id
		ORDER BY MAX(created_at) DESC
		LIMIT ?`, f.Limit).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	titles, err := s.titles(ctx, rows)
	if err != nil {
		return nil, err
	}
	items := make([]QueueItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, QueueItem{
			ReportID: r.ReportID, TargetType: r.TargetType, TargetID: r.TargetID,
			TargetTitle:   titles[r.TargetID],
			ReporterCount: r.Reporters, TopReason: r.TopReason,
			FirstReportedAt: r.First, LastReportedAt: r.Last,
			Priority: priorityOf(ctx, s.db, r),
		})
	}
	return items, nil
}

// titles looks up display titles for the target types whose tables expose one.
func (s *ContentSource) titles(ctx context.Context, rows []groupedRow) (map[uuid.UUID]string, error) {
	lookups := map[string]struct{ table, column string }{
		"debate_topic":   {"debates", "title"},
		"debate_entry":   {"debate_entries", "COALESCE(NULLIF(title, ''), left(content, 80))"},
		"video":          {"videos", "title"},
		"music_album":    {"albums", "title"},
		"music_song":     {"songs", "title"},
		"music_playlist": {"playlists", "name"},
	}
	byType := map[string][]uuid.UUID{}
	for _, r := range rows {
		if _, ok := lookups[r.TargetType]; ok {
			byType[r.TargetType] = append(byType[r.TargetType], r.TargetID)
		}
	}
	result := map[uuid.UUID]string{}
	for targetType, ids := range byType {
		l := lookups[targetType]
		var found []struct {
			ID    uuid.UUID
			Title string
		}
		if err := s.db.WithContext(ctx).Table(l.table).Select("id, "+l.column+" AS title").Where("id IN ?", ids).Scan(&found).Error; err != nil {
			// A missing optional table must not break the whole queue.
			continue
		}
		for _, f := range found {
			result[f.ID] = f.Title
		}
	}
	return result, nil
}

func (s *ContentSource) CountPending(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM (
			SELECT 1 FROM content_reports WHERE status = 'pending' AND deleted_at IS NULL GROUP BY target_type, target_id
		) grouped`).Scan(&n).Error
	return n, err
}

// Resolve: uphold or reject only. The target types here have no shared hide or remove
// handling yet, so those actions are not supported.
func (s *ContentSource) Resolve(ctx context.Context, actor authctx.CurrentUser, reportID uuid.UUID, in ResolveInput) error {
	var decision string
	switch in.Action {
	case ActionUphold:
		decision = "upheld"
	case ActionReject:
		decision = "rejected"
	default:
		return apperr.BadRequest("moderation.action_unsupported", "this report kind does not support that action")
	}
	var report model.ContentReport
	if err := s.db.WithContext(ctx).First(&report, "id = ? AND status = ?", reportID, "pending").Error; err != nil {
		return apperr.NotFound("content.report_not_found", "report not found")
	}
	_, err := handlers.ApplyContentReportDecision(s.db.WithContext(ctx), actor.ID, reportID, decision, in.Reason, true)
	return err
}
