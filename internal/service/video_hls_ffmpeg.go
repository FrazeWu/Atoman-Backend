package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"atoman/internal/model"
	"atoman/internal/storage"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
)

type VideoHLSVariant struct {
	Label     string `json:"label"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Bandwidth int    `json:"bandwidth"`
	URL       string `json:"url"`
}

type VideoHLSResult struct {
	MasterURL string
	Variants  []VideoHLSVariant
}

type VideoHLSGenerator interface {
	GenerateHLS(video model.Video) (VideoHLSResult, error)
}

type hlsRung struct {
	Label         string
	Width         int
	Height        int
	VideoBitrateK int
	AudioBitrateK int
}

type videoProbeInfo struct {
	Width    int
	Height   int
	HasAudio bool
}

var defaultHLSLadder = []hlsRung{
	{Label: "1080p", Width: 1920, Height: 1080, VideoBitrateK: 4500, AudioBitrateK: 192},
	{Label: "720p", Width: 1280, Height: 720, VideoBitrateK: 2500, AudioBitrateK: 128},
	{Label: "480p", Width: 854, Height: 480, VideoBitrateK: 1200, AudioBitrateK: 96},
	{Label: "360p", Width: 640, Height: 360, VideoBitrateK: 700, AudioBitrateK: 96},
}

func buildHLSLadder(sourceWidth, sourceHeight int) []hlsRung {
	if sourceHeight <= 0 || sourceWidth <= 0 {
		return nil
	}
	var rungs []hlsRung
	for _, rung := range defaultHLSLadder {
		if sourceHeight >= rung.Height {
			scaledWidth := evenDimension(int(float64(sourceWidth) * float64(rung.Height) / float64(sourceHeight)))
			if scaledWidth <= 0 {
				scaledWidth = rung.Width
			}
			rungs = append(rungs, hlsRung{
				Label:         rung.Label,
				Width:         scaledWidth,
				Height:        rung.Height,
				VideoBitrateK: rung.VideoBitrateK,
				AudioBitrateK: rung.AudioBitrateK,
			})
		}
	}
	if len(rungs) == 0 && sourceHeight >= 144 {
		h := evenDimension(sourceHeight)
		w := evenDimension(sourceWidth)
		if h > 0 && w > 0 {
			rungs = append(rungs, hlsRung{
				Label:         fmt.Sprintf("%dp", h),
				Width:         w,
				Height:        h,
				VideoBitrateK: 500,
				AudioBitrateK: 96,
			})
		}
	}
	return rungs
}

func evenDimension(v int) int {
	if v <= 1 {
		return 0
	}
	return v - (v % 2)
}

func buildHLSMasterPlaylist(rungs []hlsRung, hasAudio bool) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:6\n#EXT-X-INDEPENDENT-SEGMENTS\n")
	for _, rung := range rungs {
		audioK := 0
		codecs := "avc1.4d401f"
		if rung.Height >= 1080 {
			codecs = "avc1.4d4028"
		}
		if hasAudio {
			audioK = rung.AudioBitrateK
			codecs += ",mp4a.40.2"
		}
		avgBw := (rung.VideoBitrateK + audioK) * 1000
		peakBw := int(float64(avgBw) * 1.2)
		fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%d,AVERAGE-BANDWIDTH=%d,RESOLUTION=%dx%d,CODECS=\"%s\"\n",
			peakBw, avgBw, rung.Width, rung.Height, codecs)
		fmt.Fprintf(&b, "%s/index.m3u8\n", rung.Label)
	}
	return b.String()
}

type FFmpegHLSGenerator struct {
	PublicBase string
	Bucket     string
	Store      VideoPreviewObjectStore
	Threads    int
}

func (g FFmpegHLSGenerator) GenerateHLS(video model.Video) (VideoHLSResult, error) {
	if g.Store == nil {
		return VideoHLSResult{}, fmt.Errorf("HLS object store is not configured")
	}
	if strings.TrimSpace(g.Bucket) == "" {
		return VideoHLSResult{}, fmt.Errorf("HLS bucket is not configured")
	}
	key, ok := g.objectKey(video.VideoURL)
	if !ok {
		return VideoHLSResult{}, fmt.Errorf("cannot resolve R2 object key from video URL: %s", video.VideoURL)
	}

	object, err := g.Store.GetObject(context.Background(), &s3.GetObjectInput{Bucket: aws.String(g.Bucket), Key: aws.String(key)})
	if err != nil {
		return VideoHLSResult{}, fmt.Errorf("download video from R2 for HLS: %w", err)
	}
	defer object.Body.Close()

	workDir, err := os.MkdirTemp("", "atoman-video-hls-")
	if err != nil {
		return VideoHLSResult{}, err
	}
	defer os.RemoveAll(workDir)

	ext := filepath.Ext(key)
	if ext == "" {
		ext = ".mp4"
	}
	inputPath := filepath.Join(workDir, "source"+ext)
	input, err := os.Create(inputPath)
	if err != nil {
		return VideoHLSResult{}, err
	}
	if _, err := io.Copy(input, object.Body); err != nil {
		_ = input.Close()
		return VideoHLSResult{}, fmt.Errorf("download video body for HLS: %w", err)
	}
	if err := input.Close(); err != nil {
		return VideoHLSResult{}, err
	}

	probe, err := probeVideoStreams(inputPath)
	if err != nil {
		return VideoHLSResult{}, err
	}
	rungs := buildHLSLadder(probe.Width, probe.Height)
	if len(rungs) == 0 {
		return VideoHLSResult{}, fmt.Errorf("source video dimensions invalid for HLS: %dx%d", probe.Width, probe.Height)
	}

	threads := g.Threads
	if threads <= 0 {
		threads = 2
	}

	hlsDir := filepath.Join(workDir, "hls")
	if err := os.MkdirAll(hlsDir, 0o755); err != nil {
		return VideoHLSResult{}, err
	}

	for _, rung := range rungs {
		rungDir := filepath.Join(hlsDir, rung.Label)
		if err := os.MkdirAll(rungDir, 0o755); err != nil {
			return VideoHLSResult{}, err
		}
		if err := transcodeHLSRung(inputPath, rungDir, rung, probe.HasAudio, threads); err != nil {
			return VideoHLSResult{}, fmt.Errorf("transcode %s: %w", rung.Label, err)
		}
	}

	masterContent := buildHLSMasterPlaylist(rungs, probe.HasAudio)
	masterPath := filepath.Join(hlsDir, "master.m3u8")
	if err := os.WriteFile(masterPath, []byte(masterContent), 0o644); err != nil {
		return VideoHLSResult{}, err
	}

	buildID := uuid.NewString()
	prefix := "video/hls/" + video.ID.String() + "/" + buildID

	// Upload all segments and variant playlists before master.m3u8 so clients
	// never observe a master playlist referencing missing files.
	if err := g.uploadHLSDirectory(hlsDir, prefix); err != nil {
		return VideoHLSResult{}, err
	}

	masterKey := prefix + "/master.m3u8"
	if err := g.putHLSFile(masterPath, masterKey, "application/vnd.apple.mpegurl"); err != nil {
		return VideoHLSResult{}, fmt.Errorf("upload HLS master playlist: %w", err)
	}

	variants := make([]VideoHLSVariant, 0, len(rungs))
	for _, rung := range rungs {
		audioK := 0
		if probe.HasAudio {
			audioK = rung.AudioBitrateK
		}
		variants = append(variants, VideoHLSVariant{
			Label:     rung.Label,
			Width:     rung.Width,
			Height:    rung.Height,
			Bandwidth: (rung.VideoBitrateK + audioK) * 1000,
			URL:       g.publicURL(prefix + "/" + rung.Label + "/index.m3u8"),
		})
	}
	return VideoHLSResult{
		MasterURL: g.publicURL(masterKey),
		Variants:  variants,
	}, nil
}

func (g FFmpegHLSGenerator) uploadHLSDirectory(rootDir, prefix string) error {
	type uploadItem struct {
		path        string
		key         string
		contentType string
	}
	var items []uploadItem
	err := filepath.WalkDir(rootDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(rootDir, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if relSlash == "master.m3u8" {
			return nil
		}
		ct := "application/octet-stream"
		switch strings.ToLower(filepath.Ext(relSlash)) {
		case ".ts":
			ct = "video/mp2t"
		case ".m3u8":
			ct = "application/vnd.apple.mpegurl"
		}
		items = append(items, uploadItem{
			path:        path,
			key:         prefix + "/" + relSlash,
			contentType: ct,
		})
		return nil
	})
	if err != nil {
		return err
	}

	workers := 4
	if len(items) < workers {
		workers = len(items)
	}
	jobs := make(chan uploadItem)
	errCh := make(chan error, 1)
	var wg sync.WaitGroup
	var once sync.Once
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range jobs {
				if err := g.putHLSFile(item.path, item.key, item.contentType); err != nil {
					once.Do(func() { errCh <- fmt.Errorf("upload %s: %w", item.key, err) })
					return
				}
			}
		}()
	}
	for _, item := range items {
		select {
		case err := <-errCh:
			close(jobs)
			wg.Wait()
			return err
		case jobs <- item:
		}
	}
	close(jobs)
	wg.Wait()
	select {
	case err := <-errCh:
		return err
	default:
		return nil
	}
}

func (g FFmpegHLSGenerator) putHLSFile(path, key, contentType string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	_, err = g.Store.PutObject(context.Background(), &s3.PutObjectInput{
		Bucket:       aws.String(g.Bucket),
		Key:          aws.String(key),
		Body:         bytes.NewReader(data),
		ContentType:  aws.String(contentType),
		CacheControl: aws.String(storage.ImmutableCacheControl),
	})
	return err
}

func (g FFmpegHLSGenerator) objectKey(rawURL string) (string, bool) {
	base := strings.TrimRight(strings.TrimSpace(g.PublicBase), "/")
	raw := strings.TrimSpace(rawURL)
	if base != "" && strings.HasPrefix(raw, base+"/") {
		return strings.TrimPrefix(raw, base+"/"), true
	}
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") && !strings.HasPrefix(raw, "/") && raw != "" {
		return raw, true
	}
	return "", false
}

func (g FFmpegHLSGenerator) publicURL(key string) string {
	base := strings.TrimRight(strings.TrimSpace(g.PublicBase), "/")
	return base + "/" + strings.TrimLeft(key, "/")
}

func probeVideoStreams(inputPath string) (videoProbeInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-print_format", "json",
		"-show_entries", "stream=codec_type,width,height",
		inputPath,
	)
	output, err := cmd.Output()
	if err != nil {
		return videoProbeInfo{}, fmt.Errorf("ffprobe video streams: %w", err)
	}
	var parsed struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(output, &parsed); err != nil {
		return videoProbeInfo{}, fmt.Errorf("parse ffprobe output: %w", err)
	}
	var info videoProbeInfo
	for _, s := range parsed.Streams {
		switch s.CodecType {
		case "video":
			if info.Width == 0 && s.Width > 0 && s.Height > 0 {
				info.Width = s.Width
				info.Height = s.Height
			}
		case "audio":
			info.HasAudio = true
		}
	}
	return info, nil
}

func transcodeHLSRung(inputPath, outDir string, rung hlsRung, hasAudio bool, threads int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	args := []string{
		"-y",
		"-i", inputPath,
		"-map", "0:v:0",
	}
	if hasAudio {
		args = append(args, "-map", "0:a:0")
	}
	maxRate := int(float64(rung.VideoBitrateK) * 1.15)
	bufSize := rung.VideoBitrateK * 2
	args = append(args,
		"-threads", strconv.Itoa(threads),
		"-vf", fmt.Sprintf("scale=-2:%d", rung.Height),
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-profile:v", "main",
		"-pix_fmt", "yuv420p",
		"-b:v", fmt.Sprintf("%dk", rung.VideoBitrateK),
		"-maxrate", fmt.Sprintf("%dk", maxRate),
		"-bufsize", fmt.Sprintf("%dk", bufSize),
		"-g", "48",
		"-keyint_min", "48",
		"-sc_threshold", "0",
		"-force_key_frames", "expr:gte(t,n_forced*6)",
	)
	if hasAudio {
		args = append(args,
			"-c:a", "aac",
			"-b:a", fmt.Sprintf("%dk", rung.AudioBitrateK),
			"-ar", "48000",
			"-ac", "2",
		)
	}
	args = append(args,
		"-hls_time", "6",
		"-hls_playlist_type", "vod",
		"-hls_flags", "independent_segments",
		"-hls_segment_filename", filepath.Join(outDir, "seg_%04d.ts"),
		filepath.Join(outDir, "index.m3u8"),
	)

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		return fmt.Errorf("%w: %s", err, msg)
	}
	return nil
}
