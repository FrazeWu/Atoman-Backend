package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"atoman/internal/modules/search"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/searchtext"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var oracleDocPattern = regexp.MustCompile(`(?i)^(HD|H)\s*0*(\d{1,7})$`)

var oracleStatusLabels = map[string]string{
	"editorial_reference":  "OBIMD 参考释文",
	"dataset_reference":    "HUST 参考释文",
	"no_reference":         "缺少参考释文",
	"dataset_undeciphered": "HUST 未释分区",
	"dataset_other":        "HUST 其他分类",
	"unlabeled":            "无主标签字例",
}

var oracleOriginLabels = map[string]string{
	"obimd":     "OBIMD",
	"hust":      "HUST-OBC",
	"unlabeled": "其他未标",
}

type OracleProvider struct {
	db *gorm.DB
}

func NewOracleProvider(db *gorm.DB) *OracleProvider { return &OracleProvider{db: db} }
func (p *OracleProvider) Module() string          { return "oracle" }

func (p *OracleProvider) Capabilities(_ context.Context, _ search.Viewer, scope search.Scope) search.ModuleCapabilities {
	caps := search.ModuleCapabilities{Module: p.Module(), Label: "甲骨文", Scope: scope}
	if scope != search.ScopePublic {
		return caps
	}
	caps.Types = []search.TypeCapability{{
		Key:             "entry",
		Label:           "字形",
		DefaultSort:     "relevance",
		DiscoverySort:   "popular",
		AllowEmptyQuery: true,
		Sorts: []search.SortDefinition{
			{Key: "relevance", Label: "相关度"},
			{Key: "popular", Label: "出现频度"},
			{Key: "rare", Label: "低频优先"},
			{Key: "alpha", Label: "释文字序"},
		},
		Filters: []search.FilterDefinition{
			{
				Key:   "origin",
				Label: "来源",
				Kind:  "enum",
				Options: []search.FilterOption{
					{Value: "obimd", Label: "OBIMD"},
					{Value: "hust", Label: "HUST-OBC"},
					{Value: "unlabeled", Label: "其他未标"},
				},
			},
			{
				Key:   "status",
				Label: "状态",
				Kind:  "enum",
				Options: []search.FilterOption{
					{Value: "editorial_reference", Label: oracleStatusLabels["editorial_reference"]},
					{Value: "dataset_reference", Label: oracleStatusLabels["dataset_reference"]},
					{Value: "no_reference", Label: oracleStatusLabels["no_reference"]},
					{Value: "dataset_undeciphered", Label: oracleStatusLabels["dataset_undeciphered"]},
					{Value: "dataset_other", Label: oracleStatusLabels["dataset_other"]},
					{Value: "unlabeled", Label: oracleStatusLabels["unlabeled"]},
				},
			},
			{
				Key:   "stage",
				Label: "阶段",
				Kind:  "enum",
				Options: []search.FilterOption{
					{Value: "intro", Label: "入门字 · 13"},
					{Value: "essential", Label: "核心字 · 120"},
					{Value: "frequent", Label: "常用字 · 500"},
				},
			},
		},
		SearchFields:   []string{"display", "label", "reference", "rubbing", "note"},
		MetadataFields: []string{"origin", "status", "occurrence_count", "document_count", "image_count", "course_order"},
	}}
	return caps
}

type oracleSearchRow struct {
	ID              string
	Origin          string
	Status          string
	Label           string
	Display         string
	ReferenceJSON   string
	ImageCount      int
	OccurrenceCount int
	DocumentCount   int
	Note            string
	CourseOrder     int
}

func (p *OracleProvider) Search(ctx context.Context, _ search.Viewer, req search.ProviderSearchRequest) (search.ProviderSearchResult, error) {
	out := search.ProviderSearchResult{Items: []search.SearchHit{}}
	if req.Scope != search.ScopePublic {
		return out, apperr.BadRequest("search.invalid_scope", "Oracle private search is not available")
	}
	if req.Type != "entry" {
		return out, apperr.BadRequest("search.invalid_type", "Unknown oracle search type")
	}

	base := p.db.WithContext(ctx).Table("oracle_entries").
		Select("id, origin, status, label, display, reference_json, image_count, occurrence_count, document_count, note, course_order")

	if vals := req.Filters["origin"]; len(vals) > 0 && vals[0] != "" {
		if _, ok := oracleOriginLabels[vals[0]]; !ok {
			return out, apperr.BadRequest("search.invalid_filter", "Invalid oracle origin")
		}
		base = base.Where("origin = ?", vals[0])
	}
	if vals := req.Filters["status"]; len(vals) > 0 && vals[0] != "" {
		if _, ok := oracleStatusLabels[vals[0]]; !ok {
			return out, apperr.BadRequest("search.invalid_filter", "Invalid oracle status")
		}
		base = base.Where("status = ?", vals[0])
	}
	if vals := req.Filters["stage"]; len(vals) > 0 && vals[0] != "" {
		limit := oracleStageLimit(vals[0])
		if limit == 0 {
			return out, apperr.BadRequest("search.invalid_filter", "Invalid oracle stage")
		}
		base = base.Where("course_order BETWEEN 1 AND ?", limit)
	}

	query := strings.TrimSpace(req.Query)
	matchField := "search_blob"

	runQuery := func(applyFilter func(*gorm.DB) *gorm.DB) (int64, []oracleSearchRow, error) {
		filtered := applyFilter(base.Session(&gorm.Session{}))
		var count int64
		if req.ExactTotal {
			if err := filtered.Session(&gorm.Session{}).Count(&count).Error; err != nil {
				return 0, nil, err
			}
			if count == 0 {
				return 0, []oracleSearchRow{}, nil
			}
		}
		ordered := filtered
		switch req.Sort {
		case "rare":
			ordered = ordered.Order("occurrence_count ASC, id ASC")
		case "alpha":
			ordered = ordered.Order("display ASC, id ASC")
		case "popular":
			ordered = ordered.Order("occurrence_count DESC, id ASC")
		default:
			if query != "" {
				ordered = ordered.Clauses(clause.OrderBy{Expression: clause.Expr{
					SQL: `CASE
 WHEN id = ? OR LOWER(label) = LOWER(?) OR LOWER(display) = LOWER(?) THEN 0
 WHEN LOWER(display) LIKE LOWER(?) ESCAPE '\' THEN 1
 ELSE 2 END, occurrence_count DESC, id ASC`,
					Vars: []any{query, query, query, searchtext.EscapeLike(query) + "%"},
				}})
			} else {
				ordered = ordered.Order("occurrence_count DESC, id ASC")
			}
		}
		var rows []oracleSearchRow
		if err := ordered.Limit(req.Limit).Offset(req.Offset).Scan(&rows).Error; err != nil {
			return 0, nil, err
		}
		return count, rows, nil
	}

	var (
		total int64
		rows  []oracleSearchRow
		err   error
	)

	switch {
	case query == "":
		total, rows, err = runQuery(func(q *gorm.DB) *gorm.DB { return q })
	case oracleDocPattern.MatchString(query):
		matchField = "rubbing"
		m := oracleDocPattern.FindStringSubmatch(query)
		n, _ := strconv.Atoi(m[2])
		plate := strings.ToUpper(m[1]) + strconv.Itoa(n)
		total, rows, err = runQuery(func(q *gorm.DB) *gorm.DB {
			return q.Where("id IN (SELECT entry_id FROM oracle_samples WHERE rubbing_name = ?)", plate)
		})
	case utf8.RuneCountInString(query) == 1 && len(query) > 1:
		matchField = "reference"
		total, rows, err = runQuery(func(q *gorm.DB) *gorm.DB {
			return q.Where("id IN (SELECT entry_id FROM oracle_reference_terms WHERE term = ?)", query)
		})
	default:
		var exactCount int64
		if err = base.Session(&gorm.Session{}).Where("id = ? OR label = ? OR display = ?", query, query, query).Count(&exactCount).Error; err != nil {
			return out, err
		}
		if exactCount > 0 {
			matchField = "display"
			total, rows, err = runQuery(func(q *gorm.DB) *gorm.DB {
				return q.Where("id = ? OR label = ? OR display = ?", query, query, query)
			})
		} else {
			applyTerms := func(terms []string) func(*gorm.DB) *gorm.DB {
				return func(q *gorm.DB) *gorm.DB {
					for _, term := range terms {
						q = q.Where("LOWER(search_blob) LIKE ? ESCAPE '\\'", "%"+searchtext.EscapeLike(strings.ToLower(term))+"%")
					}
					return q
				}
			}
			total, rows, err = runQuery(applyTerms(searchtext.Terms(query)))
			if err == nil && len(rows) == 0 && total == 0 && req.Offset == 0 {
				if fallback := searchtext.CJKFallbackTerms(query); len(fallback) >= 2 {
					total, rows, err = runQuery(applyTerms(fallback))
				}
			}
		}
	}
	if err != nil {
		return out, err
	}
	if req.ExactTotal {
		out.Total = &total
	}
	for _, row := range rows {
		title := strings.TrimSpace(row.Display)
		if title == "" {
			title = strings.TrimSpace(row.Label)
		}
		if title == "" {
			title = row.ID
		}
		statusLabel := oracleStatusLabels[row.Status]
		if statusLabel == "" {
			statusLabel = oracleOriginLabels[row.Origin]
		}
		subtitleParts := make([]string, 0, 2)
		if statusLabel != "" {
			subtitleParts = append(subtitleParts, statusLabel)
		}
		if row.OccurrenceCount > 0 {
			subtitleParts = append(subtitleParts, fmt.Sprintf("出现 %d 次", row.OccurrenceCount))
		}
		snippet := searchSnippet(row.Note, query)
		if snippet == "" {
			var refs []string
			if json.Unmarshal([]byte(row.ReferenceJSON), &refs) == nil && len(refs) > 0 {
				snippet = searchSnippet("参考释文："+strings.Join(refs, "、"), query)
			}
		}
		encodedID := url.QueryEscape(row.ID)
		out.Items = append(out.Items, search.SearchHit{
			Module:        p.Module(),
			Type:          req.Type,
			ID:            row.ID,
			Title:         title,
			Subtitle:      strings.Join(subtitleParts, " · "),
			Snippet:       snippet,
			CoverURL:      "/api/v1/oracle/image?id=" + encodedID + "&n=0&kind=preview&size=thumb",
			Href:          "/oracle/entry?id=" + encodedID + "&n=0",
			MatchedFields: []string{matchField},
			Metadata: map[string]any{
				"origin":           row.Origin,
				"status":           row.Status,
				"occurrence_count": row.OccurrenceCount,
				"document_count":   row.DocumentCount,
				"image_count":      row.ImageCount,
				"course_order":     row.CourseOrder,
			},
		})
	}
	return out, nil
}

func oracleStageLimit(stage string) int {
	switch stage {
	case "intro":
		return 13
	case "essential":
		return 120
	case "frequent":
		return 500
	default:
		return 0
	}
}
