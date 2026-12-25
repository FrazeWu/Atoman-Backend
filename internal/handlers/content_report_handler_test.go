package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func withReportAuth(user model.User, h gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		authctx.SetCurrentUser(c, authctx.CurrentUser{
			ID:       user.UUID,
			Username: user.Username,
			Role:     user.Role,
		})
		h(c)
	}
}

func TestContentReportCreateListAndResolve(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	testdb.Migrate(t, db,
		&model.User{},
		&model.Debate{},
		&model.ContentReport{},
	)

	owner := model.User{
		UUID:     uuid.New(),
		Username: "debate_owner",
		Email:    "owner@example.com",
		Role:     "user",
	}
	reporter := model.User{
		UUID:     uuid.New(),
		Username: "reporter_user",
		Email:    "reporter@example.com",
		Role:     "user",
	}
	admin := model.User{
		UUID:     uuid.New(),
		Username: "admin_user",
		Email:    "admin@example.com",
		Role:     "admin",
	}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&reporter).Error)
	require.NoError(t, db.Create(&admin).Error)

	topic := model.Debate{
		Base:   model.Base{ID: uuid.New()},
		UserID: owner.UUID,
		Title:  "Debate Topic For Report",
	}
	require.NoError(t, db.Create(&topic).Error)

	r := gin.New()
	r.POST("/api/v1/reports", withReportAuth(reporter, CreateContentReport(db)))
	r.POST("/api/v1/owner-reports", withReportAuth(owner, CreateContentReport(db)))
	r.GET("/api/v1/admin/reports", withReportAuth(admin, ListContentReports(db)))
	r.POST("/api/v1/admin/reports/:id/resolve", withReportAuth(admin, ResolveContentReport(db)))

	// Self-report rejected
	selfBody := `{"target_type":"debate_topic","target_id":"` + topic.ID.String() + `","reason":"spam"}`
	wSelf := httptest.NewRecorder()
	reqSelf := httptest.NewRequest(http.MethodPost, "/api/v1/owner-reports", bytes.NewBufferString(selfBody))
	reqSelf.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wSelf, reqSelf)
	require.Equal(t, http.StatusBadRequest, wSelf.Code, wSelf.Body.String())

	// Report by another user succeeds
	wCreate := httptest.NewRecorder()
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/v1/reports", bytes.NewBufferString(selfBody))
	reqCreate.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wCreate, reqCreate)
	require.Equal(t, http.StatusCreated, wCreate.Code, wCreate.Body.String())

	var createEnvelope struct {
		Data model.ContentReport `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wCreate.Body.Bytes(), &createEnvelope))
	created := createEnvelope.Data
	require.Equal(t, "debate_topic", created.TargetType)
	require.Equal(t, topic.ID, created.TargetID)
	require.Equal(t, "pending", created.Status)

	// Duplicate report rejected with 409
	wDup := httptest.NewRecorder()
	reqDup := httptest.NewRequest(http.MethodPost, "/api/v1/reports", bytes.NewBufferString(selfBody))
	reqDup.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wDup, reqDup)
	require.Equal(t, http.StatusConflict, wDup.Code, wDup.Body.String())

	// Admin list
	wList := httptest.NewRecorder()
	r.ServeHTTP(wList, httptest.NewRequest(http.MethodGet, "/api/v1/admin/reports?status=pending", nil))
	require.Equal(t, http.StatusOK, wList.Code, wList.Body.String())
	require.Contains(t, wList.Body.String(), created.ID.String())

	// Admin resolve
	resolveBody := `{"decision":"upheld","resolution_note":"confirmed spam"}`
	wResolve := httptest.NewRecorder()
	reqResolve := httptest.NewRequest(http.MethodPost, "/api/v1/admin/reports/"+created.ID.String()+"/resolve", bytes.NewBufferString(resolveBody))
	reqResolve.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wResolve, reqResolve)
	require.Equal(t, http.StatusOK, wResolve.Code, wResolve.Body.String())

	var resolveEnvelope struct {
		Data model.ContentReport `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wResolve.Body.Bytes(), &resolveEnvelope))
	resolved := resolveEnvelope.Data
	require.Equal(t, "upheld", resolved.Status)
	require.Equal(t, "confirmed spam", resolved.ResolutionNote)
}

func TestContentReportAcceptsDebateEntryAndRejectsSelfReport(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.Debate{}, &model.DebateEntry{}, &model.ContentReport{})
	owner := model.User{UUID: uuid.New(), Username: "entry_owner", Email: "entry-owner@example.com", Role: "user"}
	reporter := model.User{UUID: uuid.New(), Username: "entry_reporter", Email: "entry-reporter@example.com", Role: "user"}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&reporter).Error)
	debate := model.Debate{Base: model.Base{ID: uuid.New()}, UserID: owner.UUID, Title: "Topic"}
	require.NoError(t, db.Create(&debate).Error)
	entry := model.DebateEntry{DebateID: debate.ID, UserID: owner.UUID, EntryType: "claim", Stance: "pro", Content: "a claim", Status: "active"}
	require.NoError(t, db.Create(&entry).Error)

	r := gin.New()
	r.POST("/reports", withReportAuth(reporter, CreateContentReport(db)))
	r.POST("/own", withReportAuth(owner, CreateContentReport(db)))
	body := `{"target_type":"debate_entry","target_id":"` + entry.ID.String() + `","reason":"spam"}`

	post := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w
	}
	require.Equal(t, http.StatusBadRequest, post("/own").Code)
	require.Equal(t, http.StatusCreated, post("/reports").Code)

	missing := `{"target_type":"debate_entry","target_id":"` + uuid.NewString() + `","reason":"spam"}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/reports", bytes.NewBufferString(missing))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}
