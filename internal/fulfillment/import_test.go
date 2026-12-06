package fulfillment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type importNotifier struct {
	calls int
	err   error
}

type failingImportCommitter struct{ err error }

func (c failingImportCommitter) CommitImportedMedia(context.Context, *sql.Tx, *ImportedMediaFile) error {
	return c.err
}

type importPostCommitter struct{ calls int }

func (c *importPostCommitter) ImportPostCommitted(context.Context, *ImportedMediaFile) error {
	c.calls++
	return nil
}

type observingFileSystem struct {
	FileSystem
	onLink func() error
}

func (fs observingFileSystem) Link(oldname, newname string) error {
	if fs.onLink != nil {
		if err := fs.onLink(); err != nil {
			return err
		}
	}
	return fs.FileSystem.Link(oldname, newname)
}

func (n *importNotifier) ImportCommitted(context.Context, *ImportedMediaFile) error {
	n.calls++
	return n.err
}

func newImportFixture(t *testing.T) (*Repository, *Engine, *fakeClock, *Importer, *Intent, *DownloadAttempt, string) {
	t.Helper()
	repo, engine, clock, _ := newEngineFixture(t)
	root := t.TempDir()
	intent := newIntent(MediaTypeMovie, "import")
	intent.Title, intent.Year, intent.RootFolderPath = "Test Movie", 2026, filepath.Join(root, "library")
	intent.State, intent.Reason = IntentVerifying, ReasonAttemptObservedComplete
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	attempt := &DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, State: AttemptVerified, Reason: ReasonAttemptVerificationPassed, PolicyVersion: 1}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "download", "Test.Movie.2026.mkv")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("verified content"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateVerifiedMediaFile(&VerifiedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID, Path: source, SizeBytes: info.Size(), Kind: "movie", VerifiedAt: clock.Now()}); err != nil {
		t.Fatal(err)
	}
	importer, err := NewImporter(repo, engine, clock, DefaultImportPolicy())
	if err != nil {
		t.Fatal(err)
	}
	return repo, engine, clock, importer, intent, attempt, source
}

func TestImporterHardlinksThenCommitsAvailabilityAtomically(t *testing.T) {
	repo, _, _, importer, intent, attempt, source := newImportFixture(t)
	file, err := importer.Import(context.Background(), attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if file.Mode != ImportModeHardlink || file.Path == source {
		t.Fatalf("imported file = %#v", file)
	}
	if got, err := repo.GetAttempt(attempt.ID); err != nil || got.State != AttemptImported {
		t.Fatalf("attempt = %#v, %v", got, err)
	}
	if got, err := repo.GetIntent(intent.ID); err != nil || got.State != IntentFulfilled {
		t.Fatalf("intent = %#v, %v", got, err)
	}
	if _, err := os.Stat(file.Path); err != nil {
		t.Fatal(err)
	}
	plan, err := repo.GetImportPlanByAttempt(attempt.ID)
	if err != nil || plan.State != "committed" {
		t.Fatalf("plan = %#v, %v", plan, err)
	}
}

func TestImporterReplayDoesNotRepeatPostCommitEffects(t *testing.T) {
	repo, _, _, importer, _, attempt, _ := newImportFixture(t)
	postCommitter := &importPostCommitter{}
	importer.SetPostCommitter(postCommitter)

	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
	if err := importer.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
	if postCommitter.calls != 1 {
		t.Fatalf("post-commit calls = %d, want 1 for the new commit only", postCommitter.calls)
	}
	if _, err := repo.GetImportedMediaByAttempt(attempt.ID); err != nil {
		t.Fatalf("replay lost committed import: %v", err)
	}
}

func TestImporterRollsBackAvailabilityWhenTransactionalProjectionFails(t *testing.T) {
	repo, _, _, importer, intent, attempt, _ := newImportFixture(t)
	importer.SetCommitter(failingImportCommitter{err: errors.New("quality version write failed")})

	if _, err := importer.Import(context.Background(), attempt.ID); err == nil {
		t.Fatal("import committed despite transactional projection failure")
	}
	if got, err := repo.GetAttempt(attempt.ID); err != nil || got.State != AttemptVerified {
		t.Fatalf("attempt = %#v, %v", got, err)
	}
	if got, err := repo.GetIntent(intent.ID); err != nil || got.State != IntentVerifying {
		t.Fatalf("intent = %#v, %v", got, err)
	}
	if _, err := repo.GetImportedMediaByAttempt(attempt.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("imported media after rollback = %v", err)
	}
	plan, err := repo.GetImportPlanByAttempt(attempt.ID)
	if err != nil || plan.State != "visible" {
		t.Fatalf("plan = %#v, %v", plan, err)
	}
}

func TestImporterCollisionRetainsSourceAndNeverFulfills(t *testing.T) {
	repo, _, _, importer, intent, attempt, source := newImportFixture(t)
	destination, err := importDestination(intent, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Import(context.Background(), attempt.ID); err == nil {
		t.Fatal("collision imported")
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("source lost: %v", err)
	}
	if got, _ := repo.GetIntent(intent.ID); got.State == IntentFulfilled {
		t.Fatal("collision fulfilled intent")
	}
	plan, err := repo.GetImportPlanByAttempt(attempt.ID)
	if err != nil || plan.State != "failed" || plan.FailureReason == "" {
		t.Fatalf("plan = %#v, %v", plan, err)
	}
}

func TestImporterPersistsStagingPathWhenPlanIsCreated(t *testing.T) {
	repo, _, _, importer, _, attempt, _ := newImportFixture(t)
	if _, err := repo.db.Exec(`CREATE TRIGGER require_import_staging_path
		BEFORE INSERT ON fulfillment_import_plans
		WHEN NEW.staging_path = ''
		BEGIN SELECT RAISE(ABORT, 'staging path is required'); END`); err != nil {
		t.Fatal(err)
	}
	plan, err := importer.plan(context.Background(), attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if plan.StagingPath == "" {
		t.Fatal("plan has no staging path")
	}
}

func TestImporterDoesNotReconcileFailedCollisionPlan(t *testing.T) {
	repo, _, clock, importer, intent, attempt, source := newImportFixture(t)
	destination, err := importDestination(intent, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, content, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	plan := &ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: source, DestinationPath: destination, StagingPath: destination + ".partial", SizeBytes: info.Size(), State: "failed", FailureReason: "destination_collision", CreatedAt: clock.Now(), UpdatedAt: clock.Now()}
	if err := repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	if err := importer.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetIntent(intent.ID); got.State == IntentFulfilled {
		t.Fatal("foreign collision was reconciled as fulfillment")
	}
}

func TestImporterRejectsFailedPlanDirectAndScheduledReplays(t *testing.T) {
	repo, _, clock, importer, intent, attempt, source := newImportFixture(t)
	destination, err := importDestination(intent, source)
	if err != nil {
		t.Fatal(err)
	}
	plan := &ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: source, DestinationPath: destination, StagingPath: destination + ".partial", RequestedMode: ImportModeCopy, EffectiveMode: ImportModeCopy, SizeBytes: int64(len("verified content")), State: "failed", FailureReason: "disk full", CreatedAt: clock.Now(), UpdatedAt: clock.Now()}
	if err := repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Import(context.Background(), attempt.ID); err == nil {
		t.Fatal("direct replay resumed failed import plan")
	}
	if err := importer.handle(context.Background(), &WorkItem{IntentID: intent.ID}); err == nil {
		t.Fatal("scheduled replay resumed failed import plan")
	}
	if _, err := os.Stat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed plan published destination: %v", err)
	}
	if got, err := repo.GetImportPlanByAttempt(attempt.ID); err != nil || got.State != "failed" {
		t.Fatalf("plan = %#v, %v", got, err)
	}
}

func TestImporterDoesNotCommitPlannedOrStagedPlanWithoutVisibleTarget(t *testing.T) {
	for _, state := range []string{"planned", "staged"} {
		t.Run(state, func(t *testing.T) {
			repo, _, clock, importer, intent, attempt, source := newImportFixture(t)
			destination, err := importDestination(intent, source)
			if err != nil {
				t.Fatal(err)
			}
			plan := &ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: source, DestinationPath: destination, StagingPath: destination + ".partial", RequestedMode: ImportModeCopy, EffectiveMode: ImportModeCopy, SizeBytes: int64(len("verified content")), State: state, CreatedAt: clock.Now(), UpdatedAt: clock.Now()}
			if err := repo.CreateImportPlan(plan); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(source); err != nil {
				t.Fatal(err)
			}
			if _, err := importer.Import(context.Background(), attempt.ID); err == nil {
				t.Fatal("missing source committed non-visible import plan")
			}
			if got, err := repo.GetAttempt(attempt.ID); err != nil || got.State != AttemptVerified {
				t.Fatalf("attempt = %#v, %v", got, err)
			}
			if got, err := repo.GetIntent(intent.ID); err != nil || got.State != IntentVerifying {
				t.Fatalf("intent = %#v, %v", got, err)
			}
		})
	}
}

func TestImporterFsyncFailureAfterPublicationRemainsRecoverable(t *testing.T) {
	repo, engine, clock, importer, intent, attempt, _ := newImportFixture(t)
	importer.syncDir = func(string) error { return errors.New("fsync failed") }
	if _, err := importer.Import(context.Background(), attempt.ID); err == nil {
		t.Fatal("import succeeded despite fsync failure")
	}
	plan, err := repo.GetImportPlanByAttempt(attempt.ID)
	if err != nil || plan.State != "visible" {
		t.Fatalf("plan after publication failure = %#v, %v", plan, err)
	}
	if _, err := os.Stat(plan.DestinationPath); err != nil {
		t.Fatalf("published destination missing: %v", err)
	}
	restarted, err := NewImporter(repo, engine, clock, DefaultImportPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.GetIntent(intent.ID); err != nil || got.State != IntentFulfilled {
		t.Fatalf("intent after restart = %#v, %v", got, err)
	}
}

func TestImporterPersistsHardlinkModeBeforePublication(t *testing.T) {
	repo, _, _, importer, _, attempt, _ := newImportFixture(t)
	importer.SetFileSystem(observingFileSystem{
		FileSystem: osFileSystem{},
		onLink: func() error {
			plan, err := repo.GetImportPlanByAttempt(attempt.ID)
			if err != nil {
				return err
			}
			if plan.EffectiveMode != ImportModeHardlink {
				return fmt.Errorf("effective mode at publication = %q", plan.EffectiveMode)
			}
			return nil
		},
	})
	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
}

func TestImporterRejectsDestinationSymlinkEscape(t *testing.T) {
	repo, _, _, importer, intent, attempt, source := newImportFixture(t)
	destination, err := importDestination(intent, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(source, destination); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Import(context.Background(), attempt.ID); err == nil {
		t.Fatal("symlink escape imported")
	}
	if got, _ := repo.GetIntent(intent.ID); got.State == IntentFulfilled {
		t.Fatal("symlink escape fulfilled intent")
	}
}

func TestImporterDiskFullRetainsSourceAndRecordsFailure(t *testing.T) {
	repo, _, _, importer, _, attempt, source := newImportFixture(t)
	importer.policy.Mode = ImportModeCopy
	importer.SetFreeSpaceChecker(func(string) (uint64, error) { return 1, nil })
	if _, err := importer.Import(context.Background(), attempt.ID); err == nil {
		t.Fatal("disk-full import succeeded")
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("disk-full lost source: %v", err)
	}
	plan, err := repo.GetImportPlanByAttempt(attempt.ID)
	if err != nil || plan.State != "failed" || !strings.Contains(plan.FailureReason, "insufficient free space") {
		t.Fatalf("plan = %#v, %v", plan, err)
	}
}

func TestImporterStagedCopyPublishesWithoutReplacing(t *testing.T) {
	_, _, _, importer, _, attempt, source := newImportFixture(t)
	importer.policy.Mode = ImportModeCopy
	file, err := importer.Import(context.Background(), attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if file.Mode != ImportModeCopy {
		t.Fatalf("mode = %q", file.Mode)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("copy removed source: %v", err)
	}
	content, err := os.ReadFile(file.Path)
	if err != nil || string(content) != "verified content" {
		t.Fatalf("copy content = %q, %v", content, err)
	}
}

func TestImporterSyncsDestinationDirectoryBeforeCommit(t *testing.T) {
	_, _, _, importer, _, attempt, _ := newImportFixture(t)
	var synced string
	importer.syncDir = func(path string) error {
		synced = path
		return nil
	}
	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
	if synced == "" {
		t.Fatal("destination directory was not synced before commit")
	}
}

func TestImporterReconcilesVisibleTargetAfterRestart(t *testing.T) {
	repo, engine, clock, importer, intent, attempt, source := newImportFixture(t)
	destination, err := importDestination(intent, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(source, destination); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	plan := &ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: source, DestinationPath: destination, StagingPath: destination + ".partial", RequestedMode: ImportModeAuto, EffectiveMode: ImportModeHardlink, SizeBytes: info.Size(), State: "visible", CreatedAt: clock.Now(), UpdatedAt: clock.Now()}
	if err := repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	// A new importer models a process restart with the same durable repository.
	restarted, err := NewImporter(repo, engine, clock, DefaultImportPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetIntent(intent.ID); got.State != IntentFulfilled {
		t.Fatalf("intent after restart = %s", got.State)
	}
	if got, err := importer.Import(context.Background(), attempt.ID); err != nil || got.ImportPlanID != plan.ID {
		t.Fatalf("replay = %#v, %v", got, err)
	}
}

func TestImporterCancellationConcurrencyAndNotificationFailureStaySafe(t *testing.T) {
	repo, _, _, importer, intent, attempt, source := newImportFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := importer.Import(ctx, attempt.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel err = %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("cancel lost source: %v", err)
	}
	notifier := &importNotifier{err: errors.New("provider down")}
	importer.SetNotifier(notifier)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := importer.Import(context.Background(), attempt.ID); errs <- err }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
	if notifier.calls != 1 {
		t.Fatalf("notifications = %d, want one committed notification", notifier.calls)
	}
	if got, _ := repo.GetIntent(intent.ID); got.State != IntentFulfilled {
		t.Fatal("replay notification failure changed commit")
	}
}

func TestImporterCancelsStagedPlanWithoutPublishingOrFulfilling(t *testing.T) {
	repo, _, clock, importer, intent, attempt, source := newImportFixture(t)
	destination, err := importDestination(intent, source)
	if err != nil {
		t.Fatal(err)
	}
	staging := destination + ".arrgo-staged.partial"
	if err := os.MkdirAll(filepath.Dir(staging), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staging, []byte("owned staging data"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	plan := &ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: source, DestinationPath: destination, StagingPath: staging, RequestedMode: ImportModeCopy, EffectiveMode: ImportModeCopy, SizeBytes: info.Size(), State: "staged", CreatedAt: clock.Now(), UpdatedAt: clock.Now()}
	if err := repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := importer.run(ctx, plan); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel err = %v", err)
	}
	if _, err := os.Stat(staging); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging path remains: %v", err)
	}
	if _, err := os.Stat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination published: %v", err)
	}
	if got, _ := repo.GetIntent(intent.ID); got.State == IntentFulfilled {
		t.Fatal("cancelled import fulfilled intent")
	}
	if got, err := repo.GetImportPlanByAttempt(attempt.ID); err != nil || got.State != "failed" || got.FailureReason != "cancelled" {
		t.Fatalf("plan = %#v, %v", got, err)
	}
}

func TestImporterCancelsVisiblePlanBeforeCommit(t *testing.T) {
	repo, _, clock, importer, intent, attempt, source := newImportFixture(t)
	destination, err := importDestination(intent, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(source, destination); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	plan := &ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: source, DestinationPath: destination, StagingPath: destination + ".partial", RequestedMode: ImportModeHardlink, EffectiveMode: ImportModeHardlink, SizeBytes: info.Size(), State: "visible", CreatedAt: clock.Now(), UpdatedAt: clock.Now()}
	if err := repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := importer.run(ctx, plan); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel err = %v", err)
	}
	if _, err := os.Stat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("visible destination remains: %v", err)
	}
	if got, _ := repo.GetIntent(intent.ID); got.State == IntentFulfilled {
		t.Fatal("cancelled visible import fulfilled intent")
	}
}
