package blog

import (
	"context"
	"errors"
	"strings"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/searchtext"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	blogSearchSortRelevance = "relevance"
	blogSearchSortRecent    = "recent"
	blogDigestPeriodDay     = "day"
	blogDigestPeriodWeek    = "week"
)

type BlogSearchQuery struct {
	Text          string
	Tag           string
	AuthorID      *uuid.UUID
	ChannelID     *uuid.UUID
	CollectionID  *uuid.UUID
	AuthorIDs     []uuid.UUID
	ChannelIDs    []uuid.UUID
	CollectionIDs []uuid.UUID
	Tags          []string
	Sort          string
	Page          int
	PageSize      int
}

type BlogSearchResultDTO struct {
	ID             uuid.UUID                 `json:"id"`
	Title          string                    `json:"title"`
	Summary        string                    `json:"summary"`
	Snippet        string                    `json:"snippet"`
	MatchField     string                    `json:"match_field"`
	CoverURL       string                    `json:"cover_url"`
	PublishedAt    *time.Time                `json:"published_at,omitempty"`
	CreatedAt      time.Time                 `json:"created_at"`
	Channel        *RecommendationChannelDTO `json:"channel,omitempty"`
	User           *RecommendationAuthorDTO  `json:"user,omitempty"`
	CollectionID   *uuid.UUID                `json:"collection_id,omitempty"`
	TargetPath     string                    `json:"target_path"`
	PublicTagCount int64                     `json:"public_tag_count"`
}

type BlogDigestItemDTO struct {
	ID          uuid.UUID                 `json:"id"`
	Title       string                    `json:"title"`
	Summary     string                    `json:"summary"`
	CoverURL    string                    `json:"cover_url"`
	PublishedAt *time.Time                `json:"published_at,omitempty"`
	Channel     *RecommendationChannelDTO `json:"channel,omitempty"`
	TargetPath  string                    `json:"target_path"`
}

type BlogDigestDTO struct {
	Period      string              `json:"period"`
	PeriodStart time.Time           `json:"period_start"`
	PeriodEnd   time.Time           `json:"period_end"`
	Total       int64               `json:"total"`
	Items       []BlogDigestItemDTO `json:"items"`
}

func normalizeBlogSearchSort(raw string) (string, error) {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "", blogSearchSortRelevance:
		return blogSearchSortRelevance, nil
	case blogSearchSortRecent:
		return blogSearchSortRecent, nil
	default:
		return "", apperr.BadRequest("validation.invalid_request", "sort must be one of relevance, recent")
	}
}

func normalizeBlogDigestPeriod(raw string) (string, time.Duration, error) {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "", blogDigestPeriodWeek:
		return blogDigestPeriodWeek, 7 * 24 * time.Hour, nil
	case blogDigestPeriodDay:
		return blogDigestPeriodDay, 24 * time.Hour, nil
	default:
		return "", 0, apperr.BadRequest("validation.invalid_request", "period must be one of day, week")
	}
}

func (s *Service) SearchPublishedBlogContents(input BlogSearchQuery) ([]BlogSearchResultDTO, int64, error) {
	page, size := normalizeBlogSearchPage(input.Page, input.PageSize)
	return s.SearchPublishedBlogContentsPage(s.db.Statement.Context, input, size, (page-1)*size, true)
}

// SearchPublishedBlogContentsPage 与旧搜索共用全文条件；预览只读取 limit 条，不计算总数。
func (s *Service) SearchPublishedBlogContentsPage(ctx context.Context, input BlogSearchQuery, limit, offset int, exactTotal bool) ([]BlogSearchResultDTO, int64, error) {
	db := s.db.WithContext(ctx)
	text := strings.TrimSpace(input.Text)
	tag := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(input.Tag)), " "))
	if text == "" && tag == "" {
		return []BlogSearchResultDTO{}, 0, nil
	}
	sortMode, err := normalizeBlogSearchSort(input.Sort)
	if err != nil {
		return nil, 0, err
	}
	run := func(terms []string) ([]canonicalBlogPostRow, int64, error) {
		newQuery := func() *gorm.DB {
			query := canonicalBlogPostsQuery(db).
				Where("posts.status = ? AND (posts.visibility = ? OR posts.visibility = ?)", "published", "", "public")
			if input.AuthorID != nil {
				query = query.Where("posts.author_id = ?", *input.AuthorID)
			}
			if input.ChannelID != nil {
				query = query.Where("posts.channel_id = ?", *input.ChannelID)
			}
			if input.CollectionID != nil {
				query = query.Where("memberships.collection_id = ?", *input.CollectionID)
			}
			if len(input.AuthorIDs) > 0 {
				query = query.Where("posts.author_id IN ?", input.AuthorIDs)
			}
			if len(input.ChannelIDs) > 0 {
				query = query.Where("posts.channel_id IN ?", input.ChannelIDs)
			}
			if len(input.CollectionIDs) > 0 {
				query = query.Where("EXISTS (SELECT 1 FROM content_collection_memberships cm WHERE cm.content_id = posts.id AND cm.collection_id IN ?)", input.CollectionIDs)
			}
			if len(input.Tags) > 0 {
				query = query.Where("EXISTS (SELECT 1 FROM content_blog_tags bt WHERE bt.content_id = posts.id AND bt.name IN ?)", input.Tags)
			}
			if tag != "" {
				query = query.Where("EXISTS (SELECT 1 FROM content_blog_tags WHERE content_blog_tags.content_id = posts.id AND content_blog_tags.name = ?)", tag)
			}
			if len(terms) > 0 {
				query = applyBlogSearchFilterTerms(query, terms)
			}
			return query
		}

		var count int64
		if exactTotal {
			if err := newQuery().Count(&count).Error; err != nil {
				return nil, 0, err
			}
			if count == 0 {
				return []canonicalBlogPostRow{}, 0, nil
			}
		}

		var found []canonicalBlogPostRow
		query := blogSearchOrderTerms(newQuery(), text, terms, sortMode)
		if err := query.Offset(offset).Limit(limit).Find(&found).Error; err != nil {
			return nil, 0, err
		}
		return found, count, nil
	}

	terms := searchtext.Terms(text)
	rows, total, err := run(terms)
	if err != nil {
		return nil, 0, err
	}
	if len(rows) == 0 && total == 0 && offset == 0 && text != "" {
		if fallback := searchtext.CJKFallbackTerms(text); len(fallback) >= 2 {
			rows, total, err = run(fallback)
			if err != nil {
				return nil, 0, err
			}
		}
	}
	if len(rows) == 0 {
		return []BlogSearchResultDTO{}, total, nil
	}
	contents, err := hydrateCanonicalBlogContents(db, rows)
	if err != nil {
		return nil, 0, err
	}
	// 公共标签数按本页批量聚合，避免每条结果各查一次。
	ids := make([]uuid.UUID, 0, len(contents))
	for _, content := range contents {
		ids = append(ids, content.ID)
	}
	var counts []struct {
		ContentID uuid.UUID
		Count     int64
	}
	if len(ids) > 0 {
		if err := db.Model(&model.ContentBlogUserTag{}).Select("content_id, COUNT(*) AS count").Where("content_id IN ?", ids).Group("content_id").Scan(&counts).Error; err != nil {
			return nil, 0, err
		}
	}
	tagCounts := make(map[uuid.UUID]int64, len(counts))
	for _, count := range counts {
		tagCounts[count.ContentID] = count.Count
	}
	items := make([]BlogSearchResultDTO, 0, len(contents))
	for _, content := range contents {
		snippet, matchField := blogSearchSnippet(content, text)
		if text == "" {
			snippet, matchField = content.Summary, "tag"
		}
		items = append(items, BlogSearchResultDTO{
			ID: content.ID, Title: content.Title, Summary: content.Summary, Snippet: snippet, MatchField: matchField,
			CoverURL: content.CoverURL, PublishedAt: content.PublishedAt, CreatedAt: content.CreatedAt,
			Channel: recommendationChannel(content.Channel), User: recommendationAuthor(content.User),
			CollectionID: content.CollectionID, TargetPath: "/posts/post/" + content.ID.String(), PublicTagCount: tagCounts[content.ID],
		})
	}
	return items, total, nil
}

func normalizeBlogSearchPage(page, pageSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}

func applyBlogSearchFilter(query *gorm.DB, text string) *gorm.DB {
	return applyBlogSearchFilterTerms(query, searchtext.Terms(text))
}

func applyBlogSearchFilterTerms(query *gorm.DB, terms []string) *gorm.DB {
	isPG := query.Dialector.Name() == "postgres" || query.Dialector.Name() == "pgx"
	for _, term := range terms {
		pattern := "%" + escapeBlogSearchLike(term) + "%"
		if isPG {
			query = query.Where(`(
				(`+blogSearchEntryVector+`) @@ websearch_to_tsquery('simple', ?) OR
				(`+blogSearchContentVector+`) @@ websearch_to_tsquery('simple', ?) OR
				LOWER(posts.title) LIKE LOWER(?) ESCAPE '\' OR
				LOWER(posts.summary) LIKE LOWER(?) ESCAPE '\' OR
				LOWER(blog_extensions.content) LIKE LOWER(?) ESCAPE '\'
			)`, term, term, pattern, pattern, pattern)
		} else {
			lowerPattern := strings.ToLower(pattern)
			query = query.Where(`(
				LOWER(posts.title) LIKE ? ESCAPE '\' OR
				LOWER(posts.summary) LIKE ? ESCAPE '\' OR
				LOWER(blog_extensions.content) LIKE ? ESCAPE '\'
			)`, lowerPattern, lowerPattern, lowerPattern)
		}
	}
	return query
}

const blogSearchEntryVector = `
	to_tsvector('simple', COALESCE(posts.title, '') || ' ' || COALESCE(posts.summary, ''))
`

const blogSearchContentVector = `
	to_tsvector('simple', COALESCE(blog_extensions.content, ''))
`

func blogSearchOrder(query *gorm.DB, text, sortMode string) *gorm.DB {
	return blogSearchOrderTerms(query, text, searchtext.Terms(text), sortMode)
}

func blogSearchOrderTerms(query *gorm.DB, text string, terms []string, sortMode string) *gorm.DB {
	if sortMode == blogSearchSortRecent {
		return query.Order("COALESCE(posts.published_at, posts.created_at) DESC, posts.id DESC")
	}
	pattern := "%" + escapeBlogSearchLike(text) + "%"
	prefix := escapeBlogSearchLike(text) + "%"
	allTitleSQL := "FALSE"
	var allTitleVars []any
	if len(terms) > 1 {
		parts := make([]string, len(terms))
		for i, term := range terms {
			parts[i] = `LOWER(posts.title) LIKE LOWER(?) ESCAPE '\'`
			allTitleVars = append(allTitleVars, "%"+escapeBlogSearchLike(term)+"%")
		}
		allTitleSQL = "(" + strings.Join(parts, " AND ") + ")"
	}
	if query.Dialector.Name() == "postgres" || query.Dialector.Name() == "pgx" {
		vars := []any{text, text, text, prefix}
		vars = append(vars, allTitleVars...)
		vars = append(vars, pattern, pattern)
		return query.Order(clause.OrderBy{Expression: clause.Expr{
			SQL: `(
				ts_rank((` + blogSearchEntryVector + `), websearch_to_tsquery('simple', ?)) +
				ts_rank((` + blogSearchContentVector + `), websearch_to_tsquery('simple', ?)) +
				CASE WHEN LOWER(posts.title) = LOWER(?) THEN 4.0 ELSE 0 END +
				CASE WHEN LOWER(posts.title) LIKE LOWER(?) ESCAPE '\' THEN 2.0 ELSE 0 END +
				CASE WHEN ` + allTitleSQL + ` THEN 1.5 ELSE 0 END +
				CASE WHEN LOWER(posts.summary) LIKE LOWER(?) ESCAPE '\' THEN 1.0 ELSE 0 END +
				CASE WHEN LOWER(blog_extensions.content) LIKE LOWER(?) ESCAPE '\' THEN 0.5 ELSE 0 END
			) DESC, COALESCE(posts.published_at, posts.created_at) DESC, posts.id DESC`,
			Vars: vars, WithoutParentheses: true,
		}})
	}
	vars := []any{text, prefix}
	vars = append(vars, allTitleVars...)
	vars = append(vars, pattern)
	return query.Order(clause.OrderBy{Expression: clause.Expr{
		SQL: `CASE
			WHEN LOWER(posts.title) = LOWER(?) THEN 0
			WHEN LOWER(posts.title) LIKE LOWER(?) ESCAPE '\' THEN 1
			WHEN ` + allTitleSQL + ` THEN 2
			WHEN LOWER(posts.summary) LIKE LOWER(?) ESCAPE '\' THEN 3
			ELSE 4
		END, COALESCE(posts.published_at, posts.created_at) DESC, posts.id DESC`,
		Vars: vars, WithoutParentheses: true,
	}})
}

func escapeBlogSearchLike(value string) string {
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "%", "\\%")
	return strings.ReplaceAll(value, "_", "\\_")
}

func blogSearchSnippet(content BlogContent, query string) (string, string) {
	terms := searchtext.Terms(query)
	fallback := searchtext.CJKFallbackTerms(query)
	containsAny := func(lowerPlain string) bool {
		if needle := strings.ToLower(strings.TrimSpace(query)); needle != "" && strings.Contains(lowerPlain, needle) {
			return true
		}
		for _, t := range terms {
			if strings.Contains(lowerPlain, strings.ToLower(t)) {
				return true
			}
		}
		for _, t := range fallback {
			if strings.Contains(lowerPlain, strings.ToLower(t)) {
				return true
			}
		}
		return false
	}
	for _, candidate := range []struct {
		name  string
		value string
	}{
		{name: "title", value: content.Title},
		{name: "summary", value: content.Summary},
		{name: "content", value: content.Content},
	} {
		plain := compactBlogSearchText(candidate.value)
		if plain == "" {
			continue
		}
		if containsAny(strings.ToLower(plain)) {
			return searchtext.ExtractSnippet(plain, query, 96, "..."), candidate.name
		}
	}
	if summary := compactBlogSearchText(content.Summary); summary != "" {
		return searchtext.ExtractSnippet(summary, "", 96, "..."), "summary"
	}
	return searchtext.ExtractSnippet(compactBlogSearchText(content.Content), "", 96, "..."), "content"
}

func compactBlogSearchText(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func (s *Service) HideBlogRecommendation(userID, contentID uuid.UUID) error {
	var feedback model.BlogRecommendationFeedback
	err := s.db.Where("user_id = ? AND content_id = ? AND action = ?", userID, contentID, "hide").First(&feedback).Error
	if err == nil {
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return s.db.Create(&model.BlogRecommendationFeedback{UserID: userID, ContentID: contentID, Action: "hide"}).Error
}

func (s *Service) RestoreBlogRecommendation(userID, contentID uuid.UUID) error {
	return s.db.Where("user_id = ? AND content_id = ? AND action = ?", userID, contentID, "hide").Delete(&model.BlogRecommendationFeedback{}).Error
}

func (s *Service) BlogDigest(userID uuid.UUID, rawPeriod string) (BlogDigestDTO, error) {
	period, duration, err := normalizeBlogDigestPeriod(rawPeriod)
	if err != nil {
		return BlogDigestDTO{}, err
	}
	now := time.Now().UTC()
	result := BlogDigestDTO{Period: period, PeriodStart: now.Add(-duration), PeriodEnd: now, Items: []BlogDigestItemDTO{}}

	var channelIDs []uuid.UUID
	if err := s.db.Table("feed_sources").Select("feed_sources.source_id").
		Joins("JOIN subscriptions ON subscriptions.feed_source_id = feed_sources.id").
		Where("subscriptions.user_id = ? AND feed_sources.source_type = ?", userID, "internal_channel").
		Where("subscriptions.deleted_at IS NULL AND feed_sources.deleted_at IS NULL AND subscriptions.is_muted = false AND subscriptions.is_paused = false").
		Scan(&channelIDs).Error; err != nil {
		return BlogDigestDTO{}, err
	}
	channelIDs = dedupeUUIDs(channelIDs)
	if len(channelIDs) == 0 {
		return result, nil
	}

	newQuery := func() *gorm.DB {
		return canonicalBlogPostsQuery(s.db).
			Where("posts.status = ? AND (posts.visibility = ? OR posts.visibility = ?)", "published", "", "public").
			Where("posts.channel_id IN ?", channelIDs).
			Where("COALESCE(posts.published_at, posts.created_at) >= ?", result.PeriodStart)
	}
	if err := newQuery().Count(&result.Total).Error; err != nil {
		return BlogDigestDTO{}, err
	}
	if result.Total == 0 {
		return result, nil
	}
	var rows []canonicalBlogPostRow
	if err := newQuery().Order("COALESCE(posts.published_at, posts.created_at) DESC, posts.id DESC").Limit(5).Find(&rows).Error; err != nil {
		return BlogDigestDTO{}, err
	}
	contents, err := hydrateCanonicalBlogContents(s.db, rows)
	if err != nil {
		return BlogDigestDTO{}, err
	}
	for _, content := range contents {
		result.Items = append(result.Items, BlogDigestItemDTO{
			ID: content.ID, Title: content.Title, Summary: content.Summary, CoverURL: content.CoverURL,
			PublishedAt: content.PublishedAt, Channel: recommendationChannel(content.Channel), TargetPath: "/posts/post/" + content.ID.String(),
		})
	}
	return result, nil
}
