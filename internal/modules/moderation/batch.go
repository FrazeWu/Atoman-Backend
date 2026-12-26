package moderation

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"sort"
	"time"

	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
)

// MaxBatchItems caps one batch request.
const MaxBatchItems = 50

// BatchItem names one queue item.
type BatchItem struct {
	Kind     string    `json:"kind"`
	ReportID uuid.UUID `json:"report_id"`
}

// BatchResult is the outcome of one item. A failed item never rolls back the others.
type BatchResult struct {
	Kind     string    `json:"kind"`
	ReportID uuid.UUID `json:"report_id"`
	OK       bool      `json:"ok"`
	Code     string    `json:"code,omitempty"`
	Message  string    `json:"message,omitempty"`
}

// Batch resolves each item in order through Resolve and reports every outcome.
func (s *Service) Batch(ctx context.Context, actor authctx.CurrentUser, items []BatchItem, in ResolveInput) ([]BatchResult, error) {
	if len(items) == 0 {
		return nil, apperr.BadRequest("validation.invalid_request", "items must not be empty")
	}
	if len(items) > MaxBatchItems {
		return nil, apperr.BadRequest("moderation.batch_too_large", "at most 50 items per batch")
	}
	if !in.Action.Valid() {
		return nil, apperr.BadRequest("validation.invalid_request", "action must be uphold, reject, hide, remove or restore")
	}
	seen := make(map[BatchItem]struct{}, len(items))
	results := make([]BatchResult, 0, len(items))
	for _, item := range items {
		if _, dup := seen[item]; dup {
			continue
		}
		seen[item] = struct{}{}
		result := BatchResult{Kind: item.Kind, ReportID: item.ReportID, OK: true}
		if err := s.Resolve(ctx, actor, item.Kind, item.ReportID, in); err != nil {
			result.OK = false
			result.Code, result.Message = "internal_error", "failed to resolve"
			var app *apperr.AppError
			if errors.As(err, &app) {
				result.Code, result.Message = app.Code, app.Message
			}
		}
		results = append(results, result)
	}
	return results, nil
}

// FootprintWindow is how far back the footprint looks.
const FootprintWindow = 30 * 24 * time.Hour

const footprintPerSource = 50

// FootprintItem is one public item by the user. ReportKind and ReportID are set when
// the item has a pending report, so the caller can resolve it through Batch.
type FootprintItem struct {
	Kind       string     `json:"kind"`
	TargetType string     `json:"target_type"`
	TargetID   uuid.UUID  `json:"target_id"`
	Title      string     `json:"title"`
	Excerpt    string     `json:"excerpt"`
	CreatedAt  time.Time  `json:"created_at"`
	ReportKind string     `json:"report_kind,omitempty"`
	ReportID   *uuid.UUID `json:"report_id,omitempty"`
}

type footprintRow struct {
	TargetID  uuid.UUID
	Title     string
	Content   string
	CreatedAt time.Time
}

type footprintSource struct {
	kind, targetType, query string
}

var footprintSources = []footprintSource{
	{KindForum, "topic", `SELECT id AS target_id, title, content, created_at FROM forum_topics WHERE user_id = ? AND created_at >= ? AND deleted_at IS NULL ORDER BY created_at DESC LIMIT ?`},
	{KindComment, "comment", `SELECT id AS target_id, '' AS title, content, created_at FROM comment_entries WHERE author_id = ? AND created_at >= ? AND deleted_at IS NULL ORDER BY created_at DESC LIMIT ?`},
	{KindBlogPost, "post", `SELECT id AS target_id, title, summary AS content, created_at FROM content_entries WHERE author_id = ? AND kind = 'blog' AND created_at >= ? AND deleted_at IS NULL ORDER BY created_at DESC LIMIT ?`},
	{KindShortNote, "short_note", `SELECT id AS target_id, '' AS title, content, created_at FROM short_notes WHERE user_id = ? AND created_at >= ? AND deleted_at IS NULL ORDER BY created_at DESC LIMIT ?`},
	{KindContent, "debate_entry", `SELECT id AS target_id, title, content, created_at FROM debate_entries WHERE user_id = ? AND created_at >= ? AND deleted_at IS NULL ORDER BY created_at DESC LIMIT ?`},
}

// Footprint lists the user's public content from the last 30 days, newest first.
func (s *Service) Footprint(ctx context.Context, userID uuid.UUID) ([]FootprintItem, error) {
	since := time.Now().UTC().Add(-FootprintWindow)
	items := make([]FootprintItem, 0, 32)
	for _, src := range footprintSources {
		var rows []footprintRow
		if err := s.db.WithContext(ctx).Raw(src.query, userID, since, footprintPerSource).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			items = append(items, FootprintItem{
				Kind: src.kind, TargetType: src.targetType, TargetID: r.TargetID,
				Title: r.Title, Excerpt: excerpt(r.Content), CreatedAt: r.CreatedAt,
			})
		}
	}
	pending := s.pendingByTarget(ctx)
	for i := range items {
		if p, ok := pending[items[i].TargetID]; ok {
			kind, id := p.Kind, p.ReportID
			items[i].ReportKind, items[i].ReportID = kind, &id
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items, nil
}

// pendingByTarget indexes every source's pending queue items by target id. A source
// that fails to list is skipped so one broken source does not hide the others.
func (s *Service) pendingByTarget(ctx context.Context) map[uuid.UUID]QueueItem {
	out := map[uuid.UUID]QueueItem{}
	for kind, src := range s.sources {
		items, err := src.ListPending(ctx, Filter{Limit: 500})
		if err != nil {
			continue
		}
		for _, it := range items {
			it.Kind = kind
			out[it.TargetID] = it
		}
	}
	return out
}

// authorKinds are the queue kinds whose targets live in a table with an author column.
var authorKinds = map[string]struct{}{KindForum: {}, KindComment: {}, KindBlogPost: {}, KindShortNote: {}, KindContent: {}}

// fillAuthors sets AuthorID on the items of one page. It is best effort: a lookup
// failure leaves the items without an author and never fails the queue.
func (s *Service) fillAuthors(ctx context.Context, items []QueueItem) {
	ids := make([]uuid.UUID, 0, len(items))
	for _, it := range items {
		if _, ok := authorKinds[it.Kind]; ok {
			ids = append(ids, it.TargetID)
		}
	}
	if len(ids) == 0 {
		return
	}
	var rows []struct {
		ID     uuid.UUID
		Author uuid.UUID
	}
	err := s.db.WithContext(ctx).Raw(`
		SELECT id, user_id AS author FROM forum_topics WHERE id IN @ids AND deleted_at IS NULL
		UNION ALL SELECT id, author_id FROM comment_entries WHERE id IN @ids
		UNION ALL SELECT id, author_id FROM content_entries WHERE id IN @ids AND author_id IS NOT NULL
		UNION ALL SELECT id, user_id FROM short_notes WHERE id IN @ids
		UNION ALL SELECT id, user_id FROM debate_entries WHERE id IN @ids`,
		sql.Named("ids", ids)).Scan(&rows).Error
	if err != nil {
		log.Printf("moderation: queue authors: %v", err)
		return
	}
	authors := make(map[uuid.UUID]uuid.UUID, len(rows))
	for _, r := range rows {
		authors[r.ID] = r.Author
	}
	for i := range items {
		if a, ok := authors[items[i].TargetID]; ok {
			author := a
			items[i].AuthorID = &author
		}
	}
}
