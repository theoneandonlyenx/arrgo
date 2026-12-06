package fulfillment

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

type tvSourceSpec struct {
	name string
	eps  []parser.EpisodeRef
}

func newTVImportFixture(t *testing.T, key string, sources []tvSourceSpec) (*Repository, *Engine, *fakeClock, *Importer, *Intent, *DownloadAttempt, string) {
	t.Helper()
	repo, engine, clock, _ := newEngineFixture(t)
	root := t.TempDir()
	intent := newIntent(MediaTypeEpisode, key)
	intent.Title, intent.Year, intent.RootFolderPath = "Test Show S01E01", 2026, filepath.Join(root, "library")
	intent.State, intent.Reason = IntentVerifying, ReasonAttemptObservedComplete
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	attempt := &DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, State: AttemptVerified, Reason: ReasonAttemptVerificationPassed, PolicyVersion: 1}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	dl := filepath.Join(root, "download")
	if err := os.MkdirAll(dl, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, spec := range sources {
		src := filepath.Join(dl, spec.name)
		if err := os.WriteFile(src, []byte("verified content"), 0o644); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.CreateVerifiedMediaFile(&VerifiedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID, Path: src, SizeBytes: info.Size(), Kind: "episode", Episodes: spec.eps, VerifiedAt: clock.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	importer, err := NewImporter(repo, engine, clock, DefaultImportPolicy())
	if err != nil {
		t.Fatal(err)
	}
	return repo, engine, clock, importer, intent, attempt, dl
}

func TestImporterTVPackCreatesPerFilePlansAndRecordsEpisodes(t *testing.T) {
	repo, _, _, importer, intent, attempt, _ := newTVImportFixture(t, "tmdb:1:s1e1", []tvSourceSpec{
		{name: "Test.Show.S01E01.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 1}}},
		{name: "Test.Show.S01E02.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 2}}},
	})
	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
	plans, err := repo.ListImportPlansByAttempt(attempt.ID)
	if err != nil || len(plans) != 2 {
		t.Fatalf("plans = %d (%v), want 2", len(plans), err)
	}
	for _, plan := range plans {
		if plan.State != "committed" {
			t.Fatalf("plan %d state = %s", plan.ID, plan.State)
		}
	}
	imported := make(map[string]bool)
	seen := make(map[string]bool)
	for _, plan := range plans {
		if seen[plan.DestinationPath] {
			t.Fatalf("duplicate destination %q", plan.DestinationPath)
		}
		seen[plan.DestinationPath] = true
		file, err := repo.GetImportedMediaByPlan(plan.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(file.Episodes) != 1 {
			t.Fatalf("imported episodes = %d, want 1", len(file.Episodes))
		}
		imported[fmt.Sprintf("%d:%d", file.Episodes[0].Season, file.Episodes[0].Episode)] = true
		if _, err := os.Stat(file.Path); err != nil {
			t.Fatalf("committed path %s missing: %v", file.Path, err)
		}
	}
	if !imported["1:1"] || !imported["1:2"] {
		t.Fatalf("imported episodes = %v, want 1:1 and 1:2", imported)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptImported {
		t.Fatalf("attempt state = %s", got.State)
	}
	if got, _ := repo.GetIntent(intent.ID); got.State != IntentFulfilled {
		t.Fatalf("intent state = %s", got.State)
	}
}

func TestImporterTVMultiEpisodeFileRecordsAllClaimedEpisodes(t *testing.T) {
	repo, _, _, importer, intent, attempt, _ := newTVImportFixture(t, "tmdb:1:s1e1", []tvSourceSpec{
		{name: "Test.Show.S01E01E02.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}}},
	})
	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
	plans, err := repo.ListImportPlansByAttempt(attempt.ID)
	if err != nil || len(plans) != 1 {
		t.Fatalf("plans = %d (%v), want 1", len(plans), err)
	}
	file, err := repo.GetImportedMediaByPlan(plans[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(file.Episodes) != 2 || file.Episodes[0] != (parser.EpisodeRef{Season: 1, Episode: 1}) || file.Episodes[1] != (parser.EpisodeRef{Season: 1, Episode: 2}) {
		t.Fatalf("imported episodes = %#v", file.Episodes)
	}
	want := filepath.Join(intent.RootFolderPath, "Test Show", "Season 1", "Test Show - S01E01-E02.mkv")
	if file.Path != want {
		t.Fatalf("destination = %q, want %q", file.Path, want)
	}
}

func TestImporterTVPartialPackFailureKeepsCommittedFiles(t *testing.T) {
	repo, _, _, importer, intent, attempt, _ := newTVImportFixture(t, "tmdb:1:s1e1", []tvSourceSpec{
		{name: "Test.Show.S01E01.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 1}}},
		{name: "Test.Show.S01E02.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 2}}},
	})
	importer.policy = ImportPolicy{Version: 1, Mode: ImportModeHardlink}
	links := 0
	importer.SetFileSystem(observingFileSystem{FileSystem: importer.fs, onLink: func() error {
		links++
		if links == 2 {
			return os.ErrPermission
		}
		return nil
	}})

	if _, err := importer.Import(context.Background(), attempt.ID); err == nil {
		t.Fatal("expected partial-pack import failure")
	}
	plans, err := repo.ListImportPlansByAttempt(attempt.ID)
	if err != nil || len(plans) != 2 {
		t.Fatalf("plans = %d (%v), want 2", len(plans), err)
	}
	committed, failed := 0, 0
	for _, plan := range plans {
		switch plan.State {
		case "committed":
			committed++
		case "failed":
			failed++
		default:
			t.Fatalf("plan %d state = %s", plan.ID, plan.State)
		}
	}
	if committed != 1 || failed != 1 {
		t.Fatalf("committed=%d failed=%d, want one of each (partial pack)", committed, failed)
	}
	if got, _ := repo.GetIntent(intent.ID); got.State != IntentFulfilled {
		t.Fatalf("intent state = %s, first committed file must fulfill the intent", got.State)
	}
	// A retry re-runs only non-terminal plans: the committed one is a no-op and
	// the failed one is skipped, so it must succeed without re-committing.
	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	after, _ := repo.ListImportPlansByAttempt(attempt.ID)
	if len(after) != 2 {
		t.Fatalf("retry changed plan count to %d", len(after))
	}
}

func TestImporterTVOwnerIntentNotFulfilledBySiblingFile(t *testing.T) {
	repo, _, _, importer, intent, attempt, _ := newTVImportFixture(t, "tmdb:1:s1e2", []tvSourceSpec{
		{name: "Test.Show.S01E01.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 1}}},
		{name: "Test.Show.S01E02.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 2}}},
	})
	importer.policy = ImportPolicy{Version: 1, Mode: ImportModeHardlink}
	links := 0
	importer.SetFileSystem(observingFileSystem{FileSystem: importer.fs, onLink: func() error {
		links++
		if links == 2 {
			return os.ErrPermission
		}
		return nil
	}})

	// The owner intent targets S01E02. The sibling S01E01 file commits first
	// but must NOT fulfill the intent; the covering S01E02 file then fails, so
	// the attempt fails and the intent returns to attempting instead of being
	// falsely fulfilled by the arbitrary first committed file.
	if _, err := importer.Import(context.Background(), attempt.ID); err == nil {
		t.Fatal("expected import failure on the covering file")
	}
	if got, _ := repo.GetIntent(intent.ID); got.State == IntentFulfilled {
		t.Fatalf("intent fulfilled by a sibling file (state %s)", got.State)
	}
	if got, _ := repo.GetIntent(intent.ID); got.State != IntentAttempting {
		t.Fatalf("intent state = %s, want attempting after covering file failed", got.State)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptFailed {
		t.Fatalf("attempt state = %s, want failed", got.State)
	}
	state, err := repo.ImportBatchState(attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state != ImportBatchPartial {
		t.Fatalf("batch state = %s, want partial", state)
	}
	// The committed sibling file is preserved (partial-pack import).
	plans, err := repo.ListImportPlansByAttempt(attempt.ID)
	if err != nil || len(plans) != 2 {
		t.Fatalf("plans = %d (%v), want 2", len(plans), err)
	}
	for _, plan := range plans {
		if plan.State == "committed" {
			file, err := repo.GetImportedMediaByPlan(plan.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(file.Path); err != nil {
				t.Fatalf("committed path %s missing: %v", file.Path, err)
			}
		}
	}
}

// Plans commit in path order, so the owner's file (S01E02) commits after a
// sibling (S01E01); the earlier non-covering commit must not fail the attempt.
func TestImporterTVOwnerCoveringFileCommitsAfterEarlierSiblingSucceeds(t *testing.T) {
	repo, _, _, importer, intent, attempt, _ := newTVImportFixture(t, "tmdb:1:s1e2", []tvSourceSpec{
		{name: "Test.Show.S01E01.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 1}}},
		{name: "Test.Show.S01E02.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 2}}},
	})
	var retried []int64
	importer.SetRetryScheduler(func(id int64) error { retried = append(retried, id); return nil })

	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetIntent(intent.ID); got.State != IntentFulfilled {
		t.Fatalf("intent state = %s, want fulfilled by its own covering file", got.State)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptImported {
		t.Fatalf("attempt state = %s, want imported", got.State)
	}
	if len(retried) != 0 {
		t.Fatalf("retried = %v, want none: the batch had a covering file, it must not be treated as a failure", retried)
	}
	plans, err := repo.ListImportPlansByAttempt(attempt.ID)
	if err != nil || len(plans) != 2 {
		t.Fatalf("plans = %d (%v), want 2", len(plans), err)
	}
	for _, plan := range plans {
		if plan.State != "committed" {
			t.Fatalf("plan %d state = %s, want committed", plan.ID, plan.State)
		}
	}
}

// A pack whose committed files all belong to siblings must fail the attempt and
// return the intent to attempting so retry restarts search.
func TestImporterMarksNonCoveringAttemptFailedAndSchedulesRetry(t *testing.T) {
	repo, _, _, importer, intent, attempt, _ := newTVImportFixture(t, "tmdb:1:s1e2", []tvSourceSpec{
		{name: "Test.Show.S01E01.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 1}}},
	})
	var retried []int64
	importer.SetRetryScheduler(func(id int64) error { retried = append(retried, id); return nil })

	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptFailed {
		t.Fatalf("attempt state = %s, want failed (verified content never covered this intent)", got.State)
	}
	if got, _ := repo.GetIntent(intent.ID); got.State != IntentAttempting {
		t.Fatalf("intent state = %s, want attempting, not stranded at verifying", got.State)
	}
	if len(retried) != 1 || retried[0] != intent.ID {
		t.Fatalf("retried = %v, want [%d]", retried, intent.ID)
	}
}

// One sibling's failure must not stop the owner's later covering file from
// importing in the same pass; the work-item retry budget is bounded.
func TestImporterTVOwnerFileStillImportsAfterEarlierSiblingFailure(t *testing.T) {
	repo, _, _, importer, intent, attempt, _ := newTVImportFixture(t, "tmdb:1:s1e2", []tvSourceSpec{
		{name: "Test.Show.S01E01.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 1}}}, // sibling, sorts first
		{name: "Test.Show.S01E02.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 2}}}, // owner
	})
	importer.policy = ImportPolicy{Version: 1, Mode: ImportModeHardlink}
	links := 0
	importer.SetFileSystem(observingFileSystem{FileSystem: importer.fs, onLink: func() error {
		links++
		if links == 1 {
			// The sibling (already present elsewhere, or any other transient
			// per-file fault) fails first.
			return os.ErrPermission
		}
		return nil
	}})

	if _, err := importer.Import(context.Background(), attempt.ID); err == nil {
		t.Fatal("expected the sibling's failure to surface")
	}
	// The owner's own covering file must still have been attempted and
	// committed in this same pass, even though it was ordered after the
	// failing sibling.
	if got, _ := repo.GetIntent(intent.ID); got.State != IntentFulfilled {
		t.Fatalf("intent state = %s, want fulfilled: the owner's file must import despite an earlier sibling failure", got.State)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptImported {
		t.Fatalf("attempt state = %s, want imported", got.State)
	}
	plans, err := repo.ListImportPlansByAttempt(attempt.ID)
	if err != nil || len(plans) != 2 {
		t.Fatalf("plans = %d (%v), want 2", len(plans), err)
	}
	committed, failed := 0, 0
	for _, plan := range plans {
		switch plan.State {
		case "committed":
			committed++
		case "failed":
			failed++
		default:
			t.Fatalf("plan %d state = %s", plan.ID, plan.State)
		}
	}
	if committed != 1 || failed != 1 {
		t.Fatalf("committed=%d failed=%d, want one of each in a single pass", committed, failed)
	}
}

// Startup recovery repairs an attempt left verified (intent verifying) after
// committing only a sibling file.
func TestRecoverNonCoveringVerifiedAttemptsFixesStrandedIntent(t *testing.T) {
	repo, _, clock, importer, intent, attempt, dl := newTVImportFixture(t, "tmdb:1:s1e2", []tvSourceSpec{
		{name: "Test.Show.S01E01.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 1}}},
	})
	src := filepath.Join(dl, "Test.Show.S01E01.mkv")
	plan := &ImportPlan{
		IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: src,
		DestinationPath: filepath.Join(intent.RootFolderPath, "committed.mkv"),
		RequestedMode:   ImportModeHardlink, EffectiveMode: ImportModeHardlink, SizeBytes: 10,
		State: "committed", CreatedAt: clock.Now(), UpdatedAt: clock.Now(),
	}
	if err := repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	file := &ImportedMediaFile{
		IntentID: intent.ID, AttemptID: attempt.ID, ImportPlanID: plan.ID, SourcePath: src,
		Path: plan.DestinationPath, SizeBytes: 10, Mode: ImportModeHardlink,
		Episodes: []parser.EpisodeRef{{Season: 1, Episode: 1}}, ImportedAt: clock.Now(),
	}
	if err := repo.CreateImportedMediaFile(file); err != nil {
		t.Fatal(err)
	}

	var retried []int64
	importer.SetRetryScheduler(func(id int64) error { retried = append(retried, id); return nil })

	n, err := importer.RecoverNonCoveringVerifiedAttempts()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("recovered = %d, want 1", n)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptFailed {
		t.Fatalf("attempt state = %s, want failed", got.State)
	}
	if got, _ := repo.GetIntent(intent.ID); got.State != IntentAttempting {
		t.Fatalf("intent state = %s, want attempting, not stranded at verifying", got.State)
	}
	if len(retried) != 1 || retried[0] != intent.ID {
		t.Fatalf("retried = %v, want [%d]", retried, intent.ID)
	}
}

func TestImporterTVRestartResumesWithFreshInstance(t *testing.T) {
	repo, engine, clock, _, intent, attempt, _ := newTVImportFixture(t, "tmdb:1:s1e1", []tvSourceSpec{
		{name: "Test.Show.S01E01.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 1}}},
		{name: "Test.Show.S01E02.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 2}}},
	})

	// First instance fails mid-pack: file 1 commits, file 2's plan fails.
	first, err := NewImporter(repo, engine, clock, DefaultImportPolicy())
	if err != nil {
		t.Fatal(err)
	}
	first.policy = ImportPolicy{Version: 1, Mode: ImportModeHardlink}
	links := 0
	first.SetFileSystem(observingFileSystem{FileSystem: first.fs, onLink: func() error {
		links++
		if links == 2 {
			return os.ErrPermission
		}
		return nil
	}})
	if _, err := first.Import(context.Background(), attempt.ID); err == nil {
		t.Fatal("expected partial-pack import failure")
	}
	before, _ := repo.ListImportPlansByAttempt(attempt.ID)
	var committedPlan int64
	for _, plan := range before {
		if plan.State == "committed" {
			committedPlan = plan.ID
		}
	}
	if committedPlan == 0 {
		t.Fatal("no committed plan before restart")
	}

	// A fresh importer instance (simulated process restart) re-reads the durable
	// plans: the committed file is a no-op (no re-import) and the failed plan
	// stays failed, so the committed file is not duplicated.
	fresh, err := NewImporter(repo, engine, clock, DefaultImportPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.Import(context.Background(), attempt.ID); err != nil {
		t.Fatalf("fresh instance import failed: %v", err)
	}
	after, _ := repo.ListImportPlansByAttempt(attempt.ID)
	if len(after) != 2 {
		t.Fatalf("restart changed plan count to %d", len(after))
	}
	for _, plan := range after {
		if plan.ID == committedPlan && plan.State != "committed" {
			t.Fatalf("committed plan %d lost state %s", plan.ID, plan.State)
		}
	}
	imported, err := repo.GetImportedMediaByPlan(committedPlan)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(imported.Path); err != nil {
		t.Fatalf("committed path %s missing after restart: %v", imported.Path, err)
	}
	if got, _ := repo.GetIntent(intent.ID); got.State != IntentFulfilled {
		t.Fatalf("intent state = %s, want fulfilled after restart", got.State)
	}
}

func TestImporterBlacklistsReleaseThatCannotCoverIntent(t *testing.T) {
	const hash = "aabbccddeeff00112233445566778899aabbccdd"
	repo, _, _, importer, intent, attempt, _ := newTVImportFixture(t, "tmdb:1:s1e29", []tvSourceSpec{
		{name: "Test.Show.S01E01.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 1}}},
		{name: "Test.Show.S01E02.mkv", eps: []parser.EpisodeRef{{Season: 1, Episode: 2}}},
	})
	if _, err := repo.DB().Exec(`UPDATE fulfillment_download_attempts SET info_hash=? WHERE id=?`, hash, attempt.ID); err != nil {
		t.Fatal(err)
	}
	importer.SetRetryScheduler(func(int64) error { return nil })

	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptFailed {
		t.Fatalf("attempt state = %s, want failed", got.State)
	}
	blacklisted, err := repo.IsHashBlacklisted(intent.ID, hash, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !blacklisted {
		t.Fatal("release that contains no file for this intent's episode must be blacklisted, or retry re-selects it forever")
	}
}
