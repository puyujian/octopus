package task

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestTaskDynamicRegisterUpdateAndGracefulStop(t *testing.T) {
	origStagger := startupTaskStagger
	startupTaskStagger = 10 * time.Millisecond
	t.Cleanup(func() {
		startupTaskStagger = origStagger
		resetTasksForTest()
	})
	resetTasksForTest()

	var baseRuns atomic.Int32
	RegisterContext("base-task", time.Hour, false, func(ctx context.Context) {
		baseRuns.Add(1)
	})

	Start(context.Background())

	// Multiple rapid Update calls must never drop the latest interval.
	Update("base-task", 10*time.Minute)
	Update("base-task", 5*time.Minute)
	Update("base-task", 25*time.Millisecond)

	deadline := time.Now().Add(500 * time.Millisecond)
	for baseRuns.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if baseRuns.Load() < 2 {
		t.Fatalf("expected updated base-task to run >= 2 times, got %d", baseRuns.Load())
	}

	// Dynamic registration AFTER Start (e.g. enabling WebDAV backup at runtime) must run immediately.
	var dynamicRuns atomic.Int32
	RegisterContext("dynamic-webdav", 25*time.Millisecond, false, func(ctx context.Context) {
		dynamicRuns.Add(1)
	})
	deadline = time.Now().Add(500 * time.Millisecond)
	for dynamicRuns.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if dynamicRuns.Load() < 1 {
		t.Fatalf("expected dynamically registered task to execute after Start")
	}

	// Update(name, 0) removes and stops the task.
	Update("dynamic-webdav", 0)
	time.Sleep(40 * time.Millisecond)
	afterStop := dynamicRuns.Load()
	time.Sleep(80 * time.Millisecond)
	if dynamicRuns.Load() != afterStop {
		t.Fatalf("expected stopped task not to run again: before=%d after=%d", afterStop, dynamicRuns.Load())
	}

	// Long-running task observing ctx.Done() must exit cleanly during Stop(ctx).
	startedCh := make(chan struct{}, 1)
	canceledCh := make(chan struct{}, 1)
	RegisterContext("blocking-task", 15*time.Millisecond, true, func(ctx context.Context) {
		select {
		case startedCh <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case canceledCh <- struct{}{}:
		default:
		}
	})
	select {
	case <-startedCh:
	case <-time.After(time.Second):
		t.Fatal("blocking-task did not start")
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := Stop(stopCtx); err != nil {
		t.Fatalf("Stop returned error: %v", err)
	}
	select {
	case <-canceledCh:
	default:
		t.Fatal("expected blocking-task context to be canceled before Stop returned")
	}
}
