package shows

import (
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// The readiness frontier must match active episode intents by the show's TMDb ID (the external-key
// prefix), never the internal DB ID.
func TestReadinessMatchesActiveIntentsByTmdbID(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	show := &Show{TmdbID: 1396, Title: "Test", Year: 2020, Status: "Ended", Monitored: true, MonitoringMode: MonitoringModeAll, WatchOrder: WatchOrderStandard}
	if err := svc.Repo().Create(show); err != nil {
		t.Fatal(err)
	}
	if err := svc.Repo().ReplaceInventory(show.ID, []Season{{ShowID: show.ID, SeasonNumber: 1, Monitored: true}}, []Episode{
		{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 1, Title: "A", AirDate: "2020-01-01", Monitored: true},
		{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 2, Title: "B", AirDate: "2020-01-08", Monitored: true},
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

	intent, err := svc.lifecycle.ensureEpisodeIntent(show, Episode{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: intent.ID, To: fulfillment.IntentSearching.State(), Reason: fulfillment.ReasonSearchTriggered, Actor: fulfillment.ActorSystem,
	}); err != nil {
		t.Fatal(err)
	}

	proj, err := svc.Readiness(show.ID)
	if err != nil {
		t.Fatal(err)
	}
	if proj == nil {
		t.Fatal("readiness returned nil")
	}
	if _, err := svc.lifecycle.ActiveEpisodeIntents(); err != nil {
		t.Fatal(err)
	}
	if len(proj.Frontier) == 0 {
		t.Fatalf("frontier empty: internal DB ID %d must match tmdb id %d; want active episode on the frontier", show.ID, show.TmdbID)
	}
	found := false
	for _, item := range proj.Frontier {
		if item.Episode == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("frontier %+v missing S1E1", proj.Frontier)
	}
}

// ActiveEpisodeIntents must report the hash of the attempt in flight now, not the first hashed attempt
// in its history: the watch-order and pack file-priority logic key off it.
func TestActiveEpisodeIntentsUsesLatestAttemptHash(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	intentID := seedEpisodeIntent(t, db, 1396, 1, 1, fulfillment.IntentAttempting, fulfillment.ReasonCandidateSelected, 1)

	repo := fulfillment.NewRepository(db.DB)
	dead := &fulfillment.DownloadAttempt{IntentID: intentID, AttemptNumber: 1, InfoHash: "old-dead-hash", DownloaderHash: "old-dead-hash", State: fulfillment.AttemptFailed, Reason: "seed"}
	if err := repo.CreateAttempt(dead); err != nil {
		t.Fatal(err)
	}
	current := &fulfillment.DownloadAttempt{IntentID: intentID, AttemptNumber: 2, InfoHash: "current-hash", DownloaderHash: "current-hash", State: fulfillment.AttemptQueued, Reason: "seed"}
	if err := repo.CreateAttempt(current); err != nil {
		t.Fatal(err)
	}

	intents, err := svc.lifecycle.ActiveEpisodeIntents()
	if err != nil {
		t.Fatal(err)
	}
	if len(intents) != 1 || intents[0].InfoHash != "current-hash" {
		t.Fatalf("ActiveEpisodeIntents = %+v, want the latest attempt's hash (current-hash), not the oldest", intents)
	}
}
