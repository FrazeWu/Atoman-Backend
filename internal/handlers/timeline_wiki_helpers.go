package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/authctx"
	"atoman/internal/platform/ratelimit"
	timelinecore "atoman/internal/timeline"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Distributed-capable rate limiter for Timeline wiki mutations per user.
var (
	timelineWriteLimiterOnce sync.Once
	timelineWriteLimiter     *ratelimit.Limiter
)

func sharedTimelineWriteLimiter() *ratelimit.Limiter {
	timelineWriteLimiterOnce.Do(func() {
		timelineWriteLimiter = ratelimit.NewFromEnv()
	})
	return timelineWriteLimiter
}

func checkTimelineWriteRateLimit(c *gin.Context, userID uuid.UUID) bool {
	if userID == uuid.Nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
		return false
	}
	// Allow generous burst (120 writes/min) for batch UI operations while mitigating abuse.
	allowed, retryAfter := sharedTimelineWriteLimiter().Allow("timeline:write:"+userID.String(), 120, time.Minute)
	if !allowed {
		seconds := int(math.Ceil(retryAfter.Seconds()))
		if seconds < 1 {
			seconds = 1
		}
		c.Header("Retry-After", strconv.Itoa(seconds))
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "操作过于频繁，请稍后再试"})
		return false
	}
	return true
}

func currentTimelineUser(c *gin.Context) (uuid.UUID, string, bool) {
	if user, ok := authctx.Current(c); ok && user.ID != uuid.Nil {
		return user.ID, user.Role, true
	}
	rawID, exists := c.Get("user_id")
	if !exists {
		return uuid.Nil, "", false
	}
	uid, ok := rawID.(uuid.UUID)
	if !ok || uid == uuid.Nil {
		return uuid.Nil, "", false
	}
	return uid, c.GetString("role"), true
}

func canEditTimelineProtected(role string) bool {
	return authctx.RoleAtLeast(role, authctx.RoleModerator)
}

func enforceProtectionLock(c *gin.Context, protectionLevel, role string) bool {
	if strings.TrimSpace(strings.ToLower(protectionLevel)) == "protected" && !canEditTimelineProtected(role) {
		c.JSON(http.StatusConflict, gin.H{
			"code":  "timeline.protected",
			"error": "该词条已开启保护，请提交修订建议进入核定流程",
		})
		return false
	}
	return true
}

func parseHistoricalOrLegacyDate(structured *HistoricalDateInput, legacy string, required bool) (*timelinecore.HistoricalDate, time.Time, error) {
	if structured != nil && structured.Year != 0 {
		hd := timelinecore.HistoricalDate{
			Year:         structured.Year,
			Month:        structured.Month,
			Day:          structured.Day,
			Season:       structured.Season,
			Precision:    structured.Precision,
			Circa:        structured.Circa,
			CalendarText: structured.CalendarText,
		}
		if err := hd.Normalize(); err != nil {
			return nil, time.Time{}, err
		}
		return &hd, hd.ToLegacyTime(), nil
	}
	if strings.TrimSpace(legacy) == "" {
		if required {
			return nil, time.Time{}, errors.New("请填写有效的历史纪年")
		}
		return nil, time.Time{}, nil
	}
	hd, err := timelinecore.HistoricalDateFromLegacyString(legacy)
	if err != nil {
		return nil, time.Time{}, err
	}
	if structured != nil {
		if structured.Season != "" {
			hd.Season = structured.Season
		}
		if structured.Precision != "" {
			hd.Precision = structured.Precision
		}
		hd.Circa = structured.Circa
		if structured.CalendarText != "" {
			hd.CalendarText = structured.CalendarText
		}
		if err := hd.Normalize(); err != nil {
			return nil, time.Time{}, err
		}
	}
	t, parseErr := parseDateTime(legacy)
	if parseErr != nil {
		t = hd.ToLegacyTime()
	}
	return &hd, t, nil
}

func normalizeTimelineSources(sources []TimelineSourceInput, legacySource string) (json.RawMessage, string, error) {
	cleaned := make([]TimelineSourceInput, 0, len(sources)+1)
	for _, s := range sources {
		title := strings.TrimSpace(s.Title)
		if title == "" {
			continue
		}
		st := strings.TrimSpace(s.SourceType)
		if st == "" {
			st = "classical"
		}
		cleaned = append(cleaned, TimelineSourceInput{
			Title:      title,
			SourceType: st,
			Volume:     strings.TrimSpace(s.Volume),
			Quote:      strings.TrimSpace(s.Quote),
			URL:        strings.TrimSpace(s.URL),
		})
	}
	legacy := strings.TrimSpace(legacySource)
	if len(cleaned) == 0 && legacy != "" {
		cleaned = append(cleaned, TimelineSourceInput{
			Title:      legacy,
			SourceType: "classical",
		})
	}
	if len(cleaned) == 0 {
		return nil, "", errors.New("史料出处不能为空，请至少填写一条依据")
	}
	raw, err := json.Marshal(cleaned)
	if err != nil {
		return nil, "", err
	}
	if legacy == "" {
		parts := make([]string, 0, len(cleaned))
		for _, c := range cleaned {
			if c.Volume != "" {
				parts = append(parts, c.Title+"（"+c.Volume+"）")
			} else {
				parts = append(parts, c.Title)
			}
		}
		legacy = strings.Join(parts, "；")
	}
	return json.RawMessage(raw), legacy, nil
}

func hasTimelineColumn(db *gorm.DB, table, column string) bool {
	if db == nil {
		return false
	}
	return db.Migrator().HasTable(table) && db.Migrator().HasColumn(table, column)
}

func postgisSchemaName(db *gorm.DB) string {
	if db == nil || db.Dialector.Name() != "postgres" {
		return ""
	}
	var schema string
	if err := db.Raw(`SELECT n.nspname FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'postgis'`).Scan(&schema).Error; err != nil {
		return ""
	}
	return schema
}

func syncPointGeomIfPostGIS(db *gorm.DB, table, geomCol string, id uuid.UUID, lat, lng *float64) {
	if !hasTimelineColumn(db, table, geomCol) {
		return
	}
	pgSchema := postgisSchemaName(db)
	if pgSchema == "" {
		return
	}
	if lat == nil || lng == nil {
		_ = db.Exec(fmt.Sprintf(`UPDATE %s SET %s = NULL WHERE id = ?`, table, geomCol), id).Error
		return
	}
	_ = db.Exec(
		fmt.Sprintf(`UPDATE %s SET %s = %s.ST_SetSRID(%s.ST_MakePoint(?, ?), 4326) WHERE id = ?`, table, geomCol, pgSchema, pgSchema),
		*lng, *lat, id,
	).Error
}

func syncGeoJSONGeomIfPostGIS(db *gorm.DB, table, geomCol string, id uuid.UUID, geojson string) {
	if !hasTimelineColumn(db, table, geomCol) || strings.TrimSpace(geojson) == "" {
		return
	}
	pgSchema := postgisSchemaName(db)
	if pgSchema == "" {
		return
	}
	_ = db.Exec(
		fmt.Sprintf(`UPDATE %s SET %s = %s.ST_SetSRID(%s.ST_GeomFromGeoJSON(?), 4326) WHERE id = ?`, table, geomCol, pgSchema, pgSchema),
		geojson, id,
	).Error
}

func timelineKindLabel(kind string) string {
	switch kind {
	case "event":
		return "历史事件"
	case "person":
		return "历史人物"
	case "place":
		return "古今地名"
	case "polity":
		return "历史政权"
	case "collection":
		return "专题年表"
	case "geo_feature":
		return "疆域边界"
	case "import":
		return "批量导入"
	default:
		return kind
	}
}

func recordEntityRevision(
	db *gorm.DB,
	targetKind string,
	targetID uuid.UUID,
	targetTitle string,
	editorID uuid.UUID,
	editType string,
	changeSummary string,
	sourcesJSON json.RawMessage,
	snapshotAny any,
	beforeGeo string,
	afterGeo string,
	revertedFromID *uuid.UUID,
	importBatchID *uuid.UUID,
) error {
	if db == nil || !db.Migrator().HasTable(&model.TimelineEntityRevision{}) {
		return nil
	}
	switch v := snapshotAny.(type) {
	case model.TimelineEvent:
		snapshotAny = timelineEventFromModel(v)
	case *model.TimelineEvent:
		if v != nil {
			snapshotAny = timelineEventFromModel(*v)
		}
	case model.TimelinePerson:
		snapshotAny = timelinePersonFromModel(v)
	case *model.TimelinePerson:
		if v != nil {
			snapshotAny = timelinePersonFromModel(*v)
		}
	case model.PersonLocation:
		snapshotAny = personLocationFromModel(v)
	case *model.PersonLocation:
		if v != nil {
			snapshotAny = personLocationFromModel(*v)
		}
	}
	snapBytes, err := json.Marshal(snapshotAny)
	if err != nil {
		return err
	}
	if len(sourcesJSON) == 0 {
		sourcesJSON = json.RawMessage("[]")
	}
	var maxVer int
	_ = db.Model(&model.TimelineEntityRevision{}).
		Where("target_kind = ? AND target_id = ?", targetKind, targetID).
		Select("COALESCE(MAX(version_number), 0)").
		Scan(&maxVer).Error

	rev := model.TimelineEntityRevision{
		TargetKind:     targetKind,
		TargetID:       targetID,
		TargetTitle:    strings.TrimSpace(targetTitle),
		VersionNumber:  maxVer + 1,
		EditorID:       editorID,
		EditType:       editType,
		ChangeSummary:  strings.TrimSpace(changeSummary),
		SourcesJSON:    sourcesJSON,
		SnapshotJSON:   json.RawMessage(snapBytes),
		BeforeGeoJSON:  beforeGeo,
		AfterGeoJSON:   afterGeo,
		RevertedFromID: revertedFromID,
		ImportBatchID:  importBatchID,
	}
	return db.Create(&rev).Error
}

func nullableGeoJSONText(raw string) string {
	return strings.TrimSpace(raw)
}
