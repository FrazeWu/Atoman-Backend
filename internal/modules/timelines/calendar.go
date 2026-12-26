package timelines

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	histtl "atoman/internal/timeline"
)

var (
	errInvalidURL      = errors.New("链接仅支持 http/https 或站内相对路径")
	errInvalidCalendar = errors.New("自定义历法配置无效")
)

type CalendarEra struct {
	Name      string `json:"name"`
	Abbr      string `json:"abbr,omitempty"`
	StartYear *int   `json:"start_year,omitempty"`
	EndYear   *int   `json:"end_year,omitempty"`
	Reverse   bool   `json:"reverse,omitempty"`
}

type CalendarMonth struct {
	Name string `json:"name"`
	Days int    `json:"days"`
}

type CalendarLeapMonth struct {
	Name            string `json:"name"`
	AfterMonthIndex int    `json:"after_month_index"`
	Days            int    `json:"days"`
}

type CalendarLeapRule struct {
	Type             string `json:"type"` // none | every_n | gregorian | list
	Interval         int    `json:"interval,omitempty"`
	Offset           int    `json:"offset,omitempty"`
	Years            []int  `json:"years,omitempty"`
	TargetMonthIndex int    `json:"target_month_index,omitempty"`
	ExtraDays        int    `json:"extra_days,omitempty"`
	UseLeapMonth     bool   `json:"use_leap_month,omitempty"`
}

type CalendarConfig struct {
	Name               string             `json:"name,omitempty"`
	HasYearZero        bool               `json:"has_year_zero,omitempty"`
	EpochGregorianYear *int               `json:"epoch_gregorian_year,omitempty"`
	Eras               []CalendarEra      `json:"eras,omitempty"`
	Months             []CalendarMonth    `json:"months,omitempty"`
	LeapMonth          *CalendarLeapMonth `json:"leap_month,omitempty"`
	LeapRule           CalendarLeapRule   `json:"leap_rule,omitempty"`
	Weekdays           []string           `json:"weekdays,omitempty"`
	WeekdayOffset      int                `json:"weekday_offset,omitempty"`
	HoursPerDay        int                `json:"hours_per_day,omitempty"`
	MinutesPerHour     int                `json:"minutes_per_hour,omitempty"`
	HourLabels         []string           `json:"hour_labels,omitempty"`
	DisplayTemplate    string             `json:"display_template,omitempty"`
	ShortTemplate      string             `json:"short_template,omitempty"`
}

type TimePoint struct {
	Year      *int    `json:"year,omitempty"`
	Month     *int    `json:"month,omitempty"`  // 1-indexed
	Day       *int    `json:"day,omitempty"`    // 1-indexed
	Hour      *int    `json:"hour,omitempty"`   // 0-indexed
	Minute    *int    `json:"minute,omitempty"` // 0-indexed
	Second    *int    `json:"second,omitempty"` // 0-indexed
	Season    string  `json:"season,omitempty"`
	Circa     bool    `json:"circa,omitempty"`
	Precision string  `json:"precision,omitempty"` // year | season | month | day | hour | minute | second | seq
	Seq       *float64 `json:"seq,omitempty"`
	Label     string  `json:"label,omitempty"`
	FuzzyMin  string  `json:"fuzzy_min,omitempty"`
	FuzzyMax  string  `json:"fuzzy_max,omitempty"`
}

func DefaultCustomCalendar() CalendarConfig {
	months := make([]CalendarMonth, 0, 12)
	for i := 1; i <= 12; i++ {
		months = append(months, CalendarMonth{
			Name: fmt.Sprintf("%d月", i),
			Days: 30,
		})
	}
	negEnd := -1
	posStart := 1
	return CalendarConfig{
		Name:        "自定义历法",
		HasYearZero: false,
		Eras: []CalendarEra{
			{Name: "纪元前", Abbr: "前", EndYear: &negEnd, Reverse: true},
			{Name: "纪元", Abbr: "纪", StartYear: &posStart, Reverse: false},
		},
		Months: months,
		LeapRule: CalendarLeapRule{
			Type: "none",
		},
		Weekdays:        []string{"日一", "日二", "日三", "日四", "日五", "日六", "日七"},
		HoursPerDay:     24,
		MinutesPerHour:  60,
		DisplayTemplate: "{era} {year}年 {monthName}{day}日",
		ShortTemplate:   "{era}{year}年",
	}
}

func DefaultGregorianCalendar() CalendarConfig {
	return CalendarConfig{
		Name:        "公历",
		HasYearZero: false,
		Months: []CalendarMonth{
			{Name: "1月", Days: 31},
			{Name: "2月", Days: 28},
			{Name: "3月", Days: 31},
			{Name: "4月", Days: 30},
			{Name: "5月", Days: 31},
			{Name: "6月", Days: 30},
			{Name: "7月", Days: 31},
			{Name: "8月", Days: 31},
			{Name: "9月", Days: 30},
			{Name: "10月", Days: 31},
			{Name: "11月", Days: 30},
			{Name: "12月", Days: 31},
		},
		LeapRule: CalendarLeapRule{
			Type:             "gregorian",
			TargetMonthIndex: 1,
			ExtraDays:        1,
		},
		Weekdays:       []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"},
		HoursPerDay:    24,
		MinutesPerHour: 60,
	}
}

func ParseCalendarConfig(axisMode string, raw json.RawMessage) (CalendarConfig, error) {
	if axisMode == AxisGregorian || axisMode == AxisDatetime {
		return DefaultGregorianCalendar(), nil
	}
	if axisMode == AxisSequence {
		return CalendarConfig{}, nil
	}
	if len(raw) == 0 || string(raw) == "{}" || string(raw) == "null" {
		return DefaultCustomCalendar(), nil
	}
	var cfg CalendarConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, fmt.Errorf("%w: %v", errInvalidCalendar, err)
	}
	if err := ValidateCalendarConfig(&cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func ValidateCalendarConfig(cfg *CalendarConfig) error {
	if len(cfg.Months) == 0 {
		cfg.Months = DefaultCustomCalendar().Months
	}
	if len(cfg.Months) > 64 {
		return fmt.Errorf("%w: 月份数量不能超过 64", errInvalidCalendar)
	}
	for i := range cfg.Months {
		cfg.Months[i].Name = strings.TrimSpace(cfg.Months[i].Name)
		if cfg.Months[i].Name == "" {
			cfg.Months[i].Name = fmt.Sprintf("%d月", i+1)
		}
		if cfg.Months[i].Days < 1 || cfg.Months[i].Days > 1000 {
			return fmt.Errorf("%w: 每月天数须在 1–1000 之间", errInvalidCalendar)
		}
	}
	if len(cfg.Eras) > 128 {
		return fmt.Errorf("%w: 纪元数量不能超过 128", errInvalidCalendar)
	}
	if len(cfg.Weekdays) > 32 {
		return fmt.Errorf("%w: 星期天数不能超过 32", errInvalidCalendar)
	}
	if cfg.HoursPerDay <= 0 {
		cfg.HoursPerDay = 24
	}
	if cfg.HoursPerDay > 100 {
		return fmt.Errorf("%w: 每日时数须在 1–100 之间", errInvalidCalendar)
	}
	if cfg.MinutesPerHour <= 0 {
		cfg.MinutesPerHour = 60
	}
	if cfg.MinutesPerHour > 240 {
		return fmt.Errorf("%w: 每小时分钟数须在 1–240 之间", errInvalidCalendar)
	}
	if cfg.LeapMonth != nil {
		if cfg.LeapMonth.Days < 1 || cfg.LeapMonth.Days > 1000 {
			return fmt.Errorf("%w: 闰月天数须在 1–1000 之间", errInvalidCalendar)
		}
		if cfg.LeapMonth.AfterMonthIndex < -1 || cfg.LeapMonth.AfterMonthIndex >= len(cfg.Months) {
			cfg.LeapMonth.AfterMonthIndex = len(cfg.Months) - 1
		}
	}
	switch cfg.LeapRule.Type {
	case "", "none":
		cfg.LeapRule.Type = "none"
	case "every_n":
		if cfg.LeapRule.Interval <= 0 {
			return fmt.Errorf("%w: every_n 闰年间隔必须大于 0", errInvalidCalendar)
		}
		if cfg.LeapRule.ExtraDays == 0 && !cfg.LeapRule.UseLeapMonth {
			cfg.LeapRule.ExtraDays = 1
		}
	case "gregorian":
		if cfg.LeapRule.ExtraDays == 0 && !cfg.LeapRule.UseLeapMonth {
			cfg.LeapRule.ExtraDays = 1
		}
	case "list":
		if cfg.LeapRule.ExtraDays == 0 && !cfg.LeapRule.UseLeapMonth {
			cfg.LeapRule.ExtraDays = 1
		}
	default:
		return fmt.Errorf("%w: 不支持的闰年规则 %s", errInvalidCalendar, cfg.LeapRule.Type)
	}
	if cfg.LeapRule.TargetMonthIndex < 0 || cfg.LeapRule.TargetMonthIndex >= len(cfg.Months) {
		cfg.LeapRule.TargetMonthIndex = 0
	}
	return nil
}

func (c CalendarConfig) yearToAstro(year int) int {
	if c.HasYearZero || year > 0 {
		return year
	}
	return year + 1
}

func (c CalendarConfig) IsLeapYear(year int) bool {
	astro := c.yearToAstro(year)
	switch c.LeapRule.Type {
	case "every_n":
		if c.LeapRule.Interval <= 0 {
			return false
		}
		rem := (astro - c.LeapRule.Offset) % c.LeapRule.Interval
		return rem == 0
	case "gregorian":
		if astro%400 == 0 {
			return true
		}
		if astro%100 == 0 {
			return false
		}
		return astro%4 == 0
	case "list":
		for _, y := range c.LeapRule.Years {
			if y == year {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func (c CalendarConfig) MonthsForYear(year int) []CalendarMonth {
	base := c.Months
	if len(base) == 0 {
		base = DefaultCustomCalendar().Months
	}
	isLeap := c.IsLeapYear(year)
	out := make([]CalendarMonth, 0, len(base)+1)
	for i, m := range base {
		days := m.Days
		if isLeap && !c.LeapRule.UseLeapMonth && i == c.LeapRule.TargetMonthIndex {
			days += c.LeapRule.ExtraDays
		}
		out = append(out, CalendarMonth{Name: m.Name, Days: days})
		if isLeap && c.LeapRule.UseLeapMonth && c.LeapMonth != nil && i == c.LeapMonth.AfterMonthIndex {
			name := strings.TrimSpace(c.LeapMonth.Name)
			if name == "" {
				name = "闰月"
			}
			out = append(out, CalendarMonth{Name: name, Days: c.LeapMonth.Days})
		}
	}
	return out
}

func (c CalendarConfig) DaysInYear(year int) int {
	total := 0
	for _, m := range c.MonthsForYear(year) {
		total += m.Days
	}
	return total
}

func (c CalendarConfig) baseDaysPerYear() int {
	total := 0
	for _, m := range c.Months {
		total += m.Days
	}
	if total <= 0 {
		return 360
	}
	return total
}

func (c CalendarConfig) resolveEra(year int) (eraName string, displayYear int) {
	for _, era := range c.Eras {
		if era.StartYear != nil && year < *era.StartYear {
			continue
		}
		if era.EndYear != nil && year > *era.EndYear {
			continue
		}
		dy := year
		if era.Reverse {
			if era.EndYear != nil {
				dy = (*era.EndYear - year) + 1
			} else {
				dy = int(math.Abs(float64(year)))
			}
		} else if era.StartYear != nil {
			dy = (year - *era.StartYear) + 1
		}
		name := strings.TrimSpace(era.Name)
		if name == "" {
			name = strings.TrimSpace(era.Abbr)
		}
		return name, dy
	}
	if year < 0 {
		return "前", -year
	}
	return "", year
}

func (c CalendarConfig) dayIndex(tp TimePoint) (int64, bool) {
	if tp.Year == nil {
		return 0, false
	}
	year := *tp.Year
	if !c.HasYearZero && year == 0 {
		return 0, false
	}
	astro := c.yearToAstro(year)
	var days int64
	if math.Abs(float64(astro)) <= 10000 {
		if astro >= 0 {
			for y := 0; y < astro; y++ {
				ry := y
				if !c.HasYearZero && y <= 0 {
					ry = y - 1
				}
				days += int64(c.DaysInYear(ry))
			}
		} else {
			for y := astro; y < 0; y++ {
				ry := y
				if !c.HasYearZero && y <= 0 {
					ry = y - 1
				}
				days -= int64(c.DaysInYear(ry))
			}
		}
	} else {
		// Safe fast approximation for extreme cosmic years
		avg := float64(c.baseDaysPerYear())
		if c.LeapRule.Type == "gregorian" {
			avg += float64(c.LeapRule.ExtraDays) * 97.0 / 400.0
		} else if c.LeapRule.Type == "every_n" && c.LeapRule.Interval > 0 {
			extra := float64(c.LeapRule.ExtraDays)
			if c.LeapRule.UseLeapMonth && c.LeapMonth != nil {
				extra = float64(c.LeapMonth.Days)
			}
			avg += extra / float64(c.LeapRule.Interval)
		}
		days = int64(math.Round(float64(astro) * avg))
	}
	months := c.MonthsForYear(year)
	mIdx := 0
	if tp.Month != nil && *tp.Month >= 1 {
		mIdx = *tp.Month - 1
		if mIdx >= len(months) {
			mIdx = len(months) - 1
		}
	}
	for i := 0; i < mIdx; i++ {
		days += int64(months[i].Days)
	}
	d := 1
	if tp.Day != nil && *tp.Day >= 1 {
		d = *tp.Day
		if d > months[mIdx].Days {
			d = months[mIdx].Days
		}
	}
	days += int64(d - 1)
	return days, true
}

func (c CalendarConfig) WeekdayLabel(tp TimePoint) string {
	if len(c.Weekdays) == 0 || tp.Month == nil || tp.Day == nil {
		return ""
	}
	di, ok := c.dayIndex(tp)
	if !ok {
		return ""
	}
	n := int64(len(c.Weekdays))
	idx := ((di + int64(c.WeekdayOffset)) % n + n) % n
	return c.Weekdays[idx]
}

// ComputeSortKey converts any TimePoint into a strictly monotonic float64 sort key.
func ComputeSortKey(axisMode string, cfg CalendarConfig, raw json.RawMessage) *float64 {
	if len(raw) == 0 || string(raw) == "{}" || string(raw) == "null" {
		return nil
	}
	var tp TimePoint
	if err := json.Unmarshal(raw, &tp); err != nil {
		return nil
	}
	if axisMode == AxisSequence {
		if tp.Seq == nil {
			return nil
		}
		v := *tp.Seq
		return &v
	}
	if tp.Year == nil {
		if tp.Seq != nil {
			v := *tp.Seq
			return &v
		}
		return nil
	}
	year := *tp.Year
	if !cfg.HasYearZero && year == 0 {
		return nil
	}
	astro := float64(cfg.yearToAstro(year))
	months := cfg.MonthsForYear(year)
	monthFrac := 0.0
	if tp.Month != nil && *tp.Month >= 1 {
		mIdx := *tp.Month - 1
		if mIdx >= len(months) {
			mIdx = len(months) - 1
		}
		monthFrac = float64(mIdx) / float64(maxInt(len(months), 1))
		if tp.Day != nil && *tp.Day >= 1 {
			d := float64(*tp.Day - 1)
			monthFrac += (d / float64(maxInt(months[mIdx].Days, 1))) / float64(maxInt(len(months), 1))
		}
	} else if tp.Season != "" {
		switch strings.ToLower(strings.TrimSpace(tp.Season)) {
		case "spring", "春":
			monthFrac = 0.15
		case "summer", "夏":
			monthFrac = 0.40
		case "autumn", "fall", "秋":
			monthFrac = 0.65
		case "winter", "冬":
			monthFrac = 0.90
		}
	}
	dayFrac := 0.0
	hPer := float64(maxInt(cfg.HoursPerDay, 24))
	mPer := float64(maxInt(cfg.MinutesPerHour, 60))
	if tp.Hour != nil && *tp.Hour >= 0 {
		dayFrac += float64(*tp.Hour) / hPer
	}
	if tp.Minute != nil && *tp.Minute >= 0 {
		dayFrac += float64(*tp.Minute) / (hPer * mPer)
	}
	if tp.Second != nil && *tp.Second >= 0 {
		dayFrac += float64(*tp.Second) / (hPer * mPer * 60.0)
	}
	key := astro + monthFrac + (dayFrac / float64(maxInt(cfg.baseDaysPerYear(), 360)))
	return &key
}

func FormatPoint(axisMode string, cfg CalendarConfig, raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "{}" || string(raw) == "null" {
		return ""
	}
	var tp TimePoint
	if err := json.Unmarshal(raw, &tp); err != nil {
		return ""
	}
	if axisMode == AxisSequence {
		if strings.TrimSpace(tp.Label) != "" {
			return strings.TrimSpace(tp.Label)
		}
		if tp.Seq != nil {
			if math.Floor(*tp.Seq) == *tp.Seq {
				return fmt.Sprintf("第 %d 步", int(*tp.Seq))
			}
			return fmt.Sprintf("步骤 %.1f", *tp.Seq)
		}
		return ""
	}
	if tp.Year == nil {
		return strings.TrimSpace(tp.Label)
	}
	year := *tp.Year
	circaPrefix := ""
	if tp.Circa {
		circaPrefix = "约 "
	}

	if axisMode == AxisCustom {
		eraName, displayYear := cfg.resolveEra(year)
		months := cfg.MonthsForYear(year)
		monthName := ""
		monthNum := ""
		if tp.Month != nil && *tp.Month >= 1 {
			mIdx := *tp.Month - 1
			if mIdx >= len(months) {
				mIdx = len(months) - 1
			}
			monthName = months[mIdx].Name
			monthNum = fmt.Sprintf("%d", *tp.Month)
		}
		dayNum := ""
		if tp.Day != nil && *tp.Day >= 1 {
			dayNum = fmt.Sprintf("%d", *tp.Day)
		}
		hourStr := ""
		if tp.Hour != nil && *tp.Hour >= 0 {
			if len(cfg.HourLabels) > *tp.Hour {
				hourStr = cfg.HourLabels[*tp.Hour]
			} else {
				hourStr = fmt.Sprintf("%02d", *tp.Hour)
			}
		}
		minStr := ""
		if tp.Minute != nil && *tp.Minute >= 0 {
			minStr = fmt.Sprintf("%02d", *tp.Minute)
		}
		secStr := ""
		if tp.Second != nil && *tp.Second >= 0 {
			secStr = fmt.Sprintf("%02d", *tp.Second)
		}
		tpl := strings.TrimSpace(cfg.DisplayTemplate)
		if tpl == "" {
			tpl = "{era}{year}年 {monthName}{day}日"
		}
		if tp.Month == nil && tp.Day == nil && strings.TrimSpace(cfg.ShortTemplate) != "" {
			tpl = cfg.ShortTemplate
		}
		out := tpl
		out = strings.ReplaceAll(out, "{era}", eraName)
		out = strings.ReplaceAll(out, "{year}", fmt.Sprintf("%d", displayYear))
		out = strings.ReplaceAll(out, "{monthName}", monthName)
		out = strings.ReplaceAll(out, "{month}", monthNum)
		out = strings.ReplaceAll(out, "{day}", dayNum)
		out = strings.ReplaceAll(out, "{hour}", hourStr)
		out = strings.ReplaceAll(out, "{minute}", minStr)
		out = strings.ReplaceAll(out, "{second}", secStr)
		if tp.Hour == nil {
			out = strings.ReplaceAll(out, " :", "")
			out = strings.ReplaceAll(out, ":", "")
		} else if tp.Minute == nil {
			out = strings.TrimSuffix(strings.TrimSpace(out), ":")
		}
		out = strings.TrimSpace(strings.Join(strings.Fields(out), " "))
		return circaPrefix + out
	}

	// Gregorian or Datetime
	var b strings.Builder
	b.WriteString(circaPrefix)
	if year < 0 {
		fmt.Fprintf(&b, "公元前 %d 年", -year)
	} else {
		fmt.Fprintf(&b, "%d年", year)
	}
	if tp.Month != nil && *tp.Month >= 1 && *tp.Month <= 12 {
		fmt.Fprintf(&b, "%d月", *tp.Month)
		if tp.Day != nil && *tp.Day >= 1 && *tp.Day <= 31 {
			fmt.Fprintf(&b, "%d日", *tp.Day)
		}
	} else if s := seasonCN(tp.Season); s != "" {
		b.WriteString(s)
	}
	if axisMode == AxisDatetime && tp.Hour != nil && *tp.Hour >= 0 {
		min := 0
		if tp.Minute != nil && *tp.Minute >= 0 {
			min = *tp.Minute
		}
		fmt.Fprintf(&b, " %02d:%02d", *tp.Hour, min)
		if tp.Second != nil && *tp.Second >= 0 {
			fmt.Fprintf(&b, ":%02d", *tp.Second)
		}
	}
	return b.String()
}

func FormatChineseLabel(axisMode, secondaryCalendar string, cfg CalendarConfig, raw json.RawMessage) string {
	if secondaryCalendar != SecondaryChinese || axisMode == AxisSequence {
		return ""
	}
	if len(raw) == 0 || string(raw) == "{}" || string(raw) == "null" {
		return ""
	}
	var tp TimePoint
	if err := json.Unmarshal(raw, &tp); err != nil || tp.Year == nil {
		return ""
	}
	gregorianYear := *tp.Year
	if axisMode == AxisCustom {
		if cfg.EpochGregorianYear == nil {
			return ""
		}
		gregorianYear = *cfg.EpochGregorianYear + cfg.yearToAstro(*tp.Year)
		if gregorianYear <= 0 {
			gregorianYear--
		}
	}
	if gregorianYear == 0 {
		return ""
	}
	info := histtl.LookupYearRegnalInfo(gregorianYear)
	parts := make([]string, 0, 2)
	if len(info.Matches) > 0 {
		parts = append(parts, info.Matches[0].Label)
	}
	if info.GanZhi != "" {
		parts = append(parts, info.GanZhi+"年")
	}
	return strings.Join(parts, " · ")
}

func EnrichNodeDisplay(board TimelineBoard, cfg CalendarConfig, node *TimelineBoardNode) {
	node.StartDisplay = FormatPoint(board.AxisMode, cfg, node.StartValue)
	node.EndDisplay = FormatPoint(board.AxisMode, cfg, node.EndValue)
	node.ChineseLabel = FormatChineseLabel(board.AxisMode, board.SecondaryCalendar, cfg, node.StartValue)
	if board.AxisMode == AxisCustom || board.AxisMode == AxisGregorian || board.AxisMode == AxisDatetime {
		var tp TimePoint
		if len(node.StartValue) > 0 && json.Unmarshal(node.StartValue, &tp) == nil {
			node.WeekdayLabel = cfg.WeekdayLabel(tp)
		}
	}
}

func seasonCN(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "spring", "春":
		return "春"
	case "summer", "夏":
		return "夏"
	case "autumn", "fall", "秋":
		return "秋"
	case "winter", "冬":
		return "冬"
	default:
		return ""
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
