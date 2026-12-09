package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"atoman/internal/model"

	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

type cachedSiteAccessMatrixEntry struct {
	matrix    SiteAccessMatrix
	expiresAt time.Time
}

var (
	siteAccessMatrixCache sync.Map
	siteAccessLoadGroup   singleflight.Group
)

const siteAccessMatrixCacheTTL = 15 * time.Second

func init() {
	model.RegisterSiteSettingChangeHook(InvalidateSiteAccessMatrixCache)
}

func InvalidateSiteAccessMatrixCache() {
	siteAccessMatrixCache.Range(func(key, _ any) bool {
		siteAccessMatrixCache.Delete(key)
		return true
	})
}

const SiteAccessSettingKey = "site.module_access"

const SiteAccessPayloadVersion = 1

const (
	SiteAccessFeedFullTextModeDisabled  = "disabled"
	SiteAccessFeedFullTextModePerSource = "per_source"

	DefaultDebateConclusionMinVotes     = 5
	DefaultDebateConclusionThresholdPct = 75
	DefaultDebateChallengeMinVotes      = 5
	minDebateVotesBound                 = 3
	maxDebateVotesBound                 = 100
	minDebateThresholdPercentBound      = 51
	maxDebateThresholdPercentBound      = 95
)

var ErrInvalidSiteAccessPayload = errors.New("invalid_site_access_payload")
var ErrSiteAccessConflict = errors.New("site_access_conflict")

type SiteAccessMatrix struct {
	Version   int                         `json:"version"`
	Modules   map[string]SiteAccessModule `json:"modules"`
	Settings  SiteAccessSettings          `json:"settings"`
	Revision  int                         `json:"revision,omitempty"`
	UpdatedAt *time.Time                  `json:"updated_at,omitempty"`
}

type SiteAccessModule struct {
	Enabled  *bool           `json:"enabled"`
	Features map[string]bool `json:"features"`
}

type SiteAccessSettings struct {
	Feed   SiteAccessFeedSettings   `json:"feed"`
	Forum  SiteAccessForumSettings  `json:"forum"`
	Debate SiteAccessDebateSettings `json:"debate"`
}

type SiteAccessDebateSettings struct {
	ConclusionMinVotes         int `json:"conclusion_min_votes"`
	ConclusionThresholdPercent int `json:"conclusion_threshold_percent"`
	ChallengeMinVotes          int `json:"challenge_min_votes"`
}

type SiteAccessFeedSettings struct {
	AllowManageSources bool   `json:"allow_manage_sources"`
	AllowAddSource     bool   `json:"allow_add_source"`
	FullTextMode       string `json:"full_text_mode"`
}

type SiteAccessForumSettings struct {
	AllowCategoryRequest bool                                `json:"allow_category_request"`
	ModeratorPermissions SiteAccessForumModeratorPermissions `json:"moderator_permissions"`
}

type SiteAccessForumModeratorPermissions struct {
	ReviewCategoryRequest bool `json:"review_category_request"`
	PinTopic              bool `json:"pin_topic"`
	LockTopic             bool `json:"lock_topic"`
}

type SiteAccessMatrixInput struct {
	Version   int                              `json:"version"`
	Modules   map[string]SiteAccessModuleInput `json:"modules"`
	Settings  *SiteAccessSettingsInput         `json:"settings"`
	Revision  int                              `json:"revision,omitempty"`
	UpdatedAt *time.Time                       `json:"updated_at,omitempty"`
}

type SiteAccessModuleInput struct {
	Enabled  *bool           `json:"enabled"`
	Visible  *bool           `json:"visible"`
	Features map[string]bool `json:"features"`
}

type SiteAccessSettingsInput struct {
	Feed   *SiteAccessFeedSettingsInput   `json:"feed"`
	Forum  *SiteAccessForumSettingsInput  `json:"forum"`
	Debate *SiteAccessDebateSettingsInput `json:"debate"`
}

type SiteAccessDebateSettingsInput struct {
	ConclusionMinVotes         *int `json:"conclusion_min_votes"`
	ConclusionThresholdPercent *int `json:"conclusion_threshold_percent"`
	ChallengeMinVotes          *int `json:"challenge_min_votes"`
}

type SiteAccessFeedSettingsInput struct {
	AllowManageSources *bool   `json:"allow_manage_sources"`
	AllowAddSource     *bool   `json:"allow_add_source"`
	FullTextMode       *string `json:"full_text_mode"`
}

type SiteAccessForumSettingsInput struct {
	AllowCategoryRequest *bool                                     `json:"allow_category_request"`
	ModeratorPermissions *SiteAccessForumModeratorPermissionsInput `json:"moderator_permissions"`
}

type SiteAccessForumModeratorPermissionsInput struct {
	ReviewCategoryRequest *bool `json:"review_category_request"`
	PinTopic              *bool `json:"pin_topic"`
	LockTopic             *bool `json:"lock_topic"`
}

type legacySiteAccessMatrix struct {
	Version  int                               `json:"version"`
	Modules  map[string]legacySiteAccessModule `json:"modules"`
	Revision int                               `json:"revision,omitempty"`
}

type legacySiteAccessModule struct {
	Enabled  *bool           `json:"enabled"`
	Visible  *bool           `json:"visible"`
	Features map[string]bool `json:"features"`
}

type SiteAccessService struct {
	db *gorm.DB
}

func NewSiteAccessService(db *gorm.DB) *SiteAccessService {
	return &SiteAccessService{db: db}
}

func DefaultSiteAccessMatrix() SiteAccessMatrix {
	matrix := SiteAccessMatrix{
		Version: SiteAccessPayloadVersion,
		Modules: map[string]SiteAccessModule{
			"feed":     defaultAccessModule("subscription.manage"),
			"media":    defaultAccessModule(),
			"music":    defaultAccessModule("music.submit", "music.review"),
			"blog":     defaultAccessModule("post.create"),
			"books":    defaultAccessModule("books.submit", "books.review", "books.publish_asset"),
			"movies":   {Enabled: moviesRuntimeEnabled(), Features: map[string]bool{}},
			"oracle":   defaultAccessModule(),
			"forum":    defaultAccessModule("topic.create", "category.request"),
			"debate":   defaultAccessModule("debate.create", "argument.create"),
			"timeline": defaultAccessModule("timeline.edit"),
			"podcast":  defaultAccessModule("podcast.publish"),
			"video":    defaultAccessModule("video.publish"),
		},
		Settings: SiteAccessSettings{
			Feed: SiteAccessFeedSettings{
				AllowManageSources: true,
				AllowAddSource:     true,
				FullTextMode:       SiteAccessFeedFullTextModePerSource,
			},
			Forum: SiteAccessForumSettings{
				AllowCategoryRequest: true,
				ModeratorPermissions: SiteAccessForumModeratorPermissions{
					ReviewCategoryRequest: true,
					PinTopic:              true,
					LockTopic:             true,
				},
			},
			Debate: SiteAccessDebateSettings{
				ConclusionMinVotes:         DefaultDebateConclusionMinVotes,
				ConclusionThresholdPercent: DefaultDebateConclusionThresholdPct,
				ChallengeMinVotes:          DefaultDebateChallengeMinVotes,
			},
		},
	}
	return synchronizeForumCategoryRequest(matrix)
}

func moviesRuntimeEnabled() *bool {
	enabled := os.Getenv("ATOMAN_MOVIES_ENABLED") == "true"
	return &enabled
}

func enforceMoviesRuntimeGate(matrix SiteAccessMatrix) SiteAccessMatrix {
	if !*moviesRuntimeEnabled() {
		module := matrix.Modules["movies"]
		module.Enabled = moviesRuntimeEnabled()
		matrix.Modules["movies"] = module
	}
	return matrix
}

func defaultAccessModule(features ...string) SiteAccessModule {
	featureMap := make(map[string]bool, len(features))
	for _, feature := range features {
		featureMap[feature] = true
	}
	enabled := true
	return SiteAccessModule{Enabled: &enabled, Features: featureMap}
}

func (s *SiteAccessService) Load() (SiteAccessMatrix, error) {
	var cacheKey any
	if sqlDB, err := s.db.DB(); err == nil && sqlDB != nil {
		cacheKey = sqlDB
		if raw, ok := siteAccessMatrixCache.Load(cacheKey); ok {
			entry := raw.(cachedSiteAccessMatrixEntry)
			if time.Now().Before(entry.expiresAt) {
				return entry.matrix, nil
			}
			siteAccessMatrixCache.Delete(cacheKey)
		}
	}

	sfKey := fmt.Sprintf("%p", cacheKey)
	val, err, _ := siteAccessLoadGroup.Do(sfKey, func() (any, error) {
		matrix, err := s.loadUncached()
		if err != nil {
			return SiteAccessMatrix{}, err
		}
		if cacheKey != nil {
			siteAccessMatrixCache.Store(cacheKey, cachedSiteAccessMatrixEntry{
				matrix:    matrix,
				expiresAt: time.Now().Add(siteAccessMatrixCacheTTL),
			})
		}
		return matrix, nil
	})
	if err != nil {
		return DefaultSiteAccessMatrix(), err
	}
	return val.(SiteAccessMatrix), nil
}

func (s *SiteAccessService) loadUncached() (SiteAccessMatrix, error) {
	matrix := DefaultSiteAccessMatrix()

	var setting model.SiteSetting
	if err := s.db.First(&setting, "key = ?", SiteAccessSettingKey).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return matrix, nil
		}
		return matrix, err
	}

	var stored SiteAccessMatrixInput
	if err := json.Unmarshal([]byte(setting.Value), &stored); err == nil {
		loaded, err := mergeStoredSiteAccessInput(matrix, stored)
		if err != nil {
			return matrix, err
		}
		loaded.Revision = setting.Revision
		loaded.UpdatedAt = &setting.UpdatedAt
		return enforceMoviesRuntimeGate(loaded), nil
	}

	var legacy legacySiteAccessMatrix
	if err := json.Unmarshal([]byte(setting.Value), &legacy); err != nil {
		return matrix, err
	}
	loaded := mergeStoredLegacySiteAccess(matrix, legacy)
	loaded.Revision = setting.Revision
	loaded.UpdatedAt = &setting.UpdatedAt
	return enforceMoviesRuntimeGate(loaded), nil
}

func (s *SiteAccessService) Save(matrix SiteAccessMatrix) error {
	input := matrix.ToInput()
	return s.SaveInput(input)
}

func (s *SiteAccessService) SaveInput(input SiteAccessMatrixInput) error {
	if err := validateSiteAccessInput(input); err != nil {
		return err
	}

	base, err := s.Load()
	if err != nil {
		return err
	}

	merged, err := mergeInputSiteAccess(base, input)
	if err != nil {
		return err
	}
	if err := validateSiteAccess(merged); err != nil {
		return err
	}
	merged.Revision = 0
	merged.UpdatedAt = nil

	value, err := json.Marshal(merged)
	if err != nil {
		return err
	}

	if base.Revision > 0 {
		if input.Revision == 0 {
			return ErrSiteAccessConflict
		}
		return s.updateSettingWithRevision(input.Revision, string(value))
	}

	setting := model.SiteSetting{
		Key:         SiteAccessSettingKey,
		Value:       string(value),
		Description: "模块可见性与功能开放配置",
	}
	return s.db.Save(&setting).Error
}

func (s *SiteAccessService) updateSettingWithRevision(revision int, value string) error {
	result := s.db.Model(&model.SiteSetting{}).
		Where("key = ? AND revision = ?", SiteAccessSettingKey, revision).
		Updates(map[string]any{
			"value":       value,
			"description": "模块可见性与功能开放配置",
			"revision":    gorm.Expr("revision + 1"),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrSiteAccessConflict
	}
	model.NotifySiteSettingChanged()
	return nil
}

func (s *SiteAccessService) SaveLegacyPayload(value []byte) error {
	var stored legacySiteAccessMatrix
	if err := json.Unmarshal(value, &stored); err != nil {
		return fmt.Errorf("%w: invalid json", ErrInvalidSiteAccessPayload)
	}
	if stored.Version != 0 && stored.Version != SiteAccessPayloadVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrInvalidSiteAccessPayload, stored.Version)
	}

	base, err := s.Load()
	if err != nil {
		return err
	}

	matrix, err := mergeLegacyInputSiteAccess(base, stored)
	if err != nil {
		return err
	}
	if err := validateSiteAccess(matrix); err != nil {
		return err
	}
	matrix.Revision = 0
	matrix.UpdatedAt = nil

	payload, err := json.Marshal(matrix)
	if err != nil {
		return err
	}

	if base.Revision > 0 {
		if stored.Revision == 0 {
			return ErrSiteAccessConflict
		}
		return s.updateSettingWithRevision(stored.Revision, string(payload))
	}

	setting := model.SiteSetting{
		Key:         SiteAccessSettingKey,
		Value:       string(payload),
		Description: "模块可见性与功能开放配置",
	}
	return s.db.Save(&setting).Error
}

func (s *SiteAccessService) PublicMatrix() (SiteAccessMatrix, error) {
	return s.Load()
}

func (s *SiteAccessService) LoadDebateSettings() SiteAccessDebateSettings {
	defaults := DefaultSiteAccessMatrix().Settings.Debate
	if s == nil || s.db == nil || !model.HasTableCached(s.db, &model.SiteSetting{}) {
		return defaults
	}
	matrix, err := s.Load()
	if err != nil {
		return defaults
	}
	settings := matrix.Settings.Debate
	if settings.ConclusionMinVotes < minDebateVotesBound || settings.ConclusionMinVotes > maxDebateVotesBound {
		settings.ConclusionMinVotes = defaults.ConclusionMinVotes
	}
	if settings.ConclusionThresholdPercent < minDebateThresholdPercentBound || settings.ConclusionThresholdPercent > maxDebateThresholdPercentBound {
		settings.ConclusionThresholdPercent = defaults.ConclusionThresholdPercent
	}
	if settings.ChallengeMinVotes < minDebateVotesBound || settings.ChallengeMinVotes > maxDebateVotesBound {
		settings.ChallengeMinVotes = defaults.ChallengeMinVotes
	}
	return settings
}

func (s *SiteAccessService) IsModuleEnabled(module string) (bool, error) {
	matrix, err := s.Load()
	if err != nil {
		return false, err
	}
	entry, ok := matrix.Modules[module]
	if !ok {
		return false, fmt.Errorf("unknown module %q", module)
	}
	return entry.Enabled != nil && *entry.Enabled, nil
}

func (s *SiteAccessService) IsFeatureEnabled(module string, feature string) (bool, error) {
	matrix, err := s.Load()
	if err != nil {
		return false, err
	}
	entry, ok := matrix.Modules[module]
	if !ok {
		return false, fmt.Errorf("unknown module %q", module)
	}
	if entry.Enabled == nil || !*entry.Enabled {
		return false, nil
	}
	value, ok := entry.Features[feature]
	if !ok {
		return false, fmt.Errorf("unknown feature %q", feature)
	}
	return value, nil
}

func (m SiteAccessMatrix) ToInput() SiteAccessMatrixInput {
	modules := make(map[string]SiteAccessModuleInput, len(m.Modules))
	for key, module := range m.Modules {
		features := cloneFeatureMap(module.Features)
		modules[key] = SiteAccessModuleInput{
			Enabled:  copyBoolPtr(module.Enabled),
			Features: features,
		}
	}

	fullTextMode := m.Settings.Feed.FullTextMode
	allowManageSources := m.Settings.Feed.AllowManageSources
	allowAddSource := m.Settings.Feed.AllowAddSource
	allowCategoryRequest := m.Settings.Forum.AllowCategoryRequest
	reviewCategoryRequest := m.Settings.Forum.ModeratorPermissions.ReviewCategoryRequest
	pinTopic := m.Settings.Forum.ModeratorPermissions.PinTopic
	lockTopic := m.Settings.Forum.ModeratorPermissions.LockTopic
	conclusionMinVotes := m.Settings.Debate.ConclusionMinVotes
	conclusionThresholdPercent := m.Settings.Debate.ConclusionThresholdPercent
	challengeMinVotes := m.Settings.Debate.ChallengeMinVotes

	return SiteAccessMatrixInput{
		Version: m.Version,
		Modules: modules,
		Settings: &SiteAccessSettingsInput{
			Feed: &SiteAccessFeedSettingsInput{
				AllowManageSources: &allowManageSources,
				AllowAddSource:     &allowAddSource,
				FullTextMode:       &fullTextMode,
			},
			Forum: &SiteAccessForumSettingsInput{
				AllowCategoryRequest: &allowCategoryRequest,
				ModeratorPermissions: &SiteAccessForumModeratorPermissionsInput{
					ReviewCategoryRequest: &reviewCategoryRequest,
					PinTopic:              &pinTopic,
					LockTopic:             &lockTopic,
				},
			},
			Debate: &SiteAccessDebateSettingsInput{
				ConclusionMinVotes:         &conclusionMinVotes,
				ConclusionThresholdPercent: &conclusionThresholdPercent,
				ChallengeMinVotes:          &challengeMinVotes,
			},
		},
		Revision:  m.Revision,
		UpdatedAt: m.UpdatedAt,
	}
}

func mergeStoredLegacySiteAccess(defaults SiteAccessMatrix, stored legacySiteAccessMatrix) SiteAccessMatrix {
	defaults.Version = SiteAccessPayloadVersion
	if stored.Modules == nil {
		return synchronizeForumCategoryRequest(defaults)
	}

	for module, storedModule := range stored.Modules {
		current, ok := defaults.Modules[module]
		if !ok {
			continue
		}
		if storedModule.Enabled != nil {
			current.Enabled = boolPtr(*storedModule.Enabled)
		} else if storedModule.Visible != nil {
			current.Enabled = boolPtr(*storedModule.Visible)
		}
		if current.Features == nil {
			current.Features = map[string]bool{}
		}
		for feature, enabled := range storedModule.Features {
			if _, ok := current.Features[feature]; !ok {
				continue
			}
			current.Features[feature] = enabled
		}
		defaults.Modules[module] = current
	}

	return synchronizeForumCategoryRequest(defaults)
}

func mergeStoredSiteAccessInput(defaults SiteAccessMatrix, stored SiteAccessMatrixInput) (SiteAccessMatrix, error) {
	defaults.Version = SiteAccessPayloadVersion

	for module, storedModule := range stored.Modules {
		current, ok := defaults.Modules[module]
		if !ok {
			continue
		}
		if storedModule.Enabled != nil {
			current.Enabled = boolPtr(*storedModule.Enabled)
		} else if storedModule.Visible != nil {
			current.Enabled = boolPtr(*storedModule.Visible)
		}
		if current.Features == nil {
			current.Features = map[string]bool{}
		}
		for feature, enabled := range storedModule.Features {
			if _, ok := current.Features[feature]; !ok {
				continue
			}
			current.Features[feature] = enabled
		}
		defaults.Modules[module] = current
	}

	if stored.Settings != nil {
		if err := applySettingsInput(&defaults, stored.Settings); err != nil {
			return defaults, err
		}
	}
	if stored.Settings != nil && stored.Settings.Forum != nil && stored.Settings.Forum.AllowCategoryRequest != nil {
		forum := defaults.Modules["forum"]
		if forum.Features == nil {
			forum.Features = map[string]bool{}
		}
		forum.Features["category.request"] = *stored.Settings.Forum.AllowCategoryRequest
		defaults.Modules["forum"] = forum
	}

	return synchronizeForumCategoryRequest(defaults), nil
}

func mergeInputSiteAccess(base SiteAccessMatrix, incoming SiteAccessMatrixInput) (SiteAccessMatrix, error) {
	base.Version = SiteAccessPayloadVersion
	if incoming.Version != 0 && incoming.Version != SiteAccessPayloadVersion {
		return base, fmt.Errorf("%w: unsupported version %d", ErrInvalidSiteAccessPayload, incoming.Version)
	}

	defaults := DefaultSiteAccessMatrix()
	for module, incomingModule := range incoming.Modules {
		defaultEntry, ok := defaults.Modules[module]
		if !ok {
			return base, fmt.Errorf("%w: unknown module %q", ErrInvalidSiteAccessPayload, module)
		}
		current := base.Modules[module]
		if incomingModule.Enabled != nil {
			current.Enabled = boolPtr(*incomingModule.Enabled)
		} else if incomingModule.Visible != nil {
			current.Enabled = boolPtr(*incomingModule.Visible)
		}
		if current.Features == nil {
			current.Features = map[string]bool{}
		}
		for feature, enabled := range incomingModule.Features {
			if _, ok := defaultEntry.Features[feature]; !ok {
				return base, fmt.Errorf("%w: unknown feature %q", ErrInvalidSiteAccessPayload, feature)
			}
			current.Features[feature] = enabled
		}
		base.Modules[module] = current
	}

	if incoming.Settings != nil {
		if err := applySettingsInput(&base, incoming.Settings); err != nil {
			return base, err
		}
	}
	if incoming.Settings != nil && incoming.Settings.Forum != nil && incoming.Settings.Forum.AllowCategoryRequest != nil {
		forum := base.Modules["forum"]
		if forum.Features == nil {
			forum.Features = map[string]bool{}
		}
		forum.Features["category.request"] = *incoming.Settings.Forum.AllowCategoryRequest
		base.Modules["forum"] = forum
	}

	return synchronizeForumCategoryRequest(base), nil
}

func mergeLegacyInputSiteAccess(base SiteAccessMatrix, incoming legacySiteAccessMatrix) (SiteAccessMatrix, error) {
	base.Version = SiteAccessPayloadVersion
	if incoming.Modules == nil {
		return base, nil
	}

	defaults := DefaultSiteAccessMatrix()
	for module, incomingModule := range incoming.Modules {
		defaultEntry, ok := defaults.Modules[module]
		if !ok {
			return base, fmt.Errorf("%w: unknown module %q", ErrInvalidSiteAccessPayload, module)
		}
		current := base.Modules[module]
		if incomingModule.Enabled != nil {
			current.Enabled = boolPtr(*incomingModule.Enabled)
		} else if incomingModule.Visible != nil {
			current.Enabled = boolPtr(*incomingModule.Visible)
		}
		if current.Features == nil {
			current.Features = map[string]bool{}
		}
		for feature, enabled := range incomingModule.Features {
			if _, ok := defaultEntry.Features[feature]; !ok {
				return base, fmt.Errorf("%w: unknown feature %q", ErrInvalidSiteAccessPayload, feature)
			}
			current.Features[feature] = enabled
		}
		base.Modules[module] = current
	}

	return synchronizeForumCategoryRequest(base), nil
}

func applySettingsInput(base *SiteAccessMatrix, input *SiteAccessSettingsInput) error {
	if input == nil {
		return nil
	}

	if input.Feed != nil {
		if input.Feed.AllowManageSources != nil {
			base.Settings.Feed.AllowManageSources = *input.Feed.AllowManageSources
		}
		if input.Feed.AllowAddSource != nil {
			base.Settings.Feed.AllowAddSource = *input.Feed.AllowAddSource
		}
		if input.Feed.FullTextMode != nil {
			base.Settings.Feed.FullTextMode = *input.Feed.FullTextMode
		}
	}

	if input.Forum != nil {
		if input.Forum.AllowCategoryRequest != nil {
			base.Settings.Forum.AllowCategoryRequest = *input.Forum.AllowCategoryRequest
		}
		if input.Forum.ModeratorPermissions != nil {
			if input.Forum.ModeratorPermissions.ReviewCategoryRequest != nil {
				base.Settings.Forum.ModeratorPermissions.ReviewCategoryRequest = *input.Forum.ModeratorPermissions.ReviewCategoryRequest
			}
			if input.Forum.ModeratorPermissions.PinTopic != nil {
				base.Settings.Forum.ModeratorPermissions.PinTopic = *input.Forum.ModeratorPermissions.PinTopic
			}
			if input.Forum.ModeratorPermissions.LockTopic != nil {
				base.Settings.Forum.ModeratorPermissions.LockTopic = *input.Forum.ModeratorPermissions.LockTopic
			}
		}
	}

	if input.Debate != nil {
		if input.Debate.ConclusionMinVotes != nil {
			base.Settings.Debate.ConclusionMinVotes = *input.Debate.ConclusionMinVotes
		}
		if input.Debate.ConclusionThresholdPercent != nil {
			base.Settings.Debate.ConclusionThresholdPercent = *input.Debate.ConclusionThresholdPercent
		}
		if input.Debate.ChallengeMinVotes != nil {
			base.Settings.Debate.ChallengeMinVotes = *input.Debate.ChallengeMinVotes
		}
	}

	return nil
}

func synchronizeForumCategoryRequest(matrix SiteAccessMatrix) SiteAccessMatrix {
	forum, ok := matrix.Modules["forum"]
	if !ok {
		return matrix
	}
	if forum.Features == nil {
		forum.Features = map[string]bool{}
	}

	if value, ok := forum.Features["category.request"]; ok {
		matrix.Settings.Forum.AllowCategoryRequest = value
	} else {
		forum.Features["category.request"] = matrix.Settings.Forum.AllowCategoryRequest
	}
	forum.Features["category.request"] = matrix.Settings.Forum.AllowCategoryRequest
	matrix.Modules["forum"] = forum
	return matrix
}

func cloneFeatureMap(input map[string]bool) map[string]bool {
	if input == nil {
		return map[string]bool{}
	}
	out := make(map[string]bool, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

func copyBoolPtr(value *bool) *bool {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

func boolPtr(value bool) *bool {
	return &value
}

func validateSiteAccessInput(input SiteAccessMatrixInput) error {
	if input.Version != 0 && input.Version != SiteAccessPayloadVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrInvalidSiteAccessPayload, input.Version)
	}

	defaults := DefaultSiteAccessMatrix()
	for module, entry := range input.Modules {
		defaultEntry, ok := defaults.Modules[module]
		if !ok {
			return fmt.Errorf("%w: unknown module %q", ErrInvalidSiteAccessPayload, module)
		}
		for feature := range entry.Features {
			if _, ok := defaultEntry.Features[feature]; !ok {
				return fmt.Errorf("%w: unknown feature %q", ErrInvalidSiteAccessPayload, feature)
			}
		}
	}
	return validateSettingsInput(input.Settings)
}

func validateSettingsInput(input *SiteAccessSettingsInput) error {
	if input == nil {
		return nil
	}
	if input.Feed != nil && input.Feed.FullTextMode != nil {
		switch *input.Feed.FullTextMode {
		case SiteAccessFeedFullTextModeDisabled, SiteAccessFeedFullTextModePerSource:
		default:
			return fmt.Errorf("%w: invalid feed full_text_mode %q", ErrInvalidSiteAccessPayload, *input.Feed.FullTextMode)
		}
	}
	if input.Debate != nil {
		if input.Debate.ConclusionMinVotes != nil && (*input.Debate.ConclusionMinVotes < minDebateVotesBound || *input.Debate.ConclusionMinVotes > maxDebateVotesBound) {
			return fmt.Errorf("%w: invalid debate conclusion_min_votes %d", ErrInvalidSiteAccessPayload, *input.Debate.ConclusionMinVotes)
		}
		if input.Debate.ConclusionThresholdPercent != nil && (*input.Debate.ConclusionThresholdPercent < minDebateThresholdPercentBound || *input.Debate.ConclusionThresholdPercent > maxDebateThresholdPercentBound) {
			return fmt.Errorf("%w: invalid debate conclusion_threshold_percent %d", ErrInvalidSiteAccessPayload, *input.Debate.ConclusionThresholdPercent)
		}
		if input.Debate.ChallengeMinVotes != nil && (*input.Debate.ChallengeMinVotes < minDebateVotesBound || *input.Debate.ChallengeMinVotes > maxDebateVotesBound) {
			return fmt.Errorf("%w: invalid debate challenge_min_votes %d", ErrInvalidSiteAccessPayload, *input.Debate.ChallengeMinVotes)
		}
	}
	return nil
}

func validateSiteAccess(matrix SiteAccessMatrix) error {
	if matrix.Version != SiteAccessPayloadVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrInvalidSiteAccessPayload, matrix.Version)
	}

	defaults := DefaultSiteAccessMatrix()
	for module, entry := range matrix.Modules {
		defaultEntry, ok := defaults.Modules[module]
		if !ok {
			return fmt.Errorf("%w: unknown module %q", ErrInvalidSiteAccessPayload, module)
		}
		for feature := range entry.Features {
			if _, ok := defaultEntry.Features[feature]; !ok {
				return fmt.Errorf("%w: unknown feature %q", ErrInvalidSiteAccessPayload, feature)
			}
		}
	}

	if matrix.Settings.Feed.FullTextMode != SiteAccessFeedFullTextModeDisabled &&
		matrix.Settings.Feed.FullTextMode != SiteAccessFeedFullTextModePerSource {
		return fmt.Errorf("%w: invalid feed full_text_mode %q", ErrInvalidSiteAccessPayload, matrix.Settings.Feed.FullTextMode)
	}
	if matrix.Settings.Debate.ConclusionMinVotes < minDebateVotesBound || matrix.Settings.Debate.ConclusionMinVotes > maxDebateVotesBound {
		return fmt.Errorf("%w: invalid debate conclusion_min_votes %d", ErrInvalidSiteAccessPayload, matrix.Settings.Debate.ConclusionMinVotes)
	}
	if matrix.Settings.Debate.ConclusionThresholdPercent < minDebateThresholdPercentBound || matrix.Settings.Debate.ConclusionThresholdPercent > maxDebateThresholdPercentBound {
		return fmt.Errorf("%w: invalid debate conclusion_threshold_percent %d", ErrInvalidSiteAccessPayload, matrix.Settings.Debate.ConclusionThresholdPercent)
	}
	if matrix.Settings.Debate.ChallengeMinVotes < minDebateVotesBound || matrix.Settings.Debate.ChallengeMinVotes > maxDebateVotesBound {
		return fmt.Errorf("%w: invalid debate challenge_min_votes %d", ErrInvalidSiteAccessPayload, matrix.Settings.Debate.ChallengeMinVotes)
	}

	return nil
}
