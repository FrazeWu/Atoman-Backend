package music

import (
	"net/http"
	"strings"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/httpx"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func (h *Handler) enrichPlaylistCovers(playlists ...*model.Playlist) error {
	ids := make([]uuid.UUID, 0, len(playlists))
	for _, playlist := range playlists {
		if playlist != nil && strings.TrimSpace(playlist.CoverURL) == "" {
			ids = append(ids, playlist.ID)
		}
	}
	fallbacks, err := h.service.repo.PlaylistFirstSongCovers(ids)
	if err != nil {
		return err
	}
	for _, playlist := range playlists {
		if playlist != nil && strings.TrimSpace(playlist.CoverURL) == "" {
			playlist.CoverURL = fallbacks[playlist.ID]
		}
	}
	return nil
}

// listBookmarkIDs godoc
// @Summary 获取当前用户收藏的艺术家、专辑和歌单 ID 列表
// @Tags music-bookmarks
// @Produce json
// @Security BearerAuth
// @Security CookieAuth
// @Success 200 {object} map[string]interface{}
// @Failure 401 {object} handlers.ErrorResponse
// @Router /api/v1/music/bookmarks/ids [get]
func (h *Handler) listBookmarkIDs(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	albumIDs := []uuid.UUID{}
	if err := h.service.db.Model(&model.AlbumBookmark{}).
		Where("user_id = ?", user.ID).
		Pluck("album_id", &albumIDs).Error; err != nil {
		httpx.Error(c, err)
		return
	}
	artistIDs := []uuid.UUID{}
	if err := h.service.db.Model(&model.ArtistBookmark{}).
		Where("user_id = ?", user.ID).
		Pluck("artist_id", &artistIDs).Error; err != nil {
		httpx.Error(c, err)
		return
	}
	playlistIDs := []uuid.UUID{}
	if err := h.service.db.Model(&model.PlaylistBookmark{}).
		Where("user_id = ?", user.ID).
		Pluck("playlist_id", &playlistIDs).Error; err != nil {
		httpx.Error(c, err)
		return
	}
	if albumIDs == nil {
		albumIDs = []uuid.UUID{}
	}
	if artistIDs == nil {
		artistIDs = []uuid.UUID{}
	}
	if playlistIDs == nil {
		playlistIDs = []uuid.UUID{}
	}
	httpx.OK(c, http.StatusOK, gin.H{
		"album_ids":    albumIDs,
		"artist_ids":   artistIDs,
		"playlist_ids": playlistIDs,
	})
}

func (h *Handler) listArtistBookmarks(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	page, pageSize := httpx.PageParams(c)
	sort := c.DefaultQuery("sort", "latest")
	bookmarks, total, err := h.service.ListArtistBookmarks(user, page, pageSize, sort)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.List(c, bookmarks, page, pageSize, total)
}

func (h *Handler) createArtistBookmark(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	var req CreateArtistBookmarkRequest
	if err := bindJSON(c, &req); err != nil {
		httpx.Error(c, err)
		return
	}
	bookmark, err := h.service.BookmarkArtist(user, req.ArtistID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, bookmark)
}

func (h *Handler) deleteArtistBookmark(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	artistID, err := parseMusicID(c.Param("artistId"), "artistId")
	if err != nil {
		httpx.Error(c, err)
		return
	}
	if err := h.service.DeleteArtistBookmark(user, artistID); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"deleted": true})
}

// listAlbumBookmarks godoc
// @Summary 获取当前用户收藏的专辑
// @Tags music-bookmarks
// @Produce json
// @Security BearerAuth
// @Security CookieAuth
// @Param sort query string false "排序方式；游标仅支持 latest"
// @Param page query int false "页码"
// @Param page_size query int false "每页数量"
// @Param cursor query string false "仅 sort=latest 可用；传 cursor= 启动游标分页"
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Router /api/v1/music/bookmarks/albums [get]
func (h *Handler) listAlbumBookmarks(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	page, pageSize := httpx.PageParams(c)
	sort := c.DefaultQuery("sort", "latest")
	cursorRaw, useCursor := c.GetQuery("cursor")
	cursor, err := parseMusicCreatedAtCursor(strings.TrimSpace(cursorRaw))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	if useCursor {
		if normalizeBookmarkSort(sort) != BookmarkSortLatest {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "cursor requires sort=latest"))
			return
		}
		bookmarks, hasMore, err := h.service.ListLatestAlbumBookmarksAfter(user, pageSize, cursor)
		if err != nil {
			httpx.Error(c, err)
			return
		}
		nextCursor := ""
		if hasMore && len(bookmarks) > 0 {
			last := bookmarks[len(bookmarks)-1]
			nextCursor = encodeMusicCreatedAtCursor(last.CreatedAt, last.ID)
		}
		writeMusicCursorList(c, bookmarks, pageSize, hasMore, nextCursor)
		return
	}
	bookmarks, total, err := h.service.ListAlbumBookmarks(user, page, pageSize, sort)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.List(c, bookmarks, page, pageSize, total)
}

func (h *Handler) createAlbumBookmark(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	var req CreateAlbumBookmarkRequest
	if err := bindJSON(c, &req); err != nil {
		httpx.Error(c, err)
		return
	}
	bookmark, err := h.service.BookmarkAlbum(user, req.AlbumID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, bookmark)
}

func (h *Handler) deleteAlbumBookmark(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	albumID, err := parseMusicID(c.Param("albumId"), "albumId")
	if err != nil {
		httpx.Error(c, err)
		return
	}
	if err := h.service.DeleteAlbumBookmark(user, albumID); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"deleted": true})
}

// listPlaylistBookmarks godoc
// @Summary 获取当前用户收藏的歌单
// @Tags music-bookmarks
// @Produce json
// @Security BearerAuth
// @Security CookieAuth
// @Success 200 {object} PlaylistBookmarkListResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Router /api/v1/music/bookmarks/playlists [get]
func (h *Handler) listPlaylistBookmarks(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	page, pageSize := httpx.PageParams(c)
	sort := c.DefaultQuery("sort", "latest")
	bookmarks, total, err := h.service.ListPlaylistBookmarks(user, page, pageSize, sort)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	playlistRows := make([]*model.Playlist, 0, len(bookmarks))
	for index := range bookmarks {
		playlistRows = append(playlistRows, bookmarks[index].Playlist)
	}
	if err := h.enrichPlaylistCovers(playlistRows...); err != nil {
		httpx.Error(c, err)
		return
	}
	for index := range bookmarks {
		if bookmarks[index].Playlist != nil {
			bookmarks[index].Playlist.CoverURL = resolveMusicMediaURL(bookmarks[index].Playlist.CoverURL)
		}
	}
	httpx.List(c, bookmarks, page, pageSize, total)
}

// createPlaylistBookmark godoc
// @Summary 收藏歌单
// @Tags music-bookmarks
// @Accept json
// @Produce json
// @Security BearerAuth
// @Security CookieAuth
// @Param body body CreatePlaylistBookmarkRequest true "歌单"
// @Success 201 {object} model.PlaylistBookmark
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Router /api/v1/music/bookmarks/playlists [post]
func (h *Handler) createPlaylistBookmark(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	var req CreatePlaylistBookmarkRequest
	if err := bindJSON(c, &req); err != nil {
		httpx.Error(c, err)
		return
	}
	bookmark, err := h.service.BookmarkPlaylist(user, req.PlaylistID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, bookmark)
}

// deletePlaylistBookmark godoc
// @Summary 取消收藏歌单
// @Tags music-bookmarks
// @Produce json
// @Security BearerAuth
// @Security CookieAuth
// @Param playlistId path string true "歌单 ID"
// @Success 200 {object} map[string]bool
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Router /api/v1/music/bookmarks/playlists/{playlistId} [delete]
func (h *Handler) deletePlaylistBookmark(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	playlistID, err := parseMusicID(c.Param("playlistId"), "playlistId")
	if err != nil {
		httpx.Error(c, err)
		return
	}
	if err := h.service.DeletePlaylistBookmark(user, playlistID); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"deleted": true})
}

func (h *Handler) listPlaylists(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	page, pageSize := httpx.PageParams(c)
	sort := c.DefaultQuery("sort", "latest")
	playlists, total, err := h.service.ListPlaylists(user, page, pageSize, sort)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	playlistRows := make([]*model.Playlist, 0, len(playlists))
	for index := range playlists {
		playlistRows = append(playlistRows, &playlists[index])
	}
	if err := h.service.repo.HydratePlaylistStats(playlists); err != nil {
		httpx.Error(c, err)
		return
	}
	if err := h.enrichPlaylistCovers(playlistRows...); err != nil {
		httpx.Error(c, err)
		return
	}
	rows := make([]PlaylistSummaryResponse, 0, len(playlists))
	for _, playlist := range playlists {
		rows = append(rows, PlaylistSummaryResponse{
			ID:            playlist.ID,
			UserID:        playlist.UserID,
			Name:          playlist.Name,
			Description:   playlist.Description,
			CoverURL:      resolveMusicMediaURL(playlist.CoverURL),
			IsPublic:      playlist.IsPublic,
			Kind:          playlist.Kind,
			SongCount:     playlist.SongCount,
			BookmarkCount: playlist.BookmarkCount,
			PlayCount:     playlist.PlayCount,
		})
	}
	httpx.List(c, rows, page, pageSize, total)
}

// listPublicPlaylists godoc
// @Summary 获取公开歌单列表
// @Description 返回可被发现的公开歌单，匿名用户可访问。
// @Tags music-playlists
// @Produce json
// @Success 200 {object} PlaylistSummaryListResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Router /api/v1/music/playlists/public [get]
func (h *Handler) listPublicPlaylists(c *gin.Context) {
	page, pageSize := httpx.PageParams(c)
	playlists, total, err := h.service.ListPublicPlaylists(page, pageSize)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	playlistRows := make([]*model.Playlist, 0, len(playlists))
	for index := range playlists {
		playlistRows = append(playlistRows, &playlists[index])
	}
	if err := h.enrichPlaylistCovers(playlistRows...); err != nil {
		httpx.Error(c, err)
		return
	}

	rows := make([]PlaylistSummaryResponse, 0, len(playlists))
	for _, playlist := range playlists {
		rows = append(rows, PlaylistSummaryResponse{
			ID:            playlist.ID,
			UserID:        playlist.UserID,
			Name:          playlist.Name,
			Description:   playlist.Description,
			CoverURL:      resolveMusicMediaURL(playlist.CoverURL),
			IsPublic:      playlist.IsPublic,
			Kind:          playlist.Kind,
			SongCount:     playlist.SongCount,
			BookmarkCount: playlist.BookmarkCount,
			PlayCount:     playlist.PlayCount,
		})
	}
	httpx.List(c, rows, page, pageSize, total)
}

func buildPlaylistSummaryResponse(playlist model.Playlist) PlaylistSummaryResponse {
	return PlaylistSummaryResponse{
		ID:            playlist.ID,
		UserID:        playlist.UserID,
		Name:          playlist.Name,
		Description:   playlist.Description,
		CoverURL:      resolveMusicMediaURL(playlist.CoverURL),
		IsPublic:      playlist.IsPublic,
		Kind:          playlist.Kind,
		SongCount:     playlist.SongCount,
		BookmarkCount: playlist.BookmarkCount,
		PlayCount:     playlist.PlayCount,
	}
}

// createPlaylist godoc
// @Summary 创建歌单
// @Description 创建歌单，可同时设置简介、封面和是否公开。
// @Tags music-playlists
// @Accept json
// @Produce json
// @Param input body CreatePlaylistRequest true "歌单创建请求"
// @Success 201 {object} PlaylistSummaryResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/music/playlists [post]
func (h *Handler) createPlaylist(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	var req CreatePlaylistRequest
	if err := bindJSON(c, &req); err != nil {
		httpx.Error(c, err)
		return
	}
	playlist, err := h.service.CreatePlaylist(user, req)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, buildPlaylistSummaryResponse(playlist))
}

func (h *Handler) deletePlaylist(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	playlistID, err := parseMusicID(c.Param("id"), "id")
	if err != nil {
		httpx.Error(c, err)
		return
	}
	if err := h.service.DeletePlaylist(user, playlistID); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"deleted": true})
}

// getPlaylist godoc
// @Summary 获取歌单详情
// @Description 返回歌单详情。公开歌单支持匿名访问，私有歌单仅所有者可访问。
// @Tags music-playlists
// @Produce json
// @Param id path string true "歌单 ID"
// @Success 200 {object} PlaylistSummaryResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Router /api/v1/music/playlists/{id} [get]
func (h *Handler) getPlaylist(c *gin.Context) {
	user, _ := currentMusicUser(c)
	playlistID, err := parseMusicID(c.Param("id"), "id")
	if err != nil {
		httpx.Error(c, err)
		return
	}
	playlist, err := h.service.GetPlaylist(user, playlistID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	playlistRows := []model.Playlist{playlist}
	if err := h.service.repo.HydratePlaylistStats(playlistRows); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, buildPlaylistSummaryResponse(playlistRows[0]))
}

func (h *Handler) updatePlaylist(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	playlistID, err := parseMusicID(c.Param("id"), "id")
	if err != nil {
		httpx.Error(c, err)
		return
	}
	var req UpdatePlaylistRequest
	if err := bindJSON(c, &req); err != nil {
		httpx.Error(c, err)
		return
	}
	playlist, err := h.service.UpdatePlaylist(user, playlistID, req)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	playlistRows := []model.Playlist{playlist}
	if err := h.service.repo.HydratePlaylistStats(playlistRows); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, buildPlaylistSummaryResponse(playlistRows[0]))
}

// listPlaylistSongs godoc
// @Summary 获取歌单歌曲列表
// @Description 返回歌单中的歌曲列表。公开歌单支持匿名访问，私有歌单仅所有者可访问。
// @Tags music-playlists
// @Produce json
// @Param id path string true "歌单 ID"
// @Success 200 {object} PlaylistSongsListResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Router /api/v1/music/playlists/{id}/songs [get]
func (h *Handler) listPlaylistSongs(c *gin.Context) {
	user, _ := currentMusicUser(c)
	playlistID, err := parseMusicID(c.Param("id"), "id")
	if err != nil {
		httpx.Error(c, err)
		return
	}
	page, pageSize := httpx.PageParams(c)
	songs, total, err := h.service.ListPlaylistSongs(user, playlistID, page, pageSize)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.List(c, songs, page, pageSize, total)
}

// playlistSongStatus godoc
// @Summary 批量查询歌曲是否在歌单中
// @Tags music-playlists
// @Produce json
// @Param id path string true "歌单 ID"
// @Param song_ids query string true "逗号分隔的歌曲 UUID"
// @Security BearerAuth
// @Security CookieAuth
// @Success 200 {object} PlaylistSongStatusResponse
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Router /api/v1/music/playlists/{id}/songs/status [get]
func (h *Handler) playlistSongStatus(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	playlistID, err := parseMusicID(c.Param("id"), "id")
	if err != nil {
		httpx.Error(c, err)
		return
	}
	songIDs, err := parsePlaylistSongIDs(c.Query("song_ids"))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	matchedIDs, err := h.service.PlaylistSongIDs(user, playlistID, songIDs)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"song_ids": matchedIDs})
}

func parsePlaylistSongIDs(raw string) ([]uuid.UUID, error) {
	parts := strings.Split(raw, ",")
	if strings.TrimSpace(raw) == "" || len(parts) > 200 {
		return nil, apperr.BadRequest("validation.invalid_request", "song_ids must contain 1 to 200 IDs")
	}
	ids := make([]uuid.UUID, 0, len(parts))
	seen := make(map[uuid.UUID]struct{}, len(parts))
	for _, part := range parts {
		id, err := uuid.Parse(strings.TrimSpace(part))
		if err != nil {
			return nil, apperr.BadRequest("validation.invalid_request", "song_ids contains an invalid ID")
		}
		if _, exists := seen[id]; !exists {
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (h *Handler) addPlaylistSong(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	playlistID, err := parseMusicID(c.Param("id"), "id")
	if err != nil {
		httpx.Error(c, err)
		return
	}
	var req AddPlaylistSongRequest
	if err := bindJSON(c, &req); err != nil {
		httpx.Error(c, err)
		return
	}
	playlistSong, err := h.service.AddPlaylistSong(user, playlistID, req.SongID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, playlistSong)
}

// reorderPlaylistSongs godoc
// @Summary 调整歌单歌曲顺序
// @Description 使用完整歌曲 ID 列表更新歌单顺序，支持普通歌单和最爱歌单。
// @Tags music-playlists
// @Accept json
// @Produce json
// @Param id path string true "歌单 ID"
// @Param input body ReorderPlaylistSongsRequest true "完整歌曲顺序"
// @Success 200 {object} map[string]bool
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Security BearerAuth
// @Security CookieAuth
// @Router /api/v1/music/playlists/{id}/songs/order [put]
func (h *Handler) reorderPlaylistSongs(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	playlistID, err := parseMusicID(c.Param("id"), "id")
	if err != nil {
		httpx.Error(c, err)
		return
	}
	var req ReorderPlaylistSongsRequest
	if err := bindJSON(c, &req); err != nil {
		httpx.Error(c, err)
		return
	}
	if err := h.service.ReorderPlaylistSongs(user, playlistID, req.SongIDs); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"reordered": true})
}

func (h *Handler) deletePlaylistSong(c *gin.Context) {
	user, ok := currentMusicUser(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
		return
	}
	playlistID, err := parseMusicID(c.Param("id"), "id")
	if err != nil {
		httpx.Error(c, err)
		return
	}
	songID, err := parseMusicID(c.Param("songId"), "songId")
	if err != nil {
		httpx.Error(c, err)
		return
	}
	if err := h.service.DeletePlaylistSong(user, playlistID, songID); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"deleted": true})
}
