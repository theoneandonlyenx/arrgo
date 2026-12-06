package fulfillment

import (
	"context"
	"errors"
	"fmt"
	iofs "io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// WorkKindSupersededImportCleanup deletes the library file and downloader
// torrent of an import replaced by a newer committed import of the same intent.
// It is enqueued in the commit transaction and re-enqueued at startup while
// cleanup is pending, so a crash cannot lose it.
const WorkKindSupersededImportCleanup = "fulfillment.superseded_import_cleanup"

// asidePath is where a displaced current file waits until the replacing import
// commits (then cleanup deletes it) or fails (then it is moved back).
func asidePath(plan *ImportPlan) string {
	return fmt.Sprintf("%s.arrgo-superseded-%d", plan.DestinationPath, plan.ID)
}

func episodesCoverIntent(intent *Intent, eps []parser.EpisodeRef) bool {
	season, episode, ok := intentEpisode(intent.ExternalKey)
	if !ok {
		return true
	}
	for _, ep := range eps {
		if ep.Season == season && ep.Episode == episode {
			return true
		}
	}
	return false
}

// previousImports returns the intent's active imports that a commit of plan
// replaces. A movie has one current file. An episode file replaces only an
// earlier file of the same intent with exactly the same episodes, so a pack
// file still covering sibling episodes is never replaced.
func previousImports(repo *Repository, intent *Intent, plan *ImportPlan) ([]*ImportedMediaFile, error) {
	var eps []parser.EpisodeRef
	if intent.MediaType != MediaTypeMovie {
		eps, _ = verifiedEpisodesFor(repo, plan)
		if !episodesCoverIntent(intent, eps) {
			return nil, nil
		}
	}
	files, err := repo.ListImportedMediaFiles()
	if err != nil {
		return nil, err
	}
	var out []*ImportedMediaFile
	for _, f := range files {
		if f.IntentID != intent.ID || f.AttemptID == plan.AttemptID {
			continue
		}
		if intent.MediaType != MediaTypeMovie && !slices.Equal(f.Episodes, eps) {
			continue
		}
		out = append(out, f)
	}
	return out, nil
}

// displacedFile returns the intent's current import recorded at the plan's
// destination, if any.
func (i *Importer) displacedFile(plan *ImportPlan) (*ImportedMediaFile, error) {
	intent, err := i.repo.GetIntent(plan.IntentID)
	if err != nil {
		return nil, err
	}
	files, err := previousImports(i.repo, intent, plan)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if f.Path == plan.DestinationPath {
			return f, nil
		}
	}
	return nil, nil
}

// displaceable returns the current import occupying the destination when it
// may be moved aside: the file on disk must still be the recorded regular file
// of the recorded size. Anything else is a collision that fails closed.
func (i *Importer) displaceable(plan *ImportPlan) (*ImportedMediaFile, error) {
	old, err := i.displacedFile(plan)
	if err != nil || old == nil {
		return nil, err
	}
	info, err := i.fs.Lstat(plan.DestinationPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() != old.SizeBytes {
		return nil, nil
	}
	if exists, err := i.hasAside(plan); err != nil || exists {
		return nil, err
	}
	return old, nil
}

func (i *Importer) hasAside(plan *ImportPlan) (bool, error) {
	_, err := i.fs.Lstat(asidePath(plan))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// displace persists the displaced state before moving the current file aside,
// so a restart either repeats the rename or finds the aside file to restore.
func (i *Importer) displace(plan *ImportPlan) error {
	plan.State, plan.FailureReason, plan.UpdatedAt = "displaced", "", i.clock.Now()
	if err := i.repo.UpdateImportPlan(plan); err != nil {
		return err
	}
	if err := i.fs.Rename(plan.DestinationPath, asidePath(plan)); err != nil {
		return fmt.Errorf("move current file aside: %w", err)
	}
	return i.syncDir(filepath.Dir(plan.DestinationPath))
}

// restoreDisplaced moves the displaced current file back. Link never replaces,
// so a file that appeared at the destination meanwhile is left alone and the
// old version stays aside.
func (i *Importer) restoreDisplaced(plan *ImportPlan) error {
	aside, err := i.fs.Lstat(asidePath(plan))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := i.fs.Link(asidePath(plan), plan.DestinationPath); err != nil {
		if !errors.Is(err, iofs.ErrExist) {
			return err
		}
		// A destination already linked to the aside file is a restore
		// interrupted before the aside name was removed.
		dest, statErr := i.fs.Lstat(plan.DestinationPath)
		if statErr != nil || !os.SameFile(aside, dest) {
			slog.Warn("displaced library file kept aside: destination is occupied", "plan", plan.ID, "path", asidePath(plan))
			return nil
		}
	}
	if err := i.fs.Remove(asidePath(plan)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return i.syncDir(filepath.Dir(plan.DestinationPath))
}

// published reports whether the destination holds this plan's content. The
// intent's current file at the same path is never mistaken for it, even when
// the sizes match.
func (i *Importer) published(plan *ImportPlan) (bool, error) {
	if plan.State == "visible" {
		return i.visible(plan)
	}
	aside, err := i.fs.Lstat(asidePath(plan))
	if errors.Is(err, os.ErrNotExist) {
		if old, err := i.displacedFile(plan); err != nil || old != nil {
			return false, err
		}
		return i.visible(plan)
	}
	if err != nil {
		return false, err
	}
	if dest, err := i.fs.Lstat(plan.DestinationPath); err == nil && os.SameFile(aside, dest) {
		return false, nil
	}
	return i.visible(plan)
}

// supersedePrevious tombstones the imports this commit replaces in the same
// transaction, so readers and library scans switch to the new file atomically,
// and records what cleanup must delete.
func (i *Importer) supersedePrevious(tx *Repository, intent *Intent, plan *ImportPlan, file *ImportedMediaFile, now time.Time) error {
	previous, err := previousImports(tx, intent, plan)
	if err != nil {
		return err
	}
	for _, old := range previous {
		if old.ID == file.ID {
			continue
		}
		path := old.Path
		if path == plan.DestinationPath {
			path = asidePath(plan)
		}
		if err := tx.markImportedMediaSuperseded(old.ID, path, now); err != nil {
			return err
		}
	}
	if len(previous) == 0 {
		return nil
	}
	item := &WorkItem{Kind: WorkKindSupersededImportCleanup, IntentID: intent.ID, State: WorkPending, RunAt: now, MaxAttempts: 5, CreatedAt: now, UpdatedAt: now}
	if err := tx.CreateWorkItem(item); err != nil && !errors.Is(err, ErrDuplicate) {
		return err
	}
	return nil
}

func (i *Importer) registerSupersededCleanup(s *Scheduler) error {
	s.RegisterHandler(WorkKindSupersededImportCleanup, i.cleanupSuperseded)
	intents, err := i.repo.listIntentsPendingSupersededCleanup()
	if err != nil {
		return err
	}
	for _, id := range intents {
		if _, err := s.Enqueue(WorkKindSupersededImportCleanup, id, nil, i.clock.Now(), 5); err != nil && !errors.Is(err, ErrDuplicate) {
			return err
		}
	}
	return nil
}

// cleanupSuperseded scans durable state rather than a payload, so a duplicate
// or replayed item finds only the cleanup that is still pending.
func (i *Importer) cleanupSuperseded(ctx context.Context, item *WorkItem) error {
	intent, err := i.repo.GetIntent(item.IntentID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	pending, err := i.repo.listPendingSupersededImports(intent.ID)
	if err != nil {
		return err
	}
	for _, old := range pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := i.deleteSupersededFile(intent, old); err != nil {
			return fmt.Errorf("delete superseded import %d: %w", old.ID, err)
		}
		if err := i.removeSupersededDownload(ctx, old.AttemptID); err != nil {
			return fmt.Errorf("remove superseded download of attempt %d: %w", old.AttemptID, err)
		}
		if err := i.repo.markSupersededImportCleaned(old.ID, i.clock.Now()); err != nil {
			return err
		}
	}
	return nil
}

// deleteSupersededFile deletes only the recorded file: a regular file of the
// recorded size inside the library root that no active import claims.
func (i *Importer) deleteSupersededFile(intent *Intent, old supersededImport) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	path := filepath.Clean(old.Path)
	if !insideRoot(intent.RootFolderPath, path) {
		slog.Warn("superseded library file kept: outside the library root", "importedMedia", old.ID, "path", path)
		return nil
	}
	active, err := i.repo.ListImportedMediaFiles()
	if err != nil {
		return err
	}
	for _, f := range active {
		if filepath.Clean(f.Path) == path {
			return nil
		}
	}
	info, err := i.fs.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != old.SizeBytes {
		slog.Warn("superseded library file kept: it changed on disk", "importedMedia", old.ID, "path", path)
		return nil
	}
	if err := i.fs.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return i.syncDir(filepath.Dir(path))
}

// insideRoot resolves symlinks so a library root or title folder pointing
// elsewhere cannot make cleanup delete outside the library.
func insideRoot(root, path string) bool {
	root = filepath.Clean(root)
	if !filepath.IsAbs(root) || !filepath.IsAbs(path) {
		return false
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(resolvedRoot, filepath.Join(parent, filepath.Base(path)))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// removeSupersededDownload removes the replaced attempt's torrent with its
// data when no other verified media shares its content path. Unsafe removal
// keeps everything; a torrent already gone is success.
func (i *Importer) removeSupersededDownload(ctx context.Context, attemptID int64) error {
	if i.downloader == nil {
		return nil
	}
	attempt, err := i.repo.GetAttempt(attemptID)
	if err != nil {
		return err
	}
	if attempt.DownloaderHash == "" {
		return nil
	}
	// A pack attempt whose other files are still current keeps its torrent.
	if remaining, err := i.repo.ListImportedMediaByAttempt(attemptID); err != nil {
		return err
	} else if len(remaining) > 0 {
		return nil
	}
	err = removeWithFiles(ctx, i.repo, i.downloader, attempt, func(m *VerifiedMediaFile) bool { return m.AttemptID == attempt.ID }, nil)
	if errors.Is(err, ErrProtectedMedia) {
		slog.Warn("superseded download kept: its data is shared with other verified media", "attempt", attemptID)
		return nil
	}
	return err
}

type supersededImport struct {
	ID        int64
	AttemptID int64
	SizeBytes int64
	Path      string
}

func (r *Repository) markImportedMediaSuperseded(id int64, path string, now time.Time) error {
	res, err := r.exec().Exec(`UPDATE fulfillment_imported_media_files SET removed_at=?, superseded_path=? WHERE id=? AND removed_at IS NULL`, fmtTime(now), path, id)
	if err != nil {
		return fmt.Errorf("supersede imported media: %w", err)
	}
	return requireAffected(res, "imported media", id)
}

func (r *Repository) listPendingSupersededImports(intentID int64) ([]supersededImport, error) {
	rows, err := r.exec().Query(`SELECT id, attempt_id, size_bytes, superseded_path FROM fulfillment_imported_media_files WHERE intent_id=? AND superseded_path IS NOT NULL AND superseded_cleaned_at IS NULL ORDER BY id`, intentID)
	if err != nil {
		return nil, fmt.Errorf("list superseded imports: %w", err)
	}
	defer rows.Close()
	var out []supersededImport
	for rows.Next() {
		var s supersededImport
		if err := rows.Scan(&s.ID, &s.AttemptID, &s.SizeBytes, &s.Path); err != nil {
			return nil, fmt.Errorf("scan superseded import: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Repository) listIntentsPendingSupersededCleanup() ([]int64, error) {
	rows, err := r.exec().Query(`SELECT DISTINCT intent_id FROM fulfillment_imported_media_files WHERE superseded_path IS NOT NULL AND superseded_cleaned_at IS NULL ORDER BY intent_id`)
	if err != nil {
		return nil, fmt.Errorf("list superseded cleanup intents: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan superseded cleanup intent: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (r *Repository) markSupersededImportCleaned(id int64, now time.Time) error {
	_, err := r.exec().Exec(`UPDATE fulfillment_imported_media_files SET superseded_cleaned_at=? WHERE id=? AND superseded_cleaned_at IS NULL`, fmtTime(now), id)
	if err != nil {
		return fmt.Errorf("mark superseded import cleaned: %w", err)
	}
	return nil
}
