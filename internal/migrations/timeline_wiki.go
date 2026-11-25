package migrations

import (
	"encoding/json"
	"fmt"
	"strings"

	"atoman/internal/model"
	timelinecore "atoman/internal/timeline"

	"gorm.io/gorm"
)

// RunTimelineWikiMigration normalizes historical dates/sources, prepares PostGIS geometry columns
// and GIST indexes under PostgreSQL, and keeps SQLite unit test environments compatible.
func RunTimelineWikiMigration(db *gorm.DB) error {
	if db.Dialector.Name() == "postgres" {
		if err := ensureTimelinePostGIS(db); err != nil {
			return err
		}
	}

	if err := backfillLegacyTimelineRows(db); err != nil {
		return err
	}

	if db.Dialector.Name() == "postgres" {
		if err := ensureTimelineIndexes(db); err != nil {
			return err
		}
	}
	return nil
}

func postgisSchemaIfAvailable(db *gorm.DB) (string, bool, error) {
	var available int64
	if err := db.Raw(`SELECT COUNT(*) FROM pg_available_extensions WHERE name = 'postgis'`).Scan(&available).Error; err != nil {
		return "", false, err
	}
	if available == 0 {
		return "", false, nil
	}
	if err := db.Exec(`CREATE EXTENSION IF NOT EXISTS postgis SCHEMA public`).Error; err != nil {
		// Fallback without explicit schema if already installed elsewhere.
		if fallbackErr := db.Exec(`CREATE EXTENSION IF NOT EXISTS postgis`).Error; fallbackErr != nil {
			return "", false, fmt.Errorf("enable postgis extension: %w", err)
		}
	}
	var extSchema string
	if err := db.Raw(`SELECT n.nspname
		FROM pg_extension e
		JOIN pg_namespace n ON n.oid = e.extnamespace
		WHERE e.extname = 'postgis'`).Scan(&extSchema).Error; err != nil {
		return "", false, fmt.Errorf("resolve postgis schema: %w", err)
	}
	if extSchema == "" {
		return "", false, nil
	}
	return quotePostgresIdentifier(extSchema), true, nil
}

func ensureTimelinePostGIS(db *gorm.DB) error {
	pgSchema, ok, err := postgisSchemaIfAvailable(db)
	if err != nil || !ok {
		return err
	}

	alters := []struct {
		table string
		ddl   string
	}{
		{"timeline_places", fmt.Sprintf(`ALTER TABLE timeline_places ADD COLUMN IF NOT EXISTS geom %s.geometry(Point, 4326)`, pgSchema)},
		{"timeline_events", fmt.Sprintf(`ALTER TABLE timeline_events ADD COLUMN IF NOT EXISTS geom %s.geometry(Point, 4326)`, pgSchema)},
		{"person_locations", fmt.Sprintf(`ALTER TABLE person_locations ADD COLUMN IF NOT EXISTS geom %s.geometry(Point, 4326)`, pgSchema)},
		{"person_locations", fmt.Sprintf(`ALTER TABLE person_locations ADD COLUMN IF NOT EXISTS route_geom %s.geometry(LineString, 4326)`, pgSchema)},
		{"timeline_geo_features", fmt.Sprintf(`ALTER TABLE timeline_geo_features ADD COLUMN IF NOT EXISTS feature_geom %s.geometry(Geometry, 4326)`, pgSchema)},
	}
	for _, stmt := range alters {
		if !db.Migrator().HasTable(stmt.table) {
			continue
		}
		if err := db.Exec(stmt.ddl).Error; err != nil {
			return fmt.Errorf("postgis alter %s: %w", stmt.table, err)
		}
	}

	syncs := []struct {
		table string
		sql   string
	}{
		{"timeline_places", fmt.Sprintf(`UPDATE timeline_places SET geom = %s.ST_SetSRID(%s.ST_MakePoint(longitude, latitude), 4326) WHERE geom IS NULL AND deleted_at IS NULL`, pgSchema, pgSchema)},
		{"timeline_events", fmt.Sprintf(`UPDATE timeline_events SET geom = %s.ST_SetSRID(%s.ST_MakePoint(longitude, latitude), 4326) WHERE geom IS NULL AND latitude IS NOT NULL AND longitude IS NOT NULL AND deleted_at IS NULL`, pgSchema, pgSchema)},
		{"person_locations", fmt.Sprintf(`UPDATE person_locations SET geom = %s.ST_SetSRID(%s.ST_MakePoint(longitude, latitude), 4326) WHERE geom IS NULL AND deleted_at IS NULL`, pgSchema, pgSchema)},
		{"timeline_geo_features", fmt.Sprintf(`UPDATE timeline_geo_features SET feature_geom = %s.ST_SetSRID(%s.ST_GeomFromGeoJSON(geo_json_text), 4326) WHERE feature_geom IS NULL AND geo_json_text <> '' AND deleted_at IS NULL`, pgSchema, pgSchema)},
	}
	for _, s := range syncs {
		if !db.Migrator().HasTable(s.table) {
			continue
		}
		// Column names may be geojson_text depending on GORM snake_case; tolerate check via HasColumn.
		if s.table == "timeline_geo_features" && !db.Migrator().HasColumn(&model.TimelineGeoFeature{}, "GeoJSONText") {
			continue
		}
		if s.table == "timeline_geo_features" && db.Migrator().HasColumn(&model.TimelineGeoFeature{}, "geojson_text") {
			s.sql = strings.ReplaceAll(s.sql, "geo_json_text", "geojson_text")
		} else if s.table == "timeline_geo_features" && db.Migrator().HasColumn(&model.TimelineGeoFeature{}, "geo_json_text") {
			// keep geo_json_text
		} else if s.table == "timeline_geo_features" {
			continue
		}
		if err := db.Exec(s.sql).Error; err != nil {
			return fmt.Errorf("postgis backfill %s: %w", s.table, err)
		}
	}

	indexes := []struct {
		table string
		sql   string
	}{
		{"timeline_places", `CREATE INDEX IF NOT EXISTS idx_timeline_places_geom_gist ON timeline_places USING GIST (geom)`},
		{"timeline_events", `CREATE INDEX IF NOT EXISTS idx_timeline_events_geom_gist ON timeline_events USING GIST (geom)`},
		{"person_locations", `CREATE INDEX IF NOT EXISTS idx_person_locations_geom_gist ON person_locations USING GIST (geom)`},
		{"timeline_geo_features", `CREATE INDEX IF NOT EXISTS idx_timeline_geo_features_geom_gist ON timeline_geo_features USING GIST (feature_geom)`},
	}
	for _, idx := range indexes {
		if db.Migrator().HasTable(idx.table) {
			if err := db.Exec(idx.sql).Error; err != nil {
				return fmt.Errorf("postgis index %s: %w", idx.table, err)
			}
		}
	}
	return nil
}

func ensureTimelineIndexes(db *gorm.DB) error {
	stmts := []struct {
		table string
		sql   string
	}{
		{"timeline_events", `CREATE INDEX IF NOT EXISTS idx_timeline_events_sort_id ON timeline_events (start_sort_key, id) WHERE deleted_at IS NULL`},
		{"timeline_geo_features", `CREATE INDEX IF NOT EXISTS idx_timeline_geo_features_years ON timeline_geo_features (layer_id, valid_from_year, valid_to_year) WHERE deleted_at IS NULL`},
		{"timeline_person_aliases", `CREATE INDEX IF NOT EXISTS idx_timeline_person_aliases_lower ON timeline_person_aliases (LOWER(alias))`},
		{"timeline_place_names", `CREATE INDEX IF NOT EXISTS idx_timeline_place_names_lower ON timeline_place_names (LOWER(name))`},
	}
	for _, stmt := range stmts {
		if db.Migrator().HasTable(stmt.table) {
			if err := db.Exec(stmt.sql).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func backfillLegacyTimelineRows(db *gorm.DB) error {
	if db.Migrator().HasTable(&model.TimelineEvent{}) {
		var events []model.TimelineEvent
		if err := db.Where("start_sort_key = 0 OR start_year = 0 OR is_public = ?", false).Find(&events).Error; err != nil {
			return err
		}
		for _, ev := range events {
			updates := map[string]any{"is_public": true}
			if ev.StartYear == 0 && !ev.EventDate.IsZero() {
				y := ev.EventDate.Year()
				if y == 0 {
					y = -1
				}
				m := int(ev.EventDate.Month())
				d := ev.EventDate.Day()
				hd := timelinecore.HistoricalDate{Year: y, Month: &m, Day: &d, Precision: "day"}
				_ = hd.Normalize()
				updates["start_year"] = hd.Year
				updates["start_month"] = hd.Month
				updates["start_day"] = hd.Day
				updates["start_precision"] = hd.Precision
				updates["start_sort_key"] = timelinecore.ComputeSortKey(hd)
			}
			if ev.EndDate != nil && ev.EndYear == nil {
				ey := ev.EndDate.Year()
				if ey != 0 {
					em := int(ev.EndDate.Month())
					ed := ev.EndDate.Day()
					ehd := timelinecore.HistoricalDate{Year: ey, Month: &em, Day: &ed, Precision: "day"}
					_ = ehd.Normalize()
					k := timelinecore.ComputeSortKey(ehd)
					updates["end_year"] = ehd.Year
					updates["end_month"] = ehd.Month
					updates["end_day"] = ehd.Day
					updates["end_precision"] = ehd.Precision
					updates["end_sort_key"] = k
				}
			}
			if len(ev.SourcesJSON) == 0 || string(ev.SourcesJSON) == "[]" {
				if src := strings.TrimSpace(ev.Source); src != "" {
					raw, _ := json.Marshal([]map[string]string{{"title": src, "source_type": "legacy"}})
					updates["sources_json"] = json.RawMessage(raw)
				}
			}
			if strings.TrimSpace(ev.ProtectionLevel) == "" {
				updates["protection_level"] = "open"
			}
			if err := db.Model(&model.TimelineEvent{}).Where("id = ?", ev.ID).Updates(updates).Error; err != nil {
				return err
			}
		}
	}

	if db.Migrator().HasTable(&model.TimelinePerson{}) {
		var persons []model.TimelinePerson
		if err := db.Where("is_public = ? OR (birth_date IS NOT NULL AND birth_year IS NULL)", false).Find(&persons).Error; err != nil {
			return err
		}
		for _, p := range persons {
			updates := map[string]any{"is_public": true}
			if p.BirthDate != nil && p.BirthYear == nil && p.BirthDate.Year() != 0 {
				y := p.BirthDate.Year()
				m := int(p.BirthDate.Month())
				d := p.BirthDate.Day()
				hd := timelinecore.HistoricalDate{Year: y, Month: &m, Day: &d, Precision: "day"}
				_ = hd.Normalize()
				k := timelinecore.ComputeSortKey(hd)
				updates["birth_year"] = hd.Year
				updates["birth_month"] = hd.Month
				updates["birth_day"] = hd.Day
				updates["birth_precision"] = hd.Precision
				updates["birth_sort_key"] = k
			}
			if p.DeathDate != nil && p.DeathYear == nil && p.DeathDate.Year() != 0 {
				y := p.DeathDate.Year()
				m := int(p.DeathDate.Month())
				d := p.DeathDate.Day()
				hd := timelinecore.HistoricalDate{Year: y, Month: &m, Day: &d, Precision: "day"}
				_ = hd.Normalize()
				k := timelinecore.ComputeSortKey(hd)
				updates["death_year"] = hd.Year
				updates["death_month"] = hd.Month
				updates["death_day"] = hd.Day
				updates["death_precision"] = hd.Precision
				updates["death_sort_key"] = k
			}
			if err := db.Model(&model.TimelinePerson{}).Where("id = ?", p.ID).Updates(updates).Error; err != nil {
				return err
			}
		}
	}

	if db.Migrator().HasTable(&model.PersonLocation{}) {
		var locs []model.PersonLocation
		if err := db.Where("start_sort_key = 0 OR start_year = 0").Find(&locs).Error; err != nil {
			return err
		}
		for _, l := range locs {
			if l.Date.IsZero() {
				continue
			}
			y := l.Date.Year()
			if y == 0 {
				continue
			}
			m := int(l.Date.Month())
			d := l.Date.Day()
			hd := timelinecore.HistoricalDate{Year: y, Month: &m, Day: &d, Precision: "day"}
			_ = hd.Normalize()
			updates := map[string]any{
				"start_year":      hd.Year,
				"start_month":     hd.Month,
				"start_day":       hd.Day,
				"start_precision": hd.Precision,
				"start_sort_key":  timelinecore.ComputeSortKey(hd),
			}
			if err := db.Model(&model.PersonLocation{}).Where("id = ?", l.ID).Updates(updates).Error; err != nil {
				return err
			}
		}
	}
	return nil
}
