package fulfillment

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

// hookClock runs deterministic test hooks at known domain-clock boundaries.
// Reconciliation reads the clock before List; the Engine reads it again before
// its guarded transaction; Scheduler reads it once more before retry storage.
type hookClock struct {
	mu    sync.Mutex
	now   time.Time
	calls int
	hooks map[int]func()
}

func (c *hookClock) Now() time.Time {
	c.mu.Lock()
	c.calls++
	hook := c.hooks[c.calls]
	now := c.now
	c.mu.Unlock()
	if hook != nil {
		hook()
	}
	return now
}

func (c *hookClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *hookClock) SetHooks(hooks map[int]func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = 0
	c.hooks = hooks
}

// fakeReconcileClient isolates the external downloader boundary while leaving
// repository, engine, and scheduler behavior real.
type fakeReconcileClient struct {
	name     string
	torrents []downloader.Torrent
	err      error
	onList   func()
	list     func(context.Context, downloader.ListFilter) ([]downloader.Torrent, error)

	mu        sync.Mutex
	listCalls int
	controls  int
}

func (c *fakeReconcileClient) Name() string { return c.name }

func (c *fakeReconcileClient) Capabilities() downloader.Capabilities {
	return downloader.Capabilities{}
}

func (c *fakeReconcileClient) Probe(context.Context) error { return nil }

func (c *fakeReconcileClient) Add(context.Context, string, downloader.AddOptions) error {
	c.control()
	return nil
}

func (c *fakeReconcileClient) Inspect(context.Context, string) (*downloader.Torrent, error) {
	c.control()
	return nil, nil
}

func (c *fakeReconcileClient) List(ctx context.Context, filter downloader.ListFilter) ([]downloader.Torrent, error) {
	c.mu.Lock()
	c.listCalls++
	list := c.list
	onList := c.onList
	torrents := append([]downloader.Torrent(nil), c.torrents...)
	err := c.err
	c.mu.Unlock()
	if list != nil {
		return list(ctx, filter)
	}
	if onList != nil {
		onList()
	}
	return torrents, err
}

func (c *fakeReconcileClient) GetFiles(context.Context, string) ([]downloader.FileInfo, error) {
	c.control()
	return nil, nil
}

func (c *fakeReconcileClient) Remove(context.Context, string, downloader.RemoveOptions) error {
	c.control()
	return nil
}

func (c *fakeReconcileClient) Pause(context.Context, ...string) error {
	c.control()
	return nil
}

func (c *fakeReconcileClient) Resume(context.Context, ...string) error {
	c.control()
	return nil
}

func (c *fakeReconcileClient) Recheck(context.Context, ...string) error {
	c.control()
	return nil
}

func (c *fakeReconcileClient) Reannounce(context.Context, ...string) error {
	c.control()
	return nil
}

func (c *fakeReconcileClient) SetQueuePriority(context.Context, string, downloader.QueuePriority) error {
	c.control()
	return nil
}

func (c *fakeReconcileClient) SetFilePriority(context.Context, string, []int, downloader.FilePriority) error {
	c.control()
	return nil
}

func (c *fakeReconcileClient) Trackers(context.Context, string) ([]downloader.TrackerStatus, error) {
	c.control()
	return nil, nil
}

func (c *fakeReconcileClient) control() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.controls++
}

func (c *fakeReconcileClient) calls() (list, controls int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.listCalls, c.controls
}

func newReconcileFixture(t *testing.T, client *fakeReconcileClient) (*Repository, *Engine, *fakeClock, *DownloaderReconciler) {
	t.Helper()
	repo, engine, clock, _ := newEngineFixture(t)
	reconciler, err := NewDownloaderReconciler(repo, engine, client, clock, time.Minute)
	if err != nil {
		t.Fatalf("new reconciler: %v", err)
	}
	return repo, engine, clock, reconciler
}

func seedQueuedReconcileAttempt(t *testing.T, engine *Engine, key, hash, savePath string) *DownloadAttempt {
	t.Helper()
	return seedQueuedReconcileAttemptMedia(t, engine, MediaTypeMovie, key, hash, savePath)
}

func seedQueuedReconcileAttemptMedia(t *testing.T, engine *Engine, mediaType MediaType, key, hash, savePath string) *DownloadAttempt {
	t.Helper()
	intent, created, err := engine.CreateIntent(CreateIntentCommand{
		MediaType: mediaType, ExternalKey: key, Title: "Reconcile Test", Year: 2026,
		Monitored: true, QualityProfileID: 1, RootFolderPath: "/media", Actor: ActorSystem,
	})
	if err != nil || !created {
		t.Fatalf("create intent: intent=%#v created=%t err=%v", intent, created, err)
	}
	if _, err := engine.CreateSearchRun(CreateSearchRunCommand{
		IntentID: intent.ID, Trigger: TriggerAuto, Query: "reconcile", Indexers: []string{"test"}, Actor: ActorSystem,
	}); err != nil {
		t.Fatalf("create search run: %v", err)
	}
	attempt, err := engine.CreateAttempt(CreateAttemptCommand{
		IntentID: intent.ID, InfoHash: hash, SavePath: savePath, IntentReason: ReasonCandidateSelected, Actor: ActorSystem,
	})
	if err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	if _, _, err := engine.ApplyAttemptTransition(TransitionCommand{
		EntityID: attempt.ID, To: AttemptQueued.State(), Reason: ReasonAttemptAddSucceeded, Actor: ActorSystem,
	}); err != nil {
		t.Fatalf("queue attempt: %v", err)
	}
	attempt, err = engine.repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get queued attempt: %v", err)
	}
	attempt.DownloaderHash = hash
	if err := engine.repo.UpdateAttempt(attempt); err != nil {
		t.Fatalf("set downloader hash: %v", err)
	}
	return attempt
}

func requireObservation(t *testing.T, repo *Repository, attemptID int64, status ObservationStatus, torrent downloader.Torrent) {
	t.Helper()
	got, err := repo.GetAttemptObservation(attemptID)
	if err != nil {
		t.Fatalf("get observation: %v", err)
	}
	if got.Status != status || !reflect.DeepEqual(got.Torrent, torrent) || !got.ObservedAt.Equal(testClock) {
		t.Fatalf("observation = %#v, want status=%s torrent=%#v at=%s", got, status, torrent, testClock)
	}
}

func TestDownloaderReconcilerReconcilesObservedAttemptStates(t *testing.T) {
	tests := []struct {
		name       string
		torrent    downloader.Torrent
		wantState  AttemptState
		wantReason string
	}{
		{
			name: "active torrent advances queued attempt", torrent: downloader.Torrent{Hash: "abc123", State: downloader.StateDownloading},
			wantState: AttemptActive, wantReason: ReasonAttemptObservedActive,
		},
		{
			name: "completed torrent awaits verification", torrent: downloader.Torrent{Hash: "abc123", State: downloader.StateSeeding, Progress: 1},
			wantState: AttemptAwaitingVerification, wantReason: ReasonAttemptObservedComplete,
		},
		{
			name: "lasting downloader error fails attempt", torrent: downloader.Torrent{Hash: "abc123", State: downloader.StateError},
			wantState: AttemptFailed, wantReason: ReasonAttemptFailedDownloaderError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakeReconcileClient{name: "test", torrents: []downloader.Torrent{tt.torrent}}
			repo, engine, clock, reconciler := newReconcileFixture(t, client)
			attempt := seedQueuedReconcileAttempt(t, engine, "state-"+tt.name, "abc123", "/downloads")
			wantLists := 1
			if tt.torrent.State == downloader.StateError {
				// An error fails only once it persisted for the no-progress window.
				clock.now = testClock.Add(-DefaultHealthPolicy().NoProgressWindow)
				if err := reconciler.Reconcile(context.Background()); err != nil {
					t.Fatalf("first reconcile: %v", err)
				}
				if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptQueued {
					t.Fatalf("attempt after first error sample = %s, want queued", got.State)
				}
				clock.now = testClock
				wantLists = 2
			}

			if err := reconciler.Reconcile(context.Background()); err != nil {
				t.Fatalf("reconcile: %v", err)
			}
			got, err := repo.GetAttempt(attempt.ID)
			if err != nil {
				t.Fatalf("get attempt: %v", err)
			}
			if got.State != tt.wantState || got.Reason != tt.wantReason {
				t.Fatalf("attempt = %s/%s, want %s/%s", got.State, got.Reason, tt.wantState, tt.wantReason)
			}
			requireObservation(t, repo, attempt.ID, ObservationPresent, tt.torrent)
			intent, err := repo.GetIntent(attempt.IntentID)
			if err != nil {
				t.Fatalf("get intent: %v", err)
			}
			if intent.State != IntentAttempting {
				t.Fatalf("intent state = %s, want attempting", intent.State)
			}
			if list, controls := client.calls(); list != wantLists || controls != 0 {
				t.Fatalf("list/control calls = %d/%d, want %d/0", list, controls, wantLists)
			}
		})
	}
}

func TestDownloaderReconcilerMissingTorrentFailsAttemptWithoutFulfilling(t *testing.T) {
	client := &fakeReconcileClient{name: "test"}
	repo, engine, clock, reconciler := newReconcileFixture(t, client)
	attempt := seedQueuedReconcileAttempt(t, engine, "missing", "abc123", "/downloads")

	for i := range missingConfirmLists {
		if i > 0 {
			clock.Advance(reconciler.Cadence())
		}
		if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptQueued {
			t.Fatalf("attempt replaced after %d missing lists, want %d", i, missingConfirmLists)
		}
		if err := reconciler.Reconcile(context.Background()); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
	}
	got, err := repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get attempt: %v", err)
	}
	if got.State != AttemptFailed || got.Reason != ReasonAttemptFailedMissing {
		t.Fatalf("attempt = %s/%s, want failed/%s", got.State, got.Reason, ReasonAttemptFailedMissing)
	}
	requireObservation(t, repo, attempt.ID, ObservationMissing, downloader.Torrent{})
	intent, err := repo.GetIntent(attempt.IntentID)
	if err != nil {
		t.Fatalf("get intent: %v", err)
	}
	if intent.State == IntentFulfilled {
		t.Fatal("missing torrent must not fulfill intent")
	}
}

func TestDownloaderReconcilerDispositionObservationFailureIsolatedAndRollsBack(t *testing.T) {
	tests := []struct {
		name        string
		torrents    []downloader.Torrent
		wantStatus  ObservationStatus
		wantTorrent downloader.Torrent
		wantReason  string
	}{
		{
			name:        "downloader error",
			torrents:    []downloader.Torrent{{Hash: "abc123", State: downloader.StateError, SavePath: "/downloads"}},
			wantStatus:  ObservationPresent,
			wantTorrent: downloader.Torrent{Hash: "abc123", State: downloader.StateError, SavePath: "/downloads"},
			wantReason:  ReasonAttemptFailedDownloaderError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakeReconcileClient{name: "test", torrents: tt.torrents}
			repo, engine, clock, reconciler := newReconcileFixture(t, client)
			attempt := seedQueuedReconcileAttempt(t, engine, "atomic-"+tt.name, "abc123", "/downloads")
			// The error has persisted for the no-progress window, so this pass
			// fails the attempt.
			clock.now = testClock.Add(-DefaultHealthPolicy().NoProgressWindow)
			if err := reconciler.Reconcile(context.Background()); err != nil {
				t.Fatalf("earlier reconcile: %v", err)
			}
			clock.now = testClock
			earlier, err := repo.GetAttemptObservation(attempt.ID)
			if err != nil {
				t.Fatal(err)
			}
			injected := errors.New("injected observation failure")
			fail := true
			reconciler.upsertObservation = func(repo *Repository, observation *AttemptObservation) error {
				if fail {
					return injected
				}
				return repo.UpsertAttemptObservation(observation)
			}

			// A per-attempt observation failure must not abort the pass: the
			// transition rolls back atomically (no partial state) and the
			// failure is recorded in the health projection instead.
			if err := reconciler.Reconcile(context.Background()); err != nil {
				t.Fatalf("first reconcile error = %v, want nil (isolated)", err)
			}
			got, err := repo.GetAttempt(attempt.ID)
			if err != nil {
				t.Fatalf("get rolled-back attempt: %v", err)
			}
			if got.State != AttemptQueued || got.Reason != ReasonAttemptAddSucceeded {
				t.Fatalf("attempt after failed observation = %s/%s, want queued/%s", got.State, got.Reason, ReasonAttemptAddSucceeded)
			}
			history, err := repo.ListTransitionsByEntity(EntityAttempt, attempt.ID)
			if err != nil {
				t.Fatalf("get rolled-back history: %v", err)
			}
			if len(history) != 2 {
				t.Fatalf("transitions after failed observation = %d, want create and queue only", len(history))
			}
			if got, err := repo.GetAttemptObservation(attempt.ID); err != nil || !got.ObservedAt.Equal(earlier.ObservedAt) {
				t.Fatalf("observation after failed transition = %#v, %v, want the earlier one", got, err)
			}
			health, err := repo.GetDownloaderHealth("test")
			if err != nil {
				t.Fatalf("get health: %v", err)
			}
			if health.State != "healthy" || health.Reason != "attempt_observation_failed" || !reflect.DeepEqual(health.AffectedAttemptIDs, []int64{attempt.ID}) {
				t.Fatalf("health = %#v, want healthy/attempt_observation_failed with the failed attempt recorded", health)
			}

			fail = false
			if err := reconciler.Reconcile(context.Background()); err != nil {
				t.Fatalf("retry reconcile: %v", err)
			}
			got, err = repo.GetAttempt(attempt.ID)
			if err != nil {
				t.Fatalf("get recovered attempt: %v", err)
			}
			if got.State != AttemptFailed || got.Reason != tt.wantReason {
				t.Fatalf("attempt after retry = %s/%s, want failed/%s", got.State, got.Reason, tt.wantReason)
			}
			history, err = repo.ListTransitionsByEntity(EntityAttempt, attempt.ID)
			if err != nil {
				t.Fatalf("get recovered history: %v", err)
			}
			if len(history) != 3 {
				t.Fatalf("transitions after retry = %d, want create, queue, and failed", len(history))
			}
			requireObservation(t, repo, attempt.ID, tt.wantStatus, tt.wantTorrent)
		})
	}
}

func TestDownloaderReconcilerPersistsNonPolicySnapshots(t *testing.T) {
	for _, torrent := range []downloader.Torrent{
		{Hash: "abc123", State: downloader.StateMetadata, RawState: "metaDL"},
		{Hash: "abc123", State: downloader.StatePaused, RawState: "pausedDL"},
		{Hash: "abc123", State: downloader.StateStalled, RawState: "stalledDL"},
	} {
		t.Run(string(torrent.State), func(t *testing.T) {
			client := &fakeReconcileClient{name: "test", torrents: []downloader.Torrent{torrent}}
			repo, engine, _, reconciler := newReconcileFixture(t, client)
			attempt := seedQueuedReconcileAttempt(t, engine, "snapshot-"+string(torrent.State), "abc123", "/downloads")

			if err := reconciler.Reconcile(context.Background()); err != nil {
				t.Fatalf("reconcile: %v", err)
			}
			got, err := repo.GetAttempt(attempt.ID)
			if err != nil {
				t.Fatalf("get attempt: %v", err)
			}
			if got.State != AttemptQueued {
				t.Fatalf("attempt state = %s, want queued", got.State)
			}
			requireObservation(t, repo, attempt.ID, ObservationPresent, torrent)
		})
	}
}

func TestDownloaderReconcilerTypedOutagePreservesAttemptsAndDegradesHealth(t *testing.T) {
	typedErr := &downloader.Error{Kind: downloader.ErrKindUnavailable, Op: "list", Msg: "offline"}
	client := &fakeReconcileClient{name: "test", err: typedErr}
	repo, engine, _, reconciler := newReconcileFixture(t, client)
	attempt := seedQueuedReconcileAttempt(t, engine, "outage", "abc123", "/downloads")

	err := reconciler.Reconcile(context.Background())
	if !errors.Is(err, typedErr) {
		t.Fatalf("reconcile error = %v, want typed downloader error", err)
	}
	got, err := repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get attempt: %v", err)
	}
	if got.State != AttemptQueued {
		t.Fatalf("attempt state = %s, want queued", got.State)
	}
	health, err := repo.GetDownloaderHealth("test")
	if err != nil {
		t.Fatalf("get health: %v", err)
	}
	if health.State != "degraded" || health.Reason != string(downloader.ErrKindUnavailable) || !reflect.DeepEqual(health.AffectedAttemptIDs, []int64{attempt.ID}) {
		t.Fatalf("health = %#v", health)
	}
}

func TestDownloaderReconcilerOutageRetainsLastSuccessfulContact(t *testing.T) {
	client := &fakeReconcileClient{name: "test"}
	repo, engine, clock, reconciler := newReconcileFixture(t, client)
	seedQueuedReconcileAttempt(t, engine, "outage-after-success", "abc123", "/downloads")
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("initial reconcile: %v", err)
	}
	clock.Advance(time.Minute)
	typedErr := &downloader.Error{Kind: downloader.ErrKindUnavailable, Op: "list", Msg: "offline"}
	client.mu.Lock()
	client.err = typedErr
	client.mu.Unlock()

	if err := reconciler.Reconcile(context.Background()); !errors.Is(err, typedErr) {
		t.Fatalf("outage error = %v, want typed downloader error", err)
	}
	health, err := repo.GetDownloaderHealth("test")
	if err != nil {
		t.Fatalf("get health: %v", err)
	}
	if !health.LastSuccessAt.Equal(testClock) || !health.LastAttemptAt.Equal(testClock.Add(time.Minute)) {
		t.Fatalf("health contacts = success %s attempt %s", health.LastSuccessAt, health.LastAttemptAt)
	}
}

func TestDownloaderReconcilerReportsConflictsAndOwnedOrphans(t *testing.T) {
	client := &fakeReconcileClient{name: "test", torrents: []downloader.Torrent{
		{Hash: "ABC123", State: downloader.StateQueued, SavePath: "/other"},
		{Hash: "orphan-b", Tags: []string{"arrgo"}},
		{Hash: "ORPHAN-A", Tags: []string{"other", "arrgo"}},
		{Hash: "terminal", Tags: []string{"arrgo"}},
	}}
	repo, engine, _, reconciler := newReconcileFixture(t, client)
	attempt := seedQueuedReconcileAttempt(t, engine, "conflict", "abc123", "/downloads")
	terminal := seedQueuedReconcileAttempt(t, engine, "terminal", "terminal", "/downloads")
	if _, _, err := engine.ApplyAttemptTransition(TransitionCommand{
		EntityID: terminal.ID, To: AttemptFailed.State(), Reason: ReasonAttemptFailedMissing, Actor: ActorSystem,
	}); err != nil {
		t.Fatalf("fail terminal attempt: %v", err)
	}

	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	health, err := repo.GetDownloaderHealth("test")
	if err != nil {
		t.Fatalf("get health: %v", err)
	}
	if health.State != "healthy" || health.Reason != "save_path_conflict" {
		t.Fatalf("health state/reason = %s/%s", health.State, health.Reason)
	}
	if !reflect.DeepEqual(health.AffectedAttemptIDs, []int64{attempt.ID}) {
		t.Fatalf("affected attempts = %v", health.AffectedAttemptIDs)
	}
	if !reflect.DeepEqual(health.OrphanHashes, []string{"orphan-a", "orphan-b"}) {
		t.Fatalf("orphan hashes = %v", health.OrphanHashes)
	}
}

func TestDownloaderReconcilerHashIdentityHandlesRenamesAndDuplicates(t *testing.T) {
	torrent := downloader.Torrent{Hash: "ABC123", Name: "renamed", State: downloader.StateDownloading}
	client := &fakeReconcileClient{name: "test", torrents: []downloader.Torrent{torrent, torrent}}
	repo, engine, _, reconciler := newReconcileFixture(t, client)
	attempt := seedQueuedReconcileAttempt(t, engine, "rename", "abc123", "/downloads")

	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got, err := repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get attempt: %v", err)
	}
	if got.State != AttemptActive {
		t.Fatalf("attempt state = %s, want active", got.State)
	}
	requireObservation(t, repo, attempt.ID, ObservationPresent, torrent)
	history, err := repo.ListTransitionsByEntity(EntityAttempt, attempt.ID)
	if err != nil {
		t.Fatalf("attempt history: %v", err)
	}
	if len(history) != 3 {
		t.Fatalf("attempt transitions = %d, want create, queue, active", len(history))
	}
}

func TestDownloaderReconcilerCancellationRaceDoesNotResurrectAttempt(t *testing.T) {
	client := &fakeReconcileClient{name: "test", torrents: []downloader.Torrent{{Hash: "abc123", State: downloader.StateDownloading}}}
	repo, engine, _, reconciler := newReconcileFixture(t, client)
	attempt := seedQueuedReconcileAttempt(t, engine, "cancel-race", "abc123", "/downloads")
	client.onList = func() {
		_, _, err := engine.ApplyAttemptTransition(TransitionCommand{
			EntityID: attempt.ID, To: AttemptCancelled.State(), Reason: ReasonAttemptCancelledUser, Actor: ActorSystem,
		})
		if err != nil {
			t.Errorf("cancel during list: %v", err)
		}
	}

	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got, err := repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get attempt: %v", err)
	}
	if got.State != AttemptCancelled {
		t.Fatalf("attempt state = %s, want cancelled", got.State)
	}
}

func TestDownloaderReconcilerDiscardsStaleMissingPoll(t *testing.T) {
	firstListed := make(chan struct{})
	releaseFirst := make(chan struct{})
	var listCalls atomic.Int32
	present := downloader.Torrent{Hash: "abc123", State: downloader.StateDownloading, SavePath: "/other"}
	client := &fakeReconcileClient{name: "test", list: func(context.Context, downloader.ListFilter) ([]downloader.Torrent, error) {
		switch listCalls.Add(1) {
		case 1:
			close(firstListed)
			<-releaseFirst
			return nil, nil
		case 2:
			return []downloader.Torrent{present}, nil
		default:
			return nil, errors.New("unexpected downloader list")
		}
	}}
	repo, engine, _, reconciler := newReconcileFixture(t, client)
	attempt := seedQueuedReconcileAttempt(t, engine, "stale-missing", "abc123", "/downloads")

	firstDone := make(chan error, 1)
	go func() { firstDone <- reconciler.Reconcile(context.Background()) }()
	<-firstListed

	secondDone := make(chan error, 1)
	go func() { secondDone <- reconciler.Reconcile(context.Background()) }()
	select {
	case err := <-secondDone:
		if err != nil {
			t.Fatalf("present reconcile: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("present reconcile did not complete")
	}

	active, err := repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get active attempt: %v", err)
	}
	if active.State != AttemptActive {
		t.Fatalf("attempt state after present poll = %s, want active", active.State)
	}
	requireObservation(t, repo, attempt.ID, ObservationPresent, present)
	health, err := repo.GetDownloaderHealth("test")
	if err != nil {
		t.Fatalf("get health after present poll: %v", err)
	}
	if health.Reason != "save_path_conflict" || !reflect.DeepEqual(health.AffectedAttemptIDs, []int64{attempt.ID}) {
		t.Fatalf("health after present poll = %#v", health)
	}

	close(releaseFirst)
	if err := <-firstDone; err != nil {
		t.Fatalf("stale reconcile: %v", err)
	}
	got, err := repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get final attempt: %v", err)
	}
	if got.State != AttemptActive {
		t.Fatalf("attempt state after stale poll = %s, want active", got.State)
	}
	requireObservation(t, repo, attempt.ID, ObservationPresent, present)
	health, err = repo.GetDownloaderHealth("test")
	if err != nil {
		t.Fatalf("get final health: %v", err)
	}
	if health.Reason != "save_path_conflict" || !reflect.DeepEqual(health.AffectedAttemptIDs, []int64{attempt.ID}) {
		t.Fatalf("health after stale poll = %#v", health)
	}
}

func TestDownloaderReconcilerDiscardsStaleTypedOutage(t *testing.T) {
	firstListed := make(chan struct{})
	releaseFirst := make(chan struct{})
	var listCalls atomic.Int32
	typedErr := &downloader.Error{Kind: downloader.ErrKindUnavailable, Op: "list", Msg: "offline"}
	present := downloader.Torrent{Hash: "abc123", State: downloader.StateDownloading}
	client := &fakeReconcileClient{name: "test", list: func(context.Context, downloader.ListFilter) ([]downloader.Torrent, error) {
		switch listCalls.Add(1) {
		case 1:
			close(firstListed)
			<-releaseFirst
			return nil, typedErr
		case 2:
			return []downloader.Torrent{present}, nil
		default:
			return nil, errors.New("unexpected downloader list")
		}
	}}
	repo, engine, _, reconciler := newReconcileFixture(t, client)
	attempt := seedQueuedReconcileAttempt(t, engine, "stale-outage", "abc123", "/downloads")

	firstDone := make(chan error, 1)
	go func() { firstDone <- reconciler.Reconcile(context.Background()) }()
	<-firstListed
	secondDone := make(chan error, 1)
	go func() { secondDone <- reconciler.Reconcile(context.Background()) }()
	select {
	case err := <-secondDone:
		if err != nil {
			t.Fatalf("present reconcile: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("present reconcile did not complete")
	}

	close(releaseFirst)
	if err := <-firstDone; !errors.Is(err, typedErr) {
		t.Fatalf("stale outage reconcile error = %v, want typed downloader error", err)
	}
	health, err := repo.GetDownloaderHealth("test")
	if err != nil {
		t.Fatalf("get health: %v", err)
	}
	if health.State != "healthy" || health.Reason != "save_path_conflict" || !reflect.DeepEqual(health.AffectedAttemptIDs, []int64{attempt.ID}) {
		t.Fatalf("health after stale outage = %#v", health)
	}
	requireObservation(t, repo, attempt.ID, ObservationPresent, present)
}

func TestDownloaderReconcilerCancellationWhileWaitingForApplyGate(t *testing.T) {
	applyStarted := make(chan struct{})
	releaseApply := make(chan struct{})
	secondListed := make(chan struct{})
	var listCalls atomic.Int32
	torrent := downloader.Torrent{Hash: "abc123", State: downloader.StateDownloading}
	client := &fakeReconcileClient{name: "test", list: func(context.Context, downloader.ListFilter) ([]downloader.Torrent, error) {
		if listCalls.Add(1) == 2 {
			close(secondListed)
		}
		return []downloader.Torrent{torrent}, nil
	}}
	repo, engine, _, reconciler := newReconcileFixture(t, client)
	attempt := seedQueuedReconcileAttempt(t, engine, "apply-gate-cancel", "abc123", "/downloads")
	var blockFirstObservation sync.Once
	reconciler.upsertObservation = func(repo *Repository, observation *AttemptObservation) error {
		blockFirstObservation.Do(func() {
			close(applyStarted)
			<-releaseApply
		})
		return repo.UpsertAttemptObservation(observation)
	}

	firstDone := make(chan error, 1)
	go func() { firstDone <- reconciler.Reconcile(context.Background()) }()
	<-applyStarted

	ctx, cancel := context.WithCancel(context.Background())
	secondDone := make(chan error, 1)
	go func() { secondDone <- reconciler.Reconcile(ctx) }()
	<-secondListed
	cancel()
	select {
	case err := <-secondDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled reconcile error = %v, want context canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled reconcile did not return")
	}

	close(releaseApply)
	if err := <-firstDone; err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	got, err := repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get attempt: %v", err)
	}
	if got.State != AttemptActive {
		t.Fatalf("attempt state = %s, want active", got.State)
	}
}

func TestDownloaderReconcilerHealthFailureIsolatedAndRetried(t *testing.T) {
	client := &fakeReconcileClient{name: "test", torrents: []downloader.Torrent{{Hash: "abc123", State: downloader.StateDownloading, SavePath: "/downloads"}}}
	repo, engine, _, reconciler := newReconcileFixture(t, client)
	attempt := seedQueuedReconcileAttempt(t, engine, "health-failure", "abc123", "/downloads")
	injected := errors.New("health persistence failed")
	reconciler.evaluateHealth = func(*AttemptObservation) error { return injected }
	// A health-persistence failure for one attempt must not abort the pass: it
	// is recorded durably and the transition is retried on the next pass.
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile error = %v, want nil (isolated)", err)
	}
	got, err := repo.GetAttempt(attempt.ID)
	if err != nil || got.State != AttemptQueued {
		t.Fatalf("attempt = %#v, want queued (transition deferred); err = %v", got, err)
	}
	if _, err := repo.GetAttemptObservation(attempt.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("observation = %v, want absent", err)
	}
	health, err := repo.GetDownloaderHealth("test")
	if err != nil {
		t.Fatalf("get health: %v", err)
	}
	if health.Reason != "attempt_observation_failed" || !reflect.DeepEqual(health.AffectedAttemptIDs, []int64{attempt.ID}) {
		t.Fatalf("health = %#v, want the failed evaluation recorded", health)
	}
}

func TestDownloaderReconcilerCancellationDuringEvaluationIsNoOp(t *testing.T) {
	client := &fakeReconcileClient{name: "test", torrents: []downloader.Torrent{{Hash: "abc123", State: downloader.StateDownloading}}}
	repo, engine, _, reconciler := newReconcileFixture(t, client)
	attempt := seedQueuedReconcileAttempt(t, engine, "health-cancel-race", "abc123", "/downloads")
	reconciler.evaluateHealth = func(observation *AttemptObservation) error {
		if _, _, err := engine.ApplyAttemptTransition(TransitionCommand{EntityID: attempt.ID, To: AttemptCancelled.State(), Reason: ReasonAttemptCancelledUser, Actor: Actor("user:test")}); err != nil {
			return err
		}
		_, err := reconciler.healthEvaluator.Evaluate(observation)
		return err
	}
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile error = %v", err)
	}
	if _, err := repo.GetAttemptHealth(attempt.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancelled health = %v, want absent", err)
	}
	if _, err := repo.GetAttemptObservation(attempt.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancelled observation = %v, want absent", err)
	}
}

func TestDownloaderReconcilerCancellationAfterApplyGateDoesNotWrite(t *testing.T) {
	client := &fakeReconcileClient{name: "test", torrents: []downloader.Torrent{{Hash: "abc123", State: downloader.StateMetadata}}}
	repo, engine, _, reconciler := newReconcileFixture(t, client)
	attempt := seedQueuedReconcileAttempt(t, engine, "apply-gate-admitted-cancel", "abc123", "/downloads")
	admitted := make(chan struct{})
	release := make(chan struct{})
	reconciler.afterApplyGate = func() {
		close(admitted)
		<-release
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- reconciler.Reconcile(ctx) }()
	<-admitted
	cancel()
	close(release)

	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled reconcile error = %v, want context canceled", err)
	}
	got, err := repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get attempt: %v", err)
	}
	if got.State != AttemptQueued || got.Reason != ReasonAttemptAddSucceeded {
		t.Fatalf("attempt = %s/%s, want queued/%s", got.State, got.Reason, ReasonAttemptAddSucceeded)
	}
	history, err := repo.ListTransitionsByEntity(EntityAttempt, attempt.ID)
	if err != nil {
		t.Fatalf("list attempt transitions: %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("attempt transitions = %d, want create and queue only", len(history))
	}
	if _, err := repo.GetAttemptObservation(attempt.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("observation after cancellation = %v, want absent", err)
	}
	if _, err := repo.GetDownloaderHealth("test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("health after cancellation = %v, want absent", err)
	}
}

func TestDownloaderReconcilerSuppressesOnlyGuardedCASConflicts(t *testing.T) {
	casRace := &CommandError{
		Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: 1,
		From: string(AttemptQueued), To: string(AttemptActive), Reason: ReasonAttemptObservedActive,
		Message: "entity attempt 1 changed concurrently",
	}
	if !isStaleTransition(casRace) {
		t.Fatal("guarded CAS conflict was not suppressed")
	}

	busy := &CommandError{
		Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: 1,
		Message: "database busy: database is locked",
	}
	if isStaleTransition(busy) {
		t.Fatal("SQLite busy conflict was suppressed instead of propagated")
	}

	internalConflict := &CommandError{
		Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: 1,
		Message: "idempotency key collision",
	}
	if isStaleTransition(internalConflict) {
		t.Fatal("internal conflict was suppressed instead of propagated")
	}
}

func TestDownloaderReconcilerBusyTransitionIsolatedAndGlobalCadenceHeld(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	clock := &hookClock{now: testClock}
	engine := NewEngine(repo, clock, &recordingPublisher{})
	client := &fakeReconcileClient{name: "test", torrents: []downloader.Torrent{{Hash: "abc123", State: downloader.StateDownloading}}}
	reconciler, err := NewDownloaderReconciler(repo, engine, client, clock, time.Minute)
	if err != nil {
		t.Fatalf("new reconciler: %v", err)
	}
	attempt := seedQueuedReconcileAttempt(t, engine, "busy-retry", "abc123", "/downloads")
	scheduler := NewScheduler(repo, clock)
	reconciler.Register(scheduler)
	if err := reconciler.EnsureScheduled(); err != nil {
		t.Fatalf("ensure scheduled: %v", err)
	}

	repo.db.SetConnMaxLifetime(0)
	repo.db.SetMaxOpenConns(1)
	if _, err := repo.db.Exec("PRAGMA busy_timeout = 1"); err != nil {
		t.Fatalf("set repository busy timeout: %v", err)
	}
	lockDB, err := sql.Open("sqlite3", td.path)
	if err != nil {
		t.Fatalf("open lock database: %v", err)
	}
	t.Cleanup(func() { _ = lockDB.Close() })
	if _, err := lockDB.Exec("PRAGMA busy_timeout = 1"); err != nil {
		t.Fatalf("set lock busy timeout: %v", err)
	}
	var lockErr, releaseErr error
	clock.SetHooks(map[int]func(){
		3: func() { _, lockErr = lockDB.Exec("BEGIN IMMEDIATE") },
		4: func() { _, releaseErr = lockDB.Exec("ROLLBACK") },
	})

	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatalf("process busy reconciliation: %v", err)
	}
	if lockErr != nil {
		t.Fatalf("acquire immediate lock: %v", lockErr)
	}
	if releaseErr != nil {
		t.Fatalf("release immediate lock: %v", releaseErr)
	}
	items, err := repo.ListWorkItems()
	if err != nil {
		t.Fatalf("list retry work: %v", err)
	}
	// The busy transition is a per-attempt failure: the pass continues and the
	// global cadence reschedules to the normal interval instead of spending a
	// bounded retry (which would terminal-fail the sole global item).
	if len(items) != 1 || items[0].State != WorkPending || items[0].Attempts != 0 || !items[0].RunAt.Equal(testClock.Add(time.Minute)) {
		t.Fatalf("work after busy transition = %#v, want pending normal interval without retries", items)
	}
	got, err := repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get queued attempt: %v", err)
	}
	if got.State != AttemptQueued {
		t.Fatalf("attempt state after busy transition = %s, want queued", got.State)
	}
	if _, err := repo.GetAttemptObservation(attempt.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("observation after busy transition = %v, want absent until transition retry", err)
	}

	clock.Advance(time.Minute)
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatalf("process retry after lock release: %v", err)
	}
	got, err = repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get recovered attempt: %v", err)
	}
	if got.State != AttemptActive {
		t.Fatalf("attempt state after retry = %s, want active", got.State)
	}
}

func TestDownloaderReconcilerRepeatedObservationIsIdempotent(t *testing.T) {
	torrent := downloader.Torrent{Hash: "abc123", State: downloader.StateDownloading}
	client := &fakeReconcileClient{name: "test", torrents: []downloader.Torrent{torrent}}
	repo, engine, _, reconciler := newReconcileFixture(t, client)
	attempt := seedQueuedReconcileAttempt(t, engine, "repeat", "abc123", "/downloads")

	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	history, err := repo.ListTransitionsByEntity(EntityAttempt, attempt.ID)
	if err != nil {
		t.Fatalf("attempt history: %v", err)
	}
	if len(history) != 3 {
		t.Fatalf("attempt transitions = %d, want create, queue, active", len(history))
	}
	if list, controls := client.calls(); list != 2 || controls != 0 {
		t.Fatalf("list/control calls = %d/%d, want 2/0", list, controls)
	}
}

func TestDownloaderReconcilerSchedulesRecurringWorkAndProjectsNextAction(t *testing.T) {
	client := &fakeReconcileClient{name: "test"}
	repo, engine, clock, reconciler := newReconcileFixture(t, client)
	if reconciler.interval != time.Minute {
		t.Fatalf("interval = %s, want 1m", reconciler.interval)
	}
	scheduler := NewScheduler(repo, clock)
	reconciler.Register(scheduler)
	if err := reconciler.EnsureScheduled(); err != nil {
		t.Fatalf("ensure scheduled: %v", err)
	}
	if err := reconciler.EnsureScheduled(); err != nil {
		t.Fatalf("ensure scheduled duplicate: %v", err)
	}
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatalf("process scheduled reconcile: %v", err)
	}
	health, err := reconciler.DownloaderHealth()
	if err != nil {
		t.Fatalf("downloader health: %v", err)
	}
	if !health.NextActionAt.Equal(testClock.Add(time.Minute)) {
		t.Fatalf("next action = %s, want %s", health.NextActionAt, testClock.Add(time.Minute))
	}

	tooFast, err := NewDownloaderReconciler(repo, engine, client, clock, time.Second)
	if err != nil {
		t.Fatalf("new configured reconciler: %v", err)
	}
	if tooFast.interval != time.Second {
		t.Fatalf("configured interval = %s, want 1s", tooFast.interval)
	}
	if _, err := NewDownloaderReconciler(repo, engine, client, clock, 0); err == nil {
		t.Fatal("zero interval accepted")
	}
}

func TestDownloaderReconcilerStartupMakesExistingGlobalWorkDue(t *testing.T) {
	client := &fakeReconcileClient{name: "test"}
	repo, _, clock, reconciler := newReconcileFixture(t, client)
	scheduler := NewScheduler(repo, clock)
	reconciler.Register(scheduler)
	future := clock.Now().Add(30 * time.Minute)
	if _, err := scheduler.EnqueueGlobal(WorkKindDownloaderReconcile, nil, future, 0); err != nil {
		t.Fatal(err)
	}

	if err := reconciler.EnsureScheduled(); err != nil {
		t.Fatal(err)
	}
	items, err := repo.ListWorkItems()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || !items[0].RunAt.Equal(clock.Now()) {
		t.Fatalf("work = %#v, want existing global reconcile due at startup", items)
	}
}

func TestDownloaderReconcilerRecurringTypedOutageKeepsNormalInterval(t *testing.T) {
	typedErr := &downloader.Error{Kind: downloader.ErrKindUnavailable, Op: "list", Msg: "offline"}
	client := &fakeReconcileClient{name: "test", err: typedErr}
	repo, _, clock, reconciler := newReconcileFixture(t, client)
	scheduler := NewScheduler(repo, clock)
	reconciler.Register(scheduler)
	if err := reconciler.EnsureScheduled(); err != nil {
		t.Fatalf("ensure scheduled: %v", err)
	}
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatalf("process outage: %v", err)
	}
	items, err := repo.ListWorkItems()
	if err != nil {
		t.Fatalf("list work: %v", err)
	}
	if len(items) != 1 || items[0].State != WorkPending || items[0].Attempts != 0 || !items[0].RunAt.Equal(testClock.Add(time.Minute)) {
		t.Fatalf("work = %#v, want pending normal interval without retries", items)
	}
}

func TestDownloaderReconcilerRecurringStaleTypedOutageKeepsNormalInterval(t *testing.T) {
	firstListed := make(chan struct{})
	releaseFirst := make(chan struct{})
	var listCalls atomic.Int32
	typedErr := &downloader.Error{Kind: downloader.ErrKindUnavailable, Op: "list", Msg: "offline"}
	present := downloader.Torrent{Hash: "abc123", State: downloader.StateDownloading, SavePath: "/downloads"}
	client := &fakeReconcileClient{name: "test", list: func(context.Context, downloader.ListFilter) ([]downloader.Torrent, error) {
		switch listCalls.Add(1) {
		case 1:
			close(firstListed)
			<-releaseFirst
			return nil, typedErr
		case 2:
			return []downloader.Torrent{present}, nil
		default:
			return nil, errors.New("unexpected downloader list")
		}
	}}
	repo, engine, clock, reconciler := newReconcileFixture(t, client)
	seedQueuedReconcileAttempt(t, engine, "recurring-stale-outage", "abc123", "/downloads")
	scheduler := NewScheduler(repo, clock)
	reconciler.Register(scheduler)
	if err := reconciler.EnsureScheduled(); err != nil {
		t.Fatalf("ensure scheduled: %v", err)
	}

	processed := make(chan error, 1)
	go func() {
		_, err := scheduler.ProcessDue(context.Background())
		processed <- err
	}()
	<-firstListed
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("newer reconcile: %v", err)
	}
	close(releaseFirst)
	if err := <-processed; err != nil {
		t.Fatalf("process stale outage: %v", err)
	}

	items, err := repo.ListWorkItems()
	if err != nil {
		t.Fatalf("list work: %v", err)
	}
	if len(items) != 1 || items[0].State != WorkPending || items[0].Attempts != 0 || !items[0].RunAt.Equal(testClock.Add(time.Minute)) {
		t.Fatalf("work = %#v, want pending normal interval without retries", items)
	}
}

func TestDownloaderReconcilerRecurringInternalErrorKeepsGlobalCadence(t *testing.T) {
	client := &fakeReconcileClient{name: "test", err: errors.New("repository invariant failed")}
	repo, _, clock, reconciler := newReconcileFixture(t, client)
	scheduler := NewScheduler(repo, clock)
	reconciler.Register(scheduler)
	if err := reconciler.EnsureScheduled(); err != nil {
		t.Fatalf("ensure scheduled: %v", err)
	}
	// Repeated non-downloader failures must never spend the retry budget or
	// terminal-fail the sole global item: the cadence reschedules instead, so
	// later movie observations are never permanently blocked.
	for pass := 0; pass < 4; pass++ {
		if _, err := scheduler.ProcessDue(context.Background()); err != nil {
			t.Fatalf("process internal failure pass %d: %v", pass, err)
		}
		items, err := repo.ListWorkItems()
		if err != nil {
			t.Fatalf("list work: %v", err)
		}
		if len(items) != 1 || items[0].State != WorkPending || items[0].Attempts != 0 || !items[0].RunAt.Equal(clock.Now().Add(time.Minute)) {
			t.Fatalf("work after pass %d = %#v, want pending normal interval without retries", pass, items)
		}
		clock.Advance(time.Minute)
	}
}

func TestDownloaderReconcilerBadAttemptDoesNotBlockLaterAttempt(t *testing.T) {
	client := &fakeReconcileClient{name: "test", torrents: []downloader.Torrent{
		{Hash: "bad-tv", State: downloader.StateDownloading, SavePath: "/tv"},
		{Hash: "good-movie", State: downloader.StateSeeding, Progress: 1, SavePath: "/movies"},
	}}
	repo, engine, _, reconciler := newReconcileFixture(t, client)
	// The stuck TV attempt is seeded first so it is processed before the movie.
	tv := seedQueuedReconcileAttemptMedia(t, engine, MediaTypeShow, "tv-stuck", "bad-tv", "/tv")
	movie := seedQueuedReconcileAttempt(t, engine, "movie-good", "good-movie", "/movies")

	injected := errors.New("injected per-attempt observation failure")
	reconciler.upsertObservation = func(repo *Repository, observation *AttemptObservation) error {
		if observation.AttemptID == tv.ID {
			return injected
		}
		return repo.UpsertAttemptObservation(observation)
	}

	// The bad TV attempt must not abort the pass: Reconcile succeeds and the
	// movie behind it is observed to completion in the same pass.
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile with bad TV attempt = %v, want nil (isolated)", err)
	}
	got, err := repo.GetAttempt(movie.ID)
	if err != nil {
		t.Fatalf("get movie attempt: %v", err)
	}
	if got.State != AttemptAwaitingVerification || got.Reason != ReasonAttemptObservedComplete {
		t.Fatalf("movie attempt = %s/%s, want awaiting_verification/%s", got.State, got.Reason, ReasonAttemptObservedComplete)
	}
	requireObservation(t, repo, movie.ID, ObservationPresent, downloader.Torrent{Hash: "good-movie", State: downloader.StateSeeding, Progress: 1, SavePath: "/movies"})

	// The bad attempt is untouched and its failure is recorded durably.
	tvGot, err := repo.GetAttempt(tv.ID)
	if err != nil {
		t.Fatalf("get tv attempt: %v", err)
	}
	if tvGot.State != AttemptQueued || tvGot.Reason != ReasonAttemptAddSucceeded {
		t.Fatalf("tv attempt changed = %s/%s, want queued/%s", tvGot.State, tvGot.Reason, ReasonAttemptAddSucceeded)
	}
	if _, err := repo.GetAttemptObservation(tv.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tv observation = %v, want absent", err)
	}
	health, err := repo.GetDownloaderHealth("test")
	if err != nil {
		t.Fatalf("get health: %v", err)
	}
	if health.State != "healthy" || health.Reason != "attempt_observation_failed" {
		t.Fatalf("health = %s/%s, want healthy/attempt_observation_failed", health.State, health.Reason)
	}
	if !reflect.DeepEqual(health.AffectedAttemptIDs, []int64{tv.ID}) {
		t.Fatalf("affected attempts = %v, want only the bad attempt %d", health.AffectedAttemptIDs, tv.ID)
	}
}

func TestDownloaderReconcilerRevivesTerminalGlobalWorkAtStartup(t *testing.T) {
	for _, terminal := range []WorkItemState{WorkFailed, WorkDone} {
		t.Run(string(terminal), func(t *testing.T) {
			client := &fakeReconcileClient{name: "test"}
			repo, _, clock, reconciler := newReconcileFixture(t, client)
			scheduler := NewScheduler(repo, clock)
			reconciler.Register(scheduler)

			item, err := scheduler.EnqueueGlobal(WorkKindDownloaderReconcile, nil, clock.Now(), 1)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := repo.ClaimDueWork(clock.Now(), time.Minute, 1); err != nil {
				t.Fatalf("claim: %v", err)
			}
			if terminal == WorkFailed {
				if err := repo.MarkWorkFailed(item.ID, "earlier process version died", 1, clock.Now()); err != nil {
					t.Fatalf("fail work: %v", err)
				}
			} else if err := repo.MarkWorkDone(item.ID, clock.Now()); err != nil {
				t.Fatalf("finish work: %v", err)
			}
			clock.Advance(time.Minute)

			if err := reconciler.EnsureScheduled(); err != nil {
				t.Fatalf("ensure scheduled: %v", err)
			}
			items, err := repo.ListWorkItems()
			if err != nil {
				t.Fatal(err)
			}
			if len(items) != 1 {
				t.Fatalf("work items = %d, want exactly 1 (revived, not duplicated)", len(items))
			}
			got := items[0]
			if got.State != WorkPending || got.Attempts != 0 || got.LastError != "" || !got.RunAt.Equal(clock.Now()) {
				t.Fatalf("revived work = %#v, want pending at startup with attempts and error reset", got)
			}
		})
	}

	t.Run("failed row coexisting with a live item stays shadowed", func(t *testing.T) {
		client := &fakeReconcileClient{name: "test"}
		repo, _, clock, reconciler := newReconcileFixture(t, client)
		scheduler := NewScheduler(repo, clock)
		reconciler.Register(scheduler)

		// A terminal row can coexist with a live one.
		if _, err := scheduler.EnqueueGlobal(WorkKindDownloaderReconcile, nil, clock.Now(), 1); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.ClaimDueWork(clock.Now(), time.Minute, 1); err != nil {
			t.Fatal(err)
		}
		dead, err := repo.GetWorkItem(1)
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.MarkWorkFailed(dead.ID, "died in an earlier version", 1, clock.Now()); err != nil {
			t.Fatal(err)
		}
		live, err := scheduler.EnqueueGlobal(WorkKindDownloaderReconcile, nil, clock.Now(), 1)
		if err != nil {
			t.Fatal(err)
		}
		clock.Advance(time.Minute)

		// Revival must not error on the unique (kind, intent) guard and must
		// leave the live cadence untouched except making it due immediately.
		if err := reconciler.EnsureScheduled(); err != nil {
			t.Fatalf("ensure scheduled with coexisting rows: %v", err)
		}
		deadAfter, err := repo.GetWorkItem(dead.ID)
		if err != nil {
			t.Fatal(err)
		}
		if deadAfter.State != WorkFailed {
			t.Fatalf("dead row state = %s, want failed (shadowed by live item)", deadAfter.State)
		}
		liveAfter, err := repo.GetWorkItem(live.ID)
		if err != nil {
			t.Fatal(err)
		}
		if liveAfter.State != WorkPending || !liveAfter.RunAt.Equal(clock.Now()) {
			t.Fatalf("live item = %#v, want pending due at startup", liveAfter)
		}
	})
}

func TestDownloaderReconcilerHealthUsesActiveGlobalWorkForNextAction(t *testing.T) {
	client := &fakeReconcileClient{name: "test"}
	repo, _, clock, reconciler := newReconcileFixture(t, client)
	scheduler := NewScheduler(repo, clock)
	reconciler.Register(scheduler)
	old, err := scheduler.EnqueueGlobal(WorkKindDownloaderReconcile, nil, clock.Now(), 1)
	if err != nil {
		t.Fatalf("enqueue old work: %v", err)
	}
	claimed, err := repo.ClaimDueWork(clock.Now(), time.Minute, 1)
	if err != nil || len(claimed) != 1 || claimed[0].ID != old.ID {
		t.Fatalf("claim old work = %#v, %v", claimed, err)
	}
	if err := repo.MarkWorkFailed(old.ID, "internal failure", 1, clock.Now()); err != nil {
		t.Fatalf("fail old work: %v", err)
	}
	clock.Advance(time.Minute)
	if err := reconciler.EnsureScheduled(); err != nil {
		t.Fatalf("ensure replacement work: %v", err)
	}
	if err := repo.UpsertDownloaderHealth(&DownloaderHealth{
		Name: "test", State: "degraded", LastAttemptAt: testClock, UpdatedAt: testClock,
		AffectedAttemptIDs: []int64{}, OrphanHashes: []string{},
	}); err != nil {
		t.Fatalf("seed health: %v", err)
	}

	health, err := reconciler.DownloaderHealth()
	if err != nil {
		t.Fatalf("downloader health: %v", err)
	}
	if !health.NextActionAt.Equal(testClock.Add(time.Minute)) {
		t.Fatalf("next action = %s, want active work at %s", health.NextActionAt, testClock.Add(time.Minute))
	}
}

func TestDownloaderReconcilerVerifiesCompletedHistoricalContentBeforeReplacement(t *testing.T) {
	repo, engine, _, _, intentID := newReverifyStuckFixture(t, 1)
	clock := &fakeClock{now: testClock}
	const replacementHash = "b1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"
	active := &DownloadAttempt{IntentID: intentID, CandidateID: 1, AttemptNumber: 2, InfoHash: replacementHash, DownloaderHash: replacementHash, State: AttemptQueued, Reason: ReasonAttemptAddSucceeded, PolicyVersion: 1}
	if err := repo.CreateAttempt(active); err != nil {
		t.Fatal(err)
	}
	client := &fakeReconcileClient{name: "test", torrents: []downloader.Torrent{
		{Hash: reverifyHash, State: downloader.StateSeeding, Progress: 1},
		{Hash: replacementHash, State: downloader.StateDownloading, Progress: 0.01},
	}}
	reconciler, err := NewDownloaderReconciler(repo, engine, client, clock, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := NewContentVerifier(repo, engine, client, clock, VerificationPolicy{Version: 1, MinimumBytes: 4, AllowedExtensions: []string{".mkv"}, StabilityDelay: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := verifier.Register(NewScheduler(repo, clock)); err != nil {
		t.Fatal(err)
	}
	reconciler.SetContentVerifier(verifier)

	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetAttempt(active.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != AttemptSuperseded {
		t.Fatalf("fresh replacement = %s, want superseded", got.State)
	}
	attempts, err := repo.ListAttemptsByIntent(intentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 3 || attempts[2].State != AttemptAwaitingVerification || attempts[2].DownloaderHash != reverifyHash {
		t.Fatalf("attempts = %#v, want completed historical content queued for verification", attempts)
	}
	if list, controls := client.calls(); list != 1 || controls != 1 {
		t.Fatalf("downloader calls = list:%d controls:%d, want one list and one pause", list, controls)
	}
}
