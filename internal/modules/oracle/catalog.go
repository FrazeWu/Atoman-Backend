package oracle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"atoman/internal/platform/apperr"
	"gorm.io/gorm"
)

type Service struct {
	db     *gorm.DB
	assets *archiveStore
}

func NewService(db *gorm.DB, root string) *Service {
	if root == "" {
		root = "/opt/oraclegraph/raw"
	}
	return &Service{db: db, assets: newArchiveStore(root)}
}

type Entry struct {
	ID              string   `json:"id"`
	Origin          string   `json:"origin"`
	Partition       string   `json:"partition"`
	Status          string   `json:"status"`
	Label           string   `json:"label"`
	Display         string   `json:"display"`
	ReferenceJSON   string   `json:"-"`
	References      []string `json:"references" gorm:"-"`
	ImageCount      int      `json:"image_count"`
	OccurrenceCount int      `json:"occurrence_count"`
	DocumentCount   int      `json:"document_count"`
	Note            string       `json:"note"`
	CourseOrder     int          `json:"course_order"`
	Gloss           *EntryGloss  `json:"gloss,omitempty" gorm:"-"`
	Glosses         []EntryGloss `json:"glosses,omitempty" gorm:"-"`
}

func (Entry) TableName() string { return "oracle_entries" }
func (e *Entry) decode() {
	e.References = []string{}
	_ = json.Unmarshal([]byte(e.ReferenceJSON), &e.References)
}

type Sample struct {
	EntryID      string `json:"entry_id"`
	Ordinal      int    `json:"ordinal"`
	Member       string `json:"member"`
	TokenID      string `json:"token_id"`
	DocumentID   string `json:"document_id"`
	Bbox         string `json:"bbox"`
	RubbingName  string `json:"rubbing_name"`
	SentenceID   string `json:"sentence_id"`
	SourcePrefix string `json:"source_prefix"`
}

func (Sample) TableName() string { return "oracle_samples" }

type Page[T any] struct {
	Items []T   `json:"items"`
	Total int64 `json:"total"`
	Page  int   `json:"page"`
	Limit int   `json:"limit"`
}
type Filter struct {
	Query, Origin, Status, Sort, Stage string
	Page, Limit                        int
}

var validID = regexp.MustCompile(`^[ohu]:[A-Za-z0-9_:.+/-]{1,138}$`)
var docPattern = regexp.MustCompile(`(?i)^(HD|H)\s*0*(\d{1,7})$`)

func invalid(msg string) error { return apperr.BadRequest("oracle.invalid_request", msg) }
func missing() error           { return apperr.NotFound("oracle.not_found", "字形或原始字例不存在") }
func safePage(p, l int) (int, int) {
	if p < 1 {
		p = 1
	}
	if p > 10000 {
		p = 10000
	}
	if l < 1 {
		l = 24
	}
	if l > 60 {
		l = 60
	}
	return p, l
}
func stageCount(stage string) int {
	switch stage {
	case "intro":
		return 13
	case "essential":
		return 120
	case "frequent":
		return 500
	}
	return 0
}
func allowed(s string, values ...string) bool {
	for _, v := range values {
		if s == v {
			return true
		}
	}
	return false
}
func literal(s string) string {
	return strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(s)
}
func (s *Service) List(ctx context.Context, f Filter) (Page[Entry], error) {
	p, l := safePage(f.Page, f.Limit)
	out := Page[Entry]{Items: []Entry{}, Page: p, Limit: l}
	q := strings.TrimSpace(f.Query)
	if utf8.RuneCountInString(q) > 88 {
		return out, invalid("检索词过长")
	}
	db := s.db.WithContext(ctx).Model(&Entry{})
	if f.Origin != "" && f.Origin != "all" {
		if !allowed(f.Origin, "obimd", "hust", "unlabeled") {
			return out, invalid("数据来源无效")
		}
		db = db.Where("origin = ?", f.Origin)
	}
	if f.Status != "" && f.Status != "all" {
		if f.Status == "has_reference" {
			db = db.Where("status IN ('editorial_reference','dataset_reference')")
		} else {
			if !allowed(f.Status, "editorial_reference", "dataset_reference", "no_reference", "dataset_undeciphered", "dataset_other", "unlabeled") {
				return out, invalid("标注状态无效")
			}
			db = db.Where("status = ?", f.Status)
		}
	}
	order := "occurrence_count DESC,id"
	switch f.Sort {
	case "", "popular":
	case "rare":
		order = "occurrence_count ASC,id"
	case "alpha":
		order = "display ASC,id"
	case "id":
		order = "id"
	default:
		return out, invalid("排序无效")
	}
	if f.Stage != "" && f.Stage != "all" {
		n := stageCount(f.Stage)
		if n == 0 {
			return out, invalid("学习阶段无效")
		}
		db = db.Where("course_order BETWEEN 1 AND ?", n)
		order = "course_order,id"
	}
	if q != "" {
		if m := docPattern.FindStringSubmatch(q); m != nil {
			n, _ := strconv.Atoi(m[2])
			db = db.Where("id IN (SELECT entry_id FROM oracle_samples WHERE rubbing_name=?)", strings.ToUpper(m[1])+strconv.Itoa(n))
		} else if utf8.RuneCountInString(q) == 1 && len(q) > 1 {
			db = db.Where("id IN (SELECT entry_id FROM oracle_reference_terms WHERE term=?)", q)
		} else {
			var count int64
			if err := s.db.WithContext(ctx).Model(&Entry{}).Where("id=? OR label=?", q, q).Count(&count).Error; err != nil {
				return out, err
			}
			if count > 0 {
				db = db.Where("id=? OR label=?", q, q)
			} else {
				db = db.Where("lower(search_blob) LIKE ? ESCAPE '\\'", "%"+literal(strings.ToLower(q))+"%")
			}
		}
	}
	if err := db.Count(&out.Total).Error; err != nil {
		return out, err
	}
	if err := db.Order(order).Limit(l).Offset((p - 1) * l).Find(&out.Items).Error; err != nil {
		return out, err
	}
	for i := range out.Items {
		out.Items[i].decode()
	}
	if err := s.attachGlosses(ctx, out.Items); err != nil {
		return out, err
	}
	return out, nil
}
func (s *Service) Entry(ctx context.Context, id string) (Entry, error) {
	var e Entry
	if !validID.MatchString(id) {
		return e, invalid("字形编号无效")
	}
	err := s.db.WithContext(ctx).First(&e, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return e, missing()
	}
	if err != nil {
		return e, err
	}
	e.decode()
	if err := s.attachEntryGlosses(ctx, &e); err != nil {
		return e, err
	}
	return e, nil
}
func (s *Service) Samples(ctx context.Context, id string, page, limit int) (Page[Sample], error) {
	p, l := safePage(page, limit)
	e, err := s.Entry(ctx, id)
	out := Page[Sample]{Items: []Sample{}, Page: p, Limit: l, Total: int64(e.ImageCount)}
	if err != nil {
		return out, err
	}
	err = s.db.WithContext(ctx).Where("entry_id = ?", id).Order("ordinal").Limit(l).Offset((p - 1) * l).Find(&out.Items).Error
	return out, err
}
func (s *Service) sample(ctx context.Context, id string, n int) (Sample, error) {
	var v Sample
	if !validID.MatchString(id) || n < 0 || n > 300000 {
		return v, invalid("字例编号无效")
	}
	err := s.db.WithContext(ctx).Where("entry_id=? AND ordinal=?", id, n).Take(&v).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return v, missing()
	}
	return v, err
}
func (s *Service) Stats(ctx context.Context) (map[string]any, error) {
	type Count struct {
		Origin  string
		Status  string
		Count   int64
		Samples int64
	}
	var groups []Count
	err := s.db.WithContext(ctx).Table("oracle_entries").Select("origin,status,count(*) AS count,coalesce(sum(image_count),0) AS samples").Group("origin,status").Scan(&groups).Error
	if err != nil {
		return nil, err
	}
	categories := map[string]int64{}
	var total, samples int64
	for _, g := range groups {
		total += g.Count
		samples += g.Samples
		categories[g.Origin+":"+g.Status] = g.Count
	}
	return map[string]any{"entries": total, "samples": samples, "categories": categories, "verified_novel_decipherments": 0}, nil
}

type Token struct {
	TokenID       string   `json:"token_id"`
	Label         string   `json:"label"`
	Sublabel      string   `json:"sublabel"`
	Bbox          string   `json:"bbox"`
	OrderNumber   int      `json:"order_number"`
	ReferenceJSON string   `json:"-"`
	References    []string `json:"reference_candidates" gorm:"-"`
	Selected      bool     `json:"selected" gorm:"-"`
	EntryID       string   `json:"entry_id,omitempty" gorm:"-"`
	SampleOrdinal int      `json:"sample_ordinal" gorm:"-"`
}

func (s *Service) Inscription(ctx context.Context, id string, n int) (map[string]any, error) {
	sample, err := s.sample(ctx, id, n)
	if err != nil {
		return nil, err
	}
	if sample.SentenceID == "" {
		return nil, missing()
	}
	var sent struct {
		SentenceID    string
		DocumentID    string
		GroupCategory string
		TokenCount    int
	}
	if err = s.db.WithContext(ctx).Table("oracle_sentences").Where("sentence_id=?", sample.SentenceID).Take(&sent).Error; err != nil {
		return nil, err
	}
	tokens := []Token{}
	if err = s.db.WithContext(ctx).Table("oracle_tokens").Where("sentence_id=?", sample.SentenceID).Order("order_number,token_index").Limit(100).Find(&tokens).Error; err != nil {
		return nil, err
	}
	tokenIDs := make([]string, 0, len(tokens))
	for _, t := range tokens {
		if t.TokenID != "" {
			tokenIDs = append(tokenIDs, t.TokenID)
		}
	}
	type tokenSampleLink struct {
		TokenID string
		EntryID string
		Ordinal int
	}
	linkByToken := make(map[string]tokenSampleLink, len(tokenIDs))
	if len(tokenIDs) > 0 {
		var links []tokenSampleLink
		_ = s.db.WithContext(ctx).Table("oracle_samples").Select("token_id, entry_id, ordinal").Where("token_id IN ?", tokenIDs).Order("ordinal ASC").Find(&links).Error
		for _, l := range links {
			if _, exists := linkByToken[l.TokenID]; !exists {
				linkByToken[l.TokenID] = l
			}
		}
	}
	for i := range tokens {
		tokens[i].References = []string{}
		_ = json.Unmarshal([]byte(tokens[i].ReferenceJSON), &tokens[i].References)
		tokens[i].Selected = tokens[i].TokenID == sample.TokenID
		if tokens[i].Selected {
			tokens[i].EntryID = sample.EntryID
			tokens[i].SampleOrdinal = sample.Ordinal
		} else if l, ok := linkByToken[tokens[i].TokenID]; ok {
			tokens[i].EntryID = l.EntryID
			tokens[i].SampleOrdinal = l.Ordinal
		}
	}
	docW, docH := s.documentDimensions(ctx, sent.DocumentID)
	return map[string]any{
		"sentence_id":     sent.SentenceID,
		"document_id":     sent.DocumentID,
		"document_width":  docW,
		"document_height": docH,
		"group_category":  sent.GroupCategory,
		"token_count":     sent.TokenCount,
		"tokens":          tokens,
		"status":          "unverified_reference_annotations",
	}, err
}
func (s *Service) Research(ctx context.Context) ([]json.RawMessage, error) {
	var rows []struct{ Payload string }
	err := s.db.WithContext(ctx).Table("oracle_research_candidates").Select("payload::text AS payload").Order("rank").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := []json.RawMessage{}
	for _, r := range rows {
		if !json.Valid([]byte(r.Payload)) {
			return nil, fmt.Errorf("invalid research snapshot")
		}
		out = append(out, json.RawMessage(r.Payload))
	}
	return out, nil
}
