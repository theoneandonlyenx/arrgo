package fulfillment

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

type stubTVProvider struct{ eps []parser.EpisodeDescriptor }

func (s *stubTVProvider) EpisodesFor(*Intent) ([]parser.EpisodeDescriptor, error) { return s.eps, nil }

type stubEpisode struct{ season, episode int }

func (s stubEpisode) SeasonNumber() int           { return s.season }
func (s stubEpisode) EpisodeNumber() int          { return s.episode }
func (s stubEpisode) AbsoluteNumber() (int, bool) { return 0, false }
func (s stubEpisode) AirDate() string             { return "" }
func (s stubEpisode) IsSpecial() bool             { return false }
func (s stubEpisode) YearEpisode() (int, int)     { return 0, 0 }

type verificationClient struct {
	torrent     downloader.Torrent
	files       []downloader.FileInfo
	inspectErr  error
	getFilesErr error
	removed     []string
}

func (c *verificationClient) Name() string                                             { return "verification-test" }
func (c *verificationClient) Capabilities() downloader.Capabilities                    { return downloader.Capabilities{} }
func (c *verificationClient) Probe(context.Context) error                              { return nil }
func (c *verificationClient) Add(context.Context, string, downloader.AddOptions) error { return nil }
func (c *verificationClient) Inspect(context.Context, string) (*downloader.Torrent, error) {
	if c.inspectErr != nil {
		return nil, c.inspectErr
	}
	return &c.torrent, nil
}
func (c *verificationClient) List(context.Context, downloader.ListFilter) ([]downloader.Torrent, error) {
	return nil, nil
}
func (c *verificationClient) GetFiles(context.Context, string) ([]downloader.FileInfo, error) {
	if c.getFilesErr != nil {
		return nil, c.getFilesErr
	}
	return c.files, nil
}
func (c *verificationClient) Remove(_ context.Context, hash string, _ downloader.RemoveOptions) error {
	c.removed = append(c.removed, hash)
	return nil
}
func (c *verificationClient) Pause(context.Context, ...string) error      { return nil }
func (c *verificationClient) Resume(context.Context, ...string) error     { return nil }
func (c *verificationClient) Recheck(context.Context, ...string) error    { return nil }
func (c *verificationClient) Reannounce(context.Context, ...string) error { return nil }
func (c *verificationClient) SetQueuePriority(context.Context, string, downloader.QueuePriority) error {
	return nil
}
func (c *verificationClient) SetFilePriority(context.Context, string, []int, downloader.FilePriority) error {
	return nil
}
func (c *verificationClient) Trackers(context.Context, string) ([]downloader.TrackerStatus, error) {
	return nil, nil
}

func newVerificationFixture(t *testing.T) (*Repository, *Engine, *fakeClock, *Scheduler, *ContentVerifier, *verificationClient, string, *DownloadAttempt) {
	return newVerificationFixtureWithCandidate(t, MediaTypeMovie, true)
}

func newVerificationFixtureFor(t *testing.T, mediaType MediaType) (*Repository, *Engine, *fakeClock, *Scheduler, *ContentVerifier, *verificationClient, string, *DownloadAttempt) {
	return newVerificationFixtureWithCandidate(t, mediaType, true)
}

func newVerificationFixtureWithoutCandidate(t *testing.T) (*Repository, *Engine, *fakeClock, *Scheduler, *ContentVerifier, *verificationClient, string, *DownloadAttempt) {
	return newVerificationFixtureWithCandidate(t, MediaTypeMovie, false)
}

func newVerificationFixtureWithCandidate(t *testing.T, mediaType MediaType, withCandidate bool) (*Repository, *Engine, *fakeClock, *Scheduler, *ContentVerifier, *verificationClient, string, *DownloadAttempt) {
	t.Helper()
	repo, engine, clock, _ := newEngineFixture(t)
	root := t.TempDir()
	client := &verificationClient{}
	intent := newIntent(mediaType, "verification")
	intent.State = IntentVerifying
	intent.Reason = ReasonIntentCreated
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	intent.Title, intent.Year = "Test Movie", 2026
	if err := repo.UpdateIntent(intent); err != nil {
		t.Fatal(err)
	}
	var candidateID int64
	if withCandidate {
		run := seedSearchRun(t, repo, intent, SearchCompleted)
		candidate := &ReleaseCandidate{SearchRunID: run.ID, InfoHash: "verify-hash", Indexer: "test", Title: "Test Movie 2026", Accepted: true}
		if err := repo.CreateCandidate(candidate); err != nil {
			t.Fatal(err)
		}
		candidateID = candidate.ID
	}
	attempt := &DownloadAttempt{IntentID: intent.ID, CandidateID: candidateID, AttemptNumber: 1, InfoHash: "verify-hash", DownloaderHash: "verify-hash", State: AttemptAwaitingVerification, Reason: ReasonAttemptCreated, PolicyVersion: 1}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	client.torrent = downloader.Torrent{Hash: attempt.DownloaderHash, State: downloader.StateSeeding, Progress: 1, ContentPath: root, SavePath: root}
	policy := VerificationPolicy{Version: 1, MinimumBytes: 4, AllowedExtensions: []string{".mkv"}, StabilityDelay: time.Second}
	verifier, err := NewContentVerifier(repo, engine, client, clock, policy)
	if err != nil {
		t.Fatal(err)
	}
	scheduler := NewScheduler(repo, clock)
	if err := verifier.Register(scheduler); err != nil {
		t.Fatal(err)
	}
	return repo, engine, clock, scheduler, verifier, client, root, attempt
}

func TestContentVerifierAdvancesIntentToVerifyingAtVerificationStart(t *testing.T) {
	repo, _, _, scheduler, _, client, root, attempt := newVerificationFixture(t)
	intent, err := repo.GetIntent(attempt.IntentID)
	if err != nil {
		t.Fatal(err)
	}
	intent.State = IntentAttempting
	intent.Reason = ReasonCandidateSelected
	if err := repo.UpdateIntent(intent); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "Test.Movie.2026.mkv")
	if err := os.WriteFile(path, []byte("verified media"), 0o644); err != nil {
		t.Fatal(err)
	}
	client.files = []downloader.FileInfo{{Name: filepath.Base(path), Size: int64(len("verified media")), Progress: 1, IsSeed: true}}

	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptVerifying {
		t.Fatalf("attempt state = %s", got.State)
	}
	got, err := repo.GetIntent(attempt.IntentID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != IntentVerifying {
		t.Fatalf("intent state = %s, want verifying (import gate requires it)", got.State)
	}
}

// Verification must run even while automation is paused, or a completed
// attempt never reaches a terminal outcome.
func TestContentVerifierRunsWhileAutomationPaused(t *testing.T) {
	repo, _, clock, scheduler, _, client, root, attempt := newVerificationFixture(t)
	intent, err := repo.GetIntent(attempt.IntentID)
	if err != nil {
		t.Fatal(err)
	}
	intent.State = IntentAttempting
	intent.Reason = ReasonCandidateSelected
	if err := repo.UpdateIntent(intent); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "Test.Movie.2026.mkv")
	if err := os.WriteFile(path, []byte("verified media"), 0o644); err != nil {
		t.Fatal(err)
	}
	client.files = []downloader.FileInfo{{Name: filepath.Base(path), Size: int64(len("verified media")), Progress: 1, IsSeed: true}}

	if err := repo.PauseAutomation(attempt.IntentID, "user:1", "paused_by_user", clock.Now()); err != nil {
		t.Fatal(err)
	}

	processed, err := scheduler.ProcessDue(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if processed == 0 {
		t.Fatal("verification work item was not claimed while automation was paused")
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptVerifying {
		t.Fatalf("attempt state = %s, want verifying: pausing automation must not strand a verification already in flight", got.State)
	}
}

func TestContentVerifierSchedulesRetryAfterTerminalRejection(t *testing.T) {
	repo, _, _, _, verifier, client, _, attempt := newVerificationFixture(t)
	var scheduled []int64
	verifier.SetRetryScheduler(func(id int64) error { scheduled = append(scheduled, id); return nil })
	client.inspectErr = &downloader.Error{Kind: downloader.ErrKindNotFound, Op: "inspect", Msg: "torrent not found"}

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	intent, err := repo.GetIntent(attempt.IntentID)
	if err != nil {
		t.Fatal(err)
	}
	if intent.State != IntentAttempting {
		t.Fatalf("intent state = %s, want attempting (recoverable via retry)", intent.State)
	}
	if len(scheduled) != 1 || scheduled[0] != attempt.IntentID {
		t.Fatalf("retry scheduled = %#v, want [%d]", scheduled, attempt.IntentID)
	}
}

// A finished torrent that qBittorrent is still moving or rechecking has files
// in flux: verification waits instead of reading or rejecting them.
func TestContentVerifierDefersWhileTorrentFilesSettle(t *testing.T) {
	for _, state := range []downloader.TorrentState{downloader.StateMoving, downloader.StateChecking} {
		t.Run(string(state), func(t *testing.T) {
			repo, _, _, _, verifier, client, _, attempt := newVerificationFixture(t)
			client.torrent.State = state
			if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
				t.Fatal(err)
			}
			if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptVerifying {
				t.Fatalf("attempt state = %s, want verifying while files settle", got.State)
			}
			if last, err := repo.LatestVerificationResult(attempt.ID); err != nil || last.Status != "downloader_settling" {
				t.Fatalf("latest result = %#v, err = %v", last, err)
			}
		})
	}
}

// Verification's intent-side idempotency keys must be per attempt: an
// intent-only key collides on the second attempt and Verify fails forever.
func TestContentVerifierReturnsIntentToAttemptingAcrossMultipleAttempts(t *testing.T) {
	repo, _, _, _, verifier, client, _, attempt := newVerificationFixture(t)
	verifier.SetRetryScheduler(func(int64) error { return nil })
	client.inspectErr = &downloader.Error{Kind: downloader.ErrKindNotFound, Op: "inspect", Msg: "torrent not found"}

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatalf("first attempt verify: %v", err)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptFailed {
		t.Fatalf("first attempt state = %s, want failed", got.State)
	}

	intent, err := repo.GetIntent(attempt.IntentID)
	if err != nil {
		t.Fatal(err)
	}
	if intent.State != IntentAttempting {
		t.Fatalf("intent state after first rejection = %s, want attempting", intent.State)
	}
	intent.State = IntentVerifying
	intent.Reason = ReasonAttemptObservedComplete
	if err := repo.UpdateIntent(intent); err != nil {
		t.Fatal(err)
	}

	second := &DownloadAttempt{IntentID: attempt.IntentID, CandidateID: attempt.CandidateID, AttemptNumber: 2, InfoHash: "verify-hash-2", DownloaderHash: "verify-hash-2", State: AttemptVerifying, Reason: ReasonAttemptCreated, PolicyVersion: 1}
	if err := repo.CreateAttempt(second); err != nil {
		t.Fatal(err)
	}

	if err := verifier.Verify(context.Background(), second.ID, nil); err != nil {
		t.Fatalf("second attempt verify: %v (must not collide with the first attempt's idempotency key)", err)
	}
	if got, _ := repo.GetAttempt(second.ID); got.State != AttemptFailed {
		t.Fatalf("second attempt state = %s, want failed", got.State)
	}
	intent, err = repo.GetIntent(attempt.IntentID)
	if err != nil {
		t.Fatal(err)
	}
	if intent.State != IntentAttempting {
		t.Fatalf("intent state after second rejection = %s, want attempting (must not be stranded verifying)", intent.State)
	}
}

func TestContentVerifierRecoversStuckAttemptingIntents(t *testing.T) {
	repo, engine, clock, _ := newEngineFixture(t)
	stuck := newIntent(MediaTypeMovie, "stuck")
	stuck.State = IntentAttempting
	if err := repo.CreateIntent(stuck); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateAttempt(&DownloadAttempt{IntentID: stuck.ID, AttemptNumber: 1, InfoHash: "h1", DownloaderHash: "h1", State: AttemptFailed, Reason: ReasonAttemptVerificationFailed, PolicyVersion: 1}); err != nil {
		t.Fatal(err)
	}
	live := newIntent(MediaTypeMovie, "live")
	live.State = IntentAttempting
	if err := repo.CreateIntent(live); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateAttempt(&DownloadAttempt{IntentID: live.ID, AttemptNumber: 1, InfoHash: "h2", DownloaderHash: "h2", State: AttemptPending, Reason: ReasonAttemptCreated, PolicyVersion: 1}); err != nil {
		t.Fatal(err)
	}

	verifier, err := NewContentVerifier(repo, engine, &verificationClient{}, clock, VerificationPolicy{Version: 1, MinimumBytes: 4, AllowedExtensions: []string{".mkv"}, StabilityDelay: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	var recovered []int64
	verifier.SetRetryScheduler(func(id int64) error { recovered = append(recovered, id); return nil })

	n, err := verifier.RecoverStuckIntents()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(recovered) != 1 || recovered[0] != stuck.ID {
		t.Fatalf("recovered = %d ids %#v, want 1 (%d)", n, recovered, stuck.ID)
	}
}

func TestContentVerifierRequiresTwoStableProtocolAndFilesystemObservations(t *testing.T) {
	repo, _, clock, scheduler, _, client, root, attempt := newVerificationFixture(t)
	path := filepath.Join(root, "Test.Movie.2026.mkv")
	if err := os.WriteFile(path, []byte("verified media"), 0o644); err != nil {
		t.Fatal(err)
	}
	client.files = []downloader.FileInfo{{Name: filepath.Base(path), Size: int64(len("verified media")), Progress: 1, IsSeed: true}}
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptVerifying {
		t.Fatalf("first observation state = %s", got.State)
	}
	if result, err := repo.LatestVerificationResult(attempt.ID); err != nil || result.Status != "stable_observation" {
		t.Fatalf("first result = %#v, %v", result, err)
	}
	// A restarted runtime recovers the active verification work from SQLite.
	restarted := NewScheduler(repo, clock)
	verifier, err := NewContentVerifier(repo, NewEngine(repo, clock, nil), client, clock, VerificationPolicy{Version: 1, MinimumBytes: 4, AllowedExtensions: []string{".mkv"}, StabilityDelay: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := verifier.Register(restarted); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Second)
	if _, err := restarted.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptVerified {
		t.Fatalf("second observation state = %s", got.State)
	}
	files, err := repo.ListVerifiedMediaByIntent(attempt.IntentID)
	if err != nil || len(files) != 1 || files[0].Path != path {
		t.Fatalf("verified files = %#v, %v", files, err)
	}
}

func TestContentVerifierRejectsTraversalAndCancellationWithoutFalseSuccess(t *testing.T) {
	repo, _, _, scheduler, verifier, client, root, attempt := newVerificationFixture(t)
	if err := os.WriteFile(filepath.Join(root, "Test.Movie.2026.mkv"), []byte("verified media"), 0o644); err != nil {
		t.Fatal(err)
	}
	client.files = []downloader.FileInfo{{Name: "../Test.Movie.2026.mkv", Size: int64(len("verified media")), Progress: 1, IsSeed: true}}
	if _, err := scheduler.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptFailed {
		t.Fatalf("traversal state = %s", got.State)
	}
	if result, err := repo.LatestVerificationResult(attempt.ID); err != nil || result.Status != "no_valid_media_file" {
		t.Fatalf("traversal result = %#v, %v", result, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := verifier.Verify(ctx, attempt.ID, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled verify error = %v", err)
	}
	if files, err := repo.ListVerifiedMediaByIntent(attempt.IntentID); err != nil || len(files) != 0 {
		t.Fatalf("cancelled verification created media: %#v, %v", files, err)
	}
}

func TestContentVerifierClassifiesTypedTorrentAbsenceAsTerminalNotComplete(t *testing.T) {
	repo, _, _, _, verifier, client, _, attempt := newVerificationFixture(t)
	client.inspectErr = &downloader.Error{Kind: downloader.ErrKindNotFound, Op: "inspect", Msg: "torrent not found"}

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	result, err := repo.LatestVerificationResult(attempt.ID)
	if err != nil || result.Status != "downloader_not_complete" {
		t.Fatalf("absence result = %#v, %v", result, err)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptFailed {
		t.Fatalf("absence state = %s", got.State)
	}
}

// reverifyHash is a valid 40-hex BTIH so the persisted magnet provenance in
// the reservoir matches the candidate by canonical hash.
const reverifyHash = "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"

// newReverifyFixture seeds a verifying intent whose terminal rejection can be
// re-verified in place: candidate, accepted reservoir entry with magnet
// provenance, and a fresh awaiting-verification attempt on the same torrent.
func newReverifyFixture(t *testing.T) (*Repository, *Engine, *fakeClock, *ContentVerifier, *verificationClient, *DownloadAttempt) {
	t.Helper()
	repo, engine, clock, _ := newEngineFixture(t)
	root := t.TempDir()
	client := &verificationClient{}
	intent := newIntent(MediaTypeMovie, "reverify")
	intent.State = IntentVerifying
	intent.Reason = ReasonIntentCreated
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	intent.Title, intent.Year = "Test Movie", 2026
	if err := repo.UpdateIntent(intent); err != nil {
		t.Fatal(err)
	}
	run := seedSearchRun(t, repo, intent, SearchCompleted)
	candidate := &ReleaseCandidate{SearchRunID: run.ID, InfoHash: reverifyHash, Indexer: "test", Title: "Test Movie 2026", Accepted: true}
	if err := repo.CreateCandidate(candidate); err != nil {
		t.Fatal(err)
	}
	if err := seedReverifyReservoir(t, repo, clock, intent.ID, candidate.ID); err != nil {
		t.Fatal(err)
	}
	attempt := &DownloadAttempt{IntentID: intent.ID, CandidateID: candidate.ID, AttemptNumber: 1, InfoHash: reverifyHash, DownloaderHash: reverifyHash, State: AttemptAwaitingVerification, Reason: ReasonAttemptCreated, PolicyVersion: 1}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	client.torrent = downloader.Torrent{Hash: reverifyHash, State: downloader.StateSeeding, Progress: 1, ContentPath: root, SavePath: root}
	verifier, err := NewContentVerifier(repo, engine, client, clock, VerificationPolicy{Version: 1, MinimumBytes: 4, AllowedExtensions: []string{".mkv"}, StabilityDelay: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return repo, engine, clock, verifier, client, attempt
}

// newReverifyStuckFixture seeds an intent stranded at attempting whose failed
// verification attempt(s) can be re-verified against still-present content.
func newReverifyStuckFixture(t *testing.T, failedAttempts int) (*Repository, *Engine, *ContentVerifier, *verificationClient, int64) {
	t.Helper()
	repo, engine, clock, _ := newEngineFixture(t)
	client := &verificationClient{}
	intent := newIntent(MediaTypeMovie, "stuck-reverify")
	intent.State = IntentAttempting
	intent.Reason = ReasonCandidateSelected
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	intent.Title, intent.Year = "Test Movie", 2026
	if err := repo.UpdateIntent(intent); err != nil {
		t.Fatal(err)
	}
	run := seedSearchRun(t, repo, intent, SearchCompleted)
	candidate := &ReleaseCandidate{SearchRunID: run.ID, InfoHash: reverifyHash, Indexer: "test", Title: "Test Movie 2026", Accepted: true}
	if err := repo.CreateCandidate(candidate); err != nil {
		t.Fatal(err)
	}
	if err := seedReverifyReservoir(t, repo, clock, intent.ID, candidate.ID); err != nil {
		t.Fatal(err)
	}
	for number := 1; number <= failedAttempts; number++ {
		if err := repo.CreateAttempt(&DownloadAttempt{IntentID: intent.ID, CandidateID: candidate.ID, AttemptNumber: number, InfoHash: reverifyHash, DownloaderHash: reverifyHash, State: AttemptFailed, Reason: ReasonAttemptVerificationFailed, PolicyVersion: 1}); err != nil {
			t.Fatal(err)
		}
	}
	client.torrent = downloader.Torrent{Hash: reverifyHash, State: downloader.StateSeeding, Progress: 1}
	verifier, err := NewContentVerifier(repo, engine, client, clock, VerificationPolicy{Version: 1, MinimumBytes: 4, AllowedExtensions: []string{".mkv"}, StabilityDelay: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return repo, engine, verifier, client, intent.ID
}

func seedReverifyReservoir(t *testing.T, repo *Repository, clock *fakeClock, intentID, candidateID int64) error {
	t.Helper()
	return repo.UpsertReservoirEntry(&CandidateReservoirEntry{
		IntentID: intentID, InfoHash: reverifyHash, SourceCandidateID: candidateID, Accepted: true,
		Raw:            string(mustJSON(t, []indexer.Torrent{{Magnet: "magnet:?xt=urn:btih:" + reverifyHash}})),
		PolicyEvidence: []byte(`{}`),
		FirstSeenAt:    clock.Now(),
		LastSeenAt:     clock.Now(),
	})
}

func TestContentVerifierReverifiesPresentTorrentAfterTerminalRejection(t *testing.T) {
	repo, _, _, verifier, client, attempt := newReverifyFixture(t)
	var scheduled []int64
	verifier.SetRetryScheduler(func(id int64) error { scheduled = append(scheduled, id); return nil })
	client.files = []downloader.FileInfo{{Name: "../Test.Movie.2026.mkv", Size: 10, Progress: 1, IsSeed: true}}

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptFailed {
		t.Fatalf("source state = %s, want failed", got.State)
	}
	intent, err := repo.GetIntent(attempt.IntentID)
	if err != nil {
		t.Fatal(err)
	}
	if intent.State != IntentAttempting {
		t.Fatalf("intent state = %s, want attempting", intent.State)
	}
	if len(scheduled) != 0 {
		t.Fatalf("retry scheduled despite present content: %#v", scheduled)
	}
	attempts, err := repo.ListAttemptsByIntent(attempt.IntentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want source + re-verify successor", len(attempts))
	}
	successor := attempts[1]
	if successor.State != AttemptQueued || successor.DownloaderHash != reverifyHash || successor.InfoHash != reverifyHash {
		t.Fatalf("re-verify successor = %#v, want queued on the same torrent", successor)
	}
	if successor.AttemptNumber != attempt.AttemptNumber+1 {
		t.Fatalf("successor attempt number = %d, want %d", successor.AttemptNumber, attempt.AttemptNumber+1)
	}
}

func TestContentVerifierRecoversStuckIntentByReverifyingPresentTorrent(t *testing.T) {
	repo, _, verifier, _, intentID := newReverifyStuckFixture(t, 1)
	var scheduled []int64
	verifier.SetRetryScheduler(func(id int64) error { scheduled = append(scheduled, id); return nil })

	n, err := verifier.RecoverStuckIntents()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(scheduled) != 0 {
		t.Fatalf("recovered = %d scheduled %#v, want 1 recovered without re-search", n, scheduled)
	}
	attempts, err := repo.ListAttemptsByIntent(intentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 2 || attempts[1].State != AttemptQueued || attempts[1].DownloaderHash != reverifyHash {
		t.Fatalf("re-verify successor = %#v, want queued on the complete torrent", attempts)
	}
}

func TestContentVerifierPrefersCompletedFailedContentOverFreshReplacement(t *testing.T) {
	repo, _, verifier, _, intentID := newReverifyStuckFixture(t, 1)
	const replacementHash = "b1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"
	active := &DownloadAttempt{IntentID: intentID, CandidateID: 1, AttemptNumber: 2, InfoHash: replacementHash, DownloaderHash: replacementHash, State: AttemptQueued, Reason: ReasonAttemptAddSucceeded, PolicyVersion: 1}
	if err := repo.CreateAttempt(active); err != nil {
		t.Fatal(err)
	}

	recovered, err := verifier.RecoverCompletedVerificationFailures(context.Background(), map[string]downloader.Torrent{
		reverifyHash:    {Hash: reverifyHash, State: downloader.StateSeeding, Progress: 1},
		replacementHash: {Hash: replacementHash, State: downloader.StateDownloading, Progress: 0.01},
	})
	if err != nil {
		t.Fatal(err)
	}
	if recovered != 1 {
		t.Fatalf("recovered = %d, want 1", recovered)
	}
	got, err := repo.GetAttempt(active.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != AttemptSuperseded || got.Reason != ReasonAttemptSuperseded {
		t.Fatalf("replacement = %s/%s, want superseded", got.State, got.Reason)
	}
	attempts, err := repo.ListAttemptsByIntent(intentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 3 || attempts[2].State != AttemptQueued || attempts[2].DownloaderHash != reverifyHash {
		t.Fatalf("attempts = %#v, want re-verify successor on the completed torrent", attempts)
	}
}

func TestContentVerifierReverifyBudgetFallsBackToSearch(t *testing.T) {
	repo, _, verifier, _, intentID := newReverifyStuckFixture(t, 2)
	var scheduled []int64
	verifier.SetRetryScheduler(func(id int64) error { scheduled = append(scheduled, id); return nil })

	n, err := verifier.RecoverStuckIntents()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(scheduled) != 1 || scheduled[0] != intentID {
		t.Fatalf("recovered = %d scheduled %#v, want 1 recovered via search after budget", n, scheduled)
	}
	if attempts, err := repo.ListAttemptsByIntent(intentID); err != nil || len(attempts) != 2 {
		t.Fatalf("attempts = %d (%v), want no successor once the budget is exhausted", len(attempts), err)
	}
}

func TestContentVerifierRecoversStuckIntentViaSearchOnInspectFailure(t *testing.T) {
	repo, _, verifier, client, intentID := newReverifyStuckFixture(t, 1)
	client.inspectErr = errors.New("downloader down")
	var scheduled []int64
	verifier.SetRetryScheduler(func(id int64) error { scheduled = append(scheduled, id); return nil })

	n, err := verifier.RecoverStuckIntents()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(scheduled) != 1 || scheduled[0] != intentID {
		t.Fatalf("recovered = %d scheduled %#v, want 1 recovered via search after inspect failure", n, scheduled)
	}
	if attempts, _ := repo.ListAttemptsByIntent(intentID); len(attempts) != 1 {
		t.Fatalf("no successor may be created when the downloader is unreachable: %d attempts", len(attempts))
	}
}

func TestContentVerifierRejectionWithoutReservoirFallsBackToSearch(t *testing.T) {
	repo, _, _, _, verifier, client, root, attempt := newVerificationFixture(t)
	var scheduled []int64
	verifier.SetRetryScheduler(func(id int64) error { scheduled = append(scheduled, id); return nil })
	if err := os.WriteFile(filepath.Join(root, "Test.Movie.2026.mkv"), []byte("verified media"), 0o644); err != nil {
		t.Fatal(err)
	}
	client.files = []downloader.FileInfo{{Name: "../Test.Movie.2026.mkv", Size: int64(len("verified media")), Progress: 1, IsSeed: true}}

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	if len(scheduled) != 1 || scheduled[0] != attempt.IntentID {
		t.Fatalf("retry scheduled = %#v, want [%d]", scheduled, attempt.IntentID)
	}
	if attempts, _ := repo.ListAttemptsByIntent(attempt.IntentID); len(attempts) != 1 {
		t.Fatalf("no successor may be created without a reservoir candidate: %d attempts", len(attempts))
	}
}

func TestContentVerifierDoesNotPersistDownloaderCancellation(t *testing.T) {
	repo, _, _, _, verifier, client, _, attempt := newVerificationFixture(t)
	client.inspectErr = context.Canceled

	if err := verifier.Verify(context.Background(), attempt.ID, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("verification error = %v", err)
	}
	if _, err := repo.LatestVerificationResult(attempt.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancellation result = %v, want ErrNotFound", err)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptVerifying {
		t.Fatalf("cancellation state = %s", got.State)
	}
}

func TestContentVerifierUsesParentOfSingleFileContentPath(t *testing.T) {
	repo, _, _, _, verifier, client, root, attempt := newVerificationFixture(t)
	path := filepath.Join(root, "Test.Movie.2026.mkv")
	if err := os.WriteFile(path, []byte("verified media"), 0o644); err != nil {
		t.Fatal(err)
	}
	client.torrent.ContentPath = path
	client.files = []downloader.FileInfo{{Name: filepath.Base(path), Size: int64(len("verified media")), Progress: 1, IsSeed: true}}

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	result, err := repo.LatestVerificationResult(attempt.ID)
	if err != nil || result.Status != "stable_observation" || result.Path != path {
		t.Fatalf("single-file result = %#v, %v", result, err)
	}
}

func TestContentVerifierRequiresPersistedCandidateTitleForMovieConfidence(t *testing.T) {
	repo, _, _, _, verifier, client, root, attempt := newVerificationFixtureWithoutCandidate(t)
	path := filepath.Join(root, "Test.Movie.2026.mkv")
	if err := os.WriteFile(path, []byte("verified media"), 0o644); err != nil {
		t.Fatal(err)
	}
	client.files = []downloader.FileInfo{{Name: filepath.Base(path), Size: int64(len("verified media")), Progress: 1, IsSeed: true}}

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	result, err := repo.LatestVerificationResult(attempt.ID)
	if err != nil || result.Status != "movie_candidate_metadata_missing" {
		t.Fatalf("metadata result = %#v, %v", result, err)
	}
}

func TestContentVerifierPersistsEveryValidTVFileForCoverage(t *testing.T) {
	repo, _, _, _, verifier, client, root, attempt := newVerificationFixtureFor(t, MediaTypeEpisode)
	first := filepath.Join(root, "Test.Show.S01E01.mkv")
	second := filepath.Join(root, "Test.Show.S01E02.mkv")
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, []byte("verified media"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	client.files = []downloader.FileInfo{
		{Name: filepath.Base(first), Size: int64(len("verified media")), Progress: 1, IsSeed: true},
		{Name: filepath.Base(second), Size: int64(len("verified media")), Progress: 1, IsSeed: true},
	}
	verifier.SetEpisodeProvider(&stubTVProvider{eps: []parser.EpisodeDescriptor{stubEpisode{1, 1}, stubEpisode{1, 2}}})

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	files, err := repo.ListVerifiedMediaByIntent(attempt.IntentID)
	if err != nil || len(files) != 2 {
		t.Fatalf("coverage files = %#v, %v", files, err)
	}
}

// qBittorrent reports per-file IsSeed unreliably for paused/queued multi-file
// torrents; Progress must win, or a season pack verifies only one episode.
func TestContentVerifierTrustsProgressOverStaleIsSeed(t *testing.T) {
	repo, _, _, _, verifier, client, root, attempt := newVerificationFixtureFor(t, MediaTypeEpisode)
	first := filepath.Join(root, "Test.Show.S01E01.mkv")
	second := filepath.Join(root, "Test.Show.S01E02.mkv")
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, []byte("verified media"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	client.files = []downloader.FileInfo{
		{Name: filepath.Base(first), Size: int64(len("verified media")), Progress: 1, IsSeed: true},
		{Name: filepath.Base(second), Size: int64(len("verified media")), Progress: 1, IsSeed: false},
	}
	verifier.SetEpisodeProvider(&stubTVProvider{eps: []parser.EpisodeDescriptor{stubEpisode{1, 1}, stubEpisode{1, 2}}})

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	files, err := repo.ListVerifiedMediaByIntent(attempt.IntentID)
	if err != nil || len(files) != 2 {
		t.Fatalf("coverage files = %#v, %v, want both files despite stale IsSeed on one", files, err)
	}
}

func TestContentVerifierTVMultiEpisodeFileClaimsAllEpisodesOnce(t *testing.T) {
	repo, _, _, _, verifier, client, root, attempt := newVerificationFixtureFor(t, MediaTypeEpisode)
	multi := filepath.Join(root, "Test.Show.S01E01E02.mkv")
	if err := os.WriteFile(multi, []byte("verified media"), 0o644); err != nil {
		t.Fatal(err)
	}
	client.files = []downloader.FileInfo{
		{Name: filepath.Base(multi), Size: int64(len("verified media")), Progress: 1, IsSeed: true},
	}
	verifier.SetEpisodeProvider(&stubTVProvider{eps: []parser.EpisodeDescriptor{stubEpisode{1, 1}, stubEpisode{1, 2}}})

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	files, err := repo.ListVerifiedMediaByIntent(attempt.IntentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("verified files = %d, want exactly 1 row for the multi-episode file", len(files))
	}
	f := files[0]
	if len(f.Episodes) != 2 || f.Episodes[0] != (parser.EpisodeRef{Season: 1, Episode: 1}) || f.Episodes[1] != (parser.EpisodeRef{Season: 1, Episode: 2}) {
		t.Errorf("multi-episode file claims %#v, want S1E1 and S1E2 in one row", f.Episodes)
	}
	if f.Confidence <= 0 || f.ContentDigest == "" {
		t.Errorf("row missing mapping provenance: confidence=%v digest=%q", f.Confidence, f.ContentDigest)
	}
}

func TestContentVerifierTVRejectsOffTargetFiles(t *testing.T) {
	repo, _, _, _, verifier, client, root, attempt := newVerificationFixtureFor(t, MediaTypeEpisode)
	root = filepath.Join(root, "media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	valid1 := filepath.Join(root, "Test.Show.S01E01.mkv")
	valid2 := filepath.Join(root, "Test.Show.S01E02.mkv")
	wrong := filepath.Join(root, "Test.Show.S01E03.mkv")
	sample := filepath.Join(root, "Test.Show.S01E01.SAMPLE.mkv")
	for _, path := range []string{valid1, valid2, wrong, sample} {
		if err := os.WriteFile(path, []byte("verified media"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	client.files = []downloader.FileInfo{
		{Name: "media/" + filepath.Base(valid1), Size: int64(len("verified media")), Progress: 1, IsSeed: true},
		{Name: "media/" + filepath.Base(valid2), Size: int64(len("verified media")), Progress: 1, IsSeed: true},
		{Name: "media/" + filepath.Base(wrong), Size: int64(len("verified media")), Progress: 1, IsSeed: true},
		{Name: "media/" + filepath.Base(sample), Size: int64(len("verified media")), Progress: 1, IsSeed: true},
	}
	// Wanted set is only S1E1 and S1E2: S1E3 maps to no wanted metadata and
	// the SAMPLE file carries a sample warning, so neither may be verified.
	verifier.SetEpisodeProvider(&stubTVProvider{eps: []parser.EpisodeDescriptor{stubEpisode{1, 1}, stubEpisode{1, 2}}})
	verifier.policy.MinimumConfidence = 0.6

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	files, err := repo.ListVerifiedMediaByIntent(attempt.IntentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("verified files = %d, want exactly 2 (S1E1, S1E2)", len(files))
	}
	for _, f := range files {
		if len(f.Episodes) != 1 || f.Episodes[0].Season != 1 || (f.Episodes[0].Episode != 1 && f.Episodes[0].Episode != 2) {
			t.Errorf("verified file %q claims %#v, want only S1E1/S1E2", f.Path, f.Episodes)
		}
	}
}

func TestContentVerifierResolvesSavePathRelativeFileNames(t *testing.T) {
	repo, _, _, _, verifier, client, _, attempt := newVerificationFixture(t)
	saveDir := t.TempDir()
	contentDir := filepath.Join(saveDir, "Release.Folder.2026")
	if err := os.MkdirAll(contentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(contentDir, "Test.Movie.2026.mkv")
	if err := os.WriteFile(path, []byte("verified media"), 0o644); err != nil {
		t.Fatal(err)
	}
	client.torrent.ContentPath = contentDir
	client.torrent.SavePath = saveDir
	client.files = []downloader.FileInfo{{Name: filepath.Base(contentDir) + "/Test.Movie.2026.mkv", Size: int64(len("verified media")), Progress: 1, IsSeed: true}}

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	result, err := repo.LatestVerificationResult(attempt.ID)
	if err != nil || result.Status != "stable_observation" || result.Path != path {
		t.Fatalf("save-path-relative result = %#v, %v", result, err)
	}
}

func TestContentVerifierResolvesDriftedRootFolderByBasename(t *testing.T) {
	repo, _, _, _, verifier, client, _, attempt := newVerificationFixture(t)
	saveDir := t.TempDir()
	contentDir := filepath.Join(saveDir, "Right.Name.2026")
	if err := os.MkdirAll(contentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(contentDir, "Test.Movie.2026.mkv")
	if err := os.WriteFile(path, []byte("verified media"), 0o644); err != nil {
		t.Fatal(err)
	}
	client.torrent.ContentPath = contentDir
	client.torrent.SavePath = saveDir
	client.files = []downloader.FileInfo{{Name: "Wrong.Name.2026/Test.Movie.2026.mkv", Size: int64(len("verified media")), Progress: 1, IsSeed: true}}

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	result, err := repo.LatestVerificationResult(attempt.ID)
	if err != nil || result.Status != "stable_observation" || result.Path != path {
		t.Fatalf("drifted-folder result = %#v, %v", result, err)
	}
}

func TestContentVerifierBasenameFallbackRejectsAmbiguousMatches(t *testing.T) {
	repo, _, _, _, verifier, client, root, attempt := newVerificationFixture(t)
	for _, sub := range []string{"a", "b"} {
		dir := filepath.Join(root, sub)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "Test.Movie.2026.mkv"), []byte("verified media"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	client.files = []downloader.FileInfo{{Name: "nope/Test.Movie.2026.mkv", Size: int64(len("verified media")), Progress: 1, IsSeed: true}}

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	result, err := repo.LatestVerificationResult(attempt.ID)
	if err != nil || result.Status != "no_valid_media_file" {
		t.Fatalf("ambiguous result = %#v, %v", result, err)
	}
	if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptFailed {
		t.Fatalf("ambiguous state = %s", got.State)
	}
}
