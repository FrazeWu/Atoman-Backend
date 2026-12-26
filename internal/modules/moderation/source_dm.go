package moderation

import (
	"context"
	"time"

	"atoman/internal/model"
	"atoman/internal/modules/dm"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const KindDM = "dm"

// DMSource adapts private message reports (dm_message_reports).
type DMSource struct {
	db      *gorm.DB
	service *dm.Service
}

func NewDMSource(db *gorm.DB, service *dm.Service) *DMSource {
	return &DMSource{db: db, service: service}
}

func (s *DMSource) Kind() string { return KindDM }

func (s *DMSource) ListPending(ctx context.Context, f Filter) ([]QueueItem, error) {
	var rows []groupedRow
	err := s.db.WithContext(ctx).Raw(`
		SELECT 'dm_message' AS target_type, message_id AS target_id,
		       (array_agg(id ORDER BY created_at DESC, id DESC))[1] AS report_id,
		       COUNT(DISTINCT reporter_user_id) AS reporters,
		       string_agg(DISTINCT reporter_user_id::text, ',') AS reporter_ids,
		       mode() WITHIN GROUP (ORDER BY reason) AS top_reason,
		       MIN(created_at) AS first, MAX(created_at) AS last,
		       (array_agg(snapshot_content ORDER BY created_at DESC, id DESC))[1] AS snapshot
		FROM dm_message_reports
		WHERE status = ? AND deleted_at IS NULL
		GROUP BY message_id
		ORDER BY MAX(created_at) DESC
		LIMIT ?`, model.DMReportPending, f.Limit).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	items := make([]QueueItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, QueueItem{
			ReportID: r.ReportID, TargetType: r.TargetType, TargetID: r.TargetID,
			TargetTitle: "私信", TargetExcerpt: excerpt(r.Snapshot),
			ReporterCount: r.Reporters, TopReason: r.TopReason,
			FirstReportedAt: r.First, LastReportedAt: r.Last,
			Priority: priorityOf(ctx, s.db, r),
		})
	}
	return items, nil
}

func (s *DMSource) CountPending(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM (
			SELECT 1 FROM dm_message_reports WHERE status = ? AND deleted_at IS NULL GROUP BY message_id
		) grouped`, model.DMReportPending).Scan(&n).Error
	return n, err
}

// Resolve: uphold marks the report resolved, reject dismisses it. Messages have no hidden
// state to change, so hide, remove and restore are not supported.
func (s *DMSource) Resolve(ctx context.Context, actor authctx.CurrentUser, reportID uuid.UUID, in ResolveInput) error {
	var status string
	switch in.Action {
	case ActionUphold:
		status = model.DMReportResolved
	case ActionReject:
		status = model.DMReportDismissed
	default:
		return apperr.BadRequest("moderation.action_unsupported", "this report kind does not support that action")
	}
	var report model.DMMessageReport
	if err := s.db.WithContext(ctx).First(&report, "id = ?", reportID).Error; err != nil {
		return apperr.NotFound("dm.report_not_found", "Report not found")
	}
	if _, err := s.service.ReviewReport(ctx, actor, reportID, dm.ReviewReportInput{Status: status}); err != nil {
		return err
	}
	return s.db.WithContext(ctx).Model(&model.DMMessageReport{}).
		Where("message_id = ? AND status = ? AND id <> ?", report.MessageID, model.DMReportPending, reportID).
		Updates(map[string]any{"status": status, "reviewed_by_user_id": actor.ID, "reviewed_at": time.Now()}).Error
}
