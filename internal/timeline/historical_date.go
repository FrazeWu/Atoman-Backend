package timeline

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const sortKeyEpochOffset int64 = 1_000_000

// Fixed historical event primary categories (locked by product design).
const (
	CategoryPolitics  = "politics"
	CategoryMilitary  = "military"
	CategoryDiplomacy = "diplomacy"
	CategoryEconomy   = "economy"
	CategoryCulture   = "culture"
	CategoryScience   = "science"
	CategorySociety   = "society"
	CategoryDisaster  = "disaster"
)

type CategoryOption struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Color string `json:"color"`
}

var FixedCategories = []CategoryOption{
	{Key: CategoryPolitics, Label: "政治制度", Color: "#5b4b8a"},
	{Key: CategoryMilitary, Label: "军事战争", Color: "#a64438"},
	{Key: CategoryDiplomacy, Label: "外交会盟", Color: "#b4842a"},
	{Key: CategoryEconomy, Label: "经济水利", Color: "#2f7671"},
	{Key: CategoryCulture, Label: "文化思想", Color: "#7a3e65"},
	{Key: CategoryScience, Label: "科技历法", Color: "#2b5b84"},
	{Key: CategorySociety, Label: "社会迁徙", Color: "#52637a"},
	{Key: CategoryDisaster, Label: "自然灾异", Color: "#64748b"},
}

var legacyCategoryAliases = map[string]string{
	"":         CategoryPolitics,
	"政治":       CategoryPolitics,
	"政治制度":     CategoryPolitics,
	"制度":       CategoryPolitics,
	"军事":       CategoryMilitary,
	"军事战争":     CategoryMilitary,
	"战争":       CategoryMilitary,
	"外交":       CategoryDiplomacy,
	"外交会盟":     CategoryDiplomacy,
	"会盟":       CategoryDiplomacy,
	"经济":       CategoryEconomy,
	"经济水利":     CategoryEconomy,
	"文化":       CategoryCulture,
	"文化思想":     CategoryCulture,
	"思想":       CategoryCulture,
	"科技":       CategoryScience,
	"科技历法":     CategoryScience,
	"历法":       CategoryScience,
	"社会":       CategorySociety,
	"社会迁徙":     CategorySociety,
	"自然":       CategoryDisaster,
	"自然灾异":     CategoryDisaster,
	"灾异":       CategoryDisaster,
	"历史":       CategoryPolitics,
	"history":  CategoryPolitics,
}

func NormalizeCategory(raw string) (string, bool) {
	trimmed := strings.TrimSpace(strings.ToLower(raw))
	for _, c := range FixedCategories {
		if trimmed == c.Key || strings.TrimSpace(raw) == c.Label {
			return c.Key, true
		}
	}
	if mapped, ok := legacyCategoryAliases[trimmed]; ok {
		return mapped, true
	}
	if mapped, ok := legacyCategoryAliases[strings.TrimSpace(raw)]; ok {
		return mapped, true
	}
	return "", false
}

func CategoryLabel(key string) string {
	for _, c := range FixedCategories {
		if c.Key == key {
			return c.Label
		}
	}
	return key
}

var ValidSeasons = map[string]string{
	"":       "",
	"spring": "春",
	"summer": "夏",
	"autumn": "秋",
	"winter": "冬",
	"春":      "春",
	"夏":      "夏",
	"秋":      "秋",
	"冬":      "冬",
}

func NormalizeSeason(raw string) (string, bool) {
	trimmed := strings.TrimSpace(strings.ToLower(raw))
	switch trimmed {
	case "", "none":
		return "", true
	case "spring", "春":
		return "spring", true
	case "summer", "夏":
		return "summer", true
	case "autumn", "fall", "秋":
		return "autumn", true
	case "winter", "冬":
		return "winter", true
	default:
		return "", false
	}
}

var ValidPrecisions = map[string]bool{
	"century":  true,
	"decade":   true,
	"year":     true,
	"season":   true,
	"month":    true,
	"day":      true,
	"datetime": true,
}

type HistoricalDate struct {
	Year         int    `json:"year"`
	Month        *int   `json:"month,omitempty"`
	Day          *int   `json:"day,omitempty"`
	Season       string `json:"season,omitempty"`
	Precision    string `json:"precision,omitempty"`
	Circa        bool   `json:"circa,omitempty"`
	CalendarText string `json:"calendar_text,omitempty"`
}

func (d *HistoricalDate) Normalize() error {
	if d.Year == 0 {
		return errors.New("year cannot be 0 (historical calendar goes from -1 to 1)")
	}
	if d.Year < -999999 || d.Year > 999999 {
		return errors.New("year out of supported range")
	}
	season, ok := NormalizeSeason(d.Season)
	if !ok {
		return fmt.Errorf("invalid season %q", d.Season)
	}
	d.Season = season
	d.CalendarText = strings.TrimSpace(d.CalendarText)

	if d.Month != nil {
		if *d.Month < 1 || *d.Month > 12 {
			return fmt.Errorf("month must be 1..12, got %d", *d.Month)
		}
	}
	if d.Day != nil {
		if d.Month == nil {
			return errors.New("day requires month to be specified")
		}
		if *d.Day < 1 || *d.Day > 31 {
			return fmt.Errorf("day must be 1..31, got %d", *d.Day)
		}
	}

	prec := strings.TrimSpace(strings.ToLower(d.Precision))
	if prec == "" {
		switch {
		case d.Day != nil:
			prec = "day"
		case d.Month != nil:
			prec = "month"
		case d.Season != "":
			prec = "season"
		default:
			prec = "year"
		}
	}
	if !ValidPrecisions[prec] {
		return fmt.Errorf("invalid precision %q", d.Precision)
	}
	d.Precision = prec
	return nil
}

// YearToAstro maps historical non-zero year (...,-2,-1,1,2,...) to continuous astronomical year (...,-1,0,1,2,...).
func YearToAstro(year int) int64 {
	if year < 0 {
		return int64(year + 1)
	}
	return int64(year)
}

// YearsBetween computes exact elapsed years between two non-zero historical years (compensating no year 0).
func YearsBetween(fromYear, toYear int) int {
	if fromYear == 0 || toYear == 0 {
		return 0
	}
	return int(YearToAstro(toYear) - YearToAstro(fromYear))
}

// AgeAtYear computes historical age in a given year (0-based or >=0 valid while alive).
func AgeAtYear(birthYear int, targetYear int) (int, bool) {
	if birthYear == 0 || targetYear == 0 {
		return 0, false
	}
	age := YearsBetween(birthYear, targetYear)
	if age < 0 {
		return 0, false
	}
	return age, true
}

func ComputeSortKey(d HistoricalDate) int64 {
	if d.Year == 0 {
		return 0
	}
	astro := YearToAstro(d.Year)
	sub := int64(0)
	if d.Month != nil && *d.Month >= 1 && *d.Month <= 12 {
		sub += int64(*d.Month) * 1000
		if d.Day != nil && *d.Day >= 1 && *d.Day <= 31 {
			sub += int64(*d.Day) * 10
		}
	} else {
		switch d.Season {
		case "spring":
			sub += 2500
		case "summer":
			sub += 5500
		case "autumn":
			sub += 8500
		case "winter":
			sub += 11500
		}
	}
	return (astro+sortKeyEpochOffset)*1_000_000 + sub
}

func YearRangeToSortKeys(yearStart, yearEnd *int) (*int64, *int64) {
	var minKey, maxKey *int64
	if yearStart != nil && *yearStart != 0 {
		v := (YearToAstro(*yearStart) + sortKeyEpochOffset) * 1_000_000
		minKey = &v
	}
	if yearEnd != nil && *yearEnd != 0 {
		v := (YearToAstro(*yearEnd)+sortKeyEpochOffset)*1_000_000 + 999_999
		maxKey = &v
	}
	return minKey, maxKey
}

func (d HistoricalDate) ToLegacyTime() time.Time {
	m := 1
	day := 1
	if d.Month != nil && *d.Month >= 1 && *d.Month <= 12 {
		m = *d.Month
	} else {
		switch d.Season {
		case "spring":
			m = 3
		case "summer":
			m = 6
		case "autumn":
			m = 9
		case "winter":
			m = 12
		}
	}
	if d.Day != nil && *d.Day >= 1 && *d.Day <= 31 {
		day = *d.Day
	}
	t := time.Date(d.Year, time.Month(m), day, 0, 0, 0, 0, time.UTC)
	if int(t.Month()) != m {
		t = time.Date(d.Year, time.Month(m), 1, 0, 0, 0, 0, time.UTC)
	}
	return t
}

func HistoricalDateFromLegacyString(raw string) (HistoricalDate, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return HistoricalDate{}, errors.New("empty date string")
	}
	isBCE := strings.HasPrefix(trimmed, "-") || strings.HasPrefix(strings.ToUpper(trimmed), "BCE")
	work := trimmed
	if isBCE {
		work = strings.TrimSpace(strings.TrimPrefix(work, "-"))
		work = strings.TrimSpace(strings.TrimPrefix(strings.ToUpper(work), "BCE"))
	}
	if idx := strings.IndexAny(work, "T "); idx > 0 {
		work = work[:idx]
	}
	var parts []string
	if strings.Contains(work, "/") {
		parts = strings.Split(work, "/")
	} else if strings.HasSuffix(work, "---") && len(work) > 3 {
		prefix := strings.TrimSuffix(work, "---")
		parts = append(strings.Split(prefix, "-"), "--")
	} else {
		parts = strings.Split(work, "-")
	}
	yearVal, err := strconvAtoiSafe(parts[0])
	if err != nil || yearVal == 0 {
		parsed, pErr := ParseDateTime(raw)
		if pErr != nil {
			return HistoricalDate{}, pErr
		}
		y := parsed.Year()
		if y == 0 {
			return HistoricalDate{}, errors.New("year cannot be 0")
		}
		m := int(parsed.Month())
		day := parsed.Day()
		out := HistoricalDate{Year: y, Month: &m, Day: &day, Precision: "day"}
		_ = out.Normalize()
		return out, nil
	}
	if isBCE {
		yearVal = -yearVal
	}
	hd := HistoricalDate{Year: yearVal, Precision: "year"}
	if len(parts) >= 2 && parts[1] != "" && parts[1] != "--" && parts[1] != "00" {
		if m, mErr := strconvAtoiSafe(parts[1]); mErr == nil && m >= 1 && m <= 12 {
			hd.Month = &m
			hd.Precision = "month"
		} else {
			return HistoricalDate{}, fmt.Errorf("invalid month %q", parts[1])
		}
	}
	if len(parts) >= 3 && parts[2] != "" && parts[2] != "--" && parts[2] != "00" {
		if day, dErr := strconvAtoiSafe(parts[2]); dErr == nil && day >= 1 && day <= 31 {
			hd.Day = &day
			hd.Precision = "day"
		} else {
			return HistoricalDate{}, fmt.Errorf("invalid day %q", parts[2])
		}
	}
	if err := hd.Normalize(); err != nil {
		return HistoricalDate{}, err
	}
	return hd, nil
}

func strconvAtoiSafe(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("empty integer")
	}
	var res int
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("invalid integer %q", raw)
		}
		res = res*10 + int(r-'0')
	}
	return res, nil
}

func FormatYearCN(year int) string {
	if year < 0 {
		return fmt.Sprintf("前 %d 年", -year)
	}
	return fmt.Sprintf("%d 年", year)
}

func FormatHistoricalDateCN(d HistoricalDate) string {
	if d.Year == 0 {
		return ""
	}
	prefix := ""
	if d.Circa {
		prefix = "约"
	}
	var b strings.Builder
	b.WriteString(prefix)
	b.WriteString(FormatYearCN(d.Year))
	if d.Season != "" {
		b.WriteString(ValidSeasons[d.Season])
	}
	if d.Month != nil {
		fmt.Fprintf(&b, " %d 月", *d.Month)
		if d.Day != nil {
			fmt.Fprintf(&b, " %d 日", *d.Day)
		}
	}
	return strings.TrimSpace(b.String())
}
