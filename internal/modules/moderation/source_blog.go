package moderation

import (
	"context"

	"atoman/internal/model"
	"atoman/internal/modules/blog"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const KindBlogPost = "blog_post"

// BlogSource adapts blog post reports (blog_post_reports).
type BlogSource struct {
	db      *gorm.DB
	service *blog.Service
}

func NewBlogSource(db *gorm.DB, service *blog.Service) *BlogSource {
	return &BlogSource{db: db, service: service}
}

func (s *BlogSource) Kind() string { return KindBlogPost }

func (s *BlogSource) ListPending(ctx context.Context, f Filter) ([]QueueItem, error) {
	var rows []groupedRow
	err := s.db.WithContext(ctx).Raw(`
		SELECT 'post' AS target_type, content_id AS target_id,
		       (array_agg(id ORDER BY created_at DESC, id DESC))[1] AS report_id,
		       COUNT(DISTINCT reporter_id) AS reporters,
		       string_agg(DISTINCT reporter_id::text, ',') AS reporter_ids,
		       mode() WITHIN GROUP (ORDER BY reason) AS top_reason,
		       MIN(created_at) AS first, MAX(created_at) AS last
		FROM blog_post_reports
		WHERE status = 'pending' AND deleted_at IS NULL
		GROUP BY content_id
		ORDER BY MAX(created_at) DESC
		LIMIT ?`, f.Limit).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.TargetID)
	}
	type post struct {
		ID      uuid.UUID
		Title   string
		Summary string
	}
	posts := map[uuid.UUID]post{}
	if len(ids) > 0 {
		var found []post
		if err := s.db.WithContext(ctx).Unscoped().Model(&model.ContentEntry{}).Select("id", "title", "summary").Where("id IN ?", ids).Scan(&found).Error; err != nil {
			return nil, err
		}
		for _, p := range found {
			posts[p.ID] = p
		}
	}
	items := make([]QueueItem, 0, len(rows))
	for _, r := range rows {
		p := posts[r.TargetID]
		items = append(items, QueueItem{
			ReportID: r.ReportID, TargetType: "post", TargetID: r.TargetID,
			TargetTitle: p.Title, TargetExcerpt: excerpt(p.Summary),
			ReporterCount: r.Reporters, TopReason: r.TopReason,
			FirstReportedAt: r.First, LastReportedAt: r.Last,
			Priority: priorityOf(ctx, s.db, r),
		})
	}
	return items, nil
}

func (s *BlogSource) CountPending(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Raw(`
		SELECT COUNT(*) FROM (
			SELECT 1 FROM blog_post_reports WHERE status = 'pending' AND deleted_at IS NULL GROUP BY content_id
		) grouped`).Scan(&n).Error
	return n, err
}

// Resolve: uphold keeps the post as it is, reject and restore republish a post hidden by reports,
// hide hides it again, remove archives it.
func (s *BlogSource) Resolve(ctx context.Context, actor authctx.CurrentUser, reportID uuid.UUID, in ResolveInput) error {
	d := blog.ReportDecision{CloseSiblings: true}
	switch in.Action {
	case ActionUphold:
		d.ReportStatus = "upheld"
	case ActionReject:
		d.ReportStatus, d.RestoreIfHidden = "rejected", true
	case ActionRestore:
		d.ReportStatus, d.ContentStatus = "rejected", "published"
	case ActionHide:
		d.ReportStatus, d.ContentStatus = "upheld", "moderated_hidden"
	case ActionRemove:
		d.ReportStatus, d.ContentStatus = "upheld", "archived"
	default:
		return apperr.BadRequest("moderation.action_unsupported", "this report kind does not support that action")
	}
	return s.service.ApplyReportDecision(actor, reportID, d)
}
