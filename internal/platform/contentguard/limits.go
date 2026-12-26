package contentguard

import (
	"context"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/reportweight"

	"github.com/google/uuid"
)

// Actions limited for newly registered accounts.
const (
	ActionBlogPublish    = "blog_publish"
	ActionComment        = "comment"
	ActionDebateEntry    = "debate_entry"
	ActionDMConversation = "dm_conversation"
)

type limitSpec struct {
	env     string
	max     int
	window  time.Duration
	message string
}

var limitSpecs = map[string]limitSpec{
	ActionBlogPublish:    {"CONTENTGUARD_NEW_ACCOUNT_BLOG_PER_DAY", 2, 24 * time.Hour, "新账号每天最多发布 2 篇文章，请明天再试"},
	ActionComment:        {"CONTENTGUARD_NEW_ACCOUNT_COMMENTS_PER_HOUR", 20, time.Hour, "新账号评论过于频繁，请稍后再试"},
	ActionDebateEntry:    {"CONTENTGUARD_NEW_ACCOUNT_DEBATE_ENTRIES_PER_HOUR", 10, time.Hour, "新账号提交论点过于频繁，请稍后再试"},
	ActionDMConversation: {"CONTENTGUARD_NEW_ACCOUNT_DM_CONVERSATIONS_PER_DAY", 10, 24 * time.Hour, "新账号每天最多发起 10 个私信会话，请明天再试"},
}

func envInt(name string, fallback int) int {
	if raw := os.Getenv(name); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			return n
		}
	}
	return fallback
}

// NewAccountWindow is how long after registration an account counts as new.
func NewAccountWindow() time.Duration {
	return time.Duration(envInt("CONTENTGUARD_NEW_ACCOUNT_DAYS", 7)) * 24 * time.Hour
}

func errNewAccountLimit(message string) error {
	return apperr.New(http.StatusTooManyRequests, "contentguard.new_account_limit", message, nil)
}

// CheckNewAccount rejects the action when the account is inside the new-account window and
// has already reached the limit for it. Accounts past the window are never limited.
func CheckNewAccount(ctx context.Context, userID uuid.UUID, action string) error {
	g := Default()
	if g == nil || userID == uuid.Nil {
		return nil
	}
	spec, ok := limitSpecs[action]
	if !ok {
		return nil
	}
	var user model.User
	if err := g.db.WithContext(ctx).Select("uuid", "created_at").Where("uuid = ?", userID).Take(&user).Error; err != nil {
		return nil // unknown user: the write path reports that itself
	}
	now := g.now()
	if now.Sub(user.CreatedAt) >= NewAccountWindow() {
		return nil
	}
	if reportweight.IsEstablished(ctx, g.db, userID) {
		return nil // reputation at or above the threshold exempts the account
	}
	max := envInt(spec.env, spec.max)
	since := now.Add(-spec.window)
	count, err := g.countSince(ctx, action, userID, since)
	if err != nil {
		log.Printf("contentguard: count %s: %v", action, err)
		return nil // fail open
	}
	if count >= int64(max) {
		return errNewAccountLimit(spec.message)
	}
	return nil
}

func (g *Guard) countSince(ctx context.Context, action string, userID uuid.UUID, since time.Time) (int64, error) {
	db := g.db.WithContext(ctx)
	var n int64
	var err error
	switch action {
	case ActionBlogPublish:
		err = db.Model(&model.ContentEntry{}).
			Where("author_id = ? AND kind = ? AND published_at >= ?", userID, "blog", since).Count(&n).Error
	case ActionComment:
		err = db.Model(&model.CommentEntry{}).Where("author_id = ? AND created_at >= ?", userID, since).Count(&n).Error
	case ActionDebateEntry:
		err = db.Model(&model.DebateEntry{}).Where("user_id = ? AND created_at >= ?", userID, since).Count(&n).Error
	case ActionDMConversation:
		err = db.Model(&model.DMConversation{}).
			Where("((participant_a = ? AND participant_a_type = ?) OR (participant_b = ? AND participant_b_type = ?)) AND created_at >= ?",
				userID, model.DMPartyUser, userID, model.DMPartyUser, since).Count(&n).Error
	}
	return n, err
}
