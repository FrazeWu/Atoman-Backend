package moderation

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"atoman/internal/model"
	"atoman/internal/modules/forum_moderation"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/reportweight"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const KindForum = "forum"

// ForumSource adapts forum topic reports (forum_reports).
type ForumSource struct {
	db      *gorm.DB
	service *forum_moderation.Service
}

func NewForumSource(db *gorm.DB, service *forum_moderation.Service) *ForumSource {
	return &ForumSource{db: db, service: service}
}

func (s *ForumSource) Kind() string { return KindForum }

type groupedRow struct {
	TargetType  string
	TargetID    uuid.UUID
	ReportID    uuid.UUID
	Reporters   int
	ReporterIDs string
	TopReason   string
	First       time.Time
	Last        time.Time
	Snapshot    string
}

func (s *ForumSource) ListPending(ctx context.Context, f Filter) ([]QueueItem, error) {
	var rows []groupedRow
	err := s.db.WithContext(ctx).Raw(`
		SELECT target_type, target_id,
		       (array_agg(id ORDER BY created_at DESC, id DESC))[1] AS report_id,
		       COUNT(DISTINCT user_id) AS reporters,
		       string_agg(DISTINCT user_id::text, ',') AS reporter_ids,
		       mode() WITHIN GROUP (ORDER BY reason) AS top_reason,
		       MIN(created_at) AS first, MAX(created_at) AS last
		FROM forum_reports
		WHERE status = 'open' AND deleted_at IS NULL
		GROUP BY target_type, target_id
		ORDER BY MAX(created_at) DESC
		LIMIT ?`, f.Limit).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.TargetID)
	}
	topics := map[uuid.UUID]model.ForumTopic{}
	if len(ids) > 0 {
		var found []model.ForumTopic
		if err := s.db.WithContext(ctx).Unscoped().Select("id", "title", "content").Where("id IN ?", ids).Find(&found).Error; err != nil {
			return nil, err
		}
		for _, t := range found {
			topics[t.ID] = t
		}
	}
	items := make([]QueueItem, 0, len(rows))
	for _, r := range rows {
		topic := topics[r.TargetID]
		items = append(items, QueueItem{
			ReportID: r.ReportID, TargetType: r.TargetType, TargetID: r.TargetID,
			TargetTitle: topic.Title, TargetExcerpt: excerpt(topic.Content),
			ReporterCount: r.Reporters, TopReason: r.TopReason,
			FirstReportedAt: r.First, LastReportedAt: r.Last,
			Priority: priorityOf(ctx, s.db, r),
		})
	}
	return items, nil
}

func (s *ForumSource) CountPending(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM (
			SELECT 1 FROM forum_reports WHERE status = 'open' AND deleted_at IS NULL GROUP BY target_type, target_id
		) grouped`).Scan(&n).Error
	return n, err
}

func (s *ForumSource) Resolve(ctx context.Context, actor authctx.CurrentUser, reportID uuid.UUID, in ResolveInput) error {
	var report model.ForumReport
	if err := s.db.WithContext(ctx).First(&report, "id = ?", reportID).Error; err != nil {
		return apperr.NotFound("forum.report_not_found", "Forum report not found")
	}
	switch in.Action {
	case ActionHide:
		if _, err := s.service.HideTopic(actor, report.TargetID); err != nil {
			return err
		}
	case ActionRestore:
		if _, err := s.service.RestoreTopic(actor, report.TargetID); err != nil {
			return err
		}
	case ActionUphold, ActionReject:
	default:
		return apperr.BadRequest("moderation.action_unsupported", "this report kind does not support that action")
	}
	if _, err := s.service.ResolveReportWithNote(actor, reportID, forum_moderation.ResolveReportRequest{ReviewNote: in.Reason}); err != nil {
		return err
	}
	// Close the other pending reports on the same topic with the same decision.
	return s.db.WithContext(ctx).Model(&model.ForumReport{}).
		Where("target_type = ? AND target_id = ? AND status = ? AND id <> ?", report.TargetType, report.TargetID, "open", reportID).
		Updates(map[string]any{"status": "resolved", "reviewed_by": actor.ID, "review_note": in.Reason}).Error
}

func excerpt(text string) string {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) <= 120 {
		return text
	}
	return string([]rune(text)[:120])
}

func truncate(text string, limit int) string {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit])
}

// priorityOf is the sum of the distinct reporters' evaluation weights.
func priorityOf(ctx context.Context, db *gorm.DB, r groupedRow) float64 {
	return reportweight.Sum(ctx, db, reportweight.ParseIDs(r.ReporterIDs))
}
