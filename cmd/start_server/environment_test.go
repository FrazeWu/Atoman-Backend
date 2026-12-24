package main

import (
	"slices"
	"testing"
)

func TestConfiguredAllowedOriginsExcludesLocalhostInProduction(t *testing.T) {
	t.Setenv("ENV", "production")
	t.Setenv("ALLOWED_ORIGINS", "")

	origins := configuredAllowedOrigins()
	for _, local := range []string{
		"http://localhost:5173",
		"http://localhost:3000",
		"http://127.0.0.1:5173",
		"http://127.0.0.1:3000",
	} {
		if slices.Contains(origins, local) {
			t.Fatalf("expected production CORS origins to exclude %q, got %v", local, origins)
		}
	}
	if !slices.Contains(origins, "https://www.atoman.org") {
		t.Fatalf("expected canonical frontend origin in %v", origins)
	}
}

func TestConfiguredAllowedOriginsIncludesLocalhostInDevelopmentAndCustomEnv(t *testing.T) {
	t.Setenv("ENV", "development")
	t.Setenv("ALLOWED_ORIGINS", "https://preview.example.com")

	origins := configuredAllowedOrigins()
	if !slices.Contains(origins, "http://localhost:5173") {
		t.Fatalf("expected localhost origin in development, got %v", origins)
	}
	if !slices.Contains(origins, "https://preview.example.com") {
		t.Fatalf("expected explicit ALLOWED_ORIGINS entry, got %v", origins)
	}
}
