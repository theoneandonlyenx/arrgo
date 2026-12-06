package fulfillment

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

func TestRetryControllerHoldsBackUnadmittedRetries(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	qualityService := quality.NewService(quality.NewRepository(td.db))
	indexerRepo := indexer.NewRepository(td.db.DB)
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return nil, nil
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
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeEpisode, "tmdb:33:s1e2"))
	retry, err := NewRetryController(repo, engine, managed, qualityService, &pauseRecordingClient{}, clock, DefaultRetryPolicy(), DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	retry.Register(NewScheduler(repo, clock))
	admit := false
	retry.SetAdmission(func(got *Intent) (bool, error) {
		if got.ID != intent.ID {
			t.Errorf("admission asked about intent %d, want %d", got.ID, intent.ID)
		}
		return admit, nil
	})
	if err := retry.Schedule(intent.ID, RetryNoResults, time.Time{}); err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		items, err := repo.ClaimDueWork(clock.Now().Add(time.Hour), time.Minute, 1)
		if err != nil || len(items) != 1 {
			t.Fatalf("claim retry work: %v, %v", items, err)
		}
		if err := retry.handle(context.Background(), items[0]); !errors.Is(err, ErrWorkDeferred) {
			t.Fatalf("handle = %v, want deferred", err)
		}
	}

	run()
	if calls := len(adapter.calls); calls != 0 {
		t.Fatalf("held-back retry searched %d times", calls)
	}
	state, err := repo.GetRetryState(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.NextAction != "await_capacity" || !state.NextActionAt.Equal(clock.Now().Add(admissionWait)) || state.SearchCount != 0 {
		t.Fatalf("held-back state = %+v, want await_capacity in %s without spending a search", state, admissionWait)
	}

	admit = true
	clock.now = clock.now.Add(admissionWait)
	run()
	if len(adapter.calls) == 0 {
		t.Fatal("admitted retry did not search")
	}
}
