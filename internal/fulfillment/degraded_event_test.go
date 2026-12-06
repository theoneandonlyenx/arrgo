package fulfillment

import (
	"context"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

func countEvents(pub *recordingPublisher, name string) int {
	pub.mu.Lock()
	defer pub.mu.Unlock()
	n := 0
	for _, e := range pub.events {
		if e == name {
			n++
		}
	}
	return n
}

func TestDownloaderDegradedPublishedOncePerOutage(t *testing.T) {
	client := &fakeReconcileClient{name: "test", err: &downloader.Error{Kind: downloader.ErrKindUnavailable, Op: "list", Msg: "offline"}}
	repo, engine, clock, _ := newEngineFixture(t)
	pub := &recordingPublisher{}
	engine.events = pub
	reconciler, err := NewDownloaderReconciler(repo, engine, client, clock, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	seedQueuedReconcileAttempt(t, engine, "degraded-once", "abc123", "/downloads")
	for i := 0; i < 3; i++ {
		_ = reconciler.Reconcile(context.Background())
		clock.Advance(time.Minute)
	}
	if n := countEvents(pub, EventDownloaderDegraded); n != 1 {
		t.Fatalf("degraded events during one outage = %d, want 1", n)
	}
	client.mu.Lock()
	client.err = nil
	client.mu.Unlock()
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	client.mu.Lock()
	client.err = &downloader.Error{Kind: downloader.ErrKindUnavailable, Op: "list", Msg: "offline"}
	client.mu.Unlock()
	_ = reconciler.Reconcile(context.Background())
	if n := countEvents(pub, EventDownloaderDegraded); n != 2 {
		t.Fatalf("degraded events after recovery and a new outage = %d, want 2", n)
	}
}
