package movies

import (
	"net/http"
	"strconv"

	"atoman/internal/platform/apperr"
	"atoman/internal/platform/httpx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// RegisterRoutes exposes only public catalog reads; callers control rollout.
func RegisterRoutes(group *gin.RouterGroup, service *Service) {
	registerEngagement(group, service)
	// Catalog imports are offline-only; no third-party metadata routes.
	group.GET("/seo/sitemap", func(c *gin.Context) { v, e := service.Sitemap(c.Request.Context()); movieResult(c, v, e) })
	group.GET("/tags", func(c *gin.Context) {
		v, e := service.ListTags(c.Request.Context(), c.Query("q"))
		movieResult(c, v, e)
	})
	group.GET("/works", func(c *gin.Context) {
		f := CatalogFilter{Query: c.Query("q"), Order: c.Query("order"), Kind: c.Query("kind"), Category: c.Query("category"), Genre: c.Query("genre"), Country: c.Query("country"), HasPoster: c.Query("poster") == "1"}
		for key, dest := range map[string]*int{"limit": &f.Limit, "offset": &f.Offset, "year": &f.Year} {
			if value := c.Query(key); value != "" {
				n, err := strconv.Atoi(value)
				if err != nil || n < 0 || ((key == "limit" || key == "year") && n == 0) {
					httpx.Error(c, apperr.BadRequest("movies.invalid_filter", "Invalid pagination"))
					return
				}
				*dest = n
			}
		}
		page, err := service.List(c.Request.Context(), f)
		if err != nil {
			httpx.Error(c, err)
			return
		}
		httpx.OK(c, http.StatusOK, page)
	})
	group.GET("/works/:id", func(c *gin.Context) {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil || id == uuid.Nil {
			httpx.Error(c, apperr.BadRequest("movies.invalid_id", "Invalid movie ID"))
			return
		}
		detail, err := service.Detail(c.Request.Context(), id)
		if err != nil {
			httpx.Error(c, err)
			return
		}
		httpx.OK(c, http.StatusOK, detail)
	})
	group.GET("/works/:id/seasons/:seasonID", func(c *gin.Context) {
		workID, err := uuid.Parse(c.Param("id"))
		if err != nil || workID == uuid.Nil {
			httpx.Error(c, apperr.BadRequest("movies.invalid_id", "Invalid work ID"))
			return
		}
		seasonID, err := uuid.Parse(c.Param("seasonID"))
		if err != nil || seasonID == uuid.Nil {
			httpx.Error(c, apperr.BadRequest("movies.invalid_id", "Invalid season ID"))
			return
		}
		result, err := service.GetSeason(c.Request.Context(), workID, seasonID)
		if err != nil {
			httpx.Error(c, err)
			return
		}
		httpx.OK(c, http.StatusOK, result)
	})
	group.GET("/works/:id/sources/bangumi/:subjectID", func(c *gin.Context) {
		workID, e := uuid.Parse(c.Param("id"))
		subjectID, se := strconv.ParseInt(c.Param("subjectID"), 10, 64)
		if e != nil || workID == uuid.Nil || se != nil || subjectID <= 0 {
			httpx.Error(c, apperr.BadRequest("movies.invalid_id", "Invalid source ID"))
			return
		}
		values := map[string]int{"episode_offset": 0, "credit_offset": 0, "limit": 50}
		for k, v := range values {
			if raw := c.Query(k); raw != "" {
				n, err := strconv.Atoi(raw)
				if err != nil || n < 0 || (k == "limit" && (n < 1 || n > 100)) {
					httpx.Error(c, apperr.BadRequest("movies.invalid_filter", "Invalid pagination"))
					return
				}
				values[k] = n
			} else {
				values[k] = v
			}
		}
		result, err := service.BangumiDetails(c.Request.Context(), workID, subjectID, values["episode_offset"], values["credit_offset"], values["limit"])
		if err != nil {
			httpx.Error(c, err)
			return
		}
		httpx.OK(c, http.StatusOK, result)
	})
	group.GET("/people", func(c *gin.Context) {
		limit, err := strconv.Atoi(c.DefaultQuery("limit", "20"))
		if err != nil || limit < 1 {
			httpx.Error(c, apperr.BadRequest("movies.invalid_filter", "Invalid limit"))
			return
		}
		offset, err := strconv.Atoi(c.DefaultQuery("offset", "0"))
		if err != nil || offset < 0 {
			httpx.Error(c, apperr.BadRequest("movies.invalid_filter", "Invalid offset"))
			return
		}
		result, err := service.ListPeople(c.Request.Context(), c.Query("q"), limit, offset)
		if err != nil {
			httpx.Error(c, err)
			return
		}
		httpx.OK(c, http.StatusOK, result)
	})
	group.GET("/people/:id", func(c *gin.Context) {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil || id == uuid.Nil {
			httpx.Error(c, apperr.BadRequest("movies.invalid_id", "Invalid person ID"))
			return
		}
		result, err := service.GetPerson(c.Request.Context(), id)
		if err != nil {
			httpx.Error(c, err)
			return
		}
		httpx.OK(c, http.StatusOK, result)
	})
}
