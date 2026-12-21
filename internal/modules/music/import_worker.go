package music

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"atoman/internal/model"
	"atoman/internal/musicmedia"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	importWorkerRetryBase       = time.Minute
	importWorkerRetryMax        = time.Hour
	importWorkerRetention       = 30 * 24 * time.Hour
	durationBackfillBatchSize   = 5
	durationBackfillRetryWindow = 24 * time.Hour
)

// MusicImportObjectStore is the narrow storage contract required by the worker.
type MusicImportObjectStore interface {
	DeleteObject(key string) error
	AbortMultipartUpload(key, uploadID string) error
}

// ImportProcessor owns media extraction and analysis. It is intentionally separate
// from queue mechanics so the worker can be deployed before media tooling exists.
type ImportProcessor interface {
	Process(context.Context, model.AlbumImportJob, func() error) error
}

type importNeedsAttentionError struct {
	message string
}

func (e *importNeedsAttentionError) Error() string {
	if e == nil || strings.TrimSpace(e.message) == "" {
		return "music import needs attention"
	}
	return e.message
}

type ImportWorker struct {
	db                   *gorm.DB
	store                MusicImportObjectStore
	workerID             string
	now                  func() time.Time
	heartbeatInterval    time.Duration
	leaseTimeout         time.Duration
	beforeCleanupSession func(uuid.UUID)
	completionFinalizer  func(context.Context, uuid.UUID) error
	mediaService         *Service
	durationProber       func(context.Context, string) (int, error)
}

func NewImportWorker(db *gorm.DB, store MusicImportObjectStore, workerID string) *ImportWorker {
	return &ImportWorker{db: db, store: store, workerID: strings.TrimSpace(workerID), now: func() time.Time { return time.Now().UTC() }, heartbeatInterval: 30 * time.Second, leaseTimeout: 5 * time.Minute, durationProber: musicmedia.ProbeDuration}
}

func (w *ImportWorker) WithDurationProber(prober func(context.Context, string) (int, error)) *ImportWorker {
	w.durationProber = prober
	return w
}

func (w *ImportWorker) WithCompletionFinalizer(finalizer func(context.Context, uuid.UUID) error) *ImportWorker {
	w.completionFinalizer = finalizer
	return w
}

func (w *ImportWorker) WithMediaService(service *Service) *ImportWorker {
	w.mediaService = service
	return w
}

// FinalizeSubmittedReady retries deferred commits that were left ready after
// processing completed or a previous finalization attempt failed.
func (w *ImportWorker) FinalizeSubmittedReady(ctx context.Context) (int, error) {
	if w.db == nil {
		return 0, errors.New("music import worker database is required")
	}
	if w.completionFinalizer == nil {
		return 0, nil
	}

	var sessions []model.AlbumImportSession
	if err := w.db.WithContext(ctx).
		Select("id").
		Where("status = ? AND payload_json LIKE ?", AlbumImportStatusReady, `%"commit_request"%`).
		Order("updated_at ASC").
		Limit(50).
		Find(&sessions).Error; err != nil {
		return 0, err
	}

	finalized := 0
	var finalizationErr error
	for _, session := range sessions {
		if err := w.completionFinalizer(ctx, session.ID); err != nil {
			finalizationErr = errors.Join(finalizationErr, fmt.Errorf("finalize album import %s: %w", session.ID, err))
			continue
		}
		finalized++
	}
	return finalized, finalizationErr
}

func (w *ImportWorker) Claim(ctx context.Context) (model.AlbumImportJob, bool, error) {
	if w.db == nil {
		return model.AlbumImportJob{}, false, errors.New("music import worker database is required")
	}
	if w.workerID == "" {
		return model.AlbumImportJob{}, false, errors.New("music import worker id is required")
	}
	now := w.now()
	if err := w.recoverExpiredLeases(ctx, now); err != nil {
		return model.AlbumImportJob{}, false, err
	}
	var candidates []model.AlbumImportJob
	err := w.db.WithContext(ctx).Where("status = ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?)", AlbumImportJobStatusQueued, now).Order("created_at ASC").Limit(16).Find(&candidates).Error
	if err != nil {
		return model.AlbumImportJob{}, false, err
	}
	for _, candidate := range candidates {
		leaseToken := uuid.NewString()
		// The correlated session clause keeps canceled and terminal imports out of the queue.
		result := w.db.WithContext(ctx).Model(&model.AlbumImportJob{}).Where("id = ? AND status = ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?) AND EXISTS (SELECT 1 FROM music_album_import_sessions s WHERE s.id = music_album_import_jobs.import_id AND s.status IN ?)", candidate.ID, AlbumImportJobStatusQueued, now, []string{AlbumImportStatusQueued, AlbumImportStatusExtracting, AlbumImportStatusAnalyzing, AlbumImportStatusTranscoding}).Updates(map[string]any{
			"status": AlbumImportJobStatusRunning, "stage": AlbumImportStageExtracting, "locked_by": w.workerID, "lease_token": leaseToken, "locked_at": now, "heartbeat_at": now, "started_at": now, "attempts": gorm.Expr("attempts + 1"), "next_attempt_at": nil,
		})
		if result.Error != nil {
			return model.AlbumImportJob{}, false, result.Error
		}
		if result.RowsAffected == 0 {
			continue
		}
		var claimed model.AlbumImportJob
		if err := w.db.WithContext(ctx).First(&claimed, "id = ?", candidate.ID).Error; err != nil {
			return model.AlbumImportJob{}, false, err
		}
		logMusicImportEvent("claimed", claimed, w.workerID, "", musicImportEventQueueWait(now.Sub(claimed.CreatedAt)))
		return claimed, true, nil
	}
	return model.AlbumImportJob{}, false, nil
}

func (w *ImportWorker) recoverExpiredLeases(ctx context.Context, now time.Time) error {
	timeout := w.leaseTimeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	cutoff := now.Add(-timeout)
	var jobs []model.AlbumImportJob
	if err := w.db.WithContext(ctx).Where("status = ? AND ((heartbeat_at IS NOT NULL AND heartbeat_at <= ?) OR (heartbeat_at IS NULL AND locked_at <= ?))", AlbumImportJobStatusRunning, cutoff, cutoff).Find(&jobs).Error; err != nil {
		return err
	}
	for _, candidate := range jobs {
		event := ""
		var recovered model.AlbumImportJob
		if err := w.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var job model.AlbumImportJob
			if err := tx.First(&job, "id = ?", candidate.ID).Error; err != nil {
				return err
			}
			if job.Status != AlbumImportJobStatusRunning || (!leaseExpired(job, cutoff)) {
				return nil
			}
			var session model.AlbumImportSession
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND status IN ?", job.ImportID, activeImportSessionStatuses).First(&session).Error; err != nil {
				return nil
			}
			if job.Attempts >= job.MaxAttempts {
				expires := now.Add(importWorkerRetention)
				result := tx.Model(&model.AlbumImportJob{}).Where("id = ? AND status = ? AND ((heartbeat_at IS NOT NULL AND heartbeat_at <= ?) OR (heartbeat_at IS NULL AND locked_at <= ?))", job.ID, AlbumImportJobStatusRunning, cutoff, cutoff).Updates(map[string]any{"status": AlbumImportJobStatusFailed, "stage": AlbumImportStageFailed, "last_error": "worker lease expired", "locked_by": "", "lease_token": "", "locked_at": nil, "heartbeat_at": nil, "finished_at": now})
				if result.Error != nil || result.RowsAffected == 0 {
					return result.Error
				}
				if err := tx.Model(&model.AlbumImportSession{}).Where("id = ? AND status IN ?", session.ID, activeImportSessionStatuses).Updates(map[string]any{"status": AlbumImportStatusNeedsAttention, "stage": AlbumImportStageFailed, "error_message": "worker lease expired", "expires_at": expires}).Error; err != nil {
					return err
				}
				event, recovered = "lease_failed", job
				return nil
			}
			result := tx.Model(&model.AlbumImportJob{}).Where("id = ? AND status = ? AND ((heartbeat_at IS NOT NULL AND heartbeat_at <= ?) OR (heartbeat_at IS NULL AND locked_at <= ?))", job.ID, AlbumImportJobStatusRunning, cutoff, cutoff).Updates(map[string]any{"status": AlbumImportJobStatusQueued, "stage": AlbumImportStageQueued, "locked_by": "", "lease_token": "", "locked_at": nil, "heartbeat_at": nil, "next_attempt_at": now})
			if result.Error != nil || result.RowsAffected == 0 {
				return result.Error
			}
			event, recovered = "lease_requeued", job
			return nil
		}); err != nil {
			return err
		}
		if event != "" {
			leaseAt := recovered.LockedAt
			if recovered.HeartbeatAt != nil {
				leaseAt = recovered.HeartbeatAt
			}
			leaseAge := time.Duration(0)
			if leaseAt != nil {
				leaseAge = now.Sub(*leaseAt)
			}
			logMusicImportEvent(event, recovered, w.workerID, "worker lease expired", musicImportEventLeaseAge(leaseAge))
		}
	}
	return nil
}

func leaseExpired(job model.AlbumImportJob, cutoff time.Time) bool {
	if job.HeartbeatAt != nil {
		return !job.HeartbeatAt.After(cutoff)
	}
	return job.LockedAt != nil && !job.LockedAt.After(cutoff)
}

func (w *ImportWorker) Heartbeat(ctx context.Context, jobID uuid.UUID, leaseToken string) error {
	if leaseToken == "" {
		return errors.New("music import job lease token is required")
	}
	now := w.now()
	result := w.db.WithContext(ctx).Model(&model.AlbumImportJob{}).Where("id = ? AND status = ? AND locked_by = ? AND lease_token = ?", jobID, AlbumImportJobStatusRunning, w.workerID, leaseToken).Update("heartbeat_at", now)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errors.New("music import job is not held by this worker")
	}
	return nil
}

func (w *ImportWorker) Complete(ctx context.Context, jobID uuid.UUID, leaseToken string) error {
	if leaseToken == "" {
		return errors.New("music import job lease token is required")
	}
	now := w.now()
	var completed model.AlbumImportJob
	err := w.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var job model.AlbumImportJob
		if err := tx.First(&job, "id = ?", jobID).Error; err != nil {
			return err
		}
		var session model.AlbumImportSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND status IN ?", job.ImportID, activeImportSessionStatuses).First(&session).Error; err != nil {
			return errors.New("music import job is not held by this worker")
		}
		result := tx.Model(&model.AlbumImportJob{}).Where("id = ? AND status = ? AND locked_by = ? AND lease_token = ?", job.ID, AlbumImportJobStatusRunning, w.workerID, leaseToken).Updates(map[string]any{"status": "completed", "stage": AlbumImportStageCompleted, "finished_at": now, "locked_by": "", "lease_token": "", "locked_at": nil})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return errors.New("music import job is not held by this worker")
		}
		result = tx.Model(&model.AlbumImportSession{}).Where("id = ? AND status IN ?", session.ID, activeImportSessionStatuses).Updates(map[string]any{"status": AlbumImportStatusReady, "stage": AlbumImportStageReady})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return errors.New("music import session is no longer active")
		}
		completed = job
		return nil
	})
	if err == nil {
		logMusicImportEvent("completed", completed, w.workerID, "", musicImportEventDurationSince(now, completed.StartedAt))
	}
	return err
}

func (w *ImportWorker) Retry(ctx context.Context, jobID uuid.UUID, leaseToken string, cause error) error {
	if leaseToken == "" {
		return errors.New("music import job lease token is required")
	}
	now := w.now()
	message := "processor failed"
	if cause != nil {
		message = cause.Error()
	}
	event := ""
	var retried model.AlbumImportJob
	err := w.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var job model.AlbumImportJob
		if err := tx.First(&job, "id = ?", jobID).Error; err != nil {
			return err
		}
		var session model.AlbumImportSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND status IN ?", job.ImportID, activeImportSessionStatuses).First(&session).Error; err != nil {
			return errors.New("music import job is not held by this worker")
		}
		var needsAttention *importNeedsAttentionError
		if errors.As(cause, &needsAttention) {
			expires := now.Add(importWorkerRetention)
			result := tx.Model(&model.AlbumImportJob{}).Where("id = ? AND status = ? AND locked_by = ? AND lease_token = ?", job.ID, AlbumImportJobStatusRunning, w.workerID, leaseToken).Updates(map[string]any{
				"status": AlbumImportJobStatusFailed, "stage": AlbumImportStageFailed, "last_error": message,
				"finished_at": now, "locked_by": "", "lease_token": "", "locked_at": nil, "heartbeat_at": nil,
			})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return errors.New("music import job is not held by this worker")
			}
			result = tx.Model(&model.AlbumImportSession{}).Where("id = ? AND status IN ?", session.ID, activeImportSessionStatuses).Updates(map[string]any{
				"status": AlbumImportStatusNeedsAttention, "stage": AlbumImportStageFailed, "error_message": message, "expires_at": expires,
			})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return errors.New("music import session is no longer active")
			}
			event, retried = "needs_attention", job
			return nil
		}
		if job.Attempts >= job.MaxAttempts {
			expires := now.Add(importWorkerRetention)
			result := tx.Model(&model.AlbumImportJob{}).Where("id = ? AND status = ? AND locked_by = ? AND lease_token = ?", job.ID, AlbumImportJobStatusRunning, w.workerID, leaseToken).Updates(map[string]any{"status": AlbumImportJobStatusFailed, "stage": AlbumImportStageFailed, "last_error": message, "finished_at": now, "locked_by": "", "lease_token": "", "locked_at": nil})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return errors.New("music import job is not held by this worker")
			}
			result = tx.Model(&model.AlbumImportSession{}).Where("id = ? AND status IN ?", session.ID, activeImportSessionStatuses).Updates(map[string]any{"status": AlbumImportStatusNeedsAttention, "stage": AlbumImportStageFailed, "error_message": message, "expires_at": expires})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return errors.New("music import session is no longer active")
			}
			event, retried = "failed", job
			return nil
		}
		next := now.Add(importRetryDelay(job.Attempts))
		result := tx.Model(&model.AlbumImportJob{}).Where("id = ? AND status = ? AND locked_by = ? AND lease_token = ?", job.ID, AlbumImportJobStatusRunning, w.workerID, leaseToken).Updates(map[string]any{"status": AlbumImportJobStatusQueued, "stage": AlbumImportStageQueued, "last_error": message, "locked_by": "", "lease_token": "", "locked_at": nil, "heartbeat_at": nil, "next_attempt_at": next})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return errors.New("music import job is not held by this worker")
		}
		event, retried = "requeued", job
		return nil
	})
	if err == nil {
		logMusicImportEvent(event, retried, w.workerID, message, musicImportEventDurationSince(now, retried.StartedAt))
	}
	return err
}

type importWorkerEvent struct {
	event     string
	job       model.AlbumImportJob
	workerID  string
	message   string
	queueWait time.Duration
	duration  time.Duration
	leaseAge  time.Duration
	errorKind string
}

var logMusicImportEventSink = func(entry importWorkerEvent) {
	log.Printf("music_import_event=%q job_id=%q import_id=%q worker_id=%q attempts=%d max_attempts=%d queue_wait_ms=%d duration_ms=%d lease_age_ms=%d error_kind=%q message=%q", entry.event, entry.job.ID, entry.job.ImportID, entry.workerID, entry.job.Attempts, entry.job.MaxAttempts, entry.queueWait.Milliseconds(), entry.duration.Milliseconds(), entry.leaseAge.Milliseconds(), entry.errorKind, sanitizeMusicImportEventMessage(entry.message))
}

func logMusicImportEvent(event string, job model.AlbumImportJob, workerID, message string, options ...func(*importWorkerEvent)) {
	entry := importWorkerEvent{event: event, job: job, workerID: workerID, message: message, errorKind: musicImportErrorKind(message)}
	for _, option := range options {
		option(&entry)
	}
	logMusicImportEventSink(entry)
}

func musicImportEventQueueWait(wait time.Duration) func(*importWorkerEvent) {
	return func(entry *importWorkerEvent) { entry.queueWait = wait }
}

func musicImportEventDuration(duration time.Duration) func(*importWorkerEvent) {
	return func(entry *importWorkerEvent) { entry.duration = duration }
}

func musicImportEventDurationSince(now time.Time, startedAt *time.Time) func(*importWorkerEvent) {
	if startedAt == nil || startedAt.After(now) {
		return musicImportEventDuration(0)
	}
	return musicImportEventDuration(now.Sub(*startedAt))
}

func musicImportEventLeaseAge(age time.Duration) func(*importWorkerEvent) {
	return func(entry *importWorkerEvent) { entry.leaseAge = age }
}

func musicImportErrorKind(message string) string {
	message = strings.ToLower(message)
	switch {
	case message == "":
		return ""
	case strings.Contains(message, "heartbeat") || strings.Contains(message, "not held"):
		return "heartbeat"
	case strings.Contains(message, "lease"):
		return "lease"
	case strings.Contains(message, "storage") || strings.Contains(message, "object"):
		return "storage"
	case strings.Contains(message, "finaliz"):
		return "finalizer"
	default:
		return "processor"
	}
}

func sanitizeMusicImportEventMessage(message string) string {
	message = strings.Join(strings.Fields(message), " ")
	const maxLength = 512
	if len(message) > maxLength {
		return message[:maxLength]
	}
	return message
}

var activeImportSessionStatuses = []string{AlbumImportStatusQueued, AlbumImportStatusExtracting, AlbumImportStatusAnalyzing, AlbumImportStatusTranscoding}

func importRetryDelay(attempt int) time.Duration {
	delay := importWorkerRetryBase
	for i := 1; i < attempt && delay < importWorkerRetryMax; i++ {
		delay *= 2
	}
	if delay > importWorkerRetryMax {
		return importWorkerRetryMax
	}
	return delay
}

func (w *ImportWorker) ReconcileUploadedSessions(ctx context.Context) (int, error) {
	if w.db == nil {
		return 0, errors.New("music import worker database is required")
	}
	var sessions []model.AlbumImportSession
	if err := w.db.WithContext(ctx).Where("status = ?", AlbumImportStatusUploaded).Where("NOT EXISTS (SELECT 1 FROM music_album_import_jobs WHERE music_album_import_jobs.import_id = music_album_import_sessions.id)").Order("updated_at ASC").Limit(50).Preload("Files").Find(&sessions).Error; err != nil {
		return 0, err
	}
	reconciled := 0
	for _, candidate := range sessions {
		queued := false
		err := w.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var session model.AlbumImportSession
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND status = ?", candidate.ID, AlbumImportStatusUploaded).Preload("Files").First(&session).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			var jobCount int64
			if err := tx.Model(&model.AlbumImportJob{}).Where("import_id = ?", session.ID).Count(&jobCount).Error; err != nil {
				return err
			}
			if jobCount > 0 || len(session.Files) == 0 {
				return nil
			}
			hasSource := false
			for _, file := range session.Files {
				if file.UploadStatus != AlbumImportFileUploadStatusUploaded {
					return nil
				}
				hasSource = hasSource || file.Role == AlbumImportFileRoleArchive || file.Role == AlbumImportFileRoleAudio
			}
			if !hasSource {
				return nil
			}
			if err := queueAlbumImportSession(tx, &session, true); err != nil {
				return err
			}
			queued = true
			return nil
		})
		if err != nil {
			return reconciled, err
		}
		if queued {
			reconciled++
		}
	}
	return reconciled, nil
}

func (w *ImportWorker) RunOnce(ctx context.Context, processor ImportProcessor) (bool, error) {
	if processed, err := runSongAudioReplacementOnce(ctx, w.db, w.workerID, w.mediaService); processed || err != nil {
		return processed, err
	}
	if err := w.CleanupExpired(ctx); err != nil {
		return false, err
	}
	if _, err := w.CleanupCommitted(ctx); err != nil {
		return false, err
	}
	if _, err := w.BackfillMissingSongDurationsOnce(ctx, durationBackfillBatchSize); err != nil {
		log.Printf("WARN: music import worker duration backfill failed: %v", err)
	}

	if processor == nil {
		return false, nil
	}
	if _, err := w.ReconcileUploadedSessions(ctx); err != nil {
		return false, err
	}

	job, ok, err := w.Claim(ctx)
	if err != nil || !ok {
		return false, err
	}
	if err := w.processWithHeartbeat(ctx, processor, job); err != nil {
		return true, w.Retry(ctx, job.ID, job.LeaseToken, err)
	}
	if err := w.Complete(ctx, job.ID, job.LeaseToken); err != nil {
		return true, err
	}
	if w.completionFinalizer != nil {
		if err := w.completionFinalizer(ctx, job.ImportID); err != nil {
			return true, err
		}
	}
	return true, nil
}

func (w *ImportWorker) BackfillMissingSongDurationsOnce(ctx context.Context, limit int) (int, error) {
	if w.db == nil || w.durationProber == nil || !w.db.Migrator().HasTable(&model.Song{}) {
		return 0, nil
	}
	if limit <= 0 {
		limit = durationBackfillBatchSize
	}
	now := w.now()
	retryBefore := now.Add(-durationBackfillRetryWindow)
	var songs []model.Song
	err := w.db.WithContext(ctx).
		Select("id", "title", "audio_url").
		Where("deleted_at IS NULL AND audio_status = ? AND NULLIF(TRIM(COALESCE(audio_url, '')), '') IS NOT NULL AND (duration_sec IS NULL OR duration_sec <= 0) AND (audio_checked_at IS NULL OR audio_checked_at < ?)", "ready", retryBefore).
		Order("CASE WHEN audio_checked_at IS NULL THEN 0 ELSE 1 END ASC, audio_checked_at ASC, created_at ASC").
		Limit(limit).
		Find(&songs).Error
	if err != nil {
		return 0, err
	}
	updated := 0
	for _, song := range songs {
		dur, probeErr := w.durationProber(ctx, song.AudioURL)
		checkedAt := w.now()
		if probeErr != nil || dur <= 0 {
			if probeErr != nil {
				log.Printf("WARN: duration probe failed for song %s (%q): %v", song.ID, song.Title, probeErr)
			}
			_ = w.db.WithContext(ctx).Model(&model.Song{}).
				Where("id = ? AND (duration_sec IS NULL OR duration_sec <= 0)", song.ID).
				Update("audio_checked_at", &checkedAt).Error
			continue
		}
		res := w.db.WithContext(ctx).Model(&model.Song{}).
			Where("id = ? AND (duration_sec IS NULL OR duration_sec <= 0)", song.ID).
			Updates(map[string]any{
				"duration_sec":     dur,
				"audio_checked_at": &checkedAt,
			})
		if res.Error != nil {
			log.Printf("WARN: persist probed duration for song %s failed: %v", song.ID, res.Error)
			continue
		}
		if res.RowsAffected > 0 {
			updated++
		}
	}
	return updated, nil
}

func (w *ImportWorker) CleanupCommitted(ctx context.Context) (bool, error) {
	if w.db == nil || w.store == nil {
		return false, nil
	}
	var session model.AlbumImportSession
	err := w.db.WithContext(ctx).
		Where("status = ?", AlbumImportStatusCommitted).
		Where(`payload_json LIKE ? OR EXISTS (
			SELECT 1 FROM music_album_import_files
			WHERE music_album_import_files.import_id = music_album_import_sessions.id
			AND (source_key <> '' OR playback_key <> '' OR cleanup_json NOT IN ('', '[]'))
		)`, `%"cleanup_targets"%`).
		Order("updated_at ASC").
		Preload("Files").
		First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := w.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked model.AlbumImportSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Preload("Files").First(&locked, "id = ? AND status = ?", session.ID, AlbumImportStatusCommitted).Error; err != nil {
			return err
		}
		return w.cleanupSession(ctx, tx, &locked)
	}); err != nil {
		return true, fmt.Errorf("clean up committed import %s: %w", session.ID, err)
	}
	return true, nil
}

func (w *ImportWorker) processWithHeartbeat(ctx context.Context, processor ImportProcessor, job model.AlbumImportJob) error {
	processingCtx, cancelProcessing := context.WithCancel(ctx)
	defer cancelProcessing()
	interval := w.heartbeatInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	done := make(chan struct{})
	heartbeatDone := make(chan struct{})
	heartbeatErr := make(chan error, 1)
	go func() {
		defer close(heartbeatDone)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-processingCtx.Done():
				return
			case <-ticker.C:
				if err := w.Heartbeat(processingCtx, job.ID, job.LeaseToken); err != nil {
					select {
					case heartbeatErr <- err:
					default:
					}
					// Abort in-flight media commands as soon as ownership is lost.
					cancelProcessing()
					return
				}
			}
		}
	}()
	err := processor.Process(processingCtx, job, func() error { return w.Heartbeat(processingCtx, job.ID, job.LeaseToken) })
	close(done)
	<-heartbeatDone
	select {
	case heartbeatFailure := <-heartbeatErr:
		return fmt.Errorf("import worker heartbeat: %w", heartbeatFailure)
	default:
		return err
	}
}

func (w *ImportWorker) CleanupExpired(ctx context.Context) error {
	if w.db == nil {
		return errors.New("music import worker database is required")
	}
	if err := cleanupExpiredArtistDrafts(w.db.WithContext(ctx), w.now()); err != nil {
		return err
	}
	if w.store == nil {
		return nil
	}
	now := w.now()
	var sessions []model.AlbumImportSession
	if err := w.db.WithContext(ctx).Where("expires_at IS NOT NULL AND expires_at <= ? AND committed_at IS NULL", now).Preload("Files").Find(&sessions).Error; err != nil {
		return err
	}
	for _, session := range sessions {
		if w.beforeCleanupSession != nil {
			w.beforeCleanupSession(session.ID)
		}
		var cleanupErr error
		if err := w.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var locked model.AlbumImportSession
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Preload("Files").Where("id = ? AND expires_at <= ? AND committed_at IS NULL", session.ID, now).First(&locked).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := w.cleanupSession(ctx, tx, &locked); err != nil {
				cleanupErr = err
				return nil
			}
			return tx.Model(&locked).Update("expires_at", nil).Error
		}); err != nil {
			return fmt.Errorf("clean up import %s: %w", session.ID, err)
		}
		if cleanupErr != nil {
			return fmt.Errorf("clean up import %s: %w", session.ID, cleanupErr)
		}
	}
	return nil
}

func cleanupExpiredArtistDrafts(db *gorm.DB, now time.Time) error {
	cutoff := now.Add(-30 * 24 * time.Hour)
	return db.Where("entry_status = ? AND created_at <= ?", artistEntryDraft, cutoff).
		Where(`NOT EXISTS (SELECT 1 FROM album_artists WHERE album_artists.artist_id = "Artists".id)`).
		Where(`NOT EXISTS (SELECT 1 FROM song_artists WHERE song_artists.artist_id = "Artists".id)`).
		Where(`NOT EXISTS (SELECT 1 FROM artist_members WHERE artist_members.deleted_at IS NULL AND (artist_members.group_artist_id = "Artists".id OR artist_members.member_artist_id = "Artists".id))`).
		Where(`NOT EXISTS (SELECT 1 FROM music_artist_bookmarks WHERE music_artist_bookmarks.deleted_at IS NULL AND music_artist_bookmarks.artist_id = "Artists".id)`).
		Where(`NOT EXISTS (SELECT 1 FROM music_search_interactions WHERE music_search_interactions.deleted_at IS NULL AND music_search_interactions.entity_type = 'artist' AND music_search_interactions.entity_id = "Artists".id)`).
		Delete(&model.Artist{}).Error
}

func (w *ImportWorker) cleanupSession(ctx context.Context, db *gorm.DB, session *model.AlbumImportSession) error {
	payload, targets, err := cleanupPayload(session.PayloadJSON)
	if err != nil {
		return err
	}
	for len(targets) > 0 {
		target := targets[0]
		if err := ensureImportCleanupObjectUnreferenced(db, target); err != nil {
			return err
		}
		if err := cleanupTarget(w.store, target); err != nil {
			return err
		}
		targets = targets[1:]
		payload["cleanup_targets"] = targets
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		if err := db.WithContext(ctx).Model(session).Update("payload_json", string(encoded)).Error; err != nil {
			return err
		}
		session.PayloadJSON = string(encoded)
	}
	if _, ok := payload["cleanup_targets"]; ok {
		delete(payload, "cleanup_targets")
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		if err := db.WithContext(ctx).Model(session).Update("payload_json", string(encoded)).Error; err != nil {
			return err
		}
		session.PayloadJSON = string(encoded)
	}
	for i := range session.Files {
		file := &session.Files[i]
		var targets []importCleanupTarget
		if strings.TrimSpace(file.CleanupJSON) != "" {
			if err := json.Unmarshal([]byte(file.CleanupJSON), &targets); err != nil {
				return err
			}
		}
		for len(targets) > 0 {
			completed := targets[0]
			if err := ensureImportCleanupObjectUnreferenced(db, completed); err != nil {
				return err
			}
			if err := cleanupTarget(w.store, completed); err != nil {
				return err
			}
			targets = targets[1:]
			encoded, err := json.Marshal(targets)
			if err != nil {
				return err
			}
			if err := db.WithContext(ctx).Model(file).Update("cleanup_json", string(encoded)).Error; err != nil {
				return err
			}
			file.CleanupJSON = string(encoded)
			if completed.Key == file.SourceKey && (completed.Action == "delete" || completed.Action == "abort") {
				if err := db.WithContext(ctx).Model(file).Updates(map[string]any{"source_key": "", "upload_id": ""}).Error; err != nil {
					return err
				}
				file.SourceKey, file.UploadID = "", ""
			}
		}
		if file.SourceKey != "" && file.UploadStatus == AlbumImportFileUploadStatusUploaded {
			if err := ensureImportCleanupObjectUnreferenced(db, importCleanupTarget{Action: "delete", Key: file.SourceKey}); err != nil {
				return err
			}
			if err := cleanupTarget(w.store, importCleanupTarget{Action: "delete", Key: file.SourceKey}); err != nil {
				return err
			}
			if err := db.WithContext(ctx).Model(file).Update("source_key", "").Error; err != nil {
				return err
			}
			file.SourceKey = ""
		} else if file.SourceKey != "" && file.UploadID != "" {
			if err := cleanupTarget(w.store, importCleanupTarget{Action: "abort", Key: file.SourceKey, UploadID: file.UploadID}); err != nil {
				return err
			}
			if err := db.WithContext(ctx).Model(file).Updates(map[string]any{"source_key": "", "upload_id": ""}).Error; err != nil {
				return err
			}
			file.SourceKey, file.UploadID = "", ""
		}
		if file.PlaybackKey != "" {
			if err := ensureImportCleanupObjectUnreferenced(db, importCleanupTarget{Action: "delete", Key: file.PlaybackKey}); err != nil {
				return err
			}
			if err := cleanupTarget(w.store, importCleanupTarget{Action: "delete", Key: file.PlaybackKey}); err != nil {
				return err
			}
			if err := db.WithContext(ctx).Model(file).Update("playback_key", "").Error; err != nil {
				return err
			}
			file.PlaybackKey = ""
		}
	}
	return nil
}

func cleanupPayload(raw string) (map[string]any, []importCleanupTarget, error) {
	payload := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, nil, err
	}
	targets := []importCleanupTarget{}
	if value, ok := payload["cleanup_targets"]; ok {
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, nil, err
		}
		if err := json.Unmarshal(encoded, &targets); err != nil {
			return nil, nil, err
		}
	}
	return payload, targets, nil
}

type importCleanupTarget struct {
	Action   string `json:"action"`
	Key      string `json:"key"`
	UploadID string `json:"upload_id"`
}

// Keep cleanup pending when a published song still references the object.
// Object deletion is irreversible, whereas retrying cleanup is safe.
func ensureImportCleanupObjectUnreferenced(db *gorm.DB, target importCleanupTarget) error {
	if target.Action != "delete" || strings.TrimSpace(target.Key) == "" {
		return nil
	}
	urls := []string{target.Key, resolveMusicMediaURL(target.Key)}
	var count int64
	// A song can retain the same object under its source or playback key even
	// after the public audio URL changes. Include archived records as well:
	// removing an object is irreversible, whereas deferred cleanup is retryable.
	if err := db.Unscoped().Model(&model.Song{}).
		Where("audio_url IN ? OR source_key IN ? OR playback_key IN ?", urls, urls, urls).
		Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("music import cleanup deferred: audio object %q is still referenced by a song", target.Key)
	}
	return nil
}

func cleanupTarget(store MusicImportObjectStore, target importCleanupTarget) error {
	var err error
	switch target.Action {
	case "delete":
		err = store.DeleteObject(target.Key)
	case "abort":
		err = store.AbortMultipartUpload(target.Key, target.UploadID)
	default:
		return fmt.Errorf("unknown cleanup action %q", target.Action)
	}
	if isMissingCleanupTarget(err) {
		return nil
	}
	return err
}

func isMissingCleanupTarget(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "nosuchkey") || strings.Contains(message, "nosuchupload") || strings.Contains(message, "not found") || strings.Contains(message, "status code: 404")
}
