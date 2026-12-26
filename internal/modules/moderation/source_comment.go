package moderation

import (
	"context"
	"time"

	"atoman/internal/model"
	"atoman/internal/modules/comment"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const KindComment = "comment"

// CommentSource adapts comment reports (comment_reports).
type CommentSource struct {
	db      *gorm.DB
	service *comment.Service
	now     func() time.Time
}

func NewCommentSource(db *gorm.DB, service *comment.Service) *CommentSource {
	return &CommentSource{db: db, service: service, now: time.Now}
}

func (s *CommentSource) Kind() string { return KindComment }

func (s *CommentSource) ListPending(ctx context.Context, f Filter) ([]QueueItem, error) {
	var rows []groupedRow
	err := s.db.WithContext(ctx).Raw(`
		SELECT 'comment' AS target_type, comment_id AS target_id,
		       (array_agg(id ORDER BY created_at DESC, id DESC))[1] AS report_id,
		       COUNT(DISTINCT reporter_id) AS reporters,
		       string_agg(DISTINCT reporter_id::text, ',') AS reporter_ids,
		       mode() WITHIN GROUP (ORDER BY reason) AS top_reason,
		       MIN(created_at) AS first, MAX(created_at) AS last
		FROM comment_reports
		WHERE status = ? AND deleted_at IS NULL
		GROUP BY comment_id
		ORDER BY MAX(created_at) DESC
		LIMIT ?`, comment.ReportStatusPending, f.Limit).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.TargetID)
	}
	contents := map[uuid.UUID]string{}
	if len(ids) > 0 {
		var found []model.CommentEntry
		if err := s.db.WithContext(ctx).Unscoped().Select("id", "content").Where("id IN ?", ids).Find(&found).Error; err != nil {
			return nil, err
		}
		for _, c := range found {
			contents[c.ID] = c.Content
		}
	}
	items := make([]QueueItem, 0, len(rows))
	for _, r := range rows {
		text := contents[r.TargetID]
		items = append(items, QueueItem{
			ReportID: r.ReportID, TargetType: "comment", TargetID: r.TargetID,
			TargetTitle: truncate(text, 40), TargetExcerpt: excerpt(text),
			ReporterCount: r.Reporters, TopReason: r.TopReason,
			FirstReportedAt: r.First, LastReportedAt: r.Last,
			Priority: priorityOf(ctx, s.db, r),
		})
	}
	return items, nil
}

func (s *CommentSource) CountPending(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM (
			SELECT 1 FROM comment_reports WHERE status = ? AND deleted_at IS NULL GROUP BY comment_id
		) grouped`, comment.ReportStatusPending).Scan(&n).Error
	return n, err
}

// Resolve maps the unified action onto comment.Service.Moderate. hide and remove act on the
// comment and uphold the report; restore acts on the comment and rejects the report.
func (s *CommentSource) Resolve(ctx context.Context, actor authctx.CurrentUser, reportID uuid.UUID, in ResolveInput) error {
	var report model.CommentReport
	if err := s.db.WithContext(ctx).First(&report, "id = ? AND status = ?", reportID, comment.ReportStatusPending).Error; err != nil {
		return apperr.NotFound("comment.report_not_found", "Comment report not found")
	}
	var content, final string
	switch in.Action {
	case ActionUphold:
		final = comment.ModerationUpholdReport
	case ActionReject:
		final = comment.ModerationRejectReport
	case ActionHide:
		content, final = comment.ModerationHide, comment.ModerationUpholdReport
	case ActionRemove:
		content, final = comment.ModerationDelete, comment.ModerationUpholdReport
	case ActionRestore:
		content, final = comment.ModerationRestore, comment.ModerationRejectReport
	default:
		return apperr.BadRequest("moderation.action_unsupported", "this report kind does not support that action")
	}
	if content != "" {
		if err := s.service.Moderate(actor, report.CommentID, comment.ModerateInput{Action: content, Reason: in.Reason}); err != nil {
			return err
		}
	}
	if err := s.service.Moderate(actor, report.CommentID, comment.ModerateInput{Action: final, ReportID: &reportID, Reason: in.Reason}); err != nil {
		return err
	}
	status := comment.ReportStatusUpheld
	if final == comment.ModerationRejectReport {
		status = comment.ReportStatusRejected
	}
	// Close the other pending reports on the same comment with the same decision.
	return s.db.WithContext(ctx).Model(&model.CommentReport{}).
		Where("comment_id = ? AND status = ? AND id <> ?", report.CommentID, comment.ReportStatusPending, reportID).
		Updates(map[string]any{"status": status, "reviewer_id": actor.ID, "reviewed_at": s.now().UTC()}).Error
}
