package middleware

import (
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"atoman/internal/platform/apperr"
	"atoman/internal/platform/audit"
	"atoman/internal/platform/authsession"
	"atoman/internal/platform/httpx"
	"atoman/internal/platform/pat"
	"atoman/internal/platform/ratelimit"
	"atoman/internal/platform/requestmeta"

	"github.com/gin-gonic/gin"
)

const patAuthorizedContextKey = "pat_authorized"

var (
	patLimiterMu sync.Mutex
	patLimiter   *ratelimit.Limiter
)

func currentPATLimiter() *ratelimit.Limiter {
	patLimiterMu.Lock()
	defer patLimiterMu.Unlock()
	if patLimiter == nil {
		patLimiter = ratelimit.NewFromEnv()
	}
	return patLimiter
}

// SetPATLimiter replaces the personal access token limiter. Tests use it to
// start from empty windows.
func SetPATLimiter(limiter *ratelimit.Limiter) {
	patLimiterMu.Lock()
	defer patLimiterMu.Unlock()
	patLimiter = limiter
}

func bearerIsPAT(r *http.Request) bool {
	token, present := APITokenFromRequest(r)
	return present && pat.IsToken(token)
}

// PATRouteGuard rejects personal access tokens on every route that is not in
// the pat route table, including routes without auth middleware. The global
// OptionalAuthMiddleware already enforces the table through authorizePAT; this
// guard is a second layer that needs no database lookup.
func PATRouteGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !bearerIsPAT(c.Request) {
			c.Next()
			return
		}
		if _, ok := pat.RouteScope(c.Request.Method, c.FullPath()); !ok {
			denyPATRoute(c)
			return
		}
		c.Next()
	}
}

func denyPATRoute(c *gin.Context) {
	httpx.Error(c, apperr.Forbidden("pat.route_not_allowed", "访问令牌不能用于此操作"))
	c.Abort()
}

// authorizePAT enforces the route table, scopes and rate limits for personal
// access tokens. It returns true for every other credential kind.
func authorizePAT(c *gin.Context, resolved authsession.Resolved, credential requestCredential, ok bool) bool {
	if credential.kind != authsession.KindPAT {
		return true
	}
	scope, listed := pat.RouteScope(c.Request.Method, c.FullPath())
	if !listed {
		if ok {
			recordPATScopeDenied(c, resolved, "route_not_allowed")
		}
		denyPATRoute(c)
		return false
	}
	if !ok {
		// Invalid or expired: the caller decides between 401 and anonymous.
		return true
	}
	if done, _ := c.Get(patAuthorizedContextKey); done == true {
		return true
	}
	if !pat.HasScope(resolved.Session.Scopes, scope) {
		recordPATScopeDenied(c, resolved, "scope_missing")
		httpx.Error(c, apperr.Forbidden("pat.scope_missing", "访问令牌没有此权限"))
		c.Abort()
		return false
	}
	limiter := currentPATLimiter()
	class, limit, window := pat.RateClass(scope, c.Request.Method)
	if allowed, retryAfter := limiter.Allow("pat:"+resolved.Session.ID.String()+":"+class, limit, window); !allowed {
		rejectPATRateLimited(c, retryAfter)
		return false
	}
	if class == pat.ClassRead {
		if allowed, retryAfter := limiter.Allow("pat-user:"+resolved.Session.UserID.String()+":"+class, pat.ReadLimitPerUser, time.Minute); !allowed {
			rejectPATRateLimited(c, retryAfter)
			return false
		}
	}
	c.Set(patAuthorizedContextKey, true)
	return true
}

func rejectPATRateLimited(c *gin.Context, retryAfter time.Duration) {
	seconds := int(retryAfter / time.Second)
	if retryAfter > time.Duration(seconds)*time.Second {
		seconds++
	}
	if seconds < 1 {
		seconds = 1
	}
	c.Header("Retry-After", strconv.Itoa(seconds))
	httpx.Error(c, apperr.New(http.StatusTooManyRequests, "pat.rate_limited", "请求过于频繁，请稍后重试", nil))
	c.Abort()
}

// recordPATScopeDenied writes at most one pat.scope_denied entry per token per
// hour so a misbehaving client cannot flood the audit log.
func recordPATScopeDenied(c *gin.Context, resolved authsession.Resolved, reason string) {
	db := currentAuthDB()
	if db == nil {
		return
	}
	if allowed, _ := currentPATLimiter().Allow("pat-audit:"+resolved.Session.ID.String(), 1, time.Hour); !allowed {
		return
	}
	userID := resolved.Session.UserID
	tokenID := resolved.Session.ID
	if err := audit.Record(db.WithContext(c.Request.Context()), audit.Entry{
		ActorID:    &userID,
		Action:     "pat.scope_denied",
		EntityType: "auth_session",
		EntityID:   &tokenID,
		Reason:     reason,
		Metadata: map[string]any{
			"token_id":  tokenID.String(),
			"name":      resolved.Session.Name,
			"scopes":    []string(resolved.Session.Scopes),
			"ip_prefix": requestmeta.FromGin(c).IPPrefix,
			"route":     strings.TrimSpace(c.Request.Method + " " + c.FullPath()),
		},
	}); err != nil {
		log.Printf("[Auth] failed to record personal access token denial: %v", err)
	}
}
