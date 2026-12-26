package timelines

type TemplateLane struct {
	Title string `json:"title"`
	Color string `json:"color"`
}

type BoardTemplate struct {
	Key               string         `json:"key"`
	Title             string         `json:"title"`
	Description       string         `json:"description"`
	AxisMode          string         `json:"axis_mode"`
	SecondaryCalendar string         `json:"secondary_calendar"`
	CalendarConfig    CalendarConfig `json:"calendar_config"`
	Lanes             []TemplateLane `json:"lanes"`
}

func BuiltinTemplates() []BoardTemplate {
	customCal := DefaultCustomCalendar()
	customCal.Name = "纪元历"
	customCal.Weekdays = []string{"曜一", "曜二", "曜三", "曜四", "曜五", "曜六", "曜七"}
	customCal.DisplayTemplate = "{era} {year}年 {monthName}{day}日"

	return []BoardTemplate{
		{
			Key:               "blank",
			Title:             "空白画布",
			Description:       "自由添加轨道、节点和关联",
			AxisMode:          AxisGregorian,
			SecondaryCalendar: SecondaryNone,
			CalendarConfig:    DefaultGregorianCalendar(),
			Lanes: []TemplateLane{
				{Title: "主线", Color: "#2563eb"},
			},
		},
		{
			Key:               "history_person",
			Title:             "历史人物",
			Description:       "双历对照公历与中国纪年，梳理生平与局势",
			AxisMode:          AxisGregorian,
			SecondaryCalendar: SecondaryChinese,
			CalendarConfig:    DefaultGregorianCalendar(),
			Lanes: []TemplateLane{
				{Title: "人物生平", Color: "#2563eb"},
				{Title: "时代背景", Color: "#7c3aed"},
				{Title: "同时代人物", Color: "#0d9488"},
			},
		},
		{
			Key:               "incident_review",
			Title:             "事件复盘",
			Description:       "精确到时分，按多方行动与公开披露对照脉络",
			AxisMode:          AxisDatetime,
			SecondaryCalendar: SecondaryNone,
			CalendarConfig:    DefaultGregorianCalendar(),
			Lanes: []TemplateLane{
				{Title: "核心事件", Color: "#dc2626"},
				{Title: "各方回应", Color: "#d97706"},
				{Title: "外部影响", Color: "#2563eb"},
			},
		},
		{
			Key:               "learning_path",
			Title:             "学习路线",
			Description:       "按阶段和步骤拆解读书、课程或技能进阶",
			AxisMode:          AxisSequence,
			SecondaryCalendar: SecondaryNone,
			CalendarConfig:    CalendarConfig{},
			Lanes: []TemplateLane{
				{Title: "基础阶段", Color: "#2563eb"},
				{Title: "进阶实践", Color: "#0d9488"},
				{Title: "扩展阅读", Color: "#7c3aed"},
			},
		},
		{
			Key:               "works_evolution",
			Title:             "作品演进",
			Description:       "整理音乐专辑、电影、著作或技术版本的迭代",
			AxisMode:          AxisGregorian,
			SecondaryCalendar: SecondaryNone,
			CalendarConfig:    DefaultGregorianCalendar(),
			Lanes: []TemplateLane{
				{Title: "核心作品", Color: "#7c3aed"},
				{Title: "创作与事件", Color: "#2563eb"},
				{Title: "影响与衍生", Color: "#d97706"},
			},
		},
		{
			Key:               "story_outline",
			Title:             "剧情大纲",
			Description:       "支持完整自定义历法，梳理主线与支线交汇",
			AxisMode:          AxisCustom,
			SecondaryCalendar: SecondaryNone,
			CalendarConfig:    customCal,
			Lanes: []TemplateLane{
				{Title: "主线剧情", Color: "#2563eb"},
				{Title: "角色弧线", Color: "#db2777"},
				{Title: "世界设定", Color: "#0d9488"},
			},
		},
	}
}

func FindTemplate(key string) (BoardTemplate, bool) {
	for _, t := range BuiltinTemplates() {
		if t.Key == key {
			return t, true
		}
	}
	return BoardTemplate{}, false
}
