package shows

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// A show's frontier must contain only its own active intents: an unmonitored show sharing SxxEyy
// coordinates must not be reprioritized by another show's reconcile.
func TestSchedulingReconcilerIsolatesShowsWithIdenticalCoordinates(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	// Monitored show A with two wanted episodes (S1E1, S1E2).
	created, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll})
	if err != nil || !created {
		t.Fatalf("add show: %v created=%v", err, created)
	}

	// Drive both of A's episode intents to searching + attempts with hashes.
	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	var epIntents []*fulfillment.Intent
	for _, in := range intents {
		if in.MediaType == fulfillment.MediaTypeEpisode {
			epIntents = append(epIntents, in)
		}
	}
	if len(epIntents) < 2 {
		t.Fatalf("expected >=2 episode intents for show A, got %d", len(epIntents))
	}
	for i, in := range epIntents {
		if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
			EntityID: in.ID, To: fulfillment.IntentSearching.State(),
			Reason: fulfillment.ReasonSearchTriggered, Actor: fulfillment.ActorSystem,
			IdempotencyKey: fmt.Sprintf("search-a-%d", i),
		}); err != nil {
			t.Fatalf("transition to searching %d: %v", i, err)
		}
		if _, err := svc.lifecycle.engine.CreateAttempt(fulfillment.CreateAttemptCommand{
			IntentID: in.ID, InfoHash: "hash-a" + string(rune('a'+i)), SavePath: "/shows",
			IntentReason: fulfillment.ReasonCandidateSelected, Actor: fulfillment.ActorSystem,
		}); err != nil {
			t.Fatalf("create attempt %d: %v", i, err)
		}
	}

	// Unmonitored show B whose torrent uses the SAME coordinates as show A.
	b := &Show{TmdbID: 200, Monitored: false, QualityProfileID: 1, RootFolderPath: "/shows"}
	if err := svc.Repo().Create(b); err != nil {
		t.Fatal(err)
	}
	bIntent, _, err := svc.lifecycle.engine.CreateIntent(fulfillment.CreateIntentCommand{
		MediaType:        fulfillment.MediaTypeEpisode,
		ExternalKey:      "tmdb:200:s1e1",
		Title:            "Show B S01E01",
		Year:             2026,
		Monitored:        true,
		QualityProfileID: 1,
		RootFolderPath:   "/shows",
		Actor:            fulfillment.ActorSystem,
		IdempotencyKey:   "isolation-b",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: bIntent.ID, To: fulfillment.IntentSearching.State(),
		Reason: fulfillment.ReasonSearchTriggered, Actor: fulfillment.ActorSystem,
		IdempotencyKey: "search-b",
	}); err != nil {
		t.Fatalf("transition show B intent to searching: %v", err)
	}
	if _, err := svc.lifecycle.engine.CreateAttempt(fulfillment.CreateAttemptCommand{
		IntentID: bIntent.ID, InfoHash: "hash-b", SavePath: "/shows",
		IntentReason: fulfillment.ReasonCandidateSelected, Actor: fulfillment.ActorSystem,
	}); err != nil {
		t.Fatalf("create show B attempt: %v", err)
	}

	var caps downloader.Capabilities
	caps.Add(downloader.CapabilitySetQueuePriority)
	client := &stubClient{caps: caps}
	reconciler, err := NewSchedulingReconciler(svc.lifecycle, client, clock, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := reconciler.reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	if len(client.queue) != 2 {
		t.Fatalf("queue assignments = %+v, want exactly show A's 2 torrents", client.queue)
	}
	for hash := range client.queue {
		if hash == "hash-b" {
			t.Fatalf("show B's torrent was reprioritized by show A's reconcile: %+v", client.queue)
		}
	}
}
