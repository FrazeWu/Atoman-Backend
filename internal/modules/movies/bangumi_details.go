package movies

import (
	"context"
	"errors"
	"strconv"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const bangumiLicense = "CC BY-SA (per Bangumi copyright statement)"
const publicBangumiStatus = "m.match_status IN ('work_match','series_reference')"

type BangumiSubjectRef struct {
	BangumiID     int64      `json:"bangumi_id"`
	Title         string     `json:"title"`
	OriginalTitle string     `json:"original_title,omitempty"`
	Status        string     `json:"match_status"`
	ReleaseDate   string     `json:"release_date,omitempty"`
	EpisodeCount  int        `json:"episode_count"`
	CreditCount   int        `json:"credit_count"`
	SeasonID      *uuid.UUID `json:"season_id,omitempty"`
	SourceURL     string     `json:"source_url"`
	License       string     `json:"license"`
}
type BangumiEpisodeRef struct {
	BangumiID      int64      `json:"bangumi_id"`
	Sort           float64    `json:"sort"`
	EpisodeType    int        `json:"episode_type"`
	Title          string     `json:"title"`
	OriginalTitle  string     `json:"original_title,omitempty"`
	Airdate        string     `json:"airdate,omitempty"`
	RuntimeMinutes *int       `json:"runtime_minutes,omitempty"`
	EpisodeID      *uuid.UUID `json:"episode_id,omitempty"`
}
type BangumiCreditRef struct {
	PersonID          int64      `json:"person_id"`
	Name              string     `json:"name"`
	PersonKind        int        `json:"person_kind"`
	Position          int        `json:"position"`
	CharacterID       int64      `json:"character_id"`
	Role              string     `json:"role"`
	CharacterName     string     `json:"character_name,omitempty"`
	CanonicalPersonID *uuid.UUID `json:"canonical_person_id,omitempty"`
	SourceURL         string     `json:"source_url"`
}
type BangumiSubjectDetail struct {
	BangumiSubjectRef
	Episodes     []BangumiEpisodeRef `json:"episodes"`
	Credits      []BangumiCreditRef  `json:"credits"`
	EpisodeTotal int64               `json:"episode_total"`
	CreditTotal  int64               `json:"credit_total"`
	Limit        int                 `json:"limit"`
}

func bangumiSubjectQuery(db *gorm.DB, workID uuid.UUID) *gorm.DB {
	return db.Table("movie_bangumi_matches m").
		Joins("JOIN movie_works w ON w.id=m.work_id AND w.deleted_at IS NULL AND w.lifecycle_status=?", model.MovieStatusActive).
		Joins("LEFT JOIN movie_bangumi_seasons bs ON bs.subject_id=m.bangumi_id").
		Joins("LEFT JOIN movie_seasons s ON s.id=bs.season_id AND s.work_id=m.work_id AND s.deleted_at IS NULL AND s.lifecycle_status=?", model.MovieStatusActive).
		Where("m.work_id=? AND "+publicBangumiStatus, workID).
		Select("m.bangumi_id,COALESCE(NULLIF(m.chinese_title,''),m.source_title) AS title,m.original_title,m.match_status AS status,m.source_release_date AS release_date,m.episode_count,m.credit_count,s.id AS season_id")
}
func subjectSource(s *BangumiSubjectRef) {
	s.SourceURL = "https://bgm.tv/subject/" + strconv.FormatInt(s.BangumiID, 10)
	s.License = bangumiLicense
}
func (s *Service) bangumiSubjects(ctx context.Context, id uuid.UUID) ([]BangumiSubjectRef, error) {
	rows := []BangumiSubjectRef{}
	err := bangumiSubjectQuery(s.db.WithContext(ctx), id).Order("CASE WHEN m.match_status='work_match' THEN 0 ELSE 1 END,m.source_release_date,m.bangumi_id").Limit(100).Scan(&rows).Error
	for i := range rows {
		subjectSource(&rows[i])
	}
	return rows, err
}
func (s *Service) BangumiDetails(ctx context.Context, workID uuid.UUID, subjectID int64, episodeOffset, creditOffset, limit int) (BangumiSubjectDetail, error) {
	result := BangumiSubjectDetail{Episodes: []BangumiEpisodeRef{}, Credits: []BangumiCreditRef{}}
	if subjectID <= 0 || episodeOffset < 0 || creditOffset < 0 || limit < 1 || limit > 100 {
		return result, apperr.BadRequest("movies.invalid_filter", "Invalid source or pagination")
	}
	db := s.db.WithContext(ctx)
	err := bangumiSubjectQuery(db, workID).Where("m.bangumi_id=?", subjectID).Take(&result.BangumiSubjectRef).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return result, apperr.NotFound("movies.source_not_found", "Source subject not found")
	}
	if err != nil {
		return result, err
	}
	subjectSource(&result.BangumiSubjectRef)
	result.Limit = limit
	ep := db.Table("movie_bangumi_episodes e").Where("e.subject_id=?", subjectID)
	if err := ep.Count(&result.EpisodeTotal).Error; err != nil {
		return result, err
	}
	if err := ep.Select("e.bangumi_id,e.sort,e.episode_type,e.title,e.original_title,e.airdate,e.runtime_minutes,ce.id AS episode_id").
		Joins("LEFT JOIN movie_episodes ce ON ce.id=e.episode_id AND ce.deleted_at IS NULL AND ce.lifecycle_status=?", model.MovieStatusActive).
		Order("e.episode_type,e.sort,e.bangumi_id").Offset(episodeOffset).Limit(limit).Scan(&result.Episodes).Error; err != nil {
		return result, err
	}
	cr := db.Table("movie_bangumi_credits c").Joins("JOIN movie_bangumi_people p ON p.bangumi_id=c.person_id").Where("c.subject_id=?", subjectID)
	if err := cr.Count(&result.CreditTotal).Error; err != nil {
		return result, err
	}
	if err := cr.Select("c.person_id,p.name,p.person_kind,c.position,c.character_id,c.role,c.character_name,cp.id AS canonical_person_id").
		Joins("LEFT JOIN movie_people cp ON cp.id=p.canonical_person_id AND cp.deleted_at IS NULL AND cp.lifecycle_status=?", model.MovieStatusActive).
		Order("CASE WHEN c.position IN (2,4002,4016,4017,-1,3,4003) THEN 0 ELSE 1 END,c.position,p.name,c.person_id,c.character_id").
		Offset(creditOffset).Limit(limit).Scan(&result.Credits).Error; err != nil {
		return result, err
	}
	for i := range result.Credits {
		result.Credits[i].SourceURL = "https://bgm.tv/person/" + strconv.FormatInt(result.Credits[i].PersonID, 10)
	}
	return result, nil
}

func attachBangumiSeason(db *gorm.DB, workID uuid.UUID, result *SeasonDetail) error {
	var refs []BangumiSubjectRef
	if err := bangumiSubjectQuery(db, workID).Where("s.id=?", result.ID).Limit(2).Scan(&refs).Error; err != nil {
		return err
	}
	if len(refs) != 1 {
		return nil
	}
	subjectSource(&refs[0])
	result.BangumiSource = &refs[0]
	if len(result.Episodes) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(result.Episodes))
	for _, ep := range result.Episodes {
		ids = append(ids, ep.ID)
	}
	var rows []BangumiEpisodeRef
	if err := db.Table("movie_bangumi_episodes").Where("subject_id=? AND episode_id IN ?", refs[0].BangumiID, ids).Select("bangumi_id,sort,episode_type,title,original_title,airdate,runtime_minutes,episode_id").Scan(&rows).Error; err != nil {
		return err
	}
	result.BangumiEpisodes = rows
	return nil
}
