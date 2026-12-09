package fulfillment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

type InterventionAction string

const (
	InterventionRetry            InterventionAction = "retry"
	InterventionReplace          InterventionAction = "replace"
	InterventionBlocklist        InterventionAction = "blocklist"
	InterventionTryAnother       InterventionAction = "try_another_release"
	InterventionChooseCandidate  InterventionAction = "choose_candidate"
	InterventionPauseAutomation  InterventionAction = "pause_automation"
	InterventionResumeAutomation InterventionAction = "resume_automation"
	InterventionVerifyAgain      InterventionAction = "verify_again"
	InterventionImportAgain      InterventionAction = "import_again"
	InterventionCancelIntent     InterventionAction = "cancel_intent"
	InterventionResolveAttention InterventionAction = "resolve_needs_attention"
)

var ErrInterventionUnavailable = errors.New("fulfillment intervention unavailable")

type InterventionCommand struct {
	IntentID       int64
	Version        int
	IdempotencyKey string
	Action         InterventionAction
	AttemptID      int64
	CandidateID    int64
}

type InterventionResult struct {
	Intent  *Intent `json:"intent"`
	Applied bool    `json:"applied"`
}

// InterventionService is the only manual-control entry point. It delegates to
// the existing services instead of duplicating their downloader, verifier or
// import safety boundaries.
type InterventionService struct {
	repo        *Repository
	engine      *Engine
	client      downloader.Client
	search      *SearchService
	retry       *RetryController
	replacement *ReplacementService
	verifier    *ContentVerifier
	importer    *Importer
	selector    CandidateSelector
	ranking     *DownloadRankingController
	mu          sync.Mutex
}

// CandidateSelector lets media-specific policy validate a candidate before
// fulfillment creates its durable successor attempt.
type CandidateSelector interface {
	SelectCandidate(intentID int64, entry *CandidateReservoirEntry, actor Actor, idempotencyKey string) (*DownloadAttempt, error)
}

func NewInterventionService(repo *Repository, engine *Engine, client downloader.Client, search *SearchService, replacement *ReplacementService, verifier *ContentVerifier, importer *Importer) (*InterventionService, error) {
	if repo == nil || engine == nil || client == nil {
		return nil, fmt.Errorf("new intervention service: repository, engine, and downloader are required")
	}
	return &InterventionService{repo: repo, engine: engine, client: client, search: search, replacement: replacement, verifier: verifier, importer: importer}, nil
}

func (s *InterventionService) SetCandidateSelector(selector CandidateSelector) { s.selector = selector }

// SetRetryController lets a manual retry hand its completed search to the same
// durable attempt flow automation uses.
func (s *InterventionService) SetRetryController(retry *RetryController) { s.retry = retry }

// SetRankingController makes "try another release" a reversible trial. Without
// it the action is unavailable.
func (s *InterventionService) SetRankingController(controller *DownloadRankingController) {
	s.ranking = controller
}

func (s *InterventionService) Status(intentID int64) (*Intent, bool, error) {
	intent, err := s.repo.GetIntent(intentID)
	if err != nil {
		return nil, false, err
	}
	paused, err := s.repo.IsAutomationPaused(intentID)
	return intent, paused, err
}

func (s *InterventionService) Execute(ctx context.Context, actor Actor, cmd InterventionCommand) (*InterventionResult, error) {
	if cmd.IntentID <= 0 || cmd.Version < 0 || strings.TrimSpace(cmd.IdempotencyKey) == "" {
		return nil, &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityIntent, EntityID: cmd.IntentID, Message: "intent ID, version, and idempotency key are required"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	intent, err := s.repo.GetIntent(cmd.IntentID)
	if err != nil {
		return nil, asCommandError(err, EntityIntent, cmd.IntentID)
	}
	var existing int
	err = s.repo.exec().QueryRow(`SELECT applied FROM fulfillment_intervention_commands WHERE intent_id=? AND idempotency_key=?`, cmd.IntentID, cmd.IdempotencyKey).Scan(&existing)
	if err == nil {
		return &InterventionResult{Intent: intent, Applied: false}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if intent.PolicyVersion != cmd.Version {
		return nil, &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: cmd.IntentID, Message: "intent version is stale"}
	}

	switch cmd.Action {
	case InterventionPauseAutomation:
		err = s.repo.PauseAutomation(intent.ID, actor, "paused_by_user", s.engine.clock.Now())
		if err == nil {
			err = s.repo.BumpIntentVersion(intent.ID, cmd.Version, s.engine.clock.Now())
		}
	case InterventionResumeAutomation:
		err = s.repo.ResumeAutomation(intent.ID)
		if err == nil {
			err = s.repo.BumpIntentVersion(intent.ID, cmd.Version, s.engine.clock.Now())
		}
	case InterventionRetry, InterventionResolveAttention:
		if s.search == nil {
			err = ErrInterventionUnavailable
			break
		}
		if intent.State == IntentCancelled {
			// Retry reopens a cancelled movie by lifting the blocks removal
			// installs: import fence, automation pause, state.
			if err = s.repo.ClearImportFence(intent.ID); err != nil {
				break
			}
			if err = s.repo.ResumeAutomation(intent.ID); err != nil {
				break
			}
			_, _, err = s.engine.ApplyIntentTransition(TransitionCommand{EntityID: intent.ID, To: IntentWanted.State(), Reason: ReasonMonitoringReenabled, Actor: actor, IdempotencyKey: cmd.IdempotencyKey + ":reopen"})
			if err != nil {
				break
			}
		} else if intent.State == IntentNeedsAttention {
			_, _, err = s.engine.ApplyIntentTransition(TransitionCommand{EntityID: intent.ID, To: IntentWanted.State(), Reason: ReasonRetryFromNeedsAttention, Actor: actor, IdempotencyKey: cmd.IdempotencyKey})
			if err != nil {
				break
			}
		} else if intent.State == IntentAttempting {
			// Supersede a live attempt first, then release the intent to Wanted so
			// the search below can select a new successor.
			if err = s.supersedeLiveAttempts(ctx, intent.ID, actor, cmd.IdempotencyKey+":supersede"); err != nil {
				break
			}
			_, _, err = s.engine.ApplyIntentTransition(TransitionCommand{EntityID: intent.ID, To: IntentWanted.State(), Reason: ReasonRetryScheduled, Actor: actor, IdempotencyKey: cmd.IdempotencyKey + ":release"})
			if err != nil {
				break
			}
		} else if intent.State != IntentWanted {
			err = &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityIntent, EntityID: intent.ID, Message: "intent is not retryable"}
			break
		}
		searchResult, searchErr := s.search.Search(ctx, intent.ID, TriggerManual, actor, cmd.IdempotencyKey+":search")
		if s.retry != nil {
			// Hand the completed search to AdvanceInitial, as the movie lifecycle
			// does, or the candidates are never acted on.
			err = s.retry.AdvanceInitial(ctx, intent.ID, searchResult, searchErr, cmd.IdempotencyKey+":advance")
		} else {
			err = searchErr
		}
	case InterventionReplace:
		if s.replacement == nil {
			err = ErrInterventionUnavailable
			break
		}
		err = s.requireAttempt(intent.ID, cmd.AttemptID)
		if err == nil {
			_, err = s.replacement.Replace(ctx, cmd.AttemptID, actor, cmd.IdempotencyKey)
		}
	case InterventionBlocklist:
		if s.replacement == nil {
			err = ErrInterventionUnavailable
			break
		}
		err = s.requireAttempt(intent.ID, cmd.AttemptID)
		if err == nil {
			_, err = s.replacement.Blocklist(ctx, cmd.AttemptID, actor, cmd.IdempotencyKey)
		}
	case InterventionTryAnother:
		if s.ranking == nil {
			err = ErrInterventionUnavailable
			break
		}
		if intent.State != IntentAttempting && intent.State != IntentWanted {
			err = &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityIntent, EntityID: intent.ID, Message: "intent is not attempting"}
			break
		}
		var decision *CandidateSwitchDecision
		decision, err = s.ranking.ForceTrialNext(ctx, intent.ID, cmd.IdempotencyKey+":trial")
		if err == nil && decision != nil && decision.ToAttemptID != 0 && decision.FromHash != "" && s.client != nil {
			// Pause the superseded source now. ActivateRankingSuccessor re-pauses
			// it idempotently, so a pause failure here must not fail the intervention.
			_ = s.client.Pause(ctx, canonicalOrLegacyHash(decision.FromHash))
		}
	case InterventionChooseCandidate:
		err = s.choose(ctx, intent, actor, cmd)
	case InterventionVerifyAgain:
		if s.verifier == nil {
			err = ErrInterventionUnavailable
			break
		}
		err = s.requireAttempt(intent.ID, cmd.AttemptID)
		if err == nil {
			attempt, getErr := s.repo.GetAttempt(cmd.AttemptID)
			err = getErr
			if err == nil {
				if attempt.State != AttemptAwaitingVerification && attempt.State != AttemptVerifying {
					err = &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityAttempt, EntityID: attempt.ID, Message: "attempt is not awaiting verification"}
				} else {
					err = s.verifier.Schedule(attempt)
				}
			}
		}
	case InterventionImportAgain:
		if s.importer == nil {
			err = ErrInterventionUnavailable
			break
		}
		err = s.requireAttempt(intent.ID, cmd.AttemptID)
		if err == nil {
			attempt, getErr := s.repo.GetAttempt(cmd.AttemptID)
			err = getErr
			if err == nil {
				if attempt.State != AttemptVerified {
					err = &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityAttempt, EntityID: attempt.ID, Message: "attempt is not verified for import"}
				} else if err = s.importer.ClearFailedPlan(attempt.ID); err == nil {
					err = s.importer.Schedule(attempt)
				}
			}
		}
	case InterventionCancelIntent:
		err = s.cancel(ctx, intent, actor, cmd.IdempotencyKey)
	default:
		err = &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityIntent, EntityID: intent.ID, Message: "unknown intervention action"}
	}
	if err != nil {
		return nil, err
	}
	result, err := s.repo.GetIntent(intent.ID)
	if err != nil {
		return nil, err
	}
	_, err = s.repo.exec().Exec(`INSERT INTO fulfillment_intervention_commands(intent_id,idempotency_key,action,applied,resulting_version,created_at) VALUES (?,?,?,?,?,?)`, intent.ID, cmd.IdempotencyKey, cmd.Action, true, result.PolicyVersion, fmtTime(s.engine.clock.Now()))
	if err != nil {
		return nil, err
	}
	return &InterventionResult{Intent: result, Applied: true}, nil
}

// supersedeLiveAttempts pauses each live attempt's torrent and marks it
// superseded, as re-verification does, so a forced retry leaves no orphaned attempt.
func (s *InterventionService) supersedeLiveAttempts(ctx context.Context, intentID int64, actor Actor, idempotencyKey string) error {
	attempts, err := s.repo.ListAttemptsByIntent(intentID)
	if err != nil {
		return err
	}
	for _, attempt := range attempts {
		if IsTerminal(attempt.State.State()) || attempt.DownloaderHash == "" {
			continue
		}
		if err := s.client.Pause(ctx, canonicalOrLegacyHash(attempt.DownloaderHash)); err != nil {
			return err
		}
	}
	_, err = s.engine.SupersedeAttemptsForReverify(intentID, actor, idempotencyKey)
	return err
}

func (s *InterventionService) requireAttempt(intentID, attemptID int64) error {
	if attemptID <= 0 {
		return &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityAttempt, EntityID: attemptID, Message: "attempt ID is required"}
	}
	a, err := s.repo.GetAttempt(attemptID)
	if err != nil {
		return asCommandError(err, EntityAttempt, attemptID)
	}
	if a.IntentID != intentID {
		return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: attemptID, Message: "attempt does not belong to intent"}
	}
	return nil
}

func (s *InterventionService) choose(ctx context.Context, intent *Intent, actor Actor, cmd InterventionCommand) error {
	if intent.State != IntentWanted && intent.State != IntentAttempting && (intent.State != IntentFulfilled || s.selector == nil) {
		return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intent.ID, Message: "intent is not ready for candidate selection"}
	}
	entries, err := s.repo.ListReservoirByIntent(intent.ID)
	if err != nil {
		return err
	}
	var entry *CandidateReservoirEntry
	for _, candidate := range entries {
		if candidate.ID == cmd.CandidateID && candidate.Accepted {
			entry = candidate
			break
		}
	}
	if entry == nil {
		return &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityIntent, EntityID: intent.ID, Message: "candidate is not an accepted intent candidate"}
	}
	if intent.State == IntentAttempting {
		// Switch to the chosen hash the same reversible way ForceTrialNext
		// switches to the ranking pick.
		if s.ranking == nil {
			return ErrInterventionUnavailable
		}
		decision, err := s.ranking.ForceTrial(ctx, intent.ID, entry.InfoHash, cmd.IdempotencyKey+":trial")
		if err != nil {
			return err
		}
		if decision != nil && decision.ToAttemptID != 0 && decision.FromHash != "" && s.client != nil {
			// Pause the superseded source now. ActivateRankingSuccessor re-pauses
			// it idempotently, so a pause failure here must not fail the intervention.
			_ = s.client.Pause(ctx, canonicalOrLegacyHash(decision.FromHash))
		}
		return nil
	}
	var attempt *DownloadAttempt
	if s.selector != nil {
		attempt, err = s.selector.SelectCandidate(intent.ID, entry, actor, cmd.IdempotencyKey)
	} else {
		attempt, err = s.engine.CreateControllerSuccessor(intent.ID, entry, actor, cmd.IdempotencyKey)
	}
	if err != nil {
		return err
	}
	if err = s.client.Add(ctx, attempt.SelectedMagnet, downloader.AddOptions{SavePath: attempt.SavePath, Tags: []string{OwnershipTag}}); err != nil {
		return err
	}
	s.engine.notifyGrabbed(ctx, attempt)
	_, err = s.engine.QueueControllerSuccessor(attempt.ID, canonicalOrLegacyHash(attempt.InfoHash))
	return err
}

func (s *InterventionService) cancel(ctx context.Context, intent *Intent, actor Actor, key string) error {
	attempts, err := s.repo.ListAttemptsByIntent(intent.ID)
	if err != nil {
		return err
	}
	for _, attempt := range attempts {
		if attempt.DownloaderHash != "" && !IsTerminal(attempt.State.State()) && attempt.State != AttemptVerified {
			if err := s.client.Pause(ctx, attempt.DownloaderHash); err != nil {
				return err
			}
		}
	}
	if _, err := s.repo.CancelWorkForIntent(intent.ID, s.engine.clock.Now()); err != nil {
		return err
	}
	for _, attempt := range attempts {
		if !IsTerminal(attempt.State.State()) && attempt.State != AttemptVerified {
			if _, _, err := s.engine.ApplyAttemptTransition(TransitionCommand{EntityID: attempt.ID, To: AttemptCancelled.State(), Reason: ReasonAttemptCancelledUser, Actor: actor, IdempotencyKey: key + fmt.Sprintf(":attempt:%d", attempt.ID)}); err != nil {
				return err
			}
		}
	}
	if intent.State != IntentCancelled {
		_, _, err = s.engine.ApplyIntentTransition(TransitionCommand{EntityID: intent.ID, To: IntentCancelled.State(), Reason: ReasonCancelledByUser, Actor: actor, IdempotencyKey: key})
	}
	return err
}
