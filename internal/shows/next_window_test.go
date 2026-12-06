package shows

import (
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
)

func TestNextWindowFollowsWatchProgressAndStartPoint(t *testing.T) {
	var episodes []Episode
	id := 1
	episodes = append(episodes, Episode{ID: 100, SeasonNumber: 0, EpisodeNumber: 1})
	for ep := 1; ep <= 20; ep++ {
		episodes = append(episodes, Episode{ID: id, SeasonNumber: 1, EpisodeNumber: ep})
		id++
	}
	ten := 10
	show := &Show{MonitoringMode: MonitoringModeNext, NextCount: &ten}

	got := NextWindow(show, episodes, nil)
	if len(got) != 10 || !got[1] || !got[10] || got[11] || got[100] {
		t.Fatalf("first ten from the start = %v", got)
	}
	got = NextWindow(show, episodes, &EpisodeRef{Season: 1, Episode: 15})
	if len(got) != 5 || !got[16] || !got[20] || got[15] {
		t.Fatalf("after watching E15 = %v, want E16..E20", got)
	}
	season, episode := 1, 5
	show.StartFromSeason, show.StartFromEpisode = &season, &episode
	got = NextWindow(show, episodes, nil)
	if len(got) != 10 || got[4] || !got[5] || !got[14] {
		t.Fatalf("from S01E05 = %v", got)
	}
	show.NextCount = nil
	if got = NextWindow(show, episodes, nil); len(got) != DefaultNextCount {
		t.Fatalf("default count = %d", len(got))
	}
}

func TestPickedEpisodesSurviveTheScheduledCheck(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)
	show := &Show{TmdbID: 1396, Title: "Breaking Bad", Year: 2008, Status: "Ended", Monitored: true, MonitoringMode: MonitoringModeFuture, WatchOrder: WatchOrderStandard}
	if _, err := svc.lifecycle.Upsert(show); err != nil {
		t.Fatal(err)
	}
	if err := svc.lifecycle.ReconcileWanted(show.ID); err != nil {
		t.Fatal(err)
	}
	episodes, err := svc.repo.Episodes(show.ID)
	if err != nil {
		t.Fatal(err)
	}
	pilot := episodes[0]
	if pilot.Monitored {
		t.Fatal("future mode should not want an aired pilot")
	}
	if err := svc.SetEpisodesMonitored([]int{pilot.ID}, true); err != nil {
		t.Fatal(err)
	}
	// The scheduled check reapplies the mode; the pick must survive it.
	if err := svc.lifecycle.ReconcileWanted(show.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.repo.Get(show.ID)
	if got.MonitoringMode != MonitoringModePicked {
		t.Fatalf("mode = %q, want picked", got.MonitoringMode)
	}
	episodes, _ = svc.repo.Episodes(show.ID)
	if !episodes[0].Monitored {
		t.Fatal("picked pilot lost its monitored flag")
	}
	items, err := svc.lifecycle.scheduler.ListWorkItems()
	if err != nil {
		t.Fatal(err)
	}
	due := false
	for _, item := range items {
		due = due || (item.Kind == workKindShowLifecycle && item.IntentID == got.FulfillmentIntentID && item.State == "work.pending" && !item.RunAt.After(clock.now))
	}
	if !due {
		t.Fatal("picking an episode should schedule the show's check now")
	}
}
