package scenarios

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/testkit"
)

func TestScenario_FullAttemptTimeline(t *testing.T) {
	app := testkit.NewApp(t, "test-api-key")
	collector := testkit.NewEventCollector(app.EventMgr)

	movieID := testkit.AttemptTimeline(t, app)

	m, err := app.MovieSvc.Get(movieID)
	if err != nil || m == nil {
		t.Fatalf("failed to get movie: %v", err)
	}
	if !m.HasFile {
		t.Fatal("attempt timeline must end imported")
	}
	if app.Notifier.Imports() != 1 {
		t.Errorf("import notifications = %d, want 1", app.Notifier.Imports())
	}
	if !collector.RequireEvent(t, "MovieUpdated", 5*time.Second) {
		t.Error("expected a MovieUpdated event during the timeline")
	}
}

func TestScenario_ProcessRestart(t *testing.T) {
	app := testkit.NewApp(t, "test-api-key")
	const magnet = "magnet:?xt=urn:btih:7777777777777777777777777777777777777777&dn=Scenario.Movie.2023"
	movieID := testkit.AddAndGrab(t, app, 9101, magnet)

	// Torrent disappears; after restart the movie must show Download Missing,
	// never a fabricated completion.
	app.Restart(t)
	app.QBit.RemoveTorrent("7777777777777777777777777777777777777777")
	if err := app.SyncQueue(t); err != nil {
		t.Fatalf("sync after restart failed: %v", err)
	}
	m, err := app.MovieSvc.Get(movieID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != movies.StatusDownloadMissingMonitored || m.HasFile {
		t.Fatalf("after restart+deletion: status=%q hasFile=%v, want Download Missing / false",
			m.Status, m.HasFile)
	}

	// Now the torrent completes with real files; sync imports.
	app.QBit.AddTorrent("7777777777777777777777777777777777777777", "Scenario.Movie.2023", app.Media.MoviesPath()+"/Scenario Movie (2023)", "movies")
	app.QBit.SetFiles("7777777777777777777777777777777777777777", []downloader.FileInfo{{Name: "movie.mkv", Size: 5, Progress: 1}})
	app.Media.WriteFile("movies/Scenario Movie (2023)/movie.mkv", "media")
	app.QBit.SetComplete("7777777777777777777777777777777777777777")
	app.Settle(t)
	if !m_hasFile(t, app, movieID) {
		t.Fatal("expected import after restart + verified completion")
	}

	// Restart again: HasFile is persisted and the status is Downloaded.
	app.Restart(t)
	m, err = app.MovieSvc.Get(movieID)
	if err != nil {
		t.Fatal(err)
	}
	if !m.HasFile || m.Status != movies.StatusDownloadedMonitored {
		t.Fatalf("after second restart: status=%q hasFile=%v", m.Status, m.HasFile)
	}
}

func TestScenario_QBitOutage(t *testing.T) {
	app := testkit.NewApp(t, "test-api-key")
	const magnet = "magnet:?xt=urn:btih:6666666666666666666666666666666666666666&dn=Scenario.Movie.2023"
	movieID := testkit.AddAndGrab(t, app, 9102, magnet)

	app.QBit.SetListErr(errors.New("outage"))
	if err := app.SyncQueue(t); err == nil {
		t.Fatal("SyncQueue must propagate the outage")
	}
	m, err := app.MovieSvc.Get(movieID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != movies.StatusUnknown || m.HasFile {
		t.Fatalf("during outage: status=%q hasFile=%v, want Status Unknown / false", m.Status, m.HasFile)
	}

	// Recovery: clear the failure; the truthful downloading status returns.
	app.QBit.SetListErr(nil)
	if err := app.SyncQueue(t); err != nil {
		t.Fatalf("sync after recovery failed: %v", err)
	}
	m, _ = app.MovieSvc.Get(movieID)
	if m.Status != movies.StatusDownloading {
		t.Fatalf("after recovery: status=%q, want Downloading", m.Status)
	}
}

func TestScenario_FilesystemResult(t *testing.T) {
	app := testkit.NewApp(t, "test-api-key")
	const magnet = "magnet:?xt=urn:btih:3333333333333333333333333333333333333333&dn=Scenario.Movie.2023"
	movieID := testkit.AddAndGrab(t, app, 9103, magnet)

	// Corrupt result: complete but the file is empty.
	app.QBit.SetFiles("3333333333333333333333333333333333333333", []downloader.FileInfo{{Name: "movie.mkv", Size: 16, Progress: 1}})
	app.Media.WriteEmptyFile("downloads/movie.mkv")
	app.QBit.SetComplete("3333333333333333333333333333333333333333")
	if err := app.SyncQueue(t); err != nil {
		t.Fatal(err)
	}
	m, _ := app.MovieSvc.Get(movieID)
	if m.Status != movies.StatusDownloadedUnverified || m.HasFile {
		t.Fatalf("corrupt file: status=%q hasFile=%v, want Downloaded (Unverified) / false", m.Status, m.HasFile)
	}
	testkit.ExpectNoFalseSuccess(t, app, movieID)

	// Valid result replaces the corrupt one: verified and imported.
	app.Media.WriteFile("downloads/movie.mkv", "real media bytes")
	app.Settle(t)
	if !m_hasFile(t, app, movieID) {
		t.Fatal("valid content must import")
	}
}

func TestScenario_Stall(t *testing.T) {
	app := testkit.NewApp(t, "test-api-key")
	const magnet = "magnet:?xt=urn:btih:8888888888888888888888888888888888888888&dn=Scenario.Movie.2023"
	movieID := testkit.AddAndGrab(t, app, 9104, magnet)

	app.QBit.Stall("8888888888888888888888888888888888888888")
	for i := 0; i < 3; i++ {
		if err := app.SyncQueue(t); err != nil {
			t.Fatal(err)
		}
	}
	m, _ := app.MovieSvc.Get(movieID)
	if m.Status != movies.StatusStalled {
		t.Fatalf("stalled torrent: status=%q, want Stalled", m.Status)
	}
	testkit.ExpectNoFalseSuccess(t, app, movieID)
}

func TestScenario_Lie(t *testing.T) {
	app := testkit.NewApp(t, "test-api-key")
	const magnet = "magnet:?xt=urn:btih:5555555555555555555555555555555555555555&dn=Scenario.Movie.2023"
	movieID := testkit.AddAndGrab(t, app, 9105, magnet)

	// The swarm lies: progress 1.0 but no files exist anywhere.
	app.QBit.Lie("5555555555555555555555555555555555555555")
	if err := app.SyncQueue(t); err != nil {
		t.Fatal(err)
	}
	m, _ := app.MovieSvc.Get(movieID)
	if m.Status != movies.StatusDownloadedUnverified {
		t.Fatalf("lying swarm: status=%q, want Downloaded (Unverified)", m.Status)
	}
	testkit.ExpectNoFalseSuccess(t, app, movieID)
}

func TestScenario_Cancellation(t *testing.T) {
	app := testkit.NewApp(t, "test-api-key")
	const magnet = "magnet:?xt=urn:btih:2222222222222222222222222222222222222222&dn=Scenario.Movie.2023"
	movieID := testkit.AddAndGrab(t, app, 9106, magnet)

	// User selects each explicit local effect; no external request is changed.
	op, err := app.MovieSvc.RemovalPreview(movieID, movies.RemovalOptions{CancelFulfillment: true, StopAttempt: true, DeletePartialData: true, TombstoneMovie: true})
	if err != nil {
		t.Fatalf("preview removal: %v", err)
	}
	if _, err := app.MovieSvc.ExecuteRemoval(context.Background(), op.ID, op.ConfirmationToken); err != nil {
		t.Fatalf("execute removal: %v", err)
	}
	if err := app.SyncQueue(t); err != nil {
		t.Fatal(err)
	}

	m, err := app.MovieSvc.Get(movieID)
	if err != nil || m != nil {
		t.Fatalf("movie must be gone after cancellation (got %v, err %v)", m, err)
	}
	testkit.ExpectNoFalseSuccess(t, app, movieID)
}

func TestScenario_HangingRequest(t *testing.T) {
	app := testkit.NewApp(t, "test-api-key")
	const magnet = "magnet:?xt=urn:btih:4444444444444444444444444444444444444444&dn=Scenario.Movie.2023"
	movieID := testkit.AddAndGrab(t, app, 9107, magnet)

	release := make(chan struct{})
	app.QBit.SetListHold(release)

	done := make(chan error, 1)
	go func() {
		done <- app.MovieSvc.SyncQueue()
	}()
	select {
	case <-done:
		t.Fatal("sync returned while the queue request is held")
	case <-time.After(100 * time.Millisecond):
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("sync failed after release: %v", err)
	}
	app.QBit.SetListHold(nil)

	m, _ := app.MovieSvc.Get(movieID)
	if m.Status != movies.StatusDownloading {
		t.Fatalf("after hanging request: status=%q, want Downloading", m.Status)
	}
}

func m_hasFile(t *testing.T, app *testkit.App, movieID int) bool {
	t.Helper()
	m, err := app.MovieSvc.Get(movieID)
	if err != nil {
		t.Fatal(err)
	}
	return m.HasFile
}
