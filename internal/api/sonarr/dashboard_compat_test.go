package sonarr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

func dashGet(t *testing.T, router *chi.Mux, url string, out any) {
	t.Helper()
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, url, nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", url, rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), out); err != nil {
		t.Fatalf("GET %s: decode: %v", url, err)
	}
}

type dashPage struct {
	Page         int              `json:"page"`
	PageSize     int              `json:"pageSize"`
	TotalRecords int              `json:"totalRecords"`
	Records      []map[string]any `json:"records"`
}

type fakeCutoff struct{ episodes []int }

func (f fakeCutoff) CutoffUnmetMovieIDs(context.Context) ([]int, error)   { return nil, nil }
func (f fakeCutoff) CutoffUnmetEpisodeIDs(context.Context) ([]int, error) { return f.episodes, nil }

type dashEnv struct {
	h      *Handler
	router *chi.Mux
	svc    *shows.Service
	repo   *fulfillment.Repository
}

func newDashEnv(t *testing.T) dashEnv {
	t.Helper()
	db := newSeriesTestDB(t)
	t.Cleanup(func() { db.Close() })
	cfg := &config.Config{}
	svc := shows.NewService(db, cfg, nil, nil, nil, nil, nil)
	h := New(svc, nil, cfg)
	repo := fulfillment.NewRepository(db.DB)
	h.SetServices(arrcommon.Services{Fulfillment: repo})
	router := chi.NewRouter()
	h.RegisterRoutes(router)
	return dashEnv{h: h, router: router, svc: svc, repo: repo}
}

// addShow creates a show with the given episodes (season 1, numbered from 1) aired on airDates.
func (e dashEnv) addShow(t *testing.T, tmdb int, title string, monitored bool, airDates ...string) *shows.Show {
	t.Helper()
	show := &shows.Show{TmdbID: tmdb, Title: title, Year: 2020, QualityProfileID: 1, RootFolderPath: "/tv", Monitored: monitored,
		MonitoringMode: shows.MonitoringModeAll, WatchOrder: shows.WatchOrderStandard, MetadataStatus: "legacy"}
	if err := e.svc.Repo().Create(show); err != nil {
		t.Fatal(err)
	}
	var eps []shows.Episode
	for i, d := range airDates {
		eps = append(eps, shows.Episode{SeasonNumber: 1, EpisodeNumber: i + 1, Title: title + " ep " + strconv.Itoa(i+1), AirDate: d})
	}
	if err := e.svc.Repo().ReplaceInventory(show.ID, []shows.Season{{SeasonNumber: 1, Monitored: true}}, eps); err != nil {
		t.Fatal(err)
	}
	stored, err := e.svc.Repo().Episodes(show.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ep := range stored {
		if err := e.svc.Repo().SetEpisodeMonitored(ep.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	return show
}

func TestSonarrDashboardNilServices(t *testing.T) {
	h := New(nil, nil, &config.Config{})
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	var health []any
	dashGet(t, router, "/health", &health)
	if health == nil || len(health) != 0 {
		t.Fatalf("health = %#v", health)
	}
	var hist dashPage
	dashGet(t, router, "/history", &hist)
	if hist.TotalRecords != 0 || hist.Records == nil || hist.PageSize != 10 {
		t.Fatalf("history = %+v", hist)
	}
	var arr []any
	dashGet(t, router, "/history/series?seriesId=1", &arr)
	if arr == nil || len(arr) != 0 {
		t.Fatalf("history/series = %#v", arr)
	}
	var host map[string]any
	dashGet(t, router, "/config/host", &host)
	if host["port"] != float64(8090) || host["instanceName"] != "ArrGo" {
		t.Fatalf("host = %v", host)
	}
	for _, url := range []string{"/calendar", "/wanted/missing", "/wanted/cutoff"} {
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, url, nil))
		if rr.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s without shows service = %d, want 503", url, rr.Code)
		}
	}
}

func TestSonarrCalendarWindow(t *testing.T) {
	env := newDashEnv(t)
	today := time.Now().UTC().Format("2006-01-02")
	far := time.Now().UTC().AddDate(0, 0, 30).Format("2006-01-02")
	show := env.addShow(t, 100, "Window", true, today, far)
	env.addShow(t, 101, "Other", true, "2001-01-01")

	var out []map[string]any
	dashGet(t, env.router, "/calendar", &out)
	if len(out) != 1 || out[0]["seriesId"] != float64(show.ID) || out[0]["airDate"] != today || out[0]["hasFile"] != false ||
		out[0]["monitored"] != true || out[0]["series"] != nil || out[0]["airDateUtc"] == nil {
		t.Fatalf("default window = %v", out)
	}
	dashGet(t, env.router, "/calendar?includeSeries=true", &out)
	if s, _ := out[0]["series"].(map[string]any); s["title"] != "Window" {
		t.Fatalf("includeSeries = %v", out)
	}
	dashGet(t, env.router, "/calendar?start=2000-01-01&end=2002-01-01", &out)
	if len(out) != 1 || out[0]["seriesId"] == float64(show.ID) {
		t.Fatalf("explicit window = %v", out)
	}

	eps, _ := env.svc.Repo().Episodes(show.ID)
	if err := env.svc.Repo().SetEpisodeMonitored(eps[0].ID, false); err != nil {
		t.Fatal(err)
	}
	dashGet(t, env.router, "/calendar", &out)
	if len(out) != 0 {
		t.Fatalf("unmonitored episode listed: %v", out)
	}
	dashGet(t, env.router, "/calendar?unmonitored=true", &out)
	if len(out) != 1 {
		t.Fatalf("unmonitored=true = %v", out)
	}
}

func TestSonarrWantedMissingAndCutoff(t *testing.T) {
	env := newDashEnv(t)
	future := time.Now().UTC().AddDate(1, 0, 0).Format("2006-01-02")
	a := env.addShow(t, 100, "Alpha", true, "2020-01-01", "2020-01-08", future)
	env.addShow(t, 101, "Bravo", true, "2021-01-01")
	env.addShow(t, 102, "Muted", false, "2019-01-01")

	var p dashPage
	dashGet(t, env.router, "/wanted/missing", &p)
	// Future and unmonitored-series episodes are not wanted; newest air date first.
	if p.TotalRecords != 3 || p.PageSize != 10 || p.Records[0]["airDate"] != "2021-01-01" || p.Records[0]["series"] != nil {
		t.Fatalf("missing = %+v", p)
	}
	dashGet(t, env.router, "/wanted/missing?pageSize=2&page=2&includeSeries=true&sortDirection=ascending", &p)
	if len(p.Records) != 1 || p.Records[0]["airDate"] != "2021-01-01" || p.Records[0]["series"] == nil || p.TotalRecords != 3 {
		t.Fatalf("paged = %+v", p)
	}
	dashGet(t, env.router, "/wanted/missing?monitored=false", &p)
	if p.TotalRecords != 4 {
		t.Fatalf("monitored=false total = %d, want 4", p.TotalRecords)
	}

	dashGet(t, env.router, "/wanted/cutoff", &p)
	if p.TotalRecords != 0 || p.Records == nil {
		t.Fatalf("cutoff without service = %+v", p)
	}
	eps, _ := env.svc.Repo().Episodes(a.ID)
	env.h.SetServices(arrcommon.Services{Cutoff: fakeCutoff{episodes: []int{eps[1].ID}}})
	dashGet(t, env.router, "/wanted/cutoff", &p)
	if p.TotalRecords != 1 || p.Records[0]["id"] != float64(eps[1].ID) {
		t.Fatalf("cutoff = %+v", p)
	}
}

func TestSonarrHistory(t *testing.T) {
	env := newDashEnv(t)
	show := env.addShow(t, 100, "Alpha", true, "2020-01-01", "2020-01-08")
	other := env.addShow(t, 101, "Bravo", true, "2020-01-01")
	eps, _ := env.svc.Repo().Episodes(show.ID)
	now := time.Now().UTC()

	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeShow, ExternalKey: "tmdb:100", Title: "Alpha", State: fulfillment.IntentSearching, PolicyVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := env.repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	episodeIntent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeEpisode, ExternalKey: "tmdb:101:s1e1", Title: "Bravo", State: fulfillment.IntentSearching, PolicyVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := env.repo.CreateIntent(episodeIntent); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, State: fulfillment.AttemptImported, Reason: fulfillment.ReasonAttemptImportCompleted, PolicyVersion: 1, InfoHash: "aa11"}
	if err := env.repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	plan := &fulfillment.ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: "/dl/a.mkv", DestinationPath: "/tv/a.mkv", RequestedMode: fulfillment.ImportModeCopy, EffectiveMode: fulfillment.ImportModeCopy, SizeBytes: 1, State: "committed", CreatedAt: now, UpdatedAt: now}
	if err := env.repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	file := &fulfillment.ImportedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID, ImportPlanID: plan.ID, SourcePath: plan.SourcePath, Path: plan.DestinationPath, SizeBytes: 1, Mode: fulfillment.ImportModeCopy, ImportedAt: now,
		Episodes: []parser.EpisodeRef{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}}}
	if err := env.repo.CreateImportedMediaFile(file); err != nil {
		t.Fatal(err)
	}
	if err := env.repo.CreateAttempt(&fulfillment.DownloadAttempt{IntentID: episodeIntent.ID, AttemptNumber: 1, State: fulfillment.AttemptFailed, Reason: fulfillment.ReasonAttemptFailedHealth, PolicyVersion: 1, InfoHash: "bb22"}); err != nil {
		t.Fatal(err)
	}

	var p dashPage
	dashGet(t, env.router, "/history", &p)
	// Alpha: one season-level grab (no episodeId) and imported x2 (two episodes); Bravo: grabbed and failed.
	if p.TotalRecords != 5 {
		t.Fatalf("total = %d, want 5: %+v", p.TotalRecords, p.Records)
	}
	ids := map[float64]bool{}
	for _, r := range p.Records {
		if ids[r["id"].(float64)] {
			t.Fatalf("duplicate id in %v", p.Records)
		}
		ids[r["id"].(float64)] = true
		if r["seriesId"] == nil || (r["eventType"] != "grabbed" && r["episodeId"] == nil) || r["date"] == nil || r["quality"] == nil {
			t.Fatalf("incomplete record %v", r)
		}
	}

	for _, tc := range []struct {
		query string
		want  int
	}{
		{"eventType=grabbed", 2}, {"eventType=1", 2},
		{"eventType=downloadFolderImported", 2}, {"eventType=3", 2},
		{"eventType=downloadFailed", 1}, {"eventType=4", 1},
		{"eventType=episodeFileDeleted", 0}, {"eventType=5", 0},
	} {
		dashGet(t, env.router, "/history?"+tc.query, &p)
		if p.TotalRecords != tc.want {
			t.Errorf("%s: total = %d, want %d", tc.query, p.TotalRecords, tc.want)
		}
	}
	dashGet(t, env.router, "/history?pageSize=3&page=2", &p)
	if len(p.Records) != 2 {
		t.Fatalf("page 2 = %d records", len(p.Records))
	}

	var arr []map[string]any
	dashGet(t, env.router, "/history/series?seriesId="+strconv.Itoa(show.ID), &arr)
	if len(arr) != 3 {
		t.Fatalf("series history = %d, want 3", len(arr))
	}
	dashGet(t, env.router, "/history/series?seriesId="+strconv.Itoa(show.ID)+"&seasonNumber=2", &arr)
	if len(arr) != 0 {
		t.Fatalf("season 2 history = %v", arr)
	}
	dashGet(t, env.router, "/history/series?seriesId="+strconv.Itoa(other.ID)+"&eventType=downloadFailed&seasonNumber=1", &arr)
	if len(arr) != 1 || arr[0]["downloadId"] != "BB22" || arr[0]["episodeId"] == float64(0) {
		t.Fatalf("failed history = %v", arr)
	}
	if arr[0]["episodeId"] == nil || int(arr[0]["episodeId"].(float64)) == eps[0].ID {
		t.Fatalf("episode id resolved against the wrong show: %v", arr[0])
	}
}

func TestSonarrDiskSpaceAndHost(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{}
	cfg.Media.ShowsPath = dir
	cfg.Media.MoviesPath = dir + "/movies-not-created"
	h := New(nil, nil, cfg)
	h.SetServices(arrcommon.Services{Host: func() arrcommon.HostInfo { return arrcommon.HostInfo{Port: 1234, APIKey: "key"} }})
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	var disk []arrcommon.DiskSpaceEntry
	dashGet(t, router, "/diskspace", &disk)
	if len(disk) != 1 || disk[0].Label != "Shows" || disk[0].TotalSpace <= 0 {
		t.Fatalf("diskspace = %+v", disk)
	}
	var host map[string]any
	dashGet(t, router, "/config/host", &host)
	if host["port"] != float64(1234) || host["apiKey"] != "key" || host["authenticationRequired"] != "enabled" {
		t.Fatalf("host = %v", host)
	}
}
