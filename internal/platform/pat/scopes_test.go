package pat

import (
	"strings"
	"testing"
)

func TestRouteTableNeverListsAdminOrPrivilegedRoutes(t *testing.T) {
	forbidden := []string{"/admin", "/auth/", "/dm", "/moderation", "/users/me", "/notifications"}
	for route, scope := range RouteTable() {
		parts := strings.SplitN(route, " ", 2)
		if len(parts) != 2 || !strings.HasPrefix(parts[1], "/api/v1/") {
			t.Fatalf("route %q must be \"METHOD /api/v1/...\"", route)
		}
		for _, segment := range forbidden {
			if strings.Contains(parts[1], segment) {
				t.Fatalf("route table must not list %q (contains %q)", route, segment)
			}
		}
		if !ValidScope(scope) {
			t.Fatalf("route %q maps to unknown scope %q", route, scope)
		}
	}
}

func TestClipRoutesMapToClipScopes(t *testing.T) {
	want := map[string]string{
		"POST /api/v1/feed/saved-pages": ScopeClipWrite,
		"POST /api/v1/clippings":        ScopeClipWrite,
		"DELETE /api/v1/clippings/:id":  ScopeClipWrite,
		"GET /api/v1/clippings":         ScopeClipRead,
	}
	table := RouteTable()
	for route, scope := range want {
		if table[route] != scope {
			t.Fatalf("%s maps to %q, want %q", route, table[route], scope)
		}
	}
	if class, limit, window := RateClass(table["POST /api/v1/feed/saved-pages"], "POST"); class != ClassClip || limit != ClipLimitPerToken || window.Hours() != 24 {
		t.Fatalf("saved pages must use the daily clip quota, got %s %d %v", class, limit, window)
	}
}

func TestNormalizeScopes(t *testing.T) {
	got, ok := NormalizeScopes([]string{"feed:write", "feed:read", "feed:read"})
	if !ok || strings.Join(got, ",") != "feed:read,feed:write" {
		t.Fatalf("NormalizeScopes = %v, %v", got, ok)
	}
	for _, input := range [][]string{nil, {}, {"admin"}, {"feed:read", "private:read"}} {
		if _, ok := NormalizeScopes(input); ok {
			t.Fatalf("NormalizeScopes(%v) must fail", input)
		}
	}
}

func TestExpiryAndPrefix(t *testing.T) {
	for _, days := range []int{30, 90, 365} {
		if !ValidExpiryDays(days) {
			t.Fatalf("%d days must be allowed", days)
		}
	}
	for _, days := range []int{0, -1, 1, 366, 3650} {
		if ValidExpiryDays(days) {
			t.Fatalf("%d days must be rejected", days)
		}
	}
	if !IsToken("atp_abc") || IsToken("abc") || IsToken("ATP_abc") {
		t.Fatal("IsToken prefix check is wrong")
	}
	if _, ok := RouteScope("GET", ""); ok {
		t.Fatal("unmatched routes must never be allowed")
	}
	if scope, ok := RouteScope("get", "/api/v1/feed/timeline"); !ok || scope != ScopeFeedRead {
		t.Fatalf("RouteScope lower-case method = %q, %v", scope, ok)
	}
}

func TestRateClass(t *testing.T) {
	if class, limit, _ := RateClass(ScopeFeedRead, "GET"); class != ClassRead || limit != 120 {
		t.Fatalf("read class = %s/%d", class, limit)
	}
	if class, limit, _ := RateClass(ScopeFeedWrite, "POST"); class != ClassWrite || limit != 30 {
		t.Fatalf("write class = %s/%d", class, limit)
	}
	if class, limit, window := RateClass(ScopeClipWrite, "POST"); class != ClassClip || limit != 200 || window.Hours() != 24 {
		t.Fatalf("clip class = %s/%d/%s", class, limit, window)
	}
}
