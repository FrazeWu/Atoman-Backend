package adapters

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"atoman/internal/modules/search"
	"atoman/internal/modules/search/feedindex"
	"atoman/internal/platform/meilisearch"

	"gorm.io/gorm"
)

// FeedSearchProvider delegates feed:source and fallback queries to PostgreSQL,
// and optionally serves public feed:article queries from Meilisearch when
// configured. Errors automatically fall back to PostgreSQL.
type FeedSearchProvider struct {
	fallback *PublicProvider
	db       *gorm.DB
	client   *meilisearch.Client
	index    string
	active   bool
}

func NewFeedSearchProvider(db *gorm.DB, fallback *PublicProvider, client *meilisearch.Client, index string, active bool) *FeedSearchProvider {
	return &FeedSearchProvider{
		fallback: fallback,
		db:       db,
		client:   client,
		index:    index,
		active:   active,
	}
}

func (p *FeedSearchProvider) Module() string {
	return p.fallback.Module()
}

func (p *FeedSearchProvider) Capabilities(ctx context.Context, viewer search.Viewer, scope search.Scope) search.ModuleCapabilities {
	return p.fallback.Capabilities(ctx, viewer, scope)
}

func (p *FeedSearchProvider) Search(ctx context.Context, viewer search.Viewer, req search.ProviderSearchRequest) (search.ProviderSearchResult, error) {
	if req.Scope != search.ScopePublic || req.Type != "article" || !p.active || p.client == nil || p.index == "" {
		return p.fallback.Search(ctx, viewer, req)
	}
	query := strings.TrimSpace(req.Query)
	if query != "" && utf8.RuneCountInString(query) == 1 {
		var zero int64
		out := search.ProviderSearchResult{Items: []search.SearchHit{}}
		if req.ExactTotal {
			out.Total = &zero
		}
		return out, nil
	}
	result, err := p.searchMeilisearch(ctx, query, req)
	if err != nil {
		log.Printf("WARN: meilisearch feed:article query failed, falling back to postgres: %v", err)
		return p.fallback.Search(ctx, viewer, req)
	}
	return result, nil
}

func (p *FeedSearchProvider) searchMeilisearch(ctx context.Context, query string, req search.ProviderSearchRequest) (search.ProviderSearchResult, error) {
	meiliReq := meilisearch.SearchRequest{
		Q:      query,
		Filter: `source_type = "external_rss" AND source_hidden = false AND deleted = false`,
		Limit:  req.Limit,
		Offset: req.Offset,
	}
	if req.Sort == "recent" {
		meiliReq.Sort = []string{"published_at_unix:desc"}
	}
	searchCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resp, err := p.client.Search(searchCtx, p.index, meiliReq)
	if err != nil {
		return search.ProviderSearchResult{}, err
	}
	docs := make([]feedindex.Document, 0, len(resp.Hits))
	sourceIDs := make([]string, 0, len(resp.Hits))
	seenSources := make(map[string]struct{}, len(resp.Hits))
	for _, raw := range resp.Hits {
		var doc feedindex.Document
		if err := json.Unmarshal(raw, &doc); err != nil {
			return search.ProviderSearchResult{}, err
		}
		docs = append(docs, doc)
		if doc.SourceID != "" {
			if _, ok := seenSources[doc.SourceID]; !ok {
				seenSources[doc.SourceID] = struct{}{}
				sourceIDs = append(sourceIDs, doc.SourceID)
			}
		}
	}

	// Cross-check the returned page's source IDs against PostgreSQL so hiding
	// or deleting a feed source takes effect immediately even during sync lag.
	visibleSources := make(map[string]bool, len(sourceIDs))
	if len(sourceIDs) > 0 && p.db != nil {
		var activeIDs []string
		if err := p.db.WithContext(ctx).Table("feed_sources").
			Where("id IN ? AND deleted_at IS NULL AND hidden = false AND source_type = 'external_rss'", sourceIDs).
			Pluck("id", &activeIDs).Error; err != nil {
			return search.ProviderSearchResult{}, err
		}
		for _, id := range activeIDs {
			visibleSources[id] = true
		}
	}

	items := make([]search.SearchHit, 0, len(docs))
	for _, doc := range docs {
		if doc.ID == "" || doc.Title == "" {
			continue
		}
		if len(sourceIDs) > 0 && p.db != nil && !visibleSources[doc.SourceID] {
			continue
		}
		href := doc.Href
		if href == "" {
			href = "/feed/item/" + doc.ID
		}
		items = append(items, search.SearchHit{
			Module:        "feed",
			Type:          "article",
			ID:            doc.ID,
			Title:         doc.Title,
			Subtitle:      doc.SourceTitle,
			Snippet:       searchSnippet(doc.Summary, query),
			CoverURL:      doc.ImageURL,
			Href:          href,
			MatchedFields: []string{"title"},
		})
	}
	out := search.ProviderSearchResult{Items: items}
	if req.ExactTotal {
		total := resp.EstimatedTotalHits
		if resp.TotalHits != nil {
			total = *resp.TotalHits
		}
		out.Total = &total
	}
	return out, nil
}
