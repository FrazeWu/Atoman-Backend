package oracle

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gorm.io/gorm"
)

type PlateSummary struct {
	DocumentID    string   `json:"document_id"`
	RubbingName   string   `json:"rubbing_name"`
	HasFacsimile  bool     `json:"has_facsimile"`
	SentenceCount int      `json:"sentence_count"`
	TokenCount    int      `json:"token_count"`
	GroupCategory string   `json:"group_category"`
	PreviewGloss  string   `json:"preview_gloss"`
	EntryID       string   `json:"entry_id"`
	SampleOrdinal int      `json:"sample_ordinal"`
	Tokens        []Token  `json:"tokens,omitempty"`
}

type PlateSentence struct {
	SentenceID    string  `json:"sentence_id"`
	DocumentID    string  `json:"document_id"`
	RubbingName   string  `json:"rubbing_name"`
	GroupCategory string  `json:"group_category"`
	TokenCount    int     `json:"token_count"`
	SampleOrdinal int     `json:"sample_ordinal"`
	Tokens        []Token `json:"tokens"`
}

type PlateDetail struct {
	DocumentID     string          `json:"document_id"`
	RubbingName    string          `json:"rubbing_name"`
	HasFacsimile   bool            `json:"has_facsimile"`
	DocumentWidth  int             `json:"document_width"`
	DocumentHeight int             `json:"document_height"`
	EntryID        string          `json:"entry_id"`
	SampleOrdinal  int             `json:"sample_ordinal"`
	Sentences      []PlateSentence `json:"sentences"`
}

var plateKeyRe = regexp.MustCompile(`^([A-Z]+)\s*0*(\d+)`)

func parsePlateSortKey(name string) (string, int64) {
	u := strings.ToUpper(strings.TrimSpace(name))
	if m := plateKeyRe.FindStringSubmatch(u); m != nil {
		if n, err := strconv.ParseInt(m[2], 10, 64); err == nil {
			return m[1], n
		}
	}
	return u, 1<<62 - 1
}

type docRow struct {
	DocumentID    string
	RubbingName   string
	RubbingPath   string
	FacsimilePath string
}

func (s *Service) Plates(ctx context.Context, query, sortMode string, page, limit int) (Page[PlateSummary], error) {
	p, l := safePage(page, limit)
	out := Page[PlateSummary]{Items: []PlateSummary{}, Page: p, Limit: l}
	if sortMode == "" {
		sortMode = "num_asc"
	}
	if !allowed(sortMode, "num_asc", "num_desc", "tokens_desc") {
		return out, invalid("排序无效")
	}
	q := strings.TrimSpace(query)
	if len(q) > 64 {
		return out, invalid("检索词过长")
	}

	db := s.db.WithContext(ctx).Table("oracle_documents AS d")
	if q != "" {
		pattern := "%" + literal(strings.ToUpper(q)) + "%"
		db = db.Where("upper(d.rubbing_name) LIKE ? ESCAPE '\\' OR upper(d.document_id) LIKE ? ESCAPE '\\'", pattern, pattern)
	}
	if err := db.Count(&out.Total).Error; err != nil {
		return out, err
	}
	if out.Total == 0 {
		return out, nil
	}

	var docs []docRow
	if s.db.Dialector.Name() == "postgres" {
		qList := s.db.WithContext(ctx).Table("oracle_documents AS d").
			Select("d.document_id, d.rubbing_name, d.rubbing_path, d.facsimile_path")
		if q != "" {
			pattern := "%" + literal(strings.ToUpper(q)) + "%"
			qList = qList.Where("upper(d.rubbing_name) LIKE ? ESCAPE '\\' OR upper(d.document_id) LIKE ? ESCAPE '\\'", pattern, pattern)
		}
		switch sortMode {
		case "num_desc":
			qList = qList.Order("regexp_replace(upper(d.rubbing_name), '[0-9].*$', '') DESC, COALESCE(NULLIF(regexp_replace(d.rubbing_name, '[^0-9]+', '', 'g'), '')::bigint, 0) DESC, d.rubbing_name DESC")
		case "tokens_desc":
			qList = qList.Joins("LEFT JOIN (SELECT document_id, COALESCE(SUM(token_count),0) AS tc FROM oracle_sentences GROUP BY document_id) sc ON sc.document_id = d.document_id").
				Order("COALESCE(sc.tc, 0) DESC, d.rubbing_name ASC")
		default:
			qList = qList.Order("regexp_replace(upper(d.rubbing_name), '[0-9].*$', '') ASC, COALESCE(NULLIF(regexp_replace(d.rubbing_name, '[^0-9]+', '', 'g'), '')::bigint, 9223372036854775807) ASC, d.rubbing_name ASC")
		}
		if err := qList.Limit(l).Offset((p - 1) * l).Scan(&docs).Error; err != nil {
			return out, err
		}
	} else {
		// SQLite / test fallback: sort in Go for accurate numeric rubbing_name ordering.
		if err := db.Select("d.document_id, d.rubbing_name, d.rubbing_path, d.facsimile_path").Scan(&docs).Error; err != nil {
			return out, err
		}
		tokenTotals := map[string]int{}
		if sortMode == "tokens_desc" {
			var totals []struct {
				DocumentID string
				Total      int
			}
			_ = s.db.WithContext(ctx).Table("oracle_sentences").Select("document_id, COALESCE(SUM(token_count),0) AS total").Group("document_id").Scan(&totals).Error
			for _, t := range totals {
				tokenTotals[t.DocumentID] = t.Total
			}
		}
		sort.SliceStable(docs, func(i, j int) bool {
			if sortMode == "tokens_desc" {
				if tokenTotals[docs[i].DocumentID] != tokenTotals[docs[j].DocumentID] {
					return tokenTotals[docs[i].DocumentID] > tokenTotals[docs[j].DocumentID]
				}
			}
			pi, ni := parsePlateSortKey(docs[i].RubbingName)
			pj, nj := parsePlateSortKey(docs[j].RubbingName)
			cmp := strings.Compare(pi, pj)
			if cmp == 0 {
				if ni < nj {
					cmp = -1
				} else if ni > nj {
					cmp = 1
				} else {
					cmp = strings.Compare(docs[i].RubbingName, docs[j].RubbingName)
				}
			}
			if sortMode == "num_desc" {
				return cmp > 0
			}
			return cmp < 0
		})
		start := (p - 1) * l
		if start >= len(docs) {
			return out, nil
		}
		end := min(len(docs), start+l)
		docs = docs[start:end]
	}

	docIDs := make([]string, 0, len(docs))
	for _, d := range docs {
		docIDs = append(docIDs, d.DocumentID)
	}

	type sentRow struct {
		SentenceID    string
		DocumentID    string
		GroupCategory string
		TokenCount    int
	}
	var sents []sentRow
	if err := s.db.WithContext(ctx).Table("oracle_sentences").
		Select("sentence_id, document_id, group_category, token_count").
		Where("document_id IN ?", docIDs).
		Order("sentence_id ASC").
		Find(&sents).Error; err != nil {
		return out, err
	}

	sentCount := map[string]int{}
	tokenCount := map[string]int{}
	firstSent := map[string]sentRow{}
	firstSentIDs := make([]string, 0, len(docs))
	for _, st := range sents {
		sentCount[st.DocumentID]++
		tokenCount[st.DocumentID] += st.TokenCount
		if _, exists := firstSent[st.DocumentID]; !exists {
			firstSent[st.DocumentID] = st
			firstSentIDs = append(firstSentIDs, st.SentenceID)
		}
	}

	previewBySent := map[string]string{}
	if len(firstSentIDs) > 0 {
		grouped := map[string][]string{}
		type tokPreviewRow struct {
			SentenceID    string
			ReferenceJSON string
		}
		var pRows []tokPreviewRow
		_ = s.db.WithContext(ctx).Table("oracle_tokens").
			Select("sentence_id, reference_json").
			Where("sentence_id IN ?", firstSentIDs).
			Order("sentence_id ASC, order_number ASC, token_index ASC").
			Find(&pRows).Error
		for _, row := range pRows {
			var refs []string
			_ = json.Unmarshal([]byte(row.ReferenceJSON), &refs)
			glyph := "？"
			if len(refs) > 0 && refs[0] != "" {
				glyph = refs[0]
			}
			grouped[row.SentenceID] = append(grouped[row.SentenceID], glyph)
		}
		for sid, chars := range grouped {
			previewBySent[sid] = strings.Join(chars, " ")
		}
	}

	type sampleRef struct {
		DocumentID string
		EntryID    string
		Ordinal    int
	}
	var sampleRefs []sampleRef
	_ = s.db.WithContext(ctx).Table("oracle_samples").
		Select("document_id, entry_id, ordinal").
		Where("document_id IN ?", docIDs).
		Order("ordinal ASC").
		Find(&sampleRefs).Error
	repSample := map[string]sampleRef{}
	for _, sr := range sampleRefs {
		if _, exists := repSample[sr.DocumentID]; !exists {
			repSample[sr.DocumentID] = sr
		}
	}

	for _, d := range docs {
		fs := firstSent[d.DocumentID]
		sr := repSample[d.DocumentID]
		out.Items = append(out.Items, PlateSummary{
			DocumentID:    d.DocumentID,
			RubbingName:   d.RubbingName,
			HasFacsimile:  d.FacsimilePath != "",
			SentenceCount: sentCount[d.DocumentID],
			TokenCount:    tokenCount[d.DocumentID],
			GroupCategory: fs.GroupCategory,
			PreviewGloss:  previewBySent[fs.SentenceID],
			EntryID:       sr.EntryID,
			SampleOrdinal: sr.Ordinal,
		})
	}
	return out, nil
}

func (s *Service) Plate(ctx context.Context, documentID string) (PlateDetail, error) {
	var out PlateDetail
	key := strings.TrimSpace(documentID)
	if key == "" || len(key) > 128 {
		return out, invalid("甲片编号无效")
	}
	var doc docRow
	err := s.db.WithContext(ctx).Table("oracle_documents").
		Where("document_id = ? OR upper(rubbing_name) = ?", key, strings.ToUpper(key)).
		Take(&doc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, missing()
	}
	if err != nil {
		return out, err
	}

	var sr struct {
		EntryID string
		Ordinal int
	}
	_ = s.db.WithContext(ctx).Table("oracle_samples").
		Select("entry_id, ordinal").
		Where("document_id = ?", doc.DocumentID).
		Order("ordinal ASC").
		Take(&sr).Error

	type sentRow struct {
		SentenceID    string
		DocumentID    string
		GroupCategory string
		TokenCount    int
	}
	var sents []sentRow
	if err := s.db.WithContext(ctx).Table("oracle_sentences").
		Where("document_id = ?", doc.DocumentID).
		Order("sentence_id ASC").
		Find(&sents).Error; err != nil {
		return out, err
	}

	sentIDs := make([]string, 0, len(sents))
	for _, st := range sents {
		sentIDs = append(sentIDs, st.SentenceID)
	}
	type tokRow struct {
		TokenID       string
		SentenceID    string
		Label         string
		Sublabel      string
		Bbox          string
		OrderNumber   int
		ReferenceJSON string
	}
	var rawToks []tokRow
	if len(sentIDs) > 0 {
		_ = s.db.WithContext(ctx).Table("oracle_tokens").
			Select("token_id, sentence_id, label, sublabel, bbox, order_number, reference_json").
			Where("sentence_id IN ?", sentIDs).
			Order("sentence_id ASC, order_number ASC, token_index ASC").
			Find(&rawToks).Error
	}

	tokIDs := make([]string, 0, len(rawToks))
	for _, tk := range rawToks {
		tokIDs = append(tokIDs, tk.TokenID)
	}
	type linkRow struct {
		TokenID string
		EntryID string
		Ordinal int
	}
	linkByToken := map[string]linkRow{}
	if len(tokIDs) > 0 {
		var links []linkRow
		_ = s.db.WithContext(ctx).Table("oracle_samples").
			Select("token_id, entry_id, ordinal").
			Where("token_id IN ?", tokIDs).
			Order("ordinal ASC").
			Find(&links).Error
		for _, l := range links {
			if _, exists := linkByToken[l.TokenID]; !exists {
				linkByToken[l.TokenID] = l
			}
		}
	}

	toksBySent := map[string][]Token{}
	for _, tk := range rawToks {
		var refs []string
		_ = json.Unmarshal([]byte(tk.ReferenceJSON), &refs)
		if refs == nil {
			refs = []string{}
		}
		item := Token{
			TokenID:       tk.TokenID,
			Label:         tk.Label,
			Sublabel:      tk.Sublabel,
			Bbox:          tk.Bbox,
			OrderNumber:   tk.OrderNumber,
			References:    refs,
		}
		if l, ok := linkByToken[tk.TokenID]; ok {
			item.EntryID = l.EntryID
			item.SampleOrdinal = l.Ordinal
		}
		toksBySent[tk.SentenceID] = append(toksBySent[tk.SentenceID], item)
	}

	docW, docH := s.documentDimensions(ctx, doc.DocumentID)
	out = PlateDetail{
		DocumentID:     doc.DocumentID,
		RubbingName:    doc.RubbingName,
		HasFacsimile:   doc.FacsimilePath != "",
		DocumentWidth:  docW,
		DocumentHeight: docH,
		EntryID:        sr.EntryID,
		SampleOrdinal:  sr.Ordinal,
		Sentences:      make([]PlateSentence, 0, len(sents)),
	}
	for _, st := range sents {
		toks := toksBySent[st.SentenceID]
		if toks == nil {
			toks = []Token{}
		}
		out.Sentences = append(out.Sentences, PlateSentence{
			SentenceID:    st.SentenceID,
			DocumentID:    st.DocumentID,
			RubbingName:   doc.RubbingName,
			GroupCategory: st.GroupCategory,
			TokenCount:    st.TokenCount,
			Tokens:        toks,
		})
	}
	return out, nil
}

func (s *Service) EntryInscriptions(ctx context.Context, id string, page, limit int) (Page[PlateSentence], error) {
	p, l := safePage(page, limit)
	out := Page[PlateSentence]{Items: []PlateSentence{}, Page: p, Limit: l}
	if _, err := s.Entry(ctx, id); err != nil {
		return out, err
	}

	base := s.db.WithContext(ctx).Table("oracle_samples").
		Where("entry_id = ? AND sentence_id <> ''", id)
	if err := base.Distinct("sentence_id").Count(&out.Total).Error; err != nil {
		return out, err
	}
	if out.Total == 0 {
		return out, nil
	}

	var rows []struct {
		SentenceID string
		MinOrd     int
	}
	if err := s.db.WithContext(ctx).Table("oracle_samples").
		Select("sentence_id, MIN(ordinal) AS min_ord").
		Where("entry_id = ? AND sentence_id <> ''", id).
		Group("sentence_id").
		Order("min_ord ASC, sentence_id ASC").
		Limit(l).Offset((p - 1) * l).
		Scan(&rows).Error; err != nil {
		return out, err
	}

	sentIDs := make([]string, 0, len(rows))
	ordBySent := map[string]int{}
	for _, r := range rows {
		sentIDs = append(sentIDs, r.SentenceID)
		ordBySent[r.SentenceID] = r.MinOrd
	}

	type sentRow struct {
		SentenceID    string
		DocumentID    string
		GroupCategory string
		TokenCount    int
	}
	var sents []sentRow
	if err := s.db.WithContext(ctx).Table("oracle_sentences").
		Where("sentence_id IN ?", sentIDs).
		Find(&sents).Error; err != nil {
		return out, err
	}
	sentByID := map[string]sentRow{}
	docIDs := make([]string, 0, len(sents))
	for _, st := range sents {
		sentByID[st.SentenceID] = st
		docIDs = append(docIDs, st.DocumentID)
	}

	rubbingByDoc := map[string]string{}
	if len(docIDs) > 0 {
		var docs []struct {
			DocumentID  string
			RubbingName string
		}
		_ = s.db.WithContext(ctx).Table("oracle_documents").
			Select("document_id, rubbing_name").
			Where("document_id IN ?", docIDs).
			Find(&docs).Error
		for _, d := range docs {
			rubbingByDoc[d.DocumentID] = d.RubbingName
		}
	}

	type tokRow struct {
		TokenID       string
		SentenceID    string
		Label         string
		Sublabel      string
		Bbox          string
		OrderNumber   int
		ReferenceJSON string
	}
	var rawToks []tokRow
	_ = s.db.WithContext(ctx).Table("oracle_tokens").
		Select("token_id, sentence_id, label, sublabel, bbox, order_number, reference_json").
		Where("sentence_id IN ?", sentIDs).
		Order("sentence_id ASC, order_number ASC, token_index ASC").
		Find(&rawToks).Error

	tokIDs := make([]string, 0, len(rawToks))
	for _, tk := range rawToks {
		tokIDs = append(tokIDs, tk.TokenID)
	}
	type linkRow struct {
		TokenID string
		EntryID string
		Ordinal int
	}
	linkByToken := map[string]linkRow{}
	if len(tokIDs) > 0 {
		var links []linkRow
		_ = s.db.WithContext(ctx).Table("oracle_samples").
			Select("token_id, entry_id, ordinal").
			Where("token_id IN ?", tokIDs).
			Order("ordinal ASC").
			Find(&links).Error
		for _, l := range links {
			if _, exists := linkByToken[l.TokenID]; !exists {
				linkByToken[l.TokenID] = l
			}
		}
	}

	toksBySent := map[string][]Token{}
	for _, tk := range rawToks {
		var refs []string
		_ = json.Unmarshal([]byte(tk.ReferenceJSON), &refs)
		if refs == nil {
			refs = []string{}
		}
		item := Token{
			TokenID:     tk.TokenID,
			Label:       tk.Label,
			Sublabel:    tk.Sublabel,
			Bbox:        tk.Bbox,
			OrderNumber: tk.OrderNumber,
			References:  refs,
		}
		if l, ok := linkByToken[tk.TokenID]; ok {
			item.EntryID = l.EntryID
			item.SampleOrdinal = l.Ordinal
			item.Selected = l.EntryID == id
		}
		toksBySent[tk.SentenceID] = append(toksBySent[tk.SentenceID], item)
	}

	for _, r := range rows {
		st, ok := sentByID[r.SentenceID]
		if !ok {
			continue
		}
		toks := toksBySent[st.SentenceID]
		if toks == nil {
			toks = []Token{}
		}
		out.Items = append(out.Items, PlateSentence{
			SentenceID:    st.SentenceID,
			DocumentID:    st.DocumentID,
			RubbingName:   rubbingByDoc[st.DocumentID],
			GroupCategory: st.GroupCategory,
			TokenCount:    st.TokenCount,
			SampleOrdinal: ordBySent[st.SentenceID],
			Tokens:        toks,
		})
	}
	return out, nil
}
