package httpx

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"atoman/internal/platform/authctx"

	"github.com/gin-gonic/gin"
)

const sessionCookieName = "atoman_session"

// IsAnonymousRequest reports whether c carries neither an authenticated user
// context nor session/bearer credentials, making a response safe to cache publicly.
func IsAnonymousRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	if _, ok := authctx.Current(c); ok {
		return false
	}
	if strings.TrimSpace(c.GetHeader("Authorization")) != "" {
		return false
	}
	if cookie, err := c.Cookie(sessionCookieName); err == nil && strings.TrimSpace(cookie) != "" {
		return false
	}
	return true
}

// AddVaryHeaders appends missing Vary tokens without overwriting existing ones.
func AddVaryHeaders(c *gin.Context, tokens ...string) {
	if c == nil {
		return
	}
	seen := make(map[string]struct{}, len(tokens))
	for _, existing := range c.Writer.Header().Values("Vary") {
		for _, part := range strings.Split(existing, ",") {
			normalized := strings.ToLower(strings.TrimSpace(part))
			if normalized != "" {
				seen[normalized] = struct{}{}
			}
		}
	}
	for _, token := range tokens {
		trimmed := strings.TrimSpace(token)
		if trimmed == "" {
			continue
		}
		normalized := strings.ToLower(trimmed)
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		c.Writer.Header().Add("Vary", trimmed)
	}
}

// MatchesIfNoneMatch checks a request If-None-Match header against an ETag token
// using weak comparison semantics suitable for equivalent HTTP representation checks.
func MatchesIfNoneMatch(header string, etag string) bool {
	header = strings.TrimSpace(header)
	etag = strings.TrimSpace(etag)
	if header == "" || etag == "" {
		return false
	}
	if header == "*" {
		return true
	}
	target := normalizeETagTag(etag)
	if target == "" {
		return false
	}
	for _, candidate := range strings.Split(header, ",") {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "*" {
			return true
		}
		if normalizeETagTag(trimmed) == target {
			return true
		}
	}
	return false
}

func normalizeETagTag(tag string) string {
	tag = strings.TrimSpace(tag)
	if strings.HasPrefix(tag, "W/") || strings.HasPrefix(tag, "w/") {
		tag = strings.TrimSpace(tag[2:])
	}
	return tag
}

// FormatPublicCacheControl builds a standard CDN/browser Cache-Control policy.
func FormatPublicCacheControl(maxAge, sMaxAge, staleWhileRevalidate int) string {
	return fmt.Sprintf("public, max-age=%d, s-maxage=%d, stale-while-revalidate=%d", maxAge, sMaxAge, staleWhileRevalidate)
}

// WriteRawPublicCachedJSON marshals payload, sets public Cache-Control only for
// unauthenticated requests (and private, no-cache for authenticated ones),
// emits ETag + Vary: Authorization, Cookie, and honors If-None-Match 304 responses.
func WriteRawPublicCachedJSON(c *gin.Context, status int, payload any, maxAge, sMaxAge, staleWhileRevalidate int) {
	AddVaryHeaders(c, "Authorization", "Cookie")
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		c.Header("Cache-Control", "no-store")
		c.JSON(status, payload)
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		Error(c, err)
		return
	}
	sum := sha256.Sum256(raw)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	c.Header("ETag", etag)
	if IsAnonymousRequest(c) {
		c.Header("Cache-Control", FormatPublicCacheControl(maxAge, sMaxAge, staleWhileRevalidate))
	} else {
		c.Header("Cache-Control", "private, no-cache")
	}
	if c.Request != nil && (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) {
		if MatchesIfNoneMatch(c.GetHeader("If-None-Match"), etag) {
			c.Status(http.StatusNotModified)
			return
		}
	}
	c.Data(status, "application/json; charset=utf-8", raw)
}

// CachedOK writes the standard {"data": ...} envelope with anonymous public caching and ETag support.
func CachedOK(c *gin.Context, data any, maxAge, sMaxAge, staleWhileRevalidate int) {
	WriteRawPublicCachedJSON(c, http.StatusOK, gin.H{"data": data}, maxAge, sMaxAge, staleWhileRevalidate)
}

// CachedList writes the standard paginated {"data": ..., "meta": ...} envelope with anonymous public caching and ETag support.
func CachedList(c *gin.Context, data any, page int, pageSize int, total int64, maxAge, sMaxAge, staleWhileRevalidate int) {
	hasMore := page > 0 && pageSize > 0 && total > 0 &&
		int64(page) <= (total-1)/int64(pageSize)
	meta := PageMeta{Page: page, PageSize: pageSize, Total: total, HasMore: hasMore}
	WriteRawPublicCachedJSON(c, http.StatusOK, gin.H{"data": data, "meta": meta}, maxAge, sMaxAge, staleWhileRevalidate)
}
