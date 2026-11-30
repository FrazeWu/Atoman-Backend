package movies

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type WikidataSeed struct {
	QID            string           `json:"qid"`
	Dataset        string           `json:"dataset,omitempty"`
	Kind           string           `json:"kind"`
	Title          string           `json:"title"`
	OriginalTitle  string           `json:"original_title"`
	ReleaseYear    *int             `json:"release_year"`
	ReleaseDate    string           `json:"release_date"`
	RuntimeMinutes *int             `json:"runtime_minutes"`
	Genres         []string         `json:"genres"`
	Countries      []string         `json:"countries"`
	Aliases        []string         `json:"aliases"`
	IMDbID         string           `json:"imdb_id"`
	TMDBID         string           `json:"tmdb_id"`
	People         []WikidataPerson `json:"people"`
}
type WikidataPerson struct {
	QID    string `json:"qid"`
	Name   string `json:"name"`
	Role   string `json:"role"`
	TMDBID string `json:"tmdb_id"`
}
type sourceID struct{ provider, namespace, id, url string }

var wdQID = regexp.MustCompile("^Q[1-9][0-9]{0,15}$")
var wdNumber = regexp.MustCompile("^[1-9][0-9]{0,15}$")
var wdIMDb = regexp.MustCompile("^tt[0-9]{7,12}$")
var wdCountry = regexp.MustCompile("^[A-Z]{2}$")
var aidbDataset = regexp.MustCompile("^(tv-series|films-before-1950|films-(19[5-9]0|20[0-2]0)s)$")
var wdGenre = regexp.MustCompile("^[a-z_]{1,40}$")

func (r WikidataSeed) Validate() error {
	if !wdQID.MatchString(r.QID) || !validTMDBKind(r.Kind) || (r.TMDBID != "" && !wdNumber.MatchString(r.TMDBID)) || (r.Dataset == "" && r.TMDBID == "") || (r.Dataset != "" && (!aidbDataset.MatchString(r.Dataset) || (r.Kind == "tv") != (r.Dataset == "tv-series"))) || (r.IMDbID != "" && !wdIMDb.MatchString(r.IMDbID)) || strings.TrimSpace(r.Title) == "" || len([]rune(r.Title)) > 300 || len([]rune(r.OriginalTitle)) > 300 {
		return apperr.BadRequest("movies.invalid_seed", "Invalid Wikidata seed")
	}
	if r.ReleaseYear != nil && (*r.ReleaseYear < 1850 || *r.ReleaseYear > 2100) {
		return fmt.Errorf("invalid year")
	}
	if r.ReleaseDate != "" && (tmdbDate(r.ReleaseDate) != r.ReleaseDate || r.ReleaseYear == nil || *tmdbYear(r.ReleaseDate) != *r.ReleaseYear) {
		return fmt.Errorf("invalid date")
	}
	if r.RuntimeMinutes != nil && (*r.RuntimeMinutes < 1 || *r.RuntimeMinutes > 1440) {
		return fmt.Errorf("invalid runtime")
	}
	if len(r.Genres) > 40 || len(r.Countries) > 40 || len(r.Aliases) > 40 || len(r.People) > 30 {
		return fmt.Errorf("seed field limit exceeded")
	}
	for _, v := range r.Genres {
		if !wdGenre.MatchString(v) {
			return fmt.Errorf("invalid genre")
		}
	}
	for _, v := range r.Countries {
		if !wdCountry.MatchString(v) {
			return fmt.Errorf("invalid country")
		}
	}
	for _, v := range r.Aliases {
		if len([]rune(v)) > 300 {
			return fmt.Errorf("invalid alias")
		}
	}
	for _, p := range r.People {
		if !wdQID.MatchString(p.QID) || strings.TrimSpace(p.Name) == "" || len([]rune(p.Name)) > 300 || !wdNumber.MatchString(p.TMDBID) || (p.Role != "director" && p.Role != "screenplay" && p.Role != "actor") {
			return fmt.Errorf("invalid person")
		}
	}
	return nil
}
func lookupWorkIDs(tx *gorm.DB, ids []sourceID) (uuid.UUID, error) {
	found := uuid.Nil
	for _, v := range ids {
		if v.id == "" {
			continue
		}
		var x model.MovieExternalWorkID
		err := tx.Where("provider = ? AND namespace = ? AND external_id = ?", v.provider, v.namespace, v.id).Take(&x).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return uuid.Nil, err
		}
		if found != uuid.Nil && found != x.WorkID {
			return uuid.Nil, apperr.Conflict("movies.external_id_conflict", "Source IDs identify different works; manual review required")
		}
		found = x.WorkID
	}
	return found, nil
}
func linkWorkIDs(tx *gorm.DB, id uuid.UUID, ids []sourceID) error {
	for _, v := range ids {
		if v.id == "" {
			continue
		}
		var conflict int64
		if err := tx.Model(&model.MovieExternalWorkID{}).Where("work_id = ? AND provider = ? AND namespace = ? AND external_id <> ?", id, v.provider, v.namespace, v.id).Count(&conflict).Error; err != nil {
			return err
		}
		if conflict > 0 {
			return apperr.Conflict("movies.external_id_conflict", "Work already has a different identifier in this source")
		}
		var x model.MovieExternalWorkID
		err := tx.Where("provider = ? AND namespace = ? AND external_id = ?", v.provider, v.namespace, v.id).Take(&x).Error
		if err == nil {
			if x.WorkID != id {
				return apperr.Conflict("movies.external_id_conflict", "Source ID belongs to another work")
			}
			continue
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := tx.Create(&model.MovieExternalWorkID{WorkID: id, Provider: v.provider, Namespace: v.namespace, ExternalID: v.id, SourceURL: v.url}).Error; err != nil {
			return err
		}
	}
	return nil
}
func ensureCategory(tx *gorm.DB, id uuid.UUID, cat string) error {
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.MovieCategory{WorkID: id, Category: cat}).Error
}
func (s *Service) ImportWikidata(ctx context.Context, r WikidataSeed, user authctx.CurrentUser) (uuid.UUID, bool, error) {
	if !authctx.RoleAtLeast(user.Role, authctx.RoleAdmin) {
		return uuid.Nil, false, apperr.Forbidden("movies.admin_required", "Admin required")
	}
	if err := r.Validate(); err != nil {
		return uuid.Nil, false, err
	}
	var id uuid.UUID
	created := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := activeUser(tx, user.ID); err != nil {
			return err
		}
		if err := tx.Exec("SELECT pg_advisory_xact_lock(491806129)").Error; err != nil {
			return err
		}
		source := "https://www.wikidata.org/wiki/" + r.QID
		links := []sourceID{{"wikidata", "work", r.QID, source}, {"imdb", "work", r.IMDbID, source}, {"wikidata_tmdb", r.Kind, r.TMDBID, source}}
		if r.Dataset != "" {
			links = append(links, sourceID{"aidb", r.Dataset, r.QID, "https://aidb.si/d/" + r.Dataset})
		}
		matches := append(append([]sourceID{}, links...), sourceID{"tmdb", r.Kind, r.TMDBID, ""})
		var err error
		id, err = lookupWorkIDs(tx, matches)
		if err != nil {
			return err
		}
		if id != uuid.Nil {
			var w model.MovieWork
			if err := tx.Where("id = ? AND kind = ? AND lifecycle_status = ?", id, r.Kind, model.MovieStatusActive).Take(&w).Error; err != nil {
				return apperr.Conflict("movies.source_target_conflict", "Existing source target is not an active matching work")
			}
			// Never replace user-edited metadata or append uncertain credits on reimport.
			return linkWorkIDs(tx, id, links)
		}
		w := model.MovieWork{Kind: r.Kind, Title: strings.TrimSpace(r.Title), OriginalTitle: r.OriginalTitle, ReleaseYear: r.ReleaseYear, ReleaseDate: r.ReleaseDate, RuntimeMinutes: r.RuntimeMinutes, Genres: r.Genres, Countries: r.Countries, LifecycleStatus: model.MovieStatusActive}
		if err := tx.Create(&w).Error; err != nil {
			return err
		}
		id = w.ID
		created = true
		if err := linkWorkIDs(tx, id, links); err != nil {
			return err
		}
		cat := "movie"
		if r.Kind == "tv" {
			cat = "series"
		}
		if err := ensureCategory(tx, id, cat); err != nil {
			return err
		}
		for _, g := range r.Genres {
			switch g {
			case "animation", "documentary":
				if err := ensureCategory(tx, id, g); err != nil {
					return err
				}
			case "reality", "talk":
				if err := ensureCategory(tx, id, "variety"); err != nil {
					return err
				}
			}
		}
		seen := map[string]bool{w.Title: true, w.OriginalTitle: true, "": true}
		for _, a := range r.Aliases {
			a = strings.TrimSpace(a)
			if seen[a] {
				continue
			}
			seen[a] = true
			if err := tx.Create(&model.MovieAlias{WorkID: id, Title: a}).Error; err != nil {
				return err
			}
		}
		for i, p := range r.People {
			personID, err := seedPerson(tx, p)
			if err != nil {
				return err
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.MovieCredit{WorkID: id, PersonID: personID, Role: p.Role, DisplayOrder: i}).Error; err != nil {
				return err
			}
		}
		meta := MetadataInput{Title: w.Title, OriginalTitle: w.OriginalTitle, ReleaseDate: w.ReleaseDate, Source: source}
		if r.Dataset != "" {
			meta.Source = source + " (via https://aidb.si/d/" + r.Dataset + ")"
		}
		v, err := s.propose(tx, id, user.ID, "work", meta)
		if err != nil {
			return err
		}
		return tx.Model(&model.Revision{}).Where("id = ?", v.ID).Updates(map[string]any{"status": "approved", "is_current": true, "reviewer_id": user.ID, "reviewed_at": time.Now().UTC()}).Error
	})
	if err != nil {
		return uuid.Nil, false, err
	}
	return id, created, nil
}
func seedPerson(tx *gorm.DB, p WikidataPerson) (uuid.UUID, error) {
	id := uuid.Nil
	links := []struct{ provider, value string }{{"wikidata", p.QID}, {"tmdb", p.TMDBID}}
	for _, l := range links {
		if l.value == "" {
			continue
		}
		var x model.MoviePersonExternalID
		err := tx.Where("provider = ? AND external_id = ?", l.provider, l.value).Take(&x).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return uuid.Nil, err
		}
		if id != uuid.Nil && id != x.PersonID {
			return uuid.Nil, apperr.Conflict("movies.person_external_conflict", "Person identifiers conflict")
		}
		id = x.PersonID
	}
	if id == uuid.Nil {
		person := model.MoviePerson{Name: p.Name, LifecycleStatus: model.MovieStatusActive}
		if err := tx.Create(&person).Error; err != nil {
			return uuid.Nil, err
		}
		id = person.ID
	} else {
		var person model.MoviePerson
		if err := tx.Where("id = ? AND lifecycle_status = ?", id, model.MovieStatusActive).Take(&person).Error; err != nil {
			return uuid.Nil, apperr.Conflict("movies.person_external_conflict", "Person target is not active")
		}
	}
	for _, l := range links {
		if l.value == "" {
			continue
		}
		var conflict int64
		if err := tx.Model(&model.MoviePersonExternalID{}).Where("person_id = ? AND provider = ? AND external_id <> ?", id, l.provider, l.value).Count(&conflict).Error; err != nil {
			return uuid.Nil, err
		}
		if conflict > 0 {
			return uuid.Nil, apperr.Conflict("movies.person_external_conflict", "Person has another identifier in this source")
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.MoviePersonExternalID{PersonID: id, Provider: l.provider, ExternalID: l.value}).Error; err != nil {
			return uuid.Nil, err
		}
	}
	return id, nil
}
