package reference

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/searchlimit"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Service struct {
	db       *gorm.DB
	registry *Registry
}

// Keep per-request search fan-out bounded; concurrent HTTP requests multiply this number against the DB pool.
const referenceSearchWorkerCount = 2

func referenceSearchWorkerLimit(typeCount int) int {
	if typeCount < referenceSearchWorkerCount {
		return typeCount
	}
	return referenceSearchWorkerCount
}

func NewService(db *gorm.DB) *Service {
	return &Service{db: db, registry: NewRegistry(db)}
}

func (s *Service) Search(viewer Viewer, targetType, query string, limit int) ([]Target, error) {
	targetType = strings.TrimSpace(targetType)
	if targetType != TargetTypeUser && !IsSupportedResourceType(targetType) {
		return nil, apperr.BadRequest("reference.unsupported_type", "Unsupported reference type")
	}
	return s.registry.Search(viewer, targetType, query, limit)
}

func (s *Service) SearchMany(ctx context.Context, viewer Viewer, targetTypes []string, query string, limit int) ([]Target, error) {
	if len(targetTypes) == 0 {
		return nil, apperr.BadRequest("reference.unsupported_type", "Unsupported reference type")
	}
	uniqueTypes := make([]string, 0, len(targetTypes))
	seen := make(map[string]struct{}, len(targetTypes))
	for _, targetType := range targetTypes {
		targetType = strings.TrimSpace(targetType)
		if targetType != TargetTypeUser && !IsSupportedResourceType(targetType) {
			return nil, apperr.BadRequest("reference.unsupported_type", "Unsupported reference type")
		}
		if _, exists := seen[targetType]; exists {
			continue
		}
		seen[targetType] = struct{}{}
		uniqueTypes = append(uniqueTypes, targetType)
	}

	startedAt := time.Now()
	itemsByType := make([][]Target, len(uniqueTypes))
	registry := NewRegistry(s.db.WithContext(ctx))
	jobs := make(chan int)
	workerCount := referenceSearchWorkerLimit(len(uniqueTypes))
	var workers sync.WaitGroup
	var firstErr error
	var successfulTypes int
	var errMu sync.Mutex
	for worker := 0; worker < workerCount; worker++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range jobs {
				if err := ctx.Err(); err != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					errMu.Unlock()
					continue
				}
				if err := searchlimit.Acquire(ctx); err != nil {
					continue
				}
				typeStartedAt := time.Now()
				matches, err := registry.Search(viewer, uniqueTypes[index], query, limit)
				searchlimit.Release()
				typeDuration := time.Since(typeStartedAt)
				if err != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("reference search type %q: %w", uniqueTypes[index], err)
					}
					errMu.Unlock()
					log.Printf("reference_search_type type=%q duration_ms=%d results=0 failed=true", uniqueTypes[index], typeDuration.Milliseconds())
					log.Printf("reference search type %q failed: %v", uniqueTypes[index], err)
					continue
				}
				itemsByType[index] = matches
				errMu.Lock()
				successfulTypes++
				errMu.Unlock()
				log.Printf("reference_search_type type=%q duration_ms=%d results=%d failed=false", uniqueTypes[index], typeDuration.Milliseconds(), len(matches))
			}
		}()
	}
	for index := range uniqueTypes {
		select {
		case jobs <- index:
		case <-ctx.Done():
			close(jobs)
			workers.Wait()
			return nil, ctx.Err()
		}
	}
	close(jobs)
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	errMu.Lock()
	err := firstErr
	successes := successfulTypes
	errMu.Unlock()
	if successes == 0 && err != nil {
		return nil, err
	}

	items := make([]Target, 0)
	for _, matches := range itemsByType {
		items = append(items, matches...)
	}
	log.Printf("reference_search total_duration_ms=%d types=%d successful_types=%d result_count=%d query_length=%d", time.Since(startedAt).Milliseconds(), len(uniqueTypes), successes, len(items), len([]rune(strings.TrimSpace(query))))
	return items, nil
}

func (s *Service) ResolvePreview(viewer Viewer, content string) ([]ResolvedReference, error) {
	parsed := ParseLenient(content)
	result := make([]ResolvedReference, 0, len(parsed))
	for _, item := range parsed {
		resolved := ResolvedReference{Kind: item.Kind, TargetType: item.TargetType, Start: item.Start, End: item.End}
		var target Target
		var err error
		if item.Kind == KindUser {
			target, err = s.registry.ResolveUsername(viewer, item.Identifier)
		} else {
			resolved.TargetID, _ = uuid.Parse(item.Identifier)
			target, err = s.registry.Resolve(viewer, item.TargetType, resolved.TargetID)
		}
		if err != nil {
			if errors.Is(err, ErrTargetUnavailable) {
				if item.Kind == KindUser {
					resolved.Status = StatusDeleted
				} else {
					resolved.Status = s.registry.classifyUnavailable(item.TargetType, resolved.TargetID)
				}
				result = append(result, resolved)
				continue
			}
			return nil, err
		}
		resolved.TargetID = target.ID
		assignTargetMetadata(&resolved, target)
		result = append(result, resolved)
	}
	return result, nil
}

func (s *Service) ReplacePublished(tx *gorm.DB, source Source, fields []Field) ([]ResolvedReference, error) {
	if source.ID == uuid.Nil || source.ActorID == uuid.Nil || strings.TrimSpace(source.Type) == "" {
		return nil, apperr.BadRequest("reference.invalid_source", "Invalid reference source")
	}
	registry := NewRegistry(tx)
	resourceViewer := Viewer{UserID: source.ActorID}
	if source.Audience == AudiencePublic {
		resourceViewer = Viewer{}
	}

	rows := make([]model.ContentReference, 0)
	resolvedItems := make([]ResolvedReference, 0)
	for _, field := range fields {
		if strings.TrimSpace(field.Name) == "" {
			return nil, apperr.BadRequest("reference.invalid_source", "Reference field is required")
		}
		parsed, err := Parse(field.Content)
		if err != nil {
			return nil, apperr.BadRequest("reference.invalid_syntax", "Reference syntax is invalid")
		}
		for _, item := range parsed {
			target, targetID, err := resolveStrictTarget(registry, resourceViewer, item)
			if err != nil {
				if errors.Is(err, ErrTargetUnavailable) {
					return nil, apperr.BadRequest("reference.invalid_target", "Reference is unavailable")
				}
				return nil, err
			}
			row := model.ContentReference{
				SourceType: source.Type, SourceID: source.ID, SourceField: field.Name,
				TargetType: item.TargetType, TargetID: targetID,
				StartOffset: item.Start, EndOffset: item.End,
			}
			if item.Kind != KindUser {
				ApplySnapshot(&row, target)
			}
			rows = append(rows, row)
			resolvedItems = append(resolvedItems, resolvedFromParsed(item, target, field.Name))
		}
	}

	var oldRows []model.ContentReference
	if err := tx.Where("source_type = ? AND source_id = ?", source.Type, source.ID).Find(&oldRows).Error; err != nil {
		return nil, err
	}
	oldMentionTargets := userTargetSet(oldRows)
	if err := tx.Unscoped().Where("source_type = ? AND source_id = ?", source.Type, source.ID).Delete(&model.ContentReference{}).Error; err != nil {
		return nil, fmt.Errorf("replace content references: %w", err)
	}
	if len(rows) > 0 {
		if err := tx.Create(&rows).Error; err != nil {
			return nil, fmt.Errorf("create content references: %w", err)
		}
	}
	if err := notifyNewMentions(tx, source, rows, oldMentionTargets); err != nil {
		return nil, err
	}
	return resolvedItems, nil
}

func (s *Service) RemoveSource(tx *gorm.DB, sourceType string, sourceID uuid.UUID) error {
	return tx.Unscoped().Where("source_type = ? AND source_id = ?", sourceType, sourceID).Delete(&model.ContentReference{}).Error
}

func (s *Service) BackfillAvailable(tx *gorm.DB, source Source, fields []Field) error {
	registry := NewRegistry(tx)
	viewer := Viewer{UserID: source.ActorID}
	if source.Audience == AudiencePublic {
		viewer = Viewer{}
	}
	rows := make([]model.ContentReference, 0)
	for _, field := range fields {
		for _, item := range ParseLenient(field.Content) {
			target, targetID, err := resolveStrictTarget(registry, viewer, item)
			if errors.Is(err, ErrTargetUnavailable) {
				continue
			}
			if err != nil {
				return err
			}
			row := model.ContentReference{
				SourceType: source.Type, SourceID: source.ID, SourceField: field.Name,
				TargetType: item.TargetType, TargetID: targetID,
				StartOffset: item.Start, EndOffset: item.End,
			}
			if item.Kind != KindUser {
				ApplySnapshot(&row, target)
			}
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
}

func (s *Service) ResolveStoredRows(db *gorm.DB, viewer Viewer, rows []model.ContentReference) (map[uuid.UUID][]ResolvedReference, error) {
	if len(rows) == 0 {
		return map[uuid.UUID][]ResolvedReference{}, nil
	}
	registry := NewRegistry(db)
	result := make(map[uuid.UUID][]ResolvedReference)
	for _, row := range rows {
		kind := KindResource
		var target Target
		var err error
		if row.TargetType == TargetTypeUser {
			kind = KindUser
			target, err = registry.ResolveUserID(viewer, row.TargetID)
		} else {
			target, err = registry.Resolve(viewer, row.TargetType, row.TargetID)
		}
		item := ResolvedReference{
			Kind: kind, TargetType: row.TargetType, TargetID: row.TargetID,
			Field: row.SourceField, Start: row.StartOffset, End: row.EndOffset,
		}
		if err != nil {
			if errors.Is(err, ErrTargetUnavailable) {
				registry.unavailableItem(&item, row)
				result[row.SourceID] = append(result[row.SourceID], item)
				continue
			}
			return nil, err
		}
		assignTargetMetadata(&item, target)
		result[row.SourceID] = append(result[row.SourceID], item)
	}
	return result, nil
}

func resolveStrictTarget(registry *Registry, viewer Viewer, item ParsedReference) (Target, uuid.UUID, error) {
	if item.Kind == KindUser {
		target, err := registry.ResolveUsername(Viewer{}, item.Identifier)
		return target, target.ID, err
	}
	id, err := uuid.Parse(item.Identifier)
	if err != nil {
		return Target{}, uuid.Nil, ErrTargetUnavailable
	}
	target, err := registry.Resolve(viewer, item.TargetType, id)
	return target, id, err
}

func assignTargetMetadata(dst *ResolvedReference, target Target) {
	dst.Label = target.Label
	dst.Subtitle = target.Subtitle
	dst.Excerpt = target.Excerpt
	dst.SourceName = target.SourceName
	dst.PublishedAt = target.PublishedAt
	dst.Module = target.Module
	dst.Path = target.Path
	dst.Available = true
	dst.Status = StatusOK
}

func resolvedFromParsed(item ParsedReference, target Target, field string) ResolvedReference {
	resolved := ResolvedReference{
		Kind: item.Kind, TargetType: item.TargetType, TargetID: target.ID,
		Field: field, Start: item.Start, End: item.End,
	}
	assignTargetMetadata(&resolved, target)
	return resolved
}

func userTargetSet(rows []model.ContentReference) map[uuid.UUID]struct{} {
	result := make(map[uuid.UUID]struct{})
	for _, row := range rows {
		if row.TargetType == TargetTypeUser {
			result[row.TargetID] = struct{}{}
		}
	}
	return result
}

func notifyNewMentions(tx *gorm.DB, source Source, rows []model.ContentReference, oldTargets map[uuid.UUID]struct{}) error {
	if source.SuppressMentionNotifications {
		return nil
	}
	seen := map[uuid.UUID]struct{}{source.ActorID: {}}
	notificationType := source.MentionNotificationType
	if notificationType == "" {
		notificationType = "content_mention"
	}
	notificationSourceType := source.NotificationSourceType
	if notificationSourceType == "" {
		notificationSourceType = "content_reference_" + source.Type
	}
	for _, row := range rows {
		if row.TargetType != TargetTypeUser {
			continue
		}
		if _, exists := oldTargets[row.TargetID]; exists {
			continue
		}
		if _, exists := seen[row.TargetID]; exists {
			continue
		}
		seen[row.TargetID] = struct{}{}
		meta := model.NotificationMeta{"source_type": source.Type, "source_id": source.ID.String()}
		for key, value := range source.Meta {
			meta[key] = value
		}
		notification := model.Notification{
			RecipientID: row.TargetID, ActorID: &source.ActorID, Type: notificationType,
			SourceType: notificationSourceType, SourceID: source.ID, Meta: meta,
		}
		notification.ID = uuid.New()
		result := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "recipient_id"}, {Name: "source_type"}, {Name: "source_id"}},
			TargetWhere: clause.Where{Exprs: []clause.Expression{
				clause.Expr{SQL: "aggregation_key = '' AND deleted_at IS NULL"},
			}},
			DoNothing: true,
		}).Create(&notification)
		if result.Error != nil {
			var count int64
			if err := tx.Model(&model.Notification{}).Where("recipient_id = ? AND source_type = ? AND source_id = ? AND aggregation_key = ''", row.TargetID, notificationSourceType, source.ID).Count(&count).Error; err == nil && count > 0 {
				continue
			}
			if err := tx.Create(&notification).Error; err != nil {
				return fmt.Errorf("create mention notification: %w", result.Error)
			}
		}
	}
	return nil
}
