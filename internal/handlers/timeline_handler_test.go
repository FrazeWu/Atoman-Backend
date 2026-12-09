package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"
)

func newTimelineTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.TimelineEvent{}, &model.TimelinePerson{}, &model.PersonLocation{}, &model.TimelineRevision{})
	return db
}

func seedTimelineUser(t *testing.T, db *gorm.DB) model.User {
	t.Helper()
	user := model.User{
		Username: "timeline_" + uuid.NewString()[:8],
		Email:    uuid.NewString() + "@test.com",
		Password: "x",
		IsActive: true,
	}
	require.NoError(t, db.Create(&user).Error)
	return user
}

func TestTimelinePublicRoutesRejectPrivateRecords(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTimelineTestDB(t)
	user := seedTimelineUser(t, db)

	event := model.TimelineEvent{
		UserID:    user.UUID,
		Title:     "private event",
		EventDate: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		Location:  "private place",
		Source:    "private source",
		IsPublic:  false,
	}
	require.NoError(t, db.Create(&event).Error)
	require.NoError(t, db.Model(&event).Update("is_public", false).Error)

	person := model.TimelinePerson{
		UserID:   user.UUID,
		Name:     "private person",
		IsPublic: false,
	}
	require.NoError(t, db.Create(&person).Error)
	require.NoError(t, db.Model(&person).Update("is_public", false).Error)

	location := model.PersonLocation{
		PersonID:  person.ID,
		Date:      time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC),
		PlaceName: "private location",
		Latitude:  1,
		Longitude: 2,
		Source:    "private source",
	}
	require.NoError(t, db.Create(&location).Error)

	r := gin.New()
	SetupTimelineRoutes(r, db)

	cases := []struct {
		path           string
		expectedStatus int
	}{
		{path: "/api/v1/timeline/events", expectedStatus: http.StatusOK},
		{path: "/api/v1/timeline/events/" + event.ID.String(), expectedStatus: http.StatusNotFound},
		{path: "/api/v1/timeline/persons", expectedStatus: http.StatusOK},
		{path: "/api/v1/timeline/persons/" + person.ID.String(), expectedStatus: http.StatusNotFound},
		{path: "/api/v1/timeline/persons/" + person.ID.String() + "/locations", expectedStatus: http.StatusNotFound},
	}

	for _, testCase := range cases {
		t.Run(testCase.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, testCase.path, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			require.Equal(t, testCase.expectedStatus, w.Code, w.Body.String())
			require.NotContains(t, w.Body.String(), "private event")
			require.NotContains(t, w.Body.String(), "private person")
			require.NotContains(t, w.Body.String(), "private location")
			require.NotContains(t, w.Body.String(), `"email"`)
		})
	}
}

func TestTimelinePublicRoutesReturnPublicRecords(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTimelineTestDB(t)
	user := seedTimelineUser(t, db)

	event := model.TimelineEvent{
		UserID:    user.UUID,
		Title:     "public event",
		EventDate: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		Location:  "public place",
		Source:    "public source",
		IsPublic:  true,
	}
	require.NoError(t, db.Create(&event).Error)

	person := model.TimelinePerson{
		UserID:   user.UUID,
		Name:     "public person",
		IsPublic: true,
	}
	require.NoError(t, db.Create(&person).Error)

	location := model.PersonLocation{
		PersonID:  person.ID,
		Date:      time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC),
		PlaceName: "public location",
		Latitude:  1,
		Longitude: 2,
		Source:    "public source",
	}
	require.NoError(t, db.Create(&location).Error)

	r := gin.New()
	SetupTimelineRoutes(r, db)

	cases := []string{
		"/api/v1/timeline/events/" + event.ID.String(),
		"/api/v1/timeline/persons/" + person.ID.String(),
		"/api/v1/timeline/persons/" + person.ID.String() + "/locations",
	}

	for _, path := range cases {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			for _, privateField := range []string{`"email"`, `"password"`, `"auth_version"`} {
				require.NotContains(t, w.Body.String(), privateField, "response %s leaked a private user field", path)
			}
		})
	}
}

func TestGetTimelineEventsPaginatesSameDateWithStableOrdering(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTimelineTestDB(t)
	user := seedTimelineUser(t, db)
	eventDate := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	ids := map[int]uuid.UUID{
		1: uuid.MustParse("00000000-0000-4000-8000-000000000001"),
		2: uuid.MustParse("00000000-0000-4000-8000-000000000002"),
		3: uuid.MustParse("00000000-0000-4000-8000-000000000003"),
		4: uuid.MustParse("00000000-0000-4000-8000-000000000004"),
	}
	for _, number := range []int{2, 4, 1, 3} {
		event := model.TimelineEvent{
			Base:      model.Base{ID: ids[number]},
			UserID:    user.UUID,
			Title:     "stable event",
			EventDate: eventDate,
			Location:  "stable place",
			Source:    "stable source",
			IsPublic:  true,
		}
		require.NoError(t, db.Create(&event).Error)
	}

	r := gin.New()
	r.GET("/api/v1/timeline/events", GetTimelineEvents(db))
	requestPage := func(page int) []uuid.UUID {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/timeline/events?page=%d&limit=2", page), nil)
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var response struct {
			Data []model.TimelineEvent `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
		result := make([]uuid.UUID, 0, len(response.Data))
		for _, event := range response.Data {
			result = append(result, event.ID)
		}
		return result
	}

	expected := []uuid.UUID{ids[1], ids[2], ids[3], ids[4]}
	pageOne := requestPage(1)
	pageTwo := requestPage(2)
	require.Equal(t, expected[:2], pageOne)
	require.Equal(t, expected[2:], pageTwo)
	require.Equal(t, expected, append(pageOne, pageTwo...))
}

func TestTimelineHistoryUsesCurrentVisibilityAndOmitsPrivateVersions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTimelineTestDB(t)
	owner := seedTimelineUser(t, db)
	reader := seedTimelineUser(t, db)
	admin := model.User{Username: "timeline_admin", Email: "admin@test.com", Password: "x", Role: authctx.RoleAdmin, IsActive: true}
	require.NoError(t, db.Create(&admin).Error)
	event := model.TimelineEvent{
		UserID: owner.UUID, Title: "public event", EventDate: time.Now().UTC(), Location: "place", Source: "source", IsPublic: true,
	}
	require.NoError(t, db.Create(&event).Error)
	privateRevision := model.TimelineRevision{EventID: event.ID, EditorID: owner.UUID, Title: "private version", Content: "private body", IsPublic: false}
	publicRevision := model.TimelineRevision{EventID: event.ID, EditorID: owner.UUID, Title: "public version", Content: "public body", IsPublic: true}
	require.NoError(t, db.Create(&privateRevision).Error)
	require.NoError(t, db.Create(&publicRevision).Error)

	requestHistory := func(user authctx.CurrentUser) *httptest.ResponseRecorder {
		router := gin.New()
		router.Use(func(c *gin.Context) {
			authctx.SetCurrentUser(c, user)
			c.Next()
		})
		router.GET("/events/:id/history", GetTimelineEventHistory(db))
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/events/"+event.ID.String()+"/history", nil))
		return response
	}

	readerResponse := requestHistory(authctx.CurrentUser{ID: reader.UUID, Username: reader.Username, Role: authctx.RoleUser})
	require.Equal(t, http.StatusOK, readerResponse.Code, readerResponse.Body.String())
	require.Contains(t, readerResponse.Body.String(), "public version")
	require.NotContains(t, readerResponse.Body.String(), "private version")
	require.NotContains(t, readerResponse.Body.String(), `"email"`)

	require.NoError(t, db.Model(&event).Update("is_public", false).Error)
	readerResponse = requestHistory(authctx.CurrentUser{ID: reader.UUID, Username: reader.Username, Role: authctx.RoleUser})
	require.Equal(t, http.StatusNotFound, readerResponse.Code, readerResponse.Body.String())

	ownerResponse := requestHistory(authctx.CurrentUser{ID: owner.UUID, Username: owner.Username, Role: authctx.RoleUser})
	require.Equal(t, http.StatusOK, ownerResponse.Code, ownerResponse.Body.String())
	require.Contains(t, ownerResponse.Body.String(), "private version")
	adminResponse := requestHistory(authctx.CurrentUser{ID: admin.UUID, Username: admin.Username, Role: admin.Role})
	require.Equal(t, http.StatusOK, adminResponse.Code, adminResponse.Body.String())
	require.Contains(t, adminResponse.Body.String(), "private version")
}

func TestTimelineDatabaseFailuresReturnServerErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTimelineTestDB(t)
	user := seedTimelineUser(t, db)
	event := model.TimelineEvent{UserID: user.UUID, Title: "event", EventDate: time.Now().UTC(), Location: "place", Source: "source", IsPublic: true}
	person := model.TimelinePerson{UserID: user.UUID, Name: "person", IsPublic: true}
	require.NoError(t, db.Create(&event).Error)
	require.NoError(t, db.Create(&person).Error)
	router := gin.New()
	SetupTimelineRoutes(router, db)

	for _, testCase := range []struct {
		path  string
		table string
	}{
		{path: "/api/v1/timeline/events", table: "timeline_events"},
		{path: "/api/v1/timeline/persons", table: "timeline_persons"},
		{path: "/api/v1/timeline/persons/" + person.ID.String(), table: "person_locations"},
	} {
		t.Run(testCase.path, func(t *testing.T) {
			callbackName := "test:timeline-query-failure-" + uuid.NewString()
			queryFailure := errors.New("injected timeline query failure")
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callbackName, func(tx *gorm.DB) {
				if tx.Statement.Table == testCase.table {
					tx.AddError(queryFailure)
				}
			}))
			defer func() { _ = db.Callback().Query().Remove(callbackName) }()
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, testCase.path, nil))
			require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
		})
	}
}

func TestTimelineBacklinksHideNonPublicSources(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	testdb.Migrate(t, db,
		&model.User{},
		&model.TimelineEvent{},
		&model.ContentReference{},
		&model.Post{},
		&model.Debate{},
	)
	user := seedTimelineUser(t, db)

	event := model.TimelineEvent{
		UserID:    user.UUID,
		Title:     "public event",
		EventDate: time.Now().UTC(),
		Location:  "place",
		Source:    "source",
		IsPublic:  true,
	}
	require.NoError(t, db.Create(&event).Error)

	pubPost := model.Post{UserID: user.UUID, Title: "Published Public Post", Content: "body", Status: "published", Visibility: "public"}
	privPost := model.Post{UserID: user.UUID, Title: "Private Secret Post", Content: "secret", Status: "published", Visibility: "private"}
	draftPost := model.Post{UserID: user.UUID, Title: "Draft Unlisted Post", Content: "draft", Status: "draft", Visibility: "public"}
	require.NoError(t, db.Create(&pubPost).Error)
	require.NoError(t, db.Create(&privPost).Error)
	require.NoError(t, db.Create(&draftPost).Error)

	activeDeb := model.Debate{UserID: user.UUID, Title: "Active Debate", Status: model.DebateStatusActive}
	hiddenDeb := model.Debate{UserID: user.UUID, Title: "Hidden Debate", Status: "hidden"}
	require.NoError(t, db.Create(&activeDeb).Error)
	require.NoError(t, db.Create(&hiddenDeb).Error)
	require.NoError(t, db.Model(&hiddenDeb).Update("status", "hidden").Error)

	for _, ref := range []model.ContentReference{
		{SourceType: "post", SourceID: pubPost.ID, TargetType: "event", TargetID: event.ID},
		{SourceType: "post", SourceID: privPost.ID, TargetType: "event", TargetID: event.ID},
		{SourceType: "post", SourceID: draftPost.ID, TargetType: "event", TargetID: event.ID},
		{SourceType: "debate", SourceID: activeDeb.ID, TargetType: "event", TargetID: event.ID},
		{SourceType: "debate", SourceID: hiddenDeb.ID, TargetType: "event", TargetID: event.ID},
	} {
		require.NoError(t, db.Create(&ref).Error)
	}

	router := gin.New()
	SetupTimelineRoutes(router, db)

	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/api/v1/timeline/backlinks?target_type=event&target_id="+event.ID.String(), nil))
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	body := resp.Body.String()
	require.Contains(t, body, "Published Public Post")
	require.Contains(t, body, "Active Debate")
	require.NotContains(t, body, "Private Secret Post")
	require.NotContains(t, body, "Draft Unlisted Post")
	require.NotContains(t, body, "Hidden Debate")
}

func TestDeleteTimelineEventRelationAuthorizationAndProtection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.TimelineEvent{}, &model.TimelineEventRelation{})

	creator := seedTimelineUser(t, db)
	stranger := seedTimelineUser(t, db)
	mod := seedTimelineUser(t, db)
	require.NoError(t, db.Model(&mod).Update("role", authctx.RoleModerator).Error)

	src := model.TimelineEvent{UserID: creator.UUID, Title: "source", EventDate: time.Now().UTC(), Location: "L", Source: "S", IsPublic: true}
	dst := model.TimelineEvent{UserID: creator.UUID, Title: "target", EventDate: time.Now().UTC(), Location: "L", Source: "S", IsPublic: true}
	require.NoError(t, db.Create(&src).Error)
	require.NoError(t, db.Create(&dst).Error)

	rel := model.TimelineEventRelation{UserID: creator.UUID, SourceEventID: src.ID, TargetEventID: dst.ID, RelationType: "causes"}
	require.NoError(t, db.Create(&rel).Error)

	serveAs := func(userID uuid.UUID, role string) *httptest.ResponseRecorder {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set("user_id", userID)
			c.Set("role", role)
			c.Next()
		})
		r.DELETE("/api/v1/timeline/events/:id/relations/:relation_id", DeleteTimelineEventRelation(db))
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/v1/timeline/events/%s/relations/%s", src.ID, rel.ID), nil)
		r.ServeHTTP(rec, req)
		return rec
	}

	// Non-creator regular user cannot delete another user's relation.
	require.Equal(t, http.StatusForbidden, serveAs(stranger.UUID, authctx.RoleUser).Code)

	// Protected source event blocks non-moderator creator too.
	require.NoError(t, db.Model(&src).Update("protection_level", "protected").Error)
	require.Equal(t, http.StatusConflict, serveAs(creator.UUID, authctx.RoleUser).Code)

	// Moderator can remove relation on protected event.
	require.Equal(t, http.StatusOK, serveAs(mod.UUID, authctx.RoleModerator).Code)

	// Deleting again returns 404.
	require.Equal(t, http.StatusNotFound, serveAs(mod.UUID, authctx.RoleModerator).Code)
}

func TestGetTimelineEventsIncludeRelationsBatch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.TimelineEvent{}, &model.TimelineEventRelation{})

	creator := seedTimelineUser(t, db)
	src := model.TimelineEvent{UserID: creator.UUID, Title: "起因事件", StartYear: 1911, EventDate: time.Date(1911, 10, 10, 0, 0, 0, 0, time.UTC), Location: "武昌", Source: "史料", IsPublic: true}
	dst := model.TimelineEvent{UserID: creator.UUID, Title: "结果事件", StartYear: 1912, EventDate: time.Date(1912, 1, 1, 0, 0, 0, 0, time.UTC), Location: "南京", Source: "史料", IsPublic: true}
	require.NoError(t, db.Create(&src).Error)
	require.NoError(t, db.Create(&dst).Error)
	rel := model.TimelineEventRelation{UserID: creator.UUID, SourceEventID: src.ID, TargetEventID: dst.ID, RelationType: "triggers", Description: "连锁反应"}
	require.NoError(t, db.Create(&rel).Error)

	router := gin.New()
	SetupTimelineRoutes(router, db)

	// Without include_relations, links are omitted.
	plainRec := httptest.NewRecorder()
	router.ServeHTTP(plainRec, httptest.NewRequest(http.MethodGet, "/api/v1/timeline/events", nil))
	require.Equal(t, http.StatusOK, plainRec.Code, plainRec.Body.String())
	require.NotContains(t, plainRec.Body.String(), "outgoing_links")

	// With include_relations=true, outgoing_links & incoming_links are populated.
	relRec := httptest.NewRecorder()
	router.ServeHTTP(relRec, httptest.NewRequest(http.MethodGet, "/api/v1/timeline/events?include_relations=true", nil))
	require.Equal(t, http.StatusOK, relRec.Code, relRec.Body.String())
	var payload struct {
		Data []struct {
			ID            uuid.UUID                 `json:"id"`
			OutgoingLinks []TimelineRelationViewDTO `json:"outgoing_links"`
			IncomingLinks []TimelineRelationViewDTO `json:"incoming_links"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(relRec.Body.Bytes(), &payload))
	require.Len(t, payload.Data, 2)

	var foundSrc, foundDst bool
	for _, ev := range payload.Data {
		if ev.ID == src.ID {
			foundSrc = true
			require.Len(t, ev.OutgoingLinks, 1)
			require.Equal(t, dst.ID, ev.OutgoingLinks[0].TargetID)
			require.Equal(t, "结果事件", ev.OutgoingLinks[0].OtherTitle)
			require.Equal(t, 1912, ev.OutgoingLinks[0].OtherYear)
		}
		if ev.ID == dst.ID {
			foundDst = true
			require.Len(t, ev.IncomingLinks, 1)
			require.Equal(t, src.ID, ev.IncomingLinks[0].SourceID)
			require.Equal(t, "起因事件", ev.IncomingLinks[0].OtherTitle)
			require.Equal(t, 1911, ev.IncomingLinks[0].OtherYear)
		}
	}
	require.True(t, foundSrc && foundDst)
}
