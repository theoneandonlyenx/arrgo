package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/apikeys"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/events"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/library"
	"github.com/theoneandonlyenx/arrgo/internal/logger"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"

	"github.com/go-chi/chi/v5"
)

// FulfillmentSearchSource exposes discovery-only history and reservoir actions.
// It intentionally has no downloader or attempt-control surface.
type FulfillmentSearchSource interface {
	Search(context.Context, int64, fulfillment.SearchTrigger, fulfillment.Actor, string) (*fulfillment.SearchResult, error)
	Refresh(context.Context, int64, fulfillment.SearchTrigger, fulfillment.Actor, string) (*fulfillment.SearchResult, error)
	History(int64) (*fulfillment.SearchResult, error)
	ReRankStale(context.Context) (int, error)
}

type FulfillmentInterventionSource interface {
	Execute(context.Context, fulfillment.Actor, fulfillment.InterventionCommand) (*fulfillment.InterventionResult, error)
	Status(int64) (*fulfillment.Intent, bool, error)
}

// FulfillmentIntentSource exposes the durable intent list without granting
// control or direct database access to the admin handler.
type FulfillmentIntentSource interface {
	ListIntents() ([]*fulfillment.Intent, error)
}

// LibrarySource exposes non-destructive scan evidence and explicit adoption.
type LibrarySource interface {
	Health() (*library.Health, error)
	Observations(int64) ([]*library.Observation, error)
	Scan(context.Context) (*library.Scan, error)
	Adopt(int64, string) (*library.Observation, error)
}

type SeerrReconciliationSource interface {
	Reconcile(context.Context) error
}

type SeerrIntegrationSource interface {
	GetSeerrIntegration() (*fulfillment.SeerrIntegration, error)
	UpdateSeerrIntegration(fulfillment.SeerrIntegrationInput, int, time.Time) (*fulfillment.SeerrIntegration, error)
	SeerrIntegrationCredentials() (string, string, bool, error)
	SeerrIntegrationRuntimeConfig() (*fulfillment.SeerrIntegrationRuntimeConfig, error)
	RecordSeerrHealth(fulfillment.SeerrIntegrationHealth) error
	GetSeerrIntegrationHealth() (*fulfillment.SeerrIntegrationHealth, error)
	ListSeerrIntegrationDiagnostics(int) ([]fulfillment.SeerrIntegrationDiagnostic, error)
	ListSeerrIntegrationEvents(int) ([]fulfillment.SeerrIntegrationDiagnostic, error)
	AcquireSeerrIntegrationGate(time.Time, time.Duration) error
	ApplySeerrRetryAfter(time.Time, time.Duration) error
}

// QbittorrentConnectionSource exposes the singleton downloader connection.
type QbittorrentConnectionSource interface {
	GetQbittorrentConnection() (*fulfillment.QbittorrentConnection, error)
	UpdateQbittorrentConnection(fulfillment.QbittorrentConnectionInput, int, time.Time) (*fulfillment.QbittorrentConnection, error)
	QbittorrentConnectionCredentials() (fulfillment.QbittorrentCredentials, error)
	QbittorrentConnectionRuntimeConfig() (*fulfillment.QbittorrentConnectionRuntimeConfig, error)
	ListRemotePathMappings() ([]downloader.PathMapping, error)
	ReplaceRemotePathMappings([]downloader.PathMapping) ([]downloader.PathMapping, error)
	RecordQbittorrentTrackerSync(time.Time, string, string) error
}

// Handler provides private administration endpoints for the ArrGo web UI.
// These routes require session authentication and are not meant for external use.
type Handler struct {
	movieService        *movies.Service
	showsService        *shows.Service
	qualityService      *quality.Service
	settingsService     SettingsService
	apiKeys             *apikeys.Store
	indexer             *indexer.Manager
	managedIndexers     *indexer.Service
	tmdb                *tmdb.Client
	eventManager        *events.Manager
	notificationService *notifications.Service
	loggerService       *logger.Service
	config              *config.Config
	workStatus          WorkStatusSource
	downloader          DownloaderDescriptor
	reconciliation      DownloaderReconciliationSource
	fulfillmentSearch   FulfillmentSearchSource
	fulfillmentControl  FulfillmentInterventionSource
	fulfillmentIntents  FulfillmentIntentSource
	library             LibrarySource
	seerr               SeerrReconciliationSource
	seerrIntegration    SeerrIntegrationSource
	qbittorrent         QbittorrentConnectionSource
	statPath            func(string) error // overridden in tests
	wanted              WantedSource
	layout              layoutSources
}

func (h *Handler) SetShows(service *shows.Service) {
	h.showsService = service
}

func (h *Handler) SetFulfillmentIntervention(source FulfillmentInterventionSource) {
	h.fulfillmentControl = source
}

func (h *Handler) SetFulfillmentIntents(source FulfillmentIntentSource) {
	h.fulfillmentIntents = source
}

func (h *Handler) SetLibrary(source LibrarySource) { h.library = source }

func (h *Handler) SetSeerrReconciliation(source SeerrReconciliationSource) {
	h.seerr = source
}
func (h *Handler) SetSeerrIntegration(source SeerrIntegrationSource) {
	h.seerrIntegration = source
}
func (h *Handler) SetQbittorrentConnection(source QbittorrentConnectionSource) {
	h.qbittorrent = source
}

type SettingsService interface {
	Get(key string) (string, error)
	Set(key, value string) error
}

// SetAPIKeys must be called before RegisterRoutes to serve API-key management.
func (h *Handler) SetAPIKeys(store *apikeys.Store) { h.apiKeys = store }

type DownloaderDescriptor interface {
	Name() string
	Capabilities() downloader.Capabilities
}

// DownloaderReconciliationSource exposes durable downloader health and the
// safe, observation-only reconciliation action for the admin UI.
type DownloaderReconciliationSource interface {
	DownloaderHealth() (*fulfillment.DownloaderHealth, error)
	Reconcile(context.Context) error
}

func New(movieSvc *movies.Service, qualitySvc *quality.Service, settingsSvc SettingsService, idx *indexer.Manager, tmdbClient *tmdb.Client, eventMgr *events.Manager, notificationSvc *notifications.Service, loggerSvc *logger.Service, cfg *config.Config, workStatus WorkStatusSource, dl DownloaderDescriptor, reconciliation ...DownloaderReconciliationSource) *Handler {
	return newHandler(movieSvc, qualitySvc, settingsSvc, idx, nil, tmdbClient, eventMgr, notificationSvc, loggerSvc, cfg, workStatus, dl, reconciliation...)
}

// NewWithManagedIndexers serves the indexer admin routes from the SQLite-backed service; idx still feeds movie search.
func NewWithManagedIndexers(movieSvc *movies.Service, qualitySvc *quality.Service, settingsSvc SettingsService, idx *indexer.Manager, managedIndexers *indexer.Service, tmdbClient *tmdb.Client, eventMgr *events.Manager, notificationSvc *notifications.Service, loggerSvc *logger.Service, cfg *config.Config, workStatus WorkStatusSource, dl DownloaderDescriptor, reconciliation ...DownloaderReconciliationSource) *Handler {
	return newHandler(movieSvc, qualitySvc, settingsSvc, idx, managedIndexers, tmdbClient, eventMgr, notificationSvc, loggerSvc, cfg, workStatus, dl, reconciliation...)
}

// NewWithManagedIndexersAndSearch also enables the fulfillment search and reservoir routes.
func NewWithManagedIndexersAndSearch(movieSvc *movies.Service, qualitySvc *quality.Service, settingsSvc SettingsService, idx *indexer.Manager, managedIndexers *indexer.Service, tmdbClient *tmdb.Client, eventMgr *events.Manager, notificationSvc *notifications.Service, loggerSvc *logger.Service, cfg *config.Config, workStatus WorkStatusSource, dl DownloaderDescriptor, reconciliation DownloaderReconciliationSource, search FulfillmentSearchSource) *Handler {
	h := newHandler(movieSvc, qualitySvc, settingsSvc, idx, managedIndexers, tmdbClient, eventMgr, notificationSvc, loggerSvc, cfg, workStatus, dl, reconciliation)
	h.fulfillmentSearch = search
	return h
}

func newHandler(movieSvc *movies.Service, qualitySvc *quality.Service, settingsSvc SettingsService, idx *indexer.Manager, managedIndexers *indexer.Service, tmdbClient *tmdb.Client, eventMgr *events.Manager, notificationSvc *notifications.Service, loggerSvc *logger.Service, cfg *config.Config, workStatus WorkStatusSource, dl DownloaderDescriptor, reconciliation ...DownloaderReconciliationSource) *Handler {
	h := &Handler{
		movieService:        movieSvc,
		qualityService:      qualitySvc,
		settingsService:     settingsSvc,
		indexer:             idx,
		managedIndexers:     managedIndexers,
		tmdb:                tmdbClient,
		eventManager:        eventMgr,
		notificationService: notificationSvc,
		loggerService:       loggerSvc,
		config:              cfg,
		workStatus:          workStatus,
		downloader:          dl,
	}
	if len(reconciliation) > 0 {
		h.reconciliation = reconciliation[0]
	}
	return h
}

// RegisterRoutes expects r to be wrapped in the session-auth middleware.
func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/version", h.handleVersion)

	r.Get("/indexer/search", h.handleIndexerSearch)
	r.Get("/indexer/search/normalized", h.handleNormalizedIndexerSearch)
	r.Get("/indexer/list", h.handleListIndexers)
	r.Route("/indexers", func(r chi.Router) {
		r.Get("/defaults", h.handleIndexerDefaults)
		r.Get("/", h.handleManagedIndexers)
		r.Post("/", h.handleCreateManagedIndexer)
		r.Put("/{id}", h.handleUpdateManagedIndexer)
		r.Delete("/{id}", h.handleDeleteManagedIndexer)
		r.Post("/{id}/test", h.handleTestManagedIndexer)
	})
	r.Get("/fulfillment/intents", h.handleFulfillmentIntents)
	r.Route("/fulfillment/intents/{id}", func(r chi.Router) {
		r.Get("/search-history", h.handleSearchHistory)
		r.Get("/reservoir", h.handleCandidateReservoir)
		r.Post("/search", h.handleFulfillmentSearch)
		r.Post("/refresh", h.handleFulfillmentRefresh)
		r.Post("/interventions", h.handleFulfillmentIntervention)
		r.Get("/status", h.handleFulfillmentStatus)
	})
	r.Get("/wanted/cutoff", h.handleWantedCutoff)
	r.Post("/wanted/cutoff/search", h.handleWantedCutoffSearch)

	r.Route("/movie", func(r chi.Router) {
		r.Get("/", h.handleListMovies)
		r.Post("/", h.handleAddMovie)
		r.Get("/lookup", h.handleMovieLookup)
		r.Get("/{id}/timeline", h.handleMovieTimeline)
		r.Get("/{id}/operations", h.handleMovieOperations)
		r.Post("/{id}/operations/{action}", h.handleMovieOperation)
		r.Post("/{id}/removal-preview", h.handleMovieRemovalPreview)
		r.Get("/{id}", h.handleGetMovie)
		r.Put("/{id}/availability", h.handleUpdateMovieAvailability)
		r.Delete("/{id}", h.handleDeleteMovie)
	})
	r.Post("/movie/removal-operations/{operationID}/execute", h.handleMovieRemovalExecute)

	r.Route("/shows", func(r chi.Router) {
		r.Get("/", h.handleListShows)
		r.Post("/", h.handleAddShow)
		r.Get("/lookup", h.handleShowLookup)
		r.Get("/{id}", h.handleGetShow)
		r.Put("/{id}", h.handleUpdateShow)
		r.Post("/{id}/monitoring", h.handleShowMonitoring)
		r.Post("/{id}/episodes/monitor", h.handleMonitorShowEpisodes)
		r.Get("/{id}/readiness", h.handleShowReadiness)
		r.Get("/{id}/timeline", h.handleShowTimeline)
		r.Get("/{id}/operations", h.handleShowOperations)
		r.Post("/{id}/cancel", h.handleCancelShow)
		r.Delete("/{id}", h.handleDeleteShow)
		r.Get("/{id}/scene-mappings", h.handleListSceneMappings)
		r.Put("/{id}/scene-mappings/{season}", h.handleSetSceneMapping)
		r.Delete("/{id}/scene-mappings/{season}", h.handleDeleteSceneMapping)
		r.Post("/{id}/seasons/{season}/cancel", h.handleCancelSeason)
		r.Get("/{id}/seasons/{season}/episodes/{episode}/operations", h.handleEpisodeOperations)
		r.Post("/{id}/seasons/{season}/episodes/{episode}/operations/{action}", h.handleEpisodeOperation)
	})

	r.Get("/downloads", h.handleMovieDownloads)

	r.Route("/custom-formats", func(r chi.Router) {
		r.Get("/", h.handleListCustomFormats)
		r.Post("/", h.handleCreateCustomFormat)
		r.Post("/import", h.handleImportCustomFormats)
		r.Get("/{id}", h.handleGetCustomFormat)
		r.Put("/{id}", h.handleUpdateCustomFormat)
		r.Delete("/{id}", h.handleDeleteCustomFormat)
		r.Get("/{id}/export", h.handleExportCustomFormat)
	})
	r.Get("/quality-definitions", h.handleListQualitySizes)
	r.Put("/quality-definitions", h.handleUpdateQualitySizes)
	r.Route("/quality-profiles", func(r chi.Router) {
		r.Get("/", h.handleListQualityProfiles)
		r.Post("/", h.handleCreateQualityProfile)
		r.Get("/definitions", h.handleGetQualityDefinitions)
		r.Get("/{id}", h.handleGetQualityProfile)
		r.Put("/{id}", h.handleUpdateQualityProfile)
		r.Delete("/{id}", h.handleDeleteQualityProfile)
	})

	r.Route("/settings", func(r chi.Router) {
		r.Get("/api-key", h.handleGetAPIKey)
		r.Post("/api-key/regenerate", h.handleRegenerateAPIKey)
		r.Get("/api-keys", h.handleListAPIKeys)
		r.Post("/api-keys", h.handleCreateAPIKey)
		r.Post("/api-keys/bootstrap", h.handleBootstrapAPIKey)
		r.Post("/api-keys/{id}/revoke", h.handleRevokeAPIKey)
		r.Get("/media", h.handleGetMediaSettings)
		r.Put("/media", h.handleUpdateMediaSettings)
		r.Get("/tmdb", h.handleGetTMDBSettings)
		r.Put("/tmdb", h.handleUpdateTMDBSettings)
		r.Get("/availability", h.handleGetAvailabilitySettings)
		r.Put("/availability", h.handleUpdateAvailabilitySettings)
		r.Post("/setup-complete", h.handleSetupComplete)
	})

	r.Route("/notification", func(r chi.Router) {
		r.Get("/", h.handleListNotifications)
		r.Post("/", h.handleCreateNotification)
		r.Post("/test", h.handleTestNotification)
		r.Get("/{id}", h.handleGetNotification)
		r.Post("/{id}/dispatch", h.handleDispatchNotification)
		r.Put("/{id}", h.handleUpdateNotification)
		r.Delete("/{id}", h.handleDeleteNotification)
	})

	r.Get("/system/logs", h.GetLogs)

	r.Get("/work", h.handleListWork)
	r.Route("/library", func(r chi.Router) {
		r.Get("/health", h.handleLibraryHealth)
		r.Post("/scan", h.handleLibraryScan)
		r.Get("/scans/{id}/observations", h.handleLibraryObservations)
		r.Post("/observations/{id}/adopt", h.handleLibraryAdopt)
	})

	r.Get("/downloader/capabilities", h.handleDownloaderCapabilities)
	r.Get("/downloader/health", h.handleDownloaderHealth)
	r.Post("/downloader/reconcile", h.handleDownloaderReconcile)
	r.Post("/seerr/reconcile", h.handleSeerrReconcile)
	r.Get("/seerr", h.handleSeerrIntegration)
	r.Put("/seerr", h.handleUpdateSeerrIntegration)
	r.Post("/seerr/test", h.handleTestSeerrIntegration)
	r.Get("/seerr/diagnostics", h.handleSeerrDiagnostics)
	r.Get("/seerr/events", h.handleSeerrEvents)
	r.Get("/qbittorrent", h.handleQbittorrentConnection)
	r.Put("/qbittorrent", h.handleUpdateQbittorrentConnection)
	r.Post("/qbittorrent/test", h.handleTestQbittorrentConnection)
	r.Get("/downloader/path-mappings", h.handleListPathMappings)
	r.Put("/downloader/path-mappings", h.handleReplacePathMappings)
	r.Get("/downloader/path-check", h.handlePathCheck)
	h.registerNamingRoutes(r)
	h.registerRootFolderRoutes(r)
	h.registerRenameRoutes(r)
	h.registerBackupRoutes(r)
}

func renderJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	val := reflect.ValueOf(v)
	if val.Kind() == reflect.Slice && val.IsNil() {
		w.Write([]byte("[]"))
		return
	}
	if err := json.NewEncoder(w).Encode(v); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
