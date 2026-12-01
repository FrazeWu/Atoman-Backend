package service

import (
	"context"
	"log"
	"runtime/debug"
	"time"
)

func runPeriodicSafely(fn func()) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("periodic worker panic recovered: %v\n%s", r, debug.Stack())
		}
	}()
	fn()
}

func startPeriodicWorker(ctx context.Context, startupDelay time.Duration, interval time.Duration, run func()) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTimer(startupDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		runPeriodicSafely(run)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runPeriodicSafely(run)
			}
		}
	}()
	return done
}
