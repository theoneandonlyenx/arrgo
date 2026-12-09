package movies

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

func TestReAddAfterRemovalSearchesAgain(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 9, 18, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, nil,
		newLifecycleTMDb(t, "Released", "Colony", "2026-01-02", http.StatusOK), nil, nil, nil, nil)
	scheduler, search := configureLifecycle(t, svc, svc.repo, clock)

	movie := &Movie{TmdbID: 42, Title: "Colony", Year: 2026, Monitored: true, QualityProfileID: 2, RootFolderPath: "/movies"}
	if err := svc.Add(movie, true); err != nil {
		t.Fatal(err)
	}
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	firstSearches := len(search.calls)

	removal, err := NewRemovalService(svc.repo, svc.lifecycle.engine, &MockDownloader{}, clock)
	if err != nil {
		t.Fatal(err)
	}
	op, err := removal.Preview(movie.ID, RemovalOptions{CancelFulfillment: true, Unmonitor: true, TombstoneMovie: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := removal.Execute(context.Background(), op.ID, op.ConfirmationToken); err != nil {
		t.Fatal(err)
	}

	clock.now = clock.now.Add(time.Hour)
	again := &Movie{TmdbID: 42, Title: "Colony", Year: 2026, Monitored: true, QualityProfileID: 2, RootFolderPath: "/movies"}
	if err := svc.Add(again, true); err != nil {
		t.Fatalf("re-add after removal: %v", err)
	}
	intent, err := svc.lifecycle.fulfillmentRepo.GetIntent(again.FulfillmentIntentID)
	if err != nil {
		t.Fatal(err)
	}
	if intent.State == fulfillment.IntentCancelled {
		t.Fatalf("intent stayed cancelled after re-add: %#v", intent)
	}
	if fenced, err := svc.lifecycle.fulfillmentRepo.IsImportFenced(intent.ID); err != nil || fenced {
		t.Fatalf("import fence survived re-add: %v, %v", fenced, err)
	}
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(search.calls) <= firstSearches {
		t.Fatalf("re-added movie never searched: %d searches", len(search.calls))
	}
}

// A Radarr DELETE, a re-request and a second DELETE must cancel the movie
// again; replaying the first cancellation would leave it wanted.
func TestCompatDeleteCancelsAgainAfterReRequest(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 9, 18, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, nil,
		newLifecycleTMDb(t, "Released", "Colony", "2026-01-02", http.StatusOK), nil, nil, nil, nil)
	configureLifecycle(t, svc, svc.repo, clock)
	movie := &Movie{TmdbID: 42, Title: "Colony", Year: 2026, Monitored: true, QualityProfileID: 2, RootFolderPath: "/movies"}
	if err := svc.Add(movie, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.CancelCompatibility(context.Background(), movie.ID); err != nil {
		t.Fatal(err)
	}
	tru := true
	if _, err := svc.UpdateCompat(movie.ID, &tru, 0); err != nil {
		t.Fatal(err)
	}
	repo := svc.lifecycle.fulfillmentRepo
	if intent, err := repo.GetIntent(movie.FulfillmentIntentID); err != nil || intent.State == fulfillment.IntentCancelled {
		t.Fatalf("re-request left intent %#v, %v", intent, err)
	}
	if err := svc.CancelCompatibility(context.Background(), movie.ID); err != nil {
		t.Fatal(err)
	}
	if intent, err := repo.GetIntent(movie.FulfillmentIntentID); err != nil || intent.State != fulfillment.IntentCancelled {
		t.Fatalf("second delete left intent %#v, %v; want cancelled", intent, err)
	}
}

// Seerr and Kometa re-monitor a removed movie with PUT /movie (monitored: true)
// rather than a new POST; that must search again too.
func TestReMonitorAfterRemovalSearchesAgain(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 9, 18, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, nil,
		newLifecycleTMDb(t, "Released", "Colony", "2026-01-02", http.StatusOK), nil, nil, nil, nil)
	scheduler, search := configureLifecycle(t, svc, svc.repo, clock)

	movie := &Movie{TmdbID: 42, Title: "Colony", Year: 2026, Monitored: true, QualityProfileID: 2, RootFolderPath: "/movies"}
	if err := svc.Add(movie, true); err != nil {
		t.Fatal(err)
	}
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	firstSearches := len(search.calls)

	removal, err := NewRemovalService(svc.repo, svc.lifecycle.engine, &MockDownloader{}, clock)
	if err != nil {
		t.Fatal(err)
	}
	op, err := removal.Preview(movie.ID, RemovalOptions{CancelFulfillment: true, Unmonitor: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := removal.Execute(context.Background(), op.ID, op.ConfirmationToken); err != nil {
		t.Fatal(err)
	}

	clock.now = clock.now.Add(time.Hour)
	monitored := true
	if _, err := svc.UpdateCompat(movie.ID, &monitored, 0); err != nil {
		t.Fatalf("re-monitor: %v", err)
	}
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(search.calls) <= firstSearches {
		t.Fatalf("re-monitored movie never searched: %d searches", len(search.calls))
	}
}
