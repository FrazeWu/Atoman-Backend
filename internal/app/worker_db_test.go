package app

import (
	"testing"
	"time"

	"atoman/internal/config"
)

func TestWorkerDBConfigDefaultsAndOverrides(t *testing.T) {
	base := config.DBConfig{
		Type:            "postgres",
		URL:             "postgres://example",
		MaxOpenConns:    20,
		MaxIdleConns:    5,
		ConnMaxLifetime: 30 * time.Minute,
		ConnMaxIdleTime: 5 * time.Minute,
	}

	t.Setenv("WORKER_DB_MAX_OPEN_CONNS", "")
	t.Setenv("WORKER_DB_MAX_IDLE_CONNS", "")
	got := WorkerDBConfig(base)
	if got.MaxOpenConns != DefaultWorkerDBMaxOpen || got.MaxIdleConns != DefaultWorkerDBMaxIdle {
		t.Fatalf("unexpected defaults: open=%d idle=%d", got.MaxOpenConns, got.MaxIdleConns)
	}
	if got.URL != base.URL || got.ConnMaxLifetime != base.ConnMaxLifetime {
		t.Fatalf("expected base DSN and lifetimes to be preserved: %+v", got)
	}

	t.Setenv("WORKER_DB_MAX_OPEN_CONNS", "4")
	t.Setenv("WORKER_DB_MAX_IDLE_CONNS", "10")
	got = WorkerDBConfig(base)
	if got.MaxOpenConns != 4 || got.MaxIdleConns != 4 {
		t.Fatalf("expected idle clamped to open=4, got open=%d idle=%d", got.MaxOpenConns, got.MaxIdleConns)
	}

	t.Setenv("WORKER_DB_MAX_OPEN_CONNS", "invalid")
	t.Setenv("WORKER_DB_MAX_IDLE_CONNS", "0")
	got = WorkerDBConfig(base)
	if got.MaxOpenConns != DefaultWorkerDBMaxOpen || got.MaxIdleConns != DefaultWorkerDBMaxIdle {
		t.Fatalf("expected invalid env values to fall back to defaults: open=%d idle=%d", got.MaxOpenConns, got.MaxIdleConns)
	}
}
