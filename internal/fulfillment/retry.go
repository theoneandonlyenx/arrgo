package fulfillment

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// RetryPolicy bounds automatic rediscovery without changing quality policy.
type RetryPolicy struct {
	Version           int
	ImmediateSearches int
	MaxSearches       int
	InitialBackoff    time.Duration
	MaxBackoff        time.Duration
}

func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{Version: 1, ImmediateSearches: 2, MaxSearches: 6, InitialBackoff: 5 * time.Minute, MaxBackoff: 24 * time.Hour}
}

func (p RetryPolicy) Validate() error {
	if p.Version < 1 || p.ImmediateSearches < 0 || p.MaxSearches < 1 || p.ImmediateSearches > p.MaxSearches || p.InitialBackoff <= 0 || p.MaxBackoff < p.InitialBackoff {
		return fmt.Errorf("invalid retry policy")
	}
	return nil
}

// RetryController advances only one intent's durable retry loop at a time.
type RetryController struct {
	repo      *Repository
	engine    *Engine
	search    *SearchService
	client    downloader.Client
	clock     Clock
	policy    RetryPolicy
	scheduler *Scheduler
	selector  CandidateSelector
	admit     func(*Intent) (bool, error)
}

// admissionWait is how long a retry held back by SetAdmission waits before it
// asks again.
const admissionWait = 15 * time.Minute

func NewRetryController(repo *Repository, engine *Engine, indexers *indexer.Service, qualityService *quality.Service, client downloader.Client, clock Clock, policy RetryPolicy, reliabilityPolicy SourceReliabilityPolicy) (*RetryController, error) {
	if repo == nil || engine == nil || indexers == nil || qualityService == nil || client == nil || clock == nil {
		return nil, fmt.Errorf("new retry controller: dependencies are required")
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	search, err := NewSearchService(repo, engine, indexers, qualityService, clock, reliabilityPolicy)
	if err != nil {
		return nil, err
	}
	return &RetryController{repo: repo, engine: engine, search: search, client: client, clock: clock, policy: policy}, nil
}

func (c *RetryController) Register(s *Scheduler) {
	if s == nil {
		return
	}
	c.scheduler = s
	s.RegisterHandler(WorkKindRetryController, c.handle)
	_ = c.recoverOrphanedWork()
}

// SetCandidateSelector applies media-specific quality policy to automatic
// retry successors as well as manual candidate choices.
func (c *RetryController) SetCandidateSelector(selector CandidateSelector) { c.selector = selector }

func (c *RetryController) SetTargetResolver(f TargetResolver) { c.search.SetTargetResolver(f) }

// SetAdmission lets a media domain hold automatic retries back, for example
// while a show already has its maximum number of episodes downloading. A held
// retry keeps its state and asks again later; it never consumes a search.
func (c *RetryController) SetAdmission(admit func(*Intent) (bool, error)) { c.admit = admit }

// AdvanceInitial turns the first completed movie search into the durable
// attempt/admission flow. A missing candidate or transient admission failure
// becomes durable retry work, never an in-request or in-memory retry.
func (c *RetryController) AdvanceInitial(ctx context.Context, intentID int64, result *SearchResult, searchErr error, idempotencyKey string) error {
	if searchErr != nil {
		return c.Schedule(intentID, classifySearchResult(result, searchErr), time.Time{})
	}
	// A duplicate completion can arrive after the first pass queued its
	// successor: keep that live attempt instead of scheduling a retry.
	if resumed, err := c.resumePendingSuccessor(ctx, intentID); err != nil {
		return c.Schedule(intentID, classifySearchResult(result, err), time.Time{})
	} else if resumed {
		_ = c.repo.DeleteRetryState(intentID)
		return nil
	}
	if err := c.startEligibleSuccessor(ctx, intentID, 0, idempotencyKey); err != nil {
		if errors.Is(err, ErrNotFound) {
			return c.Schedule(intentID, classifySearchResult(result, nil), time.Time{})
		}
		if errors.Is(err, ErrRetryIneligible) {
			return nil
		}
		return c.Schedule(intentID, classifySearchResult(result, err), time.Time{})
	}
	// Drop any stale retry cause so the UI stops showing a leftover
	// needs-attention action.
	_ = c.repo.DeleteRetryState(intentID)
	return nil
}

// Schedule persists a new controller cause. Future eligibility never consumes
// a search budget. Configuration and provenance faults escalate immediately.
func (c *RetryController) Schedule(intentID int64, class RetryFailureClass, eligibilityAt time.Time) error {
	if c.scheduler == nil {
		return fmt.Errorf("schedule retry controller: scheduler is not registered")
	}
	if !validRetryFailureClass(class) {
		return fmt.Errorf("schedule retry controller: invalid failure class %q", class)
	}
	now := c.clock.Now()
	intent, err := c.repo.GetIntent(intentID)
	if err != nil {
		return err
	}
	if intent.State == IntentCancelled || intent.State == IntentFulfilled {
		return nil
	}
	if abandoned, err := c.abandonFailedUpgrade(intent); err != nil || abandoned {
		return err
	}
	if intent.State == IntentAttempting {
		if _, _, err := c.engine.ApplyIntentTransition(TransitionCommand{EntityID: intentID, To: IntentWanted.State(), Reason: ReasonRetryScheduled, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("retry-release:%d:%d", intentID, now.UnixNano())}); err != nil {
			return err
		}
	}
	state := &RetryState{IntentID: intentID, PolicyVersion: c.policy.Version, FailureClass: class, NextAction: "search", NextActionAt: now, EligibilityAt: eligibilityAt, CreatedAt: now, UpdatedAt: now}
	if class == RetryFutureRelease {
		if eligibilityAt.IsZero() || !eligibilityAt.After(now) {
			return fmt.Errorf("schedule retry controller: future release requires future eligibility")
		}
		state.NextAction, state.NextActionAt = "wait_release", eligibilityAt
	}
	if class == RetryConfiguration || class == RetryProvenance {
		state.NextAction = "needs_attention"
		state.Guidance = guidanceFor(class)
	}
	return c.scheduleState(state)
}

// abandonFailedUpgrade returns an intent whose quality upgrade failed to the
// file it already has. Retrying as if nothing were imported searched forever and
// could grab a release no better than the current file; the upgrade sweep tries
// again on its own schedule, and the failed release stays blacklisted.
func (c *RetryController) abandonFailedUpgrade(intent *Intent) (bool, error) {
	if intent.State != IntentAttempting && intent.State != IntentWanted {
		return false, nil
	}
	if live, err := c.repo.CountNonTerminalAttempts(intent.ID); err != nil || live > 0 {
		return false, err
	}
	upgrading, err := c.repo.InQualityUpgrade(intent.ID)
	if err != nil || !upgrading {
		return false, err
	}
	if _, _, err := c.engine.ApplyIntentTransition(TransitionCommand{EntityID: intent.ID, To: IntentFulfilled.State(), Reason: ReasonQualityUpgradeAbandoned,
		Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("upgrade-abandoned:%d:%d", intent.ID, intent.PolicyVersion)}); err != nil {
		return false, err
	}
	_ = c.repo.DeleteRetryState(intent.ID)
	return true, nil
}

func (c *RetryController) scheduleState(state *RetryState) error {
	now := c.clock.Now()
	work := &WorkItem{Kind: WorkKindRetryController, IntentID: state.IntentID, State: WorkPending,
		RunAt: state.NextActionAt, MaxAttempts: 1, CreatedAt: now, UpdatedAt: now}
	return c.repo.UpsertRetryStateAndScheduleController(state, work)
}

// recoverOrphanedWork repairs projections left by an interrupted run and
// reschedules recoverable needs_attention causes so automation resumes after a
// restart; configuration and provenance faults stay parked.
func (c *RetryController) recoverOrphanedWork() error {
	states, err := c.repo.ListRetryStates()
	if err != nil {
		return err
	}
	for _, state := range states {
		if state.NextAction == "needs_attention" && (state.FailureClass == RetryConfiguration || state.FailureClass == RetryProvenance) {
			continue
		}
		if err := c.scheduleState(state); err != nil {
			return err
		}
	}
	return nil
}

func (c *RetryController) handle(ctx context.Context, item *WorkItem) error {
	deferWork := func(next time.Time) error {
		if err := c.repo.RescheduleWork(item.ID, next, c.clock.Now()); err != nil {
			return err
		}
		return ErrWorkDeferred
	}
	finish := func() error {
		if err := c.repo.MarkWorkDone(item.ID, c.clock.Now()); err != nil {
			return err
		}
		return ErrWorkDeferred
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	state, err := c.repo.GetRetryState(item.IntentID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return finish()
		}
		return err
	}
	intent, err := c.repo.GetIntent(item.IntentID)
	if err != nil {
		return err
	}
	if intent.State == IntentCancelled || intent.State == IntentFulfilled {
		_ = c.repo.DeleteRetryState(item.IntentID)
		return finish()
	}
	if abandoned, err := c.abandonFailedUpgrade(intent); err != nil {
		return err
	} else if abandoned {
		return finish()
	}
	now := c.clock.Now()
	if state.FailureClass == RetryConfiguration || state.FailureClass == RetryProvenance {
		return c.escalate(item, state, intent, finish)
	}
	if c.admit != nil {
		admitted, err := c.admit(intent)
		if err != nil {
			return err
		}
		if !admitted {
			state.NextAction, state.NextActionAt, state.UpdatedAt = "await_capacity", now.Add(admissionWait), now
			if err := c.repo.UpsertRetryState(state); err != nil {
				return err
			}
			return deferWork(state.NextActionAt)
		}
	}
	if state.NextAction == "needs_attention" {
		// A recoverable cause parked automation: resume, starting a ready
		// candidate now or searching again.
		if intent.State == IntentNeedsAttention {
			if _, _, err := c.engine.ApplyIntentTransition(TransitionCommand{EntityID: intent.ID, To: IntentWanted.State(), Reason: ReasonRetryFromNeedsAttention, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("retry-resume:%d", intent.ID)}); err != nil {
				return err
			}
			intent.State = IntentWanted
		}
		if err := c.startEligibleSuccessor(ctx, item.IntentID, state.SearchCount, fmt.Sprintf("retry-resume-successor:%d", item.IntentID)); err == nil || errors.Is(err, ErrRetryIneligible) {
			_ = c.repo.DeleteRetryState(item.IntentID)
			return finish()
		}
		state.NextAction, state.NextActionAt, state.SearchCount, state.UpdatedAt = "search", now, 0, now
		if err := c.repo.UpsertRetryState(state); err != nil {
			return err
		}
	}
	if state.FailureClass == RetryFutureRelease && now.Before(state.EligibilityAt) {
		return deferWork(state.EligibilityAt)
	}
	if unresolved, err := c.repo.HasUnresolvedReplacement(item.IntentID); err != nil {
		return err
	} else if unresolved {
		state.NextAction, state.NextActionAt = "await_reconciliation", now.Add(time.Minute)
		state.UpdatedAt = now
		if err := c.repo.UpsertRetryState(state); err != nil {
			return err
		}
		return deferWork(state.NextActionAt)
	}
	if resumed, err := c.resumePendingSuccessor(ctx, item.IntentID); err != nil {
		if errors.Is(err, ErrRetryIneligible) {
			_ = c.repo.DeleteRetryState(item.IntentID)
			return finish()
		}
		state.NextAction, state.NextActionAt, state.LastError, state.UpdatedAt = "resume_successor", now.Add(time.Minute), err.Error(), now
		if updateErr := c.repo.UpsertRetryState(state); updateErr != nil {
			return updateErr
		}
		return deferWork(state.NextActionAt)
	} else if resumed {
		_ = c.repo.DeleteRetryState(item.IntentID)
		return finish()
	}
	if state.SearchCount >= c.policy.MaxSearches {
		// Burst budget spent: park on the maximum cadence and rediscover later
		// instead of escalating.
		c.longBackoff(state, now)
		if err := c.repo.UpsertRetryState(state); err != nil {
			return err
		}
		return deferWork(state.NextActionAt)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	result, searchErr := c.search.Search(ctx, item.IntentID, TriggerRetry, ActorSystem, fmt.Sprintf("retry-search:%d:%d", item.IntentID, state.SearchCount+1))
	if errors.Is(searchErr, context.Canceled) {
		return searchErr
	}
	state.SearchCount++
	state.FailureClass = classifySearchResult(result, searchErr)
	state.LastError = errorString(searchErr)
	if state.FailureClass == RetryConfiguration || state.FailureClass == RetryProvenance {
		return c.escalate(item, state, intent, finish)
	}
	if result != nil {
		if err := c.startEligibleSuccessor(ctx, item.IntentID, state.SearchCount, ""); err == nil || errors.Is(err, ErrRetryIneligible) {
			_ = c.repo.DeleteRetryState(item.IntentID)
			return finish()
		} else if !errors.Is(err, ErrNotFound) {
			state.LastError = err.Error()
			state.FailureClass = classifySearchResult(nil, err)
			if state.FailureClass == RetryConfiguration || state.FailureClass == RetryProvenance {
				return c.escalate(item, state, intent, finish)
			}
		}
	}
	if state.SearchCount >= c.policy.MaxSearches {
		c.longBackoff(state, now)
		if err := c.repo.UpsertRetryState(state); err != nil {
			return err
		}
		return deferWork(state.NextActionAt)
	}
	if state.SearchCount <= c.policy.ImmediateSearches {
		state.NextAction, state.NextActionAt = "broader_search", now
	} else {
		state.RetryCount++
		state.NextAction = "backoff_search"
		state.NextActionAt = now.Add(c.backoff(state.RetryCount))
	}
	state.UpdatedAt = now
	if err := c.repo.UpsertRetryState(state); err != nil {
		return err
	}
	return deferWork(state.NextActionAt)
}

// escalate parks automation for faults the operator must fix: configuration
// and provenance problems. Recoverable causes use longBackoff instead.
func (c *RetryController) escalate(item *WorkItem, state *RetryState, intent *Intent, finish func() error) error {
	if intent.State != IntentNeedsAttention {
		reason := ReasonNeedsAttentionUnrecoverable
		if state.FailureClass == RetryAllRejected {
			reason = ReasonNeedsAttentionAllRejected
		}
		if _, _, err := c.engine.ApplyIntentTransition(TransitionCommand{EntityID: intent.ID, To: IntentNeedsAttention.State(), Reason: reason, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("retry-attention:%d", intent.ID)}); err != nil {
			return err
		}
	}
	state.NextAction, state.Guidance, state.UpdatedAt = "needs_attention", guidanceFor(state.FailureClass), c.clock.Now()
	if err := c.repo.UpsertRetryState(state); err != nil {
		return err
	}
	return finish()
}

func (c *RetryController) backoff(retry int) time.Duration {
	d := c.policy.InitialBackoff
	for i := 1; i < retry && d < c.policy.MaxBackoff; i++ {
		d *= 2
	}
	if d > c.policy.MaxBackoff {
		return c.policy.MaxBackoff
	}
	return d
}

// longBackoff resets the burst budget and parks on the maximum cadence, so
// recoverable causes keep rediscovering indefinitely.
func (c *RetryController) longBackoff(state *RetryState, now time.Time) {
	state.SearchCount = 0
	state.RetryCount = 0
	state.NextAction = "backoff_search"
	state.NextActionAt = now.Add(c.policy.MaxBackoff)
	state.UpdatedAt = now
}

// startEligibleSuccessor starts the best eligible reservoir entry the
// selector accepts, in reservoir order. It returns ErrNotFound when no entry
// is eligible.
func (c *RetryController) startEligibleSuccessor(ctx context.Context, intentID int64, sequence int, idempotencyKey string) error {
	entries, err := c.repo.ListEligibleReplacementCandidates(intentID, c.clock.Now())
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return ErrNotFound
	}
	for _, entry := range entries {
		if err = c.startSuccessor(ctx, intentID, entry, sequence, idempotencyKey); !errors.Is(err, ErrCandidateRefused) {
			return err
		}
	}
	return err
}

func (c *RetryController) startSuccessor(ctx context.Context, intentID int64, entry *CandidateReservoirEntry, sequence int, idempotencyKey string) error {
	if resumed, err := c.resumePendingSuccessor(ctx, intentID); err != nil || resumed {
		return err
	}
	key := idempotencyKey
	if key == "" {
		key = fmt.Sprintf("retry-successor:%d:%d", intentID, sequence)
	}
	var attempt *DownloadAttempt
	var err error
	if c.selector != nil {
		attempt, err = c.selector.SelectCandidate(intentID, entry, ActorSystem, key)
	} else {
		attempt, err = c.engine.CreateControllerSuccessor(intentID, entry, ActorSystem, key)
	}
	if err != nil {
		return err
	}
	_, err = c.resumeAttempt(ctx, attempt)
	return err
}

// StartUpgrade walks a fulfilled intent's eligible accepted reservoir entries
// through the selector, which refuses anything but a strict upgrade, and adds
// the first one it accepts to the downloader. Finding nothing better is a
// normal outcome, never a retry: the intent simply stays fulfilled.
func (c *RetryController) StartUpgrade(ctx context.Context, intentID int64, idempotencyKey string) (bool, error) {
	if c.selector == nil {
		return false, fmt.Errorf("start upgrade: no candidate selector installed")
	}
	intent, err := c.repo.GetIntent(intentID)
	if err != nil {
		return false, err
	}
	if intent.State != IntentFulfilled {
		return false, nil
	}
	entries, err := c.repo.ListEligibleReplacementCandidates(intentID, c.clock.Now())
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		// An upgrade is optional: never take a release the search scored below zero
		// (poorly seeded, dead or oversized) just because its quality ranks higher.
		if entry.Score < 0 {
			continue
		}
		attempt, err := c.selector.SelectCandidate(intentID, entry, ActorSystem, idempotencyKey)
		if errors.Is(err, ErrCandidateRefused) {
			continue
		}
		if err != nil {
			return false, err
		}
		return c.resumeAttempt(ctx, attempt)
	}
	return false, nil
}

// resumePendingSuccessor closes the add/queue crash window. Downloader truth
// is inspected before another add; a queued successor is already complete.
func (c *RetryController) resumePendingSuccessor(ctx context.Context, intentID int64) (bool, error) {
	attempts, err := c.repo.ListAttemptsByIntent(intentID)
	if err != nil {
		return false, err
	}
	for _, attempt := range attempts {
		switch attempt.State {
		case AttemptQueued, AttemptActive, AttemptAwaitingVerification, AttemptVerifying, AttemptVerified:
			return true, nil
		case AttemptPending:
			return c.resumeAttempt(ctx, attempt)
		}
	}
	return false, nil
}

func (c *RetryController) resumeAttempt(ctx context.Context, attempt *DownloadAttempt) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := c.ensureEligible(attempt.IntentID); err != nil {
		return false, err
	}
	present, err := c.client.Inspect(ctx, canonicalOrLegacyHash(attempt.InfoHash))
	if err == nil && present != nil {
		_, err = c.engine.QueueControllerSuccessor(attempt.ID, canonicalOrLegacyHash(attempt.InfoHash))
		return err == nil, err
	}
	if err != nil && downloader.KindOf(err) != downloader.ErrKindNotFound {
		return false, err
	}
	if err := c.ensureEligible(attempt.IntentID); err != nil {
		return false, err
	}
	if err := c.client.Add(ctx, attempt.SelectedMagnet, downloader.AddOptions{SavePath: attempt.SavePath, Tags: []string{OwnershipTag}}); err != nil {
		return false, err
	}
	c.engine.notifyGrabbed(ctx, attempt)
	_, err = c.engine.QueueControllerSuccessor(attempt.ID, canonicalOrLegacyHash(attempt.InfoHash))
	return err == nil, err
}

func (c *RetryController) ensureEligible(intentID int64) error {
	intent, err := c.repo.GetIntent(intentID)
	if err != nil {
		return err
	}
	if intent.State != IntentAttempting && intent.State != IntentWanted {
		return fmt.Errorf("%w: intent %d is %s", ErrRetryIneligible, intentID, intent.State)
	}
	return nil
}

func classifySearchResult(result *SearchResult, err error) RetryFailureClass {
	if errors.Is(err, ErrSearchConfiguration) {
		return RetryConfiguration
	}
	if errors.Is(err, ErrCandidateProvenance) {
		return RetryProvenance
	}
	if err != nil || (result != nil && result.Run != nil && result.Run.State == SearchFailed) {
		return RetryIndexerUnavailable
	}
	if result == nil || len(result.Reservoir) == 0 {
		return RetryNoResults
	}
	accepted := false
	for _, e := range result.Reservoir {
		if e.Accepted {
			accepted = true
			break
		}
	}
	if accepted {
		return RetryAllBlacklisted
	}
	return RetryAllRejected
}
func validRetryFailureClass(c RetryFailureClass) bool {
	switch c {
	case RetryNoResults, RetryAllRejected, RetryAllBlacklisted, RetryIndexerUnavailable, RetryFutureRelease, RetryConfiguration, RetryProvenance:
		return true
	}
	return false
}
func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
func guidanceFor(c RetryFailureClass) string {
	switch c {
	case RetryAllRejected:
		return "No release meets the active quality profile; adjust the profile or wait for a compatible release."
	case RetryAllBlacklisted:
		return "Every compatible release is already attempted or blacklisted; review blacklist entries or add a new candidate."
	case RetryIndexerUnavailable:
		return "Indexer contacts remain unavailable; restore indexer configuration or retry after service recovery."
	case RetryConfiguration:
		return "Retry policy or quality-profile configuration is invalid; correct configuration before retrying."
	case RetryProvenance:
		return "Candidate provenance cannot be verified; inspect source evidence before allowing another attempt."
	default:
		return "No viable release was found within the configured search budget; retry later or provide a candidate."
	}
}
