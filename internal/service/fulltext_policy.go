package service

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"atoman/internal/model"
)

var resolveFullTextHostname = net.LookupIP

func CalculateNextFullTextRetryAt(now time.Time, attempt int) (time.Time, bool) {
	switch attempt {
	case 1:
		return now.Add(time.Hour), false
	case 2:
		return now.Add(6 * time.Hour), false
	case 3:
		return now.Add(24 * time.Hour), false
	case 4:
		return now.Add(72 * time.Hour), false
	default:
		return time.Time{}, true
	}
}

func DefaultFullTextEnabled(sourceType string) bool {
	return model.SourceKind(sourceType).SupportsFullText()
}

func IsFeedItemEligibleForFullText(source model.FeedSource, item model.FeedItem) bool {
	if !source.Kind().SupportsFullText() || !source.FullTextEnabled {
		return false
	}
	if isPodcastLikeFeedItem(item) {
		return false
	}
	return ValidateFullTextTargetURL(item.Link) == nil
}

func defaultFullTextStatusForSource(source model.FeedSource, item model.FeedItem, looksLikeFullText bool) string {
	if !IsFeedItemEligibleForFullText(source, item) {
		return FullTextStatusDisabled
	}
	if looksLikeFullText {
		return FullTextStatusDisabled
	}
	return FullTextStatusPending
}

func isPodcastLikeFeedItem(item model.FeedItem) bool {
	enclosureType := strings.ToLower(strings.TrimSpace(item.EnclosureType))
	if strings.HasPrefix(enclosureType, "audio/") || strings.HasPrefix(enclosureType, "video/") {
		return true
	}
	enclosureURL := strings.ToLower(strings.TrimSpace(item.EnclosureURL))
	if enclosureURL != "" {
		for _, suffix := range []string{".mp3", ".m4a", ".aac", ".ogg", ".opus", ".wav", ".mp4", ".m4v", ".mov", ".webm"} {
			if strings.Contains(enclosureURL, suffix) {
				return true
			}
		}
	}
	return strings.TrimSpace(item.Duration) != ""
}

func ValidateFullTextTargetURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() {
		return errors.New(FullTextErrorInvalidURL)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New(FullTextErrorInvalidURL)
	}

	hostname := strings.TrimSpace(u.Hostname())
	if hostname == "" || strings.EqualFold(hostname, "localhost") {
		return errors.New(FullTextErrorSSRFBlocked)
	}

	if addr, err := netip.ParseAddr(hostname); err == nil {
		if isBlockedFullTextIP(addr) {
			return errors.New(FullTextErrorSSRFBlocked)
		}
		return nil
	}

	ips, err := resolveFullTextHostname(hostname)
	if err != nil {
		return errors.New(FullTextErrorSSRFBlocked)
	}

	for _, ip := range ips {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			continue
		}
		if isBlockedFullTextIP(addr) {
			return errors.New(FullTextErrorSSRFBlocked)
		}
	}

	return nil
}

// fullTextBlockedPrefixes 是 netip 自带判断之外的特殊用途网段（运营商级 NAT、基准测试、保留段、NAT64、6to4 等）。
var fullTextBlockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
}

func isBlockedFullTextIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, prefix := range fullTextBlockedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return addr.IsUnspecified() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsMulticast()
}
