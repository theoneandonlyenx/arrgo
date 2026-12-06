package fulfillment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

type strategyClock struct {
	mu    sync.Mutex
	now   time.Time
	calls int
	onNow func(int)
}

func (c *strategyClock) Now() time.Time {
	c.mu.Lock()
	c.calls++
	calls, now, onNow := c.calls, c.now, c.onNow
	c.mu.Unlock()
	if onNow != nil {
		onNow(calls)
	}
	return now
}
func (c *strategyClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type strategyAdapter struct {
	name    string
	search  func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error)
	mu      sync.Mutex
	calls   []strategyCall
	unpaged bool
}

type strategyCall struct {
	query, category string
	page            int
}

func (a *strategyAdapter) Descriptor() indexer.Descriptor {
	return indexer.Descriptor{Kind: a.name, Categories: []string{indexer.CategoryMovies, indexer.CategoryTV}, Paged: !a.unpaged}
}
func (a *strategyAdapter) Probe(context.Context) error { return nil }
func (a *strategyAdapter) Search(ctx context.Context, query string, options indexer.SearchOptions) ([]indexer.Torrent, error) {
	a.mu.Lock()
	a.calls = append(a.calls, strategyCall{query: query, category: options.Category, page: options.Page})
	a.mu.Unlock()
	return a.search(ctx, query, options)
}
func (a *strategyAdapter) Calls() []strategyCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]strategyCall(nil), a.calls...)
}

func newSearchFixture(t *testing.T, adapters ...*strategyAdapter) (*testDB, *Repository, *SearchService, *Intent, *quality.Service, *strategyClock) {
	t.Helper()
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	qualityService := quality.NewService(quality.NewRepository(td.db))
	indexerRepo := indexer.NewRepository(td.db.DB)
	factories := map[string]indexer.Factory{}
	for _, adapter := range adapters {
		adapter := adapter
		if _, err := indexerRepo.SaveConfiguration(context.Background(), indexer.Configuration{Kind: adapter.name, Name: adapter.name, BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second}); err != nil {
			t.Fatalf("save %s: %v", adapter.name, err)
		}
		factories[adapter.name] = func(indexer.Configuration) (indexer.Indexer, error) { return adapter, nil }
	}
	clock := &strategyClock{now: testClock}
	managed := indexer.NewService(indexerRepo, indexer.NewRegistry(factories), clock)
	if err := managed.Reload(context.Background()); err != nil {
		t.Fatalf("reload managed indexers: %v", err)
	}
	service, err := NewSearchService(repo, NewEngine(repo, clock, nil), managed, qualityService, clock, DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	return td, repo, service, mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:strategy")), qualityService, clock
}

func validStrategyTorrent(name string) indexer.Torrent {
	seeders := 10
	return indexer.Torrent{Name: name, Magnet: "magnet:?xt=urn:btih:0123456789012345678901234567890123456789", Source: "fixture", Seeds: seeders, ReportedSeeds: &seeders, SizeBytes: 2 << 30}
}

func TestSearchServiceUsesInjectedSourceReliabilityPolicy(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	clock := &strategyClock{now: testClock}
	policy := SourceReliabilityPolicy{Version: 7, MinimumSamples: 2, HalfLife: 48 * time.Hour, MaxAdjustment: 3}
	service, err := NewSearchService(repo, nil, nil, nil, clock, policy)
	if err != nil {
		t.Fatal(err)
	}
	if service.reliability.policy != policy {
		t.Fatalf("reliability policy = %#v, want %#v", service.reliability.policy, policy)
	}
}

func TestSearchStrategyRunsTitleQueryAfterEmptyExactQuery(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(_ context.Context, query string, _ indexer.SearchOptions) ([]indexer.Torrent, error) {
		if query == "Test Movie" {
			return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p")}, nil
		}
		return nil, nil
	}}
	_, _, service, intent, _, _ := newSearchFixture(t, adapter)
	result, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "fallback")
	if err != nil {
		t.Fatal(err)
	}
	calls := adapter.Calls()
	if len(calls) != 2 || calls[0] != (strategyCall{"Test Movie 2026", "movies", 1}) || calls[1] != (strategyCall{"Test Movie", "movies", 1}) {
		t.Fatalf("calls = %#v, attempts = %#v", calls, result.Attempts)
	}
	if result.Run.Query != "Test Movie 2026" || len(result.Attempts) != 2 || result.Attempts[0].NextAction != "next_query" || result.Attempts[1].NextAction != "stop_accepted_candidate" {
		t.Fatalf("attempts = %#v", result.Attempts)
	}
	for _, attempt := range result.Attempts {
		if len(attempt.Errors) != 0 {
			t.Fatalf("paced fallback attempt %d has indexer errors: %#v", attempt.Sequence, attempt)
		}
	}
}

func TestSearchAcceptedCandidatesReturnIntentWantedAndAllowStaleRefresh(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p")}, nil
	}}
	_, repo, service, intent, _, clock := newSearchFixture(t, adapter)
	first, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "accepted")
	if err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetIntent(intent.ID)
	if err != nil || got.State != IntentWanted || got.Reason != ReasonCandidatesReady || first.Run.State != SearchCompleted {
		t.Fatalf("intent=%#v run=%#v err=%v", got, first.Run, err)
	}
	run, err := repo.GetSearchRun(first.Run.ID)
	if err != nil || run.State != SearchCompleted {
		t.Fatalf("persisted run=%#v err=%v", run, err)
	}
	if attempts, err := repo.ListAttemptsByIntent(intent.ID); err != nil || len(attempts) != 0 {
		t.Fatalf("download attempts=%#v err=%v", attempts, err)
	}
	clock.Advance(reservoirFreshFor + time.Minute)
	if _, err := service.Refresh(context.Background(), intent.ID, TriggerManual, ActorSystem, "stale-refresh"); err != nil {
		t.Fatal(err)
	}
	if calls := adapter.Calls(); len(calls) != 4 {
		t.Fatalf("contacts=%#v, want stale refresh contact", calls)
	}
}

func TestSearchRefreshReevaluatesFreshReservoirAfterProfileUpdateAndRestart(t *testing.T) {
	available := true
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		if !available {
			return nil, nil
		}
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p")}, nil
	}}
	td, repo, service, intent, qualityService, clock := newSearchFixture(t, adapter)
	first, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "initial-policy")
	if err != nil || len(first.Reservoir) != 1 {
		t.Fatalf("initial search=%#v error=%v", first, err)
	}
	profile, err := qualityService.Get(intent.QualityProfileID)
	if err != nil {
		t.Fatal(err)
	}
	profile.Policy.MinSizeBytes = 3 << 30
	if err := qualityService.Update(profile); err != nil {
		t.Fatal(err)
	}
	available = false
	if err := td.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	repo = NewRepository(reopened.DB)
	indexerRepo := indexer.NewRepository(reopened.DB)
	managed := indexer.NewService(indexerRepo, indexer.NewRegistry(map[string]indexer.Factory{
		"fixture": func(indexer.Configuration) (indexer.Indexer, error) { return adapter, nil },
	}), clock)
	if err := managed.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewSearchService(repo, NewEngine(repo, clock, nil), managed, quality.NewService(quality.NewRepository(reopened)), clock, DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	refreshed, err := restarted.Refresh(context.Background(), intent.ID, TriggerManual, ActorSystem, "new-policy")
	if err != nil || !refreshed.Refreshed || len(adapter.Calls()) != 6 {
		t.Fatalf("fresh policy refresh=%#v calls=%#v error=%v", refreshed, adapter.Calls(), err)
	}
	if len(refreshed.Reservoir) != 1 || refreshed.Reservoir[0].PolicyVersion != profile.PolicyVersion || refreshed.Reservoir[0].Accepted {
		t.Fatalf("absent reservoir candidate not reevaluated with version %d: %#v", profile.PolicyVersion, refreshed.Reservoir)
	}
}

func TestSearchReRankStaleReevaluatesOfflineWithoutContactingIndexer(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p")}, nil
	}}
	_, repo, service, intent, qualityService, clock := newSearchFixture(t, adapter)
	if _, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "initial-policy"); err != nil {
		t.Fatal(err)
	}
	profile, err := qualityService.Get(intent.QualityProfileID)
	if err != nil {
		t.Fatal(err)
	}
	oldVersion := profile.PolicyVersion
	profile.Policy.PreferredSizeBytes = 2
	if err := qualityService.Update(profile); err != nil {
		t.Fatal(err)
	}
	contactsBefore := len(adapter.Calls())
	reRanked, err := service.ReRankStale(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if reRanked != 1 {
		t.Fatalf("re-ranked=%d, want 1", reRanked)
	}
	if len(adapter.Calls()) != contactsBefore {
		t.Fatalf("ReRankStale contacted indexers: calls=%#v", adapter.Calls())
	}
	entries, err := repo.ListReservoirByIntent(intent.ID)
	if err != nil || len(entries) != 1 {
		t.Fatalf("reservoir=%#v err=%v", entries, err)
	}
	entry := entries[0]
	if entry.PolicyVersion != profile.PolicyVersion || entry.PolicyVersion == oldVersion {
		t.Fatalf("entry version=%d want %d", entry.PolicyVersion, profile.PolicyVersion)
	}
	var evidence indexer.PolicyEvaluation
	if err := json.Unmarshal(entry.PolicyEvidence, &evidence); err != nil {
		t.Fatalf("decode evidence: %v", err)
	}
	if evidence.PolicyVersion != profile.PolicyVersion {
		t.Fatalf("evidence version=%d want %d", evidence.PolicyVersion, profile.PolicyVersion)
	}
	clock.Advance(1)
	second, err := service.ReRankStale(context.Background())
	if err != nil || second != 0 {
		t.Fatalf("second re-rank=%d err=%v, want 0 for a current pool", second, err)
	}
}

func TestSearchReRankStaleRebuildsParsedReleaseFromCurrentParser(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p.BluRay")}, nil
	}}
	_, repo, service, intent, qualityService, _ := newSearchFixture(t, adapter)
	if _, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "initial-policy"); err != nil {
		t.Fatal(err)
	}
	entries, err := repo.ListReservoirByIntent(intent.ID)
	if err != nil || len(entries) != 1 {
		t.Fatalf("reservoir=%#v err=%v", entries, err)
	}
	stale := []byte(`{"release":{"Title":"Old Parser","Source":"HDTV","Resolution":"720p"},"warnings":[],"confidence":0.1}`)
	entries[0].Parsed = stale
	if err := repo.UpsertReservoirEntry(entries[0]); err != nil {
		t.Fatal(err)
	}
	release, err := repo.GetCandidate(entries[0].SourceCandidateID)
	if err != nil {
		t.Fatal(err)
	}
	release.Parsed = stale
	if err := repo.UpdateCandidate(release); err != nil {
		t.Fatal(err)
	}
	profile, err := qualityService.Get(intent.QualityProfileID)
	if err != nil {
		t.Fatal(err)
	}
	profile.Policy.PreferredSizeBytes = 2
	if err := qualityService.Update(profile); err != nil {
		t.Fatal(err)
	}

	if _, err := service.ReRankStale(context.Background()); err != nil {
		t.Fatal(err)
	}

	entries, err = repo.ListReservoirByIntent(intent.ID)
	if err != nil || len(entries) != 1 {
		t.Fatalf("reservoir=%#v err=%v", entries, err)
	}
	release, err = repo.GetCandidate(entries[0].SourceCandidateID)
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{"reservoir": entries[0].Parsed, "candidate": release.Parsed} {
		parsed, err := indexer.DecodeParsedRelease(raw)
		if err != nil || parsed.Title != "Test Movie" || parsed.Source != "BluRay" || parsed.Resolution != "1080p" {
			t.Errorf("%s parsed = %+v (%v), want the current parser's reading", name, parsed, err)
		}
	}
}

func TestSearchRefreshSafelyRejectsUnnormalizableReservoirProvenance(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return nil, nil
	}}
	_, repo, service, intent, qualityService, clock := newSearchFixture(t, adapter)
	profile, err := qualityService.Get(intent.QualityProfileID)
	if err != nil {
		t.Fatal(err)
	}
	entry := &CandidateReservoirEntry{
		IntentID: intent.ID, InfoHash: "0123456789012345678901234567890123456789", Title: "legacy",
		Raw: "not-json", Accepted: true, Score: 99, PolicyVersion: profile.PolicyVersion - 1,
		FirstSeenAt: clock.Now(), LastSeenAt: clock.Now(),
	}
	if err := repo.UpsertReservoirEntry(entry); err != nil {
		t.Fatal(err)
	}

	result, err := service.Refresh(context.Background(), intent.ID, TriggerManual, ActorSystem, "invalid-raw")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Reservoir) != 1 || result.Reservoir[0].Accepted || result.Reservoir[0].Score != 0 ||
		result.Reservoir[0].PolicyVersion != profile.PolicyVersion || result.Reservoir[0].RejectReason != "raw_provenance_not_normalizable" {
		t.Fatalf("unsafe invalid provenance result: %#v", result.Reservoir)
	}
}

func TestSearchProvenanceDistinguishesSameKindConfigurationsAfterRenameAndRestart(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	qualityService := quality.NewService(quality.NewRepository(td.db))
	indexerRepo := indexer.NewRepository(td.db.DB)
	var configurations []indexer.Configuration
	for _, name := range []string{"Tracker A", "Tracker B"} {
		configuration, err := indexerRepo.SaveConfiguration(context.Background(), indexer.Configuration{
			Kind: "torznab", Name: name, BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		configurations = append(configurations, configuration)
	}
	adapter := &strategyAdapter{name: "torznab", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p")}, nil
	}}
	managed := indexer.NewService(indexerRepo, indexer.NewRegistry(map[string]indexer.Factory{
		"torznab": func(indexer.Configuration) (indexer.Indexer, error) { return adapter, nil },
	}), nil)
	if err := managed.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	clock := &strategyClock{now: testClock}
	service, err := NewSearchService(repo, NewEngine(repo, clock, nil), managed, qualityService, clock, DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:same-kind"))
	result, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "same-kind")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Attempts) != 2 || len(result.Attempts[0].Sources) != 2 || len(result.Attempts[0].Observations) != 1 || len(result.Attempts[0].Observations[0].Sources) != 2 || len(result.Reservoir) != 1 || len(result.Reservoir[0].Sources) != 2 {
		t.Fatalf("incomplete source provenance: %#v", result)
	}
	if result.Reservoir[0].Sources[0].ConfigurationID == result.Reservoir[0].Sources[1].ConfigurationID {
		t.Fatalf("same-kind sources collapsed: %#v", result.Reservoir[0].Sources)
	}
	candidates, err := repo.ListCandidatesBySearchRun(result.Run.ID)
	if err != nil || len(candidates) != 1 || len(candidates[0].Sources) != 2 {
		t.Fatalf("release candidate provenance=%#v error=%v", candidates, err)
	}
	configurations[0].Name = "Tracker A renamed"
	if _, err := indexerRepo.SaveConfiguration(context.Background(), configurations[0]); err != nil {
		t.Fatal(err)
	}
	if err := td.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	history, err := NewRepository(reopened.DB).ListQueryAttemptsByIntent(intent.ID)
	if err != nil || len(history) != 2 || len(history[0].Sources) != 2 || len(history[0].Observations[0].Sources) != 2 {
		t.Fatalf("restart provenance=%#v error=%v", history, err)
	}
	if history[0].Sources[0].Name != "Tracker A" && history[0].Sources[1].Name != "Tracker A" {
		t.Fatalf("historical configured name changed after rename: %#v", history[0].Sources)
	}
	pool, err := NewRepository(reopened.DB).ListReservoirByIntent(intent.ID)
	if err != nil || len(pool) != 1 || len(pool[0].Sources) != 2 {
		t.Fatalf("restart reservoir=%#v error=%v", pool, err)
	}
}

func TestSearchIdempotencyReplayReturnsPersistedResultWithoutContact(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p")}, nil
	}}
	_, _, service, intent, _, _ := newSearchFixture(t, adapter)
	first, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "same-key")
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "same-key")
	if err != nil {
		t.Fatal(err)
	}
	if len(adapter.Calls()) != 2 || replayed.Run.ID != first.Run.ID || len(replayed.Attempts) != len(first.Attempts) || replayed.Attempts[0].Sequence != 1 {
		t.Fatalf("first=%#v replay=%#v calls=%#v", first, replayed, adapter.Calls())
	}
}

func TestSearchCancellationAfterContactPersistsNoDiscoveryEvidence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		cancel()
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p")}, nil
	}}
	_, repo, service, intent, _, _ := newSearchFixture(t, adapter)
	if _, err := service.Search(ctx, intent.ID, TriggerManual, ActorSystem, "cancel-after-contact"); !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v", err)
	}
	if rows, err := repo.ListQueryAttemptsByIntent(intent.ID); err != nil || len(rows) != 0 {
		t.Fatalf("query attempts=%#v err=%v", rows, err)
	}
	if rows, err := repo.ListReservoirByIntent(intent.ID); err != nil || len(rows) != 0 {
		t.Fatalf("reservoir=%#v err=%v", rows, err)
	}
	runs, _ := repo.ListSearchRunsByIntent(intent.ID)
	got, _ := repo.GetIntent(intent.ID)
	if len(runs) != 1 || runs[0].State != SearchCancelled || got.State != IntentWanted {
		t.Fatalf("runs=%#v intent=%#v", runs, got)
	}
}

func TestSearchDoesNotContactIndexerAfterDurableCancellationBeforeDispatch(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return nil, nil
	}}
	_, repo, service, intent, _, clock := newSearchFixture(t, adapter)
	clock.onNow = func(calls int) {
		if calls != 2 {
			return
		}
		if _, _, err := service.engine.ApplyIntentTransition(TransitionCommand{EntityID: intent.ID, To: IntentCancelled.State(), Reason: ReasonCancelledByUser, Actor: ActorSystem}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "durable-cancel-before-contact"); !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v, want context cancelled", err)
	}
	if calls := adapter.Calls(); len(calls) != 0 {
		t.Fatalf("indexer calls=%#v, want none", calls)
	}
	got, err := repo.GetIntent(intent.ID)
	if err != nil || got.State != IntentCancelled {
		t.Fatalf("intent=%#v err=%v", got, err)
	}
}

func TestSearchPersistenceFailureRecoversRunAndIntent(t *testing.T) {
	injected := errors.New("injected persistence failure")
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p")}, nil
	}}
	_, repo, service, intent, _, _ := newSearchFixture(t, adapter)
	original := service.persist
	service.persist = func(context.Context, *Intent, indexer.Policy, int64, *SearchQueryAttempt, []indexer.Torrent, bool) (bool, bool, error) {
		return false, false, injected
	}
	if _, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "fail"); !errors.Is(err, injected) {
		t.Fatalf("error=%v", err)
	}
	runs, _ := repo.ListSearchRunsByIntent(intent.ID)
	got, _ := repo.GetIntent(intent.ID)
	if len(runs) != 1 || runs[0].State != SearchFailed || got.State != IntentWanted {
		t.Fatalf("runs=%#v intent=%#v", runs, got)
	}
	service.persist = original
	if _, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "recover"); err != nil {
		t.Fatalf("recovery search: %v", err)
	}
}

func TestSearchReplayReconcilesInterruptedRunAfterRestart(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p")}, nil
	}}
	td, repo, service, intent, _, clock := newSearchFixture(t, adapter)
	run, created, err := service.engine.CreateSearchRunWithStatus(CreateSearchRunCommand{IntentID: intent.ID, Trigger: TriggerManual, Query: "Test Movie 2026", Actor: ActorSystem, IdempotencyKey: "interrupted"})
	if err != nil || !created {
		t.Fatalf("create interrupted run=%#v created=%v err=%v", run, created, err)
	}
	attempt := &SearchQueryAttempt{SearchRunID: run.ID, Sequence: 1, Query: "Test Movie 2026", Category: indexer.CategoryMovies, Page: 1, Indexers: []string{"fixture"}, Errors: map[string]string{}, StartedAt: clock.Now(), FinishedAt: clock.Now()}
	if err := repo.CreateQueryAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateSearchCandidateObservation(&SearchCandidateObservation{QueryAttemptID: attempt.ID, InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Indexers: []string{"fixture"}, Raw: `[{"name":"preserved"}]`, PolicyEvidence: []byte(`{}`), ObservedAt: clock.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := td.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	repo = NewRepository(reopened.DB)
	indexerRepo := indexer.NewRepository(reopened.DB)
	managed := indexer.NewService(indexerRepo, indexer.NewRegistry(map[string]indexer.Factory{
		"fixture": func(indexer.Configuration) (indexer.Indexer, error) { return adapter, nil },
	}), nil)
	if err := managed.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	qualityService := quality.NewService(quality.NewRepository(reopened))
	restarted, err := NewSearchService(repo, NewEngine(repo, clock, nil), managed, qualityService, clock, DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := restarted.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "interrupted")
	if err != nil {
		t.Fatal(err)
	}
	if len(adapter.Calls()) != 0 || replayed.Run.State != SearchFailed || replayed.Run.Reason != ReasonSearchInterrupted || len(replayed.Attempts) != 1 || len(replayed.Attempts[0].Observations) != 1 {
		t.Fatalf("replay=%#v calls=%#v", replayed, adapter.Calls())
	}
	got, _ := repo.GetIntent(intent.ID)
	if got.State != IntentWanted || got.Reason != ReasonSearchInterrupted {
		t.Fatalf("intent=%#v", got)
	}
	if _, err := restarted.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "later-key"); err != nil {
		t.Fatal(err)
	}
	if len(adapter.Calls()) != 2 {
		t.Fatalf("later contacts=%#v", adapter.Calls())
	}
}

func TestSearchCancellationInsidePersistenceRollsBackAllEvidence(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p")}, nil
	}}
	_, repo, service, intent, _, _ := newSearchFixture(t, adapter)
	ctx, cancel := context.WithCancel(context.Background())
	service.beforePersistCommit = func(context.Context) { cancel() }
	if _, err := service.Search(ctx, intent.ID, TriggerManual, ActorSystem, "cancel-in-tx"); !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v", err)
	}
	attempts, _ := repo.ListQueryAttemptsByIntent(intent.ID)
	reservoir, _ := repo.ListReservoirByIntent(intent.ID)
	runs, _ := repo.ListSearchRunsByIntent(intent.ID)
	candidates, candidateErr := repo.ListCandidatesBySearchRun(runs[0].ID)
	if len(attempts) != 0 || len(reservoir) != 0 || candidateErr != nil || len(candidates) != 0 {
		t.Fatalf("attempts=%#v reservoir=%#v candidates=%#v err=%v", attempts, reservoir, candidates, candidateErr)
	}
}

func TestReservoirRanksAcceptedByScoreThenHash(t *testing.T) {
	_, repo, _, intent, _, clock := newSearchFixture(t)
	for _, entry := range []*CandidateReservoirEntry{
		{IntentID: intent.ID, InfoHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Accepted: true, Score: 5, PolicyEvidence: []byte(`{}`), FirstSeenAt: clock.Now(), LastSeenAt: clock.Now()},
		{IntentID: intent.ID, InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Accepted: true, Score: 10, PolicyEvidence: []byte(`{}`), FirstSeenAt: clock.Now(), LastSeenAt: clock.Now()},
		{IntentID: intent.ID, InfoHash: "cccccccccccccccccccccccccccccccccccccccc", Accepted: false, Score: 100, PolicyEvidence: []byte(`{}`), FirstSeenAt: clock.Now(), LastSeenAt: clock.Now()},
	} {
		if err := repo.UpsertReservoirEntry(entry); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.ReRankReservoirContext(context.Background(), intent.ID); err != nil {
		t.Fatal(err)
	}
	entries, err := repo.ListReservoirByIntent(intent.ID)
	if err != nil || len(entries) != 3 || entries[0].InfoHash[0] != 'a' || entries[1].InfoHash[0] != 'b' || entries[2].InfoHash[0] != 'c' {
		t.Fatalf("entries=%#v err=%v", entries, err)
	}
}

func TestSearchStrategyKeepsHealthyIndexerResultWhenSiblingFails(t *testing.T) {
	healthy := &strategyAdapter{name: "healthy", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p")}, nil
	}}
	late := &strategyAdapter{name: "late", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		time.Sleep(10 * time.Millisecond)
		return nil, errors.New("late indexer")
	}}
	_, _, service, intent, _, _ := newSearchFixture(t, healthy, late)
	result, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "late")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Reservoir) != 1 || !result.Reservoir[0].Accepted || result.Attempts[0].Errors["late"] != string(indexer.ErrKindUnavailable) {
		t.Fatalf("result = %#v", result)
	}
}

func TestSearchStrategyUsesTVCategoryForShows(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Show.S01E01.2026.1080p")}, nil
	}}
	_, repo, service, _, _, _ := newSearchFixture(t, adapter)
	show := mustCreateIntent(t, repo, newIntent(MediaTypeShow, "tvdb:strategy"))
	if _, err := service.Search(context.Background(), show.ID, TriggerManual, ActorSystem, "show"); err != nil {
		t.Fatal(err)
	}
	if calls := adapter.Calls(); len(calls) != 2 || calls[0].category != indexer.CategoryTV || calls[1].category != indexer.CategoryTV {
		t.Fatalf("calls = %#v", calls)
	}
}

func TestSearchStrategyCollapsesRepeatedRejectedResults(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(_ context.Context, _ string, options indexer.SearchOptions) ([]indexer.Torrent, error) {
		torrent := validStrategyTorrent("Test.Movie.2026.1080p")
		torrent.Source = fmt.Sprintf("fixture-page-%d", options.Page)
		torrent.Seeds = options.Page
		return []indexer.Torrent{torrent}, nil
	}}
	_, repo, service, intent, qualityService, _ := newSearchFixture(t, adapter)
	profile, err := qualityService.Get(intent.QualityProfileID)
	if err != nil {
		t.Fatal(err)
	}
	profile.Policy.MinSizeBytes = 3 << 30
	if err := qualityService.Update(profile); err != nil {
		t.Fatal(err)
	}
	result, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "duplicate")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Attempts) != 4 || len(result.Reservoir) != 1 || result.Reservoir[0].Accepted || result.Reservoir[0].RejectReason != "size_below_minimum" {
		t.Fatalf("result = %#v", result)
	}
	evidence, err := repo.ListCandidatesBySearchRun(result.Run.ID)
	if err != nil || len(evidence) != 1 {
		t.Fatalf("source evidence = %#v, %v", evidence, err)
	}
	entry := result.Reservoir[0]
	if entry.SourceCandidateID != evidence[0].ID || entry.Raw != evidence[0].Raw || string(entry.Parsed) != string(evidence[0].Parsed) || len(entry.PolicyEvidence) == 0 || evidence[0].Seeds != 2 {
		t.Fatalf("source=%#v reservoir=%#v", evidence[0], entry)
	}
}

func TestSearchObservationsRemainAppendOnlyAcrossRestart(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(_ context.Context, _ string, options indexer.SearchOptions) ([]indexer.Torrent, error) {
		torrent := validStrategyTorrent("Test.Movie.2026.1080p")
		torrent.Source = fmt.Sprintf("source-%d", options.Page)
		return []indexer.Torrent{torrent}, nil
	}}
	td, _, service, intent, qualityService, _ := newSearchFixture(t, adapter)
	profile, _ := qualityService.Get(intent.QualityProfileID)
	profile.Policy.MinSizeBytes = 3 << 30
	if err := qualityService.Update(profile); err != nil {
		t.Fatal(err)
	}
	result, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "observations")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Attempts) != 4 {
		t.Fatalf("attempts=%#v", result.Attempts)
	}
	for _, attempt := range result.Attempts {
		if len(attempt.Observations) != 1 {
			t.Fatalf("in-memory observation=%#v", attempt)
		}
	}
	history, err := service.History(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, attempt := range history.Attempts {
		wantSource := fmt.Sprintf("source-%d", attempt.Page)
		if len(attempt.Observations) != 1 || attempt.Observations[0].QueryAttemptID != attempt.ID || !strings.Contains(attempt.Observations[0].Raw, wantSource) {
			t.Fatalf("attempt observation=%#v", attempt)
		}
	}
	if err := td.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted := NewRepository(reopened.DB)
	afterRestart, err := restarted.ListQueryAttemptsByIntent(intent.ID)
	if err != nil || len(afterRestart) != 4 {
		t.Fatalf("restart attempts=%#v err=%v", afterRestart, err)
	}
	for _, attempt := range afterRestart {
		if len(attempt.Observations) != 1 || !strings.Contains(attempt.Observations[0].Raw, fmt.Sprintf("source-%d", attempt.Page)) {
			t.Fatalf("restart observation=%#v", attempt)
		}
	}
}

func TestSearchStrategyRefreshesStalePoolAndSurvivesRestart(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.1080p")}, nil
	}}
	td, repo, service, intent, _, clock := newSearchFixture(t, adapter)
	stale := &CandidateReservoirEntry{IntentID: intent.ID, InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Title: "old", Indexers: []string{"fixture"}, PolicyEvidence: []byte(`{}`), PolicyVersion: 1, FirstSeenAt: clock.Now().Add(-8 * time.Hour), LastSeenAt: clock.Now().Add(-8 * time.Hour)}
	if err := repo.UpsertReservoirEntry(stale); err != nil {
		t.Fatal(err)
	}
	result, err := service.Refresh(context.Background(), intent.ID, TriggerManual, ActorSystem, "refresh")
	if err != nil || !result.Refreshed || len(adapter.Calls()) != 2 {
		t.Fatalf("refresh result=%#v err=%v", result, err)
	}
	attempts, err := repo.ListQueryAttemptsByIntent(intent.ID)
	if err != nil || len(attempts) != 2 {
		t.Fatalf("restart history before reopen=%#v err=%v", attempts, err)
	}
	entries, err := repo.ListReservoirByIntent(intent.ID)
	if err != nil || len(entries) != 2 {
		t.Fatalf("restart pool=%#v err=%v", entries, err)
	}
	if err := td.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted := NewRepository(reopened.DB)
	if history, err := restarted.ListQueryAttemptsByIntent(intent.ID); err != nil || len(history) != 2 {
		t.Fatalf("restart history=%#v err=%v", history, err)
	}
	if pool, err := restarted.ListReservoirByIntent(intent.ID); err != nil || len(pool) != 2 {
		t.Fatalf("restart pool=%#v err=%v", pool, err)
	}
}

func TestSearchStrategyDoesNotBroadenForAbsentPreferredQuality(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Movie.2026.720p")}, nil
	}}
	_, _, service, intent, qualityService, _ := newSearchFixture(t, adapter)
	profile, err := qualityService.Get(intent.QualityProfileID)
	if err != nil {
		t.Fatal(err)
	}
	profile.Policy.PreferredQualityIDs = []int{14}
	if err := qualityService.Update(profile); err != nil {
		t.Fatal(err)
	}
	result, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "preference")
	calls := adapter.Calls()
	if err != nil || len(calls) != 2 || calls[0].page != 1 || calls[1].page != 1 || len(result.Reservoir) != 1 || !result.Reservoir[0].Accepted {
		t.Fatalf("result=%#v err=%v", result, err)
	}
}

func TestSearchStrategyCancellationCreatesNoDownloadAttempt(t *testing.T) {
	started := make(chan struct{})
	adapter := &strategyAdapter{name: "fixture", search: func(ctx context.Context, _ string, _ indexer.SearchOptions) ([]indexer.Torrent, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	_, repo, service, intent, _, _ := newSearchFixture(t, adapter)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := service.Search(ctx, intent.ID, TriggerManual, ActorSystem, "cancelled"); done <- err }()
	<-started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("search error = %v", err)
	}
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil || len(attempts) != 0 {
		t.Fatalf("download attempts = %#v, %v", attempts, err)
	}
	runs, err := repo.ListSearchRunsByIntent(intent.ID)
	if err != nil || len(runs) != 1 || runs[0].State != SearchCancelled {
		t.Fatalf("runs = %#v, %v", runs, err)
	}
	if refreshed, err := repo.GetIntent(intent.ID); err != nil || refreshed.State != IntentWanted || refreshed.Reason != ReasonSearchCancelled {
		t.Fatalf("intent = %#v, %v", refreshed, err)
	}
}

func TestSearchStrategyRejectsMovieTitleMismatch(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{
			{Name: "Peaky.Blinders.The.Immortal.Man.2026.1080p.WEB.h264-ETHEL", Magnet: "magnet:?xt=urn:btih:1111111111111111111111111111111111111111", Source: "fixture", Seeds: 100, SizeBytes: 4000000000},
			{Name: "Colony.2026.1080p.WEB.h264-GRP", Magnet: "magnet:?xt=urn:btih:2222222222222222222222222222222222222222", Source: "fixture", Seeds: 50, SizeBytes: 4000000000},
		}, nil
	}}
	_, repo, service, _, _, _ := newSearchFixture(t, adapter)
	movieIntent := mustCreateIntent(t, repo, &Intent{
		MediaType:        MediaTypeMovie,
		ExternalKey:      "tmdb:colony-2026",
		Title:            "Colony",
		Year:             2026,
		Monitored:        true,
		QualityProfileID: 1,
		RootFolderPath:   "/media/movies",
		State:            IntentWanted,
		Reason:           ReasonIntentCreated,
		PolicyVersion:    1,
		CreatedAt:        testClock,
	})

	result, err := service.Search(context.Background(), movieIntent.ID, TriggerManual, ActorSystem, "movie-title-check")
	if err != nil {
		t.Fatal(err)
	}

	foundPeaky := false
	foundColony := false
	for _, entry := range result.Reservoir {
		if strings.Contains(entry.Title, "Peaky.Blinders") {
			foundPeaky = true
			if entry.Accepted {
				t.Fatalf("Peaky Blinders should be rejected for Colony intent, got accepted with score %f", entry.Score)
			}
			if !strings.Contains(entry.RejectReason, "identity_mismatch") {
				t.Fatalf("expected identity_mismatch in reject reason, got %q", entry.RejectReason)
			}
		}
		if strings.Contains(entry.Title, "Colony") {
			foundColony = true
			if !entry.Accepted {
				t.Fatalf("Colony should be accepted, got rejected with reason %q", entry.RejectReason)
			}
		}
	}
	if !foundPeaky || !foundColony {
		t.Fatalf("expected both candidates in reservoir, foundPeaky=%v foundColony=%v", foundPeaky, foundColony)
	}
}

func newEpisodeIntent(externalKey, title string) *Intent {
	return &Intent{
		MediaType:        MediaTypeEpisode,
		ExternalKey:      externalKey,
		Title:            title,
		Year:             2008,
		Monitored:        true,
		QualityProfileID: 1,
		RootFolderPath:   "/media/tv",
		State:            IntentWanted,
		Reason:           ReasonIntentCreated,
		PolicyVersion:    1,
		CreatedAt:        testClock,
	}
}

func TestPolicyBuildsTargetFromIntent(t *testing.T) {
	_, repo, service, _, _, _ := newSearchFixture(t)
	intent := mustCreateIntent(t, repo, newEpisodeIntent("tmdb:100:s5e1", "Test Show S05E01"))
	policy, err := service.policy(context.Background(), intent)
	if err != nil {
		t.Fatal(err)
	}
	want := indexer.Target{Kind: indexer.TargetEpisode, Titles: []string{"Test Show"}, Year: 2008, TmdbID: 100, Season: 5, Episode: 1}
	if policy.Target == nil || !reflect.DeepEqual(*policy.Target, want) {
		t.Fatalf("episode target = %+v, want %+v", policy.Target, want)
	}
	movie := mustCreateIntent(t, repo, &Intent{MediaType: MediaTypeMovie, ExternalKey: "tmdb:438631", Title: " Dune ", Year: 2021, Monitored: true, QualityProfileID: 1, RootFolderPath: "/media/movies", State: IntentWanted, Reason: ReasonIntentCreated, PolicyVersion: 1, CreatedAt: testClock})
	policy, err = service.policy(context.Background(), movie)
	if err != nil {
		t.Fatal(err)
	}
	want = indexer.Target{Kind: indexer.TargetMovie, Titles: []string{"Dune"}, Year: 2021, TmdbID: 438631}
	if policy.Target == nil || !reflect.DeepEqual(*policy.Target, want) {
		t.Fatalf("movie target = %+v, want %+v", policy.Target, want)
	}
}

func TestPolicyFailsOnTargetResolverError(t *testing.T) {
	_, repo, service, _, _, _ := newSearchFixture(t)
	intent := mustCreateIntent(t, repo, newEpisodeIntent("tmdb:100:s5e1", "Test Show S05E01"))
	resolverErr := errors.New("metadata unavailable")
	service.SetTargetResolver(func(context.Context, *Intent, *indexer.Target) error { return resolverErr })
	if _, err := service.policy(context.Background(), intent); !errors.Is(err, resolverErr) {
		t.Fatalf("policy error = %v, want %v", err, resolverErr)
	}
}

func sceneOffsetResolver(_ context.Context, intent *Intent, target *indexer.Target) error {
	if intent.MediaType == MediaTypeEpisode {
		target.SceneEpisodeOffsets = map[int]int{2: 24}
	}
	return nil
}

func TestRetryControllerSearchUsesTargetResolver(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Show.S02E05.1080p.WEB-DL")}, nil
	}}
	_, repo, service, _, _, _ := newSearchFixture(t, adapter)
	intent := mustCreateIntent(t, repo, newEpisodeIntent("tmdb:100:s1e29", "Test Show S01E29"))
	controller := &RetryController{search: service}
	result, err := controller.search.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "before-resolver")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Reservoir) != 1 || result.Reservoir[0].Accepted || result.Reservoir[0].RejectReason != "episode_mismatch" {
		t.Fatalf("without scene offsets the release must be rejected as episode_mismatch, got %#v", result.Reservoir)
	}
	controller.SetTargetResolver(sceneOffsetResolver)
	result, err = controller.search.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "after-resolver")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Reservoir) != 1 || !result.Reservoir[0].Accepted {
		t.Fatalf("retry search must apply the resolver's scene offsets, got %#v", result.Reservoir)
	}
}

func TestSearchPlanIncludesBareShowTitleForEpisodes(t *testing.T) {
	intent := newEpisodeIntent("tmdb:100:s5e1", "Test Show S05E01")
	plan := intentPlan(intent, baseTarget(intent))
	if got := planTexts(plan.primary); !reflect.DeepEqual(got, []string{"Test Show S05E01", "Test Show S05", "Test Show"}) {
		t.Fatalf("episode primary queries = %v", got)
	}
}

// A season pack is a good release for a single wanted episode: it contains
// the episode. It must be accepted, not silently rejected as a mismatch.
func TestSearchStrategyAcceptsSeasonPackForEpisodeIntent(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{validStrategyTorrent("Test.Show.S05.1080p.WEB-DL")}, nil
	}}
	_, repo, service, _, _, _ := newSearchFixture(t, adapter)
	intent := mustCreateIntent(t, repo, newEpisodeIntent("tmdb:100:s5e1", "Test Show S05E01"))
	result, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "season-pack")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Reservoir) != 1 || !result.Reservoir[0].Accepted {
		t.Fatalf("season pack covering the wanted episode must be accepted, got %#v", result.Reservoir)
	}
}

// ReRankStale must rebuild the full intent policy, not just the quality
// profile: dropping the target's season/episode would make every re-ranked
// episode intent accept any release of its show, including other episodes.
func TestReRankStaleKeepsEpisodeRequirement(t *testing.T) {
	_, repo, service, _, qualityService, _ := newSearchFixture(t)
	intent := mustCreateIntent(t, repo, newEpisodeIntent("tmdb:100:s5e1", "Test Show S05E01"))
	profile, err := qualityService.Get(intent.QualityProfileID)
	if err != nil {
		t.Fatal(err)
	}
	raw := `[{"name":"Test Show S05E09 1080p WEB-DL","magnet":"magnet:?xt=urn:btih:aabbccddeeff00112233445566778899aabbccdd","source":"fixture","sizeBytes":1000000000,"seeds":10}]`
	if err := repo.UpsertReservoirEntry(&CandidateReservoirEntry{
		IntentID: intent.ID, InfoHash: "aabbccddeeff00112233445566778899aabbccdd",
		Title: "Test Show S05E09 1080p WEB-DL", Raw: raw, Accepted: false,
		PolicyVersion: profile.PolicyVersion - 1, FirstSeenAt: testClock, LastSeenAt: testClock,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := service.ReRankStale(context.Background()); err != nil {
		t.Fatal(err)
	}

	entries, err := repo.ListReservoirByIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("reservoir entries = %d, want 1", len(entries))
	}
	if entries[0].Accepted {
		t.Fatal("re-rank accepted a release for a different episode; the episode requirement was lost")
	}
}

func TestReRankStaleAppliesSceneOffsets(t *testing.T) {
	_, repo, service, _, qualityService, _ := newSearchFixture(t)
	intent := mustCreateIntent(t, repo, newEpisodeIntent("tmdb:100:s1e29", "Test Show S01E29"))
	profile, err := qualityService.Get(intent.QualityProfileID)
	if err != nil {
		t.Fatal(err)
	}
	service.SetTargetResolver(sceneOffsetResolver)
	raw := `[{"name":"Test Show S02E05 1080p WEB-DL","magnet":"magnet:?xt=urn:btih:aabbccddeeff00112233445566778899aabbccdd","source":"fixture","sizeBytes":1000000000,"seeds":10}]`
	if err := repo.UpsertReservoirEntry(&CandidateReservoirEntry{
		IntentID: intent.ID, InfoHash: "aabbccddeeff00112233445566778899aabbccdd",
		Title: "Test Show S02E05 1080p WEB-DL", Raw: raw, Accepted: false,
		PolicyVersion: profile.PolicyVersion - 1, FirstSeenAt: testClock, LastSeenAt: testClock,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := service.ReRankStale(context.Background()); err != nil {
		t.Fatal(err)
	}

	entries, err := repo.ListReservoirByIntent(intent.ID)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %d (%v), want 1", len(entries), err)
	}
	if !entries[0].Accepted {
		t.Fatalf("scene-mapped release stayed rejected (%s); re-rank must apply the show's scene offsets",
			entries[0].RejectReason)
	}
}

func TestSearchRefreshReevaluationAppliesTargetIdentity(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return nil, nil
	}}
	_, repo, service, intent, qualityService, clock := newSearchFixture(t, adapter)
	profile, err := qualityService.Get(intent.QualityProfileID)
	if err != nil {
		t.Fatal(err)
	}
	raw := `[{"name":"Other.Film.2026.1080p.WEB-DL","magnet":"magnet:?xt=urn:btih:aabbccddeeff00112233445566778899aabbccdd","source":"fixture","sizeBytes":1,"seeds":3}]`
	if err := repo.UpsertReservoirEntry(&CandidateReservoirEntry{
		IntentID: intent.ID, InfoHash: "aabbccddeeff00112233445566778899aabbccdd",
		Title: "Other.Film.2026.1080p.WEB-DL", Raw: raw, Accepted: true, Score: 99,
		PolicyVersion: profile.PolicyVersion - 1, FirstSeenAt: clock.Now(), LastSeenAt: clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	result, err := service.Refresh(context.Background(), intent.ID, TriggerManual, ActorSystem, "refresh-identity")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Reservoir) != 1 || result.Reservoir[0].Accepted || !strings.Contains(result.Reservoir[0].RejectReason, "identity_mismatch") || result.Reservoir[0].PolicyVersion != profile.PolicyVersion {
		t.Fatalf("reservoir = %#v", result.Reservoir)
	}
}

func TestPruneSearchCandidateObservationsDeletesOnlyOlderThanCutoff(t *testing.T) {
	_, repo, service, intent, _, clock := newSearchFixture(t, &strategyAdapter{name: "fixture"})
	run, _, err := service.engine.CreateSearchRunWithStatus(CreateSearchRunCommand{IntentID: intent.ID, Trigger: TriggerManual, Query: "Test Movie 2026", Actor: ActorSystem, IdempotencyKey: "prune"})
	if err != nil {
		t.Fatal(err)
	}
	attempt := &SearchQueryAttempt{SearchRunID: run.ID, Sequence: 1, Query: "Test Movie 2026", Category: indexer.CategoryMovies, Page: 1, Indexers: []string{"fixture"}, Errors: map[string]string{}, StartedAt: clock.Now(), FinishedAt: clock.Now()}
	if err := repo.CreateQueryAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	now := clock.Now()
	for hash, at := range map[string]time.Time{
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": now.Add(-8 * 24 * time.Hour),
		"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb": now.Add(-time.Hour),
	} {
		if err := repo.CreateSearchCandidateObservation(&SearchCandidateObservation{QueryAttemptID: attempt.ID, InfoHash: hash, Indexers: []string{"fixture"}, PolicyEvidence: []byte(`{}`), ObservedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	deleted, err := repo.PruneSearchCandidateObservations(now.Add(-7 * 24 * time.Hour))
	if err != nil || deleted != 1 {
		t.Fatalf("deleted=%d err=%v", deleted, err)
	}
	left, err := repo.ListSearchCandidateObservations(attempt.ID)
	if err != nil || len(left) != 1 || left[0].InfoHash != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("left=%#v err=%v", left, err)
	}
}
