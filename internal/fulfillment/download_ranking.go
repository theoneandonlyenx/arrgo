package fulfillment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

// DownloadRankingController turns persisted health evidence into durable
// keep/trial/return decisions and never destroys the only possible download.
// Side effects commit atomically through the engine; decisions are idempotent by key.
type DownloadRankingController struct {
	repo   *Repository
	engine *Engine
	policy HealthPolicy
	clock  Clock
}

func NewDownloadRankingController(repo *Repository, engine *Engine, clock Clock, policy HealthPolicy) (*DownloadRankingController, error) {
	if repo == nil || engine == nil || clock == nil {
		return nil, fmt.Errorf("new download ranking controller: dependencies are required")
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	return &DownloadRankingController{repo: repo, engine: engine, policy: policy, clock: clock}, nil
}

// Evaluate derives and applies the durable decision for one live attempt.
// Replaying the same idempotency key returns the already-recorded decision.
func (c *DownloadRankingController) Evaluate(ctx context.Context, attemptID int64, idempotencyKey string) (*CandidateSwitchDecision, error) {
	now := c.clock.Now()
	if idempotencyKey != "" {
		if d, err := c.repo.GetCandidateSwitchDecision(idempotencyKey); err == nil {
			if d.ToAttemptID > 0 && d.ActivationState == "pending" {
				return nil, &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: d.ToAttemptID, Message: "ranking switch activation is pending"}
			}
			return d, nil
		} else if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	attempt, err := c.repo.GetAttempt(attemptID)
	if err != nil {
		return nil, err
	}
	if IsTerminal(attempt.State.State()) {
		return nil, ErrAttemptTerminal
	}
	intent, err := c.repo.GetIntent(attempt.IntentID)
	if err != nil {
		return nil, err
	}
	if intent.State != IntentAttempting && intent.State != IntentWanted {
		return nil, &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intent.ID, Message: "intent is not attempting"}
	}
	if count, err := c.repo.CountNonTerminalAttempts(intent.ID); err != nil {
		return nil, err
	} else if count != 1 {
		return nil, &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: attemptID, Message: "intent has no single live attempt"}
	}
	health, err := c.repo.GetAttemptHealth(attemptID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	samples, err := c.repo.ListAttemptHealthSamples(attemptID)
	if err != nil {
		return nil, err
	}
	entries, err := c.repo.ListReservoirByIntent(intent.ID)
	if err != nil {
		return nil, err
	}
	rankings, err := c.repo.ListCandidateDownloadRankings(intent.ID)
	if err != nil {
		return nil, err
	}
	blacklists, err := c.repo.listActiveBlacklistHashes(intent.ID, now)
	if err != nil {
		return nil, err
	}
	switches, err := c.repo.CountCandidateSwitchDecisionsSince(intent.ID, now.Add(-c.policy.SwitchWindow))
	if err != nil {
		return nil, err
	}
	plan := c.decide(attempt, health, samples, entries, rankings, blacklists, switches, nil, now)
	if plan.kind == SwitchKeep || plan.kind == SwitchNoAlternative {
		// A repeated keep changes nothing: do not append a decision row and
		// ranking snapshot on every evaluation.
		decisions, err := c.repo.ListCandidateSwitchDecisions(intent.ID)
		if err != nil {
			return nil, err
		}
		if len(decisions) > 0 {
			if last := decisions[0]; last.FromAttemptID == attempt.ID && last.DecisionKind == plan.kind && last.Reason == plan.reason {
				return last, nil
			}
		}
	}
	decision, err := c.applyPlan(ctx, attempt, intent, plan, idempotencyKey)
	if err != nil {
		return nil, err
	}
	return decision, nil
}

// ForceTrial is the operator-forced exploration path: it switches to a
// specific accepted candidate regardless of margin, churn budget, or dwell. It
// still refuses hard-excluded and blacklisted hashes and the current torrent.
func (c *DownloadRankingController) ForceTrial(ctx context.Context, intentID int64, targetHash string, idempotencyKey string) (*CandidateSwitchDecision, error) {
	now := c.clock.Now()
	if idempotencyKey != "" {
		if d, err := c.repo.GetCandidateSwitchDecision(idempotencyKey); err == nil {
			return d, nil
		} else if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	intent, err := c.repo.GetIntent(intentID)
	if err != nil {
		return nil, err
	}
	if intent.State != IntentAttempting && intent.State != IntentWanted {
		return nil, &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intentID, Message: "intent is not attempting"}
	}
	attempts, err := c.repo.ListAttemptsByIntent(intentID)
	if err != nil {
		return nil, err
	}
	var attempt *DownloadAttempt
	for _, a := range attempts {
		if !IsTerminal(a.State.State()) {
			attempt = a
			break
		}
	}
	if attempt == nil {
		return nil, &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: intentID, Message: "no live attempt to switch from"}
	}
	targetHash = canonicalOrLegacyHash(targetHash)
	if targetHash == canonicalOrLegacyHash(attempt.InfoHash) {
		return nil, &CommandError{Kind: ErrKindConflict, EntityType: EntityCandidate, EntityID: intentID, Message: "target is the current torrent"}
	}
	if blocked, err := c.repo.IsHashBlacklisted(intentID, targetHash, now); err != nil {
		return nil, err
	} else if blocked {
		return nil, &CommandError{Kind: ErrKindConflict, EntityType: EntityCandidate, EntityID: intentID, Message: "target is hard-excluded"}
	}
	entries, err := c.repo.ListReservoirByIntent(intentID)
	if err != nil {
		return nil, err
	}
	var target *CandidateReservoirEntry
	for _, e := range entries {
		if e != nil && e.Accepted && canonicalOrLegacyHash(e.InfoHash) == targetHash {
			target = e
			break
		}
	}
	if target == nil {
		return nil, &CommandError{Kind: ErrKindConflict, EntityType: EntityCandidate, EntityID: intentID, Message: "target candidate is not in the reservoir"}
	}
	health, err := c.repo.GetAttemptHealth(attempt.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	samples, err := c.repo.ListAttemptHealthSamples(attempt.ID)
	if err != nil {
		return nil, err
	}
	rankings, err := c.repo.ListCandidateDownloadRankings(intentID)
	if err != nil {
		return nil, err
	}
	blacklists, err := c.repo.listActiveBlacklistHashes(intentID, now)
	if err != nil {
		return nil, err
	}
	plan := c.decide(attempt, health, samples, entries, rankings, blacklists, 0, target, now)
	return c.applyPlan(ctx, attempt, intent, plan, idempotencyKey)
}

// buildRankings scores every accepted reservoir candidate for one live attempt
// and returns rows by canonical hash, the current row, alternatives best first
// and all rows in reservoir order. The current row is scored even without
// reservoir provenance (manual magnet) but never persisted: it has no magnet to
// return to. Pure.
func (c *DownloadRankingController) buildRankings(
	attempt *DownloadAttempt,
	entries []*CandidateReservoirEntry,
	samples []*AttemptObservation,
	rankings []*CandidateDownloadRanking,
	now time.Time,
) (map[string]*CandidateDownloadRanking, *CandidateDownloadRanking, []*CandidateDownloadRanking, []*CandidateDownloadRanking) {
	rankByHash := make(map[string]*CandidateDownloadRanking, len(rankings))
	for _, r := range rankings {
		if r != nil {
			rankByHash[canonicalOrLegacyHash(r.CanonicalHash)] = r
		}
	}
	maxSearch := 0.0
	for _, e := range entries {
		if e != nil && e.Accepted && e.Score > maxSearch {
			maxSearch = e.Score
		}
	}
	currentHash := canonicalOrLegacyHash(attempt.InfoHash)
	var current *CandidateDownloadRanking
	var alternatives []*CandidateDownloadRanking
	all := make([]*CandidateDownloadRanking, 0, len(entries))
	for _, e := range entries {
		if e == nil || !e.Accepted {
			continue
		}
		hash := canonicalOrLegacyHash(e.InfoHash)
		previous := rankByHash[hash]
		var row *CandidateDownloadRanking
		switch {
		case hash == currentHash:
			row, _ = ScoreCandidateDownload(c.policy, e, samples, previous, maxSearch, now)
			row.Disposition = CandidateCurrent
			row.LastAttemptID = attempt.ID
			row.TrialCount = previousTrialCount(previous)
			row.ReturnCount = previousReturnCount(previous)
			current = row
		case previous != nil && previous.LastAttemptID != 0:
			row = scoreRetainedEvidence(c.policy, previous, now)
		default:
			row, _ = ScoreCandidateDownload(c.policy, e, nil, previous, maxSearch, now)
			// Persisted eligibility survives a re-score: hard-excluded or cooling
			// candidates are never silently re-admitted.
			if previous != nil && (previous.Disposition == CandidateHardExcluded || previous.Disposition == CandidateCooling) {
				row.Disposition = previous.Disposition
				row.ConditionReason = previous.ConditionReason
			} else {
				row.Disposition = CandidateUnobserved
			}
		}
		row.CreatedAt = firstSeen(previous, now)
		row.UpdatedAt = now
		rankByHash[hash] = row
		all = append(all, row)
		if hash != currentHash {
			alternatives = append(alternatives, row)
		}
	}
	if current == nil {
		synthetic := &CandidateReservoirEntry{IntentID: attempt.IntentID, InfoHash: attempt.InfoHash}
		row, _ := ScoreCandidateDownload(c.policy, synthetic, samples, nil, 0, now)
		row.Disposition = CandidateCurrent
		row.LastAttemptID = attempt.ID
		current = row
	}
	sort.Slice(alternatives, func(i, j int) bool {
		if alternatives[i].DownloadScore != alternatives[j].DownloadScore {
			return alternatives[i].DownloadScore > alternatives[j].DownloadScore
		}
		// Non-positive search scores all normalize to a zero prior; the raw
		// score keeps the search order among them.
		if alternatives[i].SearchScore != alternatives[j].SearchScore {
			return alternatives[i].SearchScore > alternatives[j].SearchScore
		}
		return alternatives[i].CanonicalHash < alternatives[j].CanonicalHash
	})
	return rankByHash, current, alternatives, all
}

// ForceTrialNext switches to the top eligible alternative regardless of margin,
// churn budget or dwell. The trial stays reversible: partial data is paused,
// never deleted.
func (c *DownloadRankingController) ForceTrialNext(ctx context.Context, intentID int64, idempotencyKey string) (*CandidateSwitchDecision, error) {
	now := c.clock.Now()
	if idempotencyKey != "" {
		if d, err := c.repo.GetCandidateSwitchDecision(idempotencyKey); err == nil {
			return d, nil
		} else if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	intent, err := c.repo.GetIntent(intentID)
	if err != nil {
		return nil, err
	}
	if intent.State != IntentAttempting && intent.State != IntentWanted {
		return nil, &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intentID, Message: "intent is not attempting"}
	}
	attempts, err := c.repo.ListAttemptsByIntent(intentID)
	if err != nil {
		return nil, err
	}
	var attempt *DownloadAttempt
	for _, a := range attempts {
		if !IsTerminal(a.State.State()) {
			attempt = a
			break
		}
	}
	if attempt == nil {
		return nil, &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: intentID, Message: "no live attempt to switch from"}
	}
	entries, err := c.repo.ListReservoirByIntent(intentID)
	if err != nil {
		return nil, err
	}
	samples, err := c.repo.ListAttemptHealthSamples(attempt.ID)
	if err != nil {
		return nil, err
	}
	rankings, err := c.repo.ListCandidateDownloadRankings(intentID)
	if err != nil {
		return nil, err
	}
	blacklists, err := c.repo.listActiveBlacklistHashes(intentID, now)
	if err != nil {
		return nil, err
	}
	_, _, alternatives, _ := c.buildRankings(attempt, entries, samples, rankings, now)
	var best *CandidateDownloadRanking
	for _, alt := range alternatives {
		if _, blocked := blacklists[alt.CanonicalHash]; blocked {
			continue
		}
		if alt.Disposition == CandidateHardExcluded {
			continue
		}
		if alt.Disposition == CandidateCooling && !alt.CooldownUntil.IsZero() && now.Before(alt.CooldownUntil) {
			continue
		}
		best = alt
		break
	}
	if best == nil {
		return nil, &CommandError{Kind: ErrKindConflict, EntityType: EntityCandidate, EntityID: intentID, Message: "no other viable release to try"}
	}
	plan := c.decide(attempt, nil, samples, entries, rankings, blacklists, 0, entryByHash(entries, best.CanonicalHash), now)
	return c.applyPlan(ctx, attempt, intent, plan, idempotencyKey)
}

// rankingPlan is the deterministic outcome of one decision pass. It carries
// the full scoring snapshot plus the chosen action.
type rankingPlan struct {
	kind      SwitchDecisionKind
	reason    string
	toEntry   *CandidateReservoirEntry
	fromScore float64
	toScore   float64
	margin    float64
	current   *CandidateDownloadRanking
	winner    *CandidateDownloadRanking
	rankings  []*CandidateDownloadRanking
	refresh   bool
}

// decide computes the deterministic decision. It is restart-safe: every input
// is persisted state, and the decision is applied atomically by the engine.
func (c *DownloadRankingController) decide(
	attempt *DownloadAttempt,
	health *AttemptHealth,
	samples []*AttemptObservation,
	entries []*CandidateReservoirEntry,
	rankings []*CandidateDownloadRanking,
	blacklists map[string]struct{},
	switches int,
	force *CandidateReservoirEntry,
	now time.Time,
) *rankingPlan {
	plan := &rankingPlan{kind: SwitchKeep, reason: "healthy"}
	var rankByHash map[string]*CandidateDownloadRanking
	var alternatives []*CandidateDownloadRanking
	rankByHash, plan.current, alternatives, plan.rankings = c.buildRankings(attempt, entries, samples, rankings, now)

	// Operator-forced trial bypasses margin, churn budget, and dwell.
	if force != nil {
		plan.kind = SwitchTrial
		plan.reason = "manual_force"
		plan.toEntry = force
		plan.winner = rankByHash[canonicalOrLegacyHash(force.InfoHash)]
		if plan.winner == nil {
			plan.winner = plan.current
		}
		plan.toScore = plan.winner.DownloadScore
		plan.fromScore = plan.current.DownloadScore
		plan.margin = plan.toScore - plan.fromScore
		return plan
	}

	if health == nil || health.State != "failed" {
		return plan
	}
	plan.reason = "health_failed"

	// Churn budget: bounded switches per window; beyond it, keep and refresh.
	if switches >= c.policy.MaxSwitchAttempts {
		plan.kind = SwitchKeep
		plan.reason = "switch_budget_exhausted"
		plan.refresh = true
		return plan
	}

	// Eligible alternatives: not hard-excluded, not blacklisted, not cooling.
	var eligible []*CandidateDownloadRanking
	for _, alt := range alternatives {
		if _, blocked := blacklists[alt.CanonicalHash]; blocked {
			continue
		}
		if alt.Disposition == CandidateHardExcluded {
			continue
		}
		if alt.Disposition == CandidateCooling && !alt.CooldownUntil.IsZero() && now.Before(alt.CooldownUntil) {
			continue
		}
		eligible = append(eligible, alt)
	}
	if len(eligible) == 0 {
		plan.kind = SwitchNoAlternative
		plan.reason = "no_alternative"
		plan.refresh = true
		return plan
	}
	best := eligible[0]

	// Dwell: minimum time on the current torrent before a health switch.
	if dwell := now.Sub(healthClockOrigin(health)); dwell < c.policy.SwitchDwell {
		plan.kind = SwitchKeep
		plan.reason = "switch_dwell_not_met"
		plan.refresh = true
		return plan
	}

	// Hard-cap forced trial: predicted ETA beyond the hard cap makes the
	// current torrent unacceptable; explore the best eligible alternative.
	if plan.current.PredictedRemainingSeconds > 0 && time.Duration(plan.current.PredictedRemainingSeconds)*time.Second > c.policy.HardETACap {
		plan.kind = SwitchTrial
		plan.reason = "hard_cap_exceeded"
		plan.toEntry = entryByHash(entries, best.CanonicalHash)
		plan.winner = best
		plan.toScore = best.DownloadScore
		plan.fromScore = plan.current.DownloadScore
		plan.margin = best.DownloadScore - plan.current.DownloadScore
		return plan
	}

	// Return to a superior parked predecessor (the torrent we switched away
	// from) when it is materially better again.
	if parked := c.parkedPredecessor(attempt, entries, rankByHash, blacklists); parked != nil &&
		parked.DownloadScore-plan.current.DownloadScore >= c.policy.SwitchMargin {
		plan.kind = SwitchReturn
		plan.reason = "return_to_superior_predecessor"
		plan.toEntry = entryByHash(entries, parked.CanonicalHash)
		plan.winner = parked
		plan.toScore = parked.DownloadScore
		plan.fromScore = plan.current.DownloadScore
		plan.margin = parked.DownloadScore - plan.current.DownloadScore
		return plan
	}

	// Normal trial: the best eligible alternative beats the current by margin.
	if best.DownloadScore-plan.current.DownloadScore >= c.policy.SwitchMargin {
		plan.kind = SwitchTrial
		plan.reason = "superior_alternative"
		plan.toEntry = entryByHash(entries, best.CanonicalHash)
		plan.winner = best
		plan.toScore = best.DownloadScore
		plan.fromScore = plan.current.DownloadScore
		plan.margin = best.DownloadScore - plan.current.DownloadScore
		return plan
	}

	// A failed current torrent's unknown score components (no ETA, unknown
	// availability) must not let it tie an untried candidate: any viable
	// untried alternative beats it without a margin.
	for _, alt := range eligible {
		if alt.Disposition != CandidateUnobserved {
			continue
		}
		plan.kind = SwitchTrial
		plan.reason = "current_failed"
		plan.toEntry = entryByHash(entries, alt.CanonicalHash)
		plan.winner = alt
		plan.toScore = alt.DownloadScore
		plan.fromScore = plan.current.DownloadScore
		plan.margin = alt.DownloadScore - plan.current.DownloadScore
		return plan
	}

	// Keep the current torrent while re-searching for a materially better
	// alternative.
	plan.kind = SwitchKeep
	plan.reason = "no_superior_alternative"
	plan.refresh = true
	return plan
}

// parkedPredecessor returns the ranking row of the torrent this attempt
// switched away from, when that predecessor is still a viable reservoir
// candidate. It is the reversible-replacement return path.
func (c *DownloadRankingController) parkedPredecessor(attempt *DownloadAttempt, entries []*CandidateReservoirEntry, rankByHash map[string]*CandidateDownloadRanking, blacklists map[string]struct{}) *CandidateDownloadRanking {
	decisions, err := c.repo.ListCandidateSwitchDecisions(attempt.IntentID)
	if err != nil {
		return nil
	}
	for _, d := range decisions {
		if d.ToAttemptID != attempt.ID || d.FromHash == "" {
			continue
		}
		fromHash := canonicalOrLegacyHash(d.FromHash)
		if _, blocked := blacklists[fromHash]; blocked {
			return nil
		}
		if row, ok := rankByHash[fromHash]; ok && row.Disposition != CandidateHardExcluded {
			return row
		}
		return nil
	}
	return nil
}

// scoreRetainedEvidence scores a candidate from the aggregates retained in its
// ranking row (cooling or formerly current) with the live formula. The
// active-sample fraction is not retained, so progress uses only recency.
func scoreRetainedEvidence(policy HealthPolicy, row *CandidateDownloadRanking, now time.Time) *CandidateDownloadRanking {
	out := *row
	searchPrior := row.NormalizedSearchPrior
	completion := 10.0
	if row.PredictedRemainingSeconds > 0 {
		completion = completionScore(time.Duration(row.PredictedRemainingSeconds)*time.Second, true, policy)
	}
	recency := 0.0
	if !row.LastProgressAt.IsZero() {
		age := now.Sub(row.LastProgressAt)
		if age < 0 {
			age = 0
		}
		if age < policy.NoProgressWindow {
			recency = 1 - float64(age)/float64(policy.NoProgressWindow)
		}
	}
	progress := 15 * (0.4 * clamp01(recency))
	swarm := connectedSwarmScore(row.ConnectedSources)
	availScore := availabilityScore(row.Availability)
	cooldown := cooldownPenalty(row, policy, now)
	total := searchPrior + completion + progress + swarm + availScore - cooldown
	total = clamp(total, 0, 100)
	payload, _ := json.Marshal(scoreEvidencePayload{
		SearchPrior:         round2(searchPrior),
		CompletionScore:     round2(completion),
		ProgressScore:       round2(progress),
		ProgressRecency:     round2(recency),
		ConnectedSwarmScore: round2(swarm),
		ConnectedSources:    row.ConnectedSources,
		AvailabilityScore:   round2(availScore),
		Availability:        row.Availability,
		CooldownPenalty:     round2(cooldown),
		PredictedSeconds:    float64(row.PredictedRemainingSeconds),
		PredictedUnknown:    row.PredictedRemainingSeconds <= 0,
		RollingSpeedBPS:     float64(row.ObservedRollingSpeedBytesPerSecond),
		LastProgressAt:      row.LastProgressAt,
	})
	out.DownloadScore = round2(total)
	out.Evidence = payload
	out.UpdatedAt = now
	return &out
}

func (c *DownloadRankingController) applyPlan(ctx context.Context, attempt *DownloadAttempt, intent *Intent, plan *rankingPlan, idempotencyKey string) (*CandidateSwitchDecision, error) {
	evidence := []byte("{}")
	if plan.winner != nil && len(plan.winner.Evidence) > 0 {
		evidence = plan.winner.Evidence
	} else if plan.current != nil && len(plan.current.Evidence) > 0 {
		evidence = plan.current.Evidence
	}
	cmd := &DownloadRankingDecisionCommand{
		IntentID: intent.ID, SourceAttemptID: attempt.ID, IdempotencyKey: idempotencyKey,
		DecisionKind: plan.kind, Reason: plan.reason,
		FromScore: plan.fromScore, ToScore: plan.toScore, Margin: plan.margin,
		ToEntry: plan.toEntry, CurrentRow: plan.current, WinnerRow: plan.winner,
		Rankings: plan.rankings, Evidence: evidence,
		PolicyVersion: c.policy.Version, Cooldown: c.policy.SwitchCooldown, Actor: ActorSystem,
	}
	return c.engine.ApplyDownloadRankingDecision(cmd)
}

func entryByHash(entries []*CandidateReservoirEntry, hash string) *CandidateReservoirEntry {
	hash = canonicalOrLegacyHash(hash)
	for _, e := range entries {
		if e != nil && canonicalOrLegacyHash(e.InfoHash) == hash {
			return e
		}
	}
	return nil
}

func previousTrialCount(previous *CandidateDownloadRanking) int {
	if previous == nil {
		return 0
	}
	return previous.TrialCount
}

func previousReturnCount(previous *CandidateDownloadRanking) int {
	if previous == nil {
		return 0
	}
	return previous.ReturnCount
}

func firstSeen(previous *CandidateDownloadRanking, now time.Time) time.Time {
	if previous != nil && !previous.CreatedAt.IsZero() {
		return previous.CreatedAt
	}
	return now
}

// DownloadRankingDecisionCommand is the engine command that atomically applies
// one ranking decision: it persists the full ranking snapshot, records the
// idempotent decision, and for trial/return supersedes the current attempt and
// creates the successor.
type DownloadRankingDecisionCommand struct {
	IntentID        int64
	SourceAttemptID int64
	IdempotencyKey  string
	DecisionKind    SwitchDecisionKind
	Reason          string
	FromScore       float64
	ToScore         float64
	Margin          float64
	ToEntry         *CandidateReservoirEntry
	CurrentRow      *CandidateDownloadRanking
	WinnerRow       *CandidateDownloadRanking
	Rankings        []*CandidateDownloadRanking
	Evidence        []byte
	PolicyVersion   int
	Cooldown        time.Duration
	Actor           Actor
}

// ApplyDownloadRankingDecision applies one ranking decision inside a single
// transaction. It is idempotent by key and refuses to supersede an attempt
// that is no longer the sole live attempt.
func (e *Engine) ApplyDownloadRankingDecision(cmd *DownloadRankingDecisionCommand) (*CandidateSwitchDecision, error) {
	if cmd == nil || cmd.IntentID <= 0 || cmd.SourceAttemptID <= 0 {
		return nil, fmt.Errorf("apply download ranking decision: command is required")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Now()
	if cmd.IdempotencyKey == "" {
		cmd.IdempotencyKey = fmt.Sprintf("ranking:%d:%d:%s:%d", cmd.IntentID, cmd.SourceAttemptID, cmd.DecisionKind, now.UnixNano())
	}
	var decision *CandidateSwitchDecision
	err := e.repo.WithTx(func(tx *Repository) error {
		if existing, err := tx.GetCandidateSwitchDecision(cmd.IdempotencyKey); err == nil {
			decision = existing
			return nil
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		intent, err := tx.GetIntent(cmd.IntentID)
		if err != nil {
			return err
		}
		if intent.State != IntentAttempting && intent.State != IntentWanted {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: cmd.IntentID, Message: "intent is not attempting"}
		}
		attempt, err := tx.GetAttempt(cmd.SourceAttemptID)
		if err != nil {
			return err
		}
		if attempt.IntentID != cmd.IntentID {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: cmd.SourceAttemptID, Message: "source attempt does not belong to intent"}
		}
		if IsTerminal(attempt.State.State()) {
			return ErrAttemptTerminal
		}
		if attempt.State != AttemptPending && attempt.State != AttemptQueued && attempt.State != AttemptActive {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: cmd.SourceAttemptID, Message: "attempt is not in a switchable state"}
		}
		if count, err := tx.CountNonTerminalAttempts(cmd.IntentID); err != nil {
			return err
		} else if count != 1 {
			return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: cmd.SourceAttemptID, Message: "intent has no single live attempt"}
		}

		decision = &CandidateSwitchDecision{
			IntentID: cmd.IntentID, FromAttemptID: cmd.SourceAttemptID,
			FromHash: attempt.InfoHash, DecisionKind: cmd.DecisionKind,
			FromScore: cmd.FromScore, ToScore: cmd.ToScore, Margin: cmd.Margin,
			Reason: cmd.Reason, Evidence: cmd.Evidence,
			PolicyVersion: cmd.PolicyVersion, IdempotencyKey: cmd.IdempotencyKey, CreatedAt: now,
		}

		// Trial/return: supersede the current attempt and create the successor
		// before persisting the ranking snapshot so the winner row can record
		// its successor attempt id.
		if cmd.DecisionKind == SwitchTrial || cmd.DecisionKind == SwitchReturn {
			if cmd.ToEntry == nil || cmd.ToEntry.IntentID != cmd.IntentID || !cmd.ToEntry.Accepted {
				return &CommandError{Kind: ErrKindConflict, EntityType: EntityCandidate, EntityID: cmd.IntentID, Message: "switch target candidate is required"}
			}
			targetHash := canonicalOrLegacyHash(cmd.ToEntry.InfoHash)
			if targetHash == canonicalOrLegacyHash(attempt.InfoHash) {
				return &CommandError{Kind: ErrKindConflict, EntityType: EntityCandidate, EntityID: cmd.IntentID, Message: "switch target is the current torrent"}
			}
			if blocked, err := tx.IsHashBlacklisted(cmd.IntentID, targetHash, now); err != nil {
				return err
			} else if blocked {
				return &CommandError{Kind: ErrKindConflict, EntityType: EntityCandidate, EntityID: cmd.IntentID, Message: "switch target is hard-excluded"}
			}
			if intent.State == IntentWanted {
				if ok, err := tx.CompareAndSwapIntentState(cmd.IntentID, string(IntentWanted), string(IntentAttempting), ReasonCandidateSelected, intent.PolicyVersion+1, now); err != nil {
					return err
				} else if !ok {
					return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: cmd.IntentID, Message: "intent changed concurrently"}
				}
			}
			if ok, err := tx.CompareAndSwapAttemptState(cmd.SourceAttemptID, string(attempt.State), string(AttemptSuperseded), ReasonAttemptSuperseded, attempt.PolicyVersion+1); err != nil {
				return err
			} else if !ok {
				return &CommandError{Kind: ErrKindConflict, EntityType: EntityAttempt, EntityID: cmd.SourceAttemptID, Message: "attempt changed concurrently"}
			}
			if err := tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: cmd.SourceAttemptID, FromState: string(attempt.State), ToState: string(AttemptSuperseded), Reason: ReasonAttemptSuperseded, Actor: cmd.Actor, IdempotencyKey: cmd.IdempotencyKey + ":supersede", CreatedAt: now}); err != nil {
				return err
			}
			magnet, err := replacementMagnet(tx, cmd.ToEntry)
			if err != nil {
				return err
			}
			number, err := tx.NextAttemptNumber(cmd.IntentID)
			if err != nil {
				return err
			}
			// Reservoir entries do not persist the quality-profile snapshot:
			// inherit it from the switched-away attempt, else use the intent's.
			selectedProfileID, selectedProfileVersion := attempt.SelectedProfileID, attempt.SelectedProfileVersion
			if selectedProfileID == 0 {
				selectedProfileID = intent.QualityProfileID
			}
			if selectedProfileVersion == 0 {
				selectedProfileVersion = intent.PolicyVersion
			}
			successor := &DownloadAttempt{
				IntentID: cmd.IntentID, CandidateID: cmd.ToEntry.SourceCandidateID, AttemptNumber: number,
				InfoHash: targetHash, State: AttemptPending, Reason: ReasonCandidateSelected,
				PolicyVersion: cmd.ToEntry.PolicyVersion, SelectedProfileID: selectedProfileID,
				SelectedProfileVersion: selectedProfileVersion, SelectedMagnet: magnet,
			}
			if err := tx.CreateAttempt(successor); err != nil {
				return err
			}
			if err := tx.AppendTransition(&Transition{EntityType: EntityAttempt, EntityID: successor.ID, FromState: "", ToState: string(AttemptPending), Reason: ReasonAttemptCreated, Actor: cmd.Actor, IdempotencyKey: cmd.IdempotencyKey + ":create", CreatedAt: now}); err != nil {
				return err
			}
			decision.ToAttemptID = successor.ID
			decision.ToHash = targetHash
			if cmd.WinnerRow != nil {
				cmd.WinnerRow.Disposition = CandidateCurrent
				cmd.WinnerRow.LastAttemptID = successor.ID
				cmd.WinnerRow.CooldownUntil = time.Time{}
				cmd.WinnerRow.ConditionReason = ""
				if cmd.DecisionKind == SwitchTrial {
					cmd.WinnerRow.TrialCount++
				} else {
					cmd.WinnerRow.ReturnCount++
				}
			}
			if cmd.CurrentRow != nil {
				cmd.CurrentRow.Disposition = CandidateCooling
				cmd.CurrentRow.CooldownUntil = now.Add(cmd.Cooldown)
				cmd.CurrentRow.ConditionReason = cmd.Reason
			}
		}
		for _, row := range cmd.Rankings {
			if row == nil {
				continue
			}
			row.IntentID = cmd.IntentID
			if err := tx.UpsertCandidateDownloadRanking(row); err != nil {
				return err
			}
		}
		if err := tx.RecordCandidateSwitchDecision(decision); err != nil {
			if isDuplicate(err) {
				if existing, getErr := tx.GetCandidateSwitchDecision(cmd.IdempotencyKey); getErr == nil {
					decision = existing
					return nil
				}
			}
			return err
		}
		return nil
	})
	if err != nil {
		return nil, asCommandError(err, EntityAttempt, cmd.SourceAttemptID)
	}
	if decision != nil && decision.ToAttemptID != 0 {
		if successor, getErr := e.repo.GetAttempt(decision.ToAttemptID); getErr == nil {
			e.publish(EventAttemptCreated, successor)
		}
	}
	if intent, getErr := e.repo.GetIntent(cmd.IntentID); getErr == nil {
		e.publish(EventIntentTransitioned, intent)
	}
	return decision, nil
}
