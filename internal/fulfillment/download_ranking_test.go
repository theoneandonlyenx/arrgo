package fulfillment

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

const (
	rankingHashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	rankingHashB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	rankingHashC = "cccccccccccccccccccccccccccccccccccccccc"
)

func seedRankingFixture(t *testing.T) (*Repository, *Engine, *fakeClock, *DownloadRankingController) {
	t.Helper()
	repo, engine, clock, _ := newEngineFixture(t)
	ctrl, err := NewDownloadRankingController(repo, engine, clock, shortHealthPolicy())
	if err != nil {
		t.Fatal(err)
	}
	return repo, engine, clock, ctrl
}

func seedLiveAttempt(t *testing.T, engine *Engine, key, hash string) (*Intent, *DownloadAttempt) {
	t.Helper()
	intent := mustCreateIntentCmd(t, engine, key)
	if _, _, err := engine.ApplyIntentTransition(TransitionCommand{EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered, Actor: ActorSystem}); err != nil {
		t.Fatalf("intent to searching: %v", err)
	}
	attempt, err := engine.CreateAttempt(CreateAttemptCommand{
		IntentID: intent.ID, InfoHash: hash, SavePath: "/media/movies",
		IntentReason: ReasonCandidateSelected, Actor: ActorSystem,
	})
	if err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	if _, _, err := engine.ApplyAttemptTransition(TransitionCommand{EntityID: attempt.ID, To: AttemptQueued.State(), Reason: ReasonAttemptAddSucceeded, Actor: ActorSystem}); err != nil {
		t.Fatalf("queue attempt: %v", err)
	}
	attempt, err = engine.repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	return intent, attempt
}

func seedReservoirEntry(t *testing.T, repo *Repository, intentID int64, hash string, score float64) *CandidateReservoirEntry {
	t.Helper()
	entry := &CandidateReservoirEntry{
		IntentID: intentID, InfoHash: hash, Accepted: true, Score: score,
		Raw:            string(mustJSON(t, []indexer.Torrent{{Magnet: "magnet:?xt=urn:btih:" + hash}})),
		PolicyEvidence: []byte(`{}`), FirstSeenAt: testClock, LastSeenAt: testClock,
	}
	if err := repo.UpsertReservoirEntry(entry); err != nil {
		t.Fatal(err)
	}
	return entry
}

// etaSamples builds two in-window observations one minute apart whose rolling
// throughput predicts the given remaining ETA for amountLeft bytes.
func etaSamples(amountLeft int64, eta time.Duration) []downloader.Torrent {
	rate := float64(amountLeft) / eta.Seconds()
	decrease := int64(rate * 60)
	return []downloader.Torrent{
		{State: downloader.StateDownloading, AmountLeft: amountLeft, ConnectedPeers: 0, Availability: 1},
		{State: downloader.StateDownloading, AmountLeft: amountLeft - decrease, ConnectedPeers: 0, Availability: 1},
	}
}

func seedFailedHealth(t *testing.T, repo *Repository, clock *fakeClock, attemptID int64, samples []downloader.Torrent) {
	t.Helper()
	now := clock.Now()
	for i, torrent := range samples {
		at := now.Add(-time.Duration(len(samples)-i) * time.Minute)
		obs := &AttemptObservation{AttemptID: attemptID, Status: ObservationPresent, Torrent: torrent, ObservedAt: at}
		health := &AttemptHealth{
			AttemptID: attemptID, State: "failed", Reason: "test", PolicyVersion: shortHealthPolicy().Version,
			ObservedAt: at, DecidedAt: at, NextEvaluationAt: at.Add(time.Minute),
			GraceOriginAt: now.Add(-10 * time.Minute), Evidence: []byte(`{}`),
		}
		if _, err := repo.RecordAttemptHealth(obs, health, AttemptHealthSampleLimit); err != nil {
			t.Fatalf("record health %d: %v", i, err)
		}
	}
}

func TestDownloadRankingHealthyKeepsCurrent(t *testing.T) {
	repo, engine, _, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:rank-keep", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 100)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 90)

	decision, err := ctrl.Evaluate(context.Background(), attempt.ID, "keep-1")
	if err != nil {
		t.Fatal(err)
	}
	if decision.DecisionKind != SwitchKeep {
		t.Fatalf("kind=%s want keep", decision.DecisionKind)
	}
	if decision.Reason != "healthy" {
		t.Fatalf("reason=%s want healthy", decision.Reason)
	}
	if decision.ToAttemptID != 0 {
		t.Fatalf("healthy keep must not create a successor, got attempt %d", decision.ToAttemptID)
	}
}

func TestDownloadRankingSuperiorAlternativeTrials(t *testing.T) {
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:rank-trial", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 5)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 100)
	seedFailedHealth(t, repo, clock, attempt.ID, etaSamples(10*1024*1024*1024, 5*time.Hour))

	decision, err := ctrl.Evaluate(context.Background(), attempt.ID, "trial-1")
	if err != nil {
		t.Fatal(err)
	}
	if decision.DecisionKind != SwitchTrial {
		t.Fatalf("kind=%s want trial", decision.DecisionKind)
	}
	if decision.Reason != "superior_alternative" {
		t.Fatalf("reason=%s want superior_alternative", decision.Reason)
	}
	if decision.ToHash != rankingHashB {
		t.Fatalf("to_hash=%s want %s", decision.ToHash, rankingHashB)
	}
	if decision.ToAttemptID == 0 {
		t.Fatal("trial must create a successor attempt")
	}
	if decision.Margin < shortHealthPolicy().SwitchMargin {
		t.Fatalf("margin=%v below switch margin", decision.Margin)
	}
	current, err := repo.GetCandidateDownloadRanking(intent.ID, rankingHashA)
	if err != nil {
		t.Fatal(err)
	}
	if current.Disposition != CandidateCooling {
		t.Fatalf("demoted disposition=%s want cooling", current.Disposition)
	}
	if current.CooldownUntil.IsZero() {
		t.Fatal("demoted candidate must carry a cooldown window")
	}
	winner, err := repo.GetCandidateDownloadRanking(intent.ID, rankingHashB)
	if err != nil {
		t.Fatal(err)
	}
	if winner.Disposition != CandidateCurrent {
		t.Fatalf("winner disposition=%s want current", winner.Disposition)
	}
	if winner.LastAttemptID != decision.ToAttemptID {
		t.Fatalf("winner last_attempt=%d want successor %d", winner.LastAttemptID, decision.ToAttemptID)
	}
}

func TestDownloadRankingNoSuperiorAlternativeKeeps(t *testing.T) {
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:rank-keep2", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 10)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 40)
	// B was tried before and its cooldown expired: it is eligible again, but
	// only a material margin justifies returning to it.
	if err := repo.UpsertCandidateDownloadRanking(&CandidateDownloadRanking{
		IntentID: intent.ID, CanonicalHash: rankingHashB, SearchScore: 40, NormalizedSearchPrior: 30,
		DownloadScore: 30, ScorePolicyVersion: shortHealthPolicy().Version, Evidence: []byte(`{}`),
		Disposition: CandidateCooling, CooldownUntil: clock.Now().Add(-time.Minute),
		LastAttemptID: attempt.ID - 1, CreatedAt: clock.Now(), UpdatedAt: clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	seedFailedHealth(t, repo, clock, attempt.ID, etaSamples(10*1024*1024*1024, 5*time.Hour))

	decision, err := ctrl.Evaluate(context.Background(), attempt.ID, "keep-2")
	if err != nil {
		t.Fatal(err)
	}
	// Re-evaluating to the same keep records nothing new.
	for _, key := range []string{"keep-2b", "keep-2c"} {
		again, err := ctrl.Evaluate(context.Background(), attempt.ID, key)
		if err != nil || again.IdempotencyKey != "keep-2" {
			t.Fatalf("repeat keep = %+v, %v; want the recorded keep-2 decision", again, err)
		}
	}
	if decisions, err := repo.ListCandidateSwitchDecisions(intent.ID); err != nil || len(decisions) != 1 {
		t.Fatalf("decisions = %d, %v; want 1", len(decisions), err)
	}
	if decision.DecisionKind != SwitchKeep {
		t.Fatalf("kind=%s want keep", decision.DecisionKind)
	}
	if decision.Reason != "no_superior_alternative" {
		t.Fatalf("reason=%s want no_superior_alternative", decision.Reason)
	}
	if decision.ToAttemptID != 0 {
		t.Fatalf("must not switch, got successor %d", decision.ToAttemptID)
	}
}

func TestDownloadRankingHardCapForcesTrialWithoutMargin(t *testing.T) {
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:rank-hardcap", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 10)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 40)
	seedFailedHealth(t, repo, clock, attempt.ID, etaSamples(10*1024*1024*1024, 8*time.Hour))

	decision, err := ctrl.Evaluate(context.Background(), attempt.ID, "hardcap-1")
	if err != nil {
		t.Fatal(err)
	}
	if decision.DecisionKind != SwitchTrial {
		t.Fatalf("kind=%s want trial", decision.DecisionKind)
	}
	if decision.Reason != "hard_cap_exceeded" {
		t.Fatalf("reason=%s want hard_cap_exceeded", decision.Reason)
	}
	if decision.ToHash != rankingHashB {
		t.Fatalf("to_hash=%s want %s", decision.ToHash, rankingHashB)
	}
}

func TestDownloadRankingNoAlternativeKeepsAndRefreshes(t *testing.T) {
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:rank-noalt", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 10)
	seedFailedHealth(t, repo, clock, attempt.ID, etaSamples(10*1024*1024*1024, 8*time.Hour))

	decision, err := ctrl.Evaluate(context.Background(), attempt.ID, "noalt-1")
	if err != nil {
		t.Fatal(err)
	}
	if decision.DecisionKind != SwitchNoAlternative {
		t.Fatalf("kind=%s want no_alternative", decision.DecisionKind)
	}
	if decision.Reason != "no_alternative" {
		t.Fatalf("reason=%s want no_alternative", decision.Reason)
	}
}

func TestDownloadRankingCoolingCandidateExcluded(t *testing.T) {
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:rank-cooling", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 10)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 100)
	seedReservoirEntry(t, repo, intent.ID, rankingHashC, 40)
	if err := repo.UpsertCandidateDownloadRanking(&CandidateDownloadRanking{
		IntentID: intent.ID, CanonicalHash: rankingHashB, SearchScore: 100, NormalizedSearchPrior: 30,
		DownloadScore: 45, ScorePolicyVersion: shortHealthPolicy().Version, Evidence: []byte(`{}`),
		Disposition: CandidateCooling, CooldownUntil: clock.Now().Add(30 * time.Minute),
		LastAttemptID: attempt.ID, CreatedAt: clock.Now(), UpdatedAt: clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	seedFailedHealth(t, repo, clock, attempt.ID, etaSamples(10*1024*1024*1024, 5*time.Hour))

	decision, err := ctrl.Evaluate(context.Background(), attempt.ID, "cooling-1")
	if err != nil {
		t.Fatal(err)
	}
	if decision.ToHash != rankingHashC {
		t.Fatalf("to=%s (%s/%s), want the untried %s: cooling %s must not be selected", decision.ToHash, decision.DecisionKind, decision.Reason, rankingHashC, rankingHashB)
	}
}

func TestDownloadRankingSwitchBudgetExhaustedRefreshes(t *testing.T) {
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:rank-budget", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 10)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 100)
	seedFailedHealth(t, repo, clock, attempt.ID, etaSamples(10*1024*1024*1024, 8*time.Hour))
	for i := 0; i < shortHealthPolicy().MaxSwitchAttempts; i++ {
		if err := repo.RecordCandidateSwitchDecision(&CandidateSwitchDecision{
			IntentID: intent.ID, FromAttemptID: attempt.ID, DecisionKind: SwitchTrial,
			FromHash: rankingHashA, ToHash: rankingHashB, Reason: "test",
			Evidence: []byte(`{}`), PolicyVersion: shortHealthPolicy().Version,
			IdempotencyKey: "budget-" + string(rune('a'+i)), CreatedAt: clock.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}

	decision, err := ctrl.Evaluate(context.Background(), attempt.ID, "budget-1")
	if err != nil {
		t.Fatal(err)
	}
	if decision.DecisionKind != SwitchKeep {
		t.Fatalf("kind=%s want keep", decision.DecisionKind)
	}
	if decision.Reason != "switch_budget_exhausted" {
		t.Fatalf("reason=%s want switch_budget_exhausted", decision.Reason)
	}
}

func TestDownloadRankingReturnToSuperiorPredecessor(t *testing.T) {
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent := mustCreateIntentCmd(t, engine, "tmdb:rank-return")
	if _, _, err := engine.ApplyIntentTransition(TransitionCommand{EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered, Actor: ActorSystem}); err != nil {
		t.Fatal(err)
	}
	attempt1, err := engine.CreateAttempt(CreateAttemptCommand{
		IntentID: intent.ID, InfoHash: rankingHashA, SavePath: "/media/movies",
		IntentReason: ReasonCandidateSelected, Actor: ActorSystem,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.ApplyAttemptTransition(TransitionCommand{EntityID: attempt1.ID, To: AttemptQueued.State(), Reason: ReasonAttemptAddSucceeded, Actor: ActorSystem}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.ApplyAttemptTransition(TransitionCommand{EntityID: attempt1.ID, To: AttemptSuperseded.State(), Reason: ReasonAttemptSuperseded, Actor: ActorSystem}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.ApplyIntentTransition(TransitionCommand{EntityID: intent.ID, To: IntentWanted.State(), Reason: ReasonAttemptFailedMissing, Actor: ActorSystem}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.ApplyIntentTransition(TransitionCommand{EntityID: intent.ID, To: IntentSearching.State(), Reason: ReasonSearchTriggered, Actor: ActorSystem}); err != nil {
		t.Fatal(err)
	}
	attempt2, err := engine.CreateAttempt(CreateAttemptCommand{
		IntentID: intent.ID, InfoHash: rankingHashB, SavePath: "/media/movies",
		IntentReason: ReasonCandidateSelected, Actor: ActorSystem,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.ApplyAttemptTransition(TransitionCommand{EntityID: attempt2.ID, To: AttemptQueued.State(), Reason: ReasonAttemptAddSucceeded, Actor: ActorSystem}); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordCandidateSwitchDecision(&CandidateSwitchDecision{
		IntentID: intent.ID, FromAttemptID: attempt1.ID, ToAttemptID: attempt2.ID,
		FromHash: rankingHashA, ToHash: rankingHashB, DecisionKind: SwitchTrial,
		Reason: "test", Evidence: []byte(`{}`), PolicyVersion: shortHealthPolicy().Version,
		IdempotencyKey: "return-switch", CreatedAt: clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 100)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 10)
	if err := repo.UpsertCandidateDownloadRanking(&CandidateDownloadRanking{
		IntentID: intent.ID, CanonicalHash: rankingHashA, SearchScore: 100, NormalizedSearchPrior: 30,
		DownloadScore: 87, ScorePolicyVersion: shortHealthPolicy().Version, Evidence: []byte(`{}`),
		Disposition: CandidateCooling, CooldownUntil: clock.Now().Add(-time.Minute),
		LastAttemptID: attempt1.ID, PredictedRemainingSeconds: 30 * 60,
		ConnectedSources: 8, Availability: 1, LastProgressAt: clock.Now().Add(-time.Minute),
		CreatedAt: clock.Now(), UpdatedAt: clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	seedFailedHealth(t, repo, clock, attempt2.ID, etaSamples(10*1024*1024*1024, 4*time.Hour))

	decision, err := ctrl.Evaluate(context.Background(), attempt2.ID, "return-1")
	if err != nil {
		t.Fatal(err)
	}
	if decision.DecisionKind != SwitchReturn {
		t.Fatalf("kind=%s want return", decision.DecisionKind)
	}
	if decision.Reason != "return_to_superior_predecessor" {
		t.Fatalf("reason=%s want return_to_superior_predecessor", decision.Reason)
	}
	if decision.ToHash != rankingHashA {
		t.Fatalf("to_hash=%s want %s", decision.ToHash, rankingHashA)
	}
	if decision.ToAttemptID == 0 {
		t.Fatal("return must create a successor attempt")
	}
}

func TestDownloadRankingDecisionIdempotentByKey(t *testing.T) {
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:rank-idem", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 10)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 100)
	seedFailedHealth(t, repo, clock, attempt.ID, etaSamples(10*1024*1024*1024, 8*time.Hour))

	_, err := ctrl.Evaluate(context.Background(), attempt.ID, "idem-1")
	if err != nil {
		t.Fatal(err)
	}
	second, err := ctrl.Evaluate(context.Background(), attempt.ID, "idem-1")
	if err == nil || !strings.Contains(err.Error(), "activation is pending") {
		t.Fatalf("pending replay error = %v, want activation conflict", err)
	}
	_ = second
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	var live int
	for _, a := range attempts {
		if !IsTerminal(a.State.State()) {
			live++
		}
	}
	if live != 1 {
		t.Fatalf("replay must not create a second successor, got %d live attempts", live)
	}
}

func TestDownloadRankingForceTrialBypassesBudgetAndMargin(t *testing.T) {
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:rank-force", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 10)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 40)
	seedFailedHealth(t, repo, clock, attempt.ID, etaSamples(10*1024*1024*1024, 8*time.Hour))
	for i := 0; i < shortHealthPolicy().MaxSwitchAttempts; i++ {
		if err := repo.RecordCandidateSwitchDecision(&CandidateSwitchDecision{
			IntentID: intent.ID, FromAttemptID: attempt.ID, DecisionKind: SwitchTrial,
			FromHash: rankingHashA, ToHash: rankingHashB, Reason: "test",
			Evidence: []byte(`{}`), PolicyVersion: shortHealthPolicy().Version,
			IdempotencyKey: "force-budget-" + string(rune('a'+i)), CreatedAt: clock.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}

	decision, err := ctrl.ForceTrial(context.Background(), intent.ID, rankingHashB, "force-1")
	if err != nil {
		t.Fatal(err)
	}
	if decision.DecisionKind != SwitchTrial {
		t.Fatalf("kind=%s want trial", decision.DecisionKind)
	}
	if decision.Reason != "manual_force" {
		t.Fatalf("reason=%s want manual_force", decision.Reason)
	}
	if decision.ToHash != rankingHashB {
		t.Fatalf("to_hash=%s want %s", decision.ToHash, rankingHashB)
	}
}

func TestDownloadRankingBlacklistedAlternativeExcluded(t *testing.T) {
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:rank-black", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 10)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 100)
	seedReservoirEntry(t, repo, intent.ID, rankingHashC, 100)
	if err := repo.CreateReleaseBlacklist(&ReleaseBlacklist{
		IntentID: intent.ID, CanonicalHash: rankingHashB, OriginatingAttemptID: attempt.ID,
		ClassificationReason: "test", ExpiresAt: clock.Now().Add(time.Hour),
		Actor: ActorSystem, CreatedAt: clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	seedFailedHealth(t, repo, clock, attempt.ID, etaSamples(10*1024*1024*1024, 8*time.Hour))

	decision, err := ctrl.Evaluate(context.Background(), attempt.ID, "black-1")
	if err != nil {
		t.Fatal(err)
	}
	if decision.DecisionKind != SwitchTrial {
		t.Fatalf("kind=%s want trial", decision.DecisionKind)
	}
	if decision.ToHash != rankingHashC {
		t.Fatalf("to_hash=%s want %s (blacklisted %s excluded)", decision.ToHash, rankingHashC, rankingHashB)
	}
}

func TestDownloadRankingHardExcludedDispositionExcluded(t *testing.T) {
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:rank-hardexcl", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 10)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 100)
	seedReservoirEntry(t, repo, intent.ID, rankingHashC, 100)
	if err := repo.UpsertCandidateDownloadRanking(&CandidateDownloadRanking{
		IntentID: intent.ID, CanonicalHash: rankingHashB, SearchScore: 100, NormalizedSearchPrior: 30,
		DownloadScore: 45, ScorePolicyVersion: shortHealthPolicy().Version, Evidence: []byte(`{}`),
		Disposition: CandidateHardExcluded, ConditionReason: "test", LastAttemptID: attempt.ID,
		CreatedAt: clock.Now(), UpdatedAt: clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	seedFailedHealth(t, repo, clock, attempt.ID, etaSamples(10*1024*1024*1024, 5*time.Hour))

	decision, err := ctrl.Evaluate(context.Background(), attempt.ID, "hardexcl-1")
	if err != nil {
		t.Fatal(err)
	}
	if decision.DecisionKind != SwitchTrial {
		t.Fatalf("kind=%s want trial", decision.DecisionKind)
	}
	if decision.ToHash != rankingHashC {
		t.Fatalf("to_hash=%s want %s (hard-excluded %s excluded)", decision.ToHash, rankingHashC, rankingHashB)
	}
}

func TestDownloadRankingRefusesTerminalSource(t *testing.T) {
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:rank-terminal", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 5)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 100)
	seedFailedHealth(t, repo, clock, attempt.ID, etaSamples(10*1024*1024*1024, 5*time.Hour))
	if _, _, err := engine.ApplyAttemptTransition(TransitionCommand{EntityID: attempt.ID, To: AttemptCancelled.State(), Reason: ReasonAttemptCancelledUser, Actor: ActorSystem}); err != nil {
		t.Fatal(err)
	}

	_, err := ctrl.Evaluate(context.Background(), attempt.ID, "terminal-2")
	if err == nil {
		t.Fatal("evaluating a terminal source attempt must be refused")
	}
}

func TestDownloadRankingForceTrialRefusesBlacklisted(t *testing.T) {
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:rank-forceblack", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 10)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 100)
	if err := repo.CreateReleaseBlacklist(&ReleaseBlacklist{
		IntentID: intent.ID, CanonicalHash: rankingHashB, OriginatingAttemptID: attempt.ID,
		ClassificationReason: "test", ExpiresAt: clock.Now().Add(time.Hour),
		Actor: ActorSystem, CreatedAt: clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	_, err := ctrl.ForceTrial(context.Background(), intent.ID, rankingHashB, "forceblack-1")
	if err == nil {
		t.Fatal("force trial to a blacklisted hash must be rejected")
	}
	var cmdErr *CommandError
	if !errors.As(err, &cmdErr) {
		t.Fatalf("expected CommandError, got %T", err)
	}
}

func TestDownloadRankingSwitchSuccessorInheritsQualityProfileSnapshot(t *testing.T) {
	repo, _, clock, ctrl := seedRankingFixture(t)
	intent := mustCreateIntent(t, repo, &Intent{
		MediaType:        MediaTypeMovie,
		ExternalKey:      "tmdb:profile-snap-test",
		Title:            "Snap Movie",
		Year:             2026,
		Monitored:        true,
		QualityProfileID: 2,
		RootFolderPath:   "/movies",
		State:            IntentAttempting,
		Reason:           ReasonCandidateSelected,
		PolicyVersion:    6,
		CreatedAt:        clock.Now(),
	})

	attempt := &DownloadAttempt{
		IntentID:               intent.ID,
		AttemptNumber:          1,
		InfoHash:               rankingHashA,
		State:                  AttemptActive,
		Reason:                 ReasonAttemptObservedActive,
		PolicyVersion:          6,
		SelectedProfileID:      2,
		SelectedProfileVersion: 6,
	}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}

	targetEntry := &CandidateReservoirEntry{
		IntentID:      intent.ID,
		InfoHash:      rankingHashB,
		Title:         "Snap.Movie.2026.1080p",
		Raw:           `[{"name":"Snap.Movie.2026.1080p","magnet":"magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}]`,
		Accepted:      true,
		Score:         50,
		PolicyVersion: 6,
		FirstSeenAt:   clock.Now(),
		LastSeenAt:    clock.Now(),
	}
	if err := repo.UpsertReservoirEntry(targetEntry); err != nil {
		t.Fatal(err)
	}

	decision, err := ctrl.ForceTrial(context.Background(), intent.ID, rankingHashB, "force-snap-1")
	if err != nil {
		t.Fatal(err)
	}
	if decision.ToAttemptID == 0 {
		t.Fatalf("expected successor attempt id, got 0")
	}

	successor, err := repo.GetAttempt(decision.ToAttemptID)
	if err != nil {
		t.Fatal(err)
	}

	if successor.SelectedProfileID != 2 || successor.SelectedProfileVersion != 6 {
		t.Errorf("successor profile snapshot = (%d, %d), want (2, 6)", successor.SelectedProfileID, successor.SelectedProfileVersion)
	}
}

// A dead top pick (stuck in metadata) scores like an untried candidate, so a
// lower-ranked alternative never cleared the switch margin and the intent kept
// the dead torrent forever. A failed current loses to any untried alternative.
func TestDownloadRankingFailedCurrentLosesToUntriedAlternative(t *testing.T) {
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:rank-dead-top", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 46400)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 36400)
	seedFailedHealth(t, repo, clock, attempt.ID, []downloader.Torrent{
		{State: downloader.StateMetadata, Availability: -1}, {State: downloader.StateMetadata, Availability: -1}})

	decision, err := ctrl.Evaluate(context.Background(), attempt.ID, "dead-top")
	if err != nil {
		t.Fatal(err)
	}
	if decision.DecisionKind != SwitchTrial || decision.ToHash != rankingHashB || decision.Reason != "current_failed" {
		t.Fatalf("decision = %s/%s to %s, want trial/current_failed to %s", decision.DecisionKind, decision.Reason, decision.ToHash, rankingHashB)
	}
}

// Non-positive search scores all normalize to a zero prior: the search order
// must still decide among them, not the info hash.
func TestDownloadRankingKeepsSearchOrderForNonPositiveScores(t *testing.T) {
	repo, engine, _, ctrl := seedRankingFixture(t)
	intent, _ := seedLiveAttempt(t, engine, "tmdb:rank-negative", rankingHashC)
	seedReservoirEntry(t, repo, intent.ID, rankingHashC, -954000)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, -954000)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, -2954000)

	decision, err := ctrl.ForceTrialNext(context.Background(), intent.ID, "negative-next")
	if err != nil {
		t.Fatal(err)
	}
	if decision.ToHash != rankingHashB {
		t.Fatalf("force next = %s, want the better-scored %s", decision.ToHash, rankingHashB)
	}
}
