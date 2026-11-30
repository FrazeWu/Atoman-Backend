package movies

import (
	"atoman/internal/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"strconv"
	"strings"
)

// LocalizedTitleSearch restricts Bangumi results to work-level matches;
// review records and season references never affect work-name search.
const LocalizedTitleSearch = "(movie_works.id IN (SELECT work_id FROM movie_zhwiki_titles WHERE display_title ILIKE ? OR article_title ILIKE ?) OR movie_works.id IN (SELECT work_id FROM movie_bangumi_matches WHERE match_status = 'work_match' AND chinese_title <> '' AND chinese_title ILIKE ?))"

func attachLocalizedTitles(db *gorm.DB, works []model.MovieWork) error {
	if len(works) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(works))
	for _, w := range works {
		ids = append(ids, w.ID)
	}
	var wiki []model.MovieZhWikiTitle
	if err := db.Where("work_id IN ?", ids).Find(&wiki).Error; err != nil {
		return err
	}
	localized := map[uuid.UUID]*model.MovieLocalizedTitle{}
	for _, r := range wiki {
		if r.PageID <= 0 || strings.TrimSpace(r.DisplayTitle) == "" {
			continue
		}
		localized[r.WorkID] = &model.MovieLocalizedTitle{Title: r.DisplayTitle, Provider: "zhwiki", SourceURL: "https://zh.wikipedia.org/?curid=" + strconv.FormatInt(r.PageID, 10), License: "CC BY-SA (Wikimedia)"}
	}
	var bangumi []model.MovieBangumiMatch
	if err := db.Select("bangumi_id,work_id,chinese_title").Where("work_id IN ? AND match_status = 'work_match' AND chinese_title <> ''", ids).Order("bangumi_id ASC").Find(&bangumi).Error; err != nil {
		return err
	}
	// If a local source has multiple work-level matches, keep the Wiki title
	// instead of picking a conflicting localized name.
	counts := map[uuid.UUID]int{}
	for _, r := range bangumi {
		counts[r.WorkID]++
	}
	for _, r := range bangumi {
		if counts[r.WorkID] != 1 || r.BangumiID <= 0 || strings.TrimSpace(r.ChineseTitle) == "" {
			continue
		}
		localized[r.WorkID] = &model.MovieLocalizedTitle{Title: r.ChineseTitle, Provider: "bangumi", SourceURL: "https://bgm.tv/subject/" + strconv.FormatInt(r.BangumiID, 10), License: "CC BY-SA (per Bangumi copyright statement)"}
	}
	for i := range works {
		works[i].LocalizedTitle = localized[works[i].ID]
	}
	return nil
}
