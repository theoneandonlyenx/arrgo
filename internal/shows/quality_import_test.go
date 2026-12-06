package shows

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// A season-pack file for a sibling episode committed under an intent it does not cover must not
// become that intent's current version, or same-tier candidates are rejected as "not_an_upgrade"
// forever although the intent was never fulfilled.
func TestQualityImportCommitterSkipsNonCoveringSiblingFile(t *testing.T) {
	// CommitImportedMedia reads through the repo's connection pool (GetAttempt,
	// GetIntent) while this test also holds its own tx open; on a bare
	// ":memory:" database a second pooled connection would be a distinct,
	// migration-less database, so use a real file the pool can share instead.
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	showsRepo := NewRepository(db)
	fulfillRepo := fulfillment.NewRepository(db.DB)
	qualitySvc := quality.NewService(quality.NewRepository(db))
	committer, err := NewQualityImportCommitter(showsRepo, fulfillRepo, qualitySvc)
	if err != nil {
		t.Fatal(err)
	}

	show := &Show{TmdbID: 131041, Title: "Blue Lock", Year: 2022, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll, WatchOrder: WatchOrderStandard, Status: "Ended"}
	if err := showsRepo.Create(show); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	intent := &fulfillment.Intent{
		MediaType: fulfillment.MediaTypeEpisode, ExternalKey: fmt.Sprintf("tmdb:%d:s1e2", show.TmdbID),
		Title: "Blue Lock S01E02", Year: 2022, QualityProfileID: 1, RootFolderPath: "/shows",
		State: fulfillment.IntentVerifying, PolicyVersion: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := fulfillRepo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, InfoHash: "h", DownloaderHash: "h", State: fulfillment.AttemptVerified, Reason: "seed", PolicyVersion: 1}
	if err := fulfillRepo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}

	siblingPlan := &fulfillment.ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: "/downloads/S01E01.mkv", DestinationPath: "/media/Blue.Lock.S01E01.mkv", RequestedMode: "hardlink", EffectiveMode: "hardlink", SizeBytes: 10, State: "committed", CreatedAt: now, UpdatedAt: now}
	if err := fulfillRepo.CreateImportPlan(siblingPlan); err != nil {
		t.Fatal(err)
	}
	sibling := &fulfillment.ImportedMediaFile{
		IntentID: intent.ID, AttemptID: attempt.ID, ImportPlanID: siblingPlan.ID, Path: "/media/Blue.Lock.S01E01.mkv",
		Episodes: []parser.EpisodeRef{{Season: 1, Episode: 1}}, ImportedAt: now,
	}
	if err := fulfillRepo.CreateImportedMediaFile(sibling); err != nil {
		t.Fatal(err)
	}

	tx, err := db.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := committer.CommitImportedMedia(nil, tx, sibling); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	if got, err := showsRepo.CurrentEpisodeQualityVersion(intent.ID); err != nil {
		t.Fatal(err)
	} else if got != nil {
		t.Fatalf("current version = %+v, want none: a sibling's file must not become this intent's current version", got)
	}

	ownerPlan := &fulfillment.ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: "/downloads/S01E02.mkv", DestinationPath: "/media/Blue.Lock.S01E02.mkv", RequestedMode: "hardlink", EffectiveMode: "hardlink", SizeBytes: 10, State: "committed", CreatedAt: now, UpdatedAt: now}
	if err := fulfillRepo.CreateImportPlan(ownerPlan); err != nil {
		t.Fatal(err)
	}
	owner := &fulfillment.ImportedMediaFile{
		IntentID: intent.ID, AttemptID: attempt.ID, ImportPlanID: ownerPlan.ID, Path: "/media/Blue.Lock.S01E02.mkv",
		Episodes: []parser.EpisodeRef{{Season: 1, Episode: 2}}, ImportedAt: now,
	}
	if err := fulfillRepo.CreateImportedMediaFile(owner); err != nil {
		t.Fatal(err)
	}
	tx2, err := db.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := committer.CommitImportedMedia(nil, tx2, owner); err != nil {
		t.Fatal(err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatal(err)
	}

	got, err := showsRepo.CurrentEpisodeQualityVersion(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.ImportedMediaID != owner.ID {
		t.Fatalf("current version = %+v, want the owner's own file %d", got, owner.ID)
	}
}

// Startup recovery must clear a current version that points at a sibling's pack file, which would
// otherwise block re-selection forever.
func TestRecoverNonCoveringCurrentVersionsClearsPoisonedRow(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	showsRepo := NewRepository(db)
	fulfillRepo := fulfillment.NewRepository(db.DB)
	qualitySvc := quality.NewService(quality.NewRepository(db))
	committer, err := NewQualityImportCommitter(showsRepo, fulfillRepo, qualitySvc)
	if err != nil {
		t.Fatal(err)
	}

	show := &Show{TmdbID: 131041, Title: "Blue Lock", Year: 2022, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll, WatchOrder: WatchOrderStandard, Status: "Ended"}
	if err := showsRepo.Create(show); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	intent := &fulfillment.Intent{
		MediaType: fulfillment.MediaTypeEpisode, ExternalKey: fmt.Sprintf("tmdb:%d:s1e2", show.TmdbID),
		Title: "Blue Lock S01E02", Year: 2022, QualityProfileID: 1, RootFolderPath: "/shows",
		State: fulfillment.IntentWanted, PolicyVersion: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := fulfillRepo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, InfoHash: "h", DownloaderHash: "h", State: fulfillment.AttemptFailed, Reason: "seed", PolicyVersion: 1}
	if err := fulfillRepo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	plan := &fulfillment.ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: "/downloads/S01E01.mkv", DestinationPath: "/media/Blue.Lock.S01E01.mkv", RequestedMode: "hardlink", EffectiveMode: "hardlink", SizeBytes: 10, State: "committed", CreatedAt: now, UpdatedAt: now}
	if err := fulfillRepo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	sibling := &fulfillment.ImportedMediaFile{
		IntentID: intent.ID, AttemptID: attempt.ID, ImportPlanID: plan.ID, Path: "/media/Blue.Lock.S01E01.mkv",
		Episodes: []parser.EpisodeRef{{Season: 1, Episode: 1}}, ImportedAt: now,
	}
	if err := fulfillRepo.CreateImportedMediaFile(sibling); err != nil {
		t.Fatal(err)
	}
	// Write the row directly, bypassing CommitImportedMedia's guard.
	tx, err := db.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	poisoned := &EpisodeQualityVersion{IntentID: intent.ID, AttemptID: attempt.ID, ImportedMediaID: sibling.ID, QualityID: 1, ParsedEvidence: []byte(`{}`), CreatedAt: now}
	if err := showsRepo.RecordEpisodeQualityVersionTx(tx, poisoned); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if current, err := showsRepo.CurrentEpisodeQualityVersion(intent.ID); err != nil || current == nil {
		t.Fatalf("setup: poisoned row not current: %v, %v", current, err)
	}

	n, err := committer.RecoverNonCoveringCurrentVersions()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("recovered = %d, want 1", n)
	}
	if current, err := showsRepo.CurrentEpisodeQualityVersion(intent.ID); err != nil {
		t.Fatal(err)
	} else if current != nil {
		t.Fatalf("current version = %+v, want none: the poisoned row must be cleared", current)
	}
}
