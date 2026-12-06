package testkit

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

const (
	pushHash  = "2222222222222222222222222222222222222222"
	pushHash2 = "3333333333333333333333333333333333333333"
)

func pushedMovie(title, hash string, size int64) fulfillment.PushedRelease {
	return fulfillment.PushedRelease{Title: title, Magnet: "magnet:?xt=urn:btih:" + hash + "&dn=" + title, Size: size, Indexer: "autobrr-tracker", MediaType: fulfillment.MediaTypeMovie}
}

func addWantedMovie(t *testing.T, app *App, tmdbID int, title string, year int) *fulfillment.Intent {
	t.Helper()
	movie := &movies.Movie{TmdbID: tmdbID, Title: title, Year: year, Monitored: true}
	if err := app.MovieSvc.Add(movie, false); err != nil {
		t.Fatal(err)
	}
	intent, err := fulfillment.NewRepository(app.DB.DB).GetIntentByExternalKey(fulfillment.MediaTypeMovie, "tmdb:"+strconv.Itoa(tmdbID))
	if err != nil {
		t.Fatal(err)
	}
	return intent
}

func TestPushedReleaseForWantedMovieStartsOneDownload(t *testing.T) {
	app := NewApp(t, "push-key")
	intent := addWantedMovie(t, app, 810001, "Push Movie", 2024)
	repo := fulfillment.NewRepository(app.DB.DB)

	outcome, err := app.Intervention.PushRelease(context.Background(), pushedMovie("Push.Movie.2024.1080p.BluRay.x264-GRP", pushHash, 4<<30))
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Matched || !outcome.Accepted || !outcome.AttemptStarted || len(outcome.IntentIDs) != 1 || outcome.IntentIDs[0] != intent.ID {
		t.Fatalf("outcome = %#v", outcome)
	}
	if adds := app.QBit.Adds(); len(adds) != 1 || !strings.Contains(adds[0], pushHash) {
		t.Fatalf("qBittorrent adds = %#v", adds)
	}
	reservoir, err := repo.ListReservoirByIntent(intent.ID)
	if err != nil || len(reservoir) != 1 || !reservoir[0].Accepted {
		t.Fatalf("reservoir = %#v err=%v", reservoir, err)
	}
	runs, err := repo.ListSearchRunsByIntent(intent.ID)
	if err != nil || len(runs) != 1 || runs[0].Trigger != fulfillment.TriggerPush {
		t.Fatalf("runs = %#v err=%v", runs, err)
	}

	again, err := app.Intervention.PushRelease(context.Background(), pushedMovie("Push.Movie.2024.1080p.BluRay.x264-GRP", pushHash, 4<<30))
	if err != nil || !again.AttemptStarted {
		t.Fatalf("repeat outcome = %#v err=%v", again, err)
	}
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil || len(attempts) != 1 || len(app.QBit.Adds()) != 1 {
		t.Fatalf("repeat push duplicated work: attempts=%#v adds=%#v err=%v", attempts, app.QBit.Adds(), err)
	}
}

func TestPushedReleaseRejections(t *testing.T) {
	app := NewApp(t, "push-key")
	intent := addWantedMovie(t, app, 810002, "Push Movie", 2024)
	ctx := context.Background()

	// Wrong year and unrelated title: nothing wants it.
	for _, title := range []string{"Other.Film.2024.1080p.BluRay.x264-GRP", "Push.Movie.1999.1080p.BluRay.x264-GRP"} {
		outcome, err := app.Intervention.PushRelease(ctx, pushedMovie(title, pushHash, 4<<30))
		if err != nil || outcome.Matched || outcome.AttemptStarted || len(outcome.Rejections) != 1 || outcome.Rejections[0] != fulfillment.PushRejectNotWanted {
			t.Fatalf("%s outcome = %#v err=%v", title, outcome, err)
		}
	}

	// Matches the movie but the quality policy refuses a 1 MB "movie".
	outcome, err := app.Intervention.PushRelease(ctx, pushedMovie("Push.Movie.2024.1080p.BluRay.x264-GRP", pushHash2, 1<<20))
	if err != nil || !outcome.Matched || outcome.Accepted || outcome.AttemptStarted || len(outcome.Rejections) == 0 {
		t.Fatalf("policy outcome = %#v err=%v", outcome, err)
	}
	if adds := app.QBit.Adds(); len(adds) != 0 {
		t.Fatalf("rejected push started a download: %#v", adds)
	}
	reservoir, err := fulfillment.NewRepository(app.DB.DB).ListReservoirByIntent(intent.ID)
	if err != nil || len(reservoir) != 1 || reservoir[0].Accepted {
		t.Fatalf("reservoir = %#v err=%v", reservoir, err)
	}
}

func TestPushedReleaseIgnoresCancelledIntent(t *testing.T) {
	app := NewApp(t, "push-key")
	intent := addWantedMovie(t, app, 810003, "Push Movie", 2024)
	current, err := fulfillment.NewRepository(app.DB.DB).GetIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Intervention.Execute(context.Background(), "user:1", fulfillment.InterventionCommand{IntentID: intent.ID, Version: current.PolicyVersion, IdempotencyKey: "cancel-push", Action: fulfillment.InterventionCancelIntent}); err != nil {
		t.Fatal(err)
	}
	outcome, err := app.Intervention.PushRelease(context.Background(), pushedMovie("Push.Movie.2024.1080p.BluRay.x264-GRP", pushHash, 4<<30))
	if err != nil || outcome.Matched || len(app.QBit.Adds()) != 0 {
		t.Fatalf("cancelled intent matched: %#v err=%v adds=%v", outcome, err, app.QBit.Adds())
	}
}

func TestPushedEpisodeMatchesOnlyItsEpisode(t *testing.T) {
	app := NewApp(t, "push-key")
	repo := fulfillment.NewRepository(app.DB.DB)
	var intents []*fulfillment.Intent
	for _, key := range []string{"tmdb:810100:s1e1", "tmdb:810100:s1e2"} {
		intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeEpisode, ExternalKey: key, Title: "Pushers", Year: 2024, Monitored: true, QualityProfileID: 1,
			RootFolderPath: app.Media.Root(), State: fulfillment.IntentWanted, Reason: fulfillment.ReasonIntentCreated, PolicyVersion: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}
		if err := repo.CreateIntent(intent); err != nil {
			t.Fatal(err)
		}
		intents = append(intents, intent)
	}
	release := fulfillment.PushedRelease{Title: "Pushers.S01E02.1080p.WEB-DL.x264-GRP", Magnet: "magnet:?xt=urn:btih:" + pushHash, Size: 2 << 30, Indexer: "autobrr-tracker", MediaType: fulfillment.MediaTypeEpisode}
	outcome, err := app.Intervention.PushRelease(context.Background(), release)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Matched || len(outcome.IntentIDs) != 1 || outcome.IntentIDs[0] != intents[1].ID {
		t.Fatalf("outcome = %#v, want only %d", outcome, intents[1].ID)
	}
	if first, err := repo.ListAttemptsByIntent(intents[0].ID); err != nil || len(first) != 0 {
		t.Fatalf("wrong episode got attempts %#v err=%v", first, err)
	}
	// The same release pushed to the Radarr side never matches an episode.
	release.MediaType = fulfillment.MediaTypeMovie
	if outcome, err := app.Intervention.PushRelease(context.Background(), release); err != nil || outcome.Matched {
		t.Fatalf("movie push matched episode: %#v err=%v", outcome, err)
	}
}

func TestPushedSeasonPackIsObservedForEveryEpisodeAndStartsAtMostOnce(t *testing.T) {
	app := NewApp(t, "push-key")
	repo := fulfillment.NewRepository(app.DB.DB)
	for _, key := range []string{"tmdb:810200:s1e1", "tmdb:810200:s1e2"} {
		intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeEpisode, ExternalKey: key, Title: "Pushers", Year: 2024, Monitored: true, QualityProfileID: 1,
			RootFolderPath: app.Media.Root(), State: fulfillment.IntentWanted, Reason: fulfillment.ReasonIntentCreated, PolicyVersion: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}
		if err := repo.CreateIntent(intent); err != nil {
			t.Fatal(err)
		}
	}
	release := fulfillment.PushedRelease{Title: "Pushers.S01.1080p.WEB-DL.x264-GRP", Magnet: "magnet:?xt=urn:btih:" + pushHash, Size: 8 << 30, Indexer: "autobrr-tracker", MediaType: fulfillment.MediaTypeEpisode}
	outcome, err := app.Intervention.PushRelease(context.Background(), release)
	if err != nil || len(outcome.IntentIDs) != 2 || !outcome.Accepted {
		t.Fatalf("outcome = %#v err=%v", outcome, err)
	}
	for _, id := range outcome.IntentIDs {
		reservoir, err := repo.ListReservoirByIntent(id)
		if err != nil || len(reservoir) != 1 || !reservoir[0].Accepted {
			t.Fatalf("intent %d reservoir = %#v err=%v", id, reservoir, err)
		}
	}
	if adds := app.QBit.Adds(); len(adds) > 1 {
		t.Fatalf("season pack added %d torrents: %#v", len(adds), adds)
	}
}
