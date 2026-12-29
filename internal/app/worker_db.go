package app

import (
	"os"
	"strconv"
	"strings"

	"atoman/internal/config"
)

const (
	DefaultWorkerDBMaxOpen = 6
	DefaultWorkerDBMaxIdle = 2
)

// WorkerDBConfig builds a dedicated, bounded database pool configuration for
// background workers so batch jobs (RSS crawling, full-text extraction, books,
// reputation, digests, etc.) cannot starve the online HTTP API connection pool.
func WorkerDBConfig(base config.DBConfig) config.DBConfig {
	cfg := base
	cfg.MaxOpenConns = parsePositiveIntEnv("WORKER_DB_MAX_OPEN_CONNS", DefaultWorkerDBMaxOpen)
	cfg.MaxIdleConns = parsePositiveIntEnv("WORKER_DB_MAX_IDLE_CONNS", DefaultWorkerDBMaxIdle)
	if cfg.MaxIdleConns > cfg.MaxOpenConns {
		cfg.MaxIdleConns = cfg.MaxOpenConns
	}
	return cfg
}

func parsePositiveIntEnv(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	val, err := strconv.Atoi(raw)
	if err != nil || val <= 0 {
		return fallback
	}
	return val
}
