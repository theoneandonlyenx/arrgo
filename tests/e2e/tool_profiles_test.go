package e2e

// Replays of the exact HTTP transactions Seerr, Homepage, Ruddarr and Ombi
// send, taken from their source (see the api-compat-tool-requests research
// note). Every request keeps the tool's method, path casing, trailing slash,
// query and body, and each test asserts the fields that tool reads.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/events"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/server"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

const profileAPIKey = "tool-profile-key-12345"

// listingDownloader is the fake qBittorrent view the queue reads.
type listingDownloader struct {
	MockDownloader
	mu       sync.Mutex
	torrents []downloader.Torrent
}

func (d *listingDownloader) List(context.Context, downloader.ListFilter) ([]downloader.Torrent, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]downloader.Torrent(nil), d.torrents...), nil
}

type profileEnv struct {
	srv   *httptest.Server
	db    *database.DB
	dl    *listingDownloader
	repo  *fulfillment.Repository
	hashN int
}

type reply struct {
	code   int
	header http.Header
	body   []byte
}

func (r reply) decode(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		t.Fatalf("decode %T: %v body=%s", v, err, r.body)
	}
}

func newProfileTMDb(t *testing.T) *tmdb.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enc := json.NewEncoder(w)
		switch p := r.URL.Path; {
		case p == "/movie/603":
			_ = enc.Encode(tmdb.MovieDetails{ID: 603, Title: "The Matrix", Status: "Released", ReleaseDate: "1999-03-31"})
		case p == "/find/81189":
			_ = enc.Encode(tmdb.TVFindResult{TVResults: []tmdb.TVShowResult{{ID: 1396, Name: "Breaking Bad", FirstAirDate: "2008-01-20"}}})
		case p == "/tv/1396":
			_ = enc.Encode(tmdb.TVShowDetails{ID: 1396, Name: "Breaking Bad", Overview: "chemistry", Status: "Ended", FirstAirDate: "2008-01-20",
				Seasons: []tmdb.TVSeasonSummary{{SeasonNumber: 1, EpisodeCount: 2}, {SeasonNumber: 2, EpisodeCount: 2}, {SeasonNumber: 3, EpisodeCount: 2}}})
		case p == "/tv/1396/external_ids":
			_ = enc.Encode(tmdb.TVExternalIDs{ID: 1396, ImdbID: "tt0903747", TvdbID: 81189})
		case strings.HasPrefix(p, "/tv/1396/season/"):
			s, _ := strconv.Atoi(strings.TrimPrefix(p, "/tv/1396/season/"))
			eps := []tmdb.TVEpisode{}
			for e := 1; e <= 2; e++ {
				eps = append(eps, tmdb.TVEpisode{ID: s*10 + e, SeasonNumber: s, EpisodeNumber: e, Name: fmt.Sprintf("S%dE%d", s, e), AirDate: "2008-01-20"})
			}
			_ = enc.Encode(tmdb.TVSeasonDetails{ID: s, SeasonNumber: s, Episodes: eps})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := tmdb.NewClient("test")
	c.SetBaseURL(srv.URL)
	return c
}

func setupProfileEnv(t *testing.T) *profileEnv {
	t.Helper()
	db := newTestDatabase(t, config.DatabaseConfig{Path: ":memory:"})
	cfg := &config.Config{
		Server: config.ServerConfig{Port: 8080, Host: "localhost"},
		Media:  config.MediaConfig{MoviesPath: "/media/movies", ShowsPath: "/media/tv"},
	}
	tm := newProfileTMDb(t)
	dl := &listingDownloader{}
	qualitySvc := quality.NewService(quality.NewRepository(db))
	eventMgr := events.NewManager()
	repo := fulfillment.NewRepository(db.DB)
	engine := fulfillment.NewEngine(repo, fulfillment.RealClock{}, eventMgr)
	scheduler := fulfillment.NewScheduler(repo, fulfillment.RealClock{})

	movieSvc := movies.NewService(db, cfg, dl, tm, qualitySvc, eventMgr, nil, nil)
	if err := movieSvc.ConfigureFulfillment(engine, scheduler, &RecordingDurableSearch{}, fulfillment.RealClock{}); err != nil {
		t.Fatal(err)
	}
	showsSvc := shows.NewService(db, cfg, tm, qualitySvc, eventMgr, nil, nil)
	if err := showsSvc.ConfigureFulfillment(engine, scheduler, nil, fulfillment.RealClock{}); err != nil {
		t.Fatal(err)
	}

	settingsSvc := settings.NewService(db.DB)
	if err := settingsSvc.Set("api_key", profileAPIKey); err != nil {
		t.Fatal(err)
	}
	userSvc, sessionSvc := NewMockAuthServices(db.DB)
	srv := httptest.NewServer(server.New(cfg, db, nil, dl, movieSvc, qualitySvc, tm, settingsSvc, userSvc, sessionSvc, eventMgr, nil, nil, nil, showsSvc).Handler())
	t.Cleanup(func() { srv.Close(); db.Close() })
	return &profileEnv{srv: srv, db: db, dl: dl, repo: repo}
}

// do sends the request verbatim. target keeps its casing, trailing slash and
// query; a string body is sent as is, anything else is JSON-encoded.
func (e *profileEnv) do(t *testing.T, method, host, target string, body any, headers ...string) reply {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		rd = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, e.srv.URL+target, rd)
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	if len(headers) == 0 {
		req.Header.Set("X-Api-Key", profileAPIKey)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return reply{resp.StatusCode, resp.Header, raw}
}

func (e *profileEnv) must(t *testing.T, want int, method, host, target string, body any) reply {
	t.Helper()
	r := e.do(t, method, host, target, body)
	if r.code != want {
		t.Fatalf("%s %s (host %q) status=%d want %d body=%s", method, target, host, r.code, want, r.body)
	}
	return r
}

func assertVersionHeader(t *testing.T, r reply, prefix string) {
	t.Helper()
	if v := r.header.Get("X-Application-Version"); !strings.HasPrefix(v, prefix) {
		t.Fatalf("X-Application-Version=%q, want prefix %q", v, prefix)
	}
}

// seedAttempt gives an intent a live download the fake qBittorrent reports.
func (e *profileEnv) seedAttempt(t *testing.T, intentID int64) string {
	t.Helper()
	e.hashN++
	hash := fmt.Sprintf("hash%04d", e.hashN)
	a := &fulfillment.DownloadAttempt{IntentID: intentID, AttemptNumber: 1, State: fulfillment.AttemptActive, DownloaderHash: hash, PolicyVersion: 1}
	if err := e.repo.CreateAttempt(a); err != nil {
		t.Fatal(err)
	}
	e.dl.mu.Lock()
	e.dl.torrents = append(e.dl.torrents, downloader.Torrent{Hash: hash, Name: "Release." + hash, State: downloader.StateDownloading, Progress: 0.5, Size: 1000, AmountLeft: 500, Speed: 100, ContentPath: "/dl/" + hash})
	e.dl.mu.Unlock()
	return hash
}

func (e *profileEnv) episodeIntent(t *testing.T, season, episode int) int64 {
	t.Helper()
	var id int64
	key := fmt.Sprintf("tmdb:1396:s%de%d", season, episode)
	if err := e.db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key=?`, key).Scan(&id); err != nil {
		t.Fatalf("intent %s: %v", key, err)
	}
	return id
}

func (e *profileEnv) addMatrix(t *testing.T) (id int, intent int64) {
	t.Helper()
	r := e.must(t, http.StatusCreated, http.MethodPost, "", "/api/v3/movie", map[string]any{
		"title": "The Matrix", "tmdbId": 603, "year": 1999, "qualityProfileId": 1, "rootFolderPath": "/media/movies",
		"minimumAvailability": "announced", "monitored": true, "tags": []int{}, "addOptions": map[string]any{"searchForMovie": false},
	})
	var m map[string]any
	r.decode(t, &m)
	intent, ok := movieIntentID(m)
	if !ok {
		t.Fatalf("movie has no intent: %s", r.body)
	}
	return int(m["id"].(float64)), intent
}

type breakingBadSeries struct {
	ID      int `json:"id"`
	Seasons []struct {
		SeasonNumber int  `json:"seasonNumber"`
		Monitored    bool `json:"monitored"`
	} `json:"seasons"`
}

// addBreakingBad is Seerr's Sonarr add: lookup by tvdb id, force every season
// to unmonitored, then monitor only the requested ones.
func (e *profileEnv) addBreakingBad(t *testing.T, host string, requested ...int) breakingBadSeries {
	t.Helper()
	var lookup []breakingBadSeries
	e.must(t, http.StatusOK, http.MethodGet, host, "/api/v3/series/lookup?term=tvdb:81189", nil).decode(t, &lookup)
	if len(lookup) == 0 || len(lookup[0].Seasons) != 3 {
		t.Fatalf("lookup seasons=%+v, want 3", lookup)
	}
	seasons := []map[string]any{}
	for _, s := range lookup[0].Seasons {
		on := false
		for _, n := range requested {
			on = on || n == s.SeasonNumber
		}
		seasons = append(seasons, map[string]any{"seasonNumber": s.SeasonNumber, "monitored": on})
	}
	r := e.must(t, http.StatusCreated, http.MethodPost, host, "/api/v3/series", map[string]any{
		"tvdbId": 81189, "title": "Breaking Bad", "qualityProfileId": 1, "languageProfileId": 1,
		"seasons": seasons, "tags": []int{}, "seasonFolder": true, "monitored": true, "monitorNewItems": "all",
		"rootFolderPath": "/media/tv", "seriesType": "standard",
		"addOptions": map[string]any{"ignoreEpisodesWithFiles": true, "searchForMissingEpisodes": false},
	})
	var created breakingBadSeries
	r.decode(t, &created)
	if created.ID <= 0 {
		t.Fatalf("created series has no id: %s", r.body)
	}
	return created
}

type queueRecord struct {
	ID        int      `json:"id"`
	MovieID   *int     `json:"movieId"`
	SeriesID  *int     `json:"seriesId"`
	EpisodeID *int     `json:"episodeId"`
	Title     string   `json:"title"`
	Status    string   `json:"status"`
	Protocol  string   `json:"protocol"`
	Size      float64  `json:"size"`
	SizeLeft  float64  `json:"sizeleft"`
	TimeLeft  string   `json:"timeleft"`
	Download  string   `json:"downloadId"`
	TDStatus  string   `json:"trackedDownloadStatus"`
	TDState   string   `json:"trackedDownloadState"`
	Quality   struct{} `json:"quality"`
	Episode   *struct {
		SeasonNumber  int    `json:"seasonNumber"`
		EpisodeNumber int    `json:"episodeNumber"`
		Title         string `json:"title"`
	} `json:"episode"`
}

type queuePage struct {
	Page         int           `json:"page"`
	PageSize     int           `json:"pageSize"`
	TotalRecords int           `json:"totalRecords"`
	Records      []queueRecord `json:"records"`
}

func TestToolProfile_SeerrMovie(t *testing.T) {
	e := setupProfileEnv(t)

	r := e.must(t, http.StatusOK, http.MethodGet, "", "/api/v3/system/status", nil)
	assertVersionHeader(t, r, "5.")
	var status struct {
		Version string `json:"version"`
	}
	r.decode(t, &status)
	if status.Version == "" {
		t.Fatal("status has no version")
	}

	var profiles []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	e.must(t, http.StatusOK, http.MethodGet, "", "/api/v3/qualityProfile", nil).decode(t, &profiles)
	if len(profiles) == 0 || profiles[0].ID <= 0 || profiles[0].Name == "" {
		t.Fatalf("profiles=%+v", profiles)
	}
	var folders []struct {
		Path string `json:"path"`
	}
	e.must(t, http.StatusOK, http.MethodGet, "", "/api/v3/rootFolder", nil).decode(t, &folders)
	if len(folders) == 0 || folders[0].Path == "" {
		t.Fatalf("folders=%+v", folders)
	}
	var tags []struct {
		ID    int    `json:"id"`
		Label string `json:"label"`
	}
	e.must(t, http.StatusOK, http.MethodGet, "", "/api/v3/tag", nil).decode(t, &tags)
	var tag struct {
		ID    int    `json:"id"`
		Label string `json:"label"`
	}
	e.must(t, http.StatusCreated, http.MethodPost, "", "/api/v3/tag", map[string]any{"label": "requester"}).decode(t, &tag)
	if tag.ID <= 0 || tag.Label != "requester" {
		t.Fatalf("tag=%+v", tag)
	}

	var lookup []struct {
		ID      int    `json:"id"`
		TmdbID  int    `json:"tmdbId"`
		Title   string `json:"title"`
		HasFile bool   `json:"hasFile"`
	}
	e.must(t, http.StatusOK, http.MethodGet, "", "/api/v3/movie/lookup?term=tmdb:603", nil).decode(t, &lookup)
	if len(lookup) != 1 || lookup[0].TmdbID != 603 || lookup[0].Title != "The Matrix" || lookup[0].ID != 0 {
		t.Fatalf("lookup=%+v", lookup)
	}

	addBody := map[string]any{
		"title": "The Matrix", "qualityProfileId": profiles[0].ID, "profileId": profiles[0].ID, "titleSlug": "603",
		"minimumAvailability": "announced", "tmdbId": 603, "year": 1999, "rootFolderPath": folders[0].Path,
		"monitored": true, "tags": []int{tag.ID}, "addOptions": map[string]any{"searchForMovie": true},
	}
	var added struct {
		ID     int   `json:"id"`
		TmdbID int   `json:"tmdbId"`
		Tags   []int `json:"tags"`
	}
	e.must(t, http.StatusCreated, http.MethodPost, "", "/api/v3/movie", addBody).decode(t, &added)
	if added.ID <= 0 || added.TmdbID != 603 || len(added.Tags) != 1 || added.Tags[0] != tag.ID {
		t.Fatalf("added=%+v", added)
	}

	// A later request re-reads the lookup: the movie now has an id.
	e.must(t, http.StatusOK, http.MethodGet, "", "/api/v3/movie/lookup?term=tmdb:603", nil).decode(t, &lookup)
	if lookup[0].ID != added.ID {
		t.Fatalf("lookup after add id=%d want %d", lookup[0].ID, added.ID)
	}

	e.must(t, http.StatusCreated, http.MethodPost, "", "/api/v3/command", map[string]any{"name": "MoviesSearch", "movieIds": []int{added.ID}})

	_, intent := e.addMatrixIntent(t, added.ID)
	hash := e.seedAttempt(t, intent)
	e.must(t, http.StatusCreated, http.MethodPost, "", "/api/v3/command", map[string]any{"name": "RefreshMonitoredDownloads"})
	var q queuePage
	e.must(t, http.StatusOK, http.MethodGet, "", "/api/v3/queue?includeEpisode=true", nil).decode(t, &q)
	if len(q.Records) != 1 || q.Records[0].MovieID == nil || *q.Records[0].MovieID != added.ID ||
		q.Records[0].Download != hash || q.Records[0].Size != 1000 || q.Records[0].SizeLeft != 500 || q.Records[0].TimeLeft == "" {
		t.Fatalf("queue=%+v", q)
	}
}

// addMatrixIntent reads the fulfillment intent of an already added movie.
func (e *profileEnv) addMatrixIntent(t *testing.T, movieID int) (int, int64) {
	t.Helper()
	var m map[string]any
	e.must(t, http.StatusOK, http.MethodGet, "", fmt.Sprintf("/api/v3/movie/%d", movieID), nil).decode(t, &m)
	intent, ok := movieIntentID(m)
	if !ok {
		t.Fatalf("movie %d has no intent: %v", movieID, m)
	}
	return movieID, intent
}

func TestToolProfile_SeerrPartialSeasons(t *testing.T) {
	e := setupProfileEnv(t)
	host := "sonarr:8989"

	r := e.must(t, http.StatusOK, http.MethodGet, host, "/api/v3/system/status", nil)
	assertVersionHeader(t, r, "4.")
	e.must(t, http.StatusOK, http.MethodGet, host, "/api/v3/languageprofile", nil)

	created := e.addBreakingBad(t, host, 1, 3)

	var series breakingBadSeries
	e.must(t, http.StatusOK, http.MethodGet, host, fmt.Sprintf("/api/v3/series/%d", created.ID), nil).decode(t, &series)
	want := map[int]bool{1: true, 2: false, 3: true}
	if len(series.Seasons) != 3 {
		t.Fatalf("seasons=%+v", series.Seasons)
	}
	for _, s := range series.Seasons {
		if s.Monitored != want[s.SeasonNumber] {
			t.Fatalf("season %d monitored=%v, want %v", s.SeasonNumber, s.Monitored, want[s.SeasonNumber])
		}
	}

	var episodes []struct {
		SeasonNumber int  `json:"seasonNumber"`
		Monitored    bool `json:"monitored"`
	}
	e.must(t, http.StatusOK, http.MethodGet, host, fmt.Sprintf("/api/v3/episode?seriesId=%d", created.ID), nil).decode(t, &episodes)
	if len(episodes) != 6 {
		t.Fatalf("episodes=%d, want 6", len(episodes))
	}
	for _, ep := range episodes {
		if ep.Monitored != want[ep.SeasonNumber] {
			t.Fatalf("episode of season %d monitored=%v, want %v", ep.SeasonNumber, ep.Monitored, want[ep.SeasonNumber])
		}
	}

	// Seerr then polls the queue; an episode download maps to the series.
	hash := e.seedAttempt(t, e.episodeIntent(t, 1, 1))
	e.must(t, http.StatusCreated, http.MethodPost, host, "/api/v3/command", map[string]any{"name": "RefreshMonitoredDownloads"})
	var q queuePage
	e.must(t, http.StatusOK, http.MethodGet, host, "/api/v3/queue?includeEpisode=true", nil).decode(t, &q)
	if len(q.Records) != 1 || q.Records[0].SeriesID == nil || *q.Records[0].SeriesID != created.ID || q.Records[0].Download != hash ||
		q.Records[0].Episode == nil || q.Records[0].Episode.SeasonNumber != 1 || q.Records[0].Episode.EpisodeNumber != 1 {
		t.Fatalf("queue=%+v", q)
	}
}

func TestToolProfile_Homepage(t *testing.T) {
	e := setupProfileEnv(t)
	movieID, intent := e.addMatrix(t)
	e.seedAttempt(t, intent)
	series := e.addBreakingBad(t, "sonarr:8989", 1)
	e.seedAttempt(t, e.episodeIntent(t, 1, 2))

	// Homepage authenticates with ?apikey=, not a header.
	get := func(host, endpoint string) reply {
		sep := "?"
		if strings.Contains(endpoint, "?") {
			sep = "&"
		}
		r := e.do(t, http.MethodGet, host, "/api/v3/"+endpoint+sep+"apikey="+profileAPIKey, nil, "no-header")
		if r.code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", endpoint, r.code, r.body)
		}
		return r
	}

	// Radarr widget.
	var mv []struct {
		ID          int    `json:"id"`
		Title       string `json:"title"`
		Monitored   bool   `json:"monitored"`
		HasFile     bool   `json:"hasFile"`
		IsAvailable bool   `json:"isAvailable"`
	}
	r := get("", "movie")
	assertVersionHeader(t, r, "5.")
	r.decode(t, &mv)
	if len(mv) != 1 || mv[0].ID != movieID || mv[0].Title != "The Matrix" || !mv[0].Monitored || mv[0].HasFile {
		t.Fatalf("movie=%+v", mv)
	}
	var qs struct {
		TotalCount int `json:"totalCount"`
	}
	get("", "queue/status").decode(t, &qs)
	if qs.TotalCount != 1 {
		t.Fatalf("queue/status=%+v", qs)
	}
	var details []queueRecord
	get("", "queue/details").decode(t, &details)
	if len(details) != 1 || details[0].MovieID == nil || *details[0].MovieID != movieID || details[0].Size != 1000 || details[0].SizeLeft != 500 ||
		details[0].Status != "downloading" || details[0].TDState != "downloading" || details[0].TDStatus == "" {
		t.Fatalf("queue/details=%+v", details)
	}
	get("", "calendar?start=2020-01-01&end=2030-01-01&unmonitored=true").decode(t, &[]map[string]any{})

	// Sonarr widget.
	var sr []struct {
		ID    int    `json:"id"`
		Title string `json:"title"`
	}
	r = get("sonarr:8989", "series")
	assertVersionHeader(t, r, "4.")
	r.decode(t, &sr)
	if len(sr) != 1 || sr[0].ID != series.ID || sr[0].Title != "Breaking Bad" {
		t.Fatalf("series=%+v", sr)
	}
	var page queuePage
	get("sonarr:8989", "queue").decode(t, &page)
	if page.TotalRecords != 1 {
		t.Fatalf("queue=%+v", page)
	}
	var wanted struct {
		TotalRecords int `json:"totalRecords"`
	}
	get("sonarr:8989", "wanted/missing").decode(t, &wanted)
	if wanted.TotalRecords <= 0 {
		t.Fatalf("wanted/missing=%+v", wanted)
	}
	var sd []queueRecord
	get("sonarr:8989", "queue/details").decode(t, &sd)
	if len(sd) != 1 || sd[0].SeriesID == nil || *sd[0].SeriesID != series.ID || sd[0].EpisodeID == nil || sd[0].Title == "" || sd[0].Size != 1000 {
		t.Fatalf("sonarr queue/details=%+v", sd)
	}
	get("sonarr:8989", "calendar?start=2020-01-01&end=2030-01-01&unmonitored=true&includeSeries=true&includeEpisodeFile=true&includeEpisodeImages=true").decode(t, &[]map[string]any{})
}

func TestToolProfile_Ruddarr(t *testing.T) {
	e := setupProfileEnv(t)
	_, intent := e.addMatrix(t)
	e.seedAttempt(t, intent)
	series := e.addBreakingBad(t, "sonarr:8989", 1)
	e.seedAttempt(t, e.episodeIntent(t, 1, 1))

	targets := []struct {
		name, host, base, app string
		version               string
	}{
		{"radarr path", "", "/radarr/api/v3", "Radarr", "5."},
		{"sonarr path", "", "/sonarr/api/v3", "Sonarr", "4."},
		{"sonarr host", "sonarr.example.com", "/api/v3", "Sonarr", "4."},
		{"radarr bare", "", "/api/v3", "Radarr", "5."},
	}
	for _, tc := range targets {
		t.Run(tc.name, func(t *testing.T) {
			r := e.must(t, http.StatusOK, http.MethodGet, tc.host, tc.base+"/system/status", nil)
			assertVersionHeader(t, r, tc.version)
			var st struct {
				AppName      string `json:"appName"`
				InstanceName string `json:"instanceName"`
				Version      string `json:"version"`
			}
			r.decode(t, &st)
			if st.AppName != tc.app || st.InstanceName == "" || st.Version == "" {
				t.Fatalf("status=%+v", st)
			}

			r = e.must(t, http.StatusOK, http.MethodGet, tc.host, tc.base+"/queue?includeMovie=true&includeSeries=true&includeEpisode=true&pageSize=250", nil)
			var q struct {
				Page         int `json:"page"`
				PageSize     int `json:"pageSize"`
				TotalRecords int `json:"totalRecords"`
				Records      []struct {
					ID         int            `json:"id"`
					MovieID    *int           `json:"movieId"`
					SeriesID   *int           `json:"seriesId"`
					EpisodeID  *int           `json:"episodeId"`
					Size       float32        `json:"size"`
					SizeLeft   *float32       `json:"sizeleft"`
					TimeLeft   *string        `json:"timeleft"`
					Protocol   string         `json:"protocol"`
					Quality    map[string]any `json:"quality"`
					Status     string         `json:"status"`
					TDStatus   string         `json:"trackedDownloadStatus"`
					TDState    string         `json:"trackedDownloadState"`
					DownloadID *string        `json:"downloadId"`
				} `json:"records"`
			}
			r.decode(t, &q)
			if q.Page <= 0 || q.PageSize <= 0 || q.TotalRecords != 1 || len(q.Records) != 1 {
				t.Fatalf("queue=%s", r.body)
			}
			rec := q.Records[0]
			if rec.ID <= 0 || rec.Protocol != "torrent" || rec.Quality == nil || rec.Size != 1000 || rec.SizeLeft == nil || rec.DownloadID == nil {
				t.Fatalf("record=%+v", rec)
			}
			if tc.app == "Radarr" && rec.MovieID == nil {
				t.Fatalf("radarr record has no movieId: %s", r.body)
			}
			if tc.app == "Sonarr" && (rec.SeriesID == nil || *rec.SeriesID != series.ID || rec.EpisodeID == nil) {
				t.Fatalf("sonarr record has no series/episode ids: %s", r.body)
			}
		})
	}
}

func TestToolProfile_Ombi(t *testing.T) {
	e := setupProfileEnv(t)

	// Radarr V3 flow.
	r := e.must(t, http.StatusOK, http.MethodGet, "", "/api/v3/system/status", nil)
	assertVersionHeader(t, r, "5.")
	e.must(t, http.StatusOK, http.MethodGet, "", "/api/v3/qualityProfile", nil)
	e.must(t, http.StatusOK, http.MethodGet, "", "/api/v3/rootfolder", nil)
	e.must(t, http.StatusOK, http.MethodGet, "", "/api/v3/tag", nil)
	var tag struct {
		ID    int    `json:"id"`
		Label string `json:"label"`
	}
	e.must(t, http.StatusCreated, http.MethodPost, "", "/api/v3/tag", `{"Label":"ombi-user"}`).decode(t, &tag)
	if tag.ID <= 0 || tag.Label != "ombi-user" {
		t.Fatalf("tag=%+v", tag)
	}

	r = e.must(t, http.StatusCreated, http.MethodPost, "", "/api/v3/movie", map[string]any{
		"title": "The Matrix", "tmdbId": 603, "qualityProfileId": 1, "rootFolderPath": "/media/movies", "titleSlug": "The Matrix1999",
		"monitored": true, "year": 1999, "minimumAvailability": "announced", "sizeOnDisk": 0, "tags": []int{tag.ID},
		"addOptions": map[string]any{"searchForMovie": true},
	})
	// Ombi treats any body containing "message": as an error.
	if strings.Contains(string(r.body), `"message":`) {
		t.Fatalf("add response would be read as an error by Ombi: %s", r.body)
	}
	var movie map[string]any
	r.decode(t, &movie)
	id := int(movie["id"].(float64))

	e.must(t, http.StatusOK, http.MethodGet, "", "/api/v3/movie", nil)
	r = e.must(t, http.StatusOK, http.MethodGet, "", fmt.Sprintf("/api/v3/movie/%d", id), nil)
	r.decode(t, &movie)
	movie["monitored"] = false
	r = e.must(t, http.StatusAccepted, http.MethodPut, "", fmt.Sprintf("/api/v3/movie/%d", id), movie)
	var updated struct {
		ID        int  `json:"id"`
		Monitored bool `json:"monitored"`
	}
	r.decode(t, &updated)
	if updated.ID != id || updated.Monitored {
		t.Fatalf("updated=%+v", updated)
	}

	// Ombi sends "/api/v3/Command/": capital C and a trailing slash.
	r = e.must(t, http.StatusCreated, http.MethodPost, "", "/api/v3/Command/", map[string]any{"name": "MoviesSearch", "movieIds": []int{id}})
	var cmd struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	r.decode(t, &cmd)
	if cmd.Name != "MoviesSearch" {
		t.Fatalf("command=%+v", cmd)
	}

	// Sonarr V3 flow on the sonarr host.
	host := "sonarr:8989"
	assertVersionHeader(t, e.must(t, http.StatusOK, http.MethodGet, host, "/api/v3/system/status", nil), "4.")
	e.must(t, http.StatusOK, http.MethodGet, host, "/api/v3/languageprofile", nil)
	e.must(t, http.StatusOK, http.MethodGet, host, "/api/v3/qualityprofile", nil)
	e.must(t, http.StatusOK, http.MethodGet, host, "/api/v3/rootfolder", nil)
	e.must(t, http.StatusOK, http.MethodGet, host, "/api/v3/tag", nil)
	e.must(t, http.StatusOK, http.MethodGet, host, "/api/v3/series", nil)

	// Ombi adds with POST "/api/v3/series/" (trailing slash).
	r = e.must(t, http.StatusCreated, http.MethodPost, host, "/api/v3/series/", map[string]any{
		"tvdbId": 81189, "title": "Breaking Bad", "qualityProfileId": 1, "languageProfileId": 1,
		"seasons":        []map[string]any{{"seasonNumber": 1, "monitored": true}, {"seasonNumber": 2, "monitored": false}, {"seasonNumber": 3, "monitored": false}},
		"rootFolderPath": "/media/tv", "monitored": true, "seasonFolder": true, "seriesType": "standard",
		"addOptions": map[string]any{"ignoreEpisodesWithFiles": true, "searchForMissingEpisodes": false},
	})
	var series struct {
		ID int `json:"id"`
	}
	r.decode(t, &series)
	if series.ID <= 0 {
		t.Fatalf("series=%s", r.body)
	}
	e.must(t, http.StatusOK, http.MethodGet, host, fmt.Sprintf("/api/v3/series/%d", series.ID), nil)

	var eps []struct {
		ID           int  `json:"id"`
		SeasonNumber int  `json:"seasonNumber"`
		Monitored    bool `json:"monitored"`
	}
	e.must(t, http.StatusOK, http.MethodGet, host, fmt.Sprintf("/api/v3/Episode?seriesId=%d", series.ID), nil).decode(t, &eps)
	if len(eps) != 6 {
		t.Fatalf("episodes=%d, want 6", len(eps))
	}
	var seasonTwo []int
	for _, ep := range eps {
		if ep.SeasonNumber == 2 {
			seasonTwo = append(seasonTwo, ep.ID)
		}
	}
	e.must(t, http.StatusOK, http.MethodGet, host, fmt.Sprintf("/api/v3/Episode/%d", eps[0].ID), nil)
	e.must(t, http.StatusAccepted, http.MethodPut, host, "/api/v3/episode/monitor", map[string]any{"episodeIds": seasonTwo, "monitored": true})

	for _, c := range []map[string]any{
		{"name": "EpisodeSearch", "episodeIds": seasonTwo},
		{"name": "SeasonSearch", "seriesId": series.ID, "seasonNumber": 2},
		{"name": "SeriesSearch", "seriesId": series.ID},
	} {
		e.must(t, http.StatusCreated, http.MethodPost, host, "/api/v3/Command/", c)
	}
}
