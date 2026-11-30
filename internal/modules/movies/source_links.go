package movies

import "atoman/internal/model"

type PublicMovieSource struct {
	Provider   string `json:"provider"`
	ExternalID string `json:"external_id"`
	URL        string `json:"url"`
	Imported   bool   `json:"imported"`
}

// Generate links from validated identifiers only; never emit user-supplied URLs.
func publicMovieSources(rows []model.MovieExternalWorkID) []PublicMovieSource {
	sources := []PublicMovieSource{}
	verifiedTMDB := false
	for _, r := range rows {
		if r.Provider == "tmdb" && validTMDBKind(r.Namespace) && wdNumber.MatchString(r.ExternalID) {
			verifiedTMDB = true
		}
	}
	for _, r := range rows {
		item := PublicMovieSource{Provider: r.Provider, ExternalID: r.ExternalID}
		switch r.Provider {
		case "wikidata":
			if r.Namespace != "work" || !wdQID.MatchString(r.ExternalID) {
				continue
			}
			item.URL = "https://www.wikidata.org/wiki/" + r.ExternalID
			// Source URL identifies records actually sourced from Wikidata rather than
			// an identifier learned through a different provider.
			item.Imported = r.SourceURL == item.URL
		case "aidb":
			if !aidbDataset.MatchString(r.Namespace) || !wdQID.MatchString(r.ExternalID) {
				continue
			}
			item.URL = "https://aidb.si/d/" + r.Namespace
			item.Imported = true
		case "commons_poster":
			if r.Namespace != "file" || !wdNumber.MatchString(r.ExternalID) {
				continue
			}
			item.URL = "https://commons.wikimedia.org/?curid=" + r.ExternalID
			item.Imported = true
		case "zhwiki_plot":
			if r.Namespace != "revision" || !wdNumber.MatchString(r.ExternalID) {
				continue
			}
			item.URL = "https://zh.wikipedia.org/w/index.php?oldid=" + r.ExternalID
			item.Imported = true
		case "wikidata_snapshot":
			if r.Namespace != "20260928" || !wdQID.MatchString(r.ExternalID) {
				continue
			}
			item.URL = "https://www.wikidata.org/wiki/" + r.ExternalID
			item.Imported = true
		case "imdb":
			if r.Namespace != "work" || !wdIMDb.MatchString(r.ExternalID) {
				continue
			}
			item.URL = "https://www.imdb.com/title/" + r.ExternalID + "/"
		case "tmdb", "wikidata_tmdb":
			if !validTMDBKind(r.Namespace) || !wdNumber.MatchString(r.ExternalID) || (r.Provider == "wikidata_tmdb" && verifiedTMDB) {
				continue
			}
			item.URL = "https://www.themoviedb.org/" + r.Namespace + "/" + r.ExternalID
			item.Imported = r.Provider == "tmdb"
			item.Provider = "tmdb"
		default:
			continue
		}
		sources = append(sources, item)
	}
	return sources
}
