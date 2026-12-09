// Package movies provides movie management and download orchestration.
package movies

import (
	"context"
	"errors"
	"fmt"
	quality "github.com/theoneandonlyenx/arrgo/internal/quality"
	"log"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/events"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/logger"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

const defaultQualityProfileID = 1

var ErrSearchUnavailable = errors.New("movie search unavailable: configure the fulfillment lifecycle")

type Notifier interface {
	Notify(eventType notifications.EventType, subject, message string, payload *notifications.NotificationPayload)
}

type Service struct {
	repo            *Repository
	cfg             *config.Config
	downloader      downloader.Client
	tmdb            *tmdb.Client
	qualitySvc      *quality.Service
	events          *events.Manager
	notificationSvc Notifier
	loggerSvc       *logger.Service
	lastStatus      map[int]string
	lifecycle       *Lifecycle
	removal         *RemovalService
	postImportSync  func()
	mu              sync.Mutex
	identityTried   sync.Map
	// syncMu serializes SyncQueue passes so overlapping runs cannot both
	// verify and import the same movie (idempotency under concurrency).
	syncMu sync.Mutex
}

// ConfigurePostImportSync installs a best-effort external status sync that runs after local availability is committed.
func (s *Service) ConfigurePostImportSync(sync func()) {
	s.postImportSync = sync
}

type Timeline struct {
	Intent      *fulfillment.Intent               `json:"intent"`
	Searches    []*fulfillment.SearchQueryAttempt `json:"searches"`
	Attempts    []*fulfillment.DownloadAttempt    `json:"attempts"`
	Imports     []*fulfillment.ImportedMediaFile  `json:"imports"`
	Transitions []*fulfillment.Transition         `json:"transitions"`
	Retry       *fulfillment.RetryState           `json:"retry,omitempty"`
}

// ConfigureFulfillment must be called during runtime assembly, before intake is served.
func (s *Service) ConfigureFulfillment(engine *fulfillment.Engine, scheduler *fulfillment.Scheduler, search MovieSearch, clock fulfillment.Clock) error {
	if s.lifecycle != nil {
		return nil
	}
	lifecycle := newLifecycle(s.repo, s.tmdb, s.qualitySvc, engine, scheduler, search, clock)
	if err := lifecycle.Register(); err != nil {
		return err
	}
	s.lifecycle = lifecycle
	removal, err := NewRemovalService(s.repo, engine, s.downloader, clock)
	if err != nil {
		return err
	}
	s.removal = removal
	removal.notifier = s.notificationSvc
	removal.ConfigureExternalRequestCancellation(scheduler, nil)
	return nil
}

func (s *Service) ConfigureSeerrCancellation(remote ExternalRequestCanceller) {
	if s.removal != nil {
		s.removal.ConfigureExternalRequestCancellation(s.removal.scheduler, remote)
	}
}

func (s *Service) ConfigureSubtitleRemoval(subs SubtitleRemoval) {
	if s.removal != nil {
		s.removal.ConfigureSubtitleRemoval(subs)
	}
}

// SetFulfillmentRetryController must run after the retry controller has its scheduler and movie quality selector.
func (s *Service) SetFulfillmentRetryController(controller *fulfillment.RetryController) {
	if s.lifecycle != nil {
		s.lifecycle.SetRetryController(controller)
	}
}

// RequestDurableSearch accepts a search only when it can be represented as restart-safe lifecycle work.
func (s *Service) RequestDurableSearch(ctx context.Context, id int) error {
	if s.lifecycle == nil {
		return ErrSearchUnavailable
	}
	return s.lifecycle.TriggerSearch(ctx, int64(id))
}

func (s *Service) RecoverMissingImportedFile(ctx context.Context, intentID, importedMediaID int64) error {
	if s.lifecycle == nil {
		return nil
	}
	return s.lifecycle.RecoverMissingImportedFile(ctx, intentID, importedMediaID)
}

// CancelCompatibility cancels only durable automation for an external DELETE; it leaves
// attempts, downloader data, imports and the movie untouched.
func (s *Service) CancelCompatibility(ctx context.Context, id int) error {
	movie, err := s.Get(id)
	if err != nil || movie == nil {
		return fmt.Errorf("movie not found")
	}
	if s.lifecycle == nil || movie.FulfillmentIntentID == 0 {
		return fmt.Errorf("fulfillment lifecycle unavailable")
	}
	intent, err := s.lifecycle.fulfillmentRepo.GetIntent(movie.FulfillmentIntentID)
	if err != nil {
		return err
	}
	if intent.State == fulfillment.IntentCancelled {
		return nil
	}
	if _, err := s.lifecycle.fulfillmentRepo.CancelWorkForIntent(intent.ID, s.lifecycle.clock.Now()); err != nil {
		return err
	}
	// The policy version makes a delete after a re-request a new cancel, not a replay of the first.
	_, _, err = s.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID: intent.ID, To: fulfillment.IntentCancelled.State(), Reason: fulfillment.ReasonCancelledExternal,
		Actor: fulfillment.Actor("external:radarr"), IdempotencyKey: fmt.Sprintf("radarr-delete:%d:%d", id, intent.PolicyVersion),
	})
	return err
}

func (s *Service) ImportedFile(id int) (*fulfillment.ImportedMediaFile, error) {
	movie, err := s.Get(id)
	if err != nil || movie == nil || movie.FulfillmentIntentID == 0 {
		return nil, err
	}
	files, err := fulfillment.NewRepository(s.repo.db.DB).ListImportedMediaFiles()
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		if file.IntentID == movie.FulfillmentIntentID {
			return file, nil
		}
	}
	return nil, nil
}

// ImportPostCommitted runs after the import commits: neither the broadcast nor the
// notification can define movie availability.
func (s *Service) ImportPostCommitted(_ context.Context, file *fulfillment.ImportedMediaFile) error {
	if file == nil {
		return nil
	}
	movie, err := s.repo.GetByFulfillmentIntentID(file.IntentID)
	if err != nil || movie == nil {
		return err
	}
	movie.HasFile = true
	if err := s.repo.Update(movie); err != nil {
		return err
	}
	if s.events != nil {
		s.events.Broadcast("MovieUpdated", movie)
	}
	if s.loggerSvc != nil {
		s.loggerSvc.Info("Imports", fmt.Sprintf("Committed %s (%d) to the movie library", movie.Title, movie.Year))
	}
	if s.notificationSvc != nil {
		s.notifyImport(movie, file)
	}
	if s.postImportSync != nil {
		s.postImportSync()
	}
	return nil
}

// notifyImport sends OnUpgrade when the import replaced an earlier version of
// the movie's file, OnImport otherwise. The attempt id makes replays after a
// restart idempotent.
func (s *Service) notifyImport(movie *Movie, file *fulfillment.ImportedMediaFile) {
	payload := notificationPayload(movie)
	payload.Files = []notifications.FileInfo{{ID: file.ID, Path: file.Path, SizeBytes: file.SizeBytes}}
	payload.DedupKey = fmt.Sprintf("import:%d", file.AttemptID)
	if version, err := s.repo.CurrentQualityVersion(movie.ID); err == nil && version != nil {
		if q, ok := quality.GetQualityByID(version.QualityID); ok {
			payload.Quality = q.Name
		}
		if parsed, err := decodeMovieRelease(version.ParsedEvidence); err == nil {
			payload.Release = parsed.RawTitle
		}
	}
	eventType, subject, verb := notifications.EventTypeImport, "Movie Imported", "imported successfully"
	if replaced, err := s.repo.HasOtherQualityVersion(movie.ID, file.ID); err == nil && replaced {
		eventType, subject, verb = notifications.EventTypeUpgrade, "Movie Upgraded", "upgraded"
	}
	s.notificationSvc.Notify(eventType, subject, fmt.Sprintf("%s (%d) %s", movie.Title, movie.Year, verb), payload)
}

// GrabAdded sends OnGrab for movies only; shows notify when an episode candidate is selected.
func (s *Service) GrabAdded(_ context.Context, grab *fulfillment.GrabbedRelease) error {
	if s.notificationSvc == nil || grab == nil {
		return nil
	}
	movie, err := s.repo.GetByFulfillmentIntentID(grab.IntentID)
	if err != nil || movie == nil {
		return err
	}
	payload := notificationPayload(movie)
	payload.Release = grab.Release
	payload.DownloadClient = "qBittorrent"
	payload.DownloadID = grab.DownloadID
	payload.DedupKey = fmt.Sprintf("grab:%d", grab.AttemptID)
	s.notificationSvc.Notify(notifications.EventTypeGrab, "Movie Grabbed", fmt.Sprintf("%s (%d) was grabbed and sent to %s", movie.Title, movie.Year, payload.DownloadClient), payload)
	return nil
}

func NewService(db *database.DB, cfg *config.Config, dl downloader.Client, tmdbClient *tmdb.Client, qualitySvc *quality.Service, eventMgr *events.Manager, notificationSvc Notifier, loggerSvc *logger.Service) *Service {
	return &Service{
		repo:            NewRepository(db),
		cfg:             cfg,
		downloader:      dl,
		tmdb:            tmdbClient,
		qualitySvc:      qualitySvc,
		events:          eventMgr,
		notificationSvc: notificationSvc,
		loggerSvc:       loggerSvc,
		lastStatus:      make(map[int]string),
	}
}

func (s *Service) Add(movie *Movie, searchForMovie bool) error {
	s.setMovieDefaults(movie)
	if s.lifecycle != nil {
		created, err := s.lifecycle.Upsert(movie)
		if err != nil || !created {
			return err
		}
		s.announceAdded(movie)
		return nil
	}
	// Bare insert for services without fulfillment wiring (the Radarr handler tests); it never
	// searches or grabs.
	if err := s.validateNewMovie(movie); err != nil {
		return err
	}
	s.enrichMovieMetadata(movie)
	if err := s.repo.Create(movie); err != nil {
		return fmt.Errorf("failed to create movie: %w", err)
	}
	s.announceAdded(movie)
	return nil
}

func (s *Service) announceAdded(movie *Movie) {
	if s.events != nil {
		s.events.Broadcast("MovieAdded", movie)
	}
	if s.notificationSvc != nil {
		s.notificationSvc.Notify(notifications.EventTypeMovieAdded, "Movie Added", fmt.Sprintf("%s (%d) was added to the library", movie.Title, movie.Year), notificationPayload(movie))
	}
}

// RefreshIntake refreshes a duplicate API delivery through the lifecycle. Without lifecycle
// wiring it leaves the existing movie unchanged.
func (s *Service) RefreshIntake(movie *Movie) error {
	if s.lifecycle != nil {
		s.setMovieDefaults(movie)
		_, err := s.lifecycle.Upsert(movie)
		return err
	}
	existing, err := s.repo.GetByTmdbID(movie.TmdbID)
	if err != nil {
		return err
	}
	if existing != nil {
		*movie = *existing
	}
	return nil
}

func (s *Service) validateNewMovie(movie *Movie) error {
	existing, err := s.repo.GetByTmdbID(movie.TmdbID)
	if err != nil {
		return fmt.Errorf("failed to check existing movie: %w", err)
	}
	if existing != nil {
		return fmt.Errorf("movie with TMDb ID %d already exists", movie.TmdbID)
	}
	return nil
}

func (s *Service) enrichMovieMetadata(movie *Movie) {
	if s.tmdb == nil {
		return
	}

	details, err := s.tmdb.GetMovieDetails(movie.TmdbID)
	if err != nil {
		if s.loggerSvc != nil {
			s.loggerSvc.Warn("Movies", fmt.Sprintf("Failed to fetch TMDb details for %d: %v", movie.TmdbID, err))
		} else {
			log.Printf("Warning: Failed to fetch TMDb details for %d: %v", movie.TmdbID, err)
		}
		return
	}

	movie.Title = details.Title
	movie.Overview = details.Overview
	movie.PosterPath = details.PosterPath
	movie.IsAvailable = details.Status == "Released"
	applyIdentity(movie, details, time.Now())
}

func (s *Service) SyncIdentity(ctx context.Context, tmdbID int) error {
	if s.tmdb == nil {
		return fmt.Errorf("tmdb client not configured")
	}
	movie, err := s.repo.GetByTmdbID(tmdbID)
	if err != nil {
		return err
	}
	if movie == nil {
		return fmt.Errorf("movie with TMDb ID %d not found", tmdbID)
	}
	details, err := s.tmdb.GetMovieDetailsContext(ctx, tmdbID)
	if err != nil {
		return fmt.Errorf("fetch tmdb identity for %d: %w", tmdbID, err)
	}
	now := time.Now()
	if s.lifecycle != nil {
		now = s.lifecycle.clock.Now()
	}
	applyIdentity(movie, details, now)
	return s.repo.UpdateIdentity(movie)
}

func (s *Service) setMovieDefaults(movie *Movie) {
	if movie.RootFolderPath == "" {
		movie.RootFolderPath = s.cfg.MediaPaths().MoviesPath
	}
	if movie.QualityProfileID == 0 {
		movie.QualityProfileID = defaultQualityProfileID
	}
}

func (s *Service) attemptMovieIDSet() map[int]struct{} {
	out := map[int]struct{}{}
	if s.lifecycle == nil || s.lifecycle.fulfillmentRepo == nil {
		return out
	}
	attempts, err := s.lifecycle.fulfillmentRepo.ListAttemptsWithDownloaderHash()
	if err != nil {
		return out
	}
	for _, attempt := range attempts {
		if attempt.DownloaderHash == "" || fulfillment.IsTerminal(attempt.State.State()) {
			continue
		}
		if movie, err := s.repo.GetByFulfillmentIntentID(attempt.IntentID); err == nil && movie != nil {
			out[movie.ID] = struct{}{}
		}
	}
	return out
}

// canonicalImportedIntents returns the intents with a committed import. Linked-movie
// availability derives only from this, never from the has_file column.
func (s *Service) canonicalImportedIntents() map[int64]struct{} {
	out := map[int64]struct{}{}
	files, err := fulfillment.NewRepository(s.repo.db.DB).ListImportedMediaFiles()
	if err != nil {
		return out
	}
	for _, f := range files {
		out[f.IntentID] = struct{}{}
	}
	return out
}

// available: a linked movie is available only with a committed canonical import, so a stale
// has_file never reads as Available. Unlinked movies (no fulfillment intent) still use has_file.
func (s *Service) available(m *Movie, importedIntents map[int64]struct{}) bool {
	if m == nil {
		return false
	}
	if m.FulfillmentIntentID != 0 {
		_, ok := importedIntents[m.FulfillmentIntentID]
		return ok
	}
	return m.HasFile
}

// Get degrades the status to Unknown when the download queue cannot be read.
func (s *Service) Get(id int) (*Movie, error) {
	movie, err := s.repo.Get(id)
	if err != nil || movie == nil {
		return movie, err
	}

	// A stale has_file must never surface as Available for a linked movie.
	importedIntents := s.canonicalImportedIntents()
	available := s.available(movie, importedIntents)
	if movie.HasFile != available {
		movie.HasFile = available
	}

	queue, hashToMovieID, qerr := s.GetQueue()
	if qerr != nil {
		s.logErr("Get: failed to read download queue: %v", qerr)
		attemptSet := s.attemptMovieIDSet()
		switch {
		case available:
			movie.Status = downloadedStatus(movie)
		case func() bool { _, ok := attemptSet[movie.ID]; return ok }():
			movie.Status = StatusUnknown
		default:
			movie.Status = missingStatus(movie)
		}
	} else {
		movie.Status = s.calculateStatus(movie, queue, hashToMovieID, available)
	}
	if s.lifecycle != nil {
		s.lifecycle.Project(movie)
	}

	s.mu.Lock()
	s.lastStatus[movie.ID] = movie.Status
	s.mu.Unlock()

	return movie, nil
}

// Timeline neither contacts the downloader nor mutates scheduling state.
func (s *Service) Timeline(id int) (*Timeline, error) {
	movie, err := s.repo.Get(id)
	if err != nil || movie == nil {
		return nil, err
	}
	if movie.FulfillmentIntentID == 0 {
		return &Timeline{}, nil
	}
	repo := fulfillment.NewRepository(s.repo.db.DB)
	intent, err := repo.GetIntent(movie.FulfillmentIntentID)
	if err != nil {
		return nil, err
	}
	searches, err := repo.ListQueryAttemptsByIntent(intent.ID)
	if err != nil {
		return nil, err
	}
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil {
		return nil, err
	}
	transitions, err := repo.ListTransitionsByEntity(fulfillment.EntityIntent, intent.ID)
	if err != nil {
		return nil, err
	}
	for _, attempt := range attempts {
		history, err := repo.ListTransitionsByEntity(fulfillment.EntityAttempt, attempt.ID)
		if err != nil {
			return nil, err
		}
		transitions = append(transitions, history...)
	}
	files, err := repo.ListImportedMediaFiles()
	if err != nil {
		return nil, err
	}
	imports := make([]*fulfillment.ImportedMediaFile, 0)
	for _, file := range files {
		if file.IntentID == intent.ID {
			imports = append(imports, file)
		}
	}
	retry, err := repo.GetRetryState(intent.ID)
	if err != nil && !errors.Is(err, fulfillment.ErrNotFound) {
		return nil, err
	}
	return &Timeline{Intent: intent, Searches: searches, Attempts: attempts, Imports: imports, Transitions: transitions, Retry: retry}, nil
}

func (s *Service) GetByTmdbID(tmdbID int) (*Movie, error) {
	return s.repo.GetByTmdbID(tmdbID)
}

// List degrades in-flight movies to Unknown instead of failing when the download queue cannot be read.
func (s *Service) List() ([]Movie, error) {
	movies, err := s.repo.List()
	if err != nil {
		return nil, err
	}

	importedIntents := s.canonicalImportedIntents()
	queue, hashToMovieID, qerr := s.GetQueue()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range movies {
		available := s.available(&movies[i], importedIntents)
		if movies[i].HasFile != available {
			movies[i].HasFile = available
		}
		var status string
		if qerr != nil {
			attemptSet := s.attemptMovieIDSet()
			switch {
			case available:
				status = downloadedStatus(&movies[i])
			case func() bool { _, ok := attemptSet[movies[i].ID]; return ok }():
				status = StatusUnknown
			default:
				status = missingStatus(&movies[i])
			}
		} else {
			status = s.calculateStatus(&movies[i], queue, hashToMovieID, available)
		}
		movies[i].Status = status
		if s.lifecycle != nil {
			s.lifecycle.Project(&movies[i])
		}
		s.lastStatus[movies[i].ID] = status
	}
	if qerr != nil {
		s.logErr("List: failed to read download queue: %v", qerr)
	}

	return movies, nil
}

// RemovalPreview creates a durable, stale-protected destructive-action summary.
func (s *Service) RemovalPreview(id int, options RemovalOptions) (*RemovalOperation, error) {
	if s.removal == nil {
		return nil, fmt.Errorf("movie removal unavailable: fulfillment lifecycle is not configured")
	}
	return s.removal.Preview(id, options)
}

func (s *Service) ExecuteRemoval(ctx context.Context, id int64, token string) (*RemovalOperation, error) {
	if s.removal == nil {
		return nil, fmt.Errorf("movie removal unavailable: fulfillment lifecycle is not configured")
	}
	return s.removal.Execute(ctx, id, token)
}

func (s *Service) SearchMetadata(query string) ([]tmdb.MovieResult, error) {
	if s.tmdb == nil {
		return nil, fmt.Errorf("tmdb client not configured")
	}

	results, err := s.tmdb.SearchMovies(query)
	if err != nil {
		return nil, err
	}

	return results.Results, nil
}

// LookupMetadata fetches movie metadata by term (tmdb:ID or title).
func (s *Service) LookupMetadata(term string) ([]tmdb.MovieResult, error) {
	if s.tmdb == nil {
		return nil, fmt.Errorf("tmdb client not configured")
	}

	if strings.HasPrefix(term, "tmdb:") {
		idStr := strings.TrimPrefix(term, "tmdb:")
		id, err := strconv.Atoi(idStr)
		if err != nil {
			return nil, fmt.Errorf("invalid tmdb id: %s", idStr)
		}

		details, err := s.tmdb.GetMovieDetails(id)
		if err != nil {
			return nil, err
		}

		return []tmdb.MovieResult{
			{
				ID:         details.ID,
				Title:      details.Title,
				Year:       details.ReleaseDate,
				PosterPath: details.PosterPath,
				Overview:   details.Overview,
			},
		}, nil
	}

	return s.SearchMetadata(term)
}

func (s *Service) GetQueue() ([]downloader.Torrent, map[string]int, error) {
	if s.downloader == nil {
		// Without a client the queue is unknown; an empty queue would fabricate "Download Missing".
		return nil, nil, fmt.Errorf("download client not configured")
	}

	torrents, err := s.downloader.List(context.Background(), downloader.ListFilter{})
	if err != nil {
		return nil, nil, err
	}

	// Only active attempts count: finished, superseded and cancelled torrents stay in the client
	// (paused or seeding), and reporting them would keep Seerr showing the movie as downloading.
	hashToMovieID := make(map[string]int)
	if s.lifecycle != nil && s.lifecycle.fulfillmentRepo != nil {
		if attempts, err := s.lifecycle.fulfillmentRepo.ListAttemptsWithDownloaderHash(); err == nil {
			for _, attempt := range attempts {
				if attempt.DownloaderHash == "" || fulfillment.IsTerminal(attempt.State.State()) {
					continue
				}
				movie, err := s.repo.GetByFulfillmentIntentID(attempt.IntentID)
				if err != nil || movie == nil {
					continue
				}
				hashToMovieID[strings.ToLower(attempt.DownloaderHash)] = movie.ID
			}
		}
	}

	results := make([]downloader.Torrent, 0, len(torrents))
	for _, t := range torrents {
		if movieID := hashToMovieID[strings.ToLower(t.Hash)]; movieID > 0 {
			results = append(results, t)
		}
	}
	return results, hashToMovieID, nil
}

func queueStatus(t downloader.Torrent) string {
	switch t.State {
	case downloader.StateDownloading:
		return StatusDownloading
	case downloader.StateStalled:
		return StatusStalled
	case downloader.StatePaused:
		return StatusPaused
	case downloader.StateMetadata:
		return StatusMetadataPending
	case downloader.StateChecking:
		return StatusChecking
	case downloader.StateMoving:
		return StatusMoving
	case downloader.StateAllocating:
		return StatusAllocating
	case downloader.StateError:
		return StatusError
	default:
		return StatusQueued
	}
}

// calculateStatus performs no I/O. A completed but unverified torrent always has HasFile=false.
func (s *Service) calculateStatus(m *Movie, queue []downloader.Torrent, hashToMovieID map[string]int, available bool) string {
	if available {
		return downloadedStatus(m)
	}
	for i := range queue {
		if hashToMovieID[strings.ToLower(queue[i].Hash)] == m.ID {
			if !queue[i].IsComplete() {
				return queueStatus(queue[i])
			}
			return StatusDownloadedUnverified
		}
	}
	// A movie that owns an attempt but whose torrent is absent from the queue
	// is download-missing, not merely unreleased.
	if _, ok := s.attemptMovieIDSet()[m.ID]; ok {
		return downloadMissingStatus(m)
	}
	return missingStatus(m)
}

func downloadedStatus(m *Movie) string {
	if m.Monitored {
		return StatusDownloadedMonitored
	}
	return StatusDownloadedUnmonitored
}

func missingStatus(m *Movie) string {
	if !m.IsAvailable {
		return StatusUnreleased
	}
	if m.Monitored {
		return StatusMissingMonitored
	}
	return StatusMissingUnmonitored
}

func downloadMissingStatus(m *Movie) string {
	if m.Monitored {
		return StatusDownloadMissingMonitored
	}
	return StatusDownloadMissingUnmonitored
}

func (s *Service) markQueueUnknown() {
	movies, err := s.repo.List()
	if err != nil {
		s.logErr("SyncQueue: failed to list movies for degraded state: %v", err)
		return
	}
	attemptMovieIDs := s.attemptMovieIDSet()
	importedIntents := s.canonicalImportedIntents()
	var broadcasts []*Movie
	s.mu.Lock()
	for i := range movies {
		m := &movies[i]
		if s.available(m, importedIntents) {
			continue
		}
		if _, ok := attemptMovieIDs[m.ID]; !ok {
			continue
		}
		if s.lastStatus[m.ID] != StatusUnknown {
			s.lastStatus[m.ID] = StatusUnknown
			m.Status = StatusUnknown
			broadcasts = append(broadcasts, m)
		}
	}
	s.mu.Unlock()
	if s.events != nil {
		for _, m := range broadcasts {
			s.events.Broadcast("MovieUpdated", m)
		}
	}
}

func (s *Service) logErr(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if s.loggerSvc != nil {
		s.loggerSvc.Error("Movies", msg, nil)
	} else {
		log.Print(msg)
	}
}

// SyncQueue refreshes cached statuses and broadcasts changes. The canonical importer owns HasFile.
func (s *Service) SyncQueue() error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	queue, hashToMovieID, err := s.GetQueue()
	if err != nil {
		s.logErr("SyncQueue: failed to read download queue: %v", err)
		s.markQueueUnknown()
		return fmt.Errorf("failed to get queue: %w", err)
	}

	movies, err := s.repo.List()
	if err != nil {
		return fmt.Errorf("failed to list movies: %w", err)
	}

	// Compute and apply outside the service lock: verification performs
	// downloader and filesystem I/O that must not block Get/List/admin API.
	importedIntents := s.canonicalImportedIntents()
	var broadcasts []*Movie
	for i := range movies {
		m := &movies[i]
		status := s.calculateStatus(m, queue, hashToMovieID, s.available(m, importedIntents))

		s.mu.Lock()
		oldStatus := s.lastStatus[m.ID]
		s.lastStatus[m.ID] = status
		s.mu.Unlock()

		if status != oldStatus {
			m.Status = status
			broadcasts = append(broadcasts, m)
		}
	}

	if s.events != nil {
		for _, m := range broadcasts {
			s.events.Broadcast("MovieUpdated", m)
		}
	}

	return nil
}

func notificationPayload(m *Movie) *notifications.NotificationPayload {
	p := &notifications.NotificationPayload{
		MovieID:    m.ID,
		MovieTitle: m.Title,
		MovieYear:  m.Year,
		TmdbID:     m.TmdbID,
		MoviePath:  filepath.Join(m.RootFolderPath, m.FolderName()),
		ImdbID:     m.ImdbID,
	}
	if m.PosterPath != "" {
		p.PosterURL = tmdb.ImageBaseURL + m.PosterPath
	}
	return p
}
