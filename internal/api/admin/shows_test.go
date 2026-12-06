package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/shows"

	"github.com/go-chi/chi/v5"
)

func newShowsTestHandler(t *testing.T) (*Handler, *shows.Service, *database.DB) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc := shows.NewService(db, &config.Config{}, nil, nil, nil, nil, nil)
	configureShowsFulfillment(t, svc, db)
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetShows(svc)
	return h, svc, db
}

func TestListShowsEmpty(t *testing.T) {
	h, _, _ := newShowsTestHandler(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodGet, "/shows/", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("expected empty array, got %q", rec.Body.String())
	}
}

func TestAddShowRequiresTmdbID(t *testing.T) {
	h, _, _ := newShowsTestHandler(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodPost, "/shows/", strings.NewReader(`{"title":"No ID"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", rec.Code)
	}
}

func TestAddShowWithoutTmdbFailsGracefully(t *testing.T) {
	h, _, _ := newShowsTestHandler(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	// Without a TMDb client, Add still creates the show with empty inventory: metadata fetch is best-effort.
	req := httptest.NewRequest(http.MethodPost, "/shows/", strings.NewReader(`{"tmdbId":1396,"title":"Breaking Bad","year":2008,"monitored":true,"qualityProfileId":1,"rootFolderPath":"/shows"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
		t.Fatalf("status=%d, want 200/201 (created with empty inventory)", rec.Code)
	}
}

func TestGetShowNotFound(t *testing.T) {
	h, _, _ := newShowsTestHandler(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodGet, "/shows/9999", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404", rec.Code)
	}
}

func TestUpdateShowNotFound(t *testing.T) {
	h, _, _ := newShowsTestHandler(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodPut, "/shows/9999", strings.NewReader(`{"monitored":true,"qualityProfileId":1,"rootFolderPath":"/shows"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404", rec.Code)
	}
}

func TestShowLookupRequiresTerm(t *testing.T) {
	h, _, _ := newShowsTestHandler(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodGet, "/shows/lookup", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", rec.Code)
	}
}

func TestShowsServiceUnavailableGuard(t *testing.T) {
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodGet, "/shows/", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d, want 503", rec.Code)
	}
}

func TestAddShowAndGetRoundTrip(t *testing.T) {
	h, svc, db := newShowsTestHandler(t)
	repo := shows.NewRepository(db)
	show := &shows.Show{TmdbID: 1396, Title: "Breaking Bad", Year: 2008, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", WatchOrder: shows.WatchOrderStandard}
	if err := repo.Create(show); err != nil {
		t.Fatal(err)
	}
	_ = svc
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodGet, "/shows/1", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	var detail shows.ShowDetail
	if err := json.NewDecoder(rec.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	if detail.Show.Title != "Breaking Bad" || detail.Show.Year != 2008 {
		t.Fatalf("unexpected show: %+v", detail.Show)
	}
}

func TestHandleShowMonitoring(t *testing.T) {
	h, svc, _ := newShowsTestHandler(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	show := &shows.Show{TmdbID: 1396, Title: "Breaking Bad", Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", WatchOrder: shows.WatchOrderStandard, MonitoringMode: shows.MonitoringModeAll}
	if err := svc.Repo().Create(show); err != nil {
		t.Fatal(err)
	}
	if err := svc.Repo().ReplaceInventory(show.ID, []shows.Season{{ShowID: show.ID, SeasonNumber: 1, Monitored: true}}, []shows.Episode{{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 1, Title: "Pilot", AirDate: "2008-01-20", Monitored: true}}); err != nil {
		t.Fatal(err)
	}

	body := `{"mode":"future"}`
	req := httptest.NewRequest(http.MethodPost, "/shows/1/monitoring", strings.NewReader(body))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200: %s", rec.Code, rec.Body.String())
	}
	var detail shows.ShowDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Show.MonitoringMode != shows.MonitoringModeFuture {
		t.Errorf("mode=%s, want future", detail.Show.MonitoringMode)
	}
	if detail.Wanted.Mode != shows.MonitoringModeFuture {
		t.Errorf("wanted.mode=%s, want future", detail.Wanted.Mode)
	}
}

func TestHandleShowMonitoringInvalidMode(t *testing.T) {
	h, svc, _ := newShowsTestHandler(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	show := &shows.Show{TmdbID: 1396, Title: "Breaking Bad", Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", WatchOrder: shows.WatchOrderStandard, MonitoringMode: shows.MonitoringModeAll}
	if err := svc.Repo().Create(show); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/shows/1/monitoring", strings.NewReader(`{"mode":"bogus"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", rec.Code)
	}
}

func TestHandleShowReadiness(t *testing.T) {
	h, svc, _ := newShowsTestHandler(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	show := &shows.Show{TmdbID: 1396, Title: "Breaking Bad", Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", WatchOrder: shows.WatchOrderStandard, MonitoringMode: shows.MonitoringModeAll}
	if err := svc.Repo().Create(show); err != nil {
		t.Fatal(err)
	}
	if err := svc.Repo().ReplaceInventory(show.ID, []shows.Season{{ShowID: show.ID, SeasonNumber: 1, Monitored: true}}, []shows.Episode{
		{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 1, Title: "Pilot", AirDate: "2008-01-20", Monitored: true},
		{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 2, Title: "Cat's in the Bag", AirDate: "2008-01-27", Monitored: true},
	}); err != nil {
		t.Fatal(err)
	}
	episodes, err := svc.Repo().Episodes(show.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ep := range episodes {
		if err := svc.Repo().SetEpisodeMonitored(ep.ID, true); err != nil {
			t.Fatal(err)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/shows/1/readiness", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200: %s", rec.Code, rec.Body.String())
	}
	var proj shows.ReadinessProjection
	if err := json.Unmarshal(rec.Body.Bytes(), &proj); err != nil {
		t.Fatal(err)
	}
	if proj.ReadyToStart == nil || proj.ReadyToStart.EpisodeNumber != 1 {
		t.Errorf("readyToStart=%+v, want S1E1", proj.ReadyToStart)
	}
	if proj.AvailableThrough != nil {
		t.Errorf("availableThrough=%+v, want nil (no fulfilled intents)", proj.AvailableThrough)
	}
	if len(proj.Frontier) != 0 {
		t.Errorf("frontier=%d, want 0 (no active downloads)", len(proj.Frontier))
	}
}

func TestHandleShowReadinessNotFound(t *testing.T) {
	h, _, _ := newShowsTestHandler(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodGet, "/shows/9999/readiness", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404", rec.Code)
	}
}

// seedShowsOperationEpisode seeds one monitored episode and a wanted intent for S1E1.
func seedShowsOperationEpisode(t *testing.T, svc *shows.Service, db *database.DB) {
	t.Helper()
	repo := shows.NewRepository(db)
	show := &shows.Show{TmdbID: 1396, Title: "Breaking Bad", Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", WatchOrder: shows.WatchOrderStandard, MonitoringMode: shows.MonitoringModeAll}
	if err := repo.Create(show); err != nil {
		t.Fatal(err)
	}
	if err := repo.ReplaceInventory(show.ID, []shows.Season{{ShowID: show.ID, SeasonNumber: 1, Monitored: true}}, []shows.Episode{
		{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 1, Title: "Pilot", AirDate: "2008-01-20", Monitored: true},
		{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 2, Title: "Cat's in the Bag", AirDate: "2008-01-27", Monitored: true},
	}); err != nil {
		t.Fatal(err)
	}
	episodes, err := repo.Episodes(show.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ep := range episodes {
		if err := repo.SetEpisodeMonitored(ep.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	fulfillmentRepo := fulfillment.NewRepository(db.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeEpisode, ExternalKey: "tmdb:1396:s1e1", Title: "Breaking Bad", Monitored: true, State: fulfillment.IntentWanted, Reason: fulfillment.ReasonCandidatesReady, PolicyVersion: 1, QualityProfileID: 1, CreatedAt: now, UpdatedAt: now}
	if err := fulfillmentRepo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	_ = svc
}

func TestHandleShowTimeline(t *testing.T) {
	h, svc, db := newShowsTestHandler(t)
	seedShowsOperationEpisode(t, svc, db)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodGet, "/shows/1/timeline", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200: %s", rec.Code, rec.Body.String())
	}
	var timeline shows.ShowTimeline
	if err := json.Unmarshal(rec.Body.Bytes(), &timeline); err != nil {
		t.Fatal(err)
	}
	if len(timeline.Episodes) != 1 || timeline.Episodes[0].Episode != 1 {
		t.Fatalf("timeline = %+v, want the intent-backed episode row", timeline)
	}
}

func TestHandleShowTimelineNotFound(t *testing.T) {
	h, _, _ := newShowsTestHandler(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodGet, "/shows/9999/timeline", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404", rec.Code)
	}
}

func TestHandleShowOperations(t *testing.T) {
	h, svc, db := newShowsTestHandler(t)
	seedShowsOperationEpisode(t, svc, db)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodGet, "/shows/1/operations", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200: %s", rec.Code, rec.Body.String())
	}
	var ops shows.ShowOperations
	if err := json.Unmarshal(rec.Body.Bytes(), &ops); err != nil {
		t.Fatal(err)
	}
	if len(ops.Episodes) != 1 || ops.Episodes[0].Episode != 1 {
		t.Fatalf("operations = %+v, want the intent-backed episode row", ops)
	}
}

func TestHandleEpisodeOperations(t *testing.T) {
	h, svc, db := newShowsTestHandler(t)
	seedShowsOperationEpisode(t, svc, db)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodGet, "/shows/1/seasons/1/episodes/1/operations", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200: %s", rec.Code, rec.Body.String())
	}
	var ops shows.EpisodeOperations
	if err := json.Unmarshal(rec.Body.Bytes(), &ops); err != nil {
		t.Fatal(err)
	}
	if ops.State != string(fulfillment.IntentWanted) || ops.Episode == nil {
		t.Fatalf("operations = %+v, want wanted episode state", ops)
	}
}

func TestHandleEpisodeOperationsNotFound(t *testing.T) {
	h, _, _ := newShowsTestHandler(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodGet, "/shows/9999/seasons/1/episodes/1/operations", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404", rec.Code)
	}
}

func TestHandleEpisodeOperationRequiresFulfillmentControl(t *testing.T) {
	h, svc, db := newShowsTestHandler(t)
	seedShowsOperationEpisode(t, svc, db)
	h.SetFulfillmentIntervention(nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodPost, "/shows/1/seasons/1/episodes/1/operations/retry", strings.NewReader(`{"version":1,"idempotencyKey":"k"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d, want 503 without fulfillment control", rec.Code)
	}
}

func TestHandleEpisodeOperationForwardsCommand(t *testing.T) {
	h, svc, db := newShowsTestHandler(t)
	seedShowsOperationEpisode(t, svc, db)
	control := &movieOperationControl{}
	h.SetFulfillmentIntervention(control)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodPost, "/shows/1/seasons/1/episodes/1/operations/retry", strings.NewReader(`{"version":1,"idempotencyKey":"retry-e1"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200: %s", rec.Code, rec.Body.String())
	}
	if control.command.Action != fulfillment.InterventionRetry {
		t.Fatalf("command=%#v, want retry action", control.command)
	}
	if control.command.IntentID == 0 || control.command.Version != 1 || control.command.IdempotencyKey != "retry-e1" {
		t.Fatalf("command=%#v, want intent target + version + idempotency", control.command)
	}
}

func TestHandleEpisodeOperationInvalidBody(t *testing.T) {
	h, svc, db := newShowsTestHandler(t)
	seedShowsOperationEpisode(t, svc, db)
	h.SetFulfillmentIntervention(&movieOperationControl{})
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodPost, "/shows/1/seasons/1/episodes/1/operations/retry", strings.NewReader(`{"candidateRank":1}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400 (missing version/idempotencyKey)", rec.Code)
	}
}

func TestHandleCancelShow(t *testing.T) {
	h, svc, db := newShowsTestHandler(t)
	seedShowsOperationEpisode(t, svc, db)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodPost, "/shows/1/cancel", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status=%d, want 204: %s", rec.Code, rec.Body.String())
	}
	show, err := svc.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	if show == nil || show.Show.Monitored {
		t.Fatalf("show=%+v, want unmonitored (cancel, not delete)", show)
	}
	for _, intent := range mustListIntents(t, db) {
		if intent.State == fulfillment.IntentWanted || intent.State == fulfillment.IntentSearching {
			t.Fatalf("intent %s still active after cancel: %s", intent.ExternalKey, intent.State)
		}
	}
}

func TestHandleCancelShowNotFound(t *testing.T) {
	h, _, _ := newShowsTestHandler(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodPost, "/shows/9999/cancel", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404", rec.Code)
	}
}

func TestHandleCancelSeason(t *testing.T) {
	h, svc, db := newShowsTestHandler(t)
	seedShowsOperationEpisode(t, svc, db)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodPost, "/shows/1/seasons/1/cancel", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status=%d, want 204: %s", rec.Code, rec.Body.String())
	}
	for _, intent := range mustListIntents(t, db) {
		if intent.State == fulfillment.IntentWanted || intent.State == fulfillment.IntentSearching {
			t.Fatalf("intent %s still active after season cancel: %s", intent.ExternalKey, intent.State)
		}
	}
}

func mustListIntents(t *testing.T, db *database.DB) []*fulfillment.Intent {
	t.Helper()
	intents, err := fulfillment.NewRepository(db.DB).ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	return intents
}
func TestHandleCancelSeasonNotFound(t *testing.T) {
	h, _, _ := newShowsTestHandler(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodPost, "/shows/9999/seasons/1/cancel", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404", rec.Code)
	}
}

func configureShowsFulfillment(t *testing.T, svc *shows.Service, db *database.DB) {
	t.Helper()
	clock := &adminClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	fulfillmentRepo := fulfillment.NewRepository(db.DB)
	engine := fulfillment.NewEngine(fulfillmentRepo, clock, nil)
	scheduler := fulfillment.NewScheduler(fulfillmentRepo, clock)
	if err := svc.ConfigureFulfillment(engine, scheduler, nil, clock); err != nil {
		t.Fatal(err)
	}
}

type adminClock struct{ now time.Time }

func (c *adminClock) Now() time.Time { return c.now }
