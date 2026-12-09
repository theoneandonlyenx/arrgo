package testkit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// These scenarios cross the real qBittorrent HTTP adapter, durable controller,
// scheduler, and restart harness. They ensure interventions never infer media
// availability from downloader state alone.
func TestInterventionProtocolScenarios(t *testing.T) {
	t.Run("lying peers and zero progress replace once", func(t *testing.T) {
		policy := fulfillment.HealthPolicy{Version: 9, MetadataGrace: time.Minute, PeerDiscoveryGrace: time.Minute,
			ThroughputWindow: time.Minute, NoProgressWindow: time.Minute, ProgressMinBytes: 100,
			TargetETA: 45 * time.Minute, NormalETACap: 2 * time.Hour, NormalETASustain: time.Minute,
			HardETACap: 6 * time.Hour, HardETASustain: time.Minute, AvailabilitySustain: time.Minute,
			NextEvaluationInterval: time.Minute, SwitchMargin: 15, SwitchDwell: time.Minute, SwitchCooldown: time.Minute,
			MaxSwitchAttempts: 3, SwitchWindow: 30 * time.Minute, TrialObservation: time.Minute}
		app := NewAppWithHealthPolicy(t, "intervention-key", policy)
		original := seedQueuedReconciliationAttempt(t, app, "tmdb:intervention:stall", badHash)
		app.QBit.AddTorrent(original.DownloaderHash, "Example Movie 2001", "/downloads", "movies")
		repo := fulfillment.NewRepository(app.DB.DB)
		addReplacementCandidate(t, app, repo, original, goodHash, 1, []string{"alternate"})

		for _, step := range []struct {
			advance time.Duration
			torrent Torrent
		}{
			{0, Torrent{State: "downloading", Progress: .1, NumLeechs: 8, NumComplete: 999}},
			{2 * time.Minute, Torrent{State: "stalledDL", Progress: .1, NumLeechs: 8, NumComplete: 999}},
			{time.Minute, Torrent{State: "stalledDL", Progress: .1, NumLeechs: 8, NumComplete: 999}},
		} {
			app.Clock.Advance(step.advance)
			app.QBit.SetTelemetry(original.DownloaderHash, step.torrent)
			if err := app.Reconciler.Reconcile(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		attempts, err := repo.ListAttemptsByIntent(original.IntentID)
		if err != nil || len(attempts) != 2 || attempts[0].State != fulfillment.AttemptFailed || attempts[1].InfoHash != goodHash {
			t.Fatalf("replacement attempts=%#v err=%v", attempts, err)
		}
		intent, err := repo.GetIntent(original.IntentID)
		if err != nil || intent.State == fulfillment.IntentFulfilled {
			t.Fatalf("replacement fabricated availability: intent=%#v err=%v", intent, err)
		}
	})

	t.Run("verify and import again enqueue only safe states across restart", func(t *testing.T) {
		app := NewApp(t, "intervention-key")
		repo := fulfillment.NewRepository(app.DB.DB)
		verifyIntent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:intervention:verify", Title: "Verify", State: fulfillment.IntentVerifying, PolicyVersion: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}
		if err := repo.CreateIntent(verifyIntent); err != nil {
			t.Fatal(err)
		}
		verifyAttempt := &fulfillment.DownloadAttempt{IntentID: verifyIntent.ID, AttemptNumber: 1, State: fulfillment.AttemptAwaitingVerification}
		if err := repo.CreateAttempt(verifyAttempt); err != nil {
			t.Fatal(err)
		}
		if _, err := app.Intervention.Execute(context.Background(), fulfillment.Actor("user:1"), fulfillment.InterventionCommand{IntentID: verifyIntent.ID, Version: verifyIntent.PolicyVersion, IdempotencyKey: "verify-again", Action: fulfillment.InterventionVerifyAgain, AttemptID: verifyAttempt.ID}); err != nil {
			t.Fatal(err)
		}

		importIntent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:intervention:import", Title: "Import", State: fulfillment.IntentVerifying, PolicyVersion: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}
		if err := repo.CreateIntent(importIntent); err != nil {
			t.Fatal(err)
		}
		importAttempt := &fulfillment.DownloadAttempt{IntentID: importIntent.ID, AttemptNumber: 1, State: fulfillment.AttemptVerified}
		if err := repo.CreateAttempt(importAttempt); err != nil {
			t.Fatal(err)
		}
		if _, err := app.Intervention.Execute(context.Background(), fulfillment.Actor("user:1"), fulfillment.InterventionCommand{IntentID: importIntent.ID, Version: importIntent.PolicyVersion, IdempotencyKey: "import-again", Action: fulfillment.InterventionImportAgain, AttemptID: importAttempt.ID}); err != nil {
			t.Fatal(err)
		}
		app.Restart(t)
		work, err := fulfillment.NewRepository(app.DB.DB).ListWorkItems()
		if err != nil || len(work) < 3 {
			t.Fatalf("restart lost intervention work=%#v err=%v", work, err)
		}
		if _, paused, err := app.Intervention.Status(verifyIntent.ID); err != nil || paused {
			t.Fatalf("restart intervention status paused=%v err=%v", paused, err)
		}
	})

	t.Run("cancellation preserves torrent data and stops durable work", func(t *testing.T) {
		app := NewApp(t, "intervention-key")
		attempt := seedQueuedReconciliationAttempt(t, app, "tmdb:intervention:cancel", "intervention-cancel")
		app.QBit.AddTorrent(attempt.DownloaderHash, "Example Movie 2001", "/downloads", "movies")
		repo := fulfillment.NewRepository(app.DB.DB)
		intent, err := repo.GetIntent(attempt.IntentID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = app.Intervention.Execute(context.Background(), fulfillment.Actor("user:1"), fulfillment.InterventionCommand{IntentID: intent.ID, Version: intent.PolicyVersion, IdempotencyKey: "cancel", Action: fulfillment.InterventionCancelIntent}); err != nil {
			t.Fatal(err)
		}
		if torrents := app.QBit.Torrents(); len(torrents) != 1 || torrents[0].Hash != attempt.DownloaderHash {
			t.Fatalf("cancellation deleted remote data: %#v", torrents)
		}
		current, err := repo.GetIntent(intent.ID)
		if err != nil || current.State != fulfillment.IntentCancelled {
			t.Fatalf("cancelled intent=%#v err=%v", current, err)
		}
	})

	t.Run("disappearing torrent and client outage never fulfill", func(t *testing.T) {
		app := NewApp(t, "intervention-key")
		attempt := seedQueuedReconciliationAttempt(t, app, "tmdb:intervention:missing", "intervention-missing")
		app.QBit.AddTorrent(attempt.DownloaderHash, "Example Movie 2001", "/downloads", "movies")
		app.QBit.RemoveTorrent(attempt.DownloaderHash)
		for i := range missingConfirmLists {
			if i > 0 {
				app.Clock.Advance(time.Minute)
			}
			if err := app.Reconciler.Reconcile(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		repo := fulfillment.NewRepository(app.DB.DB)
		current, err := repo.GetAttempt(attempt.ID)
		if err != nil || current.State != fulfillment.AttemptFailed {
			t.Fatalf("missing torrent attempt=%#v err=%v", current, err)
		}
		app.QBit.SetListErr(errors.New("client outage"))
		if err := app.Reconciler.Reconcile(context.Background()); err == nil {
			t.Fatal("client outage must be returned")
		}
		intent, err := repo.GetIntent(attempt.IntentID)
		if err != nil || intent.State == fulfillment.IntentFulfilled {
			t.Fatalf("outage fabricated availability: intent=%#v err=%v", intent, err)
		}
	})

	t.Run("bad content and failed import never fulfill", func(t *testing.T) {
		app := NewApp(t, "intervention-key")
		repo := fulfillment.NewRepository(app.DB.DB)
		intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:intervention:bad", Title: "Bad Content", Year: 2026, RootFolderPath: app.Media.MoviesPath(), State: fulfillment.IntentVerifying, PolicyVersion: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}
		if err := repo.CreateIntent(intent); err != nil {
			t.Fatal(err)
		}
		run := &fulfillment.SearchRun{IntentID: intent.ID, Trigger: fulfillment.TriggerAuto, Query: "Bad Content 2026", State: fulfillment.SearchCompleted, Reason: fulfillment.ReasonSearchCompleted, StartedAt: app.Clock.Now(), FinishedAt: app.Clock.Now()}
		if err := repo.CreateSearchRun(run); err != nil {
			t.Fatal(err)
		}
		candidate := &fulfillment.ReleaseCandidate{SearchRunID: run.ID, InfoHash: "intervention-bad", Indexer: "test", Title: "Bad Content 2026", Accepted: true}
		if err := repo.CreateCandidate(candidate); err != nil {
			t.Fatal(err)
		}
		attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, CandidateID: candidate.ID, AttemptNumber: 1, InfoHash: candidate.InfoHash, DownloaderHash: candidate.InfoHash, State: fulfillment.AttemptAwaitingVerification}
		if err := repo.CreateAttempt(attempt); err != nil {
			t.Fatal(err)
		}
		path := app.Media.WriteEmptyFile("downloads/Bad.Content.2026.mkv")
		app.QBit.AddTorrent(attempt.DownloaderHash, "Bad.Content.2026", filepath.Dir(path), "movies")
		app.QBit.SetContentPath(attempt.DownloaderHash, filepath.Dir(path))
		app.QBit.SetComplete(attempt.DownloaderHash)
		app.QBit.SetFiles(attempt.DownloaderHash, []downloader.FileInfo{{Name: filepath.Base(path), Size: 0, Progress: 1, IsSeed: true}})
		client, err := downloader.NewQBittorrentClient(app.QBit.URL(), "intervention-key")
		if err != nil {
			t.Fatal(err)
		}
		verifier, err := fulfillment.NewContentVerifier(repo, app.Fulfillment, client, app.Clock, fulfillment.VerificationPolicy{Version: 1, MinimumBytes: 1, AllowedExtensions: []string{".mkv"}, StabilityDelay: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
			t.Fatal(err)
		}
		if rejected, err := repo.GetAttempt(attempt.ID); err != nil || rejected.State != fulfillment.AttemptFailed {
			t.Fatalf("bad content attempt=%#v err=%v", rejected, err)
		}

		importIntent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:intervention:import-failure", Title: "Import Failure", Year: 2026, RootFolderPath: app.Media.MoviesPath(), State: fulfillment.IntentVerifying, PolicyVersion: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}
		if err := repo.CreateIntent(importIntent); err != nil {
			t.Fatal(err)
		}
		importAttempt := &fulfillment.DownloadAttempt{IntentID: importIntent.ID, AttemptNumber: 1, State: fulfillment.AttemptVerified}
		if err := repo.CreateAttempt(importAttempt); err != nil {
			t.Fatal(err)
		}
		source := app.Media.WriteFile("downloads/Import.Failure.2026.mkv", "verified")
		info, err := os.Stat(source)
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.CreateVerifiedMediaFile(&fulfillment.VerifiedMediaFile{IntentID: importIntent.ID, AttemptID: importAttempt.ID, Path: source, SizeBytes: info.Size(), Kind: "movie", VerifiedAt: app.Clock.Now()}); err != nil {
			t.Fatal(err)
		}
		destination := filepath.Join(app.Media.MoviesPath(), "Import Failure (2026)", "Import Failure (2026).mkv")
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(destination, []byte("collision"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := app.Importer.Import(context.Background(), importAttempt.ID); err == nil {
			t.Fatal("collision import must fail")
		}
		if current, err := repo.GetIntent(importIntent.ID); err != nil || current.State == fulfillment.IntentFulfilled {
			t.Fatalf("failed import fabricated availability: intent=%#v err=%v", current, err)
		}
	})
}
