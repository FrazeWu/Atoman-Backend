package musicmedia

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultProbeTimeout = 15 * time.Second
	maxSongDurationSec  = 86400
)

// ProbeDuration probes an audio URL or local path using ffprobe and returns the rounded duration in seconds.
func ProbeDuration(ctx context.Context, target string) (int, error) {
	resolved, whitelist, err := resolveProbeTarget(target)
	if err != nil {
		return 0, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx := ctx
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > defaultProbeTimeout {
		var cancel context.CancelFunc
		probeCtx, cancel = context.WithTimeout(ctx, defaultProbeTimeout)
		defer cancel()
	}
	cmd := exec.CommandContext(
		probeCtx,
		"ffprobe",
		"-v", "error",
		"-protocol_whitelist", whitelist,
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		resolved,
	)
	output, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("ffprobe duration failed: %w", err)
	}
	return parseProbeDuration(string(output))
}

func resolveProbeTarget(target string) (resolved string, whitelist string, err error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return "", "", errors.New("audio target is empty")
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", "", errors.New("invalid audio target")
	}
	if strings.Contains(trimmed, "://") {
		parsed, parseErr := url.Parse(trimmed)
		if parseErr != nil || parsed.Host == "" {
			return "", "", errors.New("invalid audio url")
		}
		scheme := strings.ToLower(parsed.Scheme)
		if scheme != "http" && scheme != "https" {
			return "", "", fmt.Errorf("unsupported audio url scheme %q", scheme)
		}
		return parsed.String(), "http,https,tcp,tls,crypto", nil
	}
	if strings.HasPrefix(trimmed, "/uploads/") {
		if base := strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_UPLOADS_BASE_URL")), "/"); base != "" {
			return resolveProbeTarget(base + trimmed)
		}
		uploadsRoot := strings.TrimSpace(os.Getenv("UPLOADS_DIR"))
		if uploadsRoot == "" {
			uploadsRoot = "uploads"
		}
		rel := strings.TrimPrefix(trimmed, "/uploads/")
		cleanRoot, rootErr := filepath.Abs(uploadsRoot)
		if rootErr != nil {
			return "", "", rootErr
		}
		candidate := filepath.Clean(filepath.Join(cleanRoot, filepath.FromSlash(rel)))
		if candidate != cleanRoot && !strings.HasPrefix(candidate, cleanRoot+string(filepath.Separator)) {
			return "", "", errors.New("invalid uploads path")
		}
		return candidate, "file,crypto", nil
	}
	cleanPath, absErr := filepath.Abs(trimmed)
	if absErr != nil {
		return "", "", absErr
	}
	info, statErr := os.Stat(cleanPath)
	if statErr != nil || info.IsDir() {
		return "", "", errors.New("audio file not found")
	}
	return cleanPath, "file,crypto", nil
}

func parseProbeDuration(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "N/A") {
		return 0, errors.New("missing audio duration")
	}
	seconds, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid audio duration %q: %w", trimmed, err)
	}
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 || seconds >= maxSongDurationSec {
		return 0, fmt.Errorf("audio duration out of range: %v", seconds)
	}
	return int(seconds + 0.5), nil
}
