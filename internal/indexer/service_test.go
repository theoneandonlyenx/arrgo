package indexer_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/scrapers"
)

type serviceClock struct {
	mu  sync.Mutex
	now time.Time
}

func newServiceClock() *serviceClock {
	return &serviceClock{now: time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)}
}

func (c *serviceClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *serviceClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

type serviceAdapter struct {
	descriptor indexer.Descriptor
	search     func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error)
	probe      func(context.Context) error

	mu          sync.Mutex
	searchCalls int
	probeCalls  int
}

func (a *serviceAdapter) Descriptor() indexer.Descriptor { return a.descriptor }

func (a *serviceAdapter) Search(ctx context.Context, query string, options indexer.SearchOptions) ([]indexer.Torrent, error) {
	a.mu.Lock()
	a.searchCalls++
	a.mu.Unlock()
	if a.search == nil {
		return nil, nil
	}
	return a.search(ctx, query, options)
}

func (a *serviceAdapter) Probe(ctx context.Context) error {
	a.mu.Lock()
	a.probeCalls++
	a.mu.Unlock()
	if a.probe == nil {
		return nil
	}
	return a.probe(ctx)
}

func (a *serviceAdapter) calls() (search, probe int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.searchCalls, a.probeCalls
}

type serviceHarness struct {
	repo    *indexer.Repository
	service *indexer.Service
	clock   *serviceClock
}

type serviceEntry struct {
	name       string
	kind       string
	adapter    *serviceAdapter
	categories []string
	timeout    time.Duration
	rate       time.Duration
}

func newServiceHarness(t *testing.T, clock *serviceClock, entries ...serviceEntry) *serviceHarness {
	t.Helper()
	return newServiceHarnessWithRepository(t, newTestRepository(t), clock, entries...)
}

func newServiceHarnessWithRepository(t *testing.T, repo *indexer.Repository, clock *serviceClock, entries ...serviceEntry) *serviceHarness {
	t.Helper()
	factories := make(map[string]indexer.Factory, len(entries))
	for _, entry := range entries {
		entry := entry
		if entry.timeout == 0 {
			entry.timeout = time.Second
		}
		if entry.rate == 0 {
			entry.rate = time.Millisecond
		}
		_, err := repo.SaveConfiguration(context.Background(), indexer.Configuration{
			Kind: entry.kind, Name: entry.name, BaseURL: "https://indexer.example", Enabled: true, Categories: entry.categories, RateLimit: entry.rate, Timeout: entry.timeout,
		})
		if err != nil {
			t.Fatalf("save configuration %q: %v", entry.name, err)
		}
		factories[entry.kind] = func(configuration indexer.Configuration) (indexer.Indexer, error) {
			return entry.adapter, nil
		}
	}
	service := indexer.NewService(repo, indexer.NewRegistry(factories), clock)
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("reload service: %v", err)
	}
	return &serviceHarness{repo: repo, service: service, clock: clock}
}

func TestServiceSearchContactsOnlyCategoryCompatibleConfigurations(t *testing.T) {
	movie := &serviceAdapter{descriptor: indexer.Descriptor{Kind: "movie", Categories: []string{indexer.CategoryMovies}}}
	tvOnly := &serviceAdapter{descriptor: indexer.Descriptor{Kind: "eztv", Categories: []string{indexer.CategoryTV}}}
	restricted := &serviceAdapter{descriptor: indexer.Descriptor{Kind: "both", Categories: []string{indexer.CategoryMovies, indexer.CategoryTV}}}
	harness := newServiceHarness(t, newServiceClock(),
		serviceEntry{name: "Movie", kind: "movie", adapter: movie},
		serviceEntry{name: "EZTV", kind: "eztv", adapter: tvOnly},
		serviceEntry{name: "TV restricted", kind: "both", categories: []string{indexer.CategoryTV}, adapter: restricted},
	)
	_, outcomes, err := harness.service.SearchAllRaw(context.Background(), "movie", indexer.SearchOptions{Category: indexer.CategoryMovies})
	if err != nil || len(outcomes) != 1 || outcomes[0].Name != "Movie" {
		t.Fatalf("movie outcomes=%#v error=%v", outcomes, err)
	}
	if calls, _ := movie.calls(); calls != 1 {
		t.Fatalf("movie calls=%d, want 1", calls)
	}
	if calls, _ := tvOnly.calls(); calls != 0 {
		t.Fatalf("EZTV calls=%d, want 0", calls)
	}
	if calls, _ := restricted.calls(); calls != 0 {
		t.Fatalf("restricted calls=%d, want 0", calls)
	}
	for _, name := range []string{"EZTV", "TV restricted"} {
		if health, reason := configurationHealth(t, harness.repo, name); health != indexer.HealthUnknown || reason != "" {
			t.Fatalf("unsupported %s health=%q/%q, want unchanged", name, health, reason)
		}
	}
}

func TestServiceNormalizesAndValidatesCategoryBeforeSelectingConfigurations(t *testing.T) {
	movie := &serviceAdapter{descriptor: indexer.Descriptor{Kind: "movie", Categories: []string{indexer.CategoryMovies}}}
	tv := &serviceAdapter{descriptor: indexer.Descriptor{Kind: "tv", Categories: []string{indexer.CategoryTV}}}
	harness := newServiceHarness(t, newServiceClock(),
		serviceEntry{name: "Movie", kind: "movie", adapter: movie},
		serviceEntry{name: "TV", kind: "tv", adapter: tv},
	)

	for _, test := range []struct {
		category string
		movie    int
		tv       int
	}{
		{category: "2", movie: 1, tv: 0},
		{category: "3", movie: 1, tv: 1},
	} {
		_, _, err := harness.service.SearchAllRaw(context.Background(), "query", indexer.SearchOptions{Category: test.category})
		if err != nil {
			t.Fatalf("legacy category %q: %v", test.category, err)
		}
		movieCalls, _ := movie.calls()
		tvCalls, _ := tv.calls()
		if movieCalls != test.movie || tvCalls != test.tv {
			t.Fatalf("legacy category %q calls = movie:%d tv:%d, want movie:%d tv:%d", test.category, movieCalls, tvCalls, test.movie, test.tv)
		}
	}

	_, outcomes, err := harness.service.SearchAllRaw(context.Background(), "query", indexer.SearchOptions{Category: "invalid"})
	if indexer.KindOf(err) != indexer.ErrKindMalformed || len(outcomes) != 0 {
		t.Fatalf("invalid category outcomes=%#v error=%v kind=%q", outcomes, err, indexer.KindOf(err))
	}
	movieCalls, _ := movie.calls()
	tvCalls, _ := tv.calls()
	if movieCalls != 1 || tvCalls != 1 {
		t.Fatalf("invalid category contacted adapters: movie:%d tv:%d", movieCalls, tvCalls)
	}
}

func TestServiceAnnotatesSameKindResultsWithStableConfigurationIdentity(t *testing.T) {
	repo := newTestRepository(t)
	ctx := context.Background()
	for _, name := range []string{"Tracker A", "Tracker B"} {
		if _, err := repo.SaveConfiguration(ctx, indexer.Configuration{Kind: "torznab", Name: name, BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second}); err != nil {
			t.Fatal(err)
		}
	}
	adapter := &serviceAdapter{descriptor: indexer.Descriptor{Kind: "torznab", Categories: []string{indexer.CategoryMovies}}, search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{{Name: "release", Source: "torznab"}}, nil
	}}
	service := indexer.NewService(repo, indexer.NewRegistry(map[string]indexer.Factory{
		"torznab": func(indexer.Configuration) (indexer.Indexer, error) { return adapter, nil },
	}), newServiceClock())
	if err := service.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	results, _, err := service.SearchAllRaw(ctx, "movie", indexer.SearchOptions{Category: indexer.CategoryMovies})
	if err != nil || len(results) != 2 {
		t.Fatalf("results=%#v error=%v", results, err)
	}
	if results[0].Source != "torznab" || results[1].Source != "torznab" || results[0].SourceConfigurationID == results[1].SourceConfigurationID || results[0].SourceName == results[1].SourceName {
		t.Fatalf("unstable same-kind provenance: %#v", results)
	}
}

func newServiceDatabase(t *testing.T) (*indexer.Repository, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "service-indexers.db")
	db, err := database.New(config.DatabaseConfig{Path: path})
	if err != nil {
		t.Fatalf("open service database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return indexer.NewRepository(db.DB), path
}

func lockIndexerConfigurationWrites(t *testing.T, path string) func() {
	t.Helper()
	locker, err := sql.Open("sqlite3", path+"?_busy_timeout=5000&_txlock=immediate")
	if err != nil {
		t.Fatalf("open locking database: %v", err)
	}
	tx, err := locker.Begin()
	if err != nil {
		_ = locker.Close()
		t.Fatalf("begin locking transaction: %v", err)
	}
	if _, err := tx.Exec("UPDATE indexer_configurations SET updated_at = updated_at"); err != nil {
		_ = tx.Rollback()
		_ = locker.Close()
		t.Fatalf("lock indexer configurations: %v", err)
	}
	return func() {
		_ = tx.Rollback()
		_ = locker.Close()
	}
}

func configurationHealth(t *testing.T, repo *indexer.Repository, name string) (indexer.Health, indexer.HealthReason) {
	t.Helper()
	configurations, err := repo.ListConfigurations(context.Background())
	if err != nil {
		t.Fatalf("list configurations: %v", err)
	}
	for _, configuration := range configurations {
		if configuration.Name == name {
			return configuration.Health, configuration.Reason
		}
	}
	t.Fatalf("configuration %q not found", name)
	return "", ""
}

func newPacedService(t *testing.T, rate time.Duration, adapter *serviceAdapter) *indexer.Service {
	t.Helper()
	repo := newTestRepository(t)
	if _, err := repo.SaveConfiguration(context.Background(), indexer.Configuration{
		Kind: "paced", Name: "Paced", BaseURL: "https://indexer.example", Enabled: true, RateLimit: rate, Timeout: time.Second,
	}); err != nil {
		t.Fatalf("save paced configuration: %v", err)
	}
	service := indexer.NewService(repo, indexer.NewRegistry(map[string]indexer.Factory{
		"paced": func(indexer.Configuration) (indexer.Indexer, error) { return adapter, nil },
	}), wallClock{})
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("reload paced service: %v", err)
	}
	return service
}

func TestServicePacedRawSearchWaitsForRateWindow(t *testing.T) {
	adapter := &serviceAdapter{}
	service := newPacedService(t, 50*time.Millisecond, adapter)
	if _, _, err := service.SearchAllRawPaced(context.Background(), "first", indexer.SearchOptions{}); err != nil {
		t.Fatalf("first paced search: %v", err)
	}
	started := time.Now()
	_, outcomes, err := service.SearchAllRawPaced(context.Background(), "second", indexer.SearchOptions{})
	if err != nil || len(outcomes) != 1 || outcomes[0].Err != nil {
		t.Fatalf("second paced search outcomes=%#v err=%v", outcomes, err)
	}
	if elapsed := time.Since(started); elapsed < 20*time.Millisecond {
		t.Fatalf("paced search returned after %s, before the rate window", elapsed)
	}
	if calls, _ := adapter.calls(); calls != 2 {
		t.Fatalf("search calls = %d, want 2", calls)
	}
}

func TestServicePacedRawSearchCancelsWhileWaitingForRateWindow(t *testing.T) {
	adapter := &serviceAdapter{}
	service := newPacedService(t, 200*time.Millisecond, adapter)
	if _, _, err := service.SearchAllRawPaced(context.Background(), "first", indexer.SearchOptions{}); err != nil {
		t.Fatalf("first paced search: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	type result struct {
		outcomes []indexer.SearchOutcome
		err      error
	}
	done := make(chan result, 1)
	go func() {
		_, outcomes, err := service.SearchAllRawPaced(ctx, "cancelled", indexer.SearchOptions{})
		done <- result{outcomes: outcomes, err: err}
	}()
	time.Sleep(10 * time.Millisecond)
	cancel()
	got := <-done
	if got.err == nil || len(got.outcomes) != 1 || indexer.KindOf(got.outcomes[0].Err) != indexer.ErrKindCancelled {
		t.Fatalf("cancelled paced search outcomes=%#v err=%v", got.outcomes, got.err)
	}
	if calls, _ := adapter.calls(); calls != 1 {
		t.Fatalf("search calls = %d, want no contact after cancellation", calls)
	}
}

func TestServicePacedCancellationDoesNotInflateQueue(t *testing.T) {
	adapter := &serviceAdapter{}
	service := newPacedService(t, 80*time.Millisecond, adapter)
	if _, _, err := service.SearchAllRawPaced(context.Background(), "first", indexer.SearchOptions{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, _, err := service.SearchAllRawPaced(ctx, "cancelled", indexer.SearchOptions{}); done <- err }()
	time.Sleep(10 * time.Millisecond)
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled queued search succeeded")
	}
	started := time.Now()
	if _, _, err := service.SearchAllRawPaced(context.Background(), "next", indexer.SearchOptions{}); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 130*time.Millisecond {
		t.Fatalf("cancelled reservation inflated queue: %s", elapsed)
	}
}

func TestServicePacedSearchSerializesConcurrentContacts(t *testing.T) {
	var mu sync.Mutex
	active, maximum := 0, 0
	adapter := &serviceAdapter{search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		mu.Lock()
		active++
		if active > maximum {
			maximum = active
		}
		mu.Unlock()
		time.Sleep(15 * time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
		return nil, nil
	}}
	service := newPacedService(t, 5*time.Millisecond, adapter)
	var group sync.WaitGroup
	for i := 0; i < 3; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			_, _, _ = service.SearchAllRawPaced(context.Background(), "concurrent", indexer.SearchOptions{})
		}()
	}
	group.Wait()
	if maximum != 1 {
		t.Fatalf("maximum concurrent contacts = %d, want 1", maximum)
	}
}

func TestServiceKeepsHealthyResultsWhenSiblingTimesOut(t *testing.T) {
	clock := newServiceClock()
	harness := newServiceHarness(t, clock,
		serviceEntry{name: "A", kind: "a", adapter: &serviceAdapter{search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
			return []indexer.Torrent{{Name: "A release", Source: "A", Magnet: "magnet:?xt=urn:btih:a"}}, nil
		}}},
		serviceEntry{name: "B", kind: "b", timeout: 10 * time.Millisecond, adapter: &serviceAdapter{search: func(ctx context.Context, _ string, _ indexer.SearchOptions) ([]indexer.Torrent, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}}},
	)

	got, outcomes, err := harness.service.SearchAll(context.Background(), "movie", indexer.SearchOptions{})
	if err != nil {
		t.Fatalf("SearchAll error = %v", err)
	}
	if len(got) != 1 || got[0].Source != "A" {
		t.Fatalf("results = %#v, want only A result", got)
	}
	if len(outcomes) != 2 || outcomes[0].Name != "A" || outcomes[0].Err != nil || outcomes[0].Count != 1 ||
		outcomes[1].Name != "B" || indexer.KindOf(outcomes[1].Err) != indexer.ErrKindTimeout {
		t.Fatalf("outcomes = %#v", outcomes)
	}
	if health, reason := configurationHealth(t, harness.repo, "A"); health != indexer.HealthHealthy || reason != "" {
		t.Errorf("A health = %q/%q, want healthy/empty", health, reason)
	}
	if health, reason := configurationHealth(t, harness.repo, "B"); health != indexer.HealthDegraded || reason != indexer.HealthReasonTimeout {
		t.Errorf("B health = %q/%q, want degraded/timeout", health, reason)
	}
}

func TestServiceReturnsAggregateErrorOnlyWhenEveryEnabledIndexerFails(t *testing.T) {
	clock := newServiceClock()
	harness := newServiceHarness(t, clock,
		serviceEntry{name: "Unavailable", kind: "unavailable", adapter: &serviceAdapter{search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
			return nil, errors.New("remote cookie=secret")
		}}},
		serviceEntry{name: "Malformed", kind: "malformed", adapter: &serviceAdapter{search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
			return nil, &indexer.Error{Kind: indexer.ErrKindMalformed, Msg: "safe malformed response"}
		}}},
	)

	got, outcomes, err := harness.service.SearchAll(context.Background(), "movie", indexer.SearchOptions{})
	if err == nil || !strings.Contains(err.Error(), "all enabled indexers failed") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("aggregate error = %v", err)
	}
	if got != nil || len(outcomes) != 2 || indexer.KindOf(outcomes[0].Err) != indexer.ErrKindUnavailable || indexer.KindOf(outcomes[1].Err) != indexer.ErrKindMalformed {
		t.Fatalf("results=%#v outcomes=%#v", got, outcomes)
	}
	if errors.Unwrap(outcomes[0].Err) != nil {
		t.Fatal("service outcome retains an unwrap path to the remote error")
	}
	if health, reason := configurationHealth(t, harness.repo, "Unavailable"); health != indexer.HealthDegraded || reason != indexer.HealthReasonUnavailable {
		t.Errorf("Unavailable health = %q/%q", health, reason)
	}
}

func TestServiceRecordsValidEmptyResultAsHealthy(t *testing.T) {
	harness := newServiceHarness(t, newServiceClock(), serviceEntry{name: "Empty", kind: "empty", adapter: &serviceAdapter{}})

	got, outcomes, err := harness.service.SearchAll(context.Background(), "movie", indexer.SearchOptions{})
	if err != nil || len(got) != 0 || len(outcomes) != 1 || outcomes[0].Count != 0 || outcomes[0].Err != nil {
		t.Fatalf("results=%#v outcomes=%#v error=%v", got, outcomes, err)
	}
	if health, reason := configurationHealth(t, harness.repo, "Empty"); health != indexer.HealthHealthy || reason != "" {
		t.Errorf("Empty health = %q/%q, want healthy/empty", health, reason)
	}
}

func TestServiceRateGateRejectsContactUntilClockAdvances(t *testing.T) {
	clock := newServiceClock()
	adapter := &serviceAdapter{}
	harness := newServiceHarness(t, clock, serviceEntry{name: "Gated", kind: "gated", rate: time.Second, adapter: adapter})

	if _, _, err := harness.service.SearchAll(context.Background(), "movie", indexer.SearchOptions{}); err != nil {
		t.Fatalf("first search: %v", err)
	}
	_, outcomes, err := harness.service.SearchAll(context.Background(), "movie", indexer.SearchOptions{})
	if err == nil || len(outcomes) != 1 || indexer.KindOf(outcomes[0].Err) != indexer.ErrKindRateLimited {
		t.Fatalf("second search outcomes=%#v error=%v", outcomes, err)
	}
	if searchCalls, _ := adapter.calls(); searchCalls != 1 {
		t.Fatalf("search calls = %d, want 1 while gated", searchCalls)
	}
	if health, reason := configurationHealth(t, harness.repo, "Gated"); health != indexer.HealthDegraded || reason != indexer.HealthReasonRateLimited {
		t.Errorf("Gated health = %q/%q", health, reason)
	}

	clock.Advance(time.Second)
	if _, _, err := harness.service.SearchAll(context.Background(), "movie", indexer.SearchOptions{}); err != nil {
		t.Fatalf("search after rate window: %v", err)
	}
	if searchCalls, _ := adapter.calls(); searchCalls != 2 {
		t.Errorf("search calls = %d, want 2", searchCalls)
	}
}

func TestServiceDoesNotOutliveAlreadyCancelledCaller(t *testing.T) {
	clock := newServiceClock()
	harness := newServiceHarness(t, clock, serviceEntry{name: "Cancelled", kind: "cancelled", adapter: &serviceAdapter{search: func(ctx context.Context, _ string, _ indexer.SearchOptions) ([]indexer.Torrent, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, outcomes, err := harness.service.SearchAll(ctx, "movie", indexer.SearchOptions{})
	if err == nil || len(outcomes) != 1 || indexer.KindOf(outcomes[0].Err) != indexer.ErrKindCancelled {
		t.Fatalf("outcomes=%#v error=%v", outcomes, err)
	}
	if health, reason := configurationHealth(t, harness.repo, "Cancelled"); health != indexer.HealthUnknown || reason != "" {
		t.Errorf("Cancelled health = %q/%q, want unchanged", health, reason)
	}
}

func TestServiceReloadDoesNotChangeRunningSearchSnapshot(t *testing.T) {
	clock := newServiceClock()
	repo := newTestRepository(t)
	configuration, err := repo.SaveConfiguration(context.Background(), indexer.Configuration{
		Kind: "switchable", Name: "old", BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("save configuration: %v", err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	old := &serviceAdapter{search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		close(started)
		<-release
		return []indexer.Torrent{{Name: "old", Source: "old", Magnet: "magnet:?xt=urn:btih:old"}}, nil
	}}
	newAdapter := &serviceAdapter{search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{{Name: "new", Source: "new", Magnet: "magnet:?xt=urn:btih:new"}}, nil
	}}
	registry := indexer.NewRegistry(map[string]indexer.Factory{
		"switchable": func(c indexer.Configuration) (indexer.Indexer, error) {
			if c.Name == "old" {
				return old, nil
			}
			return newAdapter, nil
		},
	})
	service := indexer.NewService(repo, registry, clock)
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("initial reload: %v", err)
	}
	completed := make(chan []indexer.Torrent, 1)
	go func() {
		got, _, _ := service.SearchAll(context.Background(), "movie", indexer.SearchOptions{})
		completed <- got
	}()
	<-started
	configuration.Name = "new"
	if _, err := repo.SaveConfiguration(context.Background(), configuration); err != nil {
		t.Fatalf("replace configuration: %v", err)
	}
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("reload replacement: %v", err)
	}
	close(release)
	if got := <-completed; len(got) != 1 || got[0].Source != "old" {
		t.Fatalf("in-flight results = %#v, want old snapshot", got)
	}
	if health, reason := configurationHealth(t, repo, "new"); health != indexer.HealthUnknown || reason != "" {
		t.Fatalf("old snapshot changed replacement health = %q/%q", health, reason)
	}
	clock.Advance(time.Millisecond)
	if got, _, err := service.SearchAll(context.Background(), "movie", indexer.SearchOptions{}); err != nil || len(got) != 1 || got[0].Source != "new" {
		t.Fatalf("replacement results=%#v error=%v", got, err)
	}
}

func TestServiceTestConnectionReturnsCurrentPersistedConfiguration(t *testing.T) {
	clock := newServiceClock()
	repo := newTestRepository(t)
	configuration, err := repo.SaveConfiguration(context.Background(), indexer.Configuration{
		Kind: "switchable", Name: "old", BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("save configuration: %v", err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	old := &serviceAdapter{probe: func(context.Context) error {
		close(started)
		<-release
		return nil
	}}
	registry := indexer.NewRegistry(map[string]indexer.Factory{
		"switchable": func(indexer.Configuration) (indexer.Indexer, error) { return old, nil },
	})
	service := indexer.NewService(repo, registry, clock)
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("initial reload: %v", err)
	}
	type result struct {
		view indexer.ConfigurationView
		err  error
	}
	done := make(chan result, 1)
	go func() {
		view, err := service.TestConnection(context.Background(), configuration.ID)
		done <- result{view: view, err: err}
	}()
	<-started
	configuration.Name = "new"
	if _, err := repo.SaveConfiguration(context.Background(), configuration); err != nil {
		t.Fatalf("replace configuration: %v", err)
	}
	close(release)
	got := <-done
	if got.err != nil {
		t.Fatalf("test connection error: %v", got.err)
	}
	if got.view.Name != "new" || got.view.Health != indexer.HealthUnknown || got.view.Reason != "" {
		t.Fatalf("test connection view = %#v, want current replacement projection", got.view)
	}
}

func TestServiceBoundsBlockedHealthWriteByCallerDeadline(t *testing.T) {
	for _, test := range []struct {
		name string
		call func(*serviceHarness, context.Context, int64) error
	}{
		{
			name: "search",
			call: func(harness *serviceHarness, ctx context.Context, _ int64) error {
				_, _, err := harness.service.SearchAll(ctx, "movie", indexer.SearchOptions{})
				return err
			},
		},
		{
			name: "test connection",
			call: func(harness *serviceHarness, ctx context.Context, id int64) error {
				_, err := harness.service.TestConnection(ctx, id)
				return err
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo, path := newServiceDatabase(t)
			started := make(chan struct{})
			release := make(chan struct{})
			adapter := &serviceAdapter{
				search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
					close(started)
					<-release
					return nil, nil
				},
				probe: func(context.Context) error {
					close(started)
					<-release
					return nil
				},
			}
			harness := newServiceHarnessWithRepository(t, repo, newServiceClock(), serviceEntry{name: "Blocked", kind: "blocked", timeout: time.Second, adapter: adapter})
			configurations, err := repo.ListConfigurations(context.Background())
			if err != nil {
				t.Fatalf("list configurations: %v", err)
			}
			unlock := lockIndexerConfigurationWrites(t, path)
			defer unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- test.call(harness, ctx, configurations[0].ID) }()
			<-started
			close(release)
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("blocked health write returned successful contact")
				}
			case <-time.After(time.Second):
				unlock()
				<-done
				t.Fatal("operation remained blocked after caller deadline")
			}
		})
	}
}

func TestServiceSerializesReloads(t *testing.T) {
	clock := newServiceClock()
	repo := newTestRepository(t)
	configuration, err := repo.SaveConfiguration(context.Background(), indexer.Configuration{
		Kind: "switchable", Name: "old", BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("save configuration: %v", err)
	}
	oldBuildStarted := make(chan struct{})
	releaseOldBuild := make(chan struct{})
	oldAdapter := &serviceAdapter{search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{{Name: "old", Source: "old", Magnet: "magnet:?xt=urn:btih:old"}}, nil
	}}
	newAdapter := &serviceAdapter{search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{{Name: "new", Source: "new", Magnet: "magnet:?xt=urn:btih:new"}}, nil
	}}
	builds := 0
	registry := indexer.NewRegistry(map[string]indexer.Factory{
		"switchable": func(c indexer.Configuration) (indexer.Indexer, error) {
			if c.Name == "new" {
				return newAdapter, nil
			}
			builds++
			if builds == 2 {
				close(oldBuildStarted)
				<-releaseOldBuild
			}
			return oldAdapter, nil
		},
	})
	service := indexer.NewService(repo, registry, clock)
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("initial reload: %v", err)
	}
	oldDone := make(chan error, 1)
	go func() { oldDone <- service.Reload(context.Background()) }()
	<-oldBuildStarted
	configuration.Name = "new"
	if _, err := repo.SaveConfiguration(context.Background(), configuration); err != nil {
		t.Fatalf("replace configuration: %v", err)
	}
	newDone := make(chan error, 1)
	go func() { newDone <- service.Reload(context.Background()) }()

	select {
	case err := <-newDone:
		if err != nil {
			t.Fatalf("new reload before old build released: %v", err)
		}
		close(releaseOldBuild)
		if err := <-oldDone; err != nil {
			t.Fatalf("old reload: %v", err)
		}
	case <-time.After(100 * time.Millisecond):
		close(releaseOldBuild)
		if err := <-oldDone; err != nil {
			t.Fatalf("old reload: %v", err)
		}
		if err := <-newDone; err != nil {
			t.Fatalf("new reload: %v", err)
		}
	}
	clock.Advance(time.Millisecond)
	got, _, err := service.SearchAll(context.Background(), "movie", indexer.SearchOptions{})
	if err != nil || len(got) != 1 || got[0].Source != "new" {
		t.Fatalf("final snapshot results=%#v error=%v", got, err)
	}
}

func TestServiceSkipsDisabledBlankConfigurationDuringReloadAndSnapshots(t *testing.T) {
	db := newTestDatabase(t)
	if _, err := db.Exec(`INSERT INTO indexer_configurations
		(kind, name, base_url, enabled, rate_limit_ms, timeout_ms, health, reason, updated_at)
		VALUES ('legacy', 'Legacy blank', '', 0, 1000, 1000, 'degraded', 'invalid_configuration', '2026-08-23T12:00:00Z')`); err != nil {
		t.Fatalf("insert legacy configuration: %v", err)
	}
	repo := indexer.NewRepository(db.DB)
	service := indexer.NewService(repo, indexer.NewRegistry(map[string]indexer.Factory{
		"valid": func(indexer.Configuration) (indexer.Indexer, error) { return &serviceAdapter{}, nil },
	}), newServiceClock())
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("reload with disabled blank configuration: %v", err)
	}
	views, err := service.ListConfigurations(context.Background())
	if err != nil || len(views) != 1 || views[0].Name != "Legacy blank" || views[0].BaseURL != "" {
		t.Fatalf("legacy configuration views=%#v error=%v", views, err)
	}

	created, err := service.CreateConfiguration(context.Background(), indexer.Configuration{
		Kind: "valid", Name: "Valid", BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("create with skipped row: %v", err)
	}
	if _, err := service.CreateConfiguration(context.Background(), indexer.Configuration{
		Kind: "valid", Name: "Blank create", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second,
	}); err == nil {
		t.Fatal("enabled blank create succeeded")
	}
	configuration, err := repo.GetConfiguration(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("get created configuration: %v", err)
	}
	configuration.Name = "Updated"
	if _, err := service.UpdateConfiguration(context.Background(), configuration); err != nil {
		t.Fatalf("update with skipped row: %v", err)
	}
	configuration.BaseURL = ""
	configuration.Enabled = true
	if _, err := service.UpdateConfiguration(context.Background(), configuration); err == nil {
		t.Fatal("enabled blank update succeeded")
	}
	if err := service.DeleteConfiguration(context.Background(), created.ID); err != nil {
		t.Fatalf("delete with skipped row: %v", err)
	}
}

func TestServiceFailedUpdateDoesNotPersistOrPublish(t *testing.T) {
	clock := newServiceClock()
	primary := &serviceAdapter{search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{{Name: "old", Source: "old", Magnet: "magnet:?xt=urn:btih:old"}}, nil
	}}
	repo := newTestRepository(t)
	configuration, err := repo.SaveConfiguration(context.Background(), indexer.Configuration{
		Kind: "primary", Name: "old", BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("save primary: %v", err)
	}
	service := indexer.NewService(repo, indexer.NewRegistry(map[string]indexer.Factory{
		"primary": func(indexer.Configuration) (indexer.Indexer, error) { return primary, nil },
	}), clock)
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("initial reload: %v", err)
	}
	if _, err := repo.SaveConfiguration(context.Background(), indexer.Configuration{
		Kind: "unbuildable", Name: "poison", BaseURL: "https://poison.example", Enabled: false, RateLimit: time.Millisecond, Timeout: time.Second,
	}); err != nil {
		t.Fatalf("save invalid persisted configuration: %v", err)
	}

	configuration.Name = "new"
	if _, err := service.UpdateConfiguration(context.Background(), configuration); err == nil {
		t.Fatal("update succeeded despite an unbuildable replacement snapshot")
	}
	persisted, err := repo.GetConfiguration(context.Background(), configuration.ID)
	if err != nil {
		t.Fatalf("get primary: %v", err)
	}
	if persisted.Name != "old" {
		t.Fatalf("persisted name = %q, want old after failed update", persisted.Name)
	}
	clock.Advance(time.Millisecond)
	results, _, err := service.SearchAll(context.Background(), "movie", indexer.SearchOptions{})
	if err != nil || len(results) != 1 || results[0].Source != "old" {
		t.Fatalf("active snapshot = %#v, error = %v", results, err)
	}
}

func TestServiceFailedDeleteDoesNotPersistOrPublish(t *testing.T) {
	clock := newServiceClock()
	primary := &serviceAdapter{search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{{Name: "old", Source: "old", Magnet: "magnet:?xt=urn:btih:old"}}, nil
	}}
	repo := newTestRepository(t)
	configuration, err := repo.SaveConfiguration(context.Background(), indexer.Configuration{
		Kind: "primary", Name: "old", BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("save primary: %v", err)
	}
	service := indexer.NewService(repo, indexer.NewRegistry(map[string]indexer.Factory{
		"primary": func(indexer.Configuration) (indexer.Indexer, error) { return primary, nil },
	}), clock)
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("initial reload: %v", err)
	}
	if _, err := repo.SaveConfiguration(context.Background(), indexer.Configuration{
		Kind: "unbuildable", Name: "poison", BaseURL: "https://poison.example", Enabled: false, RateLimit: time.Millisecond, Timeout: time.Second,
	}); err != nil {
		t.Fatalf("save invalid persisted configuration: %v", err)
	}

	if err := service.DeleteConfiguration(context.Background(), configuration.ID); err == nil {
		t.Fatal("delete succeeded despite an unbuildable replacement snapshot")
	}
	if _, err := repo.GetConfiguration(context.Background(), configuration.ID); err != nil {
		t.Fatalf("deleted configuration is not persisted: %v", err)
	}
	clock.Advance(time.Millisecond)
	results, _, err := service.SearchAll(context.Background(), "movie", indexer.SearchOptions{})
	if err != nil || len(results) != 1 || results[0].Source != "old" {
		t.Fatalf("active snapshot = %#v, error = %v", results, err)
	}
}

func TestServiceDeleteMissingConfigurationReturnsNotFound(t *testing.T) {
	service := indexer.NewService(newTestRepository(t), indexer.NewRegistry(nil), newServiceClock())
	if err := service.DeleteConfiguration(context.Background(), 1); !errors.Is(err, indexer.ErrConfigurationNotFound) {
		t.Fatalf("delete error = %v, want configuration not found", err)
	}
}

func TestServiceTestConnectionSharesGateAndPersistsHealth(t *testing.T) {
	clock := newServiceClock()
	adapter := &serviceAdapter{}
	harness := newServiceHarness(t, clock, serviceEntry{name: "Probe", kind: "probe", rate: time.Second, adapter: adapter})
	configurations, err := harness.repo.ListConfigurations(context.Background())
	if err != nil {
		t.Fatalf("list configurations: %v", err)
	}

	view, err := harness.service.TestConnection(context.Background(), configurations[0].ID)
	if err != nil || view.Health != indexer.HealthHealthy || view.Reason != "" {
		t.Fatalf("test connection view=%#v error=%v", view, err)
	}
	_, outcomes, err := harness.service.SearchAll(context.Background(), "movie", indexer.SearchOptions{})
	if err == nil || len(outcomes) != 1 || indexer.KindOf(outcomes[0].Err) != indexer.ErrKindRateLimited {
		t.Fatalf("search after probe outcomes=%#v error=%v", outcomes, err)
	}
	if searchCalls, probeCalls := adapter.calls(); searchCalls != 0 || probeCalls != 1 {
		t.Fatalf("calls search=%d probe=%d, want 0/1", searchCalls, probeCalls)
	}
}

func TestServiceSkipsUnpagedAdaptersAfterFirstPage(t *testing.T) {
	paged := &serviceAdapter{descriptor: indexer.Descriptor{Kind: "paged", Paged: true}}
	unpaged := &serviceAdapter{descriptor: indexer.Descriptor{Kind: "unpaged"}}
	harness := newServiceHarness(t, newServiceClock(),
		serviceEntry{name: "Paged", kind: "paged", adapter: paged},
		serviceEntry{name: "Unpaged", kind: "unpaged", adapter: unpaged},
	)
	for _, page := range []int{1, 2, 3} {
		harness.clock.Advance(time.Second)
		_, outcomes, err := harness.service.SearchAllRawPaced(context.Background(), "query", indexer.SearchOptions{Page: page})
		wantOutcomes := 1
		if page == 1 {
			wantOutcomes = 2
		}
		if err != nil || len(outcomes) != wantOutcomes {
			t.Fatalf("page %d outcomes=%#v err=%v", page, outcomes, err)
		}
	}
	if calls, _ := paged.calls(); calls != 3 {
		t.Fatalf("paged calls = %d, want 3", calls)
	}
	if calls, _ := unpaged.calls(); calls != 1 {
		t.Fatalf("unpaged calls = %d, want 1", calls)
	}
}

func TestServiceReturnsEmptyWhenEveryAdapterIsUnpaged(t *testing.T) {
	unpaged := &serviceAdapter{descriptor: indexer.Descriptor{Kind: "unpaged"}}
	harness := newServiceHarness(t, newServiceClock(), serviceEntry{name: "Unpaged", kind: "unpaged", adapter: unpaged})
	results, outcomes, err := harness.service.SearchAllRawPaced(context.Background(), "query", indexer.SearchOptions{Page: 2})
	if err != nil || len(results) != 0 || len(outcomes) != 0 {
		t.Fatalf("results=%#v outcomes=%#v err=%v", results, outcomes, err)
	}
	if calls, _ := unpaged.calls(); calls != 0 {
		t.Fatalf("unpaged calls = %d, want 0", calls)
	}
	if health, reason := configurationHealth(t, harness.repo, "Unpaged"); health != indexer.HealthUnknown || reason != "" {
		t.Fatalf("unpaged health = %q/%q, want unchanged", health, reason)
	}
}

func TestServiceCachesPacedSearchResults(t *testing.T) {
	failing := true
	adapter := &serviceAdapter{descriptor: indexer.Descriptor{Kind: "cached", Paged: true}, search: func(_ context.Context, query string, _ indexer.SearchOptions) ([]indexer.Torrent, error) {
		if query == "flaky" && failing {
			return nil, errors.New("unavailable")
		}
		return []indexer.Torrent{{Name: query + " release", Magnet: "magnet:?xt=urn:btih:a"}}, nil
	}}
	harness := newServiceHarness(t, newServiceClock(), serviceEntry{name: "Cached", kind: "cached", rate: 5 * time.Minute, adapter: adapter})
	season := indexer.SearchOptions{Category: indexer.CategoryTV, MediaKind: "episode", Season: 2, TvdbID: 73244}
	search := func(query string, options indexer.SearchOptions) ([]indexer.Torrent, []indexer.SearchOutcome, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		return harness.service.SearchAllRawPaced(ctx, query, options)
	}
	wantCalls := func(want int) {
		t.Helper()
		if calls, _ := adapter.calls(); calls != want {
			t.Fatalf("search calls = %d, want %d", calls, want)
		}
	}

	first, _, err := search("Show S02", season)
	if err != nil || len(first) != 1 {
		t.Fatalf("first=%#v err=%v", first, err)
	}
	if again, _, err := search("Show S02", season); err != nil || len(again) != 1 {
		t.Fatalf("immediate cached results=%#v err=%v", again, err)
	}
	harness.clock.Advance(9 * time.Minute)
	second, outcomes, err := search("Show S02", season)
	if err != nil || len(second) != 1 || second[0].Name != "Show S02 release" || second[0].SourceName != "Cached" || second[0].SourceConfigurationID == 0 {
		t.Fatalf("cached results=%#v err=%v", second, err)
	}
	if len(outcomes) != 1 || outcomes[0].Err != nil || outcomes[0].Count != 1 {
		t.Fatalf("cached outcomes=%#v", outcomes)
	}
	wantCalls(1)

	harness.clock.Advance(time.Hour)
	if _, _, err := search("flaky", season); err == nil {
		t.Fatal("flaky search succeeded")
	}
	wantCalls(2)
	failing = false
	harness.clock.Advance(time.Hour)
	if results, _, err := search("flaky", season); err != nil || len(results) != 1 {
		t.Fatalf("retried flaky results=%#v err=%v", results, err)
	}
	wantCalls(3)

	harness.clock.Advance(time.Hour)
	if _, _, err := search("Show S02", indexer.SearchOptions{Category: indexer.CategoryTV, MediaKind: "episode", Season: 2, TvdbID: 73244, Page: 2}); err != nil {
		t.Fatal(err)
	}
	wantCalls(4)
	harness.clock.Advance(time.Hour)
	if _, _, err := search("Show S02", season); err != nil {
		t.Fatal(err)
	}
	wantCalls(5)

	if err := harness.service.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := search("Show S02", season); err != nil {
		t.Fatal(err)
	}
	wantCalls(6)
}

func TestServiceInteractiveSearchBypassesCache(t *testing.T) {
	adapter := &serviceAdapter{}
	harness := newServiceHarness(t, newServiceClock(), serviceEntry{name: "Live", kind: "live", adapter: adapter})
	for i := 0; i < 2; i++ {
		harness.clock.Advance(time.Second)
		if _, _, err := harness.service.SearchAllRawPaced(context.Background(), "query", indexer.SearchOptions{}); err != nil {
			t.Fatal(err)
		}
		harness.clock.Advance(time.Second)
		if _, _, err := harness.service.SearchAllRaw(context.Background(), "query", indexer.SearchOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if calls, _ := adapter.calls(); calls != 3 {
		t.Fatalf("search calls = %d, want 3", calls)
	}
}

func TestServiceKeepsSearchResultsWhenOnlyTheHealthWriteStalls(t *testing.T) {
	repo, path := newServiceDatabase(t)
	adapter := &serviceAdapter{search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return []indexer.Torrent{{Name: "Example Movie 2024 1080p", Magnet: "magnet:?xt=urn:btih:0123456789012345678901234567890123456789", Seeds: 5}}, nil
	}}
	harness := newServiceHarnessWithRepository(t, repo, newServiceClock(), serviceEntry{name: "Working", kind: "working", timeout: time.Second, adapter: adapter})
	unlock := lockIndexerConfigurationWrites(t, path)
	defer unlock()

	torrents, _, err := harness.service.SearchAll(context.Background(), "movie", indexer.SearchOptions{})
	if err != nil {
		t.Fatalf("search failed because its health write stalled: %v", err)
	}
	if len(torrents) != 1 {
		t.Fatalf("torrents = %d, want the 1 result the indexer returned", len(torrents))
	}
}

func TestServiceLeavesARateLimitedIndexerAloneForACooldown(t *testing.T) {
	limited := true
	busy := &serviceAdapter{descriptor: indexer.Descriptor{Kind: "busy", Paged: true}, search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		if limited {
			return nil, &indexer.Error{Kind: indexer.ErrKindRateLimited, Op: "search", Msg: "429"}
		}
		return []indexer.Torrent{{Name: "Show S01E01", Magnet: "magnet:?xt=urn:btih:a"}}, nil
	}}
	other := &serviceAdapter{descriptor: indexer.Descriptor{Kind: "other", Paged: true}}
	harness := newServiceHarness(t, newServiceClock(),
		serviceEntry{name: "Busy", kind: "busy", adapter: busy}, serviceEntry{name: "Other", kind: "other", adapter: other})
	search := func(query string) []indexer.SearchOutcome {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, outcomes, err := harness.service.SearchAllRawPaced(ctx, query, indexer.SearchOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return outcomes
	}
	busyCalls := func() int { calls, _ := busy.calls(); return calls }

	search("first")
	limited = false
	harness.clock.Advance(time.Minute)
	outcomes := search("second")
	if busyCalls() != 1 {
		t.Fatalf("rate-limited indexer contacted %d times during its cooldown, want 1", busyCalls())
	}
	for _, outcome := range outcomes {
		if outcome.Name == "Busy" && indexer.KindOf(outcome.Err) != indexer.ErrKindRateLimited {
			t.Fatalf("cooling indexer outcome = %v, want rate limited", outcome.Err)
		}
	}
	if calls, _ := other.calls(); calls != 2 {
		t.Fatalf("other indexer searched %d times, want it to keep serving", calls)
	}
	harness.clock.Advance(10 * time.Minute)
	search("third")
	if busyCalls() != 2 {
		t.Fatalf("indexer not contacted again after its cooldown: %d calls", busyCalls())
	}
}

func TestServiceAllowsPausedBlankSecretIndexersAndRejectsEnablingWithoutCredentials(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepository(t)
	activeAdapter := &serviceAdapter{
		descriptor: indexer.Descriptor{Kind: "active", Categories: []string{indexer.CategoryMovies}},
		search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
			return []indexer.Torrent{{Name: "Active release", Source: "active", Magnet: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"}}, nil
		},
	}
	cookieAdapter := &serviceAdapter{
		descriptor: indexer.Descriptor{Kind: "cookie_kind", Categories: []string{indexer.CategoryMovies}, SupportsCookie: true},
		search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
			return []indexer.Torrent{{Name: "Cookie release", Source: "cookie_kind", Magnet: "magnet:?xt=urn:btih:fedcba9876543210fedcba9876543210fedcba98"}}, nil
		},
	}
	registry := indexer.NewRegistry(map[string]indexer.Factory{
		"active":  func(indexer.Configuration) (indexer.Indexer, error) { return activeAdapter, nil },
		"torznab": scrapers.NewTorznab,
		"cookie_kind": func(c indexer.Configuration) (indexer.Indexer, error) {
			if c.Cookie == "" {
				return nil, &indexer.Error{Kind: indexer.ErrKindInvalidConfiguration, Op: "build", Msg: "cookie required"}
			}
			return cookieAdapter, nil
		},
	})
	clock := newServiceClock()
	service := indexer.NewService(repo, registry, clock)

	if _, err := service.CreateConfiguration(ctx, indexer.Configuration{
		Kind: "active", Name: "Active", BaseURL: "https://active.example", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second,
	}); err != nil {
		t.Fatalf("create active indexer: %v", err)
	}

	// Enabled Torznab without API key must still be rejected.
	if _, err := service.CreateConfiguration(ctx, indexer.Configuration{
		Kind: "torznab", Name: "Bad Enabled Torznab", BaseURL: "https://prowlarr.example/1/api", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second,
	}); err == nil {
		t.Fatal("creating enabled torznab with blank api key succeeded")
	}

	// Paused Torznab with invalid extra credential (cookie) must still be rejected.
	if _, err := service.CreateConfiguration(ctx, indexer.Configuration{
		Kind: "torznab", Name: "Bad Paused Torznab Cookie", BaseURL: "https://prowlarr.example/1/api", Cookie: "forbidden=1", Enabled: false, RateLimit: time.Millisecond, Timeout: time.Second,
	}); err == nil {
		t.Fatal("creating paused torznab with unsupported cookie succeeded")
	}

	// Paused Torznab with blank API key succeeds and stays out of live search snapshot.
	torznabView, err := service.CreateConfiguration(ctx, indexer.Configuration{
		Kind: "torznab", Name: "Migrated Torznab", BaseURL: "https://prowlarr.example/1/api", Enabled: false, RateLimit: time.Millisecond, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("create paused blank-secret torznab: %v", err)
	}
	if torznabView.Enabled || torznabView.HasAPIKey {
		t.Fatalf("torznab view = %+v, want paused without api key", torznabView)
	}

	// Paused cookie-requiring kind with blank Cookie succeeds.
	cookieView, err := service.CreateConfiguration(ctx, indexer.Configuration{
		Kind: "cookie_kind", Name: "Migrated Cookie", BaseURL: "https://private.example", Enabled: false, RateLimit: time.Millisecond, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("create paused blank-secret cookie indexer: %v", err)
	}
	if cookieView.Enabled || cookieView.HasCookie {
		t.Fatalf("cookie view = %+v, want paused without cookie", cookieView)
	}

	// Updating non-secret metadata while still paused and blank-secret succeeds.
	torznabCfg, err := repo.GetConfiguration(ctx, torznabView.ID)
	if err != nil {
		t.Fatalf("get torznab config: %v", err)
	}
	torznabCfg.Name = "Migrated Torznab Renamed"
	if _, err := service.UpdateConfiguration(ctx, torznabCfg); err != nil {
		t.Fatalf("update paused blank-secret torznab: %v", err)
	}

	// Reload succeeds with paused blank-secret rows present in DB, and only Active is searched.
	if err := service.Reload(ctx); err != nil {
		t.Fatalf("Reload with paused blank-secret rows: %v", err)
	}
	results, outcomes, err := service.SearchAll(ctx, "movie", indexer.SearchOptions{Category: indexer.CategoryMovies})
	if err != nil || len(outcomes) != 1 || outcomes[0].Name != "Active" || len(results) != 1 {
		t.Fatalf("search with paused blank-secret rows: results=%#v outcomes=%#v err=%v", results, outcomes, err)
	}

	// Enabling Torznab without providing API key must be rejected.
	torznabCfg.Enabled = true
	if _, err := service.UpdateConfiguration(ctx, torznabCfg); err == nil {
		t.Fatal("enabling torznab without api key succeeded")
	}

	// Enabling cookie_kind without providing Cookie must be rejected.
	cookieCfg, err := repo.GetConfiguration(ctx, cookieView.ID)
	if err != nil {
		t.Fatalf("get cookie config: %v", err)
	}
	cookieCfg.Enabled = true
	if _, err := service.UpdateConfiguration(ctx, cookieCfg); err == nil {
		t.Fatal("enabling cookie indexer without cookie succeeded")
	}

	// Supplying required credentials and enabling puts the indexer into the live search snapshot.
	cookieCfg.Cookie = "sid=secret"
	enabledCookie, err := service.UpdateConfiguration(ctx, cookieCfg)
	if err != nil {
		t.Fatalf("enable cookie indexer with credentials: %v", err)
	}
	if !enabledCookie.Enabled || !enabledCookie.HasCookie {
		t.Fatalf("enabled cookie view = %+v, want enabled with cookie", enabledCookie)
	}
	clock.Advance(time.Second)
	results, outcomes, err = service.SearchAll(ctx, "movie", indexer.SearchOptions{Category: indexer.CategoryMovies})
	if err != nil || len(outcomes) != 2 || len(results) != 2 {
		t.Fatalf("search after enabling cookie indexer: results=%#v outcomes=%#v err=%v", results, outcomes, err)
	}

	// Reload still fails if an enabled row in DB lacks required credentials.
	if _, err := repo.SaveConfiguration(ctx, indexer.Configuration{
		Kind: "torznab", Name: "DB Enabled No Key", BaseURL: "https://prowlarr.example/2/api", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second,
	}); err != nil {
		t.Fatalf("save enabled blank-secret row directly: %v", err)
	}
	if err := service.Reload(ctx); err == nil {
		t.Fatal("Reload succeeded despite enabled torznab lacking api key")
	}
}
