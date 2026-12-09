package testkit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

func TestMovieQualityImportKeepsCurrentVersionUntilUpgradeCommit(t *testing.T) {
	app := NewApp(t, "quality-import-key")
	repo := fulfillment.NewRepository(app.DB.DB)
	movieRepo := movies.NewRepository(app.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "quality-import", Title: "Quality Import", Year: 2026, RootFolderPath: app.Media.MoviesPath(), State: fulfillment.IntentVerifying, Reason: fulfillment.ReasonAttemptObservedComplete, PolicyVersion: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie := &movies.Movie{TmdbID: 999001, Title: intent.Title, Year: intent.Year, Monitored: true, QualityProfileID: 1, RootFolderPath: intent.RootFolderPath, FulfillmentIntentID: intent.ID}
	if err := movieRepo.Create(movie); err != nil {
		t.Fatal(err)
	}
	profile, err := quality.NewService(quality.NewRepository(app.DB)).Get(movie.QualityProfileID)
	if err != nil {
		t.Fatal(err)
	}

	initial := createQualityImportAttempt(t, app, repo, intent, "initial.mkv", parser.ParsedRelease{Source: "WEB-DL", Resolution: "1080p"})
	initial.PolicyVersion++ // State-machine revisions are mutable, unlike the selected profile revision.
	if err := repo.UpdateAttempt(initial); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Importer.Import(context.Background(), initial.ID); err != nil {
		t.Fatal(err)
	}
	current, err := movieRepo.CurrentQualityVersion(movie.ID)
	if err != nil || current == nil || current.AttemptID != initial.ID {
		t.Fatalf("initial current version = %#v, %v", current, err)
	}
	if current.ProfileVersion != profile.PolicyVersion {
		t.Fatalf("initial selected profile version = %d, want %d", current.ProfileVersion, profile.PolicyVersion)
	}

	resetQualityIntent(t, app, intent.ID)
	failed := createQualityImportAttempt(t, app, repo, intent, "failed.avi", parser.ParsedRelease{Source: "WEB-DL", Resolution: "2160p"})
	if err := os.MkdirAll(filepath.Join(intent.RootFolderPath, "Quality Import (2026)"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(intent.RootFolderPath, "Quality Import (2026)", "Quality Import (2026).avi"), []byte("old collision"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Importer.Import(context.Background(), failed.ID); err == nil {
		t.Fatal("failed upgrade import succeeded")
	}
	current, err = movieRepo.CurrentQualityVersion(movie.ID)
	if err != nil || current == nil || current.AttemptID != initial.ID {
		t.Fatalf("failed upgrade changed current version = %#v, %v", current, err)
	}
}

func TestMovieQualityImportReplaysCommittedUpgradeAfterRestart(t *testing.T) {
	app := NewApp(t, "quality-restart-key")
	repo := fulfillment.NewRepository(app.DB.DB)
	movieRepo := movies.NewRepository(app.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "quality-restart", Title: "Quality Restart", Year: 2026, RootFolderPath: app.Media.MoviesPath(), State: fulfillment.IntentVerifying, Reason: fulfillment.ReasonAttemptObservedComplete, PolicyVersion: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie := &movies.Movie{TmdbID: 999002, Title: intent.Title, Year: intent.Year, Monitored: true, QualityProfileID: 1, RootFolderPath: intent.RootFolderPath, FulfillmentIntentID: intent.ID}
	if err := movieRepo.Create(movie); err != nil {
		t.Fatal(err)
	}
	initial := createQualityImportAttempt(t, app, repo, intent, "initial.mkv", parser.ParsedRelease{Source: "WEB-DL", Resolution: "1080p"})
	if _, err := app.Importer.Import(context.Background(), initial.ID); err != nil {
		t.Fatal(err)
	}

	resetQualityIntent(t, app, intent.ID)
	upgrade := createQualityImportAttempt(t, app, repo, intent, "upgrade.mp4", parser.ParsedRelease{Source: "WEB-DL", Resolution: "2160p"})
	if _, err := app.Importer.Import(context.Background(), upgrade.ID); err != nil {
		t.Fatal(err)
	}
	current, err := movieRepo.CurrentQualityVersion(movie.ID)
	if err != nil || current == nil || current.AttemptID != upgrade.ID {
		t.Fatalf("committed upgrade did not atomically become current = %#v, %v", current, err)
	}

	app.Restart(t)
	current, err = movies.NewRepository(app.DB).CurrentQualityVersion(movie.ID)
	if err != nil || current == nil || current.AttemptID != upgrade.ID {
		t.Fatalf("restart changed committed upgrade = %#v, %v", current, err)
	}
}

func TestMovieQualityImportRejectsProfileChangeBeforeMaterialization(t *testing.T) {
	app := NewApp(t, "quality-profile-recheck-key")
	repo := fulfillment.NewRepository(app.DB.DB)
	movieRepo := movies.NewRepository(app.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "quality-profile-recheck", Title: "Quality Profile Recheck", Year: 2026, RootFolderPath: app.Media.MoviesPath(), State: fulfillment.IntentVerifying, Reason: fulfillment.ReasonAttemptObservedComplete, PolicyVersion: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie := &movies.Movie{TmdbID: 999003, Title: intent.Title, Year: intent.Year, Monitored: true, QualityProfileID: 1, RootFolderPath: intent.RootFolderPath, FulfillmentIntentID: intent.ID}
	if err := movieRepo.Create(movie); err != nil {
		t.Fatal(err)
	}

	initial := createQualityImportAttempt(t, app, repo, intent, "initial.mkv", parser.ParsedRelease{Source: "WEB-DL", Resolution: "1080p"})
	if _, err := app.Importer.Import(context.Background(), initial.ID); err != nil {
		t.Fatal(err)
	}
	profileSvc := quality.NewService(quality.NewRepository(app.DB))
	profile, err := profileSvc.Get(movie.QualityProfileID)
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
	current, err := movieRepo.CurrentQualityVersion(movie.ID)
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

func createQualityImportAttempt(t *testing.T, app *App, repo *fulfillment.Repository, intent *fulfillment.Intent, name string, parsed parser.ParsedRelease) *fulfillment.DownloadAttempt {
	t.Helper()
	return createQualityImportAttemptWithContent(t, app, repo, intent, name, parsed, "verified content")
}

func createQualityImportAttemptWithContent(t *testing.T, app *App, repo *fulfillment.Repository, intent *fulfillment.Intent, name string, parsed parser.ParsedRelease, content string) *fulfillment.DownloadAttempt {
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
	candidate := &fulfillment.ReleaseCandidate{SearchRunID: run.ID, InfoHash: "0123456789abcdef0123456789abcdef01234567", Title: name, Parsed: encoded}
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
	source := app.Media.WriteFile(filepath.Join("downloads", name), content)
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	file := &fulfillment.VerifiedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID, Path: source, SizeBytes: info.Size(), Kind: "movie", VerifiedAt: app.Clock.Now()}
	if season, episode, ok := parseTestEpisodeKey(intent.ExternalKey); ok {
		file.Episodes = []parser.EpisodeRef{{Season: season, Episode: episode}}
	}
	if err := repo.CreateVerifiedMediaFile(file); err != nil {
		t.Fatal(err)
	}
	return attempt
}

// parseTestEpisodeKey extracts season/episode from a "tmdb:<id>:s<n>e<n>" key.
// Verified files always carry their matched episodes in production, so this
// fixture must too.
func parseTestEpisodeKey(key string) (season, episode int, ok bool) {
	idx := strings.LastIndex(key, ":s")
	if idx < 0 {
		return 0, 0, false
	}
	if n, err := fmt.Sscanf(key[idx+1:], "s%de%d", &season, &episode); err != nil || n != 2 {
		return 0, 0, false
	}
	return season, episode, true
}

func resetQualityIntent(t *testing.T, app *App, intentID int64) {
	t.Helper()
	if _, err := app.DB.Exec(`UPDATE fulfillment_intents SET state=?, reason=? WHERE id=?`, string(fulfillment.IntentVerifying), fulfillment.ReasonAttemptObservedComplete, intentID); err != nil {
		t.Fatal(err)
	}
}

func TestMovieQualityImportSurvivesAnUnrelatedProfileEdit(t *testing.T) {
	app := NewApp(t, "quality-profile-unrelated-edit-key")
	repo := fulfillment.NewRepository(app.DB.DB)
	movieRepo := movies.NewRepository(app.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "quality-profile-unrelated-edit", Title: "Unrelated Edit", Year: 2026, RootFolderPath: app.Media.MoviesPath(), State: fulfillment.IntentVerifying, Reason: fulfillment.ReasonAttemptObservedComplete, PolicyVersion: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie := &movies.Movie{TmdbID: 999004, Title: intent.Title, Year: intent.Year, Monitored: true, QualityProfileID: 1, RootFolderPath: intent.RootFolderPath, FulfillmentIntentID: intent.ID}
	if err := movieRepo.Create(movie); err != nil {
		t.Fatal(err)
	}
	attempt := createQualityImportAttempt(t, app, repo, intent, "grabbed.mkv", parser.ParsedRelease{Source: "WEB-DL", Resolution: "1080p", Codec: "x264"})

	// The download finished; meanwhile the operator blocked a codec this release does not use,
	// which bumps the profile's policy version.
	profileSvc := quality.NewService(quality.NewRepository(app.DB))
	profile, err := profileSvc.Get(movie.QualityProfileID)
	if err != nil {
		t.Fatal(err)
	}
	profile.Policy.BlockedCodecs = []string{"x265", "AV1"}
	if err := profileSvc.Update(profile); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatalf("import refused after an unrelated profile edit: %v", err)
	}
	if got, err := repo.GetIntent(intent.ID); err != nil || got.State != fulfillment.IntentFulfilled {
		t.Fatalf("intent = %+v, %v; want fulfilled", got, err)
	}
}

func TestFailedMovieImportCanBeImportedAgain(t *testing.T) {
	app := NewApp(t, "quality-import-again-key")
	repo := fulfillment.NewRepository(app.DB.DB)
	movieRepo := movies.NewRepository(app.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "quality-import-again", Title: "Import Again", Year: 2026, RootFolderPath: app.Media.MoviesPath(), State: fulfillment.IntentVerifying, Reason: fulfillment.ReasonAttemptObservedComplete, PolicyVersion: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie := &movies.Movie{TmdbID: 999005, Title: intent.Title, Year: intent.Year, Monitored: true, QualityProfileID: 1, RootFolderPath: intent.RootFolderPath, FulfillmentIntentID: intent.ID}
	if err := movieRepo.Create(movie); err != nil {
		t.Fatal(err)
	}
	attempt := createQualityImportAttempt(t, app, repo, intent, "grabbed.mkv", parser.ParsedRelease{Source: "WEB-DL", Resolution: "1080p"})
	profileSvc := quality.NewService(quality.NewRepository(app.DB))
	setAllowed := func(allowed bool) {
		t.Helper()
		profile, err := profileSvc.Get(movie.QualityProfileID)
		if err != nil {
			t.Fatal(err)
		}
		for i := range profile.Items {
			if profile.Items[i].QualityID == 9 {
				profile.Items[i].Allowed = allowed
			}
		}
		if err := profileSvc.Update(profile); err != nil {
			t.Fatal(err)
		}
	}

	setAllowed(false)
	if _, err := app.Importer.Import(context.Background(), attempt.ID); err == nil {
		t.Fatal("import of a disallowed quality succeeded")
	}
	setAllowed(true)
	if _, err := app.Importer.Import(context.Background(), attempt.ID); err == nil {
		t.Fatal("a failed plan is final until the operator clears it")
	}
	plan, err := repo.GetImportPlanByAttempt(attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(plan.DestinationPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plan.DestinationPath, []byte("left behind"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.Importer.ClearFailedPlan(attempt.ID); err == nil {
		t.Fatal("cleared a failed plan that left a destination file behind")
	}
	if err := os.Remove(plan.DestinationPath); err != nil {
		t.Fatal(err)
	}
	if err := app.Importer.ClearFailedPlan(attempt.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatalf("import again after clearing the failed plan: %v", err)
	}
	if got, err := repo.GetIntent(intent.ID); err != nil || got.State != fulfillment.IntentFulfilled {
		t.Fatalf("intent = %+v, %v; want fulfilled", got, err)
	}
}
