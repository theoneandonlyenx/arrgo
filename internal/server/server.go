package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/api/admin"
	authapi "github.com/theoneandonlyenx/arrgo/internal/api/auth"
	importlistsapi "github.com/theoneandonlyenx/arrgo/internal/api/importlists"
	"github.com/theoneandonlyenx/arrgo/internal/api/intake"
	subtitlesapi "github.com/theoneandonlyenx/arrgo/internal/api/subtitles"
	"github.com/theoneandonlyenx/arrgo/internal/apikeys"
	auth_internal "github.com/theoneandonlyenx/arrgo/internal/auth"
	"github.com/theoneandonlyenx/arrgo/internal/backup"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/events"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/importlists"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/library"
	"github.com/theoneandonlyenx/arrgo/internal/logger"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/naming"
	"github.com/theoneandonlyenx/arrgo/internal/naming/resolver"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
	"github.com/theoneandonlyenx/arrgo/internal/push"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/rename"
	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
	"github.com/theoneandonlyenx/arrgo/internal/seerr"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
	"github.com/theoneandonlyenx/arrgo/internal/subtitles"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
	"github.com/theoneandonlyenx/arrgo/internal/wanted"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

type Server struct {
	cfg             *config.Config
	db              *database.DB
	indexer         *indexer.Manager
	managedIndexers *indexer.Service
	downloader      downloader.Client
	movieService    *movies.Service
	showService     *shows.Service
	qualityService  *quality.Service
	settingsService interface {
		Get(key string) (string, error)
		Set(key, value string) error
	}
	apiKeys             *apikeys.Store
	userService         *auth_internal.UserService
	sessionService      *auth_internal.SessionService
	router              *chi.Mux
	server              *http.Server
	tmdb                *tmdb.Client
	eventManager        *events.Manager
	notificationService *notifications.Service
	pushService         *push.Service
	loggerService       *logger.Service
	workStatus          admin.WorkStatusSource
	reconciliation      admin.DownloaderReconciliationSource
	fulfillmentControl  admin.FulfillmentInterventionSource
	fulfillmentWork     *fulfillment.Scheduler
	library             admin.LibrarySource
	libraryImport       admin.LibraryImportSource
	wanted              admin.WantedSource
	seerr               admin.SeerrReconciliationSource
	subtitles           *subtitles.Service
	migration           admin.MigrationSource
	rootFolders         *rootfolders.Service
	namingStore         *naming.Store
	backups             *backup.Service
	rename              *rename.Service
	restart             func()
}

// RootFolders returns nil when the database is unavailable.
func (s *Server) RootFolders() *rootfolders.Service { return s.rootFolders }

// Rename returns nil when the database is unavailable; the caller runs its Start.
func (s *Server) Rename() *rename.Service { return s.rename }

// Backups returns nil when the database is unavailable.
func (s *Server) Backups() *backup.Service { return s.backups }

// SetRestart sets what the restore endpoint calls once an upload is staged; it must not block.
func (s *Server) SetRestart(f func()) { s.restart = f }

// SetFulfillmentIntervention must be called before Start. The admin handler
// delegates through Server so it never builds an unregistered verifier or importer per request.
func (s *Server) SetFulfillmentIntervention(source admin.FulfillmentInterventionSource) {
	s.fulfillmentControl = source
}

// SetWanted must be called before Start.
func (s *Server) SetWanted(source admin.WantedSource) { s.wanted = source }

func (s *Server) SetLibrary(source admin.LibrarySource) { s.library = source }

// SetLibraryImport must be called before Start.
func (s *Server) SetLibraryImport(source admin.LibraryImportSource) { s.libraryImport = source }

var errLibraryUnavailable = errors.New("library reconciliation is not configured")

// lazyLibrary reads s.library per call: routes are built in New, before SetLibrary runs.
// lazyWanted reads s.wanted per call: SetWanted runs after the routes are built.
type lazyWanted struct{ s *Server }

var errWantedUnavailable = errors.New("cutoff unmet list unavailable")

func (l lazyWanted) Cutoff(kind wanted.Kind) ([]wanted.Record, error) {
	if l.s.wanted == nil {
		return nil, errWantedUnavailable
	}
	return l.s.wanted.Cutoff(kind)
}

func (l lazyWanted) SearchAll(kind wanted.Kind) (int, error) {
	if l.s.wanted == nil {
		return 0, errWantedUnavailable
	}
	return l.s.wanted.SearchAll(kind)
}

func (l lazyWanted) Search(ctx context.Context, id int64) (bool, error) {
	if l.s.wanted == nil {
		return false, errWantedUnavailable
	}
	return l.s.wanted.Search(ctx, id)
}

type lazyLibrary struct{ s *Server }

func (l lazyLibrary) Health() (*library.Health, error) {
	if l.s.library == nil {
		return nil, errLibraryUnavailable
	}
	return l.s.library.Health()
}

func (l lazyLibrary) Observations(id int64) ([]*library.Observation, error) {
	if l.s.library == nil {
		return nil, errLibraryUnavailable
	}
	return l.s.library.Observations(id)
}

func (l lazyLibrary) Scan(ctx context.Context) (*library.Scan, error) {
	if l.s.library == nil {
		return nil, errLibraryUnavailable
	}
	return l.s.library.Scan(ctx)
}

func (l lazyLibrary) Adopt(id int64, key string) (*library.Observation, error) {
	if l.s.library == nil {
		return nil, errLibraryUnavailable
	}
	return l.s.library.Adopt(id, key)
}

// SetSeerrReconciliation expects a reconciler already registered with the durable scheduler.
func (s *Server) SetSeerrReconciliation(source admin.SeerrReconciliationSource) {
	s.seerr = source
}

func (s *Server) SetSubtitles(service *subtitles.Service) {
	if service == nil {
		return
	}
	s.subtitles = service
	s.router.Route("/api/admin/subtitles", func(r chi.Router) {
		r.Use(s.adminAuth)
		r.Use(s.DBLogger("SubtitleAPI"))
		subtitlesapi.New(service).RegisterRoutes(r)
	})
}

// SetMigration must be called before Start; it mounts the migration admin API.
func (s *Server) SetMigration(source admin.MigrationSource) {
	if source == nil {
		return
	}
	s.migration = source
	s.router.Route("/api/admin/migration", func(r chi.Router) {
		r.Use(s.adminAuth)
		r.Use(s.DBLogger("MigrationAPI"))
		admin.NewMigrationHandler(source).RegisterRoutes(r)
	})
}

func (s *Server) SetImportLists(service *importlists.Service, trakt importlists.TraktAuth) {
	if service == nil {
		return
	}
	s.router.Route("/api/admin/importlists", func(r chi.Router) {
		r.Use(s.adminAuth)
		r.Use(s.DBLogger("ImportListsAPI"))
		importlistsapi.New(service, trakt).RegisterRoutes(r)
	})
}

func (s *Server) Execute(ctx context.Context, actor fulfillment.Actor, command fulfillment.InterventionCommand) (*fulfillment.InterventionResult, error) {
	if s.fulfillmentControl == nil {
		return nil, fulfillment.ErrInterventionUnavailable
	}
	return s.fulfillmentControl.Execute(ctx, actor, command)
}

// PushRelease delegates to the intervention service set after routes exist.
func (s *Server) PushRelease(ctx context.Context, release fulfillment.PushedRelease) (*fulfillment.PushOutcome, error) {
	pusher, ok := s.fulfillmentControl.(intake.ReleasePusher)
	if !ok {
		return nil, fulfillment.ErrPushUnavailable
	}
	return pusher.PushRelease(ctx, release)
}

func (s *Server) Status(intentID int64) (*fulfillment.Intent, bool, error) {
	if s.fulfillmentControl == nil {
		return nil, false, fulfillment.ErrInterventionUnavailable
	}
	return s.fulfillmentControl.Status(intentID)
}

// ListIntents is read-only: it never creates intents or invokes the fulfillment controller.
func (s *Server) ListIntents() ([]*fulfillment.Intent, error) {
	if s.db == nil {
		return nil, fulfillment.ErrInterventionUnavailable
	}
	return fulfillment.NewRepository(s.db.DB).ListIntents()
}

// TargetResolver dispatches by the intent's media type. Either service may be nil.
func TargetResolver(movieSvc *movies.Service, showSvc *shows.Service) fulfillment.TargetResolver {
	return func(ctx context.Context, intent *fulfillment.Intent, target *indexer.Target) error {
		switch {
		case intent.MediaType == fulfillment.MediaTypeMovie && movieSvc != nil:
			return movieSvc.SearchTarget(ctx, intent, target)
		case intent.MediaType == fulfillment.MediaTypeEpisode && showSvc != nil:
			return showSvc.SearchTarget(ctx, intent, target)
		}
		return nil
	}
}

func New(cfg *config.Config, db *database.DB, idx *indexer.Manager, dl downloader.Client, movieSvc *movies.Service, qualitySvc *quality.Service, tmdbClient *tmdb.Client, settingsSvc interface {
	Get(key string) (string, error)
	Set(key, value string) error
}, userSvc *auth_internal.UserService, sessionSvc *auth_internal.SessionService, eventMgr *events.Manager, loggerSvc *logger.Service, workStatus admin.WorkStatusSource, reconciliation admin.DownloaderReconciliationSource, showSvcs ...*shows.Service) *Server {
	return newServer(cfg, db, idx, nil, dl, movieSvc, qualitySvc, tmdbClient, settingsSvc, userSvc, sessionSvc, eventMgr, loggerSvc, workStatus, reconciliation, showSvcs...)
}

// NewWithManagedIndexers makes the indexer admin routes and movie searches use the managed service.
func NewWithManagedIndexers(cfg *config.Config, db *database.DB, idx *indexer.Manager, managedIndexers *indexer.Service, dl downloader.Client, movieSvc *movies.Service, qualitySvc *quality.Service, tmdbClient *tmdb.Client, settingsSvc interface {
	Get(key string) (string, error)
	Set(key, value string) error
}, userSvc *auth_internal.UserService, sessionSvc *auth_internal.SessionService, eventMgr *events.Manager, loggerSvc *logger.Service, workStatus admin.WorkStatusSource, reconciliation admin.DownloaderReconciliationSource, showSvcs ...*shows.Service) *Server {
	return newServer(cfg, db, idx, managedIndexers, dl, movieSvc, qualitySvc, tmdbClient, settingsSvc, userSvc, sessionSvc, eventMgr, loggerSvc, workStatus, reconciliation, showSvcs...)
}

func newServer(cfg *config.Config, db *database.DB, idx *indexer.Manager, managedIndexers *indexer.Service, dl downloader.Client, movieSvc *movies.Service, qualitySvc *quality.Service, tmdbClient *tmdb.Client, settingsSvc interface {
	Get(key string) (string, error)
	Set(key, value string) error
}, userSvc *auth_internal.UserService, sessionSvc *auth_internal.SessionService, eventMgr *events.Manager, loggerSvc *logger.Service, workStatus admin.WorkStatusSource, reconciliation admin.DownloaderReconciliationSource, showSvcs ...*shows.Service) *Server {
	s := &Server{
		cfg:             cfg,
		db:              db,
		indexer:         idx,
		managedIndexers: managedIndexers,
		downloader:      dl,
		movieService:    movieSvc,
		qualityService:  qualitySvc,
		settingsService: settingsSvc,
		userService:     userSvc,
		sessionService:  sessionSvc,
		router:          chi.NewRouter(),
		tmdb:            tmdbClient,
		eventManager:    eventMgr,
		loggerService:   loggerSvc,
		workStatus:      workStatus,
	}
	if reconciliation != nil {
		s.reconciliation = reconciliation
	}
	if db != nil {
		s.apiKeys = apikeys.NewStore(db.DB)
		if settingsSvc != nil {
			if legacy, err := settingsSvc.Get(settings.KeyAPIKey); err != nil {
				log.Printf("Warning: Failed to read the legacy API key: %v", err)
			} else if err := s.apiKeys.MigrateLegacy(context.Background(), legacy); err != nil {
				log.Printf("Warning: Failed to migrate the legacy API key: %v", err)
			}
		}
	}
	if len(showSvcs) > 0 {
		s.showService = showSvcs[0]
	}
	if scheduler, ok := workStatus.(*fulfillment.Scheduler); ok && scheduler != nil && movieSvc != nil && managedIndexers != nil && qualitySvc != nil && db != nil {
		repo := fulfillment.NewRepository(db.DB)
		engine := fulfillment.NewEngine(repo, fulfillment.RealClock{}, eventMgr)
		search, err := fulfillment.NewSearchService(repo, engine, managedIndexers, qualitySvc, fulfillment.RealClock{}, fulfillment.DefaultSourceReliabilityPolicy())
		if err == nil {
			search.SetTargetResolver(TargetResolver(movieSvc, s.showService))
			err = movieSvc.ConfigureFulfillment(engine, scheduler, search, fulfillment.RealClock{})
		}
		if err != nil {
			log.Printf("Movie lifecycle unavailable: %v", err)
		} else {
			s.fulfillmentWork = scheduler
		}
	}

	if db != nil {
		s.notificationService = notifications.NewService(db.DB)
		s.subscribeNotifications(eventMgr, showSvcs)
		if ps, err := push.NewService(db.DB); err != nil {
			log.Printf("Phone notifications unavailable: %v", err)
		} else {
			s.pushService = ps
		}
		repo := fulfillment.NewRepository(db.DB)
		remote := seerr.NewManagedClient(repo, nil)
		if movieSvc != nil {
			movieSvc.ConfigureSeerrCancellation(remote)
		}
		for _, svc := range showSvcs {
			if svc != nil {
				svc.ConfigureRemoval(dl, remote)
			}
		}
		if scheduler, ok := workStatus.(*fulfillment.Scheduler); ok && scheduler != nil {
			reconciler, err := fulfillment.NewSeerrReconciler(repo, fulfillment.RealClock{}, remote, time.Minute)
			if err != nil {
				log.Printf("Seerr reconciliation unavailable: %v", err)
			} else if err := reconciler.Register(scheduler); err != nil {
				log.Printf("Seerr reconciliation unavailable: %v", err)
			} else {
				s.seerr = reconciler
			}
		}
	}

	if db != nil {
		s.rootFolders = rootfolders.New(db, cfg.MediaPaths)
		if err := s.rootFolders.SyncDefaults(context.Background()); err != nil {
			log.Printf("Root folders unavailable: %v", err)
		}
		s.rename = rename.New(db, resolver.New(db, settingsSvc.Get), s.rootFolders)
		s.namingStore = &naming.Store{Get: settingsSvc.Get, Set: settingsSvc.Set}
		if svc, err := backup.New(db.DB, cfg.Database.Path, settingsSvc, fulfillment.RealClock{}); err != nil {
			log.Printf("Backups unavailable: %v", err)
		} else {
			s.backups = svc
		}
	}

	s.setupMiddleware()
	s.setupRoutes()

	return s
}

// Push returns nil when the database is unavailable.
func (s *Server) Push() *push.Service { return s.pushService }

func (s *Server) Handler() http.Handler {
	return s.router
}

func (s *Server) setupMiddleware() {
	s.router.Use(normalizeArrPath)
	s.router.Use(middleware.RequestID)
	s.router.Use(middleware.RealIP)
	s.router.Use(middleware.Logger)
	s.router.Use(middleware.Recoverer)
	s.router.Use(middleware.Timeout(60 * time.Second))
}

func (s *Server) setupRoutes() {
	filesDir := s.findWebRoot()
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
	s.router.Handle("/static/*", http.StripPrefix("/static/", http.FileServer(http.Dir(filesDir))))

	// A service worker only controls paths under its own URL, so it must be
	// served from the root rather than /static/. no-cache lets updates land.
	s.router.Get("/sw.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/javascript")
		http.ServeFile(w, r, filepath.Join(filesDir, "sw.js"))
	})

	// no-cache so a phone never keeps an old page pointing at a removed bundle.
	s.router.Get("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, filepath.Join(filesDir, "index.html"))
	})

	// iOS asks for its home-screen icon at these root paths, whatever the
	// page links to.
	for path, file := range map[string]string{
		"/apple-touch-icon.png":             "icon-180.png",
		"/apple-touch-icon-precomposed.png": "icon-180.png",
		"/favicon.ico":                      "favicon-32.png",
	} {
		s.router.Get(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			http.ServeFile(w, r, filepath.Join(filesDir, file))
		})
	}

	s.router.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	// Seerr emits Radarr/Sonarr UI links ("Open in Radarr", "Open in Sonarr")
	// from the configured server hostname; map them into ArrGo's own SPA.
	s.router.Get("/movie/{idOrSlug}", s.handleMovieRedirect)
	s.router.Get("/series/{idOrSlug}", s.handleShowRedirect)

	s.mountArrAPIs()

	s.router.Route("/api", func(r chi.Router) {
		r.Route("/auth", func(r chi.Router) {
			authHandler := authapi.New(s.userService, s.sessionService)
			authHandler.SetupPending = s.setupPending
			authHandler.RegisterRoutes(r)
		})

		r.Route("/admin", func(r chi.Router) {
			r.Use(s.adminAuth)
			r.Use(s.DBLogger("AdminAPI"))
			r.Get("/ws", s.eventManager.ServeWS)
			if s.pushService != nil {
				r.Route("/push", s.pushService.RegisterRoutes)
			}

			var search admin.FulfillmentSearchSource
			if service := s.fulfillmentSearch(); service != nil {
				search = service
			}
			adminAPI := admin.NewWithManagedIndexersAndSearch(s.movieService, s.qualityService, s.settingsService, s.indexer, s.managedIndexers, s.tmdb, s.eventManager, s.notificationService, s.loggerService, s.cfg, s.workStatus, s.downloader, s.reconciliation, search)
			adminAPI.SetAPIKeys(s.apiKeys)
			adminAPI.SetFulfillmentIntervention(s)
			adminAPI.SetShows(s.showService)
			adminAPI.SetFulfillmentIntents(s)
			adminAPI.SetLibrary(lazyLibrary{s})
			adminAPI.SetWanted(lazyWanted{s})
			adminAPI.SetSeerrReconciliation(s.seerr)
			if s.db != nil {
				adminAPI.SetSeerrIntegration(fulfillment.NewRepository(s.db.DB))
				adminAPI.SetQbittorrentConnection(fulfillment.NewRepository(s.db.DB))
			}
			if s.rootFolders != nil {
				adminAPI.SetRootFolders(s.rootFolders)
			}
			if s.namingStore != nil {
				adminAPI.SetNaming(s.namingStore)
			}
			if s.rename != nil {
				adminAPI.SetRename(s.rename)
			}
			if s.backups != nil {
				adminAPI.SetBackups(s.backups, func() {
					if s.restart != nil {
						s.restart()
					}
				})
			}
			adminAPI.RegisterRoutes(r)
			admin.RegisterLibraryImportRoutes(r, func() admin.LibraryImportSource { return s.libraryImport })
		})
	})
}

// fulfillmentSearch returns nil when indexers, quality profiles or the database are missing.
func (s *Server) fulfillmentSearch() *fulfillment.SearchService {
	if s.db == nil || s.managedIndexers == nil || s.qualityService == nil {
		return nil
	}
	version, minimum, halfLife, maximum, err := s.cfg.SourceReliability.ReliabilitySettings()
	if err != nil {
		return nil
	}
	repo := fulfillment.NewRepository(s.db.DB)
	engine := fulfillment.NewEngine(repo, fulfillment.RealClock{}, s.eventManager)
	service, err := fulfillment.NewSearchService(repo, engine, s.managedIndexers, s.qualityService, fulfillment.RealClock{}, fulfillment.SourceReliabilityPolicy{Version: version, MinimumSamples: minimum, HalfLife: halfLife, MaxAdjustment: maximum})
	if err != nil {
		return nil
	}
	service.SetTargetResolver(TargetResolver(s.movieService, s.showService))
	return service
}

// setupPending reports whether the setup screen is unfinished or a setting it collects is missing.
func (s *Server) setupPending() bool {
	for _, key := range []string{settings.KeySetupCompleted, settings.KeyTMDBAPIKey, settings.KeyMoviesPath, settings.KeyShowsPath} {
		if value, err := s.settingsService.Get(key); err != nil || value == "" {
			return true
		}
	}
	return false
}

// apiKeyMiddleware authenticates a scoped key and enforces the route group
// chosen by scope for this request. It is the only API-key authorizer.
func (s *Server) apiKeyMiddleware(scope func(*http.Request) apikeys.Scope) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !s.authorizeAPIKey(w, r, scope(r)) {
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// adminAuth keeps the existing session/cookie login and also accepts a scoped
// key: admin for every method, read for GET and HEAD only.
func (s *Server) adminAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.sessionService != nil {
			if session, ok := s.sessionService.FromRequest(r); ok {
				next.ServeHTTP(w, r.WithContext(auth_internal.WithUserID(r.Context(), session.UserID)))
				return
			}
		}
		allowed := []apikeys.Scope{apikeys.ScopeAdmin}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if !readScopeDenied(r.URL.Path) {
				allowed = append(allowed, apikeys.ScopeRead)
			}
		}
		if !s.authorizeAPIKey(w, r, allowed...) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

// readScopeDenied keeps a widget-style read key away from routes that can
// expose secrets or stream all events. An admin key still passes.
func readScopeDenied(path string) bool {
	path = strings.ToLower(strings.TrimRight(path, "/"))
	for _, prefix := range []string{
		"/api/admin/backups",
		"/api/admin/settings/api-key",
		"/api/admin/settings/api-keys",
		"/api/admin/system/logs",
		"/api/admin/ws",
	} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

func (s *Server) authorizeAPIKey(w http.ResponseWriter, r *http.Request, allowed ...apikeys.Scope) bool {
	token, present := apikeys.Credential(r)
	if !present || s.apiKeys == nil {
		writeAPIKeyError(w, http.StatusUnauthorized, "Unauthorized - API key required", "Invalid API key")
		return false
	}
	key, err := s.apiKeys.Authenticate(r.Context(), token)
	if errors.Is(err, apikeys.ErrInvalidKey) {
		writeAPIKeyError(w, http.StatusUnauthorized, "Unauthorized - API key required", "Invalid API key")
		return false
	}
	if err != nil {
		log.Printf("Warning: Failed to check API key: %v", err)
		writeAPIKeyError(w, http.StatusInternalServerError, "API key check failed", "Try again")
		return false
	}
	for _, scope := range allowed {
		if key.Has(scope) {
			if err := s.apiKeys.Touch(r.Context(), key.ID); err != nil {
				log.Printf("Warning: Failed to record API key use: %v", err)
			}
			return true
		}
	}
	writeAPIKeyError(w, http.StatusForbidden, "Forbidden - API key scope does not allow this endpoint", "This key cannot use this API")
	return false
}

func writeAPIKeyError(w http.ResponseWriter, status int, message, detail string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message, "message": detail})
}

func (s *Server) Start() error {
	addr := fmt.Sprintf("%s:%d", s.cfg.Server.Host, s.cfg.Server.Port)

	go s.eventManager.Run()
	if s.fulfillmentWork != nil {
		s.fulfillmentWork.Start()
	}

	s.server = &http.Server{
		Addr:         addr,
		Handler:      s.router,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	log.Printf("Server listening on http://%s", addr)
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("failed to start server: %w", err)
	}

	return nil
}

func (s *Server) findWebRoot() string {
	if _, err := os.Stat("internal/web/static"); err == nil {
		return "internal/web/static"
	}
	// Tests run from internal/server.
	if _, err := os.Stat("../../internal/web/static"); err == nil {
		return "../../internal/web/static"
	}
	return "internal/web/static"
}

func (s *Server) Stop(ctx context.Context) error {
	log.Println("Stopping HTTP server...")
	if s.fulfillmentWork != nil {
		if err := s.fulfillmentWork.Stop(ctx); err != nil {
			return err
		}
	}
	return s.server.Shutdown(ctx)
}

// DBLogger never records request bodies: they carry API keys and passwords
// that the Logs UI would expose.
func (s *Server) DBLogger(component string) func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.loggerService == nil || r.URL.Path == "/api/admin/system/logs" {
				next.ServeHTTP(w, r)
				return
			}

			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)

			defer func() {
				level := logger.LevelInfo
				if ww.Status() >= 400 && ww.Status() < 500 {
					level = logger.LevelWarn
				} else if ww.Status() >= 500 {
					level = logger.LevelError
				}
				msg := fmt.Sprintf("%s %s - %d (%s)", r.Method, r.URL.Path, ww.Status(), time.Since(start))
				s.loggerService.Log(level, component, msg, "", r.RemoteAddr)
			}()

			next.ServeHTTP(ww, r)
		})
	}
}

// subscribeNotifications routes post-commit fulfillment events to channels.
// The downloader outage key is the last success time, so one outage notifies
// once however many polls fail or the process restarts.
func (s *Server) subscribeNotifications(eventMgr *events.Manager, showSvcs []*shows.Service) {
	if eventMgr == nil {
		return
	}
	if s.movieService != nil {
		eventMgr.Subscribe(s.movieService.HandleFulfillmentEvent)
	}
	for _, svc := range showSvcs {
		if svc != nil {
			eventMgr.Subscribe(svc.HandleFulfillmentEvent)
		}
	}
	notifier := s.notificationService
	eventMgr.Subscribe(func(eventType string, payload any) {
		health, ok := payload.(*fulfillment.DownloaderHealth)
		if !ok || eventType != fulfillment.EventDownloaderDegraded {
			return
		}
		notifier.Notify(notifications.EventTypeHealthIssue, "Download client unavailable", fmt.Sprintf("%s is unreachable: %s", health.Name, health.Reason), &notifications.NotificationPayload{
			HealthLevel: "error",
			Reason:      health.Reason,
			DedupKey:    fmt.Sprintf("health:downloader:%s:%d", health.Name, health.LastSuccessAt.Unix()),
		})
	})
}
