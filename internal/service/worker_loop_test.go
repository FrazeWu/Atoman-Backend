package service

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestStartPeriodicWorkerRecoversFromPanic(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var calls atomic.Int32
	recoveredTwice := make(chan struct{})

	done := startPeriodicWorker(ctx, time.Millisecond, 5*time.Millisecond, func() {
		n := calls.Add(1)
		if n == 1 {
			panic("simulated worker panic")
		}
		if n == 2 {
			close(recoveredTwice)
		}
	})

	select {
	case <-recoveredTwice:
	case <-time.After(time.Second):
		t.Fatalf("expected periodic worker to continue running after panic recovery (calls=%d)", calls.Load())
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("expected worker goroutine to exit on context cancel")
	}
}
