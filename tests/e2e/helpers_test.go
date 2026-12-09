package e2e

import (
	"bytes"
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
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/events"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/server"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

// noopSearch satisfies the movie lifecycle search boundary; e2e flows grab
// manually and never run automated discovery.
type noopSearch struct{}

func (noopSearch) Search(context.Context, int64, fulfillment.SearchTrigger, fulfillment.Actor, string) (*fulfillment.SearchResult, error) {
	return &fulfillment.SearchResult{}, nil
}

// MockSeerrClient simulates the Seerr client connecting to ArrGo as if it were Radarr.
type MockSeerrClient struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
	t          *testing.T
}

func NewMockSeerrClient(baseURL, apiKey string, t *testing.T) *MockSeerrClient {
	return &MockSeerrClient{
		baseURL:    baseURL,
		apiKey:     apiKey,
		httpClient: &http.Client{Timeout: 10 * time.Second},
		t:          t,
	}
}

func (c *MockSeerrClient) doRequest(method, path string, body interface{}) (*http.Response, []byte) {
	var reqBody io.Reader
	if body != nil {
		jsonBody, _ := json.Marshal(body)
		reqBody = bytes.NewReader(jsonBody)
	}

	req, err := http.NewRequest(method, c.baseURL+path, reqBody)
	if err != nil {
		c.t.Fatalf("Failed to create request: %v", err)
	}

	if c.apiKey != "" {
		req.Header.Set("X-Api-Key", c.apiKey)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		c.t.Fatalf("Request failed: %v", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	return resp, respBody
}

// TestConnection simulates Seerr's "Test Connection" button.
func (c *MockSeerrClient) TestConnection() (bool, string) {
	resp, body := c.doRequest("GET", "/api/v3/system/status", nil)

	if resp.StatusCode != http.StatusOK {
		return false, fmt.Sprintf("status code: %d", resp.StatusCode)
	}

	var status map[string]interface{}
	if err := json.Unmarshal(body, &status); err != nil {
		return false, fmt.Sprintf("invalid JSON: %v", err)
	}

	if _, ok := status["version"]; !ok {
		return false, "missing version field"
	}

	return true, "Connection successful"
}

func (c *MockSeerrClient) GetQualityProfiles() ([]map[string]interface{}, error) {
	resp, body := c.doRequest("GET", "/api/v3/qualityProfile", nil)

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status code: %d", resp.StatusCode)
	}

	var profiles []map[string]interface{}
	if err := json.Unmarshal(body, &profiles); err != nil {
		return nil, err
	}

	return profiles, nil
}

func (c *MockSeerrClient) GetRootFolders() ([]map[string]interface{}, error) {
	resp, body := c.doRequest("GET", "/api/v3/rootFolder", nil)

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status code: %d", resp.StatusCode)
	}

	var folders []map[string]interface{}
	if err := json.Unmarshal(body, &folders); err != nil {
		return nil, err
	}

	return folders, nil
}

func (c *MockSeerrClient) GetMovies() ([]map[string]interface{}, error) {
	resp, body := c.doRequest("GET", "/api/v3/movie", nil)

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status code: %d", resp.StatusCode)
	}

	var movieList []map[string]interface{}
	if err := json.Unmarshal(body, &movieList); err != nil {
		return nil, err
	}

	return movieList, nil
}

func (c *MockSeerrClient) RequestMovie(title string, tmdbID, year int, qualityProfileID int, rootFolder string, searchNow bool) (map[string]interface{}, error) {
	reqBody := map[string]interface{}{
		"title":               title,
		"tmdbId":              tmdbID,
		"year":                year,
		"qualityProfileId":    qualityProfileID,
		"rootFolderPath":      rootFolder,
		"minimumAvailability": "announced",
		"monitored":           true,
		"addOptions": map[string]interface{}{
			"searchForMovie": searchNow,
			"monitor":        "movieOnly",
		},
	}

	resp, body := c.doRequest("POST", "/api/v3/movie", reqBody)

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status code: %d, body: %s", resp.StatusCode, string(body))
	}

	var movie map[string]interface{}
	if err := json.Unmarshal(body, &movie); err != nil {
		return nil, err
	}

	return movie, nil
}

func (c *MockSeerrClient) TriggerSearch(movieIDs []int) error {
	reqBody := map[string]interface{}{
		"name":     "MoviesSearch",
		"movieIds": movieIDs,
	}

	resp, body := c.doRequest("POST", "/api/v3/command", reqBody)

	if resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("status code: %d, body: %s", resp.StatusCode, string(body))
	}

	return nil
}

type MockDownloader struct {
	Downloads []struct {
		Magnet   string
		SavePath string
		Category string
	}
}

func (d *MockDownloader) Name() string { return "mock" }

func (d *MockDownloader) Capabilities() downloader.Capabilities {
	var c downloader.Capabilities
	c.Add(downloader.CapabilityAdd, downloader.CapabilityInspect, downloader.CapabilityList, downloader.CapabilityGetFiles, downloader.CapabilityRemove)
	return c
}

func (d *MockDownloader) Probe(ctx context.Context) error { return nil }

func (d *MockDownloader) Add(ctx context.Context, magnet string, opts downloader.AddOptions) error {
	d.Downloads = append(d.Downloads, struct {
		Magnet   string
		SavePath string
		Category string
	}{magnet, opts.SavePath, opts.Category})
	return nil
}

func (d *MockDownloader) Inspect(ctx context.Context, hash string) (*downloader.Torrent, error) {
	return nil, nil
}

func (d *MockDownloader) List(ctx context.Context, filter downloader.ListFilter) ([]downloader.Torrent, error) {
	return nil, nil
}

func (d *MockDownloader) GetFiles(ctx context.Context, hash string) ([]downloader.FileInfo, error) {
	return nil, nil
}

func (d *MockDownloader) Remove(ctx context.Context, hash string, opts downloader.RemoveOptions) error {
	return nil
}

func (d *MockDownloader) Pause(ctx context.Context, hashes ...string) error { return nil }
func (d *MockDownloader) Resume(ctx context.Context, hashes ...string) error {
	return nil
}
func (d *MockDownloader) Recheck(ctx context.Context, hashes ...string) error { return nil }
func (d *MockDownloader) Reannounce(ctx context.Context, hashes ...string) error {
	return nil
}
func (d *MockDownloader) SetQueuePriority(ctx context.Context, hash string, p downloader.QueuePriority) error {
	return nil
}
func (d *MockDownloader) SetFilePriority(ctx context.Context, hash string, indices []int, p downloader.FilePriority) error {
	return nil
}
func (d *MockDownloader) Trackers(ctx context.Context, hash string) ([]downloader.TrackerStatus, error) {
	return nil, nil
}

type TestServer struct {
	Server        *httptest.Server
	Downloader    *MockDownloader
	DurableSearch *RecordingDurableSearch
	DB            *database.DB
}

// RecordingDurableSearch records searches so tests can assert that
// compatibility commands go through the durable lifecycle.
type RecordingDurableSearch struct {
	mu        sync.Mutex
	intentIDs []int64
}

func (s *RecordingDurableSearch) Search(_ context.Context, intentID int64, _ fulfillment.SearchTrigger, _ fulfillment.Actor, _ string) (*fulfillment.SearchResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.intentIDs = append(s.intentIDs, intentID)
	return &fulfillment.SearchResult{}, nil
}

func (s *RecordingDurableSearch) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.intentIDs)
}

func newTestTMDBClient(t *testing.T) *tmdb.Client {
	t.Helper()

	movies := map[int]tmdb.MovieDetails{
		603:    {ID: 603, Title: "The Matrix", Status: "Released", ReleaseDate: "1999-03-31"},
		27205:  {ID: 27205, Title: "Inception", Status: "Released", ReleaseDate: "2010-07-16"},
		157336: {ID: 157336, Title: "Interstellar", Status: "Released", ReleaseDate: "2014-11-07"},
		155:    {ID: 155, Title: "The Dark Knight", Status: "Released", ReleaseDate: "2008-07-18"},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/movie/"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		movie, ok := movies[id]
		if !ok {
			movie = tmdb.MovieDetails{ID: id, Title: "Test Movie", Status: "Released", ReleaseDate: "2023-01-01"}
		}
		_ = json.NewEncoder(w).Encode(movie)
	}))
	t.Cleanup(server.Close)

	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)
	return client
}

func newTestDatabase(t *testing.T, cfg config.DatabaseConfig) *database.DB {
	t.Helper()

	db, err := database.New(cfg)
	if err != nil {
		t.Fatalf("Failed to create database: %v", err)
	}

	// SQLite :memory: databases exist per connection, so serialize this test pool.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db
}

func (ts *TestServer) Close() {
	ts.Server.Close()
	ts.DB.Close()
}

func SetupTestServer(t *testing.T) *TestServer {
	t.Helper()

	db := newTestDatabase(t, config.DatabaseConfig{Path: ":memory:"})

	cfg := &config.Config{
		Server: config.ServerConfig{
			Port: 8080,
			Host: "localhost",
		},
		Media: config.MediaConfig{
			MoviesPath: "/media/movies",
			ShowsPath:  "/media/tv",
		},
	}

	mockDL := &MockDownloader{}

	qualityRepo := quality.NewRepository(db)
	qualitySvc := quality.NewService(qualityRepo)

	eventMgr := events.NewManager()
	movieSvc := movies.NewService(db, cfg, mockDL, newTestTMDBClient(t), qualitySvc, eventMgr, nil, nil)
	fulfillmentRepo := fulfillment.NewRepository(db.DB)
	durableSearch := &RecordingDurableSearch{}
	if err := movieSvc.ConfigureFulfillment(
		fulfillment.NewEngine(fulfillmentRepo, fulfillment.RealClock{}, eventMgr),
		fulfillment.NewScheduler(fulfillmentRepo, fulfillment.RealClock{}),
		durableSearch,
		fulfillment.RealClock{},
	); err != nil {
		t.Fatalf("configure durable movie lifecycle: %v", err)
	}

	settingsSvc := settings.NewService(db.DB)

	// /api/v3 routes need an API key.
	_ = settingsSvc.Set("api_key", "test-api-key-12345")

	userSvc, sessionSvc := NewMockAuthServices(db.DB)

	srv := server.New(cfg, db, nil, mockDL, movieSvc, qualitySvc, nil, settingsSvc, userSvc, sessionSvc, eventMgr, nil, nil, nil)

	ts := httptest.NewServer(srv.Handler())

	return &TestServer{
		Server:        ts,
		Downloader:    mockDL,
		DurableSearch: durableSearch,
		DB:            db,
	}
}

func SetupTestServerWithAPIKey(t *testing.T, apiKey string) *TestServer {
	t.Helper()

	db := newTestDatabase(t, config.DatabaseConfig{Path: ":memory:"})

	cfg := &config.Config{
		Media: config.MediaConfig{
			MoviesPath: "/media/movies",
		},
	}

	eventMgr := events.NewManager()
	movieSvc := movies.NewService(db, cfg, nil, nil, nil, nil, nil, nil)
	settingsSvc := settings.NewService(db.DB)
	if err := settingsSvc.Set("api_key", apiKey); err != nil {
		t.Fatal(err)
	}
	userSvc, sessionSvc := NewMockAuthServices(db.DB)
	srv := server.New(cfg, db, nil, nil, movieSvc, nil, nil, settingsSvc, userSvc, sessionSvc, eventMgr, nil, nil, nil)

	return &TestServer{
		Server: httptest.NewServer(srv.Handler()),
		DB:     db,
	}
}
