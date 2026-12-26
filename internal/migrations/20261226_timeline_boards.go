package migrations

import "gorm.io/gorm"

// RunTimelineBoardsMigration creates additive tables for the general-purpose
// timeline organizing module (/timeline -> /api/v1/timeline/*), completely
// separate from the historical chronicle tables (timeline_events, etc.).
func RunTimelineBoardsMigration(db *gorm.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS timeline_boards (
			id UUID PRIMARY KEY,
			user_id UUID NOT NULL,
			title TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			template_key TEXT NOT NULL DEFAULT 'blank',
			axis_mode TEXT NOT NULL DEFAULT 'gregorian',
			secondary_calendar TEXT NOT NULL DEFAULT 'none',
			timezone TEXT NOT NULL DEFAULT 'Asia/Shanghai',
			calendar_config JSONB NOT NULL DEFAULT '{}'::jsonb,
			visibility TEXT NOT NULL DEFAULT 'private',
			share_token TEXT NOT NULL DEFAULT '',
			tags JSONB NOT NULL DEFAULT '[]'::jsonb,
			tag_colors JSONB NOT NULL DEFAULT '{}'::jsonb,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			deleted_at TIMESTAMPTZ
		)`,
		`CREATE INDEX IF NOT EXISTS idx_timeline_boards_user_id ON timeline_boards (user_id) WHERE deleted_at IS NULL`,
		`CREATE INDEX IF NOT EXISTS idx_timeline_boards_visibility_updated ON timeline_boards (visibility, updated_at DESC) WHERE deleted_at IS NULL`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_timeline_boards_share_token ON timeline_boards (share_token) WHERE share_token <> '' AND deleted_at IS NULL`,

		`CREATE TABLE IF NOT EXISTS timeline_board_lanes (
			id UUID PRIMARY KEY,
			board_id UUID NOT NULL REFERENCES timeline_boards(id) ON DELETE CASCADE,
			title TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			color TEXT NOT NULL DEFAULT '#2563eb',
			sort_order INT NOT NULL DEFAULT 0,
			collapsed BOOLEAN NOT NULL DEFAULT FALSE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_timeline_board_lanes_board_order ON timeline_board_lanes (board_id, sort_order, created_at)`,

		`CREATE TABLE IF NOT EXISTS timeline_board_nodes (
			id UUID PRIMARY KEY,
			board_id UUID NOT NULL REFERENCES timeline_boards(id) ON DELETE CASCADE,
			lane_id UUID REFERENCES timeline_board_lanes(id) ON DELETE SET NULL,
			node_kind TEXT NOT NULL DEFAULT 'event',
			title TEXT NOT NULL,
			body TEXT NOT NULL DEFAULT '',
			cover_url TEXT NOT NULL DEFAULT '',
			scheduled BOOLEAN NOT NULL DEFAULT FALSE,
			start_value JSONB NOT NULL DEFAULT '{}'::jsonb,
			end_value JSONB,
			start_sort_key DOUBLE PRECISION,
			end_sort_key DOUBLE PRECISION,
			sort_order INT NOT NULL DEFAULT 0,
			color TEXT NOT NULL DEFAULT '',
			tags JSONB NOT NULL DEFAULT '[]'::jsonb,
			sources JSONB NOT NULL DEFAULT '[]'::jsonb,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_timeline_board_nodes_board_sort ON timeline_board_nodes (board_id, scheduled, start_sort_key, sort_order)`,
		`CREATE INDEX IF NOT EXISTS idx_timeline_board_nodes_lane ON timeline_board_nodes (lane_id)`,

		`CREATE TABLE IF NOT EXISTS timeline_board_edges (
			id UUID PRIMARY KEY,
			board_id UUID NOT NULL REFERENCES timeline_boards(id) ON DELETE CASCADE,
			source_node_id UUID NOT NULL REFERENCES timeline_board_nodes(id) ON DELETE CASCADE,
			target_node_id UUID NOT NULL REFERENCES timeline_board_nodes(id) ON DELETE CASCADE,
			relation_type TEXT NOT NULL DEFAULT 'causes',
			label TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			UNIQUE (board_id, source_node_id, target_node_id, relation_type)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_timeline_board_edges_board ON timeline_board_edges (board_id)`,

		`CREATE TABLE IF NOT EXISTS timeline_board_links (
			id UUID PRIMARY KEY,
			board_id UUID NOT NULL REFERENCES timeline_boards(id) ON DELETE CASCADE,
			node_id UUID NOT NULL REFERENCES timeline_board_nodes(id) ON DELETE CASCADE,
			target_kind TEXT NOT NULL,
			target_id TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL,
			subtitle TEXT NOT NULL DEFAULT '',
			url TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_timeline_board_links_board_node ON timeline_board_links (board_id, node_id)`,
	}
	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}
