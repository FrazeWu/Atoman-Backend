package moderation

import (
	"context"
	"log"
	"regexp"
	"strings"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	PublicActionRestored = "restored"
	maxGuidelineBody     = 50000
)

var guidelineSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// publicLogActions are the decisions that appear in the public record.
var publicLogActions = map[Action]struct{}{ActionUphold: {}, ActionHide: {}, ActionRemove: {}}

// recordPublicLog writes one anonymous entry. A failure is logged and never fails the decision.
func recordPublicLog(ctx context.Context, db *gorm.DB, targetType, guidelineSlug, action string) {
	entry := model.ModerationPublicLog{TargetType: targetType, GuidelineSlug: guidelineSlug, Action: action}
	if err := db.WithContext(ctx).Create(&entry).Error; err != nil {
		log.Printf("moderation: public log: %v", err)
	}
}

// guidelineSlugByID resolves the slug of a guideline row, or "" when unknown.
func guidelineSlugByID(ctx context.Context, db *gorm.DB, id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	var g model.CommunityGuideline
	if err := db.WithContext(ctx).Select("slug").First(&g, "id = ?", *id).Error; err != nil {
		return ""
	}
	return g.Slug
}

// GuidelineService reads and edits guidelines and reads the public log.
type GuidelineService struct {
	db  *gorm.DB
	now func() time.Time
}

func NewGuidelineService(db *gorm.DB) *GuidelineService {
	return &GuidelineService{db: db, now: time.Now}
}

// currentScope selects, per slug, the newest version already in effect.
func (s *GuidelineService) current(ctx context.Context) *gorm.DB {
	return s.db.WithContext(ctx).Where(
		`version = (SELECT MAX(g2.version) FROM community_guidelines g2 WHERE g2.slug = community_guidelines.slug AND g2.effective_at <= ? AND g2.deleted_at IS NULL)`,
		s.now().UTC())
}

// List returns the current version of every guideline.
func (s *GuidelineService) List(ctx context.Context) ([]model.CommunityGuideline, error) {
	var items []model.CommunityGuideline
	err := s.current(ctx).Order("slug ASC").Find(&items).Error
	return items, err
}

// GuidelineDetail is one guideline plus the versions that exist for it.
type GuidelineDetail struct {
	model.CommunityGuideline
	Versions []GuidelineVersion `json:"versions"`
}

// GuidelineVersion lists one stored version.
type GuidelineVersion struct {
	Version     int       `json:"version"`
	EffectiveAt time.Time `json:"effective_at"`
}

// Get returns the current version, or a specific one when version > 0.
func (s *GuidelineService) Get(ctx context.Context, slug string, version int) (GuidelineDetail, error) {
	var g model.CommunityGuideline
	q := s.db.WithContext(ctx).Where("slug = ?", slug)
	var err error
	if version > 0 {
		err = q.Where("version = ? AND effective_at <= ?", version, s.now().UTC()).First(&g).Error
	} else {
		err = s.current(ctx).Where("slug = ?", slug).First(&g).Error
	}
	if err != nil {
		return GuidelineDetail{}, apperr.NotFound("guidelines.not_found", "Guideline not found")
	}
	var versions []GuidelineVersion
	if err := s.db.WithContext(ctx).Model(&model.CommunityGuideline{}).
		Select("version, effective_at").Where("slug = ? AND effective_at <= ?", slug, s.now().UTC()).
		Order("version DESC").Scan(&versions).Error; err != nil {
		return GuidelineDetail{}, err
	}
	return GuidelineDetail{CommunityGuideline: g, Versions: versions}, nil
}

// AdminList returns every stored version, newest first, including ones not yet in effect.
func (s *GuidelineService) AdminList(ctx context.Context) ([]model.CommunityGuideline, error) {
	var items []model.CommunityGuideline
	err := s.db.WithContext(ctx).Order("slug ASC, version DESC").Find(&items).Error
	return items, err
}

// GuidelineInput is the editable part of a guideline.
type GuidelineInput struct {
	Title       string     `json:"title"`
	BodyMD      string     `json:"body_md"`
	EffectiveAt *time.Time `json:"effective_at,omitempty"`
}

// Save stores the input as the next version of slug.
func (s *GuidelineService) Save(ctx context.Context, actorID uuid.UUID, slug string, in GuidelineInput) (model.CommunityGuideline, error) {
	slug = strings.TrimSpace(slug)
	in.Title = strings.TrimSpace(in.Title)
	in.BodyMD = strings.TrimSpace(in.BodyMD)
	if !guidelineSlugPattern.MatchString(slug) {
		return model.CommunityGuideline{}, apperr.BadRequest("guidelines.invalid_slug", "slug must be lowercase letters, digits and hyphens")
	}
	if in.Title == "" || len([]rune(in.Title)) > 200 {
		return model.CommunityGuideline{}, apperr.BadRequest("guidelines.invalid_title", "title must be 1 to 200 characters")
	}
	if in.BodyMD == "" || len([]rune(in.BodyMD)) > maxGuidelineBody {
		return model.CommunityGuideline{}, apperr.BadRequest("guidelines.invalid_body", "body must be 1 to 50000 characters")
	}
	effective := s.now().UTC()
	if in.EffectiveAt != nil {
		effective = in.EffectiveAt.UTC()
	}
	var saved model.CommunityGuideline
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var latest int
		if err := tx.Model(&model.CommunityGuideline{}).Where("slug = ?", slug).Select("COALESCE(MAX(version), 0)").Scan(&latest).Error; err != nil {
			return err
		}
		saved = model.CommunityGuideline{Slug: slug, Title: in.Title, BodyMD: in.BodyMD, Version: latest + 1, EffectiveAt: effective, CreatedBy: &actorID}
		return tx.Create(&saved).Error
	})
	return saved, err
}

// PublicLogItem is one anonymous public record.
type PublicLogItem struct {
	TargetType    string    `json:"target_type"`
	GuidelineSlug string    `json:"guideline_slug"`
	Action        string    `json:"action"`
	CreatedAt     time.Time `json:"created_at"`
}

// PublicLogPage is one page of the public log.
type PublicLogPage struct {
	Items      []PublicLogItem `json:"items"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

// PublicLog lists the public log newest first. The cursor is "<unix nanos>_<uuid>" of the last item.
func (s *GuidelineService) PublicLog(ctx context.Context, cursor string, pageSize int) (PublicLogPage, error) {
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	q := s.db.WithContext(ctx).Model(&model.ModerationPublicLog{}).Order("created_at DESC, id DESC").Limit(pageSize + 1)
	if cursor != "" {
		at, id, ok := parseLogCursor(cursor)
		if !ok {
			return PublicLogPage{}, apperr.BadRequest("validation.invalid_request", "cursor is invalid")
		}
		q = q.Where("(created_at, id) < (?, ?)", at, id)
	}
	var rows []model.ModerationPublicLog
	if err := q.Find(&rows).Error; err != nil {
		return PublicLogPage{}, err
	}
	page := PublicLogPage{Items: make([]PublicLogItem, 0, len(rows))}
	if len(rows) > pageSize {
		last := rows[pageSize-1]
		page.NextCursor = formatLogCursor(last.CreatedAt, last.ID)
		rows = rows[:pageSize]
	}
	for _, r := range rows {
		page.Items = append(page.Items, PublicLogItem{TargetType: r.TargetType, GuidelineSlug: r.GuidelineSlug, Action: r.Action, CreatedAt: r.CreatedAt})
	}
	return page, nil
}
