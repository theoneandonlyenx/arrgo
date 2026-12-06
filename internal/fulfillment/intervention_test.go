package fulfillment

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

type interventionClient struct{}

func (interventionClient) Name() string                                             { return "test" }
func (interventionClient) Capabilities() downloader.Capabilities                    { return downloader.Capabilities{} }
func (interventionClient) Probe(context.Context) error                              { return nil }
func (interventionClient) Add(context.Context, string, downloader.AddOptions) error { return nil }
func (interventionClient) List(context.Context, downloader.ListFilter) ([]downloader.Torrent, error) {
	return nil, nil
}
func (interventionClient) Inspect(context.Context, string) (*downloader.Torrent, error) {
	return nil, nil
}
func (interventionClient) Pause(context.Context, ...string) error      { return nil }
func (interventionClient) Resume(context.Context, ...string) error     { return nil }
func (interventionClient) Recheck(context.Context, ...string) error    { return nil }
func (interventionClient) Reannounce(context.Context, ...string) error { return nil }
func (interventionClient) SetQueuePriority(context.Context, string, downloader.QueuePriority) error {
	return nil
}
func (interventionClient) SetFilePriority(context.Context, string, []int, downloader.FilePriority) error {
	return nil
}
func (interventionClient) Trackers(context.Context, string) ([]downloader.TrackerStatus, error) {
	return nil, nil
}
func (interventionClient) GetFiles(context.Context, string) ([]downloader.FileInfo, error) {
	return nil, nil
}
func (interventionClient) Remove(context.Context, string, downloader.RemoveOptions) error { return nil }

func TestInterventionPauseIsIdempotentAndVersionGuarded(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:intervention"))
	service, err := NewInterventionService(repo, NewEngine(repo, &fakeClock{now: testClock}, nil), interventionClient{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(context.Background(), "user:1", InterventionCommand{IntentID: intent.ID, Version: intent.PolicyVersion, IdempotencyKey: "pause-1", Action: InterventionPauseAutomation})
	if err != nil || !result.Applied {
		t.Fatalf("pause result=%+v err=%v", result, err)
	}
	result, err = service.Execute(context.Background(), "user:1", InterventionCommand{IntentID: intent.ID, Version: intent.PolicyVersion, IdempotencyKey: "pause-1", Action: InterventionPauseAutomation})
	if err != nil || result.Applied {
		t.Fatalf("duplicate pause result=%+v err=%v", result, err)
	}
	if _, err = service.Execute(context.Background(), "user:1", InterventionCommand{IntentID: intent.ID, Version: intent.PolicyVersion, IdempotencyKey: "pause-stale", Action: InterventionPauseAutomation}); err == nil {
		t.Fatal("stale version must be rejected")
	}
}

func TestReconcileQueuesPendingCandidateAfterAddCrash(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	clock := &fakeClock{now: testClock}
	engine := NewEngine(repo, clock, nil)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:choose-crash"))
	hash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	magnet := "magnet:?xt=urn:btih:" + hash
	entry := &CandidateReservoirEntry{
		IntentID: intent.ID, InfoHash: hash, Accepted: true,
		Raw:            string(mustJSON(t, []indexer.Torrent{{Magnet: magnet}})),
		PolicyEvidence: []byte(`{}`), FirstSeenAt: clock.Now(), LastSeenAt: clock.Now(),
	}
	if err := repo.UpsertReservoirEntry(entry); err != nil {
		t.Fatal(err)
	}
	pending, err := engine.CreateControllerSuccessor(intent.ID, entry, "user:7", "choose-crash")
	if err != nil {
		t.Fatal(err)
	}
	client := &fakeReconcileClient{name: "test", torrents: []downloader.Torrent{{Hash: hash, State: downloader.StateQueued, Tags: []string{OwnershipTag}}}}
	reconciler, err := NewDownloaderReconciler(repo, engine, client, clock, time.Second, DefaultHealthPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetAttempt(pending.ID)
	if err != nil || got.State != AttemptQueued || got.DownloaderHash != hash {
		t.Fatalf("attempt=%+v err=%v, want queued attempt backed by observed torrent", got, err)
	}
}

// Retry is always available: with a live attempt it supersedes it (as
// ForceTrialNext does) and runs a new search instead of refusing.
func TestInterventionRetrySupersedesLiveAttemptAndSearchesAgain(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	qualityService := quality.NewService(quality.NewRepository(td.db))
	indexerRepo := indexer.NewRepository(td.db.DB)
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p")}, nil
	}}
	if _, err := indexerRepo.SaveConfiguration(context.Background(), indexer.Configuration{
		Kind: adapter.name, Name: adapter.name, BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second,
	}); err != nil {
		t.Fatalf("save indexer config: %v", err)
	}
	managed := indexer.NewService(indexerRepo, indexer.NewRegistry(map[string]indexer.Factory{
		adapter.name: func(indexer.Configuration) (indexer.Indexer, error) { return adapter, nil },
	}), nil)
	if err := managed.Reload(context.Background()); err != nil {
		t.Fatalf("reload managed indexers: %v", err)
	}
	clock := &fakeClock{now: testClock}
	engine := NewEngine(repo, clock, nil)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:retry-attempting"))

	if _, _, err := engine.ApplyIntentTransition(TransitionCommand{EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered, Actor: ActorSystem}); err != nil {
		t.Fatalf("intent to searching: %v", err)
	}
	liveHash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	attempt, err := engine.CreateAttempt(CreateAttemptCommand{
		IntentID: intent.ID, InfoHash: liveHash, SavePath: "/media/movies",
		IntentReason: ReasonCandidateSelected, Actor: ActorSystem,
	})
	if err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	if _, err := engine.QueueControllerSuccessor(attempt.ID, liveHash); err != nil {
		t.Fatalf("queue attempt: %v", err)
	}
	current, err := repo.GetIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.State != IntentAttempting {
		t.Fatalf("precondition: intent state = %s, want attempting", current.State)
	}

	client := &pauseRecordingClient{}
	search, err := NewSearchService(repo, engine, managed, qualityService, clock, DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	retry, err := NewRetryController(repo, engine, managed, qualityService, client, clock, DefaultRetryPolicy(), DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	service, err := NewInterventionService(repo, engine, client, search, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	service.SetRetryController(retry)

	result, err := service.Execute(context.Background(), "user:1", InterventionCommand{
		IntentID: intent.ID, Version: current.PolicyVersion, IdempotencyKey: "retry-1",
		Action: InterventionRetry,
	})
	if err != nil || !result.Applied {
		t.Fatalf("retry while attempting result=%+v err=%v", result, err)
	}

	pauses, _, _, _ := client.snapshot()
	if len(pauses) != 1 || pauses[0] != liveHash {
		t.Fatalf("pauses = %v, want [%s] for the superseded live attempt", pauses, liveHash)
	}
	superseded, err := repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if superseded.State != AttemptSuperseded {
		t.Fatalf("original attempt state = %s, want superseded", superseded.State)
	}
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	var fresh *DownloadAttempt
	for _, a := range attempts {
		if a.ID != attempt.ID && !IsTerminal(a.State.State()) {
			fresh = a
		}
	}
	if fresh == nil {
		t.Fatalf("retry created no fresh successor, attempts=%+v", attempts)
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestInterventionRetryReopensCancelledIntent(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	qualityService := quality.NewService(quality.NewRepository(td.db))
	indexerRepo := indexer.NewRepository(td.db.DB)
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p")}, nil
	}}
	if _, err := indexerRepo.SaveConfiguration(context.Background(), indexer.Configuration{
		Kind: adapter.name, Name: adapter.name, BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second,
	}); err != nil {
		t.Fatal(err)
	}
	managed := indexer.NewService(indexerRepo, indexer.NewRegistry(map[string]indexer.Factory{
		adapter.name: func(indexer.Configuration) (indexer.Indexer, error) { return adapter, nil },
	}), nil)
	if err := managed.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{now: testClock}
	engine := NewEngine(repo, clock, nil)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:retry-cancelled"))
	if _, _, err := engine.ApplyIntentTransition(TransitionCommand{EntityID: intent.ID, To: IntentCancelled.State(), Reason: ReasonCancelledByUser, Actor: "user:1"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.PauseAutomation(intent.ID, "user:1", "unmonitored_by_user", clock.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.exec().Exec(`INSERT INTO movies(id, tmdb_id, title, year) VALUES (1, 42, 'Cancelled Movie', 2026)`); err != nil {
		t.Fatal(err)
	}
	var operationID int64
	if err := repo.exec().QueryRow(`INSERT INTO movie_removal_operations(movie_id, intent_id, movie_revision, confirmation_token, options, state, created_at, updated_at)
		VALUES (1, ?, 1, 'token', '{}', 'completed', ?, ?) RETURNING id`, intent.ID, clock.Now(), clock.Now()).Scan(&operationID); err != nil {
		t.Fatal(err)
	}
	if err := repo.FenceImport(intent.ID, operationID, clock.Now()); err != nil {
		t.Fatal(err)
	}
	cancelled, err := repo.GetIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}

	client := &pauseRecordingClient{}
	search, err := NewSearchService(repo, engine, managed, qualityService, clock, DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	service, err := NewInterventionService(repo, engine, client, search, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(context.Background(), "user:1", InterventionCommand{
		IntentID: intent.ID, Version: cancelled.PolicyVersion, IdempotencyKey: "retry-cancelled-1", Action: InterventionRetry,
	})
	if err != nil || !result.Applied {
		t.Fatalf("retry on cancelled intent result=%+v err=%v", result, err)
	}
	reopened, err := repo.GetIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.State == IntentCancelled {
		t.Fatalf("intent stayed cancelled: %+v", reopened)
	}
	if paused, err := repo.IsAutomationPaused(intent.ID); err != nil || paused {
		t.Fatalf("automation still paused: %v, %v", paused, err)
	}
	if fenced, err := repo.IsImportFenced(intent.ID); err != nil || fenced {
		t.Fatalf("import fence survived retry: %v, %v", fenced, err)
	}
}
