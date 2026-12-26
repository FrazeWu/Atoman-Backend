package timeline

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var heavenlyStems = []string{"甲", "乙", "丙", "丁", "戊", "己", "庚", "辛", "壬", "癸"}
var earthlyBranches = []string{"子", "丑", "寅", "卯", "辰", "巳", "午", "未", "申", "酉", "戌", "亥"}

// GanZhi returns the 60-cycle Chinese Sexagenary year string (with accurate BCE no-year-0 offset).
func GanZhi(year int) string {
	if year == 0 {
		return ""
	}
	astro := YearToAstro(year)
	offset := astro - 4
	stemIdx := ((offset % 10) + 10) % 10
	branchIdx := ((offset % 12) + 12) % 12
	return heavenlyStems[stemIdx] + earthlyBranches[branchIdx]
}

type RegnalPeriod struct {
	Polity      string `json:"polity"`
	PolityType  string `json:"polity_type"`
	RulerOrEra  string `json:"ruler_or_era"`
	StartYear   int    `json:"start_year"`
	EndYear     int    `json:"end_year"`
	Aliases     []string `json:"aliases,omitempty"`
}

type RegnalMatch struct {
	Polity     string `json:"polity"`
	RulerOrEra string `json:"ruler_or_era"`
	RegnalYear int    `json:"regnal_year"`
	Label      string `json:"label"`
}

type EraConversionResult struct {
	Year      int           `json:"year"`
	YearLabel string        `json:"year_label"`
	GanZhi    string        `json:"ganzhi"`
	Matches   []RegnalMatch `json:"matches"`
	MatchedBy string        `json:"matched_by,omitempty"`
}

// Built-in Spring & Autumn / Warring States regnal table + key imperial reign eras.
var regnalCatalog = []RegnalPeriod{
	// 周王室
	{Polity: "周", PolityType: "royal", RulerOrEra: "周平王", StartYear: -770, EndYear: -720, Aliases: []string{"周平"}},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周桓王", StartYear: -719, EndYear: -697},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周庄王", StartYear: -696, EndYear: -682},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周釐王", StartYear: -681, EndYear: -677},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周惠王", StartYear: -676, EndYear: -652},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周襄王", StartYear: -651, EndYear: -619},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周顷王", StartYear: -618, EndYear: -613},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周匡王", StartYear: -612, EndYear: -607},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周定王", StartYear: -606, EndYear: -586},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周简王", StartYear: -585, EndYear: -572},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周灵王", StartYear: -571, EndYear: -545},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周景王", StartYear: -544, EndYear: -520},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周敬王", StartYear: -519, EndYear: -476},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周元王", StartYear: -475, EndYear: -469},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周贞定王", StartYear: -468, EndYear: -441},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周考王", StartYear: -440, EndYear: -426},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周威烈王", StartYear: -425, EndYear: -402},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周显王", StartYear: -368, EndYear: -321},
	{Polity: "周", PolityType: "royal", RulerOrEra: "周赧王", StartYear: -314, EndYear: -256},

	// 鲁（《春秋》纪年基准国）
	{Polity: "鲁", PolityType: "state", RulerOrEra: "鲁隐公", StartYear: -722, EndYear: -712},
	{Polity: "鲁", PolityType: "state", RulerOrEra: "鲁桓公", StartYear: -711, EndYear: -694},
	{Polity: "鲁", PolityType: "state", RulerOrEra: "鲁庄公", StartYear: -693, EndYear: -662},
	{Polity: "鲁", PolityType: "state", RulerOrEra: "鲁闵公", StartYear: -661, EndYear: -660},
	{Polity: "鲁", PolityType: "state", RulerOrEra: "鲁僖公", StartYear: -659, EndYear: -627, Aliases: []string{"鲁釐公"}},
	{Polity: "鲁", PolityType: "state", RulerOrEra: "鲁文公", StartYear: -626, EndYear: -609},
	{Polity: "鲁", PolityType: "state", RulerOrEra: "鲁宣公", StartYear: -608, EndYear: -591},
	{Polity: "鲁", PolityType: "state", RulerOrEra: "鲁成公", StartYear: -590, EndYear: -573},
	{Polity: "鲁", PolityType: "state", RulerOrEra: "鲁襄公", StartYear: -572, EndYear: -542},
	{Polity: "鲁", PolityType: "state", RulerOrEra: "鲁昭公", StartYear: -541, EndYear: -510},
	{Polity: "鲁", PolityType: "state", RulerOrEra: "鲁定公", StartYear: -509, EndYear: -495},
	{Polity: "鲁", PolityType: "state", RulerOrEra: "鲁哀公", StartYear: -494, EndYear: -468},
	{Polity: "鲁", PolityType: "state", RulerOrEra: "鲁悼公", StartYear: -467, EndYear: -437},

	// 晋
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋文侯", StartYear: -780, EndYear: -746},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋曲沃武公", StartYear: -678, EndYear: -677, Aliases: []string{"晋武公"}},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋献公", StartYear: -676, EndYear: -651},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋惠公", StartYear: -650, EndYear: -637},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋文公", StartYear: -636, EndYear: -628},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋襄公", StartYear: -627, EndYear: -621},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋灵公", StartYear: -620, EndYear: -607},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋成公", StartYear: -606, EndYear: -600},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋景公", StartYear: -599, EndYear: -581},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋厉公", StartYear: -580, EndYear: -573},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋悼公", StartYear: -572, EndYear: -558},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋平公", StartYear: -557, EndYear: -532},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋昭公", StartYear: -531, EndYear: -526},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋顷公", StartYear: -525, EndYear: -512},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋定公", StartYear: -511, EndYear: -475},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋出公", StartYear: -474, EndYear: -458},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋哀公", StartYear: -457, EndYear: -440},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋幽公", StartYear: -437, EndYear: -416},
	{Polity: "晋", PolityType: "state", RulerOrEra: "晋烈公", StartYear: -415, EndYear: -389},

	// 齐
	{Polity: "齐", PolityType: "state", RulerOrEra: "齐僖公", StartYear: -730, EndYear: -698},
	{Polity: "齐", PolityType: "state", RulerOrEra: "齐襄公", StartYear: -697, EndYear: -686},
	{Polity: "齐", PolityType: "state", RulerOrEra: "齐桓公", StartYear: -685, EndYear: -643},
	{Polity: "齐", PolityType: "state", RulerOrEra: "齐孝公", StartYear: -642, EndYear: -633},
	{Polity: "齐", PolityType: "state", RulerOrEra: "齐昭公", StartYear: -632, EndYear: -613},
	{Polity: "齐", PolityType: "state", RulerOrEra: "齐顷公", StartYear: -598, EndYear: -582},
	{Polity: "齐", PolityType: "state", RulerOrEra: "齐灵公", StartYear: -581, EndYear: -554},
	{Polity: "齐", PolityType: "state", RulerOrEra: "齐景公", StartYear: -547, EndYear: -490},
	{Polity: "齐", PolityType: "state", RulerOrEra: "齐简公", StartYear: -484, EndYear: -481},
	{Polity: "齐", PolityType: "state", RulerOrEra: "齐平公", StartYear: -480, EndYear: -456},

	// 楚
	{Polity: "楚", PolityType: "state", RulerOrEra: "楚武王", StartYear: -740, EndYear: -690},
	{Polity: "楚", PolityType: "state", RulerOrEra: "楚文王", StartYear: -689, EndYear: -677},
	{Polity: "楚", PolityType: "state", RulerOrEra: "楚成王", StartYear: -671, EndYear: -626},
	{Polity: "楚", PolityType: "state", RulerOrEra: "楚穆王", StartYear: -625, EndYear: -614},
	{Polity: "楚", PolityType: "state", RulerOrEra: "楚庄王", StartYear: -613, EndYear: -591},
	{Polity: "楚", PolityType: "state", RulerOrEra: "楚共王", StartYear: -590, EndYear: -560},
	{Polity: "楚", PolityType: "state", RulerOrEra: "楚康王", StartYear: -559, EndYear: -545},
	{Polity: "楚", PolityType: "state", RulerOrEra: "楚灵王", StartYear: -540, EndYear: -529},
	{Polity: "楚", PolityType: "state", RulerOrEra: "楚平王", StartYear: -528, EndYear: -516},
	{Polity: "楚", PolityType: "state", RulerOrEra: "楚昭王", StartYear: -515, EndYear: -489},
	{Polity: "楚", PolityType: "state", RulerOrEra: "楚惠王", StartYear: -488, EndYear: -432},

	// 秦
	{Polity: "秦", PolityType: "state", RulerOrEra: "秦襄公", StartYear: -777, EndYear: -766},
	{Polity: "秦", PolityType: "state", RulerOrEra: "秦文公", StartYear: -765, EndYear: -716},
	{Polity: "秦", PolityType: "state", RulerOrEra: "秦武公", StartYear: -697, EndYear: -678},
	{Polity: "秦", PolityType: "state", RulerOrEra: "秦穆公", StartYear: -659, EndYear: -621},
	{Polity: "秦", PolityType: "state", RulerOrEra: "秦康公", StartYear: -620, EndYear: -609},
	{Polity: "秦", PolityType: "state", RulerOrEra: "秦景公", StartYear: -576, EndYear: -537},
	{Polity: "秦", PolityType: "state", RulerOrEra: "秦哀公", StartYear: -536, EndYear: -501},

	// 郑、宋、吴、越
	{Polity: "郑", PolityType: "state", RulerOrEra: "郑庄公", StartYear: -743, EndYear: -701},
	{Polity: "郑", PolityType: "state", RulerOrEra: "郑文公", StartYear: -672, EndYear: -628},
	{Polity: "郑", PolityType: "state", RulerOrEra: "郑简公", StartYear: -565, EndYear: -530},
	{Polity: "宋", PolityType: "state", RulerOrEra: "宋襄公", StartYear: -650, EndYear: -637},
	{Polity: "宋", PolityType: "state", RulerOrEra: "宋成公", StartYear: -636, EndYear: -620},
	{Polity: "宋", PolityType: "state", RulerOrEra: "宋平公", StartYear: -575, EndYear: -532},
	{Polity: "吴", PolityType: "state", RulerOrEra: "吴王寿梦", StartYear: -585, EndYear: -561},
	{Polity: "吴", PolityType: "state", RulerOrEra: "吴王阖闾", StartYear: -514, EndYear: -496, Aliases: []string{"阖闾"}},
	{Polity: "吴", PolityType: "state", RulerOrEra: "吴王夫差", StartYear: -495, EndYear: -473, Aliases: []string{"夫差"}},
	{Polity: "越", PolityType: "state", RulerOrEra: "越王勾践", StartYear: -496, EndYear: -465, Aliases: []string{"勾践"}},

	// 秦汉以来主要朝代/年号/民国纪年
	{Polity: "秦朝", PolityType: "era", RulerOrEra: "秦始皇", StartYear: -246, EndYear: -210},
	{Polity: "西汉", PolityType: "era", RulerOrEra: "汉武帝建元", StartYear: -140, EndYear: -135, Aliases: []string{"建元"}},
	{Polity: "西汉", PolityType: "era", RulerOrEra: "汉宣帝本始", StartYear: -73, EndYear: -70, Aliases: []string{"本始"}},
	{Polity: "东汉", PolityType: "era", RulerOrEra: "光武建武", StartYear: 25, EndYear: 56, Aliases: []string{"建武"}},
	{Polity: "东汉", PolityType: "era", RulerOrEra: "汉献帝建安", StartYear: 196, EndYear: 220, Aliases: []string{"建安"}},
	{Polity: "西晋", PolityType: "era", RulerOrEra: "晋怀帝永嘉", StartYear: 307, EndYear: 313, Aliases: []string{"永嘉"}},
	{Polity: "隋朝", PolityType: "era", RulerOrEra: "隋文帝开皇", StartYear: 581, EndYear: 600, Aliases: []string{"开皇"}},
	{Polity: "隋朝", PolityType: "era", RulerOrEra: "隋炀帝大业", StartYear: 605, EndYear: 618, Aliases: []string{"大业"}},
	{Polity: "唐朝", PolityType: "era", RulerOrEra: "唐高祖武德", StartYear: 618, EndYear: 626, Aliases: []string{"武德"}},
	{Polity: "唐朝", PolityType: "era", RulerOrEra: "唐太宗贞观", StartYear: 627, EndYear: 649, Aliases: []string{"贞观"}},
	{Polity: "唐朝", PolityType: "era", RulerOrEra: "唐玄宗开元", StartYear: 713, EndYear: 741, Aliases: []string{"开元"}},
	{Polity: "唐朝", PolityType: "era", RulerOrEra: "唐玄宗天宝", StartYear: 742, EndYear: 756, Aliases: []string{"天宝"}},
	{Polity: "唐朝", PolityType: "era", RulerOrEra: "唐德宗贞元", StartYear: 785, EndYear: 805, Aliases: []string{"贞元"}},
	{Polity: "北宋", PolityType: "era", RulerOrEra: "宋太祖建隆", StartYear: 960, EndYear: 963, Aliases: []string{"建隆"}},
	{Polity: "北宋", PolityType: "era", RulerOrEra: "宋仁宗庆历", StartYear: 1041, EndYear: 1048, Aliases: []string{"庆历"}},
	{Polity: "北宋", PolityType: "era", RulerOrEra: "宋神宗熙宁", StartYear: 1068, EndYear: 1077, Aliases: []string{"熙宁"}},
	{Polity: "南宋", PolityType: "era", RulerOrEra: "宋高宗绍兴", StartYear: 1131, EndYear: 1162, Aliases: []string{"绍兴"}},
	{Polity: "元朝", PolityType: "era", RulerOrEra: "元世祖至元", StartYear: 1264, EndYear: 1294, Aliases: []string{"至元"}},
	{Polity: "明朝", PolityType: "era", RulerOrEra: "明太祖洪武", StartYear: 1368, EndYear: 1398, Aliases: []string{"洪武"}},
	{Polity: "明朝", PolityType: "era", RulerOrEra: "明成祖永乐", StartYear: 1403, EndYear: 1424, Aliases: []string{"永乐"}},
	{Polity: "明朝", PolityType: "era", RulerOrEra: "明世宗嘉靖", StartYear: 1522, EndYear: 1566, Aliases: []string{"嘉靖"}},
	{Polity: "明朝", PolityType: "era", RulerOrEra: "明神宗万历", StartYear: 1573, EndYear: 1620, Aliases: []string{"万历"}},
	{Polity: "明朝", PolityType: "era", RulerOrEra: "明思宗崇祯", StartYear: 1628, EndYear: 1644, Aliases: []string{"崇祯"}},
	{Polity: "清朝", PolityType: "era", RulerOrEra: "顺治", StartYear: 1644, EndYear: 1661},
	{Polity: "清朝", PolityType: "era", RulerOrEra: "康熙", StartYear: 1662, EndYear: 1722},
	{Polity: "清朝", PolityType: "era", RulerOrEra: "雍正", StartYear: 1723, EndYear: 1735},
	{Polity: "清朝", PolityType: "era", RulerOrEra: "乾隆", StartYear: 1736, EndYear: 1795},
	{Polity: "清朝", PolityType: "era", RulerOrEra: "嘉庆", StartYear: 1796, EndYear: 1820},
	{Polity: "清朝", PolityType: "era", RulerOrEra: "道光", StartYear: 1821, EndYear: 1850},
	{Polity: "清朝", PolityType: "era", RulerOrEra: "咸丰", StartYear: 1851, EndYear: 1861},
	{Polity: "清朝", PolityType: "era", RulerOrEra: "同治", StartYear: 1862, EndYear: 1874},
	{Polity: "清朝", PolityType: "era", RulerOrEra: "光绪", StartYear: 1875, EndYear: 1908},
	{Polity: "清朝", PolityType: "era", RulerOrEra: "宣统", StartYear: 1909, EndYear: 1911},
	{Polity: "民国", PolityType: "era", RulerOrEra: "民国", StartYear: 1912, EndYear: 1949, Aliases: []string{"中华民国"}},
}

var chineseYearNumRegexp = regexp.MustCompile(`([元一二两三四五六七八九十廿百\d]+)年?`)
var adYearRegexp = regexp.MustCompile(`^(?:公元)?(前)?\s*(-?\d{1,4})\s*年?$`)

func LookupYearRegnalInfo(year int) EraConversionResult {
	res := EraConversionResult{
		Year:      year,
		YearLabel: FormatYearCN(year),
		GanZhi:    GanZhi(year),
		Matches:   []RegnalMatch{},
	}
	if year == 0 {
		return res
	}
	for _, p := range regnalCatalog {
		if year >= p.StartYear && year <= p.EndYear {
			ry := YearsBetween(p.StartYear, year) + 1
			yearStr := fmt.Sprintf("%d年", ry)
			if ry == 1 {
				yearStr = "元年"
			} else if cn := intToChineseNumeral(ry); cn != "" {
				yearStr = cn + "年"
			}
			res.Matches = append(res.Matches, RegnalMatch{
				Polity:     p.Polity,
				RulerOrEra: p.RulerOrEra,
				RegnalYear: ry,
				Label:      p.RulerOrEra + yearStr,
			})
		}
	}
	return res
}

func ResolveRegnalQuery(query string) ([]EraConversionResult, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil, fmt.Errorf("empty era query")
	}

	if m := adYearRegexp.FindStringSubmatch(trimmed); m != nil {
		y, err := strconv.Atoi(m[2])
		if err == nil {
			if m[1] == "前" && y > 0 {
				y = -y
			}
			if y == 0 {
				return nil, fmt.Errorf("year cannot be 0")
			}
			return []EraConversionResult{LookupYearRegnalInfo(y)}, nil
		}
	}

	results := []EraConversionResult{}
	for _, p := range regnalCatalog {
		candidates := append([]string{p.RulerOrEra}, p.Aliases...)
		for _, prefix := range candidates {
			if !strings.Contains(trimmed, prefix) {
				continue
			}
			idx := strings.Index(trimmed, prefix)
			rest := strings.TrimSpace(trimmed[idx+len(prefix):])
			ry := 1
			if rest != "" {
				if numMatch := chineseYearNumRegexp.FindStringSubmatch(rest); numMatch != nil {
					if parsed, ok := parseChineseOrArabicNumeral(numMatch[1]); ok && parsed >= 1 {
						ry = parsed
					}
				}
			}
			targetAstro := YearToAstro(p.StartYear) + int64(ry-1)
			var targetYear int
			if targetAstro <= 0 {
				targetYear = int(targetAstro - 1)
			} else {
				targetYear = int(targetAstro)
			}
			if targetYear > p.EndYear {
				continue
			}
			conv := LookupYearRegnalInfo(targetYear)
			conv.MatchedBy = fmt.Sprintf("%s（%d年）", prefix, ry)
			if ry == 1 {
				conv.MatchedBy = prefix + "元年"
			}
			results = append(results, conv)
			break
		}
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("no matching regnal or era entry for %q", query)
	}
	return results, nil
}

func parseChineseOrArabicNumeral(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	if s == "元" {
		return 1, true
	}
	if v, err := strconv.Atoi(s); err == nil {
		return v, v > 0
	}
	digits := map[rune]int{
		'零': 0, '〇': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4,
		'五': 5, '六': 6, '七': 7, '八': 8, '九': 9,
	}
	runes := []rune(s)
	total := 0
	current := 0
	for _, r := range runes {
		if d, ok := digits[r]; ok {
			current = d
			continue
		}
		switch r {
		case '十':
			if current == 0 {
				current = 1
			}
			total += current * 10
			current = 0
		case '廿':
			total += 20
			current = 0
		case '百':
			if current == 0 {
				current = 1
			}
			total += current * 100
			current = 0
		default:
			return 0, false
		}
	}
	total += current
	return total, total > 0
}

func intToChineseNumeral(n int) string {
	if n <= 0 || n >= 100 {
		return ""
	}
	nums := []string{"", "一", "二", "三", "四", "五", "六", "七", "八", "九"}
	if n < 10 {
		return nums[n]
	}
	tens := n / 10
	ones := n % 10
	if tens == 1 {
		return "十" + nums[ones]
	}
	return nums[tens] + "十" + nums[ones]
}
