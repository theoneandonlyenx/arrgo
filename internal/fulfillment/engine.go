package fulfillment

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mattn/go-sqlite3"
)

// Clock is the deterministic time source injected into the engine. Production
// uses a wall clock; tests use an advanceable fake (testkit.FakeClock).
type Clock interface {
	Now() time.Time
}

// EventPublisher receives post-commit lifecycle events.
type EventPublisher interface {
	Broadcast(eventType string, payload any)
}

// Stable post-commit event types.
const (
	EventIntentCreated         = "fulfillment.intent.created"
	EventIntentTransitioned    = "fulfillment.intent.transitioned"
	EventAttemptCreated        = "fulfillment.attempt.created"
	EventAttemptTransitioned   = "fulfillment.attempt.transitioned"
	EventAttemptObserved       = "fulfillment.attempt.observed"
	EventSearchRunTransitioned = "fulfillment.search_run.transitioned"
)

type CommandErrorKind string

const (
	ErrKindInvalidTransition CommandErrorKind = "invalid_transition"
	ErrKindConflict          CommandErrorKind = "conflict"
	ErrKindNotFound          CommandErrorKind = "not_found"
)

// CommandError is the explicit rejected-command result. API consumers match
// on Kind, never on message text.
type CommandError struct {
	Kind       CommandErrorKind
	Message    string
	EntityType EntityType
	EntityID   int64
	From, To   string
	Reason     string
}

func (e *CommandError) Error() string { return e.Message }

type TransitionResult struct {
	Applied    bool // false when replayed from an idempotency key
	Transition *Transition
}

// Engine validates every state change against the transition table. Commands
// are serialized in-process and run in one SQLite transaction with a
// compare-and-swap state guard, so exactly one competing command can win.
type Engine struct {
	repo   *Repository
	clock  Clock
	events EventPublisher
	mu     sync.Mutex

	grabNotifier GrabNotifier
}

// ApplyIntentTransitionTx applies a guarded transition on caller-owned
// transaction. Caller controls commit and rollback.
func (e *Engine) ApplyIntentTransitionTx(tx *sql.Tx, cmd TransitionCommand) (*Intent, *Transition, error) {
	entity, result, err := e.applyOnRepository(&Repository{db: e.repo.db, tx: tx}, cmd, EntityIntent)
	if err != nil {
		return nil, nil, err
	}
	return entity.(*Intent), result.Transition, nil
}

func (e *Engine) applyOnRepository(repo *Repository, cmd TransitionCommand, entityType EntityType) (any, TransitionResult, error) {
	current, err := e.loadEntityTx(repo, entityType, cmd.EntityID)
	if err != nil {
		return nil, TransitionResult{}, err
	}
	from := e.entityState(current)
	if err := ValidateTransition(State(from), cmd.To, cmd.Reason); err != nil {
		return nil, TransitionResult{}, err
	}
	if entityType == EntityIntent && cmd.Reason == ReasonQualityUpgradeAbandoned {
		if err := requireAbandonableUpgrade(repo, cmd.EntityID); err != nil {
			return nil, TransitionResult{}, err
		}
	}
	now := e.clock.Now()
	if err := e.casEntity(repo, entityType, cmd.EntityID, current, from, string(cmd.To), cmd.Reason, cmd.FinishedAt, cmd.ErrorMsg, now); err != nil {
		return nil, TransitionResult{}, err
	}
	tr := &Transition{EntityType: entityType, EntityID: cmd.EntityID, FromState: from, ToState: string(cmd.To), Reason: cmd.Reason, Actor: cmd.Actor, IdempotencyKey: cmd.IdempotencyKey, Metadata: cmd.Metadata, CreatedAt: now}
	if err := repo.AppendTransition(tr); err != nil {
		return nil, TransitionResult{}, err
	}
	entity, err := e.loadEntityTx(repo, entityType, cmd.EntityID)
	return entity, TransitionResult{Applied: true, Transition: tr}, err
}

// requireAbandonableUpgrade guards the one path to fulfilled that skips
// verifying: the intent must have left fulfilled for a quality upgrade and still
// own an imported attempt, so the file it returns to was verified before.
func requireAbandonableUpgrade(repo *Repository, intentID int64) error {
	upgrading, err := repo.InQualityUpgrade(intentID)
	if err != nil {
		return err
	}
	var imported int
	if err := repo.exec().QueryRow(`SELECT COUNT(*) FROM fulfillment_download_attempts WHERE intent_id=? AND state=?`, intentID, string(AttemptImported)).Scan(&imported); err != nil {
		return fmt.Errorf("check imported attempt: %w", err)
	}
	if !upgrading || imported == 0 {
		return &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityIntent, EntityID: intentID, To: string(IntentFulfilled), Reason: ReasonQualityUpgradeAbandoned,
			Message: "only a failed quality upgrade with an imported file can return to fulfilled"}
	}
	return nil
}

func NewEngine(repo *Repository, clock Clock, events EventPublisher) *Engine {
	return &Engine{repo: repo, clock: clock, events: events}
}

type CreateIntentCommand struct {
	MediaType        MediaType
	ExternalKey      string
	Title            string
	Year             int
	Monitored        bool
	QualityProfileID int
	RootFolderPath   string
	Actor            Actor
	IdempotencyKey   string
}

// CreateIntent creates a wanted intent and its initial transition. A duplicate
// (media_type, external_key) resolves to the existing intent with created=false.
func (e *Engine) CreateIntent(cmd CreateIntentCommand) (*Intent, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Now()

	var created *Intent
	isNew := false
	err := e.repo.WithTx(func(tx *Repository) error {
		existing, err := tx.GetIntentByExternalKey(cmd.MediaType, cmd.ExternalKey)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if existing != nil {
			created = existing
			return nil
		}
		intent := &Intent{
			MediaType:        cmd.MediaType,
			ExternalKey:      cmd.ExternalKey,
			Title:            cmd.Title,
			Year:             cmd.Year,
			Monitored:        cmd.Monitored,
			QualityProfileID: cmd.QualityProfileID,
			RootFolderPath:   cmd.RootFolderPath,
			State:            IntentWanted,
			Reason:           ReasonIntentCreated,
			PolicyVersion:    1,
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		if err := tx.CreateIntent(intent); err != nil {
			// A concurrent duplicate create lost the unique race: resolve to the
			// existing intent instead of surfacing a constraint error.
			if errors.Is(err, ErrDuplicate) {
				existing, gerr := tx.GetIntentByExternalKey(cmd.MediaType, cmd.ExternalKey)
				if gerr != nil {
					return gerr
				}
				created = existing
				return nil
			}
			return err
		}
		tr := &Transition{
			EntityType:     EntityIntent,
			EntityID:       intent.ID,
			FromState:      "",
			ToState:        string(IntentWanted),
			Reason:         ReasonIntentCreated,
			Actor:          cmd.Actor,
			IdempotencyKey: cmd.IdempotencyKey,
			CreatedAt:      now,
		}
		if err := tx.AppendTransition(tr); err != nil {
			return err
		}
		created = intent
		isNew = true
		return nil
	})
	if err != nil {
		return nil, false, asCommandError(err, EntityIntent, 0)
	}
	if isNew {
		e.publish(EventIntentCreated, created)
	}
	return created, isNew, nil
}

func (e *Engine) ListIntents() ([]*Intent, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.repo.ListIntents()
}

func (e *Engine) GetIntent(intentID int64) (*Intent, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.repo.GetIntent(intentID)
}

// IsAutomationPaused reports whether automatic work for an intent must remain
// pending.
func (e *Engine) IsAutomationPaused(intentID int64) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.repo.IsAutomationPaused(intentID)
}

func (e *Engine) ListWorkItems() ([]*WorkItem, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.repo.ListWorkItems()
}

// RescheduleWork returns a claimed recurring item to pending without spending
// its retry budget.
func (e *Engine) RescheduleWork(id int64, runAt, now time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.repo.RescheduleWork(id, runAt, now)
}

// ReschedulePendingWork advances an active pending item's run time without
// taking its lease.
func (e *Engine) ReschedulePendingWork(kind string, intentID int64, runAt, now time.Time) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.repo.ReschedulePendingWork(kind, intentID, runAt, now)
}

// ReviveWorkForIntent returns an intent's terminal work item, including an
// explicitly cancelled one, to pending.
func (e *Engine) ReviveWorkForIntent(kind string, intentID int64, runAt, now time.Time) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.repo.ReviveWorkForIntent(kind, intentID, runAt, now)
}

// CancelWorkForIntent cancels an intent's active work so an operator-cancelled
// show never re-triggers search.
func (e *Engine) CancelWorkForIntent(intentID int64) (int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.repo.CancelWorkForIntent(intentID, e.clock.Now())
}

// SupersedeAttemptsForReverify terminalizes live attempts after the downloader
// has been paused because verified-complete historical content takes priority.
// The caller owns pausing remote torrents before this durable transition.
func (e *Engine) SupersedeAttemptsForReverify(intentID int64, actor Actor, idempotencyKey string) ([]*DownloadAttempt, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Now()
	var superseded []*DownloadAttempt
	err := e.repo.WithTx(func(tx *Repository) error {
		attempts, err := tx.ListAttemptsByIntent(intentID)
		if err != nil {
			return err
		}
		for _, attempt := range attempts {
			if IsTerminal(attempt.State.State()) {
				continue
			}
			from := attempt.State
			ok, err := tx.CompareAndSwapAttemptState(attempt.ID, string(from), string(AttemptSuperseded), ReasonAttemptSuperseded, attempt.PolicyVersion+1)
			if err != nil {
				return err
			}
			if !ok {
				return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: attempt.ID, Message: "attempt changed while preparing re-verification"}
			}
			attempt.State, attempt.Reason, attempt.PolicyVersion = AttemptSuperseded, ReasonAttemptSuperseded, attempt.PolicyVersion+1
			if err := tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: attempt.ID, FromState: string(from), ToState: string(AttemptSuperseded), Reason: ReasonAttemptSuperseded, Actor: actor, IdempotencyKey: fmt.Sprintf("%s:%d", idempotencyKey, attempt.ID), CreatedAt: now}); err != nil {
				return err
			}
			superseded = append(superseded, attempt)
		}
		return nil
	})
	if err != nil {
		return nil, asCommandError(err, EntityAttempt, intentID)
	}
	for _, attempt := range superseded {
		e.publish(EventAttemptTransitioned, attempt)
	}
	return superseded, nil
}

func (e *Engine) ListAttemptsByIntent(intentID int64) ([]*DownloadAttempt, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.repo.ListAttemptsByIntent(intentID)
}

func (e *Engine) GetImportedMedia(id int64) (*ImportedMediaFile, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.repo.GetImportedMedia(id)
}

func (e *Engine) ListImportedMediaByAttempt(attemptID int64) ([]*ImportedMediaFile, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.repo.ListImportedMediaByAttempt(attemptID)
}

// SetIntentMonitored flips the user-owned monitored flag without a state
// transition.
func (e *Engine) SetIntentMonitored(intentID int64, monitored bool, actor Actor) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Now()
	return e.repo.WithTx(func(tx *Repository) error {
		intent, err := tx.GetIntent(intentID)
		if err != nil {
			return err
		}
		intent.Monitored = monitored
		intent.UpdatedAt = now
		return tx.UpdateIntent(intent)
	})
}

type CreateSearchRunCommand struct {
	IntentID       int64
	Trigger        SearchTrigger
	Query          string
	Indexers       []string
	Actor          Actor
	IdempotencyKey string
	// Upgrade searches for a better version of a fulfilled intent. The intent
	// stays fulfilled: its current file remains the truth until an upgrade
	// import commits.
	Upgrade bool
}

// CreateSearchRun starts a running search run and moves the intent to
// searching, atomically. A repeated IdempotencyKey replays the created run; a
// key must be used for one command only.
func (e *Engine) CreateSearchRun(cmd CreateSearchRunCommand) (*SearchRun, error) {
	run, _, err := e.CreateSearchRunWithStatus(cmd)
	return run, err
}

// CreateSearchRunWithStatus also reports whether this call created the run.
// Discovery uses the flag to return persisted work on idempotency replay.
func (e *Engine) CreateSearchRunWithStatus(cmd CreateSearchRunCommand) (*SearchRun, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Now()

	var run *SearchRun
	created := false
	err := e.repo.WithTx(func(tx *Repository) error {
		if cmd.IdempotencyKey != "" {
			existing, ferr := tx.FindTransitionByKey(EntityIntent, cmd.IntentID, cmd.IdempotencyKey)
			if ferr == nil {
				childID, rerr := replayChild(tx, existing, childKindSearchRun)
				if rerr != nil {
					return rerr
				}
				r, gerr := tx.GetSearchRun(childID)
				if gerr != nil {
					return gerr
				}
				run = r
				return nil
			}
			if !errors.Is(ferr, ErrNotFound) {
				return ferr
			}
		}
		intent, err := tx.GetIntent(cmd.IntentID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return &CommandError{Kind: ErrKindNotFound, EntityType: EntityIntent, EntityID: cmd.IntentID, Message: fmt.Sprintf("intent %d not found", cmd.IntentID)}
			}
			return err
		}
		to, reason := IntentSearching, ReasonUpgradeSearchTriggered
		if cmd.Upgrade {
			if intent.State != IntentFulfilled {
				return &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityIntent, EntityID: cmd.IntentID, From: string(intent.State), To: string(IntentFulfilled), Reason: string(cmd.Trigger), Message: fmt.Sprintf("intent in state %q cannot start an upgrade search", intent.State)}
			}
			to = IntentFulfilled
		} else {
			reason, err = searchStartReason(intent.State)
			if err != nil {
				return &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityIntent, EntityID: cmd.IntentID, From: string(intent.State), To: string(IntentSearching), Reason: string(cmd.Trigger), Message: err.Error()}
			}
			applied, err := tx.CompareAndSwapIntentState(intent.ID, string(intent.State), string(IntentSearching), reason, intent.PolicyVersion+1, now)
			if err != nil {
				return err
			}
			if !applied {
				return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: cmd.IntentID, Message: fmt.Sprintf("intent %d changed concurrently", cmd.IntentID)}
			}
		}
		r := &SearchRun{
			IntentID:  cmd.IntentID,
			Trigger:   cmd.Trigger,
			Query:     cmd.Query,
			Indexers:  cmd.Indexers,
			State:     SearchRunning,
			Reason:    ReasonSearchTriggered,
			StartedAt: now,
		}
		if err := tx.CreateSearchRun(r); err != nil {
			return err
		}
		if err := tx.AppendTransition(&Transition{EntityType: EntityIntent, EntityID: intent.ID, FromState: string(intent.State), ToState: string(to), Reason: reason, Actor: cmd.Actor, IdempotencyKey: cmd.IdempotencyKey, CreatedAt: now, Metadata: creationMetaJSON(childKindSearchRun, r.ID)}); err != nil {
			return err
		}
		if err := tx.AppendTransition(&Transition{EntityType: EntitySearchRun, EntityID: r.ID, FromState: "", ToState: string(SearchRunning), Reason: ReasonSearchTriggered, Actor: cmd.Actor, CreatedAt: now}); err != nil {
			return err
		}
		run = r
		created = true
		return nil
	})
	if err != nil {
		return nil, false, asCommandError(err, EntitySearchRun, cmd.IntentID)
	}
	// Publish the committed entities (re-read so payloads carry full state).
	// A failed re-read only drops the event; the state is already committed.
	if fresh, err := e.repo.GetIntent(cmd.IntentID); err == nil {
		e.publish(EventIntentTransitioned, fresh)
	}
	e.publish(EventSearchRunTransitioned, run)
	return run, created, nil
}

type CreateAttemptCommand struct {
	IntentID       int64
	CandidateID    int64
	InfoHash       string
	SavePath       string
	IntentReason   string // candidate_selected (from searching) | attempt_verification_failed | attempt_import_failed (from verifying)
	Actor          Actor
	IdempotencyKey string
}

// CreateAttempt allocates the next per-intent attempt number, creates a pending
// attempt and moves the intent to attempting, atomically. A repeated
// IdempotencyKey replays the created attempt.
func (e *Engine) CreateAttempt(cmd CreateAttemptCommand) (*DownloadAttempt, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Now()

	var attempt *DownloadAttempt
	err := e.repo.WithTx(func(tx *Repository) error {
		if cmd.IdempotencyKey != "" {
			existing, ferr := tx.FindTransitionByKey(EntityIntent, cmd.IntentID, cmd.IdempotencyKey)
			if ferr == nil {
				childID, rerr := replayChild(tx, existing, childKindAttempt)
				if rerr != nil {
					return rerr
				}
				a, gerr := tx.GetAttempt(childID)
				if gerr != nil {
					return gerr
				}
				attempt = a
				return nil
			}
			if !errors.Is(ferr, ErrNotFound) {
				return ferr
			}
		}
		intent, err := tx.GetIntent(cmd.IntentID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return &CommandError{Kind: ErrKindNotFound, EntityType: EntityIntent, EntityID: cmd.IntentID, Message: fmt.Sprintf("intent %d not found", cmd.IntentID)}
			}
			return err
		}
		if verr := ValidateTransition(intent.State.State(), IntentAttempting.State(), cmd.IntentReason); verr != nil {
			return &CommandError{Kind: ErrKindInvalidTransition, EntityType: EntityIntent, EntityID: cmd.IntentID, From: string(intent.State), To: string(IntentAttempting), Reason: cmd.IntentReason, Message: verr.Error()}
		}
		if other, ferr := tx.FindActiveAttemptForHash(cmd.InfoHash, cmd.IntentID); ferr == nil {
			return fmt.Errorf("%w: intent %d, attempt %d on intent %d", ErrAttemptInFlightElsewhere, cmd.IntentID, other.ID, other.IntentID)
		} else if !errors.Is(ferr, ErrNotFound) {
			return ferr
		}
		num, err := tx.NextAttemptNumber(cmd.IntentID)
		if err != nil {
			return err
		}
		a := &DownloadAttempt{
			IntentID:      cmd.IntentID,
			CandidateID:   cmd.CandidateID,
			AttemptNumber: num,
			InfoHash:      cmd.InfoHash,
			State:         AttemptPending,
			Reason:        ReasonAttemptCreated,
			SavePath:      cmd.SavePath,
			PolicyVersion: 1,
		}
		if err := tx.CreateAttempt(a); err != nil {
			return err
		}
		applied, err := tx.CompareAndSwapIntentState(intent.ID, string(intent.State), string(IntentAttempting), cmd.IntentReason, intent.PolicyVersion+1, now)
		if err != nil {
			return err
		}
		if !applied {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: cmd.IntentID, Message: fmt.Sprintf("intent %d changed concurrently", cmd.IntentID)}
		}
		if err := tx.AppendTransition(&Transition{EntityType: EntityIntent, EntityID: intent.ID, FromState: string(intent.State), ToState: string(IntentAttempting), Reason: cmd.IntentReason, Actor: cmd.Actor, IdempotencyKey: cmd.IdempotencyKey, CreatedAt: now, Metadata: creationMetaJSON(childKindAttempt, a.ID)}); err != nil {
			return err
		}
		if err := tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: a.ID, FromState: "", ToState: string(AttemptPending), Reason: ReasonAttemptCreated, Actor: cmd.Actor, CreatedAt: now}); err != nil {
			return err
		}
		attempt = a
		return nil
	})
	if err != nil {
		return nil, asCommandError(err, EntityAttempt, cmd.IntentID)
	}
	e.publish(EventAttemptCreated, attempt)
	if fresh, err := e.repo.GetIntent(cmd.IntentID); err == nil {
		e.publish(EventIntentTransitioned, fresh)
	}
	return attempt, nil
}

// childKind constants identify the child entity created by a composite
// command, recorded in the intent transition's metadata for replay.
const (
	childKindSearchRun = "search_run"
	childKindAttempt   = "attempt"
)

// creationMetaJSON encodes the child entity created by a composite command
// into the intent transition's metadata, so a replayed idempotency key can
// resolve the existing child.
func creationMetaJSON(kind string, childID int64) []byte {
	b, _ := json.Marshal(creationMeta{Kind: kind, ChildID: childID})
	return b
}

// replayChild resolves the child entity recorded for a previously applied
// composite command. A key used by a different command kind is a conflict.
func replayChild(tx *Repository, tr *Transition, kind string) (int64, error) {
	var m creationMeta
	if len(tr.Metadata) == 0 || json.Unmarshal(tr.Metadata, &m) != nil || m.Kind == "" {
		return 0, &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: tr.EntityID, Message: fmt.Sprintf("idempotency key %q was used by a non-composite command", tr.IdempotencyKey)}
	}
	if m.Kind != kind {
		return 0, &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: tr.EntityID, Message: fmt.Sprintf("idempotency key %q was used by a different command (want %s, got %s)", tr.IdempotencyKey, kind, m.Kind)}
	}
	return m.ChildID, nil
}

type creationMeta struct {
	Kind    string `json:"kind"`
	ChildID int64  `json:"childId"`
}

type TransitionCommand struct {
	EntityID       int64
	To             State
	Reason         string
	Actor          Actor
	IdempotencyKey string
	Metadata       []byte
	// FinishedAt and ErrorMsg are stamped by search-run transitions
	// (completed/failed); ignored for intents and attempts.
	FinishedAt time.Time
	ErrorMsg   string
}

func (e *Engine) ApplyIntentTransition(cmd TransitionCommand) (*Intent, TransitionResult, error) {
	intent, result, err := e.apply(cmd, EntityIntent)
	if err != nil {
		return nil, TransitionResult{}, err
	}
	return intent.(*Intent), result, nil
}

func (e *Engine) ApplyAttemptTransition(cmd TransitionCommand) (*DownloadAttempt, TransitionResult, error) {
	attempt, result, err := e.apply(cmd, EntityAttempt)
	if err != nil {
		return nil, TransitionResult{}, err
	}
	return attempt.(*DownloadAttempt), result, nil
}

// applyAttemptTransitionWith applies an attempt transition and runs after in
// the same transaction after its audit transition has been appended.
func (e *Engine) applyAttemptTransitionWith(cmd TransitionCommand, after func(*Repository) error) (*DownloadAttempt, TransitionResult, error) {
	attempt, result, err := e.applyWith(cmd, EntityAttempt, after)
	if err != nil {
		return nil, TransitionResult{}, err
	}
	return attempt.(*DownloadAttempt), result, nil
}

func (e *Engine) ApplySearchRunTransition(cmd TransitionCommand) (*SearchRun, TransitionResult, error) {
	run, result, err := e.apply(cmd, EntitySearchRun)
	if err != nil {
		return nil, TransitionResult{}, err
	}
	return run.(*SearchRun), result, nil
}

// ReconcileInterruptedSearchRun atomically closes a crash-interrupted running
// run and releases its searching intent without touching persisted evidence.
func (e *Engine) ReconcileInterruptedSearchRun(runID int64, actor Actor) (*SearchRun, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Now()
	var run *SearchRun
	var intent *Intent
	err := e.repo.WithTx(func(tx *Repository) error {
		currentRun, err := tx.GetSearchRun(runID)
		if err != nil {
			return err
		}
		if currentRun.State != SearchRunning {
			run = currentRun
			return nil
		}
		currentIntent, err := tx.GetIntent(currentRun.IntentID)
		if err != nil {
			return err
		}
		applied, err := tx.CompareAndSwapSearchRunState(runID, string(SearchRunning), string(SearchFailed), ReasonSearchInterrupted, fmtTime(now), "search interrupted before completion")
		if err != nil {
			return err
		}
		if !applied {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntitySearchRun, EntityID: runID, Message: "search run changed concurrently"}
		}
		if err := tx.AppendTransition(&Transition{EntityType: EntitySearchRun, EntityID: runID, FromState: string(SearchRunning), ToState: string(SearchFailed), Reason: ReasonSearchInterrupted, Actor: actor, CreatedAt: now}); err != nil {
			return err
		}
		if currentIntent.State == IntentSearching {
			applied, err = tx.CompareAndSwapIntentState(currentIntent.ID, string(IntentSearching), string(IntentWanted), ReasonSearchInterrupted, currentIntent.PolicyVersion+1, now)
			if err != nil {
				return err
			}
			if !applied {
				return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: currentIntent.ID, Message: "intent changed concurrently"}
			}
			if err := tx.AppendTransition(&Transition{EntityType: EntityIntent, EntityID: currentIntent.ID, FromState: string(IntentSearching), ToState: string(IntentWanted), Reason: ReasonSearchInterrupted, Actor: actor, CreatedAt: now}); err != nil {
				return err
			}
		}
		run, err = tx.GetSearchRun(runID)
		if err != nil {
			return err
		}
		intent, err = tx.GetIntent(currentRun.IntentID)
		return err
	})
	if err != nil {
		return nil, asCommandError(err, EntitySearchRun, runID)
	}
	if intent != nil {
		e.publish(EventIntentTransitioned, intent)
	}
	e.publish(EventSearchRunTransitioned, run)
	return run, nil
}

func (e *Engine) apply(cmd TransitionCommand, entityType EntityType) (any, TransitionResult, error) {
	return e.applyWith(cmd, entityType, nil)
}

func (e *Engine) applyWith(cmd TransitionCommand, entityType EntityType, after func(*Repository) error) (any, TransitionResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Now()

	// Idempotent replay: an already-recorded key returns the recorded outcome
	// without re-applying. The returned entity is the entity *as it is now*;
	// the returned Transition is the historical record of this command; they
	// can differ if later commands moved the entity on.
	if cmd.IdempotencyKey != "" {
		existing, err := e.repo.FindTransitionByKey(entityType, cmd.EntityID, cmd.IdempotencyKey)
		if err == nil {
			entity, err := e.loadEntity(entityType, cmd.EntityID)
			if err != nil {
				return nil, TransitionResult{}, asCommandError(err, entityType, cmd.EntityID)
			}
			return entity, TransitionResult{Applied: false, Transition: existing}, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, TransitionResult{}, asCommandError(err, entityType, cmd.EntityID)
		}
	}

	var entity any
	var tr *Transition
	err := e.repo.WithTx(func(tx *Repository) error {
		current, err := e.loadEntityTx(tx, entityType, cmd.EntityID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return &CommandError{Kind: ErrKindNotFound, EntityType: entityType, EntityID: cmd.EntityID, Message: fmt.Sprintf("%s %d not found", entityType, cmd.EntityID)}
			}
			return err
		}
		from := e.entityState(current)
		if verr := ValidateTransition(State(from), cmd.To, cmd.Reason); verr != nil {
			return &CommandError{Kind: ErrKindInvalidTransition, EntityType: entityType, EntityID: cmd.EntityID, From: from, To: string(cmd.To), Reason: cmd.Reason, Message: verr.Error()}
		}
		if entityType == EntityIntent && cmd.Reason == ReasonQualityUpgradeAbandoned {
			if err := requireAbandonableUpgrade(tx, cmd.EntityID); err != nil {
				return err
			}
		}
		if err := e.casEntity(tx, entityType, cmd.EntityID, current, from, string(cmd.To), cmd.Reason, cmd.FinishedAt, cmd.ErrorMsg, now); err != nil {
			return err
		}
		tr = &Transition{EntityType: entityType, EntityID: cmd.EntityID, FromState: from, ToState: string(cmd.To), Reason: cmd.Reason, Actor: cmd.Actor, IdempotencyKey: cmd.IdempotencyKey, Metadata: cmd.Metadata, CreatedAt: now}
		if err := tx.AppendTransition(tr); err != nil {
			return err
		}
		if after != nil {
			if err := after(tx); err != nil {
				return err
			}
		}
		entity, err = e.loadEntityTx(tx, entityType, cmd.EntityID)
		return err
	})
	if err != nil {
		return nil, TransitionResult{}, asCommandError(err, entityType, cmd.EntityID)
	}
	e.publish(eventTypeFor(entityType), entity)
	return entity, TransitionResult{Applied: true, Transition: tr}, nil
}

// nextPolicyVersion returns the incremented policy version for an entity, or
// 0 when the entity type has no policy version column (search runs).
func (e *Engine) nextPolicyVersion(entity any) int {
	switch v := entity.(type) {
	case *Intent:
		return v.PolicyVersion + 1
	case *DownloadAttempt:
		return v.PolicyVersion + 1
	}
	return 0
}

func searchStartReason(from IntentState) (string, error) {
	switch from {
	case IntentWanted:
		return ReasonSearchTriggered, nil
	case IntentNeedsAttention:
		return ReasonRetryFromNeedsAttention, nil
	}
	return "", fmt.Errorf("intent in state %q cannot start a search", from)
}

// asCommandError converts repository errors into the engine's structured
// CommandError vocabulary: not-found and SQLite busy (a competing writer
// holds the file) map to explicit kinds; everything else passes through.
func asCommandError(err error, entityType EntityType, entityID int64) error {
	if errors.Is(err, ErrNotFound) {
		return &CommandError{Kind: ErrKindNotFound, EntityType: entityType, EntityID: entityID, Message: fmt.Sprintf("%s %d not found", entityType, entityID)}
	}
	var sqliteErr sqlite3.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code == sqlite3.ErrBusy {
		return &CommandError{Kind: ErrKindConflict, EntityType: entityType, EntityID: entityID, Message: "database busy: " + err.Error()}
	}
	return err
}

func (e *Engine) loadEntity(entityType EntityType, id int64) (any, error) {
	switch entityType {
	case EntityIntent:
		return e.repo.GetIntent(id)
	case EntityAttempt:
		return e.repo.GetAttempt(id)
	case EntitySearchRun:
		return e.repo.GetSearchRun(id)
	}
	return nil, fmt.Errorf("unknown entity type %q", entityType)
}

func (e *Engine) loadEntityTx(tx *Repository, entityType EntityType, id int64) (any, error) {
	switch entityType {
	case EntityIntent:
		return tx.GetIntent(id)
	case EntityAttempt:
		return tx.GetAttempt(id)
	case EntitySearchRun:
		return tx.GetSearchRun(id)
	}
	return nil, fmt.Errorf("unknown entity type %q", entityType)
}

func (e *Engine) entityState(entity any) string {
	switch v := entity.(type) {
	case *Intent:
		return string(v.State)
	case *DownloadAttempt:
		return string(v.State)
	case *SearchRun:
		return string(v.State)
	}
	return ""
}

func (e *Engine) casEntity(tx *Repository, entityType EntityType, id int64, current any, from, to, reason string, finishedAt time.Time, errMsg string, now time.Time) error {
	policyVersion := e.nextPolicyVersion(current)
	switch entityType {
	case EntityIntent:
		applied, err := tx.CompareAndSwapIntentState(id, from, to, reason, policyVersion, now)
		if err != nil {
			return err
		}
		if !applied {
			return &CommandError{Kind: ErrKindConflict, EntityType: entityType, EntityID: id, From: from, To: to, Reason: reason, Message: fmt.Sprintf("entity %s %d changed concurrently", entityType, id)}
		}
		return nil
	case EntityAttempt:
		applied, err := tx.CompareAndSwapAttemptState(id, from, to, reason, policyVersion)
		if err != nil {
			return err
		}
		if !applied {
			return &CommandError{Kind: ErrKindConflict, EntityType: entityType, EntityID: id, From: from, To: to, Reason: reason, Message: fmt.Sprintf("entity %s %d changed concurrently", entityType, id)}
		}
		return nil
	case EntitySearchRun:
		finished := ""
		if !finishedAt.IsZero() {
			finished = fmtTime(finishedAt)
		}
		applied, err := tx.CompareAndSwapSearchRunState(id, from, to, reason, finished, errMsg)
		if err != nil {
			return err
		}
		if !applied {
			return &CommandError{Kind: ErrKindConflict, EntityType: entityType, EntityID: id, From: from, To: to, Reason: reason, Message: fmt.Sprintf("entity %s %d changed concurrently", entityType, id)}
		}
		return nil
	}
	return fmt.Errorf("unknown entity type %q", entityType)
}

func eventTypeFor(entityType EntityType) string {
	switch entityType {
	case EntityIntent:
		return EventIntentTransitioned
	case EntityAttempt:
		return EventAttemptTransitioned
	case EntitySearchRun:
		return EventSearchRunTransitioned
	}
	return ""
}

// publish runs strictly after commit and contains subscriber panics, so a
// subscriber can never break command processing or committed state.
func (e *Engine) publish(eventType string, payload any) {
	if e.events == nil {
		return
	}
	defer func() { _ = recover() }()
	e.events.Broadcast(eventType, payload)
}
