package feed

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"atoman/internal/middleware"
	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/authsession"
	"atoman/internal/testdb"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestGetMembershipIDsReturnsStarredReadingListAndBookmarkedIDs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	testdb.Migrate(t, db,
		&model.User{}, &model.AuthSession{},
		&model.FeedSource{}, &model.FeedItem{}, &model.FeedStarGroup{}, &model.FeedItemStar{},
		&model.ReadingListItem{}, &model.BookmarkFolder{}, &model.Bookmark{},
	)
	middleware.SetAuthDB(db)
	t.Cleanup(func() { middleware.SetAuthDB(nil) })

	user := model.User{Username: "member-user", Email: uuid.NewString() + "@example.org", Password: "hash", Role: authctx.RoleUser, IsActive: true}
	other := model.User{Username: "other-user", Email: uuid.NewString() + "@example.org", Password: "hash", Role: authctx.RoleUser, IsActive: true}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&other).Error)

	source := model.FeedSource{Title: "Source", RssURL: "https://example.org/" + uuid.NewString() + ".xml", SourceType: "external_rss"}
	require.NoError(t, db.Create(&source).Error)
	feedItem := model.FeedItem{FeedSourceID: source.ID, GUID: uuid.NewString(), Title: "Item", Link: "https://example.org/" + uuid.NewString()}
	require.NoError(t, db.Create(&feedItem).Error)

	postReadID := uuid.New()
	itemReadID := uuid.New()
	bookmarkPostID := uuid.New()
	otherID := uuid.New()

	require.NoError(t, db.Create(&model.FeedItemStar{UserID: user.UUID, FeedItemID: feedItem.ID, StarredAt: time.Now()}).Error)
	require.NoError(t, db.Create(&model.ReadingListItem{UserID: user.UUID, TargetType: "post", TargetID: postReadID, CreatedAt: time.Now()}).Error)
	require.NoError(t, db.Create(&model.ReadingListItem{UserID: user.UUID, TargetType: "feed_item", TargetID: itemReadID, CreatedAt: time.Now()}).Error)
	require.NoError(t, db.Create(&model.Bookmark{UserID: user.UUID, ContentID: bookmarkPostID}).Error)
	require.NoError(t, db.Create(&model.Bookmark{UserID: other.UUID, ContentID: otherID}).Error)

	creds, err := authsession.New(db).Create(user.UUID, authsession.KindAPI)
	require.NoError(t, err)

	r := gin.New()
	RegisterRoutes(r.Group("/api/v1/feed"), NewService(db))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/feed/membership-ids", nil)
	req.Header.Set("Authorization", "Bearer "+creds.Token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var payload struct {
		Data feedMembershipIDsDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	require.Equal(t, []uuid.UUID{feedItem.ID}, payload.Data.StarredItemIDs)
	require.Equal(t, []uuid.UUID{postReadID}, payload.Data.ReadingListPostIDs)
	require.Equal(t, []uuid.UUID{itemReadID}, payload.Data.ReadingListItemIDs)
	require.Equal(t, []uuid.UUID{bookmarkPostID}, payload.Data.BookmarkedPostIDs)
}
