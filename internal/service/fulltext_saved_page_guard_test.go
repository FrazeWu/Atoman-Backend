package service

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"

	"atoman/internal/model"
)

func TestFullTextBlocksSpecialUseRanges(t *testing.T) {
	for _, raw := range []string{"100.64.0.1", "100.127.255.254", "0.1.2.3", "198.18.0.1", "192.0.0.8", "240.0.0.1", "64:ff9b::a00:1", "2002:7f00:1::1", "::ffff:100.64.0.1", "10.0.0.1", "127.0.0.1", "169.254.169.254"} {
		if !isBlockedFullTextIP(netip.MustParseAddr(raw)) {
			t.Errorf("%s must be blocked", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		if isBlockedFullTextIP(netip.MustParseAddr(raw)) {
			t.Errorf("%s must stay allowed", raw)
		}
	}
}

func TestSavedPagesNeverUseTheRenderer(t *testing.T) {
	var calls atomic.Int32
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"html":"<p>rendered</p>"}`))
	}))
	defer renderer.Close()
	t.Setenv("FULLTEXT_RENDERER_URL", renderer.URL)

	saved := &model.FeedSource{SourceType: model.SourceTypeSavedPage}
	if _, attempted, _ := fetchRenderedFullTextFor(saved, "https://example.com/a"); attempted {
		t.Fatal("saved pages must not be sent to the renderer")
	}
	if calls.Load() != 0 {
		t.Fatalf("renderer called %d times for a saved page", calls.Load())
	}

	external := &model.FeedSource{SourceType: model.SourceTypeExternalRSS}
	if _, attempted, _ := fetchRenderedFullTextFor(external, "https://example.com/a"); !attempted {
		t.Fatal("external feeds keep the renderer fallback")
	}
}
