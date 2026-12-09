package testkit

import (
	"context"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/apikeys"
	"github.com/theoneandonlyenx/arrgo/internal/auth"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/events"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/libraryimport"
	"github.com/theoneandonlyenx/arrgo/internal/migration"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/server"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

// App is the test composition root: it wires config, a file-backed database,
// the movie service, a real qBittorrent client over the fake server, the fake
// indexer, the event manager, and the HTTP server, mirroring cmd/arrgo/main.go.
// Restart() simulates a process restart by rebuilding everything from the same
// DB file and media path.
type App struct {
	t           *testing.T
	cfg         *config.Config
	dbPath      string
	qbitAPIKey  string
	indexers    config.IndexersConfig
	health      fulfillment.HealthPolicy
	wireRanking bool
	apiKey      string

	// PathMappings are applied to the qBittorrent client on the next build.
	PathMappings []downloader.PathMapping

	DB           *database.DB
	Media        *MediaFS
	QBit         *QBittorrent
	Indexer      *FakeIndexer
	Indexers     *indexer.Service
	EventMgr     *events.Manager
	Notifier     *RecordingNotifier
	MovieSvc     *movies.Service
	Shows        *shows.Service
	Settings     *settings.Service
	Users        *auth.UserService
	Sessions     *auth.SessionService
	Migration    *migration.Service
	Clock        *FakeClock
	Fulfillment  *fulfillment.Engine
	Work         *fulfillment.Scheduler
	Reconciler   *fulfillment.DownloaderReconciler
	Verifier     *fulfillment.ContentVerifier
	Importer     *fulfillment.Importer
	Intervention *fulfillment.InterventionService
	Ranking      *fulfillment.DownloadRankingController
	Retry        *fulfillment.RetryController

	server *httptest.Server
}

// NewApp builds a fresh App. It is closed via t.Cleanup.
func NewApp(t *testing.T, qbitAPIKey string) *App {
	return NewAppWithIndexers(t, qbitAPIKey, config.IndexersConfig{
		BitSearch: config.IndexerConfig{Enabled: true},
	})
}

// NewAppWithIndexers builds a restartable app with YAML bootstrap defaults.
func NewAppWithIndexers(t *testing.T, qbitAPIKey string, indexers config.IndexersConfig) *App {
	return newApp(t, qbitAPIKey, indexers, fulfillment.DefaultHealthPolicy(), false)
}

// NewAppWithHealthPolicy builds a test app whose sole reconciliation observer
// evaluates using the supplied deterministic policy.
func NewAppWithHealthPolicy(t *testing.T, qbitAPIKey string, policy fulfillment.HealthPolicy) *App {
	return newApp(t, qbitAPIKey, config.IndexersConfig{BitSearch: config.IndexerConfig{Enabled: true}}, policy, false)
}

// NewAppWithRanking builds a test app wired with the adaptive download-ranking
// controller (the production reconcile + intervention surface), so integrated
// scenarios can drive the full health -> decision -> activation pipeline.
func NewAppWithRanking(t *testing.T, qbitAPIKey string, policy fulfillment.HealthPolicy) *App {
	return newApp(t, qbitAPIKey, config.IndexersConfig{BitSearch: config.IndexerConfig{Enabled: true}}, policy, true)
}

func newApp(t *testing.T, qbitAPIKey string, indexers config.IndexersConfig, health fulfillment.HealthPolicy, wireRanking bool) *App {
	t.Helper()
	app := &App{
		t:           t,
		dbPath:      filepath.Join(t.TempDir(), "app.db"),
		qbitAPIKey:  qbitAPIKey,
		indexers:    indexers,
		health:      health,
		wireRanking: wireRanking,
	}
	app.Media = NewMediaFS(t)
	app.QBit = NewQBittorrent(t, qbitAPIKey)
	app.QBit.DefaultSavePath = filepath.Join(app.Media.Root(), "downloads")
	// Deterministic clock shared by the fulfillment engine and work scheduler
	// across restarts; Advance() drives time-dependent scenarios.
	app.Clock = NewFakeClock(time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC))
	// One event manager for the app's lifetime; the Run loop drains broadcasts
	// so no subscriber/broadcast goroutine leaks across restarts.
	app.EventMgr = events.NewManager()
	go app.EventMgr.Run()
	app.build()
	t.Cleanup(app.Close)
	return app
}

func (a *App) URL() string { return a.server.URL }

// Restart closes the current instance and rebuilds everything from the same
// DB file and media path (process-restart simulation).
func (a *App) Restart(t *testing.T) {
	t.Helper()
	a.server.Close()
	a.DB.Close()
	a.build()
}

func (a *App) Close() {
	if a.server != nil {
		a.server.Close()
	}
	if a.DB != nil {
		a.DB.Close()
	}
}

func (a *App) APIKey(t *testing.T) string {
	t.Helper()
	if a.apiKey != "" {
		return a.apiKey
	}
	key, _, err := apikeys.NewStore(a.DB.DB).Create(context.Background(), "Scenario", apikeys.LegacyScopes)
	if err != nil {
		t.Fatalf("failed to create API key: %v", err)
	}
	a.apiKey = key
	return key
}

// SyncQueue runs one movie-service sync pass (the scheduler is not run in
// scenarios).
func (a *App) SyncQueue(t *testing.T) error {
	t.Helper()
	return a.MovieSvc.SyncQueue()
}

// Settle syncs the queue, then lets the verification stability window pass
// and runs due durable work until verification and import have finished.
func (a *App) Settle(t *testing.T) {
	t.Helper()
	if err := a.SyncQueue(t); err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	for i := 0; i < 5; i++ {
		a.Clock.Advance(2 * time.Minute)
		if _, err := a.Work.ProcessDue(context.Background()); err != nil {
			t.Fatalf("process due work: %v", err)
		}
	}
	if err := a.SyncQueue(t); err != nil {
		t.Fatalf("sync failed: %v", err)
	}
}

func (a *App) build() {
	cfg := &config.Config{
		Server: config.ServerConfig{Host: "localhost", Port: 8090},
		Media: config.MediaConfig{
			MoviesPath: a.Media.MoviesPath(),
			ShowsPath:  filepath.Join(a.Media.Root(), "tv"),
		},
		Indexers: a.indexers,
	}
	a.cfg = cfg

	db, err := database.New(config.DatabaseConfig{Path: a.dbPath})
	if err != nil {
		a.t.Fatalf("failed to open database: %v", err)
	}
	a.DB = db

	rawClient, err := downloader.NewQBittorrentClient(a.QBit.URL(), a.qbitAPIKey)
	if err != nil {
		a.t.Fatalf("failed to create qBittorrent client: %v", err)
	}
	qbtClient := downloader.NewSwitchable()
	qbtClient.Set(rawClient, a.QBit.URL(), a.PathMappings)

	if a.Indexer == nil {
		a.Indexer = NewFakeIndexer("test-indexer", true)
	}
	indexerRepo := indexer.NewRepository(db.DB)
	if err := indexerRepo.Bootstrap(context.Background(), indexer.ConfigurationsFromYAML(cfg.Indexers)); err != nil {
		a.t.Fatalf("failed to bootstrap managed indexers: %v", err)
	}
	registry := indexer.NewRegistry(map[string]indexer.Factory{
		"bitsearch":       func(indexer.Configuration) (indexer.Indexer, error) { return a.Indexer, nil },
		"torrentdownload": func(indexer.Configuration) (indexer.Indexer, error) { return a.Indexer, nil },
		"eztv":            func(indexer.Configuration) (indexer.Indexer, error) { return a.Indexer, nil },
		"nyaa":            func(indexer.Configuration) (indexer.Indexer, error) { return a.Indexer, nil },
		"torznab":         func(indexer.Configuration) (indexer.Indexer, error) { return a.Indexer, nil },
	})
	managedIndexers := indexer.NewService(indexerRepo, registry, a.Clock)
	if err := managedIndexers.Reload(context.Background()); err != nil {
		a.t.Fatalf("failed to load managed indexers: %v", err)
	}
	a.Indexers = managedIndexers
	idxMgr := indexer.NewManagedManager(managedIndexers)

	qualityRepo := quality.NewRepository(db)
	qualitySvc := quality.NewService(qualityRepo)

	notifier := &RecordingNotifier{}
	a.Notifier = notifier

	movieSvc := movies.NewService(db, cfg, qbtClient, nil, qualitySvc, a.EventMgr, notifier, nil)
	a.MovieSvc = movieSvc

	// Durable fulfillment foundation: guarded engine + restart-safe work
	// scheduler over the same DB, driven by the deterministic fake clock.
	fulfillmentRepo := fulfillment.NewRepository(db.DB)
	a.Fulfillment = fulfillment.NewEngine(fulfillmentRepo, a.Clock, a.EventMgr)
	a.Fulfillment.SetGrabNotifier(movieSvc)
	a.Work = fulfillment.NewScheduler(fulfillmentRepo, a.Clock)
	reconciler, err := fulfillment.NewDownloaderReconciler(fulfillmentRepo, a.Fulfillment, qbtClient, a.Clock, time.Minute, a.health)
	if err != nil {
		a.t.Fatalf("failed to create downloader reconciler: %v", err)
	}
	reconciler.Register(a.Work)
	if err := reconciler.EnsureScheduled(); err != nil {
		a.t.Fatalf("failed to schedule downloader reconciliation: %v", err)
	}
	a.Reconciler = reconciler
	// Fixture media files are a few bytes, far below the production minimum.
	verificationPolicy := fulfillment.DefaultVerificationPolicy()
	verificationPolicy.MinimumBytes = 1
	verifier, err := fulfillment.NewContentVerifier(fulfillmentRepo, a.Fulfillment, qbtClient, a.Clock, verificationPolicy)
	if err != nil {
		a.t.Fatalf("failed to create content verifier: %v", err)
	}
	if err := verifier.Register(a.Work); err != nil {
		a.t.Fatalf("failed to register content verifier: %v", err)
	}
	resolver := server.TargetResolver(movieSvc, nil)
	verifier.SetTargetResolver(resolver)
	reconciler.SetContentVerifier(verifier)
	a.Verifier = verifier
	importer, err := fulfillment.NewImporter(fulfillmentRepo, a.Fulfillment, a.Clock, fulfillment.DefaultImportPolicy())
	if err != nil {
		a.t.Fatalf("failed to create importer: %v", err)
	}
	qualityCommitter, err := movies.NewQualityImportCommitter(movies.NewRepository(db), fulfillmentRepo, qualitySvc)
	if err != nil {
		a.t.Fatalf("failed to create movie quality import committer: %v", err)
	}
	importer.SetCommitter(qualityCommitter)
	importer.SetPreflight(qualityCommitter)
	importer.SetPostCommitter(movieSvc)
	importer.SetDownloader(qbtClient)
	if err := importer.Register(a.Work); err != nil {
		a.t.Fatalf("failed to register importer: %v", err)
	}
	verifier.SetImporter(importer)
	a.Importer = importer
	search, err := fulfillment.NewSearchService(fulfillmentRepo, a.Fulfillment, managedIndexers, qualitySvc, a.Clock, fulfillment.DefaultSourceReliabilityPolicy())
	if err != nil {
		a.t.Fatalf("failed to create fulfillment search: %v", err)
	}
	search.SetTargetResolver(resolver)
	if err := movieSvc.ConfigureFulfillment(a.Fulfillment, a.Work, search, a.Clock); err != nil {
		a.t.Fatalf("failed to configure movie lifecycle: %v", err)
	}
	retry, err := fulfillment.NewRetryController(fulfillmentRepo, a.Fulfillment, managedIndexers, qualitySvc, qbtClient, a.Clock, fulfillment.DefaultRetryPolicy(), fulfillment.DefaultSourceReliabilityPolicy())
	if err != nil {
		a.t.Fatalf("failed to create retry controller: %v", err)
	}
	qualityController, err := movies.NewQualityController(movies.NewRepository(db), fulfillmentRepo, a.Fulfillment, qualitySvc)
	if err != nil {
		a.t.Fatalf("failed to create movie quality controller: %v", err)
	}
	retry.SetTargetResolver(resolver)
	retry.SetCandidateSelector(qualityController)
	retry.Register(a.Work)
	reconciler.SetRetryController(retry)
	movieSvc.SetFulfillmentRetryController(retry)
	a.Retry = retry
	replacement, err := fulfillment.NewReplacementService(fulfillmentRepo, a.Fulfillment, qbtClient)
	if err != nil {
		a.t.Fatalf("failed to create replacement service: %v", err)
	}
	intervention, err := fulfillment.NewInterventionService(fulfillmentRepo, a.Fulfillment, qbtClient, search, replacement, verifier, importer)
	if err != nil {
		a.t.Fatalf("failed to create intervention service: %v", err)
	}
	intervention.SetRetryController(retry)
	a.Intervention = intervention

	if a.wireRanking {
		ranking, err := fulfillment.NewDownloadRankingController(fulfillmentRepo, a.Fulfillment, a.Clock, a.health)
		if err != nil {
			a.t.Fatalf("failed to create download ranking controller: %v", err)
		}
		reconciler.SetRankingController(ranking)
		intervention.SetRankingController(ranking)
		a.Ranking = ranking
	}

	settingsSvc := settings.NewService(db.DB)
	a.Settings = settingsSvc

	userSvc := auth.NewUserService(db.DB)
	sessionSvc := auth.NewSessionService(db.DB)
	a.Users = userSvc
	a.Sessions = sessionSvc

	showsPath := filepath.Join(a.Media.Root(), "tv")
	showSvc := shows.NewService(db, cfg, nil, qualitySvc, nil, nil, nil)
	a.Shows = showSvc
	libraryImportSvc, err := libraryimport.New(libraryimport.Deps{
		DB:         db,
		Movies:     movieSvc,
		Shows:      showSvc,
		Quality:    qualitySvc,
		Scheduler:  a.Work,
		Clock:      a.Clock,
		Extensions: []string{".mkv"},
		Roots: func() libraryimport.Roots {
			return libraryimport.Roots{Movies: []string{cfg.Media.MoviesPath}, Shows: []string{showsPath}}
		},
	})
	if err != nil {
		a.t.Fatalf("failed to create library import service: %v", err)
	}
	migrationSvc := migration.NewService(migration.ServiceDeps{
		DB:            db.DB,
		Repository:    migration.NewRepository(db.DB),
		LibraryImport: libraryImportSvc,
		Fulfillment:   fulfillmentRepo,
		Indexers:      managedIndexers,
		Movies:        movieSvc,
		Shows:         showSvc,
		TMDb:          migrationTVDBResolver{},
		TempBaseDir:   filepath.Join(filepath.Dir(a.dbPath), "migration-tmp"),
		Clock:         a.Clock,
	})
	a.Migration = migrationSvc
	a.Work.RegisterHandler(fulfillment.WorkKindMigrationApply, migrationSvc.ProcessMigrationApplyWork)

	srv := server.NewWithManagedIndexers(cfg, db, idxMgr, managedIndexers, qbtClient, movieSvc, qualitySvc, nil, settingsSvc, userSvc, sessionSvc, a.EventMgr, nil, a.Work, a.Reconciler)
	srv.SetFulfillmentIntervention(intervention)
	srv.SetMigration(migrationSvc)
	a.server = httptest.NewServer(srv.Handler())
}

// migrationTVDBResolver deterministically maps the TVDB-only Sonarr fixture
// series to a TMDb ID, mirroring the live TMDb lookup production uses.
type migrationTVDBResolver struct{}

func (migrationTVDBResolver) FindTVByTVDBID(id int) (*tmdb.TVShowResult, error) {
	if id != 328724 {
		return nil, fmt.Errorf("tvdb id %d not found", id)
	}
	return &tmdb.TVShowResult{ID: 999001, Name: "TVDB Only Anime"}, nil
}
