package fulfillment

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

// pauseRecordingClient isolates the downloader boundary and records every
// control command so tests can assert exactly which superseded torrents were
// stopped.
type pauseRecordingClient struct {
	mu       sync.Mutex
	torrents map[string]downloader.Torrent
	pauses   []string
	resumes  []string
	adds     []string
	removes  []string
}

func (c *pauseRecordingClient) Name() string { return "test" }
func (c *pauseRecordingClient) Capabilities() downloader.Capabilities {
	return downloader.Capabilities{}
}
func (c *pauseRecordingClient) Probe(context.Context) error { return nil }

func (c *pauseRecordingClient) Add(_ context.Context, magnet string, _ downloader.AddOptions) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.adds = append(c.adds, magnet)
	return nil
}

func (c *pauseRecordingClient) List(context.Context, downloader.ListFilter) ([]downloader.Torrent, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]downloader.Torrent, 0, len(c.torrents))
	for _, torrent := range c.torrents {
		out = append(out, torrent)
	}
	return out, nil
}

func (c *pauseRecordingClient) Inspect(_ context.Context, hash string) (*downloader.Torrent, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	torrent, ok := c.torrents[canonicalOrLegacyHash(hash)]
	if !ok {
		return nil, &downloader.Error{Kind: downloader.ErrKindNotFound, Op: "inspect", Msg: "torrent not found"}
	}
	copy := torrent
	return &copy, nil
}

func (c *pauseRecordingClient) Pause(_ context.Context, hashes ...string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pauses = append(c.pauses, hashes...)
	return nil
}

func (c *pauseRecordingClient) Resume(_ context.Context, hashes ...string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resumes = append(c.resumes, hashes...)
	return nil
}

func (c *pauseRecordingClient) Recheck(context.Context, ...string) error    { return nil }
func (c *pauseRecordingClient) Reannounce(context.Context, ...string) error { return nil }
func (c *pauseRecordingClient) SetQueuePriority(context.Context, string, downloader.QueuePriority) error {
	return nil
}
func (c *pauseRecordingClient) SetFilePriority(context.Context, string, []int, downloader.FilePriority) error {
	return nil
}
func (c *pauseRecordingClient) Trackers(context.Context, string) ([]downloader.TrackerStatus, error) {
	return nil, nil
}
func (c *pauseRecordingClient) GetFiles(context.Context, string) ([]downloader.FileInfo, error) {
	return nil, nil
}
func (c *pauseRecordingClient) Remove(_ context.Context, hash string, _ downloader.RemoveOptions) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.removes = append(c.removes, hash)
	return nil
}

func (c *pauseRecordingClient) snapshot() (pauses, resumes, adds, removes []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.pauses...), append([]string(nil), c.resumes...),
		append([]string(nil), c.adds...), append([]string(nil), c.removes...)
}

// seedSupersededTrial runs a real operator-forced trial so the durable switch
// decision, superseded predecessor, and pending successor all exist exactly as
// production creates them.
func seedSupersededTrial(t *testing.T, key string) (*Repository, *Engine, *fakeClock, *Intent, *DownloadAttempt, *DownloadAttempt) {
	t.Helper()
	repo, engine, clock, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, key, rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 5)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 100)
	decision, err := ctrl.ForceTrial(context.Background(), intent.ID, rankingHashB, key+":trial")
	if err != nil {
		t.Fatalf("force trial: %v", err)
	}
	if decision.ToAttemptID == 0 {
		t.Fatal("trial must create a successor attempt")
	}
	superseded, err := repo.GetAttempt(attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if superseded.State != AttemptSuperseded {
		t.Fatalf("predecessor state = %s, want superseded", superseded.State)
	}
	successor, err := repo.GetAttempt(decision.ToAttemptID)
	if err != nil {
		t.Fatal(err)
	}
	return repo, engine, clock, intent, superseded, successor
}

// Switching releases must immediately stop the superseded torrent.
func TestInterventionTryAnotherPausesSupersededTorrent(t *testing.T) {
	repo, engine, _, ctrl := seedRankingFixture(t)
	intent, attempt := seedLiveAttempt(t, engine, "tmdb:tryanother-pause", rankingHashA)
	seedReservoirEntry(t, repo, intent.ID, rankingHashA, 5)
	seedReservoirEntry(t, repo, intent.ID, rankingHashB, 100)
	client := &pauseRecordingClient{torrents: map[string]downloader.Torrent{
		rankingHashA: {Hash: rankingHashA, State: downloader.StateDownloading, SavePath: "/media/movies"},
	}}
	service, err := NewInterventionService(repo, engine, client, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	service.SetRankingController(ctrl)
	current, err := repo.GetIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(context.Background(), "user:1", InterventionCommand{
		IntentID: intent.ID, Version: current.PolicyVersion, IdempotencyKey: "tryanother-1",
		Action: InterventionTryAnother,
	})
	if err != nil || !result.Applied {
		t.Fatalf("try another result=%+v err=%v", result, err)
	}
	pauses, _, _, _ := client.snapshot()
	if len(pauses) != 1 || pauses[0] != rankingHashA {
		t.Fatalf("pauses = %v, want [%s] for superseded attempt %d", pauses, rankingHashA, attempt.ID)
	}
	decisions, err := repo.ListCandidateSwitchDecisions(intent.ID)
	if err != nil || len(decisions) != 1 || decisions[0].ToAttemptID == 0 {
		t.Fatalf("switch decisions = %+v err=%v, want one trial with a successor", decisions, err)
	}
	successor, err := repo.GetAttempt(decisions[0].ToAttemptID)
	if err != nil {
		t.Fatal(err)
	}
	if successor.State != AttemptPending {
		t.Fatalf("successor state = %s, want pending until activation", successor.State)
	}
}

// Crash window between queueing the successor and recording activation:
// finalize must still park the predecessor, idempotently.
func TestActivationFinalizesQueuedSwitchAndStopsPredecessor(t *testing.T) {
	repo, engine, _, _, superseded, successor := seedSupersededTrial(t, "tmdb:finalize-pause")
	if _, err := engine.QueueControllerSuccessor(successor.ID, rankingHashB); err != nil {
		t.Fatalf("simulate crash-after-queue: %v", err)
	}
	queued, err := repo.GetAttempt(successor.ID)
	if err != nil {
		t.Fatal(err)
	}
	client := &pauseRecordingClient{torrents: map[string]downloader.Torrent{
		rankingHashA: {Hash: rankingHashA, State: downloader.StateDownloading, SavePath: "/media/movies"},
		rankingHashB: {Hash: rankingHashB, State: downloader.StateSeeding, SavePath: "/media/movies", Tags: []string{OwnershipTag}},
	}}
	service, err := NewReplacementService(repo, engine, client)
	if err != nil {
		t.Fatal(err)
	}
	activated, err := service.ActivateRankingSuccessor(context.Background(), queued)
	if err != nil || !activated {
		t.Fatalf("activate result=%v err=%v", activated, err)
	}
	pauses, resumes, adds, _ := client.snapshot()
	if len(pauses) != 1 || pauses[0] != rankingHashA {
		t.Fatalf("pauses = %v, want [%s] (superseded attempt %d must be stopped)", pauses, rankingHashA, superseded.ID)
	}
	if len(resumes) != 0 || len(adds) != 0 {
		t.Fatalf("finalize must not re-add or resume, resumes=%v adds=%v", resumes, adds)
	}
	// Idempotent rerun after activation must not re-pause anything.
	if _, err := service.ActivateRankingSuccessor(context.Background(), queued); err != nil {
		t.Fatalf("rerun activate: %v", err)
	}
	pauses, _, _, _ = client.snapshot()
	if len(pauses) != 1 {
		t.Fatalf("rerun pauses = %v, want unchanged single pause", pauses)
	}
}

// A reconcile pass that queues a successor from an already-complete target
// leaves the predecessor running; the next pass must stop it.
func TestReconcileQueuesCompleteTargetThenStopsSupersededPredecessor(t *testing.T) {
	repo, engine, clock, _, superseded, successor := seedSupersededTrial(t, "tmdb:complete-target-pause")
	client := &pauseRecordingClient{torrents: map[string]downloader.Torrent{
		rankingHashA: {Hash: rankingHashA, State: downloader.StateDownloading, SavePath: "/media/movies"},
		rankingHashB: {Hash: rankingHashB, State: downloader.StateDownloading, Progress: 1, SavePath: "/media/movies", Tags: []string{OwnershipTag}},
	}}
	reconciler, err := NewDownloaderReconciler(repo, engine, client, clock, time.Minute, DefaultHealthPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	pauses, _, _, _ := client.snapshot()
	if len(pauses) != 0 {
		t.Fatalf("complete-target pass must only queue, pauses = %v", pauses)
	}
	queued, err := repo.GetAttempt(successor.ID)
	if err != nil {
		t.Fatal(err)
	}
	if queued.State != AttemptQueued || canonicalOrLegacyHash(queued.DownloaderHash) != rankingHashB {
		t.Fatalf("successor = %s/%s, want queued/%s", queued.State, queued.DownloaderHash, rankingHashB)
	}
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	pauses, _, _, _ = client.snapshot()
	if len(pauses) != 1 || pauses[0] != rankingHashA {
		t.Fatalf("post-finalize pauses = %v, want [%s] (superseded attempt %d must be stopped)", pauses, rankingHashA, superseded.ID)
	}
	decision, err := repo.GetCandidateSwitchDecision("tmdb:complete-target-pause:trial")
	if err != nil {
		t.Fatal(err)
	}
	if decision.ActivationState != "activated" {
		t.Fatalf("activation state = %q, want activated", decision.ActivationState)
	}
}

// Choosing a candidate while an attempt is live supersedes it and switches to
// the chosen entry, the same reversible way ForceTrialNext does.
func TestChooseSwitchesLiveAttemptToAdminChosenCandidate(t *testing.T) {
	// seedSupersededTrial already forces a trial from hashA to hashB, so the
	// live attempt now targets hashB. Choosing hashA back must switch to it
	// instead of being refused because an attempt is in flight.
	repo, engine, _, intent, _, successor := seedSupersededTrial(t, "tmdb:choose-attempting")
	client := &pauseRecordingClient{}
	service, err := NewInterventionService(repo, engine, client, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctrl, err := NewDownloadRankingController(repo, engine, &fakeClock{now: testClock}, shortHealthPolicy())
	if err != nil {
		t.Fatal(err)
	}
	service.SetRankingController(ctrl)
	entries, err := repo.ListReservoirByIntent(intent.ID)
	if err != nil || len(entries) == 0 {
		t.Fatalf("reservoir entries = %v err=%v", entries, err)
	}
	var hashAEntry *CandidateReservoirEntry
	for _, entry := range entries {
		if canonicalOrLegacyHash(entry.InfoHash) == rankingHashA {
			hashAEntry = entry
		}
	}
	if hashAEntry == nil {
		t.Fatalf("hash A reservoir entry not found in %+v", entries)
	}
	current, err := repo.GetIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(context.Background(), "user:2", InterventionCommand{
		IntentID: intent.ID, Version: current.PolicyVersion, IdempotencyKey: "choose-1",
		Action: InterventionChooseCandidate, CandidateID: hashAEntry.ID,
	})
	if err != nil || !result.Applied {
		t.Fatalf("choose while attempting result=%+v err=%v", result, err)
	}
	pauses, _, adds, _ := client.snapshot()
	if len(pauses) != 1 || pauses[0] != rankingHashB {
		t.Fatalf("pauses = %v, want [%s] for the superseded live attempt", pauses, rankingHashB)
	}
	if len(adds) != 0 {
		t.Fatalf("choose must not add to the downloader directly, adds=%v", adds)
	}
	live, err := repo.GetAttempt(successor.ID)
	if err != nil {
		t.Fatal(err)
	}
	if live.State != AttemptSuperseded {
		t.Fatalf("previously live attempt state = %s, want superseded", live.State)
	}
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	var fresh *DownloadAttempt
	for _, a := range attempts {
		if !IsTerminal(a.State.State()) {
			fresh = a
		}
	}
	if fresh == nil || canonicalOrLegacyHash(fresh.InfoHash) != rankingHashA {
		t.Fatalf("fresh successor = %+v, want a live attempt on %s", fresh, rankingHashA)
	}
}
