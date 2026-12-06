package fulfillment

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

type fakeUpgradePolicy map[int64]bool

func (p fakeUpgradePolicy) WantsUpgrade(intentID int64) (bool, error) { return p[intentID], nil }

type refusingSelector struct{ calls int }

func (s *refusingSelector) SelectCandidate(int64, *CandidateReservoirEntry, Actor, string) (*DownloadAttempt, error) {
	s.calls++
	return nil, fmt.Errorf("%w: not better", ErrCandidateRefused)
}

type upgradeFixture struct {
	repo     *Repository
	clock    *fakeClock
	adapter  *strategyAdapter
	search   *SearchService
	upgrades *UpgradeController
	policy   fakeUpgradePolicy
	selector *refusingSelector
}

func newUpgradeFixture(t *testing.T, results func() ([]indexer.Torrent, error)) *upgradeFixture {
	t.Helper()
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	qualityService := quality.NewService(quality.NewRepository(td.db))
	indexerRepo := indexer.NewRepository(td.db.DB)
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return results()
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
	retry, err := NewRetryController(repo, NewEngine(repo, clock, nil), managed, qualityService, &pauseRecordingClient{}, clock, DefaultRetryPolicy(), DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	selector := &refusingSelector{}
	retry.SetCandidateSelector(selector)
	upgrades, err := NewUpgradeController(repo, retry, clock)
	if err != nil {
		t.Fatal(err)
	}
	policy := fakeUpgradePolicy{}
	upgrades.SetPolicy(MediaTypeMovie, policy)
	return &upgradeFixture{repo: repo, clock: clock, adapter: adapter, search: retry.search, upgrades: upgrades, policy: policy, selector: selector}
}

func (f *upgradeFixture) fulfilled(t *testing.T, key string, wants bool) *Intent {
	t.Helper()
	intent := newIntent(MediaTypeMovie, key)
	intent.State = IntentFulfilled
	mustCreateIntent(t, f.repo, intent)
	f.policy[intent.ID] = wants
	return intent
}

func (f *upgradeFixture) schedule(t *testing.T, id int64) (UpgradeSchedule, bool) {
	t.Helper()
	got, err := f.upgrades.Schedule([]int64{id})
	if err != nil {
		t.Fatal(err)
	}
	s, ok := got[id]
	return s, ok
}

func noResults() ([]indexer.Torrent, error) { return nil, nil }

func TestUpgradeBackoffDoublesAndCaps(t *testing.T) {
	want := []time.Duration{24 * time.Hour, 48 * time.Hour, 96 * time.Hour, 192 * time.Hour, 14 * 24 * time.Hour, 14 * 24 * time.Hour}
	for n, d := range want {
		if got := upgradeBackoff(n); got != d {
			t.Errorf("upgradeBackoff(%d) = %s, want %s", n, got, d)
		}
	}
}

func TestUpgradeSweepBacksOffAndResetsOnNewVersion(t *testing.T) {
	f := newUpgradeFixture(t, noResults)
	intent := f.fulfilled(t, "tmdb:upgrade-backoff", true)
	ctx := context.Background()
	start := f.clock.Now()

	if err := f.upgrades.sweep(ctx); err != nil {
		t.Fatal(err)
	}
	s, ok := f.schedule(t, intent.ID)
	if !ok || s.Searches != 0 || !s.NextSearchAt.Equal(start.Add(24*time.Hour)) || len(f.adapter.Calls()) != 0 {
		t.Fatalf("discovery schedule = %+v (ok %v), calls %d", s, ok, len(f.adapter.Calls()))
	}

	wantNext := start.Add(24 * time.Hour)
	for n := 1; n <= 3; n++ {
		f.clock.now = wantNext.Add(-time.Minute)
		if err := f.upgrades.sweep(ctx); err != nil {
			t.Fatal(err)
		}
		if s, _ := f.schedule(t, intent.ID); s.Searches != n-1 {
			t.Fatalf("searched before due: %+v", s)
		}
		f.clock.now = wantNext
		if err := f.upgrades.sweep(ctx); err != nil {
			t.Fatal(err)
		}
		s, _ = f.schedule(t, intent.ID)
		wantNext = f.clock.now.Add(upgradeBackoff(n))
		if s.Searches != n || !s.LastSearchedAt.Equal(f.clock.now) || !s.NextSearchAt.Equal(wantNext) {
			t.Fatalf("after search %d: %+v, want next %s", n, s, wantNext)
		}
		got, err := f.repo.GetIntent(intent.ID)
		if err != nil || got.State != IntentFulfilled {
			t.Fatalf("intent left fulfilled: %+v, %v", got, err)
		}
	}

	// A newly imported version restarts the cadence.
	if err := f.repo.AppendTransition(&Transition{EntityType: EntityIntent, EntityID: intent.ID, FromState: string(IntentVerifying), ToState: string(IntentFulfilled), Reason: ReasonFulfilledViaImport, Actor: ActorSystem, CreatedAt: f.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := f.upgrades.sweep(ctx); err != nil {
		t.Fatal(err)
	}
	s, _ = f.schedule(t, intent.ID)
	if s.Searches != 0 || !s.LastSearchedAt.IsZero() || !s.NextSearchAt.Equal(f.clock.now.Add(24*time.Hour)) {
		t.Fatalf("new version did not reset the back-off: %+v", s)
	}

	// An intent that no longer wants an upgrade loses its row.
	f.policy[intent.ID] = false
	if err := f.upgrades.sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.schedule(t, intent.ID); ok {
		t.Fatal("row kept for an intent that no longer wants an upgrade")
	}
}

func TestUpgradeMarkDueAndPerSweepCap(t *testing.T) {
	f := newUpgradeFixture(t, noResults)
	var ids []int64
	for i := 0; i < 5; i++ {
		ids = append(ids, f.fulfilled(t, fmt.Sprintf("tmdb:cap-%d", i), true).ID)
	}
	notWanted := f.fulfilled(t, "tmdb:cap-met", false)
	wanted := newIntent(MediaTypeMovie, "tmdb:cap-wanted")
	mustCreateIntent(t, f.repo, wanted)
	f.policy[wanted.ID] = true

	marked, err := f.upgrades.MarkDue(append(append([]int64{}, ids...), notWanted.ID, wanted.ID, 99999))
	if err != nil || marked != 5 {
		t.Fatalf("MarkDue = %d, %v, want 5", marked, err)
	}
	all, err := f.upgrades.Schedule(append(append([]int64{}, ids...), notWanted.ID, wanted.ID))
	if err != nil || len(all) != 5 {
		t.Fatalf("Schedule = %+v, %v", all, err)
	}
	for _, id := range ids {
		if !all[id].NextSearchAt.Equal(f.clock.Now()) {
			t.Fatalf("intent %d not due now: %+v", id, all[id])
		}
	}

	searched := func() int {
		got, err := f.upgrades.Schedule(ids)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, s := range got {
			n += s.Searches
		}
		return n
	}
	if err := f.upgrades.sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := searched(); got != upgradeSearchesPerSweep {
		t.Fatalf("first sweep searched %d intents, want %d", got, upgradeSearchesPerSweep)
	}
	f.clock.Advance(upgradeSweepInterval)
	if err := f.upgrades.sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := searched(); got != 5 {
		t.Fatalf("second sweep drained to %d searches, want 5", got)
	}
}

func TestUpgradeSearchNowRequiresWantedUpgrade(t *testing.T) {
	f := newUpgradeFixture(t, noResults)
	met := f.fulfilled(t, "tmdb:now-met", false)
	if _, err := f.upgrades.SearchNow(context.Background(), met.ID); err == nil {
		t.Fatal("SearchNow searched an intent that does not want an upgrade")
	}
	below := f.fulfilled(t, "tmdb:now-below", true)
	grabbed, err := f.upgrades.SearchNow(context.Background(), below.ID)
	if err != nil || grabbed {
		t.Fatalf("SearchNow = %v, %v", grabbed, err)
	}
	if s, _ := f.schedule(t, below.ID); s.Searches != 1 || len(f.adapter.Calls()) == 0 {
		t.Fatalf("schedule after SearchNow = %+v", s)
	}
}

func TestSearchUpgradeKeepsIntentFulfilled(t *testing.T) {
	cases := []struct {
		name    string
		results func() ([]indexer.Torrent, error)
		persist bool
		wantRun SearchRunState
		wantErr bool
	}{
		{"accepted candidate", func() ([]indexer.Torrent, error) {
			return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.2160p.BluRay")}, nil
		}, false, SearchCompleted, false},
		{"empty", noResults, false, SearchCompleted, false},
		{"indexers down", func() ([]indexer.Torrent, error) { return nil, errors.New("down") }, false, SearchFailed, false},
		{"persistence failure", func() ([]indexer.Torrent, error) {
			return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.2160p.BluRay")}, nil
		}, true, SearchFailed, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpgradeFixture(t, tc.results)
			intent := f.fulfilled(t, "tmdb:search-upgrade", true)
			if tc.persist {
				f.search.persist = func(context.Context, *Intent, indexer.Policy, int64, *SearchQueryAttempt, []indexer.Torrent, bool) (bool, bool, error) {
					return false, false, errors.New("disk full")
				}
			}
			_, err := f.search.SearchUpgrade(context.Background(), intent.ID, TriggerUpgrade, ActorSystem, "upgrade-1")
			if (err != nil) != tc.wantErr {
				t.Fatalf("SearchUpgrade err = %v", err)
			}
			got, err := f.repo.GetIntent(intent.ID)
			if err != nil || got.State != IntentFulfilled || got.PolicyVersion != intent.PolicyVersion {
				t.Fatalf("intent = %+v, %v; want untouched fulfilled", got, err)
			}
			runs, err := f.repo.ListSearchRunsByIntent(intent.ID)
			if err != nil || len(runs) != 1 || runs[0].State != tc.wantRun {
				t.Fatalf("runs = %+v, %v; want one %s", runs, err, tc.wantRun)
			}
			transitions, err := f.repo.ListTransitionsByEntity(EntityIntent, intent.ID)
			if err != nil || len(transitions) != 1 || transitions[0].Reason != ReasonUpgradeSearchTriggered || transitions[0].ToState != string(IntentFulfilled) {
				t.Fatalf("intent transitions = %+v, %v", transitions, err)
			}
			// Replaying the key returns the persisted run instead of searching again.
			calls := len(f.adapter.Calls())
			if _, err := f.search.SearchUpgrade(context.Background(), intent.ID, TriggerUpgrade, ActorSystem, "upgrade-1"); err != nil {
				t.Fatalf("replay: %v", err)
			}
			if len(f.adapter.Calls()) != calls {
				t.Fatal("replayed upgrade search contacted indexers again")
			}
		})
	}
}

func TestSearchUpgradeStopsWhenIntentLeavesFulfilled(t *testing.T) {
	f := newUpgradeFixture(t, noResults)
	intent := f.fulfilled(t, "tmdb:leaves", true)
	f.adapter.search = func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		if _, err := f.repo.DB().Exec(`UPDATE fulfillment_intents SET state=? WHERE id=?`, string(IntentWanted), intent.ID); err != nil {
			t.Fatal(err)
		}
		return nil, nil
	}
	if _, err := f.search.SearchUpgrade(context.Background(), intent.ID, TriggerUpgrade, ActorSystem, "leaves"); !errors.Is(err, context.Canceled) {
		t.Fatalf("SearchUpgrade err = %v, want cancelled", err)
	}
	if calls := len(f.adapter.Calls()); calls != 1 {
		t.Fatalf("searched %d queries after the intent left fulfilled", calls)
	}
	got, err := f.repo.GetIntent(intent.ID)
	if err != nil || got.State != IntentWanted {
		t.Fatalf("upgrade search changed the intent: %+v, %v", got, err)
	}
}

func TestSearchRefusesFulfilledIntentOutsideUpgradeMode(t *testing.T) {
	f := newUpgradeFixture(t, noResults)
	intent := f.fulfilled(t, "tmdb:plain", true)
	if _, err := f.search.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "plain"); err == nil {
		t.Fatal("plain search accepted a fulfilled intent")
	}
}
