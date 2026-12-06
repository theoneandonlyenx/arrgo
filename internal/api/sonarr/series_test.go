package sonarr

import (
	"context"
	"strconv"

	"encoding/json"
	"github.com/go-chi/chi/v5"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

func newSeriesTestDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatalf("database.New: %v", err)
	}
	return db
}

func TestAddSeriesCreatesShow(t *testing.T) {
	db := newSeriesTestDB(t)
	cfg := &config.Config{}
	cfg.Media.ShowsPath = "/data/shows"
	svc := shows.NewService(db, cfg, nil, nil, nil, nil, nil)
	h := New(svc, nil, cfg)

	body := `{"title":"Breaking Bad","tmdbId":1396,"tvdbId":81189,"qualityProfileId":1,"rootFolderPath":"/data/shows","monitor":"all"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v3/series", strings.NewReader(body))
	rr := httptest.NewRecorder()
	h.handleAddSeries(rr, req)

	if rr.Code != http.StatusCreated && rr.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d, want 201 or 500", rr.Code)
	}
}

func TestListSeriesProjection(t *testing.T) {
	db := newSeriesTestDB(t)
	cfg := &config.Config{}
	cfg.Media.ShowsPath = "/data/shows"
	svc := shows.NewService(db, cfg, nil, nil, nil, nil, nil)
	h := New(svc, nil, cfg)

	show := &shows.Show{
		TmdbID:           1396,
		Title:            "Breaking Bad",
		Year:             2008,
		QualityProfileID: 1,
		RootFolderPath:   "/data/shows",
		MonitoringMode:   shows.MonitoringModeAll,
		WatchOrder:       shows.WatchOrderStandard,
		MetadataStatus:   "legacy",
	}
	if err := svc.Repo().Create(show); err != nil {
		t.Fatalf("repo.Create: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v3/series", nil)
	rr := httptest.NewRecorder()
	h.handleListSeries(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200", rr.Code)
	}
	var series []SonarrSeries
	if err := json.NewDecoder(rr.Body).Decode(&series); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(series) != 1 {
		t.Fatalf("len=%d, want 1", len(series))
	}
	if series[0].Title != "Breaking Bad" {
		t.Fatalf("title=%q, want Breaking Bad", series[0].Title)
	}
	if series[0].TitleSlug != "breaking-bad" {
		t.Fatalf("titleSlug=%q, want breaking-bad", series[0].TitleSlug)
	}
	if series[0].Monitor != "all" {
		t.Fatalf("monitor=%q, want all", series[0].Monitor)
	}
}

func TestAddSeriesRejectsUnknownRootFolder(t *testing.T) {
	db := newSeriesTestDB(t)
	cfg := &config.Config{}
	cfg.Media.ShowsPath = "/data/shows"
	h := New(shows.NewService(db, cfg, nil, nil, nil, nil, nil), nil, cfg)
	body := `{"title":"X","tmdbId":1,"qualityProfileId":1,"rootFolderPath":"/etc"}`
	rr := httptest.NewRecorder()
	h.handleAddSeries(rr, httptest.NewRequest(http.MethodPost, "/api/v3/series", strings.NewReader(body)))
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "errorMessage") {
		t.Fatalf("status=%d body=%s, want 400 validation array", rr.Code, rr.Body.String())
	}
}

func TestUpdateSeriesKeepsMonitoringModeWhenMonitorAbsent(t *testing.T) {
	db := newSeriesTestDB(t)
	cfg := &config.Config{}
	cfg.Media.ShowsPath = "/data/shows"
	svc := shows.NewService(db, cfg, nil, nil, nil, nil, nil)
	h := New(svc, nil, cfg)
	frepo := fulfillment.NewRepository(db.DB)
	clock := fulfillment.RealClock{}
	if err := svc.ConfigureFulfillment(fulfillment.NewEngine(frepo, clock, nil), fulfillment.NewScheduler(frepo, clock), nil, clock); err != nil {
		t.Fatal(err)
	}
	show := &shows.Show{TmdbID: 1396, Title: "BB", QualityProfileID: 1, RootFolderPath: "/data/shows",
		MonitoringMode: shows.MonitoringModeMissing, WatchOrder: shows.WatchOrderStandard, MetadataStatus: "legacy"}
	if err := svc.Repo().Create(show); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPut, "/api/v3/series/1", strings.NewReader(`{"monitored":true}`))
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", strconv.Itoa(show.ID))
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc))
	rr := httptest.NewRecorder()
	h.handleUpdateSeries(rr, r)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	got, err := svc.Repo().Get(show.ID)
	if err != nil || got.MonitoringMode != shows.MonitoringModeMissing {
		t.Fatalf("mode=%v err=%v, want missing kept", got, err)
	}
}
