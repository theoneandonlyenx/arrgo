package shows

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

func TestSchedulingReconcilerAppliesFrontierPriorities(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	created, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll})
	if err != nil || !created {
		t.Fatalf("add show: %v created=%v", err, created)
	}

	// Active attempts give both episode intents a hash.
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
		t.Fatalf("expected >=2 episode intents, got %d", len(epIntents))
	}
	for i, in := range epIntents {
		if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
			EntityID: in.ID, To: fulfillment.IntentSearching.State(),
			Reason: fulfillment.ReasonSearchTriggered, Actor: fulfillment.ActorSystem,
			IdempotencyKey: fmt.Sprintf("search-%d", i),
		}); err != nil {
			t.Fatalf("transition to searching %d: %v", i, err)
		}
		_, err := svc.lifecycle.engine.CreateAttempt(fulfillment.CreateAttemptCommand{
			IntentID: in.ID, InfoHash: "hash" + string(rune('a'+i)), SavePath: "/shows",
			IntentReason: fulfillment.ReasonCandidateSelected, Actor: fulfillment.ActorSystem,
		})
		if err != nil {
			t.Fatalf("create attempt %d: %v", i, err)
		}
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

	// Both move to the top of the queue, the later episode first, so S1E1 ends up ahead of S1E2.
	if !slices.Equal(client.calls, []string{"hashb:top", "hasha:top"}) {
		t.Fatalf("queue calls = %v, want hashb then hasha moved to the top", client.calls)
	}
}

// A pack attempt covers S1E2 (already fulfilled from an earlier individual download) and S1E1 (still
// wanted). Reconcile must give the wanted file Maximum and skip the fulfilled sibling's file.
func TestSchedulingReconcilerAppliesPackFilePriorities(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	created, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll})
	if err != nil || !created {
		t.Fatalf("add show: %v created=%v", err, created)
	}

	intents, err := svc.lifecycle.engine.ListIntents()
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

	// S1E2 is already fulfilled from an earlier individual download.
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
			EntityID: s1e2.ID, To: step.to, Reason: step.reason, Actor: fulfillment.ActorSystem,
			IdempotencyKey: fmt.Sprintf("fulfil-s1e2-%d", i),
		}); err != nil {
			t.Fatalf("transition s1e2 step %d to %s: %v", i, step.to, err)
		}
	}

	// S1E1 is searching, and the season pack grabbed for it also contains the S1E2 file already held.
	if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: s1e1.ID, To: fulfillment.IntentSearching.State(),
		Reason: fulfillment.ReasonSearchTriggered, Actor: fulfillment.ActorSystem,
		IdempotencyKey: "search-s1e1",
	}); err != nil {
		t.Fatalf("transition s1e1 to searching: %v", err)
	}
	if _, err := svc.lifecycle.engine.CreateAttempt(fulfillment.CreateAttemptCommand{
		IntentID: s1e1.ID, InfoHash: "pack1", SavePath: "/shows",
		IntentReason: fulfillment.ReasonCandidateSelected, Actor: fulfillment.ActorSystem,
	}); err != nil {
		t.Fatalf("create attempt for s1e1: %v", err)
	}

	var caps downloader.Capabilities
	caps.Add(downloader.CapabilitySetQueuePriority)
	caps.Add(downloader.CapabilitySetFilePriority)
	client := &stubClient{
		caps: caps,
		files: map[string][]downloader.FileInfo{
			"pack1": {
				{Index: 0, Name: "Blue.Lock.S01E02.MULTi.1080p.BluRay.x265-KAF.mkv"},
				{Index: 1, Name: "Blue.Lock.S01E01.MULTi.1080p.BluRay.x265-KAF.mkv"},
			},
		},
	}
	reconciler, err := NewSchedulingReconciler(svc.lifecycle, client, clock, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := reconciler.reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	packPriorities := client.filePriority["pack1"]
	if len(packPriorities) != 2 {
		t.Fatalf("pack1 file priorities = %+v, want 2 entries", packPriorities)
	}
	if got := packPriorities[0]; got != downloader.FilePrioritySkip {
		t.Errorf("already-fulfilled S1E2 file priority = %v, want Skip", got)
	}
	if got := packPriorities[1]; got != downloader.FilePriorityMaximum {
		t.Errorf("wanted S1E1 file priority = %v, want Maximum", got)
	}
}

func TestSchedulingReconcilerDegradesWithoutCapability(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	client := &stubClient{} // no capabilities
	reconciler, err := NewSchedulingReconciler(svc.lifecycle, client, clock, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := reconciler.reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile without capability must not error: %v", err)
	}
	if client.queue != nil {
		t.Fatalf("queue mutated without capability: %+v", client.queue)
	}
}
