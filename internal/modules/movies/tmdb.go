package movies

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"atoman/internal/platform/apperr"
)

type TMDBClient struct {
	base, token string
	http        *http.Client
}

func TMDBFromEnvironment() *TMDBClient {
	token := strings.TrimSpace(os.Getenv("TMDB_READ_ACCESS_TOKEN"))
	if os.Getenv("ATOMAN_TMDB_AUTHORIZED") != "true" || token == "" {
		return nil
	}
	return &TMDBClient{base: "https://api.themoviedb.org/3", token: token, http: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}}
}
func validTMDBKind(kind string) bool { return kind == "movie" || kind == "tv" }
func (t *TMDBClient) get(ctx context.Context, path string, query url.Values, out any) error {
	if t == nil {
		return apperr.New(503, "movies.provider_unconfigured", "TMDB provider is not configured", nil)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", t.base+path+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+t.token)
	req.Header.Set("Accept", "application/json")
	res, err := t.http.Do(req)
	if err != nil {
		return apperr.New(502, "movies.provider_error", "External metadata service is unavailable", nil)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return apperr.New(503, "movies.provider_auth_failed", "TMDB credentials or authorization failed", nil)
		}
		if res.StatusCode == 429 {
			return apperr.New(429, "movies.provider_rate_limited", "TMDB rate limit reached; stop and retry later", map[string]any{"retry_after": res.Header.Get("Retry-After")})
		}
		status := 502
		if res.StatusCode == 429 {
			status = 429
		} else if res.StatusCode == 404 {
			status = 404
		}
		return apperr.New(status, "movies.provider_error", "External metadata request failed", nil)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 12<<20)).Decode(out); err != nil {
		return apperr.New(502, "movies.provider_error", "Invalid external metadata", nil)
	}
	return nil
}

type tmdbGenre struct {
	ID int `json:"id"`
}
type tmdbCountry struct {
	Code string `json:"iso_3166_1"`
}
type tmdbCredit struct {
	ID           int    `json:"id"`
	Name         string `json:"name"`
	OriginalName string `json:"original_name"`
	ProfilePath  string `json:"profile_path"`
	Character    string `json:"character"`
	Job          string `json:"job"`
}
type tmdbEpisode struct {
	Number  int    `json:"episode_number"`
	Name    string `json:"name"`
	AirDate string `json:"air_date"`
	Runtime int    `json:"runtime"`
}
type tmdbSeason struct {
	Number     int           `json:"season_number"`
	Name       string        `json:"name"`
	Overview   string        `json:"overview"`
	AirDate    string        `json:"air_date"`
	PosterPath string        `json:"poster_path"`
	Episodes   []tmdbEpisode `json:"episodes"`
}
type tmdbWork struct {
	ID                  int           `json:"id"`
	Adult               bool          `json:"adult"`
	Title               string        `json:"title"`
	Name                string        `json:"name"`
	OriginalTitle       string        `json:"original_title"`
	OriginalName        string        `json:"original_name"`
	Overview            string        `json:"overview"`
	ReleaseDate         string        `json:"release_date"`
	FirstAirDate        string        `json:"first_air_date"`
	OriginalLanguage    string        `json:"original_language"`
	PosterPath          string        `json:"poster_path"`
	Runtime             int           `json:"runtime"`
	Genres              []tmdbGenre   `json:"genres"`
	OriginCountry       []string      `json:"origin_country"`
	ProductionCountries []tmdbCountry `json:"production_countries"`
	Seasons             []tmdbSeason  `json:"seasons"`
	Credits             struct {
		Cast []tmdbCredit `json:"cast"`
		Crew []tmdbCredit `json:"crew"`
	} `json:"credits"`
	ExternalIDs struct {
		IMDbID     string `json:"imdb_id"`
		WikidataID string `json:"wikidata_id"`
	} `json:"external_ids"`
	AlternateTitles struct {
		Titles []struct {
			Title string `json:"title"`
		} `json:"titles"`
		Results []struct {
			Title string `json:"title"`
		} `json:"results"`
	} `json:"alternative_titles"`
}
type ExternalMovie struct {
	ID            int    `json:"id"`
	Kind          string `json:"kind"`
	Title         string `json:"title"`
	OriginalTitle string `json:"original_title"`
	Date          string `json:"date"`
	PosterURL     string `json:"poster_url"`
}

var validImagePath = regexp.MustCompile("^/[A-Za-z0-9_-]+[.](jpg|jpeg|png|webp)$")

func tmdbImage(path, size string) string {
	if !validImagePath.MatchString(path) {
		return ""
	}
	return "https://image.tmdb.org/t/p/" + size + path
}
func firstValue(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
func tmdbDate(s string) string {
	if _, err := time.Parse("2006-01-02", s); err != nil {
		return ""
	}
	return s
}
func tmdbYear(s string) *int {
	if t, err := time.Parse("2006-01-02", s); err == nil {
		v := t.Year()
		return &v
	}
	return nil
}
func positive(n int) *int {
	if n <= 0 {
		return nil
	}
	return &n
}
func (w tmdbWork) external(kind string) ExternalMovie {
	return ExternalMovie{ID: w.ID, Kind: kind, Title: firstValue(w.Title, w.Name), OriginalTitle: firstValue(w.OriginalTitle, w.OriginalName), Date: tmdbDate(firstValue(w.ReleaseDate, w.FirstAirDate)), PosterURL: tmdbImage(w.PosterPath, "w342")}
}
func (t *TMDBClient) Search(ctx context.Context, kind, q string, page int) ([]ExternalMovie, error) {
	q = strings.TrimSpace(q)
	if q == "" || len([]rune(q)) > 200 {
		return nil, apperr.BadRequest("movies.invalid_search", "Invalid search query")
	}
	return t.results(ctx, kind, "/search/", page, url.Values{"query": {q}})
}
func (t *TMDBClient) Discover(ctx context.Context, kind string, page int) ([]ExternalMovie, error) {
	return t.results(ctx, kind, "/discover/", page, url.Values{"sort_by": {"popularity.desc"}})
}
func (t *TMDBClient) results(ctx context.Context, kind, path string, page int, q url.Values) ([]ExternalMovie, error) {
	result := []ExternalMovie{}
	if !validTMDBKind(kind) || page < 1 || page > 500 {
		return result, apperr.BadRequest("movies.invalid_search", "Invalid external search")
	}
	q.Set("language", "zh-CN")
	q.Set("include_adult", "false")
	q.Set("page", strconv.Itoa(page))
	var resp struct {
		Results []tmdbWork `json:"results"`
	}
	if err := t.get(ctx, path+kind, q, &resp); err != nil {
		return result, err
	}
	for _, w := range resp.Results {
		if w.ID > 0 && !w.Adult {
			result = append(result, w.external(kind))
		}
	}
	return result, nil
}
func (t *TMDBClient) Details(ctx context.Context, kind string, id int) (tmdbWork, error) {
	var w tmdbWork
	if !validTMDBKind(kind) || id <= 0 {
		return w, apperr.BadRequest("movies.invalid_source", "Invalid source ID")
	}
	path := "/" + kind + "/" + strconv.Itoa(id)
	err := t.get(ctx, path, url.Values{"language": {"zh-CN"}, "append_to_response": {"credits,external_ids,alternative_titles"}}, &w)
	if err != nil {
		return w, err
	}
	if w.ID != id || w.Adult || strings.TrimSpace(firstValue(w.Title, w.Name)) == "" {
		return w, apperr.BadRequest("movies.invalid_source", "Unsupported or invalid external work")
	}
	if len(w.Seasons) > 150 {
		return w, apperr.BadRequest("movies.import_too_large", "Too many seasons for a single import")
	}
	if kind == "tv" {
		for i := range w.Seasons {
			var season tmdbSeason
			number := w.Seasons[i].Number
			if number < 0 {
				return w, apperr.BadRequest("movies.invalid_source", "Invalid season number")
			}
			if err := t.get(ctx, path+"/season/"+strconv.Itoa(number), url.Values{"language": {"zh-CN"}}, &season); err != nil {
				return w, err
			}
			if season.Number != number || len(season.Episodes) > 2000 {
				return w, apperr.BadRequest("movies.invalid_source", "Invalid season data")
			}
			w.Seasons[i] = season
		}
	}
	return w, nil
}
func tmdbGenreCode(id int) string {
	return map[int]string{28: "action", 12: "adventure", 16: "animation", 35: "comedy", 80: "crime", 99: "documentary", 18: "drama", 10751: "family", 14: "fantasy", 36: "history", 27: "horror", 10402: "music", 9648: "mystery", 10749: "romance", 878: "science_fiction", 10770: "tv_movie", 53: "thriller", 10752: "war", 37: "western", 10759: "action_adventure", 10762: "kids", 10763: "news", 10764: "reality", 10765: "science_fiction_fantasy", 10766: "soap", 10767: "talk", 10768: "war_politics"}[id]
}
