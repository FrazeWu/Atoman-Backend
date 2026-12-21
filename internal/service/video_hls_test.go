package service

import (
	"testing"
	"time"

	"atoman/internal/model"
	contentmodule "atoman/internal/modules/content"
	"atoman/internal/testdb"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestBuildHLSLadderCapsAtSourceHeight(t *testing.T) {
	rungs1080 := buildHLSLadder(1920, 1080)
	require.Len(t, rungs1080, 4)
	require.Equal(t, "1080p", rungs1080[0].Label)
	require.Equal(t, "360p", rungs1080[3].Label)

	rungs720 := buildHLSLadder(1280, 720)
	require.Len(t, rungs720, 3)
	require.Equal(t, "720p", rungs720[0].Label)

	rungsSmall := buildHLSLadder(400, 240)
	require.Len(t, rungsSmall, 1)
	require.Equal(t, "240p", rungsSmall[0].Label)
	require.Equal(t, 400, rungsSmall[0].Width)

	playlist := buildHLSMasterPlaylist(rungs720, true)
	require.Contains(t, playlist, "#EXT-X-VERSION:6")
	require.Contains(t, playlist, "720p/index.m3u8")
	require.Contains(t, playlist, "mp4a.40.2")

	silentPlaylist := buildHLSMasterPlaylist(rungs720, false)
	require.NotContains(t, silentPlaylist, "mp4a.40.2")
}

type fakeHLSGenerator struct {
	result VideoHLSResult
	err    error
}

func (f fakeHLSGenerator) GenerateHLS(_ model.Video) (VideoHLSResult, error) {
	return f.result, f.err
}

func TestVideoWorkerProcessesHLSAndReclaimsStaleLocks(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db,
		&model.User{}, &model.Channel{}, &model.Collection{}, &model.VideoTag{}, &model.Video{}, &model.VideoCollection{},
		&model.ContentEntry{}, &model.ContentVideoExtension{}, &model.ContentCollection{}, &model.ContentCollectionMembership{}, &model.VideoProcessingJob{},
	)
	contentmodule.RefreshMediaSchema(db)

	user := model.User{UUID: uuid.New(), Username: "hls-user", Email: "hls@example.test", Password: "hash", IsActive: true}
	require.NoError(t, db.Create(&user).Error)
	channel := model.Channel{UserID: &user.UUID, Name: "HLS Channel", Slug: "hls-channel"}
	require.NoError(t, db.Create(&channel).Error)
	contentID := uuid.New()
	videoID := uuid.New()
	require.NoError(t, db.Create(&model.ContentEntry{
		Base: model.Base{ID: contentID}, AuthorID: &user.UUID, ChannelID: channel.ID, Kind: "video", Title: "HLS Test", Status: "published", Visibility: "public",
	}).Error)
	require.NoError(t, db.Create(&model.ContentVideoExtension{
		ContentID: contentID, VideoID: videoID, StorageType: "local",
		VideoURL: "https://assets.atoman.org/video/files/source.mp4", ProcessingStatus: "ready", HLSStatus: "pending",
	}).Error)

	staleTime := time.Now().Add(-2 * time.Hour)
	job := model.VideoProcessingJob{
		ContentID: contentID, VideoID: videoID, Status: "processing", JobType: VideoJobTypeHLS, LockedAt: &staleTime,
	}
	require.NoError(t, db.Create(&job).Error)

	worker := VideoPreviewWorker{
		DB: db,
		HLSGenerator: fakeHLSGenerator{result: VideoHLSResult{
			MasterURL: "https://assets.atoman.org/video/hls/v1/master.m3u8",
			Variants: []VideoHLSVariant{
				{Label: "720p", Width: 1280, Height: 720, Bandwidth: 2628000, URL: "https://assets.atoman.org/video/hls/v1/720p/index.m3u8"},
			},
		}},
		MaxAttempts:       3,
		StaleLockDuration: 30 * time.Minute,
	}

	processed, err := worker.ProcessNext()
	require.NoError(t, err)
	require.True(t, processed)

	var ext model.ContentVideoExtension
	require.NoError(t, db.First(&ext, "content_id = ?", contentID).Error)
	require.Equal(t, "ready", ext.HLSStatus)
	require.Equal(t, "https://assets.atoman.org/video/hls/v1/master.m3u8", ext.HLSMasterURL)
	require.Contains(t, string(ext.HLSVariants), `"720p"`)
}
