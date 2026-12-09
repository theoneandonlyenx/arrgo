package movies

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// A Radarr delete with deleteFiles while the downloader is down leaves the
// removal pending; a re-request of the movie must make its retry stand down
// instead of fencing the new request's imports and deleting its download.
func TestRemovalRetryStandsDownAfterMovieIsRequestedAgain(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 9, 18, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, nil,
		newLifecycleTMDb(t, "Released", "Colony", "2026-01-02", http.StatusOK), nil, nil, nil, nil)
	scheduler, _ := configureLifecycle(t, svc, svc.repo, clock)
	movie := &Movie{TmdbID: 42, Title: "Colony", Year: 2026, Monitored: true, QualityProfileID: 2, RootFolderPath: "/movies"}
	if err := svc.Add(movie, true); err != nil {
		t.Fatal(err)
	}
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	op, err := svc.RemovalPreview(movie.ID, RemovalOptions{CancelFulfillment: true, Unmonitor: true, DeletePartialData: true, DeleteLibraryFile: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err := svc.ExecuteRemoval(context.Background(), op.ID, op.ConfirmationToken)
	if err != nil || result.State != "pending_remote" {
		t.Fatalf("first execution = %#v, %v; want pending_remote without a downloader", result, err)
	}
	repo := svc.lifecycle.fulfillmentRepo

	tru := true
	if _, err := svc.UpdateCompat(movie.ID, &tru, 0); err != nil {
		t.Fatal(err)
	}
	newAttempt := &fulfillment.DownloadAttempt{IntentID: movie.FulfillmentIntentID, AttemptNumber: 2, State: fulfillment.AttemptActive, DownloaderHash: "new-request", PolicyVersion: 1}
	if err := repo.CreateAttempt(newAttempt); err != nil {
		t.Fatal(err)
	}
	dl := &MockDownloader{Torrents: []downloader.Torrent{{Hash: "new-request", ContentPath: "/downloads/new-request"}}}
	svc.removal.client = dl

	clock.now = clock.now.Add(48 * time.Hour)
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fenced, err := repo.IsImportFenced(movie.FulfillmentIntentID); err != nil || fenced {
		t.Fatalf("retry fenced the re-requested movie: %v, %v", fenced, err)
	}
	if len(dl.Deletions) != 0 {
		t.Fatalf("retry deleted the new request's download: %#v", dl.Deletions)
	}
	intent, err := repo.GetIntent(movie.FulfillmentIntentID)
	if err != nil || intent.State == fulfillment.IntentCancelled {
		t.Fatalf("intent = %#v, %v; want the re-request left open", intent, err)
	}
	final, err := svc.removal.operation(op.ID)
	if err != nil || final.State != "superseded" {
		t.Fatalf("operation = %#v, %v; want superseded", final, err)
	}
	if again, err := svc.ExecuteRemoval(context.Background(), op.ID, op.ConfirmationToken); err != nil || again.State != "superseded" || len(dl.Deletions) != 0 {
		t.Fatalf("replay = %#v, %v, deletions %#v", again, err, dl.Deletions)
	}
}

// Re-monitoring a movie after a removal that only unmonitored it and dropped
// partial data must stop the retry too: no fence marks that removal.
func TestRemovalRetryStandsDownAfterMovieIsMonitoredAgain(t *testing.T) {
	service, movieRepo, fulfillRepo, movie := setupRemoval(t)
	attempt := &fulfillment.DownloadAttempt{IntentID: movie.FulfillmentIntentID, AttemptNumber: 1, State: fulfillment.AttemptActive, DownloaderHash: "hash", PolicyVersion: 1}
	if err := fulfillRepo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	dl := &MockDownloader{Torrents: []downloader.Torrent{{Hash: "hash", ContentPath: "/downloads/hash"}}}
	service.client = nil
	op, err := service.Preview(movie.ID, RemovalOptions{Unmonitor: true, DeletePartialData: true})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken); err != nil || result.State != "pending_remote" {
		t.Fatalf("first execution = %#v, %v", result, err)
	}
	current, err := movieRepo.Get(movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	current.Monitored = true
	if err := movieRepo.Update(current); err != nil {
		t.Fatal(err)
	}
	service.client = dl
	result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken)
	if err != nil || result.State != "superseded" || len(dl.Deletions) != 0 {
		t.Fatalf("retry = %#v, %v, deletions %#v; want superseded with nothing deleted", result, err, dl.Deletions)
	}
}

// A retry removes only the downloads that existed when the removal was
// previewed, never one grabbed afterwards.
func TestRemovalRetryOnlyTouchesAttemptsCapturedAtPreview(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	old := &fulfillment.DownloadAttempt{IntentID: movie.FulfillmentIntentID, AttemptNumber: 1, State: fulfillment.AttemptActive, DownloaderHash: "old", PolicyVersion: 1}
	if err := fulfillRepo.CreateAttempt(old); err != nil {
		t.Fatal(err)
	}
	dl := &MockDownloader{Torrents: []downloader.Torrent{{Hash: "old", ContentPath: "/downloads/old"}, {Hash: "later", ContentPath: "/downloads/later"}}}
	service.client = nil
	op, err := service.Preview(movie.ID, RemovalOptions{DeletePartialData: true})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken); err != nil || result.State != "pending_remote" {
		t.Fatalf("first execution = %#v, %v", result, err)
	}
	later := service.clock.Now().Add(time.Hour)
	grabbed := &fulfillment.DownloadAttempt{IntentID: movie.FulfillmentIntentID, AttemptNumber: 2, State: fulfillment.AttemptActive, DownloaderHash: "later", PolicyVersion: 1}
	if err := fulfillRepo.CreateAttempt(grabbed); err != nil {
		t.Fatal(err)
	}
	if err := fulfillRepo.AppendTransition(&fulfillment.Transition{EntityType: fulfillment.EntityAttempt, EntityID: grabbed.ID, ToState: string(fulfillment.AttemptPending), Reason: fulfillment.ReasonAttemptCreated, Actor: fulfillment.ActorSystem, CreatedAt: later}); err != nil {
		t.Fatal(err)
	}
	service.client = dl
	result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken)
	if err != nil || result.State != "completed" {
		t.Fatalf("retry = %#v, %v", result, err)
	}
	if len(dl.Deletions) != 1 || dl.Deletions[0].Hash != "old" {
		t.Fatalf("deletions = %#v, want only the download captured at preview", dl.Deletions)
	}
}

// The retry work is named after Seerr but also waits for the downloader; its
// error must say which one it is waiting for.
func TestRemovalRetryErrorNamesTheDownloaderNotSeerr(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	clock := &lifecycleClock{now: service.clock.Now()}
	service.clock = clock
	scheduler := fulfillment.NewScheduler(fulfillRepo, clock)
	service.ConfigureExternalRequestCancellation(scheduler, nil)
	service.client = nil
	op, err := service.Preview(movie.ID, RemovalOptions{DeletePartialData: true})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken); err != nil || result.State != "pending_remote" {
		t.Fatalf("first execution = %#v, %v", result, err)
	}
	var item *fulfillment.WorkItem
	for range 10 {
		clock.now = clock.now.Add(48 * time.Hour)
		if _, err := scheduler.ProcessDue(context.Background()); err != nil {
			t.Fatal(err)
		}
		items, err := fulfillRepo.ListWorkItems()
		if err != nil || len(items) != 1 {
			t.Fatalf("work items = %#v, %v", items, err)
		}
		if item = items[0]; item.State == fulfillment.WorkFailed {
			break
		}
	}
	if item.State != fulfillment.WorkFailed || !strings.Contains(item.LastError, "downloader") || strings.Contains(item.LastError, "Seerr") {
		t.Fatalf("work item = %s %q, want a failure that names the downloader", item.State, item.LastError)
	}
}
