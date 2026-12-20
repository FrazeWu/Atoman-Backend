package forum

import (
	"context"
	"encoding/json"
	"strings"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/searchtext"
	"github.com/google/uuid"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (r *Repo) SearchTopics(user authctx.CurrentUser, query ListTopicsQuery) ([]model.ForumTopic, int64, error) {
	return r.searchTopicsPage(r.db.Statement.Context, user, TopicSearchOptions{Query: query.Search,
		Limit: normalizedPageSize(query.PageSize), Offset: offset(query.Page, query.PageSize), ExactTotal: true}, false)
}

type TopicSearchOptions struct {
	Query, Sort   string
	CategoryIDs   []uuid.UUID
	Tags          []string
	Limit, Offset int
	ExactTotal    bool
}

func (r *Repo) SearchPublicTopics(ctx context.Context, opts TopicSearchOptions) ([]model.ForumTopic, int64, error) {
	return r.searchTopicsPage(ctx, authctx.CurrentUser{}, opts, true)
}

func (r *Repo) searchTopicsPage(ctx context.Context, user authctx.CurrentUser, opts TopicSearchOptions, publicOnly bool) ([]model.ForumTopic, int64, error) {
	search := strings.TrimSpace(opts.Query)
	if search == "" {
		return []model.ForumTopic{}, 0, nil
	}

	db := r.visibleCategories(r.db.WithContext(ctx).Model(&model.ForumTopic{}), user, "forum_topics.category_id")
	if publicOnly {
		db = db.Where("EXISTS (SELECT 1 FROM forum_categories fc WHERE fc.id = forum_topics.category_id AND fc.deleted_at IS NULL)")
	}
	if len(opts.CategoryIDs) > 0 {
		db = db.Where("forum_topics.category_id IN ?", opts.CategoryIDs)
	}
	if len(opts.Tags) > 0 {
		// tags 是 JSON 文本数组，按完整标签匹配；同字段的多个值为 OR。
		conditions := make([]string, 0, len(opts.Tags))
		args := make([]any, 0, len(opts.Tags))
		for _, tag := range opts.Tags {
			encoded, _ := json.Marshal(tag)
			conditions = append(conditions, "forum_topics.tags LIKE ? ESCAPE '\\'")
			args = append(args, "%"+escapeLike(string(encoded))+"%")
		}
		db = db.Where("("+strings.Join(conditions, " OR ")+")", args...)
	}
	run := func(terms []string) ([]model.ForumTopic, int64, error) {
		query := db.Session(&gorm.Session{})
		switch r.db.Dialector.Name() {
		case "postgres", "pgx":
			query = applyPostgresTopicSearchTerms(query, search, terms)
		default:
			query = applySQLiteTopicSearchTerms(query, terms)
		}
		var total int64
		if opts.ExactTotal {
			if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
				return nil, 0, err
			}
			if total == 0 {
				return []model.ForumTopic{}, 0, nil
			}
		}
		if opts.Sort == "recent" {
			query = query.Order(clause.OrderByColumn{Column: clause.Column{Name: "forum_topics.created_at"}, Desc: true, Reorder: true}).Order("forum_topics.id DESC")
		}
		var found []model.ForumTopic
		err := query.Preload("User.ForumTrust").Preload("Category").
			Offset(opts.Offset).
			Limit(opts.Limit).
			Find(&found).Error
		return found, total, err
	}

	topics, total, err := run(searchtext.Terms(search))
	if err != nil {
		return nil, 0, err
	}
	if len(topics) == 0 && total == 0 && opts.Offset == 0 {
		if fallback := searchtext.CJKFallbackTerms(search); len(fallback) >= 2 {
			topics, total, err = run(fallback)
			if err != nil {
				return nil, 0, err
			}
		}
	}
	attachTopicTrustLevels(topics)
	return topics, total, nil
}

func applySQLiteTopicSearch(db *gorm.DB, search string) *gorm.DB {
	return applySQLiteTopicSearchTerms(db, searchtext.Terms(search))
}

func applySQLiteTopicSearchTerms(db *gorm.DB, terms []string) *gorm.DB {
	const predicate = `(
		LOWER(forum_topics.title) LIKE ? ESCAPE '\' OR
		LOWER(forum_topics.content) LIKE ? ESCAPE '\' OR
		LOWER(forum_topics.tags) LIKE ? ESCAPE '\' OR
		EXISTS (
			SELECT 1 FROM forum_categories fc
			WHERE fc.id = forum_topics.category_id AND fc.deleted_at IS NULL
				AND LOWER(fc.name) LIKE ? ESCAPE '\'
		) OR
		EXISTS (
			SELECT 1 FROM "Users" topic_user
			WHERE topic_user.uuid = forum_topics.user_id AND topic_user.deleted_at IS NULL
				AND LOWER(COALESCE(topic_user.username, '') || ' ' || COALESCE(topic_user.display_name, '')) LIKE ? ESCAPE '\'
		) OR
		EXISTS (
			SELECT 1 FROM discussion_targets dt
			JOIN comment_entries ce ON ce.target_id = dt.id AND ce.deleted_at IS NULL AND ce.status IN ('active', 'auto_folded')
			LEFT JOIN "Users" comment_user ON comment_user.uuid = ce.author_id AND comment_user.deleted_at IS NULL
			WHERE dt.kind = 'forum_topic' AND dt.resource_id = forum_topics.id AND dt.deleted_at IS NULL
				AND (LOWER(ce.content) LIKE ? ESCAPE '\' OR LOWER(COALESCE(comment_user.username, '') || ' ' || COALESCE(comment_user.display_name, '')) LIKE ? ESCAPE '\')
		)
	)`
	for _, term := range terms {
		pattern := "%" + escapeLike(strings.ToLower(term)) + "%"
		db = db.Where(predicate, pattern, pattern, pattern, pattern, pattern, pattern, pattern)
	}
	return db.Order(forumLastCommentAtExpr + " DESC, forum_topics.created_at DESC, forum_topics.id DESC")
}

func applyPostgresTopicSearch(db *gorm.DB, search string) *gorm.DB {
	return applyPostgresTopicSearchTerms(db, search, searchtext.Terms(search))
}

func applyPostgresTopicSearchTerms(db *gorm.DB, search string, terms []string) *gorm.DB {
	pattern := "%" + escapeLike(search) + "%"
	const topicVector = `(
		setweight(to_tsvector('simple', COALESCE(forum_topics.title, '')), 'A') ||
		setweight(to_tsvector('simple', concat_ws(' ',
			COALESCE((SELECT fc.name FROM forum_categories fc WHERE fc.id = forum_topics.category_id AND fc.deleted_at IS NULL), ''),
			COALESCE((SELECT concat_ws(' ', topic_user.username, topic_user.display_name) FROM "Users" topic_user WHERE topic_user.uuid = forum_topics.user_id AND topic_user.deleted_at IS NULL), ''),
			COALESCE(forum_topics.tags, '')
		)), 'B') ||
		setweight(to_tsvector('simple', COALESCE(forum_topics.content, '')), 'C')
	)`
	const rank = `(
		ts_rank(` + topicVector + `, websearch_to_tsquery('simple', ?)) +
		CASE WHEN forum_topics.title ILIKE ? ESCAPE '\' THEN 1.0 ELSE 0 END +
		CASE WHEN COALESCE((SELECT fc.name FROM forum_categories fc WHERE fc.id = forum_topics.category_id AND fc.deleted_at IS NULL), '') ILIKE ? ESCAPE '\' THEN 0.5 ELSE 0 END +
		CASE WHEN COALESCE((SELECT concat_ws(' ', topic_user.username, topic_user.display_name) FROM "Users" topic_user WHERE topic_user.uuid = forum_topics.user_id AND topic_user.deleted_at IS NULL), '') ILIKE ? ESCAPE '\' THEN 0.5 ELSE 0 END +
		CASE WHEN forum_topics.tags ILIKE ? ESCAPE '\' THEN 0.5 ELSE 0 END +
		CASE WHEN forum_topics.content ILIKE ? ESCAPE '\' THEN 0.25 ELSE 0 END +
		COALESCE((
			SELECT MAX(
					ts_rank(
						setweight(to_tsvector('simple', concat_ws(' ', comment_user.username, comment_user.display_name)), 'B') ||
						setweight(to_tsvector('simple', COALESCE(ce.content, '')), 'C'),
						websearch_to_tsquery('simple', ?)
					) +
				CASE WHEN concat_ws(' ', comment_user.username, comment_user.display_name) ILIKE ? ESCAPE '\' THEN 0.5 ELSE 0 END +
				CASE WHEN ce.content ILIKE ? ESCAPE '\' THEN 0.25 ELSE 0 END
			)
			FROM discussion_targets dt
			JOIN comment_entries ce ON ce.target_id = dt.id AND ce.deleted_at IS NULL AND ce.status IN ('active', 'auto_folded')
			LEFT JOIN "Users" comment_user ON comment_user.uuid = ce.author_id AND comment_user.deleted_at IS NULL
			WHERE dt.kind = 'forum_topic' AND dt.resource_id = forum_topics.id AND dt.deleted_at IS NULL
		), 0)
	)`
	const predicate = `(
		to_tsvector('simple', COALESCE(forum_topics.title, '') || ' ' || COALESCE(forum_topics.content, '')) @@ websearch_to_tsquery('simple', ?) OR
		to_tsvector('simple', COALESCE(forum_topics.tags, '')) @@ websearch_to_tsquery('simple', ?) OR
		EXISTS (
			SELECT 1 FROM forum_categories fc
			WHERE fc.id = forum_topics.category_id AND fc.deleted_at IS NULL
				AND to_tsvector('simple', COALESCE(fc.name, '')) @@ websearch_to_tsquery('simple', ?)
		) OR
		EXISTS (
			SELECT 1 FROM "Users" topic_user
			WHERE topic_user.uuid = forum_topics.user_id AND topic_user.deleted_at IS NULL
				AND to_tsvector('simple', concat_ws(' ', topic_user.username, topic_user.display_name)) @@ websearch_to_tsquery('simple', ?)
		) OR
		EXISTS (
			SELECT 1 FROM discussion_targets dt
			JOIN comment_entries ce ON ce.target_id = dt.id AND ce.deleted_at IS NULL AND ce.status IN ('active', 'auto_folded')
			WHERE dt.kind = 'forum_topic' AND dt.resource_id = forum_topics.id AND dt.deleted_at IS NULL
				AND to_tsvector('simple', COALESCE(ce.content, '')) @@ websearch_to_tsquery('simple', ?)
		) OR
		EXISTS (
			SELECT 1 FROM discussion_targets dt
			JOIN comment_entries ce ON ce.target_id = dt.id AND ce.deleted_at IS NULL AND ce.status IN ('active', 'auto_folded')
			JOIN "Users" comment_user ON comment_user.uuid = ce.author_id AND comment_user.deleted_at IS NULL
			WHERE dt.kind = 'forum_topic' AND dt.resource_id = forum_topics.id AND dt.deleted_at IS NULL
				AND to_tsvector('simple', concat_ws(' ', comment_user.username, comment_user.display_name)) @@ websearch_to_tsquery('simple', ?)
		) OR
		forum_topics.title ILIKE ? ESCAPE '\' OR
		forum_topics.content ILIKE ? ESCAPE '\' OR
		forum_topics.tags ILIKE ? ESCAPE '\' OR
		EXISTS (
			SELECT 1 FROM forum_categories fc
			WHERE fc.id = forum_topics.category_id AND fc.deleted_at IS NULL
				AND fc.name ILIKE ? ESCAPE '\'
		) OR
		EXISTS (
			SELECT 1 FROM "Users" topic_user
			WHERE topic_user.uuid = forum_topics.user_id AND topic_user.deleted_at IS NULL
				AND concat_ws(' ', topic_user.username, topic_user.display_name) ILIKE ? ESCAPE '\'
		) OR
		EXISTS (
			SELECT 1 FROM discussion_targets dt
			JOIN comment_entries ce ON ce.target_id = dt.id AND ce.deleted_at IS NULL AND ce.status IN ('active', 'auto_folded')
			LEFT JOIN "Users" comment_user ON comment_user.uuid = ce.author_id AND comment_user.deleted_at IS NULL
			WHERE dt.kind = 'forum_topic' AND dt.resource_id = forum_topics.id AND dt.deleted_at IS NULL
				AND (ce.content ILIKE ? ESCAPE '\' OR concat_ws(' ', comment_user.username, comment_user.display_name) ILIKE ? ESCAPE '\')
		)
	)`

	db = db.Select("forum_topics.*, "+rank+" AS search_rank",
		search, pattern, pattern, pattern, pattern, pattern, search, pattern, pattern,
	)
	for _, term := range terms {
		termPattern := "%" + escapeLike(term) + "%"
		db = db.Where(predicate,
			term, term, term, term, term, term,
			termPattern, termPattern, termPattern, termPattern, termPattern, termPattern, termPattern,
		)
	}
	return db.Order("search_rank DESC, " + forumLastCommentAtExpr + " DESC, forum_topics.created_at DESC, forum_topics.id DESC")
}
