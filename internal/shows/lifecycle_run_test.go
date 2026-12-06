package shows

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

type recordingShowSearch struct {
	mu    sync.Mutex
	calls []int64
	keys  []string
}

func (s *recordingShowSearch) Search(_ context.Context, intentID int64, _ fulfillment.SearchTrigger, _ fulfillment.Actor, idempotencyKey string) (*fulfillment.SearchResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, intentID)
	s.keys = append(s.keys, idempotencyKey)
	return &fulfillment.SearchResult{}, nil
}

func (s *recordingShowSearch) keySnapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.keys))
	copy(out, s.keys)
	return out
}

func (s *recordingShowSearch) snapshot() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]int64, len(s.calls))
	copy(out, s.calls)
	return out
}

func (s *recordingShowSearch) count() int { return len(s.snapshot()) }

// fakeShowRetry admits a completed search by moving the intent from wanted to
// searching, the same durable effect the fulfillment retry controller's
// admission path produces.
type fakeShowRetry struct {
	mu     sync.Mutex
	calls  []int64
	engine *fulfillment.Engine
}

func (f *fakeShowRetry) AdvanceInitial(_ context.Context, intentID int64, _ *fulfillment.SearchResult, searchErr error, idem string) error {
	f.mu.Lock()
	f.calls = append(f.calls, intentID)
	f.mu.Unlock()
	if searchErr != nil {
		return searchErr
	}
	if f.engine == nil {
		return nil
	}
	_, _, err := f.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: intentID, To: fulfillment.IntentSearching.State(),
		Reason: fulfillment.ReasonSearchTriggered, Actor: fulfillment.ActorSystem, IdempotencyKey: idem,
	})
	return err
}

func (f *fakeShowRetry) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func configureLifecycleRun(t *testing.T, svc *Service, clock fulfillment.Clock) (*recordingShowSearch, *fakeShowRetry) {
	t.Helper()
	fulfillmentRepo := fulfillment.NewRepository(svc.repo.db.DB)
	engine := fulfillment.NewEngine(fulfillmentRepo, clock, nil)
	scheduler := fulfillment.NewScheduler(fulfillmentRepo, clock)
	search := &recordingShowSearch{}
	if err := svc.ConfigureFulfillment(engine, scheduler, search, clock); err != nil {
		t.Fatal(err)
	}
	retry := &fakeShowRetry{engine: engine}
	svc.lifecycle.SetRetryController(retry)
	return search, retry
}

func claimShowWork(t *testing.T, db *database.DB, now time.Time) *fulfillment.WorkItem {
	t.Helper()
	items, err := fulfillment.NewRepository(db.DB).ClaimDueWork(now.Add(24*time.Hour), time.Minute, 1)
	if err != nil || len(items) != 1 {
		t.Fatalf("claim shows.lifecycle work: %#v, %v", items, err)
	}
	return items[0]
}

func newOutageTMDb(t *testing.T) *tmdb.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "tmdb down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)
	return client
}

func TestLifecycleRunSearchesWantedEpisodesAndIsIdempotent(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDbWithFuture(t), nil, nil, nil, nil)
	search, _ := configureLifecycleRun(t, svc, clock)
	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll}); err != nil {
		t.Fatal(err)
	}

	intentByKey := func() map[string]int64 {
		intents, err := svc.lifecycle.engine.ListIntents()
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]int64{}
		for _, in := range intents {
			if in.MediaType == fulfillment.MediaTypeEpisode {
				m[in.ExternalKey] = in.ID
			}
		}
		return m
	}
	s1e1 := intentByKey()["tmdb:1396:s1e1"]
	s1e2 := intentByKey()["tmdb:1396:s1e2"]

	// Pass 1: the aired episode is picked up; the far-future one stays deferred
	// (its release window is after the next refresh interval).
	repo := fulfillment.NewRepository(db.DB)
	item := claimShowWork(t, db, clock.now)
	if err := svc.lifecycle.runShow(context.Background(), item); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("pass 1 result = %v, want deferred", err)
	}
	if got := search.snapshot(); len(got) != 1 || got[0] != s1e1 {
		t.Fatalf("pass 1 searched %v, want only s1e1 (%d)", got, s1e1)
	}
	afterPass1, err := repo.GetWorkItem(item.ID)
	if err != nil || afterPass1.State != fulfillment.WorkPending {
		t.Fatalf("pass 1 did not reschedule work: %#v, %v", afterPass1, err)
	}
	// The 2099 episode does not pull the wake earlier, so the refresh interval
	// governs until it actually airs.
	wantWake := clock.now.Add(6 * time.Hour)
	if !afterPass1.RunAt.Equal(wantWake) {
		t.Fatalf("pass 1 wake = %s, want refresh at %s", afterPass1.RunAt, wantWake)
	}

	// Pass 2: after the second episode airs, a refresh picks it up.
	clock.now = time.Date(2099, 1, 2, 12, 0, 0, 0, time.UTC)
	item = claimShowWork(t, db, clock.now)
	if err := svc.lifecycle.runShow(context.Background(), item); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("pass 2 result = %v, want deferred", err)
	}
	if got := search.snapshot(); len(got) != 2 || got[1] != s1e2 {
		t.Fatalf("pass 2 searched %v, want s1e2 (%d) appended", got, s1e2)
	}

	// Pass 3: an idempotent rerun does not double-search already-searching intents.
	clock.now = time.Date(2099, 1, 3, 12, 0, 0, 0, time.UTC)
	item = claimShowWork(t, db, clock.now)
	if err := svc.lifecycle.runShow(context.Background(), item); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("pass 3 result = %v, want deferred", err)
	}
	if n := search.count(); n != 2 {
		t.Fatalf("idempotent rerun searched %d times, want 2", n)
	}
}

// A wanted intent whose search finds nothing stays IntentWanted and must be searched again on every
// pass. A search idempotency key fixed to the intent would turn every later search into a replay.
func TestLifecycleRunUsesDistinctIdempotencyKeyPerPass(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDbWithFuture(t), nil, nil, nil, nil)
	search, _ := configureLifecycleRun(t, svc, clock)
	// A retry controller with no engine records the admission attempt but
	// applies no transition, so the intent stays IntentWanted across passes
	// exactly like a search that keeps finding nothing acceptable.
	svc.lifecycle.SetRetryController(&fakeShowRetry{})
	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll}); err != nil {
		t.Fatal(err)
	}

	item := claimShowWork(t, db, clock.now)
	if err := svc.lifecycle.runShow(context.Background(), item); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("pass 1 result = %v, want deferred", err)
	}
	clock.now = clock.now.Add(24 * time.Hour)
	item = claimShowWork(t, db, clock.now)
	if err := svc.lifecycle.runShow(context.Background(), item); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("pass 2 result = %v, want deferred", err)
	}

	keys := search.keySnapshot()
	if len(keys) < 2 {
		t.Fatalf("expected at least 2 searches for a still-wanted intent across 2 passes, got %d: %v", len(keys), keys)
	}
	if keys[0] == keys[1] {
		t.Fatalf("pass 1 and pass 2 reused the same idempotency key (%q): a real search service would replay pass 1's stale result forever instead of searching again", keys[0])
	}
}

func TestLifecycleRunReleaseDelayDefersSearch(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	// The episode airs at 00:00 UTC; a 1h release delay opens the window at
	// 01:00. At 00:30 the search is deferred and the wake folds down to 01:00.
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 0, 30, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{Shows: config.ShowsConfig{ReleaseDelaySeconds: 3600}}, singleEpisodeTMDb(t, "2026-08-24"), nil, nil, nil, nil)
	search, retry := configureLifecycleRun(t, svc, clock)
	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll}); err != nil {
		t.Fatal(err)
	}
	epIntent := intentsByKey(t, svc)["tmdb:1396:s1e1"]

	repo := fulfillment.NewRepository(db.DB)
	item := claimShowWork(t, db, clock.now)
	if err := svc.lifecycle.runShow(context.Background(), item); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("deferred run result = %v, want deferred", err)
	}
	if n := search.count(); n != 0 {
		t.Fatalf("release delay searched %d times, want 0", n)
	}
	if n := retry.count(); n != 0 {
		t.Fatalf("release delay admitted %d times, want 0", n)
	}
	after, err := repo.GetWorkItem(item.ID)
	if err != nil || after.State != fulfillment.WorkPending {
		t.Fatalf("deferred work not rescheduled: %#v, %v", after, err)
	}
	wantWake := time.Date(2026, 8, 24, 1, 0, 0, 0, time.UTC)
	if !after.RunAt.Equal(wantWake) {
		t.Fatalf("release delay wake = %s, want %s", after.RunAt, wantWake)
	}

	clock.now = time.Date(2026, 8, 24, 1, 1, 0, 0, time.UTC)
	item = claimShowWork(t, db, clock.now)
	if err := svc.lifecycle.runShow(context.Background(), item); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("open-window run result = %v, want deferred", err)
	}
	if got := search.snapshot(); len(got) != 1 || got[0] != epIntent {
		t.Fatalf("open-window searched %v, want %d", got, epIntent)
	}
}

func TestLifecycleRunPausedAutomationSkipsSearchButReschedules(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	search, retry := configureLifecycleRun(t, svc, clock)
	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll}); err != nil {
		t.Fatal(err)
	}
	show, err := svc.repo.GetByTmdbID(1396)
	if err != nil || show == nil {
		t.Fatalf("load show: %v", err)
	}

	repo := fulfillment.NewRepository(db.DB)
	item := claimShowWork(t, db, clock.now)
	if err := fulfillment.NewRepository(db.DB).PauseAutomation(show.FulfillmentIntentID, fulfillment.ActorSystem, "paused_by_user", clock.now); err != nil {
		t.Fatal(err)
	}
	if err := svc.lifecycle.runShow(context.Background(), item); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("paused run result = %v, want deferred", err)
	}
	if n := search.count(); n != 0 {
		t.Fatalf("paused automation searched %d times, want 0", n)
	}
	if n := retry.count(); n != 0 {
		t.Fatalf("paused automation admitted %d times, want 0", n)
	}
	after, err := repo.GetWorkItem(item.ID)
	if err != nil || after.State != fulfillment.WorkPending {
		t.Fatalf("paused work not rescheduled: %#v, %v", after, err)
	}

	// Resuming re-enables the search trigger on the next pass.
	if err := fulfillment.NewRepository(db.DB).ResumeAutomation(show.FulfillmentIntentID); err != nil {
		t.Fatal(err)
	}
	item = claimShowWork(t, db, clock.now.Add(time.Hour))
	if err := svc.lifecycle.runShow(context.Background(), item); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("resumed run result = %v, want deferred", err)
	}
	if n := search.count(); n == 0 {
		t.Fatal("resumed automation did not search")
	}
}

func TestLifecycleRunTMDbOutageDegradesWithoutStrandingWanted(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2099, 1, 2, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDbWithFuture(t), nil, nil, nil, nil)
	search, _ := configureLifecycleRun(t, svc, clock)
	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll}); err != nil {
		t.Fatal(err)
	}
	svc.lifecycle.tmdb = newOutageTMDb(t)

	item := claimShowWork(t, db, clock.now)
	if err := svc.lifecycle.runShow(context.Background(), item); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("outage run result = %v, want deferred", err)
	}
	show, err := svc.repo.GetByTmdbID(1396)
	if err != nil || show == nil {
		t.Fatalf("reload show: %v", err)
	}
	if show.MetadataStatus != "tmdb_degraded" {
		t.Fatalf("metadata status = %q, want tmdb_degraded", show.MetadataStatus)
	}
	if n := search.count(); n != 2 {
		t.Fatalf("outage stranded wanted episodes: searched %d times, want 2", n)
	}
}

func TestLifecycleScheduleSkipsUnmonitoredShowAndIsIdempotent(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycleRun(t, svc, clock)

	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: false, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll}); err != nil {
		t.Fatal(err)
	}
	assertLifecycleWorkCount(t, db, "unmonitored show scheduled work", 0)

	// Monitoring the show on schedules one item; a second Add must not duplicate it.
	detail, err := svc.Get(1)
	if err != nil || detail == nil {
		t.Fatalf("get failed: %v", err)
	}
	show := detail.Show
	show.Monitored = true
	if err := svc.Update(&show); err != nil {
		t.Fatal(err)
	}
	assertLifecycleWorkCount(t, db, "monitored show work", 1)
	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll}); err != nil {
		t.Fatal(err)
	}
	assertLifecycleWorkCount(t, db, "duplicate add scheduled work", 1)
}

func singleEpisodeTMDb(t *testing.T, airDate string) *tmdb.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tv/1396":
			_ = json.NewEncoder(w).Encode(tmdb.TVShowDetails{
				ID: 1396, Name: "Breaking Bad", Overview: "chemistry", Status: "Ended",
				FirstAirDate: airDate,
				Networks:     []tmdb.TVNetwork{{Name: "AMC"}},
				Seasons:      []tmdb.TVSeasonSummary{{SeasonNumber: 1, EpisodeCount: 1}},
			})
		case "/tv/1396/external_ids":
			_ = json.NewEncoder(w).Encode(tmdb.TVExternalIDs{ID: 1396, ImdbID: "tt0903747", TvdbID: 81189})
		case "/tv/1396/season/1":
			_ = json.NewEncoder(w).Encode(tmdb.TVSeasonDetails{
				ID: 1, SeasonNumber: 1,
				Episodes: []tmdb.TVEpisode{{ID: 1, SeasonNumber: 1, EpisodeNumber: 1, Name: "Pilot", AirDate: airDate}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)
	return client
}

func intentsByKey(t *testing.T, svc *Service) map[string]int64 {
	t.Helper()
	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]int64{}
	for _, in := range intents {
		if in.MediaType == fulfillment.MediaTypeEpisode {
			m[in.ExternalKey] = in.ID
		}
	}
	return m
}

func assertLifecycleWorkCount(t *testing.T, db *database.DB, msg string, want int) {
	t.Helper()
	items, err := fulfillment.NewRepository(db.DB).ListWorkItems()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, item := range items {
		if item.Kind == workKindShowLifecycle {
			n++
		}
	}
	if n != want {
		t.Fatalf("%s: %d items, want %d", msg, n, want)
	}
}

// packGrabbingRetry selects a season-pack candidate for the first intent of a runShow pass, leaving
// the reservoir entry and active attempt a real search+select leaves. Other intents are admitted
// normally (wanted -> searching), so a sibling that searches shows up in the call log.
type packGrabbingRetry struct {
	engine       *fulfillment.Engine
	repo         *fulfillment.Repository
	packIntentID int64
}

func (r *packGrabbingRetry) AdvanceInitial(_ context.Context, intentID int64, _ *fulfillment.SearchResult, searchErr error, idem string) error {
	if searchErr != nil {
		return searchErr
	}
	if _, _, err := r.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: intentID, To: fulfillment.IntentSearching.State(),
		Reason: fulfillment.ReasonSearchTriggered, Actor: fulfillment.ActorSystem, IdempotencyKey: idem + ":searching",
	}); err != nil {
		return err
	}
	if intentID != r.packIntentID {
		return nil
	}
	parsed, err := json.Marshal(parser.ParsedRelease{Title: "Breaking Bad", Season: 1, MediaKind: parser.MediaKindSeasonPack, Source: "WEB-DL", Resolution: "1080p"})
	if err != nil {
		return err
	}
	entry := &fulfillment.CandidateReservoirEntry{
		IntentID: intentID, InfoHash: "packhash1234567890packhash1234567890pk", Title: "Breaking.Bad.S01.1080p.WEB-DL",
		Parsed: parsed, Accepted: true, PolicyVersion: 1, FirstSeenAt: time.Now(),
	}
	if err := r.repo.UpsertReservoirEntry(entry); err != nil {
		return err
	}
	if _, _, err := r.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: intentID, To: fulfillment.IntentAttempting.State(),
		Reason: fulfillment.ReasonCandidateSelected, Actor: fulfillment.ActorSystem, IdempotencyKey: idem + ":attempting",
	}); err != nil {
		return err
	}
	attempt := &fulfillment.DownloadAttempt{
		IntentID: intentID, AttemptNumber: 1, InfoHash: entry.InfoHash, State: fulfillment.AttemptQueued, Reason: "seed",
	}
	return r.repo.CreateAttempt(attempt)
}

// Without coordination every wanted episode of a show would grab its own redundant season pack in
// the same pass. Once the first episode selects a pack covering the season, the second must never
// search: SyncCoverage fulfils it on import.
func TestLifecycleRunSkipsSiblingEpisodeAlreadyCoveredByPack(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	fulfillmentRepo := fulfillment.NewRepository(svc.repo.db.DB)
	engine := fulfillment.NewEngine(fulfillmentRepo, clock, nil)
	scheduler := fulfillment.NewScheduler(fulfillmentRepo, clock)
	search := &recordingShowSearch{}
	if err := svc.ConfigureFulfillment(engine, scheduler, search, clock); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows"}); err != nil {
		t.Fatal(err)
	}
	intents, err := engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	var s1e1, s1e2 *fulfillment.Intent
	for _, in := range intents {
		switch in.ExternalKey {
		case "tmdb:1396:s1e1":
			s1e1 = in
		case "tmdb:1396:s1e2":
			s1e2 = in
		}
	}
	if s1e1 == nil || s1e2 == nil {
		t.Fatalf("expected s1e1 and s1e2 intents, got %+v", intents)
	}

	svc.lifecycle.SetRetryController(&packGrabbingRetry{engine: engine, repo: fulfillmentRepo, packIntentID: s1e1.ID})

	item := claimShowWork(t, db, clock.now)
	if err := svc.lifecycle.runShow(context.Background(), item); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("runShow = %v, want deferred", err)
	}

	if got := search.snapshot(); len(got) != 1 || got[0] != s1e1.ID {
		t.Fatalf("searched %v, want only s1e1 (%d): s1e2 must be skipped once s1e1's season pack covers it", got, s1e1.ID)
	}
	refreshed, err := engine.GetIntent(s1e2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.State != fulfillment.IntentWanted {
		t.Fatalf("s1e2 state = %s, want unchanged intent.wanted (skipped, not searched)", refreshed.State)
	}
}
