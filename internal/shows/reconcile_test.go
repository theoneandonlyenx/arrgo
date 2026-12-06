package shows

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

// newLifecycleTMDbWithFuture returns a TMDb fixture with one aired and one
// unaired episode so monitoring-mode reconciliation can be exercised.
func newLifecycleTMDbWithFuture(t *testing.T) *tmdb.Client {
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
					{ID: 2, SeasonNumber: 1, EpisodeNumber: 2, Name: "Future Episode", AirDate: "2099-01-01"},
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

func TestLifecycleReconcileWantedCreatesEpisodeIntents(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDbWithFuture(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	created, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeFuture})
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("expected created=true")
	}

	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	var episodeIntents int
	for _, in := range intents {
		if in.MediaType == fulfillment.MediaTypeEpisode {
			episodeIntents++
			if in.ExternalKey != "tmdb:1396:s1e2" {
				t.Errorf("expected future episode intent key tmdb:1396:s1e2, got %s", in.ExternalKey)
			}
		}
	}
	if episodeIntents != 1 {
		t.Fatalf("future mode: expected 1 episode intent, got %d", episodeIntents)
	}

	// Switch to all mode -> S1E1 intent appears too.
	detail, err := svc.Get(1)
	if err != nil || detail == nil {
		t.Fatalf("get failed: %v", err)
	}
	show := detail.Show
	show.MonitoringMode = MonitoringModeAll
	if err := svc.Update(&show); err != nil {
		t.Fatal(err)
	}
	intents, err = svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, in := range intents {
		if in.MediaType == fulfillment.MediaTypeEpisode {
			keys[in.ExternalKey] = true
		}
	}
	if !keys["tmdb:1396:s1e1"] || !keys["tmdb:1396:s1e2"] {
		t.Fatalf("all mode: expected both episode intents, got %v", keys)
	}

	// Switch back to future -> S1E1 intent cancelled (pre-attempt).
	detail, err = svc.Get(1)
	if err != nil || detail == nil {
		t.Fatalf("get failed: %v", err)
	}
	show = detail.Show
	show.MonitoringMode = MonitoringModeFuture
	if err := svc.Update(&show); err != nil {
		t.Fatal(err)
	}
	intents, err = svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range intents {
		if in.MediaType == fulfillment.MediaTypeEpisode && in.ExternalKey == "tmdb:1396:s1e1" {
			if in.State != fulfillment.IntentCancelled {
				t.Errorf("expected S1E1 intent cancelled, got %s", in.State)
			}
		}
	}
}

func TestLifecycleMonitoringReenableReopensCancelledIntent(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll}); err != nil {
		t.Fatal(err)
	}

	// Unmonitor cancels the episode intents.
	detail, err := svc.Get(1)
	if err != nil || detail == nil {
		t.Fatalf("get failed: %v", err)
	}
	show := detail.Show
	show.Monitored = false
	if err := svc.Update(&show); err != nil {
		t.Fatal(err)
	}
	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	var cancelled int
	for _, in := range intents {
		if in.MediaType == fulfillment.MediaTypeEpisode && in.State == fulfillment.IntentCancelled {
			cancelled++
		}
	}
	if cancelled != 2 {
		t.Fatalf("unmonitor must cancel 2 episode intents, got %d", cancelled)
	}

	// Re-monitor reopens both to wanted.
	show.Monitored = true
	if err := svc.Update(&show); err != nil {
		t.Fatal(err)
	}
	intents, err = svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	var wanted int
	for _, in := range intents {
		if in.MediaType == fulfillment.MediaTypeEpisode && in.State == fulfillment.IntentWanted {
			wanted++
		}
	}
	if wanted != 2 {
		t.Fatalf("re-monitor must reopen 2 episode intents to wanted, got %d", wanted)
	}
}

// A second cancel of an episode intent must be reopened by reconciliation just like the first. The
// reopen transition needs a fresh idempotency key per cycle, or the engine replays the first reopen
// and leaves the intent cancelled.
func TestLifecycleMonitoringReenableReopensCancelledIntentTwice(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll}); err != nil {
		t.Fatal(err)
	}

	findEpisodeIntent := func() *fulfillment.Intent {
		t.Helper()
		intents, err := svc.lifecycle.engine.ListIntents()
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range intents {
			if in.MediaType == fulfillment.MediaTypeEpisode && in.ExternalKey == "tmdb:1396:s1e1" {
				return in
			}
		}
		t.Fatal("episode intent for S01E01 not found")
		return nil
	}

	// Cycle 1: cancel via the same transition the admin cancel_intent
	// intervention applies (fulfillment.ReasonCancelledByUser), then
	// reconcile. This is the already-covered, already-working path.
	intent := findEpisodeIntent()
	if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: intent.ID, To: fulfillment.IntentCancelled.State(), Reason: fulfillment.ReasonCancelledByUser,
		Actor: fulfillment.Actor("user:test"), IdempotencyKey: "cancel-intent-1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.lifecycle.ReconcileWanted(1); err != nil {
		t.Fatal(err)
	}
	intent = findEpisodeIntent()
	if intent.State != fulfillment.IntentWanted {
		t.Fatalf("cycle 1: intent state = %s, want %s", intent.State, fulfillment.IntentWanted)
	}

	// Cycle 2: cancel again (a distinct real-world admin request, its own
	// idempotency key) and reconcile again. This must reopen the intent the
	// same way cycle 1 did.
	if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: intent.ID, To: fulfillment.IntentCancelled.State(), Reason: fulfillment.ReasonCancelledByUser,
		Actor: fulfillment.Actor("user:test"), IdempotencyKey: "cancel-intent-2",
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.lifecycle.ReconcileWanted(1); err != nil {
		t.Fatal(err)
	}
	intent = findEpisodeIntent()
	if intent.State != fulfillment.IntentWanted {
		t.Fatalf("cycle 2: intent state = %s, want %s (reopen silently no-opped on repeat idempotency key)", intent.State, fulfillment.IntentWanted)
	}
}

func TestLifecycleFulfilledEpisodes(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDbWithFuture(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	created, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll})
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("expected created=true")
	}

	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	var target *fulfillment.Intent
	for _, in := range intents {
		if in.MediaType == fulfillment.MediaTypeEpisode && in.ExternalKey == "tmdb:1396:s1e2" {
			target = in
		}
	}
	if target == nil {
		t.Fatal("episode intent tmdb:1396:s1e2 not found")
	}
	steps := []struct {
		to     fulfillment.State
		reason string
	}{
		{fulfillment.IntentSearching.State(), fulfillment.ReasonSearchTriggered},
		{fulfillment.IntentAttempting.State(), fulfillment.ReasonCandidateSelected},
		{fulfillment.IntentVerifying.State(), fulfillment.ReasonAttemptObservedComplete},
		{fulfillment.IntentFulfilled.State(), fulfillment.ReasonFulfilledViaImport},
	}
	for i, step := range steps {
		if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
			EntityID: target.ID, To: step.to, Reason: step.reason, Actor: fulfillment.ActorSystem,
			IdempotencyKey: fmt.Sprintf("fulfil-%d", i),
		}); err != nil {
			t.Fatalf("transition %d to %s: %v", i, step.to, err)
		}
	}

	fulfilled, err := svc.lifecycle.FulfilledEpisodes(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(fulfilled) != 1 {
		t.Fatalf("expected 1 fulfilled episode, got %d: %+v", len(fulfilled), fulfilled)
	}
	if fulfilled[0].SeasonNumber != 1 || fulfilled[0].EpisodeNumber != 2 {
		t.Errorf("fulfilled=%+v, want S1E2", fulfilled[0])
	}
}

func TestServiceReconcileAfterImportFillsGapsAndKeepsFulfilled(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDbWithFuture(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	created, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll})
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("expected created=true")
	}

	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	var s1e1 *fulfillment.Intent
	for _, in := range intents {
		if in.MediaType == fulfillment.MediaTypeEpisode && in.ExternalKey == "tmdb:1396:s1e1" {
			s1e1 = in
		}
	}
	if s1e1 == nil {
		t.Fatal("episode intent tmdb:1396:s1e1 not found")
	}
	steps := []struct {
		to     fulfillment.State
		reason string
	}{
		{fulfillment.IntentSearching.State(), fulfillment.ReasonSearchTriggered},
		{fulfillment.IntentAttempting.State(), fulfillment.ReasonCandidateSelected},
		{fulfillment.IntentVerifying.State(), fulfillment.ReasonAttemptObservedComplete},
		{fulfillment.IntentFulfilled.State(), fulfillment.ReasonFulfilledViaImport},
	}
	for i, step := range steps {
		if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
			EntityID: s1e1.ID, To: step.to, Reason: step.reason, Actor: fulfillment.ActorSystem,
			IdempotencyKey: fmt.Sprintf("gap-fulfil-%d", i),
		}); err != nil {
			t.Fatalf("transition %d to %s: %v", i, step.to, err)
		}
	}

	// Importing S1E1 triggers reconciliation: S1E2 (wanted, no intent yet) gets
	// a wanted intent and the fulfilled S1E1 intent is left untouched.
	if err := svc.ReconcileAfterImport(&fulfillment.Intent{ExternalKey: "tmdb:1396:s1e1"}); err != nil {
		t.Fatal(err)
	}
	intents, err = svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	episodeCount, sawWantedS1E2, sawFulfilledS1E1 := 0, false, false
	for _, in := range intents {
		if in.MediaType != fulfillment.MediaTypeEpisode {
			continue
		}
		episodeCount++
		switch in.ExternalKey {
		case "tmdb:1396:s1e1":
			sawFulfilledS1E1 = sawFulfilledS1E1 || in.State == fulfillment.IntentFulfilled
		case "tmdb:1396:s1e2":
			sawWantedS1E2 = sawWantedS1E2 || in.State == fulfillment.IntentWanted
		}
	}
	if episodeCount != 2 {
		t.Fatalf("episode intents = %d, want exactly 2 (no duplicate S1E1)", episodeCount)
	}
	if !sawFulfilledS1E1 || !sawWantedS1E2 {
		t.Fatalf("fulfilled S1E1=%v wanted S1E2=%v, want both true", sawFulfilledS1E1, sawWantedS1E2)
	}
}

func TestServiceEpisodesForWantedOnly(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil)
	show := &Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll}
	if err := svc.Repo().Create(show); err != nil {
		t.Fatal(err)
	}
	if err := svc.Repo().ReplaceInventory(show.ID, []Season{{ShowID: show.ID, SeasonNumber: 1, Monitored: true}}, []Episode{
		{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 1, Title: "Pilot", AirDate: "2008-01-20", Monitored: true},
		{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 2, Title: "Cat's in the Bag", AirDate: "2008-01-27", Monitored: true},
	}); err != nil {
		t.Fatal(err)
	}
	eps, err := svc.Repo().Episodes(show.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ep := range eps {
		if err := svc.Repo().SetEpisodeMonitored(ep.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	descs, err := svc.EpisodesFor(&fulfillment.Intent{ExternalKey: "tmdb:1396:s1e1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(descs) != 2 {
		t.Fatalf("expected 2 wanted descriptors, got %d", len(descs))
	}
	for _, d := range descs {
		if d.SeasonNumber() != 1 || d.EpisodeNumber() != 1 && d.EpisodeNumber() != 2 {
			t.Errorf("unexpected descriptor S%dE%d", d.SeasonNumber(), d.EpisodeNumber())
		}
	}

	if _, err := svc.EpisodesFor(&fulfillment.Intent{ExternalKey: "tmdb:999999:s1e1"}); err != ErrShowNotFound {
		t.Errorf("missing show: got %v, want ErrShowNotFound", err)
	}
}

func TestLifecycleFailedEpisodesAndGridStatus(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDbWithFuture(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	created, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll})
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("expected created=true")
	}

	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	var s1e1 *fulfillment.Intent
	for _, in := range intents {
		if in.MediaType == fulfillment.MediaTypeEpisode && in.ExternalKey == "tmdb:1396:s1e1" {
			s1e1 = in
		}
	}
	if s1e1 == nil {
		t.Fatal("episode intent tmdb:1396:s1e1 not found")
	}
	if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: s1e1.ID, To: fulfillment.IntentNeedsAttention.State(),
		Reason: fulfillment.ReasonNeedsAttentionNoCandidates, Actor: fulfillment.ActorSystem,
		IdempotencyKey: "needs-attention-1",
	}); err != nil {
		t.Fatal(err)
	}

	failed, err := svc.lifecycle.FailedEpisodes(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(failed) != 1 || failed[0].SeasonNumber != 1 || failed[0].EpisodeNumber != 1 {
		t.Fatalf("FailedEpisodes=%+v, want S1E1", failed)
	}

	// S1E1 is wanted and failed => gap-recovery; S1E2 is wanted but not failed => missing.
	detail, err := svc.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	statuses := map[string]string{}
	for _, sd := range detail.Seasons {
		for _, ep := range sd.Episodes {
			statuses[fmt.Sprintf("%d:%d", ep.SeasonNumber, ep.EpisodeNumber)] = ep.Status
		}
	}
	if statuses["1:1"] != "gap-recovery" {
		t.Errorf("S1E1 status=%q, want gap-recovery", statuses["1:1"])
	}
	if statuses["1:2"] != "missing" {
		t.Errorf("S1E2 status=%q, want missing", statuses["1:2"])
	}
}
