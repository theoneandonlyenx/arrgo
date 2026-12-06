package testkit

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

func episodeQualityImportApp(t *testing.T, key string) (*App, *fulfillment.Repository, *shows.Repository, *fulfillment.Intent, *shows.Show) {
	t.Helper()
	app := NewApp(t, key)
	repo := fulfillment.NewRepository(app.DB.DB)
	showsRepo := shows.NewRepository(app.DB)
	intent := &fulfillment.Intent{
		MediaType: fulfillment.MediaTypeEpisode, ExternalKey: "tmdb:999100:s1e1", Title: "Quality Episode", Year: 2026,
		RootFolderPath: filepath.Join(app.Media.Root(), "shows"), State: fulfillment.IntentVerifying,
		Reason: fulfillment.ReasonAttemptObservedComplete, PolicyVersion: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now(),
	}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	show := &shows.Show{TmdbID: 999100, Title: intent.Title, Year: intent.Year, Monitored: true, QualityProfileID: 1, RootFolderPath: intent.RootFolderPath}
	if err := showsRepo.Create(show); err != nil {
		t.Fatal(err)
	}
	profile, err := quality.NewService(quality.NewRepository(app.DB)).Get(show.QualityProfileID)
	if err != nil {
		t.Fatal(err)
	}
	committer, err := shows.NewQualityImportCommitter(showsRepo, repo, quality.NewService(quality.NewRepository(app.DB)))
	if err != nil {
		t.Fatal(err)
	}
	app.Importer.SetCommitter(fulfillment.NewDispatchImportCommitter(repo, nil, committer))
	app.Importer.SetPreflight(fulfillment.NewDispatchImportPreflight(repo, nil, committer))
	_ = profile
	return app, repo, showsRepo, intent, show
}

func TestEpisodeQualityImportKeepsCurrentVersionUntilUpgradeCommit(t *testing.T) {
	app, repo, showsRepo, intent, _ := episodeQualityImportApp(t, "episode-quality-import-key")
	initial := createQualityImportAttempt(t, app, repo, intent, "initial.mkv", parser.ParsedRelease{Source: "WEB-DL", Resolution: "1080p"})
	if _, err := app.Importer.Import(context.Background(), initial.ID); err != nil {
		t.Fatal(err)
	}
	current, err := showsRepo.CurrentEpisodeQualityVersion(intent.ID)
	if err != nil || current == nil || !current.Current {
		t.Fatalf("initial current version = %#v, %v", current, err)
	}
	if current.AttemptID != initial.ID {
		t.Fatalf("initial current attempt = %d, want %d", current.AttemptID, initial.ID)
	}

	resetQualityIntent(t, app, intent.ID)
	failed := createQualityImportAttempt(t, app, repo, intent, "failed.avi", parser.ParsedRelease{Source: "WEB-DL", Resolution: "2160p"})
	dir := filepath.Join(intent.RootFolderPath, "Quality Episode", "Season 1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Quality Episode - S01E01.avi"), []byte("old collision"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Importer.Import(context.Background(), failed.ID); err == nil {
		t.Fatal("failed upgrade import succeeded")
	}
	current, err = showsRepo.CurrentEpisodeQualityVersion(intent.ID)
	if err != nil || current == nil || current.AttemptID != initial.ID {
		t.Fatalf("failed upgrade changed current version = %#v, %v", current, err)
	}
}

func TestEpisodeQualityImportCommittedUpgradeSurvivesRestart(t *testing.T) {
	app, repo, showsRepo, intent, _ := episodeQualityImportApp(t, "episode-quality-restart-key")
	initial := createQualityImportAttempt(t, app, repo, intent, "initial.mkv", parser.ParsedRelease{Source: "WEB-DL", Resolution: "1080p"})
	if _, err := app.Importer.Import(context.Background(), initial.ID); err != nil {
		t.Fatal(err)
	}

	resetQualityIntent(t, app, intent.ID)
	upgrade := createQualityImportAttempt(t, app, repo, intent, "upgrade.mp4", parser.ParsedRelease{Source: "WEB-DL", Resolution: "2160p"})
	if _, err := app.Importer.Import(context.Background(), upgrade.ID); err != nil {
		t.Fatal(err)
	}
	current, err := showsRepo.CurrentEpisodeQualityVersion(intent.ID)
	if err != nil || current == nil || current.AttemptID != upgrade.ID {
		t.Fatalf("committed upgrade did not atomically become current = %#v, %v", current, err)
	}

	app.Restart(t)
	current, err = shows.NewRepository(app.DB).CurrentEpisodeQualityVersion(intent.ID)
	if err != nil || current == nil || current.AttemptID != upgrade.ID {
		t.Fatalf("restart changed committed upgrade = %#v, %v", current, err)
	}
}

func TestEpisodeQualityImportRejectsProfileChangeBeforeMaterialization(t *testing.T) {
	app, repo, showsRepo, intent, show := episodeQualityImportApp(t, "episode-quality-profile-recheck-key")
	initial := createQualityImportAttempt(t, app, repo, intent, "initial.mkv", parser.ParsedRelease{Source: "WEB-DL", Resolution: "1080p"})
	if _, err := app.Importer.Import(context.Background(), initial.ID); err != nil {
		t.Fatal(err)
	}
	profileSvc := quality.NewService(quality.NewRepository(app.DB))
	profile, err := profileSvc.Get(show.QualityProfileID)
	if err != nil {
		t.Fatal(err)
	}
	profile.UpgradeAllowed = false
	if err := profileSvc.Update(profile); err != nil {
		t.Fatal(err)
	}

	resetQualityIntent(t, app, intent.ID)
	upgrade := createQualityImportAttempt(t, app, repo, intent, "upgrade.mp4", parser.ParsedRelease{Source: "WEB-DL", Resolution: "2160p"})
	if _, err := app.Importer.Import(context.Background(), upgrade.ID); err == nil {
		t.Fatal("stale-profile upgrade import succeeded")
	}
	current, err := showsRepo.CurrentEpisodeQualityVersion(intent.ID)
	if err != nil || current == nil || current.AttemptID != initial.ID {
		t.Fatalf("stale-profile upgrade changed current version = %#v, %v", current, err)
	}
	plans, err := repo.ListIncompleteImportPlans()
	if err != nil {
		t.Fatal(err)
	}
	for _, plan := range plans {
		if plan.AttemptID == upgrade.ID && plan.State == "visible" {
			t.Fatal("stale-profile upgrade materialized before rejection")
		}
	}
}

func createQualityImportPackAttempt(t *testing.T, app *App, repo *fulfillment.Repository, intent *fulfillment.Intent, names []string, parsed parser.ParsedRelease) *fulfillment.DownloadAttempt {
	t.Helper()
	profile, err := quality.NewService(quality.NewRepository(app.DB)).Get(1)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	run := &fulfillment.SearchRun{IntentID: intent.ID, Trigger: fulfillment.TriggerAuto, Query: intent.Title, State: fulfillment.SearchRunState("search.completed"), StartedAt: app.Clock.Now(), FinishedAt: app.Clock.Now()}
	if err := repo.CreateSearchRun(run); err != nil {
		t.Fatal(err)
	}
	candidate := &fulfillment.ReleaseCandidate{SearchRunID: run.ID, InfoHash: "89abcdef0123456789abcdef0123456789abcdef", Title: "Quality Episode S01 pack", Parsed: encoded}
	if err := repo.CreateCandidate(candidate); err != nil {
		t.Fatal(err)
	}
	attemptNumber, err := repo.NextAttemptNumber(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, CandidateID: candidate.ID, AttemptNumber: attemptNumber, State: fulfillment.AttemptVerified, Reason: fulfillment.ReasonAttemptVerificationPassed, PolicyVersion: profile.PolicyVersion, SelectedProfileID: profile.ID, SelectedProfileVersion: profile.PolicyVersion}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	for i, name := range names {
		source := app.Media.WriteFile(filepath.Join("downloads", name), "verified content")
		info, err := os.Stat(source)
		if err != nil {
			t.Fatal(err)
		}
		file := &fulfillment.VerifiedMediaFile{
			IntentID: intent.ID, AttemptID: attempt.ID, Path: source, SizeBytes: info.Size(),
			Kind: "episode", Episodes: []parser.EpisodeRef{{Season: 1, Episode: i + 1}}, VerifiedAt: app.Clock.Now(),
		}
		if err := repo.CreateVerifiedMediaFile(file); err != nil {
			t.Fatal(err)
		}
	}
	return attempt
}

func TestEpisodeQualityPackImportsEverySiblingFile(t *testing.T) {
	app, repo, _, intent, _ := episodeQualityImportApp(t, "episode-quality-pack-key")
	names := []string{"pack.S01E01.mkv", "pack.S01E02.mkv", "pack.S01E03.mkv"}
	attempt := createQualityImportPackAttempt(t, app, repo, intent, names, parser.ParsedRelease{Source: "WEB-DL", Resolution: "1080p"})

	if _, err := app.Importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
	plans, err := repo.ListImportPlansByAttempt(attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != len(names) {
		t.Fatalf("plans = %d, want %d", len(plans), len(names))
	}
	for _, plan := range plans {
		if plan.State != "committed" {
			t.Fatalf("plan %d (%s) state = %s, failure = %q; every file of one pack must import",
				plan.ID, filepath.Base(plan.DestinationPath), plan.State, plan.FailureReason)
		}
		if _, err := os.Stat(plan.DestinationPath); err != nil {
			t.Fatalf("committed destination %s missing: %v", plan.DestinationPath, err)
		}
	}
}
