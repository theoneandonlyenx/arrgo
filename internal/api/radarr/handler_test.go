package radarr

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/tags"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"

	"github.com/go-chi/chi/v5"
)

func newTestDB(t *testing.T) *database.DB {
	t.Helper()
	cfg := config.DatabaseConfig{Path: ":memory:"}
	db, err := database.New(cfg)
	if err != nil {
		t.Fatalf("Failed to create database: %v", err)
	}
	return db
}

func setupPublicTestAPI(t *testing.T, dl ...downloader.Client) (*Handler, *movies.Service, *database.DB) {
	db := newTestDB(t)

	cfg := &config.Config{
		Media: config.MediaConfig{
			MoviesPath: "/media/movies",
			ShowsPath:  "/media/tv",
		},
	}

	var d downloader.Client
	if len(dl) > 0 {
		d = dl[0]
	}
	qualitySvc := quality.NewService(quality.NewRepository(db))
	movieSvc := movies.NewService(db, cfg, d, nil, qualitySvc, nil, nil, nil)

	publicCfg := &Config{
		APIKey:     "test-api-key",
		MoviesPath: cfg.Media.MoviesPath,
	}

	api := New(publicCfg, movieSvc, qualitySvc)
	return api, movieSvc, db
}

func setupPublicRouter(api *Handler) *chi.Mux {
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("X-Api-Key") == "" {
				req.Header.Set("X-Api-Key", api.config.APIKey)
			}
			req.URL.Path = arrcommon.CanonicalPath(req.URL.Path)
			next.ServeHTTP(w, req)
		})
	})
	api.RegisterRoutes(r)
	return r
}

type noopMovieSearch struct{}

func (noopMovieSearch) Search(context.Context, int64, fulfillment.SearchTrigger, fulfillment.Actor, string) (*fulfillment.SearchResult, error) {
	return &fulfillment.SearchResult{}, nil
}

func setupLinkedMovieAPI(t *testing.T, dl downloader.Client) (*Handler, *movies.Service, *database.DB, *fulfillment.Repository) {
	t.Helper()
	db := newTestDB(t)
	cfg := &config.Config{Media: config.MediaConfig{MoviesPath: "/media/movies", ShowsPath: "/media/tv"}}
	qualitySvc := quality.NewService(quality.NewRepository(db))
	movieSvc := movies.NewService(db, cfg, dl, nil, qualitySvc, nil, nil, nil)
	fulfillRepo := fulfillment.NewRepository(db.DB)
	clock := fulfillment.RealClock{}
	engine := fulfillment.NewEngine(fulfillRepo, clock, nil)
	scheduler := fulfillment.NewScheduler(fulfillRepo, clock)
	if err := movieSvc.ConfigureFulfillment(engine, scheduler, noopMovieSearch{}, clock); err != nil {
		t.Fatalf("configure fulfillment: %v", err)
	}
	api := New(&Config{APIKey: "test-api-key", MoviesPath: cfg.Media.MoviesPath}, movieSvc, qualitySvc)
	return api, movieSvc, db, fulfillRepo
}

// seedRadarrCanonicalImport commits an import for a linked movie and syncs has_file via ImportPostCommitted.
func seedRadarrCanonicalImport(t *testing.T, svc *movies.Service, fulfillRepo *fulfillment.Repository, movie *movies.Movie, now time.Time) {
	t.Helper()
	intent, err := fulfillRepo.GetIntent(movie.FulfillmentIntentID)
	if err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, AttemptNumber: 50, State: fulfillment.AttemptImported, Reason: fulfillment.ReasonAttemptImportCompleted, PolicyVersion: 1}
	if err := fulfillRepo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(movie.RootFolderPath, movie.FolderName(), "movie.mkv")
	plan := &fulfillment.ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: "/downloads/movie.mkv", DestinationPath: destination, StagingPath: destination + ".partial", RequestedMode: fulfillment.ImportModeCopy, EffectiveMode: fulfillment.ImportModeCopy, SizeBytes: 100, State: "committed", CreatedAt: now, UpdatedAt: now}
	if err := fulfillRepo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	file := &fulfillment.ImportedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID, ImportPlanID: plan.ID, SourcePath: plan.SourcePath, Path: plan.DestinationPath, SizeBytes: 100, Mode: fulfillment.ImportModeCopy, ImportedAt: now}
	if err := fulfillRepo.CreateImportedMediaFile(file); err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportPostCommitted(context.Background(), file); err != nil {
		t.Fatal(err)
	}
}

func TestRadarrMovieAvailabilityDerivedFromCanonicalImportForLinked(t *testing.T) {
	api, movieSvc, db, fulfillRepo := setupLinkedMovieAPI(t, emptyQueueDownloader{})
	defer db.Close()
	router := setupPublicRouter(api)
	movieRepo := movies.NewRepository(db)
	now := time.Now().UTC()

	// Linked movie with a committed canonical import: available. IsAvailable
	// stays false (no TMDb wiring), so availability must come from the import.
	canonical := &movies.Movie{TmdbID: 9001, Title: "Canonical Movie", Year: 2026, Monitored: true, QualityProfileID: 1, RootFolderPath: "/media/movies"}
	if err := movieSvc.Add(canonical, false); err != nil {
		t.Fatal(err)
	}
	seedRadarrCanonicalImport(t, movieSvc, fulfillRepo, canonical, now)

	// Linked movie with has_file set but no committed import: must not read as available anywhere.
	stale := &movies.Movie{TmdbID: 9002, Title: "Stale Movie", Year: 2026, Monitored: true, QualityProfileID: 1, RootFolderPath: "/media/movies"}
	if err := movieSvc.Add(stale, false); err != nil {
		t.Fatal(err)
	}
	stale.HasFile = true
	if err := movieRepo.Update(stale); err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequest("GET", "/movie", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", rr.Code)
	}
	var out []RadarrMovie
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	byID := make(map[int]RadarrMovie, len(out))
	for _, m := range out {
		byID[m.ID] = m
	}

	got := byID[canonical.ID]
	if got.FulfillmentIntentID == 0 {
		t.Fatal("canonical movie is not linked to fulfillment")
	}
	if !got.HasFile || got.MovieFile == nil || got.MovieFileID == 0 || got.SizeOnDisk == 0 {
		t.Fatalf("canonical movie = hasFile %t file %#v size %d, want true with committed import", got.HasFile, got.MovieFile, got.SizeOnDisk)
	}
	if got.Status != "released" {
		t.Errorf("canonical movie status = %q, want released (availability from canonical import)", got.Status)
	}

	got = byID[stale.ID]
	if got.HasFile || got.MovieFile != nil {
		t.Fatalf("stale movie = hasFile %t file %#v, want false without canonical import", got.HasFile, got.MovieFile)
	}
	if got.Status != "unreleased" {
		t.Errorf("stale movie status = %q, want unreleased (stale has_file must not establish availability)", got.Status)
	}
}

func TestPublicAPI_SystemStatus(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()

	router := setupPublicRouter(api)

	req, _ := http.NewRequest("GET", "/system/status", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	var status arrcommon.SystemStatus
	if err := json.Unmarshal(rr.Body.Bytes(), &status); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if status.AppName != "Radarr" || status.InstanceName != "ArrGo" || !strings.HasPrefix(status.Version, "5.") {
		t.Errorf("status = %+v, want Radarr 5.x named ArrGo", status)
	}
}

func TestSeerrFlowFixture(t *testing.T) {
	api, _, db := setupPublicTestAPI(t, emptyQueueDownloader{})
	defer db.Close()

	data, err := os.ReadFile("testdata/v1/seerr-flow.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Version  int `json:"version"`
		Requests []struct {
			Method       string          `json:"method"`
			Path         string          `json:"path"`
			Status       int             `json:"status"`
			RequestBody  json.RawMessage `json:"requestBody"`
			ResponseBody json.RawMessage `json:"responseBody"`
			ResponseText string          `json:"responseText"`
		} `json:"requests"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Version != 1 || len(fixture.Requests) == 0 {
		t.Fatalf("invalid versioned Seerr fixture: %#v", fixture)
	}

	router := setupPublicRouter(api)
	movieID := ""
	for _, flow := range fixture.Requests {
		path := strings.ReplaceAll(flow.Path, "{movieId}", movieID)
		req, err := http.NewRequest(flow.Method, path, bytes.NewReader(flow.RequestBody))
		if err != nil {
			t.Fatal(err)
		}
		if len(flow.RequestBody) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}

		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		if rr.Code != flow.Status {
			t.Errorf("%s %s: expected status %d, got %d: %s", flow.Method, path, flow.Status, rr.Code, rr.Body.String())
			continue
		}
		if flow.ResponseText != "" && rr.Body.String() != flow.ResponseText {
			t.Errorf("%s %s: expected response %q, got %q", flow.Method, path, flow.ResponseText, rr.Body.String())
		}
		if len(flow.ResponseBody) == 0 {
			continue
		}

		var expected, actual any
		if err := json.Unmarshal(flow.ResponseBody, &expected); err != nil {
			t.Fatalf("%s %s: invalid expected response: %v", flow.Method, path, err)
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &actual); err != nil {
			t.Fatalf("%s %s: invalid response: %v", flow.Method, path, err)
		}
		if !jsonContains(actual, expected) {
			t.Errorf("%s %s: response %s does not contain fixture assertion %s", flow.Method, path, rr.Body.String(), flow.ResponseBody)
		}
		if flow.Method == http.MethodPost && flow.Path == "/movie" {
			response := actual.(map[string]any)
			movieID = strconv.Itoa(int(response["id"].(float64)))
		}
	}
}

func jsonContains(actual, expected any) bool {
	switch want := expected.(type) {
	case map[string]any:
		got, ok := actual.(map[string]any)
		if !ok {
			return false
		}
		for key, wantValue := range want {
			gotValue, ok := got[key]
			if !ok || !jsonContains(gotValue, wantValue) {
				return false
			}
		}
		return true
	case []any:
		got, ok := actual.([]any)
		if !ok || len(got) < len(want) {
			return false
		}
		for index := range want {
			if !jsonContains(got[index], want[index]) {
				return false
			}
		}
		return true
	default:
		return actual == expected
	}
}

func TestPublicAPI_QualityProfiles(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()

	router := setupPublicRouter(api)

	req, _ := http.NewRequest("GET", "/qualityProfile", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	var profiles []QualityProfile
	if err := json.Unmarshal(rr.Body.Bytes(), &profiles); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if len(profiles) == 0 {
		t.Error("Expected at least one quality profile")
	}

	foundAny := false
	for _, p := range profiles {
		if p.Name == "Any" {
			foundAny = true
		}
	}
	if !foundAny {
		t.Error("Expected 'Any' quality profile")
	}
}

func TestPublicAPI_RootFolders(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()

	router := setupPublicRouter(api)

	req, _ := http.NewRequest("GET", "/rootFolder", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	var folders []RootFolder
	if err := json.Unmarshal(rr.Body.Bytes(), &folders); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if len(folders) == 0 {
		t.Error("Expected at least one root folder")
	}

	if folders[0].Path != "/media/movies" {
		t.Errorf("Expected path '/media/movies', got '%s'", folders[0].Path)
	}
}

func TestPublicAPI_Compatibility(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()

	router := setupPublicRouter(api)

	req, _ := http.NewRequest("GET", "/qualityprofile", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200 for /qualityprofile, got %d", rr.Code)
	}

	req, _ = http.NewRequest("GET", "/rootfolder", nil)
	rr = httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200 for /rootfolder, got %d", rr.Code)
	}
}

func TestPublicAPI_ListMovies_Empty(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()

	router := setupPublicRouter(api)

	req, _ := http.NewRequest("GET", "/movie", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	var movieList []RadarrMovie
	if err := json.Unmarshal(rr.Body.Bytes(), &movieList); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if len(movieList) != 0 {
		t.Errorf("Expected empty list, got %d movies", len(movieList))
	}
}

func TestPublicAPI_Tags(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()

	router := setupPublicRouter(api)

	req, _ := http.NewRequest("GET", "/tag", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	var tags []Tag
	if err := json.Unmarshal(rr.Body.Bytes(), &tags); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if tags == nil {
		t.Error("Expected tags to be an empty array, not nil")
	}
}

func TestPublicAPI_Tags_POST(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()
	api.SetServices(arrcommon.Services{Tags: tags.NewStore(db.DB)})

	router := setupPublicRouter(api)

	tagReq := Tag{Label: "Test Tag"}
	body, _ := json.Marshal(tagReq)
	req, _ := http.NewRequest("POST", "/tag", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusCreated {
		t.Errorf("Expected status 201, got %d", rr.Code)
	}

	var tag Tag
	if err := json.Unmarshal(rr.Body.Bytes(), &tag); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if tag.Label != "Test Tag" {
		t.Errorf("Expected label 'Test Tag', got '%s'", tag.Label)
	}
}

type emptyQueueDownloader struct{}

func (emptyQueueDownloader) Name() string { return "mock" }

func (emptyQueueDownloader) Capabilities() downloader.Capabilities {
	var c downloader.Capabilities
	c.Add(downloader.CapabilityAdd, downloader.CapabilityInspect, downloader.CapabilityList, downloader.CapabilityGetFiles, downloader.CapabilityRemove)
	return c
}

func (emptyQueueDownloader) Probe(ctx context.Context) error { return nil }

func (emptyQueueDownloader) Add(ctx context.Context, magnet string, opts downloader.AddOptions) error {
	return nil
}
func (emptyQueueDownloader) Inspect(ctx context.Context, hash string) (*downloader.Torrent, error) {
	return nil, nil
}
func (emptyQueueDownloader) List(ctx context.Context, filter downloader.ListFilter) ([]downloader.Torrent, error) {
	return []downloader.Torrent{}, nil
}
func (emptyQueueDownloader) GetFiles(ctx context.Context, hash string) ([]downloader.FileInfo, error) {
	return nil, nil
}
func (emptyQueueDownloader) Remove(ctx context.Context, hash string, opts downloader.RemoveOptions) error {
	return nil
}
func (emptyQueueDownloader) Pause(ctx context.Context, hashes ...string) error { return nil }
func (emptyQueueDownloader) Resume(ctx context.Context, hashes ...string) error {
	return nil
}
func (emptyQueueDownloader) Recheck(ctx context.Context, hashes ...string) error { return nil }
func (emptyQueueDownloader) Reannounce(ctx context.Context, hashes ...string) error {
	return nil
}
func (emptyQueueDownloader) SetQueuePriority(ctx context.Context, hash string, p downloader.QueuePriority) error {
	return nil
}
func (emptyQueueDownloader) SetFilePriority(ctx context.Context, hash string, indices []int, p downloader.FilePriority) error {
	return nil
}
func (emptyQueueDownloader) Trackers(ctx context.Context, hash string) ([]downloader.TrackerStatus, error) {
	return nil, nil
}

func TestPublicAPI_Queue(t *testing.T) {
	// Without a downloader the queue truth is unavailable: the endpoint must
	// surface the error instead of fabricating an empty queue.
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()

	router := setupPublicRouter(api)

	req, _ := http.NewRequest("GET", "/queue", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusInternalServerError {
		t.Errorf("Expected 500 without a downloader, got %d", rr.Code)
	}
}

func TestPublicAPI_Queue_EmptyWithDownloader(t *testing.T) {
	api, _, db := setupPublicTestAPI(t, emptyQueueDownloader{})
	defer db.Close()

	router := setupPublicRouter(api)

	req, _ := http.NewRequest("GET", "/queue", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	var resp QueueResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if resp.Records == nil {
		t.Error("Expected records to be an empty array, not nil")
	}
}

func TestPublicAPI_QueueBoundsPagination(t *testing.T) {
	api, _, db := setupPublicTestAPI(t, emptyQueueDownloader{})
	defer db.Close()

	router := setupPublicRouter(api)
	req, _ := http.NewRequest("GET", "/queue?page=9223372036854775807&pageSize=9223372036854775807", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("Expected status 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var response QueueResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Page != 1_000_000 || response.PageSize != 1_000 {
		t.Fatalf("expected bounded pagination 1000000/1000, got %d/%d", response.Page, response.PageSize)
	}
}

func TestPublicAPI_AddMovie(t *testing.T) {
	api, movieSvc, db := setupPublicTestAPI(t)
	defer db.Close()

	router := setupPublicRouter(api)

	reqBody := AddMovieRequest{
		Title:            "The Matrix",
		TmdbID:           603,
		Year:             1999,
		QualityProfileID: 1,
		RootFolderPath:   "/media/movies",
		Monitored:        true,
	}

	body, _ := json.Marshal(reqBody)
	req, _ := http.NewRequest("POST", "/movie", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusCreated {
		t.Errorf("Expected status 201, got %d: %s", rr.Code, rr.Body.String())
	}

	var movie RadarrMovie
	if err := json.Unmarshal(rr.Body.Bytes(), &movie); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if movie.Title != "The Matrix" {
		t.Errorf("Expected title 'The Matrix', got '%s'", movie.Title)
	}
	if movie.TmdbID != 603 {
		t.Errorf("Expected TMDb ID 603, got %d", movie.TmdbID)
	}
	if movie.ID == 0 {
		t.Error("Expected movie ID to be set")
	}

	found, _ := movieSvc.GetByTmdbID(603)
	if found == nil {
		t.Error("Expected movie to be saved")
	}
}

func TestPublicAPI_AddMovie_CleansRootFolderPath(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()

	request := AddMovieRequest{Title: "The Matrix", TmdbID: 603, Year: 1999, QualityProfileID: 1, RootFolderPath: "/media/movies/"}
	body, _ := json.Marshal(request)
	rr := httptest.NewRecorder()
	setupPublicRouter(api).ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/movie", bytes.NewReader(body)))
	if rr.Code != http.StatusCreated {
		t.Fatalf("Expected clean-equivalent root folder to be accepted, got %d: %s", rr.Code, rr.Body.String())
	}
	var movie RadarrMovie
	if err := json.Unmarshal(rr.Body.Bytes(), &movie); err != nil {
		t.Fatal(err)
	}
	if movie.RootFolderPath != "/media/movies" {
		t.Fatalf("expected canonical root folder, got %q", movie.RootFolderPath)
	}
}

func TestPublicAPI_AddMovie_Duplicate(t *testing.T) {
	api, movieSvc, db := setupPublicTestAPI(t)
	defer db.Close()

	router := setupPublicRouter(api)

	movieSvc.Add(&movies.Movie{
		TmdbID:           603,
		Title:            "The Matrix",
		Year:             1999,
		QualityProfileID: 1,
	}, false)

	reqBody := AddMovieRequest{
		Title:            "The Matrix",
		TmdbID:           603,
		Year:             1999,
		QualityProfileID: 1,
		RootFolderPath:   "/media/movies",
	}

	body, _ := json.Marshal(reqBody)
	req, _ := http.NewRequest("POST", "/movie", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200 for duplicate, got %d", rr.Code)
	}
}

func TestPublicAPI_GetMovie(t *testing.T) {
	api, movieSvc, db := setupPublicTestAPI(t)
	defer db.Close()

	router := setupPublicRouter(api)

	movie := &movies.Movie{
		TmdbID:           550,
		Title:            "Fight Club",
		Year:             1999,
		QualityProfileID: 1,
	}
	movieSvc.Add(movie, false)

	req, _ := http.NewRequest("GET", "/movie/"+itoa(movie.ID), nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	var fetched RadarrMovie
	if err := json.Unmarshal(rr.Body.Bytes(), &fetched); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if fetched.Title != "Fight Club" {
		t.Errorf("Expected title 'Fight Club', got '%s'", fetched.Title)
	}
}

func TestPublicAPI_GetMovie_NotFound(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()

	router := setupPublicRouter(api)

	req, _ := http.NewRequest("GET", "/movie/99999", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Errorf("Expected status 404, got %d", rr.Code)
	}
}

func TestPublicAPI_DeleteMovie(t *testing.T) {
	api, movieSvc, db := setupPublicTestAPI(t)
	defer db.Close()

	router := setupPublicRouter(api)

	movie := &movies.Movie{
		TmdbID:           157336,
		Title:            "Interstellar",
		Year:             2014,
		QualityProfileID: 1,
	}
	movieSvc.Add(movie, false)

	req, _ := http.NewRequest("DELETE", "/movie/"+itoa(movie.ID), nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusConflict {
		t.Errorf("Expected status 409 without lifecycle, got %d", rr.Code)
	}

	// External callers cannot select local data effects without an ArrGo preview.
	found, _ := movieSvc.Get(movie.ID)
	if found == nil {
		t.Error("external delete unexpectedly removed movie")
	}
}

func TestPublicAPI_Command_MoviesSearch(t *testing.T) {
	api, movieSvc, db := setupPublicTestAPI(t)
	defer db.Close()

	router := setupPublicRouter(api)

	movie := &movies.Movie{
		TmdbID:           27205,
		Title:            "Inception",
		Year:             2010,
		QualityProfileID: 1,
	}
	movieSvc.Add(movie, false)

	cmdReq := CommandRequest{
		Name:     "MoviesSearch",
		MovieIDs: []int{movie.ID},
	}

	body, _ := json.Marshal(cmdReq)
	req, _ := http.NewRequest("POST", "/command", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusServiceUnavailable {
		t.Errorf("Expected status 503 without configured search, got %d", rr.Code)
	}
}

func TestPublicAPI_Command_ValidatesAllMovieIDsBeforeSearch(t *testing.T) {
	api, movieSvc, db := setupPublicTestAPI(t)
	defer db.Close()

	movie := &movies.Movie{TmdbID: 27205, Title: "Inception", Year: 2010, QualityProfileID: 1}
	if err := movieSvc.Add(movie, false); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(CommandRequest{Name: "MoviesSearch", MovieIDs: []int{movie.ID, 99999}})
	rr := httptest.NewRecorder()
	setupPublicRouter(api).ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/command", bytes.NewReader(body)))

	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected invalid command target to reject before dispatch, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestPublicAPI_APIKeyMiddleware(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	cfg := &config.Config{
		Media: config.MediaConfig{
			MoviesPath: "/media/movies",
		},
	}

	movieSvc := movies.NewService(db, cfg, nil, nil, nil, nil, nil, nil)

	publicCfg := &Config{
		APIKey:     "secret-api-key",
		MoviesPath: cfg.Media.MoviesPath,
	}

	api := New(publicCfg, movieSvc, nil)
	router := chi.NewRouter()
	api.RegisterRoutes(router)

	t.Run("No API key", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/system/status", nil)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)

		if rr.Code != http.StatusUnauthorized {
			t.Errorf("Expected status 401, got %d", rr.Code)
		}
	})

	t.Run("Wrong API key", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/system/status", nil)
		req.Header.Set("X-Api-Key", "wrong-key")
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)

		if rr.Code != http.StatusUnauthorized {
			t.Errorf("Expected status 401, got %d", rr.Code)
		}
	})

	t.Run("Correct API key in header", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/system/status", nil)
		req.Header.Set("X-Api-Key", "secret-api-key")
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Errorf("Expected status 200, got %d", rr.Code)
		}
	})

	t.Run("Correct API key in query param", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/system/status?apikey=secret-api-key", nil)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Errorf("Expected status 200, got %d", rr.Code)
		}
	})
}

func itoa(i int) string {
	return strconv.Itoa(i)
}

func TestPublicAPI_LookupNoResultsIsEmptyArray(t *testing.T) {
	tmdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer tmdbSrv.Close()
	tc := tmdb.NewClient("k")
	tc.SetBaseURL(tmdbSrv.URL)
	db := newTestDB(t)
	defer db.Close()
	cfg := &config.Config{Media: config.MediaConfig{MoviesPath: "/media/movies"}}
	movieSvc := movies.NewService(db, cfg, nil, tc, nil, nil, nil, nil)
	router := setupPublicRouter(New(&Config{APIKey: "test-api-key", MoviesPath: "/media/movies"}, movieSvc, nil))
	req, _ := http.NewRequest("GET", "/movie/lookup?term=nothing", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) != "[]" {
		t.Fatalf("status=%d body=%q, want 200 []", rr.Code, rr.Body.String())
	}
}

type upperHashDownloader struct{ emptyQueueDownloader }

func (upperHashDownloader) List(ctx context.Context, filter downloader.ListFilter) ([]downloader.Torrent, error) {
	return []downloader.Torrent{{Hash: "ABCDEF0123", Name: "movie", Size: 100, Progress: 0.5}}, nil
}

func TestPublicAPI_QueueMatchesMixedCaseHash(t *testing.T) {
	api, movieSvc, db, fulfillRepo := setupLinkedMovieAPI(t, upperHashDownloader{})
	defer db.Close()
	router := setupPublicRouter(api)
	m := &movies.Movie{TmdbID: 9003, Title: "Has File", Year: 2026, Monitored: true, QualityProfileID: 1, RootFolderPath: "/media/movies"}
	if err := movieSvc.Add(m, false); err != nil {
		t.Fatal(err)
	}
	seedRadarrCanonicalImport(t, movieSvc, fulfillRepo, m, time.Now().UTC())
	if err := fulfillRepo.CreateAttempt(&fulfillment.DownloadAttempt{IntentID: m.FulfillmentIntentID, AttemptNumber: 51, State: fulfillment.AttemptActive, Reason: fulfillment.ReasonAttemptImportCompleted, PolicyVersion: 1, DownloaderHash: "abcdef0123"}); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", "/queue", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	var resp QueueResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("%v: %s", err, rr.Body.String())
	}
	if len(resp.Records) != 0 {
		t.Fatalf("records=%d, want 0: movie already has a file so its torrent is hidden", len(resp.Records))
	}
}
