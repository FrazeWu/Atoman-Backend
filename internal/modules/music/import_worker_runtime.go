package music

import (
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const defaultMusicImportWorkerPollInterval = 5 * time.Second

// StartImportWorker starts media processing only when S3-backed imports are available.
func StartImportWorker(ctx context.Context, db *gorm.DB, s3Client *s3.Client) <-chan struct{} {
	done := make(chan struct{})
	if db == nil || s3Client == nil || !strings.EqualFold(strings.TrimSpace(os.Getenv("STORAGE_TYPE")), "s3") {
		close(done)
		return done
	}

	mediaStore := NewMusicImportMediaStore(s3Client)
	if mediaStore == nil {
		log.Println("music import worker disabled: media storage is unavailable")
		close(done)
		return done
	}

	workerID := strings.TrimSpace(os.Getenv("MUSIC_IMPORT_WORKER_ID"))
	if workerID == "" {
		workerID, _ = os.Hostname()
	}
	if workerID == "" {
		workerID = "music-import-worker"
	}
	// Ensure two processes on the same host never share the same lease owner.
	workerID += ":" + uuid.NewString()

	playbackURLPrefix := strings.TrimRight(strings.TrimSpace(os.Getenv("MUSIC_PLAYBACK_URL_PREFIX")), "/")
	if playbackURLPrefix == "" {
		playbackURLPrefix = strings.TrimRight(strings.TrimSpace(os.Getenv("S3_URL_PREFIX")), "/")
	}
	importService := NewServiceWithS3(db, s3Client)
	processor := NewMediaImportProcessor(db, mediaStore, NewSystemMediaCommandRunner(), playbackURLPrefix)
	if metadataEnricher := NewImportWorkerMetadataEnricherFromEnv(); metadataEnricher != nil {
		processor.WithMetadataEnricher(metadataEnricher)
		importService.WithAlbumImportMetadataEnricher(metadataEnricher)
	} else {
		log.Println("music metadata enrichment disabled: MUSICBRAINZ_USER_AGENT and Discogs credentials are empty")
	}
	worker := NewImportWorker(db, NewMusicImportObjectStore(s3Client), workerID).WithCompletionFinalizer(
		func(_ context.Context, importID uuid.UUID) error {
			return importService.FinalizeSubmittedAlbumImport(importID)
		},
	).WithMediaService(importService)

	interval := defaultMusicImportWorkerPollInterval
	if raw := strings.TrimSpace(os.Getenv("MUSIC_IMPORT_WORKER_POLL_INTERVAL")); raw != "" {
		if parsed, err := time.ParseDuration(raw); err == nil && parsed > 0 {
			interval = parsed
		} else {
			log.Printf("WARN: invalid MUSIC_IMPORT_WORKER_POLL_INTERVAL %q; using %s", raw, interval)
		}
	}

	go func() {
		defer close(done)
		log.Printf("music import worker started as %s", workerID)
		// 外部元数据查询和转码各自运行，慢查询不会阻塞音频队列。
		metadataDone := StartMetadataMatchWorker(ctx, importService, interval)
		defer func() { <-metadataDone }()
		run := func() {
			if err := importService.CleanupExpiredMusicAssetUploads(ctx); err != nil {
				log.Printf("WARN: music import worker could not clean expired audio uploads: %v", err)
			}

			finalized, finalizeErr := worker.FinalizeSubmittedReady(ctx)
			if finalizeErr != nil {
				log.Printf("WARN: music import worker could not finalize ready imports: %v", finalizeErr)
			}
			if finalized > 0 {
				log.Printf("music import worker finalized %d ready import(s)", finalized)
			}

			processed, err := worker.RunOnce(ctx, processor)
			if err != nil {
				log.Printf("WARN: music import worker failed: %v", err)
				return
			}
			if processed {
				log.Printf("music import worker processed an import")
			}
		}

		run()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				run()
			}
		}
	}()

	return done
}

// 内置和独立 worker 使用同一组匹配来源与超时配置。
func NewImportWorkerMetadataEnricherFromEnv() *ExternalAlbumMetadataEnricher {
	userAgent := strings.TrimSpace(os.Getenv("MUSICBRAINZ_USER_AGENT"))
	discogsKey := strings.TrimSpace(os.Getenv("DISCOGS_CONSUMER_KEY"))
	discogsSecret := strings.TrimSpace(os.Getenv("DISCOGS_CONSUMER_SECRET"))
	if userAgent == "" && (discogsKey == "" || discogsSecret == "") {
		return nil
	}
	if userAgent == "" {
		userAgent = "Atoman/1.0 (https://www.atoman.org)"
	}

	return NewExternalAlbumMetadataEnricher(
		&http.Client{Timeout: 10 * time.Second},
		envOrDefault("MUSICBRAINZ_BASE_URL", "https://musicbrainz.org"),
		envOrDefault("COVER_ART_ARCHIVE_BASE_URL", "https://coverartarchive.org"),
		envOrDefault("LRCLIB_BASE_URL", "https://lrclib.net"),
		userAgent,
	).WithDiscogs(
		envOrDefault("DISCOGS_BASE_URL", "https://api.discogs.com"),
		discogsKey,
		discogsSecret,
	).WithDiscogsFirst()
}

func envOrDefault(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
