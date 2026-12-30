package app

import (
	"context"
	"os"

	"atoman/internal/modules/blog"
	"atoman/internal/modules/books"
	"atoman/internal/modules/forum"
	"atoman/internal/modules/music"
	"atoman/internal/modules/search"
	"atoman/internal/modules/search/adapters"
	"atoman/internal/modules/shortnote"
	"atoman/internal/platform/meilisearch"
	"atoman/internal/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func registerSearchRoutes(group *gin.RouterGroup, db *gorm.DB) {
	registry := search.NewRegistry(func(ctx context.Context) (map[string]bool, error) {
		matrix, err := service.NewSiteAccessService(db.WithContext(ctx)).Load()
		if err != nil {
			return nil, err
		}
		modules := make(map[string]bool, len(matrix.Modules))
		for key, module := range matrix.Modules {
			modules[key] = module.Enabled != nil && *module.Enabled
		}
		return modules, nil
	})
	if err := registry.Register(adapters.NewBooksProvider(books.NewService(db))); err != nil {
		panic(err) // 固定的启动装配错误，不能静默遗漏已实现的 Provider。
	}
	if err := registry.Register(adapters.NewMusicProvider(music.NewService(db))); err != nil {
		panic(err)
	}
	if err := registry.Register(adapters.NewBlogProvider(blog.NewService(db), shortnote.NewService(db))); err != nil {
		panic(err)
	}
	if err := registry.Register(adapters.NewForumProvider(forum.NewRepo(db))); err != nil {
		panic(err)
	}
	if err := registry.Register(adapters.NewOracleProvider(db)); err != nil {
		panic(err)
	}
	feedFallback := adapters.NewPublicProvider(db, "feed", "RSS", adapters.PublicType("source", "订阅源", "title", "url", "description"), adapters.PublicType("article", "文章", "title", "summary", "author"))
	meiliCfg := meilisearch.LoadConfigFromEnv()
	var feedProvider search.SearchProvider = feedFallback
	if meiliCfg.Enabled() && meilisearch.FeedSearchBackend() == "meilisearch" {
		if client, err := meilisearch.NewClient(meiliCfg); err == nil {
			feedProvider = adapters.NewFeedSearchProvider(db, feedFallback, client, meiliCfg.FeedIndex, true)
		}
	}
	if err := registry.Register(feedProvider); err != nil {
		panic(err)
	}
	publicProviders := []*adapters.PublicProvider{
		adapters.NewPublicProvider(db, "video", "视频", adapters.PublicType("video", "视频", "title", "description")),
		adapters.NewPublicProvider(db, "podcast", "播客", adapters.PublicType("show", "节目", "name", "description"), adapters.PublicType("episode", "单集", "title", "content")),
		adapters.NewPublicProvider(db, "debate", "辩题", adapters.PublicType("debate", "辩题", "title", "description", "content")),
		adapters.NewPublicProvider(db, "timeline", "时间线", adapters.PublicType("person", "人物", "name", "bio"), adapters.PublicType("event", "事件", "title", "description", "content", "location")),
		adapters.NewPublicProvider(db, "users", "用户", adapters.PublicType("user", "用户", "username", "display_name", "bio")),
	}
	if os.Getenv("ATOMAN_MOVIES_ENABLED") == "true" {
		publicProviders = append(publicProviders, adapters.NewPublicProvider(db, "movies", "影视",
			adapters.PublicType("work", "影视作品", "title", "original_title", "description"),
			adapters.PublicType("person", "演职人员", "name", "original_name"),
			adapters.PublicType("list", "片单", "title", "description"),
			adapters.PublicType("review", "长评", "title", "summary")))
	}
	for _, provider := range publicProviders {
		if err := registry.Register(provider); err != nil {
			panic(err)
		}
	}
	search.RegisterRoutes(group, search.NewService(registry))
}
