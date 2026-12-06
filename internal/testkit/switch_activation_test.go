package testkit

import (
	"context"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// switchSuccessorHarness seeds the reversible-switch surface: an active
// predecessor, a superseded predecessor attempt, a pending ranking successor
// carrying the exact persisted magnet, and the durable switch decision binding
// them, mirroring what ApplyDownloadRankingDecision commits.
func switchSuccessorHarness(t *testing.T, app *App, fromHash, toHash string) (*fulfillment.DownloadAttempt, *fulfillment.DownloadAttempt) {
	t.Helper()
	repo := fulfillment.NewRepository(app.DB.DB)
	pred := seedQueuedReconciliationAttempt(t, app, "tmdb:switch-"+fromHash[:8], fromHash)
	if _, _, err := app.Fulfillment.ApplyAttemptTransition(fulfillment.TransitionCommand{
		EntityID: pred.ID, To: fulfillment.AttemptSuperseded.State(), Reason: fulfillment.ReasonAttemptSuperseded, Actor: fulfillment.ActorSystem,
	}); err != nil {
		t.Fatalf("supersede predecessor: %v", err)
	}
	number, err := repo.NextAttemptNumber(pred.IntentID)
	if err != nil {
		t.Fatalf("next attempt number: %v", err)
	}
	succ := &fulfillment.DownloadAttempt{
		IntentID: pred.IntentID, AttemptNumber: number, InfoHash: toHash,
		State: fulfillment.AttemptPending, Reason: fulfillment.ReasonCandidateSelected,
		SavePath: "/downloads", PolicyVersion: 1, SelectedMagnet: switchMagnet(toHash),
	}
	if err := repo.CreateAttempt(succ); err != nil {
		t.Fatalf("create successor: %v", err)
	}
	succ, err = repo.GetAttempt(succ.ID)
	if err != nil {
		t.Fatalf("reload successor: %v", err)
	}
	decision := &fulfillment.CandidateSwitchDecision{
		IntentID: pred.IntentID, FromAttemptID: pred.ID, ToAttemptID: succ.ID,
		FromHash: fromHash, ToHash: toHash, DecisionKind: fulfillment.SwitchTrial,
		Reason: "test_switch", Evidence: []byte(`{}`), PolicyVersion: 1,
		IdempotencyKey: "switch:test:" + fromHash[:8], CreatedAt: app.Clock.Now(),
	}
	if err := repo.RecordCandidateSwitchDecision(decision); err != nil {
		t.Fatalf("record switch decision: %v", err)
	}
	return pred, succ
}

func switchMagnet(hash string) string {
	return "magnet:?xt=urn:btih:" + strings.ToLower(hash) + "&dn=switch-test"
}

func switchDecision(t *testing.T, app *App, intentID int64) *fulfillment.CandidateSwitchDecision {
	t.Helper()
	decisions, err := fulfillment.NewRepository(app.DB.DB).ListCandidateSwitchDecisions(intentID)
	if err != nil || len(decisions) == 0 {
		t.Fatalf("list switch decisions: %v", err)
	}
	return decisions[0]
}

func assertQueuedSwitchSuccessor(t *testing.T, app *App, succ *fulfillment.DownloadAttempt, wantHash string) {
	t.Helper()
	got, err := fulfillment.NewRepository(app.DB.DB).GetAttempt(succ.ID)
	if err != nil {
		t.Fatalf("get successor: %v", err)
	}
	if got.State != fulfillment.AttemptQueued {
		t.Fatalf("successor state = %s, want queued", got.State)
	}
	if got.DownloaderHash != wantHash {
		t.Fatalf("successor downloader hash = %s, want %s", got.DownloaderHash, wantHash)
	}
}

func TestSwitchActivationTrialAddsTargetAndPausesPredecessor(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	_, succ := switchSuccessorHarness(t, app, badHash, goodHash)
	app.QBit.AddTorrent(badHash, "predecessor", "/downloads", "movies")

	service := replacementService(t, app)
	activated, err := service.ActivateRankingSuccessor(context.Background(), succ)
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	if !activated {
		t.Fatal("activation not recognized as ranking successor")
	}
	if got := app.QBit.Pauses(); len(got) != 1 || got[0] != badHash {
		t.Fatalf("pauses = %v, want [%s]", got, badHash)
	}
	if got := app.QBit.Adds(); len(got) != 1 || got[0] != goodHash {
		t.Fatalf("adds = %v, want [%s]", got, goodHash)
	}
	if len(app.QBit.Resumes()) != 0 {
		t.Fatalf("unexpected resumes = %v", app.QBit.Resumes())
	}
	assertQueuedSwitchSuccessor(t, app, succ, goodHash)
	if state := switchDecision(t, app, succ.IntentID).ActivationState; state != "activated" {
		t.Fatalf("activation state = %q, want activated", state)
	}
	client := qbitClient(t, app)
	observed, err := client.Inspect(context.Background(), goodHash)
	if err != nil {
		t.Fatalf("inspect target: %v", err)
	}
	if !arrgoTagged(observed.Tags) {
		t.Fatal("added target lacks arrgo ownership tag")
	}
}

func TestSwitchActivationReturnResumesRetainedTarget(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	// Return: predecessor is the current active torrent, retained target is the
	// previously-parked torrent under arrgo ownership.
	_, succ := switchSuccessorHarness(t, app, goodHash, badHash)
	app.QBit.AddTorrent(goodHash, "predecessor", "/downloads", "movies")
	app.QBit.AddTorrent(badHash, "retained", "/downloads", "movies")
	app.QBit.SetProgress(badHash, 0.45, "pausedDL")
	app.QBit.SetTags(badHash, []string{"arrgo"})

	service := replacementService(t, app)
	activated, err := service.ActivateRankingSuccessor(context.Background(), succ)
	if err != nil {
		t.Fatalf("activate return: %v", err)
	}
	if !activated {
		t.Fatal("activation not recognized as ranking successor")
	}
	if got := app.QBit.Pauses(); len(got) != 1 || got[0] != goodHash {
		t.Fatalf("pauses = %v, want [%s]", got, goodHash)
	}
	if got := app.QBit.Resumes(); len(got) != 1 || got[0] != badHash {
		t.Fatalf("resumes = %v, want [%s]", got, badHash)
	}
	if len(app.QBit.Adds()) != 0 {
		t.Fatalf("return must not re-add the retained target, adds = %v", app.QBit.Adds())
	}
	assertQueuedSwitchSuccessor(t, app, succ, badHash)
}

func TestSwitchActivationPauseFailureSkipsTarget(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	_, succ := switchSuccessorHarness(t, app, badHash, goodHash)
	app.QBit.AddTorrent(badHash, "predecessor", "/downloads", "movies")
	app.QBit.SetControlErr("pause unavailable")

	service := replacementService(t, app)
	if _, err := service.ActivateRankingSuccessor(context.Background(), succ); err == nil {
		t.Fatal("pause failure must surface as an error")
	}
	if len(app.QBit.Adds()) != 0 {
		t.Fatalf("target must not start when pausing the old hash fails, adds = %v", app.QBit.Adds())
	}
	got, err := fulfillment.NewRepository(app.DB.DB).GetAttempt(succ.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != fulfillment.AttemptPending {
		t.Fatalf("successor state = %s, want pending after pause failure", got.State)
	}
	if state := switchDecision(t, app, succ.IntentID).ActivationState; state != "pending" {
		t.Fatalf("activation state = %q, want pending (pause never committed)", state)
	}
}

func TestSwitchActivationAddFailureRollsBackPredecessor(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	_, succ := switchSuccessorHarness(t, app, badHash, goodHash)
	app.QBit.AddTorrent(badHash, "predecessor", "/downloads", "movies")
	app.QBit.SetAddErr("add unavailable")

	service := replacementService(t, app)
	if _, err := service.ActivateRankingSuccessor(context.Background(), succ); err == nil {
		t.Fatal("add failure must surface as an error")
	}
	if got := app.QBit.Resumes(); len(got) != 1 || got[0] != badHash {
		t.Fatalf("rollback resumes = %v, want [%s]", got, badHash)
	}
	got, err := fulfillment.NewRepository(app.DB.DB).GetAttempt(succ.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != fulfillment.AttemptPending {
		t.Fatalf("successor state = %s, want pending (intent stays recoverable)", got.State)
	}
	decision := switchDecision(t, app, succ.IntentID)
	if decision.ActivationState != "pending" {
		t.Fatalf("activation state = %q, want pending retry evidence", decision.ActivationState)
	}
	if !strings.Contains(string(decision.ActivationEvidence), badHash) {
		t.Fatalf("rollback evidence = %s, missing resumed predecessor", decision.ActivationEvidence)
	}
}

func TestSwitchActivationTargetNotOwnedIsConflict(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	_, succ := switchSuccessorHarness(t, app, goodHash, badHash)
	app.QBit.AddTorrent(goodHash, "predecessor", "/downloads", "movies")
	app.QBit.AddTorrent(badHash, "operator-torrent", "/downloads", "movies")
	app.QBit.SetProgress(badHash, 0.4, "pausedDL")

	service := replacementService(t, app)
	if _, err := service.ActivateRankingSuccessor(context.Background(), succ); err == nil || !strings.Contains(err.Error(), "not owned") {
		t.Fatalf("unowned target error = %v, want ownership conflict", err)
	}
	if got := app.QBit.Resumes(); len(got) != 1 || got[0] != goodHash {
		t.Fatalf("rollback resumes = %v, want [%s]", got, goodHash)
	}
	if state := switchDecision(t, app, succ.IntentID).ActivationState; state != "pending" {
		t.Fatalf("activation state = %q, want pending retry", state)
	}
}

func TestSwitchActivationTargetSavePathMismatchIsConflict(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	_, succ := switchSuccessorHarness(t, app, goodHash, badHash)
	app.QBit.AddTorrent(goodHash, "predecessor", "/downloads", "movies")
	app.QBit.AddTorrent(badHash, "retained", "/elsewhere", "movies")
	app.QBit.SetProgress(badHash, 0.4, "pausedDL")
	app.QBit.SetTags(badHash, []string{"arrgo"})

	service := replacementService(t, app)
	if _, err := service.ActivateRankingSuccessor(context.Background(), succ); err == nil || !strings.Contains(err.Error(), "save path") {
		t.Fatalf("save-path mismatch error = %v, want conflict", err)
	}
	if got := app.QBit.Resumes(); len(got) != 1 || got[0] != goodHash {
		t.Fatalf("rollback resumes = %v, want [%s]", got, goodHash)
	}
	if state := switchDecision(t, app, succ.IntentID).ActivationState; state != "pending" {
		t.Fatalf("activation state = %q, want pending retry", state)
	}
}

func TestSwitchActivationCompletedSourceNotPaused(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	_, succ := switchSuccessorHarness(t, app, badHash, goodHash)
	app.QBit.AddTorrent(badHash, "predecessor", "/downloads", "movies")
	app.QBit.SetComplete(badHash)

	service := replacementService(t, app)
	activated, err := service.ActivateRankingSuccessor(context.Background(), succ)
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	if !activated {
		t.Fatal("activation not recognized as ranking successor")
	}
	if len(app.QBit.Pauses()) != 0 {
		t.Fatalf("completed source must not be paused, pauses = %v", app.QBit.Pauses())
	}
	if len(app.QBit.Adds()) != 0 {
		t.Fatalf("completed predecessor must win over target, adds = %v", app.QBit.Adds())
	}
	queued, err := fulfillment.NewRepository(app.DB.DB).ListAttemptsByIntent(succ.IntentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 3 {
		t.Fatalf("attempts = %d, want recovered successor", len(queued))
	}
	if queued[1].State != fulfillment.AttemptSuperseded {
		t.Fatalf("target state = %s, want superseded", queued[1].State)
	}
	if queued[2].State != fulfillment.AttemptQueued || queued[2].DownloaderHash != badHash {
		t.Fatalf("recovered state/hash = %s/%s, want queued/%s", queued[2].State, queued[2].DownloaderHash, badHash)
	}
	if state := switchDecision(t, app, succ.IntentID).ActivationState; state != "rollback" {
		t.Fatalf("activation state = %q, want rollback recovery", state)
	}
}

func TestSwitchActivationIdempotentRerunNoDuplicateAdd(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	_, succ := switchSuccessorHarness(t, app, badHash, goodHash)
	app.QBit.AddTorrent(badHash, "predecessor", "/downloads", "movies")

	service := replacementService(t, app)
	if _, err := service.ActivateRankingSuccessor(context.Background(), succ); err != nil {
		t.Fatalf("first activate: %v", err)
	}
	if len(app.QBit.Adds()) != 1 {
		t.Fatalf("first pass adds = %v, want one", app.QBit.Adds())
	}
	// Simulated restart: target already present and active under ownership.
	// Reconciliation must confirm and queue without a duplicate add.
	if _, err := service.ActivateRankingSuccessor(context.Background(), succ); err != nil {
		t.Fatalf("rerun activate: %v", err)
	}
	if len(app.QBit.Adds()) != 1 {
		t.Fatalf("rerun must not re-add, adds = %v", app.QBit.Adds())
	}
	assertQueuedSwitchSuccessor(t, app, succ, goodHash)
}

func TestSwitchActivationNotRankingSuccessorReturnsFalse(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	repo := fulfillment.NewRepository(app.DB.DB)
	attempt := seedQueuedReconciliationAttempt(t, app, "tmdb:switch-non-ranking", badHash)

	service := replacementService(t, app)
	activated, err := service.ActivateRankingSuccessor(context.Background(), attempt)
	if err != nil {
		t.Fatalf("non-ranking successor must not error: %v", err)
	}
	if activated {
		t.Fatal("attempt without a switch decision must not be treated as a ranking successor")
	}
	if len(app.QBit.Pauses()) != 0 || len(app.QBit.Adds()) != 0 {
		t.Fatalf("non-ranking attempt must have no remote effects: pauses=%v adds=%v", app.QBit.Pauses(), app.QBit.Adds())
	}
	_ = repo
}

func TestSwitchActivationOutageThenRetrySucceeds(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	_, succ := switchSuccessorHarness(t, app, badHash, goodHash)
	app.QBit.AddTorrent(badHash, "predecessor", "/downloads", "movies")

	service := replacementService(t, app)
	app.QBit.SetControlErr("outage")
	if _, err := service.ActivateRankingSuccessor(context.Background(), succ); err == nil {
		t.Fatal("outage must surface as an error")
	}
	app.QBit.SetControlErr("")
	activated, err := service.ActivateRankingSuccessor(context.Background(), succ)
	if err != nil {
		t.Fatalf("retry activate: %v", err)
	}
	if !activated {
		t.Fatal("activation not recognized as ranking successor")
	}
	if len(app.QBit.Pauses()) != 1 {
		t.Fatalf("retry pauses = %v, want the single successful pause", app.QBit.Pauses())
	}
	if got := app.QBit.Adds(); len(got) != 1 || got[0] != goodHash {
		t.Fatalf("adds = %v, want [%s]", got, goodHash)
	}
	assertQueuedSwitchSuccessor(t, app, succ, goodHash)
	if state := switchDecision(t, app, succ.IntentID).ActivationState; state != "activated" {
		t.Fatalf("activation state = %q, want activated after retry", state)
	}
}

func TestReconcileActivatesPendingRankingSwitch(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	_, succ := switchSuccessorHarness(t, app, badHash, goodHash)
	app.QBit.AddTorrent(badHash, "predecessor", "/downloads", "movies")

	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if got := app.QBit.Pauses(); len(got) != 1 || got[0] != badHash {
		t.Fatalf("reconcile pauses = %v, want [%s]", got, badHash)
	}
	if got := app.QBit.Adds(); len(got) != 1 || got[0] != goodHash {
		t.Fatalf("reconcile adds = %v, want [%s]", got, goodHash)
	}
	assertQueuedSwitchSuccessor(t, app, succ, goodHash)
}

func TestReconcileRestartFinishesInterruptedSwitch(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	_, succ := switchSuccessorHarness(t, app, badHash, goodHash)
	app.QBit.AddTorrent(badHash, "predecessor", "/downloads", "movies")

	// Simulate a crash mid-activation: reconcile until the successor is queued,
	// then restart and reconcile again; the switch must finish exactly once.
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	assertQueuedSwitchSuccessor(t, app, succ, goodHash)
	if len(app.QBit.Adds()) != 1 {
		t.Fatalf("pre-restart adds = %v, want one", app.QBit.Adds())
	}
	app.Restart(t)
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("post-restart reconcile: %v", err)
	}
	if len(app.QBit.Adds()) != 1 {
		t.Fatalf("post-restart adds = %v, want no duplicate add", app.QBit.Adds())
	}
}

func qbitClient(t *testing.T, app *App) downloader.Client {
	t.Helper()
	client, err := downloader.NewQBittorrentClient(app.QBit.URL(), "replacement-api-key")
	if err != nil {
		t.Fatalf("new qbittorrent client: %v", err)
	}
	return client
}

func arrgoTagged(tags []string) bool {
	for _, tag := range tags {
		if tag == "arrgo" {
			return true
		}
	}
	return false
}
