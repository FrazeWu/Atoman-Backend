package oracle

import (
	"atoman/internal/middleware"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/httpx"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"
)

func number(c *gin.Context, key string, fallback int) int {
	v, e := strconv.Atoi(c.Query(key))
	if e != nil {
		return fallback
	}
	return v
}
func send(c *gin.Context, v any, e error) {
	if e != nil {
		httpx.Error(c, e)
		return
	}
	httpx.OK(c, http.StatusOK, v)
}
func RegisterRoutes(g *gin.RouterGroup, s *Service) {
	g.GET("/stats", func(c *gin.Context) { v, e := s.Stats(c.Request.Context()); send(c, v, e) })
	g.GET("/entries", func(c *gin.Context) {
		v, e := s.List(c.Request.Context(), Filter{Query: c.Query("q"), Origin: c.Query("origin"), Status: c.Query("status"), Sort: c.Query("sort"), Stage: c.Query("stage"), Page: number(c, "page", 1), Limit: number(c, "limit", 24)})
		send(c, v, e)
	})
	g.GET("/entry", func(c *gin.Context) { v, e := s.Entry(c.Request.Context(), c.Query("id")); send(c, v, e) })
	g.GET("/samples", func(c *gin.Context) {
		v, e := s.Samples(c.Request.Context(), c.Query("id"), number(c, "page", 1), number(c, "limit", 12))
		send(c, v, e)
	})
	g.GET("/inscription", func(c *gin.Context) {
		v, e := s.Inscription(c.Request.Context(), c.Query("id"), number(c, "n", 0))
		send(c, v, e)
	})
	g.GET("/entry/inscriptions", func(c *gin.Context) {
		v, e := s.EntryInscriptions(c.Request.Context(), c.Query("id"), number(c, "page", 1), number(c, "limit", 12))
		send(c, v, e)
	})
	g.GET("/plates", func(c *gin.Context) {
		v, e := s.Plates(c.Request.Context(), c.Query("q"), c.Query("sort"), number(c, "page", 1), number(c, "limit", 24))
		send(c, v, e)
	})
	g.GET("/plate", func(c *gin.Context) {
		v, e := s.Plate(c.Request.Context(), c.Query("document_id"))
		send(c, v, e)
	})
	g.GET("/research", func(c *gin.Context) { v, e := s.Research(c.Request.Context()); send(c, v, e) })
	g.GET("/quiz", func(c *gin.Context) {
		stage := c.DefaultQuery("stage", "intro")
		if stage != "all" && stageCount(stage) == 0 {
			send(c, nil, invalid("学习阶段无效"))
			return
		}
		q := s.db.WithContext(c.Request.Context()).Model(&Entry{}).Where("status IN ('editorial_reference','dataset_reference') AND char_length(display)=1")
		if stage != "all" {
			q = q.Where("course_order BETWEEN 1 AND ?", stageCount(stage))
		}
		var pool []Entry
		if e := q.Order("random()").Limit(85).Find(&pool).Error; e != nil {
			send(c, nil, e)
			return
		}
		count := min(12, max(1, number(c, "count", 8)))
		items := []gin.H{}
		used := map[string]bool{}
		for _, row := range pool {
			if used[row.Display] {
				continue
			}
			opts := []string{row.Display}
			seen := map[string]bool{row.Display: true}
			for _, other := range pool {
				if !seen[other.Display] {
					opts = append(opts, other.Display)
					seen[other.Display] = true
				}
				if len(opts) == 4 {
					break
				}
			}
			if len(opts) != 4 {
				continue
			}
			rand.Shuffle(len(opts), func(i, j int) { opts[i], opts[j] = opts[j], opts[i] })
			used[row.Display] = true
			items = append(items, gin.H{"id": row.ID, "reference": row.Display, "origin": row.Origin, "options": opts})
			if len(items) == count {
				break
			}
		}
		send(c, gin.H{"items": items, "count": len(items), "notice": "仅练习数据集参考标签，不构成学术确释。"}, nil)
	})
	for _, name := range []string{"image", "context"} {
		whole := name == "context"
		g.GET("/"+name, func(c *gin.Context) {
			payload, w, h, crop, e := s.ImageDetailed(c.Request.Context(), c.Query("id"), number(c, "n", 0), c.DefaultQuery("kind", "preview"), c.DefaultQuery("size", "thumb"), whole)
			if e != nil {
				httpx.Error(c, e)
				return
			}
			c.Header("Cache-Control", "public,max-age=86400")
			c.Header("X-Original-Width", strconv.Itoa(w))
			c.Header("X-Original-Height", strconv.Itoa(h))
			if !crop.Empty() {
				c.Header("X-Crop-X", strconv.Itoa(crop.Min.X))
				c.Header("X-Crop-Y", strconv.Itoa(crop.Min.Y))
				c.Header("X-Crop-Width", strconv.Itoa(crop.Dx()))
				c.Header("X-Crop-Height", strconv.Itoa(crop.Dy()))
			}
			c.Data(200, "image/jpeg", payload)
		})
	}
	private := g.Group("", middleware.AuthMiddleware())
	private.GET("/export/packages", func(c *gin.Context) {
		if _, ok := authctx.Current(c); !ok {
			send(c, nil, apperr.Unauthorized("请登录"))
			return
		}
		c.Header("Cache-Control", "private,no-store")
		send(c, s.ExportPackages(), nil)
	})
	private.GET("/export", func(c *gin.Context) {
		if _, ok := authctx.Current(c); !ok {
			send(c, nil, apperr.Unauthorized("请登录"))
			return
		}
		scope := c.DefaultQuery("scope", "metadata")
		if !allowed(scope, "metadata", "rubbing", "facsimile", "hust") {
			send(c, nil, invalid("下载范围无效"))
			return
		}
		serveOracleExport(c.Writer, c.Request, s, scope)
	})
	private.GET("/profile", func(c *gin.Context) {
		u, ok := authctx.Current(c)
		if !ok {
			send(c, nil, apperr.Unauthorized("请登录"))
			return
		}
		c.Header("Cache-Control", "private,no-store")
		v, e := s.GetProfile(c.Request.Context(), u.ID)
		send(c, v, e)
	})
	private.PUT("/profile", func(c *gin.Context) {
		u, ok := authctx.Current(c)
		if !ok {
			send(c, nil, apperr.Unauthorized("请登录"))
			return
		}
		c.Header("Cache-Control", "private,no-store")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 5<<20)
		var in struct {
			Revision int64           `json:"revision"`
			Payload  json.RawMessage `json:"payload"`
		}
		if c.ShouldBindJSON(&in) != nil || in.Revision < 0 || !validProfile(in.Payload) {
			send(c, nil, invalid("学习档案格式不正确或过大"))
			return
		}
		v, e := s.PutProfile(c.Request.Context(), u.ID, in.Revision, in.Payload)
		send(c, v, e)
	})
}
func validProfile(raw json.RawMessage) bool {
	if len(raw) == 0 || len(raw) > 4<<20 {
		return false
	}
	var p struct {
		Format    string                     `json:"format"`
		Learned   []string                   `json:"learned"`
		Favorites []string                   `json:"favorites"`
		Notes     map[string]string          `json:"notes"`
		Reviews   map[string]json.RawMessage `json:"reviews"`
		Dossiers  map[string]json.RawMessage `json:"dossiers"`
	}
	if json.Unmarshal(raw, &p) != nil || !allowed(p.Format, "oraclegraph-study-v1", "oraclegraph-study-v2") || p.Learned == nil || p.Favorites == nil || len(p.Learned) > 40000 || len(p.Favorites) > 40000 || len(p.Notes) > 40000 || len(p.Reviews) > 40000 || len(p.Dossiers) > 40000 {
		return false
	}
	for _, list := range [][]string{p.Learned, p.Favorites} {
		for _, id := range list {
			if !validID.MatchString(id) {
				return false
			}
		}
	}
	for id, n := range p.Notes {
		if !validID.MatchString(id) || utf8.RuneCountInString(n) > 1000 {
			return false
		}
	}
	for id, raw := range p.Reviews {
		var review struct {
			Question struct {
				ID        string   `json:"id"`
				Reference string   `json:"reference"`
				Options   []string `json:"options"`
			} `json:"question"`
			Attempts int64 `json:"attempts"`
			Errors   int64 `json:"errors"`
			Streak   int64 `json:"streak"`
			Last     int64 `json:"last"`
			Due      int64 `json:"due"`
		}
		if !validID.MatchString(id) || len(raw) > 200000 || json.Unmarshal(raw, &review) != nil || review.Question.ID != id || review.Question.Reference == "" || utf8.RuneCountInString(review.Question.Reference) > 64 || len(review.Question.Options) < 2 || len(review.Question.Options) > 8 || review.Attempts < 1 || review.Attempts > 1000000 || review.Errors < 0 || review.Errors > review.Attempts || review.Streak < 0 || review.Streak > review.Attempts || review.Last < 0 || review.Last > time.Now().UnixMilli()+86400000 || review.Due < 0 || review.Due > review.Last+61*86400000 {
			return false
		}
		seen := map[string]bool{}
		for _, opt := range review.Question.Options {
			if opt == "" || utf8.RuneCountInString(opt) > 64 || seen[opt] {
				return false
			}
			seen[opt] = true
		}
		if !seen[review.Question.Reference] {
			return false
		}
	}
	for id, raw := range p.Dossiers {
		var d struct {
			State    string `json:"state"`
			Claim    string `json:"claim"`
			Evidence []struct {
				ID     string `json:"id"`
				N      int    `json:"n"`
				Source string `json:"source"`
				Kind   string `json:"kind"`
				Note   string `json:"note"`
			} `json:"evidence"`
		}
		if !validID.MatchString(id) || len(raw) > 200000 || json.Unmarshal(raw, &d) != nil || !allowed(d.State, "pending", "investigating", "rejected") || utf8.RuneCountInString(d.Claim) > 1500 || len(d.Evidence) > 100 {
			return false
		}
		for _, ev := range d.Evidence {
			if !validID.MatchString(ev.ID) || ev.N < 0 || ev.N > 300000 || !allowed(ev.Kind, "neutral", "support", "counter") || utf8.RuneCountInString(ev.Source) > 200 || utf8.RuneCountInString(ev.Note) > 1000 {
				return false
			}
		}
	}
	return true
}
