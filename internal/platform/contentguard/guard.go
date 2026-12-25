// Package contentguard checks user-written content against admin-managed keyword rules and
// applies stricter limits to newly registered accounts.
//
// Write paths call the package-level functions. They do nothing until Init is called, so
// services and tests that do not configure a guard keep their previous behavior.
package contentguard

import (
	"context"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	MatchLiteral = "literal"
	MatchRegex   = "regex"

	LevelBlock  = "block"
	LevelReview = "review"

	ScopeAll       = "all"
	ScopeForum     = "forum"
	ScopeDebate    = "debate"
	ScopeShortNote = "short_note"
	ScopeBlog      = "blog"
	ScopeComment   = "comment"
	ScopeDM        = "dm"

	cacheTTL = 60 * time.Second
)

var validScopes = map[string]struct{}{
	ScopeAll: {}, ScopeForum: {}, ScopeDebate: {}, ScopeShortNote: {}, ScopeBlog: {}, ScopeComment: {}, ScopeDM: {},
}

// Decision is the outcome of a check. Level is empty when nothing matched.
type Decision struct {
	Level  string
	RuleID uuid.UUID
}

// Blocked reports whether the content must be rejected.
func (d Decision) Blocked() bool { return d.Level == LevelBlock }

// Flagged reports whether the content may be published but needs a moderator's look.
func (d Decision) Flagged() bool { return d.Level == LevelReview }

type compiledRule struct {
	rule  model.ContentGuardRule
	regex *regexp.Regexp
	lower string
}

// Guard holds the rule cache.
type Guard struct {
	db  *gorm.DB
	now func() time.Time

	mu       sync.RWMutex
	rules    []compiledRule
	loadedAt time.Time
	loaded   bool
}

func New(db *gorm.DB) *Guard { return &Guard{db: db, now: time.Now} }

// ErrBlocked is returned to the client when a block rule matches.
func ErrBlocked() error {
	return apperr.New(http.StatusUnprocessableEntity, "contentguard.blocked", "内容包含不允许的词语，请修改后再发布", nil)
}

var (
	defaultMu    sync.RWMutex
	defaultGuard *Guard
)

// Init installs the process-wide guard.
func Init(db *gorm.DB) *Guard {
	g := New(db)
	SetDefault(g)
	return g
}

// SetDefault replaces the process-wide guard; nil disables checks.
func SetDefault(g *Guard) {
	defaultMu.Lock()
	defaultGuard = g
	defaultMu.Unlock()
}

// Default returns the process-wide guard, or nil when none is installed.
func Default() *Guard {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultGuard
}

// compilePattern matches regex rules case-insensitively, like literal rules.
func compilePattern(pattern string) (*regexp.Regexp, error) { return regexp.Compile("(?i)" + pattern) }

// ValidatePattern rejects a rule that cannot be matched.
func ValidatePattern(matchType, pattern string) error {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" || len([]rune(pattern)) > 200 {
		return apperr.BadRequest("contentguard.invalid_pattern", "pattern must be 1 to 200 characters")
	}
	switch matchType {
	case MatchLiteral:
		return nil
	case MatchRegex:
		if _, err := compilePattern(pattern); err != nil {
			return apperr.BadRequest("contentguard.invalid_pattern", "regex does not compile")
		}
		return nil
	}
	return apperr.BadRequest("contentguard.invalid_match_type", "match_type must be literal or regex")
}

// Invalidate drops the cached rules so the next check reloads them.
func (g *Guard) Invalidate() {
	g.mu.Lock()
	g.loaded = false
	g.mu.Unlock()
}

func (g *Guard) load(ctx context.Context) ([]compiledRule, error) {
	g.mu.RLock()
	if g.loaded && g.now().Sub(g.loadedAt) < cacheTTL {
		rules := g.rules
		g.mu.RUnlock()
		return rules, nil
	}
	g.mu.RUnlock()

	var rows []model.ContentGuardRule
	if err := g.db.WithContext(ctx).Where("enabled = ?", true).Order("created_at ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	compiled := make([]compiledRule, 0, len(rows))
	for _, row := range rows {
		c := compiledRule{rule: row}
		if row.MatchType == MatchRegex {
			re, err := compilePattern(row.Pattern)
			if err != nil {
				continue // saved rules are validated; a bad row must not break publishing
			}
			c.regex = re
		} else {
			c.lower = strings.ToLower(row.Pattern)
		}
		compiled = append(compiled, c)
	}
	g.mu.Lock()
	g.rules, g.loadedAt, g.loaded = compiled, g.now(), true
	g.mu.Unlock()
	return compiled, nil
}

func stripSpace(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, text)
}

func (c compiledRule) matches(text, compact string) bool {
	if c.regex != nil {
		return c.regex.MatchString(text) || c.regex.MatchString(compact)
	}
	needle := c.lower
	lowerText, lowerCompact := strings.ToLower(text), strings.ToLower(compact)
	return strings.Contains(lowerText, needle) || strings.Contains(lowerCompact, stripSpace(needle))
}

// Check matches text against the rules for scope. Block wins over review.
// The text is tried as written and with all whitespace removed, so spaced-out CJK words match.
func (g *Guard) Check(ctx context.Context, scope string, text string) (Decision, error) {
	if g == nil || strings.TrimSpace(text) == "" {
		return Decision{}, nil
	}
	rules, err := g.load(ctx)
	if err != nil {
		// Fail open: a broken rule table must not stop people from publishing.
		log.Printf("contentguard: load rules: %v", err)
		return Decision{}, nil
	}
	compact := stripSpace(text)
	var decision Decision
	for _, c := range rules {
		if c.rule.Scope != ScopeAll && c.rule.Scope != scope {
			continue
		}
		if !c.matches(text, compact) {
			continue
		}
		if c.rule.Level == LevelBlock {
			decision = Decision{Level: LevelBlock, RuleID: c.rule.ID}
			break
		}
		if decision.Level == "" {
			decision = Decision{Level: LevelReview, RuleID: c.rule.ID}
		}
	}
	if decision.Level != "" {
		// Hit counts are informational; a failed update must not fail the user's request.
		_ = g.db.WithContext(ctx).Model(&model.ContentGuardRule{}).Where("id = ?", decision.RuleID).
			UpdateColumn("hit_count", gorm.Expr("hit_count + 1")).Error
	}
	return decision, nil
}

// Enforce checks text for the default guard. A block rule returns a 422 error; a review
// rule returns the decision so the caller can flag the content once it exists.
func Enforce(ctx context.Context, scope string, text string) (Decision, error) {
	g := Default()
	if g == nil {
		return Decision{}, nil
	}
	decision, err := g.Check(ctx, scope, text)
	if err != nil {
		return Decision{}, err
	}
	if decision.Blocked() {
		return decision, ErrBlocked()
	}
	return decision, nil
}

// Flag queues created content for moderator review when the decision asks for it.
// It is best effort: the content is already published, so failures are swallowed.
func Flag(ctx context.Context, decision Decision, scope, targetType string, targetID, userID uuid.UUID, text string) {
	g := Default()
	if g == nil || !decision.Flagged() || targetID == uuid.Nil {
		return
	}
	snapshot := strings.TrimSpace(text)
	if r := []rune(snapshot); len(r) > 300 {
		snapshot = string(r[:300])
	}
	_ = g.db.WithContext(ctx).Create(&model.ContentGuardFlag{
		Scope: scope, TargetType: targetType, TargetID: targetID, RuleID: decision.RuleID,
		UserID: userID, Snapshot: snapshot, Status: "pending",
	}).Error
}

// IsValidScope reports whether scope is a known rule scope.
func IsValidScope(scope string) bool { _, ok := validScopes[scope]; return ok }
