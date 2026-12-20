package searchtext

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxTerms         = 6
	MaxFallbackTerms = 4
)

var cjkConnectors = map[rune]bool{
	'的': true, '了': true, '与': true, '和': true, '及': true,
	'在': true, '是': true, '之': true, '为': true, '于': true,
	'而': true, '或': true, '对': true, '跟': true, '被': true,
	'把': true, '给': true, '到': true, '从': true,
}

// EscapeLike escapes SQL LIKE wildcards (\, %, _) for queries using ESCAPE '\'.
func EscapeLike(value string) string {
	return strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(value)
}

// Terms splits a query on Unicode whitespace (including full-width space),
// preserving punctuation/wildcards such as %, _, \, /, +, and @ as literals.
func Terms(query string) []string {
	fields := strings.Fields(query)
	if len(fields) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(fields))
	terms := make([]string, 0, min(len(fields), MaxTerms))
	for _, field := range fields {
		lower := strings.ToLower(field)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		terms = append(terms, field)
		if len(terms) >= MaxTerms {
			break
		}
	}
	return terms
}

// CJKFallbackTerms splits a single unspaced Han phrase (>= 4 runes) into
// non-stopword sub-terms for fallback matching when the exact phrase returns no hits.
// Example: "商业玩法" -> ["商业", "玩法"], "孔子和鲁国" -> ["孔子", "鲁国"].
// Returns nil when the query already has multiple terms, contains SQL wildcards,
// or cannot be cleanly segmented into at least two >=2-rune terms.
func CJKFallbackTerms(query string) []string {
	terms := Terms(query)
	if len(terms) != 1 {
		return nil
	}
	raw := terms[0]
	if strings.ContainsAny(raw, `%_\`) {
		return nil
	}
	runes := []rune(raw)
	if len(runes) < 4 {
		return nil
	}
	for _, r := range runes {
		if !unicode.Is(unicode.Han, r) {
			return nil
		}
	}

	// First split around common Chinese connector particles ("孔子和鲁国" -> ["孔子", "鲁国"]).
	var segments [][]rune
	var cur []rune
	for _, r := range runes {
		if cjkConnectors[r] {
			if len(cur) > 0 {
				segments = append(segments, cur)
				cur = nil
			}
			continue
		}
		cur = append(cur, r)
	}
	if len(cur) > 0 {
		segments = append(segments, cur)
	}

	out := make([]string, 0, MaxFallbackTerms)
	seen := make(map[string]bool, MaxFallbackTerms)
	appendUnique := func(s string) {
		if seen[s] || len(out) >= MaxFallbackTerms {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, seg := range segments {
		if len(seg) < 2 {
			continue
		}
		if len(seg) == 4 || len(seg) == 6 {
			for i := 0; i < len(seg); i += 2 {
				appendUnique(string(seg[i : i+2]))
			}
		} else {
			appendUnique(string(seg))
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

// EffectiveTerms returns whitespace terms, or CJKFallbackTerms when fallback is requested.
func EffectiveTerms(query string, useFallback bool) []string {
	if useFallback {
		return CJKFallbackTerms(query)
	}
	return Terms(query)
}

// IsExactOrFallbackQuery returns the first term set and whether a fallback attempt is available.
func IsCJKFallbackEligible(query string) bool {
	return len(CJKFallbackTerms(query)) >= 2
}

// AllTermsPresent reports whether every term appears (case-insensitively) in text.
func AllTermsPresent(text string, terms []string) bool {
	if len(terms) == 0 {
		return false
	}
	lower := strings.ToLower(text)
	for _, term := range terms {
		if !strings.Contains(lower, strings.ToLower(term)) {
			return false
		}
	}
	return true
}

// ScoreHit scores a search hit against query for deterministic cross-module ranking.
// Higher scores rank earlier. Exact ties keep original registration order via stable sort.
func ScoreHit(query, title, subtitle, snippet string) int {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return 0
	}
	qLower := strings.ToLower(trimmed)
	titleLower := strings.ToLower(strings.TrimSpace(title))
	subLower := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(subtitle), "@"))
	snipLower := strings.ToLower(strings.TrimSpace(snippet))
	terms := Terms(trimmed)

	switch {
	case titleLower == qLower:
		return 100
	case subLower != "" && subLower == qLower && strings.HasPrefix(strings.TrimSpace(subtitle), "@"):
		return 95
	case strings.HasPrefix(titleLower, qLower):
		return 80
	case strings.Contains(titleLower, qLower):
		return 65
	case len(terms) > 1 && AllTermsPresent(titleLower, terms):
		return 55
	case subLower != "" && subLower == qLower:
		return 45
	case subLower != "" && strings.Contains(subLower, qLower):
		return 35
	case len(terms) > 1 && AllTermsPresent(titleLower+" "+subLower, terms):
		return 30
	case snipLower != "" && strings.Contains(snipLower, qLower):
		return 25
	case len(terms) > 1 && AllTermsPresent(titleLower+" "+subLower+" "+snipLower, terms):
		return 20
	}

	if fallback := CJKFallbackTerms(trimmed); len(fallback) >= 2 {
		switch {
		case AllTermsPresent(titleLower, fallback):
			return 50
		case AllTermsPresent(titleLower+" "+subLower, fallback):
			return 28
		case AllTermsPresent(titleLower+" "+subLower+" "+snipLower, fallback):
			return 18
		}
	}
	return 10
}

// ExtractSnippet compacts whitespace and centers a radius-rune excerpt on the
// earliest occurrence of the full query, any whitespace term, or any CJK fallback sub-term.
func ExtractSnippet(value, query string, radius int, ellipsis string) string {
	cleaned := strings.Join(strings.Fields(value), " ")
	if cleaned == "" || radius <= 0 {
		return ""
	}
	runes := []rune(cleaned)
	if len(runes) <= radius {
		return cleaned
	}
	if ellipsis == "" {
		ellipsis = "…"
	}
	lowerVal := strings.ToLower(cleaned)
	matchByteIdx := -1
	qTrimmed := strings.TrimSpace(query)
	if qTrimmed != "" {
		matchByteIdx = strings.Index(lowerVal, strings.ToLower(qTrimmed))
		if matchByteIdx < 0 {
			candidates := append(Terms(qTrimmed), CJKFallbackTerms(qTrimmed)...)
			for _, cand := range candidates {
				if idx := strings.Index(lowerVal, strings.ToLower(cand)); idx >= 0 && (matchByteIdx < 0 || idx < matchByteIdx) {
					matchByteIdx = idx
				}
			}
		}
	}
	start := 0
	if matchByteIdx >= 0 {
		matchRune := utf8.RuneCountInString(cleaned[:matchByteIdx])
		start = matchRune - radius/3
		if start < 0 {
			start = 0
		}
		if start+radius > len(runes) {
			start = max(0, len(runes)-radius)
		}
	}
	end := min(len(runes), start+radius)
	var b strings.Builder
	b.Grow(len(cleaned) + len(ellipsis)*2)
	if start > 0 {
		b.WriteString(ellipsis)
	}
	b.WriteString(string(runes[start:end]))
	if end < len(runes) {
		b.WriteString(ellipsis)
	}
	return b.String()
}
