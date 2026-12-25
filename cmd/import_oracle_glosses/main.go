// import_oracle_glosses builds oracle_glosses rows from openly licensed
// dictionaries for every standard Unicode CJK character referenced by
// oracle_entries and oracle_reference_terms.
//
// Sources & licenses:
//   - Shuowen Jiezi (shuowenjiezi/shuowen --shuowen-dir and/or shuowen.json):
//     Apache-2.0 (wordhead, variants, explanation, pinyin, fanqie, radical,
//     volume). Middle Chinese (mc, pos) comes from PHONO-ML Database (CC BY 4.0)
//     via --shuowen. Old Chinese (oc) is ONLY imported when ocsrc == "bs"
//     (Baxter & Sagart 2014, CC BY 4.0); kaom.net reconstructions are skipped.
//   - Kangxi Zidian (kangxizidian-v3f.txt, derived from Simon Wiles): CC0-1.0.
//     Direct 【說文】 quotations inside Kangxi are imported with source="shuowen"
//     and license="CC0-1.0" when a character has no direct headword entry in
//     shuowenjiezi/shuowen.
//   - Unihan (Unihan_Readings.txt & Unihan_Variants.txt): Unicode-3.0.
//
// Default mode previews coverage only and does not write to PostgreSQL.
package main

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"atoman/internal/app"
	"atoman/internal/config"
	"atoman/internal/migrations"
	"github.com/joho/godotenv"
	"gorm.io/gorm/clause"
)

type shuowenItem struct {
	E     string `json:"e"`
	P     string `json:"p"`
	R     string `json:"r"`
	V     string `json:"v"`
	F     string `json:"f"`
	W     string `json:"w"`
	MC    string `json:"mc"`
	Pos   string `json:"pos"`
	OC    string `json:"oc"`
	OCSrc string `json:"ocsrc"`
}

type shuowenUpstreamItem struct {
	Wordhead      string `json:"wordhead"`
	Explanation   string `json:"explanation"`
	Volume        string `json:"volume"`
	Radical       string `json:"radical"`
	Pronunciation string `json:"pronunciation"`
	PinyinFull    string `json:"pinyin_full"`
	Variants      []struct {
		Wordhead    string `json:"wordhead"`
		Explanation string `json:"explanation"`
	} `json:"variants"`
}

type glossRow struct {
	Char          string `gorm:"column:char;primaryKey"`
	Gloss         string `gorm:"column:gloss"`
	FullText      string `gorm:"column:full_text"`
	Pinyin        string `gorm:"column:pinyin"`
	Fanqie        string `gorm:"column:fanqie"`
	Radical       string `gorm:"column:radical"`
	Volume        string `gorm:"column:volume"`
	MiddleChinese string `gorm:"column:middle_chinese"`
	PhonologyPos  string `gorm:"column:phonology_pos"`
	OldChinese    string `gorm:"column:old_chinese"`
	VariantOf     string `gorm:"column:variant_of"`
	Source        string `gorm:"column:source"`
	License       string `gorm:"column:license"`
}

func (glossRow) TableName() string { return "oracle_glosses" }

type unihanData struct {
	def      map[string]string
	mandarin map[string]string
	trad     map[string][]string
	simp     map[string][]string
	zvar     map[string][]string
}

// Verified canonical orthography pairs mapping modern/oracle reference forms
// to their exact Shuowen headword (each verified against shuowenjiezi/shuowen).
var canonicalShuowenHeadwords = map[string]string{
	"于": "亏",
	"於": "烏",
	"年": "秊",
	"亡": "亾",
	"其": "箕",
	"既": "旣",
	"春": "萅",
	"散": "㪔",
	"殼": "㱿",
	"殻": "㱿",
	"㞢": "之",
	"姫": "姬",
	"淄": "菑",
	"寮": "尞",
}

var (
	reCodepoint    = regexp.MustCompile(`U\+([0-9A-F]+)`)
	reKangxiHeader = regexp.MustCompile(`^《康熙字典》[^\n]*\n+`)
	reAncientLine  = regexp.MustCompile(`^\s*〔古文〕：[^\n]*\n+`)
	reDictTag      = regexp.MustCompile(`【[^】]+】`)
	reFanqieLead   = regexp.MustCompile(`^[^。；\n]*?切[，,、][^。；\n]*?。`)
	reKangxiPage   = regexp.MustCompile(`^[^\n]*頁\d+第\d+\s*`)
	reHTMLTag      = regexp.MustCompile(`<[^>]+>`)
	reLishuNote    = regexp.MustCompile(`(?:今變隸作|今變隶作|今隸作|隸作|隷作)([\x{3400}-\x{9fff}\x{20000}-\x{3ffff}])`)
	reKangxiSW     = regexp.MustCompile(`【說文】([^【\n]+(?:\n[^【\n]+)*)`)
)

func isCJK(r rune) bool {
	return (r >= 0x3400 && r <= 0x4DBF) || (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x20000 && r <= 0x3FFFF)
}

func isSingleCJK(s string) bool {
	r, n := utf8.DecodeRuneInString(s)
	return n == len(s) && r != utf8.RuneError && isCJK(r)
}

func stripHTML(s string) string {
	return strings.TrimSpace(reHTMLTag.ReplaceAllString(s, ""))
}

func truncateRunes(s string, maxRunes int) string {
	rs := []rune(strings.TrimSpace(s))
	if len(rs) <= maxRunes {
		return string(rs)
	}
	return strings.TrimRight(string(rs[:maxRunes]), "，、；： ") + "…"
}

func extractShuowenGloss(full string) string {
	s := strings.TrimSpace(full)
	if s == "" {
		return ""
	}
	idx := strings.Index(s, "。")
	if idx < 0 {
		return truncateRunes(s, 64)
	}
	first := strings.TrimSpace(s[:idx+len("。")])
	if utf8.RuneCountInString(first) <= 4 {
		rest := strings.TrimSpace(s[idx+len("。"):])
		if idx2 := strings.Index(rest, "。"); idx2 >= 0 {
			second := strings.TrimSpace(rest[:idx2+len("。")])
			if utf8.RuneCountInString(first)+utf8.RuneCountInString(second) <= 64 {
				return first + second
			}
		}
	}
	return truncateRunes(first, 64)
}

func extractKangxiShuowenQuote(rawBody string) string {
	body := strings.ReplaceAll(rawBody, "\ueab1", "\n")
	m := reKangxiSW.FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	quote := strings.TrimSpace(m[1])
	for _, stop := range []string{"　又", "◎按", "○按"} {
		if idx := strings.Index(quote, stop); idx >= 0 {
			quote = strings.TrimSpace(quote[:idx])
		}
	}
	// Flatten newlines inside the quote.
	parts := strings.Split(quote, "\n")
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			clean = append(clean, p)
		}
	}
	quote = strings.Join(clean, "")
	if quote == "" {
		return ""
	}
	return quote
}

func extractKangxiGloss(rawBody string) string {
	body := strings.ReplaceAll(rawBody, "\ueab1", "\n")
	body = reKangxiHeader.ReplaceAllString(body, "")
	body = reKangxiPage.ReplaceAllString(body, "")
	body = reAncientLine.ReplaceAllString(body, "")
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	lines := strings.Split(body, "\n")
	parts := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" || strings.HasPrefix(ln, "〔古文〕") || strings.HasPrefix(ln, "考證：") {
			continue
		}
		parts = append(parts, ln)
	}
	if len(parts) == 0 {
		return truncateRunes(body, 64)
	}
	joined := strings.Join(parts, " ")
	for _, marker := range []string{"【說文】", "【玉篇】", "【廣韻】", "【集韻】", "【韻會】", "【正韻】", "【字彙】", "【篇海】"} {
		if idx := strings.Index(joined, marker); idx >= 0 {
			cand := strings.TrimSpace(joined[idx+len(marker):])
			cand = strings.SplitN(cand, "　又", 2)[0]
			cand = strings.SplitN(cand, "【", 2)[0]
			cand = strings.TrimSpace(reFanqieLead.ReplaceAllString(cand, ""))
			if cand != "" && !strings.HasPrefix(cand, "音") {
				if p := strings.Index(cand, "。"); p >= 0 {
					return truncateRunes(cand[:p+len("。")], 64)
				}
				return truncateRunes(cand, 64)
			}
		}
	}
	clean := strings.TrimSpace(reDictTag.ReplaceAllString(joined, ""))
	clean = strings.TrimSpace(reFanqieLead.ReplaceAllString(clean, ""))
	if clean == "" {
		clean = strings.TrimSpace(reDictTag.ReplaceAllString(joined, ""))
	}
	if p := strings.Index(clean, "。"); p >= 0 {
		return truncateRunes(clean[:p+len("。")], 64)
	}
	return truncateRunes(clean, 64)
}

func cleanKangxiFull(rawBody string) string {
	body := strings.ReplaceAll(rawBody, "\ueab1", "\n")
	lines := strings.Split(body, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			out = append(out, ln)
		}
	}
	return strings.Join(out, "\n")
}

func loadShuowen(path string) (map[string]shuowenItem, map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var raw map[string]shuowenItem
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, nil, err
	}
	variants := make(map[string]string)
	for k, v := range raw {
		for _, r := range v.W {
			if isCJK(r) {
				ch := string(r)
				if _, exists := raw[ch]; !exists {
					if _, seen := variants[ch]; !seen {
						variants[ch] = k
					}
				}
			}
		}
	}
	return raw, variants, nil
}

func mergeShuowenDir(dir string, sw map[string]shuowenItem, variants map[string]string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, ent.Name()))
		if err != nil {
			return err
		}
		var item shuowenUpstreamItem
		if err := json.Unmarshal(b, &item); err != nil {
			continue
		}
		wh := strings.TrimSpace(stripHTML(item.Wordhead))
		ex := strings.TrimSpace(stripHTML(item.Explanation))
		if !isSingleCJK(wh) || ex == "" {
			continue
		}
		if cur, ok := sw[wh]; !ok {
			sw[wh] = shuowenItem{
				E: ex,
				P: strings.TrimSpace(item.PinyinFull),
				R: strings.TrimSpace(item.Radical),
				V: strings.TrimSpace(item.Volume),
				F: strings.TrimSpace(item.Pronunciation),
			}
		} else if strings.TrimSpace(cur.E) == "" {
			cur.E = ex
			sw[wh] = cur
		}
		for _, v := range item.Variants {
			vwh := strings.TrimSpace(stripHTML(v.Wordhead))
			if isSingleCJK(vwh) {
				if _, exists := sw[vwh]; !exists {
					if _, seen := variants[vwh]; !seen {
						variants[vwh] = wh
					}
				}
			}
		}
		for _, m := range reLishuNote.FindAllStringSubmatch(ex, -1) {
			tgt := m[1]
			if isSingleCJK(tgt) {
				if _, exists := sw[tgt]; !exists {
					if _, seen := variants[tgt]; !seen {
						variants[tgt] = wh
					}
				}
			}
		}
	}
	return nil
}

func loadKangxi(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := make(map[string]string, 48000)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		parts := strings.Split(sc.Text(), "\t")
		if len(parts) < 3 {
			continue
		}
		head := strings.TrimSpace(parts[0])
		body := strings.TrimSpace(parts[2])
		if isSingleCJK(head) && body != "" {
			if _, exists := out[head]; !exists {
				out[head] = body
			}
		}
	}
	return out, sc.Err()
}

func parseCodepoints(val string) []string {
	matches := reCodepoint.FindAllStringSubmatch(val, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		cp, err := strconv.ParseUint(m[1], 16, 32)
		if err == nil && isCJK(rune(cp)) {
			out = append(out, string(rune(cp)))
		}
	}
	return out
}

func loadUnihan(zipPath string) (unihanData, error) {
	u := unihanData{
		def:      make(map[string]string),
		mandarin: make(map[string]string),
		trad:     make(map[string][]string),
		simp:     make(map[string][]string),
		zvar:     make(map[string][]string),
	}
	zf, err := zip.OpenReader(zipPath)
	if err != nil {
		return u, err
	}
	defer zf.Close()
	for _, f := range zf.File {
		if f.Name != "Unihan_Readings.txt" && f.Name != "Unihan_Variants.txt" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return u, err
		}
		sc := bufio.NewScanner(rc)
		for sc.Scan() {
			line := sc.Text()
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			cols := strings.SplitN(line, "\t", 3)
			if len(cols) != 3 || !strings.HasPrefix(cols[0], "U+") {
				continue
			}
			cp, err := strconv.ParseUint(cols[0][2:], 16, 32)
			if err != nil {
				continue
			}
			ch := string(rune(cp))
			switch cols[1] {
			case "kDefinition":
				u.def[ch] = strings.TrimSpace(cols[2])
			case "kMandarin":
				first := strings.Fields(cols[2])
				if len(first) > 0 {
					u.mandarin[ch] = first[0]
				}
			case "kTraditionalVariant":
				u.trad[ch] = append(u.trad[ch], parseCodepoints(cols[2])...)
			case "kSimplifiedVariant":
				u.simp[ch] = append(u.simp[ch], parseCodepoints(cols[2])...)
			case "kZVariant", "kSemanticVariant":
				u.zvar[ch] = append(u.zvar[ch], parseCodepoints(cols[2])...)
			}
		}
		cerr := sc.Err()
		rc.Close()
		if cerr != nil {
			return u, cerr
		}
	}
	return u, nil
}

func resolveChar(ch string, sw map[string]shuowenItem, swVar map[string]string, kx map[string]string, u unihanData) (glossRow, bool) {
	pickVariant := func(target string) string {
		if target == ch {
			return ""
		}
		return target
	}
	candidates := func() []string {
		seen := map[string]struct{}{ch: {}}
		list := []string{ch}
		add := func(s string) {
			if _, ok := seen[s]; !ok {
				seen[s] = struct{}{}
				list = append(list, s)
			}
		}
		if v, ok := canonicalShuowenHeadwords[ch]; ok {
			add(v)
		}
		if v, ok := swVar[ch]; ok {
			add(v)
		}
		for _, v := range u.trad[ch] {
			add(v)
		}
		for _, v := range u.zvar[ch] {
			add(v)
		}
		for _, v := range u.simp[ch] {
			add(v)
		}
		return list
	}()

	for _, cand := range candidates {
		if item, ok := sw[cand]; ok && strings.TrimSpace(item.E) != "" {
			oc := ""
			if item.OCSrc == "bs" {
				oc = strings.TrimSpace(item.OC)
			}
			full := strings.TrimSpace(item.E)
			pinyin := strings.TrimSpace(item.P)
			if u.mandarin[ch] != "" && cand != ch {
				pinyin = u.mandarin[ch]
			}
			return glossRow{
				Char:          ch,
				Gloss:         extractShuowenGloss(full),
				FullText:      full,
				Pinyin:        pinyin,
				Fanqie:        strings.TrimSpace(item.F),
				Radical:       strings.TrimSpace(item.R),
				Volume:        strings.TrimSpace(item.V),
				MiddleChinese: strings.TrimSpace(item.MC),
				PhonologyPos:  strings.TrimSpace(item.Pos),
				OldChinese:    oc,
				VariantOf:     pickVariant(cand),
				Source:        "shuowen",
				License:       "Apache-2.0",
			}, true
		}
	}
	// Fallback 2: direct 【說文】 quotation inside Kangxi Zidian (CC0-1.0).
	for _, cand := range candidates {
		if body, ok := kx[cand]; ok && strings.TrimSpace(body) != "" {
			if swQuote := extractKangxiShuowenQuote(body); swQuote != "" {
				pinyin := u.mandarin[ch]
				if pinyin == "" {
					pinyin = u.mandarin[cand]
				}
				return glossRow{
					Char:      ch,
					Gloss:     extractShuowenGloss(swQuote),
					FullText:  swQuote,
					Pinyin:    pinyin,
					VariantOf: pickVariant(cand),
					Source:    "shuowen",
					License:   "CC0-1.0",
				}, true
			}
		}
	}
	for _, cand := range candidates {
		if body, ok := kx[cand]; ok && strings.TrimSpace(body) != "" {
			full := cleanKangxiFull(body)
			pinyin := u.mandarin[ch]
			if pinyin == "" {
				pinyin = u.mandarin[cand]
			}
			return glossRow{
				Char:      ch,
				Gloss:     extractKangxiGloss(body),
				FullText:  full,
				Pinyin:    pinyin,
				VariantOf: pickVariant(cand),
				Source:    "kangxi",
				License:   "CC0-1.0",
			}, true
		}
	}
	for _, cand := range candidates {
		if def, ok := u.def[cand]; ok && def != "" {
			pinyin := u.mandarin[ch]
			if pinyin == "" {
				pinyin = u.mandarin[cand]
			}
			return glossRow{
				Char:      ch,
				Gloss:     truncateRunes(def, 64),
				FullText:  def,
				Pinyin:    pinyin,
				VariantOf: pickVariant(cand),
				Source:    "unihan",
				License:   "Unicode-3.0",
			}, true
		}
	}
	return glossRow{}, false
}

func readCharsFromFile(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	seen := make(map[string]struct{})
	var chars []string
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) == 0 {
			continue
		}
		term := strings.TrimSpace(fields[0])
		if isSingleCJK(term) {
			if _, ok := seen[term]; !ok {
				seen[term] = struct{}{}
				chars = append(chars, term)
			}
		}
	}
	sort.Strings(chars)
	return chars, nil
}

func run() error {
	shuowenPath := flag.String("shuowen", "", "path to shuowen.json (Apache-2.0 + PHONO-ML CC BY 4.0)")
	shuowenDir := flag.String("shuowen-dir", "", "optional path to shuowenjiezi/shuowen data/ directory (Apache-2.0)")
	kangxiPath := flag.String("kangxi", "", "path to kangxizidian-v3f.txt (CC0-1.0)")
	unihanPath := flag.String("unihan", "", "path to Unihan.zip (Unicode-3.0)")
	charsFile := flag.String("chars-file", "", "optional TSV file of characters to resolve for offline preview")
	envPath := flag.String("env", "", "optional .env file for DATABASE_URL")
	apply := flag.Bool("apply", false, "write resolved rows into PostgreSQL oracle_glosses")
	flag.Parse()

	if *shuowenPath == "" || *kangxiPath == "" || *unihanPath == "" {
		return errors.New("--shuowen, --kangxi, and --unihan are required")
	}
	sw, swVar, err := loadShuowen(*shuowenPath)
	if err != nil {
		return fmt.Errorf("load shuowen: %w", err)
	}
	if *shuowenDir != "" {
		if err := mergeShuowenDir(*shuowenDir, sw, swVar); err != nil {
			return fmt.Errorf("merge shuowen-dir: %w", err)
		}
	}
	kx, err := loadKangxi(*kangxiPath)
	if err != nil {
		return fmt.Errorf("load kangxi: %w", err)
	}
	u, err := loadUnihan(*unihanPath)
	if err != nil {
		return fmt.Errorf("load unihan: %w", err)
	}
	fmt.Printf("loaded sources: shuowen=%d (variants=%d), kangxi=%d, unihan_def=%d\n", len(sw), len(swVar), len(kx), len(u.def))

	var targetChars []string
	if *charsFile != "" && !*apply {
		targetChars, err = readCharsFromFile(*charsFile)
		if err != nil {
			return err
		}
	} else {
		if *envPath != "" {
			if err := godotenv.Load(*envPath); err != nil {
				return errors.New("unable to load configured environment file")
			}
		}
		dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
		if dbURL == "" {
			return errors.New("DATABASE_URL required (or use --chars-file for offline preview)")
		}
		db, err := app.OpenDB(config.DBConfig{Type: "postgres", URL: dbURL})
		if err != nil {
			return errors.New("PostgreSQL connection failed")
		}
		sqldb, err := db.DB()
		if err != nil {
			return err
		}
		defer sqldb.Close()

		var rawTerms []string
		err = db.WithContext(context.Background()).Raw(`
SELECT DISTINCT term FROM (
  SELECT term FROM oracle_reference_terms
  UNION
  SELECT display AS term FROM oracle_entries WHERE status IN ('editorial_reference','dataset_reference')
) t ORDER BY term
`).Scan(&rawTerms).Error
		if err != nil {
			return fmt.Errorf("query target chars: %w", err)
		}
		for _, term := range rawTerms {
			if isSingleCJK(term) {
				targetChars = append(targetChars, term)
			}
		}

		if *apply {
			if err := migrations.RunOracleGlossesMigration(db); err != nil {
				return fmt.Errorf("migrate oracle_glosses: %w", err)
			}
			rows, counts, missing := buildRows(targetChars, sw, swVar, kx, u)
			fmt.Printf("resolved %d/%d chars (shuowen=%d [apache=%d kangxi_quote=%d] kangxi=%d unihan=%d missing=%d)\n",
				len(rows), len(targetChars), counts["shuowen"], counts["shuowen_apache"], counts["shuowen_kangxi"], counts["kangxi"], counts["unihan"], len(missing))
			tx := db.Begin()
			if tx.Error != nil {
				return tx.Error
			}
			if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).CreateInBatches(rows, 200).Error; err != nil {
				tx.Rollback()
				return fmt.Errorf("upsert oracle_glosses: %w", err)
			}
			if err := tx.Commit().Error; err != nil {
				return err
			}
			fmt.Printf("committed %d oracle_glosses rows\n", len(rows))
			return nil
		}
	}

	rows, counts, missing := buildRows(targetChars, sw, swVar, kx, u)
	fmt.Printf("preview: resolved %d/%d chars (shuowen=%d [apache=%d kangxi_quote=%d] kangxi=%d unihan=%d missing=%d)\n",
		len(rows), len(targetChars), counts["shuowen"], counts["shuowen_apache"], counts["shuowen_kangxi"], counts["kangxi"], counts["unihan"], len(missing))
	for _, probe := range []string{"其", "于", "年", "亡", "尤", "㞢", "上", "下", "戎", "毓"} {
		for _, r := range rows {
			if r.Char == probe {
				fmt.Printf("  [%s/%s] %s (%s%s): %s\n", r.Source, r.License, r.Char, r.Pinyin, map[bool]string{true: " →" + r.VariantOf, false: ""}[r.VariantOf != ""], r.Gloss)
			}
		}
	}
	fmt.Println("preview only: no PostgreSQL writes")
	return nil
}

func buildRows(chars []string, sw map[string]shuowenItem, swVar map[string]string, kx map[string]string, u unihanData) ([]glossRow, map[string]int, []string) {
	rows := make([]glossRow, 0, len(chars))
	counts := map[string]int{"shuowen": 0, "shuowen_apache": 0, "shuowen_kangxi": 0, "kangxi": 0, "unihan": 0}
	var missing []string
	for _, ch := range chars {
		row, ok := resolveChar(ch, sw, swVar, kx, u)
		if !ok {
			missing = append(missing, ch)
			continue
		}
		rows = append(rows, row)
		counts[row.Source]++
		if row.Source == "shuowen" {
			if row.License == "Apache-2.0" {
				counts["shuowen_apache"]++
			} else {
				counts["shuowen_kangxi"]++
			}
		}
	}
	return rows, counts, missing
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
