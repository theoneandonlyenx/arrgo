package radarr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

func dashGet(t *testing.T, router *chi.Mux, url string, out any) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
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
	SortKey      string           `json:"sortKey"`
	TotalRecords int              `json:"totalRecords"`
	Records      []map[string]any `json:"records"`
}

func dashTitles(p dashPage) []string {
	out := []string{}
	for _, r := range p.Records {
		out = append(out, r["title"].(string))
	}
	return out
}

func addDashMovie(t *testing.T, svc *movies.Service, tmdb int, title string, monitored bool, release time.Time) *movies.Movie {
	t.Helper()
	m := &movies.Movie{TmdbID: tmdb, Title: title, Year: 2026, Monitored: monitored, QualityProfileID: 1, RootFolderPath: "/media/movies", ReleaseAt: release}
	if err := svc.Add(m, false); err != nil {
		t.Fatal(err)
	}
	return m
}

type fakeCutoff struct{ movies []int }

func (f fakeCutoff) CutoffUnmetMovieIDs(context.Context) ([]int, error)   { return f.movies, nil }
func (f fakeCutoff) CutoffUnmetEpisodeIDs(context.Context) ([]int, error) { return nil, nil }

func TestDashboardEndpointsWithNilServices(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()
	router := setupPublicRouter(api)

	var health []arrcommon.HealthCheck
	dashGet(t, router, "/health", &health)
	if health == nil || len(health) != 0 {
		t.Fatalf("health = %#v, want empty array", health)
	}
	for _, url := range []string{"/history", "/wanted/missing", "/wanted/cutoff"} {
		var p dashPage
		dashGet(t, router, url, &p)
		if p.TotalRecords != 0 || p.Records == nil || p.PageSize != 10 {
			t.Fatalf("%s = %+v, want empty page of 10", url, p)
		}
	}
	var hist []any
	dashGet(t, router, "/history/movie", &hist)
	if hist == nil || len(hist) != 0 {
		t.Fatalf("history/movie = %#v", hist)
	}
	var cal []any
	dashGet(t, router, "/calendar", &cal)
	if cal == nil || len(cal) != 0 {
		t.Fatalf("calendar = %#v", cal)
	}
	var host map[string]any
	dashGet(t, router, "/config/host", &host)
	if host["port"] != float64(8090) || host["instanceName"] != "ArrGo" || host["apiKey"] != "test-api-key" {
		t.Fatalf("host = %v", host)
	}
}

func TestDashboardHealthPassesChecksThrough(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()
	api.SetServices(arrcommon.Services{Health: func(context.Context) []arrcommon.HealthCheck {
		return []arrcommon.HealthCheck{{Source: "IndexerCheck", Type: "warning", Message: "none", WikiURL: "u"}}
	}})
	var health []arrcommon.HealthCheck
	dashGet(t, setupPublicRouter(api), "/health", &health)
	if len(health) != 1 || health[0].Source != "IndexerCheck" {
		t.Fatalf("health = %+v", health)
	}
}

func TestCalendarWindowAndUnmonitored(t *testing.T) {
	api, svc, db := setupPublicTestAPI(t)
	defer db.Close()
	router := setupPublicRouter(api)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	addDashMovie(t, svc, 1, "Today", true, today.Add(time.Hour))
	addDashMovie(t, svc, 2, "Far", true, today.AddDate(0, 0, 30))
	addDashMovie(t, svc, 3, "Hidden", false, today.Add(2*time.Hour))
	addDashMovie(t, svc, 4, "NoDate", true, time.Time{})

	var out []map[string]any
	dashGet(t, router, "/calendar", &out)
	if len(out) != 1 || out[0]["title"] != "Today" || out[0]["digitalRelease"] == nil {
		t.Fatalf("default window = %v", out)
	}
	dashGet(t, router, "/calendar?unmonitored=true", &out)
	if len(out) != 2 {
		t.Fatalf("unmonitored = %d, want 2", len(out))
	}
	start, end := today.AddDate(0, 0, 29).Format("2006-01-02"), today.AddDate(0, 0, 31).Format("2006-01-02")
	dashGet(t, router, "/calendar?start="+start+"&end="+end, &out)
	if len(out) != 1 || out[0]["title"] != "Far" {
		t.Fatalf("explicit window = %v", out)
	}
}

func TestWantedMissingPagingSortingAndCutoff(t *testing.T) {
	api, svc, fulfillRepo := func() (*Handler, *movies.Service, *fulfillment.Repository) {
		a, s, db, f := setupLinkedMovieAPI(t, emptyQueueDownloader{})
		t.Cleanup(func() { db.Close() })
		return a, s, f
	}()
	router := setupPublicRouter(api)
	base := time.Now().UTC().AddDate(0, -1, 0)
	alpha := addDashMovie(t, svc, 1, "Alpha", true, base.AddDate(0, 0, 3))
	addDashMovie(t, svc, 2, "Bravo", true, base.AddDate(0, 0, 1))
	addDashMovie(t, svc, 3, "Charlie", true, base.AddDate(0, 0, 2))
	addDashMovie(t, svc, 4, "Unmonitored", false, base)
	have := addDashMovie(t, svc, 5, "Have", true, base)
	seedRadarrCanonicalImport(t, svc, fulfillRepo, have, time.Now().UTC())

	var p dashPage
	dashGet(t, router, "/wanted/missing", &p)
	if p.TotalRecords != 3 || p.PageSize != 10 || len(p.Records) != 3 || p.Records[0]["title"] != "Alpha" {
		t.Fatalf("default = %+v", p)
	}
	dashGet(t, router, "/wanted/missing?pageSize=2&page=2&sortKey=title&sortDirection=descending", &p)
	if p.TotalRecords != 3 || len(p.Records) != 1 || dashTitles(p)[0] != "Alpha" || p.Page != 2 {
		t.Fatalf("page 2 desc = %+v", p)
	}
	dashGet(t, router, "/wanted/missing?sortKey=movieMetadata.digitalRelease", &p)
	if got := dashTitles(p); got[0] != "Bravo" || got[2] != "Alpha" {
		t.Fatalf("release sort = %v", got)
	}

	dashGet(t, router, "/wanted/cutoff", &p)
	if p.TotalRecords != 0 {
		t.Fatalf("cutoff without service = %+v", p)
	}
	api.SetServices(arrcommon.Services{Cutoff: fakeCutoff{movies: []int{alpha.ID, have.ID}}})
	dashGet(t, router, "/wanted/cutoff", &p)
	if p.TotalRecords != 2 || dashTitles(p)[0] != "Alpha" {
		t.Fatalf("cutoff = %+v", p)
	}
}

func TestHistoryEventsFilteringAndPaging(t *testing.T) {
	api, svc, db, fulfillRepo := setupLinkedMovieAPI(t, emptyQueueDownloader{})
	defer db.Close()
	api.SetServices(arrcommon.Services{Fulfillment: fulfillRepo})
	router := setupPublicRouter(api)
	now := time.Now().UTC()
	a := addDashMovie(t, svc, 1, "Alpha", true, time.Time{})
	b := addDashMovie(t, svc, 2, "Bravo", true, time.Time{})
	seedRadarrCanonicalImport(t, svc, fulfillRepo, a, now)
	seedRadarrCanonicalImport(t, svc, fulfillRepo, b, now)
	files, err := fulfillRepo.ListImportedMediaFiles()
	if err != nil || len(files) != 2 {
		t.Fatalf("files = %v, %v", files, err)
	}
	if err := fulfillRepo.MarkImportedMediaRemoved(files[0].ID, 0, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := fulfillRepo.CreateAttempt(&fulfillment.DownloadAttempt{IntentID: a.FulfillmentIntentID, AttemptNumber: 99, State: fulfillment.AttemptFailed, Reason: fulfillment.ReasonAttemptFailedMissing, PolicyVersion: 1, InfoHash: "abc123"}); err != nil {
		t.Fatal(err)
	}

	var p dashPage
	dashGet(t, router, "/history", &p)
	// grabbed x3 (two imports + one failed attempt), imported x2, failed x1, removed x1.
	if p.TotalRecords != 7 || len(p.Records) != 7 {
		t.Fatalf("history total = %d (%d records)", p.TotalRecords, len(p.Records))
	}
	seen := map[float64]bool{}
	for _, r := range p.Records {
		id := r["id"].(float64)
		if seen[id] {
			t.Fatalf("duplicate record id %v", id)
		}
		seen[id] = true
		if r["movieId"] == nil || r["data"] == nil || r["customFormats"] == nil || r["quality"] == nil {
			t.Fatalf("incomplete record %v", r)
		}
	}
	if p.Records[0]["eventType"] != "movieFileDeleted" {
		t.Fatalf("newest first violated: %v", p.Records[0])
	}

	for _, tc := range []struct {
		query string
		want  int
	}{
		{"eventType=grabbed", 3}, {"eventType=1", 3},
		{"eventType=downloadFolderImported", 2}, {"eventType=3", 2},
		{"eventType=downloadFailed", 1}, {"eventType=4", 1},
		{"eventType=movieFileDeleted", 1}, {"eventType=6", 1},
		{"eventType=bogus", 0},
	} {
		dashGet(t, router, "/history?"+tc.query, &p)
		if p.TotalRecords != tc.want {
			t.Errorf("%s: total = %d, want %d", tc.query, p.TotalRecords, tc.want)
		}
	}

	dashGet(t, router, "/history?pageSize=3&page=3", &p)
	if len(p.Records) != 1 || p.TotalRecords != 7 {
		t.Fatalf("paged = %+v", p)
	}

	var arr []map[string]any
	dashGet(t, router, "/history/movie?movieId="+itoa(b.ID), &arr)
	if len(arr) != 2 {
		t.Fatalf("movie history for b = %d, want 2", len(arr))
	}
	dashGet(t, router, "/history/movie?movieId="+itoa(a.ID)+"&eventType=downloadFailed", &arr)
	if len(arr) != 1 || arr[0]["downloadId"] != "ABC123" || arr[0]["sourceTitle"] != "Alpha" {
		t.Fatalf("failed history = %v", arr)
	}
}

func TestDiskSpaceDedupesFilesystems(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()
	dir := t.TempDir()
	api.config.MoviesPath = dir
	api.SetServices(arrcommon.Services{Host: func() arrcommon.HostInfo { return arrcommon.HostInfo{ShowsPath: dir + "/shows/not-created"} }})
	var out []arrcommon.DiskSpaceEntry
	dashGet(t, setupPublicRouter(api), "/diskspace", &out)
	if len(out) != 1 || out[0].Label != "Movies" || out[0].TotalSpace <= 0 || out[0].Path != dir {
		t.Fatalf("diskspace = %+v", out)
	}
}

func TestConfigHostUsesServicesHost(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()
	api.SetServices(arrcommon.Services{Host: func() arrcommon.HostInfo {
		return arrcommon.HostInfo{BindAddress: "0.0.0.0", Port: 9999, APIKey: "k"}
	}})
	var host map[string]any
	dashGet(t, setupPublicRouter(api), "/config/host", &host)
	if host["port"] != float64(9999) || host["bindAddress"] != "*" || host["apiKey"] != "k" ||
		host["authenticationMethod"] != "external" || host["urlBase"] != "" || host["enableSsl"] != false {
		t.Fatalf("host = %v", host)
	}
}
