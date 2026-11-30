package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"atoman/internal/middleware"
	"atoman/internal/migrations"
	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/testdb"
	timelinecore "atoman/internal/timeline"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupFullTimelineWikiEnv(t *testing.T) (*gorm.DB, *gin.Engine, model.User, model.User, model.User) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	testdb.Migrate(t, db,
		&model.User{}, &model.AuthSession{}, &model.MediaAsset{},
		&model.TimelineEvent{}, &model.TimelinePerson{}, &model.PersonLocation{},
		&model.TimelineRevisionProposal{}, &model.TimelineRevision{}, &model.Revision{},
		&model.DiscussionTarget{}, &model.CommentEntry{}, &model.CommentMention{},
		&model.CommentAttachment{}, &model.CommentLike{}, &model.CommentReport{},
		&model.CommentTimeAnchor{}, &model.CommentPublishRecord{},
		&model.Notification{}, &model.AuditLog{}, &model.ContentReference{},
		&model.TimelinePolity{}, &model.TimelinePolityAlias{},
		&model.TimelinePlace{}, &model.TimelinePlaceName{},
		&model.TimelineAlternativeDate{}, &model.TimelineEventRelation{}, &model.TimelineEventParticipant{},
		&model.TimelinePersonAlias{},
		&model.TimelineCollection{}, &model.TimelineCollectionTrack{}, &model.TimelineCollectionItem{},
		&model.TimelineEntityRevision{}, &model.TimelineDuplicateReport{}, &model.TimelineMergeLog{},
		&model.TimelineImportBatch{},
		&model.TimelineGeoLayer{}, &model.TimelineGeoFeature{},
	)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS uq_tl_wiki_test_target ON discussion_targets (kind, resource_key)`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS uq_tl_wiki_test_floor ON comment_entries (target_id, floor_number) WHERE floor_number IS NOT NULL AND deleted_at IS NULL`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS uq_tl_wiki_test_ref ON content_references (source_type, source_id, source_field, start_offset, end_offset) WHERE deleted_at IS NULL`).Error)

	userA := model.User{
		Username: "wiki_editor_a_" + uuid.NewString()[:6],
		Email:    uuid.NewString() + "@test.local",
		Password: "x",
		Role:     authctx.RoleUser,
		IsActive: true,
	}
	userB := model.User{
		Username: "wiki_editor_b_" + uuid.NewString()[:6],
		Email:    uuid.NewString() + "@test.local",
		Password: "x",
		Role:     authctx.RoleUser,
		IsActive: true,
	}
	mod := model.User{
		Username: "wiki_mod_" + uuid.NewString()[:6],
		Email:    uuid.NewString() + "@test.local",
		Password: "x",
		Role:     authctx.RoleModerator,
		IsActive: true,
	}
	require.NoError(t, db.Create(&userA).Error)
	require.NoError(t, db.Create(&userB).Error)
	require.NoError(t, db.Create(&mod).Error)

	require.NoError(t, migrations.RunTimelineWikiMigration(db))
	require.NoError(t, timelinecore.EnsureSpringAutumnBaseline(db, userA.UUID))
	timelinecore.SyncSeedPostGISColumns(db)

	middleware.SetAuthDB(db)
	t.Cleanup(func() { middleware.SetAuthDB(nil) })

	router := gin.New()
	SetupTimelineRoutes(router, db)
	return db, router, userA, userB, mod
}

func doWikiJSONReq(t *testing.T, router *gin.Engine, method, path, bearer string, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestTimelineWikiPublicCollabLockRevertAndMerge(t *testing.T) {
	db, router, userA, userB, mod := setupFullTimelineWikiEnv(t)
	tokA := apiAuthTokenForTest(t, db, userA)
	tokB := apiAuthTokenForTest(t, db, userB)
	tokMod := apiAuthTokenForTest(t, db, mod)

	// 1. User A creates an open event with historical BCE date and structured source
	createBody := `{
		"title": "弭兵之盟测试条",
		"description": "晋楚止兵协定",
		"start_date": {"year": -546, "month": 7, "precision": "month", "calendar_text": "鲁襄公二十七年夏"},
		"location": "宋都商丘",
		"latitude": 34.414,
		"longitude": 115.656,
		"category": "diplomacy",
		"sources": [{"title": "《春秋左氏传·襄公二十七年》", "source_type": "classical"}],
		"tags": ["会盟", "弭兵"]
	}`
	w := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/events", tokA, createBody)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created struct {
		Data timelineEventDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	eventID := created.Data.ID
	require.Equal(t, -546, created.Data.StartYear)

	// 2. Duplicate check matches near year & title
	wDupCheck := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/events/check-duplicates?title=弭兵&year=-546", "", "")
	require.Equal(t, http.StatusOK, wDupCheck.Code, wDupCheck.Body.String())
	require.Contains(t, wDupCheck.Body.String(), eventID.String())

	// 3. Edit without sources -> 400
	badNoSources := `{
		"title": "弭兵之盟测试条",
		"start_date": {"year": -546},
		"location": "商丘",
		"category": "diplomacy",
		"change_summary": "补充内容"
	}`
	wBadSrc := doWikiJSONReq(t, router, http.MethodPut, "/api/v1/timeline/events/"+eventID.String(), tokB, badNoSources)
	require.Equal(t, http.StatusBadRequest, wBadSrc.Code, wBadSrc.Body.String())

	// 4. Edit with sources but missing change_summary -> 400
	badNoReason := `{
		"title": "弭兵之盟测试条",
		"start_date": {"year": -546},
		"location": "商丘",
		"category": "diplomacy",
		"sources": [{"title": "《史记·宋微子世家》", "source_type": "classical"}]
	}`
	wBadReason := doWikiJSONReq(t, router, http.MethodPut, "/api/v1/timeline/events/"+eventID.String(), tokB, badNoReason)
	require.Equal(t, http.StatusBadRequest, wBadReason.Code, wBadReason.Body.String())

	// 5. User B edits User A's open event validly
	editB := `{
		"title": "第二次弭兵之盟（测试修订）",
		"description": "向戌倡议宋会，晋楚平分霸权",
		"start_date": {"year": -546, "month": 7, "precision": "month"},
		"location": "商丘 · 今河南商丘",
		"latitude": 34.414,
		"longitude": 115.656,
		"category": "diplomacy",
		"sources": [{"title": "《春秋左氏传·襄公二十七年》", "source_type": "classical"}],
		"change_summary": "依据《左传》补充向戌与晋楚平分中原霸权细节"
	}`
	wEditB := doWikiJSONReq(t, router, http.MethodPut, "/api/v1/timeline/events/"+eventID.String(), tokB, editB)
	require.Equal(t, http.StatusOK, wEditB.Code, wEditB.Body.String())
	require.Contains(t, wEditB.Body.String(), "第二次弭兵之盟（测试修订）")

	// 6. Revisions recorded and 1-click revert works for logged-in user
	wRevs := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/entities/event/"+eventID.String()+"/revisions", "", "")
	require.Equal(t, http.StatusOK, wRevs.Code, wRevs.Body.String())
	var revResp struct {
		Data []TimelineEntityRevisionDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wRevs.Body.Bytes(), &revResp))
	require.GreaterOrEqual(t, len(revResp.Data), 2)
	v1ID := revResp.Data[len(revResp.Data)-1].ID

	wRevert := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/entities/event/"+eventID.String()+"/revisions/"+v1ID.String()+"/revert", tokA, `{"change_summary":"恢复初始标题"}`)
	require.Equal(t, http.StatusOK, wRevert.Code, wRevert.Body.String())
	require.Contains(t, wRevert.Body.String(), "弭兵之盟测试条")

	// Also verify legacy /events/:id/history returns revisions
	wHist := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/events/"+eventID.String()+"/history", tokA, "")
	require.Equal(t, http.StatusOK, wHist.Code, wHist.Body.String())

	// 7. Moderator locks the entry -> regular user B gets 409, moderator succeeds
	wLock := doWikiJSONReq(t, router, http.MethodPut, "/api/v1/timeline/admin/protection/event/"+eventID.String(), tokMod, `{"protection_level":"protected"}`)
	require.Equal(t, http.StatusOK, wLock.Code, wLock.Body.String())

	wLockedB := doWikiJSONReq(t, router, http.MethodPut, "/api/v1/timeline/events/"+eventID.String(), tokB, editB)
	require.Equal(t, http.StatusConflict, wLockedB.Code, wLockedB.Body.String())

	wModEdit := doWikiJSONReq(t, router, http.MethodPut, "/api/v1/timeline/events/"+eventID.String(), tokMod, editB)
	require.Equal(t, http.StatusOK, wModEdit.Code, wModEdit.Body.String())

	// 8. Duplicate report & lossless merge with redirect_to
	wDupCreate := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/events", tokB, createBody)
	require.Equal(t, http.StatusCreated, wDupCreate.Code, wDupCreate.Body.String())
	var dupEv struct {
		Data timelineEventDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wDupCreate.Body.Bytes(), &dupEv))
	dupID := dupEv.Data.ID

	wRep := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/duplicate-reports", tokB, `{"target_kind":"event","source_entity_id":"`+dupID.String()+`","target_entity_id":"`+eventID.String()+`","reason":"重复创建同一会盟"}`)
	require.Equal(t, http.StatusCreated, wRep.Code, wRep.Body.String())

	wMerge := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/admin/merge", tokMod, `{"target_kind":"event","source_id":"`+dupID.String()+`","target_id":"`+eventID.String()+`","reason":"合并重复会盟"}`)
	require.Equal(t, http.StatusOK, wMerge.Code, wMerge.Body.String())

	// Getting merged duplicate transparently redirects to canonical entry
	wGetMerged := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/events/"+dupID.String(), "", "")
	require.Equal(t, http.StatusOK, wGetMerged.Code, wGetMerged.Body.String())
	var resolved struct {
		Data timelineEventDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wGetMerged.Body.Bytes(), &resolved))
	require.Equal(t, eventID, resolved.Data.ID)
	require.NotNil(t, resolved.Data.RedirectedFrom)
	require.Equal(t, dupID, *resolved.Data.RedirectedFrom)
}

func TestTimelineWikiSeedAliasesTrajectoriesRelationsAndCollections(t *testing.T) {
	db, router, userA, _, _ := setupFullTimelineWikiEnv(t)
	tokA := apiAuthTokenForTest(t, db, userA)

	// 1. Alias search ("重耳" -> "晋文公")
	wAlias := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/persons?search=%E9%87%8D%E8%80%B3", "", "")
	require.Equal(t, http.StatusOK, wAlias.Code, wAlias.Body.String())
	var personList struct {
		Data []timelinePersonDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wAlias.Body.Bytes(), &personList))
	require.NotEmpty(t, personList.Data)
	var jinWenGong *timelinePersonDTO
	for i := range personList.Data {
		if personList.Data[i].Name == "晋文公" {
			jinWenGong = &personList.Data[i]
			break
		}
	}
	require.NotNil(t, jinWenGong)
	require.Equal(t, "重耳", jinWenGong.MatchedAlias)

	// 2. Person detail returns fused trajectory (stops + participated events) & aliases
	wDetail := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/persons/"+jinWenGong.ID.String(), "", "")
	require.Equal(t, http.StatusOK, wDetail.Code, wDetail.Body.String())
	var personDetail struct {
		Data timelinePersonDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wDetail.Body.Bytes(), &personDetail))
	require.NotEmpty(t, personDetail.Data.Aliases)
	require.NotEmpty(t, personDetail.Data.Trajectory)
	require.NotEmpty(t, personDetail.Data.ParticipatedEvents)

	// 3. Event causal relation creation & cycle rejection
	evBody1 := `{"title":"因事件A","start_date":{"year":-600},"location":"新田","category":"politics","sources":[{"title":"《左传》","source_type":"classical"}]}`
	evBody2 := `{"title":"果事件B","start_date":{"year":-599},"location":"新田","category":"politics","sources":[{"title":"《左传》","source_type":"classical"}]}`
	w1 := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/events", tokA, evBody1)
	w2 := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/events", tokA, evBody2)
	require.Equal(t, http.StatusCreated, w1.Code)
	require.Equal(t, http.StatusCreated, w2.Code)
	var d1, d2 struct {
		Data timelineEventDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w1.Body.Bytes(), &d1))
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &d2))

	wRelOK := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/events/"+d1.Data.ID.String()+"/relations", tokA, `{"target_event_id":"`+d2.Data.ID.String()+`","relation_type":"causes","description":"A导致B"}`)
	require.Equal(t, http.StatusCreated, wRelOK.Code, wRelOK.Body.String())

	wRelCycle := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/events/"+d2.Data.ID.String()+"/relations", tokA, `{"target_event_id":"`+d1.Data.ID.String()+`","relation_type":"causes","description":"反向闭环"}`)
	require.Equal(t, http.StatusBadRequest, wRelCycle.Code, wRelCycle.Body.String())
	require.Contains(t, wRelCycle.Body.String(), "因果闭环")

	// 4. Featured curated collection resolves manual, dynamic, and person tracks
	wCols := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/collections", "", "")
	require.Equal(t, http.StatusOK, wCols.Code, wCols.Body.String())
	var colsResp struct {
		Data []model.TimelineCollection `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wCols.Body.Bytes(), &colsResp))
	require.NotEmpty(t, colsResp.Data)

	wColDetail := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/collections/"+colsResp.Data[0].ID.String(), "", "")
	require.Equal(t, http.StatusOK, wColDetail.Code, wColDetail.Body.String())
	var colDetail struct {
		Data CollectionDetailViewDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wColDetail.Body.Bytes(), &colDetail))
	require.GreaterOrEqual(t, len(colDetail.Data.ResolvedTracks), 3)
	require.Equal(t, -770, colDetail.Data.MinYear)
	require.Equal(t, -403, colDetail.Data.MaxYear)
}

func TestTimelineWikiMapPostGISAnalysisImportAndTools(t *testing.T) {
	db, router, userA, _, _ := setupFullTimelineWikiEnv(t)
	tokA := apiAuthTokenForTest(t, db, userA)

	// 1. Map layers & year snapshot at -632 and -403 (Partition of Jin)
	wLayers := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/map/layers", "", "")
	require.Equal(t, http.StatusOK, wLayers.Code, wLayers.Body.String())

	wSnap403 := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/map/snapshot?year=-403&window=5", "", "")
	require.Equal(t, http.StatusOK, wSnap403.Code, wSnap403.Body.String())
	require.Contains(t, wSnap403.Body.String(), "韩")
	require.Contains(t, wSnap403.Body.String(), "赵")
	require.Contains(t, wSnap403.Body.String(), "魏")

	wSnap632 := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/map/snapshot?year=-632&window=5", "", "")
	require.Equal(t, http.StatusOK, wSnap632.Code, wSnap632.Body.String())
	var snapResp struct {
		Data struct {
			Territories []model.TimelineGeoFeature `json:"territories"`
			GanZhi      string                     `json:"ganzhi"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wSnap632.Body.Bytes(), &snapResp))
	require.NotEmpty(t, snapResp.Data.Territories)
	require.NotEmpty(t, snapResp.Data.GanZhi)
	targetFeat := snapResp.Data.Territories[0]

	// 2. Point place trace ("点地溯源")
	wTrace := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/places/trace?lat=35.6&lng=111.4&year=-585", "", "")
	require.Equal(t, http.StatusOK, wTrace.Code, wTrace.Body.String())
	require.Contains(t, wTrace.Body.String(), "polity_history")
	require.Contains(t, wTrace.Body.String(), "nearby_places")

	// 3. Boundary edit: reject self-intersecting bowtie polygon, accept valid split_from_year
	invalidBowtie := `{
		"geojson": "{\"type\":\"Polygon\",\"coordinates\":[[[110,35],[114,37],[114,35],[110,37],[110,35]]]}",
		"effective_mode": "current",
		"change_summary": "自相交边界测试",
		"sources": [{"title": "测试", "source_type": "atlas"}]
	}`
	wBadPoly := doWikiJSONReq(t, router, http.MethodPut, "/api/v1/timeline/map/features/"+targetFeat.ID.String(), tokA, invalidBowtie)
	require.Equal(t, http.StatusBadRequest, wBadPoly.Code, wBadPoly.Body.String())

	splitYear := targetFeat.ValidFromYear + 1
	if splitYear == 0 {
		splitYear = 1
	}
	validSplit := `{
		"geojson": "{\"type\":\"Polygon\",\"coordinates\":[[[110.5,35.0],[114.2,35.0],[114.2,37.8],[110.5,37.8],[110.5,35.0]]]}",
		"effective_mode": "split_from_year",
		"split_year": ` + jsonInt(splitYear) + `,
		"change_note": "东扩太行",
		"change_summary": "参照谭其骧地图集补充新田时期疆界",
		"sources": [{"title": "《中国历史地图集》", "source_type": "atlas"}]
	}`
	wSplit := doWikiJSONReq(t, router, http.MethodPut, "/api/v1/timeline/map/features/"+targetFeat.ID.String(), tokA, validSplit)
	require.Equal(t, http.StatusOK, wSplit.Code, wSplit.Body.String())
	var splitFeatResp struct {
		Data model.TimelineGeoFeature `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wSplit.Body.Bytes(), &splitFeatResp))
	require.Equal(t, splitYear, splitFeatResp.Data.ValidFromYear)

	// Verify before/after GeoJSON revision recorded on split feature
	wGeoRevs := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/entities/geo_feature/"+splitFeatResp.Data.ID.String()+"/revisions", "", "")
	require.Equal(t, http.StatusOK, wGeoRevs.Code, wGeoRevs.Body.String())
	require.Contains(t, wGeoRevs.Body.String(), `"has_geo_diff":true`)

	// 4. All 4 Spatial Analyses
	wHeat := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/map/analysis/heatmap?year=-600&window=80", "", "")
	require.Equal(t, http.StatusOK, wHeat.Code, wHeat.Body.String())
	require.Contains(t, wHeat.Body.String(), "category_breakdown")

	wPolityAn := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/map/analysis/polity/"+targetFeat.ID.String()+"?year=-600&window=150", "", "")
	require.Equal(t, http.StatusOK, wPolityAn.Code, wPolityAn.Body.String())
	require.Contains(t, wPolityAn.Body.String(), "events_count")

	regionPayload := `{"geojson":"{\"type\":\"Polygon\",\"coordinates\":[[[110.0,32.0],[118.0,32.0],[118.0,38.5],[110.0,38.5],[110.0,32.0]]]}","year_start":-770,"year_end":-403}`
	wReg := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/map/analysis/region", "", regionPayload)
	require.Equal(t, http.StatusOK, wReg.Code, wReg.Body.String())
	require.Contains(t, wReg.Body.String(), "places")

	var twoPeople []model.TimelinePerson
	require.NoError(t, db.Limit(2).Find(&twoPeople).Error)
	if len(twoPeople) >= 2 {
		encBody := `{"person_ids":["` + twoPeople[0].ID.String() + `","` + twoPeople[1].ID.String() + `"],"radius_km":150,"year_tolerance":40}`
		wEnc := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/map/analysis/encounters", "", encBody)
		require.Equal(t, http.StatusOK, wEnc.Code, wEnc.Body.String())
		require.Contains(t, wEnc.Body.String(), "encounters")
	}

	// 5. Batch Import validate (reject year 0 and >200 items), commit, rollback, and export
	badZeroImport := `{"title":"含零年测试","events":[{"key":"e0","title":"零年事件","start_year":0,"location":"洛邑","sources":[{"title":"测试","source_type":"book"}]}]}`
	wBadZero := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/import/validate", tokA, badZeroImport)
	require.Equal(t, http.StatusOK, wBadZero.Code, wBadZero.Body.String())
	require.Contains(t, wBadZero.Body.String(), `"valid":false`)

	tooMany := make([]string, 0, 201)
	for i := 0; i < 201; i++ {
		tooMany = append(tooMany, `{"key":"k","title":"t","start_year":-500,"location":"洛邑","sources":[{"title":"《左传》"}]}`)
	}
	wOver200 := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/import/commit", tokA, `{"title":"超限包","events":[`+strings.Join(tooMany, ",")+`]}`)
	require.Equal(t, http.StatusBadRequest, wOver200.Code, wOver200.Body.String())

	validPkg := `{
		"title": "批量导入验证包",
		"places": [{"key":"p_import","canonical_name":"韩原（测试）","modern_name":"韩城","latitude":35.47,"longitude":110.45,"sources":[{"title":"《左传》","source_type":"classical"}]}],
		"events": [{"key":"e_import","title":"韩原之战测试导入","start_year":-645,"location":"韩原","place_key":"p_import","category":"military","sources":[{"title":"《左传·僖公十五年》","source_type":"classical"}]}]
	}`
	wCommit := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/import/commit", tokA, validPkg)
	require.Equal(t, http.StatusCreated, wCommit.Code, wCommit.Body.String())
	var commitResp struct {
		Data struct {
			BatchID uuid.UUID `json:"batch_id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wCommit.Body.Bytes(), &commitResp))
	batchID := commitResp.Data.BatchID

	wExportCSV := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/export?format=csv", "", "")
	require.Equal(t, http.StatusOK, wExportCSV.Code)
	require.Contains(t, wExportCSV.Body.String(), "title,start_year")

	wExportGeo := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/export?format=geojson&year=-632", "", "")
	require.Equal(t, http.StatusOK, wExportGeo.Code)
	require.Contains(t, wExportGeo.Body.String(), `"FeatureCollection"`)

	wRollback := doWikiJSONReq(t, router, http.MethodPost, "/api/v1/timeline/import/batches/"+batchID.String()+"/rollback", tokA, "")
	require.Equal(t, http.StatusOK, wRollback.Code, wRollback.Body.String())

	// 6. Toolkit endpoints: era-convert, year-cross-section, person-graph, recent-changes, backlinks
	wEra := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/tools/era-convert?query=%E9%B2%81%E5%83%96%E5%85%AC%E4%BA%8C%E5%8D%81%E5%85%AB%E5%B9%B4", "", "")
	require.Equal(t, http.StatusOK, wEra.Code, wEra.Body.String())
	require.Contains(t, wEra.Body.String(), `"input_year":-632`)
	require.Contains(t, wEra.Body.String(), `"鲁僖公二十八年"`)

	wCross := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/tools/year-cross-section?year=-632", "", "")
	require.Equal(t, http.StatusOK, wCross.Code, wCross.Body.String())
	require.Contains(t, wCross.Body.String(), "alive_persons")
	require.Contains(t, wCross.Body.String(), `"regnal_notes":["周襄王二十年"`)

	wGraph := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/tools/person-graph", "", "")
	require.Equal(t, http.StatusOK, wGraph.Code, wGraph.Body.String())
	require.Contains(t, wGraph.Body.String(), "nodes")

	wRecent := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/recent-changes?limit=20", "", "")
	require.Equal(t, http.StatusOK, wRecent.Code, wRecent.Body.String())

	var ev model.TimelineEvent
	require.NoError(t, db.First(&ev).Error)
	wBacklinks := doWikiJSONReq(t, router, http.MethodGet, "/api/v1/timeline/backlinks?target_type=event&target_id="+ev.ID.String(), "", "")
	require.Equal(t, http.StatusOK, wBacklinks.Code, wBacklinks.Body.String())
}

func jsonInt(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}
