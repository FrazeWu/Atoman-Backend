package books

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type BookPublicPersonDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

type BookPublicSourceDTO struct {
	Kind  string `json:"kind,omitempty"`
	Title string `json:"title,omitempty"`
	URL   string `json:"url"`
	Note  string `json:"note,omitempty"`
}

type BookPublicPublisherDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type BookPublicProducerDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type BookPublicPostDTO struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Summary     string     `json:"summary,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
}

type BookPublicEditionDTO struct {
	ID               string                  `json:"id"`
	WorkID           string                  `json:"work_id"`
	Title            string                  `json:"title,omitempty"`
	Subtitle         string                  `json:"subtitle,omitempty"`
	EditionStatement string                  `json:"edition_statement,omitempty"`
	Translators      []BookPublicPersonDTO   `json:"translators"`
	PublisherID      string                  `json:"publisher_id,omitempty"`
	Publisher        string                  `json:"publisher,omitempty"`
	PublisherInfo    *BookPublicPublisherDTO `json:"publisher_info,omitempty"`
	ProducerID       string                  `json:"producer_id,omitempty"`
	Producer         string                  `json:"producer,omitempty"`
	ProducerInfo     *BookPublicProducerDTO  `json:"producer_info,omitempty"`
	ISBN10           string                  `json:"isbn10,omitempty"`
	ISBN13           string                  `json:"isbn13,omitempty"`
	Language         string                  `json:"language,omitempty"`
	PublishedDate    *time.Time              `json:"published_date,omitempty"`
	PageCount        int                     `json:"page_count,omitempty"`
	Binding          string                  `json:"binding,omitempty"`
	CoverURL         string                  `json:"cover_url,omitempty"`
}

type BookPublicWorkDTO struct {
	ID              string                 `json:"id"`
	Title           string                 `json:"title"`
	Subtitle        string                 `json:"subtitle,omitempty"`
	OriginalTitle   string                 `json:"original_title,omitempty"`
	Description     string                 `json:"description,omitempty"`
	Language        string                 `json:"language,omitempty"`
	LifecycleStatus string                 `json:"lifecycle_status"`
	RatingScore     float64                `json:"rating_score"`
	RatingCount     int64                  `json:"rating_count"`
	RedirectedFrom  string                 `json:"redirected_from,omitempty"`
	Authors         []BookPublicPersonDTO  `json:"authors"`
	Editions        []BookPublicEditionDTO `json:"editions"`
	Sources         []BookPublicSourceDTO  `json:"sources,omitempty"`
	RelatedPosts    []BookPublicPostDTO    `json:"related_posts,omitempty"`
}

type BookPublicEditionDetailDTO struct {
	Edition BookPublicEditionDTO  `json:"edition"`
	Work    BookPublicWorkDTO     `json:"work"`
	Sources []BookPublicSourceDTO `json:"sources,omitempty"`
}

type CatalogFilterOptions struct {
	Languages []string
	MinRating float64
	YearFrom  int
	YearTo    int
}

func (s *Service) SearchPublicCatalog(ctx context.Context, query string, limit, offset int) ([]BookPublicWorkDTO, int64, error) {
	return s.searchBookCatalogFiltered(ctx, query, CatalogFilterOptions{}, limit, offset, false)
}

func (s *Service) SearchBookWorks(ctx context.Context, query string, limit, offset int) ([]BookPublicWorkDTO, int64, error) {
	return s.searchBookCatalogFiltered(ctx, query, CatalogFilterOptions{}, limit, offset, true)
}

func (s *Service) SearchBookWorksFiltered(ctx context.Context, query string, filters CatalogFilterOptions, limit, offset int) ([]BookPublicWorkDTO, int64, error) {
	return s.searchBookCatalogFiltered(ctx, query, filters, limit, offset, true)
}

func (s *Service) buildPublicCatalogBaseQuery(ctx context.Context, query string, wikiOnly bool) *gorm.DB {
	return s.buildPublicCatalogBaseQueryFiltered(ctx, query, wikiOnly, CatalogFilterOptions{})
}

func (s *Service) buildPublicCatalogBaseQueryFiltered(ctx context.Context, query string, wikiOnly bool, filters CatalogFilterOptions) *gorm.DB {
	base := s.db.WithContext(ctx).Model(&model.BookWork{}).
		Where("lifecycle_status = ? AND edit_status <> ?", model.BookLifecycleStatusActive, model.BookEditStatusClosed)
	if wikiOnly {
		base = base.Where("EXISTS (SELECT 1 FROM revisions WHERE content_type = 'book_work' AND content_id = book_works.id AND is_current = true AND deleted_at IS NULL)")
	}
	if query != "" {
		pattern := "%" + escapeBookCatalogQuery(query) + "%"
		// 分别匹配书名和作者，让两个分支各自使用索引；UNION 保证同时命中不重复。
		base = base.Where(`book_works.id IN (
			SELECT id FROM book_works WHERE deleted_at IS NULL AND
			(title ILIKE ? ESCAPE '\' OR original_title ILIKE ? ESCAPE '\' OR subtitle ILIKE ? ESCAPE '\')
			UNION
			SELECT bc.work_id FROM book_people bp JOIN book_contributions bc ON bc.person_id = bp.id
			WHERE bc.deleted_at IS NULL AND bp.deleted_at IS NULL AND bp.name ILIKE ? ESCAPE '\'
		)`, pattern, pattern, pattern, pattern)
	}
	if len(filters.Languages) > 0 {
		base = base.Where("book_works.language IN ?", filters.Languages)
	}
	if filters.MinRating > 0 {
		ratingsSub := s.db.WithContext(ctx).Table("(?) AS ratings", bookWeightedRatingQuery(s.db.WithContext(ctx))).
			Select("ratings.work_id").
			Where("ratings.weighted_rating_score >= ?", filters.MinRating)
		base = base.Where("book_works.id IN (?)", ratingsSub)
	}
	if filters.YearFrom > 0 || filters.YearTo > 0 {
		editions := s.db.WithContext(ctx).Model(&model.BookEdition{}).
			Select("1").Where("book_editions.work_id = book_works.id AND book_editions.lifecycle_status = 'active' AND book_editions.edit_status <> 'closed'")
		if filters.YearFrom > 0 {
			editions = editions.Where("published_date >= make_date(?, 1, 1)", filters.YearFrom)
		}
		if filters.YearTo > 0 {
			editions = editions.Where("published_date < make_date(?, 1, 1) + INTERVAL '1 year'", filters.YearTo)
		}
		base = base.Where("EXISTS (?)", editions)
	}
	return base
}

func (s *Service) searchBookCatalog(ctx context.Context, query string, limit, offset int, wikiOnly bool) ([]BookPublicWorkDTO, int64, error) {
	return s.searchBookCatalogFiltered(ctx, query, CatalogFilterOptions{}, limit, offset, wikiOnly)
}

func (s *Service) searchBookCatalogFiltered(ctx context.Context, query string, filters CatalogFilterOptions, limit, offset int, wikiOnly bool) ([]BookPublicWorkDTO, int64, error) {
	if s == nil || s.db == nil {
		return nil, 0, errors.New("book catalog database is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	limit, offset = normalizeCatalogPagination(limit, offset)
	query = strings.TrimSpace(query)

	total, err := s.countPublicCatalogFiltered(ctx, query, wikiOnly, filters)
	if err != nil {
		return nil, 0, err
	}
	var works []model.BookWork
	base := s.buildPublicCatalogBaseQueryFiltered(ctx, query, wikiOnly, filters)
	if err := base.Order("title ASC").Offset(offset).Limit(limit).Find(&works).Error; err != nil {
		return nil, 0, err
	}
	result, err := s.buildPublicWorkDTOs(ctx, works, false)
	return result, total, err
}

func (s *Service) countPublicCatalog(ctx context.Context, query string, wikiOnly bool) (int64, error) {
	return s.countPublicCatalogFiltered(ctx, query, wikiOnly, CatalogFilterOptions{})
}

func (s *Service) countPublicCatalogFiltered(ctx context.Context, query string, wikiOnly bool, filters CatalogFilterOptions) (int64, error) {
	cacheKey := "catalog:" + query
	if wikiOnly {
		cacheKey = "books-v2:" + query
	}
	if len(filters.Languages) > 0 || filters.MinRating > 0 || filters.YearFrom > 0 || filters.YearTo > 0 {
		cacheKey += fmt.Sprintf(":l=%s:r=%.1f:y=%d-%d", strings.Join(filters.Languages, ","), filters.MinRating, filters.YearFrom, filters.YearTo)
	}
	return s.catalogCounts.Get(ctx, cacheKey, func(loadCtx context.Context) (int64, error) {
		var total int64
		err := s.buildPublicCatalogBaseQueryFiltered(loadCtx, query, wikiOnly, filters).Count(&total).Error
		return total, err
	})
}

func (s *Service) GetPublicWork(ctx context.Context, workID uuid.UUID) (BookPublicWorkDTO, error) {
	if s == nil || s.db == nil {
		return BookPublicWorkDTO{}, errors.New("book catalog database is required")
	}
	var work model.BookWork
	if err := s.db.WithContext(ctx).Where("id = ? AND lifecycle_status = ? AND edit_status <> ?", workID, model.BookLifecycleStatusActive, model.BookEditStatusClosed).First(&work).Error; err != nil {
		var merged model.BookWork
		if mergedErr := s.db.WithContext(ctx).Where("id = ? AND lifecycle_status = ? AND redirect_to IS NOT NULL", workID, model.BookLifecycleStatusMerged).First(&merged).Error; mergedErr == nil {
			if merged.RedirectTo != nil {
				redirected, redirectErr := s.GetPublicWork(ctx, *merged.RedirectTo)
				if redirectErr == nil {
					redirected.RedirectedFrom = workID.String()
					return redirected, nil
				}
			}
		}
		return BookPublicWorkDTO{}, publicBookNotFound(err)
	}
	works, err := s.buildPublicWorkDTOs(ctx, []model.BookWork{work}, true)
	if err != nil {
		return BookPublicWorkDTO{}, err
	}
	return works[0], nil
}

func (s *Service) GetPublicEdition(ctx context.Context, editionID uuid.UUID) (BookPublicEditionDetailDTO, error) {
	if s == nil || s.db == nil {
		return BookPublicEditionDetailDTO{}, errors.New("book catalog database is required")
	}
	var edition model.BookEdition
	if err := s.db.WithContext(ctx).Where("id = ? AND lifecycle_status = ?", editionID, model.BookLifecycleStatusActive).First(&edition).Error; err != nil {
		return BookPublicEditionDetailDTO{}, publicBookNotFound(err)
	}
	work, err := s.GetPublicWork(ctx, edition.WorkID)
	if err != nil {
		return BookPublicEditionDetailDTO{}, err
	}
	var sources []model.BookSource
	if err := s.db.WithContext(ctx).Where("target_type IN ? AND target_id = ?", []string{"edition", "book_edition"}, edition.ID).Order("created_at ASC").Find(&sources).Error; err != nil {
		return BookPublicEditionDetailDTO{}, err
	}
	publicEdition := buildBookPublicEditionDTO(edition, s.findBookPublisher(ctx, edition.PublisherID), s.findBookProducer(ctx, edition.ProducerID))
	for _, candidate := range work.Editions {
		if candidate.ID == edition.ID.String() {
			publicEdition = candidate
			break
		}
	}
	return BookPublicEditionDetailDTO{
		Edition: publicEdition,
		Work:    work,
		Sources: buildBookPublicSources(sources),
	}, nil
}

func (s *Service) buildPublicWorkDTOs(ctx context.Context, works []model.BookWork, includeSources bool) ([]BookPublicWorkDTO, error) {
	if len(works) == 0 {
		return []BookPublicWorkDTO{}, nil
	}
	workIDs := make([]uuid.UUID, 0, len(works))
	for _, work := range works {
		workIDs = append(workIDs, work.ID)
	}
	var editions []model.BookEdition
	if err := s.db.WithContext(ctx).Where("work_id IN ? AND lifecycle_status = ?", workIDs, model.BookLifecycleStatusActive).Order("published_date ASC NULLS LAST, title ASC").Find(&editions).Error; err != nil {
		return nil, err
	}
	var contributions []model.BookContribution
	editionIDs := make([]uuid.UUID, 0, len(editions))
	for _, edition := range editions {
		editionIDs = append(editionIDs, edition.ID)
	}
	if err := s.db.WithContext(ctx).Where("(work_id IN ? AND edition_id IS NULL AND role IN ?) OR (edition_id IN ? AND role = 'translator')", workIDs, []string{"author", "translator", "editor"}, editionIDs).Order("position ASC").Find(&contributions).Error; err != nil {
		return nil, err
	}
	type ratingAggregate struct {
		WorkID      uuid.UUID `gorm:"column:work_id"`
		RatingScore float64   `gorm:"column:rating_score"`
		RatingCount int64     `gorm:"column:rating_count"`
	}
	var ratingRows []ratingAggregate
	if err := s.db.WithContext(ctx).Model(&model.BookRating{}).
		Select("work_id, COALESCE(AVG(score), 0) AS rating_score, COUNT(*) AS rating_count").
		Where("work_id IN ?", workIDs).Group("work_id").Find(&ratingRows).Error; err != nil {
		return nil, err
	}
	ratings := make(map[uuid.UUID]ratingAggregate, len(ratingRows))
	for _, row := range ratingRows {
		ratings[row.WorkID] = row
	}
	personIDs := make([]uuid.UUID, 0, len(contributions))
	for _, contribution := range contributions {
		personIDs = append(personIDs, contribution.PersonID)
	}
	people := make(map[uuid.UUID]model.BookPerson)
	if len(personIDs) > 0 {
		var rows []model.BookPerson
		if err := s.db.WithContext(ctx).Where("id IN ? AND lifecycle_status = ?", personIDs, model.BookLifecycleStatusActive).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, person := range rows {
			people[person.ID] = person
		}
	}
	publishers := make(map[uuid.UUID]model.BookPublisher)
	if model.HasTableCached(s.db, &model.BookPublisher{}) {
		publisherIDs := make([]uuid.UUID, 0, len(editions))
		for _, edition := range editions {
			if edition.PublisherID != nil {
				publisherIDs = append(publisherIDs, *edition.PublisherID)
			}
		}
		if len(publisherIDs) > 0 {
			var rows []model.BookPublisher
			if err := s.db.WithContext(ctx).Where("id IN ? AND lifecycle_status = ?", publisherIDs, model.BookLifecycleStatusActive).Find(&rows).Error; err != nil {
				return nil, err
			}
			for _, publisher := range rows {
				publishers[publisher.ID] = publisher
			}
		}
	}
	producers := make(map[uuid.UUID]model.BookProducer)
	if model.HasTableCached(s.db, &model.BookProducer{}) {
		producerIDs := make([]uuid.UUID, 0, len(editions))
		for _, edition := range editions {
			if edition.ProducerID != nil {
				producerIDs = append(producerIDs, *edition.ProducerID)
			}
		}
		if len(producerIDs) > 0 {
			var rows []model.BookProducer
			if err := s.db.WithContext(ctx).Where("id IN ? AND lifecycle_status = ?", producerIDs, model.BookLifecycleStatusActive).Find(&rows).Error; err != nil {
				return nil, err
			}
			for _, producer := range rows {
				producers[producer.ID] = producer
			}
		}
	}
	var sources []model.BookSource
	if includeSources {
		sourceQuery := s.db.WithContext(ctx).Where("target_type IN ? AND target_id IN ?", []string{"work", "book_work"}, workIDs)
		if model.HasTableCached(s.db, &model.BookEdit{}) {
			sourceQuery = sourceQuery.Where("book_edit_id IS NULL OR EXISTS (SELECT 1 FROM book_edits WHERE book_edits.id = book_sources.book_edit_id AND book_edits.status = ?)", model.BookEditStatusApproved)
		} else {
			sourceQuery = sourceQuery.Where("book_edit_id IS NULL")
		}
		if err := sourceQuery.Order("created_at ASC").Find(&sources).Error; err != nil {
			return nil, err
		}
	}
	var relatedPosts []struct {
		WorkID      uuid.UUID  `gorm:"column:work_id"`
		PostID      uuid.UUID  `gorm:"column:post_id"`
		Title       string     `gorm:"column:title"`
		Summary     string     `gorm:"column:summary"`
		PublishedAt *time.Time `gorm:"column:published_at"`
	}
	if model.HasTableCached(s.db, &model.BookPostLink{}) && model.HasTableCached(s.db, &model.Post{}) {
		if err := s.db.WithContext(ctx).Table("book_post_links AS links").Select("links.work_id, posts.id AS post_id, posts.title, posts.summary, posts.published_at").Joins("JOIN posts ON posts.id = links.post_id AND posts.status = ? AND posts.visibility = ?", "published", "public").Where("links.work_id IN ? AND links.deleted_at IS NULL", workIDs).Order("posts.published_at DESC NULLS LAST").Scan(&relatedPosts).Error; err != nil {
			return nil, err
		}
	}
	result := make([]BookPublicWorkDTO, 0, len(works))
	for _, work := range works {
		dto := BookPublicWorkDTO{
			ID:              work.ID.String(),
			Title:           work.Title,
			Subtitle:        work.Subtitle,
			OriginalTitle:   work.OriginalTitle,
			Description:     work.Description,
			Language:        work.Language,
			LifecycleStatus: work.LifecycleStatus,
			RatingScore:     work.RatingScore,
			RatingCount:     work.RatingCount,
			Authors:         []BookPublicPersonDTO{},
			Editions:        []BookPublicEditionDTO{},
			RelatedPosts:    []BookPublicPostDTO{},
		}
		if rating, ok := ratings[work.ID]; ok {
			dto.RatingScore = math.Round(rating.RatingScore*10) / 10
			dto.RatingCount = rating.RatingCount
		}
		for _, contribution := range contributions {
			if contribution.EditionID != nil || contribution.WorkID == nil || *contribution.WorkID != work.ID {
				continue
			}
			person, ok := people[contribution.PersonID]
			if ok {
				dto.Authors = append(dto.Authors, BookPublicPersonDTO{ID: person.ID.String(), Name: person.Name, Role: contribution.Role})
			}
		}
		for _, edition := range editions {
			if edition.WorkID == work.ID {
				publisher := publishers[uuid.Nil]
				if edition.PublisherID != nil {
					publisher = publishers[*edition.PublisherID]
				}
				producer := producers[uuid.Nil]
				if edition.ProducerID != nil {
					producer = producers[*edition.ProducerID]
				}
				publicEdition := buildBookPublicEditionDTO(edition, &publisher, &producer)
				for _, contribution := range contributions {
					if contribution.EditionID != nil && *contribution.EditionID == edition.ID && contribution.Role == "translator" {
						if person, ok := people[contribution.PersonID]; ok {
							publicEdition.Translators = append(publicEdition.Translators, BookPublicPersonDTO{ID: person.ID.String(), Name: person.Name, Role: "translator"})
						}
					}
				}
				dto.Editions = append(dto.Editions, publicEdition)
			}
		}
		if includeSources {
			for _, source := range sources {
				if source.TargetID == work.ID {
					dto.Sources = append(dto.Sources, buildBookPublicSourceDTO(source))
				}
			}
		}
		for _, post := range relatedPosts {
			if post.WorkID == work.ID {
				dto.RelatedPosts = append(dto.RelatedPosts, BookPublicPostDTO{ID: post.PostID.String(), Title: post.Title, Summary: post.Summary, PublishedAt: post.PublishedAt})
			}
		}
		result = append(result, dto)
	}
	return result, nil
}

func normalizeCatalogPagination(limit, offset int) (int, int) {
	if limit < 1 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

func escapeBookCatalogQuery(query string) string {
	query = strings.ReplaceAll(query, `\`, `\\`)
	query = strings.ReplaceAll(query, "%", `\%`)
	return strings.ReplaceAll(query, "_", `\_`)
}

func buildBookPublicEditionDTO(edition model.BookEdition, publisher *model.BookPublisher, producer *model.BookProducer) BookPublicEditionDTO {
	coverURL := strings.TrimSpace(edition.CoverURL)
	dto := BookPublicEditionDTO{
		Subtitle: edition.Subtitle, EditionStatement: edition.EditionStatement, Translators: []BookPublicPersonDTO{},
		ID: edition.ID.String(), WorkID: edition.WorkID.String(), Title: edition.Title,
		PublisherID: uuidPointerString(edition.PublisherID), Publisher: edition.Publisher, ISBN10: edition.ISBN10, ISBN13: edition.ISBN13,
		ProducerID: uuidPointerString(edition.ProducerID), Producer: edition.Producer,
		Language: edition.Language, PublishedDate: edition.PublishedDate, PageCount: edition.PageCount,
		Binding: edition.Binding, CoverURL: coverURL,
	}
	if publisher != nil && publisher.ID != uuid.Nil {
		dto.Publisher = publisher.Name
		dto.PublisherInfo = &BookPublicPublisherDTO{ID: publisher.ID.String(), Name: publisher.Name}
	}
	if producer != nil && producer.ID != uuid.Nil {
		dto.Producer = producer.Name
		dto.ProducerInfo = &BookPublicProducerDTO{ID: producer.ID.String(), Name: producer.Name}
	}
	return dto
}

func (s *Service) findBookPublisher(ctx context.Context, id *uuid.UUID) *model.BookPublisher {
	if id == nil || !model.HasTableCached(s.db, &model.BookPublisher{}) {
		return nil
	}
	var publisher model.BookPublisher
	if err := s.db.WithContext(ctx).Where("id = ? AND lifecycle_status = ?", *id, model.BookLifecycleStatusActive).First(&publisher).Error; err != nil {
		return nil
	}
	return &publisher
}

func (s *Service) findBookProducer(ctx context.Context, id *uuid.UUID) *model.BookProducer {
	if id == nil || !model.HasTableCached(s.db, &model.BookProducer{}) {
		return nil
	}
	var producer model.BookProducer
	if err := s.db.WithContext(ctx).Where("id = ? AND lifecycle_status = ?", *id, model.BookLifecycleStatusActive).First(&producer).Error; err != nil {
		return nil
	}
	return &producer
}

func uuidPointerString(value *uuid.UUID) string {
	if value == nil || *value == uuid.Nil {
		return ""
	}
	return value.String()
}

func buildBookPublicSources(sources []model.BookSource) []BookPublicSourceDTO {
	result := make([]BookPublicSourceDTO, 0, len(sources))
	for _, source := range sources {
		result = append(result, buildBookPublicSourceDTO(source))
	}
	return result
}

func buildBookPublicSourceDTO(source model.BookSource) BookPublicSourceDTO {
	return BookPublicSourceDTO{Kind: source.Kind, Title: source.Title, URL: source.URL, Note: source.Note}
}

func publicBookNotFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return apperr.NotFound("books.catalog_not_found", "Public book not found")
	}
	return err
}
