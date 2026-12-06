package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/auth"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/logger"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/subtitles"
)

func TestPublicAPIDispatchesMediaTypeByHost(t *testing.T) {
	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "localhost", Port: 8080},
		Database: config.DatabaseConfig{Path: ":memory:"},
		Media:    config.MediaConfig{MoviesPath: "/media/movies", ShowsPath: "/media/tv"},
	}
	db, err := database.New(cfg.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	settings := NewMockSettingsService()
	qualitySvc := quality.NewService(quality.NewRepository(db))
	srv := New(cfg, db, nil, nil, nil, qualitySvc, nil, settings, auth.NewUserService(db.DB), auth.NewSessionService(db.DB), nil, nil, nil, nil)

	for _, tc := range []struct {
		host string
		path string
	}{
		{host: "radarr:8090", path: "/media/movies"},
		{host: "arrgo:8090", path: "/media/movies"},
		{host: "sonarr:8090", path: "/media/tv"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/v3/rootfolder", nil)
		req.Host = tc.host
		req.Header.Set("X-Api-Key", settings.APIKey)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), filepath.Clean(tc.path)) {
			t.Errorf("%s: status=%d body=%s", tc.host, rec.Code, rec.Body.String())
		}
	}

	sonarrLanguage := httptest.NewRecorder()
	sonarrRequest := httptest.NewRequest(http.MethodGet, "/api/v3/languageprofile", nil)
	sonarrRequest.Host = "sonarr:8090"
	sonarrRequest.Header.Set("X-Api-Key", settings.APIKey)
	srv.Handler().ServeHTTP(sonarrLanguage, sonarrRequest)
	if sonarrLanguage.Code != http.StatusOK || !strings.Contains(sonarrLanguage.Body.String(), `"name":"English"`) {
		t.Fatalf("sonarr language profiles: status=%d body=%s", sonarrLanguage.Code, sonarrLanguage.Body.String())
	}
	if !strings.Contains(recorderForPublicAPI(t, srv, settings.APIKey, "sonarr:8090", "/api/v3/qualityprofile").Body.String(), `"name":"HD-1080p"`) {
		t.Fatal("sonarr quality profiles did not expose the configured ArrGo profiles")
	}

	unauthorized := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v3/rootfolder", nil)
	req.Host = "sonarr:8090"
	srv.Handler().ServeHTTP(unauthorized, req)
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("sonarr unauthenticated status=%d, want %d", unauthorized.Code, http.StatusUnauthorized)
	}
}

func recorderForPublicAPI(t *testing.T, srv *Server, apiKey, host, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = host
	req.Header.Set("X-Api-Key", apiKey)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: status=%d body=%s", path, rec.Code, rec.Body.String())
	}
	return rec
}

type MockIndexer struct {
	name       string
	enabled    bool
	results    []indexer.Torrent
	searchErr  error
	searchCall func(context.Context, string, indexer.SearchOptions)
}

func (m *MockIndexer) Descriptor() indexer.Descriptor {
	return indexer.Descriptor{Kind: m.name, Categories: []string{indexer.CategoryMovies, indexer.CategoryTV}, Paged: true}
}

func (m *MockIndexer) Search(ctx context.Context, query string, options indexer.SearchOptions) ([]indexer.Torrent, error) {
	if m.searchCall != nil {
		m.searchCall(ctx, query, options)
	}
	if m.searchErr != nil {
		return nil, m.searchErr
	}
	return m.results, nil
}

func (m *MockIndexer) Probe(context.Context) error { return nil }

type TestServer struct {
	*Server
	testDB         *database.DB
	testUserSvc    *auth.UserService
	testSessionSvc *auth.SessionService
}

func setupTestServer(mockIndexers ...*MockIndexer) *TestServer {
	cfg := &config.Config{
		Server: config.ServerConfig{
			Port: 8080,
			Host: "localhost",
		},
		Database: config.DatabaseConfig{
			Path: ":memory:",
		},
	}

	db, err := database.New(cfg.Database)
	if err != nil {
		panic(fmt.Sprintf("Failed to create test database: %v", err))
	}

	repo := indexer.NewRepository(db.DB)
	factories := map[string]indexer.Factory{}
	for _, mock := range mockIndexers {
		mock := mock
		if _, err := repo.SaveConfiguration(context.Background(), indexer.Configuration{
			Kind: mock.name, Name: mock.name, BaseURL: "https://indexer.example", Enabled: mock.enabled,
			RateLimit: time.Millisecond, Timeout: time.Second,
		}); err != nil {
			panic(fmt.Sprintf("Failed to save test indexer: %v", err))
		}
		factories[mock.name] = func(indexer.Configuration) (indexer.Indexer, error) { return mock, nil }
	}
	managed := indexer.NewService(repo, indexer.NewRegistry(factories), nil)
	if err := managed.Reload(context.Background()); err != nil {
		panic(fmt.Sprintf("Failed to load test indexers: %v", err))
	}
	idxMgr := indexer.NewManagedManager(managed)

	mockSettings := NewMockSettingsService()

	userSvc := auth.NewUserService(db.DB)
	sessionSvc := auth.NewSessionService(db.DB)

	_, err = userSvc.CreateUser("testuser", "testpass")
	if err != nil {
		panic(fmt.Sprintf("Failed to create test user: %v", err))
	}

	srv := NewWithManagedIndexers(cfg, db, idxMgr, managed, nil, nil, nil, nil, mockSettings, userSvc, sessionSvc, nil, nil, nil, nil)

	testSrv := &TestServer{
		Server:         srv,
		testDB:         db,
		testUserSvc:    userSvc,
		testSessionSvc: sessionSvc,
	}

	return testSrv
}

func (s *TestServer) makeAuthenticatedRequest(method, url string) *http.Request {
	user, _ := s.testUserSvc.Authenticate("testuser", "testpass")
	sessionID, _ := s.testSessionSvc.CreateSession(user)

	req, _ := http.NewRequest(method, url, nil)
	req.AddCookie(&http.Cookie{
		Name:  auth.SessionCookieName,
		Value: sessionID,
	})
	return req
}

func TestHandleListIndexers_Empty(t *testing.T) {
	srv := setupTestServer()

	req := srv.makeAuthenticatedRequest("GET", "/api/admin/indexer/list")
	rr := httptest.NewRecorder()
	srv.router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	var response []map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if len(response) != 0 {
		t.Errorf("Expected empty list, got %d items", len(response))
	}
}

func TestManagedIndexerCommandsRequireAuthentication(t *testing.T) {
	testServer := setupTestServer()
	repo := indexer.NewRepository(testServer.testDB.DB)
	if _, err := repo.SaveConfiguration(context.Background(), indexer.Configuration{
		Kind: "managed", Name: "Managed", BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Second, Timeout: time.Second,
	}); err != nil {
		t.Fatalf("save managed configuration: %v", err)
	}
	service := indexer.NewService(repo, indexer.NewRegistry(map[string]indexer.Factory{
		"managed": func(indexer.Configuration) (indexer.Indexer, error) { return &MockIndexer{name: "managed"}, nil },
	}), nil)
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("reload managed service: %v", err)
	}
	managed := NewWithManagedIndexers(testServer.cfg, testServer.testDB, testServer.indexer, service, testServer.downloader, testServer.movieService, testServer.qualityService, testServer.tmdb, testServer.settingsService, testServer.userService, testServer.sessionService, testServer.eventManager, testServer.loggerService, testServer.workStatus, testServer.reconciliation)

	unauthenticated := httptest.NewRecorder()
	managed.Handler().ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodGet, "/api/admin/indexers", nil))
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", unauthenticated.Code)
	}

	authenticated := httptest.NewRecorder()
	managed.Handler().ServeHTTP(authenticated, testServer.makeAuthenticatedRequest(http.MethodGet, "/api/admin/indexers"))
	if authenticated.Code != http.StatusOK {
		t.Fatalf("authenticated status = %d, body = %s", authenticated.Code, authenticated.Body.String())
	}
}

func TestManagedIndexerLegacyListKeepsAdapterKindAfterRename(t *testing.T) {
	testServer := setupTestServer()
	repo := indexer.NewRepository(testServer.testDB.DB)
	if _, err := repo.SaveConfiguration(context.Background(), indexer.Configuration{
		Kind: "bitsearch", Name: "Renamed by operator", BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Second, Timeout: time.Second,
	}); err != nil {
		t.Fatalf("save managed configuration: %v", err)
	}
	service := indexer.NewService(repo, indexer.NewRegistry(map[string]indexer.Factory{
		"bitsearch": func(indexer.Configuration) (indexer.Indexer, error) { return &MockIndexer{name: "bitsearch"}, nil },
	}), nil)
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("reload managed service: %v", err)
	}
	managed := NewWithManagedIndexers(testServer.cfg, testServer.testDB, testServer.indexer, service, testServer.downloader, testServer.movieService, testServer.qualityService, testServer.tmdb, testServer.settingsService, testServer.userService, testServer.sessionService, testServer.eventManager, testServer.loggerService, testServer.workStatus, testServer.reconciliation)

	rec := httptest.NewRecorder()
	managed.Handler().ServeHTTP(rec, testServer.makeAuthenticatedRequest(http.MethodGet, "/api/admin/indexer/list"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var response []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(response) != 1 || len(response[0]) != 2 || response[0]["name"] != "bitsearch" || response[0]["enabled"] != true {
		t.Fatalf("legacy response = %#v, want exact adapter-kind projection", response)
	}
}

func TestUnauthenticatedWritesAreNeitherReadNorLogged(t *testing.T) {
	for _, path := range []string{"/api/admin/indexers", "/api/admin/downloader/reconcile", "/api/admin/subtitles/profiles"} {
		testServer := setupTestServer()
		testServer.loggerService = logger.NewService(testServer.testDB.DB)
		testServer.SetSubtitles(subtitles.NewService(nil))
		body := &oversizedRequestBody{remaining: 128 << 10}
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Body = body
		req.ContentLength = 128 << 10
		rec := httptest.NewRecorder()
		testServer.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, want 401", path, rec.Code)
		}
		if body.read != 0 {
			t.Fatalf("%s: middleware read %d request bytes before authentication", path, body.read)
		}
		logs, err := testServer.loggerService.GetLogs("", 10, 0)
		if err != nil {
			t.Fatalf("read logs: %v", err)
		}
		if len(logs) != 0 {
			t.Fatalf("%s: logs = %+v, want none for unauthenticated request", path, logs)
		}
	}
}

func TestDBLoggerNeverStoresRequestBodies(t *testing.T) {
	testServer := setupTestServer()
	testServer.loggerService = logger.NewService(testServer.testDB.DB)

	for _, path := range []string{"/api/admin/seerr", "/api/admin/qbittorrent", "/api/admin/indexers/1"} {
		req := testServer.makeAuthenticatedRequest(http.MethodPut, path)
		req.Body = io.NopCloser(strings.NewReader(`{"apiKey":"api-secret-value","password":"pw-secret-value"}`))
		testServer.Handler().ServeHTTP(httptest.NewRecorder(), req)
	}

	logs, err := testServer.loggerService.GetLogs("", 10, 0)
	if err != nil {
		t.Fatalf("read logs: %v", err)
	}
	if len(logs) != 3 {
		t.Fatalf("logs = %+v, want one entry per request", logs)
	}
	for _, entry := range logs {
		if strings.Contains(entry.Details+entry.Message, "secret-value") {
			t.Fatalf("log entry leaks request body: %+v", entry)
		}
	}
}

type oversizedRequestBody struct {
	remaining int
	read      int
}

func (b *oversizedRequestBody) Read(p []byte) (int, error) {
	if b.remaining == 0 {
		return 0, io.EOF
	}
	n := len(p)
	if n > b.remaining {
		n = b.remaining
	}
	b.remaining -= n
	b.read += n
	return n, nil
}

func (b *oversizedRequestBody) Close() error { return nil }

func TestHandleListIndexers_WithIndexers(t *testing.T) {
	srv := setupTestServer(
		&MockIndexer{name: "bitsearch", enabled: true},
		&MockIndexer{name: "torrentdownload", enabled: true},
		&MockIndexer{name: "disabled-indexer", enabled: false},
	)

	req := srv.makeAuthenticatedRequest("GET", "/api/admin/indexer/list")
	rr := httptest.NewRecorder()
	srv.router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	var response []struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if len(response) != 3 {
		t.Fatalf("Expected 3 indexers, got %d", len(response))
	}

	names := make(map[string]bool)
	for _, idx := range response {
		names[idx.Name] = idx.Enabled
	}

	if !names["bitsearch"] {
		t.Errorf("Expected bitsearch to be enabled")
	}
	if !names["torrentdownload"] {
		t.Errorf("Expected torrentdownload to be enabled")
	}
	if names["disabled-indexer"] {
		t.Errorf("Expected disabled-indexer to be disabled")
	}
}

func TestHandleIndexerSearch_MissingQuery(t *testing.T) {
	srv := setupTestServer()

	req := srv.makeAuthenticatedRequest("GET", "/api/admin/indexer/search")
	rr := httptest.NewRecorder()
	srv.router.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Errorf("Expected status 400, got %d", rr.Code)
	}

	if !strings.Contains(rr.Body.String(), "query parameter 'q' is required") {
		t.Errorf("Expected error message about missing query, got: %s", rr.Body.String())
	}
}

func TestHandleIndexerSearch_NoEnabledIndexers(t *testing.T) {
	srv := setupTestServer(
		&MockIndexer{name: "disabled", enabled: false},
	)

	req := srv.makeAuthenticatedRequest("GET", "/api/admin/indexer/search?q=test")
	rr := httptest.NewRecorder()
	srv.router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	var response []indexer.Torrent
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if len(response) != 0 {
		t.Errorf("Expected empty results, got %d", len(response))
	}
}

func TestHandleIndexerSearch_WithResults(t *testing.T) {
	mockResults := []indexer.Torrent{
		{Name: "The Matrix 1999 1080p BluRay x264", Size: "2.5 GB", Seeds: 150, Leeches: 10, Magnet: "magnet:?xt=urn:btih:ABC123", Source: "mock"},
		{Name: "The Matrix 1999 720p", Size: "1.2 GB", Seeds: 50, Leeches: 5, Magnet: "magnet:?xt=urn:btih:DEF456", Source: "mock"},
	}

	srv := setupTestServer(
		&MockIndexer{name: "mock-indexer", enabled: true, results: mockResults},
	)

	req := srv.makeAuthenticatedRequest("GET", "/api/admin/indexer/search?q=matrix")
	rr := httptest.NewRecorder()
	srv.router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	var response []indexer.Torrent
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if len(response) != 2 {
		t.Errorf("Expected 2 results, got %d", len(response))
	}

	if response[0].Name == "" {
		t.Error("Expected non-empty name in response")
	}
	if response[0].Magnet == "" {
		t.Error("Expected non-empty magnet in response")
	}
	if response[0].Source == "" {
		t.Error("Expected non-empty source in response")
	}
}

func TestHandleIndexerSearch_PassesOptions(t *testing.T) {
	var capturedQuery string
	var capturedOpts indexer.SearchOptions

	srv := setupTestServer(
		&MockIndexer{
			name:    "mock",
			enabled: true,
			results: []indexer.Torrent{},
			searchCall: func(_ context.Context, query string, options indexer.SearchOptions) {
				capturedQuery = query
				capturedOpts = options
			},
		},
	)

	req := srv.makeAuthenticatedRequest("GET", "/api/admin/indexer/search?q=test+movie&sortBy=seeds&category=movies&page=3")
	rr := httptest.NewRecorder()
	srv.router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	if capturedQuery != "test movie" {
		t.Errorf("Expected query 'test movie', got '%s'", capturedQuery)
	}
	if capturedOpts.SortBy != "seeds" {
		t.Errorf("Expected sortBy 'seeds', got '%s'", capturedOpts.SortBy)
	}
	if capturedOpts.Category != "movies" {
		t.Errorf("Expected category movies, got '%s'", capturedOpts.Category)
	}
	if capturedOpts.Page != 3 {
		t.Errorf("Expected page 3, got %d", capturedOpts.Page)
	}
}

func TestHandleIndexerSearch_IndexerError(t *testing.T) {
	srv := setupTestServer(
		&MockIndexer{name: "failing-indexer", enabled: true, searchErr: fmt.Errorf("connection timeout")},
		&MockIndexer{name: "working-indexer", enabled: true, results: []indexer.Torrent{
			{Name: "Test Result", Size: "1 GB", Seeds: 100, Magnet: "magnet:?xt=urn:btih:WORK123", Source: "working"},
		}},
	)

	req := srv.makeAuthenticatedRequest("GET", "/api/admin/indexer/search?q=test")
	rr := httptest.NewRecorder()
	srv.router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	var response []indexer.Torrent
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if len(response) != 1 {
		t.Errorf("Expected 1 result from working indexer, got %d", len(response))
	}
}

func TestAPIContract_IndexerListResponse(t *testing.T) {
	srv := setupTestServer(
		&MockIndexer{name: "test-indexer", enabled: true},
	)

	req := srv.makeAuthenticatedRequest("GET", "/api/admin/indexer/list")
	rr := httptest.NewRecorder()
	srv.router.ServeHTTP(rr, req)

	var response []map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatalf("Response is not valid JSON array: %v", err)
	}

	if len(response) == 0 {
		t.Fatal("Expected at least one indexer")
	}

	item := response[0]

	if _, ok := item["name"]; !ok {
		t.Error("Response missing 'name' field")
	}
	if _, ok := item["enabled"]; !ok {
		t.Error("Response missing 'enabled' field")
	}
}

func TestAPIContract_SearchResponse(t *testing.T) {
	mockResults := []indexer.Torrent{
		{Name: "Test", Size: "1 GB", Seeds: 100, Leeches: 10, Magnet: "magnet:?xt=urn:btih:TEST", Source: "mock"},
	}

	srv := setupTestServer(
		&MockIndexer{name: "mock", enabled: true, results: mockResults},
	)

	req := srv.makeAuthenticatedRequest("GET", "/api/admin/indexer/search?q=test")
	rr := httptest.NewRecorder()
	srv.router.ServeHTTP(rr, req)

	var response []map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatalf("Response is not valid JSON array: %v", err)
	}

	if len(response) == 0 {
		t.Fatal("Expected at least one result")
	}

	item := response[0]

	requiredFields := []string{"name", "size", "seeds", "leeches", "magnet", "source"}
	for _, field := range requiredFields {
		if _, ok := item[field]; !ok {
			t.Errorf("Response missing required field '%s'", field)
		}
	}
}
