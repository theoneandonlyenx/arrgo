package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/auth"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/events"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/server"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

func TestFulfillmentRuntimeLifecycleReconcilesDurableWorkAndServesAdminCommand(t *testing.T) {
	db := newTestDB(t)
	client := &runtimeDownloader{
		scheduledCallStarted: make(chan struct{}, 1),
		restartedCallStarted: make(chan struct{}, 1),
	}

	workSched, reconciler, intervention, _, err := newFulfillmentRuntime(db, client, events.NewManager())
	if err != nil {
		t.Fatalf("new fulfillment runtime: %v", err)
	}
	if reconciler == nil {
		t.Fatal("reconciler is nil")
	}
	startFulfillmentRuntime(workSched, reconciler)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = stopFulfillmentRuntime(ctx, workSched, reconciler)
	})

	select {
	case <-client.scheduledCallStarted:
	case <-time.After(time.Second):
		t.Fatal("scheduled reconciliation did not call downloader")
	}

	userSvc := auth.NewUserService(db.DB)
	user, err := userSvc.CreateUser("admin", "password")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	sessionSvc := auth.NewSessionService(db.DB)
	sessionID, err := sessionSvc.CreateSession(user)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	srv := server.New(&config.Config{}, db, nil, client, nil, nil, nil, settings.NewService(db.DB), userSvc, sessionSvc, events.NewManager(), nil, workSched, downloaderReconciliationSource(reconciler))
	srv.SetFulfillmentIntervention(intervention)

	req := httptest.NewRequest(http.MethodPost, "/api/admin/downloader/reconcile", nil)
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: sessionID})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	var health struct {
		Name  string `json:"name"`
		State string `json:"state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode reconcile response: %v", err)
	}
	if health.Name != "runtime-test" || health.State != "healthy" {
		t.Fatalf("reconcile response = %+v, want healthy configured downloader", health)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := stopFulfillmentRuntime(ctx, workSched, reconciler); err != nil {
		t.Fatalf("stop fulfillment runtime: %v", err)
	}
	items, err := workSched.ListWorkItems()
	if err != nil {
		t.Fatalf("list work items: %v", err)
	}
	var globalReconcile []fulfillment.WorkStatusView
	for _, item := range items {
		if item.Kind == fulfillment.WorkKindDownloaderReconcile && item.IntentID == fulfillment.SystemWorkIntentID {
			globalReconcile = append(globalReconcile, item)
		}
	}
	if len(globalReconcile) != 1 || globalReconcile[0].State != fulfillment.WorkPending || globalReconcile[0].Attempts != 0 {
		t.Fatalf("work items = %+v, want one pending global downloader reconciliation item with zero attempts after shutdown", items)
	}

	startFulfillmentRuntime(workSched, reconciler)
	select {
	case <-client.restartedCallStarted:
	case <-time.After(time.Second):
		t.Fatal("restarted scheduler did not process pending reconciliation")
	}
}

func TestFulfillmentRuntimeUsesHealthEvaluationCadence(t *testing.T) {
	db := newTestDB(t)
	policy := fulfillment.DefaultHealthPolicy()
	policy.NextEvaluationInterval = time.Second
	workSched, reconciler, _, _, err := newFulfillmentRuntime(db, &runtimeDownloader{}, events.NewManager(), policy)
	if err != nil {
		t.Fatal(err)
	}
	items, err := workSched.ListWorkItems()
	if err != nil {
		t.Fatalf("work items = %#v, err = %v", items, err)
	}
	var reconcileWork *fulfillment.WorkStatusView
	for i := range items {
		if items[i].Kind == fulfillment.WorkKindDownloaderReconcile {
			reconcileWork = &items[i]
			break
		}
	}
	if reconciler == nil || reconcileWork == nil || reconcileWork.RunAt.IsZero() {
		t.Fatalf("reconciler = %#v, work = %#v", reconciler, items)
	}
	if reconciler.Cadence() != policy.NextEvaluationInterval {
		t.Fatalf("cadence = %s, want %s", reconciler.Cadence(), policy.NextEvaluationInterval)
	}
}

func TestFulfillmentRuntimePassesConfiguredSourceReliabilityPolicyToRetryController(t *testing.T) {
	db := newTestDB(t)
	managed := indexer.NewService(indexer.NewRepository(db.DB), indexer.NewRegistry(nil), nil)
	qualitySvc := quality.NewService(quality.NewRepository(db))
	reliabilityPolicy := sourceReliabilityPolicy(config.SourceReliabilityConfig{MinimumSamples: -1})

	_, _, _, _, err := newFulfillmentRuntimeWithRetry(db, &runtimeDownloader{}, events.NewManager(), managed, qualitySvc, fulfillment.DefaultHealthPolicy(), fulfillment.DefaultRetryPolicy(), reliabilityPolicy, fulfillment.DefaultVerificationPolicy(), fulfillment.DefaultImportPolicy(), nil, nil)
	if err == nil {
		t.Fatal("runtime did not pass configured source reliability policy to retry controller")
	}
}

func TestFulfillmentRuntimeReRanksStaleReservoirsInBackgroundWithStoredIdentity(t *testing.T) {
	db := newTestDB(t)
	var tmdbCalls atomic.Int32
	release := make(chan struct{})
	tmdbServer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		tmdbCalls.Add(1)
		<-release
	}))
	t.Cleanup(tmdbServer.Close)
	t.Cleanup(func() { close(release) })
	tmdbClient := tmdb.NewClient("test")
	tmdbClient.SetBaseURL(tmdbServer.URL)

	qualitySvc := quality.NewService(quality.NewRepository(db))
	movieSvc := movies.NewService(db, &config.Config{}, nil, tmdbClient, qualitySvc, nil, nil, nil)
	if err := movies.NewRepository(db).Create(&movies.Movie{TmdbID: 94329, Title: "The Raid", Year: 2011, QualityProfileID: 1, RootFolderPath: "/movies"}); err != nil {
		t.Fatal(err)
	}
	repo := fulfillment.NewRepository(db.DB)
	now := time.Now()
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:94329", Title: "The Raid", Year: 2011, Monitored: true,
		QualityProfileID: 1, RootFolderPath: "/movies", State: fulfillment.IntentWanted, Reason: fulfillment.ReasonIntentCreated, PolicyVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	profile, err := qualitySvc.Get(1)
	if err != nil || profile == nil {
		t.Fatalf("profile: %v", err)
	}
	hash := "0123456789abcdef0123456789abcdef01234567"
	raw := `[{"name":"The.Raid.2011.1080p.BluRay.x264-GRP","magnet":"magnet:?xt=urn:btih:` + hash + `","source":"fixture","sizeBytes":8589934592,"seeds":20}]`
	if err := repo.UpsertReservoirEntry(&fulfillment.CandidateReservoirEntry{IntentID: intent.ID, InfoHash: hash, Title: "The.Raid.2011.1080p.BluRay.x264-GRP", Raw: raw,
		PolicyVersion: profile.PolicyVersion - 1, FirstSeenAt: now, LastSeenAt: now}); err != nil {
		t.Fatal(err)
	}
	managed := indexer.NewService(indexer.NewRepository(db.DB), indexer.NewRegistry(nil), nil)

	started := time.Now()
	workSched, reconciler, _, _, err := newFulfillmentRuntimeWithRetry(db, &runtimeDownloader{}, events.NewManager(), managed, qualitySvc, fulfillment.DefaultHealthPolicy(), fulfillment.DefaultRetryPolicy(), fulfillment.DefaultSourceReliabilityPolicy(), fulfillment.DefaultVerificationPolicy(), fulfillment.DefaultImportPolicy(), nil, movieSvc)
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("runtime construction took %s", elapsed)
	}
	startFulfillmentRuntime(workSched, reconciler)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = stopFulfillmentRuntime(ctx, workSched, reconciler)
	})

	deadline := time.Now().Add(3 * time.Second)
	for {
		entries, err := repo.ListReservoirByIntent(intent.ID)
		if err != nil || len(entries) != 1 {
			t.Fatalf("entries = %d (%v), want 1", len(entries), err)
		}
		if entries[0].PolicyVersion == profile.PolicyVersion {
			if !entries[0].Accepted {
				t.Fatalf("re-ranked entry rejected: %s", entries[0].RejectReason)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background re-rank did not complete")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if tmdbCalls.Load() != 0 {
		t.Fatalf("tmdb calls = %d, want none during re-rank", tmdbCalls.Load())
	}
}

// runtimeDownloader controls the external boundary while the runtime, durable
// scheduler, reconciler, authentication, and admin route stay real.
type runtimeDownloader struct {
	scheduledCallStarted chan struct{}
	restartedCallStarted chan struct{}
	listCalls            atomic.Int32
}

func (d *runtimeDownloader) Name() string { return "runtime-test" }

func (d *runtimeDownloader) Capabilities() downloader.Capabilities { return downloader.Capabilities{} }

func (d *runtimeDownloader) Probe(context.Context) error { return nil }

func (d *runtimeDownloader) Add(context.Context, string, downloader.AddOptions) error { return nil }

func (d *runtimeDownloader) Inspect(context.Context, string) (*downloader.Torrent, error) {
	return nil, nil
}

func (d *runtimeDownloader) List(ctx context.Context, _ downloader.ListFilter) ([]downloader.Torrent, error) {
	switch d.listCalls.Add(1) {
	case 1:
		d.scheduledCallStarted <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	case 3:
		d.restartedCallStarted <- struct{}{}
	}
	return []downloader.Torrent{}, nil
}

func (d *runtimeDownloader) GetFiles(context.Context, string) ([]downloader.FileInfo, error) {
	return nil, nil
}

func (d *runtimeDownloader) Remove(context.Context, string, downloader.RemoveOptions) error {
	return nil
}

func (d *runtimeDownloader) Pause(context.Context, ...string) error { return nil }

func (d *runtimeDownloader) Resume(context.Context, ...string) error { return nil }

func (d *runtimeDownloader) Recheck(context.Context, ...string) error { return nil }

func (d *runtimeDownloader) Reannounce(context.Context, ...string) error { return nil }

func (d *runtimeDownloader) SetQueuePriority(context.Context, string, downloader.QueuePriority) error {
	return nil
}

func (d *runtimeDownloader) SetFilePriority(context.Context, string, []int, downloader.FilePriority) error {
	return nil
}

func (d *runtimeDownloader) Trackers(context.Context, string) ([]downloader.TrackerStatus, error) {
	return nil, nil
}

func TestFulfillmentRuntimeWithoutDownloaderLeavesAdminHealthNotConfigured(t *testing.T) {
	db := newTestDB(t)
	workSched, reconciler, _, _, err := newFulfillmentRuntime(db, nil, events.NewManager())
	if err != nil {
		t.Fatalf("new fulfillment runtime: %v", err)
	}
	if reconciler != nil {
		t.Fatal("reconciler is configured without a downloader")
	}
	items, err := workSched.ListWorkItems()
	if err != nil {
		t.Fatalf("list work items: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("work items = %+v, want none without a downloader", items)
	}

	userSvc := auth.NewUserService(db.DB)
	user, err := userSvc.CreateUser("admin", "password")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	sessionSvc := auth.NewSessionService(db.DB)
	sessionID, err := sessionSvc.CreateSession(user)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	srv := server.New(&config.Config{}, db, nil, nil, nil, nil, nil, settings.NewService(db.DB), userSvc, sessionSvc, events.NewManager(), nil, workSched, downloaderReconciliationSource(reconciler))

	req := httptest.NewRequest(http.MethodGet, "/api/admin/downloader/health", nil)
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: sessionID})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	var health struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if health.Reason != "not_configured" {
		t.Fatalf("health reason = %q, want not_configured", health.Reason)
	}
}

func TestHealthPolicyMapsNonDefaultConfig(t *testing.T) {
	cfg := config.AttemptHealthConfig{MetadataGraceSeconds: 11, PeerGraceSeconds: 12, ThroughputWindowSeconds: 13,
		NoProgressSeconds: 14, TargetETASeconds: 45 * 60, NormalETASeconds: 2 * 3600, NormalETASustainSeconds: 15 * 60,
		HardETASeconds: 6 * 3600, HardETASustainSeconds: 16 * 60, AvailabilitySustainSeconds: 17 * 60,
		NextEvaluationSeconds: 18, SwitchDwellSeconds: 19, SwitchCooldownSeconds: 20, SwitchWindowSeconds: 21,
		TrialObservationSeconds: 22}
	policy := healthPolicy(cfg)
	if policy.MetadataGrace != 11*time.Second || policy.ThroughputWindow != 13*time.Second ||
		policy.TargetETA != 45*time.Minute || policy.NormalETACap != 2*time.Hour || policy.HardETACap != 6*time.Hour ||
		policy.NextEvaluationInterval != 18*time.Second || policy.SwitchCooldown != 20*time.Second ||
		policy.SwitchWindow != 21*time.Second || policy.TrialObservation != 22*time.Second {
		t.Fatalf("non-default knobs did not reach the policy: %#v", policy)
	}
	if fallback := healthPolicy(config.AttemptHealthConfig{NormalETASeconds: 3600, HardETASeconds: 7200}); fallback.Version != fulfillment.DefaultHealthPolicy().Version {
		t.Fatalf("invalid config must fall back to defaults, got %#v", fallback)
	}
}

func newTestDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatalf("new database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestSubtitleServiceIsWiredWithProbe(t *testing.T) {
	if !newSubtitleService(nil).HasProbe() {
		t.Fatal("application wiring constructed the subtitle service without a media probe")
	}
}
