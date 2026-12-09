package testkit

import (
	"context"
	"crypto/sha1"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

var (
	badHash  = replacementHash("bad")
	goodHash = replacementHash("good")
)

func TestReplacementTimelineExactlyOnceAndRestart(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	original := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:once", badHash)
	activateReplacementAttempt(t, app, original)
	repo := fulfillment.NewRepository(app.DB.DB)
	addReplacementCandidate(t, app, repo, original, base32Hash(badHash), 1, []string{"first-indexer", "same-hash-other-indexer"})
	want := addReplacementCandidate(t, app, repo, original, goodHash, 2, []string{"alternate-indexer"})
	markHealthFailed(t, repo, app, original, "zero_progress")

	service := replacementService(t, app)
	result, err := service.Replace(context.Background(), original.ID, fulfillment.ActorSystem, "replace-once")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Applied || result.Successor == nil || result.Successor.CandidateID != want.SourceCandidateID || result.Successor.InfoHash != goodHash {
		t.Fatalf("replacement = %#v, want one alternate successor", result)
	}
	if result.Successor.State != fulfillment.AttemptQueued || result.Successor.DownloaderHash != goodHash {
		t.Fatalf("successor=%#v, want queued downloader successor", result.Successor)
	}
	if result.Outcome.RemovalState != "confirmed" || result.Blacklist.CanonicalHash != badHash {
		t.Fatalf("outcome=%#v blacklist=%#v", result.Outcome, result.Blacklist)
	}
	deletes := app.QBit.Deletes()
	if len(deletes) != 1 || deletes[0].DeleteFiles {
		t.Fatalf("deletes=%#v, want one deleteFiles=false", deletes)
	}
	if got := app.QBit.Torrents(); len(got) != 1 || got[0].Hash != goodHash {
		t.Fatalf("successor must be added after removal: torrents=%#v", got)
	}

	again, err := service.Replace(context.Background(), original.ID, fulfillment.ActorSystem, "replace-once")
	if err != nil || again.Successor == nil || again.Successor.ID != result.Successor.ID || again.Applied {
		t.Fatalf("replay=%#v err=%v", again, err)
	}
	attempts, err := repo.ListAttemptsByIntent(original.IntentID)
	if err != nil || len(attempts) != 2 {
		t.Fatalf("attempts=%#v err=%v, want exactly original and successor", attempts, err)
	}

	app.Restart(t)
	restarted := replacementService(t, app)
	if err := restarted.ReconcileRemoval(context.Background(), original.ID); err != nil {
		t.Fatal(err)
	}
	outcome, err := fulfillment.NewRepository(app.DB.DB).GetReplacementOutcome(original.ID)
	if err != nil || outcome.SuccessorAttemptID != result.Successor.ID || outcome.RemovalState != "confirmed" {
		t.Fatalf("restart outcome=%#v err=%v", outcome, err)
	}
}

func TestReplacementNoCandidateAndTerminalRaces(t *testing.T) {
	for _, tc := range []struct {
		name    string
		before  func(t *testing.T, app *App, attempt *fulfillment.DownloadAttempt)
		wantErr bool
	}{
		{name: "no eligible candidate"},
		{name: "completion wins", wantErr: true, before: func(t *testing.T, app *App, attempt *fulfillment.DownloadAttempt) {
			_, _, err := app.Fulfillment.ApplyAttemptTransition(fulfillment.TransitionCommand{EntityID: attempt.ID, To: fulfillment.AttemptAwaitingVerification.State(), Reason: fulfillment.ReasonAttemptObservedComplete, Actor: fulfillment.ActorSystem})
			if err != nil {
				t.Fatal(err)
			}
		}},
		{name: "cancel wins", wantErr: true, before: func(t *testing.T, app *App, attempt *fulfillment.DownloadAttempt) {
			_, _, err := app.Fulfillment.ApplyAttemptTransition(fulfillment.TransitionCommand{EntityID: attempt.ID, To: fulfillment.AttemptCancelled.State(), Reason: fulfillment.ReasonAttemptCancelledUser, Actor: fulfillment.Actor("user:test")})
			if err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := NewApp(t, "replacement-api-key")
			original := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:"+tc.name, badHash)
			activateReplacementAttempt(t, app, original)
			repo := fulfillment.NewRepository(app.DB.DB)
			markHealthFailed(t, repo, app, original, "lying_peers")
			if tc.before != nil {
				tc.before(t, app, original)
			}
			result, err := replacementService(t, app).Replace(context.Background(), original.ID, fulfillment.ActorSystem, "race")
			if tc.wantErr {
				if err == nil || result != nil {
					t.Fatalf("result=%#v err=%v, want terminal race rejection", result, err)
				}
				return
			}
			if err != nil || result.Outcome.SelectionState != "exhausted" || result.Successor != nil {
				t.Fatalf("result=%#v err=%v", result, err)
			}
			intent, ierr := repo.GetIntent(original.IntentID)
			if ierr != nil || intent.State != fulfillment.IntentAttempting {
				t.Fatalf("intent=%#v err=%v, replacement exhaustion must defer to the retry controller", intent, ierr)
			}
		})
	}
}

func TestReplacementRemovalTimeoutStaysRecoverySafe(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	original := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:timeout", badHash)
	activateReplacementAttempt(t, app, original)
	repo := fulfillment.NewRepository(app.DB.DB)
	addReplacementCandidate(t, app, repo, original, goodHash, 1, []string{"alternate"})
	markHealthFailed(t, repo, app, original, "zero_progress")
	hold := make(chan struct{})
	started := app.QBit.SetDeleteHold(hold)
	ctx, cancel := context.WithCancel(context.Background())
	service := replacementService(t, app)
	results := make(chan *fulfillment.ReplacementResult, 1)
	errs := make(chan error, 1)
	go func() {
		result, err := service.Replace(ctx, original.ID, fulfillment.ActorSystem, "timeout")
		results <- result
		errs <- err
	}()
	<-started
	cancel()
	result, err := <-results, <-errs
	if !errors.Is(err, context.Canceled) || result == nil {
		t.Fatalf("result=%#v err=%v, want durable removal cancellation", result, err)
	}
	outcome, oerr := repo.GetReplacementOutcome(original.ID)
	if oerr != nil || outcome.RemovalState != "unknown" || outcome.SuccessorAttemptID == 0 {
		t.Fatalf("outcome=%#v err=%v", outcome, oerr)
	}
	if got := app.QBit.Torrents(); len(got) != 1 || got[0].Hash != badHash {
		t.Fatalf("unknown remove must not infer absence or add successor: torrents=%#v", got)
	}
	close(hold)
	if err := replacementService(t, app).ReconcileRemoval(context.Background(), original.ID); err != nil {
		t.Fatal(err)
	}
	if outcome, _ = repo.GetReplacementOutcome(original.ID); outcome.RemovalState != "confirmed" {
		t.Fatalf("outcome after reconciliation=%#v", outcome)
	}
	if successor, _ := repo.GetAttempt(outcome.SuccessorAttemptID); successor.State != fulfillment.AttemptQueued || successor.DownloaderHash != goodHash {
		t.Fatalf("recovered successor=%#v, want queued after confirmed removal", successor)
	}
}

func TestReplacementRemoveAcknowledgedButStillListedStaysPending(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	original := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:stale-remove", badHash)
	activateReplacementAttempt(t, app, original)
	repo := fulfillment.NewRepository(app.DB.DB)
	addReplacementCandidate(t, app, repo, original, goodHash, 1, []string{"alternate"})
	markHealthFailed(t, repo, app, original, "zero_progress")
	app.QBit.SetDeleteLeavesTorrent(true)

	result, err := replacementService(t, app).Replace(context.Background(), original.ID, fulfillment.ActorSystem, "stale-remove")
	if err == nil || result == nil {
		t.Fatalf("result=%#v err=%v, want unresolved removal", result, err)
	}
	outcome, err := repo.GetReplacementOutcome(original.ID)
	if err != nil || outcome.RemovalState == "confirmed" {
		t.Fatalf("outcome=%#v err=%v, want non-confirmed removal", outcome, err)
	}
	if adds := app.QBit.Adds(); len(adds) != 0 {
		t.Fatalf("adds=%v, successor must remain pending while old hash is listed", adds)
	}
	if successor, err := repo.GetAttempt(outcome.SuccessorAttemptID); err != nil || successor.State != fulfillment.AttemptPending {
		t.Fatalf("successor=%#v err=%v, want pending", successor, err)
	}
}

func TestReplacementAddThenLocalCrashRecoversWithoutDuplicateAdd(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	original := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:add-crash", badHash)
	activateReplacementAttempt(t, app, original)
	repo := fulfillment.NewRepository(app.DB.DB)
	addReplacementCandidate(t, app, repo, original, goodHash, 1, []string{"alternate"})
	markHealthFailed(t, repo, app, original, "zero_progress")

	decision, err := app.Fulfillment.ReplaceFailedAttempt(fulfillment.ReplacementCommand{AttemptID: original.ID, ClassificationReason: "zero_progress", Actor: fulfillment.ActorSystem})
	if err != nil || decision.Successor == nil {
		t.Fatalf("decision=%#v err=%v", decision, err)
	}
	if _, err := app.DB.Exec(`CREATE TRIGGER fail_replacement_queue BEFORE UPDATE ON fulfillment_download_attempts
		WHEN NEW.id = ` + fmt.Sprint(decision.Successor.ID) + ` BEGIN SELECT RAISE(FAIL, 'simulated local crash'); END`); err != nil {
		t.Fatal(err)
	}
	if err := replacementService(t, app).ReconcileRemoval(context.Background(), original.ID); err == nil {
		t.Fatal("expected local queue failure after remote add")
	}
	if adds := app.QBit.Adds(); len(adds) != 1 || adds[0] != goodHash {
		t.Fatalf("adds=%v, want one successful remote add", adds)
	}
	if _, err := app.DB.Exec(`DROP TRIGGER fail_replacement_queue`); err != nil {
		t.Fatal(err)
	}

	app.Restart(t)
	if err := replacementService(t, app).ReconcileRemoval(context.Background(), original.ID); err != nil {
		t.Fatal(err)
	}
	if adds := app.QBit.Adds(); len(adds) != 1 {
		t.Fatalf("restart duplicate add: %v", adds)
	}
	outcome, err := fulfillment.NewRepository(app.DB.DB).GetReplacementOutcome(original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if successor, err := fulfillment.NewRepository(app.DB.DB).GetAttempt(outcome.SuccessorAttemptID); err != nil || successor.State != fulfillment.AttemptQueued || successor.DownloaderHash != goodHash {
		t.Fatalf("successor=%#v err=%v, want recovered queued successor", successor, err)
	}
}

func TestReplacementConcurrentAndManualResumeDoNotDuplicateSuccessor(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	original := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:concurrent", badHash)
	activateReplacementAttempt(t, app, original)
	repo := fulfillment.NewRepository(app.DB.DB)
	addReplacementCandidate(t, app, repo, original, goodHash, 1, []string{"alternate"})
	markHealthFailed(t, repo, app, original, "zero_progress")
	service := replacementService(t, app)

	var wg sync.WaitGroup
	results := make(chan *fulfillment.ReplacementResult, 6)
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := service.Replace(context.Background(), original.ID, fulfillment.ActorSystem, "concurrent-replace")
			results <- result
			errs <- err
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var successorID int64
	for result := range results {
		if result.Successor == nil {
			t.Fatalf("replacement result lacks successor: %#v", result)
		}
		if successorID == 0 {
			successorID = result.Successor.ID
		}
		if successorID != result.Successor.ID {
			t.Fatalf("successor changed: got %d want %d", result.Successor.ID, successorID)
		}
	}
	if adds := app.QBit.Adds(); len(adds) != 1 || adds[0] != goodHash {
		t.Fatalf("successor adds=%v, want exactly one %s", adds, goodHash)
	}
	attempts, err := repo.ListAttemptsByIntent(original.IntentID)
	if err != nil || len(attempts) != 2 {
		t.Fatalf("attempts=%#v err=%v", attempts, err)
	}

	// An operator can re-add the condemned hash outside ArrGo. It remains
	// terminal locally and replay cannot allocate another successor.
	app.QBit.AddTorrent(badHash, "manual resume", "/downloads", "movies")
	app.QBit.SetTags(badHash, []string{fulfillment.OwnershipTag})
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, torrent := range app.QBit.Torrents() {
		if torrent.Hash == badHash {
			t.Fatalf("manual resumed blacklisted torrent was not removed: %v", app.QBit.Torrents())
		}
	}
	result, err := service.Replace(context.Background(), original.ID, fulfillment.Actor("user:test"), "manual-resume-race")
	if err != nil || result.Successor == nil || result.Successor.ID != successorID {
		t.Fatalf("manual resume result=%#v err=%v", result, err)
	}
	attempts, err = repo.ListAttemptsByIntent(original.IntentID)
	if err != nil || len(attempts) != 2 {
		t.Fatalf("manual resume duplicated attempts=%#v err=%v", attempts, err)
	}
}

func TestManualBlacklistedRemovalRequiresFreshAbsenceBeforeConfirming(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	original := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:manual-confirm", badHash)
	activateReplacementAttempt(t, app, original)
	repo := fulfillment.NewRepository(app.DB.DB)
	addReplacementCandidate(t, app, repo, original, goodHash, 1, []string{"alternate"})
	markHealthFailed(t, repo, app, original, "zero_progress")

	decision, err := app.Fulfillment.ReplaceFailedAttempt(fulfillment.ReplacementCommand{
		AttemptID: original.ID, ClassificationReason: "zero_progress", Actor: fulfillment.ActorSystem,
	})
	if err != nil || decision.Successor == nil {
		t.Fatalf("decision=%#v err=%v", decision, err)
	}
	app.QBit.SetTags(badHash, []string{fulfillment.OwnershipTag})
	app.QBit.SetDeleteLeavesTorrent(true)

	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	outcome, err := repo.GetReplacementOutcome(original.ID)
	if err != nil || outcome.RemovalState != "unknown" || outcome.LastError == "" {
		t.Fatalf("outcome=%#v err=%v, want unresolved removal evidence", outcome, err)
	}
	if successor, err := repo.GetAttempt(decision.Successor.ID); err != nil || successor.State != fulfillment.AttemptPending {
		t.Fatalf("successor=%#v err=%v, want pending successor", successor, err)
	}
}

func TestReplacementRejectsMismatchedPersistedMagnet(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	original := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:mismatch", badHash)
	activateReplacementAttempt(t, app, original)
	repo := fulfillment.NewRepository(app.DB.DB)
	entry := addReplacementCandidate(t, app, repo, original, goodHash, 1, []string{"alternate"})
	entry.Raw = fmt.Sprintf(`[{"name":"wrong","magnet":"magnet:?xt=urn:btih:%s"}]`, badHash)
	if err := repo.UpsertReservoirEntry(entry); err != nil {
		t.Fatal(err)
	}
	markHealthFailed(t, repo, app, original, "zero_progress")

	result, err := replacementService(t, app).Replace(context.Background(), original.ID, fulfillment.ActorSystem, "mismatch")
	if err != nil || result.Successor != nil || result.Outcome.SelectionState != "exhausted" || result.Outcome.LastError == "" {
		t.Fatalf("result=%#v err=%v, want durable provenance rejection", result, err)
	}
	if adds := app.QBit.Adds(); len(adds) != 0 {
		t.Fatalf("adds=%v, mismatched persisted magnet must not be added", adds)
	}
}

func TestReplacementHealthTimelineAutomaticallyAllocatesSuccessor(t *testing.T) {
	policy := fulfillment.HealthPolicy{Version: 9, MetadataGrace: time.Minute, PeerDiscoveryGrace: time.Minute,
		ThroughputWindow: time.Minute, NoProgressWindow: time.Minute, ProgressMinBytes: 100,
		TargetETA: 45 * time.Minute, NormalETACap: 2 * time.Hour, NormalETASustain: time.Minute,
		HardETACap: 6 * time.Hour, HardETASustain: time.Minute, AvailabilitySustain: time.Minute,
		NextEvaluationInterval: time.Minute, SwitchMargin: 15, SwitchDwell: time.Minute, SwitchCooldown: time.Minute,
		MaxSwitchAttempts: 3, SwitchWindow: 30 * time.Minute, TrialObservation: time.Minute}
	app := NewAppWithHealthPolicy(t, "replacement-api-key", policy)
	original := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:automatic", badHash)
	app.QBit.AddTorrent(original.DownloaderHash, "Replacement Test", "/downloads", "movies")
	repo := fulfillment.NewRepository(app.DB.DB)
	addReplacementCandidate(t, app, repo, original, goodHash, 1, []string{"alternate"})
	steps := []struct {
		advance time.Duration
		torrent Torrent
	}{
		{0, Torrent{State: "downloading", Progress: .1, NumLeechs: 8, NumComplete: 999}},
		{2 * time.Minute, Torrent{State: "stalledDL", Progress: .1, NumLeechs: 8, NumComplete: 999}},
		{time.Minute, Torrent{State: "stalledDL", Progress: .1, NumLeechs: 8, NumComplete: 999}},
	}
	for _, step := range steps {
		app.Clock.Advance(step.advance)
		app.QBit.SetTelemetry(original.DownloaderHash, step.torrent)
		if err := app.Reconciler.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	attempts, err := repo.ListAttemptsByIntent(original.IntentID)
	if err != nil || len(attempts) != 2 || attempts[0].State != fulfillment.AttemptFailed || attempts[1].InfoHash != goodHash {
		t.Fatalf("automatic replacement attempts=%#v err=%v", attempts, err)
	}
}

func TestDownloaderReconciliationExternalDeletionReplacesOrSchedulesRetry(t *testing.T) {
	t.Run("previously failed missing attempt recovers on later reconciliation", func(t *testing.T) {
		app := NewApp(t, "replacement-api-key")
		original := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:previously-failed-missing", badHash)
		repo := fulfillment.NewRepository(app.DB.DB)
		if _, _, err := app.Fulfillment.ApplyAttemptTransition(fulfillment.TransitionCommand{
			EntityID: original.ID, To: fulfillment.AttemptFailed.State(), Reason: fulfillment.ReasonAttemptFailedMissing, Actor: fulfillment.ActorSystem,
		}); err != nil {
			t.Fatalf("persist missing failure: %v", err)
		}
		addReplacementCandidate(t, app, repo, original, goodHash, 1, []string{"alternate"})

		processReconciliation(t, app)

		attempts, err := repo.ListAttemptsByIntent(original.IntentID)
		if err != nil || len(attempts) != 2 {
			t.Fatalf("attempts=%#v err=%v, want failed original and one successor", attempts, err)
		}
		if attempts[1].State != fulfillment.AttemptQueued || attempts[1].InfoHash != goodHash {
			t.Fatalf("successor=%#v, want queued alternate", attempts[1])
		}
		if adds := app.QBit.Adds(); len(adds) != 1 || adds[0] != goodHash {
			t.Fatalf("adds=%v, want exactly one alternate add", adds)
		}

		app.Restart(t)
		if err := app.Reconciler.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		if adds := app.QBit.Adds(); len(adds) != 1 {
			t.Fatalf("restart duplicated replacement add: %v", adds)
		}
	})

	t.Run("replacement survives restart without duplicate add", func(t *testing.T) {
		app := NewApp(t, "replacement-api-key")
		original := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:external-delete", badHash)
		activateReplacementAttempt(t, app, original)
		repo := fulfillment.NewRepository(app.DB.DB)
		addReplacementCandidate(t, app, repo, original, goodHash, 1, []string{"alternate"})
		app.QBit.RemoveTorrent(original.DownloaderHash)

		app.Restart(t)
		reconcileUntilMissingConfirmed(t, app)

		repo = fulfillment.NewRepository(app.DB.DB)
		attempts, err := repo.ListAttemptsByIntent(original.IntentID)
		if err != nil || len(attempts) != 2 {
			t.Fatalf("attempts=%#v err=%v, want failed original and one successor", attempts, err)
		}
		if attempts[0].State != fulfillment.AttemptFailed || attempts[0].Reason != fulfillment.ReasonAttemptFailedMissing {
			t.Fatalf("original=%#v, want failed missing", attempts[0])
		}
		if attempts[1].State != fulfillment.AttemptQueued || attempts[1].InfoHash != goodHash {
			t.Fatalf("successor=%#v, want queued alternate", attempts[1])
		}
		if deletes := app.QBit.Deletes(); len(deletes) != 1 || deletes[0].DeleteFiles {
			t.Fatalf("deletes=%#v, want one data-preserving removal", deletes)
		}
		if adds := app.QBit.Adds(); len(adds) != 1 || adds[0] != goodHash {
			t.Fatalf("adds=%v, want exactly one alternate add", adds)
		}

		app.Restart(t)
		if err := app.Reconciler.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		if adds := app.QBit.Adds(); len(adds) != 1 {
			t.Fatalf("restart duplicated replacement add: %v", adds)
		}
	})

	t.Run("empty reservoir schedules bounded retry", func(t *testing.T) {
		app := NewApp(t, "replacement-api-key")
		original := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:external-delete-exhausted", badHash)
		activateReplacementAttempt(t, app, original)
		app.QBit.RemoveTorrent(original.DownloaderHash)

		reconcileUntilMissingConfirmed(t, app)

		repo := fulfillment.NewRepository(app.DB.DB)
		state, err := repo.GetRetryState(original.IntentID)
		if err != nil || state.FailureClass != fulfillment.RetryNoResults || state.NextAction != "search" {
			t.Fatalf("retry state=%#v err=%v, want bounded no-results search", state, err)
		}
		if adds := app.QBit.Adds(); len(adds) != 0 {
			t.Fatalf("adds=%v, exhausted replacement must not add a torrent", adds)
		}
	})
}

func activateReplacementAttempt(t *testing.T, app *App, attempt *fulfillment.DownloadAttempt) {
	t.Helper()
	app.QBit.AddTorrent(attempt.DownloaderHash, "Replacement Test", "/downloads", "movies")
	if _, _, err := app.Fulfillment.ApplyAttemptTransition(fulfillment.TransitionCommand{EntityID: attempt.ID, To: fulfillment.AttemptActive.State(), Reason: fulfillment.ReasonAttemptObservedActive, Actor: fulfillment.ActorSystem}); err != nil {
		t.Fatal(err)
	}
}

func addReplacementCandidate(t *testing.T, app *App, repo *fulfillment.Repository, attempt *fulfillment.DownloadAttempt, hash string, rank int, indexers []string) *fulfillment.CandidateReservoirEntry {
	t.Helper()
	runs, err := repo.ListSearchRunsByIntent(attempt.IntentID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs=%#v err=%v", runs, err)
	}
	magnet := fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=%s", hash, hash)
	raw := fmt.Sprintf(`[{"name":%q,"magnet":%q}]`, hash, magnet)
	candidate := &fulfillment.ReleaseCandidate{SearchRunID: runs[0].ID, InfoHash: hash, Indexer: indexers[0], Sources: []fulfillment.SourceReference{}, Title: hash, Raw: raw, Accepted: true, Rank: rank}
	if err := repo.CreateCandidate(candidate); err != nil {
		t.Fatal(err)
	}
	entry := &fulfillment.CandidateReservoirEntry{IntentID: attempt.IntentID, InfoHash: hash, SourceCandidateID: candidate.ID, Title: hash,
		Indexers: indexers, Sources: []fulfillment.SourceReference{}, Raw: raw, Accepted: true, Rank: rank, PolicyVersion: 1, FirstSeenAt: app.Clock.Now(), LastSeenAt: app.Clock.Now()}
	if err := repo.UpsertReservoirEntry(entry); err != nil {
		t.Fatal(err)
	}
	return entry
}

func replacementHash(label string) string {
	return fmt.Sprintf("%x", sha1.Sum([]byte(label)))
}

func base32Hash(hexHash string) string {
	bytes, err := hex.DecodeString(hexHash)
	if err != nil {
		panic(err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(bytes)
}

func markHealthFailed(t *testing.T, repo *fulfillment.Repository, app *App, attempt *fulfillment.DownloadAttempt, reason string) {
	t.Helper()
	now := app.Clock.Now()
	_, err := repo.RecordAttemptHealth(&fulfillment.AttemptObservation{AttemptID: attempt.ID, Status: fulfillment.ObservationPresent, Torrent: downloader.Torrent{Hash: attempt.InfoHash}, ObservedAt: now},
		&fulfillment.AttemptHealth{AttemptID: attempt.ID, State: "failed", Reason: reason, PolicyVersion: 1, ObservedAt: now, DecidedAt: now, NextEvaluationAt: now, GraceOriginAt: now}, fulfillment.AttemptHealthSampleLimit)
	if err != nil {
		t.Fatal(err)
	}
}

func replacementService(t *testing.T, app *App) *fulfillment.ReplacementService {
	t.Helper()
	client, err := downloader.NewQBittorrentClient(app.QBit.URL(), "replacement-api-key")
	if err != nil {
		t.Fatal(err)
	}
	service, err := fulfillment.NewReplacementService(fulfillment.NewRepository(app.DB.DB), app.Fulfillment, client)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func TestReplacementRetainsTorrentSharedWithAnotherIntentsLiveAttempt(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	original := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:shared", badHash)
	activateReplacementAttempt(t, app, original)
	repo := fulfillment.NewRepository(app.DB.DB)
	addReplacementCandidate(t, app, repo, original, goodHash, 1, []string{"alternate"})
	markHealthFailed(t, repo, app, original, "zero_progress")
	other := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:shared-other", replacementHash("other"))
	if _, err := app.DB.DB.Exec(`UPDATE fulfillment_download_attempts SET info_hash = ?, downloader_hash = ? WHERE id = ?`, badHash, badHash, other.ID); err != nil {
		t.Fatal(err)
	}

	result, err := replacementService(t, app).Replace(context.Background(), original.ID, fulfillment.ActorSystem, "shared")
	if !errors.Is(err, fulfillment.ErrAttemptInFlightElsewhere) || result == nil {
		t.Fatalf("result=%#v err=%v, want removal retained for the other intent", result, err)
	}
	if deletes := app.QBit.Deletes(); len(deletes) != 0 {
		t.Fatalf("deletes=%#v, shared torrent must not be removed", deletes)
	}
	if outcome, err := repo.GetReplacementOutcome(original.ID); err != nil || outcome.RemovalState == "confirmed" {
		t.Fatalf("outcome=%#v err=%v, want unconfirmed removal", outcome, err)
	}
}

func TestOperatorBlocklistReplacesAHealthyDownload(t *testing.T) {
	app := NewApp(t, "replacement-api-key")
	original := seedQueuedReconciliationAttempt(t, app, "tmdb:replacement:blocklist", badHash)
	activateReplacementAttempt(t, app, original)
	repo := fulfillment.NewRepository(app.DB.DB)
	addReplacementCandidate(t, app, repo, original, base32Hash(badHash), 1, []string{"first-indexer"})
	want := addReplacementCandidate(t, app, repo, original, goodHash, 2, []string{"alternate-indexer"})

	// No failed health: the operator says this release is wrong (a 214 GB batch, say).
	result, err := replacementService(t, app).Blocklist(context.Background(), original.ID, fulfillment.ActorSystem, "blocklist-once")
	if err != nil {
		t.Fatal(err)
	}
	if result.Successor == nil || result.Successor.CandidateID != want.SourceCandidateID || result.Blacklist.CanonicalHash != badHash {
		t.Fatalf("blocklist = %#v, want the release blacklisted and the alternate started", result)
	}
}
