package moderation

import (
	"context"
	"time"

	"atoman/internal/model"
	"atoman/internal/modules/books"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const KindBook = "book"

// BookSource adapts reports on published book files (book_publication_reports).
type BookSource struct {
	db      *gorm.DB
	service *books.Service
}

func NewBookSource(db *gorm.DB, service *books.Service) *BookSource {
	return &BookSource{db: db, service: service}
}

func (s *BookSource) Kind() string { return KindBook }

func (s *BookSource) ListPending(ctx context.Context, f Filter) ([]QueueItem, error) {
	var rows []groupedRow
	err := s.db.WithContext(ctx).Raw(`
		SELECT 'book_file' AS target_type, asset_id AS target_id,
		       (array_agg(id ORDER BY created_at DESC, id DESC))[1] AS report_id,
		       COUNT(DISTINCT reporter_id) AS reporters,
		       string_agg(DISTINCT reporter_id::text, ',') AS reporter_ids,
		       mode() WITHIN GROUP (ORDER BY split_part(reason, E'\n', 1)) AS top_reason,
		       MIN(created_at) AS first, MAX(created_at) AS last
		FROM book_publication_reports
		WHERE status = ? AND deleted_at IS NULL
		GROUP BY asset_id
		ORDER BY MAX(created_at) DESC
		LIMIT ?`, model.BookPublicationReportStatusPending, f.Limit).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.TargetID)
	}
	formats := map[uuid.UUID]string{}
	if len(ids) > 0 {
		var found []model.PublishedBookAsset
		if err := s.db.WithContext(ctx).Unscoped().Select("id", "format").Where("id IN ?", ids).Find(&found).Error; err != nil {
			return nil, err
		}
		for _, a := range found {
			formats[a.ID] = a.Format
		}
	}
	items := make([]QueueItem, 0, len(rows))
	for _, r := range rows {
		title := "书籍文件"
		if format := formats[r.TargetID]; format != "" {
			title += " (" + format + ")"
		}
		items = append(items, QueueItem{
			ReportID: r.ReportID, TargetType: r.TargetType, TargetID: r.TargetID, TargetTitle: title,
			ReporterCount: r.Reporters, TopReason: r.TopReason,
			FirstReportedAt: r.First, LastReportedAt: r.Last,
			Priority: priorityOf(ctx, s.db, r),
		})
	}
	return items, nil
}

func (s *BookSource) CountPending(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM (
			SELECT 1 FROM book_publication_reports WHERE status = ? AND deleted_at IS NULL GROUP BY asset_id
		) grouped`, model.BookPublicationReportStatusPending).Scan(&n).Error
	return n, err
}

// Resolve: uphold and remove take the published file down; reject keeps it. A published file
// has no hidden state, so hide and restore are not supported.
func (s *BookSource) Resolve(ctx context.Context, actor authctx.CurrentUser, reportID uuid.UUID, in ResolveInput) error {
	var decision string
	switch in.Action {
	case ActionUphold, ActionRemove:
		decision = model.BookPublicationReportStatusRemoved
	case ActionReject:
		decision = model.BookPublicationReportStatusRejected
	default:
		return apperr.BadRequest("moderation.action_unsupported", "this report kind does not support that action")
	}
	var report model.BookPublicationReport
	if err := s.db.WithContext(ctx).First(&report, "id = ?", reportID).Error; err != nil {
		return apperr.NotFound("books.report_not_found", "Publication report not found")
	}
	if _, err := s.service.ReviewPublicationReport(actor, reportID, decision, in.Reason); err != nil {
		return err
	}
	// Close the other pending reports on the same file with the same decision.
	return s.db.WithContext(ctx).Model(&model.BookPublicationReport{}).
		Where("asset_id = ? AND status = ? AND id <> ?", report.AssetID, model.BookPublicationReportStatusPending, reportID).
		Updates(map[string]any{"status": decision, "reviewer_id": actor.ID, "reviewed_at": time.Now().UTC(), "decision_note": in.Reason}).Error
}
