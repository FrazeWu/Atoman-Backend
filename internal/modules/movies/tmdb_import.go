package movies

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Service) ImportTMDB(ctx context.Context, t *TMDBClient, kind string, id int, user authctx.CurrentUser) (uuid.UUID, error) {
	if !validTMDBKind(kind) || id <= 0 {
		return uuid.Nil, apperr.BadRequest("movies.invalid_source", "Invalid source ID")
	}
	if err := activeUser(s.db.WithContext(ctx), user.ID); err != nil {
		return uuid.Nil, err
	}
	externalID := strconv.Itoa(id)
	var existing model.MovieExternalWorkID
	err := s.db.WithContext(ctx).Where("provider = 'tmdb' AND namespace = ? AND external_id = ?", kind, externalID).Take(&existing).Error
	if err == nil {
		return existing.WorkID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, err
	}
	if t == nil {
		return uuid.Nil, apperr.New(503, "movies.provider_unconfigured", "TMDB provider is not configured", nil)
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	w, err := t.Details(ctx, kind, id)
	if err != nil {
		return uuid.Nil, err
	}
	var workID uuid.UUID
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(491806129)").Error; err != nil {
			return err
		}
		err := tx.Where("provider = 'tmdb' AND namespace = ? AND external_id = ?", kind, externalID).Take(&existing).Error
		if err == nil {
			workID = existing.WorkID
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		status := model.MovieStatusDraft
		if authctx.RoleAtLeast(user.Role, authctx.RoleAdmin) {
			status = model.MovieStatusActive
		}
		e := w.external(kind)
		countries := []string{}
		countrySet := map[string]bool{}
		for _, c := range append(w.OriginCountry, func() []string {
			v := []string{}
			for _, p := range w.ProductionCountries {
				v = append(v, p.Code)
			}
			return v
		}()...) {
			if len(c) == 2 && !countrySet[c] {
				countrySet[c] = true
				countries = append(countries, c)
			}
		}
		genres := []string{}
		genreSet := map[string]bool{}
		categories := []string{"movie"}
		if kind == "tv" {
			categories = []string{"series"}
		}
		categorySet := map[string]bool{categories[0]: true}
		for _, g := range w.Genres {
			code := tmdbGenreCode(g.ID)
			if code == "" || genreSet[code] {
				continue
			}
			genres = append(genres, code)
			genreSet[code] = true
			cat := ""
			switch code {
			case "animation":
				cat = "animation"
			case "documentary":
				cat = "documentary"
			case "reality", "talk":
				cat = "variety"
			}
			if cat != "" && !categorySet[cat] {
				categories = append(categories, cat)
				categorySet[cat] = true
			}
		}
		work := model.MovieWork{Kind: kind, Title: e.Title, OriginalTitle: e.OriginalTitle, Description: w.Overview, ReleaseDate: e.Date, ReleaseYear: tmdbYear(e.Date), RuntimeMinutes: positive(w.Runtime), OriginalLanguage: w.OriginalLanguage, PosterURL: e.PosterURL, Genres: genres, Countries: countries, LifecycleStatus: status}
		sourceURL := "https://www.themoviedb.org/" + kind + "/" + externalID
		links := []sourceID{{"tmdb", kind, externalID, sourceURL}, {"imdb", "work", w.ExternalIDs.IMDbID, sourceURL}, {"wikidata", "work", w.ExternalIDs.WikidataID, sourceURL}}
		matches := append(append([]sourceID{}, links...), sourceID{"wikidata_tmdb", kind, externalID, ""})
		matched, err := lookupWorkIDs(tx, matches)
		if err != nil {
			return err
		}
		var baseRevision *uuid.UUID
		seeded := matched != uuid.Nil
		if seeded {
			// Only supplement a verified Wikidata seed, never silently merge two
			// independently maintained catalogue records.
			var seed model.MovieExternalWorkID
			if err := tx.Where("work_id = ? AND provider = 'wikidata_tmdb' AND namespace = ? AND external_id = ?", matched, kind, externalID).Take(&seed).Error; err != nil {
				return apperr.Conflict("movies.external_id_conflict", "Existing work requires manual reconciliation")
			}
			var prior model.MovieWork
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND kind = ? AND lifecycle_status = ?", matched, kind, model.MovieStatusActive).Take(&prior).Error; err != nil {
				return apperr.Conflict("movies.source_target_conflict", "Seed is not an active matching work")
			}
			workID = matched
			if !authctx.RoleAtLeast(user.Role, authctx.RoleAdmin) {
				return nil
			}
			var direct int64
			if err := tx.Model(&model.MovieExternalWorkID{}).Where("work_id = ? AND provider = 'tmdb' AND namespace = ? AND external_id <> ?", matched, kind, externalID).Count(&direct).Error; err != nil {
				return err
			}
			if direct > 0 {
				return apperr.Conflict("movies.external_id_conflict", "Existing work has another TMDB ID")
			}
			var current model.Revision
			if err := tx.Where("content_type = 'movie_work' AND content_id = ? AND is_current = true", matched).Take(&current).Error; err != nil {
				return err
			}
			// A human-reviewed change after the seed makes all automatic field
			// edits unsafe. Bind source IDs, but defer enrichment to a proposal.
			if current.VersionNumber != 1 || !strings.HasPrefix(current.EditSummary, "https://www.wikidata.org/wiki/Q") {
				return apperr.Conflict("movies.seed_edited", "Seed has human revisions; submit a metadata proposal before enrichment")
			}
			baseRevision = &current.ID
			if prior.OriginalTitle == "" {
				prior.OriginalTitle = work.OriginalTitle
			}
			if prior.Description == "" {
				prior.Description = work.Description
			}
			if prior.ReleaseDate == "" && (prior.ReleaseYear == nil || (work.ReleaseYear != nil && *prior.ReleaseYear == *work.ReleaseYear)) {
				prior.ReleaseDate = work.ReleaseDate
				if prior.ReleaseYear == nil {
					prior.ReleaseYear = work.ReleaseYear
				}
			}
			if prior.RuntimeMinutes == nil {
				prior.RuntimeMinutes = work.RuntimeMinutes
			}
			if prior.OriginalLanguage == "" {
				prior.OriginalLanguage = work.OriginalLanguage
			}
			if prior.PosterURL == "" {
				prior.PosterURL = work.PosterURL
			}
			if len(prior.Genres) == 0 {
				prior.Genres = work.Genres
			}
			if len(prior.Countries) == 0 {
				prior.Countries = work.Countries
			}
			work = prior
			if err := tx.Save(&work).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Create(&work).Error; err != nil {
				return err
			}
			workID = work.ID
		}
		if err := linkWorkIDs(tx, work.ID, links); err != nil {
			return err
		}
		for _, cat := range categories {
			if err := ensureCategory(tx, work.ID, cat); err != nil {
				return err
			}
		}
		aliases := map[string]bool{work.Title: true, work.OriginalTitle: true, "": true}
		for _, a := range append(w.AlternateTitles.Titles, w.AlternateTitles.Results...) {
			v := strings.TrimSpace(a.Title)
			if !aliases[v] && len([]rune(v)) <= 300 {
				aliases[v] = true
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.MovieAlias{WorkID: work.ID, Title: v}).Error; err != nil {
					return err
				}
			}
		}
		for _, ss := range w.Seasons {
			season := model.MovieSeason{WorkID: work.ID, Number: ss.Number, Title: ss.Name, Description: ss.Overview, ReleaseDate: tmdbDate(ss.AirDate), PosterURL: tmdbImage(ss.PosterPath, "w342"), LifecycleStatus: status}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&season).Error; err != nil {
				return err
			}
			season = model.MovieSeason{}
			if err := tx.Where("work_id = ? AND number = ?", work.ID, ss.Number).Take(&season).Error; err != nil {
				return err
			}
			for _, ep := range ss.Episodes {
				if ep.Number < 0 {
					continue
				}
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.MovieEpisode{SeasonID: season.ID, Number: ep.Number, Title: ep.Name, ReleaseDate: tmdbDate(ep.AirDate), RuntimeMinutes: positive(ep.Runtime), LifecycleStatus: status}).Error; err != nil {
					return err
				}
			}
		}
		credits := append([]tmdbCredit{}, w.Credits.Cast...)
		if len(credits) > 100 {
			credits = credits[:100]
		}
		for _, c := range w.Credits.Crew {
			if c.Job == "Director" || c.Job == "Writer" || c.Job == "Screenplay" || c.Job == "Creator" {
				credits = append(credits, c)
			}
		}
		seen := map[string]bool{}
		for i, c := range credits {
			if c.ID <= 0 || c.Name == "" {
				continue
			}
			role := "actor"
			if c.Job != "" {
				role = strings.ToLower(c.Job)
			}
			key := fmt.Sprintf("%d:%s:%s", c.ID, role, c.Character)
			if seen[key] {
				continue
			}
			seen[key] = true
			var p model.MoviePersonExternalID
			err := tx.Where("provider = 'tmdb' AND external_id = ?", strconv.Itoa(c.ID)).Take(&p).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				person := model.MoviePerson{Name: c.Name, OriginalName: c.OriginalName, PortraitURL: tmdbImage(c.ProfilePath, "w185"), LifecycleStatus: status}
				if err := tx.Create(&person).Error; err != nil {
					return err
				}
				p = model.MoviePersonExternalID{PersonID: person.ID, Provider: "tmdb", ExternalID: strconv.Itoa(c.ID)}
				if err := tx.Create(&p).Error; err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
			if status == model.MovieStatusActive {
				if err := tx.Model(&model.MoviePerson{}).Where("id = ? AND lifecycle_status = ?", p.PersonID, model.MovieStatusDraft).Update("lifecycle_status", model.MovieStatusActive).Error; err != nil {
					return err
				}
			}
			if seeded && c.Character != "" {
				// Wikidata only supplies cast membership. Prefer an existing
				// exact credit; otherwise enrich its empty-character placeholder.
				var n int64
				if err := tx.Model(&model.MovieCredit{}).Where("work_id = ? AND person_id = ? AND role = ? AND character = ?", work.ID, p.PersonID, role, c.Character).Count(&n).Error; err != nil {
					return err
				}
				if n == 0 {
					result := tx.Model(&model.MovieCredit{}).Where("work_id = ? AND person_id = ? AND role = ? AND character = ''", work.ID, p.PersonID, role).Update("character", c.Character)
					if result.Error != nil {
						return result.Error
					}
					if result.RowsAffected > 0 {
						continue
					}
				}
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.MovieCredit{WorkID: work.ID, PersonID: p.PersonID, Role: role, Character: c.Character, DisplayOrder: i}).Error; err != nil {
				return err
			}
		}
		meta := MetadataInput{Title: work.Title, OriginalTitle: work.OriginalTitle, Description: work.Description, ReleaseDate: work.ReleaseDate, Source: sourceURL, BaseRevision: baseRevision}
		v, err := s.propose(tx, work.ID, user.ID, "work", meta)
		if err != nil {
			return err
		}
		if status == model.MovieStatusActive {
			now := time.Now().UTC()
			if baseRevision != nil {
				if err := tx.Model(&model.Revision{}).Where("id = ?", *baseRevision).Update("is_current", false).Error; err != nil {
					return err
				}
			}
			return tx.Model(&model.Revision{}).Where("id = ?", v.ID).Updates(map[string]any{"status": "approved", "is_current": true, "reviewer_id": user.ID, "reviewed_at": now}).Error
		}
		return nil
	})
	return workID, err
}
