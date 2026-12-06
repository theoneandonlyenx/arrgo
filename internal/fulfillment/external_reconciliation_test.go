package fulfillment

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

type externalRequestClient struct {
	requests []ExternalRequest
	err      error
}

func (c externalRequestClient) ListRequests(context.Context, ExternalServer) ([]ExternalRequest, error) {
	return c.requests, c.err
}

func TestSeerrReconcilerNeverMarksMissingAfterPartialHistory(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:99"))
	server, err := repo.EnsureExternalServer(&ExternalServer{Source: "seerr", ServerKey: "primary", BaseURL: "https://seerr.example", CreatedAt: testClock})
	if err != nil {
		t.Fatal(err)
	}
	link := &ExternalLink{IntentID: intent.ID, ServerID: server.ID, Source: "seerr", RequestID: "still-there", LastSyncAt: testClock}
	if err := repo.CreateExternalLink(link); err != nil {
		t.Fatal(err)
	}
	reconciler, err := NewSeerrReconciler(repo, &fakeClock{now: testClock.Add(time.Minute)}, externalRequestClient{requests: []ExternalRequest{{ID: "other", MediaType: "movie", TMDbID: 1}}, err: errors.New("second page failed")}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := reconciler.Reconcile(context.Background()); err == nil {
		t.Fatal("expected partial-history failure")
	}
	links, err := repo.ListExternalLinksByIntent(intent.ID)
	if err != nil || len(links) != 1 || !links[0].DeletedAt.IsZero() {
		t.Fatalf("links = %#v, err=%v; partial history must retain link", links, err)
	}
	var state string
	if err := td.db.QueryRow(`SELECT state FROM fulfillment_external_sync_runs ORDER BY id DESC LIMIT 1`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "partial" {
		t.Fatalf("sync state = %q, want partial", state)
	}
}

func TestSeerrReconcilerRetainsLinkWhenRequestIDIsReused(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	oldIntent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:101"))
	newIntent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:202"))
	server, err := repo.EnsureExternalServer(&ExternalServer{Source: "seerr", ServerKey: "primary", BaseURL: "https://seerr.example", CreatedAt: testClock})
	if err != nil {
		t.Fatal(err)
	}
	link := &ExternalLink{IntentID: oldIntent.ID, ServerID: server.ID, Source: "seerr", RequestID: "12", MediaID: "old-media", URL: "https://seerr.example/request/12", RemoteStatus: "approved", LastSyncAt: testClock}
	if err := repo.CreateExternalLink(link); err != nil {
		t.Fatal(err)
	}
	reconciler, err := NewSeerrReconciler(repo, &fakeClock{now: testClock.Add(time.Minute)}, externalRequestClient{requests: []ExternalRequest{{ID: "12", MediaID: "new-media", MediaType: "movie", TMDbID: 202, Status: "available", UpdatedAt: testClock.Add(time.Minute)}}}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}

	oldLinks, err := repo.ListExternalLinksByIntent(oldIntent.ID)
	if err != nil || len(oldLinks) != 1 || oldLinks[0].MediaID != "old-media" || oldLinks[0].RemoteStatus != "approved" {
		t.Fatalf("old link = %#v, err=%v; want retained original correlation", oldLinks, err)
	}
	newLinks, err := repo.ListExternalLinksByIntent(newIntent.ID)
	if err != nil || len(newLinks) != 0 {
		t.Fatalf("new intent links = %#v, err=%v; want no rebinding", newLinks, err)
	}
	divergences, err := repo.ListExternalDivergences(link.ID)
	if err != nil || len(divergences) != 1 || divergences[0].Code != "request_id_reused" {
		t.Fatalf("divergences = %#v, err=%v; want request_id_reused", divergences, err)
	}
}

func TestSeerrReconcilerRetainsLinkWhenRequestIDIsReusedForDifferentMedia(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:101"))
	server, err := repo.EnsureExternalServer(&ExternalServer{Source: "seerr", ServerKey: "primary", BaseURL: "https://seerr.example", CreatedAt: testClock})
	if err != nil {
		t.Fatal(err)
	}
	link := &ExternalLink{IntentID: intent.ID, ServerID: server.ID, Source: "seerr", RequestID: "12", MediaID: "old-media", LastSyncAt: testClock}
	if err := repo.CreateExternalLink(link); err != nil {
		t.Fatal(err)
	}
	reconciler, err := NewSeerrReconciler(repo, &fakeClock{now: testClock.Add(time.Minute)}, externalRequestClient{requests: []ExternalRequest{{ID: "12", MediaID: "new-media", MediaType: "movie", TMDbID: 101, Status: "approved"}}}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	links, err := repo.ListExternalLinksByIntent(intent.ID)
	if err != nil || len(links) != 1 || links[0].MediaID != "old-media" {
		t.Fatalf("links = %#v, err=%v; want original media retained", links, err)
	}
	divergences, err := repo.ListExternalDivergences(link.ID)
	if err != nil || len(divergences) != 1 || divergences[0].Code != "request_id_reused" {
		t.Fatalf("divergences = %#v, err=%v; want request_id_reused", divergences, err)
	}
}

func TestSeerrReconcilerCorrelatesOnlyMoviesAndResolvesBothDivergenceDirections(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:42"))
	_, err := repo.EnsureExternalServer(&ExternalServer{Source: "seerr", ServerKey: "primary", BaseURL: "https://seerr.example", CreatedAt: testClock})
	if err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{now: testClock}
	client := externalRequestClient{requests: []ExternalRequest{
		{ID: "tv-1", MediaID: "tv-media", MediaType: "tv", TMDbID: 42, Status: "available"},
		{ID: "movie-1", MediaID: "movie-media", MediaType: "movie", TMDbID: 42, Status: "available"},
	}}
	reconciler, err := NewSeerrReconciler(repo, clock, &client, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	links, err := repo.ListExternalLinksByIntent(intent.ID)
	if err != nil || len(links) != 1 || links[0].RequestID != "movie-1" {
		t.Fatalf("links = %#v, err=%v; want only movie correlation", links, err)
	}
	divergences, err := repo.ListExternalDivergences(links[0].ID)
	if err != nil || len(divergences) != 1 || divergences[0].Code != "remote_available_conflicts_local" {
		t.Fatalf("initial divergences = %#v, err=%v", divergences, err)
	}

	if _, err := td.db.Exec(`UPDATE fulfillment_intents SET state=? WHERE id=?`, string(IntentFulfilled), intent.ID); err != nil {
		t.Fatal(err)
	}
	clock.now = clock.now.Add(time.Minute)
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	divergences, err = repo.ListExternalDivergences(links[0].ID)
	if err != nil || len(divergences) != 0 {
		t.Fatalf("resolved divergences = %#v, err=%v; want none", divergences, err)
	}

	client.requests = []ExternalRequest{{ID: "movie-1", MediaID: "movie-media", MediaType: "movie", TMDbID: 42, Status: "approved"}}
	clock.now = clock.now.Add(time.Minute)
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	divergences, err = repo.ListExternalDivergences(links[0].ID)
	if err != nil || len(divergences) != 1 || divergences[0].Code != "verified_local_truth_conflicts_remote" {
		t.Fatalf("reverse divergence = %#v, err=%v", divergences, err)
	}

	client.requests[0].Status = "available"
	clock.now = clock.now.Add(time.Minute)
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	divergences, err = repo.ListExternalDivergences(links[0].ID)
	if err != nil || len(divergences) != 0 {
		t.Fatalf("reverse resolution = %#v, err=%v; want none", divergences, err)
	}

	client.requests = nil
	clock.now = clock.now.Add(time.Minute)
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	divergences, err = repo.ListExternalDivergences(links[0].ID)
	if err != nil || len(divergences) != 1 || divergences[0].Code != "remote_request_missing" {
		t.Fatalf("missing divergence = %#v, err=%v", divergences, err)
	}

	client.requests = []ExternalRequest{{ID: "movie-1", MediaID: "movie-media", MediaType: "movie", TMDbID: 42, Status: "available"}}
	clock.now = clock.now.Add(time.Minute)
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	divergences, err = repo.ListExternalDivergences(links[0].ID)
	if err != nil || len(divergences) != 0 {
		t.Fatalf("missing resolution = %#v, err=%v; want none", divergences, err)
	}
}

type externalStatusWriter struct {
	externalRequestClient
	calls []struct {
		mediaID, status string
		is4k            bool
	}
	err error
}

func (w *externalStatusWriter) UpdateMediaStatus(_ context.Context, _ ExternalServer, mediaID, status string, is4k bool) error {
	w.calls = append(w.calls, struct {
		mediaID, status string
		is4k            bool
	}{mediaID, status, is4k})
	if w.err != nil {
		return w.err
	}
	// Simulate Seerr accepting the update: the next ListRequests payload
	// reflects the new media status, which is what makes the reconciler stop
	// pushing the same status.
	rank := 2
	switch status {
	case "processing":
		rank = 3
	case "available":
		rank = 5
	}
	for i := range w.requests {
		if w.requests[i].MediaID == mediaID {
			w.requests[i].Payload = mediaPayloadStatus(rank, is4k)
		}
	}
	return nil
}

func mediaPayload(t *testing.T, status, status4k int, is4k bool) []byte {
	t.Helper()
	payload, err := json.Marshal(struct {
		Is4k  bool `json:"is4k"`
		Media struct {
			Status   int `json:"status"`
			Status4k int `json:"status4k"`
		} `json:"media"`
	}{Is4k: is4k, Media: struct {
		Status   int `json:"status"`
		Status4k int `json:"status4k"`
	}{Status: status, Status4k: status4k}})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

// advanceIntent walks the intent along the canonical transition chain from
// its current state to the requested terminal state (attempting or fulfilled).
func advanceIntent(t *testing.T, repo *Repository, intentID int64, to IntentState) {
	t.Helper()
	eng := NewEngine(repo, &fakeClock{now: testClock}, nil)
	next := map[IntentState]struct {
		to     IntentState
		reason string
	}{
		IntentWanted:     {IntentSearching, ReasonSearchTriggered},
		IntentSearching:  {IntentAttempting, ReasonCandidateSelected},
		IntentAttempting: {IntentVerifying, ReasonAttemptObservedComplete},
		IntentVerifying:  {IntentFulfilled, ReasonFulfilledViaImport},
	}
	current, err := repo.GetIntent(intentID)
	if err != nil {
		t.Fatal(err)
	}
	state := current.State
	for state != to {
		step, ok := next[state]
		if !ok {
			t.Fatalf("no canonical transition from %s to %s", state, to)
		}
		if _, _, err := eng.ApplyIntentTransition(TransitionCommand{EntityID: intentID, To: step.to.State(), Reason: step.reason, Actor: ActorSystem}); err != nil {
			t.Fatalf("transition %s -> %s: %v", state, step.to, err)
		}
		state = step.to
	}
}

func mediaPayloadStatus(rank int, is4k bool) []byte {
	payload, _ := json.Marshal(struct {
		Is4k  bool `json:"is4k"`
		Media struct {
			Status   int `json:"status"`
			Status4k int `json:"status4k"`
		} `json:"media"`
	}{Is4k: is4k, Media: struct {
		Status   int `json:"status"`
		Status4k int `json:"status4k"`
	}{Status: rank, Status4k: rank}})
	return payload
}

func TestSeerrReconcilerPushesProcessingAndAvailableStatus(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:1"))
	advanceIntent(t, repo, intent.ID, IntentAttempting)
	server, err := repo.EnsureExternalServer(&ExternalServer{Source: "seerr", ServerKey: "primary", BaseURL: "https://seerr.example", CreatedAt: testClock})
	if err != nil {
		t.Fatal(err)
	}
	link := &ExternalLink{IntentID: intent.ID, ServerID: server.ID, Source: "seerr", RequestID: "42", MediaID: "77", URL: "https://seerr.example/request/42", RemoteStatus: "approved", LastSyncAt: testClock}
	if err := repo.CreateExternalLink(link); err != nil {
		t.Fatal(err)
	}
	requests := []ExternalRequest{{ID: "42", MediaID: "77", MediaType: "movie", TMDbID: 1, Status: "approved", Payload: mediaPayload(t, 2, 1, false)}}
	writer := &externalStatusWriter{externalRequestClient: externalRequestClient{requests: requests}}
	reconciler, err := NewSeerrReconciler(repo, &fakeClock{now: testClock.Add(time.Minute)}, externalRequestClient{requests: requests}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	reconciler.client = writer
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.calls) != 1 || writer.calls[0].mediaID != "77" || writer.calls[0].status != "processing" || writer.calls[0].is4k {
		t.Fatalf("pushes = %#v, want one processing push for media 77", writer.calls)
	}

	// Once Seerr reflects processing, the reconciler must not push again.
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.calls) != 1 {
		t.Fatalf("pushes = %d, want no repeat push while remote is already processing", len(writer.calls))
	}

	// Import completes locally: push available.
	advanceIntent(t, repo, intent.ID, IntentFulfilled)
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.calls) != 2 || writer.calls[1].status != "available" {
		t.Fatalf("pushes = %#v, want an available push after import", writer.calls)
	}
}

func TestSeerrReconcilerNeverDowngradesRemoteStatus(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:1"))
	server, err := repo.EnsureExternalServer(&ExternalServer{Source: "seerr", ServerKey: "primary", BaseURL: "https://seerr.example", CreatedAt: testClock})
	if err != nil {
		t.Fatal(err)
	}
	link := &ExternalLink{IntentID: intent.ID, ServerID: server.ID, Source: "seerr", RequestID: "43", MediaID: "88", URL: "https://seerr.example/request/43", RemoteStatus: "approved", LastSyncAt: testClock}
	if err := repo.CreateExternalLink(link); err != nil {
		t.Fatal(err)
	}
	requests := []ExternalRequest{{ID: "43", MediaID: "88", MediaType: "movie", TMDbID: 1, Status: "available", Payload: mediaPayload(t, 5, 5, false)}}
	writer := &externalStatusWriter{externalRequestClient: externalRequestClient{requests: requests}}
	// Remote media is already available (5) while ArrGo has not imported.
	reconciler, err := NewSeerrReconciler(repo, &fakeClock{now: testClock.Add(time.Minute)}, externalRequestClient{requests: requests}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	reconciler.client = writer
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.calls) != 0 {
		t.Fatalf("pushes = %#v, want no downgrade of an already-available remote", writer.calls)
	}
}

func TestSeerrReconcilerRecordsFailedStatusPushAsDivergence(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:1"))
	advanceIntent(t, repo, intent.ID, IntentFulfilled)
	server, err := repo.EnsureExternalServer(&ExternalServer{Source: "seerr", ServerKey: "primary", BaseURL: "https://seerr.example", CreatedAt: testClock})
	if err != nil {
		t.Fatal(err)
	}
	link := &ExternalLink{IntentID: intent.ID, ServerID: server.ID, Source: "seerr", RequestID: "44", MediaID: "99", URL: "https://seerr.example/request/44", RemoteStatus: "approved", LastSyncAt: testClock}
	if err := repo.CreateExternalLink(link); err != nil {
		t.Fatal(err)
	}
	requests := []ExternalRequest{{ID: "44", MediaID: "99", MediaType: "movie", TMDbID: 1, Status: "approved", Payload: mediaPayload(t, 2, 2, false)}}
	writer := &externalStatusWriter{externalRequestClient: externalRequestClient{requests: requests}, err: errors.New("seerr refused")}
	reconciler, err := NewSeerrReconciler(repo, &fakeClock{now: testClock.Add(time.Minute)}, externalRequestClient{requests: requests}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	reconciler.client = writer
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	divergences, err := repo.ListExternalDivergences(link.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range divergences {
		if d.Code == "seerr_status_push_failed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("divergences = %#v, want seerr_status_push_failed", divergences)
	}
}
