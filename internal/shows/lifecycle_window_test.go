package shows

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

// newLongRunnerTMDb serves a variety show that TMDb files as a single season
// of twelve aired episodes, listed out of order.
func newLongRunnerTMDb(t *testing.T) *tmdb.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tv/33":
			_ = json.NewEncoder(w).Encode(tmdb.TVShowDetails{ID: 33, Name: "Dash Club", FirstAirDate: "2010-07-11", Status: "Returning Series",
				Seasons: []tmdb.TVSeasonSummary{{SeasonNumber: 1, EpisodeCount: 12}}})
		case "/tv/33/external_ids":
			_ = json.NewEncoder(w).Encode(tmdb.TVExternalIDs{ID: 33})
		case "/tv/33/season/1":
			episodes := []tmdb.TVEpisode{}
			for e := 12; e >= 1; e-- {
				episodes = append(episodes, tmdb.TVEpisode{SeasonNumber: 1, EpisodeNumber: e, AirDate: fmt.Sprintf("2010-%02d-01", e)})
			}
			_ = json.NewEncoder(w).Encode(tmdb.TVSeasonDetails{SeasonNumber: 1, Episodes: episodes})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)
	return client
}

// grabbingRetry starts a download for every searched episode except those in
// missing, which stay wanted as if no release was found.
type grabbingRetry struct {
	engine  *fulfillment.Engine
	missing map[int64]bool
}

func (g *grabbingRetry) AdvanceInitial(_ context.Context, intentID int64, _ *fulfillment.SearchResult, _ error, idem string) error {
	if g.missing[intentID] {
		return nil
	}
	for _, edge := range []struct{ to, reason string }{
		{string(fulfillment.IntentSearching), fulfillment.ReasonSearchTriggered},
		{string(fulfillment.IntentAttempting), fulfillment.ReasonCandidateSelected},
	} {
		if _, _, err := g.engine.ApplyIntentTransition(fulfillment.TransitionCommand{EntityID: intentID, To: fulfillment.State(edge.to),
			Reason: edge.reason, Actor: fulfillment.ActorSystem, IdempotencyKey: idem + edge.to}); err != nil {
			return err
		}
	}
	return nil
}

func TestLifecycleRunDownloadsABacklogInWatchOrderWithinTheWindow(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLongRunnerTMDb(t), nil, nil, nil, nil)
	search, _ := configureLifecycleRun(t, svc, clock)
	if _, err := svc.Add(&Show{TmdbID: 33, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll}); err != nil {
		t.Fatal(err)
	}
	show, err := svc.repo.GetByTmdbID(33)
	if err != nil {
		t.Fatal(err)
	}
	episodes, err := svc.repo.Episodes(show.ID)
	if err != nil || len(episodes) != 12 {
		t.Fatalf("episodes = %d, %v; want 12", len(episodes), err)
	}
	for _, ep := range episodes {
		if ep.AbsoluteNumber == nil || *ep.AbsoluteNumber != ep.EpisodeNumber {
			t.Fatalf("S01E%02d absolute = %v, want %d", ep.EpisodeNumber, ep.AbsoluteNumber, ep.EpisodeNumber)
		}
	}

	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	byEpisode, episodeOf := map[int]int64{}, map[int64]int{}
	for _, intent := range intents {
		if _, _, episode, ok := ParseEpisodeKey(intent.ExternalKey); ok {
			byEpisode[episode], episodeOf[intent.ID] = intent.ID, episode
		}
	}
	retry := &grabbingRetry{engine: svc.lifecycle.engine, missing: map[int64]bool{byEpisode[2]: true}}
	svc.lifecycle.SetRetryController(retry)
	searched := func() []int {
		out := []int{}
		for _, id := range search.snapshot() {
			out = append(out, episodeOf[id])
		}
		return out
	}
	admitted := func(episode int) bool {
		intent, err := svc.lifecycle.engine.GetIntent(byEpisode[episode])
		if err != nil {
			t.Fatal(err)
		}
		ok, err := svc.AdmitAutomaticSearch(intent)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	// Pass 1 walks the backlog from the first episode and stops once three are
	// downloading; E02 has no release yet and does not hold a slot.
	if err := svc.lifecycle.runShow(context.Background(), claimShowWork(t, db, clock.now)); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("pass 1 = %v, want deferred", err)
	}
	if got := searched(); !slices.Equal(got, []int{1, 2, 3, 4}) {
		t.Fatalf("pass 1 searched episodes %v, want [1 2 3 4]", got)
	}
	if admitted(2) {
		t.Fatal("a retry for E02 was admitted while three episodes are downloading")
	}

	// E01 finishes: its slot goes to the earliest episode still wanted.
	if _, err := db.Exec(`UPDATE fulfillment_intents SET state='intent.fulfilled', reason='imported' WHERE id=?`, byEpisode[1]); err != nil {
		t.Fatal(err)
	}
	if !admitted(2) {
		t.Fatal("a retry for E02 was held back with a free slot")
	}
	clock.now = clock.now.Add(time.Hour)
	if err := svc.lifecycle.runShow(context.Background(), claimShowWork(t, db, clock.now)); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("pass 2 = %v, want deferred", err)
	}
	if got := searched(); !slices.Equal(got, []int{1, 2, 3, 4, 2, 5}) {
		t.Fatalf("searched episodes %v, want E02 retried then E05 started", got)
	}

	// With the window full again, a further pass searches nothing.
	clock.now = clock.now.Add(time.Hour)
	if err := svc.lifecycle.runShow(context.Background(), claimShowWork(t, db, clock.now)); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("pass 3 = %v, want deferred", err)
	}
	if got := searched(); len(got) != 6 {
		t.Fatalf("full window searched again: %v", got)
	}
}

func TestReconcileAfterImportWakesTheShowLoop(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLongRunnerTMDb(t), nil, nil, nil, nil)
	configureLifecycleRun(t, svc, clock)
	if _, err := svc.Add(&Show{TmdbID: 33, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll}); err != nil {
		t.Fatal(err)
	}
	item := claimShowWork(t, db, clock.now)
	if err := svc.lifecycle.runShow(context.Background(), item); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("run = %v, want deferred", err)
	}
	repo := fulfillment.NewRepository(db.DB)
	if pending, err := repo.GetWorkItem(item.ID); err != nil || !pending.RunAt.After(clock.now) {
		t.Fatalf("after a pass the show waits for its refresh: %+v, %v", pending, err)
	}

	clock.now = clock.now.Add(time.Minute)
	if err := svc.ReconcileAfterImport(&fulfillment.Intent{MediaType: fulfillment.MediaTypeEpisode, ExternalKey: "tmdb:33:s1e1"}); err != nil {
		t.Fatal(err)
	}
	if woken, err := repo.GetWorkItem(item.ID); err != nil || !woken.RunAt.Equal(clock.now) {
		t.Fatalf("after an import the show runs now (%s): %+v, %v", clock.now, woken, err)
	}
}

func TestPackCoverageCoversAbsoluteBatches(t *testing.T) {
	coverage := newPackCoverage()
	coverage.absolute = append(coverage.absolute, [2]int{820, 829})
	coverage.seasons[3] = true
	for _, test := range []struct {
		season, episode, absolute int
		want                      bool
	}{
		{1, 820, 820, true},
		{1, 829, 829, true},
		{1, 830, 830, false},
		{1, 819, 819, false},
		{2, 5, 0, false},
		{3, 1, 0, true},
	} {
		if got := coverage.covers(test.season, test.episode, test.absolute); got != test.want {
			t.Errorf("covers(S%02dE%02d, absolute %d) = %v, want %v", test.season, test.episode, test.absolute, got, test.want)
		}
	}
}

func TestLifecycleRunHonoursConfiguredDownloadLimit(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{Shows: config.ShowsConfig{MaxActiveDownloads: 1}}, newLongRunnerTMDb(t), nil, nil, nil, nil)
	search, _ := configureLifecycleRun(t, svc, clock)
	svc.lifecycle.SetRetryController(&grabbingRetry{engine: svc.lifecycle.engine})
	if _, err := svc.Add(&Show{TmdbID: 33, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll}); err != nil {
		t.Fatal(err)
	}
	if err := svc.lifecycle.runShow(context.Background(), claimShowWork(t, db, clock.now)); err != fulfillment.ErrWorkDeferred {
		t.Fatalf("run = %v, want deferred", err)
	}
	if n := search.count(); n != 1 {
		t.Fatalf("searched %d episodes with a limit of one download", n)
	}
	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	for _, intent := range intents {
		if _, _, episode, ok := ParseEpisodeKey(intent.ExternalKey); ok && episode == 2 {
			if admitted, err := svc.AdmitAutomaticSearch(intent); err != nil || admitted {
				t.Fatalf("E02 retry admitted=%v, %v; want held back behind E01", admitted, err)
			}
		}
	}
}
