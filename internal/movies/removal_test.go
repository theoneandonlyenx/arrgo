package movies

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/subtitles"
)

type remoteCancellationClient struct {
	requests     map[string]fulfillment.ExternalRequest
	deleteErr    error
	calls        int
	mediaDeletes []string
	servers      []fulfillment.ExternalServer
}

// DeleteMedia mirrors Seerr: clearing a media item drops all of its requests.
func (c *remoteCancellationClient) DeleteMedia(_ context.Context, server fulfillment.ExternalServer, mediaID string) error {
	c.calls++
	c.mediaDeletes = append(c.mediaDeletes, mediaID)
	c.servers = append(c.servers, server)
	if c.deleteErr != nil {
		return c.deleteErr
	}
	for id, request := range c.requests {
		if request.MediaID == mediaID {
			delete(c.requests, id)
		}
	}
	return nil
}

func (c *remoteCancellationClient) ListRequests(_ context.Context, _ fulfillment.ExternalServer) ([]fulfillment.ExternalRequest, error) {
	items := make([]fulfillment.ExternalRequest, 0, len(c.requests))
	for _, request := range c.requests {
		items = append(items, request)
	}
	return items, nil
}
func (c *remoteCancellationClient) CancelRequest(_ context.Context, server fulfillment.ExternalServer, requestID string) error {
	c.calls++
	c.servers = append(c.servers, server)
	if c.deleteErr != nil {
		return c.deleteErr
	}
	delete(c.requests, requestID)
	return nil
}

func linkSeerrRequest(t *testing.T, repo *fulfillment.Repository, movie *Movie, now time.Time) {
	t.Helper()
	server, err := repo.EnsureExternalServer(&fulfillment.ExternalServer{Source: "seerr", ServerKey: "primary", BaseURL: "https://seerr.example/base", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateExternalLink(&fulfillment.ExternalLink{IntentID: movie.FulfillmentIntentID, ServerID: server.ID, Source: "seerr", RequestID: "12", MediaID: "99", LastSyncAt: now}); err != nil {
		t.Fatal(err)
	}
}

type removalClock struct{ now time.Time }

func (c removalClock) Now() time.Time { return c.now }

func setupRemoval(t *testing.T) (*RemovalService, *Repository, *fulfillment.Repository, *Movie) {
	t.Helper()
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	movieRepo := NewRepository(db)
	movie := &Movie{TmdbID: 5150, Title: "Removal Matrix", Year: 2026, Monitored: true, QualityProfileID: 1}
	if err := movieRepo.Create(movie); err != nil {
		t.Fatal(err)
	}
	clock := removalClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	fulfillRepo := fulfillment.NewRepository(db.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:5150", Title: movie.Title, Year: movie.Year, Monitored: true, State: fulfillment.IntentAttempting, PolicyVersion: 1, CreatedAt: clock.Now(), UpdatedAt: clock.Now()}
	if err := fulfillRepo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie.FulfillmentIntentID = intent.ID
	if err := movieRepo.Update(movie); err != nil {
		t.Fatal(err)
	}
	dl := &MockDownloader{}
	engine := fulfillment.NewEngine(fulfillRepo, clock, nil)
	service, err := NewRemovalService(movieRepo, engine, dl, clock)
	if err != nil {
		t.Fatal(err)
	}
	return service, movieRepo, fulfillRepo, movie
}

func TestRemovalPreviewExecutePreservesHistoryAndSeparatesEffects(t *testing.T) {
	service, movieRepo, fulfillRepo, movie := setupRemoval(t)
	attempt := &fulfillment.DownloadAttempt{IntentID: movie.FulfillmentIntentID, AttemptNumber: 1, State: fulfillment.AttemptActive, DownloaderHash: "hash"}
	if err := fulfillRepo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	op, err := service.Preview(movie.ID, RemovalOptions{CancelFulfillment: true, Unmonitor: true, StopAttempt: true, TombstoneMovie: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken); err != nil {
		t.Fatal(err)
	}
	if active, err := movieRepo.Get(movie.ID); err != nil || active != nil {
		t.Fatalf("active movie = %#v, %v; want tombstoned", active, err)
	}
	intent, err := fulfillRepo.GetIntent(movie.FulfillmentIntentID)
	if err != nil || intent.State != fulfillment.IntentCancelled || intent.Monitored {
		t.Fatalf("intent = %#v, %v", intent, err)
	}
	if len(service.client.(*MockDownloader).Deletions) != 0 {
		t.Fatal("stop attempt must not delete partial data")
	}
	if result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken); err != nil || result.State != "completed" {
		t.Fatalf("restart replay = %#v, %v", result, err)
	}
}

func TestRemovalPreviewRejectsStaleMovie(t *testing.T) {
	service, movieRepo, _, movie := setupRemoval(t)
	op, err := service.Preview(movie.ID, RemovalOptions{Unmonitor: true})
	if err != nil {
		t.Fatal(err)
	}
	movie.Title = "Changed"
	if err := movieRepo.Update(movie); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken); err == nil {
		t.Fatal("stale preview executed")
	}
}

func TestRemovalRemoteUnavailableRemainsPendingAndResumes(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	attempt := &fulfillment.DownloadAttempt{IntentID: movie.FulfillmentIntentID, AttemptNumber: 1, State: fulfillment.AttemptActive, DownloaderHash: "hash"}
	if err := fulfillRepo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	service.client.(*MockDownloader).PauseErr = &downloader.Error{Kind: downloader.ErrKindUnavailable, Op: "pause", Msg: "offline"}
	op, err := service.Preview(movie.ID, RemovalOptions{StopAttempt: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken)
	if err != nil || result.State != "pending_remote" {
		t.Fatalf("first execution = %#v, %v", result, err)
	}
	service.client.(*MockDownloader).PauseErr = nil
	result, err = service.Execute(context.Background(), op.ID, op.ConfirmationToken)
	if err != nil || result.State != "completed" {
		t.Fatalf("resume execution = %#v, %v", result, err)
	}
}

func TestRemovalPartialDeleteFailsClosedForVerifiedHardlinkSource(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	dir := t.TempDir()
	source := filepath.Join(dir, "source.mkv")
	if err := os.WriteFile(source, []byte("media"), 0o644); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: movie.FulfillmentIntentID, AttemptNumber: 1, State: fulfillment.AttemptActive, DownloaderHash: "hash"}
	if err := fulfillRepo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	if err := fulfillRepo.CreateVerifiedMediaFile(&fulfillment.VerifiedMediaFile{IntentID: movie.FulfillmentIntentID, AttemptID: attempt.ID, Path: source, SizeBytes: 5, Kind: "movie", VerifiedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	service.client.(*MockDownloader).Torrents = []downloader.Torrent{{Hash: "hash", ContentPath: dir}}
	op, err := service.Preview(movie.ID, RemovalOptions{DeletePartialData: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Effects) != 1 || result.Effects[0].State != "blocked" {
		t.Fatalf("effects = %#v, want protected deletion blocked", result.Effects)
	}
	if len(service.client.(*MockDownloader).Deletions) != 0 {
		t.Fatal("protected content reached downloader delete")
	}
}

func TestRemovalCancelsSeerrIndependentlyAndPersistsAudit(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	linkSeerrRequest(t, fulfillRepo, movie, service.clock.Now())
	remote := &remoteCancellationClient{requests: map[string]fulfillment.ExternalRequest{"12": {ID: "12", MediaID: "99"}}}
	service.ConfigureExternalRequestCancellation(nil, remote)
	op, err := service.Preview(movie.ID, RemovalOptions{CancelSeerrRequest: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken)
	if err != nil || result.State != "completed" || remote.calls != 1 || len(remote.mediaDeletes) != 1 || remote.mediaDeletes[0] != "99" {
		t.Fatalf("result=%#v calls=%d mediaDeletes=%v err=%v", result, remote.calls, remote.mediaDeletes, err)
	}
	if len(result.Effects) != 1 || result.Effects[0].Effect != "cancel_seerr_request" || result.Effects[0].State != "complete" {
		t.Fatalf("effects = %#v", result.Effects)
	}
	if result, err = service.Execute(context.Background(), op.ID, op.ConfirmationToken); err != nil || result.State != "completed" || remote.calls != 1 {
		t.Fatalf("duplicate execution=%#v calls=%d err=%v", result, remote.calls, err)
	}
	var state, requestID string
	if err := service.repo.db.QueryRow(`SELECT state,request_id FROM fulfillment_external_cancellation_actions WHERE removal_operation_id=?`, op.ID).Scan(&state, &requestID); err != nil || state != "confirmed" || requestID != "12" {
		t.Fatalf("action state=%q request=%q err=%v", state, requestID, err)
	}
	intent, err := fulfillRepo.GetIntent(movie.FulfillmentIntentID)
	if err != nil || intent.State != fulfillment.IntentAttempting {
		t.Fatalf("remote-only cancellation changed local intent: %#v, %v", intent, err)
	}
}

func TestRemovalSeerrAmbiguityRetriesAfterSchedulerRestart(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	linkSeerrRequest(t, fulfillRepo, movie, service.clock.Now())
	remote := &remoteCancellationClient{requests: map[string]fulfillment.ExternalRequest{"12": {ID: "12", MediaID: "99"}}, deleteErr: &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestUnavailable, Op: "delete"}}
	scheduler := fulfillment.NewScheduler(fulfillRepo, service.clock)
	service.ConfigureExternalRequestCancellation(scheduler, remote)
	op, err := service.Preview(movie.ID, RemovalOptions{CancelSeerrRequest: true, CancelFulfillment: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken)
	if err != nil || result.State != "pending_remote" {
		t.Fatalf("ambiguous result=%#v err=%v", result, err)
	}
	intent, err := fulfillRepo.GetIntent(movie.FulfillmentIntentID)
	if err != nil || intent.State != fulfillment.IntentCancelled {
		t.Fatalf("local cancellation was not retained: %#v, %v", intent, err)
	}
	remote.deleteErr = nil
	if processed, err := scheduler.ProcessDue(context.Background()); err != nil || processed != 1 {
		t.Fatalf("restart retry processed=%d err=%v", processed, err)
	}
	result, err = service.Execute(context.Background(), op.ID, op.ConfirmationToken)
	if err != nil || result.State != "completed" || remote.calls < 2 {
		t.Fatalf("recovered result=%#v calls=%d err=%v", result, remote.calls, err)
	}
}

func TestRemovalSeerrRequestIDReuseIsBlockedWithoutDelete(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	linkSeerrRequest(t, fulfillRepo, movie, service.clock.Now())
	remote := &remoteCancellationClient{requests: map[string]fulfillment.ExternalRequest{"12": {ID: "12", MediaID: "different-media"}}}
	service.ConfigureExternalRequestCancellation(nil, remote)
	op, err := service.Preview(movie.ID, RemovalOptions{CancelSeerrRequest: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken)
	if err != nil || result.State != "executing" || remote.calls != 0 {
		t.Fatalf("result=%#v calls=%d err=%v", result, remote.calls, err)
	}
	if len(result.Effects) != 1 || result.Effects[0].State != "blocked" {
		t.Fatalf("effects=%#v", result.Effects)
	}
}

func TestRemovalSeerrRetrySurvivesMovieTombstone(t *testing.T) {
	service, movieRepo, fulfillRepo, movie := setupRemoval(t)
	linkSeerrRequest(t, fulfillRepo, movie, service.clock.Now())
	remote := &remoteCancellationClient{
		requests:  map[string]fulfillment.ExternalRequest{"12": {ID: "12", MediaID: "99"}},
		deleteErr: &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestUnavailable, Op: "delete"},
	}
	scheduler := fulfillment.NewScheduler(fulfillRepo, service.clock)
	service.ConfigureExternalRequestCancellation(scheduler, remote)
	op, err := service.Preview(movie.ID, RemovalOptions{CancelSeerrRequest: true, TombstoneMovie: true})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken); err != nil || result.State != "pending_remote" {
		t.Fatalf("initial execution=%#v err=%v", result, err)
	}
	if active, err := movieRepo.Get(movie.ID); err != nil || active != nil {
		t.Fatalf("active movie=%#v err=%v, want tombstoned", active, err)
	}

	remote.deleteErr = nil
	restarted, err := NewRemovalService(service.repo, service.engine, service.client, service.clock)
	if err != nil {
		t.Fatal(err)
	}
	restarted.ConfigureExternalRequestCancellation(fulfillment.NewScheduler(fulfillRepo, service.clock), remote)
	scheduler = restarted.scheduler
	if processed, err := scheduler.ProcessDue(context.Background()); err != nil || processed != 1 {
		t.Fatalf("tombstoned retry processed=%d err=%v", processed, err)
	}
	if result, err := restarted.Execute(context.Background(), op.ID, op.ConfirmationToken); err != nil || result.State != "completed" {
		t.Fatalf("tombstoned retry result=%#v err=%v", result, err)
	}
}

func TestRemovalSeerrActionSnapshotsServerBaseURL(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	linkSeerrRequest(t, fulfillRepo, movie, service.clock.Now())
	remote := &remoteCancellationClient{requests: map[string]fulfillment.ExternalRequest{"12": {ID: "12", MediaID: "99"}}}
	service.ConfigureExternalRequestCancellation(nil, remote)
	op, err := service.Preview(movie.ID, RemovalOptions{CancelSeerrRequest: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fulfillRepo.EnsureExternalServer(&fulfillment.ExternalServer{Source: "seerr", ServerKey: "primary", BaseURL: "https://replacement.example/base", CreatedAt: service.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken); err != nil {
		t.Fatal(err)
	}
	if len(remote.servers) != 1 || remote.servers[0].BaseURL != "https://seerr.example/base" || remote.servers[0].ServerKey != "primary" {
		t.Fatalf("remote server=%#v, want preview snapshot", remote.servers)
	}
}

func TestRemovalPreviewRollsBackWhenCancellationActionCannotBeCreated(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	linkSeerrRequest(t, fulfillRepo, movie, service.clock.Now())
	if _, err := service.repo.db.Exec(`CREATE TRIGGER reject_cancellation_action BEFORE INSERT ON fulfillment_external_cancellation_actions BEGIN SELECT RAISE(ABORT, 'action rejected'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Preview(movie.ID, RemovalOptions{CancelSeerrRequest: true}); err == nil {
		t.Fatal("preview succeeded despite action insertion failure")
	}
	var operations, effects int
	if err := service.repo.db.QueryRow(`SELECT COUNT(*) FROM movie_removal_operations WHERE movie_id=?`, movie.ID).Scan(&operations); err != nil {
		t.Fatal(err)
	}
	if err := service.repo.db.QueryRow(`SELECT COUNT(*) FROM movie_removal_effects`).Scan(&effects); err != nil {
		t.Fatal(err)
	}
	if operations != 0 || effects != 0 {
		t.Fatalf("partial preview persisted operations=%d effects=%d", operations, effects)
	}
}

func TestRemovalSeerrRetryRunsWhileAutomationPaused(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	linkSeerrRequest(t, fulfillRepo, movie, service.clock.Now())
	remote := &remoteCancellationClient{
		requests:  map[string]fulfillment.ExternalRequest{"12": {ID: "12", MediaID: "99"}},
		deleteErr: &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestUnavailable, Op: "delete"},
	}
	scheduler := fulfillment.NewScheduler(fulfillRepo, service.clock)
	service.ConfigureExternalRequestCancellation(scheduler, remote)
	op, err := service.Preview(movie.ID, RemovalOptions{CancelSeerrRequest: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken); err != nil {
		t.Fatal(err)
	}
	if err := fulfillRepo.PauseAutomation(movie.FulfillmentIntentID, fulfillment.Actor("user:1"), "paused_by_user", service.clock.Now()); err != nil {
		t.Fatal(err)
	}
	remote.deleteErr = nil
	if processed, err := scheduler.ProcessDue(context.Background()); err != nil || processed != 1 {
		t.Fatalf("paused retry processed=%d err=%v", processed, err)
	}
}

type stubSubtitleRemoval struct {
	media  []subtitles.MediaStatus
	queued []int64
	err    error
}

func (s *stubSubtitleRemoval) OwnerMedia(string, int64) ([]subtitles.MediaStatus, error) {
	return s.media, s.err
}

func (s *stubSubtitleRemoval) QueueRemoval(id int64, _ string) error {
	s.queued = append(s.queued, id)
	return nil
}

func seedRemovableLibraryFile(t *testing.T, fulfillRepo *fulfillment.Repository, movie *Movie, now time.Time) string {
	t.Helper()
	attempt := &fulfillment.DownloadAttempt{IntentID: movie.FulfillmentIntentID, AttemptNumber: 70, State: fulfillment.AttemptImported, PolicyVersion: 1}
	if err := fulfillRepo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "movie.mkv")
	if err := os.WriteFile(destination, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan := &fulfillment.ImportPlan{IntentID: movie.FulfillmentIntentID, AttemptID: attempt.ID, SourcePath: "/downloads/movie.mkv", DestinationPath: destination, StagingPath: destination + ".partial", RequestedMode: fulfillment.ImportModeCopy, EffectiveMode: fulfillment.ImportModeCopy, SizeBytes: 5, State: "committed", CreatedAt: now, UpdatedAt: now}
	if err := fulfillRepo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	file := &fulfillment.ImportedMediaFile{IntentID: movie.FulfillmentIntentID, AttemptID: attempt.ID, ImportPlanID: plan.ID, SourcePath: plan.SourcePath, Path: destination, SizeBytes: 5, Mode: fulfillment.ImportModeCopy, ImportedAt: now}
	if err := fulfillRepo.CreateImportedMediaFile(file); err != nil {
		t.Fatal(err)
	}
	return destination
}

func executeLibraryFileRemoval(t *testing.T, service *RemovalService, movie *Movie) *RemovalOperation {
	t.Helper()
	op, err := service.Preview(movie.ID, RemovalOptions{DeleteLibraryFile: true})
	if err != nil {
		t.Fatal(err)
	}
	executed, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken)
	if err != nil {
		t.Fatal(err)
	}
	for _, effect := range executed.Effects {
		if effect.Effect == "delete_library_file" && effect.State != "complete" {
			t.Fatalf("delete_library_file state %q: %s", effect.State, effect.Detail)
		}
	}
	return executed
}

func TestRemovalDeleteLibraryFileQueuesSubtitleRemoval(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	destination := seedRemovableLibraryFile(t, fulfillRepo, movie, time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC))
	subs := &stubSubtitleRemoval{media: []subtitles.MediaStatus{
		{Media: subtitles.Media{VerifiedMediaID: 1, Path: destination}, Files: []subtitles.ImportedSubtitle{{ID: 11, State: "active"}, {ID: 12, State: "removed"}}},
		{Media: subtitles.Media{VerifiedMediaID: 2, Path: filepath.Join(t.TempDir(), "other.mkv")}, Files: []subtitles.ImportedSubtitle{{ID: 13, State: "active"}}},
	}}
	service.ConfigureSubtitleRemoval(subs)

	executeLibraryFileRemoval(t, service, movie)

	if len(subs.queued) != 1 || subs.queued[0] != 11 {
		t.Fatalf("queued subtitle removals = %v, want [11]", subs.queued)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("library file still present: %v", err)
	}
}

func TestRemovalDeleteLibraryFileWithoutSubtitleService(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	destination := seedRemovableLibraryFile(t, fulfillRepo, movie, time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC))

	executeLibraryFileRemoval(t, service, movie)

	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("library file still present: %v", err)
	}
}

// seedHardlinkedImport mirrors a finished import: the download and the library
// file are hardlinks of one inode, so only removing both frees the space.
func seedHardlinkedImport(t *testing.T, repo *fulfillment.Repository, intentID int64, hash string) (downloadDir, libraryFile string) {
	t.Helper()
	downloadDir, libraryDir := t.TempDir(), t.TempDir()
	source := filepath.Join(downloadDir, "release.mkv")
	libraryFile = filepath.Join(libraryDir, "Removal Matrix (2026).mkv")
	if err := os.WriteFile(source, []byte("media"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(source, libraryFile); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	attempt := &fulfillment.DownloadAttempt{IntentID: intentID, AttemptNumber: 1, State: fulfillment.AttemptImported, Reason: fulfillment.ReasonAttemptImportCompleted, PolicyVersion: 1, DownloaderHash: hash}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateVerifiedMediaFile(&fulfillment.VerifiedMediaFile{IntentID: intentID, AttemptID: attempt.ID, Path: source, SizeBytes: 5, Kind: "movie", VerifiedAt: now}); err != nil {
		t.Fatal(err)
	}
	plan := &fulfillment.ImportPlan{IntentID: intentID, AttemptID: attempt.ID, SourcePath: source, DestinationPath: libraryFile, StagingPath: libraryFile + ".partial", RequestedMode: fulfillment.ImportModeHardlink, EffectiveMode: fulfillment.ImportModeHardlink, SizeBytes: 5, State: "committed", CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateImportedMediaFile(&fulfillment.ImportedMediaFile{IntentID: intentID, AttemptID: attempt.ID, ImportPlanID: plan.ID, SourcePath: source, Path: libraryFile, SizeBytes: 5, Mode: fulfillment.ImportModeHardlink, ImportedAt: now}); err != nil {
		t.Fatal(err)
	}
	return downloadDir, libraryFile
}

func TestRemovalDeletingFilesAlsoDeletesTheImportedDownload(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	downloadDir, libraryFile := seedHardlinkedImport(t, fulfillRepo, movie.FulfillmentIntentID, "seeding")
	dl := service.client.(*MockDownloader)
	dl.Torrents = []downloader.Torrent{{Hash: "seeding", ContentPath: downloadDir}}

	op, err := service.Preview(movie.ID, RemovalOptions{DeletePartialData: true, DeleteLibraryFile: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken)
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "completed" {
		t.Fatalf("result = %#v", result)
	}
	if _, err := os.Stat(libraryFile); !os.IsNotExist(err) {
		t.Fatalf("library file still present: %v", err)
	}
	if len(dl.Deletions) != 1 || dl.Deletions[0].Hash != "seeding" || !dl.Deletions[0].DeleteFiles {
		t.Fatalf("deletions = %#v, want the seeding torrent removed with its files", dl.Deletions)
	}
}

func TestRemovalKeepsADownloadAnotherTitleStillUses(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	downloadDir, _ := seedHardlinkedImport(t, fulfillRepo, movie.FulfillmentIntentID, "shared")
	other := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:5151", Title: "Sibling", Year: 2026, Monitored: true, State: fulfillment.IntentFulfilled, PolicyVersion: 1, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := fulfillRepo.CreateIntent(other); err != nil {
		t.Fatal(err)
	}
	sibling := &fulfillment.DownloadAttempt{IntentID: other.ID, AttemptNumber: 1, State: fulfillment.AttemptImported, Reason: fulfillment.ReasonAttemptImportCompleted, PolicyVersion: 1, DownloaderHash: "shared"}
	if err := fulfillRepo.CreateAttempt(sibling); err != nil {
		t.Fatal(err)
	}
	if err := fulfillRepo.CreateVerifiedMediaFile(&fulfillment.VerifiedMediaFile{IntentID: other.ID, AttemptID: sibling.ID, Path: filepath.Join(downloadDir, "sibling.mkv"), SizeBytes: 5, Kind: "movie", VerifiedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	dl := service.client.(*MockDownloader)
	dl.Torrents = []downloader.Torrent{{Hash: "shared", ContentPath: downloadDir}}

	op, err := service.Preview(movie.ID, RemovalOptions{DeleteLibraryFile: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Effects) != 1 || result.Effects[0].State != "complete" {
		t.Fatalf("effects = %#v", result.Effects)
	}
	if len(dl.Deletions) != 0 {
		t.Fatalf("deletions = %#v, want the shared download kept", dl.Deletions)
	}
}

type gatedOperation struct{}

// gatedSeerr mimics the managed Seerr client: every call outside an operation
// takes a rate-limit slot, and a second slot in the same instant is refused.
type gatedSeerr struct {
	*remoteCancellationClient
	gates int
}

func (g *gatedSeerr) gate(ctx context.Context) error {
	if ctx.Value(gatedOperation{}) != nil {
		return nil
	}
	if g.gates++; g.gates > 1 {
		return &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestRateLimited, Op: "gate"}
	}
	return nil
}

func (g *gatedSeerr) BeginOperation(ctx context.Context) (context.Context, error) {
	if err := g.gate(ctx); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, gatedOperation{}, true), nil
}

func (g *gatedSeerr) ListRequests(ctx context.Context, server fulfillment.ExternalServer) ([]fulfillment.ExternalRequest, error) {
	if err := g.gate(ctx); err != nil {
		return nil, err
	}
	return g.remoteCancellationClient.ListRequests(ctx, server)
}

func (g *gatedSeerr) DeleteMedia(ctx context.Context, server fulfillment.ExternalServer, mediaID string) error {
	if err := g.gate(ctx); err != nil {
		return err
	}
	return g.remoteCancellationClient.DeleteMedia(ctx, server, mediaID)
}

func TestRemovalCancelsSeerrUnderOneRateLimitSlot(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	linkSeerrRequest(t, fulfillRepo, movie, service.clock.Now())
	remote := &gatedSeerr{remoteCancellationClient: &remoteCancellationClient{requests: map[string]fulfillment.ExternalRequest{"12": {ID: "12", MediaID: "99"}}}}
	service.ConfigureExternalRequestCancellation(nil, remote)
	op, err := service.Preview(movie.ID, RemovalOptions{CancelSeerrRequest: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken)
	if err != nil || result.State != "completed" {
		t.Fatalf("result = %#v, %v; want the cancellation confirmed", result, err)
	}
	if len(remote.mediaDeletes) != 1 || remote.mediaDeletes[0] != "99" || remote.gates != 1 {
		t.Fatalf("media deletes = %v, gates = %d; want one delete under one slot", remote.mediaDeletes, remote.gates)
	}
}
