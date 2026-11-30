package movies

import (
	"atoman/internal/middleware"
	"atoman/internal/platform/apperr"
	"github.com/gin-gonic/gin"
	"strconv"
)

func registerTMDB(g *gin.RouterGroup, s *Service) {
	t := TMDBFromEnvironment()
	p := g.Group("/external", middleware.AuthMiddleware())
	p.GET("/status", func(c *gin.Context) { movieResult(c, gin.H{"configured": t != nil}, nil) })
	p.GET("/search", func(c *gin.Context) {
		page, e := strconv.Atoi(c.DefaultQuery("page", "1"))
		if e != nil {
			movieResult(c, nil, apperr.BadRequest("movies.invalid_search", "Invalid page"))
			return
		}
		v, e := t.Search(c.Request.Context(), c.DefaultQuery("kind", "movie"), c.Query("q"), page)
		movieResult(c, v, e)
	})
	p.POST("/import", middleware.AdminMiddleware(s.db), func(c *gin.Context) {
		var in struct {
			Kind string `json:"kind"`
			ID   int    `json:"id"`
		}
		if !movieBody(c, &in) {
			return
		}
		id, e := s.ImportTMDB(c.Request.Context(), t, in.Kind, in.ID, movieUser(c))
		movieResult(c, gin.H{"id": id}, e)
	})
	p.GET("/discover", middleware.AdminMiddleware(s.db), func(c *gin.Context) {
		page, e := strconv.Atoi(c.DefaultQuery("page", "1"))
		if e != nil {
			movieResult(c, nil, apperr.BadRequest("movies.invalid_search", "Invalid page"))
			return
		}
		v, e := t.Discover(c.Request.Context(), c.DefaultQuery("kind", "movie"), page)
		movieResult(c, v, e)
	})
}
