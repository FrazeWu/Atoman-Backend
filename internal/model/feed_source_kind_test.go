package model

import "testing"

func TestSourceKind(t *testing.T) {
	cases := []struct {
		kind                       string
		external, polled, fullText bool
	}{
		{SourceTypeExternalRSS, true, true, true},
		{SourceTypeInternalUser, false, false, false},
		{SourceTypeInternalChannel, false, false, false},
		{SourceTypeInternalCollection, false, false, false},
		{"", false, false, false},
	}
	for _, private := range []string{SourceTypeNewsletter, SourceTypeSavedPage} {
		if !(FeedSource{SourceType: private}).Kind().IsPrivate() {
			t.Errorf("kind %q must be private", private)
		}
	}
	if !(FeedSource{SourceType: SourceTypeSavedPage}).Kind().SupportsFullText() {
		t.Error("saved pages must support full text")
	}
	for _, c := range cases {
		k := FeedSource{SourceType: c.kind}.Kind()
		if k.IsExternal() != c.external || k.IsPolledByRSSCron() != c.polled || k.SupportsFullText() != c.fullText || k.IsPrivate() {
			t.Errorf("kind %q: unexpected helper results", c.kind)
		}
	}
}
