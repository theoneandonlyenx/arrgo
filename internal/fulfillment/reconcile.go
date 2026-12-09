package fulfillment

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync/atomic"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

const OwnershipTag = "arrgo"

// DownloaderReconciler records downloader evidence without making remote
// control decisions. Verification and fulfillment remain separate workflows.
type DownloaderReconciler struct {
	repo      *Repository
	engine    *Engine
	client    downloader.Client
	clock     Clock
	interval  time.Duration
	scheduler *Scheduler

	nextGeneration    atomic.Uint64
	applyGate         chan struct{}
	appliedGeneration uint64 // protected by applyGate
	afterApplyGate    func()

	upsertObservation func(*Repository, *AttemptObservation) error
	healthEvaluator   *AttemptHealthEvaluator
	evaluateHealth    func(*AttemptObservation) error
	replacement       *ReplacementService
	retry             *RetryController
	verifier          *ContentVerifier
	rankingController *DownloadRankingController
}

// SetRetryController must be called only after the controller's dependencies are wired.
func (r *DownloaderReconciler) SetRetryController(controller *RetryController) { r.retry = controller }

// SetContentVerifier schedules verification only after a committed completion
// observation. Register recovery covers a crash between those operations.
func (r *DownloaderReconciler) SetContentVerifier(verifier *ContentVerifier) { r.verifier = verifier }

// SetRankingController lets the ranking controller derive keep/trial/return
// decisions from health evidence in the same pass, and disables replaceFailed.
// Completion and downloader errors stay outside ranking so a finished torrent
// is never switched away from.
func (r *DownloaderReconciler) SetRankingController(controller *DownloadRankingController) {
	r.rankingController = controller
	r.evaluateHealth = func(observation *AttemptObservation) error {
		health, err := r.healthEvaluator.Evaluate(observation)
		if err != nil {
			return err
		}
		if health == nil || health.State != "failed" || observation == nil || observation.Torrent.IsComplete() || observation.Torrent.State == downloader.StateError {
			return nil
		}
		key := fmt.Sprintf("ranking:%d:%d", observation.AttemptID, observation.ObservedAt.UnixNano())
		_, err = controller.Evaluate(context.Background(), observation.AttemptID, key)
		return err
	}
}

func NewDownloaderReconciler(repo *Repository, engine *Engine, client downloader.Client, clock Clock, interval time.Duration, policies ...HealthPolicy) (*DownloaderReconciler, error) {
	if repo == nil || engine == nil || client == nil || clock == nil {
		return nil, fmt.Errorf("new downloader reconciler: repository, engine, client, and clock are required")
	}
	if interval <= 0 {
		return nil, fmt.Errorf("new downloader reconciler: interval must be positive")
	}
	policy := DefaultHealthPolicy()
	if len(policies) > 0 {
		policy = policies[0]
	}
	evaluator, err := NewAttemptHealthEvaluator(repo, policy)
	if err != nil {
		return nil, fmt.Errorf("new downloader reconciler: %w", err)
	}
	replacement, err := NewReplacementService(repo, engine, client)
	if err != nil {
		return nil, err
	}
	return &DownloaderReconciler{
		repo: repo, engine: engine, client: client, clock: clock, interval: interval,
		healthEvaluator: evaluator, replacement: replacement,
		applyGate:      make(chan struct{}, 1),
		afterApplyGate: func() {},
		upsertObservation: func(repo *Repository, observation *AttemptObservation) error {
			return repo.UpsertAttemptObservation(observation)
		},
	}, nil
}

// Register installs the recurring global reconciliation handler. A dead
// reconcile item silently stops all observation, so non-downloader errors
// return a future run, which reschedules without spending an attempt.
func (r *DownloaderReconciler) Register(s *Scheduler) {
	if s == nil {
		return
	}
	r.scheduler = s
	s.RegisterRecurringHandler(WorkKindDownloaderReconcile, func(ctx context.Context, _ *WorkItem) (time.Time, error) {
		err := r.Reconcile(ctx)
		return r.clock.Now().Add(r.interval), err
	})
}

// EnsureScheduled creates the global reconciliation item when absent and
// revives a terminal one: the recurring cadence is the only path that keeps
// downloader observations alive.
func (r *DownloaderReconciler) EnsureScheduled() error {
	if r.scheduler == nil {
		return fmt.Errorf("ensure downloader reconciliation schedule: scheduler is not registered")
	}
	now := r.clock.Now()
	revived, err := r.repo.ReviveTerminalGlobalWork(WorkKindDownloaderReconcile, now, now)
	if err != nil {
		return err
	}
	if revived {
		return nil
	}
	_, err = r.scheduler.EnqueueGlobal(WorkKindDownloaderReconcile, nil, now, 0)
	if errors.Is(err, ErrDuplicate) {
		// A restart must observe downloader state now, not when the previous
		// cadence expires.
		_, err = r.engine.ReschedulePendingWork(WorkKindDownloaderReconcile, SystemWorkIntentID, now, now)
		return err
	}
	return err
}

func (r *DownloaderReconciler) Cadence() time.Duration { return r.interval }

// Reconcile observes each known attempt through one downloader list request.
func (r *DownloaderReconciler) Reconcile(ctx context.Context) error {
	generation := r.nextGeneration.Add(1)
	now := r.clock.Now()
	torrents, listErr := r.client.List(ctx, downloader.ListFilter{})
	select {
	case r.applyGate <- struct{}{}:
		defer func() { <-r.applyGate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	r.afterApplyGate()
	if err := ctx.Err(); err != nil {
		return err
	}
	if generation < r.appliedGeneration {
		if listErr != nil && isTypedDownloaderError(listErr) {
			return listErr
		}
		return nil
	}
	r.appliedGeneration = generation

	reconcilable, err := r.repo.ListReconciliableAttempts()
	if err != nil {
		return err
	}
	if listErr != nil {
		if typed := isTypedDownloaderError(listErr); typed {
			lastSuccessAt := time.Time{}
			wasDegraded := false
			existing, healthErr := r.repo.GetDownloaderHealth(r.client.Name())
			if healthErr == nil {
				lastSuccessAt = existing.LastSuccessAt
				wasDegraded = existing.State == "degraded"
			} else if !errors.Is(healthErr, ErrNotFound) {
				return healthErr
			}
			health := &DownloaderHealth{
				Name: r.client.Name(), State: "degraded", Reason: string(downloader.KindOf(listErr)),
				LastAttemptAt: now, LastSuccessAt: lastSuccessAt, UpdatedAt: now,
				AffectedAttemptIDs: attemptIDs(reconcilable), OrphanHashes: []string{},
			}
			if healthErr := r.repo.UpsertDownloaderHealth(health); healthErr != nil {
				return healthErr
			}
			if !wasDegraded {
				r.engine.publish(EventDownloaderDegraded, health)
			}
		}
		return listErr
	}
	known, err := r.repo.ListAttemptsWithDownloaderHash()
	if err != nil {
		return err
	}
	// Recovery remains part of recurrent downloader reconciliation: it neither
	// schedules policy retry work nor allows Add before durable removal proof.
	if err := r.reconcileReplacements(ctx); err != nil {
		return err
	}

	byHash := make(map[string]downloader.Torrent, len(torrents))
	for _, torrent := range torrents {
		hash := canonicalOrLegacyHash(torrent.Hash)
		if _, exists := byHash[hash]; !exists {
			byHash[hash] = torrent
		}
	}
	if r.verifier != nil {
		if _, err := r.verifier.RecoverCompletedVerificationFailures(ctx, byHash); err != nil {
			return err
		}
		// Recovery can supersede a fresh attempt and queue the completed torrent
		// for verification. Reload so this same observation pass verifies it.
		reconcilable, err = r.repo.ListReconciliableAttempts()
		if err != nil {
			return err
		}
	}
	knownHashes := make(map[string]struct{}, len(known))
	for _, attempt := range known {
		knownHashes[canonicalOrLegacyHash(attempt.DownloaderHash)] = struct{}{}
	}
	if err := r.removeManuallyResumedBlacklisted(ctx, byHash); err != nil {
		return err
	}

	var conflicts []int64
	var failedAttempts []int64
	for _, attempt := range reconcilable {
		attemptErr := r.observeOne(ctx, attempt, byHash, now, &conflicts)
		if attemptErr == nil {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// One stuck attempt must never abort observation of the rest; record
		// the failure in the health projection and continue.
		failedAttempts = append(failedAttempts, attempt.ID)
	}

	orphans := make([]string, 0)
	for hash, torrent := range byHash {
		if hasOwnershipTag(torrent.Tags) {
			if _, known := knownHashes[hash]; !known {
				orphans = append(orphans, hash)
			}
		}
	}
	conflicts = uniqueSortedInt64s(conflicts)
	orphans = uniqueSortedStrings(orphans)
	reason := ""
	if len(conflicts) > 0 {
		reason = "save_path_conflict"
	}
	affected := append([]int64{}, conflicts...)
	if len(failedAttempts) > 0 {
		if reason != "" {
			reason += ";"
		}
		reason += "attempt_observation_failed"
		affected = append(affected, failedAttempts...)
	}
	return r.repo.UpsertDownloaderHealth(&DownloaderHealth{
		Name: r.client.Name(), State: "healthy", Reason: reason, LastAttemptAt: now, LastSuccessAt: now,
		UpdatedAt: now, AffectedAttemptIDs: uniqueSortedInt64s(affected), OrphanHashes: orphans,
	})
}

// observeOne reconciles a single attempt. Errors are per-attempt failures the
// caller records before continuing with the remaining attempts.
func (r *DownloaderReconciler) observeOne(ctx context.Context, attempt *DownloadAttempt, byHash map[string]downloader.Torrent, now time.Time, conflicts *[]int64) error {
	// An attempt whose intent is cancelled is torn down here: remove its torrent
	// to stop the download, then cancel the attempt.
	intent, ierr := r.repo.GetIntent(attempt.IntentID)
	if ierr != nil {
		return ierr
	}
	if intent.State == IntentCancelled {
		if attempt.DownloaderHash != "" {
			if _, present := byHash[canonicalOrLegacyHash(attempt.DownloaderHash)]; present {
				if err := SafeRemove(ctx, r.repo, r.client, attempt.ID, false); err != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					// Non-fatal: retried on the next reconcile pass.
					return nil
				}
			}
		}
		if _, _, err := r.engine.ApplyAttemptTransition(TransitionCommand{
			EntityID:       attempt.ID,
			To:             AttemptCancelled.State(),
			Reason:         ReasonAttemptCancelledUser,
			Actor:          ActorSystem,
			IdempotencyKey: fmt.Sprintf("reconcile-cancel-intent:%d", attempt.ID),
		}); err != nil && !isStaleTransition(err) {
			return err
		}
		return nil
	}
	if attempt.State == AttemptFailed && attempt.Reason == ReasonAttemptFailedMissing {
		return r.replaceMissing(ctx, attempt.ID)
	}
	if attempt.State == AttemptPending {
		// A reversible ranking switch (trial/return) must apply its remote
		// effect: pause the parked predecessor and resume or add the target.
		// Completion already observed on the target aborts switching and
		// queues it straight toward verification.
		if torrent, present := byHash[canonicalOrLegacyHash(attempt.InfoHash)]; present && torrent.IsComplete() {
			if _, err := r.engine.QueueControllerSuccessor(attempt.ID, torrent.Hash); err != nil {
				return err
			}
			return nil
		}
		activated, err := r.replacement.ActivateRankingSuccessor(ctx, attempt)
		if err != nil {
			return err
		}
		if activated {
			return nil
		}
		torrent, present := byHash[canonicalOrLegacyHash(attempt.InfoHash)]
		if present {
			if _, err := r.engine.QueueControllerSuccessor(attempt.ID, torrent.Hash); err != nil {
				return err
			}
		}
		return nil
	}
	if attempt.State == AttemptQueued {
		if _, err := r.replacement.ActivateRankingSuccessor(ctx, attempt); err != nil {
			return err
		}
	}
	torrent, present := byHash[canonicalOrLegacyHash(attempt.DownloaderHash)]
	if !present {
		return r.observeMissing(ctx, attempt, now)
	}
	if attempt.SavePath != "" && torrent.SavePath != attempt.SavePath {
		*conflicts = append(*conflicts, attempt.ID)
	}

	observation := &AttemptObservation{AttemptID: attempt.ID, Status: ObservationPresent, Torrent: torrent, ObservedAt: now}
	if err := r.evaluate(observation); err != nil {
		if errors.Is(err, ErrAttemptTerminal) {
			return nil
		}
		return err
	}
	if err := r.repo.UpdateAttemptProgress(attempt.ID, torrent.Progress); err != nil {
		return err
	}
	var disposition string
	var to AttemptState
	var reason string
	switch {
	case torrent.State == downloader.StateError:
		// Health fails a downloader error only once it has persisted.
		health, err := r.repo.GetAttemptHealth(attempt.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if health != nil && health.State == "failed" && health.Reason == downloaderErrorCondition {
			disposition, to, reason = "downloader_error", AttemptFailed, ReasonAttemptFailedDownloaderError
		}
	case torrent.IsComplete() && (attempt.State == AttemptQueued || attempt.State == AttemptActive):
		disposition, to, reason = "complete", AttemptAwaitingVerification, ReasonAttemptObservedComplete
	case torrent.IsActive() && attempt.State == AttemptQueued:
		disposition, to, reason = "active", AttemptActive, ReasonAttemptObservedActive
	}
	if disposition != "" {
		return r.applyDisposition(attempt, disposition, to, reason, observation)
	}
	if err := r.replaceFailed(ctx, attempt.ID); err != nil {
		return err
	}
	if err := r.saveObservation(r.repo, observation); err != nil {
		return err
	}
	r.publishObservation(attempt, "", observation)
	return nil
}

// missingConfirmLists is how many consecutive successful downloader lists must
// miss a torrent before its attempt is replaced. One list can be stale.
const missingConfirmLists = 3

// observeMissing records a torrent absent from a successful list. The missing
// observation keeps the time of the first miss in the streak (a present
// observation ends it), so the streak survives restarts. Only a downloading
// attempt is ever replaced; a finished one awaiting or under verification is
// left to the verifier, which checks the content itself.
func (r *DownloaderReconciler) observeMissing(ctx context.Context, attempt *DownloadAttempt, now time.Time) error {
	since := now
	previous, err := r.repo.GetAttemptObservation(attempt.ID)
	switch {
	case err == nil && previous.Status == ObservationMissing && !previous.ObservedAt.After(now):
		since = previous.ObservedAt
	case err != nil && !errors.Is(err, ErrNotFound):
		return err
	default:
		if err := r.saveObservation(r.repo, &AttemptObservation{AttemptID: attempt.ID, Status: ObservationMissing, ObservedAt: now}); err != nil {
			return err
		}
	}
	if attempt.State != AttemptQueued && attempt.State != AttemptActive {
		return nil
	}
	// shortcut: the streak is measured in cadence time, so a restart gap can
	// confirm it in two lists; a durable list counter needs a schema column.
	if now.Sub(since) < time.Duration(missingConfirmLists-1)*r.interval {
		return nil
	}
	return r.replaceMissing(ctx, attempt.ID)
}

// replaceFailed advances only persisted failed health decisions. Removal
// uncertainty is durable; polling never turns into retry/backoff here.
func (r *DownloaderReconciler) replaceFailed(ctx context.Context, attemptID int64) error {
	// Once wired, the ranking controller owns health-driven replacement as a
	// reversible trial instead of the destructive blacklist-and-reselect path.
	if r.rankingController != nil {
		return nil
	}
	health, err := r.repo.GetAttemptHealth(attemptID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	if health.State != "failed" {
		return nil
	}
	result, err := r.replacement.Replace(ctx, attemptID, ActorSystem, fmt.Sprintf("replacement:%d:%s", attemptID, health.Reason))
	return r.scheduleReplacementRetry(result, err)
}

func (r *DownloaderReconciler) replaceMissing(ctx context.Context, attemptID int64) error {
	result, err := r.replacement.ReplaceMissing(ctx, attemptID, ActorSystem, fmt.Sprintf("replacement:%d:%s", attemptID, ReasonAttemptFailedMissing))
	return r.scheduleReplacementRetry(result, err)
}

func (r *DownloaderReconciler) scheduleReplacementRetry(result *ReplacementResult, replacementErr error) error {
	if result != nil {
		// The local transaction committed and unknown removal was persisted.
		// Periodic reconciliation remains the recovery path; no policy retry is
		// scheduled here.
		if result.Outcome != nil && result.Outcome.SelectionState == "exhausted" {
			return r.scheduleRetry(result.Original.IntentID)
		}
		return nil
	}
	return replacementErr
}

func (r *DownloaderReconciler) scheduleRetry(intentID int64) error {
	if r.retry == nil {
		return nil
	}
	entries, err := r.repo.ListReservoirByIntent(intentID)
	if err != nil {
		return err
	}
	return r.retry.Schedule(intentID, classifySearchResult(&SearchResult{Reservoir: entries}, nil), time.Time{})
}

func (r *DownloaderReconciler) evaluate(observation *AttemptObservation) error {
	if r.evaluateHealth != nil {
		return r.evaluateHealth(observation)
	}
	if r.healthEvaluator == nil {
		return nil
	}
	_, err := r.healthEvaluator.Evaluate(observation)
	return err
}

// DownloaderHealth reads durable health and adds its scheduler-owned next run.
func (r *DownloaderReconciler) DownloaderHealth() (*DownloaderHealth, error) {
	health, err := r.repo.GetDownloaderHealth(r.client.Name())
	if err != nil {
		return nil, err
	}
	items, err := r.repo.ListWorkItems()
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.Kind == WorkKindDownloaderReconcile && item.IntentID == SystemWorkIntentID &&
			(item.State == WorkPending || item.State == WorkClaimed) {
			health.NextActionAt = item.RunAt
			break
		}
	}
	return health, nil
}

func (r *DownloaderReconciler) applyDisposition(attempt *DownloadAttempt, disposition string, to AttemptState, reason string, observation *AttemptObservation) error {
	_, result, err := r.engine.applyAttemptTransitionWith(TransitionCommand{
		EntityID: attempt.ID, To: to.State(), Reason: reason, Actor: ActorSystem,
		IdempotencyKey: fmt.Sprintf("reconcile:%d:%s", attempt.ID, disposition),
	}, func(tx *Repository) error {
		return r.saveObservation(tx, observation)
	})
	if isStaleTransition(err) {
		current, getErr := r.repo.GetAttempt(attempt.ID)
		if getErr == nil && IsTerminal(current.State.State()) {
			return nil
		}
		r.publishObservation(attempt, "", observation)
		return r.saveObservation(r.repo, observation)
	}
	if err != nil {
		return err
	}
	if !result.Applied {
		current, getErr := r.repo.GetAttempt(attempt.ID)
		if getErr == nil && IsTerminal(current.State.State()) {
			return nil
		}
		r.publishObservation(attempt, "", observation)
		return r.saveObservation(r.repo, observation)
	}
	// Publish strictly after the transition commits: subscribers may read the
	// same database the transaction just wrote.
	r.publishObservation(attempt, to.State(), observation)
	if to == AttemptFailed {
		// A failed attempt leaves the intent attempting with nothing live;
		// hand it to the retry controller so it is not stranded.
		if count, err := r.repo.CountNonTerminalAttempts(attempt.IntentID); err != nil || count > 0 {
			return err
		}
		return r.scheduleRetry(attempt.IntentID)
	}
	if to == AttemptAwaitingVerification && r.verifier != nil {
		current, getErr := r.repo.GetAttempt(attempt.ID)
		if getErr != nil {
			return getErr
		}
		if err := r.verifier.Schedule(current); err != nil && !errors.Is(err, ErrDuplicate) {
			return err
		}
	}
	return nil
}

func (r *DownloaderReconciler) saveObservation(repo *Repository, observation *AttemptObservation) error {
	if r.upsertObservation == nil {
		return repo.UpsertAttemptObservation(observation)
	}
	return r.upsertObservation(repo, observation)
}

// publishObservation builds its payload from in-memory state, never a database
// read, so it cannot deadlock a single-connection repository mid-transaction.
// Failures never break reconciliation.
func (r *DownloaderReconciler) publishObservation(attempt *DownloadAttempt, state State, observation *AttemptObservation) {
	if observation == nil || observation.Status != ObservationPresent || attempt == nil {
		return
	}
	if state == "" {
		state = attempt.State.State()
	}
	payload := AttemptObserved{
		AttemptID:     attempt.ID,
		IntentID:      attempt.IntentID,
		State:         string(state),
		Progress:      observation.Torrent.Progress,
		DownloadState: string(observation.Torrent.State),
		Speed:         observation.Torrent.Speed,
		UploadSpeed:   observation.Torrent.UploadSpeed,
		ETA:           observation.Torrent.ETA,
		SizeBytes:     observation.Torrent.Size,
		AmountLeft:    observation.Torrent.AmountLeft,
		Seeds:         observation.Torrent.ConnectedSeeds,
		Peers:         observation.Torrent.ConnectedPeers,
		SwarmSeeds:    observation.Torrent.SwarmSeeds,
		SwarmPeers:    observation.Torrent.SwarmPeers,
		Ratio:         observation.Torrent.Ratio,
		ObservedAt:    observation.ObservedAt.Format(time.RFC3339),
	}
	r.engine.publish(EventAttemptObserved, payload)
}

func isTypedDownloaderError(err error) bool {
	var typed *downloader.Error
	return errors.As(err, &typed)
}

func isStaleTransition(err error) bool {
	var command *CommandError
	return errors.As(err, &command) &&
		(command.Kind == ErrKindConflict || command.Kind == ErrKindInvalidTransition) &&
		command.From != "" && command.To != ""
}

func (r *DownloaderReconciler) reconcileReplacements(ctx context.Context) error {
	outcomes, err := r.repo.ListUnresolvedReplacementOutcomes()
	if err != nil {
		return err
	}
	for _, outcome := range outcomes {
		if err := r.replacement.ReconcileRemoval(ctx, outcome.OriginatingAttemptID); err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

func (r *DownloaderReconciler) removeManuallyResumedBlacklisted(ctx context.Context, torrents map[string]downloader.Torrent) error {
	attempts, err := r.repo.ListTerminalBlacklistedAttempts()
	if err != nil {
		return err
	}
	for _, attempt := range attempts {
		hash := canonicalOrLegacyHash(attempt.DownloaderHash)
		if hash == "" {
			hash = canonicalOrLegacyHash(attempt.InfoHash)
		}
		if _, present := torrents[hash]; !present {
			continue
		}
		active, err := r.repo.ListAttemptsByIntent(attempt.IntentID)
		if err != nil {
			return err
		}
		conflict := false
		for _, current := range active {
			if current.State == AttemptAwaitingVerification || current.State == AttemptVerifying || current.State == AttemptVerified {
				conflict = true
				break
			}
		}
		if conflict {
			if err := r.recordBlacklistedRemoval(attempt.ID, "unknown", "manual_blacklisted_torrent_retained_verification_conflict"); err != nil {
				return err
			}
			continue
		}
		if other, err := r.repo.FindActiveAttemptForHash(hash, attempt.IntentID); err == nil {
			if err := r.recordBlacklistedRemoval(attempt.ID, "unknown", fmt.Sprintf("manual_blacklisted_torrent_retained_active_attempt:%d", other.ID)); err != nil {
				return err
			}
			continue
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		if err := SafeRemove(ctx, r.repo, r.client, attempt.ID, false); err != nil {
			_ = r.recordBlacklistedRemoval(attempt.ID, "unknown", err.Error())
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		if err := r.replacement.confirmAbsent(ctx, attempt.ID); err != nil {
			if updateErr := r.recordBlacklistedRemoval(attempt.ID, "unknown", err.Error()); updateErr != nil {
				return updateErr
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		if err := r.recordBlacklistedRemoval(attempt.ID, "confirmed", "manual_blacklisted_torrent_removed"); err != nil {
			return err
		}
	}
	return nil
}

func (r *DownloaderReconciler) recordBlacklistedRemoval(attemptID int64, state, lastError string) error {
	err := r.repo.UpdateReplacementRemoval(attemptID, state, lastError, r.clock.Now())
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func hasOwnershipTag(tags []string) bool {
	for _, tag := range tags {
		if tag == OwnershipTag {
			return true
		}
	}
	return false
}

func attemptIDs(attempts []*DownloadAttempt) []int64 {
	ids := make([]int64, 0, len(attempts))
	for _, attempt := range attempts {
		ids = append(ids, attempt.ID)
	}
	return uniqueSortedInt64s(ids)
}

func uniqueSortedInt64s(values []int64) []int64 {
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	return compactInt64s(values)
}

func compactInt64s(values []int64) []int64 {
	if len(values) == 0 {
		return []int64{}
	}
	out := values[:1]
	for _, value := range values[1:] {
		if value != out[len(out)-1] {
			out = append(out, value)
		}
	}
	return out
}

func uniqueSortedStrings(values []string) []string {
	sort.Strings(values)
	if len(values) == 0 {
		return []string{}
	}
	out := values[:1]
	for _, value := range values[1:] {
		if value != out[len(out)-1] {
			out = append(out, value)
		}
	}
	return out
}
