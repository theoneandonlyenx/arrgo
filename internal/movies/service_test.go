package movies

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

type MockDownloader struct {
	AddedMagnets []struct {
		Magnet   string
		SavePath string
		Category string
	}
	Torrents  []downloader.Torrent
	Deletions []struct {
		Hash        string
		DeleteFiles bool
	}
	AddError error
	ListErr  error
	FilesErr error
	PauseErr error
	Files    map[string][]downloader.FileInfo
}

func (m *MockDownloader) Name() string { return "mock" }

func (m *MockDownloader) Capabilities() downloader.Capabilities {
	var c downloader.Capabilities
	c.Add(downloader.CapabilityAdd, downloader.CapabilityInspect, downloader.CapabilityList, downloader.CapabilityGetFiles, downloader.CapabilityRemove)
	return c
}

func (m *MockDownloader) Probe(ctx context.Context) error { return m.ListErr }

func (m *MockDownloader) Add(ctx context.Context, magnet string, opts downloader.AddOptions) error {
	m.AddedMagnets = append(m.AddedMagnets, struct {
		Magnet   string
		SavePath string
		Category string
	}{magnet, opts.SavePath, opts.Category})
	return m.AddError
}

func (m *MockDownloader) Inspect(ctx context.Context, hash string) (*downloader.Torrent, error) {
	for i := range m.Torrents {
		if m.Torrents[i].Hash == hash {
			return &m.Torrents[i], nil
		}
	}
	return nil, nil
}

func (m *MockDownloader) List(ctx context.Context, filter downloader.ListFilter) ([]downloader.Torrent, error) {
	return m.Torrents, m.ListErr
}

func (m *MockDownloader) GetFiles(ctx context.Context, hash string) ([]downloader.FileInfo, error) {
	if m.FilesErr != nil {
		return nil, m.FilesErr
	}
	return m.Files[hash], nil
}

func (m *MockDownloader) Remove(ctx context.Context, hash string, opts downloader.RemoveOptions) error {
	m.Deletions = append(m.Deletions, struct {
		Hash        string
		DeleteFiles bool
	}{hash, opts.DeleteFiles})
	return nil
}

// Control ops are not exercised by the movies flow tests.
func (m *MockDownloader) Pause(ctx context.Context, hashes ...string) error { return m.PauseErr }
func (m *MockDownloader) Resume(ctx context.Context, hashes ...string) error {
	return nil
}
func (m *MockDownloader) Recheck(ctx context.Context, hashes ...string) error { return nil }
func (m *MockDownloader) Reannounce(ctx context.Context, hashes ...string) error {
	return nil
}
func (m *MockDownloader) SetQueuePriority(ctx context.Context, hash string, p downloader.QueuePriority) error {
	return nil
}
func (m *MockDownloader) SetFilePriority(ctx context.Context, hash string, indices []int, p downloader.FilePriority) error {
	return nil
}
func (m *MockDownloader) Trackers(ctx context.Context, hash string) ([]downloader.TrackerStatus, error) {
	return nil, nil
}

func TestService_Add(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	cfg := &config.Config{
		Media: config.MediaConfig{
			MoviesPath: "/movies",
		},
	}

	svc := NewService(db, cfg, nil, nil, nil, nil, nil, nil)
	configureLifecycle(t, svc, svc.repo, &lifecycleClock{now: time.Now()})

	movie := &Movie{
		TmdbID:           12345,
		Title:            "Test Movie",
		Year:             2023,
		Overview:         "A test movie",
		Monitored:        true,
		QualityProfileID: 1,
	}

	err := svc.Add(movie, false)
	if err != nil {
		t.Fatalf("Failed to add movie: %v", err)
	}

	if movie.ID == 0 {
		t.Error("Expected movie ID to be set")
	}
	if movie.RootFolderPath != "/movies" {
		t.Errorf("Expected root folder to be set to default, got %s", movie.RootFolderPath)
	}

	duplicateMovie := &Movie{
		TmdbID: 12345,
		Title:  "Duplicate",
	}
	if err = svc.Add(duplicateMovie, false); err != nil {
		t.Fatalf("duplicate add must be idempotent, got %v", err)
	}
	if list, _ := svc.repo.List(); len(list) != 1 || list[0].Title != "Test Movie" {
		t.Errorf("duplicate add changed the library: %+v", list)
	}
}

func TestTimelineJSONUsesLowerCamelCaseFields(t *testing.T) {
	timeline := Timeline{
		Intent:      &fulfillment.Intent{ID: 1},
		Attempts:    []*fulfillment.DownloadAttempt{{ID: 2, IntentID: 1}},
		Imports:     []*fulfillment.ImportedMediaFile{{ID: 3, IntentID: 1}},
		Transitions: []*fulfillment.Transition{{ID: 4, EntityID: 1}},
		Retry:       &fulfillment.RetryState{IntentID: 1},
	}

	body, err := json.Marshal(timeline)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"\"ID\"", "\"IntentID\"", "\"EntityID\""} {
		if strings.Contains(string(body), field) {
			t.Fatalf("timeline JSON contains Go-style field %s: %s", field, body)
		}
	}
	for _, field := range []string{"\"id\"", "\"intentId\"", "\"entityId\""} {
		if !strings.Contains(string(body), field) {
			t.Fatalf("timeline JSON missing %s: %s", field, body)
		}
	}
}

func TestService_List(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	cfg := &config.Config{}
	svc := NewService(db, cfg, nil, nil, nil, nil, nil, nil)
	configureLifecycle(t, svc, svc.repo, &lifecycleClock{now: time.Now()})

	for i := 1; i <= 3; i++ {
		movie := &Movie{
			TmdbID:           i * 100,
			Title:            "Movie " + string(rune('A'+i-1)),
			Year:             2020 + i,
			QualityProfileID: 1,
		}
		svc.Add(movie, false)
	}

	movies, err := svc.List()
	if err != nil {
		t.Fatalf("Failed to list movies: %v", err)
	}

	if len(movies) != 3 {
		t.Errorf("Expected 3 movies, got %d", len(movies))
	}
}

func TestService_Get(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	cfg := &config.Config{}
	svc := NewService(db, cfg, nil, nil, nil, nil, nil, nil)
	configureLifecycle(t, svc, svc.repo, &lifecycleClock{now: time.Now()})

	movie := &Movie{
		TmdbID:           999,
		Title:            "Get Me",
		Year:             2024,
		QualityProfileID: 1,
	}
	svc.Add(movie, false)

	found, err := svc.Get(movie.ID)
	if err != nil {
		t.Fatalf("Failed to get movie: %v", err)
	}
	if found == nil {
		t.Fatal("Expected to find movie")
	}
	if found.Title != "Get Me" {
		t.Errorf("Expected title 'Get Me', got '%s'", found.Title)
	}
}

func TestService_GetByTmdbID(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	cfg := &config.Config{}
	svc := NewService(db, cfg, nil, nil, nil, nil, nil, nil)
	configureLifecycle(t, svc, svc.repo, &lifecycleClock{now: time.Now()})

	movie := &Movie{
		TmdbID:           888,
		Title:            "TMDb Movie",
		Year:             2024,
		QualityProfileID: 1,
	}
	svc.Add(movie, false)

	found, err := svc.GetByTmdbID(888)
	if err != nil {
		t.Fatalf("Failed to get movie by TMDb ID: %v", err)
	}
	if found == nil {
		t.Fatal("Expected to find movie by TMDb ID")
	}
	if found.ID != movie.ID {
		t.Errorf("Expected ID %d, got %d", movie.ID, found.ID)
	}
}

func TestGetQueueExcludesSupersededAttempts(t *testing.T) {
	db := newTestDB(t)
	dl := &MockDownloader{}
	svc := NewService(db, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, dl, nil, nil, nil, nil, nil)
	movieRepo := NewRepository(db)
	fulfillRepo := fulfillment.NewRepository(db.DB)
	engine := fulfillment.NewEngine(fulfillRepo, fulfillment.RealClock{}, nil)
	scheduler := fulfillment.NewScheduler(fulfillRepo, fulfillment.RealClock{})
	searchService, _ := fulfillment.NewSearchService(fulfillRepo, engine, nil, nil, fulfillment.RealClock{}, fulfillment.DefaultSourceReliabilityPolicy())
	if err := svc.ConfigureFulfillment(engine, scheduler, searchService, fulfillment.RealClock{}); err != nil {
		t.Fatal(err)
	}

	intent, _, err := engine.CreateIntent(fulfillment.CreateIntentCommand{
		MediaType:      fulfillment.MediaTypeMovie,
		ExternalKey:    "tmdb:queue-test",
		Title:          "Queue Movie",
		Year:           2026,
		Monitored:      true,
		RootFolderPath: "/movies",
		Actor:          fulfillment.ActorSystem,
		IdempotencyKey: "queue-intent",
	})
	if err != nil {
		t.Fatal(err)
	}

	movie := &Movie{
		TmdbID:              999123,
		Title:               "Queue Movie",
		Year:                2026,
		Monitored:           true,
		FulfillmentIntentID: intent.ID,
		RootFolderPath:      "/movies",
	}
	if err := movieRepo.Create(movie); err != nil {
		t.Fatal(err)
	}

	attempt1 := &fulfillment.DownloadAttempt{
		IntentID:       movie.FulfillmentIntentID,
		AttemptNumber:  1,
		InfoHash:       "hash-superseded",
		DownloaderHash: "hash-superseded",
		State:          fulfillment.AttemptSuperseded,
		Reason:         fulfillment.ReasonAttemptSuperseded,
		PolicyVersion:  1,
	}
	if err := fulfillRepo.CreateAttempt(attempt1); err != nil {
		t.Fatal(err)
	}

	attempt2 := &fulfillment.DownloadAttempt{
		IntentID:       movie.FulfillmentIntentID,
		AttemptNumber:  2,
		InfoHash:       "hash-active",
		DownloaderHash: "hash-active",
		State:          fulfillment.AttemptActive,
		Reason:         fulfillment.ReasonAttemptObservedActive,
		PolicyVersion:  1,
	}
	if err := fulfillRepo.CreateAttempt(attempt2); err != nil {
		t.Fatal(err)
	}

	dl.Torrents = []downloader.Torrent{
		{Hash: "hash-superseded", Name: "Queue Movie Old", State: downloader.StatePaused, Progress: 0.1},
		{Hash: "hash-active", Name: "Queue Movie New", State: downloader.StateDownloading, Progress: 0.5},
	}

	torrents, hashToMovieID, err := svc.GetQueue()
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := hashToMovieID["hash-superseded"]; ok {
		t.Errorf("expected superseded attempt to be excluded from hashToMovieID")
	}
	if _, ok := hashToMovieID["hash-active"]; !ok {
		t.Errorf("expected active attempt to be included in hashToMovieID")
	}
	if len(torrents) != 1 || torrents[0].Hash != "hash-active" {
		t.Errorf("expected only active torrent in queue, got %+v", torrents)
	}
}
