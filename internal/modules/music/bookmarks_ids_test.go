package music

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestListBookmarkIDsReturnsAllSavedIDs(t *testing.T) {
	svc, db, user := newMusicHTTPTestService(t)

	artist := model.Artist{Name: "Artist", LifecycleStatus: model.MusicLifecycleActive}
	album := model.Album{Title: "Album", LifecycleStatus: model.MusicLifecycleActive}
	playlist := model.Playlist{UserID: user.ID, Name: "Playlist", IsPublic: true}
	require.NoError(t, db.Create(&artist).Error)
	require.NoError(t, db.Create(&album).Error)
	require.NoError(t, db.Create(&playlist).Error)

	require.NoError(t, db.Create(&model.AlbumBookmark{UserID: user.ID, AlbumID: album.ID}).Error)
	require.NoError(t, db.Create(&model.ArtistBookmark{UserID: user.ID, ArtistID: artist.ID}).Error)
	require.NoError(t, db.Create(&model.PlaylistBookmark{UserID: user.ID, PlaylistID: playlist.ID}).Error)

	r := gin.New()
	g := r.Group("/api/v1/music")
	g.Use(func(c *gin.Context) {
		authctx.SetCurrentUser(c, user)
		c.Next()
	})
	RegisterRoutes(g, svc)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/music/bookmarks/ids", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var payload struct {
		Data struct {
			AlbumIDs    []uuid.UUID `json:"album_ids"`
			ArtistIDs   []uuid.UUID `json:"artist_ids"`
			PlaylistIDs []uuid.UUID `json:"playlist_ids"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	require.Equal(t, []uuid.UUID{album.ID}, payload.Data.AlbumIDs)
	require.Equal(t, []uuid.UUID{artist.ID}, payload.Data.ArtistIDs)
	require.Equal(t, []uuid.UUID{playlist.ID}, payload.Data.PlaylistIDs)
}
