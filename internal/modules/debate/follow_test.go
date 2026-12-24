package debate

import (
	"encoding/json"
	"net/http"
	"testing"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func newFollowRouter(ctx debateTestContext) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		switch c.GetHeader("X-Test-User") {
		case "owner":
			authctx.SetCurrentUser(c, ctx.owner)
		case "editor":
			authctx.SetCurrentUser(c, ctx.editor)
		}
		c.Next()
	})
	RegisterRoutes(router.Group("/api/v1"), ctx.service)
	return router
}

func decodeFollowState(t *testing.T, body []byte) DebateFollowStateDTO {
	t.Helper()
	var payload struct {
		Data DebateFollowStateDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(body, &payload))
	return payload.Data
}

func claimRequest() CreateDebateEntryRequest {
	return CreateDebateEntryRequest{
		EntryType: model.DebateEntryTypeClaim,
		Stance:    model.DebateEntryStanceSupport,
		Title:     "Claim",
		Content:   "Claim body",
	}
}

func TestFollowRequiresLoginAndExistingDebate(t *testing.T) {
	ctx := newStructuredDebateContext(t)
	router := newFollowRouter(ctx)
	topic := createDebateForTest(t, ctx, "Follow auth", "body")
	path := "/api/v1/debate/topics/" + topic.ID.String() + "/follow"

	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		response := performDebateRequest(t, router, method, path, nil, "")
		require.Equal(t, http.StatusUnauthorized, response.Code, method+" "+response.Body.String())
	}
	response := performDebateRequest(t, router, http.MethodGet, "/api/v1/debate/follows", nil, "")
	require.Equal(t, http.StatusUnauthorized, response.Code)

	missing := "/api/v1/debate/topics/" + uuid.NewString() + "/follow"
	response = performDebateRequest(t, router, http.MethodPut, missing, nil, "editor")
	require.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
	response = performDebateRequest(t, router, http.MethodPut, "/api/v1/debate/topics/not-a-uuid/follow", nil, "editor")
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
}

func TestFollowAndUnfollowAreIdempotentAndCounted(t *testing.T) {
	ctx := newStructuredDebateContext(t)
	router := newFollowRouter(ctx)
	topic := createDebateForTest(t, ctx, "Follow idempotent", "body")
	path := "/api/v1/debate/topics/" + topic.ID.String() + "/follow"

	// The creator follows automatically; the editor does not.
	response := performDebateRequest(t, router, http.MethodGet, path, nil, "editor")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, DebateFollowStateDTO{Following: false, FollowerCount: 1}, decodeFollowState(t, response.Body.Bytes()))

	for i := 0; i < 2; i++ {
		response = performDebateRequest(t, router, http.MethodPut, path, nil, "editor")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, DebateFollowStateDTO{Following: true, FollowerCount: 2}, decodeFollowState(t, response.Body.Bytes()))
	}

	for i := 0; i < 2; i++ {
		response = performDebateRequest(t, router, http.MethodDelete, path, nil, "editor")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, DebateFollowStateDTO{Following: false, FollowerCount: 1}, decodeFollowState(t, response.Body.Bytes()))
	}

	// Re-following after an unfollow must not hit the unique index.
	response = performDebateRequest(t, router, http.MethodPut, path, nil, "editor")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.True(t, decodeFollowState(t, response.Body.Bytes()).Following)
}

func TestFollowStateIsPerUser(t *testing.T) {
	ctx := newStructuredDebateContext(t)
	topic := createDebateForTest(t, ctx, "Per user", "body")

	ownerState, err := ctx.service.GetFollowState(ctx.owner, topic.ID)
	require.NoError(t, err)
	editorState, err := ctx.service.GetFollowState(ctx.editor, topic.ID)
	require.NoError(t, err)
	require.True(t, ownerState.Following)
	require.False(t, editorState.Following)
}

func TestCreatorAndFirstEntryAuthorFollowAutomatically(t *testing.T) {
	ctx := newStructuredDebateContext(t)
	topic := createDebateForTest(t, ctx, "Auto follow", "body")

	state, err := ctx.service.GetFollowState(ctx.owner, topic.ID)
	require.NoError(t, err)
	require.True(t, state.Following, "creator follows on create")

	_, err = ctx.service.CreateEntry(ctx.editor, topic.ID, claimRequest())
	require.NoError(t, err)
	state, err = ctx.service.GetFollowState(ctx.editor, topic.ID)
	require.NoError(t, err)
	require.True(t, state.Following, "first entry author follows")
	require.Equal(t, int64(2), state.FollowerCount)
}

func TestUnfollowIsNotUndoneByLaterEntries(t *testing.T) {
	ctx := newStructuredDebateContext(t)
	topic := createDebateForTest(t, ctx, "Stay unfollowed", "body")

	_, err := ctx.service.CreateEntry(ctx.editor, topic.ID, claimRequest())
	require.NoError(t, err)
	_, err = ctx.service.UnfollowDebate(ctx.editor, topic.ID)
	require.NoError(t, err)

	_, err = ctx.service.CreateEntry(ctx.editor, topic.ID, claimRequest())
	require.NoError(t, err)
	state, err := ctx.service.GetFollowState(ctx.editor, topic.ID)
	require.NoError(t, err)
	require.False(t, state.Following, "second entry must not re-follow")
}

func TestListFollowedDebatesReturnsOnlyOwnNewestFirst(t *testing.T) {
	ctx := newStructuredDebateContext(t)
	router := newFollowRouter(ctx)
	first := createDebateForTest(t, ctx, "First", "body")
	second := createDebateForTest(t, ctx, "Second", "body")
	third := createDebateForTest(t, ctx, "Third", "body")

	_, err := ctx.service.FollowDebate(ctx.editor, first.ID)
	require.NoError(t, err)
	_, err = ctx.service.FollowDebate(ctx.editor, third.ID)
	require.NoError(t, err)
	_ = second

	response := performDebateRequest(t, router, http.MethodGet, "/api/v1/debate/follows?page=1&page_size=10", nil, "editor")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var payload struct {
		Data []struct {
			ID    uuid.UUID `json:"id"`
			Title string    `json:"title"`
		} `json:"data"`
		Meta struct {
			Total int64 `json:"total"`
		} `json:"meta"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
	require.Equal(t, int64(2), payload.Meta.Total)
	require.Len(t, payload.Data, 2)
	require.Equal(t, third.ID, payload.Data[0].ID)
	require.Equal(t, first.ID, payload.Data[1].ID)

	response = performDebateRequest(t, router, http.MethodGet, "/api/v1/debate/follows?page=2&page_size=1", nil, "editor")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
	require.Len(t, payload.Data, 1)
	require.Equal(t, first.ID, payload.Data[0].ID)
}
