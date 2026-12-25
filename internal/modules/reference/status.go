package reference

import (
	"encoding/json"
	"strings"

	"atoman/internal/model"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Status describes why a stored reference does (not) render as a live card.
const (
	StatusOK        = "ok"
	StatusDeleted   = "deleted"
	StatusHidden    = "hidden"
	StatusForbidden = "forbidden"

	snapshotMaxRunes = 200
)

// probeModels lists, per target type, the models whose tables may hold the target row.
// Types that are not listed are reported as hidden because their rows cannot be probed by id.
var probeModels = map[string][]any{
	"short_note":          {&model.ShortNote{}},
	"thread":              {&model.ForumTopic{}},
	"debate":              {&model.Debate{}},
	"feed":                {&model.FeedSource{}},
	"article":             {&model.FeedItem{}},
	"artist":              {&model.Artist{}},
	"album":               {&model.Album{}},
	"song":                {&model.Song{}},
	"playlist":            {&model.Playlist{}},
	"podcast":             {&model.Channel{}},
	"channel":             {&model.Channel{}},
	"person":              {&model.TimelinePerson{}},
	"event":               {&model.TimelineEvent{}},
	"timeline_collection": {&model.TimelineCollection{}},
	"timeline_place":      {&model.TimelinePlace{}},
	"timeline_polity":     {&model.TimelinePolity{}},
	"comment":             {&model.CommentEntry{}},
	"post":                {&model.Post{}},
	"collection":          {&model.Collection{}},
}

// classifyUnavailable explains an unresolvable target: deleted (row gone or soft-deleted),
// forbidden (exists but is private to someone else) or hidden (exists but not visible).
func (r *Registry) classifyUnavailable(targetType string, id uuid.UUID) string {
	models, ok := probeModels[targetType]
	if !ok {
		return StatusHidden
	}
	tables := make([]string, 0, len(models)+1)
	for _, m := range models {
		stmt := &gorm.Statement{DB: r.db}
		if err := stmt.Parse(m); err == nil && stmt.Schema != nil {
			tables = append(tables, stmt.Schema.Table)
		}
	}
	if targetType == "post" {
		tables = append(tables, "content_entries")
	}
	if targetType == "collection" {
		tables = append(tables, "content_collections")
	}
	for _, table := range tables {
		if !r.db.Migrator().HasTable(table) {
			continue
		}
		var raw string
		res := r.db.Raw("SELECT to_jsonb(t)::text FROM "+quoteIdent(table)+" t WHERE t.id = ? LIMIT 1", id).Scan(&raw)
		if res.Error != nil {
			return StatusHidden
		}
		if res.RowsAffected == 0 || raw == "" {
			continue
		}
		return statusFromRow(raw)
	}
	return StatusDeleted
}

func statusFromRow(raw string) string {
	var row map[string]any
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		return StatusHidden
	}
	if v, ok := row["deleted_at"]; ok && v != nil {
		return StatusDeleted
	}
	if s, ok := row["status"].(string); ok && strings.Contains(strings.ToLower(s), "deleted") {
		return StatusDeleted
	}
	if v, ok := row["visibility"].(string); ok && v != "" && v != "public" {
		return StatusForbidden
	}
	if v, ok := row["is_public"].(bool); ok && !v {
		return StatusForbidden
	}
	return StatusHidden
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func snapshotText(value string) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= snapshotMaxRunes {
		return string(runes)
	}
	return string(runes[:snapshotMaxRunes])
}

// ApplySnapshot stores the title and excerpt the target had when it was cited.
func ApplySnapshot(row *model.ContentReference, target Target) {
	row.SnapshotTitle = snapshotText(target.Label)
	row.SnapshotExcerpt = snapshotText(target.Excerpt)
}

// unavailableItem fills an unresolved reference with its status and the stored snapshot.
func (r *Registry) unavailableItem(item *ResolvedReference, row model.ContentReference) {
	item.Status = r.classifyUnavailable(row.TargetType, row.TargetID)
	item.Label = row.SnapshotTitle
	item.Excerpt = row.SnapshotExcerpt
	if !row.CreatedAt.IsZero() {
		cited := row.CreatedAt
		item.CitedAt = &cited
	}
}
