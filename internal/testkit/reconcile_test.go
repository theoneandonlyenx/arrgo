package testkit

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

func TestDownloaderReconciliationRestartRetainsWorkAndAvoidsDuplicateTorrent(t *testing.T) {
	app := NewApp(t, "test-api-key")
	attempt := seedQueuedReconciliationAttempt(t, app, "tmdb:reconcile-restart", "reconcile-restart")
	app.QBit.AddTorrent(attempt.DownloaderHash, "Before.Restart", "/downloads", "movies")

	before := reconciliationWork(t, app)
	app.Restart(t)
	after := reconciliationWork(t, app)
	if after.ID != before.ID {
		t.Fatalf("reconciliation work changed across restart: got %d, want %d", after.ID, before.ID)
	}

	processReconciliation(t, app)
	got, err := fulfillment.NewRepository(app.DB.DB).GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get attempt after reconciliation: %v", err)
	}
	if got.State != fulfillment.AttemptActive {
		t.Fatalf("attempt state = %q, want active", got.State)
	}
	if torrents := app.QBit.Torrents(); len(torrents) != 1 || torrents[0].Hash != attempt.DownloaderHash {
		t.Fatalf("reconciliation must not duplicate the remote torrent: %+v", torrents)
	}
}

func TestDownloaderReconciliationOutageDegradesThenRecovers(t *testing.T) {
	app := NewApp(t, "test-api-key")
	attempt := seedQueuedReconciliationAttempt(t, app, "tmdb:reconcile-outage", "reconcile-outage")
	app.QBit.AddTorrent(attempt.DownloaderHash, "Outage.Movie", "/downloads", "movies")
	app.QBit.SetListErr(errors.New("qBittorrent offline"))

	processReconciliation(t, app)
	health, err := app.Reconciler.DownloaderHealth()
	if err != nil {
		t.Fatalf("read degraded health: %v", err)
	}
	if health.State != "degraded" || health.Reason != "unavailable" {
		t.Fatalf("health = %#v, want degraded unavailable", health)
	}
	got, err := fulfillment.NewRepository(app.DB.DB).GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get attempt during outage: %v", err)
	}
	if got.State != fulfillment.AttemptQueued {
		t.Fatalf("outage changed attempt state to %q, want queued", got.State)
	}

	app.QBit.SetListErr(nil)
	app.Clock.Advance(time.Minute)
	processReconciliation(t, app)
	health, err = app.Reconciler.DownloaderHealth()
	if err != nil {
		t.Fatalf("read recovered health: %v", err)
	}
	if health.State != "healthy" || health.Reason != "" {
		t.Fatalf("health = %#v, want healthy", health)
	}
}

func TestDownloaderReconciliationExternalDeletionFailsWithoutFulfillment(t *testing.T) {
	app := NewApp(t, "test-api-key")
	attempt := seedQueuedReconciliationAttempt(t, app, "tmdb:reconcile-deleted", "reconcile-deleted")

	processReconciliation(t, app)
	repo := fulfillment.NewRepository(app.DB.DB)
	got, err := repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("get attempt: %v", err)
	}
	if got.State != fulfillment.AttemptFailed || got.Reason != fulfillment.ReasonAttemptFailedMissing {
		t.Fatalf("attempt = %#v, want failed missing", got)
	}
	intent, err := repo.GetIntent(attempt.IntentID)
	if err != nil {
		t.Fatalf("get intent: %v", err)
	}
	if intent.State == fulfillment.IntentFulfilled {
		t.Fatal("a missing downloader torrent must never fulfill the intent")
	}
}

func TestDownloaderReconciliationTracksExternalRenameByHash(t *testing.T) {
	app := NewApp(t, "test-api-key")
	attempt := seedQueuedReconciliationAttempt(t, app, "tmdb:reconcile-rename", "reconcile-rename")
	app.QBit.AddTorrent(attempt.DownloaderHash, "Original.Name", "/downloads", "movies")
	app.QBit.RenameTorrent(attempt.DownloaderHash, "Renamed.By.Operator")

	processReconciliation(t, app)
	observation, err := fulfillment.NewRepository(app.DB.DB).GetAttemptObservation(attempt.ID)
	if err != nil {
		t.Fatalf("get observation: %v", err)
	}
	if observation.Torrent.Hash != attempt.DownloaderHash || observation.Torrent.Name != "Renamed.By.Operator" {
		t.Fatalf("observation = %#v, want tracked hash and renamed snapshot", observation.Torrent)
	}
}

func TestDownloaderReconciliationReportsOwnedOrphanWithoutRemovingIt(t *testing.T) {
	app := NewApp(t, "test-api-key")
	app.QBit.AddTorrent("orphan-hash", "Owned.Orphan", "/downloads", "movies")
	app.QBit.SetTags("orphan-hash", []string{"arrgo", "manual"})

	processReconciliation(t, app)
	health, err := app.Reconciler.DownloaderHealth()
	if err != nil {
		t.Fatalf("read health: %v", err)
	}
	if len(health.OrphanHashes) != 1 || health.OrphanHashes[0] != "orphan-hash" {
		t.Fatalf("orphan hashes = %v, want [orphan-hash]", health.OrphanHashes)
	}
	if torrents := app.QBit.Torrents(); len(torrents) != 1 || torrents[0].Hash != "orphan-hash" {
		t.Fatalf("reconciliation must report, not remove, an owned orphan: %+v", torrents)
	}
}

func TestDownloaderReconciliationDegradesOnUnauthorizedPoll(t *testing.T) {
	app := NewApp(t, "test-api-key")
	app.QBit.RejectInfoOnce()

	processReconciliation(t, app)
	health, err := app.Reconciler.DownloaderHealth()
	if err != nil {
		t.Fatalf("read health: %v", err)
	}
	if health.State != "degraded" || health.Reason != string(downloader.ErrKindUnauthorized) {
		t.Fatalf("health = %#v, want degraded unauthorized after rejected API key", health)
	}
}

func seedQueuedReconciliationAttempt(t *testing.T, app *App, externalKey, hash string) *fulfillment.DownloadAttempt {
	t.Helper()
	intent, created, err := app.Fulfillment.CreateIntent(fulfillment.CreateIntentCommand{
		MediaType: fulfillment.MediaTypeMovie, ExternalKey: externalKey, Title: "Reconciliation Test", Year: 2026,
		Monitored: true, QualityProfileID: 1, RootFolderPath: "/media", Actor: fulfillment.ActorSystem,
	})
	if err != nil || !created {
		t.Fatalf("create intent: intent=%#v created=%t err=%v", intent, created, err)
	}
	if _, err := app.Fulfillment.CreateSearchRun(fulfillment.CreateSearchRunCommand{
		IntentID: intent.ID, Trigger: fulfillment.TriggerAuto, Query: "reconciliation", Indexers: []string{"test"}, Actor: fulfillment.ActorSystem,
	}); err != nil {
		t.Fatalf("create search run: %v", err)
	}
	attempt, err := app.Fulfillment.CreateAttempt(fulfillment.CreateAttemptCommand{
		IntentID: intent.ID, InfoHash: hash, SavePath: "/downloads", IntentReason: fulfillment.ReasonCandidateSelected, Actor: fulfillment.ActorSystem,
	})
	if err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	if _, _, err := app.Fulfillment.ApplyAttemptTransition(fulfillment.TransitionCommand{
		EntityID: attempt.ID, To: fulfillment.AttemptQueued.State(), Reason: fulfillment.ReasonAttemptAddSucceeded, Actor: fulfillment.ActorSystem,
	}); err != nil {
		t.Fatalf("queue attempt: %v", err)
	}
	repo := fulfillment.NewRepository(app.DB.DB)
	attempt, err = repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("reload queued attempt: %v", err)
	}
	attempt.DownloaderHash = hash
	if err := repo.UpdateAttempt(attempt); err != nil {
		t.Fatalf("set downloader hash: %v", err)
	}
	return attempt
}

func processReconciliation(t *testing.T, app *App) {
	t.Helper()
	processed, err := app.Work.ProcessDue(context.Background())
	if err != nil {
		t.Fatalf("process reconciliation work: %v", err)
	}
	if processed != 1 {
		t.Fatalf("processed work = %d, want 1", processed)
	}
}

func reconciliationWork(t *testing.T, app *App) *fulfillment.WorkItem {
	t.Helper()
	items, err := fulfillment.NewRepository(app.DB.DB).ListWorkItems()
	if err != nil {
		t.Fatalf("list work: %v", err)
	}
	for _, item := range items {
		if item.Kind == fulfillment.WorkKindDownloaderReconcile && item.IntentID == fulfillment.SystemWorkIntentID {
			return item
		}
	}
	t.Fatal("downloader reconciliation work not found")
	return nil
}
