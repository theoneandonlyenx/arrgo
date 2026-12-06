package movies

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

type fakeTMDbMovie struct {
	mu      sync.Mutex
	details tmdb.MovieDetails
	calls   int
}

func (f *fakeTMDbMovie) set(change func(*tmdb.MovieDetails)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(&f.details)
}

func (f *fakeTMDbMovie) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func newAvailabilityTMDb(t *testing.T, details tmdb.MovieDetails) (*tmdb.Client, *fakeTMDbMovie) {
	t.Helper()
	fake := &fakeTMDbMovie{details: details}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.calls++
		_ = json.NewEncoder(w).Encode(fake.details)
	}))
	t.Cleanup(server.Close)
	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)
	return client, fake
}

// releases builds TMDb release_dates from release type to YYYY-MM-DD.
func releases(byType map[int]string) tmdb.MovieReleaseDates {
	country := tmdb.CountryReleaseDates{Country: "US"}
	for typ, date := range byType {
		country.ReleaseDates = append(country.ReleaseDates, tmdb.ReleaseDate{Type: typ, ReleaseDate: date + "T00:00:00.000Z"})
	}
	return tmdb.MovieReleaseDates{Results: []tmdb.CountryReleaseDates{country}}
}

func TestSearchableFrom(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 9, d, 0, 0, 0, 0, time.UTC) }
	const delay = 2 * 24 * time.Hour
	cases := []struct {
		name      string
		movie     Movie
		delay     time.Duration
		want      time.Time
		wantKnown bool
	}{
		{"announced ignores dates and delay", Movie{MinimumAvailability: AvailabilityAnnounced, DigitalReleaseAt: day(20)}, delay, time.Time{}, true},
		{"announced without data", Movie{MinimumAvailability: AvailabilityAnnounced}, 0, time.Time{}, true},
		{"inCinemas uses cinema date plus delay", Movie{MinimumAvailability: AvailabilityInCinemas, InCinemasAt: day(5), ReleaseAt: day(1)}, delay, day(7), true},
		{"inCinemas falls back to release date", Movie{MinimumAvailability: AvailabilityInCinemas, ReleaseAt: day(1)}, 0, day(1), true},
		{"inCinemas without date but released", Movie{MinimumAvailability: AvailabilityInCinemas, IsAvailable: true}, delay, time.Time{}, true},
		{"inCinemas without date unknown", Movie{MinimumAvailability: AvailabilityInCinemas}, 0, time.Time{}, false},
		{"released uses earliest home release", Movie{MinimumAvailability: AvailabilityReleased, InCinemasAt: day(1), DigitalReleaseAt: day(20), PhysicalReleaseAt: day(15)}, delay, day(17), true},
		{"released digital only", Movie{MinimumAvailability: AvailabilityReleased, DigitalReleaseAt: day(20)}, 0, day(20), true},
		{"released assumes 90 days after cinemas", Movie{MinimumAvailability: AvailabilityReleased, InCinemasAt: day(1)}, delay, day(1).Add(92 * 24 * time.Hour), true},
		{"released without dates but TMDb released", Movie{MinimumAvailability: AvailabilityReleased, IsAvailable: true}, delay, time.Time{}, true},
		{"released without dates unknown", Movie{MinimumAvailability: AvailabilityReleased}, 0, time.Time{}, false},
		{"empty value behaves as released", Movie{DigitalReleaseAt: day(20)}, 0, day(20), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, known := SearchableFrom(&tc.movie, tc.delay)
			if !got.Equal(tc.want) || known != tc.wantKnown {
				t.Fatalf("SearchableFrom = %v, %v; want %v, %v", got, known, tc.want, tc.wantKnown)
			}
		})
	}
}

func TestNormalizeMinimumAvailability(t *testing.T) {
	for in, want := range map[string]string{"announced": "announced", "tba": "announced", "inCinemas": "inCinemas", "released": "released", "preDB": "released", "": "released", "bogus": "released"} {
		if got := NormalizeMinimumAvailability(in); got != want {
			t.Errorf("NormalizeMinimumAvailability(%q) = %q, want %q", in, got, want)
		}
	}
}

func lifecycleWorkRunAt(t *testing.T, svc *Service, movie *Movie) time.Time {
	t.Helper()
	items, err := svc.lifecycle.fulfillmentRepo.ListWorkItems()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Kind == workKindMovieLifecycle && item.IntentID == movie.FulfillmentIntentID {
			return item.RunAt
		}
	}
	t.Fatalf("no lifecycle work for movie %d", movie.ID)
	return time.Time{}
}

func processDue(t *testing.T, scheduler *fulfillment.Scheduler) {
	t.Helper()
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestLifecycleWaitsForDigitalReleaseAndDelay(t *testing.T) {
	digital := time.Date(2026, 9, 10, 0, 0, 0, 0, time.UTC)
	t.Run("no delay", func(t *testing.T) {
		db := newTestDB(t)
		defer db.Close()
		clock := &lifecycleClock{now: time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)}
		client, _ := newAvailabilityTMDb(t, tmdb.MovieDetails{ID: 42, Title: "Digital", Status: "Released", ReleaseDate: "2026-08-01", ReleaseDates: releases(map[int]string{3: "2026-08-01", 4: "2026-09-10"})})
		svc := NewService(db, &config.Config{}, nil, client, nil, nil, nil, nil)
		scheduler, search := configureLifecycle(t, svc, svc.repo, clock)
		movie := &Movie{TmdbID: 42, Monitored: true}
		if err := svc.Add(movie, true); err != nil {
			t.Fatal(err)
		}
		if movie.MinimumAvailability != AvailabilityReleased || !movie.DigitalReleaseAt.Equal(digital) {
			t.Fatalf("new movie availability = %q, digital %v", movie.MinimumAvailability, movie.DigitalReleaseAt)
		}
		if got := lifecycleWorkRunAt(t, svc, movie); !got.Equal(digital) {
			t.Fatalf("work run at %v, want %v", got, digital)
		}
		projected, err := svc.Get(movie.ID)
		if err != nil || projected.SearchStartsAt == nil || !projected.SearchStartsAt.Equal(digital) || projected.AwaitingReleaseDate {
			t.Fatalf("projection = %#v, %v", projected, err)
		}
		processDue(t, scheduler)
		clock.now = digital.Add(-time.Hour)
		processDue(t, scheduler)
		if search.count() != 0 {
			t.Fatal("searched before the digital release")
		}
		clock.now = digital
		processDue(t, scheduler)
		if search.count() != 1 {
			t.Fatalf("search calls after digital release = %d, want 1", search.count())
		}
	})

	t.Run("delay and shorter delay reschedules", func(t *testing.T) {
		db := newTestDB(t)
		defer db.Close()
		clock := &lifecycleClock{now: time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)}
		client, _ := newAvailabilityTMDb(t, tmdb.MovieDetails{ID: 42, Title: "Digital", Status: "Released", ReleaseDate: "2026-08-01", ReleaseDates: releases(map[int]string{4: "2026-09-10"})})
		svc := NewService(db, &config.Config{}, nil, client, nil, nil, nil, nil)
		scheduler, search := configureLifecycle(t, svc, svc.repo, clock)
		if err := svc.SetAvailabilityDelayDays(3); err != nil {
			t.Fatal(err)
		}
		movie := &Movie{TmdbID: 42, Monitored: true}
		if err := svc.Add(movie, true); err != nil {
			t.Fatal(err)
		}
		if got := lifecycleWorkRunAt(t, svc, movie); !got.Equal(digital.Add(3 * 24 * time.Hour)) {
			t.Fatalf("work run at %v, want digital+3d", got)
		}
		if err := svc.SetAvailabilityDelayDays(1); err != nil {
			t.Fatal(err)
		}
		if got := lifecycleWorkRunAt(t, svc, movie); !got.Equal(digital.Add(24 * time.Hour)) {
			t.Fatalf("shorter delay left work at %v", got)
		}
		clock.now = digital
		processDue(t, scheduler)
		if search.count() != 0 {
			t.Fatal("searched inside the delay")
		}
		clock.now = digital.Add(24 * time.Hour)
		processDue(t, scheduler)
		if search.count() != 1 {
			t.Fatalf("search calls after delay = %d, want 1", search.count())
		}
		if err := svc.SetAvailabilityDelayDays(366); !errors.Is(err, ErrInvalidAvailability) {
			t.Fatalf("out-of-range delay error = %v", err)
		}
	})
}

func TestLifecycleUnknownAvailabilityRechecksTMDbDaily(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	start := time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)
	clock := &lifecycleClock{now: start}
	client, fake := newAvailabilityTMDb(t, tmdb.MovieDetails{ID: 42, Title: "Rumoured", Status: "Post Production"})
	svc := NewService(db, &config.Config{}, nil, client, nil, nil, nil, nil)
	scheduler, search := configureLifecycle(t, svc, svc.repo, clock)
	movie := &Movie{TmdbID: 42, Monitored: true}
	if err := svc.Add(movie, true); err != nil {
		t.Fatal(err)
	}
	if got := lifecycleWorkRunAt(t, svc, movie); !got.Equal(start.Add(24 * time.Hour)) {
		t.Fatalf("unknown availability work at %v, want +24h", got)
	}
	projected, err := svc.Get(movie.ID)
	if err != nil || !projected.AwaitingReleaseDate || projected.SearchStartsAt != nil {
		t.Fatalf("projection = %#v, %v", projected, err)
	}

	// Still unknown after a day: TMDb is asked again and the check repeats.
	calls := fake.count()
	clock.now = start.Add(24 * time.Hour)
	processDue(t, scheduler)
	if search.count() != 0 || fake.count() != calls+1 {
		t.Fatalf("searches=%d tmdb calls=%d (was %d)", search.count(), fake.count(), calls)
	}
	if got := lifecycleWorkRunAt(t, svc, movie); !got.Equal(start.Add(48 * time.Hour)) {
		t.Fatalf("re-check at %v, want +48h", got)
	}

	fake.set(func(d *tmdb.MovieDetails) {
		d.Status = "Released"
		d.ReleaseDates = releases(map[int]string{4: "2026-08-20"})
	})
	clock.now = start.Add(48 * time.Hour)
	processDue(t, scheduler)
	if search.count() != 1 {
		t.Fatalf("search calls after TMDb published a past digital date = %d, want 1", search.count())
	}
}

func TestMinimumAvailabilityIntakeAndPerMovieChange(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)}
	client, _ := newAvailabilityTMDb(t, tmdb.MovieDetails{ID: 42, Title: "Cinema", Status: "Released", ReleaseDate: "2026-08-20", ReleaseDates: releases(map[int]string{3: "2026-08-20", 4: "2026-10-01"})})
	svc := NewService(db, &config.Config{}, nil, client, nil, nil, nil, nil)
	scheduler, search := configureLifecycle(t, svc, svc.repo, clock)
	movie := &Movie{TmdbID: 42, Monitored: true, MinimumAvailability: AvailabilityReleased}
	if err := svc.Add(movie, true); err != nil {
		t.Fatal(err)
	}
	// A repeated request must not override the stored choice.
	if err := svc.RefreshIntake(&Movie{TmdbID: 42, MinimumAvailability: AvailabilityAnnounced}); err != nil {
		t.Fatal(err)
	}
	if stored, _ := svc.repo.Get(movie.ID); stored.MinimumAvailability != AvailabilityReleased {
		t.Fatalf("intake overwrote minimum availability: %q", stored.MinimumAvailability)
	}

	if _, err := svc.SetMinimumAvailability(movie.ID, "tba"); !errors.Is(err, ErrInvalidAvailability) {
		t.Fatalf("invalid value error = %v", err)
	}
	if got, err := svc.SetMinimumAvailability(9999, AvailabilityInCinemas); got != nil || err != nil {
		t.Fatalf("unknown movie = %#v, %v", got, err)
	}
	updated, err := svc.SetMinimumAvailability(movie.ID, AvailabilityInCinemas)
	if err != nil || updated.MinimumAvailability != AvailabilityInCinemas || updated.SearchStartsAt != nil {
		t.Fatalf("updated = %#v, %v", updated, err)
	}
	if got := lifecycleWorkRunAt(t, svc, movie); !got.Equal(clock.now) {
		t.Fatalf("inCinemas work at %v, want now", got)
	}
	processDue(t, scheduler)
	if search.count() != 1 {
		t.Fatalf("search calls = %d, want 1", search.count())
	}
}
