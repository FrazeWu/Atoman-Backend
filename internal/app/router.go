package app

import (
	"net/http"
	"os"
	"strings"
	"time"

	"atoman/internal/collab"
	"atoman/internal/handlers"
	"atoman/internal/middleware"
	"atoman/internal/modules/blog"
	"atoman/internal/modules/books"
	"atoman/internal/modules/clipping"
	"atoman/internal/modules/comment"
	"atoman/internal/modules/debate"
	"atoman/internal/modules/debate_voting"
	"atoman/internal/modules/dm"
	"atoman/internal/modules/feed"
	"atoman/internal/modules/forum"
	"atoman/internal/modules/forum_engagement"
	"atoman/internal/modules/forum_moderation"
	"atoman/internal/modules/lifecycle"
	"atoman/internal/modules/mail"
	"atoman/internal/modules/moderation"
	"atoman/internal/modules/monthlystats"
	"atoman/internal/modules/movies"
	"atoman/internal/modules/music"
	"atoman/internal/modules/newsletter"
	"atoman/internal/modules/notification"
	"atoman/internal/modules/oracle"
	"atoman/internal/modules/papers"
	"atoman/internal/modules/podcast"
	"atoman/internal/modules/portal"
	"atoman/internal/modules/reference"
	"atoman/internal/modules/reputation"
	"atoman/internal/modules/shortnote"
	"atoman/internal/modules/studio"
	"atoman/internal/modules/timeline"
	"atoman/internal/modules/timelines"
	"atoman/internal/modules/user_theme"
	"atoman/internal/modules/video"
	"atoman/internal/modules/weeklysummary"
	"atoman/internal/platform/contentguard"
	"atoman/internal/platform/llm"
	"atoman/internal/service"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"atoman/internal/model"
)

// NotificationOptions configures optional Web Push and email digest status for v1 routes.
type NotificationOptions struct {
	PushDispatcher  *notification.PushDispatcher
	EmailConfigured bool
}

func RegisterV1Routes(
	r *gin.Engine,
	db *gorm.DB,
	emailService *service.EmailService,
	s3Client *s3.Client,
	userHub *collab.UserHub,
	collabHub *collab.Hub,
	paperServices ...*papers.Service,
) {
	var paperService *papers.Service
	if len(paperServices) > 0 {
		paperService = paperServices[0]
	}
	RegisterV1RoutesWithNotifications(r, db, emailService, s3Client, userHub, collabHub, paperService, NotificationOptions{
		EmailConfigured: emailService != nil && emailService.IsConfigured(),
	})
}

func RegisterV1RoutesWithNotifications(
	r *gin.Engine,
	db *gorm.DB,
	emailService *service.EmailService,
	s3Client *s3.Client,
	userHub *collab.UserHub,
	collabHub *collab.Hub,
	passedPaperService *papers.Service,
	notifOpts NotificationOptions,
) {
	wsPublish := handlers.WsPushNotif(userHub)
	combinedPublish := func(recipientID uuid.UUID, n *model.Notification) {
		wsPublish(recipientID, n)
		if notifOpts.PushDispatcher != nil {
			notifOpts.PushDispatcher.Enqueue(recipientID, n)
		}
	}
	portalService := portal.NewService(db)
	bookService := books.NewService(db).WithS3(s3Client)
	feedService := feed.NewService(db).SetLLM(llm.NewServiceFromEnv(db))
	// Personal access tokens may only reach routes listed in the pat route
	// table; this also covers routes that have no auth middleware.
	r.Use(middleware.PATRouteGuard())
	r.Use(func(c *gin.Context) {
		c.Next()
		method := c.Request.Method
		if (method != http.MethodPost && method != http.MethodPut && method != http.MethodPatch && method != http.MethodDelete) || c.Writer.Status() >= 400 {
			return
		}
		if shouldInvalidatePublicDiscoveryCache(method, c.Request.URL.Path) {
			portalService.InvalidateHotContent()
			feedService.InvalidateRecommendations()
		}
	})
	group := r.Group("/api/v1")
	registerSearchRoutes(group, db)
	commentService := comment.NewService(db, comment.NewTargetRegistry(db))
	commentService.SetNotificationPublisher(combinedPublish)
	forumService := forum.NewServiceWithComments(db, commentService)
	commentService.SetForumPolicy(forumService)
	comment.RegisterRoutes(group, commentService)
	refService := reference.NewService(db)
	reference.RegisterRoutes(group, refService)
	blogService := blog.NewService(db).WithExportAssetReader(blog.NewS3ExportAssetReader(s3Client))
	blog.RegisterRoutes(group.Group("/blog"), blogService)
	books.RegisterRoutes(group.Group("/books"), bookService)
	// The catalog remains opt-in until the rest of the module is ready.
	if os.Getenv("ATOMAN_MOVIES_ENABLED") == "true" {
		moviesGroup := group.Group("/movies")
		moviesGroup.Use(func(c *gin.Context) {
			enabled, err := service.NewSiteAccessService(db.WithContext(c.Request.Context())).IsModuleEnabled("movies")
			if err != nil {
				c.AbortWithStatus(http.StatusServiceUnavailable)
				return
			}
			if !enabled {
				c.AbortWithStatus(http.StatusNotFound)
				return
			}
			c.Next()
		})
		movies.RegisterRoutes(moviesGroup, movies.NewService(db).WithPosterStore(s3Client))
	}
	oracleGroup := group.Group("/oracle")
	oracleGroup.Use(func(c *gin.Context) {
		enabled, err := service.NewSiteAccessService(db.WithContext(c.Request.Context())).IsModuleEnabled("oracle")
		if err != nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		if !enabled {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		c.Next()
	})
	oracle.RegisterRoutes(oracleGroup, oracle.NewService(db, os.Getenv("ATOMAN_ORACLE_ARCHIVE_ROOT")))
	mail.RegisterAccountRoutes(group.Group("/mail"), db)
	shortnote.RegisterRoutes(group.Group("/short-notes"), shortnote.NewService(db, refService))
	feed.RegisterRoutes(group.Group("/feed"), feedService)
	newsletter.RegisterRoutes(group.Group("/feed/newsletter"), db)
	clipping.RegisterRoutes(group.Group("/clippings"), clipping.NewService(db))
	feed.RegisterPublicRSSRoutes(group.Group("/rss"), db)
	notificationService := notification.NewService(db)
	notificationService.SetNotificationPublisher(combinedPublish)
	notificationService.SetPushDispatcher(notifOpts.PushDispatcher)
	notificationService.SetEmailConfigured(notifOpts.EmailConfigured)
	notification.RegisterRoutes(group, notificationService)
	weeklysummary.RegisterRoutes(group, weeklysummary.NewService(db))
	monthlystats.RegisterRoutes(group, db, monthlystats.NewService(db))
	notification.RegisterAdminRoutes(group, notificationService)
	dmService := dm.NewService(dm.NewRepo(db), dm.NewImageStoreFromEnv(s3Client), dm.UserHubPublisher{Hub: userHub}, notificationService)
	dm.RegisterRoutes(group, dmService)
	forumGroup := group.Group("/forum")
	forum.RegisterRoutes(forumGroup, forumService)
	forum_engagement.RegisterRoutes(forumGroup, forum_engagement.NewService(db))
	forumModerationService := forum_moderation.NewService(db)
	forum_moderation.RegisterLegacyRoutes(forumGroup, forumModerationService)
	forum_moderation.RegisterRoutes(forumGroup.Group("/moderation"), forumModerationService)
	moderation.RegisterRoutes(group, db, moderation.NewService(db,
		moderation.NewForumSource(db, forumModerationService),
		moderation.NewCommentSource(db, commentService),
		moderation.NewBlogSource(db, blogService),
		moderation.NewBookSource(db, bookService),
		moderation.NewDMSource(db, dmService),
		moderation.NewContentSource(db),
		moderation.NewShortNoteSource(db),
		moderation.NewMovieReviewSource(db),
		moderation.NewAutoFlagSource(db),
	))
	contentGuard := contentguard.Init(db)
	contentguard.RegisterRoutes(group, db, contentGuard)
	moderation.RegisterGuidelineRoutes(group, db, moderation.NewGuidelineService(db))
	moderation.RegisterAppealRoutes(group, db, moderation.NewAppealService(db,
		[]moderation.AppealTarget{
			moderation.NewShortNoteAppealTarget(db),
			moderation.NewForumAppealTarget(db, forumModerationService),
			moderation.NewCommentAppealTarget(db, commentService),
		},
		moderation.NewBlogAppealSource(db),
		moderation.NewBookAppealSource(db, bookService),
	))
	debateGroup := group.Group("")
	debateGroup.Use(middleware.OptionalAuthMiddleware())
	debateService := debate.NewService(db, commentService)
	debateService.SetNotificationPublisher(combinedPublish)
	debate.RegisterRoutes(debateGroup, debateService)
	debateVotingService := debate_voting.NewService(db)
	debateVotingService.SetNotificationPublisher(combinedPublish)
	debate_voting.RegisterRoutes(debateGroup, debateVotingService)
	musicGroup := group.Group("/music")
	musicGroup.Use(middleware.OptionalAuthMiddleware())
	musicService := music.NewServiceWithS3(db, s3Client)
	userAgent := strings.TrimSpace(os.Getenv("MUSICBRAINZ_USER_AGENT"))
	discogsKey := strings.TrimSpace(os.Getenv("DISCOGS_CONSUMER_KEY"))
	discogsSecret := strings.TrimSpace(os.Getenv("DISCOGS_CONSUMER_SECRET"))
	if userAgent != "" || (discogsKey != "" && discogsSecret != "") {
		if userAgent == "" {
			userAgent = "Atoman/1.0 (https://www.atoman.org)"
		}
		musicBrainzBaseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("MUSICBRAINZ_BASE_URL")), "/")
		if musicBrainzBaseURL == "" {
			musicBrainzBaseURL = "https://musicbrainz.org"
		}
		coverArtBaseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("COVER_ART_ARCHIVE_BASE_URL")), "/")
		if coverArtBaseURL == "" {
			coverArtBaseURL = "https://coverartarchive.org"
		}
		metadataEnricher := music.NewExternalAlbumMetadataEnricher(
			&http.Client{Timeout: 5 * time.Second},
			musicBrainzBaseURL,
			coverArtBaseURL,
			"",
			userAgent,
		)
		discogsBaseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("DISCOGS_BASE_URL")), "/")
		if discogsBaseURL == "" {
			discogsBaseURL = "https://api.discogs.com"
		}
		metadataEnricher.WithDiscogs(discogsBaseURL, discogsKey, discogsSecret).WithDiscogsFirst()
		musicService.WithAlbumLinkSuggestionProvider(metadataEnricher).WithAlbumImportMetadataEnricher(metadataEnricher)
	}
	music.RegisterRoutes(musicGroup, musicService)
	reputation.RegisterRoutes(group.Group("/reputation"), reputation.NewService(db))
	portal.RegisterRoutes(group.Group("/portal"), portalService)
	studio.RegisterRoutes(group.Group("/studio"), studio.NewService(db))
	paperService := passedPaperService
	if paperService == nil {
		paperService = papers.NewService(db)
	}
	papers.RegisterRoutes(group.Group("/papers"), paperService)
	lifecycle.RegisterRoutes(group.Group("/content"), lifecycle.NewService(db))
	user_theme.RegisterRoutes(group, user_theme.NewHandler(user_theme.NewService(db)))
	timeline.RegisterRoutes(r, db)
	timelines.RegisterRoutes(group.Group("/timeline"), timelines.NewService(db))
	video.RegisterRoutes(r, db, s3Client)
	podcast.RegisterRoutes(r, db, s3Client)

	handlers.SetupAuthRoutes(r, db, emailService)
	handlers.SetupSiteRoutes(r, db)
	handlers.SetupClientErrorRoutes(r, db)
	handlers.SetupOnboardingRoutes(r, db)
	handlers.SetupUserRoutes(r, db)
	handlers.SetupBlogUploadRoutes(r, db, s3Client)
	handlers.SetupUploadRoutes(r, db, s3Client)
	handlers.SetupSongRoutes(r, db, s3Client)
	handlers.SetupAlbumRoutes(r, db, s3Client)
	handlers.SetupArtistRoutes(r, db)
	handlers.SetupArtistWikiRoutes(r, db, s3Client)
	handlers.SetupEntryStatusRoutes(r, db)
	handlers.SetupRevisionRoutes(r, db, s3Client)
	handlers.SetupProtectionRoutes(r, db)
	handlers.SetupContentReportRoutes(r, db)
	handlers.SetupAdminRoutes(r, db, s3Client)

	r.GET("/ws/user", func(c *gin.Context) {
		userHub.ServeWS(c, db)
	})

	collabGroup := r.Group("/api/v1/collab")
	collabGroup.Use(middleware.AuthMiddleware())
	collabGroup.GET("/ws/:roomID", handlers.RequireBlogPostEditAccess(db, collabHub.ServeWS))
}

func shouldInvalidatePublicDiscoveryCache(method, path string) bool {
	privatePrefixes := []string{
		"/api/v1/papers/",
		"/api/v1/dm/",
		"/api/v1/notifications",
		"/api/v1/mail/",
		"/api/v1/auth/",
		"/api/v1/content/events",
		"/api/v1/content/progress",
		"/api/v1/content/reading-state",
		"/api/v1/books/me/",
		"/api/v1/music/playback-",
		"/api/v1/music/bookmarks",
		"/api/v1/music/plays",
		"/api/v1/music/recommendation-events",
		"/api/v1/music/playlists",
		"/api/v1/feed/reading-list",
		"/api/v1/feed/star",
		"/api/v1/feed/subscriptions",
		"/api/v1/user",
		"/api/v1/client-errors",
		"/api/v1/short-notes",
	}
	for _, prefix := range privatePrefixes {
		if strings.HasPrefix(path, prefix) {
			return false
		}
	}
	if method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete {
		return !strings.Contains(path, "/progress") &&
			!strings.Contains(path, "/read") &&
			!strings.Contains(path, "/reading-state") &&
			!strings.Contains(path, "/annotations") &&
			!strings.Contains(path, "/private")
	}
	return strings.Contains(path, "/posts") ||
		strings.Contains(path, "/revisions") ||
		strings.Contains(path, "/topics") ||
		strings.Contains(path, "/entries") ||
		strings.HasPrefix(path, "/api/v1/protection")
}
