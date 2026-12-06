package fulfillment

import (
	"context"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

// An active attempt whose intent is cancelled must have its torrent removed and
// the attempt cancelled, not left reconciling toward import.
func TestDownloaderReconcilerCancelsCancelledIntentAttempt(t *testing.T) {
	client := &fakeReconcileClient{name: "test", torrents: []downloader.Torrent{
		{Hash: "abc123", State: downloader.StateDownloading},
	}}
	repo, engine, _, reconciler := newReconcileFixture(t, client)
	attempt := seedQueuedReconcileAttempt(t, engine, "cancel-intent", "abc123", "/downloads")

	// Cancel the owning intent, as the shows cancelUnwantedIntents path does.
	if _, _, err := engine.ApplyIntentTransition(TransitionCommand{
		EntityID: attempt.IntentID, To: IntentCancelled.State(), Reason: ReasonCancelledByUser, Actor: ActorSystem,
	}); err != nil {
		t.Fatalf("cancel intent: %v", err)
	}

	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	got, err := repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get attempt: %v", err)
	}
	if got.State != AttemptCancelled {
		t.Fatalf("attempt = %s, want %s", got.State, AttemptCancelled)
	}
	if list, controls := client.calls(); list != 1 || controls < 1 {
		t.Fatalf("list/control calls = %d/%d, want 1/>=1 (torrent removed)", list, controls)
	}
}

// With the torrent already gone, the attempt is still cancelled and no remote
// control call is made.
func TestDownloaderReconcilerCancelsCancelledIntentAttemptNoTorrent(t *testing.T) {
	client := &fakeReconcileClient{name: "test"}
	repo, engine, _, reconciler := newReconcileFixture(t, client)
	attempt := seedQueuedReconcileAttempt(t, engine, "cancel-intent-gone", "abc123", "/downloads")

	if _, _, err := engine.ApplyIntentTransition(TransitionCommand{
		EntityID: attempt.IntentID, To: IntentCancelled.State(), Reason: ReasonCancelledByUser, Actor: ActorSystem,
	}); err != nil {
		t.Fatalf("cancel intent: %v", err)
	}

	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	got, err := repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get attempt: %v", err)
	}
	if got.State != AttemptCancelled {
		t.Fatalf("attempt = %s, want %s", got.State, AttemptCancelled)
	}
	if _, controls := client.calls(); controls != 0 {
		t.Fatalf("control calls = %d, want 0 (no torrent to remove)", controls)
	}
}
