package music

import (
	"context"
	"errors"
	"testing"
	"time"

	"atoman/internal/model"
	revisionservice "atoman/internal/service"

	"github.com/stretchr/testify/require"
)

func TestBackfillMissingSongDurationsOnce(t *testing.T) {
	_, db, _ := newMusicHTTPTestService(t)
	now := time.Date(2026, 12, 21, 6, 0, 0, 0, time.UTC)

	needsProbe := model.Song{Title: "needs-probe", AudioURL: "https://assets.atoman.org/a.mp3", AudioStatus: "ready", DurationSec: 0}
	failing := model.Song{Title: "failing", AudioURL: "https://assets.atoman.org/bad.mp3", AudioStatus: "ready", DurationSec: 0}
	noAudio := model.Song{Title: "no-audio", AudioURL: "", AudioStatus: "missing", DurationSec: 0}
	alreadySet := model.Song{Title: "already-set", AudioURL: "https://assets.atoman.org/ok.mp3", AudioStatus: "ready", DurationSec: 200}
	require.NoError(t, db.Create(&needsProbe).Error)
	require.NoError(t, db.Create(&failing).Error)
	require.NoError(t, db.Create(&noAudio).Error)
	require.NoError(t, db.Create(&alreadySet).Error)

	probed := map[string]int{}
	worker := NewImportWorker(db, nil, "test-worker").WithDurationProber(func(_ context.Context, target string) (int, error) {
		probed[target]++
		if target == needsProbe.AudioURL {
			return 334, nil
		}
		return 0, errors.New("probe error")
	})
	worker.now = func() time.Time { return now }

	updated, err := worker.BackfillMissingSongDurationsOnce(context.Background(), 5)
	require.NoError(t, err)
	require.Equal(t, 1, updated)
	require.Equal(t, 1, probed[needsProbe.AudioURL])
	require.Equal(t, 1, probed[failing.AudioURL])
	require.Zero(t, probed[alreadySet.AudioURL])

	var refreshedOK, refreshedBad model.Song
	require.NoError(t, db.First(&refreshedOK, "id = ?", needsProbe.ID).Error)
	require.Equal(t, 334, refreshedOK.DurationSec)
	require.NotNil(t, refreshedOK.AudioCheckedAt)

	require.NoError(t, db.First(&refreshedBad, "id = ?", failing.ID).Error)
	require.Equal(t, 0, refreshedBad.DurationSec)
	require.NotNil(t, refreshedBad.AudioCheckedAt)

	// Within the 24h retry window, failing song must not be re-probed.
	now = now.Add(time.Hour)
	updated, err = worker.BackfillMissingSongDurationsOnce(context.Background(), 5)
	require.NoError(t, err)
	require.Equal(t, 0, updated)
	require.Equal(t, 1, probed[failing.AudioURL])

	// After 24h, failing song is eligible again.
	now = now.Add(24 * time.Hour)
	updated, err = worker.BackfillMissingSongDurationsOnce(context.Background(), 5)
	require.NoError(t, err)
	require.Equal(t, 0, updated)
	require.Equal(t, 2, probed[failing.AudioURL])
}

func TestApplySongAudioReplacementWithDurationUpdatesAndResetsStaleFields(t *testing.T) {
	_, db, user := newMusicHTTPTestService(t)
	song := model.Song{
		Title:         "replace-me",
		AudioURL:      "https://assets.atoman.org/old.mp3",
		AudioStatus:   "ready",
		DurationSec:   180,
		WaveformPeaks: []byte("[1,2,3]"),
	}
	require.NoError(t, db.Create(&song).Error)

	// Replacement with probed duration updates duration and clears stale waveform.
	job1 := model.SongAudioReplacement{
		SongID: song.ID, RequestedBy: user.ID,
		AudioURL: "https://assets.atoman.org/new1.mp3",
		Status:   "processing", LockedBy: "worker:1",
	}
	require.NoError(t, db.Create(&job1).Error)
	require.NoError(t, revisionservice.NewRevisionService(db).ApplySongAudioReplacementWithDuration(job1.ID, "worker:1", "", 245))

	var after1 model.Song
	require.NoError(t, db.First(&after1, "id = ?", song.ID).Error)
	require.Equal(t, "https://assets.atoman.org/new1.mp3", after1.AudioURL)
	require.Equal(t, 245, after1.DurationSec)
	require.Equal(t, "[]", string(after1.WaveformPeaks))
	require.NotNil(t, after1.AudioCheckedAt)

	// Replacement without probed duration resets duration and clears audio_checked_at for immediate worker retry.
	job2 := model.SongAudioReplacement{
		SongID: song.ID, RequestedBy: user.ID,
		AudioURL: "https://assets.atoman.org/new2.mp3",
		Status:   "processing", LockedBy: "worker:2",
	}
	require.NoError(t, db.Create(&job2).Error)
	require.NoError(t, revisionservice.NewRevisionService(db).ApplySongAudioReplacementWithDuration(job2.ID, "worker:2", "", 0))

	var after2 model.Song
	require.NoError(t, db.First(&after2, "id = ?", song.ID).Error)
	require.Equal(t, "https://assets.atoman.org/new2.mp3", after2.AudioURL)
	require.Equal(t, 0, after2.DurationSec)
	require.Equal(t, "[]", string(after2.WaveformPeaks))
	require.Nil(t, after2.AudioCheckedAt)
}
