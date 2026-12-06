package testkit

import (
	"context"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

func TestMovieAvailabilityDeferralSurvivesRestart(t *testing.T) {
	app := NewApp(t, "test-api-key")
	digital := app.Clock.Now().Add(10 * 24 * time.Hour)
	// The test app has no TMDb client, so seed the dates TMDb would have given.
	movie := &movies.Movie{TmdbID: 7101, Title: "Not Yet Out", Year: 2026, Monitored: true, QualityProfileID: 1,
		MetadataStatus: "tmdb", IsAvailable: true, DigitalReleaseAt: digital, IdentitySyncedAt: app.Clock.Now()}
	if err := movies.NewRepository(app.DB).Create(movie); err != nil {
		t.Fatal(err)
	}
	if err := app.MovieSvc.Add(&movies.Movie{TmdbID: movie.TmdbID}, true); err != nil {
		t.Fatal(err)
	}
	if err := app.MovieSvc.SetAvailabilityDelayDays(2); err != nil {
		t.Fatal(err)
	}
	searchAt := digital.Add(2 * 24 * time.Hour)

	lifecycleWork := func() *fulfillment.WorkItem {
		t.Helper()
		items, err := fulfillment.NewRepository(app.DB.DB).ListWorkItems()
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if item.Kind == "movie.lifecycle" {
				return item
			}
		}
		t.Fatal("no movie lifecycle work")
		return nil
	}
	if work := lifecycleWork(); work.State != fulfillment.WorkPending || !work.RunAt.Equal(searchAt) {
		t.Fatalf("before restart: %#v", work)
	}

	app.Restart(t)
	if work := lifecycleWork(); work.State != fulfillment.WorkPending || !work.RunAt.Equal(searchAt) {
		t.Fatalf("restart changed deferred work: %#v", work)
	}
	app.Clock.Advance(searchAt.Sub(app.Clock.Now()) - time.Minute)
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if work := lifecycleWork(); work.State != fulfillment.WorkPending || work.Attempts != 0 {
		t.Fatalf("work ran before availability: %#v", work)
	}

	app.Restart(t)
	app.Clock.Advance(time.Minute)
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if work := lifecycleWork(); work.State == fulfillment.WorkPending {
		t.Fatalf("work did not run once available: %#v", work)
	}
}
