package fulfillment

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

type recordingPublisher struct {
	mu     sync.Mutex
	events []string
	panic  bool
}

func (p *recordingPublisher) Broadcast(eventType string, payload any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.panic {
		panic("subscriber panic")
	}
	p.events = append(p.events, eventType)
}

func (p *recordingPublisher) types() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.events...)
}

func newEngineFixture(t *testing.T) (*Repository, *Engine, *fakeClock, *recordingPublisher) {
	t.Helper()
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	clock := &fakeClock{now: testClock}
	pub := &recordingPublisher{}
	return repo, NewEngine(repo, clock, pub), clock, pub
}

func mustCreateIntentCmd(t *testing.T, eng *Engine, key string) *Intent {
	t.Helper()
	i, created, err := eng.CreateIntent(CreateIntentCommand{
		MediaType: MediaTypeMovie, ExternalKey: key, Title: "Test Movie",
		Year: 2026, Monitored: true, QualityProfileID: 1,
		RootFolderPath: "/media/movies", Actor: ActorSystem,
	})
	if err != nil {
		t.Fatalf("create intent: %v", err)
	}
	if !created {
		t.Fatalf("intent %s was not created", key)
	}
	return i
}

var seedCounter int

func seedIntent(t *testing.T, repo *Repository, state IntentState) *Intent {
	t.Helper()
	seedCounter++
	i := newIntent(MediaTypeMovie, fmt.Sprintf("seed-%d-%s", seedCounter, strings.ToLower(string(state))))
	i.State = state
	i.Reason = ReasonIntentCreated
	if err := repo.CreateIntent(i); err != nil {
		t.Fatalf("seed intent %s: %v", state, err)
	}
	return i
}

func seedAttempt(t *testing.T, repo *Repository, intent *Intent, state AttemptState) *DownloadAttempt {
	t.Helper()
	num, err := repo.NextAttemptNumber(intent.ID)
	if err != nil {
		t.Fatalf("next attempt number: %v", err)
	}
	a := &DownloadAttempt{IntentID: intent.ID, AttemptNumber: num, InfoHash: fmt.Sprintf("hash-%d-%s", seedCounter, string(state)),
		State: state, Reason: ReasonAttemptCreated, PolicyVersion: 1}
	if err := repo.CreateAttempt(a); err != nil {
		t.Fatalf("seed attempt %s: %v", state, err)
	}
	return a
}

func seedSearchRun(t *testing.T, repo *Repository, intent *Intent, state SearchRunState) *SearchRun {
	t.Helper()
	r := &SearchRun{IntentID: intent.ID, Trigger: TriggerAuto, Query: "q",
		Indexers: []string{"x"}, State: state, Reason: ReasonSearchTriggered, StartedAt: testClock}
	if err := repo.CreateSearchRun(r); err != nil {
		t.Fatalf("seed search run %s: %v", state, err)
	}
	return r
}

// A fresh seed per edge, because applying an edge consumes the source state.
func TestEngineAppliesEveryPermittedIntentTransition(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	for from, edges := range transitionTable {
		if !strings.HasPrefix(string(from), "intent.") {
			continue
		}
		for _, edge := range edges {
			intent := seedIntent(t, repo, IntentState(from))
			reason := edge.Reasons[0]
			if reason == ReasonQualityUpgradeAbandoned {
				seedAbandonableUpgrade(t, repo, intent)
			}
			got, res, err := eng.ApplyIntentTransition(TransitionCommand{
				EntityID: intent.ID, To: edge.To, Reason: reason, Actor: ActorSystem,
			})
			if err != nil {
				t.Errorf("intent %s -> %s (%s): %v", from, edge.To, reason, err)
				continue
			}
			if !res.Applied || res.Transition == nil {
				t.Errorf("intent %s -> %s: expected applied with a recorded transition", from, edge.To)
			}
			if got.State != IntentState(edge.To) || got.Reason != reason {
				t.Errorf("intent %s -> %s: state/reason %s/%s", from, edge.To, got.State, got.Reason)
			}
			if got.PolicyVersion != intent.PolicyVersion+1 {
				t.Errorf("intent %s -> %s: policy version %d, want %d", from, edge.To, got.PolicyVersion, intent.PolicyVersion+1)
			}
			history, err := repo.ListTransitionsByEntity(EntityIntent, intent.ID)
			if err != nil || len(history) == 0 || history[len(history)-1].ToState != string(edge.To) {
				t.Errorf("intent %s -> %s: audit record missing", from, edge.To)
			}
		}
	}
}

func TestEngineAppliesEveryPermittedAttemptTransition(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	for from, edges := range transitionTable {
		if !strings.HasPrefix(string(from), "attempt.") {
			continue
		}
		for _, edge := range edges {
			intent := seedIntent(t, repo, IntentWanted)
			attempt := seedAttempt(t, repo, intent, AttemptState(from))
			reason := edge.Reasons[0]
			got, res, err := eng.ApplyAttemptTransition(TransitionCommand{
				EntityID: attempt.ID, To: edge.To, Reason: reason, Actor: ActorSystem,
			})
			if err != nil {
				t.Errorf("attempt %s -> %s (%s): %v", from, edge.To, reason, err)
				continue
			}
			if !res.Applied || got.State != AttemptState(edge.To) || got.Reason != reason {
				t.Errorf("attempt %s -> %s: got %s/%s", from, edge.To, got.State, got.Reason)
			}
		}
	}
}

func TestEngineAppliesEveryPermittedSearchRunTransition(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	for from, edges := range transitionTable {
		if !strings.HasPrefix(string(from), "search_run.") {
			continue
		}
		for _, edge := range edges {
			intent := seedIntent(t, repo, IntentWanted)
			run := seedSearchRun(t, repo, intent, SearchRunState(from))
			reason := edge.Reasons[0]
			got, res, err := eng.ApplySearchRunTransition(TransitionCommand{
				EntityID: run.ID, To: edge.To, Reason: reason, Actor: ActorSystem,
			})
			if err != nil {
				t.Errorf("search run %s -> %s (%s): %v", from, edge.To, reason, err)
				continue
			}
			if !res.Applied || got.State != SearchRunState(edge.To) {
				t.Errorf("search run %s -> %s: got %s", from, edge.To, got.State)
			}
		}
	}
}

func TestEngineRejectsEveryForbiddenIntentTransition(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	states := []IntentState{
		IntentWanted, IntentSearching, IntentAttempting, IntentVerifying,
		IntentFulfilled, IntentNeedsAttention, IntentCancelled,
	}
	for _, from := range states {
		intent := seedIntent(t, repo, from)
		historyBefore, _ := repo.ListTransitionsByEntity(EntityIntent, intent.ID)
		for _, to := range states {
			if to == from {
				continue
			}
			if len(ReasonsFor(from.State(), to.State())) > 0 {
				continue // permitted edge
			}
			_, _, err := eng.ApplyIntentTransition(TransitionCommand{
				EntityID: intent.ID, To: to.State(), Reason: ReasonCancelledByUser, Actor: ActorSystem,
			})
			if !isInvalidTransition(err) {
				t.Errorf("intent %s -> %s: expected invalid_transition, got %v", from, to, err)
			}
		}
		got, _ := repo.GetIntent(intent.ID)
		if got.State != from {
			t.Errorf("intent %s: state changed to %s on rejected transition", from, got.State)
		}
		historyAfter, _ := repo.ListTransitionsByEntity(EntityIntent, intent.ID)
		if len(historyAfter) != len(historyBefore) {
			t.Errorf("intent %s: rejected transition wrote an audit record", from)
		}
	}
}

func TestEngineRejectsWrongReasonAndSelfLoop(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	intent := seedIntent(t, repo, IntentWanted)
	// Wrong reason on a valid edge.
	_, _, err := eng.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonCancelledByUser, Actor: ActorSystem,
	})
	if !isInvalidTransition(err) {
		t.Errorf("wrong reason: expected invalid_transition, got %v", err)
	}
	// Self-loop.
	_, _, err = eng.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentWanted.State(), Reason: ReasonIntentCreated, Actor: ActorSystem,
	})
	if !isInvalidTransition(err) {
		t.Errorf("self-loop: expected invalid_transition, got %v", err)
	}
	// Resurrection from a terminal state.
	cancelled := seedIntent(t, repo, IntentCancelled)
	_, _, err = eng.ApplyIntentTransition(TransitionCommand{
		EntityID: cancelled.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered, Actor: ActorSystem,
	})
	if !isInvalidTransition(err) {
		t.Errorf("resurrection: expected invalid_transition, got %v", err)
	}
	if got, _ := repo.GetIntent(intent.ID); got.State != IntentWanted {
		t.Errorf("wanted intent state changed unexpectedly: %s", got.State)
	}
}

func isInvalidTransition(err error) bool {
	var ce *CommandError
	return errors.As(err, &ce) && ce.Kind == ErrKindInvalidTransition
}

func TestEngineDuplicateCommandReplays(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:100")
	first, res1, err := eng.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered,
		Actor: ActorSystem, IdempotencyKey: "webhook-1",
	})
	if err != nil || !res1.Applied {
		t.Fatalf("first apply: %v %+v", err, res1)
	}
	// Duplicate delivery (e.g. retry after lost response).
	_, res2, err := eng.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered,
		Actor: ActorSystem, IdempotencyKey: "webhook-1",
	})
	if err != nil {
		t.Fatalf("duplicate apply: %v", err)
	}
	if res2.Applied || res2.Transition == nil || res2.Transition.ID != res1.Transition.ID {
		t.Errorf("duplicate: expected replay of transition %d, got %+v", res1.Transition.ID, res2)
	}
	if first.State != IntentSearching {
		t.Errorf("replay must not change state: %s", first.State)
	}
	history, _ := repo.ListTransitionsByEntity(EntityIntent, intent.ID)
	if len(history) != 2 { // initial create + one transition
		t.Errorf("audit history: got %d transitions, want 2", len(history))
	}
}

func TestEngineRetryAfterTimeout(t *testing.T) {
	_, eng, _, _ := newEngineFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:101")
	if _, res, err := eng.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered,
		Actor: ActorSystem, IdempotencyKey: "sched-1",
	}); err != nil || !res.Applied {
		t.Fatalf("first apply: %v", err)
	}
	// Response lost; scheduler redelivers.
	_, res2, err := eng.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered,
		Actor: ActorSystem, IdempotencyKey: "sched-1",
	})
	if err != nil || res2.Applied {
		t.Fatalf("redelivery: expected clean replay, got %v %+v", err, res2)
	}
}

func TestEngineCompetingTerminalActions(t *testing.T) {
	_, eng, _, _ := newEngineFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:102")
	// Move to attempting so cancel vs complete compete from the same state.
	if _, _, err := eng.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered, Actor: ActorSystem,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentAttempting.State(), Reason: ReasonCandidateSelected, Actor: ActorSystem,
	}); err != nil {
		t.Fatal(err)
	}
	// Sequential competing commands: cancel first, then complete.
	_, resCancel, err := eng.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentCancelled.State(), Reason: ReasonCancelledByUser, Actor: ActorSystem,
	})
	if err != nil || !resCancel.Applied {
		t.Fatalf("cancel: %v", err)
	}
	_, _, err = eng.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentVerifying.State(), Reason: ReasonAttemptObservedComplete, Actor: ActorSystem,
	})
	if !isInvalidTransition(err) {
		t.Errorf("complete after cancel: expected invalid_transition, got %v", err)
	}
}

func TestEngineConcurrentCompetingCommands(t *testing.T) {
	_, eng, _, _ := newEngineFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:103")
	start := make(chan struct{})
	var wg sync.WaitGroup
	applied := make([]bool, 8)
	for i := 0; i < len(applied); i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, res, err := eng.ApplyIntentTransition(TransitionCommand{
				EntityID: intent.ID, To: IntentCancelled.State(), Reason: ReasonCancelledByUser, Actor: ActorSystem,
			})
			if err != nil {
				return // rejected loser
			}
			applied[idx] = res.Applied
		}(i)
	}
	close(start)
	wg.Wait()
	wins := 0
	for _, a := range applied {
		if a {
			wins++
		}
	}
	if wins != 1 {
		t.Errorf("exactly one competing command must win, got %d", wins)
	}
	got, err := eng.repo.GetIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != IntentCancelled {
		t.Errorf("intent state %s, want cancelled", got.State)
	}
}

func TestEngineCreateIntentDuplicateResolves(t *testing.T) {
	_, eng, _, _ := newEngineFixture(t)
	first := mustCreateIntentCmd(t, eng, "tmdb:200")
	again, created, err := eng.CreateIntent(CreateIntentCommand{
		MediaType: MediaTypeMovie, ExternalKey: "tmdb:200", Title: "Other",
		Year: 1999, Monitored: false, Actor: ActorSystem,
	})
	if err != nil {
		t.Fatalf("duplicate create: %v", err)
	}
	if created {
		t.Error("duplicate request must not create a second intent")
	}
	if again.ID != first.ID {
		t.Errorf("duplicate resolved to id %d, want %d", again.ID, first.ID)
	}
}

func TestEngineCreateSearchRunAtomicFailure(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	cancelled := seedIntent(t, repo, IntentCancelled)
	_, err := eng.CreateSearchRun(CreateSearchRunCommand{
		IntentID: cancelled.ID, Trigger: TriggerAuto, Query: "q", Actor: ActorSystem,
	})
	if !isInvalidTransition(err) {
		t.Fatalf("expected invalid_transition, got %v", err)
	}
	runs, _ := repo.ListSearchRunsByIntent(cancelled.ID)
	if len(runs) != 0 {
		t.Errorf("failed CreateSearchRun left %d runs behind", len(runs))
	}
}

func TestEngineCreateAttemptAtomicFailure(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	cancelled := seedIntent(t, repo, IntentCancelled)
	_, err := eng.CreateAttempt(CreateAttemptCommand{
		IntentID: cancelled.ID, InfoHash: "abc", IntentReason: ReasonCandidateSelected, Actor: ActorSystem,
	})
	if !isInvalidTransition(err) {
		t.Fatalf("expected invalid_transition, got %v", err)
	}
	attempts, _ := repo.ListAttemptsByIntent(cancelled.ID)
	if len(attempts) != 0 {
		t.Errorf("failed CreateAttempt left %d attempts behind", len(attempts))
	}
	if got, _ := repo.GetIntent(cancelled.ID); got.State != IntentCancelled {
		t.Errorf("intent state changed on failed command: %s", got.State)
	}
}

func TestEngineCreateAttemptSequences(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:201")
	if _, err := eng.CreateSearchRun(CreateSearchRunCommand{IntentID: intent.ID, Trigger: TriggerAuto, Query: "q", Actor: ActorSystem}); err != nil {
		t.Fatalf("create search run: %v", err)
	}
	for i := 1; i <= 3; i++ {
		// Between attempts the intent must return to a state from which a new
		// attempt may start: attempting -> wanted (failed_missing) -> searching.
		if i > 1 {
			if _, _, err := eng.ApplyIntentTransition(TransitionCommand{
				EntityID: intent.ID, To: IntentWanted.State(), Reason: ReasonAttemptFailedMissing, Actor: ActorSystem,
			}); err != nil {
				t.Fatalf("cycle %d to wanted: %v", i, err)
			}
			if _, _, err := eng.ApplyIntentTransition(TransitionCommand{
				EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered, Actor: ActorSystem,
			}); err != nil {
				t.Fatalf("cycle %d to searching: %v", i, err)
			}
		}
		a, err := eng.CreateAttempt(CreateAttemptCommand{
			IntentID: intent.ID, InfoHash: "h", SavePath: "/media", IntentReason: ReasonCandidateSelected, Actor: ActorSystem,
		})
		if err != nil {
			t.Fatalf("create attempt %d: %v", i, err)
		}
		if a.AttemptNumber != i {
			t.Errorf("attempt number %d, want %d", a.AttemptNumber, i)
		}
		if a.State != AttemptPending {
			t.Errorf("new attempt state %s, want pending", a.State)
		}
	}
	attempts, _ := repo.ListAttemptsByIntent(intent.ID)
	if len(attempts) != 3 {
		t.Errorf("got %d attempts, want 3", len(attempts))
	}
	if got, _ := repo.GetIntent(intent.ID); got.State != IntentAttempting {
		t.Errorf("intent state %s, want attempting", got.State)
	}
}

// Two intents (e.g. episodes in one season pack) must never download the same
// torrent independently; the rejected intent's state stays untouched.
func TestEngineCreateAttemptRejectsCrossIntentHashCollision(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	first := mustCreateIntentCmd(t, eng, "tmdb:901")
	second := mustCreateIntentCmd(t, eng, "tmdb:902")
	for _, in := range []*Intent{first, second} {
		if _, err := eng.CreateSearchRun(CreateSearchRunCommand{IntentID: in.ID, Trigger: TriggerAuto, Query: "q", Actor: ActorSystem}); err != nil {
			t.Fatalf("create search run for intent %d: %v", in.ID, err)
		}
	}
	firstAttempt, err := eng.CreateAttempt(CreateAttemptCommand{
		IntentID: first.ID, InfoHash: "sharedhash", IntentReason: ReasonCandidateSelected, Actor: ActorSystem,
	})
	if err != nil {
		t.Fatalf("create first attempt: %v", err)
	}
	_, err = eng.CreateAttempt(CreateAttemptCommand{
		IntentID: second.ID, InfoHash: "sharedhash", IntentReason: ReasonCandidateSelected, Actor: ActorSystem,
	})
	if !errors.Is(err, ErrAttemptInFlightElsewhere) {
		t.Fatalf("want ErrAttemptInFlightElsewhere, got %v", err)
	}
	attempts, _ := repo.ListAttemptsByIntent(second.ID)
	if len(attempts) != 0 {
		t.Errorf("collision attempt should not be created, got %d", len(attempts))
	}
	if got, _ := repo.GetIntent(second.ID); got.State != IntentSearching {
		t.Errorf("second intent state changed on rejected attempt: %s", got.State)
	}
	// Once the first attempt leaves the non-terminal set, the second intent's
	// selection is no longer blocked.
	if _, _, err := eng.ApplyAttemptTransition(TransitionCommand{EntityID: firstAttempt.ID, To: AttemptFailed.State(), Reason: ReasonAttemptAddFailed, Actor: ActorSystem}); err != nil {
		t.Fatalf("fail first attempt: %v", err)
	}
	if _, err := eng.CreateAttempt(CreateAttemptCommand{
		IntentID: second.ID, InfoHash: "sharedhash", IntentReason: ReasonCandidateSelected, Actor: ActorSystem,
	}); err != nil {
		t.Fatalf("create second attempt after first terminalized: %v", err)
	}
}

func TestEngineEventSubscriberPanicContained(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	pub := &recordingPublisher{panic: true}
	eng := NewEngine(repo, &fakeClock{now: testClock}, pub)
	intent := mustCreateIntentCmd(t, eng, "tmdb:300")
	if _, res, err := eng.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered, Actor: ActorSystem,
	}); err != nil || !res.Applied {
		t.Fatalf("transition with panicking subscriber: %v", err)
	}
	got, _ := repo.GetIntent(intent.ID)
	if got.State != IntentSearching {
		t.Errorf("state %s, want searching", got.State)
	}
	if _, _, err := eng.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentAttempting.State(), Reason: ReasonCandidateSelected, Actor: ActorSystem,
	}); err != nil {
		t.Errorf("subsequent command failed: %v", err)
	}
}

func TestEnginePublishesPostCommitEvents(t *testing.T) {
	repo, eng, _, pub := newEngineFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:301")
	if _, err := eng.CreateSearchRun(CreateSearchRunCommand{IntentID: intent.ID, Trigger: TriggerAuto, Query: "q", Actor: ActorSystem}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentCancelled.State(), Reason: ReasonCancelledByUser, Actor: ActorSystem,
	}); err != nil {
		t.Fatal(err)
	}
	events := pub.types()
	want := []string{
		EventIntentCreated,
		EventIntentTransitioned, // wanted -> searching
		EventSearchRunTransitioned,
		EventIntentTransitioned, // searching -> cancelled
	}
	if len(events) != len(want) {
		t.Fatalf("events %v, want %v", events, want)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Errorf("event[%d] = %s, want %s", i, events[i], want[i])
		}
	}
	_ = repo
}

func TestEngineRestartReconstruction(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	eng := NewEngine(repo, &fakeClock{now: testClock}, &recordingPublisher{})
	intent := mustCreateIntentCmd(t, eng, "tmdb:400")
	if _, res, err := eng.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered,
		Actor: ActorSystem, IdempotencyKey: "restart-key",
	}); err != nil || !res.Applied {
		t.Fatal(err)
	}
	if err := td.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	eng2 := NewEngine(NewRepository(reopened.DB), &fakeClock{now: testClock}, &recordingPublisher{})
	got, res2, err := eng2.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered,
		Actor: ActorSystem, IdempotencyKey: "restart-key",
	})
	if err != nil {
		t.Fatalf("replay after restart: %v", err)
	}
	if res2.Applied {
		t.Error("replay after restart must not re-apply")
	}
	if got.State != IntentSearching {
		t.Errorf("state after restart %s, want searching", got.State)
	}
	history, _ := eng2.repo.ListTransitionsByEntity(EntityIntent, intent.ID)
	if len(history) != 2 {
		t.Errorf("audit history after restart: %d, want 2", len(history))
	}
}

func TestRepositoryCASMismatch(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	intent := seedIntent(t, repo, IntentWanted)
	applied, err := repo.CompareAndSwapIntentState(intent.ID, string(IntentSearching), string(IntentAttempting), ReasonCandidateSelected, intent.PolicyVersion+1, testClock)
	if err != nil {
		t.Fatalf("cas: %v", err)
	}
	if applied {
		t.Error("CAS with a wrong expected state must not apply")
	}
	got, _ := repo.GetIntent(intent.ID)
	if got.State != IntentWanted {
		t.Errorf("state changed to %s despite failed CAS", got.State)
	}
	applied, err = repo.CompareAndSwapIntentState(intent.ID, string(IntentWanted), string(IntentSearching), ReasonSearchTriggered, intent.PolicyVersion+1, testClock)
	if err != nil || !applied {
		t.Fatalf("cas correct: %v %v", applied, err)
	}
}

func TestRepositoryWithTxRollsBackOnError(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	sentinel := errors.New("boom")
	err := repo.WithTx(func(tx *Repository) error {
		if err := tx.CreateIntent(newIntent(MediaTypeMovie, "tmdb:rollback")); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel, got %v", err)
	}
	if _, err := repo.GetIntentByExternalKey(MediaTypeMovie, "tmdb:rollback"); !errors.Is(err, ErrNotFound) {
		t.Errorf("rolled-back intent is visible: %v", err)
	}
}

// Two engines on one repository simulate competing processes; conflict and
// invalid_transition are both valid loser results.
func TestEngineTwoEnginesSharedRepoRace(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	clock := &fakeClock{now: testClock}
	engA := NewEngine(repo, clock, &recordingPublisher{})
	engB := NewEngine(repo, clock, &recordingPublisher{})
	intent := mustCreateIntentCmd(t, engA, "tmdb:500")

	start := make(chan struct{})
	results := make([]error, 2)
	var wg sync.WaitGroup
	for i, eng := range []*Engine{engA, engB} {
		wg.Add(1)
		go func(idx int, e *Engine) {
			defer wg.Done()
			<-start
			_, _, err := e.ApplyIntentTransition(TransitionCommand{
				EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered, Actor: ActorSystem,
			})
			results[idx] = err
		}(i, eng)
	}
	close(start)
	wg.Wait()

	applied := 0
	for _, err := range results {
		if err == nil {
			applied++
			continue
		}
		var ce *CommandError
		if !errors.As(err, &ce) || (ce.Kind != ErrKindConflict && ce.Kind != ErrKindInvalidTransition) {
			t.Errorf("loser error must be structured: %v", err)
		}
	}
	if applied != 1 {
		t.Errorf("exactly one engine must apply, got %d", applied)
	}
	got, _ := repo.GetIntent(intent.ID)
	if got.State != IntentSearching {
		t.Errorf("final state %s, want searching", got.State)
	}
}

func TestEngineRejectsEveryForbiddenAttemptTransition(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	states := []AttemptState{
		AttemptPending, AttemptQueued, AttemptActive, AttemptAwaitingVerification,
		AttemptVerifying, AttemptVerified, AttemptImported, AttemptFailed,
		AttemptCancelled, AttemptSuperseded,
	}
	for _, from := range states {
		intent := seedIntent(t, repo, IntentWanted)
		attempt := seedAttempt(t, repo, intent, from)
		for _, to := range states {
			if to == from {
				continue
			}
			if len(ReasonsFor(from.State(), to.State())) > 0 {
				continue // permitted edge
			}
			_, _, err := eng.ApplyAttemptTransition(TransitionCommand{
				EntityID: attempt.ID, To: to.State(), Reason: ReasonAttemptCancelledUser, Actor: ActorSystem,
			})
			if !isInvalidTransition(err) {
				t.Errorf("attempt %s -> %s: expected invalid_transition, got %v", from, to, err)
			}
		}
		if got, _ := repo.GetAttempt(attempt.ID); got.State != from {
			t.Errorf("attempt %s: state changed to %s on rejected transition", from, got.State)
		}
	}
}

func TestEngineRejectsEveryForbiddenSearchRunTransition(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	states := []SearchRunState{SearchRunning, SearchCompleted, SearchFailed, SearchCancelled}
	for _, from := range states {
		intent := seedIntent(t, repo, IntentWanted)
		run := seedSearchRun(t, repo, intent, from)
		for _, to := range states {
			if to == from {
				continue
			}
			if len(ReasonsFor(from.State(), to.State())) > 0 {
				continue // permitted edge
			}
			_, _, err := eng.ApplySearchRunTransition(TransitionCommand{
				EntityID: run.ID, To: to.State(), Reason: ReasonSearchCancelled, Actor: ActorSystem,
			})
			if !isInvalidTransition(err) {
				t.Errorf("search run %s -> %s: expected invalid_transition, got %v", from, to, err)
			}
		}
		if got, _ := repo.GetSearchRun(run.ID); got.State != from {
			t.Errorf("search run %s: state changed to %s on rejected transition", from, got.State)
		}
	}
}

func TestEngineTransitionNotFoundIsStructured(t *testing.T) {
	_, eng, _, _ := newEngineFixture(t)
	_, _, err := eng.ApplyIntentTransition(TransitionCommand{
		EntityID: 999999, To: IntentSearching.State(), Reason: ReasonSearchTriggered, Actor: ActorSystem,
	})
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Kind != ErrKindNotFound {
		t.Errorf("expected CommandError not_found, got %v", err)
	}
	_, _, err = eng.ApplyAttemptTransition(TransitionCommand{
		EntityID: 999999, To: AttemptQueued.State(), Reason: ReasonAttemptAddSucceeded, Actor: ActorSystem,
	})
	if !errors.As(err, &ce) || ce.Kind != ErrKindNotFound {
		t.Errorf("attempt not-found: expected CommandError not_found, got %v", err)
	}
	_, err = eng.CreateSearchRun(CreateSearchRunCommand{IntentID: 999999, Trigger: TriggerAuto, Query: "q", Actor: ActorSystem})
	if !errors.As(err, &ce) || ce.Kind != ErrKindNotFound {
		t.Errorf("create-search-run not-found: expected CommandError not_found, got %v", err)
	}
}

func TestEngineConcurrentDuplicateCreateResolves(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	clock := &fakeClock{now: testClock}
	engA := NewEngine(repo, clock, &recordingPublisher{})
	engB := NewEngine(repo, clock, &recordingPublisher{})

	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]struct {
		id      int64
		created bool
		err     error
	}, 2)
	for i, eng := range []*Engine{engA, engB} {
		wg.Add(1)
		go func(idx int, e *Engine) {
			defer wg.Done()
			<-start
			intent, created, err := e.CreateIntent(CreateIntentCommand{
				MediaType: MediaTypeMovie, ExternalKey: "tmdb:600", Title: "Race",
				Year: 2026, Monitored: true, QualityProfileID: 1,
				RootFolderPath: "/media", Actor: ActorSystem,
			})
			results[idx] = struct {
				id      int64
				created bool
				err     error
			}{intent.ID, created, err}
		}(i, eng)
	}
	close(start)
	wg.Wait()

	createdCount, createdIDs := 0, map[int64]bool{}
	for _, r := range results {
		if r.err != nil {
			t.Fatalf("duplicate-create race must not error, got %v", r.err)
		}
		if r.created {
			createdCount++
		}
		createdIDs[r.id] = true
	}
	if createdCount != 1 {
		t.Errorf("exactly one concurrent create must win, got %d", createdCount)
	}
	if len(createdIDs) != 1 {
		t.Errorf("both engines must resolve to the same intent, got ids %v", createdIDs)
	}
	all, _ := repo.ListIntents()
	if len(all) != 1 {
		t.Errorf("expected exactly one intent row, got %d", len(all))
	}
}

func TestEngineCreateSearchRunReplaysIdempotently(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:801")
	first, err := eng.CreateSearchRun(CreateSearchRunCommand{
		IntentID: intent.ID, Trigger: TriggerAuto, Query: "q", Actor: ActorSystem, IdempotencyKey: "sr-key",
	})
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	again, err := eng.CreateSearchRun(CreateSearchRunCommand{
		IntentID: intent.ID, Trigger: TriggerAuto, Query: "q", Actor: ActorSystem, IdempotencyKey: "sr-key",
	})
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if again.ID != first.ID {
		t.Errorf("replay returned run %d, want %d", again.ID, first.ID)
	}
	runs, _ := repo.ListSearchRunsByIntent(intent.ID)
	if len(runs) != 1 {
		t.Errorf("expected exactly one search run, got %d", len(runs))
	}
}

func TestEngineCreateAttemptReplaysIdempotently(t *testing.T) {
	repo, eng, _, _ := newEngineFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:802")
	if _, err := eng.CreateSearchRun(CreateSearchRunCommand{IntentID: intent.ID, Trigger: TriggerAuto, Query: "q", Actor: ActorSystem}); err != nil {
		t.Fatal(err)
	}
	first, err := eng.CreateAttempt(CreateAttemptCommand{
		IntentID: intent.ID, InfoHash: "h", SavePath: "/m", IntentReason: ReasonCandidateSelected,
		Actor: ActorSystem, IdempotencyKey: "att-key",
	})
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	again, err := eng.CreateAttempt(CreateAttemptCommand{
		IntentID: intent.ID, InfoHash: "h", SavePath: "/m", IntentReason: ReasonCandidateSelected,
		Actor: ActorSystem, IdempotencyKey: "att-key",
	})
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if again.ID != first.ID {
		t.Errorf("replay returned attempt %d, want %d", again.ID, first.ID)
	}
	attempts, _ := repo.ListAttemptsByIntent(intent.ID)
	if len(attempts) != 1 {
		t.Errorf("expected exactly one attempt, got %d", len(attempts))
	}
}

func TestEngineIdempotencyKeyKindMismatchRejected(t *testing.T) {
	_, eng, _, _ := newEngineFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:803")
	if _, err := eng.CreateSearchRun(CreateSearchRunCommand{IntentID: intent.ID, Trigger: TriggerAuto, Query: "q", Actor: ActorSystem, IdempotencyKey: "shared"}); err != nil {
		t.Fatal(err)
	}
	_, err := eng.CreateAttempt(CreateAttemptCommand{
		IntentID: intent.ID, InfoHash: "h", IntentReason: ReasonCandidateSelected,
		Actor: ActorSystem, IdempotencyKey: "shared",
	})
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Kind != ErrKindConflict {
		t.Errorf("key reuse across commands: got %v, want conflict", err)
	}
}

func TestEngineSearchRunTransitionStampsMetadata(t *testing.T) {
	repo, eng, clock, _ := newEngineFixture(t)
	intent := mustCreateIntentCmd(t, eng, "tmdb:804")
	run, err := eng.CreateSearchRun(CreateSearchRunCommand{IntentID: intent.ID, Trigger: TriggerAuto, Query: "q", Actor: ActorSystem})
	if err != nil {
		t.Fatal(err)
	}
	finished := clock.Now().Add(time.Hour)
	if _, _, err := eng.ApplySearchRunTransition(TransitionCommand{
		EntityID: run.ID, To: SearchCompleted.State(), Reason: ReasonSearchCompleted,
		Actor: ActorSystem, FinishedAt: finished, ErrorMsg: "",
	}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	got, err := repo.GetSearchRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != SearchCompleted {
		t.Errorf("state %s, want completed", got.State)
	}
	if !got.FinishedAt.Equal(finished) {
		t.Errorf("finished_at %v, want %v", got.FinishedAt, finished)
	}
	bad, err := eng.CreateSearchRun(CreateSearchRunCommand{IntentID: mustCreateIntentCmd(t, eng, "tmdb:805").ID, Trigger: TriggerAuto, Query: "q2", Actor: ActorSystem})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.ApplySearchRunTransition(TransitionCommand{
		EntityID: bad.ID, To: SearchFailed.State(), Reason: ReasonSearchFailed,
		Actor: ActorSystem, FinishedAt: finished, ErrorMsg: "indexer timeout",
	}); err != nil {
		t.Fatalf("fail: %v", err)
	}
	got, _ = repo.GetSearchRun(bad.ID)
	if got.State != SearchFailed || got.Error != "indexer timeout" {
		t.Errorf("failed run %+v missing error stamp", got)
	}
}

// seedAbandonableUpgrade records what the abandon path requires: the intent left
// fulfilled for a quality upgrade and still owns an imported attempt.
func seedAbandonableUpgrade(t *testing.T, repo *Repository, intent *Intent) {
	t.Helper()
	now := time.Now().UTC()
	if err := repo.AppendTransition(&Transition{EntityType: EntityIntent, EntityID: intent.ID, FromState: string(IntentFulfilled), ToState: string(IntentWanted), Reason: ReasonQualityUpgradeRequested, Actor: ActorSystem, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateAttempt(&DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, State: AttemptImported, Reason: ReasonAttemptImportCompleted}); err != nil {
		t.Fatal(err)
	}
}

// A replacement skips a candidate another intent is already downloading (a season
// pack) but still takes the next free one instead of giving up.
func TestReplacementSkipsOnlyTheCandidateInFlightElsewhere(t *testing.T) {
	repo, eng, clock, _ := newEngineFixture(t)
	mine := mustCreateIntentCmd(t, eng, "tmdb:903")
	other := mustCreateIntentCmd(t, eng, "tmdb:904")
	now := clock.Now()
	for _, entry := range []*CandidateReservoirEntry{
		{IntentID: mine.ID, InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Title: "Pack", Accepted: true, Rank: 1, Score: 50, PolicyVersion: 1, FirstSeenAt: now, LastSeenAt: now},
		{IntentID: mine.ID, InfoHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Title: "Single", Accepted: true, Rank: 2, Score: 40, PolicyVersion: 1, FirstSeenAt: now, LastSeenAt: now},
	} {
		if err := repo.UpsertReservoirEntry(entry); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.CreateAttempt(&DownloadAttempt{IntentID: other.ID, AttemptNumber: 1, InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", State: AttemptActive, Reason: ReasonAttemptObservedActive}); err != nil {
		t.Fatal(err)
	}
	entry, busy, err := firstReplacementNotInFlightElsewhere(repo, mine.ID, now)
	if err != nil {
		t.Fatalf("no replacement although rank 2 is free: %v (busy: %v)", err, busy)
	}
	if entry.Title != "Single" {
		t.Fatalf("replacement = %q, want the free rank-2 candidate", entry.Title)
	}
}
