package debate

import (
	"net/http"
	"strconv"

	"atoman/internal/middleware"
	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/httpx"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type Handler struct{ service *Service }

func RegisterRoutes(group *gin.RouterGroup, service *Service) {
	h := &Handler{service: service}
	topics := group.Group("/debate/topics")
	topics.GET("", h.list)
	topics.POST("", middleware.RequireSiteFeature(service.db, "debate", "debate.create"), h.create)
	topics.GET("/:id", h.get)
	topics.PUT("/:id", h.save)
	topics.POST("/:id/archive", h.archive)
	topics.GET("/:id/revisions", h.listRevisions)
	topics.GET("/:id/revisions/:revisionID", h.getRevision)
	topics.GET("/:id/revisions/:revisionID/diff", h.diffRevision)
	topics.POST("/:id/revisions/:revisionID/revert", h.revertRevision)
	topics.POST("/:id/references/:relationID/reconfirm", h.reconfirm)
	topics.PUT("/:id/protection", h.putProtection)
	topics.DELETE("/:id/protection", h.deleteProtection)
	topics.GET("/:id/entries", h.listEntries)
	topics.POST("/:id/entries", middleware.RequireSiteFeature(service.db, "debate", "argument.create"), h.createEntry)
	topics.PUT("/:id/entries/:entryID", h.updateEntry)
	topics.DELETE("/:id/entries/:entryID", h.deleteEntry)
	topics.GET("/:id/challenges", h.listChallenges)
	topics.POST("/:id/challenges", h.createChallenge)
	topics.PUT("/:id/challenges/:challengeID/vote", h.voteChallenge)
	topics.DELETE("/:id/challenges/:challengeID/vote", h.deleteChallengeVote)
	topics.GET("/:id/follow", h.getFollow)
	topics.PUT("/:id/follow", h.follow)
	topics.DELETE("/:id/follow", h.unfollow)
	group.GET("/debate/follows", h.listFollows)
	group.GET("/debates/:id/relations", h.graph)
}

// list godoc
// @Summary List debate topics
// @Tags Debate
// @Produce json
// @Param status query string false "Status"
// @Param search query string false "Search"
// @Param tag query string false "Tag"
// @Success 200 {object} handlers.DebateListResponse
// @Router /api/v1/debate/topics [get]
func (h *Handler) list(c *gin.Context) {
	page, pageSize := httpx.PageParams(c)
	items, total, err := h.service.ListDebates(ListDebatesQuery{
		Status: c.Query("status"), Search: c.Query("search"), Tag: c.Query("tag"), Page: page, PageSize: pageSize,
	})
	if err != nil {
		httpx.Error(c, err)
		return
	}
	publicItems := make([]DebateListItemDTO, 0, len(items))
	for _, item := range items {
		publicItems = append(publicItems, DebateListItemDTO{Debate: item, User: model.PublicUserFromUser(item.User)})
	}
	publicItems, err = h.service.AttachListStats(publicItems)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.CachedList(c, publicItems, page, pageSize, total, 30, 120, 300)
}

// create godoc
// @Summary Create a debate topic
// @Tags Debate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param body body CreateDebateRequest true "Debate"
// @Success 201 {object} handlers.DebateResponse
// @Router /api/v1/debate/topics [post]
func (h *Handler) create(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	var req CreateDebateRequest
	if !httpx.BindRequiredJSON(c, &req) {
		return
	}
	created, err := h.service.CreateDebate(user, req)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, created)
}

// get godoc
// @Summary Get a debate topic
// @Tags Debate
// @Produce json
// @Param id path string true "Debate ID"
// @Success 200 {object} handlers.DebateResponse
// @Router /api/v1/debate/topics/{id} [get]
func (h *Handler) get(c *gin.Context) {
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	item, err := h.service.GetDebate(id)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.CachedOK(c, item, 30, 120, 300)
}

// save godoc
// @Summary Save a debate wiki revision
// @Tags Debate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Param body body SaveWikiRequest true "Revision"
// @Success 200 {object} handlers.DebateResponse
// @Router /api/v1/debate/topics/{id} [put]
func (h *Handler) save(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	var req SaveWikiRequest
	if !httpx.BindRequiredJSON(c, &req) {
		return
	}
	item, err := h.service.SaveWiki(user, id, req)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, item)
}

// archive godoc
// @Summary Archive a debate topic
// @Tags Debate
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Success 200 {object} handlers.DebateResponse
// @Router /api/v1/debate/topics/{id}/archive [post]
func (h *Handler) archive(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	item, err := h.service.ArchiveDebate(user, id)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, item)
}

// listRevisions godoc
// @Summary List debate revisions
// @Tags Debate
// @Produce json
// @Param id path string true "Debate ID"
// @Success 200 {object} handlers.DebateRevisionListResponse
// @Router /api/v1/debate/topics/{id}/revisions [get]
func (h *Handler) listRevisions(c *gin.Context) {
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	items, err := h.service.ListRevisions(id)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, items)
}

// getRevision godoc
// @Summary Get a debate revision
// @Tags Debate
// @Produce json
// @Param id path string true "Debate ID"
// @Param revisionID path string true "Revision ID"
// @Success 200 {object} handlers.DebateRevisionResponse
// @Router /api/v1/debate/topics/{id}/revisions/{revisionID} [get]
func (h *Handler) getRevision(c *gin.Context) {
	id, revisionID, ok := parseTwoIDs(c, "id", "revisionID")
	if !ok {
		return
	}
	item, err := h.service.GetRevision(id, revisionID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, item)
}

// diffRevision godoc
// @Summary Diff two debate revisions
// @Tags Debate
// @Produce json
// @Param id path string true "Debate ID"
// @Param revisionID path string true "Revision ID"
// @Param against query string true "Other revision ID"
// @Success 200 {object} handlers.DebateRevisionDiffResponse
// @Router /api/v1/debate/topics/{id}/revisions/{revisionID}/diff [get]
func (h *Handler) diffRevision(c *gin.Context) {
	id, revisionID, ok := parseTwoIDs(c, "id", "revisionID")
	if !ok {
		return
	}
	against, err := uuid.Parse(c.Query("against"))
	if err != nil {
		httpx.Error(c, apperr.BadRequest("validation.invalid_request", "against must be a valid uuid"))
		return
	}
	item, err := h.service.DiffRevisions(id, revisionID, against)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, item)
}

// revertRevision godoc
// @Summary Revert to a debate revision
// @Tags Debate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Param revisionID path string true "Revision ID"
// @Param body body RevertRevisionRequest true "Revert"
// @Success 200 {object} handlers.DebateResponse
// @Router /api/v1/debate/topics/{id}/revisions/{revisionID}/revert [post]
func (h *Handler) revertRevision(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, revisionID, ok := parseTwoIDs(c, "id", "revisionID")
	if !ok {
		return
	}
	var req RevertRevisionRequest
	if !httpx.BindRequiredJSON(c, &req) {
		return
	}
	item, err := h.service.RevertRevision(user, id, revisionID, req)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, item)
}

// reconfirm godoc
// @Summary Reconfirm a stale debate reference
// @Tags Debate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Param relationID path string true "Relation ID"
// @Param body body ReconfirmReferenceRequest true "Reconfirmation"
// @Success 200 {object} handlers.DebateResponse
// @Router /api/v1/debate/topics/{id}/references/{relationID}/reconfirm [post]
func (h *Handler) reconfirm(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, relationID, ok := parseTwoIDs(c, "id", "relationID")
	if !ok {
		return
	}
	var req ReconfirmReferenceRequest
	if !httpx.BindRequiredJSON(c, &req) {
		return
	}
	item, err := h.service.ReconfirmReference(user, id, relationID, req)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, item)
}

// putProtection godoc
// @Summary Protect a debate topic
// @Tags Debate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Param body body ProtectionRequest true "Protection"
// @Success 200 {object} handlers.DebateMessageResponse
// @Router /api/v1/debate/topics/{id}/protection [put]
func (h *Handler) putProtection(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	var req ProtectionRequest
	if !httpx.BindRequiredJSON(c, &req) {
		return
	}
	if err := h.service.SetProtection(user, id, req); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"message": "Protection updated"})
}

// deleteProtection godoc
// @Summary Remove debate protection
// @Tags Debate
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Success 200 {object} handlers.DebateMessageResponse
// @Router /api/v1/debate/topics/{id}/protection [delete]
func (h *Handler) deleteProtection(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	if err := h.service.DeleteProtection(user, id); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"message": "Protection removed"})
}

// graph godoc
// @Summary Get the read-only debate graph
// @Tags Debate
// @Produce json
// @Param id path string true "Debate ID"
// @Param view query string false "tree or graph"
// @Param depth query int false "Depth"
// @Success 200 {object} handlers.DebateGraphResponse
// @Router /api/v1/debates/{id}/relations [get]
func (h *Handler) graph(c *gin.Context) {
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	depth := 0
	if raw := c.Query("depth"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			httpx.Error(c, apperr.BadRequest("validation.invalid_request", "depth must be a positive integer"))
			return
		}
		depth = parsed
	}
	graph, err := h.service.GetDebateGraph(id, c.Query("view"), depth)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, graph)
}

// listEntries godoc
// @Summary List structured debate entries
// @Tags Debate
// @Produce json
// @Param id path string true "Debate ID"
// @Success 200 {object} handlers.DebateEntryListResponse
// @Router /api/v1/debate/topics/{id}/entries [get]
func (h *Handler) listEntries(c *gin.Context) {
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	items, err := h.service.ListEntries(id)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, items)
}

// createEntry godoc
// @Summary Create a structured debate entry
// @Tags Debate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Param body body CreateDebateEntryRequest true "Entry"
// @Success 201 {object} handlers.DebateEntryResponse
// @Router /api/v1/debate/topics/{id}/entries [post]
func (h *Handler) createEntry(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	var req CreateDebateEntryRequest
	if !httpx.BindRequiredJSON(c, &req) {
		return
	}
	item, err := h.service.CreateEntry(user, id, req)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, item)
}

// updateEntry godoc
// @Summary Update a structured debate entry
// @Tags Debate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Param entryID path string true "Entry ID"
// @Param body body UpdateDebateEntryRequest true "Entry"
// @Success 200 {object} handlers.DebateEntryResponse
// @Router /api/v1/debate/topics/{id}/entries/{entryID} [put]
func (h *Handler) updateEntry(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, entryID, ok := parseTwoIDs(c, "id", "entryID")
	if !ok {
		return
	}
	var req UpdateDebateEntryRequest
	if !httpx.BindRequiredJSON(c, &req) {
		return
	}
	item, err := h.service.UpdateEntry(user, id, entryID, req)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, item)
}

// deleteEntry godoc
// @Summary Delete a structured debate entry
// @Tags Debate
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Param entryID path string true "Entry ID"
// @Success 200 {object} handlers.DebateMessageResponse
// @Router /api/v1/debate/topics/{id}/entries/{entryID} [delete]
func (h *Handler) deleteEntry(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, entryID, ok := parseTwoIDs(c, "id", "entryID")
	if !ok {
		return
	}
	if err := h.service.DeleteEntry(user, id, entryID); err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, gin.H{"message": "Entry deleted"})
}

// listChallenges godoc
// @Summary List community challenges on debate citations or evidence
// @Tags Debate
// @Produce json
// @Param id path string true "Debate ID"
// @Param status query string false "Filter by status"
// @Success 200 {object} handlers.DebateChallengeListResponse
// @Router /api/v1/debate/topics/{id}/challenges [get]
func (h *Handler) listChallenges(c *gin.Context) {
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	user, _ := authctx.Current(c)
	items, err := h.service.ListChallenges(user, id, c.Query("status"))
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, items)
}

// createChallenge godoc
// @Summary Create a challenge against a debate citation or evidence entry
// @Tags Debate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Param body body CreateChallengeRequest true "Challenge"
// @Success 201 {object} handlers.DebateChallengeResponse
// @Router /api/v1/debate/topics/{id}/challenges [post]
func (h *Handler) createChallenge(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	var req CreateChallengeRequest
	if !httpx.BindRequiredJSON(c, &req) {
		return
	}
	item, err := h.service.CreateChallenge(user, id, req)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusCreated, item)
}

// voteChallenge godoc
// @Summary Vote on an open debate challenge
// @Tags Debate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Param challengeID path string true "Challenge ID"
// @Param body body VoteChallengeRequest true "Vote"
// @Success 200 {object} handlers.DebateChallengeResponse
// @Router /api/v1/debate/topics/{id}/challenges/{challengeID}/vote [put]
func (h *Handler) voteChallenge(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, challengeID, ok := parseTwoIDs(c, "id", "challengeID")
	if !ok {
		return
	}
	var req VoteChallengeRequest
	if !httpx.BindRequiredJSON(c, &req) {
		return
	}
	item, err := h.service.VoteChallenge(user, id, challengeID, req.Decision)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, item)
}

// deleteChallengeVote godoc
// @Summary Withdraw a vote on an open debate challenge
// @Tags Debate
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Param challengeID path string true "Challenge ID"
// @Success 200 {object} handlers.DebateChallengeResponse
// @Router /api/v1/debate/topics/{id}/challenges/{challengeID}/vote [delete]
func (h *Handler) deleteChallengeVote(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, challengeID, ok := parseTwoIDs(c, "id", "challengeID")
	if !ok {
		return
	}
	item, err := h.service.DeleteChallengeVote(user, id, challengeID)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, item)
}

func requireCurrentUser(c *gin.Context) (authctx.CurrentUser, bool) {
	user, ok := authctx.Current(c)
	if !ok {
		httpx.Error(c, apperr.Unauthorized("Login required"))
	}
	return user, ok
}

func parseTwoIDs(c *gin.Context, first, second string) (uuid.UUID, uuid.UUID, bool) {
	firstID, ok := httpx.UUIDParam(c, first)
	if !ok {
		return uuid.Nil, uuid.Nil, false
	}
	secondID, ok := httpx.UUIDParam(c, second)
	return firstID, secondID, ok
}

// getFollow godoc
// @Summary Get the current user's follow state for a debate
// @Tags Debate
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Success 200 {object} handlers.DebateFollowStateResponse
// @Router /api/v1/debate/topics/{id}/follow [get]
func (h *Handler) getFollow(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	state, err := h.service.GetFollowState(user, id)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, state)
}

// follow godoc
// @Summary Follow a debate
// @Tags Debate
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Success 200 {object} handlers.DebateFollowStateResponse
// @Router /api/v1/debate/topics/{id}/follow [put]
func (h *Handler) follow(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	state, err := h.service.FollowDebate(user, id)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, state)
}

// unfollow godoc
// @Summary Unfollow a debate
// @Tags Debate
// @Produce json
// @Security BearerAuth
// @Param id path string true "Debate ID"
// @Success 200 {object} handlers.DebateFollowStateResponse
// @Router /api/v1/debate/topics/{id}/follow [delete]
func (h *Handler) unfollow(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	id, ok := httpx.UUIDParam(c, "id")
	if !ok {
		return
	}
	state, err := h.service.UnfollowDebate(user, id)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.OK(c, http.StatusOK, state)
}

// listFollows godoc
// @Summary List debates the current user follows
// @Tags Debate
// @Produce json
// @Security BearerAuth
// @Param page query int false "Page"
// @Param page_size query int false "Page size"
// @Success 200 {object} handlers.DebateListResponse
// @Router /api/v1/debate/follows [get]
func (h *Handler) listFollows(c *gin.Context) {
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	page, pageSize := httpx.PageParams(c)
	items, total, err := h.service.ListFollowedDebates(user, page, pageSize)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	out := make([]DebateListItemDTO, 0, len(items))
	for _, item := range items {
		out = append(out, DebateListItemDTO{Debate: item, User: model.PublicUserFromUser(item.User)})
	}
	out, err = h.service.AttachListStats(out)
	if err != nil {
		httpx.Error(c, err)
		return
	}
	httpx.List(c, out, page, pageSize, total)
}
