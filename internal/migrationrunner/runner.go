package migrationrunner

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"atoman/internal/migrations"
	"atoman/internal/model"
	"atoman/internal/service"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func Run(db *gorm.DB) error {
	if err := preparePostgresExtensions(db); err != nil {
		return err
	}
	if err := ensureSchemaMigrationsTable(db); err != nil {
		return err
	}
	applied, err := loadAppliedMigrations(db)
	if err != nil {
		return err
	}
	forceAll := shouldForceAllMigrations()
	steps := []migrationStep{
		{"feed source fetch state migration", migrations.RunFeedSourceFetchStateMigration},
		{"feed crawl optimization migration", migrations.RunFeedCrawlOptimizationMigration},
		{"deduplicate subscriptions", migrations.DeduplicateSubscriptions},
		{"deduplicate subscription groups", migrations.DeduplicateSubscriptionGroups},
		{"subscription unique index repair", migrations.RunSubscriptionUniqueIndex},
		{"feed item unique index repair", migrations.RunFeedItemUniqueIndex},
		{"feed source management mvp migration", migrations.Migrate20260603FeedSourceManagementMVP},
		{"blog collection post order migration", migrations.RunBlogCollectionPostOrderMigration},
		{"deduplicate blog interactions", migrations.DeduplicateBlogInteractions},
		{"auth password reset migration", migrations.RunAuthPasswordResetMigration},
		{"auth oauth migration", migrations.RunAuthOAuthMigration},
		{"unified reading list migration", migrations.RunUnifiedReadingListMigration},
		{"debate wiki migration", migrations.RunDebateWikiMigration},
		{"unified content partial-schema repair", migrations.RunUnifiedContentMigrationIfReady},
		{"music standalone songs pre-schema migration", migrations.RunMusicStandaloneSongsPreSchemaMigration},
		{"rating ten-point migration", migrations.RunRatingTenPointMigration},
	}
	preRan, preSkipped, err := runTrackedSteps(db, "pre_schema", steps, applied, forceAll)
	if err != nil {
		return err
	}
	if err := MigrateSchema(db); err != nil {
		return err
	}
	postSchemaSteps := []migrationStep{
		{"auth security migration", migrations.RunAuthSecurityMigration},
		{"unified reading list post-schema migration", migrations.RunUnifiedReadingListMigration},
		{"blog single collection migration", migrations.RunBlogSingleCollectionMigration},
		{"blog bookmark folder migration", migrations.RunBlogBookmarkFolderMigration},
		{"unified comment indexes migration", migrations.RunUnifiedCommentIndexes},
		{"legacy forum replies migration", migrations.MigrateLegacyForumReplies},
		{"blog interaction unique indexes migration", migrations.RunBlogInteractionUniqueIndexes},
		{"content protection live unique index migration", migrations.RunContentProtectionLiveUniqueIndex},
		{"subscription unique index migration", migrations.RunSubscriptionUniqueIndex},
		{"subscription group unique index migration", migrations.RunSubscriptionGroupUniqueIndex},
		{"feed item unique index migration", migrations.RunFeedItemUniqueIndex},
		{"feed reader content migration", migrations.RunFeedReaderContentMigration},
		{"feed language migration", migrations.RunFeedLanguageMigration},
		{"feed recommendation indexes migration", migrations.RunFeedRecommendationIndexes},
		{"forum draft unique index migration", migrations.RunForumDraftUniqueIndex},
		{"forum search indexes migration", migrations.RunForumSearchIndexes},
		{"blog search indexes migration", migrations.RunBlogSearchIndexes},
		{"revision unique indexes migration", migrations.RunRevisionUniqueIndexes},
		{"music album import v2 migration", migrations.RunMusicAlbumImportV2Migration},
		{"music album import media migration", migrations.RunMusicAlbumImportMediaMigration},
		{"music artist extended fields migration", migrations.RunMusicArtistExtendedFieldsMigration},
		{"music bookmarks playlists migration", migrations.RunMusicBookmarksPlaylistsMigration},
		{"music favorite playlist migration", runMusicFavoritePlaylistMigration},
		{"music play counts migration", migrations.RunMusicPlayCountsMigration},
		{"music lyrics migration", migrations.RunMusicLyricsMigration},
		{"music lyrics source migration", migrations.RunMusicLyricsSourceMigration},
		{"global search indexes migration", migrations.RunGlobalSearchIndexes},
		{"feed full text search indexes migration", migrations.RunFeedFullTextSearchIndexes},
		{"search query indexes migration", migrations.RunSearchQueryIndexes},
		{"music listening migration", migrations.RunMusicListeningMigration},
		{"music recommendation events migration", migrations.RunMusicRecommendationEventsMigration},
		{"music album artist credits migration", migrations.RunMusicAlbumArtistCreditsMigration},
		{"music song credits migration", migrations.RunMusicSongCreditsMigration},
		{"books schema migration", migrations.RunBooksMigration},
		{"books v2 resource migration", migrations.RunBooksV2Migration},
		{"books catalog integrity migration", migrations.RunBooksCatalogIntegrityMigration},
		{"user book annotations migration", migrations.MigrateUserBookAnnotations},
		{"site performance indexes migration", migrations.RunSitePerformanceIndexes},
		{"music catalog v2 migration", migrations.RunMusicCatalogV2Migration},
		{"music catalog indexes migration", migrations.RunMusicCatalogIndexesMigration},
		{"music tags migration", migrations.RunMusicTagsMigration},
		{"music tag wiki migration", migrations.RunMusicTagWikiMigration},
		{"music partial dates migration", migrations.RunMusicPartialDatesMigration},
		{"music artist drafts migration", migrations.RunMusicArtistDraftsMigration},
		{"music artist album visibility migration", migrations.RunMusicArtistAlbumVisibilityMigration},
		{"music Brainz match migration", migrations.RunMusicBrainzMatchMigration},
		{"music standalone songs constraints migration", migrations.RunMusicStandaloneSongsConstraintsMigration},
		{"music revision baselines migration", runMusicRevisionBaselinesMigration},
		{"unified studio migration", migrations.RunUnifiedStudioMigration},
		{"content progress channel nullable migration", migrations.RunContentProgressChannelNullableMigration},
		{"user default resources migration", backfillUserDefaultResources},
		{"legacy default channel cleanup", cleanupLegacyDefaultChannels},
		{"resource management migration", migrations.RunResourceManagementMigration},
		{"unified content migration", migrations.RunUnifiedContentMigration},
		{"blog archive removal migration", migrations.RunBlogArchiveRemovalMigration},
		{"blog rating content migration", migrations.RunBlogRatingContentMigration},
		{"blog bookmark content migration", migrations.RunBlogBookmarkContentMigration},
		{"music contribution evidence backfill", runMusicContributionEvidenceBackfill},
		{"short note media attachment migration", migrations.RunShortNoteMediaAttachmentMigration},
		{"short note tags migration", migrations.RunShortNoteTagsMigration},
		{"user themes migration", migrations.RunUserThemesMigration},
		{"mail accounts and invites migration", migrations.RunMailAccountsMigration},
		{"mail pending send outbox migration", migrations.RunMailOutboxMigration},
		{"mail workspace migration", migrations.RunMailWorkspaceMigration},
		{"books search optimization indexes migration", migrations.RunBooksSearchOptimizationMigration},
		{"movies catalog migration", migrations.RunMoviesCatalogMigration},
		{"oracle catalog migration", migrations.RunOracleMigration},
		{"oracle search indexes migration", migrations.RunOracleSearchIndexes},
		{"oracle glosses migration", migrations.RunOracleGlossesMigration},
		{"oracle perf indexes migration", migrations.RunOraclePerfMigration},
		{"timeline boards migration", migrations.RunTimelineBoardsMigration},
		{"timeline boards p1 migration", migrations.RunTimelineBoardsP1Migration},
		{"video hls columns migration", migrations.RunVideoHLSMigration},
	}
	postRan, postSkipped, err := runTrackedSteps(db, "post_schema", postSchemaSteps, applied, forceAll)
	if err != nil {
		return err
	}
	logMigrationLedgerSummary(preRan+postRan, preSkipped+postSkipped, forceAll)
	return nil
}

func runMusicContributionEvidenceBackfill(db *gorm.DB) error {
	for _, table := range []any{&model.ReputationRun{}, &model.Revision{}, &model.MusicSongLyricVersion{}, &model.MusicContributionEvent{}, &model.MusicContributionEvidence{}} {
		if !db.Migrator().HasTable(table) {
			return nil
		}
	}

	return db.Transaction(func(tx *gorm.DB) error {
		var revisions []model.Revision
		if err := tx.Where("status = ? AND content_type IN ?", "approved", []string{"artist", "album", "song"}).
			Order("created_at ASC, id ASC").Find(&revisions).Error; err != nil {
			return fmt.Errorf("find music revisions for contribution backfill: %w", err)
		}
		for i := range revisions {
			var existing int64
			if err := tx.Model(&model.MusicContributionEvent{}).
				Where("source_kind = ? AND source_id = ?", "revision", revisions[i].ID).Count(&existing).Error; err != nil {
				return err
			}
			if existing > 0 {
				continue
			}
			if err := service.RecordMusicRevisionContribution(tx, &revisions[i]); err != nil {
				return fmt.Errorf("backfill revision %s: %w", revisions[i].ID, err)
			}
		}

		var versions []model.MusicSongLyricVersion
		if err := tx.Order("created_at ASC, id ASC").Find(&versions).Error; err != nil {
			return fmt.Errorf("find lyric versions for contribution backfill: %w", err)
		}
		for i := range versions {
			var existing int64
			if err := tx.Model(&model.MusicContributionEvent{}).
				Where("source_kind = ? AND source_id = ?", "lyrics", versions[i].ID).Count(&existing).Error; err != nil {
				return err
			}
			if existing > 0 {
				continue
			}

			var previous model.MusicSongLyricVersion
			previousResult := tx.Where("song_id = ? AND version < ?", versions[i].SongID, versions[i].Version).
				Order("version DESC").Limit(1).Find(&previous)
			if previousResult.Error != nil {
				return previousResult.Error
			}
			wasNew := previousResult.RowsAffected == 0
			hadTranslation := !wasNew && strings.TrimSpace(previous.Translation) != ""
			hadTiming := !wasNew && previous.Format == "lrc"
			if err := service.RecordMusicLyricsContribution(tx, &versions[i], wasNew, hadTranslation, hadTiming); err != nil {
				return fmt.Errorf("backfill lyric version %s: %w", versions[i].ID, err)
			}
		}
		return nil
	})
}

func runMusicFavoritePlaylistMigration(db *gorm.DB) error {
	var legacyBookmarks int64
	if db.Migrator().HasTable("music_song_bookmarks") {
		if err := db.Table("music_song_bookmarks").Count(&legacyBookmarks).Error; err != nil {
			return err
		}
	}
	var favoritePlaylists int64
	if db.Migrator().HasTable("music_playlists") {
		if err := db.Table("music_playlists").Where("kind = ?", "favorite").Count(&favoritePlaylists).Error; err != nil {
			return err
		}
	}
	if legacyBookmarks == 0 && favoritePlaylists == 0 {
		return nil
	}
	if err := migrations.RunMusicFavoritePlaylistMigration(db); err != nil {
		return fmt.Errorf("music favorite playlist migration: %w", err)
	}
	return nil
}

func runMusicRevisionBaselinesMigration(db *gorm.DB) error {
	for _, table := range []any{&model.User{}, &model.Artist{}, &model.Album{}, &model.Song{}, &model.Revision{}} {
		if !db.Migrator().HasTable(table) {
			return nil
		}
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		var users []model.User
		if err := tx.Where("is_active = ?", true).
			Order("CASE WHEN role = 'admin' THEN 0 WHEN role = 'moderator' THEN 1 ELSE 2 END").
			Order("created_at ASC, uuid ASC").Find(&users).Error; err != nil {
			return fmt.Errorf("find revision editors: %w", err)
		}
		validEditors := make(map[uuid.UUID]bool, len(users))
		for _, user := range users {
			validEditors[user.UUID] = true
		}

		var artists []model.Artist
		var albums []model.Album
		var songs []model.Song
		if err := tx.Order("created_at ASC, id ASC").Find(&artists).Error; err != nil {
			return fmt.Errorf("find artists for revision baselines: %w", err)
		}
		if err := tx.Order("created_at ASC, id ASC").Find(&albums).Error; err != nil {
			return fmt.Errorf("find albums for revision baselines: %w", err)
		}
		if err := tx.Order("created_at ASC, id ASC").Find(&songs).Error; err != nil {
			return fmt.Errorf("find songs for revision baselines: %w", err)
		}
		if len(artists)+len(albums)+len(songs) == 0 {
			return nil
		}
		if len(users) == 0 {
			return fmt.Errorf("cannot create music revision baselines without a user")
		}

		fallbackEditorID := users[0].UUID
		revisions := service.NewRevisionService(tx)
		for _, artist := range artists {
			editorID := fallbackEditorID
			if artist.CreatedBy != nil && validEditors[*artist.CreatedBy] {
				editorID = *artist.CreatedBy
			}
			if _, err := revisions.EnsureInitialRevision("artist", artist.ID, editorID); err != nil {
				return fmt.Errorf("create artist %s revision baseline: %w", artist.ID, err)
			}
		}
		for _, album := range albums {
			editorID := fallbackEditorID
			if album.UploadedBy != nil && validEditors[*album.UploadedBy] {
				editorID = *album.UploadedBy
			}
			if _, err := revisions.EnsureInitialRevision("album", album.ID, editorID); err != nil {
				return fmt.Errorf("create album %s revision baseline: %w", album.ID, err)
			}
		}
		for _, song := range songs {
			editorID := fallbackEditorID
			if song.UploadedBy != nil && validEditors[*song.UploadedBy] {
				editorID = *song.UploadedBy
			}
			if _, err := revisions.EnsureInitialRevision("song", song.ID, editorID); err != nil {
				return fmt.Errorf("create song %s revision baseline: %w", song.ID, err)
			}
			if song.ReleaseType != nil {
				var current model.Revision
				if err := tx.Where("content_type = ? AND content_id = ? AND is_current = ?", "song", song.ID, true).
					Order("version_number DESC").First(&current).Error; err != nil {
					return fmt.Errorf("load standalone song %s revision: %w", song.ID, err)
				}
				var snapshot map[string]any
				if err := json.Unmarshal(current.ContentSnapshot, &snapshot); err != nil {
					return fmt.Errorf("parse standalone song %s revision: %w", song.ID, err)
				}
				currentType, _ := snapshot["release_type"].(string)
				currentAlbumID, _ := snapshot["album_id"].(string)
				if !strings.EqualFold(strings.TrimSpace(currentType), strings.TrimSpace(*song.ReleaseType)) || strings.TrimSpace(currentAlbumID) != "" {
					if _, err := revisions.CreateCurrentSnapshotRevision("song", song.ID, editorID, "迁移为独立歌曲"); err != nil {
						return fmt.Errorf("refresh standalone song %s revision: %w", song.ID, err)
					}
				}
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("music revision baselines migration: %w", err)
	}
	return nil
}

func backfillUserDefaultResources(db *gorm.DB) error {
	var users []model.User
	if err := db.Find(&users).Error; err != nil {
		return err
	}
	for _, user := range users {
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.FirstOrCreate(&model.UserSettings{UserID: user.UUID}, model.UserSettings{UserID: user.UUID}).Error; err != nil {
				return err
			}
			if err := service.NewUserBootstrapService(tx).EnsureDefaults(user.UUID, user.DisplayName, user.Username); err != nil {
				return err
			}
			return migrateUserDefaultChannelName(tx, user)
		}); err != nil {
			return err
		}
	}
	return nil
}

const legacyDefaultChannelDescription = "默认合集"

func migrateUserDefaultChannelName(tx *gorm.DB, user model.User) error {
	newName := model.DisplayNameOrUsername(user.DisplayName, user.Username)
	if strings.TrimSpace(user.DisplayName) == "" || newName == "" || strings.EqualFold(newName, strings.TrimSpace(user.Username)) {
		return nil
	}

	var channel model.Channel
	result := tx.Where("user_id = ? AND name = ? AND description = ? AND cover_url = ''", user.UUID, user.Username, legacyDefaultChannelDescription).
		Order("created_at ASC, id ASC").First(&channel)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return nil
	}
	if result.Error != nil {
		return result.Error
	}

	var collection model.ContentCollection
	result = tx.Where("channel_id = ? AND is_default = ?", channel.ID, true).
		Order("created_at ASC, id ASC").First(&collection)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return nil
	}
	if result.Error != nil {
		return result.Error
	}
	if !isLegacyUserDefaultCollectionName(collection.Name, user.Username) {
		return nil
	}

	newName, err := uniqueMigratedChannelName(tx, newName, channel.ID)
	if err != nil {
		return err
	}
	if err := tx.Model(&channel).Update("name", newName).Error; err != nil {
		return err
	}
	return tx.Model(&collection).Update("name", fmt.Sprintf("%s的合集", newName)).Error
}

func isLegacyUserDefaultCollectionName(name, username string) bool {
	name = strings.TrimSpace(name)
	if name == "未分类" || name == legacyDefaultChannelDescription {
		return true
	}
	return name == fmt.Sprintf("%s的合集", strings.TrimSpace(username)) ||
		name == fmt.Sprintf("《%s》的合集", strings.TrimSpace(username))
}

func uniqueMigratedChannelName(tx *gorm.DB, base string, excludeID uuid.UUID) (string, error) {
	candidate := strings.TrimSpace(base)
	for counter := 2; ; counter++ {
		var count int64
		if err := tx.Model(&model.Channel{}).Where("LOWER(name) = LOWER(?) AND id <> ?", candidate, excludeID).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return candidate, nil
		}
		candidate = fmt.Sprintf("%s-%d", strings.TrimSpace(base), counter)
	}
}

func cleanupLegacyDefaultChannels(db *gorm.DB) error {
	var states []model.UserStudioState
	if err := db.Where("channel_id IS NOT NULL").Find(&states).Error; err != nil {
		return err
	}
	for _, state := range states {
		if state.ChannelID == nil {
			continue
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			return cleanupLegacyDefaultChannel(tx, state.UserID, *state.ChannelID)
		}); err != nil {
			return err
		}
	}
	return nil
}

func cleanupLegacyDefaultChannel(tx *gorm.DB, userID, channelID uuid.UUID) error {
	var user model.User
	if err := tx.First(&user, "uuid = ?", userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// A stale studio state can outlive a soft-deleted account. It is
			// already unusable, so leave it untouched and continue the migration.
			return nil
		}
		return err
	}
	var channel model.Channel
	if err := tx.First(&channel, "id = ? AND user_id = ?", channelID, userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	if channel.Name != user.Username || channel.Description != legacyDefaultChannelDescription || channel.CoverURL != "" {
		return nil
	}

	var collections []model.ContentCollection
	if err := tx.Unscoped().Where("channel_id = ?", channelID).Find(&collections).Error; err != nil {
		return err
	}
	if len(collections) != 1 {
		return nil
	}
	collection := collections[0]
	if collection.DeletedAt.Valid || !collection.IsDefault || collection.Name != legacyDefaultChannelDescription || collection.Description != legacyDefaultChannelDescription || collection.CreatedBy == nil || *collection.CreatedBy != userID {
		return nil
	}

	checks := []struct {
		model any
		field string
	}{
		{&model.ContentEntry{}, "channel_id"},
		{&model.Post{}, "channel_id"},
		{&model.Video{}, "channel_id"},
		{&model.PodcastEpisode{}, "channel_id"},
		{&model.VideoImportSession{}, "channel_id"},
	}
	for _, check := range checks {
		var count int64
		if err := tx.Model(check.model).Where(check.field+" = ?", channelID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return nil
		}
	}
	var membershipCount int64
	if err := tx.Model(&model.ContentCollectionMembership{}).Where("collection_id = ?", collection.ID).Count(&membershipCount).Error; err != nil {
		return err
	}
	if membershipCount > 0 {
		return nil
	}
	if err := tx.Model(&model.UserStudioState{}).Where("user_id = ? AND channel_id = ?", userID, channelID).Update("channel_id", nil).Error; err != nil {
		return err
	}
	if err := tx.Delete(&channel).Error; err != nil {
		return err
	}
	return tx.Delete(&collection).Error
}

func ensurePostgresExtension(db *gorm.DB, name string, targetSchema string) error {
	var installed int64
	if err := db.Raw("SELECT COUNT(*) FROM pg_extension WHERE extname = ?", name).Scan(&installed).Error; err != nil {
		return fmt.Errorf("check %s extension: %w", name, err)
	}
	if installed > 0 {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", "atoman_create_extension_"+name).Error; err != nil {
			return fmt.Errorf("lock %s extension creation: %w", name, err)
		}
		var existing int64
		if err := tx.Raw("SELECT COUNT(*) FROM pg_extension WHERE extname = ?", name).Scan(&existing).Error; err != nil {
			return fmt.Errorf("recheck %s extension: %w", name, err)
		}
		if existing > 0 {
			return nil
		}
		stmt := "CREATE EXTENSION IF NOT EXISTS " + name
		if targetSchema != "" {
			stmt += " SCHEMA " + targetSchema
		}
		if err := tx.Exec(stmt).Error; err != nil {
			return fmt.Errorf("enable %s extension: %w", name, err)
		}
		return nil
	})
}

func preparePostgresExtensions(db *gorm.DB) error {
	if db.Dialector.Name() != "postgres" {
		return nil
	}
	if err := ensurePostgresExtension(db, "ltree", ""); err != nil {
		return err
	}
	for _, ext := range []string{"postgis", "pg_trgm"} {
		var available int64
		if err := db.Raw("SELECT COUNT(*) FROM pg_available_extensions WHERE name = ?", ext).Scan(&available).Error; err == nil && available > 0 {
			if err := ensurePostgresExtension(db, ext, "public"); err != nil {
				return err
			}
		}
	}
	return nil
}

func MigrateSchema(db *gorm.DB) error {
	models := []any{
		&model.User{}, &model.UserSettings{}, &model.AuthSession{}, &model.LoginEvent{}, &model.EmailVerificationCode{},
		&model.ExternalIdentity{}, &model.OAuthFlow{}, &model.Follow{}, &model.Channel{}, &model.Collection{},
		&model.ContentEntry{}, &model.ContentPostExtension{}, &model.ContentBlogExtension{}, &model.ContentBlogVersion{}, &model.ContentBlogDraft{}, &model.BlogMarkdownImport{}, &model.BlogMarkdownImportDiagnostic{}, &model.ContentEpisodeExtension{}, &model.ContentVideoExtension{},
		&model.ContentCollection{}, &model.ContentCollectionMembership{}, &model.LegacyCollectionMapping{},
		&model.UserStudioState{}, &model.StudioModuleSettings{}, &model.StudioMetricEvent{}, &model.StudioInteractionState{}, &model.StudioReplyTemplate{}, &model.StudioGoalCycle{}, &model.StudioGoal{}, &model.StudioGoalAction{}, &model.StudioGoalReview{}, &model.ContentLifecycleEvent{},
		&model.ContentProgress{}, &model.ContentNotificationPreference{}, &model.ContentPublicationEvent{}, &model.BlogPublishSchedule{}, &model.ContentBlogTag{}, &model.ContentBlogUserTag{}, &model.BlogRecommendationPreference{}, &model.BlogPostReport{}, &model.BlogPostAppeal{},
		&model.Post{}, &model.BlogPostVersion{}, &model.PostCollection{}, &model.BlogDraft{}, &model.BlogRecommendationFeedback{}, &model.RecommendationFeedback{}, &model.ShortNote{},
		&model.ShortNoteMedia{}, &model.ShortNoteVote{}, &model.ShortNoteRead{}, &model.ShortNoteTag{}, &model.ShortNoteReport{}, &model.ModerationAppeal{}, &model.CommunityGuideline{}, &model.ModerationPublicLog{}, &model.ContentGuardRule{}, &model.ContentGuardFlag{}, &model.ContentReport{}, &model.UserTheme{}, &model.Like{}, &model.PostRating{},
		&model.ReputationRun{}, &model.BlogQualitySnapshot{}, &model.UserReputationSnapshot{},
		&model.MusicContributionEvent{}, &model.MusicContributionEvidence{},
		&model.AuditLog{}, &model.ActivityLog{}, &model.MediaAsset{}, &model.ContentMediaAsset{},
		&model.Artist{}, &model.Album{}, &model.AlbumArtist{}, &model.Song{}, &model.SongArtist{}, &model.SongRating{}, &model.AlbumRating{}, &model.SongCorrection{}, &model.AlbumCorrection{},
		&model.SongAudioReplacement{}, &model.MusicPlayEvent{}, &model.MusicEntryStateRequest{}, &model.MusicEntryStateEvent{},
		&model.ArtistCorrection{}, &model.ArtistAlias{}, &model.ArtistMerge{},
		&model.MusicEdit{}, &model.MusicEditVote{}, &model.MusicEditDecision{}, &model.MusicEditChange{},
		&model.MusicTag{}, &model.MusicTagAssignment{}, &model.MusicTagVote{}, &model.MusicTagRevision{},
		&model.AlbumImportSession{}, &model.AlbumImportFile{}, &model.AlbumImportJob{}, &model.MusicAssetUploadSession{}, &model.MusicExternalImport{}, &model.MusicCatalogLink{}, &model.MusicMatchRecord{},
		&model.ArtistBookmark{}, &model.AlbumBookmark{}, &model.PlaylistBookmark{},
		&model.Playlist{}, &model.PlaylistSong{}, &model.MusicListeningHistory{}, &model.MusicPlaybackSession{}, &model.MusicPlaybackProgress{}, &model.MusicSearchInteraction{}, &model.MusicRecommendationEvent{},
		&model.Bookmark{}, &model.BookmarkFolder{}, &model.ChannelBookmark{}, &model.SiteSetting{}, &model.SiteVisitDaily{}, &model.ClientErrorDaily{},
		&model.BookWork{}, &model.BookEdition{}, &model.BookPublisher{}, &model.BookPerson{}, &model.BookContribution{}, &model.BookSource{}, &model.BookEdit{},
		&model.UserBookImport{}, &model.UserBookAsset{}, &model.UserBookReadingState{}, &model.UserBookShelf{},
		&model.BookPublicationRequest{}, &model.BookRightsDeclaration{}, &model.PublishedBookAsset{}, &model.BookRating{}, &model.BookReview{}, &model.BookPostLink{},
		&model.FeedSource{}, &model.OnboardingFeedRecommendation{}, &model.Subscription{},
		&model.FeedSubscriptionRule{}, &model.FeedPreference{}, &model.SubscriptionGroup{}, &model.SubscriptionHubGroup{}, &model.SubscriptionHubMembership{}, &model.FeedItem{}, &model.FeedItemRating{}, &model.FeedItemSummary{}, &model.NewsletterInbox{}, &model.NewsletterSender{}, &model.WebClipping{},
		&model.FeedSourceDiagnostic{}, &model.FeedContentFeedback{},
		&model.FeedItemRead{}, &model.FeedStarGroup{}, &model.FeedItemStar{}, &model.ReadingListItem{},
		&model.SourceReadEvent{}, &model.Notification{}, &model.NotificationPreference{}, &model.NotificationMute{}, &model.PushSubscription{}, &model.NotificationDigestPreference{}, &model.NotificationDigestRun{}, &model.Revision{}, &model.EditConflict{},
		&model.ContentProtection{}, &model.ForumCategory{}, &model.ForumTopic{}, &model.ForumLike{},
		&model.ForumBookmark{}, &model.ForumFollow{}, &model.ForumReport{}, &model.ForumUserModerationAction{},
		&model.ForumUserTrust{}, &model.CategoryRequest{}, &model.ForumModeratorAssignment{},
		&model.ForumGroup{}, &model.ForumGroupMember{}, &model.ForumCategoryPermission{},
		&model.Video{}, &model.VideoBookmark{}, &model.VideoRecommendationFeedback{}, &model.VideoProcessingJob{}, &model.VideoImportSession{}, &model.VideoTag{},
		&model.VideoCollection{}, &model.VideoTagRelation{}, &model.PodcastEpisode{}, &model.PodcastEpisodeBookmark{},
		&model.Debate{}, &model.DebateConclusionEvent{}, &model.DebateRevisionReference{},
		&model.DebateRelation{}, &model.DebateVote{}, &model.DebateEntry{}, &model.DebateEvidenceVote{},
		&model.DebateFollow{}, &model.MonthlyStatsSnapshot{}, &model.DebateChallenge{}, &model.DebateChallengeVote{}, &model.DiscussionTarget{}, &model.CommentEntry{},
		&model.CommentMention{}, &model.CommentAttachment{}, &model.CommentLike{}, &model.CommentReport{},
		&model.CommentTimeAnchor{}, &model.CommentPublishRecord{}, &model.ContentReference{},
		&model.TimelineEvent{}, &model.TimelinePerson{}, &model.PersonLocation{},
		&model.TimelineRevisionProposal{}, &model.TimelineRevision{},
		&model.TimelinePolity{}, &model.TimelinePolityAlias{},
		&model.TimelinePlace{}, &model.TimelinePlaceName{},
		&model.TimelineAlternativeDate{}, &model.TimelineEventRelation{}, &model.TimelineEventParticipant{},
		&model.TimelinePersonAlias{},
		&model.TimelineCollection{}, &model.TimelineCollectionTrack{}, &model.TimelineCollectionItem{},
		&model.TimelineEntityRevision{}, &model.TimelineDuplicateReport{}, &model.TimelineMergeLog{},
		&model.TimelineImportBatch{},
		&model.TimelineGeoLayer{}, &model.TimelineGeoFeature{},
		&model.PaperAccessGrant{}, &model.PaperAccessApplication{}, &model.PaperProject{}, &model.PaperProjectMember{}, &model.PaperProjectInvitation{}, &model.PaperCollaborativeDocument{}, &model.PaperFile{}, &model.PaperFileVersion{}, &model.PaperProjectSnapshot{},
		&model.PaperCompileJob{}, &model.PaperCompileSlot{}, &model.PaperCompileSourceMap{},
	}
	if !db.Migrator().HasTable(&model.ForumDraft{}) {
		models = append(models, &model.ForumDraft{})
	}
	if err := migrations.RunForumReportUniqueIndex(db); err != nil {
		return fmt.Errorf("forum report unique index: %w", err)
	}
	if err := db.AutoMigrate(models...); err != nil {
		return err
	}
	if db.Dialector.Name() == "postgres" {
		if err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_paper_files_project_active_path ON paper_files (project_id, path) WHERE deleted_at IS NULL`).Error; err != nil {
			return fmt.Errorf("papers active file path index: %w", err)
		}
		if err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_paper_compile_ready ON paper_compile_jobs (priority DESC, created_at, id) WHERE status = 'queued'`).Error; err != nil {
			return fmt.Errorf("papers compile priority index: %w", err)
		}
		if err := db.Exec(`INSERT INTO paper_compile_slots (id, worker_id, epoch, blocked, block_reason, updated_at) VALUES (1, '', 0, false, '', NOW()) ON CONFLICT (id) DO NOTHING`).Error; err != nil {
			return fmt.Errorf("papers compile global slot seed: %w", err)
		}
		if err := db.Exec("DISCARD PLANS").Error; err != nil {
			return fmt.Errorf("discard PostgreSQL prepared plans after schema migration: %w", err)
		}
	}
	steps := []struct {
		name string
		run  func(*gorm.DB) error
	}{
		{"user blocks migration", migrations.RunUserBlocksMigration},
		{"notification/dm index migration", migrations.RunNotificationDMIndexes},
		{"content publication event index migration", migrations.RunContentPublicationEventIndexes},
		{"dm v2 migration", migrations.RunDMV2Migration},
		{"content references migration", migrations.RunContentReferencesMigration},
		{"music wiki state migration", migrations.RunMusicWikiStateMigration},
		{"music match state migration", migrations.RunMusicMatchStateMigration},
		{"feed subscription management migration", migrations.RunFeedSubscriptionManagementMigration},
		{"reputation indexes migration", migrations.RunReputationIndexes},
		{"debate structured migration", migrations.RunDebateStructuredMigration},
		{"perf wave2 indexes migration", migrations.RunPerfWave2Indexes},
		{"timeline wiki migration", migrations.RunTimelineWikiMigration},
	}
	for _, step := range steps {
		if err := step.run(db); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
	}
	return nil
}
