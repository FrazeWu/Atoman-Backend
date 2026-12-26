package moderation

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"atoman/internal/model"
	"atoman/internal/modules/notification"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/audit"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	AppealApproved = model.ModerationAppealApproved
	AppealRejected = model.ModerationAppealRejected

	// NotificationTypeAppealResult is delivered to the appellant when an appeal is decided.
	// It is not in any named notification category, so it shows up under "system".
	NotificationTypeAppealResult = "moderation_appeal_result"
	notificationSourceAppeal     = "moderation_appeal"

	appealBodyMaxRunes = 5000
	appealQueueLimit   = 100
)

// AppealItem is one pending appeal in the admin queue.
type AppealItem struct {
	Kind          string    `json:"kind"`
	AppealID      uuid.UUID `json:"appeal_id"`
	TargetType    string    `json:"target_type"`
	TargetID      uuid.UUID `json:"target_id"`
	TargetTitle   string    `json:"target_title"`
	TargetExcerpt string    `json:"target_excerpt"`
	AppellantID   uuid.UUID `json:"appellant_id"`
	Body          string    `json:"body"`
	Status        string    `json:"status"`
	CreatedAt     time.Time `json:"created_at"`
}

// AppealResult describes a decided appeal so the appellant can be told.
type AppealResult struct {
	AppellantID uuid.UUID
	TargetID    uuid.UUID
	Title       string
}

// AppealSource lists and decides the pending appeals of one kind.
type AppealSource interface {
	Kind() string
	ListPending(ctx context.Context, limit int) ([]AppealItem, error)
	CountPending(ctx context.Context) (int64, error)
	// Resolve approves (restoring the content) or rejects the appeal.
	Resolve(ctx context.Context, actor authctx.CurrentUser, appealID uuid.UUID, decision, note string) (AppealResult, error)
}

// AppealInfo is what an AppealTarget knows about a piece of content.
type AppealInfo struct {
	OwnerID uuid.UUID
	// Appealable is true when the content was hidden by moderation.
	Appealable bool
	Title      string
	Excerpt    string
}

// AppealTarget adapts one content kind that keeps appeals in moderation_appeals.
type AppealTarget interface {
	Kind() string
	TargetType() string
	Inspect(ctx context.Context, targetID uuid.UUID) (AppealInfo, error)
	Restore(ctx context.Context, actor authctx.CurrentUser, targetID uuid.UUID) error
}

// AppealCandidate is one piece of the author's content that moderation hid.
type AppealCandidate struct {
	Kind       string                  `json:"kind"`
	TargetType string                  `json:"target_type"`
	TargetID   uuid.UUID               `json:"target_id"`
	Title      string                  `json:"title"`
	Excerpt    string                  `json:"excerpt"`
	Appeal     *model.ModerationAppeal `json:"appeal,omitempty"`
}

// AppealLister is implemented by targets that can list an author's moderated content.
type AppealLister interface {
	ListAppealable(ctx context.Context, ownerID uuid.UUID, limit int) ([]AppealCandidate, error)
}

// AppealService submits appeals and merges the per-kind appeal queues.
type AppealService struct {
	db      *gorm.DB
	targets map[string]AppealTarget
	sources map[string]AppealSource
	order   []string
}

func NewAppealService(db *gorm.DB, targets []AppealTarget, legacy ...AppealSource) *AppealService {
	s := &AppealService{db: db, targets: map[string]AppealTarget{}, sources: map[string]AppealSource{}}
	for _, target := range targets {
		s.targets[target.Kind()] = target
		s.sources[target.Kind()] = &nativeAppealSource{db: db, target: target}
		s.order = append(s.order, target.Kind())
	}
	for _, src := range legacy {
		s.sources[src.Kind()] = src
		s.order = append(s.order, src.Kind())
	}
	sort.Strings(s.order)
	return s
}

// Submit files an appeal against moderated content owned by the user.
func (s *AppealService) Submit(ctx context.Context, user authctx.CurrentUser, kind string, targetID uuid.UUID, body string) (model.ModerationAppeal, error) {
	if user.ID == uuid.Nil {
		return model.ModerationAppeal{}, apperr.Unauthorized("Login required")
	}
	target, ok := s.targets[kind]
	if !ok {
		return model.ModerationAppeal{}, apperr.BadRequest("moderation.appeal_kind_unsupported", "this content kind cannot be appealed here")
	}
	body = strings.TrimSpace(body)
	if body == "" || utf8.RuneCountInString(body) > appealBodyMaxRunes {
		return model.ModerationAppeal{}, apperr.BadRequest("validation.invalid_request", "appeal body is invalid")
	}
	info, err := target.Inspect(ctx, targetID)
	if err != nil {
		return model.ModerationAppeal{}, err
	}
	if info.OwnerID != user.ID {
		return model.ModerationAppeal{}, apperr.NotFound("moderation.appeal_target_not_found", "Content not found")
	}
	if !info.Appealable {
		return model.ModerationAppeal{}, apperr.Conflict("moderation.appeal_not_available", "Only moderated content can be appealed")
	}
	appeal := model.ModerationAppeal{
		Kind: kind, TargetType: target.TargetType(), TargetID: targetID,
		AppellantID: user.ID, Body: body, Status: model.ModerationAppealPending,
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var pending int64
		if err := tx.Model(&model.ModerationAppeal{}).
			Where("kind = ? AND target_id = ? AND appellant_id = ? AND status = ?", kind, targetID, user.ID, model.ModerationAppealPending).
			Count(&pending).Error; err != nil {
			return err
		}
		if pending > 0 {
			return apperr.Conflict("moderation.appeal_already_pending", "An appeal is already pending")
		}
		if err := tx.Create(&appeal).Error; err != nil {
			return err
		}
		return audit.Record(tx, audit.Entry{
			ActorID: &user.ID, Action: "moderation." + kind + ".appeal",
			EntityType: "moderation_appeal", EntityID: &appeal.ID, Reason: body,
		})
	})
	return appeal, err
}

// Latest returns the user's most recent appeal on a target, or nil.
func (s *AppealService) Latest(ctx context.Context, user authctx.CurrentUser, kind string, targetID uuid.UUID) (*model.ModerationAppeal, error) {
	if user.ID == uuid.Nil {
		return nil, apperr.Unauthorized("Login required")
	}
	var appeal model.ModerationAppeal
	err := s.db.WithContext(ctx).
		Where("kind = ? AND target_id = ? AND appellant_id = ?", kind, targetID, user.ID).
		Order("created_at DESC").Limit(1).Take(&appeal).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &appeal, nil
}

func (s *AppealService) pick(kind string) ([]AppealSource, error) {
	if kind == "" {
		out := make([]AppealSource, 0, len(s.order))
		for _, k := range s.order {
			out = append(out, s.sources[k])
		}
		return out, nil
	}
	src, ok := s.sources[kind]
	if !ok {
		return nil, apperr.BadRequest("validation.invalid_request", "unknown appeal kind")
	}
	return []AppealSource{src}, nil
}

// Queue lists pending appeals oldest first.
func (s *AppealService) Queue(ctx context.Context, kind string) ([]AppealItem, error) {
	sources, err := s.pick(kind)
	if err != nil {
		return nil, err
	}
	var items []AppealItem
	for _, src := range sources {
		found, err := src.ListPending(ctx, appealQueueLimit)
		if err != nil {
			return nil, err
		}
		for i := range found {
			found[i].Kind = src.Kind()
		}
		items = append(items, found...)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].CreatedAt.Before(items[j].CreatedAt)
		}
		return items[i].AppealID.String() < items[j].AppealID.String()
	})
	if len(items) > appealQueueLimit {
		items = items[:appealQueueLimit]
	}
	return items, nil
}

func (s *AppealService) Counts(ctx context.Context) (map[string]int64, error) {
	counts := make(map[string]int64, len(s.order))
	for _, kind := range s.order {
		n, err := s.sources[kind].CountPending(ctx)
		if err != nil {
			return nil, err
		}
		counts[kind] = n
	}
	return counts, nil
}

// Resolve decides an appeal, audits it and tells the appellant.
func (s *AppealService) Resolve(ctx context.Context, actor authctx.CurrentUser, kind string, appealID uuid.UUID, decision, note string) error {
	if !authctx.RoleAtLeast(actor.Role, authctx.RoleModerator) {
		return apperr.Forbidden("moderation.forbidden", "Moderator access required")
	}
	if decision != AppealApproved && decision != AppealRejected {
		return apperr.BadRequest("validation.invalid_request", "decision must be approved or rejected")
	}
	src, ok := s.sources[kind]
	if !ok {
		return apperr.BadRequest("validation.invalid_request", "unknown appeal kind")
	}
	note = strings.TrimSpace(note)
	result, err := src.Resolve(ctx, actor, appealID, decision, note)
	if err != nil {
		return err
	}
	if decision == AppealApproved {
		recordPublicLog(ctx, s.db, kind, "", PublicActionRestored)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := audit.Record(tx, audit.Entry{
			ActorID: &actor.ID, Action: "moderation." + kind + ".appeal_" + decision,
			EntityType: "moderation_appeal", EntityID: &appealID, Reason: note,
		}); err != nil {
			return err
		}
		_, err := notification.CreateForRecipients(tx, notification.RecipientNotice{
			Type:       NotificationTypeAppealResult,
			SourceType: notificationSourceAppeal,
			SourceID:   appealID,
			ActorID:    &actor.ID,
			Recipients: []uuid.UUID{result.AppellantID},
			Meta: model.NotificationMeta{
				"kind": kind, "decision": decision, "title": result.Title,
				"target_id": result.TargetID.String(), "note": note,
			},
		})
		return err
	})
}

// nativeAppealSource serves the kinds whose appeals live in moderation_appeals.
type nativeAppealSource struct {
	db     *gorm.DB
	target AppealTarget
}

func (n *nativeAppealSource) Kind() string { return n.target.Kind() }

func (n *nativeAppealSource) ListPending(ctx context.Context, limit int) ([]AppealItem, error) {
	var rows []model.ModerationAppeal
	if err := n.db.WithContext(ctx).
		Where("kind = ? AND status = ?", n.target.Kind(), model.ModerationAppealPending).
		Order("created_at ASC, id ASC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]AppealItem, 0, len(rows))
	for _, a := range rows {
		info, _ := n.target.Inspect(ctx, a.TargetID)
		items = append(items, AppealItem{
			AppealID: a.ID, TargetType: a.TargetType, TargetID: a.TargetID,
			TargetTitle: info.Title, TargetExcerpt: info.Excerpt,
			AppellantID: a.AppellantID, Body: a.Body, Status: a.Status, CreatedAt: a.CreatedAt,
		})
	}
	return items, nil
}

func (n *nativeAppealSource) CountPending(ctx context.Context) (int64, error) {
	var count int64
	err := n.db.WithContext(ctx).Model(&model.ModerationAppeal{}).
		Where("kind = ? AND status = ?", n.target.Kind(), model.ModerationAppealPending).Count(&count).Error
	return count, err
}

func (n *nativeAppealSource) Resolve(ctx context.Context, actor authctx.CurrentUser, appealID uuid.UUID, decision, note string) (AppealResult, error) {
	var appeal model.ModerationAppeal
	if err := n.db.WithContext(ctx).First(&appeal, "id = ? AND kind = ? AND status = ?", appealID, n.target.Kind(), model.ModerationAppealPending).Error; err != nil {
		return AppealResult{}, apperr.NotFound("moderation.appeal_not_found", "Appeal not found")
	}
	if appeal.AppellantID == actor.ID {
		return AppealResult{}, apperr.Forbidden("moderation.self_review_forbidden", "You cannot review your own appeal")
	}
	info, _ := n.target.Inspect(ctx, appeal.TargetID)
	if decision == AppealApproved {
		if err := n.target.Restore(ctx, actor, appeal.TargetID); err != nil {
			return AppealResult{}, err
		}
	}
	now := time.Now().UTC()
	if err := n.db.WithContext(ctx).Model(&appeal).Updates(map[string]any{
		"status": decision, "reviewer_id": actor.ID, "review_note": note, "reviewed_at": now,
	}).Error; err != nil {
		return AppealResult{}, err
	}
	return AppealResult{AppellantID: appeal.AppellantID, TargetID: appeal.TargetID, Title: info.Title}, nil
}

const mineLimit = 50

// Mine lists the user's moderated content with the latest appeal on each item.
func (s *AppealService) Mine(ctx context.Context, user authctx.CurrentUser) ([]AppealCandidate, error) {
	if user.ID == uuid.Nil {
		return nil, apperr.Unauthorized("Login required")
	}
	var out []AppealCandidate
	for _, kind := range s.order {
		target, ok := s.targets[kind]
		if !ok {
			continue
		}
		lister, ok := target.(AppealLister)
		if !ok {
			continue
		}
		found, err := lister.ListAppealable(ctx, user.ID, mineLimit)
		if err != nil {
			return nil, err
		}
		for i := range found {
			found[i].Kind, found[i].TargetType = kind, target.TargetType()
			latest, err := s.Latest(ctx, user, kind, found[i].TargetID)
			if err != nil {
				return nil, err
			}
			found[i].Appeal = latest
		}
		out = append(out, found...)
	}
	return out, nil
}
