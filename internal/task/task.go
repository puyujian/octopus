package task

import (
	"context"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bestruirui/octopus/internal/utils/log"
	"github.com/bestruirui/octopus/internal/utils/safe"
)

var startupTaskStagger = 2 * time.Second

type taskEntry struct {
	name       string
	order      int
	interval   time.Duration
	fn         func(context.Context)
	runOnStart bool
	stopCh     chan struct{}
	stopOnce   sync.Once
	updateCh   chan time.Duration
	running    atomic.Bool
}

func (e *taskEntry) stop() {
	if e == nil {
		return
	}
	e.stopOnce.Do(func() {
		close(e.stopCh)
	})
}

var (
	tasks        = make(map[string]*taskEntry)
	tasksMu      sync.Mutex
	taskOrderSeq int
	runnerActive bool
	runnerCtx    context.Context
	runnerCancel context.CancelFunc
	runnerWG     sync.WaitGroup
)

// Register registers a periodic task without context.
// If the task runner is already started, the new task loop starts immediately.
func Register(name string, interval time.Duration, runOnStart bool, fn func()) {
	if fn == nil {
		return
	}
	RegisterContext(name, interval, runOnStart, func(context.Context) {
		fn()
	})
}

// RegisterContext registers a periodic task receiving the runner's cancellable context.
// If the task runner is already started, the new task loop starts immediately.
func RegisterContext(name string, interval time.Duration, runOnStart bool, fn func(context.Context)) {
	if interval <= 0 {
		log.Debugf("task %s not registered: interval is 0", name)
		return
	}
	if fn == nil {
		return
	}

	tasksMu.Lock()
	defer tasksMu.Unlock()

	if _, exists := tasks[name]; exists {
		log.Warnf("task %s already registered, skipping", name)
		return
	}

	taskOrderSeq++
	entry := &taskEntry{
		name:       name,
		order:      taskOrderSeq,
		interval:   interval,
		fn:         fn,
		runOnStart: runOnStart,
		stopCh:     make(chan struct{}),
		updateCh:   make(chan time.Duration, 1),
	}
	tasks[name] = entry
	log.Debugf("task %s registered with interval %v, runOnStart: %v", name, interval, runOnStart)

	if runnerActive && runnerCtx != nil {
		startEntryLocked(runnerCtx, entry, 0)
	}
}

// Update updates the interval of a registered task.
// When interval <= 0, the task is stopped and removed.
// Interval updates coalesce cleanly in a buffered channel and are never silently dropped.
func Update(name string, interval time.Duration) {
	tasksMu.Lock()
	entry, exists := tasks[name]
	if !exists {
		tasksMu.Unlock()
		log.Warnf("task %s not found", name)
		return
	}

	if interval <= 0 {
		delete(tasks, name)
		tasksMu.Unlock()
		entry.stop()
		log.Infof("task %s removed: interval is 0", name)
		return
	}

	entry.interval = interval
	// Coalesce any pending unconsumed interval update so the latest value always wins.
	select {
	case <-entry.updateCh:
	default:
	}
	entry.updateCh <- interval
	tasksMu.Unlock()
	log.Infof("task %s interval updated to %v", name, interval)
}

// Start launches all currently registered tasks under ctx.
// Tasks with runOnStart=true are staggered by startupTaskStagger in registration
// order to avoid cold-start SQLite and network contention.
func Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}

	tasksMu.Lock()
	if runnerActive {
		tasksMu.Unlock()
		return
	}
	runnerCtx, runnerCancel = context.WithCancel(ctx)
	runnerActive = true

	ordered := make([]*taskEntry, 0, len(tasks))
	for _, entry := range tasks {
		ordered = append(ordered, entry)
	}
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].order < ordered[j].order
	})

	staggerIdx := 0
	for _, entry := range ordered {
		delay := time.Duration(0)
		if entry.runOnStart {
			delay = time.Duration(staggerIdx) * startupTaskStagger
			staggerIdx++
		}
		startEntryLocked(runnerCtx, entry, delay)
	}
	tasksMu.Unlock()
}

// Stop cancels all task loops and running task contexts, then waits until all
// goroutines finish or ctx expires.
func Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	tasksMu.Lock()
	if !runnerActive {
		tasksMu.Unlock()
		return nil
	}
	cancel := runnerCancel
	entries := make([]*taskEntry, 0, len(tasks))
	for _, entry := range tasks {
		entries = append(entries, entry)
	}
	runnerActive = false
	runnerCancel = nil
	runnerCtx = nil
	tasksMu.Unlock()

	if cancel != nil {
		cancel()
	}
	for _, entry := range entries {
		entry.stop()
	}

	done := make(chan struct{})
	go func() {
		runnerWG.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// RUN starts all registered tasks and blocks until Stop is called.
// Kept for backwards compatibility; prefer Start + Stop.
func RUN() {
	Start(context.Background())
	tasksMu.Lock()
	ctx := runnerCtx
	tasksMu.Unlock()
	if ctx != nil {
		<-ctx.Done()
	}
}

func startEntryLocked(ctx context.Context, entry *taskEntry, startDelay time.Duration) {
	initialInterval := entry.interval
	runnerWG.Add(1)
	safe.Go("task-loop:"+entry.name, func() {
		defer runnerWG.Done()
		runTask(ctx, entry, startDelay, initialInterval)
	})
}

func runTask(ctx context.Context, entry *taskEntry, startDelay time.Duration, initialInterval time.Duration) {
	if entry.runOnStart {
		if startDelay > 0 {
			timer := time.NewTimer(startDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-entry.stopCh:
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		triggerTask(ctx, entry, "startup")
	}

	ticker := time.NewTicker(initialInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-entry.stopCh:
			return
		case <-ticker.C:
			triggerTask(ctx, entry, "ticker")
		case newInterval := <-entry.updateCh:
			if newInterval <= 0 {
				return
			}
			ticker.Stop()
			ticker = time.NewTicker(newInterval)
		}
	}
}

func triggerTask(ctx context.Context, entry *taskEntry, trigger string) {
	if entry == nil {
		return
	}
	if ctx.Err() != nil {
		return
	}
	if !entry.running.CompareAndSwap(false, true) {
		log.Warnf("task %s skipped: previous run still in progress (trigger=%s)", entry.name, trigger)
		return
	}
	runnerWG.Add(1)
	safe.Go("task-exec:"+entry.name+":"+trigger, func() {
		defer runnerWG.Done()
		defer entry.running.Store(false)
		entry.fn(ctx)
	})
}

func resetTasksForTest() {
	_ = Stop(context.Background())
	tasksMu.Lock()
	tasks = make(map[string]*taskEntry)
	taskOrderSeq = 0
	tasksMu.Unlock()
}
