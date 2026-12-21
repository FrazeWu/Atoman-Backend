package musicmedia

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveProbeTarget(t *testing.T) {
	t.Run("accepts https url", func(t *testing.T) {
		got, whitelist, err := resolveProbeTarget("https://assets.atoman.org/music/a.mp3")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "https://assets.atoman.org/music/a.mp3" || whitelist != "http,https,tcp,tls,crypto" {
			t.Fatalf("got (%q, %q)", got, whitelist)
		}
	})

	t.Run("rejects unsafe schemes and flag injection", func(t *testing.T) {
		for _, raw := range []string{"", "   ", "-i", "file:///etc/passwd", "ftp://example.com/a.mp3", "https://"} {
			if _, _, err := resolveProbeTarget(raw); err == nil {
				t.Fatalf("expected error for %q", raw)
			}
		}
	})

	t.Run("resolves local uploads path and blocks traversal", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("PUBLIC_UPLOADS_BASE_URL", "")
		t.Setenv("UPLOADS_DIR", dir)
		got, whitelist, err := resolveProbeTarget("/uploads/music/test.mp3")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := filepath.Join(dir, "music", "test.mp3")
		if got != want || whitelist != "file,crypto" {
			t.Fatalf("got (%q, %q), want (%q, file,crypto)", got, whitelist, want)
		}
		if _, _, err := resolveProbeTarget("/uploads/../../etc/passwd"); err == nil {
			t.Fatal("expected traversal error")
		}
	})

	t.Run("resolves uploads path against PUBLIC_UPLOADS_BASE_URL when set", func(t *testing.T) {
		t.Setenv("PUBLIC_UPLOADS_BASE_URL", "https://assets.atoman.org")
		got, whitelist, err := resolveProbeTarget("/uploads/music/test.mp3")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "https://assets.atoman.org/uploads/music/test.mp3" || whitelist != "http,https,tcp,tls,crypto" {
			t.Fatalf("got (%q, %q)", got, whitelist)
		}
	})

	t.Run("accepts existing local file", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "song.mp3")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, whitelist, err := resolveProbeTarget(file)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != file || whitelist != "file,crypto" {
			t.Fatalf("got (%q, %q)", got, whitelist)
		}
	})
}

func TestParseProbeDuration(t *testing.T) {
	tests := []struct {
		raw     string
		want    int
		wantErr bool
	}{
		{raw: "333.7\n", want: 334},
		{raw: "185.2", want: 185},
		{raw: "", wantErr: true},
		{raw: "N/A", wantErr: true},
		{raw: "0", wantErr: true},
		{raw: "-5", wantErr: true},
		{raw: "90000", wantErr: true},
		{raw: "NaN", wantErr: true},
	}
	for _, tc := range tests {
		got, err := parseProbeDuration(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("expected error for %q, got %d", tc.raw, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("parseProbeDuration(%q) = (%d, %v), want (%d, nil)", tc.raw, got, err, tc.want)
		}
	}
}
