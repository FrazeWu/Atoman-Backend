package migrations

import (
	"fmt"

	"gorm.io/gorm"
)

type wave2IndexSpec struct {
	table      string
	name       string
	postgres   string
	compatible string
}

var wave2IndexSpecs = []wave2IndexSpec{
	{
		table:      "notifications",
		name:       "idx_notifications_recipient_feed",
		postgres:   `CREATE INDEX IF NOT EXISTS idx_notifications_recipient_feed ON notifications (recipient_id, created_at DESC, id DESC) WHERE deleted_at IS NULL`,
		compatible: `CREATE INDEX IF NOT EXISTS idx_notifications_recipient_feed ON notifications (recipient_id, created_at, id)`,
	},
	{
		table:      "notifications",
		name:       "idx_notifications_recipient_unread_created",
		postgres:   `CREATE INDEX IF NOT EXISTS idx_notifications_recipient_unread_created ON notifications (recipient_id, created_at DESC) WHERE read_at IS NULL AND deleted_at IS NULL`,
		compatible: `CREATE INDEX IF NOT EXISTS idx_notifications_recipient_unread_created ON notifications (recipient_id, read_at, created_at)`,
	},
	{
		table:      "dm_conversations",
		name:       "idx_dm_conversations_part_a_recent",
		postgres:   `CREATE INDEX IF NOT EXISTS idx_dm_conversations_part_a_recent ON dm_conversations (participant_a_type, participant_a, last_message_at DESC, updated_at DESC) WHERE deleted_at IS NULL`,
		compatible: `CREATE INDEX IF NOT EXISTS idx_dm_conversations_part_a_recent ON dm_conversations (participant_a_type, participant_a, last_message_at, updated_at)`,
	},
	{
		table:      "dm_conversations",
		name:       "idx_dm_conversations_part_b_recent",
		postgres:   `CREATE INDEX IF NOT EXISTS idx_dm_conversations_part_b_recent ON dm_conversations (participant_b_type, participant_b, last_message_at DESC, updated_at DESC) WHERE deleted_at IS NULL`,
		compatible: `CREATE INDEX IF NOT EXISTS idx_dm_conversations_part_b_recent ON dm_conversations (participant_b_type, participant_b, last_message_at, updated_at)`,
	},
	{
		table:      "dm_messages",
		name:       "idx_dm_messages_conv_unread",
		postgres:   `CREATE INDEX IF NOT EXISTS idx_dm_messages_conv_unread ON dm_messages (conversation_id, sender_id, created_at) WHERE read_at IS NULL AND deleted_at IS NULL`,
		compatible: `CREATE INDEX IF NOT EXISTS idx_dm_messages_conv_unread ON dm_messages (conversation_id, sender_id, read_at, created_at)`,
	},
	{
		table:      "auth_sessions",
		name:       "idx_auth_sessions_user_active",
		postgres:   `CREATE INDEX IF NOT EXISTS idx_auth_sessions_user_active ON auth_sessions (user_id, last_active_at DESC) WHERE revoked_at IS NULL`,
		compatible: `CREATE INDEX IF NOT EXISTS idx_auth_sessions_user_active ON auth_sessions (user_id, revoked_at, last_active_at)`,
	},
	{
		table:      "auth_sessions",
		name:       "idx_auth_sessions_active_expires",
		postgres:   `CREATE INDEX IF NOT EXISTS idx_auth_sessions_active_expires ON auth_sessions (expires_at) WHERE revoked_at IS NULL`,
		compatible: `CREATE INDEX IF NOT EXISTS idx_auth_sessions_active_expires ON auth_sessions (revoked_at, expires_at)`,
	},
	{
		table:      "paper_compile_jobs",
		name:       "idx_paper_compile_owner_created",
		postgres:   `CREATE INDEX IF NOT EXISTS idx_paper_compile_owner_created ON paper_compile_jobs (owner_id, status, created_at DESC)`,
		compatible: `CREATE INDEX IF NOT EXISTS idx_paper_compile_owner_created ON paper_compile_jobs (owner_id, status, created_at)`,
	},
	{
		table:      "content_entries",
		name:       "idx_content_entries_public_feed_order",
		postgres:   `CREATE INDEX IF NOT EXISTS idx_content_entries_public_feed_order ON content_entries (kind, published_at DESC, created_at DESC, id DESC) WHERE deleted_at IS NULL AND status = 'published' AND COALESCE(visibility, '') IN ('', 'public')`,
		compatible: `CREATE INDEX IF NOT EXISTS idx_content_entries_public_feed_order ON content_entries (kind, status, visibility, published_at, created_at, id)`,
	},
}

// RunPerfWave2Indexes adds composite and partial indexes across high-traffic
// operational tables while staying idempotent across PostgreSQL and SQLite.
func RunPerfWave2Indexes(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	isPostgres := db.Dialector.Name() == "postgres" || db.Dialector.Name() == "pgx"
	for _, spec := range wave2IndexSpecs {
		if !db.Migrator().HasTable(spec.table) {
			continue
		}
		stmt := spec.compatible
		if isPostgres {
			stmt = spec.postgres
		}
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("create index %s on %s: %w", spec.name, spec.table, err)
		}
	}
	return nil
}
