package weeklysummary

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type fixture struct {
	db    *gorm.DB
	svc   *Service
	me    authctx.CurrentUser
	other authctx.CurrentUser
}

// The service is pinned to Wednesday 2027-01-20, so the default week is 2027-W02 (Jan 11 to Jan 18).
func inWindow(day, hour int) time.Time { return shanghai(2027, time.January, day, hour, 0) }

func newFixture(t *testing.T) fixture {
	t.Helper()
	db := testdb.Open(t)
	testdb.Migrate(t, db,
		&model.User{}, &model.Channel{}, &model.Collection{}, &model.Post{}, &model.ShortNote{},
		&model.ForumCategory{}, &model.ForumTopic{}, &model.ForumFollow{},
		&model.DiscussionTarget{}, &model.CommentEntry{},
		&model.Debate{}, &model.DebateFollow{}, &model.DebateEntry{}, &model.DebateChallenge{}, &model.DebateConclusionEvent{},
		&model.Notification{}, &model.ContentReference{},
	)
	users := []model.User{
		{UUID: uuid.New(), Username: "me", Email: "me@example.com", Password: "hash", Role: authctx.RoleUser, IsActive: true},
		{UUID: uuid.New(), Username: "other", Email: "other@example.com", Password: "hash", Role: authctx.RoleUser, IsActive: true},
	}
	require.NoError(t, db.Create(&users).Error)
	svc := NewService(db)
	svc.now = func() time.Time { return shanghai(2027, time.January, 20, 10, 0) }
	return fixture{
		db: db, svc: svc,
		me:    authctx.CurrentUser{ID: users[0].UUID, Username: "me", Role: authctx.RoleUser},
		other: authctx.CurrentUser{ID: users[1].UUID, Username: "other", Role: authctx.RoleUser},
	}
}

func (f fixture) createAt(t *testing.T, value any, at time.Time) {
	t.Helper()
	require.NoError(t, f.db.Create(value).Error)
	require.NoError(t, f.db.Model(value).UpdateColumn("created_at", at).Error)
}

func TestSummaryCountsRepliesOnFollowedTopics(t *testing.T) {
	f := newFixture(t)
	category := model.ForumCategory{Name: "General"}
	require.NoError(t, f.db.Create(&category).Error)
	topic := model.ForumTopic{UserID: f.other.ID, CategoryID: category.ID, Title: "Followed topic", Content: "body"}
	unfollowed := model.ForumTopic{UserID: f.other.ID, CategoryID: category.ID, Title: "Not followed", Content: "body"}
	require.NoError(t, f.db.Create(&topic).Error)
	require.NoError(t, f.db.Create(&unfollowed).Error)
	require.NoError(t, f.db.Create(&model.ForumFollow{UserID: f.me.ID, TargetType: "topic", TargetKey: topic.ID.String()}).Error)

	target := model.DiscussionTarget{Kind: "forum_topic", ResourceID: topic.ID, ResourceKey: topic.ID.String()}
	otherTarget := model.DiscussionTarget{Kind: "forum_topic", ResourceID: unfollowed.ID, ResourceKey: unfollowed.ID.String()}
	require.NoError(t, f.db.Create(&target).Error)
	require.NoError(t, f.db.Create(&otherTarget).Error)
	comment := func(targetID, author uuid.UUID, status string, at time.Time) {
		f.createAt(t, &model.CommentEntry{TargetID: targetID, AuthorID: author, Content: "c", ContentHash: uuid.NewString(), Status: status}, at)
	}
	comment(target.ID, f.other.ID, "active", inWindow(12, 9))
	comment(target.ID, f.other.ID, "active", inWindow(17, 23)) // Sunday evening is still inside the week
	comment(target.ID, f.me.ID, "active", inWindow(13, 9))     // my own reply
	comment(target.ID, f.other.ID, "hidden", inWindow(14, 9))  // not visible
	comment(target.ID, f.other.ID, "active", inWindow(18, 0))  // Monday 00:00 belongs to the next week
	comment(target.ID, f.other.ID, "active", inWindow(10, 23)) // before the week
	comment(otherTarget.ID, f.other.ID, "active", inWindow(12, 9))

	summary, err := f.svc.Get(f.me, "")
	require.NoError(t, err)
	require.Equal(t, "2027-W02", summary.Week)
	require.Len(t, summary.Topics, 1)
	require.Equal(t, topic.ID, summary.Topics[0].TopicID)
	require.Equal(t, "Followed topic", summary.Topics[0].Title)
	require.EqualValues(t, 2, summary.Topics[0].NewReplies)
	require.False(t, summary.Empty)
}

func TestSummaryReportsDebateProgress(t *testing.T) {
	f := newFixture(t)
	active := model.Debate{UserID: f.other.ID, Title: "Active debate", Status: model.DebateStatusActive}
	quiet := model.Debate{UserID: f.other.ID, Title: "Quiet debate", Status: model.DebateStatusActive}
	unfollowed := model.Debate{UserID: f.other.ID, Title: "Unfollowed debate", Status: model.DebateStatusActive}
	for _, d := range []*model.Debate{&active, &quiet, &unfollowed} {
		require.NoError(t, f.db.Create(d).Error)
	}
	require.NoError(t, f.db.Create(&model.DebateFollow{UserID: f.me.ID, DebateID: active.ID}).Error)
	require.NoError(t, f.db.Create(&model.DebateFollow{UserID: f.me.ID, DebateID: quiet.ID}).Error)

	entry := func(debateID, author uuid.UUID, at time.Time) model.DebateEntry {
		e := model.DebateEntry{DebateID: debateID, UserID: author, EntryType: model.DebateEntryTypeClaim, Stance: model.DebateEntryStanceSupport, Content: "x", Status: model.DebateEntryStatusActive}
		f.createAt(t, &e, at)
		return e
	}
	target := entry(active.ID, f.other.ID, inWindow(12, 9))
	entry(active.ID, f.other.ID, inWindow(13, 9))
	entry(active.ID, f.me.ID, inWindow(13, 10))       // mine
	entry(active.ID, f.other.ID, inWindow(9, 9))      // before the week
	entry(unfollowed.ID, f.other.ID, inWindow(12, 9)) // not followed
	f.createAt(t, &model.DebateChallenge{DebateID: active.ID, TargetType: model.DebateChallengeTargetEntry, TargetID: target.ID, CreatedBy: f.other.ID, ReasonCode: "mismatch", Rationale: "r", Status: "open"}, inWindow(14, 9))
	f.createAt(t, &model.DebateConclusionEvent{DebateID: active.ID, Direction: model.DebateVoteYes}, inWindow(15, 9))
	f.createAt(t, &model.DebateConclusionEvent{DebateID: active.ID, Direction: model.DebateVoteNo}, inWindow(16, 9))

	summary, err := f.svc.Get(f.me, "2027-W02")
	require.NoError(t, err)
	require.Len(t, summary.Debates, 1, "the quiet and unfollowed debates are left out")
	got := summary.Debates[0]
	require.Equal(t, active.ID, got.DebateID)
	require.EqualValues(t, 2, got.NewEntries)
	require.EqualValues(t, 1, got.NewChallenges)
	require.True(t, got.ConclusionChanged)
	require.Equal(t, model.DebateVoteNo, got.Conclusion, "the latest conclusion of the week")
}

func TestSummaryListsMentionsInTheWeekOnly(t *testing.T) {
	f := newFixture(t)
	mention := func(recipient, actor uuid.UUID, kind string, at time.Time) {
		f.createAt(t, &model.Notification{RecipientID: recipient, ActorID: &actor, Type: kind, SourceType: "comment_event", SourceID: uuid.New(), Meta: model.NotificationMeta{}}, at)
	}
	for day := 11; day <= 17; day++ {
		mention(f.me.ID, f.other.ID, "comment_mention", inWindow(day, 9))
	}
	mention(f.me.ID, f.other.ID, "content_mention", inWindow(17, 20))
	mention(f.me.ID, f.other.ID, "comment_reply", inWindow(12, 11))   // not a mention
	mention(f.me.ID, f.other.ID, "comment_mention", inWindow(8, 9))   // before the week
	mention(f.other.ID, f.me.ID, "comment_mention", inWindow(12, 12)) // someone else's

	summary, err := f.svc.Get(f.me, "")
	require.NoError(t, err)
	require.EqualValues(t, 8, summary.Mentions.Count)
	require.Len(t, summary.Mentions.Items, maxPreviewItems)
	require.Equal(t, "content_mention", summary.Mentions.Items[0].Type, "newest first")
}

func TestSummaryCountsCitationsOfMyContentByOthers(t *testing.T) {
	f := newFixture(t)
	mine := model.Post{UserID: f.me.ID, Title: "My article", Content: "body"}
	theirs := model.Post{UserID: f.other.ID, Title: "Their article", Content: "body"}
	require.NoError(t, f.db.Create(&mine).Error)
	require.NoError(t, f.db.Create(&theirs).Error)
	note := model.ShortNote{UserID: f.other.ID, Content: "a note citing my article"}
	require.NoError(t, f.db.Create(&note).Error)
	myNote := model.ShortNote{UserID: f.me.ID, Content: "my own note"}
	require.NoError(t, f.db.Create(&myNote).Error)

	ref := func(sourceType string, sourceID uuid.UUID, targetType string, targetID uuid.UUID, offset int, at time.Time) {
		f.createAt(t, &model.ContentReference{SourceType: sourceType, SourceID: sourceID, SourceField: "content", TargetType: targetType, TargetID: targetID, StartOffset: offset, EndOffset: offset + 5}, at)
	}
	ref("short_note", note.ID, "post", mine.ID, 0, inWindow(12, 9))
	ref("short_note", note.ID, "post", mine.ID, 20, inWindow(12, 9))  // same source cites twice: counts once
	ref("short_note", myNote.ID, "post", mine.ID, 0, inWindow(13, 9)) // I cite myself: ignored
	ref("short_note", note.ID, "post", theirs.ID, 0, inWindow(13, 9)) // not my content
	ref("short_note", uuid.New(), "post", mine.ID, 0, inWindow(8, 9)) // before the week

	summary, err := f.svc.Get(f.me, "")
	require.NoError(t, err)
	require.EqualValues(t, 1, summary.Citations.Count)
	require.Len(t, summary.Citations.Items, 1)
	require.Equal(t, mine.ID, summary.Citations.Items[0].TargetID)
	require.Equal(t, "post", summary.Citations.Items[0].TargetType)
	require.Equal(t, "My article", summary.Citations.Items[0].Title)
	require.EqualValues(t, 1, summary.Citations.Items[0].Count)
}

func TestSummaryIsEmptyAndPrivateToTheUser(t *testing.T) {
	f := newFixture(t)
	debate := model.Debate{UserID: f.other.ID, Title: "Someone else's", Status: model.DebateStatusActive}
	require.NoError(t, f.db.Create(&debate).Error)
	require.NoError(t, f.db.Create(&model.DebateFollow{UserID: f.other.ID, DebateID: debate.ID}).Error)
	f.createAt(t, &model.DebateEntry{DebateID: debate.ID, UserID: f.me.ID, EntryType: model.DebateEntryTypeClaim, Stance: model.DebateEntryStanceSupport, Content: "x", Status: model.DebateEntryStatusActive}, inWindow(12, 9))

	mine, err := f.svc.Get(f.me, "")
	require.NoError(t, err)
	require.True(t, mine.Empty)
	require.Empty(t, mine.Topics)
	require.Empty(t, mine.Debates)
	require.Zero(t, mine.Mentions.Count)

	theirs, err := f.svc.Get(f.other, "")
	require.NoError(t, err)
	require.Len(t, theirs.Debates, 1, "the other user follows that debate and sees my entry")
}

func TestSummaryRejectsAnonymousAndOutOfRangeWeeks(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Get(authctx.CurrentUser{}, "")
	require.Error(t, err)
	_, err = f.svc.Get(f.me, "2026-W40")
	require.Error(t, err)
}

func TestWeeklyHTTPRequiresLoginValidatesWeekAndIsNotCached(t *testing.T) {
	gin.SetMode(gin.TestMode)
	f := newFixture(t)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		if c.GetHeader("X-Test-User") == "me" {
			authctx.SetCurrentUser(c, f.me)
		}
		c.Next()
	})
	RegisterRoutes(router.Group("/api/v1"), f.svc)
	get := func(path, user string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		if user != "" {
			request.Header.Set("X-Test-User", user)
		}
		router.ServeHTTP(response, request)
		return response
	}

	require.Equal(t, http.StatusUnauthorized, get("/api/v1/notifications/weekly", "").Code)
	require.Equal(t, http.StatusBadRequest, get("/api/v1/notifications/weekly?week=nope", "me").Code)
	require.Equal(t, http.StatusBadRequest, get("/api/v1/notifications/weekly?week=2020-W01", "me").Code)
	ok := get("/api/v1/notifications/weekly?week=2027-W02", "me")
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())
	require.Contains(t, ok.Header().Get("Cache-Control"), "no-store")
	require.Contains(t, ok.Body.String(), `"week":"2027-W02"`)
}
