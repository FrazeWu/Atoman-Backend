package oracle

import (
	"context"
	"unicode/utf8"
)

// EntryGloss holds openly licensed dictionary metadata for a single standard
// Unicode CJK character attached to an Oracle Bone entry.
type EntryGloss struct {
	Char          string `json:"char" gorm:"column:char"`
	Gloss         string `json:"gloss" gorm:"column:gloss"`
	FullText      string `json:"full_text,omitempty" gorm:"column:full_text"`
	Pinyin        string `json:"pinyin,omitempty" gorm:"column:pinyin"`
	Fanqie        string `json:"fanqie,omitempty" gorm:"column:fanqie"`
	Radical       string `json:"radical,omitempty" gorm:"column:radical"`
	Volume        string `json:"volume,omitempty" gorm:"column:volume"`
	MiddleChinese string `json:"middle_chinese,omitempty" gorm:"column:middle_chinese"`
	PhonologyPos  string `json:"phonology_pos,omitempty" gorm:"column:phonology_pos"`
	OldChinese    string `json:"old_chinese,omitempty" gorm:"column:old_chinese"`
	VariantOf     string `json:"variant_of,omitempty" gorm:"column:variant_of"`
	Source        string `json:"source" gorm:"column:source"`
	License       string `json:"license" gorm:"column:license"`
}

func (EntryGloss) TableName() string { return "oracle_glosses" }

func entryCandidateChars(e Entry) []string {
	out := make([]string, 0, len(e.References)+1)
	seen := make(map[string]struct{}, len(e.References)+1)
	add := func(s string) {
		if utf8.RuneCountInString(s) != 1 || len(s) <= 1 {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	add(e.Display)
	for _, ref := range e.References {
		add(ref)
	}
	return out
}

func glossPriority(g EntryGloss) int {
	switch g.Source {
	case "shuowen":
		if g.License == "Apache-2.0" {
			return 0
		}
		return 1
	case "kangxi":
		return 2
	default:
		return 3
	}
}

func pickBestGloss(candidates []string, byChar map[string]EntryGloss) (EntryGloss, bool) {
	found := false
	var best EntryGloss
	bestRank := 99
	for _, ch := range candidates {
		g, ok := byChar[ch]
		if !ok {
			continue
		}
		rank := glossPriority(g)
		if !found || rank < bestRank {
			best = g
			bestRank = rank
			found = true
		}
	}
	return best, found
}

func (s *Service) attachGlosses(ctx context.Context, entries []Entry) error {
	if len(entries) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(entries)*2)
	chars := make([]string, 0, len(entries)*2)
	for _, e := range entries {
		for _, ch := range entryCandidateChars(e) {
			if _, ok := seen[ch]; !ok {
				seen[ch] = struct{}{}
				chars = append(chars, ch)
			}
		}
	}
	if len(chars) == 0 {
		return nil
	}
	var rows []EntryGloss
	err := s.db.WithContext(ctx).
		Table("oracle_glosses").
		Select("char, gloss, pinyin, variant_of, source, license").
		Where("char IN ?", chars).
		Find(&rows).Error
	if err != nil {
		return err
	}
	byChar := make(map[string]EntryGloss, len(rows))
	for _, r := range rows {
		byChar[r.Char] = r
	}
	for i := range entries {
		if best, ok := pickBestGloss(entryCandidateChars(entries[i]), byChar); ok {
			bc := best
			entries[i].Gloss = &bc
		}
	}
	return nil
}

func (s *Service) attachEntryGlosses(ctx context.Context, e *Entry) error {
	if e == nil {
		return nil
	}
	candidates := entryCandidateChars(*e)
	if len(candidates) == 0 {
		return nil
	}
	var rows []EntryGloss
	err := s.db.WithContext(ctx).
		Table("oracle_glosses").
		Select("char, gloss, full_text, pinyin, fanqie, radical, volume, middle_chinese, phonology_pos, old_chinese, variant_of, source, license").
		Where("char IN ?", candidates).
		Find(&rows).Error
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	byChar := make(map[string]EntryGloss, len(rows))
	for _, r := range rows {
		byChar[r.Char] = r
	}
	ordered := make([]EntryGloss, 0, len(rows))
	for _, ch := range candidates {
		if g, ok := byChar[ch]; ok {
			ordered = append(ordered, g)
		}
	}
	// Put highest-priority source (Shuowen Apache-2.0 > Shuowen via Kangxi > Kangxi > Unihan) first while preserving candidate order within ties.
	bestIdx := 0
	bestRank := glossPriority(ordered[0])
	for i := 1; i < len(ordered); i++ {
		if r := glossPriority(ordered[i]); r < bestRank {
			bestIdx = i
			bestRank = r
		}
	}
	if bestIdx > 0 {
		reordered := make([]EntryGloss, 0, len(ordered))
		reordered = append(reordered, ordered[bestIdx])
		reordered = append(reordered, ordered[:bestIdx]...)
		reordered = append(reordered, ordered[bestIdx+1:]...)
		ordered = reordered
	}
	if len(ordered) > 0 {
		first := ordered[0]
		e.Gloss = &first
		e.Glosses = ordered
	}
	return nil
}
