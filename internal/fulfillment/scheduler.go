package fulfillment

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// RealClock is the production time source for the engine and scheduler.
type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now() }

// WorkHandler executes one claimed work item. Execution is at-least-once, so
// side effects must be idempotent (e.g. an Engine idempotency key from the item id).
type WorkHandler func(ctx context.Context, item *WorkItem) error

// RecurringWorkHandler returns the next durable run time after a successful
// execution. Returning an error uses the scheduler's bounded retry policy.
type RecurringWorkHandler func(ctx context.Context, item *WorkItem) (time.Time, error)

type schedulerContextKey struct{}

// Scheduler claims due and expired-lease work, runs handlers serially, applies
// bounded retry/backoff and records outcomes. Tests drive ProcessDue directly.
type Scheduler struct {
	repo      *Repository
	clock     Clock
	handlers  map[string]WorkHandler
	recurring map[string]RecurringWorkHandler
	lease     time.Duration
	poll      time.Duration
	backoff   func(attempt int) time.Duration
	onOutcome func(item *WorkItem, err error)
	onStart   []func(context.Context)

	mu      sync.Mutex
	started bool
	cancel  context.CancelFunc
	runWG   sync.WaitGroup
}

// ErrWorkDeferred means a handler durably rescheduled or completed its own
// claimed item. It is used when policy, rather than generic job failure,
// determines the exact next action time.
var ErrWorkDeferred = errors.New("work deferred")

func NewScheduler(repo *Repository, clock Clock) *Scheduler {
	return &Scheduler{
		repo:      repo,
		clock:     clock,
		handlers:  map[string]WorkHandler{},
		recurring: map[string]RecurringWorkHandler{},
		// Long enough for the slowest pass (paced indexer searches, a library scan).
		// Handlers run serially and finishing a lost lease is discarded, so a short
		// lease re-ran every job that outlived it and every item queued behind it.
		// A crashed process's claims are released on the next Start instead.
		lease: 30 * time.Minute,
		poll:  5 * time.Second,
		backoff: func(attempt int) time.Duration {
			d := 5 * time.Second
			for i := 1; i < attempt; i++ {
				d *= 2
			}
			if d > time.Minute {
				d = time.Minute
			}
			return d
		},
	}
}

func (s *Scheduler) RegisterHandler(kind string, h WorkHandler) {
	if h == nil {
		return
	}
	if s.handlers == nil {
		s.handlers = map[string]WorkHandler{}
	}
	s.handlers[kind] = h
}

func (s *Scheduler) RegisterRecurringHandler(kind string, h RecurringWorkHandler) {
	if h == nil {
		return
	}
	if s.recurring == nil {
		s.recurring = map[string]RecurringWorkHandler{}
	}
	s.recurring[kind] = h
}

// Enqueue schedules a work item. runAt zero means now; maxAttempts 0 means
// the scheduler default (3). Duplicate active (kind, intent_id) returns
// ErrDuplicate.
func (s *Scheduler) Enqueue(kind string, intentID int64, payload []byte, runAt time.Time, maxAttempts int) (*WorkItem, error) {
	if intentID <= SystemWorkIntentID {
		return nil, fmt.Errorf("enqueue work: intent ID must be positive")
	}
	now := s.clock.Now()
	if runAt.IsZero() {
		runAt = now
	}
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	item := &WorkItem{
		Kind: kind, IntentID: intentID, Payload: payload, State: WorkPending,
		RunAt: runAt, MaxAttempts: maxAttempts, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.repo.CreateWorkItem(item); err != nil {
		return nil, err
	}
	return item, nil
}

// EnqueueGlobal schedules a zero-intent system work item (SystemWorkIntentID).
func (s *Scheduler) EnqueueGlobal(kind string, payload []byte, runAt time.Time, maxAttempts int) (*WorkItem, error) {
	now := s.clock.Now()
	if runAt.IsZero() {
		runAt = now
	}
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	item := &WorkItem{
		Kind: kind, IntentID: SystemWorkIntentID, Payload: payload, State: WorkPending,
		RunAt: runAt, MaxAttempts: maxAttempts, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.repo.CreateGlobalWorkItem(item); err != nil {
		return nil, err
	}
	return item, nil
}

// ProcessDue claims due and expired-lease work, executes each item serially
// and returns the number processed.
func (s *Scheduler) ProcessDue(ctx context.Context) (int, error) {
	now := s.clock.Now()
	items, err := s.repo.ClaimDueWork(now, s.lease, 100)
	if err != nil {
		return 0, err
	}
	processed := 0
	for _, item := range items {
		current, err := s.repo.GetWorkItem(item.ID)
		if err != nil {
			continue
		}
		if current.State != WorkClaimed {
			continue // cancelled or resolved between claim and execute
		}
		if recurring, ok := s.recurring[current.Kind]; ok {
			next, runErr := s.runRecurringHandler(ctx, recurring, current)
			now = s.clock.Now()
			if s.isShutdownCancellation(ctx, runErr) {
				if err := s.repo.ReleaseWorkClaim(current.ID, now); err != nil && !errors.Is(err, ErrNotFound) {
					return processed, err
				}
				return processed, nil
			}
			if next.After(now) {
				if err := s.repo.RescheduleWork(current.ID, next, now); err != nil {
					if errors.Is(err, ErrNotFound) {
						continue // lease lost: another executor resolved it
					}
					return processed, err
				}
				s.notify(current, runErr)
				processed++
				continue
			}
			if runErr == nil {
				runErr = fmt.Errorf("recurring work %q must schedule a future run", current.Kind)
			}
			current.Attempts++
			if current.Attempts >= current.MaxAttempts {
				if err := s.repo.MarkWorkFailed(current.ID, runErr.Error(), current.Attempts, now); err != nil {
					if errors.Is(err, ErrNotFound) {
						continue // lease lost: another executor resolved it
					}
					return processed, err
				}
				s.notify(current, runErr)
				processed++
				continue
			}
			if err := s.repo.ScheduleWorkRetry(current.ID, now.Add(s.backoff(current.Attempts)), current.Attempts, now); err != nil {
				if errors.Is(err, ErrNotFound) {
					continue // lease lost: another executor resolved it
				}
				return processed, err
			}
			s.notify(current, runErr)
			processed++
			continue
		}

		handler, ok := s.handlers[current.Kind]
		if !ok {
			msg := fmt.Sprintf("no handler registered for kind %q", current.Kind)
			_ = s.repo.MarkWorkFailed(current.ID, msg, current.Attempts+1, s.clock.Now())
			s.notify(current, fmt.Errorf("%s", msg))
			processed++
			continue
		}
		runErr := s.runHandler(ctx, handler, current)
		now = s.clock.Now()
		if errors.Is(runErr, ErrWorkDeferred) {
			processed++
			continue
		}
		if runErr == nil {
			if err := s.repo.MarkWorkDone(current.ID, now); err != nil {
				if errors.Is(err, ErrNotFound) {
					continue // lease lost: another executor resolved it
				}
				return processed, err
			}
			s.notify(current, nil)
			processed++
			continue
		}
		current.Attempts++
		if current.Attempts >= current.MaxAttempts {
			if err := s.repo.MarkWorkFailed(current.ID, runErr.Error(), current.Attempts, now); err != nil {
				if errors.Is(err, ErrNotFound) {
					continue // lease lost: another executor resolved it
				}
				return processed, err
			}
			s.notify(current, runErr)
			processed++
			continue
		}
		if err := s.repo.ScheduleWorkRetry(current.ID, now.Add(s.backoff(current.Attempts)), current.Attempts, now); err != nil {
			if errors.Is(err, ErrNotFound) {
				continue // lease lost: another executor resolved it
			}
			return processed, err
		}
		s.notify(current, runErr)
		processed++
	}
	return processed, nil
}

// runHandler executes the handler, converting panics into failures so a
// poisoned handler is bounded by the retry budget instead of crashing the
// scheduler.
func (s *Scheduler) runHandler(ctx context.Context, h WorkHandler, item *WorkItem) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("work %s (item %d) panicked: %v", item.Kind, item.ID, p)
		}
	}()
	return h(ctx, item)
}

func (s *Scheduler) runRecurringHandler(ctx context.Context, h RecurringWorkHandler, item *WorkItem) (next time.Time, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("work %s (item %d) panicked: %v", item.Kind, item.ID, p)
		}
	}()
	return h(ctx, item)
}

// OnStart registers a background task launched on every Start. Its context
// ends when the scheduler stops, and Stop waits for it.
func (s *Scheduler) OnStart(fn func(context.Context)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onStart = append(s.onStart, fn)
}

// Start launches the poll loop. It is safe to call once.
func (s *Scheduler) Start() {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	// One ArrGo process owns the queue, so any claim still held at start was left
	// by a process that died mid-handler; run it again now.
	_, _ = s.repo.ReleaseAllClaims(s.clock.Now())
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), schedulerContextKey{}, s))
	s.cancel = cancel
	tasks := append([]func(context.Context){}, s.onStart...)
	s.mu.Unlock()
	s.runWG.Add(1 + len(tasks))
	go s.run(ctx)
	for _, task := range tasks {
		go func() {
			defer s.runWG.Done()
			task(ctx)
		}()
	}
}

func (s *Scheduler) isShutdownCancellation(ctx context.Context, err error) bool {
	return ctx.Value(schedulerContextKey{}) == s && ctx.Err() == context.Canceled && errors.Is(err, context.Canceled)
}

func (s *Scheduler) run(ctx context.Context) {
	defer s.runWG.Done()
	// Startup reconciliation: reclaim expired leases immediately.
	_, _ = s.ProcessDue(ctx)
	ticker := time.NewTicker(s.poll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = s.ProcessDue(ctx)
		}
	}
}

// Stop gracefully shuts the loop down: cancels the poll loop, waits for the
// in-flight handler (bounded by ctx), then releases any remaining claims so a
// restart re-executes them (no lost work).
func (s *Scheduler) Stop(ctx context.Context) error {
	s.mu.Lock()
	if !s.started {
		s.mu.Unlock()
		return nil
	}
	s.started = false
	cancel := s.cancel
	s.mu.Unlock()
	cancel()

	done := make(chan struct{})
	go func() { s.runWG.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	_, err := s.repo.ReleaseAllClaims(s.clock.Now())
	return err
}

func (s *Scheduler) ListWorkItems() ([]WorkStatusView, error) {
	items, err := s.repo.ListWorkItems()
	if err != nil {
		return nil, err
	}
	out := make([]WorkStatusView, 0, len(items))
	for _, it := range items {
		out = append(out, WorkStatusView{
			ID: it.ID, Kind: it.Kind, IntentID: it.IntentID, State: it.State,
			Attempts: it.Attempts, MaxAttempts: it.MaxAttempts,
			RunAt: it.RunAt, LastError: it.LastError,
		})
	}
	return out, nil
}

func (s *Scheduler) notify(item *WorkItem, err error) {
	if s.onOutcome == nil {
		return
	}
	defer func() { _ = recover() }()
	s.onOutcome(item, err)
}
