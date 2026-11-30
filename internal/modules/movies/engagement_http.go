package movies

import (
	"atoman/internal/middleware"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/httpx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"net/http"
	"strconv"
	"time"
)

func movieUser(c *gin.Context) authctx.CurrentUser { u, _ := authctx.Current(c); return u }
func movieID(c *gin.Context, key string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(key))
	if err != nil || id == uuid.Nil {
		httpx.Error(c, apperr.BadRequest("movies.invalid_id", "Invalid ID"))
		return uuid.Nil, false
	}
	return id, true
}
func movieKind(c *gin.Context) string { return c.DefaultQuery("kind", "work") }
func movieResult(c *gin.Context, v any, err error) {
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, v)
}
func movieBody(c *gin.Context, v any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10)
	if c.ShouldBindJSON(v) != nil {
		httpx.Error(c, apperr.BadRequest("movies.invalid_request", "Invalid request"))
		return false
	}
	return true
}
func registerEngagement(g *gin.RouterGroup, s *Service) {
	public := g.Group("", middleware.OptionalAuthMiddleware())
	private := g.Group("", middleware.AuthMiddleware())
	public.GET("/targets/:id/rating", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		c.Header("Cache-Control", "private, no-store")
		v, e := s.GetRating(c.Request.Context(), id, movieKind(c), movieUser(c).ID)
		movieResult(c, v, e)
	})
	private.PUT("/targets/:id/rating", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		var in struct {
			Score *int `json:"score" binding:"required"`
		}
		if !movieBody(c, &in) {
			return
		}
		v, e := s.SetRating(c.Request.Context(), id, movieKind(c), movieUser(c).ID, in.Score)
		movieResult(c, v, e)
	})
	private.DELETE("/targets/:id/rating", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		v, e := s.SetRating(c.Request.Context(), id, movieKind(c), movieUser(c).ID, nil)
		movieResult(c, v, e)
	})
	public.GET("/rankings/high-rated", func(c *gin.Context) {
		year, e := strconv.Atoi(c.DefaultQuery("year", "0"))
		if e != nil {
			movieResult(c, nil, apperr.BadRequest("movies.invalid_filter", "Invalid year"))
			return
		}
		page, size := httpx.PageParams(c)
		v, e := s.Ranking(c.Request.Context(), c.Query("kind"), year, size, httpx.Offset(page, size))
		movieResult(c, v, e)
	})
	public.GET("/rankings/popular", func(c *gin.Context) {
		page, size := httpx.PageParams(c)
		v, e := s.Popular(c.Request.Context(), c.Query("kind"), size, httpx.Offset(page, size))
		movieResult(c, v, e)
	})
	private.GET("/me/statistics", func(c *gin.Context) {
		year, e := strconv.Atoi(c.DefaultQuery("year", strconv.Itoa(time.Now().Year())))
		if e != nil {
			movieResult(c, nil, apperr.BadRequest("movies.invalid_year", "Invalid year"))
			return
		}
		v, e := s.Statistics(c.Request.Context(), movieUser(c).ID, year)
		movieResult(c, v, e)
	})
	private.GET("/me/watches", func(c *gin.Context) { v, e := s.Watches(c.Request.Context(), movieUser(c).ID); movieResult(c, v, e) })
	private.PUT("/me/watches/:id", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		var in WatchInput
		if !movieBody(c, &in) {
			return
		}
		v, e := s.SaveWatch(c.Request.Context(), id, movieUser(c).ID, in)
		movieResult(c, v, e)
	})
	private.DELETE("/me/watches/:id", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		movieResult(c, nil, s.DeleteWatch(c.Request.Context(), id, movieUser(c).ID))
	})
	public.GET("/targets/:id/reviews", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		c.Header("Cache-Control", "private, no-store")
		v, e := s.Reviews(c.Request.Context(), id, movieUser(c).ID, movieKind(c))
		movieResult(c, v, e)
	})
	private.PUT("/targets/:id/reviews", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		var in ReviewInput
		if !movieBody(c, &in) {
			return
		}
		v, e := s.SaveReview(c.Request.Context(), id, movieUser(c).ID, movieKind(c), in)
		movieResult(c, v, e)
	})
	private.DELETE("/targets/:id/reviews", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		movieResult(c, nil, s.DeleteReview(c.Request.Context(), id, movieUser(c).ID))
	})
	public.GET("/targets/:id/long-reviews", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		v, e := s.LongReviews(c.Request.Context(), id, movieKind(c))
		movieResult(c, v, e)
	})
	for _, method := range []string{"PUT", "DELETE"} {
		private.Handle(method, "/targets/:id/long-reviews/:contentID", func(c *gin.Context) {
			id, ok := movieID(c, "id")
			if !ok {
				return
			}
			cid, ok := movieID(c, "contentID")
			if !ok {
				return
			}
			var in struct {
				Spoiler bool `json:"spoiler"`
			}
			remove := c.Request.Method == "DELETE"
			if !remove && !movieBody(c, &in) {
				return
			}
			movieResult(c, nil, s.LinkLongReview(c.Request.Context(), id, cid, movieUser(c).ID, movieKind(c), in.Spoiler, remove))
		})
	}
	public.GET("/lists", func(c *gin.Context) {
		v, e := s.Lists(c.Request.Context(), movieUser(c).ID, false)
		movieResult(c, v, e)
	})
	public.GET("/lists/:id", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		c.Header("Cache-Control", "private, no-store")
		v, e := s.GetList(c.Request.Context(), id, movieUser(c).ID)
		movieResult(c, v, e)
	})
	private.GET("/me/lists", func(c *gin.Context) {
		v, e := s.Lists(c.Request.Context(), movieUser(c).ID, true)
		movieResult(c, v, e)
	})
	private.POST("/me/lists", func(c *gin.Context) {
		var in ListInput
		if !movieBody(c, &in) {
			return
		}
		v, e := s.SaveList(c.Request.Context(), uuid.Nil, movieUser(c).ID, in)
		movieResult(c, v, e)
	})
	private.PUT("/me/lists/:id", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		var in ListInput
		if !movieBody(c, &in) {
			return
		}
		v, e := s.SaveList(c.Request.Context(), id, movieUser(c).ID, in)
		movieResult(c, v, e)
	})
	private.DELETE("/me/lists/:id", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		movieResult(c, nil, s.DeleteList(c.Request.Context(), id, movieUser(c).ID))
	})
	private.GET("/me/bookmarks", func(c *gin.Context) {
		v, e := s.BookmarkedLists(c.Request.Context(), movieUser(c).ID)
		movieResult(c, v, e)
	})
	for _, method := range []string{"PUT", "DELETE"} {
		private.Handle(method, "/lists/:id/bookmark", func(c *gin.Context) {
			id, ok := movieID(c, "id")
			if !ok {
				return
			}
			movieResult(c, nil, s.BookmarkList(c.Request.Context(), id, movieUser(c).ID, c.Request.Method == "DELETE"))
		})
	}
	public.GET("/works/:id/revisions", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		v, e := s.History(c.Request.Context(), id, "work")
		movieResult(c, v, e)
	})
	private.POST("/works/:id/poster", middleware.AdminMiddleware(s.db), func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 3<<20)
		var in PosterInput
		if c.ShouldBindJSON(&in) != nil {
			movieResult(c, nil, apperr.BadRequest("movies.invalid_poster", "Invalid poster"))
			return
		}
		v, e := s.SavePoster(c.Request.Context(), id, movieUser(c), in)
		movieResult(c, v, e)
	})
	private.PUT("/works/:id/metadata", middleware.AdminMiddleware(s.db), func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		var in MetadataInput
		if !movieBody(c, &in) {
			return
		}
		v, e := s.EditWork(c.Request.Context(), id, movieUser(c), in)
		movieResult(c, v, e)
	})
	private.POST("/works", middleware.AdminMiddleware(s.db), func(c *gin.Context) {
		var in struct {
			MetadataInput
			Kind string `json:"kind"`
		}
		if !movieBody(c, &in) {
			return
		}
		v, e := s.CreateWork(c.Request.Context(), movieUser(c), in.Kind, in.MetadataInput)
		movieResult(c, gin.H{"id": v}, e)
	})
	private.POST("/reviews/:id/report", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		var in struct {
			Reason string `json:"reason"`
		}
		if !movieBody(c, &in) {
			return
		}
		movieResult(c, nil, s.ReportReview(c.Request.Context(), id, movieUser(c).ID, in.Reason))
	})
	admin := private.Group("/admin", middleware.AdminMiddleware(s.db))
	// Metadata is saved directly; retain comment-report moderation only.
	admin.GET("/reports", func(c *gin.Context) { v, e := s.Reports(c.Request.Context(), movieUser(c)); movieResult(c, v, e) })
	admin.PUT("/reports/:id", func(c *gin.Context) {
		id, ok := movieID(c, "id")
		if !ok {
			return
		}
		var in struct {
			Remove *bool `json:"remove" binding:"required"`
		}
		if !movieBody(c, &in) {
			return
		}
		movieResult(c, nil, s.ResolveReport(c.Request.Context(), id, movieUser(c), *in.Remove))
	})
}
