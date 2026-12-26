// Package moderation merges the per-module report tables into one admin queue.
// Each module keeps its own report table and resolution logic; a Source adapts it.
package moderation

import (
	"context"
	"time"

	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
)

// Action is a unified moderation decision.
type Action string

const (
	ActionUphold  Action = "uphold"
	ActionReject  Action = "reject"
	ActionHide    Action = "hide"
	ActionRemove  Action = "remove"
	ActionRestore Action = "restore"

	StatusPending = "pending"
)

var allActions = map[Action]struct{}{
	ActionUphold: {}, ActionReject: {}, ActionHide: {}, ActionRemove: {}, ActionRestore: {},
}

func (a Action) Valid() bool { _, ok := allActions[a]; return ok }

// QueueItem is one reported target. Several reports on the same target are merged;
// ReportID identifies the newest report and is the handle used to resolve the group.
type QueueItem struct {
	Kind            string    `json:"kind"`
	ReportID        uuid.UUID `json:"report_id"`
	TargetType      string    `json:"target_type"`
	TargetID        uuid.UUID `json:"target_id"`
	TargetTitle     string    `json:"target_title"`
	TargetExcerpt   string    `json:"target_excerpt"`
	ReporterCount   int       `json:"reporter_count"`
	TopReason       string    `json:"top_reason"`
	FirstReportedAt time.Time `json:"first_reported_at"`
	LastReportedAt  time.Time `json:"last_reported_at"`
	Status          string    `json:"status"`
	// AuthorID is the author of the reported content when it can be resolved; it is
	// set for forum, comment, blog_post, short_note and debate-entry items.
	AuthorID *uuid.UUID `json:"author_id,omitempty"`
	// Priority orders the queue, highest first. It is the sum of the distinct reporters' reputation weights.
	Priority float64 `json:"priority"`
}

// Filter limits what a Source lists.
type Filter struct {
	// Limit caps how many items a Source returns, newest-reported first within its own order.
	Limit int
}

// ResolveInput is the decision submitted for one queue item.
type ResolveInput struct {
	Action      Action
	Reason      string
	GuidelineID *uuid.UUID
}

// Source adapts one module's report table to the unified queue.
type Source interface {
	Kind() string
	// ListPending returns pending reports merged per target.
	ListPending(ctx context.Context, f Filter) ([]QueueItem, error)
	// CountPending returns the number of pending targets.
	CountPending(ctx context.Context) (int64, error)
	// Resolve applies the decision using the module's existing handling functions and
	// closes every pending report on the same target.
	Resolve(ctx context.Context, actor authctx.CurrentUser, reportID uuid.UUID, in ResolveInput) error
}
