package blog

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"

	"atoman/internal/platform/contentguard/guardtest"
	"github.com/google/uuid"

	"github.com/stretchr/testify/require"
)

func TestPublishBlocksAndFlagsByContentGuard(t *testing.T) {
	service, db, user := newBlogHTTPTestService(t)
	guardtest.Install(t, db)
	channel, collection := createOwnedChannelAndCollection(t, service, user, "Guarded")
	req := func(title, body, status string) CreatePostRequest {
		return CreatePostRequest{ChannelID: channel.ID, CollectionID: collection.ID, Title: title, Content: body, Status: status, Visibility: "public"}
	}

	_, err := service.CreatePost(user, req("t", "blockword", "published"))
	require.Error(t, err)

	// Drafts are not checked.
	_, err = service.CreatePost(user, req("d", "blockword", "draft"))
	require.NoError(t, err)

	post, err := service.CreatePost(user, req("t2", "reviewword", "published"))
	require.NoError(t, err)
	flags := guardtest.Flags(t, db, "post")
	require.Len(t, flags, 1)
	require.Equal(t, post.ID, flags[0].TargetID)
}

func TestWeightedAutoHideUsesReporterReputation(t *testing.T) {
	t.Setenv("MODERATION_WEIGHTED_AUTOHIDE", "1")
	service, db, author := newBlogHTTPTestService(t)
	require.NoError(t, db.AutoMigrate(&model.BlogPostReport{}, &model.UserReputationSnapshot{}))
	channel, collection := createOwnedChannelAndCollection(t, service, author, "Reported")
	post, err := service.CreatePost(author, CreatePostRequest{ChannelID: channel.ID, CollectionID: collection.ID, Title: "t", Content: "body", Status: "published", Visibility: "public"})
	require.NoError(t, err)

	now := time.Now()
	run := model.ReputationRun{Status: model.ReputationRunPublished, QualityAlgorithmVersion: "v", ContributionRuleVersion: "v", WeightAlgorithmVersion: "v", StartedAt: now, PublishedAt: &now}
	require.NoError(t, db.Create(&run).Error)
	report := func(weight float64) {
		stored := model.User{Username: "r-" + uuid.NewString(), Email: uuid.NewString() + "@example.com", Password: "x", Role: authctx.RoleUser, IsActive: true}
		require.NoError(t, db.Create(&stored).Error)
		if weight > 0 {
			require.NoError(t, db.Create(&model.UserReputationSnapshot{RunID: run.ID, UserID: stored.UUID, QualityState: "active", Quality: weight * 100, EvaluationWeight: weight}).Error)
		}
		current := authctx.CurrentUser{ID: stored.UUID, Username: stored.Username, Role: authctx.RoleUser}
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/blog/posts/"+post.ID.String()+"/reports", strings.NewReader(`{"reason":"spam"}`))
		req.Header.Set("Content-Type", "application/json")
		newBlogHTTPRouter(service, &current).ServeHTTP(w, req)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	}
	status := func() string {
		var entry model.ContentEntry
		require.NoError(t, db.First(&entry, "id = ?", post.ID).Error)
		return entry.Status
	}

	for i := 0; i < 3; i++ {
		report(0)
	}
	require.Equal(t, "published", status(), "three unrated reporters weigh 0.6, below 1.5")
	report(1.0)
	require.Equal(t, "moderated_hidden", status(), "0.6 + 1.0 crosses 1.5")
}
