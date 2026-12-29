// Package pat defines personal access token scopes and the default-deny route
// table that decides which API routes a personal access token may call.
//
// A route that is not listed in routeScopes is never reachable with a personal
// access token. Never add administrator, moderation, direct message, account
// settings or token management routes here.
package pat

import (
	"net/http"
	"sort"
	"strings"
	"time"
)

// TokenPrefix marks personal access tokens so they can be routed before any
// database lookup.
const TokenPrefix = "atp_"

const (
	ScopeFeedRead       = "feed:read"
	ScopeFeedWrite      = "feed:write"
	ScopeReadLaterWrite = "readlater:write"
	ScopeClipWrite      = "clip:write"
	ScopeClipRead       = "clip:read"
	ScopeContentRead    = "content:read"
)

// MaxActiveTokens caps the active personal access tokens per user.
const MaxActiveTokens = 10

// AllowedExpiryDays lists the only lifetimes a token may be created with.
var AllowedExpiryDays = []int{30, 90, 365}

// Rate limit classes and quotas.
const (
	ClassRead  = "read"
	ClassWrite = "write"
	ClassClip  = "clip"

	ReadLimitPerToken  = 120
	WriteLimitPerToken = 30
	ClipLimitPerToken  = 200
	ReadLimitPerUser   = 600
)

var allScopes = []string{
	ScopeFeedRead,
	ScopeFeedWrite,
	ScopeReadLaterWrite,
	ScopeClipWrite,
	ScopeClipRead,
	ScopeContentRead,
}

// routeScopes maps "METHOD gin-full-path" to the scope it requires.
var routeScopes = map[string]string{
	"GET /api/v1/feed/subscriptions": ScopeFeedRead,
	"GET /api/v1/feed/timeline":      ScopeFeedRead,
	"GET /api/v1/feed/items/:id":     ScopeFeedRead,
	"GET /api/v1/feed/reading-list":  ScopeFeedRead,

	"POST /api/v1/feed/subscriptions/auto-add": ScopeFeedWrite,
	"POST /api/v1/feed/subscriptions/resolve":  ScopeFeedWrite,
	"DELETE /api/v1/feed/subscriptions/:id":    ScopeFeedWrite,
	"POST /api/v1/feed/timeline/mark-read":     ScopeFeedWrite,

	"POST /api/v1/feed/reading-list":                    ScopeReadLaterWrite,
	"DELETE /api/v1/feed/reading-list/:target_type/:id": ScopeReadLaterWrite,

	// 保存网页按“保存摘录”计额度（每令牌每天 200 次），与摘录共用 clip:write。
	"POST /api/v1/feed/saved-pages": ScopeClipWrite,
	"POST /api/v1/clippings":        ScopeClipWrite,
	"DELETE /api/v1/clippings/:id":  ScopeClipWrite,
	"GET /api/v1/clippings":         ScopeClipRead,

	"GET /api/v1/content/progress/:module/:id": ScopeContentRead,
	"GET /api/v1/content/continue":             ScopeContentRead,
}

// Scopes returns every grantable scope in a stable order.
func Scopes() []string {
	return append([]string(nil), allScopes...)
}

// ValidScope reports whether scope can be granted to a token.
func ValidScope(scope string) bool {
	for _, candidate := range allScopes {
		if candidate == scope {
			return true
		}
	}
	return false
}

// NormalizeScopes deduplicates and sorts scopes. ok is false when the list is
// empty or contains an unknown scope.
func NormalizeScopes(scopes []string) ([]string, bool) {
	seen := make(map[string]struct{}, len(scopes))
	normalized := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		scope = strings.TrimSpace(scope)
		if !ValidScope(scope) {
			return nil, false
		}
		if _, exists := seen[scope]; exists {
			continue
		}
		seen[scope] = struct{}{}
		normalized = append(normalized, scope)
	}
	if len(normalized) == 0 {
		return nil, false
	}
	sort.Strings(normalized)
	return normalized, true
}

// ValidExpiryDays reports whether days is one of AllowedExpiryDays.
func ValidExpiryDays(days int) bool {
	for _, allowed := range AllowedExpiryDays {
		if allowed == days {
			return true
		}
	}
	return false
}

// IsToken reports whether a bearer credential is a personal access token.
func IsToken(token string) bool {
	return strings.HasPrefix(token, TokenPrefix)
}

// RouteScope returns the scope required for method and the gin full path.
// ok is false for routes a personal access token may never call.
func RouteScope(method, fullPath string) (string, bool) {
	if fullPath == "" {
		return "", false
	}
	scope, ok := routeScopes[strings.ToUpper(method)+" "+fullPath]
	return scope, ok
}

// RouteTable returns a copy of the route table.
func RouteTable() map[string]string {
	table := make(map[string]string, len(routeScopes))
	for route, scope := range routeScopes {
		table[route] = scope
	}
	return table
}

// HasScope reports whether granted contains scope.
func HasScope(granted []string, scope string) bool {
	for _, candidate := range granted {
		if candidate == scope {
			return true
		}
	}
	return false
}

// RateClass returns the rate-limit class and its per-token quota and window.
func RateClass(scope, method string) (string, int, time.Duration) {
	if scope == ScopeClipWrite {
		return ClassClip, ClipLimitPerToken, 24 * time.Hour
	}
	switch strings.ToUpper(method) {
	case http.MethodGet, http.MethodHead:
		return ClassRead, ReadLimitPerToken, time.Minute
	default:
		return ClassWrite, WriteLimitPerToken, time.Minute
	}
}
