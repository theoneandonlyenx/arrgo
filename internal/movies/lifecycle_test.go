package movies

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

type lifecycleClock struct{ now time.Time }

func (c *lifecycleClock) Now() time.Time { return c.now }

type recordingMovieSearch struct {
	mu    sync.Mutex
	calls []int64
}

func (s *recordingMovieSearch) Search(_ context.Context, intentID int64, _ fulfillment.SearchTrigger, _ fulfillment.Actor, _ string) (*fulfillment.SearchResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, intentID)
	return &fulfillment.SearchResult{}, nil
}

func (s *recordingMovieSearch) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func newLifecycleTMDb(t *testing.T, status, title, releaseDate string, code int) *tmdb.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		if code == http.StatusOK {
			_ = json.NewEncoder(w).Encode(tmdb.MovieDetails{ID: 42, Title: title, Overview: "details", PosterPath: "/poster.jpg", Status: status, ReleaseDate: releaseDate})
		}
	}))
	t.Cleanup(server.Close)
	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)
	return client
}

func configureLifecycle(t *testing.T, svc *Service, dbRepo *Repository, clock fulfillment.Clock) (*fulfillment.Scheduler, *recordingMovieSearch) {
	t.Helper()
	fulfillmentRepo := fulfillment.NewRepository(dbRepo.db.DB)
	engine := fulfillment.NewEngine(fulfillmentRepo, clock, nil)
	scheduler := fulfillment.NewScheduler(fulfillmentRepo, clock)
	search := &recordingMovieSearch{}
	if err := svc.ConfigureFulfillment(engine, scheduler, search, clock); err != nil {
		t.Fatal(err)
	}
	return scheduler, search
}

func TestLifecycleCreatesOneIntentAndUsesSharedSearch(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, nil, newLifecycleTMDb(t, "Released", "Corrected Title", "2020-03-04", http.StatusOK), nil, nil, nil, nil)
	scheduler, search := configureLifecycle(t, svc, svc.repo, clock)

	movie := &Movie{TmdbID: 42, Title: "Wrong", Year: 1999, Monitored: true, QualityProfileID: 7, RootFolderPath: "/chosen"}
	if err := svc.Add(movie, true); err != nil {
		t.Fatal(err)
	}
	if movie.FulfillmentIntentID == 0 || movie.Title != "Corrected Title" || movie.Year != 2020 {
		t.Fatalf("unexpected lifecycle projection: %#v", movie)
	}
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if search.count() != 1 {
		t.Fatalf("shared search calls = %d, want 1", search.count())
	}

	duplicate := &Movie{TmdbID: 42, Title: "ignored", Monitored: false, QualityProfileID: 99, RootFolderPath: "/ignored"}
	if err := svc.Add(duplicate, true); err != nil {
		t.Fatal(err)
	}
	if duplicate.ID != movie.ID || duplicate.FulfillmentIntentID != movie.FulfillmentIntentID || duplicate.QualityProfileID != 7 || duplicate.RootFolderPath != "/chosen" || !duplicate.Monitored {
		t.Fatalf("duplicate intake did not preserve canonical choices: %#v", duplicate)
	}
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if search.count() != 1 {
		t.Fatalf("duplicate intake repeated automatic search: calls = %d, want 1", search.count())
	}
}

// tickingClock moves forward on every read, as the real clock does, so code
// that reads it twice sees two different instants.
type tickingClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *tickingClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(time.Millisecond)
	return c.now
}

func TestLifecycleSearchesReleasedMovieWithAMovingClock(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &tickingClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, nil, newLifecycleTMDb(t, "Released", "Released Movie", "1999-05-19", http.StatusOK), nil, nil, nil, nil)
	scheduler, search := configureLifecycle(t, svc, svc.repo, clock)

	if err := svc.Add(&Movie{TmdbID: 42, Monitored: true, QualityProfileID: 1, RootFolderPath: "/movies"}, true); err != nil {
		t.Fatal(err)
	}
	clock.mu.Lock()
	clock.now = clock.now.Add(time.Second) // the next scheduler poll
	clock.mu.Unlock()
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if search.count() != 1 {
		t.Fatalf("released movie was not searched on its first due pass: calls = %d, want 1", search.count())
	}
}

func TestLifecycleInitialSearchLeavesAnInFlightIntentAlone(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, nil, newLifecycleTMDb(t, "Released", "Released Movie", "1999-05-19", http.StatusOK), nil, nil, nil, nil)
	scheduler, search := configureLifecycle(t, svc, svc.repo, clock)

	movie := &Movie{TmdbID: 42, Monitored: true, QualityProfileID: 1, RootFolderPath: "/movies"}
	if err := svc.Add(movie, true); err != nil {
		t.Fatal(err)
	}
	// A manual search took the intent before the queued initial pass ran.
	engine := fulfillment.NewEngine(fulfillment.NewRepository(db.DB), clock, nil)
	if _, _, err := engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: movie.FulfillmentIntentID, To: fulfillment.IntentSearching.State(), Reason: fulfillment.ReasonSearchTriggered,
		Actor: fulfillment.ActorSystem, IdempotencyKey: "manual-search",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if search.count() != 0 {
		t.Fatalf("initial search ran on a movie another flow owns: calls = %d, want 0", search.count())
	}
	intent, err := fulfillment.NewRepository(db.DB).GetIntent(movie.FulfillmentIntentID)
	if err != nil {
		t.Fatal(err)
	}
	if intent.State != fulfillment.IntentSearching {
		t.Fatalf("intent state = %s, want searching", intent.State)
	}
}

func TestManualSearchLeavesAnInFlightIntentAlone(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, nil, newLifecycleTMDb(t, "Released", "Released Movie", "1999-05-19", http.StatusOK), nil, nil, nil, nil)
	_, search := configureLifecycle(t, svc, svc.repo, clock)

	movie := &Movie{TmdbID: 42, Monitored: true, QualityProfileID: 1, RootFolderPath: "/movies"}
	if err := svc.Add(movie, true); err != nil {
		t.Fatal(err)
	}
	engine := fulfillment.NewEngine(fulfillment.NewRepository(db.DB), clock, nil)
	if _, _, err := engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: movie.FulfillmentIntentID, To: fulfillment.IntentSearching.State(), Reason: fulfillment.ReasonSearchTriggered,
		Actor: fulfillment.ActorSystem, IdempotencyKey: "other-search",
	}); err != nil {
		t.Fatal(err)
	}
	// A client's "search" button (POST /command MoviesSearch) lands here.
	if err := svc.RequestDurableSearch(context.Background(), movie.ID); err != nil {
		t.Fatal(err)
	}
	if search.count() != 0 {
		t.Fatalf("manual search ran on an in-flight intent: calls = %d", search.count())
	}
}

func TestLifecycleAppliesDefaultsAndReschedulesChangedReleaseDate(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)}
	releaseDate := "2026-09-01"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(tmdb.MovieDetails{ID: 42, Title: "Future", Status: "Released", ReleaseDate: releaseDate})
	}))
	t.Cleanup(server.Close)
	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)
	svc := NewService(db, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, nil, client, nil, nil, nil, nil)
	configureLifecycle(t, svc, svc.repo, clock)

	movie := &Movie{TmdbID: 42, Monitored: true}
	if err := svc.Add(movie, true); err != nil {
		t.Fatal(err)
	}
	if movie.QualityProfileID != defaultQualityProfileID || movie.RootFolderPath != "/movies" {
		t.Fatalf("lifecycle intake missed defaults: %#v", movie)
	}

	releaseDate = "2026-10-01"
	if err := svc.Add(&Movie{TmdbID: 42}, true); err != nil {
		t.Fatal(err)
	}
	items, err := fulfillment.NewRepository(db.DB).ListWorkItems()
	// The default "released" availability assumes a home release 90 days after cinemas.
	if err != nil || len(items) != 1 || !items[0].RunAt.Equal(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC).Add(90*24*time.Hour)) {
		t.Fatalf("lifecycle work was not rescheduled: %#v, %v", items, err)
	}
}

func TestLifecycleDefersClaimedWorkAfterReleaseDateMoves(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)}
	client, fake := newAvailabilityTMDb(t, tmdb.MovieDetails{ID: 42, Title: "Future", Status: "Released", ReleaseDate: "2026-07-01", ReleaseDates: releases(map[int]string{4: "2026-09-01"})})
	svc := NewService(db, &config.Config{}, nil, client, nil, nil, nil, nil)
	_, search := configureLifecycle(t, svc, svc.repo, clock)
	movie := &Movie{TmdbID: 42, Monitored: true}
	if err := svc.Add(movie, true); err != nil {
		t.Fatal(err)
	}
	items, err := fulfillment.NewRepository(db.DB).ClaimDueWork(clock.now.Add(30*24*time.Hour), time.Minute, 1)
	if err != nil || len(items) != 1 {
		t.Fatalf("claim lifecycle work: %#v, %v", items, err)
	}
	// TMDb moves the digital release while the work is claimed; the stale
	// dates are refreshed before searching.
	fake.set(func(d *tmdb.MovieDetails) { d.ReleaseDates = releases(map[int]string{4: "2026-10-01"}) })
	clock.now = time.Date(2026, 8, 31, 0, 0, 0, 0, time.UTC)
	if err := svc.lifecycle.run(context.Background(), items[0]); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("claimed work result = %v, want deferred", err)
	}
	if search.count() != 0 {
		t.Fatal("claimed work searched before revised release date")
	}
	current, err := fulfillment.NewRepository(db.DB).GetWorkItem(items[0].ID)
	if err != nil || current.State != fulfillment.WorkPending || !current.RunAt.Equal(clock.now.Add(24*time.Hour)) {
		t.Fatalf("claimed work was not deferred to the daily re-check: %#v, %v", current, err)
	}
	reloaded, err := svc.repo.Get(movie.ID)
	if err != nil || !reloaded.DigitalReleaseAt.Equal(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("refreshed digital date not persisted: %#v, %v", reloaded, err)
	}
}

func TestLifecycleDefersFutureAndDegradesTMDbWithoutSearch(t *testing.T) {
	t.Run("outage preserves known eligibility", func(t *testing.T) {
		db := newTestDB(t)
		defer db.Close()
		clock := &lifecycleClock{now: time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)}
		movie := &Movie{TmdbID: 42, Title: "Known", Year: 2020, Monitored: true, IsAvailable: true, MetadataStatus: "tmdb"}
		if err := NewRepository(db).Create(movie); err != nil {
			t.Fatal(err)
		}
		svc := NewService(db, &config.Config{}, nil, newLifecycleTMDb(t, "", "", "", http.StatusServiceUnavailable), nil, nil, nil, nil)
		scheduler, search := configureLifecycle(t, svc, svc.repo, clock)
		if err := svc.Add(&Movie{TmdbID: 42}, true); err != nil {
			t.Fatal(err)
		}
		if _, err := scheduler.ProcessDue(context.Background()); err != nil {
			t.Fatal(err)
		}
		reloaded, err := svc.Get(movie.ID)
		if err != nil || reloaded.MetadataStatus != "tmdb_degraded" || !reloaded.SearchEligible || search.count() != 1 {
			t.Fatalf("outage changed known eligibility: %#v, calls=%d, err=%v", reloaded, search.count(), err)
		}
	})

	t.Run("future", func(t *testing.T) {
		db := newTestDB(t)
		defer db.Close()
		clock := &lifecycleClock{now: time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)}
		svc := NewService(db, &config.Config{}, nil, newLifecycleTMDb(t, "Released", "Future", "2026-09-01", http.StatusOK), nil, nil, nil, nil)
		scheduler, search := configureLifecycle(t, svc, svc.repo, clock)
		movie := &Movie{TmdbID: 42, Monitored: true}
		if err := svc.Add(movie, true); err != nil {
			t.Fatal(err)
		}
		if _, err := scheduler.ProcessDue(context.Background()); err != nil {
			t.Fatal(err)
		}
		if search.count() != 0 {
			t.Fatal("future movie searched before release")
		}
		items, err := fulfillment.NewRepository(db.DB).ListWorkItems()
		if err != nil || len(items) != 1 || !items[0].RunAt.Equal(movie.ReleaseAt.Add(90*24*time.Hour)) {
			t.Fatalf("future work = %#v, %v", items, err)
		}
	})

	t.Run("degraded", func(t *testing.T) {
		db := newTestDB(t)
		defer db.Close()
		clock := &lifecycleClock{now: time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)}
		svc := NewService(db, &config.Config{}, nil, newLifecycleTMDb(t, "", "", "", http.StatusServiceUnavailable), nil, nil, nil, nil)
		_, search := configureLifecycle(t, svc, svc.repo, clock)
		movie := &Movie{TmdbID: 42, Title: "Fallback", Monitored: true}
		if err := svc.Add(movie, true); err != nil {
			t.Fatal(err)
		}
		if movie.MetadataStatus != "degraded" || movie.FulfillmentIntentID == 0 {
			t.Fatalf("degraded intake lost durable desired state: %#v", movie)
		}
		items, err := fulfillment.NewRepository(db.DB).ListWorkItems()
		if err != nil || len(items) != 0 || search.count() != 0 {
			t.Fatalf("degraded intake scheduled search: %#v, %v", items, err)
		}
	})
}

func TestLifecycleBackfillDoesNotTreatLegacyFileAsFulfilled(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	legacy := &Movie{TmdbID: 77, Title: "Legacy", Year: 2001, Monitored: true, HasFile: true}
	if err := NewRepository(db).Create(legacy); err != nil {
		t.Fatal(err)
	}
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	configureLifecycle(t, svc, svc.repo, clock)
	reloaded, err := svc.repo.Get(legacy.ID)
	if err != nil || !reloaded.HasFile || reloaded.FulfillmentIntentID == 0 {
		t.Fatalf("legacy backfill changed evidence: %#v, %v", reloaded, err)
	}
	intent, err := fulfillment.NewRepository(db.DB).GetIntent(reloaded.FulfillmentIntentID)
	if err != nil || intent.State == fulfillment.IntentFulfilled {
		t.Fatalf("legacy row became fulfilled: %#v, %v", intent, err)
	}
}

func TestLifecycleReopensMonitoredFulfilledMovieAfterMissingImportEvidence(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	scheduler, _ := configureLifecycle(t, svc, svc.repo, clock)
	movie := &Movie{TmdbID: 42, Title: "Missing", Year: 2026, Monitored: true, IsAvailable: true, MetadataStatus: "tmdb", HasFile: true}
	if err := svc.Add(movie, true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE fulfillment_intents SET state=?, reason=? WHERE id=?`, fulfillment.IntentFulfilled, fulfillment.ReasonFulfilledViaImport, movie.FulfillmentIntentID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE fulfillment_work_items SET state=? WHERE kind=? AND intent_id=?`, fulfillment.WorkDone, workKindMovieLifecycle, movie.FulfillmentIntentID); err != nil {
		t.Fatal(err)
	}

	if err := svc.RecoverMissingImportedFile(context.Background(), movie.FulfillmentIntentID, 99); err != nil {
		t.Fatal(err)
	}
	intent, err := fulfillment.NewRepository(db.DB).GetIntent(movie.FulfillmentIntentID)
	if err != nil || intent.State != fulfillment.IntentWanted || intent.Reason != fulfillment.ReasonImportedMediaMissing {
		t.Fatalf("recovered intent = %#v, %v", intent, err)
	}
	reloaded, err := svc.repo.Get(movie.ID)
	if err != nil || reloaded.HasFile {
		t.Fatalf("movie availability projection = %#v, %v", reloaded, err)
	}
	items, err := fulfillment.NewRepository(db.DB).ListWorkItems()
	if err != nil || len(items) != 2 || items[1].Kind != workKindMovieLifecycle || items[1].State != fulfillment.WorkPending {
		t.Fatalf("recovery work = %#v, %v", items, err)
	}
	if err := svc.RecoverMissingImportedFile(context.Background(), movie.FulfillmentIntentID, 99); err != nil {
		t.Fatal(err)
	}
	items, err = fulfillment.NewRepository(db.DB).ListWorkItems()
	if err != nil || len(items) != 2 {
		t.Fatalf("repeated recovery duplicated work = %#v, %v", items, err)
	}
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
}
