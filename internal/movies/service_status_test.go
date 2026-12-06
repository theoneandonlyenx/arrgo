package movies

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
)

type recordingNotifier struct {
	imports int
	grabs   int
}

func (r *recordingNotifier) Notify(eventType notifications.EventType, subject, message string, payload *notifications.NotificationPayload) {
	switch eventType {
	case notifications.EventTypeImport:
		r.imports++
	case notifications.EventTypeGrab:
		r.grabs++
	}
}

// newFileTestDB returns a file-backed database for restart scenarios.
func newFileTestDB(t *testing.T) (*database.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := database.New(config.DatabaseConfig{Path: path})
	if err != nil {
		t.Fatalf("Failed to create database: %v", err)
	}
	return db, path
}

func newStatusService(t *testing.T, dl *MockDownloader) (*Service, *recordingNotifier) {
	t.Helper()
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	cfg := &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}
	notifier := &recordingNotifier{}
	svc := NewService(db, cfg, dl, nil, nil, nil, notifier, nil)
	configureLifecycle(t, svc, svc.repo, &lifecycleClock{now: time.Now()})
	return svc, notifier
}

// addMovieWithDownload adds a monitored movie and seeds an attempt for hash, the single download linkage.
func addMovieWithDownload(t *testing.T, svc *Service, tmdbID int, hash string) *Movie {
	t.Helper()
	movie := &Movie{
		TmdbID:    tmdbID,
		Title:     "Download Movie",
		Year:      2020,
		Monitored: true,
	}
	if err := svc.Add(movie, false); err != nil {
		t.Fatalf("Add failed: %v", err)
	}
	if hash != "" {
		seedAttempt(t, svc, movie.ID, hash)
	}
	return movie
}

// seedAttempt creates and queues a fulfillment attempt for a movie without
// touching a downloader, for scenarios that exercise status projection only.
func seedAttempt(t *testing.T, svc *Service, movieID int, hash string) {
	t.Helper()
	movie, err := svc.repo.Get(movieID)
	if err != nil || movie == nil {
		t.Fatalf("failed to get movie %d: %v", movieID, err)
	}
	if svc.lifecycle == nil || svc.lifecycle.engine == nil || movie.FulfillmentIntentID == 0 {
		t.Fatalf("movie %d has no fulfillment wiring", movieID)
	}
	intent, err := svc.lifecycle.fulfillmentRepo.GetIntent(movie.FulfillmentIntentID)
	if err != nil {
		t.Fatalf("get intent: %v", err)
	}
	if intent.State == fulfillment.IntentWanted {
		if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
			EntityID: movie.FulfillmentIntentID, To: fulfillment.IntentSearching.State(),
			Reason: fulfillment.ReasonSearchTriggered, Actor: fulfillment.ActorSystem,
			IdempotencyKey: fmt.Sprintf("test:search:%d", movieID),
		}); err != nil {
			t.Fatalf("open search state: %v", err)
		}
	}
	attempt, err := svc.lifecycle.engine.CreateAttempt(fulfillment.CreateAttemptCommand{
		IntentID: movie.FulfillmentIntentID, InfoHash: hash, SavePath: "/movies",
		IntentReason: fulfillment.ReasonCandidateSelected, Actor: fulfillment.ActorSystem,
		IdempotencyKey: fmt.Sprintf("test:attempt:%d:%s", movieID, hash),
	})
	if err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	if _, err := svc.lifecycle.engine.QueueControllerSuccessor(attempt.ID, hash); err != nil {
		t.Fatalf("queue attempt: %v", err)
	}
}

// seedCanonicalImport commits a canonical imported_media row for a linked
// movie exactly as the fulfillment importer would, then syncs the has_file
// column through ImportPostCommitted.
func seedCanonicalImport(t *testing.T, svc *Service, movieID int) {
	t.Helper()
	movie, err := svc.repo.Get(movieID)
	if err != nil || movie == nil || movie.FulfillmentIntentID == 0 {
		t.Fatalf("movie %d has no fulfillment intent", movieID)
	}
	fRepo := fulfillment.NewRepository(svc.repo.db.DB)
	intent, err := fRepo.GetIntent(movie.FulfillmentIntentID)
	if err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, AttemptNumber: 50, State: fulfillment.AttemptImported, Reason: fulfillment.ReasonAttemptImportCompleted, PolicyVersion: 1}
	if err := fRepo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	destination := filepath.Join(movie.RootFolderPath, movie.FolderName(), "movie.mkv")
	plan := &fulfillment.ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: "/downloads/movie.mkv", DestinationPath: destination, StagingPath: destination + ".partial", RequestedMode: fulfillment.ImportModeCopy, EffectiveMode: fulfillment.ImportModeCopy, SizeBytes: 100, State: "committed", CreatedAt: now, UpdatedAt: now}
	if err := fRepo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	file := &fulfillment.ImportedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID, ImportPlanID: plan.ID, SourcePath: plan.SourcePath, Path: plan.DestinationPath, SizeBytes: 100, Mode: fulfillment.ImportModeCopy, ImportedAt: now}
	if err := fRepo.CreateImportedMediaFile(file); err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportPostCommitted(context.Background(), file); err != nil {
		t.Fatal(err)
	}
}

func TestSyncQueue_TorrentGone_NoFalseSuccess(t *testing.T) {
	dl := &MockDownloader{}
	svc, notifier := newStatusService(t, dl)
	addMovieWithDownload(t, svc, 1001, "hashgone")

	if err := svc.SyncQueue(); err != nil {
		t.Fatalf("SyncQueue failed: %v", err)
	}

	m, err := svc.Get(1)
	if err != nil || m == nil {
		t.Fatalf("failed to reload movie: %v", err)
	}
	if m.HasFile {
		t.Fatal("HasFile must stay false when the torrent is gone")
	}
	if m.Status != StatusDownloadMissingMonitored {
		t.Errorf("status = %q, want %q", m.Status, StatusDownloadMissingMonitored)
	}
	if notifier.imports != 0 {
		t.Errorf("import notifications fired: %d, want 0", notifier.imports)
	}
}

func TestSyncQueue_EmptyList_NoFalseSuccess(t *testing.T) {
	dl := &MockDownloader{Torrents: []downloader.Torrent{}}
	svc, notifier := newStatusService(t, dl)
	addMovieWithDownload(t, svc, 1002, "hashempty")

	if err := svc.SyncQueue(); err != nil {
		t.Fatalf("SyncQueue failed: %v", err)
	}

	m, err := svc.Get(1)
	if err != nil {
		t.Fatalf("failed to get movie: %v", err)
	}
	if m.HasFile {
		t.Fatal("HasFile must stay false with an empty qBittorrent list")
	}
	if m.Status != StatusDownloadMissingMonitored {
		t.Errorf("status = %q, want %q", m.Status, StatusDownloadMissingMonitored)
	}
	if notifier.imports != 0 {
		t.Errorf("import notifications fired: %d, want 0", notifier.imports)
	}
}

func TestSyncQueue_DownloaderUnavailable_StatusUnknown(t *testing.T) {
	dl := &MockDownloader{ListErr: errors.New("connection refused")}
	svc, notifier := newStatusService(t, dl)
	addMovieWithDownload(t, svc, 1003, "hashdown")

	err := svc.SyncQueue()
	if err == nil {
		t.Fatal("SyncQueue must propagate the downloader read error")
	}

	m, err := svc.Get(1)
	if err != nil {
		t.Fatalf("failed to get movie: %v", err)
	}
	if m.HasFile {
		t.Fatal("HasFile must stay false when the downloader is unavailable")
	}
	if m.Status != StatusUnknown {
		t.Errorf("status = %q, want %q", m.Status, StatusUnknown)
	}
	if notifier.imports != 0 {
		t.Errorf("import notifications fired: %d, want 0", notifier.imports)
	}
}

func TestSyncQueue_CompleteNoFiles_Unverified(t *testing.T) {
	dl := &MockDownloader{
		Torrents: []downloader.Torrent{
			{Hash: "hashfiles", Progress: 1.0, State: downloader.StateSeeding, SavePath: t.TempDir()},
		},
		Files: map[string][]downloader.FileInfo{
			"hashfiles": {{Name: "Movie.2020.1080p/movie.mkv", Size: 100}},
		},
	}
	svc, notifier := newStatusService(t, dl)
	addMovieWithDownload(t, svc, 1004, "hashfiles")

	if err := svc.SyncQueue(); err != nil {
		t.Fatalf("SyncQueue failed: %v", err)
	}

	m, err := svc.Get(1)
	if err != nil {
		t.Fatalf("failed to get movie: %v", err)
	}
	if m.HasFile {
		t.Fatal("HasFile must not be set from progress alone without filesystem evidence")
	}
	if m.Status != StatusDownloadedUnverified {
		t.Errorf("status = %q, want %q", m.Status, StatusDownloadedUnverified)
	}
	if notifier.imports != 0 {
		t.Errorf("import notifications fired: %d, want 0", notifier.imports)
	}
}

func TestSyncQueue_LinkedCompleteVerifiedNeverEstablishesAvailability(t *testing.T) {
	savePath := t.TempDir()
	rel := filepath.Join("Movie.2020.1080p", "movie.mkv")
	if err := os.MkdirAll(filepath.Join(savePath, "Movie.2020.1080p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(savePath, rel), []byte("media"), 0o644); err != nil {
		t.Fatal(err)
	}

	dl := &MockDownloader{
		Torrents: []downloader.Torrent{
			{Hash: "hashfiles", Progress: 1.0, State: downloader.StateSeeding, SavePath: savePath},
		},
		Files: map[string][]downloader.FileInfo{
			"hashfiles": {{Name: rel, Size: 5}},
		},
	}
	svc, notifier := newStatusService(t, dl)
	addMovieWithDownload(t, svc, 1005, "hashfiles")

	if err := svc.SyncQueue(); err != nil {
		t.Fatalf("SyncQueue failed: %v", err)
	}

	m, err := svc.Get(1)
	if err != nil {
		t.Fatalf("failed to get movie: %v", err)
	}
	// Linked movies: the canonical verifier/importer solely owns availability.
	// The sync pass must never establish it, even with verified content
	// on disk, or the movie would read as Available without a committed import.
	if m.HasFile {
		t.Fatal("linked movie SyncQueue must not set HasFile without a canonical import")
	}
	if m.Status != StatusDownloadedUnverified {
		t.Errorf("status = %q, want %q", m.Status, StatusDownloadedUnverified)
	}
	if notifier.imports != 0 {
		t.Errorf("legacy import notifications fired: %d, want 0 for a linked movie", notifier.imports)
	}
}

func TestSyncQueue_LinkedCompleteNeverImportsAcrossPasses(t *testing.T) {
	savePath := t.TempDir()
	rel := filepath.Join("Movie.2020.1080p", "movie.mkv")
	if err := os.MkdirAll(filepath.Join(savePath, "Movie.2020.1080p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(savePath, rel), []byte("media"), 0o644); err != nil {
		t.Fatal(err)
	}

	dl := &MockDownloader{
		Torrents: []downloader.Torrent{
			{Hash: "hashfiles", Progress: 1.0, State: downloader.StateSeeding, SavePath: savePath},
		},
		Files: map[string][]downloader.FileInfo{
			"hashfiles": {{Name: rel, Size: 5}},
		},
	}
	svc, notifier := newStatusService(t, dl)
	addMovieWithDownload(t, svc, 1006, "hashfiles")

	if err := svc.SyncQueue(); err != nil {
		t.Fatalf("first SyncQueue failed: %v", err)
	}
	if err := svc.SyncQueue(); err != nil {
		t.Fatalf("second SyncQueue failed: %v", err)
	}

	m, err := svc.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	if m.HasFile {
		t.Fatal("linked movie SyncQueue must never establish availability across passes")
	}
	if notifier.imports != 0 {
		t.Errorf("legacy import notifications fired: %d, want 0", notifier.imports)
	}
}

func TestSyncQueue_Restart_RecomputesTruthfully(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restart.db")
	db1, err := database.New(config.DatabaseConfig{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	dl1 := &MockDownloader{}
	svc1 := NewService(db1, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, dl1, nil, nil, nil, nil, nil)
	configureLifecycle(t, svc1, svc1.repo, &lifecycleClock{now: time.Now()})
	addMovieWithDownload(t, svc1, 1007, "hashrestart")
	db1.Close() // simulate process restart

	db2, err := database.New(config.DatabaseConfig{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	svc2 := NewService(db2, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, dl1, nil, nil, nil, nil, nil)
	configureLifecycle(t, svc2, svc2.repo, &lifecycleClock{now: time.Now()})

	if err := svc2.SyncQueue(); err != nil {
		t.Fatalf("SyncQueue after restart failed: %v", err)
	}
	m, err := svc2.Get(1)
	if err != nil {
		t.Fatalf("failed to get movie: %v", err)
	}
	if m.HasFile {
		t.Fatal("restart must not fabricate HasFile")
	}
	if m.Status != StatusDownloadMissingMonitored {
		t.Errorf("status after restart = %q, want %q", m.Status, StatusDownloadMissingMonitored)
	}
}

func TestList_DownloaderUnavailable_StatusUnknown(t *testing.T) {
	dl := &MockDownloader{ListErr: errors.New("connection refused")}
	svc, _ := newStatusService(t, dl)
	addMovieWithDownload(t, svc, 1010, "hashlist")

	list, err := svc.List()
	if err != nil {
		t.Fatalf("List must stay available when the downloader is down, got error: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 movie, got %d", len(list))
	}
	if list[0].HasFile {
		t.Fatal("HasFile must stay false when the downloader is down")
	}
	if list[0].Status != StatusUnknown {
		t.Errorf("status = %q, want %q", list[0].Status, StatusUnknown)
	}
}

func TestGet_HasFileDuringOutage_StillDownloaded(t *testing.T) {
	// Unlinked movies keep the has_file column as their
	// availability source even when the queue cannot be read.
	dl := &MockDownloader{ListErr: errors.New("connection refused")}
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	svc := NewService(db, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, dl, nil, nil, nil, nil, nil) // no lifecycle
	movie := &Movie{TmdbID: 1011, Title: "Legacy Movie", Year: 2020, Monitored: true}
	if err := svc.repo.Create(movie); err != nil {
		t.Fatal(err)
	}
	movie.HasFile = true
	if err := svc.repo.Update(movie); err != nil {
		t.Fatal(err)
	}

	m, err := svc.Get(movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != StatusDownloadedMonitored {
		t.Errorf("status = %q, want %q (legacy HasFile must be trusted during an outage)", m.Status, StatusDownloadedMonitored)
	}
}

func TestGet_LinkedStaleHasFileDuringOutage_NotAvailable(t *testing.T) {
	dl := &MockDownloader{ListErr: errors.New("connection refused")}
	svc, _ := newStatusService(t, dl)
	movie := addMovieWithDownload(t, svc, 1011, "hashoutage")
	movie.HasFile = true
	if err := svc.repo.Update(movie); err != nil {
		t.Fatal(err)
	}

	m, err := svc.Get(movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	// A stale has_file on a linked movie must never read as Available:
	// without a canonical import the movie holds an in-flight attempt, so the
	// truthful degraded status is Unknown.
	if m.HasFile {
		t.Error("linked movie must not project HasFile from the stale legacy column")
	}
	if m.Status != StatusUnknown {
		t.Errorf("status = %q, want %q", m.Status, StatusUnknown)
	}
}

func TestList_HasFileDuringOutage_StillDownloaded(t *testing.T) {
	// Unlinked movies keep the has_file column as their
	// availability source even when the queue cannot be read.
	dl := &MockDownloader{ListErr: errors.New("connection refused")}
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	svc := NewService(db, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, dl, nil, nil, nil, nil, nil) // no lifecycle
	movie := &Movie{TmdbID: 1012, Title: "Legacy Movie", Year: 2020, Monitored: true}
	if err := svc.repo.Create(movie); err != nil {
		t.Fatal(err)
	}
	movie.HasFile = true
	if err := svc.repo.Update(movie); err != nil {
		t.Fatal(err)
	}

	list, err := svc.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].HasFile || list[0].Status != StatusDownloadedMonitored {
		t.Fatalf("list = %#v, want legacy HasFile trusted during an outage", list)
	}
}

func TestList_LinkedStaleHasFileDuringOutage_NotAvailable(t *testing.T) {
	dl := &MockDownloader{ListErr: errors.New("connection refused")}
	svc, _ := newStatusService(t, dl)
	movie := addMovieWithDownload(t, svc, 1012, "hashoutage")
	movie.HasFile = true
	if err := svc.repo.Update(movie); err != nil {
		t.Fatal(err)
	}

	list, err := svc.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("list length = %d, want 1", len(list))
	}
	if list[0].HasFile {
		t.Error("linked movie must not project HasFile from the stale legacy column")
	}
	if list[0].Status != StatusUnknown {
		t.Errorf("status = %q, want %q", list[0].Status, StatusUnknown)
	}
}

func TestGet_NoDownloader_StatusUnknown(t *testing.T) {
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil) // no downloader
	configureLifecycle(t, svc, svc.repo, &lifecycleClock{now: time.Now()})

	movie := &Movie{TmdbID: 1013, Title: "Download Movie", Year: 2020, Monitored: true}
	if err := svc.Add(movie, false); err != nil {
		t.Fatal(err)
	}
	seedAttempt(t, svc, movie.ID, "hashnodev")

	m, err := svc.Get(movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != StatusUnknown {
		t.Errorf("status = %q, want %q (no downloader must not fabricate Download Missing)", m.Status, StatusUnknown)
	}
}

func TestSyncQueue_CompleteGetFilesError_Unverified(t *testing.T) {
	dl := &MockDownloader{
		Torrents: []downloader.Torrent{
			{Hash: "hashfileserr", Progress: 1.0, State: downloader.StateSeeding, SavePath: t.TempDir()},
		},
		FilesErr: errors.New("files endpoint failed"),
	}
	svc, notifier := newStatusService(t, dl)
	addMovieWithDownload(t, svc, 1014, "hashfileserr")

	if err := svc.SyncQueue(); err != nil {
		t.Fatalf("SyncQueue failed: %v", err)
	}

	m, err := svc.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	if m.HasFile {
		t.Fatal("HasFile must stay false when GetFiles fails")
	}
	if m.Status != StatusDownloadedUnverified {
		t.Errorf("status = %q, want %q", m.Status, StatusDownloadedUnverified)
	}
	if notifier.imports != 0 {
		t.Errorf("import notifications fired: %d, want 0", notifier.imports)
	}
}

func TestSyncQueue_LinkedConcurrentNeverImports(t *testing.T) {
	savePath := t.TempDir()
	rel := filepath.Join("Movie.2020.1080p", "movie.mkv")
	if err := os.MkdirAll(filepath.Join(savePath, "Movie.2020.1080p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(savePath, rel), []byte("media"), 0o644); err != nil {
		t.Fatal(err)
	}

	dl := &MockDownloader{
		Torrents: []downloader.Torrent{
			{Hash: "hashfiles", Progress: 1.0, State: downloader.StateSeeding, SavePath: savePath},
		},
		Files: map[string][]downloader.FileInfo{
			"hashfiles": {{Name: rel, Size: 5}},
		},
	}
	svc, notifier := newStatusService(t, dl)
	addMovieWithDownload(t, svc, 1015, "hashfiles")

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = svc.SyncQueue()
		}()
	}
	wg.Wait()

	m, _ := svc.Get(1)
	if m.HasFile {
		t.Fatal("linked movie SyncQueue must never establish availability under concurrency")
	}
	if notifier.imports != 0 {
		t.Errorf("legacy import notifications fired: %d, want 0", notifier.imports)
	}
}

func TestLinkedMovieStaleHasFileNotAvailableWithoutCanonicalImport(t *testing.T) {
	dl := &MockDownloader{}
	svc, _ := newStatusService(t, dl)
	movie := addMovieWithDownload(t, svc, 1020, "hashstale")
	// A has_file write without a canonical import must not surface as Available for a linked movie.
	movie.HasFile = true
	if err := svc.repo.Update(movie); err != nil {
		t.Fatal(err)
	}

	m, err := svc.Get(movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.HasFile {
		t.Fatal("linked movie with stale has_file must project HasFile=false without a canonical import")
	}
	if m.Status == StatusDownloadedMonitored || m.Status == StatusDownloadedUnmonitored {
		t.Fatalf("status = %q, want not downloaded from stale has_file", m.Status)
	}

	seedCanonicalImport(t, svc, movie.ID)
	m, err = svc.Get(movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !m.HasFile || m.Status != StatusDownloadedMonitored {
		t.Fatalf("after canonical import: hasFile=%t status=%q, want true/Downloaded (Monitored)", m.HasFile, m.Status)
	}
}
