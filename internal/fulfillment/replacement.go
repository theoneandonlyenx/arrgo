package fulfillment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

// ReplacementCommand supplies the health classification that triggered a
// replacement.
type ReplacementCommand struct {
	AttemptID            int64
	ClassificationReason string
	FailureReason        string
	Actor                Actor
	IdempotencyKey       string
}

// ReplacementResult exposes both the atomic local decision and the separately
// reconciled downloader removal.
type ReplacementResult struct {
	Original  *DownloadAttempt
	Successor *DownloadAttempt
	Blacklist *ReleaseBlacklist
	Outcome   *ReplacementOutcome
	Applied   bool
}

// ReplaceFailedAttempt atomically terminalizes an eligible attempt, blacklists
// its hash, and allocates at most one accepted reservoir successor. It never
// calls a downloader.
func (e *Engine) ReplaceFailedAttempt(cmd ReplacementCommand) (*ReplacementResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if strings.TrimSpace(cmd.ClassificationReason) == "" {
		return nil, fmt.Errorf("replace failed attempt: classification reason is required")
	}
	failureReason := cmd.FailureReason
	if failureReason == "" {
		failureReason = ReasonAttemptFailedHealth
	}
	if failureReason != ReasonAttemptFailedHealth && failureReason != ReasonAttemptFailedMissing {
		return nil, fmt.Errorf("replace failed attempt: invalid failure reason %q", failureReason)
	}
	now := e.clock.Now()
	result := &ReplacementResult{}
	err := e.repo.WithTx(func(tx *Repository) error {
		if outcome, err := tx.GetReplacementOutcome(cmd.AttemptID); err == nil {
			return e.loadReplacementResult(tx, cmd.AttemptID, outcome, result)
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}

		original, err := tx.GetAttempt(cmd.AttemptID)
		if err != nil {
			return err
		}
		recoveringMissing := original.State == AttemptFailed && original.Reason == ReasonAttemptFailedMissing && failureReason == ReasonAttemptFailedMissing
		if !recoveringMissing && original.State != AttemptQueued && original.State != AttemptActive {
			return &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityAttempt, EntityID: original.ID,
				From: string(original.State), To: string(AttemptFailed), Reason: failureReason,
				Message: fmt.Sprintf("attempt %d is not eligible for replacement", original.ID)}
		}
		intent, err := tx.GetIntent(original.IntentID)
		if err != nil {
			return err
		}
		if intent.State != IntentAttempting {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intent.ID,
				Message: fmt.Sprintf("intent %d is not attempting", intent.ID)}
		}
		count, err := tx.CountNonTerminalAttempts(intent.ID)
		if err != nil {
			return err
		}
		wantNonTerminal := 1
		if recoveringMissing {
			wantNonTerminal = 0
		}
		if count != wantNonTerminal {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: original.ID,
				Message: fmt.Sprintf("intent %d has %d non-terminal attempts", intent.ID, count)}
		}

		canonicalHash := canonicalOrLegacyHash(original.InfoHash)
		if canonicalHash == "" {
			return fmt.Errorf("replace failed attempt: attempt %d has no info hash", original.ID)
		}
		if !recoveringMissing {
			fromState := original.State
			applied, err := tx.CompareAndSwapAttemptState(original.ID, string(fromState), string(AttemptFailed), failureReason, original.PolicyVersion+1)
			if err != nil {
				return err
			}
			if !applied {
				return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: original.ID, Message: "attempt changed concurrently"}
			}
			original.State, original.Reason, original.PolicyVersion = AttemptFailed, failureReason, original.PolicyVersion+1
			if err := tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: original.ID, FromState: string(fromState), ToState: string(AttemptFailed),
				Reason: failureReason, Actor: cmd.Actor, IdempotencyKey: cmd.IdempotencyKey, Metadata: replacementMetadata(cmd.ClassificationReason), CreatedAt: now}); err != nil {
				return err
			}
		}
		rule := &ReleaseBlacklist{IntentID: intent.ID, CanonicalHash: canonicalHash, OriginatingAttemptID: original.ID,
			ClassificationReason: cmd.ClassificationReason, Actor: cmd.Actor, CreatedAt: now}
		if err := tx.CreateReleaseBlacklist(rule); err != nil {
			return err
		}

		outcome := &ReplacementOutcome{OriginatingAttemptID: original.ID, RemovalState: "pending", CreatedAt: now, UpdatedAt: now}
		upgrading, err := tx.InQualityUpgrade(intent.ID)
		if err != nil {
			return err
		}
		var entry *CandidateReservoirEntry
		if upgrading {
			// The next reservoir entry is not checked against the current file and can be a
			// downgrade; the retry controller returns the intent to the file it already has.
			err = ErrNotFound
			outcome.LastError = "quality upgrade failed; keeping the current file"
		} else {
			var busy error
			entry, busy, err = firstReplacementNotInFlightElsewhere(tx, intent.ID, now)
			if errors.Is(err, ErrNotFound) && busy != nil {
				outcome.LastError = busy.Error()
			}
		}
		if errors.Is(err, ErrNotFound) {
			outcome.SelectionState = "exhausted"
		} else if err != nil {
			return err
		} else {
			number, err := tx.NextAttemptNumber(intent.ID)
			if err != nil {
				return err
			}
			rationale, err := json.Marshal(struct {
				ReservoirEntryID int64  `json:"reservoirEntryId"`
				Rank             int    `json:"rank"`
				PolicyVersion    int    `json:"policyVersion"`
				Reason           string `json:"reason"`
			}{entry.ID, entry.Rank, entry.PolicyVersion, "replacement_next_eligible_candidate"})
			if err != nil {
				return err
			}
			magnet, err := replacementMagnet(tx, entry)
			if err != nil {
				outcome.SelectionState, outcome.LastError = "exhausted", err.Error()
			} else {
				profileID, profileVersion := original.SelectedProfileID, original.SelectedProfileVersion
				if profileID == 0 {
					profileID = intent.QualityProfileID
				}
				if profileVersion == 0 {
					profileVersion = intent.PolicyVersion
				}
				successor := &DownloadAttempt{IntentID: intent.ID, CandidateID: entry.SourceCandidateID, AttemptNumber: number,
					InfoHash: canonicalOrLegacyHash(entry.InfoHash), State: AttemptPending, Reason: ReasonCandidateSelected, SavePath: original.SavePath,
					PolicyVersion: entry.PolicyVersion, SelectedProfileID: profileID, SelectedProfileVersion: profileVersion,
					SelectedCandidateRationale: rationale, SelectedMagnet: magnet}
				if err := tx.CreateAttempt(successor); err != nil {
					return err
				}
				if err := tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: successor.ID, FromState: "", ToState: string(AttemptPending),
					Reason: ReasonAttemptCreated, Actor: cmd.Actor, CreatedAt: now, Metadata: rationale}); err != nil {
					return err
				}
				outcome.SelectionState, outcome.SuccessorAttemptID = "successor", successor.ID
				result.Successor = successor
			}
		}
		if err := tx.CreateReplacementOutcome(outcome); err != nil {
			return err
		}
		result.Original, result.Blacklist, result.Outcome, result.Applied = original, rule, outcome, true
		return nil
	})
	if err != nil {
		return nil, asCommandError(err, EntityAttempt, cmd.AttemptID)
	}
	if result.Applied {
		e.publish(EventAttemptTransitioned, result.Original)
		if result.Successor != nil {
			e.publish(EventAttemptCreated, result.Successor)
		}
	}
	return result, nil
}

// firstReplacementNotInFlightElsewhere returns the best eligible candidate that no
// other intent is already downloading (e.g. a season pack): never start a
// duplicate download, but do not give up while a lower-ranked one is free. With
// none free it returns ErrNotFound and why the busy ones were skipped.
func firstReplacementNotInFlightElsewhere(tx *Repository, intentID int64, now time.Time) (*CandidateReservoirEntry, error, error) {
	entries, err := tx.ListEligibleReplacementCandidates(intentID, now)
	if err != nil {
		return nil, nil, err
	}
	var busy error
	for _, entry := range entries {
		other, err := tx.FindActiveAttemptForHash(entry.InfoHash, intentID)
		if errors.Is(err, ErrNotFound) {
			return entry, nil, nil
		}
		if err != nil {
			return nil, nil, err
		}
		if busy == nil {
			busy = fmt.Errorf("%w: attempt %d on intent %d", ErrAttemptInFlightElsewhere, other.ID, other.IntentID)
		}
	}
	return nil, busy, ErrNotFound
}

// attemptProfileSnapshot prefers the quality-profile snapshot carried on the
// reservoir entry, else the fallback. Reservoir rows loaded from the database
// carry zeros, so the fallback keeps import-time profile validation working.
func attemptProfileSnapshot(entry *CandidateReservoirEntry, fallbackProfileID, fallbackProfileVersion int) (profileID int, profileVersion int) {
	profileID, profileVersion = entry.SelectedProfileID, entry.SelectedProfileVersion
	if profileID == 0 {
		profileID = fallbackProfileID
	}
	if profileVersion == 0 {
		profileVersion = fallbackProfileVersion
	}
	return profileID, profileVersion
}

// replacementMagnet accepts only an exact durable raw-provenance magnet whose
// BTIH canonical identity matches the selected candidate. It never generates a
// magnet from a hash.
func replacementMagnet(tx *Repository, entry *CandidateReservoirEntry) (string, error) {
	raw := entry.Raw
	if raw == "" && entry.SourceCandidateID != 0 {
		candidate, err := tx.GetCandidate(entry.SourceCandidateID)
		if err != nil {
			return "", err
		}
		raw = candidate.Raw
	}
	var provenance []indexer.Torrent
	if err := json.Unmarshal([]byte(raw), &provenance); err != nil {
		return "", fmt.Errorf("%w: replacement candidate %d has invalid raw provenance", ErrCandidateProvenance, entry.ID)
	}
	want := canonicalOrLegacyHash(entry.InfoHash)
	for _, torrent := range provenance {
		if hash, ok := indexer.CanonicalInfoHash(downloader.HashFromMagnet(torrent.Magnet)); ok && hash == want {
			return torrent.Magnet, nil
		}
	}
	return "", fmt.Errorf("%w: replacement candidate %d has no matching persisted magnet", ErrCandidateProvenance, entry.ID)
}

func (e *Engine) loadReplacementResult(tx *Repository, attemptID int64, outcome *ReplacementOutcome, result *ReplacementResult) error {
	original, err := tx.GetAttempt(attemptID)
	if err != nil {
		return err
	}
	rule, err := tx.GetReleaseBlacklistByOriginatingAttempt(attemptID)
	if err != nil {
		return err
	}
	result.Original, result.Blacklist, result.Outcome = original, rule, outcome
	if outcome.SuccessorAttemptID != 0 {
		result.Successor, err = tx.GetAttempt(outcome.SuccessorAttemptID)
	}
	return err
}

func replacementMetadata(classification string) []byte {
	b, _ := json.Marshal(struct {
		ClassificationReason string `json:"classificationReason"`
	}{classification})
	return b
}

// ReplacementService keeps remote removal and add outside local transactions.
type ReplacementService struct {
	repo   *Repository
	engine *Engine
	client downloader.Client
	mu     sync.Mutex
}

func NewReplacementService(repo *Repository, engine *Engine, client downloader.Client) (*ReplacementService, error) {
	if repo == nil || engine == nil || client == nil {
		return nil, fmt.Errorf("new replacement service: repository, engine, and downloader client are required")
	}
	return &ReplacementService{repo: repo, engine: engine, client: client}, nil
}

// Replace accepts only a persisted failed health decision, then records the
// local replacement decision and attempts a data-preserving remote removal.
func (s *ReplacementService) Replace(ctx context.Context, attemptID int64, actor Actor, idempotencyKey string) (*ReplacementResult, error) {
	health, err := s.repo.GetAttemptHealth(attemptID)
	if err != nil {
		return nil, err
	}
	if health.State != "failed" {
		return nil, &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityAttempt, EntityID: attemptID,
			Message: fmt.Sprintf("attempt %d health is %q, not failed", attemptID, health.State)}
	}
	return s.replace(ctx, ReplacementCommand{AttemptID: attemptID, ClassificationReason: health.Reason, Actor: actor, IdempotencyKey: idempotencyKey})
}

// Blocklist replaces a live attempt on an operator's word, whatever its health:
// the release is blacklisted, the torrent removed, and the next candidate tried.
func (s *ReplacementService) Blocklist(ctx context.Context, attemptID int64, actor Actor, idempotencyKey string) (*ReplacementResult, error) {
	return s.replace(ctx, ReplacementCommand{AttemptID: attemptID, ClassificationReason: "operator_blocklisted", Actor: actor, IdempotencyKey: idempotencyKey})
}

// ReplaceMissing records a replacement after a fresh downloader list proves an
// active torrent disappeared. It does not manufacture a health classification.
func (s *ReplacementService) ReplaceMissing(ctx context.Context, attemptID int64, actor Actor, idempotencyKey string) (*ReplacementResult, error) {
	return s.replace(ctx, ReplacementCommand{AttemptID: attemptID, ClassificationReason: ReasonAttemptFailedMissing,
		FailureReason: ReasonAttemptFailedMissing, Actor: actor, IdempotencyKey: idempotencyKey})
}

func (s *ReplacementService) replace(ctx context.Context, cmd ReplacementCommand) (*ReplacementResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.engine.ReplaceFailedAttempt(cmd)
	if err != nil {
		return nil, err
	}
	removalErr := s.reconcileRemoval(ctx, cmd.AttemptID)
	if outcome, getErr := s.repo.GetReplacementOutcome(cmd.AttemptID); getErr == nil {
		result.Outcome = outcome
		if outcome.SuccessorAttemptID != 0 {
			if successor, successorErr := s.repo.GetAttempt(outcome.SuccessorAttemptID); successorErr == nil {
				result.Successor = successor
			} else if removalErr == nil {
				return result, successorErr
			}
		}
	} else if removalErr == nil {
		return result, getErr
	}
	return result, removalErr
}

// ReconcileRemoval recovers a removal and activates its successor only after
// the data-preserving remove is durably confirmed.
func (s *ReplacementService) ReconcileRemoval(ctx context.Context, attemptID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reconcileRemoval(ctx, attemptID)
}

func (s *ReplacementService) reconcileRemoval(ctx context.Context, attemptID int64) error {
	outcome, err := s.repo.GetReplacementOutcome(attemptID)
	if err != nil {
		return err
	}
	removalVerified := false
	if outcome.RemovalState != "confirmed" {
		err = safeRemove(ctx, s.repo, s.client, attemptID, false, func() error {
			attempt, getErr := s.repo.GetAttempt(attemptID)
			if getErr != nil {
				return getErr
			}
			if other, findErr := s.repo.FindActiveAttemptForHash(attempt.InfoHash, attempt.IntentID); findErr == nil {
				return fmt.Errorf("%w: attempt %d on intent %d", ErrAttemptInFlightElsewhere, other.ID, other.IntentID)
			} else if !errors.Is(findErr, ErrNotFound) {
				return findErr
			}
			return ensureIntentAttempting(s.repo, attempt.IntentID)
		})
		state, message := "confirmed", ""
		if err != nil {
			state, message = "unknown", err.Error()
		} else if err = s.confirmAbsent(ctx, attemptID); err != nil {
			state, message = "unknown", err.Error()
		} else if outcome.SuccessorAttemptID == 0 {
			// Retain deterministic selection/provenance rejection evidence.
			message = outcome.LastError
		}
		if updateErr := s.repo.UpdateReplacementRemoval(attemptID, state, message, s.engine.clock.Now()); updateErr != nil {
			return updateErr
		}
		outcome.RemovalState = state
		if err != nil {
			return err
		}
		removalVerified = true
	}
	// A recorded remove acknowledgment is not proof; confirm absence first.
	if !removalVerified {
		if err := s.confirmAbsent(ctx, attemptID); err != nil {
			if updateErr := s.repo.UpdateReplacementRemoval(attemptID, "unknown", err.Error(), s.engine.clock.Now()); updateErr != nil {
				return updateErr
			}
			return err
		}
	}
	if outcome.SuccessorAttemptID == 0 {
		return nil
	}
	successor, err := s.repo.GetAttempt(outcome.SuccessorAttemptID)
	if err != nil || successor.State != AttemptPending {
		return err
	}
	if successor.SelectedMagnet == "" {
		return fmt.Errorf("replacement successor %d lacks persisted magnet", successor.ID)
	}
	if present, err := s.successorPresent(ctx, successor); err != nil {
		return err
	} else if present {
		_, err = s.engine.QueueReplacementSuccessor(attemptID, successor.ID, canonicalOrLegacyHash(successor.InfoHash))
		return err
	}
	if err := ensureIntentAttempting(s.repo, successor.IntentID); err != nil {
		return err
	}
	if err := s.client.Add(ctx, successor.SelectedMagnet, downloader.AddOptions{SavePath: successor.SavePath, Tags: []string{OwnershipTag}}); err != nil {
		_ = s.repo.UpdateReplacementRemoval(attemptID, "confirmed", err.Error(), s.engine.clock.Now())
		return err
	}
	s.engine.notifyGrabbed(ctx, successor)
	_, err = s.engine.QueueReplacementSuccessor(attemptID, successor.ID, canonicalOrLegacyHash(successor.InfoHash))
	return err
}

// confirmAbsent treats a successful remove command as untrusted until the
// downloader's observed state no longer contains the condemned torrent.
func (s *ReplacementService) confirmAbsent(ctx context.Context, attemptID int64) error {
	attempt, err := s.repo.GetAttempt(attemptID)
	if err != nil {
		return err
	}
	_, err = s.client.Inspect(ctx, attempt.DownloaderHash)
	if downloader.KindOf(err) == downloader.ErrKindNotFound {
		return nil
	}
	if err != nil {
		return fmt.Errorf("confirm replacement removal for attempt %d: %w", attemptID, err)
	}
	return fmt.Errorf("confirm replacement removal for attempt %d: torrent still present", attemptID)
}

// successorPresent uses the successor's canonical identity as the idempotency
// key for remote Add. A prior Add may have succeeded before local queueing.
func (s *ReplacementService) successorPresent(ctx context.Context, successor *DownloadAttempt) (bool, error) {
	hash := canonicalOrLegacyHash(successor.InfoHash)
	torrent, err := s.client.Inspect(ctx, hash)
	if downloader.KindOf(err) == downloader.ErrKindNotFound {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspect replacement successor %d: %w", successor.ID, err)
	}
	if canonicalOrLegacyHash(torrent.Hash) != hash {
		return false, fmt.Errorf("inspect replacement successor %d: returned mismatched hash", successor.ID)
	}
	return true, nil
}

// ActivateRankingSuccessor applies a reversible ranking switch for a pending
// successor: pause the parked predecessor without deleting partial data, resume
// the retained target or add its exact persisted magnet, confirm presence and
// queue the successor. It is idempotent and restart-safe (driven by the durable
// switch decision, never double-adds); downloader unavailability is an error,
// never success. Returns false when the attempt is not a ranking successor.
func (s *ReplacementService) ActivateRankingSuccessor(ctx context.Context, attempt *DownloadAttempt) (bool, error) {
	decision, err := s.rankingDecisionFor(attempt)
	if err != nil {
		return false, err
	}
	if decision == nil {
		return false, nil
	}
	if decision.ActivationState == "activated" {
		return true, nil
	}
	if decision.ActivationState == "unconfirmed" {
		if err := s.client.Resume(ctx, canonicalOrLegacyHash(decision.FromHash)); err != nil {
			return true, fmt.Errorf("restore unconfirmed ranking predecessor %d: %w", attempt.ID, err)
		}
		if err := s.recordActivation(decision, "pending", map[string]any{"restoredPriorHash": decision.FromHash}); err != nil {
			return true, fmt.Errorf("restore unconfirmed ranking predecessor %d: persist activation: %w", attempt.ID, err)
		}
		// Restoration is its own remote effect. Retry the target on a later
		// reconciliation pass, never while predecessor state was uncertain.
		return true, fmt.Errorf("ranking predecessor %d restored; retry activation later", decision.FromAttemptID)
	}
	targetHash := canonicalOrLegacyHash(attempt.InfoHash)
	// Queueing the successor and recording activation are separate durable
	// commits. If the latter fails after queueing, reconciliation reaches this
	// branch on the queued attempt and finalizes evidence without replaying
	// pause/resume/add effects.
	if attempt.State == AttemptQueued {
		// A queued successor may never have had its predecessor parked (crash
		// before recording activation, or queued from an already-complete
		// target), so re-apply the pause idempotently.
		if _, err := s.pauseParkedPredecessor(ctx, decision.FromHash); err != nil {
			return true, fmt.Errorf("finalize ranking successor %d: pause predecessor: %w", attempt.ID, err)
		}
		if err := s.confirmSwitchTarget(ctx, targetHash); err != nil {
			return true, fmt.Errorf("finalize ranking successor %d: %w", attempt.ID, err)
		}
		if err := s.recordActivation(decision, "activated", map[string]any{"hash": targetHash, "recovered": true}); err != nil {
			return true, fmt.Errorf("finalize ranking successor %d: persist activation: %w", attempt.ID, err)
		}
		return true, nil
	}
	// A health switch never deletes partial data. If pausing fails, do not
	// start the target.
	completed, err := s.pauseParkedPredecessor(ctx, decision.FromHash)
	if err != nil {
		return true, fmt.Errorf("activate ranking successor %d: pause predecessor: %w", attempt.ID, err)
	}
	if completed {
		return true, s.recoverCompletedPredecessor(decision, attempt)
	}
	if err := s.activateSwitchTarget(ctx, attempt, targetHash); err != nil {
		if rollbackErr := s.rollbackSwitch(ctx, decision, attempt, err); rollbackErr != nil {
			return true, fmt.Errorf("activate ranking successor %d: %w (rollback: %v)", attempt.ID, err, rollbackErr)
		}
		return true, fmt.Errorf("activate ranking successor %d: %w", attempt.ID, err)
	}
	if err := s.confirmSwitchTarget(ctx, targetHash); err != nil {
		if recordErr := s.recordActivation(decision, "pending", map[string]any{"error": err.Error(), "stage": "confirm"}); recordErr != nil {
			return true, fmt.Errorf("activate ranking successor %d: %w (persist activation: %v)", attempt.ID, err, recordErr)
		}
		return true, fmt.Errorf("activate ranking successor %d: %w", attempt.ID, err)
	}
	if _, err := s.engine.QueueControllerSuccessor(attempt.ID, targetHash); err != nil {
		if recordErr := s.recordActivation(decision, "pending", map[string]any{"error": err.Error(), "stage": "queue"}); recordErr != nil {
			return true, fmt.Errorf("activate ranking successor %d: queue: %w (persist activation: %v)", attempt.ID, err, recordErr)
		}
		return true, fmt.Errorf("activate ranking successor %d: queue: %w", attempt.ID, err)
	}
	if err := s.recordActivation(decision, "activated", map[string]any{"hash": targetHash}); err != nil {
		return true, fmt.Errorf("activate ranking successor %d: persist activation: %w", attempt.ID, err)
	}
	return true, nil
}

// rankingDecisionFor returns the switch decision that produced this successor
// attempt, or nil when the attempt came from a non-ranking path.
func (s *ReplacementService) rankingDecisionFor(attempt *DownloadAttempt) (*CandidateSwitchDecision, error) {
	if attempt == nil {
		return nil, fmt.Errorf("ranking decision for: nil attempt")
	}
	decisions, err := s.repo.ListCandidateSwitchDecisions(attempt.IntentID)
	if err != nil {
		return nil, err
	}
	for _, d := range decisions {
		if d.ToAttemptID == attempt.ID {
			return d, nil
		}
	}
	return nil, nil
}

// pauseParkedPredecessor halts the superseded torrent without deleting data.
// Absent is fine (already removed externally); unknown stays an error so the
// switch never proceeds on incomplete evidence. A torrent that is no longer
// active (paused/seeding/complete) is left alone.
func (s *ReplacementService) pauseParkedPredecessor(ctx context.Context, fromHash string) (bool, error) {
	if fromHash == "" {
		return false, nil
	}
	return s.pauseUnlessInactive(ctx, canonicalOrLegacyHash(fromHash))
}

func (s *ReplacementService) pauseUnlessInactive(ctx context.Context, hash string) (bool, error) {
	torrent, err := s.client.Inspect(ctx, hash)
	if downloader.KindOf(err) == downloader.ErrKindNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Completion observed on the not-yet-paused source aborts the pause: it
	// already holds every byte, so it is recovered for verification instead.
	if torrent.IsComplete() {
		return true, nil
	}
	switch torrent.State {
	case downloader.StatePaused, downloader.StateSeeding:
		return false, nil
	}
	return false, s.client.Pause(ctx, hash)
}

// activateSwitchTarget resumes a retained target torrent under ArrGo ownership
// or adds the exact persisted magnet when the target is absent. Save-path and
// ownership mismatches are conflicts, never silent reuse.
func (s *ReplacementService) activateSwitchTarget(ctx context.Context, attempt *DownloadAttempt, targetHash string) error {
	torrent, err := s.client.Inspect(ctx, targetHash)
	if err == nil {
		if !hasArrgoOwnership(torrent.Tags) {
			return fmt.Errorf("switch target %s exists but is not owned by arrgo", targetHash)
		}
		if attempt.SavePath != "" && torrent.SavePath != attempt.SavePath {
			return fmt.Errorf("switch target %s save path %q mismatches attempt %q", targetHash, torrent.SavePath, attempt.SavePath)
		}
		if torrent.State == downloader.StatePaused {
			return s.client.Resume(ctx, targetHash)
		}
		return nil
	}
	if downloader.KindOf(err) != downloader.ErrKindNotFound {
		return err
	}
	if attempt.SelectedMagnet == "" {
		return fmt.Errorf("switch successor %d has no persisted magnet to add", attempt.ID)
	}
	if err := s.client.Add(ctx, attempt.SelectedMagnet, downloader.AddOptions{SavePath: attempt.SavePath, Tags: []string{OwnershipTag}}); err != nil {
		return err
	}
	s.engine.notifyGrabbed(ctx, attempt)
	return nil
}

func (s *ReplacementService) confirmSwitchTarget(ctx context.Context, targetHash string) error {
	torrent, err := s.client.Inspect(ctx, targetHash)
	if downloader.KindOf(err) == downloader.ErrKindNotFound {
		return fmt.Errorf("confirm switch target %s: torrent absent", targetHash)
	}
	if err != nil {
		return fmt.Errorf("confirm switch target %s: %w", targetHash, err)
	}
	if canonicalOrLegacyHash(torrent.Hash) != targetHash {
		return fmt.Errorf("confirm switch target %s: returned mismatched hash", targetHash)
	}
	return nil
}

// rollbackSwitch resumes the parked predecessor when it is safe to do so after
// a failed trial, and records the failed trial as durable rollback evidence so
// the intent stays recoverable and reconciliation can retry idempotently.
func (s *ReplacementService) rollbackSwitch(ctx context.Context, decision *CandidateSwitchDecision, attempt *DownloadAttempt, activationErr error) error {
	evidence := map[string]any{
		"error":     activationErr.Error(),
		"successor": attempt.ID,
		"toHash":    canonicalOrLegacyHash(attempt.InfoHash),
	}
	state := "pending"
	if decision.FromHash != "" {
		if err := s.client.Resume(ctx, canonicalOrLegacyHash(decision.FromHash)); err != nil {
			evidence["resumeError"] = err.Error()
			state = "unconfirmed"
		} else {
			evidence["resumedPriorHash"] = decision.FromHash
		}
	}
	// Keep the decision pending after restoring the predecessor. The next
	// reconciliation attempt may retry the target; rollback is evidence, not a
	// completed switch.
	return s.recordActivation(decision, state, evidence)
}

func (s *ReplacementService) recordActivation(decision *CandidateSwitchDecision, state string, evidence map[string]any) error {
	if decision == nil {
		return fmt.Errorf("record switch activation: decision is required")
	}
	payload := map[string]any{}
	for k, v := range evidence {
		payload[k] = v
	}
	if t, ok := payload["at"]; !ok || t == nil {
		payload["at"] = s.engine.clock.Now().Format(time.RFC3339)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("record switch activation: %w", err)
	}
	if err := s.repo.UpdateCandidateSwitchActivation(decision.ID, state, raw); err != nil {
		return err
	}
	return nil
}

// recoverCompletedPredecessor gives an unexpectedly completed parked torrent
// precedence over the trial. It supersedes the pending target and creates a
// fresh queued attempt for the completed source so ordinary verification owns
// the import path.
func (s *ReplacementService) recoverCompletedPredecessor(decision *CandidateSwitchDecision, target *DownloadAttempt) error {
	evidence, err := json.Marshal(map[string]any{"reason": "predecessor_completed", "hash": decision.FromHash, "at": s.engine.clock.Now().Format(time.RFC3339)})
	if err != nil {
		return fmt.Errorf("marshal completed predecessor recovery: %w", err)
	}
	recovered, err := s.engine.RecoverCompletedRankingPredecessor(decision, target.ID, evidence)
	if err != nil {
		return fmt.Errorf("recover completed ranking predecessor: %w", err)
	}
	_ = recovered
	return nil
}

func hasArrgoOwnership(tags []string) bool {
	for _, tag := range tags {
		if tag == OwnershipTag {
			return true
		}
	}
	return false
}

// QueueReplacementSuccessor commits the downloader identity and pending->queued
// transition after Add succeeds. Replays are harmless after process restart.
func (e *Engine) QueueReplacementSuccessor(originatingAttemptID, successorAttemptID int64, downloaderHash string) (*DownloadAttempt, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var successor *DownloadAttempt
	err := e.repo.WithTx(func(tx *Repository) error {
		outcome, err := tx.GetReplacementOutcome(originatingAttemptID)
		if err != nil {
			return err
		}
		if outcome.RemovalState != "confirmed" || outcome.SuccessorAttemptID != successorAttemptID {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: successorAttemptID, Message: "replacement removal is not confirmed"}
		}
		successor, err = tx.GetAttempt(successorAttemptID)
		if err != nil {
			return err
		}
		if successor.State == AttemptQueued {
			return nil
		}
		if successor.State != AttemptPending {
			return &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityAttempt, EntityID: successor.ID, Message: "replacement successor is not pending"}
		}
		if successor.DownloaderHash != "" && canonicalOrLegacyHash(successor.DownloaderHash) != downloaderHash {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: successor.ID, Message: "replacement successor downloader hash changed"}
		}
		successor.DownloaderHash = downloaderHash
		successor.State, successor.Reason, successor.PolicyVersion = AttemptQueued, ReasonAttemptAddSucceeded, successor.PolicyVersion+1
		if err := tx.UpdateAttempt(successor); err != nil {
			return err
		}
		return tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: successor.ID, FromState: string(AttemptPending), ToState: string(AttemptQueued), Reason: ReasonAttemptAddSucceeded, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("replacement-add:%d", successor.ID), CreatedAt: e.clock.Now()})
	})
	if err != nil {
		return nil, asCommandError(err, EntityAttempt, successorAttemptID)
	}
	e.publish(EventAttemptTransitioned, successor)
	return successor, nil
}

// CreateControllerSuccessor atomically selects durable provenance after the
// prior attempt has safely left the downloader. It never weakens the profile.
func (e *Engine) CreateControllerSuccessor(intentID int64, entry *CandidateReservoirEntry, actor Actor, idempotencyKey string) (*DownloadAttempt, error) {
	if entry == nil || entry.IntentID != intentID {
		return nil, fmt.Errorf("create controller successor: intent-scoped candidate is required")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Now()
	var successor *DownloadAttempt
	err := e.repo.WithTx(func(tx *Repository) error {
		intent, err := tx.GetIntent(intentID)
		if err != nil {
			return err
		}
		if intent.State != IntentWanted {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intentID, Message: "intent is not ready for retry successor"}
		}
		if count, err := tx.CountNonTerminalAttempts(intentID); err != nil {
			return err
		} else if count != 0 {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: intentID, Message: "active attempt blocks retry successor"}
		}
		if other, ferr := tx.FindActiveAttemptForHash(entry.InfoHash, intentID); ferr == nil {
			return fmt.Errorf("%w: intent %d, attempt %d on intent %d", ErrAttemptInFlightElsewhere, intentID, other.ID, other.IntentID)
		} else if !errors.Is(ferr, ErrNotFound) {
			return ferr
		}
		magnet, err := replacementMagnet(tx, entry)
		if err != nil {
			return err
		}
		number, err := tx.NextAttemptNumber(intentID)
		if err != nil {
			return err
		}
		profileID, profileVersion := attemptProfileSnapshot(entry, intent.QualityProfileID, intent.PolicyVersion)
		successor = &DownloadAttempt{IntentID: intentID, CandidateID: entry.SourceCandidateID, AttemptNumber: number, InfoHash: canonicalOrLegacyHash(entry.InfoHash), State: AttemptPending, Reason: ReasonCandidateSelected, PolicyVersion: entry.PolicyVersion, SelectedProfileID: profileID, SelectedProfileVersion: profileVersion, SelectedMagnet: magnet}
		if err := tx.CreateAttempt(successor); err != nil {
			return err
		}
		applied, err := tx.CompareAndSwapIntentState(intentID, string(IntentWanted), string(IntentAttempting), ReasonCandidateSelected, intent.PolicyVersion+1, now)
		if err != nil {
			return err
		}
		if !applied {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intentID, Message: "intent changed concurrently"}
		}
		if err := tx.AppendTransition(&Transition{EntityType: EntityIntent, EntityID: intentID, FromState: string(IntentWanted), ToState: string(IntentAttempting), Reason: ReasonCandidateSelected, Actor: actor, IdempotencyKey: idempotencyKey, CreatedAt: now}); err != nil {
			return err
		}
		return tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: successor.ID, FromState: "", ToState: string(AttemptPending), Reason: ReasonAttemptCreated, Actor: actor, CreatedAt: now})
	})
	if err != nil {
		return nil, asCommandError(err, EntityAttempt, intentID)
	}
	e.publish(EventAttemptCreated, successor)
	if intent, err := e.repo.GetIntent(intentID); err == nil {
		e.publish(EventIntentTransitioned, intent)
	}
	return successor, nil
}

// CreateQualityUpgradeSuccessor records the fulfilled-to-wanted reopening and
// its successor together, so a crash cannot leave an approved upgrade without
// durable work to execute.
func (e *Engine) CreateQualityUpgradeSuccessor(intentID int64, entry *CandidateReservoirEntry, actor Actor, idempotencyKey string) (*DownloadAttempt, error) {
	if entry == nil || entry.IntentID != intentID {
		return nil, fmt.Errorf("create quality upgrade successor: intent-scoped candidate is required")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Now()
	var successor *DownloadAttempt
	err := e.repo.WithTx(func(tx *Repository) error {
		intent, err := tx.GetIntent(intentID)
		if err != nil {
			return err
		}
		if intent.State != IntentFulfilled {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intentID, Message: "intent is not fulfilled for a quality upgrade"}
		}
		if count, err := tx.CountNonTerminalAttempts(intentID); err != nil {
			return err
		} else if count != 0 {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: intentID, Message: "active attempt blocks quality upgrade"}
		}
		if other, ferr := tx.FindActiveAttemptForHash(entry.InfoHash, intentID); ferr == nil {
			return fmt.Errorf("%w: intent %d, attempt %d on intent %d", ErrAttemptInFlightElsewhere, intentID, other.ID, other.IntentID)
		} else if !errors.Is(ferr, ErrNotFound) {
			return ferr
		}
		magnet, err := replacementMagnet(tx, entry)
		if err != nil {
			return err
		}
		number, err := tx.NextAttemptNumber(intentID)
		if err != nil {
			return err
		}
		profileID, profileVersion := attemptProfileSnapshot(entry, intent.QualityProfileID, intent.PolicyVersion)
		successor = &DownloadAttempt{IntentID: intentID, CandidateID: entry.SourceCandidateID, AttemptNumber: number, InfoHash: canonicalOrLegacyHash(entry.InfoHash), State: AttemptPending, Reason: ReasonCandidateSelected, PolicyVersion: entry.PolicyVersion, SelectedProfileID: profileID, SelectedProfileVersion: profileVersion, SelectedMagnet: magnet}
		if err := tx.CreateAttempt(successor); err != nil {
			return err
		}
		if ok, err := tx.CompareAndSwapIntentState(intentID, string(IntentFulfilled), string(IntentWanted), ReasonQualityUpgradeRequested, intent.PolicyVersion+1, now); err != nil || !ok {
			if err != nil {
				return err
			}
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intentID, Message: "intent changed while reopening quality upgrade"}
		}
		if err := tx.AppendTransition(&Transition{EntityType: EntityIntent, EntityID: intentID, FromState: string(IntentFulfilled), ToState: string(IntentWanted), Reason: ReasonQualityUpgradeRequested, Actor: actor, IdempotencyKey: idempotencyKey + ":reopen", CreatedAt: now}); err != nil {
			return err
		}
		if ok, err := tx.CompareAndSwapIntentState(intentID, string(IntentWanted), string(IntentAttempting), ReasonCandidateSelected, intent.PolicyVersion+2, now); err != nil || !ok {
			if err != nil {
				return err
			}
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intentID, Message: "intent changed while creating quality upgrade"}
		}
		if err := tx.AppendTransition(&Transition{EntityType: EntityIntent, EntityID: intentID, FromState: string(IntentWanted), ToState: string(IntentAttempting), Reason: ReasonCandidateSelected, Actor: actor, IdempotencyKey: idempotencyKey, CreatedAt: now}); err != nil {
			return err
		}
		return tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: successor.ID, FromState: "", ToState: string(AttemptPending), Reason: ReasonAttemptCreated, Actor: actor, CreatedAt: now})
	})
	if err != nil {
		return nil, asCommandError(err, EntityAttempt, intentID)
	}
	e.publish(EventAttemptCreated, successor)
	if intent, err := e.repo.GetIntent(intentID); err == nil {
		e.publish(EventIntentTransitioned, intent)
	}
	return successor, nil
}

// reverifyAttemptBudget bounds re-verification of a torrent whose verification
// failed terminally: the original failure counts one, so at most one re-verify
// successor is ever created before search takes over.
const reverifyAttemptBudget = 2

// CreateReverifySuccessor creates a pending attempt on the same candidate and
// hash as a verification-failed attempt whose content is still present: a
// rejection may come from a wrong mapping or probe, not unusable content. The
// intent must be attempting with no live attempt, and a hash is re-verified at
// most once (reverifyAttemptBudget).
func (e *Engine) CreateReverifySuccessor(intentID int64, sourceAttemptID int64, actor Actor, idempotencyKey string) (*DownloadAttempt, error) {
	if sourceAttemptID <= 0 {
		return nil, fmt.Errorf("create re-verify successor: source attempt is required")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Now()
	var successor *DownloadAttempt
	err := e.repo.WithTx(func(tx *Repository) error {
		intent, err := tx.GetIntent(intentID)
		if err != nil {
			return err
		}
		if intent.State != IntentAttempting && intent.State != IntentWanted {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intentID, Message: "intent is not ready for re-verification"}
		}
		source, err := tx.GetAttempt(sourceAttemptID)
		if err != nil {
			return err
		}
		if source.IntentID != intentID {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: sourceAttemptID, Message: "source attempt does not belong to intent"}
		}
		if source.State != AttemptFailed || source.Reason != ReasonAttemptVerificationFailed {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: sourceAttemptID, Message: "source attempt is not a terminal verification failure"}
		}
		if source.CandidateID == 0 || source.InfoHash == "" {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: sourceAttemptID, Message: "source attempt has no candidate to re-verify"}
		}
		if count, err := tx.CountNonTerminalAttempts(intentID); err != nil {
			return err
		} else if count != 0 {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: intentID, Message: "active attempt blocks re-verification"}
		}
		if count, err := tx.CountVerificationFailuresWithHash(intentID, source.InfoHash); err != nil {
			return err
		} else if count >= reverifyAttemptBudget {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: intentID, Message: "re-verification budget exhausted for torrent"}
		}
		var entry *CandidateReservoirEntry
		entries, err := tx.ListReservoirByIntent(intentID)
		if err != nil {
			return err
		}
		for _, candidate := range entries {
			if candidate.SourceCandidateID == source.CandidateID && candidate.Accepted {
				entry = candidate
				break
			}
		}
		if entry == nil {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: intentID, Message: "source candidate is no longer in the reservoir"}
		}
		if blacklisted, err := tx.IsHashBlacklisted(intentID, canonicalOrLegacyHash(entry.InfoHash), now); err != nil {
			return err
		} else if blacklisted {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: intentID, Message: "source torrent is blacklisted"}
		}
		magnet, err := replacementMagnet(tx, entry)
		if err != nil {
			return err
		}
		number, err := tx.NextAttemptNumber(intentID)
		if err != nil {
			return err
		}
		profileID, profileVersion := attemptProfileSnapshot(entry, source.SelectedProfileID, source.SelectedProfileVersion)
		successor = &DownloadAttempt{IntentID: intentID, CandidateID: entry.SourceCandidateID, AttemptNumber: number, InfoHash: canonicalOrLegacyHash(entry.InfoHash), State: AttemptPending, Reason: ReasonCandidateSelected, PolicyVersion: entry.PolicyVersion, SelectedProfileID: profileID, SelectedProfileVersion: profileVersion, SelectedMagnet: magnet}
		if err := tx.CreateAttempt(successor); err != nil {
			return err
		}
		return tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: successor.ID, FromState: "", ToState: string(AttemptPending), Reason: ReasonAttemptCreated, Actor: actor, CreatedAt: now})
	})
	if err != nil {
		return nil, asCommandError(err, EntityAttempt, intentID)
	}
	e.publish(EventAttemptCreated, successor)
	if intent, err := e.repo.GetIntent(intentID); err == nil {
		e.publish(EventIntentTransitioned, intent)
	}
	return successor, nil
}

// RecoverCompletedRankingPredecessor restores a completed torrent that won the
// race with a reversible trial. The old source remains immutable/superseded;
// the pending trial is superseded and a fresh successor carries the completed
// source into the normal verification path.
func (e *Engine) RecoverCompletedRankingPredecessor(decision *CandidateSwitchDecision, targetAttemptID int64, activationEvidence []byte) (*DownloadAttempt, error) {
	if decision == nil || decision.FromAttemptID <= 0 || targetAttemptID <= 0 {
		return nil, fmt.Errorf("recover completed ranking predecessor: decision and attempts are required")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Now()
	var recovered *DownloadAttempt
	err := e.repo.WithTx(func(tx *Repository) error {
		intent, err := tx.GetIntent(decision.IntentID)
		if err != nil {
			return err
		}
		if intent.State != IntentAttempting {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intent.ID, Message: "intent is not attempting"}
		}
		source, err := tx.GetAttempt(decision.FromAttemptID)
		if err != nil {
			return err
		}
		if source.IntentID != intent.ID || source.State != AttemptSuperseded {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: source.ID, Message: "ranking predecessor is not superseded"}
		}
		target, err := tx.GetAttempt(targetAttemptID)
		if err != nil {
			return err
		}
		if target.IntentID != intent.ID {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: target.ID, Message: "ranking target does not belong to intent"}
		}
		if target.State == AttemptSuperseded {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: target.ID, Message: "ranking target already recovered"}
		}
		if target.State != AttemptPending {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: target.ID, Message: "ranking target is no longer pending"}
		}
		if ok, err := tx.CompareAndSwapAttemptState(target.ID, string(AttemptPending), string(AttemptSuperseded), ReasonAttemptSuperseded, target.PolicyVersion+1); err != nil {
			return err
		} else if !ok {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: target.ID, Message: "ranking target changed concurrently"}
		}
		if err := tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: target.ID, FromState: string(AttemptPending), ToState: string(AttemptSuperseded), Reason: ReasonAttemptSuperseded, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("ranking-recover-supersede:%d", target.ID), CreatedAt: now}); err != nil {
			return err
		}
		number, err := tx.NextAttemptNumber(intent.ID)
		if err != nil {
			return err
		}
		recovered = &DownloadAttempt{IntentID: intent.ID, CandidateID: source.CandidateID, AttemptNumber: number, InfoHash: canonicalOrLegacyHash(decision.FromHash), DownloaderHash: canonicalOrLegacyHash(decision.FromHash), State: AttemptPending, Reason: ReasonCandidateSelected, PolicyVersion: source.PolicyVersion, SelectedProfileID: source.SelectedProfileID, SelectedProfileVersion: source.SelectedProfileVersion, SelectedCandidateRationale: source.SelectedCandidateRationale, SelectedMagnet: source.SelectedMagnet, SavePath: source.SavePath}
		if err := tx.CreateAttempt(recovered); err != nil {
			return err
		}
		if err := tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: recovered.ID, FromState: "", ToState: string(AttemptPending), Reason: ReasonAttemptCreated, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("ranking-recover-create:%d", target.ID), CreatedAt: now}); err != nil {
			return err
		}
		recovered.State, recovered.Reason, recovered.PolicyVersion = AttemptQueued, ReasonAttemptAddSucceeded, recovered.PolicyVersion+1
		if err := tx.UpdateAttempt(recovered); err != nil {
			return err
		}
		if err := tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: recovered.ID, FromState: string(AttemptPending), ToState: string(AttemptQueued), Reason: ReasonAttemptAddSucceeded, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("ranking-recover-queue:%d", target.ID), CreatedAt: now}); err != nil {
			return err
		}
		return tx.UpdateCandidateSwitchActivation(decision.ID, "rollback", activationEvidence)
	})
	if err != nil {
		return nil, asCommandError(err, EntityAttempt, targetAttemptID)
	}
	e.publish(EventAttemptCreated, recovered)
	return recovered, nil
}

// QueueControllerSuccessor commits an already accepted downloader add.
func (e *Engine) QueueControllerSuccessor(attemptID int64, downloaderHash string) (*DownloadAttempt, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var successor *DownloadAttempt
	err := e.repo.WithTx(func(tx *Repository) error {
		var err error
		successor, err = tx.GetAttempt(attemptID)
		if err != nil {
			return err
		}
		if successor.State == AttemptQueued {
			return nil
		}
		if successor.State != AttemptPending {
			return &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityAttempt, EntityID: attemptID, Message: "controller successor is not pending"}
		}
		successor.DownloaderHash = downloaderHash
		successor.State, successor.Reason, successor.PolicyVersion = AttemptQueued, ReasonAttemptAddSucceeded, successor.PolicyVersion+1
		if err := tx.UpdateAttempt(successor); err != nil {
			return err
		}
		return tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: attemptID, FromState: string(AttemptPending), ToState: string(AttemptQueued), Reason: ReasonAttemptAddSucceeded, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("retry-add:%d", attemptID), CreatedAt: e.clock.Now()})
	})
	if err != nil {
		return nil, asCommandError(err, EntityAttempt, attemptID)
	}
	e.publish(EventAttemptTransitioned, successor)
	return successor, nil
}
