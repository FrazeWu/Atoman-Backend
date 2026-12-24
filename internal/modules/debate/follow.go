package debate

import (
	"errors"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DebateFollowStateDTO is the per-user follow state of one debate.
// It is served from a private endpoint because the debate detail response is publicly cached.
type DebateFollowStateDTO struct {
	Following     bool  `json:"following"`
	FollowerCount int64 `json:"follower_count"`
}

func (s *Service) requireDebate(tx *gorm.DB, debateID uuid.UUID) error {
	if debateID == uuid.Nil {
		return apperr.BadRequest("validation.invalid_request", "debate_id is required")
	}
	var count int64
	if err := tx.Model(&model.Debate{}).Where("id = ?", debateID).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return apperr.NotFound("debate.not_found", "Debate not found")
	}
	return nil
}

func (s *Service) followState(userID, debateID uuid.UUID) (DebateFollowStateDTO, error) {
	var state DebateFollowStateDTO
	if err := s.db.Model(&model.DebateFollow{}).Where("debate_id = ?", debateID).Count(&state.FollowerCount).Error; err != nil {
		return state, err
	}
	var mine int64
	if err := s.db.Model(&model.DebateFollow{}).Where("debate_id = ? AND user_id = ?", debateID, userID).Count(&mine).Error; err != nil {
		return state, err
	}
	state.Following = mine > 0
	return state, nil
}

// GetFollowState returns whether the user follows the debate and how many users follow it.
func (s *Service) GetFollowState(user authctx.CurrentUser, debateID uuid.UUID) (DebateFollowStateDTO, error) {
	if user.ID == uuid.Nil {
		return DebateFollowStateDTO{}, apperr.Unauthorized("Login required")
	}
	if err := s.requireDebate(s.db, debateID); err != nil {
		return DebateFollowStateDTO{}, err
	}
	return s.followState(user.ID, debateID)
}

// FollowDebate is idempotent.
func (s *Service) FollowDebate(user authctx.CurrentUser, debateID uuid.UUID) (DebateFollowStateDTO, error) {
	if err := s.requireActiveUser(user); err != nil {
		return DebateFollowStateDTO{}, err
	}
	if err := s.requireDebate(s.db, debateID); err != nil {
		return DebateFollowStateDTO{}, err
	}
	if err := ensureDebateFollow(s.db, user.ID, debateID); err != nil {
		return DebateFollowStateDTO{}, err
	}
	return s.followState(user.ID, debateID)
}

// UnfollowDebate is idempotent.
func (s *Service) UnfollowDebate(user authctx.CurrentUser, debateID uuid.UUID) (DebateFollowStateDTO, error) {
	if user.ID == uuid.Nil {
		return DebateFollowStateDTO{}, apperr.Unauthorized("Login required")
	}
	if err := s.requireDebate(s.db, debateID); err != nil {
		return DebateFollowStateDTO{}, err
	}
	if err := s.db.Unscoped().Where("user_id = ? AND debate_id = ?", user.ID, debateID).Delete(&model.DebateFollow{}).Error; err != nil {
		return DebateFollowStateDTO{}, err
	}
	return s.followState(user.ID, debateID)
}

// ListFollowedDebates returns the debates the user follows, newest follow first.
func (s *Service) ListFollowedDebates(user authctx.CurrentUser, page, pageSize int) ([]model.Debate, int64, error) {
	if user.ID == uuid.Nil {
		return nil, 0, apperr.Unauthorized("Login required")
	}
	base := s.db.Model(&model.Debate{}).
		Joins("JOIN debate_follows ON debate_follows.debate_id = debates.id AND debate_follows.deleted_at IS NULL").
		Where("debate_follows.user_id = ?", user.ID)
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []model.Debate
	err := base.Preload("User").
		Order("debate_follows.created_at DESC, debates.id DESC").
		Offset((page - 1) * pageSize).Limit(pageSize).
		Find(&items).Error
	return items, total, err
}

// ensureDebateFollow inserts a follow row inside any transaction without failing on duplicates.
func ensureDebateFollow(tx *gorm.DB, userID, debateID uuid.UUID) error {
	follow := model.DebateFollow{UserID: userID, DebateID: debateID}
	err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "debate_id"}},
		DoNothing: true,
	}).Create(&follow).Error
	if err != nil && !errors.Is(err, gorm.ErrDuplicatedKey) {
		return err
	}
	return nil
}
