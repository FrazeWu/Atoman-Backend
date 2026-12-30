package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"

	docs "atoman/docs"

	"github.com/google/uuid"

	"github.com/gin-gonic/gin"
	_ "github.com/lib/pq" // PostgreSQL array type support
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
	"gorm.io/gorm"

	"atoman/internal/app"
	"atoman/internal/collab"
	"atoman/internal/config"
	"atoman/internal/handlers"
	"atoman/internal/middleware"
	"atoman/internal/migrationrunner"
	"atoman/internal/model"
	"atoman/internal/modules/blog"
	"atoman/internal/modules/books"
	"atoman/internal/modules/lifecycle"
	"atoman/internal/modules/notification"
	"atoman/internal/modules/papers"
	"atoman/internal/modules/reputation"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/httpx"
	"atoman/internal/platform/indexnow"
	"atoman/internal/platform/papersruntime"
	"atoman/internal/platform/redisx"
	"atoman/internal/platform/webpush"
	"atoman/internal/modules/search/feedindex"
	"atoman/internal/platform/meilisearch"
	"atoman/internal/service"
	"atoman/internal/storage"
)

//go:generate go run github.com/swaggo/swag/cmd/swag@v1.16.6 init -g cmd/start_server/main.go -d ../.. -o ../../docs

// @title Atoman API
// @version 1.0
// @description Atoman 后端 API 文档。公开及 API Token 接口支持任意 HTTP/HTTPS 网站；第三方使用 Authorization: Bearer <API Token> 并设置 credentials: omit，权限沿用账号权限。Cookie 登录仅支持可信来源，写请求仍需 CSRF。浏览器 WebSocket 使用子协议 atoman 和 atoman.api.<API Token>，不接受 URL query token。R2 上传使用接口下发的预签名地址。
// @BasePath /api/v1
// @schemes http https
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description 使用 Bearer Token，例如：Bearer <token>
// @securityDefinitions.apikey CookieAuth
// @in cookie
// @name atoman_session
// @description 使用登录后写入的 atoman_session HttpOnly Cookie；写请求还需 X-CSRF-Token

func ensureSoftDeleteColumns(db *gorm.DB) {
	softDeleteModels := []interface{}{
		&model.User{},
		&model.Artist{},
		&model.Album{},
		&model.Song{},
		&model.Channel{},
		&model.Collection{},
		&model.Post{},
		&model.FeedSource{},
		&model.FeedItem{},
		&model.AlbumCorrection{},
		&model.SongCorrection{},
		&model.ArtistCorrection{},
		&model.PodcastEpisode{},
	}

	for _, m := range softDeleteModels {
		if !db.Migrator().HasTable(m) {
			continue
		}
		if !db.Migrator().HasColumn(m, "deleted_at") {
			if err := db.Migrator().AddColumn(m, "DeletedAt"); err != nil {
				log.Printf("WARN: failed to add deleted_at for %T: %v", m, err)
			}
		}
	}
}

func backfillBlogChannelFields(db *gorm.DB) {
	var channels []model.Channel
	if err := db.Find(&channels).Error; err != nil {
		log.Printf("WARN: failed to load channels for backfill: %v", err)
		return
	}

	for _, channel := range channels {
		updates := map[string]interface{}{}
		if strings.TrimSpace(channel.Slug) == "" {
			base := strings.TrimSpace(channel.Name)
			if base == "" {
				base = "channel"
			}
			candidate := handlersSlugify(base)
			for {
				var count int64
				query := db.Model(&model.Channel{}).Where("slug = ?", candidate).Where("id <> ?", channel.ID)
				if err := query.Count(&count).Error; err != nil {
					log.Printf("WARN: failed to check slug uniqueness for channel %s: %v", channel.ID, err)
					break
				}
				if count == 0 {
					updates["slug"] = candidate
					break
				}
				candidate = candidate + "-" + uuid.NewString()[:8]
			}
		}
		if len(updates) > 0 {
			if err := db.Model(&model.Channel{}).Where("id = ?", channel.ID).Updates(updates).Error; err != nil {
				log.Printf("WARN: failed to backfill channel %s: %v", channel.ID, err)
			}
		}
	}

	var posts []model.Post
	if err := db.Preload("Collection").Find(&posts).Error; err != nil {
		log.Printf("WARN: failed to load posts for channel backfill: %v", err)
		return
	}

	for _, post := range posts {
		if post.ChannelID != nil {
			continue
		}
		if post.Collection == nil {
			continue
		}
		channelID := post.Collection.ChannelID
		if err := db.Model(&model.Post{}).Where("id = ?", post.ID).Update("channel_id", channelID).Error; err != nil {
			log.Printf("WARN: failed to backfill post %s channel_id: %v", post.ID, err)
		}
	}
}

func backfillExternalRSSFullTextEnabled(db *gorm.DB) {
	if err := db.Model(&model.FeedSource{}).
		Where("source_type = ? AND full_text_enabled = ?", "external_rss", false).
		Update("full_text_enabled", true).Error; err != nil {
		log.Printf("WARN: failed to backfill external RSS full_text_enabled: %v", err)
	}
}

var internalRSSBackfillPattern = regexp.MustCompile(`(?:^|/)api(?:/v1)?/feed/rss/([^/?#]+)$`)

func resolveInternalRSSUserIDForBackfill(db *gorm.DB, rawURL string) (uuid.UUID, error) {
	m := internalRSSBackfillPattern.FindStringSubmatch(strings.TrimSpace(rawURL))
	if len(m) < 2 {
		return uuid.UUID{}, fmt.Errorf("not an internal RSS URL")
	}

	var user model.User
	if err := db.Where("username = ?", m[1]).First(&user).Error; err != nil {
		return uuid.UUID{}, err
	}
	return user.UUID, nil
}

func buildInternalFeedSourceHash(targetType string, targetID uuid.UUID) string {
	raw := fmt.Sprintf("%s:%s", targetType, targetID.String())
	h := sha256.New()
	h.Write([]byte(raw))
	return hex.EncodeToString(h.Sum(nil))
}

func mergeInternalRSSFeedSourceIntoCanonical(tx *gorm.DB, legacy model.FeedSource, canonical model.FeedSource) error {
	if err := tx.Exec(`
		DELETE FROM subscriptions AS legacy_sub
		WHERE legacy_sub.feed_source_id = ?
		  AND legacy_sub.deleted_at IS NULL
		  AND EXISTS (
			SELECT 1
			FROM subscriptions AS canonical_sub
			WHERE canonical_sub.user_id = legacy_sub.user_id
			  AND canonical_sub.feed_source_id = ?
			  AND canonical_sub.deleted_at IS NULL
		  )
	`, legacy.ID, canonical.ID).Error; err != nil {
		return err
	}

	if err := tx.Model(&model.Subscription{}).
		Where("feed_source_id = ?", legacy.ID).
		Update("feed_source_id", canonical.ID).Error; err != nil {
		return err
	}

	return tx.Delete(&model.FeedSource{}, "id = ?", legacy.ID).Error
}

func missingOwnerEnvVars(username string, email string, password string) []string {
	missing := make([]string, 0, 3)
	if strings.TrimSpace(username) == "" {
		missing = append(missing, "OWNER_USERNAME")
	}
	if strings.TrimSpace(email) == "" {
		missing = append(missing, "OWNER_EMAIL")
	}
	if strings.TrimSpace(password) == "" {
		missing = append(missing, "OWNER_PASSWORD")
	}
	if len(missing) == 0 {
		return nil
	}
	return missing
}

func bootstrapOwnerFromEnv(db *gorm.DB) error {
	username := strings.TrimSpace(os.Getenv("OWNER_USERNAME"))
	email := strings.TrimSpace(os.Getenv("OWNER_EMAIL"))
	password := os.Getenv("OWNER_PASSWORD")
	missing := missingOwnerEnvVars(username, email, password)
	if len(missing) == 3 {
		log.Println("Owner bootstrap disabled: OWNER_* variables are empty")
		return nil
	}
	if len(missing) > 0 {
		log.Printf("WARN: owner bootstrap partially configured; missing %s", strings.Join(missing, ", "))
		return nil
	}

	var existing model.User
	if err := db.Where("username = ? OR email = ?", username, email).First(&existing).Error; err == nil {
		log.Printf("owner user %q already exists; startup bootstrap left it unchanged", existing.Username)
		return nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	user, created, err := service.NewOwnerBootstrapService(db).EnsureOwner(service.OwnerBootstrapInput{
		Username: username,
		Email:    email,
		Password: password,
	})
	if err != nil {
		return err
	}
	if created {
		log.Printf("owner user %q bootstrapped successfully", user.Username)
	}
	return nil
}

func backfillInternalRSSFeedSources(db *gorm.DB) {
	var sources []model.FeedSource
	if err := db.Where("source_type = ? AND (rss_url LIKE ? OR rss_url LIKE ?)", "external_rss", "/api/feed/rss/%", "/api/v1/feed/rss/%").Find(&sources).Error; err != nil {
		log.Printf("WARN: failed to load internal RSS feed source backfill candidates: %v", err)
		return
	}

	for _, source := range sources {
		userID, err := resolveInternalRSSUserIDForBackfill(db, source.RssURL)
		if err != nil {
			log.Printf("WARN: failed to resolve internal RSS feed source %s (%s): %v", source.ID, source.RssURL, err)
			continue
		}

		targetHash := buildInternalFeedSourceHash("internal_user", userID)
		var canonical model.FeedSource
		if err := db.Where("hash = ?", targetHash).First(&canonical).Error; err == nil {
			if canonical.ID == source.ID {
				continue
			}
			if err := db.Transaction(func(tx *gorm.DB) error {
				return mergeInternalRSSFeedSourceIntoCanonical(tx, source, canonical)
			}); err != nil {
				log.Printf("WARN: failed to merge internal RSS feed source %s into canonical %s: %v", source.ID, canonical.ID, err)
			}
			continue
		}

		updates := map[string]interface{}{
			"source_type":   "internal_user",
			"source_id":     userID,
			"rss_url":       "",
			"provider":      "internal",
			"canonical_url": "",
			"site_url":      "",
			"hash":          targetHash,
		}
		if err := db.Model(&model.FeedSource{}).Where("id = ?", source.ID).Updates(updates).Error; err != nil {
			log.Printf("WARN: failed to backfill internal RSS feed source %s: %v", source.ID, err)
		}
	}
}

func handlersSlugify(value string) string {
	slug := strings.ToLower(strings.TrimSpace(value))
	replacer := func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r
		case r >= '0' && r <= '9':
			return r
		case r >= '一' && r <= '龥':
			return r
		default:
			return '-'
		}
	}
	mapped := strings.Map(replacer, slug)
	mapped = strings.Trim(mapped, "-")
	mapped = strings.Join(strings.FieldsFunc(mapped, func(r rune) bool { return r == '-' }), "-")
	if mapped == "" {
		return "channel"
	}
	return mapped
}

func main() {
	mode := flag.String("mode", "dev", "startup mode: dev or prod")
	flag.Parse()

	envMessage := loadEnvironment(*mode)

	logs, err := setupLogging(loggingConfig{})
	if err != nil {
		log.Fatalf("Failed to initialize logging: %v", err)
	}
	defer func() {
		if err := logs.Close(); err != nil {
			log.Printf("WARN: failed to close log files: %v", err)
		}
	}()
	fatalLogger := logs.FatalLogger

	log.Println("Starting Atoman Backend Server...")
	log.Println(envMessage)

	if os.Getenv("GIN_MODE") == "release" {
		gin.SetMode(gin.ReleaseMode)
		log.Println("Running in production mode")
	} else {
		log.Println("Running in development mode")
	}

	if err := validateRuntimeEnvironment(); err != nil {
		fatalLogger.Fatal(err)
	}
	if err := validateAuthEnvironment(); err != nil {
		fatalLogger.Fatal(err)
	}

	cfg, err := config.Load()
	if err != nil {
		fatalLogger.Fatal(err)
	}
	log.Printf("Connecting to %s", databaseLogTarget(cfg.DB.Type, cfg.DB.URL))

	db, err := app.OpenDB(cfg.DB)
	if err != nil {
		fatalLogger.Fatal("Failed to connect to database: ", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		fatalLogger.Fatal("Failed to access database connection pool: ", err)
	}
	defer sqlDB.Close()
	log.Println("Database connected successfully")
	redisStatus := redisx.Check(context.Background())
	log.Printf("Redis status: configured=%t reachable=%t error=%s", redisStatus.Configured, redisStatus.Reachable, redisStatus.Error)

	if shouldRunMigrationsOnStart(cfg.Env, os.Getenv("RUN_MIGRATIONS_ON_START")) {
		log.Println("Running database migrations...")
		if err := migrationrunner.Run(db); err != nil {
			fatalLogger.Fatal("Failed to run migrations: ", err)
		}
		log.Println("Database migrations completed")

		if err := runStartupMaintenance(db); err != nil {
			log.Fatal("Failed to bootstrap owner user: ", err)
		}

	} else {
		log.Println("Skipping startup migrations; run cmd/migrate before starting the service")
	}

	// Initialize email service (without Redis)
	emailService := service.NewEmailServiceWithoutRedis(db)
	log.Println("Email service initialized (Redis disabled)")

	s3Client := initializeStorageClient()

	workerDBCfg := app.WorkerDBConfig(cfg.DB)
	workerDB, err := app.OpenDB(workerDBCfg)
	if err != nil {
		fatalLogger.Fatal("Failed to connect worker database pool: ", err)
	}
	workerSQLDB, err := workerDB.DB()
	if err != nil {
		fatalLogger.Fatal("Failed to access worker database connection pool: ", err)
	}
	defer workerSQLDB.Close()
	log.Printf("Worker database pool connected (max_open=%d, max_idle=%d)", workerDBCfg.MaxOpenConns, workerDBCfg.MaxIdleConns)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	paperApprovalMailDone := papers.StartApprovalMailWorker(ctx, workerDB, emailService)
	pushSender, pushErr := webpush.NewSenderFromEnv()
	if pushErr != nil {
		log.Printf("WARN: Web Push disabled due to invalid configuration: %v", pushErr)
		pushSender = nil
	} else if pushSender != nil {
		log.Println("Web Push sender initialized")
	}
	pushDispatcher := notification.NewPushDispatcher(ctx, workerDB, pushSender)
	blogDigestSvc := blog.NewService(workerDB)
	digestDone := notification.StartDigestWorker(
		ctx,
		workerDB,
		emailService,
		func(userID uuid.UUID, period string) (notification.DigestArticlesSummary, error) {
			digest, err := blogDigestSvc.BlogDigest(userID, period)
			if err != nil {
				return notification.DigestArticlesSummary{}, err
			}
			items := make([]notification.DigestArticleItem, 0, len(digest.Items))
			for _, it := range digest.Items {
				items = append(items, notification.DigestArticleItem{
					Title:      it.Title,
					Summary:    it.Summary,
					TargetPath: it.TargetPath,
				})
			}
			return notification.DigestArticlesSummary{Total: digest.Total, Items: items}, nil
		},
		os.Getenv("FRONTEND_URL"),
	)
	rssCronDone := service.StartRSSCron(ctx, workerDB)
	fullTextWorkerDone := service.StartFullTextWorker(ctx, workerDB)
	indexNowWorkerDone := indexnow.StartWorker(ctx, workerDB)
	lifecycleWorkerDone := lifecycle.StartWorker(ctx, workerDB)
	reputationWorkerDone := reputation.StartWorker(ctx, workerDB)
	bookProcessingWorkerDone := books.StartProcessingWorker(ctx, workerDB, s3Client)
	musicCleanupWorkerDone := storage.StartMusicCleanupWorker(ctx, workerDB, s3Client)
	meiliFeedSyncDone := feedindex.StartFeedSyncWorker(ctx, workerDB, meilisearch.LoadConfigFromEnv())

	log.Println("Initializing Casbin Enforcer...")
	if err := middleware.InitCasbin(db); err != nil {
		fatalLogger.Fatal("Failed to initialize Casbin: ", err)
	}

	r := gin.New()
	if err := r.SetTrustedProxies([]string{"127.0.0.1", "::1"}); err != nil {
		fatalLogger.Fatal("Failed to configure trusted proxies: ", err)
	}
	metricsCollector := newHTTPMetricsCollector()
	r.Use(metricsCollector.middleware())
	r.Use(middleware.RequestIDMiddleware())
	r.Use(middleware.AccessLogMiddleware(log.New(gin.DefaultWriter, "", log.Flags())))
	r.Use(gin.Recovery())
	docs.SwaggerInfo.BasePath = "/api/v1"

	r.Use(corsMiddleware(configuredAllowedOrigins()))
	registerHealthRoutes(r, db)
	registerMetricsRoute(r, db, metricsCollector)

	// Add global Optional Auth and Casbin Middleware
	r.Use(middleware.OptionalAuthMiddleware())
	r.Use(middleware.CasbinMiddleware())

	if cfg.Env != "production" {
		r.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))
	}
	if os.Getenv("STORAGE_TYPE") == "local" {
		r.Static("/uploads", "./uploads")
		log.Println("Static files served from ./uploads directory")
	}

	userHub := collab.NewUserHub()
	collabHub := collab.NewHub()
	paperService, paperQueueDone, paperErr := papersruntime.APIWithWorker(ctx, db)
	if paperErr != nil {
		// Never print credential/configuration values or provider responses.
		log.Println("WARN: Papers compilation remains disabled: production startup verification failed")
	}
	app.RegisterV1RoutesWithNotifications(r, db, emailService, s3Client, userHub, collabHub, paperService, app.NotificationOptions{
		PushDispatcher:  pushDispatcher,
		EmailConfigured: emailService != nil && emailService.IsConfigured(),
	})

	// 404 handler - must be last
	r.NoRoute(func(c *gin.Context) {
		httpx.Error(c, apperr.NotFound("system.not_found", "Not found"))
	})

	server := newHTTPServer(configuredListenAddress(cfg.Port), r)
	log.Printf("Server starting on port %s", cfg.Port)
	if err := serveUntilShutdown(ctx, server, shutdownTimeout); err != nil {
		fatalLogger.Fatal("Failed to start server: ", err)
	}
	if err := handlers.FlushSiteVisits(); err != nil {
		log.Printf("WARN: failed to flush buffered site visits on shutdown: %v", err)
	}
	if err := waitForWorkers(shutdownTimeout, paperQueueDone, paperApprovalMailDone, pushDispatcher.Done(), digestDone, rssCronDone, fullTextWorkerDone, lifecycleWorkerDone, reputationWorkerDone, indexNowWorkerDone, bookProcessingWorkerDone, musicCleanupWorkerDone, meiliFeedSyncDone); err != nil {
		log.Printf("WARN: timed out waiting for background workers to stop: %v", err)
	}
	log.Println("Server stopped")
}
