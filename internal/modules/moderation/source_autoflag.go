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

const (
	KindAutoFlag = "auto_flag"
	// AutoKeywordReason is the reason shown for content queued by a review keyword rule.
	AutoKeywordReason = "auto_keyword"
)

// AutoFlagSource adapts content_guard_flags: content published while matching a review rule.
// The flags have no human reporter, so the reporter count is the number of matching flags.
type AutoFlagSource struct{ db *gorm.DB }

func NewAutoFlagSource(db *gorm.DB) *AutoFlagSource { return &AutoFlagSource{db: db} }

func (s *AutoFlagSource) Kind() string { return KindAutoFlag }

var autoFlagScopeLabels = map[string]string{
	"forum": "论坛", "debate": "辩论论点", "short_note": "短话", "blog": "文章", "comment": "评论", "dm": "私信", "all": "内容",
}

func (s *AutoFlagSource) ListPending(ctx context.Context, f Filter) ([]QueueItem, error) {
	var rows []groupedRow
	err := s.db.WithContext(ctx).Raw(`
		SELECT target_type, target_id,
		       (array_agg(id ORDER BY created_at DESC, id DESC))[1] AS report_id,
		       COUNT(*) AS reporters,
		       ? AS top_reason,
		       MIN(created_at) AS first, MAX(created_at) AS last,
		       (array_agg(snapshot ORDER BY created_at DESC, id DESC))[1] AS snapshot
		FROM content_guard_flags
		WHERE status = 'pending' AND deleted_at IS NULL
		GROUP BY target_type, target_id
		ORDER BY MAX(created_at) DESC
		LIMIT ?`, AutoKeywordReason, f.Limit).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	scopes := s.scopes(ctx, rows)
	items := make([]QueueItem, 0, len(rows))
	for _, r := range rows {
		label := autoFlagScopeLabels[scopes[r.ReportID]]
		if label == "" {
			label = "内容"
		}
		items = append(items, QueueItem{
			ReportID: r.ReportID, TargetType: r.TargetType, TargetID: r.TargetID,
			TargetTitle: label, TargetExcerpt: excerpt(r.Snapshot),
			ReporterCount: 1, TopReason: r.TopReason,
			FirstReportedAt: r.First, LastReportedAt: r.Last,
			Priority: 0,
		})
	}
	return items, nil
}

func (s *AutoFlagSource) scopes(ctx context.Context, rows []groupedRow) map[uuid.UUID]string {
	ids := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ReportID)
	}
	out := map[uuid.UUID]string{}
	if len(ids) == 0 {
		return out
	}
	var found []model.ContentGuardFlag
	if err := s.db.WithContext(ctx).Select("id", "scope").Where("id IN ?", ids).Find(&found).Error; err != nil {
		return out
	}
	for _, f := range found {
		out[f.ID] = f.Scope
	}
	return out
}

func (s *AutoFlagSource) CountPending(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM (
			SELECT 1 FROM content_guard_flags WHERE status = 'pending' AND deleted_at IS NULL GROUP BY target_type, target_id
		) grouped`).Scan(&n).Error
	return n, err
}

// Resolve: uphold confirms the flag, reject dismisses it. The content stays as published;
// hiding it is a separate decision made in the content's own module.
func (s *AutoFlagSource) Resolve(ctx context.Context, actor authctx.CurrentUser, reportID uuid.UUID, in ResolveInput) error {
	status := "upheld"
	switch in.Action {
	case ActionUphold:
	case ActionReject:
		status = "rejected"
	default:
		return apperr.BadRequest("moderation.action_unsupported", "this report kind does not support that action")
	}
	var flag model.ContentGuardFlag
	if err := s.db.WithContext(ctx).First(&flag, "id = ? AND status = ?", reportID, "pending").Error; err != nil {
		return apperr.NotFound("contentguard.flag_not_found", "Flag not found")
	}
	return s.db.WithContext(ctx).Model(&model.ContentGuardFlag{}).
		Where("target_type = ? AND target_id = ? AND status = ?", flag.TargetType, flag.TargetID, "pending").
		Updates(map[string]any{"status": status, "reviewer_id": actor.ID, "review_note": in.Reason, "reviewed_at": time.Now().UTC()}).Error
}
