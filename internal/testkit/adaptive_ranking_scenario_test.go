package testkit

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// rankingScenarioPolicy is the deterministic ETA-based policy shared by the
// integrated ranking scenarios. It mirrors the ETA timeline policy: a torrent
// moving 5 MiB per 5 minutes on a 1000 MiB file predicts ~8.2h, above the 6h
// hard cap, and fails after the 4m sustain.
func rankingScenarioPolicy() fulfillment.HealthPolicy {
	return fulfillment.HealthPolicy{Version: 9, MetadataGrace: time.Minute, PeerDiscoveryGrace: time.Minute,
		ThroughputWindow: 30 * time.Minute, NoProgressWindow: 30 * time.Minute, ProgressMinBytes: 100,
		TargetETA: 45 * time.Minute, NormalETACap: 2 * time.Hour, NormalETASustain: 4 * time.Minute,
		HardETACap: 6 * time.Hour, HardETASustain: 4 * time.Minute, AvailabilitySustain: 4 * time.Minute,
		NextEvaluationInterval: 3 * time.Minute, SwitchMargin: 15, SwitchDwell: time.Minute, SwitchCooldown: time.Minute,
		MaxSwitchAttempts: 3, SwitchWindow: 30 * time.Minute, TrialObservation: time.Minute}
}

// slowSteps drives a torrent that moves 5 MiB per 5 minutes (hard-cap ETA) and
// fails after the sustain window, exactly like the ETA timeline harness.
func slowSteps(hash string) ([]Torrent, []time.Duration) {
	mib := func(v int) int64 { return int64(v) * 1024 * 1024 }
	dl := func(left int64) Torrent {
		return Torrent{State: "downloading", Size: 1000 * 1024 * 1024, AmountLeft: left, NumLeechs: 2, Availability: 1.0}
	}
	return []Torrent{dl(mib(500)), dl(mib(495)), dl(mib(490))}, []time.Duration{0, 5 * time.Minute, 5 * time.Minute}
}

// seedRankingScenario builds an intent with an active attempt on currentHash
// plus reservoir candidates and ranking rows, mirroring a post-search state.
// It returns the active attempt and the intent ID.
func seedRankingScenario(t *testing.T, app *App, label, currentHash string, altScores map[string]float64) (*fulfillment.DownloadAttempt, int64) {
	t.Helper()
	attempt := seedQueuedReconciliationAttempt(t, app, "tmdb:ranking:"+label, currentHash)
	activateReplacementAttempt(t, app, attempt)
	repo := fulfillment.NewRepository(app.DB.DB)
	addReplacementCandidate(t, app, repo, attempt, currentHash, 1, []string{"test"})
	rank := 2
	for hash, score := range altScores {
		entry := addReplacementCandidate(t, app, repo, attempt, hash, rank, []string{"test"})
		rank++
		// The persisted ranking row carries the deterministic download score the
		// decision should respect; unobserved candidates are re-scored live, but
		// retained candidates keep these aggregates.
		if err := repo.UpsertCandidateDownloadRanking(&fulfillment.CandidateDownloadRanking{
			IntentID: attempt.IntentID, CanonicalHash: hash, SearchScore: entry.Score, SearchRank: entry.Rank,
			NormalizedSearchPrior: 30, DownloadScore: score, ScorePolicyVersion: 9,
			Disposition:               fulfillment.CandidateEligible,
			PredictedRemainingSeconds: 30 * 60, ConnectedSources: 20, Availability: 1.0,
			LastProgressAt: app.Clock.Now(), CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	return attempt, attempt.IntentID
}

// driveSlowFailure reconciles the slow-stalled torrent until the health
// evaluator records a failed verdict (the step where the ranking controller
// also derives its decision in the same pass).
func driveSlowFailure(t *testing.T, app *App, hash string) {
	t.Helper()
	steps, advances := slowSteps(hash)
	for i, step := range steps {
		app.Clock.Advance(advances[i])
		app.QBit.SetTelemetry(hash, step)
		if err := app.Reconciler.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func rankingDecisions(t *testing.T, app *App, intentID int64) []*fulfillment.CandidateSwitchDecision {
	t.Helper()
	decisions, err := fulfillment.NewRepository(app.DB.DB).ListCandidateSwitchDecisions(intentID)
	if err != nil {
		t.Fatal(err)
	}
	return decisions
}

func TestRankingSlowFirstTrialsBetterSecond(t *testing.T) {
	app := NewAppWithRanking(t, "ranking-api-key", rankingScenarioPolicy())
	better := replacementHash("better-second")
	attempt, intentID := seedRankingScenario(t, app, "slow-first", replacementHash("slow-first"), map[string]float64{better: 90})
	app.QBit.AddTorrent(attempt.DownloaderHash, "Slow First", "/downloads", "movies")

	driveSlowFailure(t, app, attempt.DownloaderHash)

	decisions := rankingDecisions(t, app, intentID)
	if len(decisions) != 1 {
		t.Fatalf("decisions=%d, want one trial decision", len(decisions))
	}
	d := decisions[0]
	if d.DecisionKind != fulfillment.SwitchTrial || d.Reason != "hard_cap_exceeded" {
		t.Fatalf("decision=%#v, want trial hard_cap_exceeded", d)
	}
	if d.FromHash != attempt.InfoHash || d.ToHash != better {
		t.Fatalf("decision from=%s to=%s, want %s -> %s", d.FromHash, d.ToHash, attempt.InfoHash, better)
	}

	// The successor is queued but not yet added: the switch is pending until
	// the next reconciliation pass activates it.
	if adds := app.QBit.Adds(); len(adds) != 0 {
		t.Fatalf("adds=%v before activation, want none", adds)
	}
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if pauses := app.QBit.Pauses(); len(pauses) != 1 || pauses[0] != attempt.DownloaderHash {
		t.Fatalf("pauses=%v, want current paused once", pauses)
	}
	if adds := app.QBit.Adds(); len(adds) != 1 || adds[0] != better {
		t.Fatalf("adds=%v, want the better alternative added once", adds)
	}
	if deletes := app.QBit.Deletes(); len(deletes) != 0 {
		t.Fatalf("deletes=%v, reversible switch must never delete", deletes)
	}
}

// TestRankingFakeSeederFirstTrialsRealAlternative proves announced seed counts
// never keep a torrent healthy: a torrent advertising a full swarm but moving
// bytes too slowly fails health and is switched to the real alternative.
func TestRankingFakeSeederFirstTrialsRealAlternative(t *testing.T) {
	app := NewAppWithRanking(t, "ranking-api-key", rankingScenarioPolicy())
	real := replacementHash("real-alternative")
	attempt, intentID := seedRankingScenario(t, app, "fake-seeder", replacementHash("fake-seeder"), map[string]float64{real: 90})
	app.QBit.AddTorrent(attempt.DownloaderHash, "Fake Seeder", "/downloads", "movies")

	steps, advances := slowSteps(attempt.DownloaderHash)
	for i := range steps {
		steps[i].NumSeeds = 999
		steps[i].NumComplete = 999
		steps[i].NumLeechs = 8
	}
	for i, step := range steps {
		app.Clock.Advance(advances[i])
		app.QBit.SetTelemetry(attempt.DownloaderHash, step)
		if err := app.Reconciler.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	decisions := rankingDecisions(t, app, intentID)
	if len(decisions) != 1 || decisions[0].DecisionKind != fulfillment.SwitchTrial {
		t.Fatalf("decisions=%#v, want a trial away from the fake seeder", decisions)
	}
	if decisions[0].ToHash != real {
		t.Fatalf("trial to=%s, want the real alternative", decisions[0].ToHash)
	}
}

// TestRankingNoAlternativePreservesActiveIntent proves the controller never
// routes active ranking refreshes through retry scheduling: that path releases
// the live attempt. A dedicated active-attempt refresh worker owns re-search.
func TestRankingNoAlternativePreservesActiveIntent(t *testing.T) {
	app := NewAppWithRanking(t, "ranking-api-key", rankingScenarioPolicy())
	attempt, intentID := seedRankingScenario(t, app, "no-alternative", replacementHash("only"), nil)
	app.QBit.AddTorrent(attempt.DownloaderHash, "Only Release", "/downloads", "movies")

	driveSlowFailure(t, app, attempt.DownloaderHash)

	decisions := rankingDecisions(t, app, intentID)
	if len(decisions) != 1 || decisions[0].DecisionKind != fulfillment.SwitchNoAlternative {
		t.Fatalf("decisions=%#v, want no_alternative", decisions)
	}
	if pauses := app.QBit.Pauses(); len(pauses) != 0 {
		t.Fatalf("pauses=%v, no-alternative must not pause", pauses)
	}
	if adds := app.QBit.Adds(); len(adds) != 0 {
		t.Fatalf("adds=%v, no-alternative must not add", adds)
	}
	repo := fulfillment.NewRepository(app.DB.DB)
	state, err := repo.GetRetryState(intentID)
	if !errors.Is(err, fulfillment.ErrNotFound) || state != nil {
		t.Fatalf("retry state=%#v err=%v, want no unsafe retry scheduling", state, err)
	}
}

func TestRankingHardExcludedNeverReconsidered(t *testing.T) {
	app := NewAppWithRanking(t, "ranking-api-key", rankingScenarioPolicy())
	invalid := replacementHash("hard-invalid")
	attempt, intentID := seedRankingScenario(t, app, "hard-excluded", replacementHash("current"), map[string]float64{invalid: 95})
	app.QBit.AddTorrent(attempt.DownloaderHash, "Current", "/downloads", "movies")

	repo := fulfillment.NewRepository(app.DB.DB)
	if err := repo.UpsertCandidateDownloadRanking(&fulfillment.CandidateDownloadRanking{
		IntentID: intentID, CanonicalHash: invalid, SearchScore: 100, SearchRank: 1,
		NormalizedSearchPrior: 30, DownloadScore: 95, ScorePolicyVersion: 9,
		Disposition: fulfillment.CandidateHardExcluded, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	driveSlowFailure(t, app, attempt.DownloaderHash)

	decisions := rankingDecisions(t, app, intentID)
	if len(decisions) != 1 || decisions[0].DecisionKind != fulfillment.SwitchNoAlternative {
		t.Fatalf("decisions=%#v, hard-excluded candidate must never be selected", decisions)
	}
	if decisions[0].ToHash == invalid {
		t.Fatalf("decision targeted hard-excluded hash %s", invalid)
	}
	if _, err := app.Ranking.ForceTrialNext(context.Background(), intentID, "force-hard-excluded"); err == nil {
		t.Fatal("ForceTrialNext must refuse a hard-excluded-only reservoir")
	}
}

// TestRankingAllAlternativesWorseThenReturn proves the reversible cycle: after
// an operator-forced trial to a better-on-paper alternative that turns out
// worse, the controller returns to the parked predecessor by resuming it, no
// re-add, no deletion.
func TestRankingAllAlternativesWorseThenReturn(t *testing.T) {
	app := NewAppWithRanking(t, "ranking-api-key", rankingScenarioPolicy())
	first := replacementHash("first-good")
	worse := replacementHash("worse-trial")
	attempt, intentID := seedRankingScenario(t, app, "return-cycle", first, map[string]float64{worse: 95})
	app.QBit.AddTorrent(attempt.DownloaderHash, "First Good", "/downloads", "movies")

	// The first torrent is genuinely healthy: real throughput evidence keeps its
	// retained score high. Operator-forced exploration switches to the
	// better-on-paper alternative regardless of margin.
	app.QBit.SetTelemetry(attempt.DownloaderHash, Torrent{State: "downloading", Size: 1000 * 1024 * 1024, AmountLeft: 500 * 1024 * 1024, NumLeechs: 2, Availability: 1.0})
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	app.Clock.Advance(5 * time.Minute)
	app.QBit.SetTelemetry(attempt.DownloaderHash, Torrent{State: "downloading", Size: 1000 * 1024 * 1024, AmountLeft: 400 * 1024 * 1024, NumLeechs: 2, Availability: 1.0})
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	// SetTelemetry replaces the whole struct, so the ownership tag must be
	// applied after the last telemetry write.
	app.QBit.SetTags(attempt.DownloaderHash, []string{fulfillment.OwnershipTag})
	if _, err := app.Ranking.ForceTrialNext(context.Background(), intentID, "force-trial"); err != nil {
		t.Fatal(err)
	}
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if pauses := app.QBit.Pauses(); len(pauses) != 1 || pauses[0] != attempt.DownloaderHash {
		t.Fatalf("pauses=%v, want the first torrent paused by the trial", pauses)
	}
	if adds := app.QBit.Adds(); len(adds) != 1 || adds[0] != worse {
		t.Fatalf("adds=%v, want the trial alternative added", adds)
	}

	// The trial alternative turns out worse: it stalls with no progress past the
	// no-progress window. The controller returns to the parked predecessor by
	// resuming it.
	app.QBit.AddTorrent(worse, "Worse Trial", "/downloads", "movies")
	app.QBit.Stall(worse)
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	app.Clock.Advance(30 * time.Minute)
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	app.Clock.Advance(5 * time.Minute)
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}

	decisions := rankingDecisions(t, app, intentID)
	if len(decisions) != 2 {
		t.Fatalf("decisions=%d, want trial then return", len(decisions))
	}
	// Newest-first ordering: the return is the most recent decision.
	if decisions[0].DecisionKind != fulfillment.SwitchReturn {
		t.Fatalf("second decision=%#v, want return", decisions[0])
	}
	if decisions[0].FromHash != worse || decisions[0].ToHash != first {
		t.Fatalf("return from=%s to=%s, want %s -> %s", decisions[0].FromHash, decisions[0].ToHash, worse, first)
	}
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if resumes := app.QBit.Resumes(); len(resumes) != 1 || resumes[0] != attempt.DownloaderHash {
		t.Fatalf("resumes=%v, want the parked predecessor resumed once", resumes)
	}
	if adds := app.QBit.Adds(); len(adds) != 1 {
		t.Fatalf("adds=%v, return must resume without re-adding", adds)
	}
}

func TestRankingRestartAtSwitchBoundary(t *testing.T) {
	app := NewAppWithRanking(t, "ranking-api-key", rankingScenarioPolicy())
	better := replacementHash("better-restart")
	attempt, intentID := seedRankingScenario(t, app, "restart-boundary", replacementHash("current-restart"), map[string]float64{better: 90})
	app.QBit.AddTorrent(attempt.DownloaderHash, "Current", "/downloads", "movies")

	driveSlowFailure(t, app, attempt.DownloaderHash)
	decisions := rankingDecisions(t, app, intentID)
	if len(decisions) != 1 || decisions[0].DecisionKind != fulfillment.SwitchTrial {
		t.Fatalf("decisions=%#v, want trial before restart", decisions)
	}

	app.Restart(t)
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if pauses := app.QBit.Pauses(); len(pauses) != 1 || pauses[0] != attempt.DownloaderHash {
		t.Fatalf("pauses=%v, want one pause after restart", pauses)
	}
	if adds := app.QBit.Adds(); len(adds) != 1 || adds[0] != better {
		t.Fatalf("adds=%v, want one add after restart", adds)
	}
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if adds := app.QBit.Adds(); len(adds) != 1 {
		t.Fatalf("adds=%v after second reconcile, activation must be exactly-once", adds)
	}
}

func TestRankingCompletionAndCancellationRaces(t *testing.T) {
	app := NewAppWithRanking(t, "ranking-api-key", rankingScenarioPolicy())
	better := replacementHash("better-race")
	attempt, intentID := seedRankingScenario(t, app, "completion-race", replacementHash("current-race"), map[string]float64{better: 90})
	app.QBit.AddTorrent(attempt.DownloaderHash, "Current", "/downloads", "movies")

	// Completion wins: the torrent completes before the slow-failure switch.
	app.QBit.SetComplete(attempt.DownloaderHash)
	app.Clock.Advance(10 * time.Minute)
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if decisions := rankingDecisions(t, app, intentID); len(decisions) != 0 {
		t.Fatalf("decisions=%#v, completed torrent must never be switched", decisions)
	}

	// Cancellation wins: a cancelled attempt never triggers a decision.
	attempt2, intentID2 := seedRankingScenario(t, app, "cancel-race", replacementHash("current-cancel"), map[string]float64{replacementHash("better-cancel"): 90})
	app.QBit.AddTorrent(attempt2.DownloaderHash, "Cancel", "/downloads", "movies")
	if _, _, err := app.Fulfillment.ApplyAttemptTransition(fulfillment.TransitionCommand{
		EntityID: attempt2.ID, To: fulfillment.AttemptCancelled.State(), Reason: fulfillment.ReasonAttemptCancelledUser, Actor: fulfillment.ActorSystem,
	}); err != nil {
		t.Fatal(err)
	}
	app.Clock.Advance(10 * time.Minute)
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if decisions := rankingDecisions(t, app, intentID2); len(decisions) != 0 {
		t.Fatalf("decisions=%#v, cancelled attempt must never be switched", decisions)
	}
}
