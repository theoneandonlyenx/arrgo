package fulfillment

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// ImportModeExisting marks media registered in place from an existing library:
// nothing was moved, copied or linked.
const ImportModeExisting = "existing"

// ReasonLibraryImported is the creation reason of an attempt that registers a
// file already in the library; it is born attempt.imported.
const ReasonLibraryImported = "library_imported"

type AdoptExistingCommand struct {
	IntentID       int64
	Path           string // absolute; the caller validated containment and that it is a regular file
	SizeBytes      int64
	ShowTMDbID     int                 // episodes only
	Episodes       []parser.EpisodeRef // episodes only: the full set the file covers
	Actor          Actor
	IdempotencyKey string
}

// AdoptExisting registers a file already in the library as the intent's
// imported media, in place. It never touches the file. A replay for a path the
// intent already holds returns that record with created=false.
func (e *Engine) AdoptExisting(cmd AdoptExistingCommand) (*ImportedMediaFile, bool, error) {
	if cmd.Path == "" || !filepath.IsAbs(cmd.Path) {
		return nil, false, &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityIntent, EntityID: cmd.IntentID, Message: "adopt existing media requires an absolute path"}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Now()
	path := filepath.Clean(cmd.Path)

	var file *ImportedMediaFile
	var attempt *DownloadAttempt
	created := false
	err := e.repo.WithTx(func(tx *Repository) error {
		existing, err := tx.activeImportedMediaAt(cmd.IntentID, path)
		if err != nil {
			return err
		}
		if existing != nil {
			file = existing
			return nil
		}
		intent, err := tx.GetIntent(cmd.IntentID)
		if err != nil {
			return err
		}
		// Transition keys carry the starting policy version so a later re-adoption
		// (after the file was removed and the intent reopened) is not a replay.
		key := func(step string) string {
			if cmd.IdempotencyKey == "" {
				return ""
			}
			return fmt.Sprintf("%s:%d:%s", cmd.IdempotencyKey, intent.PolicyVersion, step)
		}
		move := func(to IntentState, reason, step string) error {
			if err := ValidateTransition(intent.State.State(), to.State(), reason); err != nil {
				return &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityIntent, EntityID: intent.ID, From: string(intent.State), To: string(to), Reason: reason, Message: err.Error()}
			}
			ok, err := tx.CompareAndSwapIntentState(intent.ID, string(intent.State), string(to), reason, intent.PolicyVersion+1, now)
			if err != nil {
				return err
			}
			if !ok {
				return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intent.ID, Message: fmt.Sprintf("intent %d changed concurrently", intent.ID)}
			}
			if err := tx.AppendTransition(&Transition{EntityType: EntityIntent, EntityID: intent.ID, FromState: string(intent.State), ToState: string(to), Reason: reason, Actor: cmd.Actor, IdempotencyKey: key(step), CreatedAt: now}); err != nil {
				return err
			}
			intent.State, intent.Reason, intent.PolicyVersion = to, reason, intent.PolicyVersion+1
			return nil
		}

		switch intent.State {
		case IntentFulfilled:
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intent.ID, Message: "intent already has media"}
		case IntentSearching, IntentAttempting, IntentVerifying:
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intent.ID, Message: "intent is busy"}
		case IntentNeedsAttention:
			if err := move(IntentWanted, ReasonRetryFromNeedsAttention, "wanted"); err != nil {
				return err
			}
		case IntentCancelled:
			if err := move(IntentWanted, ReasonMonitoringReenabled, "wanted"); err != nil {
				return err
			}
		}
		if err := move(IntentVerifying, ReasonMediaAlreadyPresent, "verifying"); err != nil {
			return err
		}

		num, err := tx.NextAttemptNumber(intent.ID)
		if err != nil {
			return err
		}
		attempt = &DownloadAttempt{IntentID: intent.ID, AttemptNumber: num, State: AttemptImported, Reason: ReasonLibraryImported, SavePath: filepath.Dir(path), PolicyVersion: 1}
		if err := tx.CreateAttempt(attempt); err != nil {
			return err
		}
		if err := tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: attempt.ID, FromState: "", ToState: string(AttemptImported), Reason: ReasonLibraryImported, Actor: cmd.Actor, CreatedAt: now}); err != nil {
			return err
		}

		kind := "movie"
		if intent.MediaType == MediaTypeEpisode {
			kind = "episode"
		}
		if err := tx.CreateVerifiedMediaFile(&VerifiedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID, Path: path, SizeBytes: cmd.SizeBytes, Kind: kind, ShowTMDbID: cmd.ShowTMDbID, Episodes: cmd.Episodes, Confidence: 1, VerifiedAt: now}); err != nil {
			return err
		}
		plan := &ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: path, DestinationPath: path, RequestedMode: ImportModeExisting, EffectiveMode: ImportModeExisting, SizeBytes: cmd.SizeBytes, State: "committed", CreatedAt: now, UpdatedAt: now}
		if err := tx.CreateImportPlan(plan); err != nil {
			return err
		}
		file = &ImportedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID, ImportPlanID: plan.ID, SourcePath: path, Path: path, SizeBytes: cmd.SizeBytes, Mode: ImportModeExisting, ShowTMDbID: cmd.ShowTMDbID, Episodes: cmd.Episodes, ImportedAt: now}
		if err := tx.CreateImportedMediaFile(file); err != nil {
			return err
		}
		// Fulfilled only from verifying, after attempt.imported and the imported media row exist.
		if err := move(IntentFulfilled, ReasonFulfilledViaImport, "fulfilled"); err != nil {
			return err
		}

		kinds := []string{WorkKindSubtitleEvaluate}
		if intent.MediaType == MediaTypeEpisode {
			kinds = append(kinds, WorkKindShowsImportCommitted)
		}
		for _, k := range kinds {
			item := &WorkItem{Kind: k, IntentID: intent.ID, State: WorkPending, RunAt: now, MaxAttempts: 3, CreatedAt: now, UpdatedAt: now}
			if err := tx.CreateWorkItem(item); err != nil && !errors.Is(err, ErrDuplicate) {
				return err
			}
		}
		created = true
		return nil
	})
	if err != nil {
		return nil, false, asCommandError(err, EntityIntent, cmd.IntentID)
	}
	if created {
		e.publish(EventAttemptCreated, attempt)
		if fresh, err := e.repo.GetIntent(cmd.IntentID); err == nil {
			e.publish(EventIntentTransitioned, fresh)
		}
	}
	return file, created, nil
}

// activeImportedMediaAt returns the intent's non-removed imported file at path, or nil.
func (r *Repository) activeImportedMediaAt(intentID int64, path string) (*ImportedMediaFile, error) {
	file, err := scanImportedMedia(r.exec().QueryRow(`SELECT id, intent_id, attempt_id, import_plan_id, source_path, path, size_bytes, mode, show_tmdb_id, episodes, content_digest, imported_at, removed_at, removal_operation_id FROM fulfillment_imported_media_files WHERE intent_id=? AND path=? AND removed_at IS NULL ORDER BY id DESC LIMIT 1`, intentID, path))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find imported media at %s: %w", path, err)
	}
	return file, nil
}
