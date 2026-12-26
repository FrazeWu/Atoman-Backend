package migrations

import "gorm.io/gorm"

// RunTimelineBoardsP1Migration extends only the additive timeline_board* tables
// with narrative ordering, nesting, custom fields, saved views, relative anchors,
// and in-board entities/roles. It never touches existing history/feed tables.
func RunTimelineBoardsP1Migration(db *gorm.DB) error {
	stmts := []string{
		`ALTER TABLE timeline_boards ADD COLUMN IF NOT EXISTS field_defs JSONB NOT NULL DEFAULT '[]'::jsonb`,
		`ALTER TABLE timeline_boards ADD COLUMN IF NOT EXISTS saved_views JSONB NOT NULL DEFAULT '[]'::jsonb`,

		`ALTER TABLE timeline_board_nodes ADD COLUMN IF NOT EXISTS parent_node_id UUID REFERENCES timeline_board_nodes(id) ON DELETE SET NULL`,
		`ALTER TABLE timeline_board_nodes ADD COLUMN IF NOT EXISTS narrative_order INT NOT NULL DEFAULT 0`,
		`ALTER TABLE timeline_board_nodes ADD COLUMN IF NOT EXISTS custom_fields JSONB NOT NULL DEFAULT '{}'::jsonb`,
		`ALTER TABLE timeline_board_nodes ADD COLUMN IF NOT EXISTS anchor_node_id UUID REFERENCES timeline_board_nodes(id) ON DELETE SET NULL`,
		`ALTER TABLE timeline_board_nodes ADD COLUMN IF NOT EXISTS anchor_offset_days INT NOT NULL DEFAULT 0`,
		`CREATE INDEX IF NOT EXISTS idx_timeline_board_nodes_parent ON timeline_board_nodes (parent_node_id) WHERE parent_node_id IS NOT NULL`,
		`CREATE INDEX IF NOT EXISTS idx_timeline_board_nodes_anchor ON timeline_board_nodes (anchor_node_id) WHERE anchor_node_id IS NOT NULL`,

		`CREATE TABLE IF NOT EXISTS timeline_board_entities (
			id UUID PRIMARY KEY,
			board_id UUID NOT NULL REFERENCES timeline_boards(id) ON DELETE CASCADE,
			kind TEXT NOT NULL DEFAULT 'person',
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			color TEXT NOT NULL DEFAULT '#2563eb',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_timeline_board_entities_board ON timeline_board_entities (board_id)`,

		`CREATE TABLE IF NOT EXISTS timeline_board_node_entities (
			id UUID PRIMARY KEY,
			board_id UUID NOT NULL REFERENCES timeline_boards(id) ON DELETE CASCADE,
			node_id UUID NOT NULL REFERENCES timeline_board_nodes(id) ON DELETE CASCADE,
			entity_id UUID NOT NULL REFERENCES timeline_board_entities(id) ON DELETE CASCADE,
			role TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			UNIQUE (node_id, entity_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_timeline_board_node_entities_board ON timeline_board_node_entities (board_id)`,
	}
	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}
