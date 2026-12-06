package testkit

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

// AttemptTimeline runs the full attempt timeline for one movie:
// add -> grab -> sync (queued) -> 50% -> sync (queued) -> complete -> sync
// (unverified) -> files on disk -> sync (imported). Every step is synchronous;
// no sleeps. Returns the movie ID.
func AttemptTimeline(t *testing.T, app *App) int {
	t.Helper()

	movie := &movies.Movie{TmdbID: 9001, Title: "Attempt Movie", Year: 2023, Monitored: true}
	if err := app.MovieSvc.Add(movie, false); err != nil {
		t.Fatalf("add failed: %v", err)
	}

	GrabViaSearch(t, app, movie, "magnet:?xt=urn:btih:1111111111111111111111111111111111111111&dn=Attempt.Movie.2023.1080p")
	if app.Notifier.Grabs() != 1 {
		t.Fatalf("expected 1 grab notification, got %d", app.Notifier.Grabs())
	}

	assertStatus(t, app, movie.ID, movies.StatusDownloading)
	app.QBit.SetProgress("1111111111111111111111111111111111111111", 0.5, "downloading")
	if err := app.SyncQueue(t); err != nil {
		t.Fatalf("sync at 50%% failed: %v", err)
	}
	assertStatus(t, app, movie.ID, movies.StatusDownloading)

	app.QBit.SetComplete("1111111111111111111111111111111111111111")
	// qBittorrent file names are relative to the torrent's save path (which
	// already includes the movie folder).
	app.QBit.SetFiles("1111111111111111111111111111111111111111", []downloader.FileInfo{{Name: "Attempt.Movie.2023.mkv", Size: 5, Progress: 1}})
	if err := app.SyncQueue(t); err != nil {
		t.Fatalf("sync at complete failed: %v", err)
	}
	assertStatus(t, app, movie.ID, movies.StatusDownloadedUnverified)
	if imported(t, app) {
		t.Fatal("must not import without filesystem evidence")
	}

	app.Media.WriteFile("downloads/Attempt.Movie.2023.mkv", "media")
	app.Settle(t)
	assertStatus(t, app, movie.ID, movies.StatusDownloadedMonitored)
	if !imported(t, app) {
		t.Fatal("expected exactly one import after verified completion")
	}
	return movie.ID
}

// ExpectNoFalseSuccess asserts the movie has no file and no import
// notification (used by stall/lie/corrupt demos). A deleted movie is trivially
// not a false success.
func ExpectNoFalseSuccess(t *testing.T, app *App, movieID int) {
	t.Helper()
	m, err := app.MovieSvc.Get(movieID)
	if err != nil {
		t.Fatalf("failed to get movie %d: %v", movieID, err)
	}
	if m == nil {
		return // movie gone (e.g. cancellation), nothing to verify
	}
	if m.HasFile {
		t.Fatalf("movie %d must not have a file in this scenario", movieID)
	}
	if app.Notifier.Imports() != 0 {
		t.Fatalf("no import notification expected, got %d", app.Notifier.Imports())
	}
}

func AddAndGrab(t *testing.T, app *App, tmdbID int, magnet string) int {
	t.Helper()
	movie := &movies.Movie{TmdbID: tmdbID, Title: "Scenario Movie", Year: 2023, Monitored: true}
	if err := app.MovieSvc.Add(movie, false); err != nil {
		t.Fatalf("add failed: %v", err)
	}
	GrabViaSearch(t, app, movie, magnet)
	return movie.ID
}

// GrabViaSearch grabs magnet through the real search path, so the attempt
// carries the release-candidate metadata verification requires.
func GrabViaSearch(t *testing.T, app *App, movie *movies.Movie, magnet string) {
	t.Helper()
	name := strings.ReplaceAll(movie.Title, " ", ".") + "." + strconv.Itoa(movie.Year) + ".1080p.BluRay"
	app.Indexer.SetResults(movie.Title+" "+strconv.Itoa(movie.Year), []indexer.Torrent{{
		Name: name, Magnet: magnet, SizeBytes: 4 << 30, Seeds: 10, Leeches: 2,
	}})
	repo := fulfillment.NewRepository(app.DB.DB)
	intent, err := repo.GetIntentByExternalKey(fulfillment.MediaTypeMovie, "tmdb:"+strconv.Itoa(movie.TmdbID))
	if err != nil {
		t.Fatalf("intent lookup failed: %v", err)
	}
	if _, _, err := app.Fulfillment.ApplyIntentTransition(fulfillment.TransitionCommand{EntityID: intent.ID, To: fulfillment.IntentNeedsAttention.State(), Reason: fulfillment.ReasonNeedsAttentionNoCandidates, Actor: fulfillment.ActorSystem}); err != nil {
		t.Fatal(err)
	}
	current, err := repo.GetIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Intervention.Execute(context.Background(), "user:1", fulfillment.InterventionCommand{IntentID: intent.ID, Version: current.PolicyVersion, IdempotencyKey: "scenario-grab", Action: fulfillment.InterventionRetry}); err != nil {
		t.Fatalf("grab failed: %v", err)
	}
	if len(app.QBit.Adds()) == 0 {
		t.Fatal("grab failed: search did not add the torrent")
	}
}

func assertStatus(t *testing.T, app *App, movieID int, want string) {
	t.Helper()
	m, err := app.MovieSvc.Get(movieID)
	if err != nil || m == nil {
		t.Fatalf("failed to get movie %d: %v", movieID, err)
	}
	if m.Status != want {
		t.Fatalf("movie %d status = %q, want %q", movieID, m.Status, want)
	}
}

func imported(t *testing.T, app *App) bool {
	t.Helper()
	return app.Notifier.Imports() == 1
}
