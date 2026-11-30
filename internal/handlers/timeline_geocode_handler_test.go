package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/testdb"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTimelineGeocodeAndTileProxy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.User{}, &model.TimelinePlace{}, &model.TimelinePlaceName{})

	user := model.User{Username: "geo-curator", Email: "geo-curator@example.test", Password: "hash", IsActive: true}
	require.NoError(t, db.Create(&user).Error)

	luoyi := model.TimelinePlace{
		UserID:          user.UUID,
		CanonicalName:   "洛邑",
		ModernName:      "洛阳市",
		ModernAdminPath: "河南省 · 洛阳市",
		PlaceType:       "capital",
		Latitude:        34.6836,
		Longitude:       112.4536,
	}
	require.NoError(t, db.Create(&luoyi).Error)
	require.NoError(t, db.Create(&model.TimelinePlaceName{
		PlaceID: luoyi.ID,
		Name:    "王城",
	}).Error)

	// Pre-warm memory caches so unit test is deterministic and offline-safe
	geocodeMemoryCache.mu.Lock()
	geocodeMemoryCache.search["洛邑"] = geocodeSearchCacheEntry{
		items: []MapLocationCandidateDTO{
			{
				SourceKind:    "world",
				Name:          "洛阳市",
				ModernName:    "洛阳市",
				AdminPath:     "中国 · 河南省 · 洛阳市",
				CategoryLabel: "现代地理定位",
				Latitude:      34.6836,
				Longitude:     112.4536,
			},
		},
		expiresAt: time.Now().Add(time.Hour),
	}
	geocodeMemoryCache.reverse["34.68:112.45"] = reverseGeocodeCacheEntry{
		modernName:  "瀍河回族区",
		adminPath:   "中国 · 河南省 · 洛阳市 · 瀍河回族区",
		displayName: "瀍河回族区, 洛阳市, 河南省, 中国",
		expiresAt:   time.Now().Add(time.Hour),
	}
	geocodeMemoryCache.mu.Unlock()

	tileProxyCache.mu.Lock()
	tileProxyCache.entries["satellite/4/12/6"] = tileCacheEntry{
		contentType: "image/jpeg",
		data:        []byte{0xff, 0xd8, 0xff, 0xd9},
		expiresAt:   time.Now().Add(time.Hour),
	}
	tileProxyCache.entries["terrain-dem/4/12/6"] = tileCacheEntry{
		contentType: "image/png",
		data:        []byte{0x89, 0x50, 0x4e, 0x47},
		expiresAt:   time.Now().Add(time.Hour),
	}
	tileProxyCache.mu.Unlock()

	r := gin.New()
	r.GET("/api/v1/timeline/map/geocode", SearchTimelineMapLocations(db))
	r.GET("/api/v1/timeline/map/reverse-geocode", ReverseGeocodeTimelinePoint(db))
	r.GET("/api/v1/timeline/tiles/:style/:z/:x/:y", ProxyTimelineMapTile())

	// 1. Geocode search returns local gazetteer place and deduplicates nearby identical modern hit
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/api/v1/timeline/map/geocode?q=%E6%B4%9B%E9%82%91&limit=5", nil))
	require.Equal(t, http.StatusOK, w1.Code)
	var geoResp struct {
		Data []MapLocationCandidateDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w1.Body.Bytes(), &geoResp))
	require.NotEmpty(t, geoResp.Data)
	require.Equal(t, "gazetteer", geoResp.Data[0].SourceKind)
	require.Equal(t, "洛邑", geoResp.Data[0].Name)
	require.Equal(t, "洛阳市", geoResp.Data[0].ModernName)

	// 2. Reverse geocode returns nearest ancient place + modern admin path
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/api/v1/timeline/map/reverse-geocode?lat=34.6836&lng=112.4536", nil))
	require.Equal(t, http.StatusOK, w2.Code)
	var revResp struct {
		Data ReverseGeocodeResultDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &revResp))
	require.Equal(t, "瀍河回族区", revResp.Data.ModernName)
	require.NotNil(t, revResp.Data.NearestPlace)
	require.Equal(t, "洛邑", revResp.Data.NearestPlace.CanonicalName)

	// 3. Invalid reverse geocode coordinates return 400
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, httptest.NewRequest(http.MethodGet, "/api/v1/timeline/map/reverse-geocode?lat=120&lng=112", nil))
	require.Equal(t, http.StatusBadRequest, wBad.Code)

	// 4. Tile proxy supports satellite + terrain-dem and rejects out-of-range coordinates
	wSat := httptest.NewRecorder()
	r.ServeHTTP(wSat, httptest.NewRequest(http.MethodGet, "/api/v1/timeline/tiles/satellite/4/12/6.jpg", nil))
	require.Equal(t, http.StatusOK, wSat.Code)
	require.Equal(t, "image/jpeg", wSat.Header().Get("Content-Type"))

	wDem := httptest.NewRecorder()
	r.ServeHTTP(wDem, httptest.NewRequest(http.MethodGet, "/api/v1/timeline/tiles/terrain-dem/4/12/6.png", nil))
	require.Equal(t, http.StatusOK, wDem.Code)
	require.Equal(t, "image/png", wDem.Header().Get("Content-Type"))

	wDemHigh := httptest.NewRecorder()
	r.ServeHTTP(wDemHigh, httptest.NewRequest(http.MethodGet, "/api/v1/timeline/tiles/terrain-dem/17/100/100.png", nil))
	require.Equal(t, http.StatusNoContent, wDemHigh.Code)

	wOut := httptest.NewRecorder()
	r.ServeHTTP(wOut, httptest.NewRequest(http.MethodGet, "/api/v1/timeline/tiles/satellite/2/9/1", nil))
	require.Equal(t, http.StatusBadRequest, wOut.Code)
}
