package movies

import (
	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"context"
	"errors"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"strings"
)

type ListInput struct {
	Title       string      `json:"title"`
	Description string      `json:"description"`
	Public      bool        `json:"public"`
	WorkIDs     []uuid.UUID `json:"work_ids"`
}

func (s *Service) Lists(ctx context.Context, user uuid.UUID, own bool) ([]model.MovieList, error) {
	rows := []model.MovieList{}
	db := s.db.WithContext(ctx).Model(&model.MovieList{})
	if own {
		if user == uuid.Nil {
			return rows, apperr.Unauthorized("Login required")
		}
		db = db.Where("user_id = ?", user)
	} else {
		db = db.Where("public = true")
	}
	err := db.Order("updated_at DESC").Limit(100).Find(&rows).Error
	return rows, err
}
func (s *Service) GetList(ctx context.Context, id, user uuid.UUID) (model.MovieList, error) {
	var r model.MovieList
	err := s.db.WithContext(ctx).Where("id = ? AND (public = true OR user_id = ?)", id, user).Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = apperr.NotFound("movies.list_not_found", "List not found")
	}
	return r, err
}
func (s *Service) SaveList(ctx context.Context, id, user uuid.UUID, in ListInput) (model.MovieList, error) {
	var r model.MovieList
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || len([]rune(in.Title)) > 120 || len([]rune(in.Description)) > 2000 || len(in.WorkIDs) > 300 {
		return r, apperr.BadRequest("movies.invalid_list", "Invalid list")
	}
	ids := map[uuid.UUID]bool{}
	ordered := []uuid.UUID{}
	for _, v := range in.WorkIDs {
		if v == uuid.Nil {
			return r, apperr.BadRequest("movies.invalid_list", "Invalid work")
		}
		if !ids[v] {
			ids[v] = true
			ordered = append(ordered, v)
		}
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := activeUser(tx, user); err != nil {
			return err
		}
		if len(ordered) > 0 {
			var n int64
			if err := tx.Model(&model.MovieWork{}).Where("id IN ? AND lifecycle_status = ?", ordered, model.MovieStatusActive).Count(&n).Error; err != nil {
				return err
			}
			if int(n) != len(ordered) {
				return apperr.BadRequest("movies.invalid_list", "List contains unavailable works")
			}
		}
		if id != uuid.Nil {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ?", id, user).Take(&r).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return apperr.NotFound("movies.list_not_found", "List not found")
				}
				return err
			}
		}
		r.UserID = user
		r.Title = in.Title
		r.Description = in.Description
		r.Public = in.Public
		r.WorkIDs = ordered
		if id == uuid.Nil {
			return tx.Create(&r).Error
		}
		return tx.Save(&r).Error
	})
	return r, err
}
func (s *Service) DeleteList(ctx context.Context, id, user uuid.UUID) error {
	db := s.db.WithContext(ctx)
	if err := activeUser(db, user); err != nil {
		return err
	}
	return db.Where("id = ? AND user_id = ?", id, user).Delete(&model.MovieList{}).Error
}
func (s *Service) BookmarkList(ctx context.Context, id, user uuid.UUID, remove bool) error {
	db := s.db.WithContext(ctx)
	if err := activeUser(db, user); err != nil {
		return err
	}
	if remove {
		return db.Where("list_id = ? AND user_id = ?", id, user).Delete(&model.MovieListBookmark{}).Error
	}
	if _, err := s.GetList(ctx, id, user); err != nil {
		return err
	}
	return db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}, {Name: "list_id"}}, DoUpdates: clause.Assignments(map[string]any{"deleted_at": nil})}).Create(&model.MovieListBookmark{UserID: user, ListID: id}).Error
}
func (s *Service) BookmarkedLists(ctx context.Context, user uuid.UUID) ([]model.MovieList, error) {
	rows := []model.MovieList{}
	db := s.db.WithContext(ctx)
	if err := activeUser(db, user); err != nil {
		return rows, err
	}
	err := db.Model(&model.MovieList{}).Joins("JOIN movie_list_bookmarks b ON b.list_id = movie_lists.id AND b.deleted_at IS NULL AND b.user_id = ?", user).Where("(movie_lists.public = true OR movie_lists.user_id = ?)", user).Order("b.created_at DESC").Limit(100).Find(&rows).Error
	return rows, err
}
