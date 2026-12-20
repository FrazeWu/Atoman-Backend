package adapters

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	contentmodule "atoman/internal/modules/content"
	"atoman/internal/modules/search"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/searchtext"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PublicProvider exposes only anonymous, publicly visible content. Each query
// owns its visibility predicate so an authenticated viewer cannot widen it.
type PublicProvider struct {
	db     *gorm.DB
	module string
	label  string
	types  []search.TypeCapability
}

func NewPublicProvider(db *gorm.DB, module, label string, kinds ...search.TypeCapability) *PublicProvider {
	return &PublicProvider{db: db, module: module, label: label, types: kinds}
}

func PublicType(key, label string, fields ...string) search.TypeCapability {
	return search.TypeCapability{Key: key, Label: label, DefaultSort: "relevance",
		Sorts:   []search.SortDefinition{{Key: "relevance", Label: "相关度"}, {Key: "recent", Label: "最新"}},
		Filters: []search.FilterDefinition{}, SearchFields: fields, MetadataFields: []string{}}
}

func (p *PublicProvider) Module() string { return p.module }

func (p *PublicProvider) Capabilities(_ context.Context, _ search.Viewer, scope search.Scope) search.ModuleCapabilities {
	caps := search.ModuleCapabilities{Module: p.module, Label: p.label, Scope: scope}
	// 用户资料沿用博客公开主页的站点开关，不虚构 users 配置。
	if p.module == "users" {
		caps.AccessModule = "blog"
	}
	if scope == search.ScopePublic {
		caps.Types = p.types
	}
	return caps
}

type publicRow struct {
	ID, Title, Subtitle, Snippet, CoverURL, Href, MatchField string
	CreatedAt                                                *time.Time
}

// SearchPublicRows is shared only for pagination and mapping; SQL and the
// visibility predicates remain defined per content type below.
func (p *PublicProvider) Search(ctx context.Context, _ search.Viewer, req search.ProviderSearchRequest) (search.ProviderSearchResult, error) {
	if req.Scope != search.ScopePublic {
		return search.ProviderSearchResult{}, apperr.BadRequest("search.invalid_scope", "Private search is not available yet")
	}
	query := strings.TrimSpace(req.Query)
	var rows []publicRow
	var base *gorm.DB
	switch p.module + ":" + req.Type {
	case "feed:source":
		base = p.db.WithContext(ctx).Table("feed_sources AS f").Select(`f.id::text AS id, COALESCE(NULLIF(f.title,''), f.site_url) AS title, '' AS subtitle, '' AS snippet, COALESCE(f.cover_url,'') AS cover_url, '/feed?source_id=' || f.id::text AS href, f.updated_at AS created_at, 'title' AS match_field`).
			Where("f.deleted_at IS NULL AND f.hidden = false AND f.source_type = 'external_rss'")
	case "feed:article":
		base = p.db.WithContext(ctx).Table("feed_items AS i").Select(`i.id::text AS id, COALESCE(i.title,'') AS title, COALESCE(f.title,'') AS subtitle, COALESCE(i.summary,'') AS snippet, COALESCE(i.image_url,'') AS cover_url, '/feed/item/' || i.id::text AS href, i.published_at AS created_at, 'title' AS match_field`).
			Joins("JOIN feed_sources f ON f.id = i.feed_source_id").Where("i.deleted_at IS NULL AND f.deleted_at IS NULL AND f.hidden = false AND f.source_type = 'external_rss'")
	case "video:video":
		base = p.db.WithContext(ctx).Table("(?) AS v", contentmodule.VideoQuery(p.db.WithContext(ctx))).Select(`v.video_id::text AS id, v.title, COALESCE(u.display_name,u.username) AS subtitle, COALESCE(v.summary,'') AS snippet, COALESCE(v.thumbnail_url,'') AS cover_url, '/videos/watch/' || v.video_id::text AS href, COALESCE(v.published_at,v.entry_created_at) AS created_at, 'title' AS match_field`).
			Joins(`JOIN "Users" u ON u.uuid = v.author_id AND u.deleted_at IS NULL AND u.is_active = true`).Where("v.status = 'published' AND v.visibility = 'public'")
	case "podcast:show":
		base = p.db.WithContext(ctx).Table("channels AS c").Select(`c.id::text AS id, c.name AS title, '' AS subtitle, COALESCE(c.description,'') AS snippet, COALESCE(c.cover_url,'') AS cover_url, '/podcasts/show/' || c.slug AS href, c.created_at, 'title' AS match_field`).
			Where("c.deleted_at IS NULL").Where("EXISTS (?)", contentmodule.PodcastQuery(p.db.WithContext(ctx)).Select("1").Where("posts.channel_id = c.id AND posts.status = 'published' AND posts.visibility = 'public'"))
	case "podcast:episode":
		base = p.db.WithContext(ctx).Table("(?) AS e", contentmodule.PodcastQuery(p.db.WithContext(ctx))).Select(`e.episode_id::text AS id, e.title, COALESCE(c.name,'') AS subtitle, COALESCE(e.shownotes,'') AS snippet, COALESCE(NULLIF(e.episode_cover_url,''),c.cover_url,'') AS cover_url, '/podcasts/episode/' || e.episode_id::text AS href, COALESCE(e.published_at,e.entry_created_at) AS created_at, 'title' AS match_field`).
			Joins("JOIN channels c ON c.id = e.channel_id AND c.deleted_at IS NULL").Where("e.status = 'published' AND e.visibility = 'public'")
	case "debate:debate":
		base = p.db.WithContext(ctx).Table("debates AS d").Select(`d.id::text AS id, d.title, COALESCE(u.display_name,u.username) AS subtitle, COALESCE(d.description,'') AS snippet, '' AS cover_url, '/debate/' || d.id::text AS href, d.created_at, 'title' AS match_field`).
			Joins(`JOIN "Users" u ON u.uuid = d.user_id AND u.deleted_at IS NULL AND u.is_active = true`).Where("d.deleted_at IS NULL AND d.status = 'active'")
	case "timeline:person":
		base = p.db.WithContext(ctx).Table("timeline_persons AS t").Select(`t.id::text AS id, t.name AS title, '' AS subtitle, COALESCE(t.bio,'') AS snippet, '' AS cover_url, '/timeline/person/' || t.id::text AS href, t.created_at, 'name' AS match_field`).Where("t.deleted_at IS NULL AND t.is_public = true")
	case "timeline:event":
		base = p.db.WithContext(ctx).Table("timeline_events AS t").Select(`t.id::text AS id, t.title, COALESCE(t.location,'') AS subtitle, COALESCE(t.description,'') AS snippet, '' AS cover_url, '/timeline?event=' || t.id::text AS href, t.event_date AS created_at, 'title' AS match_field`).Where("t.deleted_at IS NULL AND t.is_public = true")
	case "movies:work":
		base = p.db.WithContext(ctx).Table("movie_works AS m").Select(`m.id::text AS id, m.title, COALESCE(m.original_title,'') AS subtitle, COALESCE(m.description,'') AS snippet, COALESCE(m.poster_url,'') AS cover_url, '/movies/work/' || m.id::text AS href, m.created_at, 'title' AS match_field`).Where("m.deleted_at IS NULL AND m.lifecycle_status = 'active'")
	case "movies:person":
		base = p.db.WithContext(ctx).Table("movie_people AS m").Select(`m.id::text AS id, m.name AS title, COALESCE(m.original_name,'') AS subtitle, COALESCE(m.biography,'') AS snippet, COALESCE(m.portrait_url,'') AS cover_url, '/movies/person/' || m.id::text AS href, m.created_at, 'name' AS match_field`).Where("m.deleted_at IS NULL AND m.lifecycle_status = 'active'")
	case "movies:list":
		base = p.db.WithContext(ctx).Table("movie_lists AS m").Select(`m.id::text AS id, m.title, '' AS subtitle, COALESCE(m.description,'') AS snippet, '' AS cover_url, '/movies/list/' || m.id::text AS href, m.created_at, 'title' AS match_field`).Joins(`JOIN "Users" u ON u.uuid = m.user_id AND u.deleted_at IS NULL AND u.is_active = true`).Where("m.deleted_at IS NULL AND m.public = true")
	case "movies:review":
		base = p.db.WithContext(ctx).Table("content_entries AS m").Select(`m.id::text AS id, m.title, '' AS subtitle, COALESCE(m.summary,'') AS snippet, COALESCE(m.cover_url,'') AS cover_url, '/posts/post/' || m.id::text AS href, m.created_at, 'title' AS match_field`).Where("m.deleted_at IS NULL AND m.status = 'published' AND m.visibility = 'public' AND m.kind = 'blog'").Where("EXISTS (SELECT 1 FROM movie_content_reviews r JOIN movie_works w ON w.id = r.work_id AND w.deleted_at IS NULL AND w.lifecycle_status = 'active' WHERE r.deleted_at IS NULL AND r.content_id = m.id AND r.spoiler = false)")
	case "users:user":
		base = p.db.WithContext(ctx).Table(`"Users" AS u`).Select(`u.uuid::text AS id, COALESCE(NULLIF(u.display_name,''),u.username) AS title, '@' || u.username AS subtitle, COALESCE(u.bio,'') AS snippet, COALESCE(u.avatar_url,'') AS cover_url, '/users/' || u.username AS href, u.created_at, 'display_name' AS match_field`).
			Joins("LEFT JOIN user_settings s ON s.user_id = u.uuid").Where("u.deleted_at IS NULL AND u.is_active = true AND COALESCE(s.private_profile, false) = false")
	default:
		return search.ProviderSearchResult{}, apperr.BadRequest("search.invalid_type", fmt.Sprintf("Unknown %s search type", p.module))
	}
	key := p.module + ":" + req.Type
	if key == "feed:article" && query != "" && utf8.RuneCountInString(query) == 1 {
		// 单字在 50 万+ 条 feed_items 上无法命中双字或三元组索引，跳过扫描避免跨模块超时。
		var zero int64
		out := search.ProviderSearchResult{Items: []search.SearchHit{}}
		if req.ExactTotal {
			out.Total = &zero
		}
		return out, nil
	}
	buildQuery := func(terms []string) *gorm.DB {
		q := base.Session(&gorm.Session{})
		if len(terms) > 0 {
			fields := publicSearchFields(key)
			for _, term := range terms {
				pattern := "%" + escapePublicSearchQuery(term) + "%"
				n := strings.Count(fields, "?")
				args := make([]any, n)
				for i := range args {
					args[i] = pattern
				}
				if key == "feed:article" && utf8.RuneCountInString(term) == 2 {
					// 仅对两字词使用双字 GIN 索引；三字及以上走 pg_trgm 三列索引，
					// 避免“人工智能”等高频长词因双字假阳性与逐行函数重算超时。
					q = q.Where(`public.atoman_feed_search_bigrams_v1(i.title, i.summary, i.author)
						@> public.atoman_feed_search_bigrams_v1(?, '', '')`, term)
					q = q.Where("(CHAR_LENGTH(LOWER(?)) = 2 OR "+fields+")", append([]any{term}, args...)...)
				} else {
					q = q.Where(fields, args...)
				}
			}
		}
		return q
	}

	execute := func(terms []string) (*gorm.DB, int64, []publicRow, error) {
		filtered := buildQuery(terms)
		var count int64
		if req.ExactTotal {
			if err := filtered.Session(&gorm.Session{}).Count(&count).Error; err != nil {
				return nil, 0, nil, err
			}
		}
		ordered := filtered
		order := "created_at DESC, id DESC"
		if req.Sort == "relevance" && query != "" {
			ordered = p.db.WithContext(ctx).Table("(?) AS hits", filtered)
			primary := "title"
			if p.module == "users" {
				primary = "substring(subtitle from 2)"
			}
			allTermsTitleSQL := "FALSE"
			rankVars := []any{query, escapePublicSearchQuery(query) + "%", query, escapePublicSearchQuery(query) + "%", "%" + escapePublicSearchQuery(query) + "%"}
			if len(terms) > 1 {
				clauses := make([]string, len(terms))
				for i, term := range terms {
					clauses[i] = "title ILIKE ?"
					rankVars = append(rankVars, "%"+escapePublicSearchQuery(term)+"%")
				}
				allTermsTitleSQL = "(" + strings.Join(clauses, " AND ") + ")"
			}
			ordered = ordered.Clauses(clause.OrderBy{Expression: clause.Expr{SQL: fmt.Sprintf(`CASE
 WHEN LOWER(%s) = LOWER(?) THEN 0
 WHEN %s ILIKE ? THEN 1
 WHEN LOWER(title) = LOWER(?) THEN 2
 WHEN title ILIKE ? THEN 3
 WHEN title ILIKE ? THEN 4
 WHEN %s THEN 5 ELSE 6 END, created_at DESC NULLS LAST, id ASC`, primary, primary, allTermsTitleSQL),
				Vars: rankVars}})
		} else {
			ordered = ordered.Order(order)
		}
		var found []publicRow
		if err := ordered.Limit(req.Limit).Offset(req.Offset).Scan(&found).Error; err != nil {
			return nil, 0, nil, err
		}
		return filtered, count, found, nil
	}

	terms := searchtext.Terms(query)
	var total int64
	var err error
	_, total, rows, err = execute(terms)
	if err != nil {
		return search.ProviderSearchResult{}, err
	}
	if len(rows) == 0 && total == 0 && req.Offset == 0 {
		if fallback := searchtext.CJKFallbackTerms(query); len(fallback) >= 2 {
			_, total, rows, err = execute(fallback)
			if err != nil {
				return search.ProviderSearchResult{}, err
			}
		}
	}
	out := search.ProviderSearchResult{Items: make([]search.SearchHit, 0, len(rows))}
	if req.ExactTotal {
		out.Total = &total
	}
	for _, row := range rows {
		out.Items = append(out.Items, search.SearchHit{Module: p.module, Type: req.Type, ID: row.ID, Title: row.Title, Subtitle: row.Subtitle, Snippet: searchSnippet(row.Snippet, query), CoverURL: row.CoverURL, Href: row.Href, MatchedFields: []string{row.MatchField}})
	}
	return out, nil
}

func publicSearchFields(key string) string {
	return map[string]string{
		"feed:source": "(f.title ILIKE ? OR f.rss_url ILIKE ? OR f.site_url ILIKE ?)",
		// 与 RSS 的 LOWER(...) 三元组索引保持一致，三个 OR 分支都必须可用索引。
		"feed:article":    "(LOWER(i.title) LIKE LOWER(?) OR LOWER(i.summary) LIKE LOWER(?) OR LOWER(i.author) LIKE LOWER(?))",
		"video:video":     "(v.title ILIKE ? OR v.summary ILIKE ?)",
		"podcast:show":    "(c.name ILIKE ? OR c.description ILIKE ?)",
		"podcast:episode": "(e.title ILIKE ? OR e.shownotes ILIKE ?)",
		"debate:debate":   "(d.title ILIKE ? OR d.description ILIKE ? OR d.content ILIKE ?)",
		"timeline:person": "(t.name ILIKE ? OR t.bio ILIKE ?)",
		"timeline:event":  "(t.title ILIKE ? OR t.description ILIKE ? OR t.content ILIKE ? OR t.location ILIKE ?)",
		"movies:work":     "(m.title ILIKE ? OR m.original_title ILIKE ? OR m.description ILIKE ? OR EXISTS (SELECT 1 FROM movie_aliases a WHERE a.work_id = m.id AND a.deleted_at IS NULL AND a.title ILIKE ?) OR m.id IN (SELECT work_id FROM movie_zhwiki_titles WHERE display_title ILIKE ? OR article_title ILIKE ?) OR m.id IN (SELECT work_id FROM movie_bangumi_matches WHERE match_status = 'work_match' AND chinese_title <> '' AND chinese_title ILIKE ?))",
		"movies:person":   "(m.name ILIKE ? OR m.original_name ILIKE ?)",
		"movies:list":     "(m.title ILIKE ? OR m.description ILIKE ?)",
		"movies:review":   "(m.title ILIKE ? OR m.summary ILIKE ?)",
		"users:user":      "(u.username ILIKE ? OR u.display_name ILIKE ? OR u.bio ILIKE ?)",
	}[key]
}

func escapePublicSearchQuery(query string) string {
	return strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(query)
}
