package middleware

import (
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/authsession"
	"atoman/internal/platform/httpx"
	"atoman/internal/platform/pat"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"gorm.io/gorm"
)

const (
	AuthSessionCookieName    = "atoman_session"
	CSRFHeaderName           = "X-CSRF-Token"
	authSessionContextKey    = "auth_session"
	authResolutionContextKey = "auth_resolved_result"
)

type cachedAuthResolution struct {
	db         *gorm.DB
	credential requestCredential
	resolved   authsession.Resolved
	ok         bool
}

var (
	authDBMu sync.RWMutex
	authDB   *gorm.DB
)

func SetAuthDB(db *gorm.DB) {
	authDBMu.Lock()
	defer authDBMu.Unlock()
	authDB = db
}

func currentAuthDB() *gorm.DB {
	authDBMu.RLock()
	defer authDBMu.RUnlock()
	return authDB
}

type requestCredential struct {
	token   string
	kind    string
	present bool
}

func credentialFromRequest(c *gin.Context) requestCredential {
	if token, present := APITokenFromRequest(c.Request); present {
		if pat.IsToken(token) {
			return requestCredential{token: token, kind: authsession.KindPAT, present: true}
		}
		return requestCredential{token: token, kind: authsession.KindAPI, present: true}
	}
	cookie, err := c.Cookie(AuthSessionCookieName)
	if err != nil || strings.TrimSpace(cookie) == "" {
		return requestCredential{}
	}
	return requestCredential{token: cookie, kind: authsession.KindWeb, present: true}
}

// APITokenFromRequest accepts browser WebSocket credentials only during an upgrade.
// An explicitly supplied invalid credential must never fall back to a web cookie.
func APITokenFromRequest(r *http.Request) (string, bool) {
	authorization := strings.TrimSpace(r.Header.Get("Authorization"))
	if authorization != "" {
		parts := strings.Fields(authorization)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			return "", true
		}
		return parts[1], true
	}
	if !websocket.IsWebSocketUpgrade(r) {
		return "", false
	}
	var token string
	var present bool
	for _, protocol := range websocket.Subprotocols(r) {
		if strings.HasPrefix(protocol, "atoman.api.") {
			if present {
				return "", true
			}
			token, present = strings.TrimPrefix(protocol, "atoman.api."), true
		}
	}
	return token, present
}

// IsHTTPOrigin excludes opaque origins and URLs that are not serialized origins.
func IsHTTPOrigin(origin string) bool {
	parsed, err := url.Parse(origin)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") &&
		parsed.Hostname() != "" && parsed.User == nil && parsed.Path == "" &&
		parsed.RawQuery == "" && !parsed.ForceQuery && parsed.Fragment == ""
}

func resolveRequestSession(c *gin.Context) (authsession.Resolved, requestCredential, bool) {
	credential := credentialFromRequest(c)
	db := currentAuthDB()
	if !credential.present || credential.token == "" || db == nil {
		return authsession.Resolved{}, credential, false
	}
	if raw, exists := c.Get(authResolutionContextKey); exists {
		if cached, ok := raw.(cachedAuthResolution); ok &&
			cached.db == db &&
			cached.credential.kind == credential.kind &&
			cached.credential.token == credential.token {
			return cached.resolved, cached.credential, cached.ok
		}
	}
	resolved, err := authsession.New(db).AuthenticateWithContext(c.Request.Context(), credential.token, credential.kind)
	if err != nil {
		c.Set(authResolutionContextKey, cachedAuthResolution{
			db:         db,
			credential: credential,
			ok:         false,
		})
		return authsession.Resolved{}, credential, false
	}
	c.Set(authResolutionContextKey, cachedAuthResolution{
		db:         db,
		credential: credential,
		resolved:   resolved,
		ok:         true,
	})
	return resolved, credential, true
}

// CurrentResolvedAuthSession returns the already-authenticated session and user
// resolved by middleware for the current request, avoiding duplicate DB lookups.
func CurrentResolvedAuthSession(c *gin.Context) (authsession.Resolved, bool) {
	if c == nil {
		return authsession.Resolved{}, false
	}
	raw, exists := c.Get(authResolutionContextKey)
	if !exists {
		return authsession.Resolved{}, false
	}
	cached, ok := raw.(cachedAuthResolution)
	if !ok || !cached.ok {
		return authsession.Resolved{}, false
	}
	return cached.resolved, true
}

func setAuthContext(c *gin.Context, resolved authsession.Resolved) {
	role := resolved.User.Role
	if role == "" {
		role = authctx.RoleUser
	}
	authctx.SetCurrentUser(c, authctx.CurrentUser{
		ID:       resolved.User.UUID,
		Username: resolved.User.Username,
		Role:     role,
	})
	c.Set("user_id", resolved.User.UUID)
	c.Set("username", resolved.User.Username)
	c.Set("role", role)
	c.Set(authSessionContextKey, resolved.Session)
}

func CurrentAuthSession(c *gin.Context) (model.AuthSession, bool) {
	value, exists := c.Get(authSessionContextKey)
	if !exists {
		return model.AuthSession{}, false
	}
	session, ok := value.(model.AuthSession)
	return session, ok
}

func IsTrustedWebOrigin(rawOrigin string) bool {
	rawOrigin = strings.TrimRight(strings.TrimSpace(rawOrigin), "/")
	if rawOrigin == "" {
		return false
	}
	configured := strings.TrimRight(strings.TrimSpace(os.Getenv("FRONTEND_URL")), "/")
	if configured != "" && rawOrigin == configured {
		return true
	}
	if isConfiguredAllowedOrigin(rawOrigin) {
		return true
	}
	if rawOrigin == "https://www.atoman.org" || rawOrigin == "https://atoman.org" {
		return true
	}
	parsed, err := url.Parse(rawOrigin)
	if err != nil {
		return false
	}
	if parsed.Scheme == "http" && (parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1") {
		port, err := strconv.Atoi(parsed.Port())
		return err == nil && ((port >= 5173 && port <= 5180) || port == 52310)
	}
	if os.Getenv("ENV") == "production" {
		return false
	}
	return parsed.Scheme == "http" && (parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1")
}

func isConfiguredAllowedOrigin(origin string) bool {
	for _, allowed := range strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",") {
		allowed = strings.TrimRight(strings.TrimSpace(allowed), "/")
		if allowed == "" {
			continue
		}
		if origin == allowed {
			return true
		}
		if !strings.HasPrefix(allowed, "*.") {
			continue
		}
		parsed, err := url.Parse(origin)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			continue
		}
		host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
		suffix := strings.TrimSuffix(strings.ToLower(strings.TrimPrefix(allowed, "*.")), ".")
		if host != "" && suffix != "" && strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

func TrustedOriginMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !requiresCSRF(c.Request.Method) {
			c.Next()
			return
		}
		origin := c.GetHeader("Origin")
		if IsTrustedWebOrigin(origin) || (os.Getenv("ENV") != "production" && strings.TrimSpace(origin) == "") {
			c.Next()
			return
		}
		httpx.Error(c, apperr.Forbidden("auth.origin_invalid", "请求来源无效"))
		c.Abort()
	}
}

func requiresCSRF(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

// ExemptFromWebCSRF allows unprivileged public telemetry beacons to be sent
// without a CSRF header (e.g. sendBeacon or idle mobile page-view pings).
func ExemptFromWebCSRF(method, path string) bool {
	return method == http.MethodPost && (path == "/api/v1/client-errors" || path == "/api/v1/site/visits")
}

func verifyWebRequest(c *gin.Context, resolved authsession.Resolved, credential requestCredential) bool {
	if credential.kind != authsession.KindWeb || !requiresCSRF(c.Request.Method) || ExemptFromWebCSRF(c.Request.Method, c.Request.URL.Path) {
		return true
	}
	if !IsTrustedWebOrigin(c.GetHeader("Origin")) || !authsession.New(currentAuthDB()).VerifyCSRF(resolved.Session, c.GetHeader(CSRFHeaderName)) {
		httpx.Error(c, apperr.Forbidden("auth.csrf_invalid", "请求已失效，请刷新页面后重试"))
		c.Abort()
		return false
	}
	return true
}

func AuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		resolved, credential, ok := resolveRequestSession(c)
		if !authorizePAT(c, resolved, credential, ok) {
			return
		}
		if !credential.present {
			httpx.Error(c, apperr.Unauthorized("Authorization required"))
			c.Abort()
			return
		}
		if !ok {
			httpx.Error(c, apperr.Unauthorized("Invalid token"))
			c.Abort()
			return
		}
		if !verifyWebRequest(c, resolved, credential) {
			return
		}
		setAuthContext(c, resolved)
		c.Next()
	}
}

func StableAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		resolved, credential, ok := resolveRequestSession(c)
		if !authorizePAT(c, resolved, credential, ok) {
			return
		}
		if !credential.present {
			httpx.Error(c, apperr.Unauthorized("Authorization required"))
			c.Abort()
			return
		}
		if !ok {
			httpx.Error(c, apperr.Unauthorized("Invalid token"))
			c.Abort()
			return
		}
		if !verifyWebRequest(c, resolved, credential) {
			return
		}
		setAuthContext(c, resolved)
		c.Next()
	}
}

func OptionalAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		resolved, credential, ok := resolveRequestSession(c)
		if !authorizePAT(c, resolved, credential, ok) {
			return
		}
		if !credential.present {
			c.Next()
			return
		}
		if !ok {
			log.Printf("[Auth] No valid auth session found")
			c.Next()
			return
		}
		if !verifyWebRequest(c, resolved, credential) {
			return
		}
		setAuthContext(c, resolved)
		c.Next()
	}
}
