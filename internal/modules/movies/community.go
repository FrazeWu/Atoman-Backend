package movies

import (
	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"strings"
	"time"
)

type LongReview struct {
	ContentID uuid.UUID `json:"content_id"`
	Title     string    `json:"title"`
	Summary   string    `json:"summary"`
	Spoiler   bool      `json:"spoiler"`
}

func (s *Service) LongReviews(ctx context.Context, id uuid.UUID, kind string) ([]LongReview, error) {
	rows := []LongReview{}
	db := s.db.WithContext(ctx)
	if err := s.target(db, id, kind); err != nil {
		return rows, err
	}
	err := db.Table("movie_content_reviews r").Select("r.content_id,c.title,c.summary,r.spoiler").Joins("JOIN content_entries c ON c.id = r.content_id AND c.deleted_at IS NULL AND c.kind = 'blog' AND c.status = 'published' AND c.visibility = 'public'").Joins("JOIN content_blog_extensions b ON b.content_id = c.id").Where("r.deleted_at IS NULL AND r.work_id = ?", id).Order("c.published_at DESC NULLS LAST,c.id ASC").Limit(100).Scan(&rows).Error
	return rows, err
}
func (s *Service) LinkLongReview(ctx context.Context, id, content, user uuid.UUID, kind string, spoiler, remove bool) error {
	db := s.db.WithContext(ctx)
	if err := activeUser(db, user); err != nil {
		return err
	}
	if remove {
		return db.Where("work_id = ? AND content_id = ? AND created_by = ?", id, content, user).Delete(&model.MovieContentReview{}).Error
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := s.target(tx, id, kind); err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&model.ContentEntry{}).Where("id = ? AND kind = 'blog' AND author_id = ?", content, user).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return apperr.NotFound("movies.review_not_found", "Owned blog article not found")
		}
		r := model.MovieContentReview{WorkID: id, ContentID: content, CreatedBy: user, Spoiler: spoiler}
		return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "work_id"}, {Name: "content_id"}}, DoUpdates: clause.Assignments(map[string]any{"spoiler": spoiler, "deleted_at": nil, "updated_at": time.Now().UTC()})}).Create(&r).Error
	})
}

type MetadataInput struct {
	Title         string     `json:"title"`
	OriginalTitle string     `json:"original_title"`
	Description   string     `json:"description"`
	ReleaseDate   string     `json:"release_date"`
	Source        string     `json:"source"`
	Genres        *[]string  `json:"genres,omitempty"`
	PosterURL     *string    `json:"poster_url,omitempty"`
	PosterCredit  *string    `json:"poster_credit,omitempty"`
	BaseRevision  *uuid.UUID `json:"base_revision,omitempty"`
}

func validateMetadata(in MetadataInput) error {
	if in.Genres != nil {
		if _, err := normalizeTags(*in.Genres); err != nil {
			return err
		}
	}
	if in.PosterURL != nil && *in.PosterURL != "" && !validPosterURL(*in.PosterURL) {
		return apperr.BadRequest("movies.invalid_poster", "Use the local poster upload")
	}
	if in.PosterCredit != nil && len([]rune(*in.PosterCredit)) > 1000 {
		return apperr.BadRequest("movies.invalid_poster", "Poster attribution is too long")
	}

	if strings.TrimSpace(in.Title) == "" || len([]rune(in.Title)) > 300 || len([]rune(in.OriginalTitle)) > 300 || len([]rune(in.Description)) > 10000 || len(in.Source) > 2000 {
		return apperr.BadRequest("movies.invalid_metadata", "Invalid metadata")
	}
	if in.ReleaseDate != "" {
		if _, err := time.Parse("2006-01-02", in.ReleaseDate); err != nil {
			return apperr.BadRequest("movies.invalid_metadata", "Invalid release date")
		}
	}
	return nil
}

type RevisionView struct {
	ID            uuid.UUID     `json:"id"`
	VersionNumber int           `json:"version_number"`
	EditorID      uuid.UUID     `json:"editor_id"`
	Metadata      MetadataInput `json:"metadata"`
	Status        string        `json:"status"`
	IsCurrent     bool          `json:"is_current"`
	CreatedAt     time.Time     `json:"created_at"`
}

func revisionView(r model.Revision) RevisionView {
	v := RevisionView{ID: r.ID, VersionNumber: r.VersionNumber, EditorID: r.EditorID, Status: r.Status, IsCurrent: r.IsCurrent, CreatedAt: r.CreatedAt}
	_ = json.Unmarshal(r.ContentSnapshot, &v.Metadata)
	return v
}
func (s *Service) History(ctx context.Context, id uuid.UUID, kind string) ([]RevisionView, error) {
	rows := []RevisionView{}
	db := s.db.WithContext(ctx)
	if err := s.target(db, id, kind); err != nil {
		return rows, err
	}
	var revisions []model.Revision
	if err := db.Where("content_type = ? AND content_id = ? AND status = 'approved'", "movie_"+kind, id).Order("version_number DESC").Limit(100).Find(&revisions).Error; err != nil {
		return rows, err
	}
	for _, r := range revisions {
		rows = append(rows, revisionView(r))
	}
	return rows, nil
}
func (s *Service) propose(tx *gorm.DB, id, user uuid.UUID, kind string, in MetadataInput) (RevisionView, error) {
	var r model.Revision
	if err := validateMetadata(in); err != nil {
		return RevisionView{}, err
	}
	if err := activeUser(tx, user); err != nil {
		return RevisionView{}, err
	}
	// Lock the catalog row, so concurrent proposals and reviews serialize.
	var w model.MovieWork
	if kind == "work" {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND lifecycle_status IN ?", id, []string{model.MovieStatusActive, model.MovieStatusDraft}).Take(&w).Error; err != nil {
			return RevisionView{}, err
		}
	} else {
		return RevisionView{}, apperr.BadRequest("movies.invalid_metadata", "Invalid metadata target")
	}
	contentType := "movie_" + kind
	var current model.Revision
	err := tx.Where("content_type = ? AND content_id = ? AND is_current = true", contentType, id).Take(&current).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return RevisionView{}, err
	}
	if current.ID != uuid.Nil && (in.BaseRevision == nil || *in.BaseRevision != current.ID) {
		return RevisionView{}, apperr.Conflict("movies.stale_revision", "Reload current metadata before editing")
	}
	if current.ID == uuid.Nil && in.BaseRevision != nil {
		return RevisionView{}, apperr.Conflict("movies.stale_revision", "Reload current metadata before editing")
	}
	var version int
	if err := tx.Model(&model.Revision{}).Where("content_type = ? AND content_id = ?", contentType, id).Select("COALESCE(MAX(version_number),0)").Scan(&version).Error; err != nil {
		return RevisionView{}, err
	}
	if in.Genres == nil {
		tags := append([]string{}, w.Genres...)
		in.Genres = &tags
	}
	if tags, err := normalizeTags(*in.Genres); err != nil {
		return RevisionView{}, err
	} else {
		in.Genres = &tags
	}
	if in.PosterURL == nil && (w.PosterURL == "" || validPosterURL(w.PosterURL)) {
		value := w.PosterURL
		in.PosterURL = &value
	}
	if in.PosterURL != nil && *in.PosterURL == w.PosterURL && in.PosterCredit == nil && current.ID != uuid.Nil {
		var previous MetadataInput
		if json.Unmarshal(current.ContentSnapshot, &previous) == nil && previous.PosterURL != nil && *previous.PosterURL == w.PosterURL {
			in.PosterCredit = previous.PosterCredit
		}
	}
	data, err := json.Marshal(in)
	if err != nil {
		return RevisionView{}, err
	}
	r = model.Revision{ContentType: contentType, ContentID: id, VersionNumber: version + 1, ContentSnapshot: data, EditorID: user, Status: "pending", EditType: "edit", PreviousRevisionID: in.BaseRevision, EditSummary: in.Source}
	if err := tx.Create(&r).Error; err != nil {
		return RevisionView{}, err
	}
	return revisionView(r), nil
}
func (s *Service) Propose(ctx context.Context, id, user uuid.UUID, in MetadataInput) (RevisionView, error) {
	var v RevisionView
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error { var err error; v, err = s.propose(tx, id, user, "work", in); return err })
	return v, err
}
func (s *Service) SubmitWork(ctx context.Context, user uuid.UUID, kind string, in MetadataInput) (uuid.UUID, error) {
	var w model.MovieWork
	if kind != model.MovieKindFilm && kind != model.MovieKindSeries {
		return w.ID, apperr.BadRequest("movies.invalid_kind", "Invalid kind")
	}
	if err := validateMetadata(in); err != nil {
		return w.ID, err
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := activeUser(tx, user); err != nil {
			return err
		}
		w = model.MovieWork{Kind: kind, Title: strings.TrimSpace(in.Title), LifecycleStatus: model.MovieStatusDraft}
		if err := tx.Create(&w).Error; err != nil {
			return err
		}
		_, err := s.propose(tx, w.ID, user, "work", in)
		return err
	})
	return w.ID, err
}
func (s *Service) Pending(ctx context.Context, user authctx.CurrentUser) ([]model.Revision, error) {
	rows := []model.Revision{}
	if !authctx.RoleAtLeast(user.Role, authctx.RoleAdmin) {
		return rows, apperr.Forbidden("movies.admin_required", "Admin required")
	}
	err := s.db.WithContext(ctx).Where("content_type = 'movie_work' AND status = 'pending'").Order("created_at ASC").Limit(100).Find(&rows).Error
	return rows, err
}
func (s *Service) ReviewProposal(ctx context.Context, id uuid.UUID, user authctx.CurrentUser, approve bool) error {
	if !authctx.RoleAtLeast(user.Role, authctx.RoleAdmin) {
		return apperr.Forbidden("movies.admin_required", "Admin required")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return s.applyRevision(tx, id, user, approve)
	})
}
func (s *Service) applyRevision(tx *gorm.DB, id uuid.UUID, user authctx.CurrentUser, approve bool) error {
	if err := activeUser(tx, user.ID); err != nil {
		return err
	}
	var r model.Revision
	if err := tx.Where("id = ? AND content_type = 'movie_work' AND status = 'pending'", id).Take(&r).Error; err != nil {
		return err
	}
	var w model.MovieWork
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND lifecycle_status IN ?", r.ContentID, []string{model.MovieStatusActive, model.MovieStatusDraft}).Take(&w).Error; err != nil {
		return err
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND status = 'pending'", id).Take(&r).Error; err != nil {
		return err
	}
	now := time.Now().UTC()
	updates := map[string]any{"status": "rejected", "reviewer_id": user.ID, "reviewed_at": now}
	if approve {
		var current model.Revision
		err := tx.Where("content_type = 'movie_work' AND content_id = ? AND is_current = true", w.ID).Take(&current).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if (current.ID == uuid.Nil && r.PreviousRevisionID != nil) || (current.ID != uuid.Nil && (r.PreviousRevisionID == nil || *r.PreviousRevisionID != current.ID)) {
			return apperr.Conflict("movies.stale_revision", "Proposal is outdated")
		}
		var in MetadataInput
		if err := json.Unmarshal(r.ContentSnapshot, &in); err != nil {
			return err
		}
		if err := validateMetadata(in); err != nil {
			return err
		}
		var year *int
		// An imported year-only date must survive edits to unrelated fields.
		if in.ReleaseDate == "" && w.ReleaseDate == "" {
			year = w.ReleaseYear
		}
		if in.ReleaseDate != "" {
			date, _ := time.Parse("2006-01-02", in.ReleaseDate)
			y := date.Year()
			year = &y
		}
		wasDraft := w.LifecycleStatus == model.MovieStatusDraft
		fields := map[string]any{"title": strings.TrimSpace(in.Title), "original_title": in.OriginalTitle, "description": in.Description, "release_date": in.ReleaseDate, "release_year": year, "lifecycle_status": model.MovieStatusActive}
		if in.Genres != nil {
			tags, err := normalizeTags(*in.Genres)
			if err != nil {
				return err
			}
			b, err := json.Marshal(tags)
			if err != nil {
				return err
			}
			fields["genres"] = gorm.Expr("CAST(? AS jsonb)", string(b))
		}
		if in.PosterURL != nil {
			fields["poster_url"] = *in.PosterURL
		}
		if err := tx.Model(&w).Updates(fields).Error; err != nil {
			return err
		}
		if wasDraft {
			if err := tx.Model(&model.MovieEpisode{}).Where("season_id IN (?) AND lifecycle_status = ?", tx.Model(&model.MovieSeason{}).Select("id").Where("work_id = ?", w.ID), model.MovieStatusDraft).Update("lifecycle_status", model.MovieStatusActive).Error; err != nil {
				return err
			}
			if err := tx.Model(&model.MovieSeason{}).Where("work_id = ? AND lifecycle_status = ?", w.ID, model.MovieStatusDraft).Update("lifecycle_status", model.MovieStatusActive).Error; err != nil {
				return err
			}
			if err := tx.Model(&model.MoviePerson{}).Where("id IN (?) AND lifecycle_status = ?", tx.Model(&model.MovieCredit{}).Select("person_id").Where("work_id = ?", w.ID), model.MovieStatusDraft).Update("lifecycle_status", model.MovieStatusActive).Error; err != nil {
				return err
			}
		}
		if current.ID != uuid.Nil {
			if err := tx.Model(&current).Update("is_current", false).Error; err != nil {
				return err
			}
		}
		updates["status"] = "approved"
		updates["is_current"] = true
	}
	return tx.Model(&r).Updates(updates).Error
}

func requireCatalogEditor(tx *gorm.DB, user authctx.CurrentUser) error {
	if !authctx.RoleAtLeast(user.Role, authctx.RoleAdmin) {
		return apperr.Forbidden("movies.admin_required", "Catalog editing is restricted to administrators")
	}
	var role string
	if err := tx.Model(&model.User{}).Where("uuid=? AND is_active=true", user.ID).Select("role").Scan(&role).Error; err != nil {
		return err
	}
	if !authctx.RoleAtLeast(role, authctx.RoleAdmin) {
		return apperr.Forbidden("movies.admin_required", "Catalog editing is restricted to administrators")
	}
	return nil
}

// Save immediately, in the same transaction as the revision history entry.
// No pending edit is exposed to the caller or created for ordinary users.
func (s *Service) EditWork(ctx context.Context, id uuid.UUID, user authctx.CurrentUser, in MetadataInput) (RevisionView, error) {
	var v RevisionView
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireCatalogEditor(tx, user); err != nil {
			return err
		}
		var w model.MovieWork
		if err := tx.Where("id=? AND lifecycle_status=?", id, model.MovieStatusActive).Take(&w).Error; err != nil {
			return err
		}
		r, err := s.propose(tx, id, user.ID, "work", in)
		if err != nil {
			return err
		}
		if err = s.applyRevision(tx, r.ID, user, true); err != nil {
			return err
		}
		r.Status = "approved"
		r.IsCurrent = true
		v = r
		return nil
	})
	return v, err
}
func (s *Service) CreateWork(ctx context.Context, user authctx.CurrentUser, kind string, in MetadataInput) (uuid.UUID, error) {
	var w model.MovieWork
	if kind != model.MovieKindFilm && kind != model.MovieKindSeries {
		return w.ID, apperr.BadRequest("movies.invalid_kind", "Invalid kind")
	}
	if err := validateMetadata(in); err != nil {
		return w.ID, err
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireCatalogEditor(tx, user); err != nil {
			return err
		}
		w = model.MovieWork{Kind: kind, Title: strings.TrimSpace(in.Title), LifecycleStatus: model.MovieStatusDraft}
		if err := tx.Create(&w).Error; err != nil {
			return err
		}
		category := "movie"
		if kind == model.MovieKindSeries {
			category = "series"
		}
		if err := tx.Create(&model.MovieCategory{WorkID: w.ID, Category: category}).Error; err != nil {
			return err
		}
		r, err := s.propose(tx, w.ID, user.ID, "work", in)
		if err != nil {
			return err
		}
		return s.applyRevision(tx, r.ID, user, true)
	})
	return w.ID, err
}
func (s *Service) ReportReview(ctx context.Context, id, user uuid.UUID, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" || len([]rune(reason)) > 500 {
		return apperr.BadRequest("movies.invalid_report", "Invalid reason")
	}
	db := s.db.WithContext(ctx)
	if err := activeUser(db, user); err != nil {
		return err
	}
	var r model.MovieReview
	if err := db.Where("id = ? AND public = true", id).Take(&r).Error; err != nil {
		return apperr.NotFound("movies.review_not_found", "Review not found")
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.MovieReviewReport{UserID: user, ReviewID: id, Reason: reason, Status: "pending"}).Error
}
func (s *Service) Reports(ctx context.Context, user authctx.CurrentUser) ([]model.MovieReviewReport, error) {
	rows := []model.MovieReviewReport{}
	if !authctx.RoleAtLeast(user.Role, authctx.RoleAdmin) {
		return rows, apperr.Forbidden("movies.admin_required", "Admin required")
	}
	err := s.db.WithContext(ctx).Where("status = 'pending'").Order("created_at ASC").Limit(100).Find(&rows).Error
	return rows, err
}
func (s *Service) ResolveReport(ctx context.Context, id uuid.UUID, user authctx.CurrentUser, remove bool) error {
	if !authctx.RoleAtLeast(user.Role, authctx.RoleAdmin) {
		return apperr.Forbidden("movies.admin_required", "Admin required")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var r model.MovieReviewReport
		if err := tx.Where("id = ? AND status = 'pending'", id).Take(&r).Error; err != nil {
			return err
		}
		status := "rejected"
		if remove {
			status = "removed"
			if err := tx.Where("id = ?", r.ReviewID).Delete(&model.MovieReview{}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&r).Updates(map[string]any{"status": status, "resolved_at": time.Now().UTC()}).Error
	})
}
