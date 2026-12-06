package shows

import (
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// Deleting show 12 must not cancel show 123's intents: a bare "tmdb:12" prefix also matches
// "tmdb:123:s1e1", so only exact keys or delimiter-suffixed prefixes may match.
func TestLifecycleDeleteDoesNotCancelSiblingShow(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	// Seed show 12 and sibling show 123 directly (no TMDb inventory fetch).
	show12 := &Show{TmdbID: 12, Title: "Short", Year: 2020, Status: "Ended", Monitored: true, MonitoringMode: MonitoringModeAll, WatchOrder: WatchOrderStandard}
	if err := svc.Repo().Create(show12); err != nil {
		t.Fatal(err)
	}
	if err := svc.Repo().ReplaceInventory(show12.ID, []Season{{ShowID: show12.ID, SeasonNumber: 1, Monitored: true}}, []Episode{
		{ShowID: show12.ID, SeasonNumber: 1, EpisodeNumber: 1, Title: "A", AirDate: "2020-01-01", Monitored: true},
	}); err != nil {
		t.Fatal(err)
	}
	sibling := &Show{TmdbID: 123, Title: "Sibling", Year: 2021, Status: "Ended", Monitored: true, MonitoringMode: MonitoringModeAll, WatchOrder: WatchOrderStandard}
	if err := svc.Repo().Create(sibling); err != nil {
		t.Fatal(err)
	}
	if err := svc.Repo().ReplaceInventory(sibling.ID, []Season{{ShowID: sibling.ID, SeasonNumber: 1, Monitored: true}}, []Episode{
		{ShowID: sibling.ID, SeasonNumber: 1, EpisodeNumber: 1, Title: "B", AirDate: "2021-01-01", Monitored: true},
	}); err != nil {
		t.Fatal(err)
	}

	for _, show := range []*Show{show12, sibling} {
		ep := Episode{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 1}
		if _, err := svc.lifecycle.ensureEpisodeIntent(show, ep); err != nil {
			t.Fatalf("ensure intent for show %d: %v", show.TmdbID, err)
		}
	}

	if err := svc.Delete(show12.ID); err != nil {
		t.Fatal(err)
	}

	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	for _, intent := range intents {
		if intent.MediaType != fulfillment.MediaTypeEpisode {
			continue
		}
		if intent.ExternalKey == "tmdb:123:s1e1" && intent.State == fulfillment.IntentCancelled {
			t.Fatalf("sibling show 123 intent %q cancelled by deleting show 12", intent.ExternalKey)
		}
	}
}
