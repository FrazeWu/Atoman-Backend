package handlers

import (
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"atoman/internal/middleware"
	proposalservice "atoman/internal/service"
	timelinecore "atoman/internal/timeline"
)

// parseDateTime 尝试多种格式解析时间，支持精确到小时分钟，支持负年份（BCE）
// 负年份格式示例："-0500-01-01"（公元前500年）
func parseDateTime(s string) (time.Time, error) {
	return timelinecore.ParseDateTime(s)
}

func SetupTimelineRoutes(router *gin.Engine, db *gorm.DB) {
	tl := router.Group("/api/v1/timeline")
	proposalService := proposalservice.NewTimelineRevisionProposalService(db)

	// Events
	tl.GET("/events", GetTimelineEvents(db))
	tl.GET("/events/check-duplicates", CheckTimelineEventDuplicates(db))
	tl.GET("/events/:id", GetTimelineEvent(db))
	tl.GET("/events/:id/revision-proposals", middleware.OptionalAuthMiddleware(), ListTimelineEventProposals(proposalService))

	// Persons & Trajectories
	tl.GET("/persons", GetTimelinePersons(db))
	tl.GET("/persons/:id", GetTimelinePerson(db))
	tl.GET("/persons/:id/locations", GetPersonLocations(db))
	tl.GET("/persons/:id/revision-proposals", middleware.OptionalAuthMiddleware(), ListTimelinePersonProposals(proposalService))

	// Polities & Ancient/Modern Gazetteer
	tl.GET("/polities", GetTimelinePolities(db))
	tl.GET("/polities/:id", GetTimelinePolity(db))
	tl.GET("/places", GetTimelinePlaces(db))
	tl.GET("/places/trace", TraceTimelinePlace(db))
	tl.GET("/places/:id", GetTimelinePlace(db))

	// Curated Multi-Track Collections
	tl.GET("/collections", GetTimelineCollections(db))
	tl.GET("/collections/:id", GetTimelineCollection(db))

	// Map Snapshot, Spatial Overlay Analysis, Geocoding & Tile Proxy
	tl.GET("/map/layers", GetTimelineGeoLayers(db))
	tl.GET("/map/snapshot", GetTimelineMapSnapshot(db))
	tl.GET("/map/geocode", SearchTimelineMapLocations(db))
	tl.GET("/map/reverse-geocode", ReverseGeocodeTimelinePoint(db))
	tl.GET("/map/analysis/heatmap", AnalyzeTimelineHeatmap(db))
	tl.GET("/map/analysis/polity/:feature_id", AnalyzeTimelinePolityTerritory(db))
	tl.POST("/map/analysis/region", AnalyzeTimelineRegion(db))
	tl.POST("/map/analysis/encounters", AnalyzeTimelineEncounters(db))
	tl.GET("/tiles/:style/:z/:x/:y", ProxyTimelineMapTile())

	// Public Wiki History, Recent Changes, Toolkit, Export & Backlinks
	tl.GET("/recent-changes", GetTimelineRecentChanges(db))
	tl.GET("/entities/:kind/:id/revisions", GetTimelineEntityRevisions(db))
	tl.GET("/export", ExportTimelineData(db))
	tl.GET("/tools/era-convert", ConvertTimelineEra())
	tl.GET("/tools/year-cross-section", GetTimelineYearCrossSection(db))
	tl.GET("/tools/person-graph", GetTimelinePersonGraph(db))
	tl.GET("/backlinks", GetTimelineBacklinks(db))

	protected := tl.Group("")
	protected.Use(middleware.AuthMiddleware())
	// Events & Causal Links
	protected.POST("/events", CreateTimelineEvent(db))
	protected.POST("/events/:id/revision-proposals", CreateTimelineEventProposal(proposalService))
	protected.PUT("/events/:id", UpdateTimelineEvent(db))
	protected.DELETE("/events/:id", DeleteTimelineEvent(db))
	protected.GET("/events/:id/history", GetTimelineEventHistory(db))
	protected.POST("/events/:id/revert/:revision_id", RevertTimelineEvent(db))
	protected.POST("/events/:id/relations", UpsertTimelineEventRelation(db))
	protected.DELETE("/events/:id/relations/:relation_id", DeleteTimelineEventRelation(db))

	// Persons & Locations
	protected.POST("/persons", CreateTimelinePerson(db))
	protected.POST("/persons/:id/revision-proposals", CreateTimelinePersonProposal(proposalService))
	protected.PUT("/persons/:id", UpdateTimelinePerson(db))
	protected.DELETE("/persons/:id", DeleteTimelinePerson(db))
	protected.PUT("/revision-proposals/:comment_id/decision", DecideTimelineRevisionProposal(proposalService))
	protected.POST("/persons/:id/locations", AddPersonLocation(db))
	protected.PUT("/locations/:id", UpdatePersonLocation(db))
	protected.DELETE("/locations/:id", DeletePersonLocation(db))

	// Polities, Places & Collections
	protected.POST("/polities", CreateTimelinePolity(db))
	protected.PUT("/polities/:id", UpdateTimelinePolity(db))
	protected.POST("/places", CreateTimelinePlace(db))
	protected.PUT("/places/:id", UpdateTimelinePlace(db))
	protected.POST("/collections", CreateTimelineCollection(db))
	protected.POST("/collections/:id/tracks", UpsertTimelineCollectionTrack(db))
	protected.POST("/collections/:id/items", UpsertTimelineCollectionItem(db))
	protected.DELETE("/collections/:id/items/:item_id", DeleteTimelineCollectionItem(db))

	// Wiki Revisions, Duplicate Reports, Map Boundary Edits & Admin Actions
	protected.POST("/entities/:kind/:id/revisions/:revision_id/revert", RevertTimelineEntityRevision(db))
	protected.POST("/duplicate-reports", CreateTimelineDuplicateReport(db))
	protected.PUT("/map/features/:id", UpdateTimelineGeoFeature(db))
	protected.POST("/admin/geo-layers/import", AdminImportTimelineGeoLayer(db))
	protected.POST("/admin/merge", MergeTimelineEntities(db))
	protected.PUT("/admin/protection/:kind/:id", SetTimelineProtection(db))

	// Batch Import
	protected.POST("/import/validate", ValidateTimelineImport(db))
	protected.POST("/import/commit", CommitTimelineImport(db))
	protected.GET("/import/batches", ListTimelineImportBatches(db))
	protected.POST("/import/batches/:id/rollback", RollbackTimelineImportBatch(db))
}
