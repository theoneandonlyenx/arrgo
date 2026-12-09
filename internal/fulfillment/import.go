package fulfillment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/naming"
)

const (
	ImportModeAuto     = "auto"
	ImportModeHardlink = "hardlink"
	ImportModeCopy     = "copy"
	ImportModeMove     = "move"
)

// ImportBatchState is derived from an attempt's per-file plans: a file stays
// unfulfilled until the plan covering the intent's episode commits, so the
// intent is never fulfilled by an arbitrary first file.
const (
	ImportBatchPlanning  = "planning"
	ImportBatchImporting = "importing"
	ImportBatchPartial   = "partial"
	ImportBatchCommitted = "committed"
	ImportBatchFailed    = "failed"
)

// ImportPolicy chooses how verified content is materialized. Move is a copy
// saga plus source cleanup after the durable availability commit.
type ImportPolicy struct {
	Version int
	Mode    string
}

func DefaultImportPolicy() ImportPolicy { return ImportPolicy{Version: 1, Mode: ImportModeAuto} }

func (p ImportPolicy) validate() error {
	if p.Version < 1 {
		return fmt.Errorf("import policy version must be positive")
	}
	switch p.Mode {
	case ImportModeAuto, ImportModeHardlink, ImportModeCopy, ImportModeMove:
		return nil
	}
	return fmt.Errorf("unsupported import mode %q", p.Mode)
}

// ImportNotifier is deliberately post-commit. Providers cannot define import
// truth or roll back a completed filesystem/database saga.
type ImportNotifier interface {
	ImportCommitted(context.Context, *ImportedMediaFile) error
}

type ImportNotifierFunc func(context.Context, *ImportedMediaFile) error

func (f ImportNotifierFunc) ImportCommitted(ctx context.Context, file *ImportedMediaFile) error {
	return f(ctx, file)
}

// ImportPostCommitter runs external post-commit effects for newly committed
// imports. Recovery never replays these effects because notifications and
// events must correspond to one committed transition.
type ImportPostCommitter interface {
	ImportPostCommitted(context.Context, *ImportedMediaFile) error
}

// ImportCommitter adds a projection to the same SQLite transaction that
// records fulfillment availability. It must not perform external side effects.
type ImportCommitter interface {
	CommitImportedMedia(context.Context, *sql.Tx, *ImportedMediaFile) error
}

// ImportPreflight revalidates policy-owned import eligibility. It is called
// before filesystem materialization and again immediately before DB commit.
type ImportPreflight interface {
	ValidateImport(context.Context, int64) error
}

// FileSystem is the adapter boundary for real filesystem behavior and
// deterministic disk, permission, and crash injection tests.
type FileSystem interface {
	Stat(string) (os.FileInfo, error)
	Lstat(string) (os.FileInfo, error)
	ReadDir(string) ([]os.DirEntry, error)
	MkdirAll(string, os.FileMode) error
	Open(string) (*os.File, error)
	OpenFile(string, int, os.FileMode) (*os.File, error)
	Link(string, string) error
	Rename(string, string) error
	Remove(string) error
	SameDevice(string, string) (bool, error)
}

type osFileSystem struct{}

func (osFileSystem) Stat(path string) (os.FileInfo, error)        { return os.Stat(path) }
func (osFileSystem) Lstat(path string) (os.FileInfo, error)       { return os.Lstat(path) }
func (osFileSystem) ReadDir(path string) ([]os.DirEntry, error)   { return os.ReadDir(path) }
func (osFileSystem) MkdirAll(path string, mode os.FileMode) error { return os.MkdirAll(path, mode) }
func (osFileSystem) Open(path string) (*os.File, error)           { return os.Open(path) }
func (osFileSystem) OpenFile(path string, flag int, mode os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag, mode)
}
func (osFileSystem) Link(oldname, newname string) error   { return os.Link(oldname, newname) }
func (osFileSystem) Rename(oldname, newname string) error { return os.Rename(oldname, newname) }
func (osFileSystem) Remove(path string) error             { return os.Remove(path) }
func (osFileSystem) SameDevice(a, b string) (bool, error) {
	var left, right syscall.Stat_t
	if err := syscall.Stat(a, &left); err != nil {
		return false, err
	}
	if err := syscall.Stat(b, &right); err != nil {
		return false, err
	}
	return left.Dev == right.Dev, nil
}

type Importer struct {
	repo          *Repository
	engine        *Engine
	clock         Clock
	policy        ImportPolicy
	fs            FileSystem
	freeBytes     func(string) (uint64, error)
	notifier      ImportNotifier
	postCommitter ImportPostCommitter
	committer     ImportCommitter
	preflight     ImportPreflight
	syncDir       func(string) error
	mu            sync.Mutex
	scheduler     *Scheduler
	downloader    downloader.Client
	// retryScheduler restarts search for an intent whose verified attempt does
	// not cover its own episode; nothing else advances it past that commit.
	retryScheduler func(intentID int64) error
	destinations   DestinationResolver
}

// DestinationResolver names the library file for a verified source. root is
// where the file goes (the intent's root folder on import); the importer
// still checks that the result stays inside it.
type DestinationResolver interface {
	Destination(ctx context.Context, intent *Intent, attemptID int64, source string, eps []parser.EpisodeRef, root string) (string, error)
}

func NewImporter(repo *Repository, engine *Engine, clock Clock, policy ImportPolicy) (*Importer, error) {
	if repo == nil || engine == nil || clock == nil {
		return nil, fmt.Errorf("new importer: repository, engine, and clock are required")
	}
	if err := policy.validate(); err != nil {
		return nil, err
	}
	return &Importer{repo: repo, engine: engine, clock: clock, policy: policy, fs: osFileSystem{}, freeBytes: availableBytes, syncDir: syncDirectory}, nil
}

func (i *Importer) SetFileSystem(fs FileSystem) {
	if fs != nil {
		i.fs = fs
	}
}
func (i *Importer) SetFreeSpaceChecker(check func(string) (uint64, error)) {
	if check != nil {
		i.freeBytes = check
	}
}
func (i *Importer) SetNotifier(notifier ImportNotifier)            { i.notifier = notifier }
func (i *Importer) SetPostCommitter(committer ImportPostCommitter) { i.postCommitter = committer }
func (i *Importer) SetCommitter(committer ImportCommitter)         { i.committer = committer }
func (i *Importer) SetPreflight(preflight ImportPreflight)         { i.preflight = preflight }
func (i *Importer) SetRetryScheduler(f func(intentID int64) error) { i.retryScheduler = f }

// SetDownloader lets superseded-import cleanup remove the previous attempt's
// torrent. Without one the torrent is left in the downloader.
func (i *Importer) SetDownloader(client downloader.Client) { i.downloader = client }

// SetDestinationResolver replaces the default naming (naming.Default from
// intent data alone).
func (i *Importer) SetDestinationResolver(r DestinationResolver) { i.destinations = r }

func (i *Importer) destination(ctx context.Context, intent *Intent, attemptID int64, source string, eps []parser.EpisodeRef) (string, error) {
	if i.destinations == nil {
		if intent.MediaType == MediaTypeMovie {
			return importDestination(intent, source)
		}
		return tvImportDestination(intent, source, eps)
	}
	destination, err := i.destinations.Destination(ctx, intent, attemptID, source, eps, intent.RootFolderPath)
	if err != nil {
		return "", fmt.Errorf("resolve import destination: %w", err)
	}
	return checkDestination(intent.RootFolderPath, destination)
}

// Register restores incomplete filesystem sagas and accepts verified imports.
func (i *Importer) Register(s *Scheduler) error {
	if s == nil {
		return fmt.Errorf("register importer: scheduler is required")
	}
	i.scheduler = s
	s.RegisterHandler(WorkKindTransactionalImport, i.handle)
	if err := i.registerSupersededCleanup(s); err != nil {
		return err
	}
	plans, err := i.repo.ListIncompleteImportPlans()
	if err != nil {
		return err
	}
	for _, plan := range plans {
		if err := i.Schedule(&DownloadAttempt{ID: plan.AttemptID, IntentID: plan.IntentID}); err != nil && !errors.Is(err, ErrDuplicate) {
			return err
		}
	}
	attempts, err := i.repo.ListAttemptsNeedingImport()
	if err != nil {
		return err
	}
	for _, attempt := range attempts {
		if err := i.Schedule(attempt); err != nil && !errors.Is(err, ErrDuplicate) {
			return err
		}
	}
	return nil
}

// Schedule uses the existing per-intent work uniqueness guard.
func (i *Importer) Schedule(attempt *DownloadAttempt) error {
	if i.scheduler == nil {
		return fmt.Errorf("schedule import: importer is not registered")
	}
	_, err := i.scheduler.Enqueue(WorkKindTransactionalImport, attempt.IntentID, []byte(fmt.Sprintf("%d", attempt.ID)), i.clock.Now(), 0)
	return err
}

// ClearFailedPlan lets an operator's "Import again" retry a failed import: a
// failed plan is otherwise final for its attempt. It only clears a plan that
// left nothing behind (no imported file, no staging or destination file), so the
// next plan starts from the verified source; anything else is refused.
func (i *Importer) ClearFailedPlan(attemptID int64) error {
	plan, err := i.repo.GetImportPlanByAttempt(attemptID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if plan.State != "failed" {
		return nil
	}
	for _, path := range []string{plan.StagingPath, plan.DestinationPath} {
		if path == "" {
			continue
		}
		if _, err := i.fs.Lstat(path); err == nil {
			return fmt.Errorf("import %d left %s behind; resolve it before importing again", attemptID, path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return i.repo.DeleteFailedImportPlan(plan.ID)
}

func (i *Importer) handle(ctx context.Context, item *WorkItem) error {
	attempts, err := i.repo.ListAttemptsByIntent(item.IntentID)
	if err != nil {
		return err
	}
	for _, attempt := range attempts {
		if attempt.State == AttemptVerified {
			_, err := i.Import(ctx, attempt.ID)
			return err
		}
	}
	return nil
}

// Import creates or resumes one plan. Cancellation never removes source data
// and visible destinations are reconciled through the guarded DB commit.
func (i *Importer) Import(ctx context.Context, attemptID int64) (*ImportedMediaFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	attempt, err := i.repo.GetAttempt(attemptID)
	if err != nil {
		return nil, err
	}
	intent, err := i.repo.GetIntent(attempt.IntentID)
	if err != nil {
		return nil, err
	}
	if intent.MediaType != MediaTypeMovie {
		return i.importTV(ctx, attempt, intent)
	}
	plan, err := i.plan(ctx, attemptID)
	if err != nil {
		return nil, err
	}
	return i.run(ctx, plan)
}

// importTV imports every verified file of a TV pack attempt. One file's failure
// fails only its plan and committed files persist, so a retry resumes the rest.
// Every plan is tried in the same pass: plans run in path order, so the owner's
// covering file can sort after a failing sibling, and stopping early could
// exhaust the work-item retry budget before reaching it.
func (i *Importer) importTV(ctx context.Context, attempt *DownloadAttempt, intent *Intent) (*ImportedMediaFile, error) {
	plans, err := i.planTV(ctx, attempt, intent)
	if err != nil {
		return nil, err
	}
	var last *ImportedMediaFile
	var firstErr error
	for _, plan := range plans {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, runErr := i.run(ctx, plan)
		if runErr != nil {
			if errors.Is(runErr, context.Canceled) {
				return nil, runErr
			}
			if firstErr == nil {
				firstErr = runErr
			}
			continue
		}
		last = file
	}
	return last, firstErr
}

// planTV creates one import plan per verified source path of the attempt,
// reusing durable non-terminal plans and skipping failed ones.
func (i *Importer) planTV(ctx context.Context, attempt *DownloadAttempt, intent *Intent) ([]*ImportPlan, error) {
	if fenced, err := i.repo.IsImportFenced(intent.ID); err != nil {
		return nil, err
	} else if fenced {
		return nil, fmt.Errorf("import intent %d is fenced by removal", intent.ID)
	}
	existing, err := i.repo.ListImportPlansByAttempt(attempt.ID)
	if err != nil {
		return nil, err
	}
	reusable := make([]*ImportPlan, 0, len(existing)+1)
	byPath := make(map[string]*ImportPlan, len(existing))
	for _, plan := range existing {
		byPath[plan.SourcePath] = plan
		if plan.State != "failed" {
			reusable = append(reusable, plan)
		}
	}
	// The verifying-state gate applies only to fresh plan creation: a resuming
	// attempt may already be imported/fulfilled from an earlier file in the pack.
	if len(reusable) == 0 && intent.State != IntentVerifying {
		return nil, fmt.Errorf("import intent %d is %s, not verifying", intent.ID, intent.State)
	}
	files, err := i.repo.ListVerifiedMediaByIntent(intent.ID)
	if err != nil {
		return nil, err
	}
	now := i.clock.Now()
	for _, file := range files {
		if file.AttemptID != attempt.ID || byPath[file.Path] != nil {
			continue
		}
		destination, err := i.destination(ctx, intent, attempt.ID, file.Path, file.Episodes)
		if err != nil {
			return nil, err
		}
		plan := &ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: file.Path, DestinationPath: destination, StagingPath: fmt.Sprintf("%s.arrgo-attempt-%d.partial", destination, attempt.ID), RequestedMode: i.policy.Mode, SizeBytes: file.SizeBytes, State: "planned", CreatedAt: now, UpdatedAt: now}
		if err := i.repo.CreateImportPlan(plan); err != nil {
			if errors.Is(err, ErrDuplicate) {
				continue
			}
			return nil, err
		}
		byPath[file.Path] = plan
		reusable = append(reusable, plan)
	}
	if len(reusable) == 0 {
		return nil, fmt.Errorf("import attempt %d has no verified source", attempt.ID)
	}
	return reusable, nil
}

// verifiedEpisodesFor returns the claimed episodes of a plan's verified source
// file inside a transaction. The plan row is addressed by ID because a TV
// attempt owns multiple plans.
func verifiedEpisodesFor(tx *Repository, plan *ImportPlan) ([]parser.EpisodeRef, bool) {
	files, err := tx.ListVerifiedMediaByIntent(plan.IntentID)
	if err != nil {
		return nil, false
	}
	for _, file := range files {
		if file.AttemptID == plan.AttemptID && file.Path == plan.SourcePath {
			return file.Episodes, true
		}
	}
	return nil, false
}

// intentEpisode extracts the episode target of a TV intent from its external
// key (tmdb:<show>:s<season>e<episode>). Non-episode intents and malformed
// keys yield ok=false.
func intentEpisode(externalKey string) (season, episode int, ok bool) {
	idx := strings.LastIndex(externalKey, ":s")
	if idx < 0 {
		return 0, 0, false
	}
	tail := externalKey[idx+1:]
	if n, err := fmt.Sscanf(tail, "s%de%d", &season, &episode); err != nil || n != 2 {
		return 0, 0, false
	}
	return season, episode, true
}

// attemptCoversIntent reports whether any of the attempt's verified files
// claims the intent's episode. Movies and episode intents without a parseable
// episode key are always covered.
func (i *Importer) attemptCoversIntent(attemptID int64, intent *Intent) (bool, error) {
	if intent.MediaType != MediaTypeEpisode {
		return true, nil
	}
	season, episode, ok := intentEpisode(intent.ExternalKey)
	if !ok {
		return true, nil
	}
	files, err := i.repo.ListVerifiedMediaByIntent(intent.ID)
	if err != nil {
		return false, err
	}
	for _, file := range files {
		if file.AttemptID != attemptID {
			continue
		}
		for _, ep := range file.Episodes {
			if ep.Season == season && ep.Episode == episode {
				return true, nil
			}
		}
	}
	return false, nil
}

// blacklistUncoveringRelease blacklists a verified release that does not
// contain this intent's episode, or retry would pick the same top pack forever.
func (i *Importer) blacklistUncoveringRelease(attempt *DownloadAttempt, intent *Intent) error {
	covers, err := i.attemptCoversIntent(attempt.ID, intent)
	if err != nil || covers {
		return err
	}
	hash := canonicalOrLegacyHash(attempt.InfoHash)
	if hash == "" {
		return nil
	}
	blacklisted, err := i.repo.IsHashBlacklisted(intent.ID, hash, i.clock.Now())
	if err != nil || blacklisted {
		return err
	}
	return i.repo.CreateReleaseBlacklist(&ReleaseBlacklist{
		IntentID: intent.ID, CanonicalHash: hash, OriginatingAttemptID: attempt.ID,
		ClassificationReason: ReasonAttemptImportFailed, Actor: ActorSystem, CreatedAt: i.clock.Now(),
	})
}

// importFileCoversIntent reports whether a plan's verified source file claims
// the intent's episode, with the same always-covered cases as attemptCoversIntent.
func (i *Importer) importFileCoversIntent(plan *ImportPlan, intent *Intent) (bool, error) {
	if intent.MediaType != MediaTypeEpisode {
		return true, nil
	}
	season, episode, ok := intentEpisode(intent.ExternalKey)
	if !ok {
		return true, nil
	}
	eps, found := verifiedEpisodesFor(i.repo, plan)
	if !found {
		return false, nil
	}
	for _, ep := range eps {
		if ep.Season == season && ep.Episode == episode {
			return true, nil
		}
	}
	return false, nil
}

func tvImportDestination(intent *Intent, source string, eps []parser.EpisodeRef) (string, error) {
	show := naming.Episode{SeriesTitle: IntentShowTitle(intent.Title), Season: 1}
	if len(eps) > 0 {
		show.Season = eps[0].Season
	}
	for _, e := range eps {
		show.Episodes = append(show.Episodes, e.Episode)
	}
	return defaultDestination(intent, source, func(ext string) string { return naming.Default().EpisodePath(show, ext) })
}

// IntentShowTitle is the show name of an episode intent, whose title carries
// a trailing " S01E02" style suffix.
func IntentShowTitle(title string) string {
	title = strings.TrimSpace(title)
	if idx := strings.LastIndex(title, " S"); idx > 0 {
		return title[:idx]
	}
	return title
}

// Reconcile resumes every durable non-terminal plan after restart. A committed
// plan is absent from this query and replaying Import is a no-op.
func (i *Importer) Reconcile(ctx context.Context) error {
	plans, err := i.repo.ListIncompleteImportPlans()
	if err != nil {
		return err
	}
	for _, plan := range plans {
		if err := ctx.Err(); err != nil {
			return err
		}
		i.mu.Lock()
		_, err = i.run(ctx, plan)
		i.mu.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

func (i *Importer) plan(ctx context.Context, attemptID int64) (*ImportPlan, error) {
	if existing, err := i.repo.GetImportPlanByAttempt(attemptID); err == nil {
		if existing.State == "failed" {
			return nil, fmt.Errorf("import attempt %d has terminal failed plan: %s", attemptID, existing.FailureReason)
		}
		return existing, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	attempt, err := i.repo.GetAttempt(attemptID)
	if err != nil {
		return nil, err
	}
	if attempt.State != AttemptVerified {
		return nil, fmt.Errorf("import attempt %d is %s, not verified", attemptID, attempt.State)
	}
	intent, err := i.repo.GetIntent(attempt.IntentID)
	if err != nil {
		return nil, err
	}
	if intent.State != IntentVerifying {
		return nil, fmt.Errorf("import intent %d is %s, not verifying", intent.ID, intent.State)
	}
	if fenced, err := i.repo.IsImportFenced(intent.ID); err != nil {
		return nil, err
	} else if fenced {
		return nil, fmt.Errorf("import intent %d is fenced by removal", intent.ID)
	}
	files, err := i.repo.ListVerifiedMediaByIntent(intent.ID)
	if err != nil {
		return nil, err
	}
	var source *VerifiedMediaFile
	for _, file := range files {
		if file.AttemptID == attempt.ID {
			source = file
			break
		}
	}
	if source == nil {
		return nil, fmt.Errorf("import attempt %d has no verified source", attemptID)
	}
	destination, err := i.destination(ctx, intent, attempt.ID, source.Path, nil)
	if err != nil {
		return nil, err
	}
	now := i.clock.Now()
	plan := &ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: source.Path, DestinationPath: destination, StagingPath: fmt.Sprintf("%s.arrgo-attempt-%d.partial", destination, attempt.ID), RequestedMode: i.policy.Mode, SizeBytes: source.SizeBytes, State: "planned", CreatedAt: now, UpdatedAt: now}
	if err := i.repo.CreateImportPlan(plan); err != nil {
		if errors.Is(err, ErrDuplicate) {
			return i.repo.GetImportPlanByAttempt(attemptID)
		}
		return nil, err
	}
	return plan, nil
}

func (i *Importer) run(ctx context.Context, plan *ImportPlan) (*ImportedMediaFile, error) {
	if plan.State == "committed" {
		file, err := i.repo.GetImportedMediaByPlan(plan.ID)
		if err != nil {
			return nil, err
		}
		return file, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, i.cancel(plan, err)
	}
	if fenced, err := i.repo.IsImportFenced(plan.IntentID); err != nil {
		return nil, err
	} else if fenced {
		return nil, i.cancel(plan, fmt.Errorf("import fenced by removal"))
	}
	if err := i.ensureDestinationContained(plan); err != nil {
		return nil, i.fail(plan, "destination_check_failed", err)
	}
	if i.preflight != nil {
		if err := i.preflight.ValidateImport(ctx, plan.AttemptID); err != nil {
			return nil, i.fail(plan, "import_precondition_failed", err)
		}
	}
	visible, err := i.published(plan)
	if err != nil {
		return nil, i.fail(plan, "destination_check_failed", err)
	}
	if !visible {
		if err := i.materialize(ctx, plan); err != nil {
			// Publication has happened even when the directory fsync fails. Keep
			// the visible plan restart-recoverable rather than terminalizing it.
			if plan.State == "visible" {
				return nil, err
			}
			if errors.Is(err, context.Canceled) {
				return nil, i.cancel(plan, err)
			}
			return nil, i.fail(plan, "filesystem_import_failed", err)
		}
	}
	if plan.State != "visible" {
		if err := i.markVisible(plan); err != nil {
			return nil, err
		}
	}
	if err := i.syncDir(filepath.Dir(plan.DestinationPath)); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, i.cancel(plan, err)
	}
	if fenced, err := i.repo.IsImportFenced(plan.IntentID); err != nil {
		return nil, err
	} else if fenced {
		return nil, i.cancel(plan, fmt.Errorf("import fenced by removal"))
	}
	if i.preflight != nil {
		if err := i.preflight.ValidateImport(ctx, plan.AttemptID); err != nil {
			// A displaced current version must not stay aside behind an import
			// that can no longer commit.
			if displaced, checkErr := i.hasAside(plan); checkErr == nil && displaced {
				return nil, i.cancel(plan, err)
			}
			return nil, err
		}
	}
	file, committed, err := i.commit(ctx, plan)
	if err != nil {
		return nil, err
	}
	if committed {
		if err := i.terminalizeIfBatchNeverCovered(plan); err != nil {
			return nil, err
		}
	}
	if plan.EffectiveMode == ImportModeMove {
		// Availability is committed before source cleanup; failed cleanup is safe
		// provenance, not failed fulfillment.
		_ = i.fs.Remove(plan.SourcePath)
	}
	if committed && i.notifier != nil {
		_ = i.notifier.ImportCommitted(ctx, file)
	}
	if committed && i.postCommitter != nil {
		if err := i.postCommitter.ImportPostCommitted(ctx, file); err != nil {
			return nil, err
		}
	}
	return file, nil
}

func (i *Importer) materialize(ctx context.Context, plan *ImportPlan) error {
	if err := i.fs.MkdirAll(filepath.Dir(plan.DestinationPath), 0o755); err != nil {
		return err
	}
	if err := i.ensureDestinationContained(plan); err != nil {
		return err
	}
	displacing := false
	if collision, err := i.collision(plan); err != nil {
		return err
	} else if collision {
		old, err := i.displaceable(plan)
		if err != nil {
			return err
		}
		if old == nil {
			return fmt.Errorf("destination collision: %s", plan.DestinationPath)
		}
		displacing = true
	}
	if plan.RequestedMode != ImportModeCopy && plan.RequestedMode != ImportModeMove {
		same, err := i.fs.SameDevice(plan.SourcePath, filepath.Dir(plan.DestinationPath))
		if err == nil && same {
			if err := ctx.Err(); err != nil {
				return err
			}
			if plan.EffectiveMode != ImportModeHardlink {
				plan.EffectiveMode = ImportModeHardlink
				plan.UpdatedAt = i.clock.Now()
				if err := i.repo.UpdateImportPlan(plan); err != nil {
					return err
				}
			}
			if displacing {
				if err := i.displace(plan); err != nil {
					return err
				}
				displacing = false
			}
			if err := i.fs.Link(plan.SourcePath, plan.DestinationPath); err == nil {
				return i.markVisible(plan)
			} else if errors.Is(err, iofs.ErrExist) {
				return fmt.Errorf("destination collision: %s", plan.DestinationPath)
			}
			if plan.RequestedMode == ImportModeHardlink {
				return fmt.Errorf("hardlink import: unsupported or failed")
			}
		} else if plan.RequestedMode == ImportModeHardlink {
			return fmt.Errorf("hardlink import requires same device: %w", err)
		}
	}
	if err := i.freeSpace(plan); err != nil {
		return err
	}
	plan.EffectiveMode = plan.RequestedMode
	if plan.EffectiveMode == ImportModeAuto {
		plan.EffectiveMode = ImportModeCopy
	}
	plan.UpdatedAt = i.clock.Now()
	if err := i.repo.UpdateImportPlan(plan); err != nil {
		return err
	}
	if err := i.copyStage(ctx, plan); err != nil {
		return err
	}
	plan.State, plan.UpdatedAt = "staged", i.clock.Now()
	if err := i.repo.UpdateImportPlan(plan); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if displacing {
		if err := i.displace(plan); err != nil {
			return err
		}
	}
	// Link is an atomic no-replace publication on the destination filesystem.
	// os.Rename would silently overwrite a file created after collision checking.
	if err := i.fs.Link(plan.StagingPath, plan.DestinationPath); err != nil {
		return err
	}
	if err := i.markVisible(plan); err != nil {
		return err
	}
	if err := i.fs.Remove(plan.StagingPath); err != nil {
		return err
	}
	return nil
}

func (i *Importer) markVisible(plan *ImportPlan) error {
	plan.State, plan.FailureReason, plan.UpdatedAt = "visible", "", i.clock.Now()
	return i.repo.UpdateImportPlan(plan)
}

func (i *Importer) copyStage(ctx context.Context, plan *ImportPlan) error {
	source, err := i.fs.Open(plan.SourcePath)
	if err != nil {
		return err
	}
	defer source.Close()
	stage, err := i.fs.OpenFile(plan.StagingPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		stage, err = i.fs.OpenFile(plan.StagingPath, os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
	}
	defer stage.Close()
	if _, err = io.Copy(stage, &contextReader{ctx: ctx, reader: source}); err != nil {
		return err
	}
	if err = stage.Sync(); err != nil {
		return err
	}
	info, err := i.fs.Stat(plan.StagingPath)
	if err != nil {
		return err
	}
	if info.Size() != plan.SizeBytes {
		return fmt.Errorf("staged size %d does not match verified size %d", info.Size(), plan.SizeBytes)
	}
	return nil
}

func (i *Importer) visible(plan *ImportPlan) (bool, error) {
	entry, err := i.fs.Lstat(plan.DestinationPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if entry.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("destination is a symlink")
	}
	info, err := i.fs.Stat(plan.DestinationPath)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("destination is not a regular file")
	}
	if info.Size() != plan.SizeBytes {
		return false, fmt.Errorf("destination size collision")
	}
	return true, nil
}

func (i *Importer) collision(plan *ImportPlan) (bool, error) {
	entries, err := i.fs.ReadDir(filepath.Dir(plan.DestinationPath))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	base := strings.ToLower(filepath.Base(plan.DestinationPath))
	for _, entry := range entries {
		if strings.ToLower(entry.Name()) == base {
			return true, nil
		}
	}
	return false, nil
}

func (i *Importer) freeSpace(plan *ImportPlan) error {
	available, err := i.freeBytes(filepath.Dir(plan.DestinationPath))
	if err != nil {
		return err
	}
	if plan.SizeBytes < 0 || uint64(plan.SizeBytes) > available {
		return fmt.Errorf("insufficient free space")
	}
	return nil
}

func availableBytes(path string) (uint64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return stat.Bavail * uint64(stat.Bsize), nil
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (i *Importer) fail(plan *ImportPlan, reason string, cause error) error {
	if err := i.restoreDisplaced(plan); err != nil {
		return fmt.Errorf("import %d: %w: restore displaced file: %v", plan.AttemptID, cause, err)
	}
	plan.State, plan.FailureReason, plan.UpdatedAt = "failed", reason+": "+cause.Error(), i.clock.Now()
	if err := i.repo.UpdateImportPlan(plan); err != nil {
		return err
	}
	if err := i.terminalizeIfBatchFailed(plan); err != nil {
		return err
	}
	return fmt.Errorf("import %d: %w", plan.AttemptID, cause)
}

// terminalizeIfBatchFailed fails the attempt and returns the intent to
// attempting when this failed plan is the owner's covering file or the pack can
// no longer make progress, so a failed pack never hangs in verifying.
func (i *Importer) terminalizeIfBatchFailed(plan *ImportPlan) error {
	attempt, err := i.repo.GetAttempt(plan.AttemptID)
	if err != nil {
		return err
	}
	if attempt.State != AttemptVerified {
		return nil
	}
	intent, err := i.repo.GetIntent(plan.IntentID)
	if err != nil {
		return err
	}
	// Movies stay verified/verifying so the reconciler keeps re-planning a
	// recoverable single-file import.
	if intent.MediaType != MediaTypeEpisode {
		return nil
	}
	state, err := i.repo.ImportBatchState(plan.AttemptID)
	if err != nil {
		return err
	}
	covers, err := i.importFileCoversIntent(plan, intent)
	if err != nil {
		return err
	}
	if !covers && state != ImportBatchFailed {
		return nil
	}
	if _, _, err := i.engine.ApplyAttemptTransition(TransitionCommand{
		EntityID: attempt.ID, To: AttemptFailed.State(), Reason: ReasonAttemptImportFailed, Actor: ActorSystem,
		IdempotencyKey: fmt.Sprintf("import-failed:%d", plan.ID),
	}); err != nil {
		return err
	}
	if err := i.blacklistUncoveringRelease(attempt, intent); err != nil {
		return err
	}
	if intent.State == IntentVerifying {
		if _, _, err := i.engine.ApplyIntentTransition(TransitionCommand{
			EntityID: intent.ID, To: IntentAttempting.State(), Reason: ReasonAttemptImportFailed, Actor: ActorSystem,
			IdempotencyKey: fmt.Sprintf("import-failed:%d", plan.ID),
		}); err != nil {
			return err
		}
	}
	return nil
}

// cancel records a terminal saga outcome and removes plan-owned paths before
// commit. No visible destination is retained after an explicit cancellation.
func (i *Importer) cancel(plan *ImportPlan, cause error) error {
	if plan.StagingPath != "" {
		if err := i.fs.Remove(plan.StagingPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: remove staging file: %v", cause, err)
		}
	}
	if plan.State == "visible" {
		if err := i.fs.Remove(plan.DestinationPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: remove destination file: %v", cause, err)
		}
		if err := i.syncDir(filepath.Dir(plan.DestinationPath)); err != nil {
			return fmt.Errorf("%w: sync destination directory: %v", cause, err)
		}
	}
	if err := i.restoreDisplaced(plan); err != nil {
		return fmt.Errorf("%w: restore displaced file: %v", cause, err)
	}
	plan.State, plan.FailureReason, plan.UpdatedAt = "failed", "cancelled", i.clock.Now()
	if err := i.repo.UpdateImportPlan(plan); err != nil {
		return fmt.Errorf("%w: record cancellation: %v", cause, err)
	}
	return cause
}

func (i *Importer) ensureDestinationContained(plan *ImportPlan) error {
	intent, err := i.repo.GetIntent(plan.IntentID)
	if err != nil {
		return err
	}
	root, err := filepath.EvalSymlinks(filepath.Clean(intent.RootFolderPath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(plan.DestinationPath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	resolvedDestination := filepath.Join(parent, filepath.Base(plan.DestinationPath))
	rel, err := filepath.Rel(root, resolvedDestination)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("resolved import destination escapes root")
	}
	return nil
}

func (i *Importer) commit(ctx context.Context, plan *ImportPlan) (*ImportedMediaFile, bool, error) {
	i.engine.mu.Lock()
	defer i.engine.mu.Unlock()
	var file *ImportedMediaFile
	var committed bool
	now := i.clock.Now()
	err := i.repo.WithTx(func(tx *Repository) error {
		current, err := tx.GetImportPlan(plan.ID)
		if err != nil {
			return err
		}
		if current.State == "committed" {
			file, err = tx.GetImportedMediaByPlan(current.ID)
			return err
		}
		if ok, err := i.visible(current); err != nil || !ok {
			if err != nil {
				return err
			}
			return fmt.Errorf("visible import target disappeared")
		}
		attempt, err := tx.GetAttempt(current.AttemptID)
		if err != nil {
			return err
		}
		intent, err := tx.GetIntent(current.IntentID)
		if err != nil {
			return err
		}
		if attempt.State != AttemptVerified || intent.State != IntentVerifying {
			if intent.MediaType == MediaTypeMovie || attempt.State != AttemptImported || intent.State != IntentFulfilled {
				return fmt.Errorf("import commit state changed")
			}
		}
		// Only a committed file that covers the intent's episode fulfills it. A
		// sibling file neither fulfills nor fails the owner: the covering file
		// may commit later in the batch (see terminalizeIfBatchNeverCovered).
		covers, err := i.importFileCoversIntent(current, intent)
		if err != nil {
			return err
		}
		if covers {
			if attempt.State == AttemptVerified {
				ok, err := tx.CompareAndSwapAttemptState(attempt.ID, string(AttemptVerified), string(AttemptImported), ReasonAttemptImportCompleted, attempt.PolicyVersion+1)
				if err != nil {
					return err
				}
				if !ok {
					return fmt.Errorf("guarded import attempt commit lost")
				}
				metadata := []byte(fmt.Sprintf(`{"plan_id":%d,"path":%q,"mode":%q}`, current.ID, current.DestinationPath, current.EffectiveMode))
				if err := tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: attempt.ID, FromState: string(AttemptVerified), ToState: string(AttemptImported), Reason: ReasonAttemptImportCompleted, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("import:%d", current.ID), Metadata: metadata, CreatedAt: now}); err != nil {
					return err
				}
			}
		}
		if covers && intent.State == IntentVerifying {
			ok, err := tx.CompareAndSwapIntentState(intent.ID, string(IntentVerifying), string(IntentFulfilled), ReasonFulfilledViaImport, intent.PolicyVersion+1, now)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("guarded import intent commit lost")
			}
			metadata := []byte(fmt.Sprintf(`{"plan_id":%d,"path":%q,"mode":%q}`, current.ID, current.DestinationPath, current.EffectiveMode))
			if err := tx.AppendTransition(&Transition{EntityType: EntityIntent, EntityID: intent.ID, FromState: string(IntentVerifying), ToState: string(IntentFulfilled), Reason: ReasonFulfilledViaImport, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("import:%d", current.ID), Metadata: metadata, CreatedAt: now}); err != nil {
				return err
			}
		}
		file = &ImportedMediaFile{IntentID: current.IntentID, AttemptID: current.AttemptID, ImportPlanID: current.ID, SourcePath: current.SourcePath, Path: current.DestinationPath, SizeBytes: current.SizeBytes, Mode: current.EffectiveMode, ImportedAt: now}
		if intent.MediaType != MediaTypeMovie {
			if eps, ok := verifiedEpisodesFor(tx, current); ok {
				file.Episodes = eps
			}
		}
		if err := tx.CreateImportedMediaFile(file); err != nil {
			return err
		}
		if err := i.supersedePrevious(tx, intent, current, file, now); err != nil {
			return err
		}
		if i.committer != nil {
			if err := i.committer.CommitImportedMedia(ctx, tx.tx, file); err != nil {
				return err
			}
		}
		current.State, current.FailureReason, current.UpdatedAt = "committed", "", now
		if err := tx.UpdateImportPlan(current); err != nil {
			return err
		}
		if intent.MediaType == MediaTypeEpisode {
			// Enqueued in the commit transaction so a crash after commit never
			// loses the reconciliation; a duplicate active item on replay is fine.
			item := &WorkItem{
				Kind: WorkKindShowsImportCommitted, IntentID: intent.ID, State: WorkPending,
				RunAt: now, MaxAttempts: 3, CreatedAt: now, UpdatedAt: now,
			}
			if err := tx.CreateWorkItem(item); err != nil && !errors.Is(err, ErrDuplicate) {
				return err
			}
		}
		// Subtitle desired-state evaluation is independently durable for every
		// imported movie or episode. It never runs inline with filesystem import.
		item := &WorkItem{Kind: WorkKindSubtitleEvaluate, IntentID: intent.ID, State: WorkPending, RunAt: now, MaxAttempts: 3, CreatedAt: now, UpdatedAt: now}
		if err := tx.CreateWorkItem(item); err != nil && !errors.Is(err, ErrDuplicate) {
			return err
		}
		committed = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return file, committed, nil
}

// failNonCoveringAttempt fails an attempt whose committed content does not
// cover its own intent's episode and drops the intent back to attempting.
func (i *Importer) failNonCoveringAttempt(attempt *DownloadAttempt, intent *Intent, planID int64) error {
	if _, _, err := i.engine.ApplyAttemptTransition(TransitionCommand{
		EntityID: attempt.ID, To: AttemptFailed.State(), Reason: ReasonAttemptImportFailed, Actor: ActorSystem,
		IdempotencyKey: fmt.Sprintf("import-failed:%d", planID),
	}); err != nil {
		return err
	}
	if err := i.blacklistUncoveringRelease(attempt, intent); err != nil {
		return err
	}
	if intent.State != IntentVerifying {
		return nil
	}
	_, _, err := i.engine.ApplyIntentTransition(TransitionCommand{
		EntityID: intent.ID, To: IntentAttempting.State(), Reason: ReasonAttemptImportFailed, Actor: ActorSystem,
		IdempotencyKey: fmt.Sprintf("import-failed:%d", planID),
	})
	return err
}

// terminalizeIfBatchNeverCovered fails the attempt once every plan in a TV pack
// has committed (ImportBatchCommitted), none covered the owner's episode, and
// the attempt is still verified.
func (i *Importer) terminalizeIfBatchNeverCovered(plan *ImportPlan) error {
	attempt, err := i.repo.GetAttempt(plan.AttemptID)
	if err != nil {
		return err
	}
	if attempt.State != AttemptVerified {
		return nil
	}
	intent, err := i.repo.GetIntent(plan.IntentID)
	if err != nil {
		return err
	}
	if intent.MediaType != MediaTypeEpisode {
		return nil
	}
	state, err := i.repo.ImportBatchState(plan.AttemptID)
	if err != nil {
		return err
	}
	if state != ImportBatchCommitted {
		return nil
	}
	if err := i.failNonCoveringAttempt(attempt, intent, plan.ID); err != nil {
		return err
	}
	if i.retryScheduler != nil {
		return i.retryScheduler(intent.ID)
	}
	return nil
}

// RecoverNonCoveringVerifiedAttempts repairs intents stranded at verifying
// whose attempt committed only sibling files, since nothing else revisits a
// verifying intent. Called once at startup.
func (i *Importer) RecoverNonCoveringVerifiedAttempts() (int, error) {
	attempts, err := i.repo.ListAttemptsNeedingImport()
	if err != nil {
		return 0, err
	}
	recovered := 0
	for _, attempt := range attempts {
		plans, err := i.repo.ListImportPlansByAttempt(attempt.ID)
		if err != nil {
			return recovered, err
		}
		var anyCommitted *ImportPlan
		for _, plan := range plans {
			if plan.State == "committed" {
				anyCommitted = plan
				break
			}
		}
		if anyCommitted == nil {
			continue
		}
		if err := i.terminalizeIfBatchNeverCovered(anyCommitted); err != nil {
			return recovered, err
		}
		after, err := i.repo.GetAttempt(attempt.ID)
		if err != nil {
			return recovered, err
		}
		if after.State == AttemptFailed {
			recovered++
		}
	}
	return recovered, nil
}

func importDestination(intent *Intent, source string) (string, error) {
	movie := naming.Movie{Title: intent.Title, Year: intent.Year}
	return defaultDestination(intent, source, func(ext string) string { return naming.Default().MoviePath(movie, ext) })
}

func defaultDestination(intent *Intent, source string, render func(ext string) string) (string, error) {
	root := filepath.Clean(intent.RootFolderPath)
	if root == "." || !filepath.IsAbs(root) {
		return "", fmt.Errorf("import root must be absolute")
	}
	ext := filepath.Ext(source)
	if ext == "" {
		return "", fmt.Errorf("verified source has no extension")
	}
	return checkDestination(root, filepath.Join(root, render(ext)))
}

// checkDestination accepts only an absolute path strictly inside root, so no
// naming config or resolver can place media outside the library.
func checkDestination(root, destination string) (string, error) {
	root = filepath.Clean(root)
	if root == "." || !filepath.IsAbs(root) {
		return "", fmt.Errorf("import root must be absolute")
	}
	if !filepath.IsAbs(destination) {
		return "", fmt.Errorf("import destination must be absolute")
	}
	destination = filepath.Clean(destination)
	rel, err := filepath.Rel(root, destination)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("import destination escapes root")
	}
	return destination, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
