package monthlystats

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

func at(year int, month time.Month, day, hour int) time.Time {
	return time.Date(year, month, day, hour, 0, 0, 0, location())
}

type fixture struct {
	db  *gorm.DB
	svc *Service
	a   uuid.UUID
	b   uuid.UUID
}

// The service is pinned to 2027-02-10 so 2027-01 is a finished month and 2027-02 is live.
func newFixture(t *testing.T) fixture {
	t.Helper()
	db := testdb.Open(t)
	testdb.Migrate(t, db,
		&model.User{}, &model.Channel{}, &model.Collection{}, &model.Post{}, &model.ShortNote{},
		&model.DiscussionTarget{}, &model.CommentEntry{}, &model.Debate{}, &model.DebateEntry{},
		&model.ContentReference{}, &model.FeedSource{}, &model.Subscription{},
		&model.ClientErrorDaily{}, &model.MonthlyStatsSnapshot{},
	)
	users := []model.User{
		{UUID: uuid.New(), Username: "a", Email: "a@example.com", Password: "x", Role: authctx.RoleUser, IsActive: true},
		{UUID: uuid.New(), Username: "b", Email: "b@example.com", Password: "x", Role: authctx.RoleUser, IsActive: true},
	}
	require.NoError(t, db.Create(&users).Error)
	require.NoError(t, db.Model(&model.User{}).Where("username = ?", "a").UpdateColumn("created_at", at(2027, 1, 5, 9)).Error)
	require.NoError(t, db.Model(&model.User{}).Where("username = ?", "b").UpdateColumn("created_at", at(2026, 12, 5, 9)).Error)
	svc := NewService(db)
	svc.now = func() time.Time { return at(2027, 2, 10, 10) }
	return fixture{db: db, svc: svc, a: users[0].UUID, b: users[1].UUID}
}

func (f fixture) create(t *testing.T, value any, when time.Time) {
	t.Helper()
	require.NoError(t, f.db.Create(value).Error)
	require.NoError(t, f.db.Model(value).UpdateColumn("created_at", when).Error)
}

func TestMonthlyCountsAndCitationRate(t *testing.T) {
	f := newFixture(t)
	postA := model.Post{UserID: f.a, Title: "p1", Content: "x", Status: "published"}
	postB := model.Post{UserID: f.a, Title: "p2", Content: "x", Status: "published"}
	draft := model.Post{UserID: f.b, Title: "draft", Content: "x", Status: "draft"}
	old := model.Post{UserID: f.b, Title: "old", Content: "x", Status: "published"}
	f.create(t, &postA, at(2027, 1, 10, 9))
	f.create(t, &postB, at(2027, 1, 20, 9))
	f.create(t, &draft, at(2027, 1, 21, 9))
	f.create(t, &old, at(2026, 12, 31, 23))
	note := model.ShortNote{UserID: f.b, Content: "n"}
	f.create(t, &note, at(2027, 1, 31, 23)) // last hour of the month, still January
	ref := func(sourceType string, id uuid.UUID, target string) {
		require.NoError(t, f.db.Create(&model.ContentReference{SourceType: sourceType, SourceID: id, SourceField: "content", TargetType: target, TargetID: uuid.New(), StartOffset: 0, EndOffset: 3}).Error)
	}
	ref("post", postA.ID, "post")
	ref("post", postA.ID, "debate") // same source twice counts once
	ref("post", postB.ID, "user")   // mentions of users are not citations
	ref("post", old.ID, "post")     // source outside the month
	ref("short_note", note.ID, "post")
	require.NoError(t, f.db.Create(&model.ClientErrorDaily{Day: "2027-01-15", Release: "r", Route: "/", Kind: "vue", Fingerprint: "f1", Count: 3}).Error)
	require.NoError(t, f.db.Create(&model.ClientErrorDaily{Day: "2027-02-01", Release: "r", Route: "/", Kind: "vue", Fingerprint: "f2", Count: 9}).Error)

	report, err := f.svc.Get("2027-01", 1)
	require.NoError(t, err)
	require.Len(t, report.Items, 1)
	s := report.Items[0]
	require.Equal(t, "2027-01", s.Month)
	require.True(t, s.Complete)
	require.EqualValues(t, 1, s.NewAccounts)
	require.EqualValues(t, 2, s.ActivePosters)
	require.EqualValues(t, 2, s.Posts.Count)
	require.EqualValues(t, 1, s.Posts.WithCitation)
	require.InDelta(t, 0.5, s.Posts.CitationRate, 1e-9)
	require.EqualValues(t, 1, s.ShortNotes.Count)
	require.InDelta(t, 1.0, s.ShortNotes.CitationRate, 1e-9)
	require.EqualValues(t, 3, s.ClientErrors.Total)
	require.EqualValues(t, 3, s.ClientErrors.ByKind["vue"])
}

func TestMonthlyPastMonthsAreSnapshotted(t *testing.T) {
	f := newFixture(t)
	first, err := f.svc.Get("2027-01", 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, first.Items[0].NewAccounts)

	var snapshots int64
	require.NoError(t, f.db.Model(&model.MonthlyStatsSnapshot{}).Count(&snapshots).Error)
	require.EqualValues(t, 1, snapshots)

	// A later change must not alter the finished month: it is read from the snapshot.
	late := model.User{UUID: uuid.New(), Username: "c", Email: "c@example.com", Password: "x", Role: authctx.RoleUser, IsActive: true}
	f.create(t, &late, at(2027, 1, 12, 9))
	again, err := f.svc.Get("2027-01", 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, again.Items[0].NewAccounts)

	// The current month is live and never stored.
	live, err := f.svc.Get("", 1)
	require.NoError(t, err)
	require.Equal(t, "2027-02", live.Items[0].Month)
	require.False(t, live.Items[0].Complete)
	require.NoError(t, f.db.Model(&model.MonthlyStatsSnapshot{}).Count(&snapshots).Error)
	require.EqualValues(t, 1, snapshots)
}

func TestMonthlyRangeAndValidation(t *testing.T) {
	f := newFixture(t)
	report, err := f.svc.Get("", 6)
	require.NoError(t, err)
	require.Len(t, report.Items, 3, "only 2027-02, 2027-01 and 2026-12 exist")
	require.Equal(t, []string{"2027-02", "2027-01", "2026-12"}, []string{report.Items[0].Month, report.Items[1].Month, report.Items[2].Month})

	for _, bad := range []string{"2027-13", "abc", "2027-03", "2026-11"} {
		_, err := f.svc.Get(bad, 1)
		require.Error(t, err, bad)
	}
	_, err = f.svc.Get("", 13)
	require.Error(t, err)
}

func TestMonthlySourceHealth(t *testing.T) {
	f := newFixture(t)
	now := at(2027, 2, 9, 9)
	healthy := model.FeedSource{SourceType: "external_rss", Hash: "h1", RssURL: "https://a/rss", LastFetchedAt: &now, FetchLastSuccessAt: &now}
	failing := model.FeedSource{SourceType: "external_rss", Hash: "h2", RssURL: "https://b/rss", LastFetchedAt: &now, FetchConsecutiveFailures: 3}
	never := model.FeedSource{SourceType: "external_rss", Hash: "h3", RssURL: "https://c/rss"}
	require.NoError(t, f.db.Create(&[]model.FeedSource{healthy, failing, never}).Error)
	report, err := f.svc.Get("", 1)
	require.NoError(t, err)
	require.EqualValues(t, 2, report.Items[0].SourceCount)
	require.InDelta(t, 0.5, report.Items[0].SourceHealth, 1e-9)
}

func TestMonthlyHTTPIsAdminOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	f := newFixture(t)
	router := gin.New()
	RegisterRoutes(router.Group("/api/v1"), f.db, f.svc)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/admin/stats/monthly", nil))
	require.Equal(t, http.StatusUnauthorized, response.Code)
}
