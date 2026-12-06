package shows

import (
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// An episode that leaves the wanted set mid-download must be cancelled, not merely unmonitored,
// so the active download and import stop.
func TestCancelWantedCancelsAttemptingIntent(t *testing.T) {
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
	}); err != nil {
		t.Fatal(err)
	}

	intent, err := svc.lifecycle.ensureEpisodeIntent(show, Episode{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: intent.ID,
		To:       fulfillment.IntentSearching.State(),
		Reason:   fulfillment.ReasonSearchTriggered,
		Actor:    fulfillment.ActorSystem,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: intent.ID,
		To:       fulfillment.IntentAttempting.State(),
		Reason:   fulfillment.ReasonCandidateSelected,
		Actor:    fulfillment.ActorSystem,
	}); err != nil {
		t.Fatal(err)
	}

	// Unmonitor the season so the episode leaves the wanted set even under
	// MonitoringModeAll (season-unmonitored forces want=false).
	seasons, err := svc.Repo().Seasons(show.ID)
	if err != nil || len(seasons) == 0 {
		t.Fatalf("seasons: %d %v", len(seasons), err)
	}
	if err := svc.Repo().SetSeasonMonitored(seasons[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if err := svc.lifecycle.ReconcileWanted(show.ID); err != nil {
		t.Fatal(err)
	}

	got, err := svc.lifecycle.engine.GetIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != fulfillment.IntentCancelled {
		t.Fatalf("attempting episode intent after leaving wanted set = %s, want %s", got.State, fulfillment.IntentCancelled)
	}
	if !got.Monitored {
		t.Fatalf("attempting episode intent must stay monitored so it can return to the wanted set later; got unmonitored")
	}
}
