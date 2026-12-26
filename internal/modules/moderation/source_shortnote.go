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

const KindShortNote = "short_note"

// ShortNoteSource adapts short note reports (short_note_reports).
// Hiding a short note soft-deletes the row, so public listings stop returning it.
type ShortNoteSource struct{ db *gorm.DB }

func NewShortNoteSource(db *gorm.DB) *ShortNoteSource { return &ShortNoteSource{db: db} }

func (s *ShortNoteSource) Kind() string { return KindShortNote }

func (s *ShortNoteSource) ListPending(ctx context.Context, f Filter) ([]QueueItem, error) {
	var rows []groupedRow
	err := s.db.WithContext(ctx).Raw(`
		SELECT 'short_note' AS target_type, short_note_id AS target_id,
		       (array_agg(id ORDER BY created_at DESC, id DESC))[1] AS report_id,
		       COUNT(DISTINCT reporter_id) AS reporters,
		       string_agg(DISTINCT reporter_id::text, ',') AS reporter_ids,
		       mode() WITHIN GROUP (ORDER BY reason) AS top_reason,
		       MIN(created_at) AS first, MAX(created_at) AS last
		FROM short_note_reports
		WHERE status = 'pending' AND deleted_at IS NULL
		GROUP BY short_note_id
		ORDER BY MAX(created_at) DESC
		LIMIT ?`, f.Limit).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.TargetID)
	}
	notes := map[uuid.UUID]string{}
	if len(ids) > 0 {
		var found []model.ShortNote
		if err := s.db.WithContext(ctx).Unscoped().Select("id", "content").Where("id IN ?", ids).Find(&found).Error; err != nil {
			return nil, err
		}
		for _, n := range found {
			notes[n.ID] = n.Content
		}
	}
	items := make([]QueueItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, QueueItem{
			ReportID: r.ReportID, TargetType: r.TargetType, TargetID: r.TargetID,
			TargetTitle: "短话", TargetExcerpt: excerpt(notes[r.TargetID]),
			ReporterCount: r.Reporters, TopReason: r.TopReason,
			FirstReportedAt: r.First, LastReportedAt: r.Last,
			Priority: priorityOf(ctx, s.db, r),
		})
	}
	return items, nil
}

func (s *ShortNoteSource) CountPending(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM (
			SELECT 1 FROM short_note_reports WHERE status = 'pending' AND deleted_at IS NULL GROUP BY short_note_id
		) grouped`).Scan(&n).Error
	return n, err
}

// Resolve: uphold marks the reports upheld, hide additionally hides the note, reject dismisses.
func (s *ShortNoteSource) Resolve(ctx context.Context, actor authctx.CurrentUser, reportID uuid.UUID, in ResolveInput) error {
	status := "upheld"
	switch in.Action {
	case ActionUphold, ActionHide:
	case ActionReject:
		status = "rejected"
	default:
		return apperr.BadRequest("moderation.action_unsupported", "this report kind does not support that action")
	}
	var report model.ShortNoteReport
	if err := s.db.WithContext(ctx).First(&report, "id = ? AND status = ?", reportID, "pending").Error; err != nil {
		return apperr.NotFound("shortnote.report_not_found", "Report not found")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if in.Action == ActionHide {
			if err := tx.Where("id = ?", report.ShortNoteID).Delete(&model.ShortNote{}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&model.ShortNoteReport{}).
			Where("short_note_id = ? AND status = ?", report.ShortNoteID, "pending").
			Updates(map[string]any{"status": status, "reviewer_id": actor.ID, "reviewed_at": time.Now().UTC()}).Error
	})
}
