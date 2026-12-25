package moderation

import (
	"context"
	"time"

	"atoman/internal/model"
	"atoman/internal/modules/books"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// BlogAppealSource adapts blog_post_appeals. Approving republishes a moderator-hidden post.
type BlogAppealSource struct{ db *gorm.DB }

func NewBlogAppealSource(db *gorm.DB) *BlogAppealSource { return &BlogAppealSource{db: db} }

func (s *BlogAppealSource) Kind() string { return KindBlogPost }

func (s *BlogAppealSource) ListPending(ctx context.Context, limit int) ([]AppealItem, error) {
	var rows []model.BlogPostAppeal
	if err := s.db.WithContext(ctx).Where("status = ?", "pending").Order("created_at ASC, id ASC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ContentID)
	}
	posts := map[uuid.UUID]model.ContentEntry{}
	if len(ids) > 0 {
		var found []model.ContentEntry
		if err := s.db.WithContext(ctx).Unscoped().Select("id", "title", "summary").Where("id IN ?", ids).Find(&found).Error; err != nil {
			return nil, err
		}
		for _, p := range found {
			posts[p.ID] = p
		}
	}
	items := make([]AppealItem, 0, len(rows))
	for _, r := range rows {
		post := posts[r.ContentID]
		items = append(items, AppealItem{
			AppealID: r.ID, TargetType: "post", TargetID: r.ContentID,
			TargetTitle: post.Title, TargetExcerpt: excerpt(post.Summary),
			AppellantID: r.AuthorID, Body: r.Reason, Status: r.Status, CreatedAt: r.CreatedAt,
		})
	}
	return items, nil
}

func (s *BlogAppealSource) CountPending(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Model(&model.BlogPostAppeal{}).Where("status = ?", "pending").Count(&n).Error
	return n, err
}

func (s *BlogAppealSource) Resolve(ctx context.Context, actor authctx.CurrentUser, appealID uuid.UUID, decision, _ string) (AppealResult, error) {
	var result AppealResult
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var appeal model.BlogPostAppeal
		if err := tx.First(&appeal, "id = ? AND status = ?", appealID, "pending").Error; err != nil {
			return apperr.NotFound("blog.appeal_not_found", "Appeal not found")
		}
		if appeal.AuthorID == actor.ID {
			return apperr.Forbidden("moderation.self_review_forbidden", "You cannot review your own appeal")
		}
		var post model.ContentEntry
		if err := tx.Unscoped().Select("id", "title").First(&post, "id = ?", appeal.ContentID).Error; err == nil {
			result.Title = post.Title
		}
		if decision == AppealApproved {
			if err := tx.Model(&model.ContentEntry{}).
				Where("id = ? AND status = ?", appeal.ContentID, "moderated_hidden").
				Update("status", "published").Error; err != nil {
				return err
			}
		}
		now := time.Now().UTC()
		if err := tx.Model(&appeal).Updates(map[string]any{"status": decision, "reviewer_id": actor.ID, "reviewed_at": now}).Error; err != nil {
			return err
		}
		result.AppellantID, result.TargetID = appeal.AuthorID, appeal.ContentID
		return nil
	})
	return result, err
}

// BookAppealSource adapts book_publication_appeals; restoring is done by books.Service.
type BookAppealSource struct {
	db      *gorm.DB
	service *books.Service
}

func NewBookAppealSource(db *gorm.DB, service *books.Service) *BookAppealSource {
	return &BookAppealSource{db: db, service: service}
}

func (s *BookAppealSource) Kind() string { return KindBook }

func (s *BookAppealSource) ListPending(ctx context.Context, limit int) ([]AppealItem, error) {
	var rows []model.BookPublicationAppeal
	if err := s.db.WithContext(ctx).Where("status = ?", model.BookPublicationAppealStatusPending).
		Order("created_at ASC, id ASC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	titles := s.assetTitles(ctx, rows)
	items := make([]AppealItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, AppealItem{
			AppealID: r.ID, TargetType: "book_asset", TargetID: r.PublishedAssetID,
			TargetTitle: titles[r.PublishedAssetID], AppellantID: r.SubmittedBy,
			Body: r.Reason, Status: r.Status, CreatedAt: r.CreatedAt,
		})
	}
	return items, nil
}

// assetTitles resolves a display title through the asset's work; a missing link yields "".
func (s *BookAppealSource) assetTitles(ctx context.Context, rows []model.BookPublicationAppeal) map[uuid.UUID]string {
	titles := map[uuid.UUID]string{}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.PublishedAssetID)
	}
	if len(ids) == 0 {
		return titles
	}
	var found []struct {
		ID    uuid.UUID
		Title string
	}
	// Best effort: the schema of book works may differ across environments.
	if err := s.db.WithContext(ctx).Table("published_book_assets AS a").
		Select("a.id, w.title").
		Joins("LEFT JOIN book_works w ON w.id = a.work_id").
		Where("a.id IN ?", ids).Scan(&found).Error; err != nil {
		return titles
	}
	for _, f := range found {
		titles[f.ID] = f.Title
	}
	return titles
}

func (s *BookAppealSource) CountPending(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Model(&model.BookPublicationAppeal{}).
		Where("status = ?", model.BookPublicationAppealStatusPending).Count(&n).Error
	return n, err
}

func (s *BookAppealSource) Resolve(ctx context.Context, actor authctx.CurrentUser, appealID uuid.UUID, decision, note string) (AppealResult, error) {
	var appeal model.BookPublicationAppeal
	if err := s.db.WithContext(ctx).First(&appeal, "id = ?", appealID).Error; err != nil {
		return AppealResult{}, apperr.NotFound("books.appeal_not_found", "Publication appeal not found")
	}
	if _, err := s.service.ReviewPublicationAppeal(actor, appealID, decision, note); err != nil {
		return AppealResult{}, err
	}
	return AppealResult{AppellantID: appeal.SubmittedBy, TargetID: appeal.PublishedAssetID, Title: s.assetTitles(ctx, []model.BookPublicationAppeal{appeal})[appeal.PublishedAssetID]}, nil
}
