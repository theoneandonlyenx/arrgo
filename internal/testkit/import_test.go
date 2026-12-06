package testkit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

func TestTransactionalImportRestartCancellationAndConcurrentDelivery(t *testing.T) {
	app := NewApp(t, "import-key")
	repo := fulfillment.NewRepository(app.DB.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "import-testkit", Title: "Testkit Movie", Year: 2026, RootFolderPath: app.Media.MoviesPath(), State: fulfillment.IntentVerifying, Reason: fulfillment.ReasonAttemptObservedComplete, PolicyVersion: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, State: fulfillment.AttemptVerified, Reason: fulfillment.ReasonAttemptVerificationPassed, PolicyVersion: 1}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	source := app.Media.WriteFile("downloads/Testkit.Movie.2026.mkv", "verified content")
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateVerifiedMediaFile(&fulfillment.VerifiedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID, Path: source, SizeBytes: info.Size(), Kind: "movie", VerifiedAt: app.Clock.Now()}); err != nil {
		t.Fatal(err)
	}
	importer, err := fulfillment.NewImporter(repo, app.Fulfillment, app.Clock, fulfillment.DefaultImportPolicy())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := importer.Import(ctx, attempt.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error = %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("cancel lost source: %v", err)
	}
	var group sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		group.Add(1)
		go func() { defer group.Done(); _, err := importer.Import(context.Background(), attempt.ID); errs <- err }()
	}
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	plan, err := repo.GetImportPlanByAttempt(attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if plan.State != "committed" {
		t.Fatalf("concurrent plan state = %s", plan.State)
	}
	if _, err := os.Stat(filepath.Clean(plan.DestinationPath)); err != nil {
		t.Fatal(err)
	}
	app.Restart(t)
	restartedRepo := fulfillment.NewRepository(app.DB.DB)
	restarted, err := fulfillment.NewImporter(restartedRepo, app.Fulfillment, app.Clock, fulfillment.DefaultImportPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, err := restartedRepo.GetIntent(intent.ID); err != nil || got.State != fulfillment.IntentFulfilled {
		t.Fatalf("restart intent = %#v, %v", got, err)
	}
}

func TestMappedRemotePathImportsOnlyWithMapping(t *testing.T) {
	const hash = "7777777777777777777777777777777777777777"
	run := func(t *testing.T, mapped bool) (*App, int) {
		app := NewApp(t, "mapped-key")
		// qBittorrent runs elsewhere and reports a folder ArrGo does not have.
		app.QBit.DefaultSavePath = "/remote/downloads"
		if mapped {
			app.PathMappings = []downloader.PathMapping{{Host: downloader.MappingHost(app.QBit.URL()), RemotePath: "/remote/downloads", LocalPath: filepath.Join(app.Media.Root(), "downloads")}}
		}
		app.Restart(t)
		movie := &movies.Movie{TmdbID: 9701, Title: "Mapped Movie", Year: 2023, Monitored: true}
		if err := app.MovieSvc.Add(movie, false); err != nil {
			t.Fatal(err)
		}
		GrabViaSearch(t, app, movie, "magnet:?xt=urn:btih:"+hash+"&dn=Mapped.Movie.2023.1080p.BluRay")
		app.QBit.SetComplete(hash)
		app.QBit.SetFiles(hash, []downloader.FileInfo{{Name: "Mapped.Movie.2023.mkv", Size: 5, Progress: 1}})
		app.Media.WriteFile("downloads/Mapped.Movie.2023.mkv", "media")
		app.Settle(t)
		return app, movie.ID
	}
	t.Run("with mapping", func(t *testing.T) {
		app, id := run(t, true)
		assertStatus(t, app, id, movies.StatusDownloadedMonitored)
		if !imported(t, app) {
			t.Fatal("mapped download must verify and import")
		}
	})
	t.Run("without mapping", func(t *testing.T) {
		app, id := run(t, false)
		ExpectNoFalseSuccess(t, app, id)
	})
}
