package contentguard

import (
	"context"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/testdb"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newTestGuard(t *testing.T) (*Guard, *gorm.DB) {
	t.Helper()
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.ContentGuardRule{}, &model.ContentGuardFlag{},
		&model.ContentEntry{}, &model.CommentEntry{}, &model.DebateEntry{}, &model.DMConversation{})
	g := New(db)
	t.Cleanup(func() { SetDefault(nil) })
	SetDefault(g)
	return g, db
}

func addRule(t *testing.T, db *gorm.DB, pattern, matchType, level, scope string) model.ContentGuardRule {
	t.Helper()
	rule := model.ContentGuardRule{Pattern: pattern, MatchType: matchType, Level: level, Scope: scope, Enabled: true}
	require.NoError(t, db.Create(&rule).Error)
	return rule
}

func TestCheckMatchesLiteralRegexAndSpacedCJKText(t *testing.T) {
	g, db := newTestGuard(t)
	ctx := context.Background()
	block := addRule(t, db, "违禁词", MatchLiteral, LevelBlock, ScopeAll)
	addRule(t, db, `spam\d+`, MatchRegex, LevelReview, ScopeAll)
	g.Invalidate()

	d, err := g.Check(ctx, ScopeForum, "这里有违禁词出现")
	require.NoError(t, err)
	require.True(t, d.Blocked())
	require.Equal(t, block.ID, d.RuleID)

	d, err = g.Check(ctx, ScopeForum, "这里有违 禁\n词出现")
	require.NoError(t, err)
	require.True(t, d.Blocked(), "whitespace between CJK characters does not hide a word")

	d, err = g.Check(ctx, ScopeForum, "buy SPAM123 now")
	require.NoError(t, err)
	require.True(t, d.Flagged())

	d, err = g.Check(ctx, ScopeForum, "完全正常的内容")
	require.NoError(t, err)
	require.Empty(t, d.Level)
}

func TestCheckHonoursScopeAndBlockWinsOverReview(t *testing.T) {
	g, db := newTestGuard(t)
	ctx := context.Background()
	addRule(t, db, "forumonly", MatchLiteral, LevelBlock, ScopeForum)
	addRule(t, db, "both", MatchLiteral, LevelReview, ScopeAll)
	addRule(t, db, "both", MatchLiteral, LevelBlock, ScopeDM)
	g.Invalidate()

	d, _ := g.Check(ctx, ScopeBlog, "forumonly")
	require.Empty(t, d.Level, "rule scoped to forum ignores blog")
	d, _ = g.Check(ctx, ScopeForum, "forumonly")
	require.True(t, d.Blocked())
	d, _ = g.Check(ctx, ScopeComment, "both")
	require.True(t, d.Flagged())
	d, _ = g.Check(ctx, ScopeDM, "both")
	require.True(t, d.Blocked(), "block wins over review")
}

func TestCheckCachesRulesUntilTTLOrInvalidate(t *testing.T) {
	g, db := newTestGuard(t)
	ctx := context.Background()
	clock := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	g.now = func() time.Time { return clock }
	d, _ := g.Check(ctx, ScopeForum, "later")
	require.Empty(t, d.Level)

	addRule(t, db, "later", MatchLiteral, LevelBlock, ScopeAll)
	d, _ = g.Check(ctx, ScopeForum, "later")
	require.Empty(t, d.Level, "cached rules are reused")

	clock = clock.Add(61 * time.Second)
	d, _ = g.Check(ctx, ScopeForum, "later")
	require.True(t, d.Blocked(), "cache refreshes after 60 seconds")
}

func TestCheckCountsHitsAndSkipsDisabledRules(t *testing.T) {
	g, db := newTestGuard(t)
	ctx := context.Background()
	rule := addRule(t, db, "counted", MatchLiteral, LevelReview, ScopeAll)
	off := addRule(t, db, "ignored", MatchLiteral, LevelBlock, ScopeAll)
	require.NoError(t, db.Model(&off).Update("enabled", false).Error)
	g.Invalidate()

	_, _ = g.Check(ctx, ScopeForum, "counted")
	_, _ = g.Check(ctx, ScopeForum, "counted again")
	d, _ := g.Check(ctx, ScopeForum, "ignored")
	require.Empty(t, d.Level)
	var stored model.ContentGuardRule
	require.NoError(t, db.First(&stored, "id = ?", rule.ID).Error)
	require.EqualValues(t, 2, stored.HitCount)
}

func TestValidatePatternRejectsBadRegexAndEmpty(t *testing.T) {
	require.Error(t, ValidatePattern(MatchRegex, "("))
	require.Error(t, ValidatePattern(MatchLiteral, "   "))
	require.Error(t, ValidatePattern("glob", "x"))
	require.NoError(t, ValidatePattern(MatchRegex, `a+b`))
}

func TestEnforceReturnsBlockedErrorAndFlagQueuesReview(t *testing.T) {
	_, db := newTestGuard(t)
	ctx := context.Background()
	addRule(t, db, "blockme", MatchLiteral, LevelBlock, ScopeAll)
	addRule(t, db, "reviewme", MatchLiteral, LevelReview, ScopeAll)
	Default().Invalidate()

	_, err := Enforce(ctx, ScopeForum, "please blockme")
	require.Error(t, err)

	d, err := Enforce(ctx, ScopeForum, "please reviewme")
	require.NoError(t, err)
	target, author := uuid.New(), uuid.New()
	Flag(ctx, d, ScopeForum, "topic", target, author, "please reviewme")
	var flags []model.ContentGuardFlag
	require.NoError(t, db.Find(&flags).Error)
	require.Len(t, flags, 1)
	require.Equal(t, target, flags[0].TargetID)
	require.Equal(t, "pending", flags[0].Status)

	Flag(ctx, Decision{}, ScopeForum, "topic", uuid.New(), author, "clean")
	require.NoError(t, db.Find(&flags).Error)
	require.Len(t, flags, 1, "clean content is not flagged")
}

func TestChecksAreNoOpsWithoutADefaultGuard(t *testing.T) {
	SetDefault(nil)
	d, err := Enforce(context.Background(), ScopeForum, "anything")
	require.NoError(t, err)
	require.Empty(t, d.Level)
	require.NoError(t, CheckNewAccount(context.Background(), uuid.New(), ActionComment))
}

func TestNewAccountLimitsApplyOnlyInsideTheWindowAndAtTheBoundary(t *testing.T) {
	g, db := newTestGuard(t)
	ctx := context.Background()
	now := time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)
	g.now = func() time.Time { return now }
	newUser := model.User{UUID: uuid.New(), Username: "fresh", Email: "fresh@example.com", Password: "x", IsActive: true}
	oldUser := model.User{UUID: uuid.New(), Username: "old", Email: "old@example.com", Password: "x", IsActive: true}
	require.NoError(t, db.Create(&newUser).Error)
	require.NoError(t, db.Create(&oldUser).Error)
	require.NoError(t, db.Model(&newUser).UpdateColumn("created_at", now.Add(-24*time.Hour)).Error)
	require.NoError(t, db.Model(&oldUser).UpdateColumn("created_at", now.Add(-8*24*time.Hour)).Error)

	t.Setenv("CONTENTGUARD_NEW_ACCOUNT_COMMENTS_PER_HOUR", "3")
	for _, owner := range []uuid.UUID{newUser.UUID, oldUser.UUID} {
		for i := 0; i < 3; i++ {
			e := model.CommentEntry{TargetID: uuid.New(), AuthorID: owner, Content: "c", ContentHash: uuid.NewString(), Status: "active"}
			require.NoError(t, db.Create(&e).Error)
			require.NoError(t, db.Model(&e).UpdateColumn("created_at", now.Add(-10*time.Minute)).Error)
		}
	}
	err := CheckNewAccount(ctx, newUser.UUID, ActionComment)
	require.Error(t, err, "the 4th comment inside the hour is refused for a new account")
	require.NoError(t, CheckNewAccount(ctx, oldUser.UUID, ActionComment), "older accounts are not limited")

	t.Setenv("CONTENTGUARD_NEW_ACCOUNT_COMMENTS_PER_HOUR", "4")
	require.NoError(t, CheckNewAccount(ctx, newUser.UUID, ActionComment), "three of four allowed")

	t.Setenv("CONTENTGUARD_NEW_ACCOUNT_COMMENTS_PER_HOUR", "3")
	g.now = func() time.Time { return now.Add(51 * time.Minute) }
	require.NoError(t, CheckNewAccount(ctx, newUser.UUID, ActionComment), "comments older than an hour no longer count")
}

func TestNewAccountLimitIsSkippedForHighReputationUsers(t *testing.T) {
	g, db := newTestGuard(t)
	require.NoError(t, db.AutoMigrate(&model.ReputationRun{}, &model.UserReputationSnapshot{}))
	ctx := context.Background()
	now := time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)
	g.now = func() time.Time { return now }
	user := model.User{UUID: uuid.New(), Username: "trusted", Email: "trusted@example.com", Password: "x", IsActive: true}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Model(&user).UpdateColumn("created_at", now.Add(-24*time.Hour)).Error)
	t.Setenv("CONTENTGUARD_NEW_ACCOUNT_COMMENTS_PER_HOUR", "1")
	e := model.CommentEntry{TargetID: uuid.New(), AuthorID: user.UUID, Content: "c", ContentHash: uuid.NewString(), Status: "active"}
	require.NoError(t, db.Create(&e).Error)
	require.NoError(t, db.Model(&e).UpdateColumn("created_at", now.Add(-time.Minute)).Error)
	require.Error(t, CheckNewAccount(ctx, user.UUID, ActionComment))

	published := now
	run := model.ReputationRun{Status: model.ReputationRunPublished, QualityAlgorithmVersion: "v", ContributionRuleVersion: "v", WeightAlgorithmVersion: "v", StartedAt: now, PublishedAt: &published}
	require.NoError(t, db.Create(&run).Error)
	require.NoError(t, db.Create(&model.UserReputationSnapshot{RunID: run.ID, UserID: user.UUID, QualityState: "active", Quality: 59.9, EvaluationWeight: 0.599}).Error)
	require.Error(t, CheckNewAccount(ctx, user.UUID, ActionComment), "just below 60 is still limited")
	require.NoError(t, db.Model(&model.UserReputationSnapshot{}).Where("user_id = ?", user.UUID).Update("quality", 60).Error)
	require.NoError(t, CheckNewAccount(ctx, user.UUID, ActionComment), "quality 60 is exempt")
}
