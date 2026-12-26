package moderation

import (
	"context"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const KindMovieReview = "movie_review"

// MovieReviewSource adapts movie review reports (movie_review_reports).
type MovieReviewSource struct{ db *gorm.DB }

func NewMovieReviewSource(db *gorm.DB) *MovieReviewSource { return &MovieReviewSource{db: db} }

func (s *MovieReviewSource) Kind() string { return KindMovieReview }

func (s *MovieReviewSource) ListPending(ctx context.Context, f Filter) ([]QueueItem, error) {
	var rows []groupedRow
	err := s.db.WithContext(ctx).Raw(`
		SELECT 'movie_review' AS target_type, review_id AS target_id,
		       (array_agg(id ORDER BY created_at DESC, id DESC))[1] AS report_id,
		       COUNT(DISTINCT user_id) AS reporters,
		       string_agg(DISTINCT user_id::text, ',') AS reporter_ids,
		       mode() WITHIN GROUP (ORDER BY reason) AS top_reason,
		       MIN(created_at) AS first, MAX(created_at) AS last
		FROM movie_review_reports
		WHERE status = 'pending' AND deleted_at IS NULL
		GROUP BY review_id
		ORDER BY MAX(created_at) DESC
		LIMIT ?`, f.Limit).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.TargetID)
	}
	bodies := map[uuid.UUID]string{}
	if len(ids) > 0 {
		var found []model.MovieReview
		if err := s.db.WithContext(ctx).Unscoped().Select("id", "body").Where("id IN ?", ids).Find(&found).Error; err != nil {
			return nil, err
		}
		for _, r := range found {
			bodies[r.ID] = r.Body
		}
	}
	items := make([]QueueItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, QueueItem{
			ReportID: r.ReportID, TargetType: r.TargetType, TargetID: r.TargetID,
			TargetTitle: "影评", TargetExcerpt: excerpt(bodies[r.TargetID]),
			ReporterCount: r.Reporters, TopReason: truncate(r.TopReason, 80),
			FirstReportedAt: r.First, LastReportedAt: r.Last,
			Priority: priorityOf(ctx, s.db, r),
		})
	}
	return items, nil
}

func (s *MovieReviewSource) CountPending(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM (
			SELECT 1 FROM movie_review_reports WHERE status = 'pending' AND deleted_at IS NULL GROUP BY review_id
		) grouped`).Scan(&n).Error
	return n, err
}

// Resolve: uphold (or remove) deletes the review and marks the reports removed; reject dismisses them.
func (s *MovieReviewSource) Resolve(ctx context.Context, actor authctx.CurrentUser, reportID uuid.UUID, in ResolveInput) error {
	remove := false
	switch in.Action {
	case ActionUphold, ActionRemove:
		remove = true
	case ActionReject:
	default:
		return apperr.BadRequest("moderation.action_unsupported", "this report kind does not support that action")
	}
	var report model.MovieReviewReport
	if err := s.db.WithContext(ctx).First(&report, "id = ? AND status = ?", reportID, "pending").Error; err != nil {
		return apperr.NotFound("movies.report_not_found", "Report not found")
	}
	status := "rejected"
	if remove {
		status = "removed"
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if remove {
			if err := tx.Where("id = ?", report.ReviewID).Delete(&model.MovieReview{}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&model.MovieReviewReport{}).
			Where("review_id = ? AND status = ?", report.ReviewID, "pending").
			Updates(map[string]any{"status": status, "resolved_at": time.Now().UTC()}).Error
	})
}
