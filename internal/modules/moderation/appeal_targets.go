package moderation

import (
	"context"
	"errors"

	"atoman/internal/model"
	"atoman/internal/modules/comment"
	"atoman/internal/modules/forum_moderation"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func notFoundAppealTarget() error {
	return apperr.NotFound("moderation.appeal_target_not_found", "Content not found")
}

// ShortNoteAppealTarget: a short note hidden through an upheld report is soft deleted.
type ShortNoteAppealTarget struct{ db *gorm.DB }

func NewShortNoteAppealTarget(db *gorm.DB) *ShortNoteAppealTarget {
	return &ShortNoteAppealTarget{db: db}
}
func (t *ShortNoteAppealTarget) Kind() string       { return KindShortNote }
func (t *ShortNoteAppealTarget) TargetType() string { return "short_note" }

func (t *ShortNoteAppealTarget) Inspect(ctx context.Context, id uuid.UUID) (AppealInfo, error) {
	var note model.ShortNote
	if err := t.db.WithContext(ctx).Unscoped().First(&note, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return AppealInfo{}, notFoundAppealTarget()
		}
		return AppealInfo{}, err
	}
	hidden := false
	if note.DeletedAt.Valid {
		var upheld int64
		if err := t.db.WithContext(ctx).Model(&model.ShortNoteReport{}).
			Where("short_note_id = ? AND status = ?", id, "upheld").Count(&upheld).Error; err != nil {
			return AppealInfo{}, err
		}
		hidden = upheld > 0
	}
	return AppealInfo{OwnerID: note.UserID, Appealable: hidden, Title: "短话", Excerpt: excerpt(note.Content)}, nil
}

func (t *ShortNoteAppealTarget) Restore(ctx context.Context, _ authctx.CurrentUser, id uuid.UUID) error {
	return t.db.WithContext(ctx).Unscoped().Model(&model.ShortNote{}).Where("id = ?", id).Update("deleted_at", nil).Error
}

// ForumAppealTarget: a topic hidden through a resolved report is soft deleted.
type ForumAppealTarget struct {
	db      *gorm.DB
	service *forum_moderation.Service
}

func NewForumAppealTarget(db *gorm.DB, service *forum_moderation.Service) *ForumAppealTarget {
	return &ForumAppealTarget{db: db, service: service}
}
func (t *ForumAppealTarget) Kind() string       { return KindForum }
func (t *ForumAppealTarget) TargetType() string { return "topic" }

func (t *ForumAppealTarget) Inspect(ctx context.Context, id uuid.UUID) (AppealInfo, error) {
	var topic model.ForumTopic
	if err := t.db.WithContext(ctx).Unscoped().First(&topic, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return AppealInfo{}, notFoundAppealTarget()
		}
		return AppealInfo{}, err
	}
	hidden := false
	if topic.DeletedAt.Valid {
		var resolved int64
		if err := t.db.WithContext(ctx).Model(&model.ForumReport{}).
			Where("target_type = ? AND target_id = ? AND status = ?", "topic", id, "resolved").Count(&resolved).Error; err != nil {
			return AppealInfo{}, err
		}
		hidden = resolved > 0
	}
	return AppealInfo{OwnerID: topic.UserID, Appealable: hidden, Title: topic.Title, Excerpt: excerpt(topic.Content)}, nil
}

func (t *ForumAppealTarget) Restore(_ context.Context, actor authctx.CurrentUser, id uuid.UUID) error {
	_, err := t.service.RestoreTopic(actor, id)
	return err
}

// CommentAppealTarget: a comment hidden by a moderator has status moderator_hidden.
type CommentAppealTarget struct {
	db      *gorm.DB
	service *comment.Service
}

func NewCommentAppealTarget(db *gorm.DB, service *comment.Service) *CommentAppealTarget {
	return &CommentAppealTarget{db: db, service: service}
}
func (t *CommentAppealTarget) Kind() string       { return KindComment }
func (t *CommentAppealTarget) TargetType() string { return "comment" }

func (t *CommentAppealTarget) Inspect(ctx context.Context, id uuid.UUID) (AppealInfo, error) {
	var entry model.CommentEntry
	if err := t.db.WithContext(ctx).First(&entry, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return AppealInfo{}, notFoundAppealTarget()
		}
		return AppealInfo{}, err
	}
	return AppealInfo{
		OwnerID: entry.AuthorID, Appealable: entry.Status == comment.CommentStatusModeratorHidden,
		Title: truncate(entry.Content, 40), Excerpt: excerpt(entry.Content),
	}, nil
}

func (t *CommentAppealTarget) Restore(_ context.Context, actor authctx.CurrentUser, id uuid.UUID) error {
	return t.service.Moderate(actor, id, comment.ModerateInput{Action: comment.ModerationRestore, Reason: "appeal approved"})
}

func (t *ShortNoteAppealTarget) ListAppealable(ctx context.Context, ownerID uuid.UUID, limit int) ([]AppealCandidate, error) {
	var notes []model.ShortNote
	if err := t.db.WithContext(ctx).Unscoped().
		Where("user_id = ? AND deleted_at IS NOT NULL", ownerID).
		Where("EXISTS (SELECT 1 FROM short_note_reports r WHERE r.short_note_id = short_notes.id AND r.status = 'upheld')").
		Order("deleted_at DESC").Limit(limit).Find(&notes).Error; err != nil {
		return nil, err
	}
	out := make([]AppealCandidate, 0, len(notes))
	for _, n := range notes {
		out = append(out, AppealCandidate{TargetID: n.ID, Title: "短话", Excerpt: excerpt(n.Content)})
	}
	return out, nil
}

func (t *ForumAppealTarget) ListAppealable(ctx context.Context, ownerID uuid.UUID, limit int) ([]AppealCandidate, error) {
	var topics []model.ForumTopic
	if err := t.db.WithContext(ctx).Unscoped().
		Where("user_id = ? AND deleted_at IS NOT NULL", ownerID).
		Where("EXISTS (SELECT 1 FROM forum_reports r WHERE r.target_type = 'topic' AND r.target_id = forum_topics.id AND r.status = 'resolved')").
		Order("deleted_at DESC").Limit(limit).Find(&topics).Error; err != nil {
		return nil, err
	}
	out := make([]AppealCandidate, 0, len(topics))
	for _, topic := range topics {
		out = append(out, AppealCandidate{TargetID: topic.ID, Title: topic.Title, Excerpt: excerpt(topic.Content)})
	}
	return out, nil
}

func (t *CommentAppealTarget) ListAppealable(ctx context.Context, ownerID uuid.UUID, limit int) ([]AppealCandidate, error) {
	var entries []model.CommentEntry
	if err := t.db.WithContext(ctx).
		Where("author_id = ? AND status = ?", ownerID, comment.CommentStatusModeratorHidden).
		Order("updated_at DESC").Limit(limit).Find(&entries).Error; err != nil {
		return nil, err
	}
	out := make([]AppealCandidate, 0, len(entries))
	for _, e := range entries {
		out = append(out, AppealCandidate{TargetID: e.ID, Title: truncate(e.Content, 40), Excerpt: excerpt(e.Content)})
	}
	return out, nil
}
