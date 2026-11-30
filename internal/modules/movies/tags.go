package movies

import (
	"atoman/internal/platform/apperr"
	"context"
	"strings"
	"unicode"
)

type MovieTag struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

func normalizeTags(tags []string) ([]string, error) {
	if len(tags) > 32 {
		return nil, apperr.BadRequest("movies.invalid_tags", "At most 32 tags")
	}
	out := []string{}
	seen := map[string]bool{}
	for _, tag := range tags {
		t := strings.ToLower(strings.TrimSpace(tag))
		if t == "" || len([]rune(t)) > 48 || strings.ContainsFunc(t, unicode.IsControl) {
			return nil, apperr.BadRequest("movies.invalid_tags", "Tags must contain 1 to 48 characters")
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *Service) ListTags(ctx context.Context, q string) ([]MovieTag, error) {
	q = strings.TrimSpace(q)
	out := []MovieTag{}
	if len([]rune(q)) > 100 {
		return out, apperr.BadRequest("movies.invalid_tags", "Tag search is too long")
	}
	err := s.db.WithContext(ctx).Raw(`SELECT tag.name, count(DISTINCT w.id) AS count
 FROM movie_works w CROSS JOIN LATERAL jsonb_array_elements_text(CASE WHEN jsonb_typeof(w.genres)='array' THEN w.genres ELSE '[]'::jsonb END) AS tag(name)
 WHERE w.deleted_at IS NULL AND w.lifecycle_status='active' AND btrim(tag.name)<>'' AND tag.name ILIKE ?
 GROUP BY tag.name ORDER BY count DESC,tag.name ASC LIMIT 500`, likePattern(q)).Scan(&out).Error
	return out, err
}
