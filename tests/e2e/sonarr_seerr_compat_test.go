package e2e

// Seerr's Sonarr request and download-tracker flows.
//
// Seerr first reads tags, creates a requester tag when needed, then creates
// the series. Its download tracker sends RefreshMonitoredDownloads before it
// polls the Sonarr queue. These tests replay those exact transactions against
// the real /api/v3 router using the `sonarr` host routing identity.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/events"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/server"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

const sonarrCompatAPIKey = "sonarr-compat-key-12345"

type sonarrTestServer struct {
	Server *httptest.Server
	DB     *database.DB
	Shows  *shows.Service
	apiKey string
}

// setupSonarrTestServer wires the real public /api/v3 router with a shows
// service backed by deterministic TMDb fixtures, so POST /series can create a
// real show and its per-episode intents.
func setupSonarrTestServer(t *testing.T) *sonarrTestServer {
	t.Helper()
	db := newTestDatabase(t, config.DatabaseConfig{Path: ":memory:"})
	cfg := &config.Config{
		Server: config.ServerConfig{Port: 8080, Host: "localhost"},
		Media:  config.MediaConfig{MoviesPath: "/media/movies", ShowsPath: "/media/tv"},
	}

	tmdbClient := newSonarrCompatTMDb(t)

	qualityRepo := quality.NewRepository(db)
	qualitySvc := quality.NewService(qualityRepo)
	eventMgr := events.NewManager()

	showsSvc := shows.NewService(db, cfg, tmdbClient, qualitySvc, eventMgr, nil, nil)
	fulfillmentRepo := fulfillment.NewRepository(db.DB)
	engine := fulfillment.NewEngine(fulfillmentRepo, fulfillment.RealClock{}, eventMgr)
	scheduler := fulfillment.NewScheduler(fulfillmentRepo, fulfillment.RealClock{})
	if err := showsSvc.ConfigureFulfillment(engine, scheduler, nil, fulfillment.RealClock{}); err != nil {
		t.Fatalf("configure shows lifecycle: %v", err)
	}

	mockDL := &MockDownloader{}
	movieSvc := movies.NewService(db, cfg, mockDL, nil, qualitySvc, eventMgr, nil, nil)

	settingsSvc := settings.NewService(db.DB)
	if err := settingsSvc.Set("api_key", sonarrCompatAPIKey); err != nil {
		t.Fatalf("set api key: %v", err)
	}
	userSvc, sessionSvc := NewMockAuthServices(db.DB)
	srv := server.New(cfg, db, nil, mockDL, movieSvc, qualitySvc, tmdbClient, settingsSvc, userSvc, sessionSvc, eventMgr, nil, nil, nil, showsSvc)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	t.Cleanup(func() { db.Close() })
	return &sonarrTestServer{Server: ts, DB: db, Shows: showsSvc, apiKey: sonarrCompatAPIKey}
}

// newSonarrCompatTMDb serves a deterministic Breaking Bad inventory used by the
// shows lifecycle during POST /series.
func newSonarrCompatTMDb(t *testing.T) *tmdb.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/find/408629":
			if r.URL.Query().Get("external_source") != "tvdb_id" {
				http.Error(w, "wrong external source", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(tmdb.TVFindResult{TVResults: []tmdb.TVShowResult{{ID: 9999, Name: "BLUE LOCK", FirstAirDate: "2022-10-09"}}})
		case "/tv/9999":
			_ = json.NewEncoder(w).Encode(tmdb.TVShowDetails{
				ID: 9999, Name: "BLUE LOCK", Overview: "football", Status: "Returning Series",
				FirstAirDate: "2022-10-09",
				Seasons:      []tmdb.TVSeasonSummary{{SeasonNumber: 0, EpisodeCount: 41}, {SeasonNumber: 1, EpisodeCount: 2}},
			})
		case "/tv/9999/external_ids":
			_ = json.NewEncoder(w).Encode(tmdb.TVExternalIDs{ID: 9999, TvdbID: 408629})
		case "/tv/9999/season/1":
			_ = json.NewEncoder(w).Encode(tmdb.TVSeasonDetails{ID: 1, SeasonNumber: 1, Episodes: []tmdb.TVEpisode{
				{ID: 1, SeasonNumber: 1, EpisodeNumber: 1, Name: "Dream", AirDate: "2022-10-09"},
				{ID: 2, SeasonNumber: 1, EpisodeNumber: 2, Name: "Monster", AirDate: "2022-10-16"},
			}})
		case "/tv/9999/season/0":
			episodes := make([]tmdb.TVEpisode, 41)
			for i := range episodes {
				episodes[i] = tmdb.TVEpisode{ID: i + 100, SeasonNumber: 0, EpisodeNumber: i + 1, Name: "Extra", AirDate: "2022-10-01"}
			}
			_ = json.NewEncoder(w).Encode(tmdb.TVSeasonDetails{ID: 0, SeasonNumber: 0, Episodes: episodes})
		case "/tv/1396":
			_ = json.NewEncoder(w).Encode(tmdb.TVShowDetails{
				ID: 1396, Name: "Breaking Bad", Overview: "chemistry", Status: "Ended",
				FirstAirDate: "2008-01-20",
				Networks:     []tmdb.TVNetwork{{Name: "AMC"}},
				Seasons:      []tmdb.TVSeasonSummary{{SeasonNumber: 1, EpisodeCount: 2}},
			})
		case "/tv/1396/external_ids":
			_ = json.NewEncoder(w).Encode(tmdb.TVExternalIDs{ID: 1396, ImdbID: "tt0903747", TvdbID: 81189})
		case "/tv/1396/season/1":
			_ = json.NewEncoder(w).Encode(tmdb.TVSeasonDetails{
				ID: 1, SeasonNumber: 1,
				Episodes: []tmdb.TVEpisode{
					{ID: 1, SeasonNumber: 1, EpisodeNumber: 1, Name: "Pilot", AirDate: "2008-01-20"},
					{ID: 2, SeasonNumber: 1, EpisodeNumber: 2, Name: "Cat's in the Bag", AirDate: "2008-01-27"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)
	return client
}

func (ts *sonarrTestServer) do(t *testing.T, method, host, path string, body any) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, ts.Server.URL+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Host = host
	req.Header.Set("X-Api-Key", ts.apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, string(raw)
}

// TestSonarr_TaggedTVRequestFlow replays Seerr's full tagged TV request
// transaction against the sonarr host and proves exactly one show with only the
// intended per-episode intents, idempotent under retry.
func TestSonarr_TaggedTVRequestFlow(t *testing.T) {
	ts := setupSonarrTestServer(t)

	// 1. Seerr reads profiles and root folders on the sonarr host.
	if code, body := ts.do(t, http.MethodGet, "sonarr:8090", "/api/v3/qualityProfile", nil); code != http.StatusOK {
		t.Fatalf("qualityProfile status=%d body=%s", code, body)
	}
	if code, body := ts.do(t, http.MethodGet, "sonarr:8090", "/api/v3/rootFolder", nil); code != http.StatusOK {
		t.Fatalf("rootFolder status=%d body=%s", code, body)
	}

	// 2. Seerr reads existing tags (a JSON array).
	code, body := ts.do(t, http.MethodGet, "sonarr:8090", "/api/v3/tag", nil)
	if code != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(body), "[") {
		t.Fatalf("GET /tag status=%d body=%s", code, body)
	}

	// 3. Seerr creates a requester tag and receives a valid synthetic ID.
	code, body = ts.do(t, http.MethodPost, "sonarr:8090", "/api/v3/tag", map[string]any{"label": "requester-bob"})
	if code != http.StatusCreated {
		t.Fatalf("POST /tag status=%d body=%s", code, body)
	}
	var tag struct {
		ID    int    `json:"id"`
		Label string `json:"label"`
	}
	if err := json.Unmarshal([]byte(body), &tag); err != nil {
		t.Fatalf("POST /tag decode: %v body=%s", err, body)
	}
	if tag.ID <= 0 || tag.Label != "requester-bob" {
		t.Fatalf("POST /tag object invalid: %+v", tag)
	}

	// Tag creation must have no persistent show/intent side effect.
	var showsBefore int
	if err := ts.DB.QueryRow(`SELECT COUNT(*) FROM shows`).Scan(&showsBefore); err != nil {
		t.Fatal(err)
	}
	if showsBefore != 0 {
		t.Fatalf("tag creation created %d shows", showsBefore)
	}

	// 4. Seerr adds the tagged series.
	seriesBody := map[string]any{
		"title":            "Breaking Bad",
		"tmdbId":           1396,
		"tvdbId":           81189,
		"year":             2008,
		"qualityProfileId": 1,
		"rootFolderPath":   "/media/tv",
		"monitor":          "all",
		"monitored":        true,
		"tags":             []int{tag.ID},
		"seasons":          []map[string]any{{"seasonNumber": 1, "monitored": true}},
	}
	code, body = ts.do(t, http.MethodPost, "sonarr:8090", "/api/v3/series", seriesBody)
	if code != http.StatusCreated {
		t.Fatalf("POST /series status=%d body=%s", code, body)
	}

	// 5. Exactly one show, two episodes, and per-episode intents.
	var showCount, episodeCount, intentCount int
	if err := ts.DB.QueryRow(`SELECT COUNT(*) FROM shows`).Scan(&showCount); err != nil {
		t.Fatal(err)
	}
	if err := ts.DB.QueryRow(`SELECT COUNT(*) FROM episodes`).Scan(&episodeCount); err != nil {
		t.Fatal(err)
	}
	if err := ts.DB.QueryRow(`SELECT COUNT(*) FROM fulfillment_intents WHERE media_type='episode' AND external_key LIKE 'tmdb:1396:s%'`).Scan(&intentCount); err != nil {
		t.Fatal(err)
	}
	if showCount != 1 || episodeCount != 2 || intentCount != 2 {
		t.Fatalf("shows=%d episodes=%d intents=%d, want 1/2/2", showCount, episodeCount, intentCount)
	}
	rows, err := ts.DB.Query(`SELECT external_key FROM fulfillment_intents WHERE media_type='episode' AND external_key LIKE 'tmdb:1396:s%' ORDER BY external_key`)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k)
	}
	rows.Close()
	if len(keys) != 2 || keys[0] != "tmdb:1396:s1e1" || keys[1] != "tmdb:1396:s1e2" {
		t.Fatalf("episode intent keys=%v, want exactly tmdb:1396:s1e1,tmdb:1396:s1e2", keys)
	}

	// 6. Duplicate delivery stays idempotent.
	if code, body := ts.do(t, http.MethodPost, "sonarr:8090", "/api/v3/series", seriesBody); code != http.StatusCreated {
		t.Fatalf("duplicate POST /series status=%d body=%s", code, body)
	}
	if err := ts.DB.QueryRow(`SELECT COUNT(*) FROM shows`).Scan(&showCount); err != nil {
		t.Fatal(err)
	}
	if err := ts.DB.QueryRow(`SELECT COUNT(*) FROM episodes`).Scan(&episodeCount); err != nil {
		t.Fatal(err)
	}
	if showCount != 1 || episodeCount != 2 {
		t.Fatalf("after duplicate: shows=%d episodes=%d, want 1/2", showCount, episodeCount)
	}

	// 7. GET /series returns the single show.
	code, body = ts.do(t, http.MethodGet, "sonarr:8090", "/api/v3/series", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /series status=%d body=%s", code, body)
	}
	var series []map[string]any
	if err := json.Unmarshal([]byte(body), &series); err != nil {
		t.Fatalf("GET /series decode: %v", err)
	}
	if len(series) != 1 || series[0]["title"] != "Breaking Bad" {
		t.Fatalf("GET /series shows=%d body=%s", len(series), body)
	}
}

// TestSonarr_TVDBLookupFlow replays Seerr's actual TV request preflight: it
// resolves tvdb:408629 before posting the series. The lookup result carries a
// canonical TMDb ID and the TVDB-only intake fallback handles the same identity.
func TestSonarr_TVDBLookupFlow(t *testing.T) {
	ts := setupSonarrTestServer(t)
	code, body := ts.do(t, http.MethodGet, "sonarr:8090", "/api/v3/series/lookup?term=tvdb:408629", nil)
	if code != http.StatusOK {
		t.Fatalf("TVDB lookup status=%d body=%s", code, body)
	}
	var results []struct {
		TmdbID int    `json:"tmdbId"`
		TvdbID int    `json:"tvdbId"`
		Title  string `json:"title"`
	}
	if err := json.Unmarshal([]byte(body), &results); err != nil {
		t.Fatalf("TVDB lookup decode: %v body=%s", err, body)
	}
	if len(results) != 1 || results[0].TmdbID != 9999 || results[0].TvdbID != 408629 || results[0].Title != "BLUE LOCK" {
		t.Fatalf("TVDB lookup result=%#v", results)
	}

	code, body = ts.do(t, http.MethodPost, "sonarr:8090", "/api/v3/series", map[string]any{
		"tvdbId":           408629,
		"qualityProfileId": 2,
		"rootFolderPath":   "/media/tv",
		"monitor":          "all",
		"monitored":        true,
		"seasons":          []map[string]any{{"seasonNumber": 1, "monitored": true}},
	})
	if code != http.StatusCreated {
		t.Fatalf("TVDB-only POST /series status=%d body=%s", code, body)
	}
	var count int
	if err := ts.DB.QueryRow(`SELECT COUNT(*) FROM shows WHERE tmdb_id=9999 AND tvdb_id=408629`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("TVDB-only intake created %d matching shows, want 1", count)
	}
}

func TestSonarr_SeasonSelectionExcludesUnselectedSpecials(t *testing.T) {
	ts := setupSonarrTestServer(t)
	code, body := ts.do(t, http.MethodPost, "sonarr:8090", "/api/v3/series", map[string]any{
		"tvdbId":           408629,
		"qualityProfileId": 2,
		"rootFolderPath":   "/media/tv",
		"monitor":          "all",
		"monitored":        true,
		"seasons":          []map[string]any{{"seasonNumber": 1, "monitored": true}},
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /series status=%d body=%s", code, body)
	}
	var specialEpisodes, specialIntents, seasonOneIntents int
	if err := ts.DB.QueryRow(`SELECT COUNT(*) FROM episodes WHERE season_number=0`).Scan(&specialEpisodes); err != nil {
		t.Fatal(err)
	}
	if err := ts.DB.QueryRow(`SELECT COUNT(*) FROM fulfillment_intents WHERE media_type='episode' AND external_key LIKE 'tmdb:9999:s0e%'`).Scan(&specialIntents); err != nil {
		t.Fatal(err)
	}
	if err := ts.DB.QueryRow(`SELECT COUNT(*) FROM fulfillment_intents WHERE media_type='episode' AND external_key LIKE 'tmdb:9999:s1e%'`).Scan(&seasonOneIntents); err != nil {
		t.Fatal(err)
	}
	if specialEpisodes != 41 || specialIntents != 0 || seasonOneIntents != 2 {
		t.Fatalf("selected season must retain 41 special metadata rows but create only season-one intents: specials=%d specialIntents=%d seasonOneIntents=%d", specialEpisodes, specialIntents, seasonOneIntents)
	}
}

// TestSonarr_MonitoredToggleAndUpdate replays Seerr's monitoring update: a
// PUT with explicit monitored=false cancels the episode intents and a later
// PUT with monitored=true restores exactly the intended per-episode intents.
func TestSonarr_MonitoredToggleAndUpdate(t *testing.T) {
	ts := setupSonarrTestServer(t)

	// Add a monitored series exactly as Seerr does.
	code, body := ts.do(t, http.MethodPost, "sonarr:8090", "/api/v3/series", map[string]any{
		"title":            "Breaking Bad",
		"tmdbId":           1396,
		"tvdbId":           81189,
		"qualityProfileId": 1,
		"rootFolderPath":   "/media/tv",
		"monitor":          "all",
		"monitored":        true,
		"seasons":          []map[string]any{{"seasonNumber": 1, "monitored": true}},
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /series status=%d body=%s", code, body)
	}
	var created struct {
		ID int `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatalf("POST /series decode: %v body=%s", err, body)
	}

	countIntents := func() int {
		t.Helper()
		var n int
		if err := ts.DB.QueryRow(`SELECT COUNT(*) FROM fulfillment_intents WHERE media_type='episode' AND external_key LIKE 'tmdb:1396:s%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Explicit monitored=false must cancel the wanted episode intents.
	code, body = ts.do(t, http.MethodPut, "sonarr:8090", fmt.Sprintf("/api/v3/series/%d", created.ID), map[string]any{
		"monitored": false,
		"monitor":   "all",
	})
	if code != http.StatusOK {
		t.Fatalf("PUT /series monitored=false status=%d body=%s", code, body)
	}
	var cancelled int
	if err := ts.DB.QueryRow(`SELECT COUNT(*) FROM fulfillment_intents WHERE media_type='episode' AND external_key LIKE 'tmdb:1396:s%' AND state='intent.cancelled'`).Scan(&cancelled); err != nil {
		t.Fatal(err)
	}
	if cancelled != 2 {
		t.Fatalf("monitored=false must cancel 2 episode intents, got %d", cancelled)
	}

	// Explicit monitored=true restores the wanted episode intents.
	code, body = ts.do(t, http.MethodPut, "sonarr:8090", fmt.Sprintf("/api/v3/series/%d", created.ID), map[string]any{
		"monitored": true,
		"monitor":   "all",
	})
	if code != http.StatusOK {
		t.Fatalf("PUT /series monitored=true status=%d body=%s", code, body)
	}
	if got := countIntents(); got != 2 {
		t.Fatalf("monitored=true must restore 2 episode intents, got %d", got)
	}
	var wanted int
	if err := ts.DB.QueryRow(`SELECT COUNT(*) FROM fulfillment_intents WHERE media_type='episode' AND external_key LIKE 'tmdb:1396:s%' AND state='intent.wanted'`).Scan(&wanted); err != nil {
		t.Fatal(err)
	}
	if wanted != 2 {
		t.Fatalf("monitored=true must reopen both episode intents to wanted, got %d wanted", wanted)
	}
}

// TestSonarr_DownloadSyncFlow replays Seerr's download-tracker transaction:
// RefreshMonitoredDownloads then queue polling on the sonarr host.
func TestSonarr_DownloadSyncFlow(t *testing.T) {
	ts := setupSonarrTestServer(t)

	// Seerr's download tracker issues RefreshMonitoredDownloads before polling.
	code, body := ts.do(t, http.MethodPost, "sonarr:8090", "/api/v3/command", map[string]any{"name": "RefreshMonitoredDownloads"})
	if code != http.StatusCreated {
		t.Fatalf("RefreshMonitoredDownloads status=%d body=%s", code, body)
	}
	var cmd struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(body), &cmd); err != nil {
		t.Fatalf("command decode: %v", err)
	}
	if cmd.Name != "RefreshMonitoredDownloads" || cmd.Status != "completed" {
		t.Fatalf("command object invalid: %+v", cmd)
	}

	// The no-op must not create any show or intent.
	var shows int
	if err := ts.DB.QueryRow(`SELECT COUNT(*) FROM shows`).Scan(&shows); err != nil {
		t.Fatal(err)
	}
	if shows != 0 {
		t.Fatalf("RefreshMonitoredDownloads created %d shows", shows)
	}

	// Empty library returns an empty truthful queue, not an error or a
	// fabricated download.
	code, body = ts.do(t, http.MethodGet, "sonarr:8090", "/api/v3/queue?includeEpisode=true", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /queue status=%d body=%s", code, body)
	}
	var queue struct {
		Page         int              `json:"page"`
		PageSize     int              `json:"pageSize"`
		TotalRecords int              `json:"totalRecords"`
		Records      []map[string]any `json:"records"`
	}
	if err := json.Unmarshal([]byte(body), &queue); err != nil {
		t.Fatalf("queue decode: %v body=%s", err, body)
	}
	if queue.Records == nil {
		t.Fatalf("queue records must be a JSON array: %s", body)
	}
	if queue.Page <= 0 || queue.TotalRecords != len(queue.Records) {
		t.Fatalf("queue pagination invalid: %+v", queue)
	}
}

// TestSonarr_CompatibilityMatrix executes the written compatibility surface of
// the endpoints and commands Seerr exercises, including the host-routing
// isolation that keeps sonarr requests from falling through to Radarr.
func TestSonarr_CompatibilityMatrix(t *testing.T) {
	ts := setupSonarrTestServer(t)
	matrix := []struct {
		method string
		host   string
		path   string
		body   any
		want   int
	}{
		{http.MethodGet, "sonarr:8090", "/api/v3/system/status", nil, http.StatusOK},
		{http.MethodGet, "sonarr:8090", "/api/v3/qualityProfile", nil, http.StatusOK},
		{http.MethodGet, "sonarr:8090", "/api/v3/rootFolder", nil, http.StatusOK},
		{http.MethodGet, "sonarr:8090", "/api/v3/tag", nil, http.StatusOK},
		{http.MethodPost, "sonarr:8090", "/api/v3/tag", map[string]any{"label": "matrix-user"}, http.StatusCreated},
		{http.MethodPost, "sonarr:8090", "/api/v3/command", map[string]any{"name": "RefreshMonitoredDownloads"}, http.StatusCreated},
		{http.MethodGet, "sonarr:8090", "/api/v3/queue", nil, http.StatusOK},
		{http.MethodGet, "sonarr:8090", "/api/v3/wanted/missing", nil, http.StatusOK},
		{http.MethodPost, "sonarr:8090", "/api/v3/command", map[string]any{"name": "DeleteEverything"}, http.StatusBadRequest},
		{http.MethodPost, "sonarr:8090", "/api/v3/tag", map[string]any{"label": "   "}, http.StatusBadRequest},
		{http.MethodGet, "sonarr:8090", "/api/v3/movie", nil, http.StatusNotFound},
		{http.MethodGet, "radarr:8090", "/api/v3/series", nil, http.StatusNotFound},
		{http.MethodGet, "radarr:8090", "/api/v3/movie", nil, http.StatusOK},
	}
	for i, row := range matrix {
		t.Run(fmt.Sprintf("%02d_%s_%s", i, row.method, strings.TrimPrefix(row.path, "/api/v3")), func(t *testing.T) {
			code, body := ts.do(t, row.method, row.host, row.path, row.body)
			if code != row.want {
				t.Fatalf("status=%d want=%d body=%s", code, row.want, body)
			}
		})
	}
}

// TestSonarr_RadarrHostIsolation proves a Radarr-host request is served by the
// Radarr handler, never the Sonarr one: both store tags in the same table, so
// the same label is the same real id on either host, but /tag/detail lists
// movieIds on the Radarr host and seriesIds on the Sonarr host.
func TestSonarr_RadarrHostIsolation(t *testing.T) {
	ts := setupSonarrTestServer(t)

	tagID := func(host, label string) int {
		t.Helper()
		code, body := ts.do(t, http.MethodPost, host, "/api/v3/tag", map[string]any{"label": label})
		if code != http.StatusCreated {
			t.Fatalf("%s POST /tag status=%d body=%s", host, code, body)
		}
		var tag struct {
			ID int `json:"id"`
		}
		if err := json.Unmarshal([]byte(body), &tag); err != nil || tag.ID <= 0 {
			t.Fatalf("%s tag decode: %v body=%s", host, err, body)
		}
		return tag.ID
	}

	first := tagID("radarr:8090", "isolation")
	if again := tagID("radarr:8090", "isolation"); again != first {
		t.Fatalf("radarr tag id changed: %d -> %d", first, again)
	}
	if shared := tagID("sonarr:8090", "isolation"); shared != first {
		t.Fatalf("sonarr tag id %d, want the shared id %d", shared, first)
	}
	if other := tagID("sonarr:8090", "isolation-b"); other == first {
		t.Fatalf("different labels share id %d", other)
	}

	for host, field := range map[string]string{"radarr:8090": "movieIds", "sonarr:8090": "seriesIds"} {
		code, body := ts.do(t, http.MethodGet, host, "/api/v3/tag/detail", nil)
		if code != http.StatusOK || !strings.Contains(body, `"`+field+`":[]`) {
			t.Fatalf("%s GET /tag/detail status=%d body=%s, want %s", host, code, body, field)
		}
	}
}
