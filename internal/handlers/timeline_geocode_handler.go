package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"atoman/internal/model"
	timelinecore "atoman/internal/timeline"
)

type MapLocationCandidateDTO struct {
	SourceKind    string     `json:"source_kind"` // gazetteer / world
	PlaceID       *uuid.UUID `json:"place_id,omitempty"`
	Name          string     `json:"name"`
	ModernName    string     `json:"modern_name"`
	AdminPath     string     `json:"admin_path"`
	CategoryLabel string     `json:"category_label"`
	Latitude      float64    `json:"latitude"`
	Longitude     float64    `json:"longitude"`
}

type ReverseGeocodeNearestPlaceDTO struct {
	ID              uuid.UUID `json:"id"`
	CanonicalName   string    `json:"canonical_name"`
	ModernName      string    `json:"modern_name"`
	ModernAdminPath string    `json:"modern_admin_path"`
	DistanceKm      float64   `json:"distance_km"`
}

type ReverseGeocodeResultDTO struct {
	Latitude     float64                        `json:"latitude"`
	Longitude    float64                        `json:"longitude"`
	ModernName   string                         `json:"modern_name"`
	AdminPath    string                         `json:"admin_path"`
	DisplayName  string                         `json:"display_name"`
	NearestPlace *ReverseGeocodeNearestPlaceDTO `json:"nearest_place,omitempty"`
}

var geocodeMemoryCache = struct {
	mu      sync.Mutex
	search  map[string]geocodeSearchCacheEntry
	reverse map[string]reverseGeocodeCacheEntry
}{
	search:  make(map[string]geocodeSearchCacheEntry),
	reverse: make(map[string]reverseGeocodeCacheEntry),
}

type geocodeSearchCacheEntry struct {
	items     []MapLocationCandidateDTO
	expiresAt time.Time
}

type reverseGeocodeCacheEntry struct {
	modernName  string
	adminPath   string
	displayName string
	expiresAt   time.Time
}

func placeTypeDisplayLabel(placeType string) string {
	switch strings.TrimSpace(placeType) {
	case "capital":
		return "古都邑"
	case "settlement", "city":
		return "城邑聚落"
	case "pass":
		return "关隘要冲"
	case "battlefield":
		return "古战场"
	case "mountain":
		return "名山地形"
	case "river", "water":
		return "河流津渡"
	default:
		return "古今地名"
	}
}

// SearchTimelineMapLocations godoc
// @Summary 联合检索古今地名与全球地理坐标
// @Description 支持按古地名、今地名、现代省市县及自然地标名称检索精确经纬度。
// @Tags timeline
// @Produce json
// @Param q query string true "地点关键字"
// @Param limit query int false "返回条数上限"
// @Success 200 {object} TimelineDataResponse
// @Failure 400 {object} ErrorResponse
// @Router /api/v1/timeline/map/geocode [get]
func SearchTimelineMapLocations(db *gorm.DB) gin.HandlerFunc {
	client := &http.Client{Timeout: 3500 * time.Millisecond}
	return func(c *gin.Context) {
		query := strings.TrimSpace(c.Query("q"))
		if query == "" {
			c.JSON(http.StatusOK, gin.H{"data": []MapLocationCandidateDTO{}})
			return
		}
		limit := 8
		if l, err := strconv.Atoi(strings.TrimSpace(c.Query("limit"))); err == nil && l > 0 && l <= 20 {
			limit = l
		}

		results := make([]MapLocationCandidateDTO, 0, limit)

		// 1. Search local historical & modern gazetteer first
		if db != nil && db.Migrator().HasTable(&model.TimelinePlace{}) {
			pat := handlerContainsPattern(query)
			var aliasPlaceIDs []uuid.UUID
			if db.Migrator().HasTable(&model.TimelinePlaceName{}) {
				_ = db.Model(&model.TimelinePlaceName{}).Where("LOWER(name) LIKE ? ESCAPE '\\'", pat).Pluck("place_id", &aliasPlaceIDs).Error
			}
			q := db.Model(&model.TimelinePlace{}).Where("redirect_to IS NULL")
			if len(aliasPlaceIDs) > 0 {
				q = q.Where("LOWER(canonical_name) LIKE ? ESCAPE '\\' OR LOWER(modern_name) LIKE ? ESCAPE '\\' OR LOWER(modern_admin_path) LIKE ? ESCAPE '\\' OR id IN ?", pat, pat, pat, aliasPlaceIDs)
			} else {
				q = q.Where("LOWER(canonical_name) LIKE ? ESCAPE '\\' OR LOWER(modern_name) LIKE ? ESCAPE '\\' OR LOWER(modern_admin_path) LIKE ? ESCAPE '\\'", pat, pat, pat)
			}
			var places []model.TimelinePlace
			_ = q.Order("canonical_name ASC").Limit(limit).Find(&places).Error
			for _, pl := range places {
				pid := pl.ID
				results = append(results, MapLocationCandidateDTO{
					SourceKind:    "gazetteer",
					PlaceID:       &pid,
					Name:          pl.CanonicalName,
					ModernName:    pl.ModernName,
					AdminPath:     pl.ModernAdminPath,
					CategoryLabel: placeTypeDisplayLabel(pl.PlaceType),
					Latitude:      pl.Latitude,
					Longitude:     pl.Longitude,
				})
			}
		}

		// 2. Supplement with real-world global geocoding if more candidates can be shown
		if len(results) < limit {
			worldItems := queryWorldGeocoder(c.Request.Context(), client, query, limit-len(results)+2)
			for _, w := range worldItems {
				if len(results) >= limit {
					break
				}
				duplicate := false
				for _, existing := range results {
					if timelinecore.HaversineKm(existing.Latitude, existing.Longitude, w.Latitude, w.Longitude) < 3.0 &&
						(existing.ModernName == w.Name || existing.Name == w.Name) {
						duplicate = true
						break
					}
				}
				if !duplicate {
					results = append(results, w)
				}
			}
		}

		c.JSON(http.StatusOK, gin.H{"data": results})
	}
}

func queryWorldGeocoder(ctx context.Context, client *http.Client, query string, count int) []MapLocationCandidateDTO {
	key := strings.ToLower(strings.TrimSpace(query))
	geocodeMemoryCache.mu.Lock()
	cached, ok := geocodeMemoryCache.search[key]
	geocodeMemoryCache.mu.Unlock()
	if ok && time.Now().Before(cached.expiresAt) {
		if len(cached.items) > count {
			return cached.items[:count]
		}
		return cached.items
	}

	items := fetchNominatimSearch(ctx, client, query, count)
	if len(items) == 0 {
		items = fetchOpenMeteoSearch(ctx, client, query, count)
	}
	if len(items) > 0 {
		geocodeMemoryCache.mu.Lock()
		if len(geocodeMemoryCache.search) > 512 {
			geocodeMemoryCache.search = make(map[string]geocodeSearchCacheEntry)
		}
		geocodeMemoryCache.search[key] = geocodeSearchCacheEntry{
			items:     items,
			expiresAt: time.Now().Add(6 * time.Hour),
		}
		geocodeMemoryCache.mu.Unlock()
	}
	return items
}

func fetchNominatimSearch(ctx context.Context, client *http.Client, query string, count int) []MapLocationCandidateDTO {
	u := "https://nominatim.openstreetmap.org/search?format=jsonv2&addressdetails=1&accept-language=zh-CN&limit=" +
		strconv.Itoa(max(4, min(count, 10))) + "&q=" + url.QueryEscape(query)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "AtomanTimelineAtlas/1.0")
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil
	}
	var rows []struct {
		Lat         string            `json:"lat"`
		Lon         string            `json:"lon"`
		Name        string            `json:"name"`
		DisplayName string            `json:"display_name"`
		Type        string            `json:"type"`
		Address     map[string]string `json:"address"`
	}
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil
	}
	out := make([]MapLocationCandidateDTO, 0, len(rows))
	for _, r := range rows {
		lat, latErr := strconv.ParseFloat(r.Lat, 64)
		lng, lngErr := strconv.ParseFloat(r.Lon, 64)
		if latErr != nil || lngErr != nil || lat < -90 || lat > 90 || lng < -180 || lng > 180 {
			continue
		}
		name := strings.TrimSpace(r.Name)
		if name == "" && r.DisplayName != "" {
			parts := strings.Split(r.DisplayName, ",")
			name = strings.TrimSpace(parts[0])
		}
		adminPath := buildChineseAdminPath(r.Address, r.DisplayName)
		out = append(out, MapLocationCandidateDTO{
			SourceKind:    "world",
			Name:          name,
			ModernName:    name,
			AdminPath:     adminPath,
			CategoryLabel: "现代地理定位",
			Latitude:      math.Round(lat*1e6) / 1e6,
			Longitude:     math.Round(lng*1e6) / 1e6,
		})
	}
	return out
}

func fetchOpenMeteoSearch(ctx context.Context, client *http.Client, query string, count int) []MapLocationCandidateDTO {
	u := "https://geocoding-api.open-meteo.com/v1/search?language=zh&format=json&count=" +
		strconv.Itoa(max(4, min(count, 10))) + "&name=" + url.QueryEscape(query)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "AtomanTimelineAtlas/1.0")
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil
	}
	var payload struct {
		Results []struct {
			Name      string  `json:"name"`
			Country   string  `json:"country"`
			Admin1    string  `json:"admin1"`
			Admin2    string  `json:"admin2"`
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil
	}
	out := make([]MapLocationCandidateDTO, 0, len(payload.Results))
	for _, r := range payload.Results {
		if r.Latitude < -90 || r.Latitude > 90 || r.Longitude < -180 || r.Longitude > 180 {
			continue
		}
		segs := make([]string, 0, 3)
		for _, s := range []string{r.Country, r.Admin1, r.Admin2} {
			s = strings.TrimSpace(s)
			if s != "" {
				segs = append(segs, s)
			}
		}
		out = append(out, MapLocationCandidateDTO{
			SourceKind:    "world",
			Name:          strings.TrimSpace(r.Name),
			ModernName:    strings.TrimSpace(r.Name),
			AdminPath:     strings.Join(segs, " · "),
			CategoryLabel: "现代地理定位",
			Latitude:      math.Round(r.Latitude*1e6) / 1e6,
			Longitude:     math.Round(r.Longitude*1e6) / 1e6,
		})
	}
	return out
}

func buildChineseAdminPath(addr map[string]string, fallbackDisplay string) string {
	if len(addr) > 0 {
		keys := []string{"country", "state", "province", "region", "city", "municipality", "county", "city_district", "town"}
		seen := map[string]bool{}
		segs := make([]string, 0, 4)
		for _, k := range keys {
			v := strings.TrimSpace(addr[k])
			if v != "" && !seen[v] {
				seen[v] = true
				segs = append(segs, v)
			}
		}
		if len(segs) > 0 {
			return strings.Join(segs, " · ")
		}
	}
	if fallbackDisplay != "" {
		rawParts := strings.Split(fallbackDisplay, ",")
		clean := make([]string, 0, 4)
		for i := len(rawParts) - 1; i >= 0 && len(clean) < 4; i-- {
			p := strings.TrimSpace(rawParts[i])
			if p != "" {
				clean = append(clean, p)
			}
		}
		return strings.Join(clean, " · ")
	}
	return ""
}

// ReverseGeocodeTimelinePoint godoc
// @Summary 根据经纬度反查现代地名与邻近古地名
// @Description 输入球面点击或输入的经纬度，返回现代行政区划名称与最近收录的古今地名。
// @Tags timeline
// @Produce json
// @Param lat query number true "纬度"
// @Param lng query number true "经度"
// @Success 200 {object} TimelineDataResponse
// @Failure 400 {object} ErrorResponse
// @Router /api/v1/timeline/map/reverse-geocode [get]
func ReverseGeocodeTimelinePoint(db *gorm.DB) gin.HandlerFunc {
	client := &http.Client{Timeout: 3200 * time.Millisecond}
	return func(c *gin.Context) {
		lat, latErr := strconv.ParseFloat(strings.TrimSpace(c.Query("lat")), 64)
		lng, lngErr := strconv.ParseFloat(strings.TrimSpace(c.Query("lng")), 64)
		if latErr != nil || lngErr != nil || lat < -90 || lat > 90 || lng < -180 || lng > 180 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请输入有效的经纬度坐标（纬度 -90~90，经度 -180~180）"})
			return
		}

		res := ReverseGeocodeResultDTO{
			Latitude:  math.Round(lat*1e6) / 1e6,
			Longitude: math.Round(lng*1e6) / 1e6,
		}

		// 1. Nearest local ancient/modern place within 60 km
		if db != nil && db.Migrator().HasTable(&model.TimelinePlace{}) {
			var places []model.TimelinePlace
			_ = db.Where("redirect_to IS NULL").Find(&places).Error
			type cand struct {
				pl   model.TimelinePlace
				dist float64
			}
			cands := make([]cand, 0)
			for _, pl := range places {
				d := timelinecore.HaversineKm(lat, lng, pl.Latitude, pl.Longitude)
				if d <= 60.0 {
					cands = append(cands, cand{pl: pl, dist: d})
				}
			}
			if len(cands) > 0 {
				sort.Slice(cands, func(i, j int) bool { return cands[i].dist < cands[j].dist })
				best := cands[0]
				res.NearestPlace = &ReverseGeocodeNearestPlaceDTO{
					ID:              best.pl.ID,
					CanonicalName:   best.pl.CanonicalName,
					ModernName:      best.pl.ModernName,
					ModernAdminPath: best.pl.ModernAdminPath,
					DistanceKm:      math.Round(best.dist*10) / 10,
				}
			}
		}

		// 2. Real-world reverse geocoding (cached on ~1km grid)
		gridKey := fmt.Sprintf("%.2f:%.2f", lat, lng)
		geocodeMemoryCache.mu.Lock()
		cached, hit := geocodeMemoryCache.reverse[gridKey]
		geocodeMemoryCache.mu.Unlock()
		if hit && time.Now().Before(cached.expiresAt) {
			res.ModernName = cached.modernName
			res.AdminPath = cached.adminPath
			res.DisplayName = cached.displayName
		} else {
			u := fmt.Sprintf("https://nominatim.openstreetmap.org/reverse?format=jsonv2&zoom=12&addressdetails=1&accept-language=zh-CN&lat=%.6f&lon=%.6f", lat, lng)
			req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, u, nil)
			if err == nil {
				req.Header.Set("User-Agent", "AtomanTimelineAtlas/1.0")
				if resp, doErr := client.Do(req); doErr == nil {
					if resp.StatusCode == http.StatusOK {
						if body, rErr := io.ReadAll(io.LimitReader(resp.Body, 128*1024)); rErr == nil {
							var parsed struct {
								Name        string            `json:"name"`
								DisplayName string            `json:"display_name"`
								Address     map[string]string `json:"address"`
							}
							if json.Unmarshal(body, &parsed) == nil {
								modern := strings.TrimSpace(parsed.Name)
								if modern == "" {
									for _, k := range []string{"town", "city_district", "county", "city", "state", "country"} {
										if v := strings.TrimSpace(parsed.Address[k]); v != "" {
											modern = v
											break
										}
									}
								}
								admin := buildChineseAdminPath(parsed.Address, parsed.DisplayName)
								res.ModernName = modern
								res.AdminPath = admin
								res.DisplayName = strings.TrimSpace(parsed.DisplayName)
								geocodeMemoryCache.mu.Lock()
								if len(geocodeMemoryCache.reverse) > 1024 {
									geocodeMemoryCache.reverse = make(map[string]reverseGeocodeCacheEntry)
								}
								geocodeMemoryCache.reverse[gridKey] = reverseGeocodeCacheEntry{
									modernName:  res.ModernName,
									adminPath:   res.AdminPath,
									displayName: res.DisplayName,
									expiresAt:   time.Now().Add(12 * time.Hour),
								}
								geocodeMemoryCache.mu.Unlock()
							}
						}
					}
					_ = resp.Body.Close()
				}
			}
		}

		// Fallback to nearest place modern info if offline or over ocean/remote terrain
		if res.ModernName == "" && res.NearestPlace != nil && res.NearestPlace.DistanceKm <= 25 {
			res.ModernName = res.NearestPlace.ModernName
			res.AdminPath = res.NearestPlace.ModernAdminPath
		}

		c.JSON(http.StatusOK, gin.H{"data": res})
	}
}
