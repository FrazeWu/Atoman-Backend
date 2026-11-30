package movies

import (
	"context"
	"time"
)

type SitemapItem struct {
	Path         string     `json:"path"`
	LastModified *time.Time `json:"last_modified,omitempty"`
}

func (s *Service) Sitemap(ctx context.Context) ([]SitemapItem, error) {
	rows := []SitemapItem{}
	q := `SELECT path,last_modified FROM (SELECT '/movies/work/' || id::text AS path, updated_at AS last_modified FROM movie_works WHERE deleted_at IS NULL AND lifecycle_status = 'active' ORDER BY CASE WHEN id IN (SELECT work_id FROM movie_zhwiki_titles UNION SELECT work_id FROM movie_bangumi_matches WHERE match_status='work_match' AND chinese_title<>'') THEN 0 ELSE 1 END, release_year DESC NULLS LAST, id LIMIT 4000) movie_sample
 UNION ALL SELECT '/movies/person/' || id::text, updated_at FROM movie_people WHERE deleted_at IS NULL AND lifecycle_status = 'active'
 UNION ALL SELECT '/movies/list/' || m.id::text, m.updated_at FROM movie_lists m JOIN "Users" u ON u.uuid = m.user_id AND u.deleted_at IS NULL AND u.is_active = true WHERE m.deleted_at IS NULL AND m.public = true
 ORDER BY path LIMIT 5000`
	err := s.db.WithContext(ctx).Raw(q).Scan(&rows).Error
	return rows, err
}
