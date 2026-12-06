package shows

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

type lifecycleClock struct{ now time.Time }

func (c *lifecycleClock) Now() time.Time { return c.now }

func newLifecycleTMDb(t *testing.T) *tmdb.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tv/1396":
			_ = json.NewEncoder(w).Encode(tmdb.TVShowDetails{
				ID: 1396, Name: "Breaking Bad", Overview: "chemistry", Status: "Ended",
				FirstAirDate: "2008-01-20",
				Networks:     []tmdb.TVNetwork{{Name: "AMC"}},
				Seasons:      []tmdb.TVSeasonSummary{{SeasonNumber: 1, EpisodeCount: 2}},
			})
		case "/tv/1396/external_ids":
			_ = json.NewEncoder(w).Encode(tmdb.TVExternalIDs{ID: 1396, ImdbID: "tt0903747", TvdbID: 81189})
		case "/tv/1396/season/1":
			_ = json.NewEncoder(w).Encode(tmdb.TVSeasonDetails{
				ID: 1, SeasonNumber: 1,
				Episodes: []tmdb.TVEpisode{
					{ID: 1, SeasonNumber: 1, EpisodeNumber: 1, Name: "Pilot", AirDate: "2008-01-20"},
					{ID: 2, SeasonNumber: 1, EpisodeNumber: 2, Name: "Cat's in the Bag", AirDate: "2008-01-27"},
				},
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

func configureLifecycle(t *testing.T, svc *Service, clock fulfillment.Clock) {
	t.Helper()
	fulfillmentRepo := fulfillment.NewRepository(svc.repo.db.DB)
	engine := fulfillment.NewEngine(fulfillmentRepo, clock, nil)
	scheduler := fulfillment.NewScheduler(fulfillmentRepo, clock)
	if err := svc.ConfigureFulfillment(engine, scheduler, nil, clock); err != nil {
		t.Fatal(err)
	}
}

func TestLifecycleAddCreatesShowInventoryAndIntent(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	created, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows"})
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("expected created=true for new show")
	}

	detail, err := svc.Get(1)
	if err != nil || detail == nil {
		t.Fatalf("get failed: %v", err)
	}
	if detail.Show.Title != "Breaking Bad" || detail.Show.Year != 2008 || detail.Show.Network != "AMC" {
		t.Fatalf("tmdb-owned fields wrong: %+v", detail.Show)
	}
	if detail.Show.ImdbID != "tt0903747" || detail.Show.TvdbID != 81189 {
		t.Fatalf("external ids wrong: %+v", detail.Show)
	}
	if detail.Show.FulfillmentIntentID == 0 {
		t.Fatal("show intent not backfilled")
	}
	if len(detail.Seasons) != 1 || detail.Seasons[0].Season.SeasonNumber != 1 {
		t.Fatalf("seasons wrong: %+v", detail.Seasons)
	}
	if len(detail.Seasons[0].Episodes) != 2 {
		t.Fatalf("episodes wrong: %+v", detail.Seasons[0].Episodes)
	}
	if detail.Seasons[0].Episodes[0].Title != "Pilot" {
		t.Fatalf("episode title wrong: %+v", detail.Seasons[0].Episodes[0])
	}
}

func TestLifecycleDuplicateIntakeReturnsExisting(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	created, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows"})
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("expected created=true")
	}
	created2, err := svc.Add(&Show{TmdbID: 1396, Monitored: false, QualityProfileID: 2, RootFolderPath: "/shows"})
	if err != nil {
		t.Fatal(err)
	}
	if created2 {
		t.Fatal("expected created=false for duplicate")
	}
	list, err := svc.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("expected 1 show, got %d: %v", len(list), err)
	}
}

func TestLifecycleTMDbOutageMarksDegraded(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)
	svc := NewService(db, &config.Config{}, client, nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	// First add fails because the show row cannot be created without metadata.
	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows"}); err == nil {
		t.Fatal("expected add to fail on tmdb outage for new show")
	}
}

func TestLifecycleDeleteCancelsIntentsAndRemovesShow(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	show := &Show{TmdbID: 1396, Title: "Breaking Bad", Year: 2008, Status: "Ended", Monitored: true, MonitoringMode: MonitoringModeAll, WatchOrder: WatchOrderStandard}
	if _, err := svc.lifecycle.Upsert(show); err != nil {
		t.Fatal(err)
	}
	if err := svc.lifecycle.ReconcileWanted(show.ID); err != nil {
		t.Fatal(err)
	}

	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	episodeIntents := 0
	for _, intent := range intents {
		if intent.MediaType == fulfillment.MediaTypeEpisode && intent.ExternalKey != "" {
			episodeIntents++
		}
	}
	if episodeIntents == 0 {
		t.Fatal("expected episode intents before delete")
	}

	if err := svc.Delete(show.ID); err != nil {
		t.Fatal(err)
	}

	got, err := svc.Get(show.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("show still present after delete")
	}

	intents, _ = svc.lifecycle.engine.ListIntents()
	for _, intent := range intents {
		if intent.MediaType != fulfillment.MediaTypeEpisode || intent.ExternalKey == "" {
			continue
		}
		if intent.State != fulfillment.IntentCancelled && intent.State != fulfillment.IntentFulfilled {
			t.Fatalf("episode intent %q state %q not cancelled after delete", intent.ExternalKey, intent.State)
		}
	}
}

func TestLifecycleCancelStopsWorkAndLeavesShowManageable(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows"}); err != nil {
		t.Fatal(err)
	}
	show, err := svc.Get(1)
	if err != nil || show == nil {
		t.Fatalf("get failed: %v", err)
	}
	if !hasShowWorkItem(t, svc, show.Show.FulfillmentIntentID) {
		t.Fatal("expected show lifecycle work item after add")
	}

	if err := svc.Cancel(show.Show.ID); err != nil {
		t.Fatal(err)
	}

	got, err := svc.Get(show.Show.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("cancel must not delete the show")
	}
	if got.Show.Monitored {
		t.Fatal("cancel must unmonitor the show")
	}
	if hasShowWorkItem(t, svc, show.Show.FulfillmentIntentID) {
		t.Fatal("cancel must stop the lifecycle work item")
	}
	for _, intent := range mustShowEpisodeIntents(t, svc.lifecycle.engine) {
		if intent.State == fulfillment.IntentWanted || intent.State == fulfillment.IntentSearching {
			t.Fatalf("episode intent %q still active after cancel: %s", intent.ExternalKey, intent.State)
		}
	}

	// The show stays manageable: re-monitoring re-establishes wanted intents.
	monitored := got.Show
	monitored.Monitored = true
	if err := svc.Update(&monitored); err != nil {
		t.Fatal(err)
	}
	again, err := svc.Get(show.Show.ID)
	if err != nil || again == nil {
		t.Fatalf("get after re-monitor failed: %v", err)
	}
	if again.Wanted.Wanted == 0 {
		t.Fatal("re-monitored show has no wanted episodes")
	}
	// Wanted episodes alone don't matter if the recurring job that actually
	// searches them never runs again: cancel explicitly cancels this show's
	// "shows.lifecycle" work item, and re-monitoring must revive it, or every
	// future search for this show is dead despite it looking fully monitored.
	if !hasShowWorkItem(t, svc, show.Show.FulfillmentIntentID) {
		t.Fatal("re-monitoring must revive the cancelled show lifecycle work item")
	}
}

// A show-level intent cancelled outside Cancel/Remove (for example a generic cancel-by-ID
// intervention) must be reopened by re-monitoring; otherwise eligible() rejects the show forever
// while it looks monitored.
func TestLifecycleReopensCancelledShowLevelIntent(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows"}); err != nil {
		t.Fatal(err)
	}
	show, err := svc.Get(1)
	if err != nil || show == nil {
		t.Fatalf("get failed: %v", err)
	}
	showIntentID := show.Show.FulfillmentIntentID

	// Cancel the show-level intent directly, bypassing Cancel()/Remove() -
	// simulates a generic cancel-by-ID intervention that doesn't know this
	// intent anchors a show.
	if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: showIntentID, To: fulfillment.IntentCancelled.State(),
		Reason: fulfillment.ReasonCancelledByUser, Actor: fulfillment.ActorSystem,
		IdempotencyKey: "test-cancel-show-intent",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.lifecycle.engine.CancelWorkForIntent(showIntentID); err != nil {
		t.Fatal(err)
	}

	// The show still looks fully monitored; re-applying that must reopen the
	// show-level intent and revive its work item, not just recompute wanted
	// episodes.
	monitored := show.Show
	monitored.Monitored = true
	if err := svc.Update(&monitored); err != nil {
		t.Fatal(err)
	}

	intent, err := svc.lifecycle.engine.GetIntent(showIntentID)
	if err != nil {
		t.Fatal(err)
	}
	if intent.State == fulfillment.IntentCancelled {
		t.Fatal("re-monitoring must reopen the cancelled show-level intent")
	}
	if !hasShowWorkItem(t, svc, showIntentID) {
		t.Fatal("re-monitoring must revive the show lifecycle work item once the intent is reopened")
	}
}

func TestLifecycleCancelSeasonStopsWorkWhenNoSeasonRemains(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows"}); err != nil {
		t.Fatal(err)
	}
	show, err := svc.Get(1)
	if err != nil || show == nil {
		t.Fatalf("get failed: %v", err)
	}

	if err := svc.CancelSeason(show.Show.ID, 1); err != nil {
		t.Fatal(err)
	}
	if hasShowWorkItem(t, svc, show.Show.FulfillmentIntentID) {
		t.Fatal("cancel of the only season must stop the lifecycle work item")
	}
	seasons, err := svc.Repo().Seasons(show.Show.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range seasons {
		if s.Monitored {
			t.Fatal("cancelled season must be unmonitored")
		}
	}
	for _, intent := range mustShowEpisodeIntents(t, svc.lifecycle.engine) {
		if intent.State == fulfillment.IntentWanted || intent.State == fulfillment.IntentSearching {
			t.Fatalf("episode intent %q still active after season cancel: %s", intent.ExternalKey, intent.State)
		}
	}
}

func hasShowWorkItem(t *testing.T, svc *Service, showIntentID int64) bool {
	t.Helper()
	items, err := svc.lifecycle.scheduler.ListWorkItems()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Kind == workKindShowLifecycle && item.IntentID == showIntentID && (item.State == "work.pending" || item.State == "work.claimed") {
			return true
		}
	}
	return false
}

func mustShowEpisodeIntents(t *testing.T, engine *fulfillment.Engine) []*fulfillment.Intent {
	t.Helper()
	intents, err := engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	var out []*fulfillment.Intent
	for _, intent := range intents {
		if intent.MediaType == fulfillment.MediaTypeEpisode && intent.ExternalKey != "" {
			out = append(out, intent)
		}
	}
	return out
}

func TestNumberAbsoluteEpisodes(t *testing.T) {
	ep := func(season, episode int) Episode {
		return Episode{SeasonNumber: season, EpisodeNumber: episode, IsSpecial: season == 0}
	}
	for _, test := range []struct {
		name     string
		episodes []Episode
		want     []int
	}{
		{"one season", []Episode{ep(1, 1), ep(1, 2)}, []int{1, 2}},
		{"later seasons continue the count", []Episode{ep(1, 1), ep(1, 2), ep(2, 1), ep(2, 2)}, []int{1, 2, 3, 4}},
		{"specials are not counted", []Episode{ep(0, 1), ep(1, 1), ep(0, 2), ep(2, 1)}, []int{0, 1, 0, 2}},
		{"input order does not matter", []Episode{ep(2, 1), ep(1, 2), ep(1, 1)}, []int{3, 2, 1}},
		{"numbering gaps are closed", []Episode{ep(1, 1), ep(1, 3), ep(2, 13)}, []int{1, 2, 3}},
	} {
		numberAbsoluteEpisodes(test.episodes)
		for i, episode := range test.episodes {
			got := 0
			if episode.AbsoluteNumber != nil {
				got = *episode.AbsoluteNumber
			}
			if got != test.want[i] {
				t.Errorf("%s: S%02dE%02d absolute = %d, want %d", test.name, episode.SeasonNumber, episode.EpisodeNumber, got, test.want[i])
			}
		}
	}
}

func TestLifecycleAbsoluteNumbersNeedEverySeason(t *testing.T) {
	for _, test := range []struct {
		name       string
		failSeason string
		want       map[[2]int]int
	}{
		{"all seasons fetched", "", map[[2]int]int{{1, 1}: 1, {1, 2}: 2, {2, 1}: 3}},
		{"specials missing", "/tv/7/season/0", map[[2]int]int{{1, 1}: 1, {1, 2}: 2, {2, 1}: 3}},
		{"regular season missing", "/tv/7/season/1", map[[2]int]int{{2, 1}: 0}},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == test.failSeason {
					http.Error(w, "unavailable", http.StatusInternalServerError)
					return
				}
				switch r.URL.Path {
				case "/tv/7":
					_ = json.NewEncoder(w).Encode(tmdb.TVShowDetails{ID: 7, Name: "Lantern Isle", FirstAirDate: "2019-04-01",
						Seasons: []tmdb.TVSeasonSummary{{SeasonNumber: 0, EpisodeCount: 1}, {SeasonNumber: 1, EpisodeCount: 2}, {SeasonNumber: 2, EpisodeCount: 1}}})
				case "/tv/7/external_ids":
					_ = json.NewEncoder(w).Encode(tmdb.TVExternalIDs{ID: 7})
				case "/tv/7/season/0":
					_ = json.NewEncoder(w).Encode(tmdb.TVSeasonDetails{SeasonNumber: 0, Episodes: []tmdb.TVEpisode{{SeasonNumber: 0, EpisodeNumber: 1}}})
				case "/tv/7/season/1":
					_ = json.NewEncoder(w).Encode(tmdb.TVSeasonDetails{SeasonNumber: 1, Episodes: []tmdb.TVEpisode{{SeasonNumber: 1, EpisodeNumber: 1}, {SeasonNumber: 1, EpisodeNumber: 2}}})
				case "/tv/7/season/2":
					_ = json.NewEncoder(w).Encode(tmdb.TVSeasonDetails{SeasonNumber: 2, Episodes: []tmdb.TVEpisode{{SeasonNumber: 2, EpisodeNumber: 1}}})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			client := tmdb.NewClient("test")
			client.SetBaseURL(server.URL)
			lifecycle := &Lifecycle{tmdb: client, clock: &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}}
			show := &Show{TmdbID: 7}
			if err := lifecycle.fetchInventory(show); err != nil {
				t.Fatal(err)
			}
			for _, episode := range show.episodes {
				want, checked := test.want[[2]int{episode.SeasonNumber, episode.EpisodeNumber}]
				got := 0
				if episode.AbsoluteNumber != nil {
					got = *episode.AbsoluteNumber
				}
				if checked && got != want || !checked && got != 0 {
					t.Errorf("S%02dE%02d absolute = %d, want %d", episode.SeasonNumber, episode.EpisodeNumber, got, want)
				}
			}
		})
	}
}
