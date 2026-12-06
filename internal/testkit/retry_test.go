package testkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

func TestRetryControllerLongHorizonBoundsAndContinuesBackoff(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	controller := newRetryController(t, app, fulfillment.RetryPolicy{Version: 7, ImmediateSearches: 1, MaxSearches: 3, InitialBackoff: time.Hour, MaxBackoff: 2 * time.Hour})
	intent := retryIntent(t, app, "tmdb:retry:bounded")
	if err := controller.Schedule(intent.ID, fulfillment.RetryNoResults, time.Time{}); err != nil {
		t.Fatal(err)
	}
	repo := fulfillment.NewRepository(app.DB.DB)
	// Exhaust the burst budget: three searches with the backoff advancing.
	for i := 0; i < 3; i++ {
		if i == 2 {
			app.Clock.Advance(time.Hour)
		}
		if _, err := app.Work.ProcessDue(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	// The budget is spent but automation must not stop: the controller parks
	// on the maximum cadence instead of escalating to needs_attention.
	state, err := repo.GetRetryState(intent.ID)
	if err != nil || state.NextAction != "backoff_search" || state.SearchCount != 0 || state.RetryCount != 0 {
		t.Fatalf("state=%#v err=%v, want a reset backoff_search on the max cadence", state, err)
	}
	if state.NextActionAt.Sub(app.Clock.Now()) != 2*time.Hour {
		t.Fatalf("long backoff = %s, want 2h", state.NextActionAt.Sub(app.Clock.Now()))
	}
	got, err := repo.GetIntent(intent.ID)
	if err != nil || got.State != fulfillment.IntentWanted {
		t.Fatalf("intent=%#v err=%v, must stay wanted (no escalation)", got, err)
	}
	// The loop stays alive: after the long backoff it searches again.
	app.Clock.Advance(2 * time.Hour)
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	state, err = repo.GetRetryState(intent.ID)
	if err != nil || state.SearchCount != 1 {
		t.Fatalf("state after long backoff = %#v err=%v, want a fresh search (count 1)", state, err)
	}
}

func TestRetryControllerAutoResumesParkedNeedsAttention(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	intent := retryIntent(t, app, "tmdb:retry:auto-resume")
	seedRetryCandidate(t, app, intent)
	repo := fulfillment.NewRepository(app.DB.DB)
	now := app.Clock.Now()
	// Seed a stale state: the intent escalated to needs_attention and the retry
	// controller parked with no work scheduled.
	if _, _, err := app.Fulfillment.ApplyIntentTransition(fulfillment.TransitionCommand{EntityID: intent.ID, To: fulfillment.IntentNeedsAttention.State(), Reason: fulfillment.ReasonNeedsAttentionNoCandidates, Actor: fulfillment.ActorSystem}); err != nil {
		t.Fatal(err)
	}
	park := func() {
		if err := repo.UpsertRetryState(&fulfillment.RetryState{IntentID: intent.ID, PolicyVersion: 1, FailureClass: fulfillment.RetryIndexerUnavailable, NextAction: "needs_attention", NextActionAt: now.Add(-time.Minute), CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	park()

	// A fresh controller (restart) must reschedule the parked state and resume
	// automation without any manual retry: the ready candidate starts.
	_ = newRetryController(t, app, fulfillment.DefaultRetryPolicy())
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetIntent(intent.ID)
	if err != nil || got.State != fulfillment.IntentAttempting || got.Reason != fulfillment.ReasonCandidateSelected {
		t.Fatalf("intent after resume = %#v err=%v, want attempting/candidate_selected", got, err)
	}
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("attempts = %d err=%v, want one auto-started download", len(attempts), err)
	}
	if adds := app.QBit.Adds(); len(adds) != 1 {
		t.Fatalf("qBittorrent adds = %d, want 1", len(adds))
	}
	if _, err := repo.GetRetryState(intent.ID); !errors.Is(err, fulfillment.ErrNotFound) {
		t.Fatalf("retry state remains after auto-resume: %v", err)
	}
}

func TestRetryControllerFutureReleaseRestartAndCancellation(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	controller := newRetryController(t, app, fulfillment.RetryPolicy{Version: 2, ImmediateSearches: 0, MaxSearches: 2, InitialBackoff: time.Hour, MaxBackoff: time.Hour})
	intent := retryIntent(t, app, "tmdb:retry:future")
	release := app.Clock.Now().Add(48 * time.Hour)
	if err := controller.Schedule(intent.ID, fulfillment.RetryFutureRelease, release); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	state, err := fulfillment.NewRepository(app.DB.DB).GetRetryState(intent.ID)
	if err != nil || state.SearchCount != 0 || !state.NextActionAt.Equal(release) {
		t.Fatalf("pre-release state=%#v err=%v", state, err)
	}
	app.Restart(t)
	controller = newRetryController(t, app, fulfillment.RetryPolicy{Version: 2, ImmediateSearches: 0, MaxSearches: 2, InitialBackoff: time.Hour, MaxBackoff: time.Hour})
	app.Clock.Advance(48 * time.Hour)
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	state, err = fulfillment.NewRepository(app.DB.DB).GetRetryState(intent.ID)
	if err != nil || state.SearchCount != 1 || state.FailureClass != fulfillment.RetryNoResults {
		t.Fatalf("post-release state=%#v err=%v", state, err)
	}
	if _, _, err := app.Fulfillment.ApplyIntentTransition(fulfillment.TransitionCommand{EntityID: intent.ID, To: fulfillment.IntentCancelled.State(), Reason: fulfillment.ReasonCancelledByUser, Actor: fulfillment.ActorSystem}); err != nil {
		t.Fatal(err)
	}
	if _, err := fulfillment.NewRepository(app.DB.DB).CancelWorkForIntent(intent.ID, app.Clock.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := fulfillment.NewRepository(app.DB.DB).GetRetryState(intent.ID); !errors.Is(err, fulfillment.ErrNotFound) {
		t.Fatalf("retry state survives cancellation: %v", err)
	}
	_ = controller
}

func TestRetryControllerConfigurationEscalatesWithoutSearch(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	controller := newRetryController(t, app, fulfillment.DefaultRetryPolicy())
	intent := retryIntent(t, app, "tmdb:retry:configuration")
	if err := controller.Schedule(intent.ID, fulfillment.RetryConfiguration, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	state, err := fulfillment.NewRepository(app.DB.DB).GetRetryState(intent.ID)
	if err != nil || state.SearchCount != 0 || state.Guidance == "" {
		t.Fatalf("state=%#v err=%v", state, err)
	}
	got, _ := fulfillment.NewRepository(app.DB.DB).GetIntent(intent.ID)
	if got.State != fulfillment.IntentNeedsAttention {
		t.Fatalf("intent=%#v", got)
	}
}

func TestRetryControllerSearchConfigurationEscalatesWithoutSchedulerRetry(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	controller := newRetryController(t, app, fulfillment.DefaultRetryPolicy())
	intent := retryIntent(t, app, "tmdb:retry:missing-profile")
	intent.QualityProfileID = 999
	if err := fulfillment.NewRepository(app.DB.DB).UpdateIntent(intent); err != nil {
		t.Fatal(err)
	}
	if err := controller.Schedule(intent.ID, fulfillment.RetryNoResults, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	state, err := fulfillment.NewRepository(app.DB.DB).GetRetryState(intent.ID)
	if err != nil || state.FailureClass != fulfillment.RetryConfiguration || state.NextAction != "needs_attention" {
		t.Fatalf("state=%#v err=%v", state, err)
	}
	item := retryWork(mustWorkItems(t, app))
	if item == nil || item.State != fulfillment.WorkDone || item.Attempts != 0 {
		t.Fatalf("work=%#v", item)
	}
}

func TestRetryControllerStartsLaterCandidateExactlyOnce(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	controller := newRetryController(t, app, fulfillment.DefaultRetryPolicy())
	intent := retryIntent(t, app, "tmdb:retry:later-candidate")
	seedRetryCandidate(t, app, intent)
	if err := controller.Schedule(intent.ID, fulfillment.RetryNoResults, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	attempts, err := fulfillment.NewRepository(app.DB.DB).ListAttemptsByIntent(intent.ID)
	if err != nil || len(attempts) != 1 || attempts[0].State != fulfillment.AttemptQueued {
		t.Fatalf("attempts=%#v err=%v", attempts, err)
	}
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	attempts, err = fulfillment.NewRepository(app.DB.DB).ListAttemptsByIntent(intent.ID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("duplicate successor attempts=%#v err=%v", attempts, err)
	}
}

func TestRetryControllerInitialSuccessorUsesSuppliedIdempotencyKey(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	controller := newRetryController(t, app, fulfillment.DefaultRetryPolicy())
	intent := retryIntent(t, app, "tmdb:retry:initial-key")
	seedRetryCandidate(t, app, intent)

	if err := controller.AdvanceInitial(context.Background(), intent.ID, &fulfillment.SearchResult{}, nil, "movie-initial-command"); err != nil {
		t.Fatal(err)
	}
	transitions, err := fulfillment.NewRepository(app.DB.DB).ListTransitionsByEntity(fulfillment.EntityIntent, intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, transition := range transitions {
		if transition.IdempotencyKey == "movie-initial-command" {
			return
		}
	}
	t.Fatalf("initial successor did not use supplied idempotency key: %#v", transitions)
}

func TestRetryControllerRecoversOrphanedSchedule(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	intent := retryIntent(t, app, "tmdb:retry:orphan")
	repo := fulfillment.NewRepository(app.DB.DB)
	if err := repo.UpsertRetryState(&fulfillment.RetryState{IntentID: intent.ID, PolicyVersion: 1, FailureClass: fulfillment.RetryNoResults, NextAction: "search", NextActionAt: app.Clock.Now(), CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}); err != nil {
		t.Fatal(err)
	}
	_ = newRetryController(t, app, fulfillment.DefaultRetryPolicy())
	items, err := app.Work.ListWorkItems()
	item := retryWork(items)
	if err != nil || item == nil || item.State != fulfillment.WorkPending {
		t.Fatalf("recovered work=%#v err=%v", items, err)
	}
}

func TestRetryControllerTransientAddUsesPolicyScheduling(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	client := &retryClient{Client: retryDownloader(t, app), addErr: &downloader.Error{Kind: downloader.ErrKindUnavailable, Op: "add", Msg: "temporary outage"}}
	controller := newRetryControllerWithClient(t, app, fulfillment.DefaultRetryPolicy(), client)
	intent := retryIntent(t, app, "tmdb:retry:transient-add")
	seedRetryCandidate(t, app, intent)
	if err := controller.Schedule(intent.ID, fulfillment.RetryNoResults, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	items, err := app.Work.ListWorkItems()
	item := retryWork(items)
	if err != nil || item == nil || item.State != fulfillment.WorkPending || item.Attempts != 0 {
		t.Fatalf("work=%#v err=%v", items, err)
	}
	state, err := fulfillment.NewRepository(app.DB.DB).GetRetryState(intent.ID)
	if err != nil || state.FailureClass != fulfillment.RetryIndexerUnavailable || state.NextAction != "broader_search" || state.LastError == "" {
		t.Fatalf("retry state=%#v err=%v", state, err)
	}
}

func TestRetryControllerDoesNotAddAfterCancellationDuringSelection(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	intent := retryIntent(t, app, "tmdb:retry:cancel-before-add")
	client := &retryClient{Client: retryDownloader(t, app), onInspect: func() {
		_, _, _ = app.Fulfillment.ApplyIntentTransition(fulfillment.TransitionCommand{EntityID: intent.ID, To: fulfillment.IntentCancelled.State(), Reason: fulfillment.ReasonCancelledByUser, Actor: fulfillment.ActorSystem})
	}}
	controller := newRetryControllerWithClient(t, app, fulfillment.DefaultRetryPolicy(), client)
	seedRetryCandidate(t, app, intent)
	if err := controller.Schedule(intent.ID, fulfillment.RetryNoResults, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if client.adds != 0 || len(app.QBit.Adds()) != 0 {
		t.Fatalf("torrent Add ran after cancellation: wrapper=%d fake=%#v", client.adds, app.QBit.Adds())
	}
	if _, err := fulfillment.NewRepository(app.DB.DB).GetRetryState(intent.ID); !errors.Is(err, fulfillment.ErrNotFound) {
		t.Fatalf("retry state remains after cancellation: %v", err)
	}
}

func TestRetryControllerDoesNotInspectAfterDurableCancellation(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	intent := retryIntent(t, app, "tmdb:retry:cancel-before-inspect")
	client := &retryClient{Client: retryDownloader(t, app)}
	clock := &retryClock{Clock: app.Clock}
	qualitySvc := quality.NewService(quality.NewRepository(app.DB))
	controller, err := fulfillment.NewRetryController(fulfillment.NewRepository(app.DB.DB), app.Fulfillment, app.Indexers, qualitySvc, client, clock, fulfillment.DefaultRetryPolicy(), fulfillment.DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	controller.Register(app.Work)
	seedRetryCandidate(t, app, intent)
	repo := fulfillment.NewRepository(app.DB.DB)
	entry, err := repo.NextEligibleReplacementCandidate(intent.ID, app.Clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Fulfillment.CreateControllerSuccessor(intent.ID, entry, fulfillment.ActorSystem, "retry-cancel-before-inspect"); err != nil {
		t.Fatal(err)
	}
	if err := controller.Schedule(intent.ID, fulfillment.RetryNoResults, time.Time{}); err != nil {
		t.Fatal(err)
	}
	clock.onNow = func() {
		clock.onNow = nil
		_, _, err := app.Fulfillment.ApplyIntentTransition(fulfillment.TransitionCommand{EntityID: intent.ID, To: fulfillment.IntentCancelled.State(), Reason: fulfillment.ReasonCancelledByUser, Actor: fulfillment.ActorSystem})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if client.inspects != 0 || client.adds != 0 {
		t.Fatalf("downloader contacted after cancellation: inspects=%d adds=%d", client.inspects, client.adds)
	}
}

type retryClock struct {
	fulfillment.Clock
	onNow func()
}

func (c *retryClock) Now() time.Time {
	if c.onNow != nil {
		c.onNow()
	}
	return c.Clock.Now()
}

type retryClient struct {
	downloader.Client
	onInspect func()
	addErr    error
	adds      int
	inspects  int
}

func retryWork(items []fulfillment.WorkStatusView) *fulfillment.WorkStatusView {
	for i := range items {
		if items[i].Kind == fulfillment.WorkKindRetryController {
			return &items[i]
		}
	}
	return nil
}

func mustWorkItems(t *testing.T, app *App) []fulfillment.WorkStatusView {
	t.Helper()
	items, err := app.Work.ListWorkItems()
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func (c *retryClient) Inspect(ctx context.Context, hash string) (*downloader.Torrent, error) {
	c.inspects++
	torrent, err := c.Client.Inspect(ctx, hash)
	if c.onInspect != nil {
		onInspect := c.onInspect
		c.onInspect = nil
		onInspect()
	}
	return torrent, err
}

func (c *retryClient) Add(ctx context.Context, magnet string, opts downloader.AddOptions) error {
	c.adds++
	if c.addErr != nil {
		return c.addErr
	}
	return c.Client.Add(ctx, magnet, opts)
}

func seedRetryCandidate(t *testing.T, app *App, intent *fulfillment.Intent) {
	t.Helper()
	run, err := app.Fulfillment.CreateSearchRun(fulfillment.CreateSearchRunCommand{IntentID: intent.ID, Trigger: fulfillment.TriggerAuto, Query: "Retry Movie 2026", Actor: fulfillment.ActorSystem, IdempotencyKey: "retry-seed-run"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.Fulfillment.ApplySearchRunTransition(fulfillment.TransitionCommand{EntityID: run.ID, To: fulfillment.SearchCompleted.State(), Reason: fulfillment.ReasonSearchCompleted, Actor: fulfillment.ActorSystem}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.Fulfillment.ApplyIntentTransition(fulfillment.TransitionCommand{EntityID: intent.ID, To: fulfillment.IntentWanted.State(), Reason: fulfillment.ReasonCandidatesReady, Actor: fulfillment.ActorSystem}); err != nil {
		t.Fatal(err)
	}
	const hash = "0123456789012345678901234567890123456789"
	raw, err := json.Marshal([]map[string]string{{"name": "Retry.Movie.2026.1080p", "magnet": "magnet:?xt=urn:btih:" + hash}})
	if err != nil {
		t.Fatal(err)
	}
	repo := fulfillment.NewRepository(app.DB.DB)
	candidate := &fulfillment.ReleaseCandidate{SearchRunID: run.ID, InfoHash: hash, Indexer: "fixture", Title: "Retry.Movie.2026.1080p", Raw: string(raw), Accepted: true, Rank: 1}
	if err := repo.CreateCandidate(candidate); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertReservoirEntry(&fulfillment.CandidateReservoirEntry{IntentID: intent.ID, InfoHash: hash, SourceCandidateID: candidate.ID, Title: candidate.Title, Indexers: []string{"fixture"}, Raw: string(raw), Accepted: true, Rank: 1, PolicyVersion: 1, FirstSeenAt: app.Clock.Now(), LastSeenAt: app.Clock.Now()}); err != nil {
		t.Fatal(err)
	}
}

func newRetryController(t *testing.T, app *App, policy fulfillment.RetryPolicy) *fulfillment.RetryController {
	t.Helper()
	return newRetryControllerWithClient(t, app, policy, retryDownloader(t, app))
}

func retryDownloader(t *testing.T, app *App) downloader.Client {
	t.Helper()
	client, err := downloader.NewQBittorrentClient(app.QBit.URL(), "retry-api-key")
	if err != nil {
		t.Fatal(err)
	}
	return client
}

type refusingSelector struct {
	engine  *fulfillment.Engine
	refused string
}

func (s refusingSelector) SelectCandidate(intentID int64, entry *fulfillment.CandidateReservoirEntry, actor fulfillment.Actor, key string) (*fulfillment.DownloadAttempt, error) {
	if entry.InfoHash == s.refused {
		return nil, fmt.Errorf("%w: quality_not_allowed", fulfillment.ErrCandidateRefused)
	}
	return s.engine.CreateControllerSuccessor(intentID, entry, actor, key)
}

func TestRetryControllerSelectorRefusalFallsThroughToNextEligibleEntry(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	intent := retryIntent(t, app, "tmdb:retry:refused-top")
	controller := newRetryController(t, app, fulfillment.DefaultRetryPolicy())
	seedRetryCandidate(t, app, intent)
	const second = "9876543210987654321098765432109876543210"
	raw, err := json.Marshal([]map[string]string{{"name": "Retry.Movie.2026.720p", "magnet": "magnet:?xt=urn:btih:" + second}})
	if err != nil {
		t.Fatal(err)
	}
	repo := fulfillment.NewRepository(app.DB.DB)
	if err := repo.UpsertReservoirEntry(&fulfillment.CandidateReservoirEntry{IntentID: intent.ID, InfoHash: second, Title: "Retry.Movie.2026.720p", Indexers: []string{"fixture"}, Raw: string(raw), Accepted: true, Rank: 2, Score: -1, PolicyVersion: 1, FirstSeenAt: app.Clock.Now(), LastSeenAt: app.Clock.Now()}); err != nil {
		t.Fatal(err)
	}
	controller.SetCandidateSelector(refusingSelector{engine: app.Fulfillment, refused: "0123456789012345678901234567890123456789"})

	if err := controller.AdvanceInitial(context.Background(), intent.ID, &fulfillment.SearchResult{}, nil, "refused-top"); err != nil {
		t.Fatal(err)
	}
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil || len(attempts) != 1 || attempts[0].InfoHash != second {
		t.Fatalf("attempts = %+v err=%v, want one attempt on the second entry", attempts, err)
	}
}

func TestInterventionRetryStartsSourcelessReleaseUnderProfileWithoutUnknown(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	movie := &movies.Movie{TmdbID: 9101, Title: "Sourceless Movie", Year: 2023, Monitored: true, QualityProfileID: 2}
	if err := app.MovieSvc.Add(movie, false); err != nil {
		t.Fatalf("add failed: %v", err)
	}
	repo := fulfillment.NewRepository(app.DB.DB)
	intent, err := repo.GetIntentByExternalKey(fulfillment.MediaTypeMovie, "tmdb:9101")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.Fulfillment.ApplyIntentTransition(fulfillment.TransitionCommand{EntityID: intent.ID, To: fulfillment.IntentNeedsAttention.State(), Reason: fulfillment.ReasonNeedsAttentionNoCandidates, Actor: fulfillment.ActorSystem}); err != nil {
		t.Fatal(err)
	}
	current, err := repo.GetIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	const hash = "1123456789012345678901234567890123456789"
	app.Indexer.SetResults("Sourceless Movie 2023", []indexer.Torrent{{
		Name: "Sourceless.Movie.2023.1080p.x264-GRP", Magnet: "magnet:?xt=urn:btih:" + hash, SizeBytes: 4 << 30, Seeds: 10, Leeches: 2,
	}})

	if _, err := app.Intervention.Execute(context.Background(), "user:1", fulfillment.InterventionCommand{IntentID: intent.ID, Version: current.PolicyVersion, IdempotencyKey: "sourceless-retry", Action: fulfillment.InterventionRetry}); err != nil {
		t.Fatal(err)
	}
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil || len(attempts) != 1 || attempts[0].InfoHash != hash {
		t.Fatalf("attempts = %+v err=%v, want one attempt on the sourceless release", attempts, err)
	}
}

func newRetryControllerWithClient(t *testing.T, app *App, policy fulfillment.RetryPolicy, client downloader.Client) *fulfillment.RetryController {
	t.Helper()
	qualitySvc := quality.NewService(quality.NewRepository(app.DB))
	controller, err := fulfillment.NewRetryController(fulfillment.NewRepository(app.DB.DB), app.Fulfillment, app.Indexers, qualitySvc, client, app.Clock, policy, fulfillment.DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	controller.Register(app.Work)
	return controller
}

func retryIntent(t *testing.T, app *App, key string) *fulfillment.Intent {
	t.Helper()
	intent, _, err := app.Fulfillment.CreateIntent(fulfillment.CreateIntentCommand{MediaType: fulfillment.MediaTypeMovie, ExternalKey: key, Title: "Retry Movie", Year: 2026, Monitored: true, QualityProfileID: 1, Actor: fulfillment.ActorSystem})
	if err != nil {
		t.Fatal(err)
	}
	return intent
}

func TestAdvanceInitialClearsStaleRetryState(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	intent := retryIntent(t, app, "tmdb:retry:advance-clears-stale")
	controller := newRetryController(t, app, fulfillment.DefaultRetryPolicy())
	seedRetryCandidate(t, app, intent)
	repo := fulfillment.NewRepository(app.DB.DB)

	// Reproduce the stale escalation state: a configuration-class fault parks
	// the retry controller with next_action = needs_attention.
	if err := controller.Schedule(intent.ID, fulfillment.RetryConfiguration, time.Time{}); err != nil {
		t.Fatal(err)
	}
	state, err := repo.GetRetryState(intent.ID)
	if err != nil || state.NextAction != "needs_attention" {
		t.Fatalf("retry state after schedule = %+v err=%v, want needs_attention", state, err)
	}

	// A completed search with an accepted candidate must start the successor
	// and drop the stale retry state instead of leaving "needs your attention".
	if err := controller.AdvanceInitial(context.Background(), intent.ID, &fulfillment.SearchResult{}, nil, "advance-clear-stale"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetRetryState(intent.ID); !errors.Is(err, fulfillment.ErrNotFound) {
		t.Fatalf("retry state remains after AdvanceInitial success: %v", err)
	}
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("attempts = %d err=%v, want one successor attempt", len(attempts), err)
	}
	if adds := app.QBit.Adds(); len(adds) != 1 {
		t.Fatalf("qBittorrent adds = %d, want 1", len(adds))
	}
}

func TestAdvanceInitialDuplicateKeepsLiveAttempt(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	intent := retryIntent(t, app, "tmdb:retry:duplicate-initial")
	controller := newRetryController(t, app, fulfillment.DefaultRetryPolicy())
	seedRetryCandidate(t, app, intent)

	if err := controller.AdvanceInitial(context.Background(), intent.ID, &fulfillment.SearchResult{}, nil, "initial-first"); err != nil {
		t.Fatal(err)
	}
	if err := controller.AdvanceInitial(context.Background(), intent.ID, &fulfillment.SearchResult{}, nil, "initial-duplicate"); err != nil {
		t.Fatal(err)
	}

	repo := fulfillment.NewRepository(app.DB.DB)
	got, err := repo.GetIntent(intent.ID)
	if err != nil || got.State != fulfillment.IntentAttempting {
		t.Fatalf("intent = %+v err=%v, want attempting", got, err)
	}
	if _, err := repo.GetRetryState(intent.ID); !errors.Is(err, fulfillment.ErrNotFound) {
		t.Fatalf("retry state remains after duplicate completion: %v", err)
	}
	if attempts, err := repo.ListAttemptsByIntent(intent.ID); err != nil || len(attempts) != 1 {
		t.Fatalf("attempts = %d err=%v, want one", len(attempts), err)
	}
}

func TestInterventionRetryStartsDownloadAttempt(t *testing.T) {
	app := NewApp(t, "retry-api-key")
	// HD-1080p (profile 2) only allows the 1080p qualities and NOT Unknown.
	// The search persists the candidate's parsed release wrapped as
	// {"release": {...}}; selection must still resolve BluRay/1080p correctly
	// instead of treating every candidate as Unknown quality.
	movie := &movies.Movie{TmdbID: 9100, Title: "Attempt Movie", Year: 2023, Monitored: true, QualityProfileID: 2}
	if err := app.MovieSvc.Add(movie, false); err != nil {
		t.Fatalf("add failed: %v", err)
	}
	repo := fulfillment.NewRepository(app.DB.DB)
	intent, err := repo.GetIntentByExternalKey(fulfillment.MediaTypeMovie, "tmdb:9100")
	if err != nil {
		t.Fatalf("intent lookup failed: %v", err)
	}
	if _, _, err := app.Fulfillment.ApplyIntentTransition(fulfillment.TransitionCommand{EntityID: intent.ID, To: fulfillment.IntentNeedsAttention.State(), Reason: fulfillment.ReasonNeedsAttentionNoCandidates, Actor: fulfillment.ActorSystem}); err != nil {
		t.Fatal(err)
	}
	current, err := repo.GetIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}

	const hash = "0123456789012345678901234567890123456789"
	app.Indexer.SetResults("Attempt Movie 2023", []indexer.Torrent{{
		Name: "Attempt.Movie.2023.1080p.BluRay", Magnet: "magnet:?xt=urn:btih:" + hash, SizeBytes: 4 << 30, Seeds: 10, Leeches: 2,
	}})

	// A manual retry must turn the completed search into a durable download
	// attempt, not leave candidates listed but never acted on.
	if _, err := app.Intervention.Execute(context.Background(), "user:1", fulfillment.InterventionCommand{IntentID: intent.ID, Version: current.PolicyVersion, IdempotencyKey: "manual-retry-1", Action: fulfillment.InterventionRetry}); err != nil {
		t.Fatal(err)
	}
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("attempts = %d err=%v, want one download attempt", len(attempts), err)
	}
	if adds := app.QBit.Adds(); len(adds) != 1 {
		t.Fatalf("qBittorrent adds = %d, want 1", len(adds))
	}
	if _, err := repo.GetRetryState(intent.ID); !errors.Is(err, fulfillment.ErrNotFound) {
		t.Fatalf("stale retry state remains after manual retry advanced: %v", err)
	}
}
