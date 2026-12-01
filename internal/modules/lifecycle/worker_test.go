package lifecycle

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestStartPeriodicLifecycleWorkerRecoversFromPanic(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var calls atomic.Int32
	recoveredTwice := make(chan struct{})

	done := startPeriodicLifecycleWorker(ctx, 5*time.Millisecond, func() {
		n := calls.Add(1)
		if n == 1 {
			panic("simulated lifecycle panic")
		}
		if n == 2 {
			close(recoveredTwice)
		}
	})

	select {
	case <-recoveredTwice:
	case <-time.After(time.Second):
		t.Fatalf("expected lifecycle worker to continue after panic recovery (calls=%d)", calls.Load())
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("expected lifecycle worker goroutine to exit on context cancel")
	}
}
