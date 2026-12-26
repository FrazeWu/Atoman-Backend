package moderation

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"atoman/internal/platform/apperr"
	"atoman/internal/platform/audit"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	DefaultPageSize = 20
	MaxPageSize     = 100
	// sourceScanLimit bounds how many pending targets each Source contributes per request.
	sourceScanLimit = 500
)

type Service struct {
	db      *gorm.DB
	sources map[string]Source
	order   []string
}

func NewService(db *gorm.DB, sources ...Source) *Service {
	s := &Service{db: db, sources: map[string]Source{}}
	for _, src := range sources {
		s.sources[src.Kind()] = src
		s.order = append(s.order, src.Kind())
	}
	sort.Strings(s.order)
	return s
}

// QueuePage is one page of the merged queue.
type QueuePage struct {
	Items      []QueueItem `json:"items"`
	NextCursor string      `json:"next_cursor,omitempty"`
}

type cursor struct {
	Priority float64   `json:"p"`
	At       time.Time `json:"t"`
	Kind     string    `json:"k"`
	ReportID string    `json:"id"`
}

func encodeCursor(item QueueItem) string {
	raw, _ := json.Marshal(cursor{Priority: item.Priority, At: item.LastReportedAt, Kind: item.Kind, ReportID: item.ReportID.String()})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(value string) (*cursor, error) {
	if value == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, apperr.BadRequest("validation.invalid_request", "cursor is invalid")
	}
	var c cursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, apperr.BadRequest("validation.invalid_request", "cursor is invalid")
	}
	return &c, nil
}

// less is the total order of the queue: priority desc, last report desc, kind asc, report id asc.
func less(a, b QueueItem) bool {
	if a.Priority != b.Priority {
		return a.Priority > b.Priority
	}
	if !a.LastReportedAt.Equal(b.LastReportedAt) {
		return a.LastReportedAt.After(b.LastReportedAt)
	}
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	return a.ReportID.String() < b.ReportID.String()
}

func afterCursor(item QueueItem, c *cursor) bool {
	if c == nil {
		return true
	}
	ref := QueueItem{Priority: c.Priority, LastReportedAt: c.At, Kind: c.Kind}
	if id, err := uuid.Parse(c.ReportID); err == nil {
		ref.ReportID = id
	}
	return less(ref, item)
}

// Queue returns pending items from all sources (or one kind), merged and paginated.
func (s *Service) Queue(ctx context.Context, kind, status, cursorValue string, pageSize int) (QueuePage, error) {
	if status != "" && status != StatusPending {
		return QueuePage{}, apperr.BadRequest("validation.invalid_request", "status must be pending")
	}
	if pageSize <= 0 {
		pageSize = DefaultPageSize
	}
	if pageSize > MaxPageSize {
		pageSize = MaxPageSize
	}
	after, err := decodeCursor(cursorValue)
	if err != nil {
		return QueuePage{}, err
	}
	sources, err := s.pick(kind)
	if err != nil {
		return QueuePage{}, err
	}
	var all []QueueItem
	for _, src := range sources {
		items, err := src.ListPending(ctx, Filter{Limit: sourceScanLimit})
		if err != nil {
			return QueuePage{}, fmt.Errorf("list %s reports: %w", src.Kind(), err)
		}
		for _, item := range items {
			item.Kind = src.Kind()
			item.Status = StatusPending
			if afterCursor(item, after) {
				all = append(all, item)
			}
		}
	}
	sort.Slice(all, func(i, j int) bool { return less(all[i], all[j]) })
	page := QueuePage{Items: []QueueItem{}}
	if len(all) > pageSize {
		page.Items = all[:pageSize]
		page.NextCursor = encodeCursor(all[pageSize-1])
	} else {
		page.Items = append(page.Items, all...)
	}
	s.fillAuthors(ctx, page.Items)
	return page, nil
}

func (s *Service) pick(kind string) ([]Source, error) {
	if kind == "" {
		out := make([]Source, 0, len(s.order))
		for _, k := range s.order {
			out = append(out, s.sources[k])
		}
		return out, nil
	}
	src, ok := s.sources[kind]
	if !ok {
		return nil, apperr.BadRequest("validation.invalid_request", "unknown kind")
	}
	return []Source{src}, nil
}

// Counts returns the number of pending targets per kind.
func (s *Service) Counts(ctx context.Context) (map[string]int64, error) {
	counts := make(map[string]int64, len(s.sources))
	for _, k := range s.order {
		n, err := s.sources[k].CountPending(ctx)
		if err != nil {
			return nil, fmt.Errorf("count %s reports: %w", k, err)
		}
		counts[k] = n
	}
	return counts, nil
}

// Resolve applies a decision and records it in the audit log as moderation.<kind>.<action>.
func (s *Service) Resolve(ctx context.Context, actor authctx.CurrentUser, kind string, reportID uuid.UUID, in ResolveInput) error {
	src, ok := s.sources[kind]
	if !ok {
		return apperr.NotFound("moderation.kind_not_found", "report kind not found")
	}
	if !in.Action.Valid() {
		return apperr.BadRequest("validation.invalid_request", "action must be uphold, reject, hide, remove or restore")
	}
	in.Reason = strings.TrimSpace(in.Reason)
	first, hasFirst := firstReportedAt(ctx, src, reportID)
	if err := src.Resolve(ctx, actor, reportID, in); err != nil {
		return err
	}
	if _, ok := publicLogActions[in.Action]; ok {
		recordPublicLog(ctx, s.db, kind, guidelineSlugByID(ctx, s.db, in.GuidelineID), string(in.Action))
	}
	meta := map[string]any{"kind": kind}
	if hasFirst {
		meta["first_reported_at"] = first.UTC().Format(time.RFC3339Nano)
	}
	if in.GuidelineID != nil {
		meta["guideline_id"] = in.GuidelineID.String()
	}
	return audit.Record(s.db, audit.Entry{
		ActorID:    &actor.ID,
		Action:     "moderation." + kind + "." + string(in.Action),
		EntityType: "report",
		EntityID:   &reportID,
		Reason:     in.Reason,
		Metadata:   meta,
	})
}
