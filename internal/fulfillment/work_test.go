package fulfillment

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

func newSchedulerFixture(t *testing.T) (*Repository, *Engine, *fakeClock, *Scheduler) {
	t.Helper()
	repo, eng, clock, _ := newEngineFixture(t)
	sched := NewScheduler(repo, clock)
	sched.lease = time.Minute
	return repo, eng, clock, sched
}

func TestGlobalWorkAllowlistIncludesLibraryScanOnly(t *testing.T) {
	repo, _, clock, sched := newSchedulerFixture(t)
	if _, err := sched.EnqueueGlobal(WorkKindLibraryScan, nil, clock.Now(), 1); err != nil {
		t.Fatalf("enqueue library scan: %v", err)
	}
	if _, err := sched.EnqueueGlobal("unsafe.global", nil, clock.Now(), 1); err == nil {
		t.Fatal("unsupported global work was accepted")
	}
	items, err := repo.ListWorkItems()
	if err != nil || len(items) != 1 || items[0].Kind != WorkKindLibraryScan || items[0].IntentID != SystemWorkIntentID {
		t.Fatalf("global work = %#v, err = %v", items, err)
	}
}

func TestWorkCrashAfterClaimReclaimed(t *testing.T) {
	repo, eng, clock, sched := newSchedulerFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:700")
	item, err := sched.Enqueue("submit", intent.ID, nil, clock.Now(), 3)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	// The crashed process claimed the item and died before executing.
	if _, err := repo.ClaimDueWork(clock.Now(), time.Hour, 10); err != nil {
		t.Fatalf("claim: %v", err)
	}
	cur, _ := repo.GetWorkItem(item.ID)
	if cur.State != WorkClaimed {
		t.Fatalf("expected claimed, got %s", cur.State)
	}
	ran := 0
	sched.RegisterHandler("submit", func(ctx context.Context, w *WorkItem) error {
		ran++
		return nil
	})
	// Lease expiry, then a fresh scheduler pass reclaims and completes.
	clock.Advance(2 * time.Hour)
	if n, err := sched.ProcessDue(context.Background()); err != nil || n != 1 {
		t.Fatalf("reclaim pass: n=%d err=%v", n, err)
	}
	if ran != 1 {
		t.Errorf("handler ran %d times, want 1", ran)
	}
	cur, _ = repo.GetWorkItem(item.ID)
	if cur.State != WorkDone {
		t.Errorf("final state %s, want done", cur.State)
	}
}

func TestWorkDuplicateEffectPreventedByEngineIdempotency(t *testing.T) {
	repo, eng, clock, sched := newSchedulerFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:701")
	runs := 0
	sched.RegisterHandler("advance", func(ctx context.Context, w *WorkItem) error {
		runs++
		_, res, err := eng.ApplyIntentTransition(TransitionCommand{
			EntityID: w.IntentID, To: IntentSearching.State(), Reason: ReasonSearchTriggered,
			Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("work:%d", w.ID),
		})
		if err != nil {
			return err
		}
		if runs == 1 {
			// Crash mid-handler: the side effect committed, the work did not.
			panic("simulated crash after side effect")
		}
		_ = res
		return nil
	})
	item, err := sched.Enqueue("advance", intent.ID, nil, clock.Now(), 3)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	clock.Advance(time.Second)
	if n, err := sched.ProcessDue(context.Background()); err != nil || n != 1 {
		t.Fatalf("first pass: n=%d err=%v", n, err)
	}
	cur, _ := repo.GetWorkItem(item.ID)
	if cur.State != WorkPending || cur.Attempts != 1 {
		t.Fatalf("after panic: state=%s attempts=%d, want pending/1", cur.State, cur.Attempts)
	}
	if !cur.RunAt.After(clock.Now()) {
		t.Error("retry must be scheduled in the future (backoff)")
	}
	clock.Advance(10 * time.Second)
	if n, err := sched.ProcessDue(context.Background()); err != nil || n != 1 {
		t.Fatalf("retry pass: n=%d err=%v", n, err)
	}
	cur, _ = repo.GetWorkItem(item.ID)
	if cur.State != WorkDone {
		t.Fatalf("final state %s, want done", cur.State)
	}
	if runs != 2 {
		t.Errorf("handler ran %d times, want 2 (at-least-once)", runs)
	}
	history, _ := repo.ListTransitionsByEntity(EntityIntent, intent.ID)
	count := 0
	for _, tr := range history {
		if tr.ToState == string(IntentSearching) {
			count++
		}
	}
	if count != 1 {
		t.Errorf("transition applied %d times, want exactly 1", count)
	}
}

func TestWorkBoundedRetriesEndFailed(t *testing.T) {
	repo, eng, clock, sched := newSchedulerFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:702")
	executions := 0
	sched.RegisterHandler("always-fail", func(ctx context.Context, w *WorkItem) error {
		executions++
		return errors.New("transient failure")
	})
	item, err := sched.Enqueue("always-fail", intent.ID, nil, clock.Now(), 3)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	for i := 1; i <= 3; i++ {
		clock.Advance(time.Hour)
		if n, err := sched.ProcessDue(context.Background()); err != nil || n != 1 {
			t.Fatalf("pass %d: n=%d err=%v", i, n, err)
		}
		cur, _ := repo.GetWorkItem(item.ID)
		if i < 3 {
			if cur.State != WorkPending || cur.Attempts != i {
				t.Fatalf("pass %d: state=%s attempts=%d, want pending/%d", i, cur.State, cur.Attempts, i)
			}
			if !cur.RunAt.After(clock.Now()) {
				t.Errorf("pass %d: no backoff applied", i)
			}
		} else {
			if cur.State != WorkFailed {
				t.Fatalf("pass %d: state=%s, want failed", i, cur.State)
			}
			if cur.LastError == "" {
				t.Error("failed item must carry an explainable last_error")
			}
		}
	}
	if executions != 3 {
		t.Errorf("executed %d times, want exactly 3", executions)
	}
	if n, _ := sched.ProcessDue(context.Background()); n != 0 {
		t.Error("terminal failed item must not be re-executed")
	}
}

func TestWorkGlobalEnqueueRejectsDuplicates(t *testing.T) {
	_, _, clock, sched := newSchedulerFixture(t)

	for _, intentID := range []int64{SystemWorkIntentID, -1} {
		if _, err := sched.Enqueue(WorkKindDownloaderReconcile, intentID, nil, clock.Now(), 3); err == nil {
			t.Fatalf("per-intent enqueue accepted non-positive intent ID %d", intentID)
		}
	}
	item, err := sched.EnqueueGlobal(WorkKindDownloaderReconcile, nil, clock.Now(), 3)
	if err != nil {
		t.Fatalf("enqueue global: %v", err)
	}
	if item.IntentID != SystemWorkIntentID {
		t.Errorf("intent ID = %d, want %d", item.IntentID, SystemWorkIntentID)
	}
	if _, err := sched.EnqueueGlobal(WorkKindDownloaderReconcile, nil, clock.Now(), 3); !errors.Is(err, ErrDuplicate) {
		t.Errorf("duplicate global enqueue: got %v, want ErrDuplicate", err)
	}
}

// The public global enqueue path must not allow arbitrary kinds to create a
// zero-sentinel row, even when callers bypass the repository API directly.
func TestWorkGlobalEnqueueRejectsUnsupportedKindsWithoutPersisting(t *testing.T) {
	repo, _, clock, sched := newSchedulerFixture(t)
	for _, tc := range []struct {
		name string
		kind string
	}{
		{name: "empty", kind: ""},
		{name: "ordinary", kind: "search"},
		{name: "near match", kind: WorkKindDownloaderReconcile + ".now"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item, err := sched.EnqueueGlobal(tc.kind, nil, clock.Now(), 3)
			if err == nil {
				t.Fatalf("enqueue unsupported global kind %q: item=%+v, want error", tc.kind, item)
			}
			items, err := repo.ListWorkItems()
			if err != nil {
				t.Fatalf("list work after rejected kind %q: %v", tc.kind, err)
			}
			if len(items) != 0 {
				t.Fatalf("rejected global kind %q persisted work: %+v", tc.kind, items)
			}
		})
	}
}

// A recurring success returns the same row to pending for its next durable
// interval, without treating normal polling as a retry.
func TestWorkRecurringReschedulesAcrossRestart(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	clock := &fakeClock{now: testClock}
	sched := NewScheduler(repo, clock)
	runs := 0
	sched.RegisterRecurringHandler(WorkKindDownloaderReconcile, func(context.Context, *WorkItem) (time.Time, error) {
		runs++
		return clock.Now().Add(time.Minute), nil
	})
	item, err := sched.EnqueueGlobal(WorkKindDownloaderReconcile, nil, clock.Now(), 3)
	if err != nil {
		t.Fatalf("enqueue global: %v", err)
	}
	if n, err := sched.ProcessDue(context.Background()); err != nil || n != 1 {
		t.Fatalf("first process: n=%d err=%v", n, err)
	}
	current, err := repo.GetWorkItem(item.ID)
	if err != nil {
		t.Fatalf("get after first process: %v", err)
	}
	if current.ID != item.ID || current.State != WorkPending || current.Attempts != 0 {
		t.Errorf("first recurring state = %+v, want original ID, pending, zero attempts", current)
	}
	if !current.RunAt.Equal(testClock.Add(time.Minute)) {
		t.Errorf("next run = %s, want %s", current.RunAt, testClock.Add(time.Minute))
	}
	if err := td.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	clock.Advance(time.Minute)
	sched = NewScheduler(NewRepository(reopened.DB), clock)
	sched.RegisterRecurringHandler(WorkKindDownloaderReconcile, func(context.Context, *WorkItem) (time.Time, error) {
		runs++
		return clock.Now().Add(time.Minute), nil
	})
	if n, err := sched.ProcessDue(context.Background()); err != nil || n != 1 {
		t.Fatalf("restarted process: n=%d err=%v", n, err)
	}
	if runs != 2 {
		t.Errorf("recurring handler runs = %d, want 2", runs)
	}
}

// A recurring handler must choose a later interval, preventing an immediate
// success loop from continually reclaiming the same item.
func TestWorkRecurringRequiresFutureRun(t *testing.T) {
	repo, _, clock, sched := newSchedulerFixture(t)
	sched.RegisterRecurringHandler(WorkKindDownloaderReconcile, func(context.Context, *WorkItem) (time.Time, error) {
		return clock.Now(), nil
	})
	item, err := sched.EnqueueGlobal(WorkKindDownloaderReconcile, nil, clock.Now(), 3)
	if err != nil {
		t.Fatalf("enqueue global: %v", err)
	}
	if n, err := sched.ProcessDue(context.Background()); err != nil || n != 1 {
		t.Fatalf("process: n=%d err=%v", n, err)
	}
	current, err := repo.GetWorkItem(item.ID)
	if err != nil {
		t.Fatalf("get invalid recurring work: %v", err)
	}
	if current.State != WorkPending || current.Attempts != 1 || !current.RunAt.After(clock.Now()) {
		t.Errorf("invalid next run state = %+v, want pending retry with one attempt", current)
	}
}

func TestWorkNilRecurringHandlerIsUnregistered(t *testing.T) {
	repo, _, clock, sched := newSchedulerFixture(t)
	var handler RecurringWorkHandler
	sched.RegisterRecurringHandler(WorkKindDownloaderReconcile, handler)
	item, err := sched.EnqueueGlobal(WorkKindDownloaderReconcile, nil, clock.Now(), 3)
	if err != nil {
		t.Fatalf("enqueue global: %v", err)
	}
	if n, err := sched.ProcessDue(context.Background()); err != nil || n != 1 {
		t.Fatalf("process: n=%d err=%v", n, err)
	}
	current, err := repo.GetWorkItem(item.ID)
	if err != nil {
		t.Fatalf("get nil-handler work: %v", err)
	}
	if current.State != WorkFailed || current.Attempts != 1 {
		t.Errorf("nil recurring handler state = %s/%d, want failed/1", current.State, current.Attempts)
	}
}

// Recurring work only avoids retry accounting on a successful reschedule;
// internal errors retain the normal bounded failure behavior.
func TestWorkRecurringFailureUsesBoundedRetry(t *testing.T) {
	repo, _, clock, sched := newSchedulerFixture(t)
	runs := 0
	sched.RegisterRecurringHandler(WorkKindDownloaderReconcile, func(context.Context, *WorkItem) (time.Time, error) {
		runs++
		return time.Time{}, errors.New("internal reconciliation failure")
	})
	item, err := sched.EnqueueGlobal(WorkKindDownloaderReconcile, nil, clock.Now(), 3)
	if err != nil {
		t.Fatalf("enqueue global: %v", err)
	}
	for i := 1; i <= 3; i++ {
		clock.Advance(time.Hour)
		if n, err := sched.ProcessDue(context.Background()); err != nil || n != 1 {
			t.Fatalf("pass %d: n=%d err=%v", i, n, err)
		}
	}
	current, err := repo.GetWorkItem(item.ID)
	if err != nil {
		t.Fatalf("get failed recurring work: %v", err)
	}
	if current.State != WorkFailed || current.Attempts != 3 {
		t.Errorf("recurring failure state = %s/%d, want failed/3", current.State, current.Attempts)
	}
	if runs != 3 {
		t.Errorf("recurring handler runs = %d, want 3", runs)
	}
}

// A client can report cancellation while the scheduler's poll context is
// still live. That remains a normal bounded failure, not shutdown recovery.
func TestWorkRecurringClientCancellationUsesBoundedRetry(t *testing.T) {
	repo, _, clock, sched := newSchedulerFixture(t)
	sched.RegisterRecurringHandler(WorkKindDownloaderReconcile, func(context.Context, *WorkItem) (time.Time, error) {
		return time.Time{}, context.Canceled
	})
	item, err := sched.EnqueueGlobal(WorkKindDownloaderReconcile, nil, clock.Now(), 3)
	if err != nil {
		t.Fatalf("enqueue global: %v", err)
	}

	// The tagged context represents the scheduler poll path, but it has not
	// been cancelled by Stop.
	ctx := context.WithValue(context.Background(), schedulerContextKey{}, sched)
	if n, err := sched.ProcessDue(ctx); err != nil || n != 1 {
		t.Fatalf("process client cancellation: n=%d err=%v", n, err)
	}
	current, err := repo.GetWorkItem(item.ID)
	if err != nil {
		t.Fatalf("get retried work: %v", err)
	}
	if current.State != WorkPending || current.Attempts != 1 || !current.RunAt.Equal(testClock.Add(5*time.Second)) {
		t.Fatalf("work after client cancellation = %#v, want pending bounded retry", current)
	}
}

func TestWorkDuplicateScheduleRejected(t *testing.T) {
	repo, eng, clock, sched := newSchedulerFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:703")
	if _, err := sched.Enqueue("job", intent.ID, nil, clock.Now(), 3); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, err := sched.Enqueue("job", intent.ID, nil, clock.Now().Add(time.Minute), 3); !errors.Is(err, ErrDuplicate) {
		t.Errorf("duplicate active work: got %v, want ErrDuplicate", err)
	}
	sched.RegisterHandler("job", func(ctx context.Context, w *WorkItem) error { return nil })
	if n, err := sched.ProcessDue(context.Background()); err != nil || n != 1 {
		t.Fatalf("process: n=%d err=%v", n, err)
	}
	if _, err := sched.Enqueue("job", intent.ID, nil, clock.Now(), 3); err != nil {
		t.Errorf("re-enqueue after done must be allowed: %v", err)
	}
	_ = repo
}

func TestWorkTwoSchedulersClaimOnce(t *testing.T) {
	repo, eng, clock, _ := newSchedulerFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:704")
	var mu sync.Mutex
	executions := 0
	handler := func(ctx context.Context, w *WorkItem) error {
		mu.Lock()
		executions++
		mu.Unlock()
		return nil
	}
	s1 := NewScheduler(repo, clock)
	s1.RegisterHandler("job", handler)
	s2 := NewScheduler(repo, clock)
	s2.RegisterHandler("job", handler)
	if _, err := s1.Enqueue("job", intent.ID, nil, clock.Now(), 3); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	clock.Advance(time.Second)
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]int, 2)
	for i, s := range []*Scheduler{s1, s2} {
		wg.Add(1)
		go func(idx int, sch *Scheduler) {
			defer wg.Done()
			<-start
			n, _ := sch.ProcessDue(context.Background())
			results[idx] = n
		}(i, s)
	}
	close(start)
	wg.Wait()
	total := results[0] + results[1]
	if total != 1 {
		t.Errorf("total processed %d, want 1", total)
	}
	mu.Lock()
	exec := executions
	mu.Unlock()
	if exec != 1 {
		t.Errorf("executed %d times, want 1", exec)
	}
}

func TestWorkCancellation(t *testing.T) {
	repo, eng, clock, sched := newSchedulerFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:705")
	executed := 0
	sched.RegisterHandler("job", func(ctx context.Context, w *WorkItem) error {
		executed++
		return nil
	})
	item, err := sched.Enqueue("job", intent.ID, nil, clock.Now(), 3)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	clock.Advance(time.Minute) // due
	n, err := repo.CancelWorkForIntent(intent.ID, clock.Now())
	if err != nil || n != 1 {
		t.Fatalf("cancel: n=%d err=%v", n, err)
	}
	if proc, _ := sched.ProcessDue(context.Background()); proc != 0 {
		t.Error("cancelled item must not be executed")
	}
	cur, _ := repo.GetWorkItem(item.ID)
	if cur.State != WorkCancelled {
		t.Errorf("state %s, want cancelled", cur.State)
	}
	if executed != 0 {
		t.Errorf("handler ran %d times, want 0", executed)
	}
	_ = repo
}

func TestWorkObservableOutcomes(t *testing.T) {
	repo, eng, clock, sched := newSchedulerFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:706")
	var mu sync.Mutex
	var outcomes []error
	sched.onOutcome = func(item *WorkItem, err error) {
		mu.Lock()
		outcomes = append(outcomes, err)
		mu.Unlock()
	}
	sched.RegisterHandler("ok", func(ctx context.Context, w *WorkItem) error { return nil })
	sched.RegisterHandler("bad", func(ctx context.Context, w *WorkItem) error { return errors.New("nope") })
	if _, err := sched.Enqueue("ok", intent.ID, nil, clock.Now(), 3); err != nil {
		t.Fatalf("enqueue ok: %v", err)
	}
	if _, err := sched.Enqueue("bad", intent.ID, nil, clock.Now(), 1); err != nil {
		t.Fatalf("enqueue bad: %v", err)
	}
	clock.Advance(time.Second)
	if n, err := sched.ProcessDue(context.Background()); err != nil || n != 2 {
		t.Fatalf("process: n=%d err=%v", n, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(outcomes) != 2 {
		t.Fatalf("outcomes %d, want 2", len(outcomes))
	}
	if outcomes[0] != nil && outcomes[1] == nil {
		t.Errorf("expected ok-then-error outcomes, got %v", outcomes)
	}
	_ = repo
}

func TestWorkListWorkItems(t *testing.T) {
	repo, eng, clock, sched := newSchedulerFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:707")
	sched.RegisterHandler("job", func(ctx context.Context, w *WorkItem) error { return errors.New("boom") })
	if _, err := sched.Enqueue("job", intent.ID, nil, clock.Now(), 1); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	clock.Advance(time.Second)
	if _, err := sched.ProcessDue(context.Background()); err != nil {
		t.Fatalf("process: %v", err)
	}
	views, err := sched.ListWorkItems()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(views) != 1 {
		t.Fatalf("views %d, want 1", len(views))
	}
	v := views[0]
	if v.State != WorkFailed || v.MaxAttempts != 1 || v.Attempts != 1 || v.LastError == "" {
		t.Errorf("view %+v missing health details", v)
	}
	_ = repo
}

func TestWorkRestartReconstruction(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	clock := &fakeClock{now: testClock}
	sched := NewScheduler(repo, clock)
	intent := seedIntent(t, repo, IntentWanted)
	if _, err := sched.Enqueue("job", intent.ID, nil, clock.Now(), 3); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if err := td.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	sched2 := NewScheduler(NewRepository(reopened.DB), clock)
	views, err := sched2.ListWorkItems()
	if err != nil {
		t.Fatalf("list after restart: %v", err)
	}
	if len(views) != 1 || views[0].Kind != "job" || views[0].State != WorkPending {
		t.Errorf("work item lost across restart: %+v", views)
	}
}

// Stop cannot return before the handler finishes: it cancels the handler's ctx
// and waits for the run loop.
func TestWorkGracefulStopReleasesClaims(t *testing.T) {
	repo, eng, clock, sched := newSchedulerFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:708")
	handlerStarted := make(chan struct{})
	handlerFinished := make(chan struct{})
	sched.RegisterHandler("slow", func(ctx context.Context, w *WorkItem) error {
		close(handlerStarted)
		<-ctx.Done()
		close(handlerFinished)
		return ctx.Err()
	})
	if _, err := sched.Enqueue("slow", intent.ID, nil, clock.Now(), 3); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	clock.Advance(time.Second)
	sched.Start()
	<-handlerStarted // the run loop claimed the item and started the handler

	stopDone := make(chan error, 1)
	go func() { stopDone <- sched.Stop(context.Background()) }()

	// Stop must NOT return while the handler is still running.
	select {
	case err := <-stopDone:
		t.Fatalf("Stop returned while the handler was still running: %v", err)
	case <-handlerFinished:
	}
	// Handler finished (ctx cancelled by Stop); Stop now returns.
	if err := <-stopDone; err != nil {
		t.Fatalf("stop: %v", err)
	}
	// Nothing may remain claimed after graceful stop.
	views, _ := sched.ListWorkItems()
	for _, v := range views {
		if v.State == WorkClaimed {
			t.Errorf("item %d still claimed after graceful stop", v.ID)
		}
	}
	_ = repo
}

func TestWorkStaleOwnerCannotResolve(t *testing.T) {
	repo, eng, clock, sched := newSchedulerFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:709")
	sched.RegisterHandler("job", func(ctx context.Context, w *WorkItem) error { return nil })
	item, err := sched.Enqueue("job", intent.ID, nil, clock.Now(), 3)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	// Executor A claims (short lease) and runs longer than the lease.
	if _, err := repo.ClaimDueWork(clock.Now(), time.Minute, 10); err != nil {
		t.Fatalf("claim A: %v", err)
	}
	// Lease expires; executor B reclaims and completes the item.
	clock.Advance(2 * time.Minute)
	if n, err := sched.ProcessDue(context.Background()); err != nil || n != 1 {
		t.Fatalf("claim B: n=%d err=%v", n, err)
	}
	// A finishes late: its resolution must NOT apply (ownership lost).
	clock.Advance(time.Second)
	if err := repo.MarkWorkDone(item.ID, clock.Now()); !errors.Is(err, ErrNotFound) {
		t.Errorf("stale owner resolution: got %v, want ErrNotFound", err)
	}
	cur, _ := repo.GetWorkItem(item.ID)
	if cur.State != WorkDone {
		t.Errorf("state %s, want done (B's resolution preserved)", cur.State)
	}
}

func TestWorkClaimedThenCancelledSkipped(t *testing.T) {
	repo, eng, clock, sched := newSchedulerFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:710")
	executed := 0
	sched.RegisterHandler("job", func(ctx context.Context, w *WorkItem) error {
		executed++
		return nil
	})
	item, err := sched.Enqueue("job", intent.ID, nil, clock.Now(), 3)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, err := repo.ClaimDueWork(clock.Now(), time.Hour, 10); err != nil {
		t.Fatalf("claim: %v", err)
	}
	n, err := repo.CancelWorkForIntent(intent.ID, clock.Now())
	if err != nil || n != 1 {
		t.Fatalf("cancel claimed: n=%d err=%v", n, err)
	}
	// The claim query will not pick up a cancelled item; the worker's
	// re-read guard additionally skips it.
	if proc, _ := sched.ProcessDue(context.Background()); proc != 0 {
		t.Error("cancelled claimed item must not be executed")
	}
	if executed != 0 {
		t.Errorf("handler ran %d times, want 0", executed)
	}
	cur, _ := repo.GetWorkItem(item.ID)
	if cur.State != WorkCancelled {
		t.Errorf("state %s, want cancelled", cur.State)
	}
}

func TestSlowWorkIsNotRunAgain(t *testing.T) {
	repo, eng, clock, _ := newEngineFixture(t)
	sched := NewScheduler(repo, clock)
	first := mustCreateIntentCmd(t, eng, "tmdb:701")
	second := mustCreateIntentCmd(t, eng, "tmdb:702")
	runs := map[int64]int{}
	sched.RegisterHandler("slow", func(ctx context.Context, w *WorkItem) error {
		runs[w.IntentID]++
		clock.Advance(45 * time.Second) // a paced search across several indexers
		return nil
	})
	for _, intent := range []*Intent{first, second} {
		if _, err := sched.Enqueue("slow", intent.ID, nil, clock.Now(), 3); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 5; i++ {
		if _, err := sched.ProcessDue(context.Background()); err != nil {
			t.Fatal(err)
		}
		clock.Advance(5 * time.Second)
	}
	if runs[first.ID] != 1 || runs[second.ID] != 1 {
		t.Fatalf("runs = %v, want each slow item once", runs)
	}
	items, err := repo.ListWorkItems()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Kind == "slow" && item.State != WorkDone {
			t.Fatalf("slow item %d left %s", item.ID, item.State)
		}
	}
}
