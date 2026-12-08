package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/api/admin"
	"github.com/theoneandonlyenx/arrgo/internal/auth"
	"github.com/theoneandonlyenx/arrgo/internal/backup"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/events"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/importlists"
	"github.com/theoneandonlyenx/arrgo/internal/importlists/imdb"
	"github.com/theoneandonlyenx/arrgo/internal/importlists/plex"
	"github.com/theoneandonlyenx/arrgo/internal/importlists/tmdblists"
	"github.com/theoneandonlyenx/arrgo/internal/importlists/trakt"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/scrapers"
	"github.com/theoneandonlyenx/arrgo/internal/library"
	"github.com/theoneandonlyenx/arrgo/internal/libraryimport"
	"github.com/theoneandonlyenx/arrgo/internal/logger"
	"github.com/theoneandonlyenx/arrgo/internal/migration"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/naming/resolver"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
	"github.com/theoneandonlyenx/arrgo/internal/scheduler"
	"github.com/theoneandonlyenx/arrgo/internal/server"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
	"github.com/theoneandonlyenx/arrgo/internal/subtitles"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
	"github.com/theoneandonlyenx/arrgo/internal/wanted"
)

func main() {
	configPath := flag.String("config", "config.yaml", "Path to an optional config file")
	resetAdminPassword := flag.Bool("reset-admin-password", false, "Set a new random password for the admin user, print it, and exit")
	flag.Parse()

	log.Printf("ArrGo starting with config: %s", *configPath)

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}
	log.Printf("Config loaded: Server port %d", cfg.Server.Port)

	if applied, err := backup.ApplyPendingRestore(cfg.Database.Path); err != nil {
		log.Fatalf("Failed to apply staged database restore: %v", err)
	} else if applied {
		log.Println("Restored the database from an uploaded backup")
	}

	db, err := database.New(cfg.Database)
	if err != nil {
		log.Fatalf("Failed to initialize database: %v", err)
	}
	defer db.Close()
	log.Println("Database initialized and migrations applied.")

	loggerSvc := logger.NewService(db.DB)

	// Config seeds the stored qBittorrent connection once; afterwards the Settings page is
	// authoritative and applies edits live. Construction never contacts qBittorrent, so an
	// unreachable one reports degraded status instead of disabling the integration.
	fulfillmentRepo := fulfillment.NewRepository(db.DB)
	if cfg.QBittorrent.URL != "" {
		if _, err := fulfillmentRepo.GetQbittorrentConnection(); errors.Is(err, fulfillment.ErrNotFound) {
			if _, err := fulfillmentRepo.UpdateQbittorrentConnection(fulfillment.QbittorrentConnectionInput{
				Host: cfg.QBittorrent.URL, APIKey: cfg.QBittorrent.APIKey, Enabled: true,
			}, 0, time.Now().UTC()); err != nil {
				log.Fatalf("Failed to migrate qBittorrent configuration: %v", err)
			}
		} else if err != nil {
			log.Fatalf("Failed to read qBittorrent configuration: %v", err)
		}
	}
	qbittorrent := downloader.NewSwitchable()
	if err := admin.ConnectDownloader(fulfillmentRepo, qbittorrent); err != nil {
		log.Fatalf("Invalid download client configuration: %v", err)
	}
	if !qbittorrent.Configured() {
		log.Println("No download client is connected yet; downloads stay off until one is set up in the web UI (Settings > Connections)")
	}
	var dl downloader.Client = qbittorrent

	// YAML indexers are first-run defaults only; they never replace an operator-managed record.
	indexerRepo := indexer.NewRepository(db.DB)
	registry := indexer.NewRegistry(map[string]indexer.Factory{
		"bitsearch":       scrapers.NewBitSearch,
		"torrentdownload": scrapers.NewTorrentDownload,
		"eztv":            scrapers.NewEZTV,
		"torznab":         scrapers.NewTorznab,
		"nyaa":            scrapers.NewNyaa,
	})
	if err := indexerRepo.Bootstrap(context.Background(), indexer.ConfigurationsFromYAML(cfg.Indexers)); err != nil {
		log.Fatalf("Failed to bootstrap managed indexers: %v", err)
	}
	managedIndexers := indexer.NewService(indexerRepo, registry, nil)
	if err := managedIndexers.Reload(context.Background()); err != nil {
		log.Fatalf("Failed to load managed indexers: %v", err)
	}
	idxMgr := indexer.NewManagedManager(managedIndexers)

	settingsSvc := settings.NewService(db.DB)
	if err := seedSeerrIntegration(fulfillmentRepo, cfg.Seerr); err != nil {
		log.Fatalf("Failed to migrate Seerr configuration: %v", err)
	}

	tmdbKey, err := seedSettings(settingsSvc, cfg)
	if err != nil {
		log.Fatalf("Failed to load settings: %v", err)
	}
	// Fresh compose runs start with an empty bind mount. Not fatal: an unwritable mount keeps
	// the degraded Accessible=false root-folder state instead of crashing.
	for _, err := range movies.EnsureRootFolders(cfg.MediaPaths().MoviesPath, cfg.MediaPaths().ShowsPath) {
		log.Printf("WARNING: media root not ready: %v (library scans and imports will be unavailable)", err)
	}

	_, err = settingsSvc.GetAPIKey()
	if err != nil {
		log.Fatalf("Failed to get API key: %v", err)
	}
	log.Println("ArrGo API key initialized")
	log.Println("Use the configured API key when connecting Seerr or other clients")

	userSvc := auth.NewUserService(db.DB)
	sessionSvc := auth.NewSessionService(db.DB)

	adminUser := cfg.Auth.DefaultAdminUser
	adminPassword := cfg.Auth.DefaultAdminPassword
	if *resetAdminPassword {
		// Setup lets the admin pick any username, so default to the first account.
		if adminUser == "" {
			first, err := userSvc.FirstUser()
			if err != nil {
				log.Fatalf("No account to reset (%v); open ArrGo in your browser to create one", err)
			}
			adminUser = first.Username
		}
		password := rand.Text()
		if err := userSvc.SetPassword(adminUser, password); err != nil {
			log.Fatalf("Failed to reset the password for '%s': %v", adminUser, err)
		}
		fmt.Printf("New password for '%s': %s\n", adminUser, password)
		return
	}

	// A configured password seeds the admin; without one the web UI asks for it.
	if adminUser == "" {
		adminUser = "admin"
	}
	if adminPassword != "" {
		if _, err := userSvc.EnsureDefaultAdmin(adminUser, adminPassword); err != nil {
			log.Fatalf("Failed to ensure default admin user: %v", err)
		}
	}
	if hasUsers, err := userSvc.HasUsers(); err != nil {
		log.Fatalf("Failed to check for users: %v", err)
	} else if !hasUsers {
		log.Printf("No admin account yet: open ArrGo in your browser (port %d) to finish setup", cfg.Server.Port)
	} else if err := skipSetupForWorkingInstall(settingsSvc, cfg, tmdbKey); err != nil {
		log.Fatalf("Failed to record setup: %v", err)
	}

	tmdbClient := tmdb.NewClient(tmdbKey)
	qualityRepo := quality.NewRepository(db)
	qualitySvc := quality.NewService(qualityRepo)
	eventMgr := events.NewManager()
	notificationSvc := notifications.NewService(db.DB)
	notificationSvc.SetLogger(loggerSvc)
	importNotifier := fulfillment.ImportNotifierFunc(func(_ context.Context, file *fulfillment.ImportedMediaFile) error {
		notificationSvc.Notify(notifications.EventTypeImport, "Media imported", file.Path, &notifications.NotificationPayload{MoviePath: file.Path})
		return nil
	})
	movieSvc := movies.NewService(db, cfg, dl, tmdbClient, qualitySvc, eventMgr, notificationSvc, loggerSvc)
	showSvc := shows.NewService(db, cfg, tmdbClient, qualitySvc, eventMgr, notificationSvc, loggerSvc)
	subSvc := newSubtitleService(db.DB)
	subSvc.SetImportedNotifier(func(media subtitles.Media, path string) {
		eventMgr.Broadcast("subtitle.imported", map[string]any{"verifiedMediaFileId": media.VerifiedMediaID, "path": path})
	})
	subSvc.RegisterEventHandler("subtitle.imported", func(e subtitles.SubtitleEvent) error {
		eventMgr.Broadcast("subtitle.imported", map[string]any{"verifiedMediaFileId": e.MediaID, "event": e})
		return nil
	})
	subSvc.RegisterEventHandler("subtitle.removed", func(e subtitles.SubtitleEvent) error {
		eventMgr.Broadcast("subtitle.removed", map[string]any{"verifiedMediaFileId": e.MediaID, "event": e})
		return nil
	})
	subSvc.RegisterEventHandler("subtitle.adopted", func(e subtitles.SubtitleEvent) error {
		eventMgr.Broadcast("subtitle.adopted", map[string]any{"verifiedMediaFileId": e.MediaID, "event": e})
		return nil
	})
	if err := subSvc.Recover(); err != nil {
		log.Fatalf("Failed to recover subtitle lifecycle: %v", err)
	}
	if err := subSvc.SyncAllEmbeddedTracks(); err != nil {
		log.Printf("Subtitle track sync incomplete: %v", err)
	}
	// The OpenSubtitles row always exists so the Settings UI can configure it.
	// config.yaml only bootstraps credentials; stored credentials win.
	providerConfig := &subtitles.ProviderConfig{
		Name:          "OpenSubtitles",
		Kind:          "opensubtitles",
		BaseURL:       "https://api.opensubtitles.com",
		Enabled:       true,
		CredentialRef: "config:opensubtitles",
		APIKey:        cfg.OpenSubtitles.APIKey,
		Username:      cfg.OpenSubtitles.Username,
		Password:      cfg.OpenSubtitles.Password,
	}
	if err := subSvc.SeedProvider(providerConfig); err != nil {
		log.Fatalf("Failed to configure OpenSubtitles: %v", err)
	}
	if err := subSvc.ReloadProviders(); err != nil {
		log.Fatalf("Failed to load subtitle providers: %v", err)
	}
	sched := scheduler.New()
	sched.Register(scheduler.NewDownloadSyncJob(movieSvc))
	sched.Register(scheduler.NewLogCleanupJob(loggerSvc, 48*time.Hour))
	sched.Register(scheduler.NewObservationCleanupJob(fulfillmentRepo, 7*24*time.Hour))
	sched.Start()
	defer sched.Stop()

	// dl is always the switchable qBittorrent: until it is connected, every call fails as
	// unavailable, which the pipeline already treats like a qBittorrent outage.
	pipelineEvents := pipelineAuditPublisher{events: eventMgr, logs: loggerSvc}
	workSched, reconciler, intervention, upgrades, err := newFulfillmentRuntimeWithRetry(db, dl, pipelineEvents, managedIndexers, qualitySvc, healthPolicy(cfg.AttemptHealth), retryPolicy(cfg.RetryPolicy), sourceReliabilityPolicy(cfg.SourceReliability), verificationPolicy(cfg.Verification), importPolicy(cfg.Import), importNotifier, movieSvc, showSvc)
	if err != nil {
		log.Fatalf("Failed to initialize downloader reconciliation: %v", err)
	}
	movieSvc.ConfigureSubtitleRemoval(subSvc)
	if err := subtitles.NewProviderMonitor(subSvc, 15*time.Minute).Register(workSched); err != nil {
		log.Fatalf("Failed to register subtitle provider monitoring: %v", err)
	}
	_, _, extensions, _, _, _ := cfg.Verification.VerificationSettings()
	scanInterval, _ := cfg.Library.ScanInterval()
	librarySvc, err := library.New(db, cfg.MediaPaths().MoviesPath, extensions, scanInterval, cfg.Library.ProbeEnabled, fulfillment.RealClock{})
	if err != nil {
		log.Fatalf("Failed to initialize movie library reconciliation: %v", err)
	}
	settingsSvc.OnChange(applySettingChanges(cfg, tmdbClient, librarySvc))
	librarySvc.SetMissingFileRecovery(movieSvc)
	if err := librarySvc.Register(workSched); err != nil {
		log.Fatalf("Failed to register movie library reconciliation: %v", err)
	}
	var layoutRoots *rootfolders.Service // set once the server exists; scans run later
	libraryImportSvc, err := libraryimport.New(libraryimport.Deps{
		DB: db, TMDb: tmdbClient, Movies: movieSvc, Shows: showSvc, Quality: qualitySvc, Scheduler: workSched,
		Events: pipelineEvents, Clock: fulfillment.RealClock{}, Extensions: extensions, Probe: libraryimport.FFprobe{},
		Roots: func() libraryimport.Roots {
			media := cfg.MediaPaths()
			roots := libraryimport.Roots{Movies: []string{media.MoviesPath}, Shows: []string{media.ShowsPath}}
			if layoutRoots == nil {
				return roots
			}
			if list, err := layoutRoots.List(context.Background(), rootfolders.Movie); err == nil && len(list) > 0 {
				roots.Movies = roots.Movies[:0]
				for _, f := range list {
					roots.Movies = append(roots.Movies, f.Path)
				}
			}
			if list, err := layoutRoots.List(context.Background(), rootfolders.Show); err == nil && len(list) > 0 {
				roots.Shows = roots.Shows[:0]
				for _, f := range list {
					roots.Shows = append(roots.Shows, f.Path)
				}
			}
			return roots
		},
	})
	if err != nil {
		log.Fatalf("Failed to initialize library import: %v", err)
	}
	if err := libraryImportSvc.Register(workSched); err != nil {
		log.Fatalf("Failed to register library import: %v", err)
	}
	migrationSvc := migration.NewService(migration.ServiceDeps{
		DB:            db.DB,
		Repository:    migration.NewRepository(db.DB),
		LibraryImport: libraryImportSvc,
		Fulfillment:   fulfillmentRepo,
		Indexers:      managedIndexers,
		Movies:        movieSvc,
		Shows:         showSvc,
		TMDb:          tmdbClient,
		ReconnectDownloader: func(context.Context) error {
			return admin.ConnectDownloader(fulfillmentRepo, qbittorrent)
		},
		TempBaseDir: filepath.Dir(cfg.Database.Path),
	})
	if err := migrationSvc.CleanupTempDirs(); err != nil {
		log.Printf("WARNING: could not clean stale migration temp dirs: %v", err)
	}
	workSched.RegisterHandler(fulfillment.WorkKindMigrationApply, migrationSvc.ProcessMigrationApplyWork)
	startFulfillmentRuntime(workSched, reconciler)
	if showSvc != nil {
		if err := showSvc.Backfill(context.Background()); err != nil {
			log.Fatalf("Failed to backfill show intents: %v", err)
		}
	}
	// Seerr coordination is driven by the persisted integration (Settings UI);
	// ARRGO__SEERR__* env vars only bootstrap a direct binary deployment, so
	// the compose bundle needs no Seerr env values.
	seerrReconciler, err := configureSeerrRuntime(workSched, db, cfg.Seerr, movieSvc, cfg.Server.Port, loggerSvc)
	if err != nil {
		log.Fatalf("Failed to initialize Seerr reconciliation: %v", err)
	}
	if seerrReconciler != nil {
		movieSvc.ConfigurePostImportSync(func() {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if err := seerrReconciler.Reconcile(ctx); err != nil {
					log.Printf("Seerr post-import status sync failed: %v", err)
				}
			}()
		})
	}
	srv := server.NewWithManagedIndexers(cfg, db, idxMgr, managedIndexers, dl, movieSvc, qualitySvc, tmdbClient, settingsSvc, userSvc, sessionSvc, eventMgr, loggerSvc, workSched, downloaderReconciliationSource(reconciler), showSvc)
	if pushSvc := srv.Push(); pushSvc != nil {
		notificationSvc.SetPusher(pushSvc)
		eventMgr.Subscribe(func(eventType string, payload interface{}) {
			if eventType != fulfillment.EventIntentTransitioned {
				return
			}
			if intent, ok := payload.(*fulfillment.Intent); ok && intent != nil && intent.State == fulfillment.IntentNeedsAttention {
				pushSvc.NotifyAttention(intent.ID, intent.Title)
			}
		})
	}
	layoutRoots = srv.RootFolders()
	srv.SetSubtitles(subSvc)
	srv.SetMigration(migrationSvc)
	if roots := srv.RootFolders(); roots != nil {
		settingsSvc.OnChange(func(key, _ string) {
			if key == settings.KeyMoviesPath || key == settings.KeyShowsPath {
				if err := roots.SyncDefaults(context.Background()); err != nil {
					log.Printf("Root folders not updated: %v", err)
				}
			}
		})
	}
	backupCtx, stopBackups := context.WithCancel(context.Background())
	defer stopBackups()
	quit := make(chan os.Signal, 1)
	if rn := srv.Rename(); rn != nil {
		rn.Start(backupCtx)
	}
	if backups := srv.Backups(); backups != nil {
		go backups.Run(backupCtx)
		srv.SetRestart(func() {
			select {
			case quit <- syscall.SIGTERM:
			default:
			}
		})
	}
	srv.SetFulfillmentIntervention(intervention)
	srv.SetLibrary(librarySvc)
	srv.SetLibraryImport(libraryImportSvc)
	if upgrades != nil {
		srv.SetWanted(wanted.New(movieSvc, showSvc, upgrades))
	}
	srv.SetSeerrReconciliation(seerrReconciler)
	showSvc.SetWatchProgress(func(show *shows.Show) (shows.EpisodeRef, bool) {
		season, episode, ok := notificationSvc.LastWatched(show.TmdbID, show.Title)
		return shows.EpisodeRef{Season: season, Episode: episode}, ok
	})
	importLists, traktClient := newImportLists(db, tmdbClient, movieSvc, showSvc, cfg)
	srv.SetImportLists(importLists, traktClient)
	importListsCtx, stopImportLists := context.WithCancel(context.Background())
	defer stopImportLists()
	go importLists.Run(importListsCtx)

	go func() {
		if err := srv.Start(); err != nil {
			log.Printf("Server error: %v", err)
		}
	}()

	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("ArrGo shutting down...")
	stopImportLists()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := srv.Stop(ctx); err != nil {
		log.Printf("Server forced to shutdown: %v", err)
	}
	if err := stopFulfillmentRuntime(ctx, workSched, reconciler); err != nil {
		log.Printf("Downloader reconciliation scheduler forced to stop: %v", err)
	}

	log.Println("ArrGo exited cleanly.")
}

// newImportLists wires every list provider to the normal movie and show add paths.
func newImportLists(db *database.DB, tmdbClient *tmdb.Client, movieSvc *movies.Service, showSvc *shows.Service, cfg *config.Config) (*importlists.Service, *trakt.Client) {
	store := importlists.NewStore(db.DB, nil)
	traktClient := trakt.New(store, nil, "", nil)
	tmdbLists := tmdblists.New(tmdbClient)
	imdbLists := imdb.New(nil, "")
	providers := map[importlists.Kind]importlists.Provider{
		importlists.KindIMDbList:      imdbLists,
		importlists.KindPlexWatchlist: plex.New(store, nil, ""),
	}
	for _, kind := range []importlists.Kind{importlists.KindTraktWatchlist, importlists.KindTraktList, importlists.KindTraktPopular, importlists.KindTraktTrending} {
		providers[kind] = traktClient
	}
	for _, kind := range []importlists.Kind{importlists.KindTMDbList, importlists.KindTMDbCollection, importlists.KindTMDbKeyword, importlists.KindTMDbCompany} {
		providers[kind] = tmdbLists
	}
	library := importlists.ServiceLibrary{Movies: movieSvc, Shows: showSvc, ShowsRoot: func() string { return cfg.MediaPaths().ShowsPath }}
	return importlists.NewService(store, providers, tmdblists.NewResolver(tmdbClient), library, nil), traktClient
}

// newFulfillmentRuntime composes durable downloader reconciliation over the
// production database. A downloader is required because reconciliation has no
// meaningful work without one.
func newFulfillmentRuntime(db *database.DB, dl downloader.Client, eventPublisher fulfillment.EventPublisher, policies ...fulfillment.HealthPolicy) (*fulfillment.Scheduler, *fulfillment.DownloaderReconciler, *fulfillment.InterventionService, *fulfillment.UpgradeController, error) {
	policy := fulfillment.DefaultHealthPolicy()
	if len(policies) > 0 {
		policy = policies[0]
	}
	return newFulfillmentRuntimeWithRetry(db, dl, eventPublisher, nil, nil, policy, fulfillment.DefaultRetryPolicy(), fulfillment.DefaultSourceReliabilityPolicy(), fulfillment.DefaultVerificationPolicy(), fulfillment.DefaultImportPolicy(), nil, nil)
}

// multiEpisodeProvider fans out episode-metadata lookups to every configured
// shows service, skipping services that do not own the show.
type multiEpisodeProvider struct {
	providers []fulfillment.EpisodeMetadataProvider
}

func (m multiEpisodeProvider) EpisodesFor(intent *fulfillment.Intent) ([]parser.EpisodeDescriptor, error) {
	var lastErr error
	for _, p := range m.providers {
		descs, err := p.EpisodesFor(intent)
		if err == nil {
			return descs, nil
		}
		if errors.Is(err, shows.ErrShowNotFound) {
			lastErr = err
			continue
		}
		return nil, err
	}
	return nil, lastErr
}

// ffprobeVideoProbe reads the first video stream through the subtitle probe's
// ffprobe invocation.
type ffprobeVideoProbe struct {
	probe subtitles.FFprobeProbe
}

func (p ffprobeVideoProbe) ProbeVideo(ctx context.Context, path string) (fulfillment.VideoInfo, error) {
	result, err := p.probe.Probe(ctx, path)
	return fulfillment.VideoInfo{Codec: result.VideoCodec, BitDepth: result.VideoBitDepth, Known: result.VideoCodec != ""}, err
}

// profileCodecPolicy returns the codec constraint of an intent's quality
// profile; an intent without a profile has none.
func profileCodecPolicy(qualitySvc *quality.Service) func(*fulfillment.Intent) (fulfillment.CodecPolicy, error) {
	return func(intent *fulfillment.Intent) (fulfillment.CodecPolicy, error) {
		profile, err := qualitySvc.Get(intent.QualityProfileID)
		if err != nil || profile == nil {
			return fulfillment.CodecPolicy{}, err
		}
		return fulfillment.CodecPolicy{AllowedCodecs: profile.Policy.AllowedCodecs, BlockedCodecs: profile.Policy.BlockedCodecs, Block10Bit: profile.Policy.Block10Bit}, nil
	}
}

// importPostCommitter dispatches post-commit effects by media type. Episode
// imports reconcile durably through the shows.import_committed work kind, so
// only the movie-domain post-commit projection runs here.
type importPostCommitter struct {
	repo  *fulfillment.Repository
	movie *movies.Service
}

func (c importPostCommitter) ImportPostCommitted(ctx context.Context, file *fulfillment.ImportedMediaFile) error {
	intent, err := c.repo.GetIntent(file.IntentID)
	if err != nil {
		return fmt.Errorf("post-commit: resolve intent %d: %w", file.IntentID, err)
	}
	if intent.MediaType != fulfillment.MediaTypeEpisode {
		if c.movie != nil {
			return c.movie.ImportPostCommitted(ctx, file)
		}
		return nil
	}
	// Episode post-commit effects are owned by the durable shows.import_committed
	// work item enqueued inside the import commit transaction.
	return nil
}

func newFulfillmentRuntimeWithRetry(db *database.DB, dl downloader.Client, eventPublisher fulfillment.EventPublisher, managedIndexers *indexer.Service, qualitySvc *quality.Service, policy fulfillment.HealthPolicy, retryPolicy fulfillment.RetryPolicy, reliabilityPolicy fulfillment.SourceReliabilityPolicy, verificationPolicy fulfillment.VerificationPolicy, importPolicy fulfillment.ImportPolicy, importNotifier fulfillment.ImportNotifier, movieService *movies.Service, showSvcs ...*shows.Service) (*fulfillment.Scheduler, *fulfillment.DownloaderReconciler, *fulfillment.InterventionService, *fulfillment.UpgradeController, error) {
	repo := fulfillment.NewRepository(db.DB)
	workSched := fulfillment.NewScheduler(repo, fulfillment.RealClock{})

	// Episode imports reconcile durably through the shows.import_committed work
	// kind, which the importer enqueues inside the import commit transaction.
	workSched.RegisterHandler(fulfillment.WorkKindShowsImportCommitted, func(ctx context.Context, item *fulfillment.WorkItem) error {
		intent, err := repo.GetIntent(item.IntentID)
		if err != nil {
			return fmt.Errorf("import-committed: resolve intent %d: %w", item.IntentID, err)
		}
		for _, svc := range showSvcs {
			if svc == nil {
				continue
			}
			err := svc.ReconcileAfterImport(intent)
			if err == nil {
				return nil
			}
			if !errors.Is(err, shows.ErrShowNotFound) {
				return fmt.Errorf("import-committed: reconcile show for intent %d: %w", intent.ID, err)
			}
		}
		return nil
	})

	if dl == nil {
		return workSched, nil, nil, nil, nil
	}

	engine := fulfillment.NewEngine(repo, fulfillment.RealClock{}, eventPublisher)
	if movieService != nil {
		engine.SetGrabNotifier(movieService)
	}
	var qualitySelector *movies.QualityController
	var episodeSelector *shows.EpisodeQualityController
	if qualitySvc != nil {
		selector, selectorErr := movies.NewQualityController(movies.NewRepository(db), repo, engine, qualitySvc)
		if selectorErr != nil {
			return nil, nil, nil, nil, selectorErr
		}
		qualitySelector = selector
		if len(showSvcs) > 0 && showSvcs[0] != nil {
			episodeController, controllerErr := shows.NewEpisodeQualityController(shows.NewRepository(db), repo, engine, qualitySvc, showSvcs[0].Notifier())
			if controllerErr != nil {
				return nil, nil, nil, nil, controllerErr
			}
			episodeSelector = episodeController
		}
	}
	var dispatchSelector fulfillment.CandidateSelector
	if qualitySelector != nil || episodeSelector != nil {
		dispatchSelector = fulfillment.NewDispatchCandidateSelector(repo, qualitySelector, episodeSelector)
	}
	reconciler, err := fulfillment.NewDownloaderReconciler(repo, engine, dl, fulfillment.RealClock{}, policy.NextEvaluationInterval, policy)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	reconciler.Register(workSched)
	verifier, err := fulfillment.NewContentVerifier(repo, engine, dl, fulfillment.RealClock{}, verificationPolicy)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if len(showSvcs) > 0 {
		var providers []fulfillment.EpisodeMetadataProvider
		for _, svc := range showSvcs {
			if svc != nil {
				providers = append(providers, svc)
			}
		}
		if len(providers) > 0 {
			verifier.SetEpisodeProvider(multiEpisodeProvider{providers: providers})
		}
	}
	if qualitySvc != nil {
		verifier.SetVideoProbe(ffprobeVideoProbe{})
		verifier.SetCodecPolicy(profileCodecPolicy(qualitySvc))
	}
	if err := verifier.Register(workSched); err != nil {
		return nil, nil, nil, nil, err
	}
	trackerSyncer, err := fulfillment.NewTrackerSyncer(repo, fulfillment.RealClock{}, dl, 24*time.Hour)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if err := trackerSyncer.Register(workSched); err != nil {
		return nil, nil, nil, nil, err
	}
	importer, err := fulfillment.NewImporter(repo, engine, fulfillment.RealClock{}, importPolicy)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	importer.SetDownloader(dl)
	importer.SetDestinationResolver(resolver.New(db, settings.NewService(db.DB).Get))
	if qualitySvc != nil {
		qualityCommitter, err := movies.NewQualityImportCommitter(movies.NewRepository(db), repo, qualitySvc)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		var episodeCommitter *shows.QualityImportCommitter
		if len(showSvcs) > 0 && showSvcs[0] != nil {
			episodeCommitter, err = shows.NewQualityImportCommitter(shows.NewRepository(db), repo, qualitySvc)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			if recovered, recoverErr := episodeCommitter.RecoverNonCoveringCurrentVersions(); recoverErr != nil {
				return nil, nil, nil, nil, fmt.Errorf("recover non-covering current quality versions: %w", recoverErr)
			} else if recovered > 0 {
				slog.Info("recovered intents whose current quality version never covered their own episode", "count", recovered)
			}
		}
		importer.SetCommitter(fulfillment.NewDispatchImportCommitter(repo, qualityCommitter, episodeCommitter))
		importer.SetPreflight(fulfillment.NewDispatchImportPreflight(repo, qualityCommitter, episodeCommitter))
	}
	if movieService != nil {
		importer.SetPostCommitter(importPostCommitter{repo: repo, movie: movieService})
	}
	if err := importer.Register(workSched); err != nil {
		return nil, nil, nil, nil, err
	}
	// Movie post-commit projection emits the movie notification after commit.
	// Keep the generic notifier for non-movie runtime compositions only.
	if movieService == nil {
		importer.SetNotifier(importNotifier)
	}
	verifier.SetImporter(importer)
	reconciler.SetContentVerifier(verifier)
	var search *fulfillment.SearchService
	var retry *fulfillment.RetryController
	var upgrades *fulfillment.UpgradeController
	if managedIndexers != nil && qualitySvc != nil {
		var showService *shows.Service
		if len(showSvcs) > 0 {
			showService = showSvcs[0]
		}
		resolver := server.TargetResolver(movieService, showService)
		search, err = fulfillment.NewSearchService(repo, engine, managedIndexers, qualitySvc, fulfillment.RealClock{}, reliabilityPolicy)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		search.SetTargetResolver(resolver)
		verifier.SetTargetResolver(resolver)
		workSched.OnStart(func(ctx context.Context) {
			reRanked, err := search.ReRankStale(ctx)
			if err != nil {
				slog.Error("re-rank stale fulfillment reservoirs", "error", err)
				return
			}
			if reRanked > 0 {
				slog.Info("re-ranked stale fulfillment reservoirs", "count", reRanked)
			}
		})
		retry, err = fulfillment.NewRetryController(repo, engine, managedIndexers, qualitySvc, dl, fulfillment.RealClock{}, retryPolicy, reliabilityPolicy)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		retry.SetTargetResolver(resolver)
		retry.Register(workSched)
		retry.SetCandidateSelector(dispatchSelector)
		if showService != nil {
			retry.SetAdmission(showService.AdmitAutomaticSearch)
		}
		reconciler.SetRetryController(retry)
		upgrades, err = fulfillment.NewUpgradeController(repo, retry, fulfillment.RealClock{})
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if movieService != nil {
			upgrades.SetPolicy(fulfillment.MediaTypeMovie, movieService)
		}
		if showService != nil {
			upgrades.SetPolicy(fulfillment.MediaTypeEpisode, showService)
		}
		upgrades.Register(workSched)
		// A terminal verification rejection leaves the parent intent stuck at attempting; the retry
		// controller moves it back to wanted and restarts the search/successor loop.
		verifier.SetRetryScheduler(func(intentID int64) error {
			return retry.Schedule(intentID, fulfillment.RetryNoResults, time.Time{})
		})
		// A verified attempt that turns out not to cover its own intent (a
		// sibling file inside a multi-file pack) drops that intent back to
		// attempting during import commit; route it through the same restart.
		importer.SetRetryScheduler(func(intentID int64) error {
			return retry.Schedule(intentID, fulfillment.RetryNoResults, time.Time{})
		})
		if recovered, recoverErr := verifier.RecoverStuckIntents(); recoverErr != nil {
			return nil, nil, nil, nil, fmt.Errorf("recover stuck fulfillment intents: %w", recoverErr)
		} else if recovered > 0 {
			slog.Info("recovered stuck fulfillment intents", "count", recovered)
		}
		if recovered, recoverErr := importer.RecoverNonCoveringVerifiedAttempts(); recoverErr != nil {
			return nil, nil, nil, nil, fmt.Errorf("recover non-covering verified attempts: %w", recoverErr)
		} else if recovered > 0 {
			slog.Info("recovered intents stranded by a non-covering verified attempt", "count", recovered)
		}
		if movieService != nil {
			if err := movieService.ConfigureFulfillment(engine, workSched, search, fulfillment.RealClock{}); err != nil {
				return nil, nil, nil, nil, err
			}
			movieService.SetFulfillmentRetryController(retry)
		}
		if len(showSvcs) > 0 && showSvcs[0] != nil {
			if err := showSvcs[0].ConfigureFulfillment(engine, workSched, search, fulfillment.RealClock{}); err != nil {
				return nil, nil, nil, nil, err
			}
			showSvcs[0].SetFulfillmentRetryController(retry)
			if lc := showSvcs[0].Lifecycle(); lc != nil {
				if err := lc.Register(); err != nil {
					return nil, nil, nil, nil, err
				}
				sched, schedErr := shows.NewSchedulingReconciler(lc, dl, fulfillment.RealClock{}, policy.NextEvaluationInterval)
				if schedErr != nil {
					return nil, nil, nil, nil, schedErr
				}
				sched.Register(workSched)
			}
		}
	}
	if err := reconciler.EnsureScheduled(); err != nil {
		return nil, nil, nil, nil, err
	}
	replacement, err := fulfillment.NewReplacementService(repo, engine, dl)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	rankingController, err := fulfillment.NewDownloadRankingController(repo, engine, fulfillment.RealClock{}, policy)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	// Ranking refresh must not reuse RetryController: it releases an attempting intent to wanted
	// before searching, which can strand or duplicate the live download.
	reconciler.SetRankingController(rankingController)
	intervention, err := fulfillment.NewInterventionService(repo, engine, dl, search, replacement, verifier, importer)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	intervention.SetCandidateSelector(dispatchSelector)
	if retry != nil {
		intervention.SetRetryController(retry)
	}
	intervention.SetRankingController(rankingController)
	return workSched, reconciler, intervention, upgrades, nil
}

func retryPolicy(cfg config.RetryPolicyConfig) fulfillment.RetryPolicy {
	version, immediate, maximum, initial, cap, _ := cfg.RetryDurations()
	return fulfillment.RetryPolicy{Version: version, ImmediateSearches: immediate, MaxSearches: maximum, InitialBackoff: initial, MaxBackoff: cap}
}

func sourceReliabilityPolicy(cfg config.SourceReliabilityConfig) fulfillment.SourceReliabilityPolicy {
	version, minimum, halfLife, maximum, _ := cfg.ReliabilitySettings()
	return fulfillment.SourceReliabilityPolicy{Version: version, MinimumSamples: minimum, HalfLife: halfLife, MaxAdjustment: maximum}
}

func healthPolicy(cfg config.AttemptHealthConfig) fulfillment.HealthPolicy {
	r, err := cfg.HealthDurations()
	if err != nil {
		return fulfillment.DefaultHealthPolicy()
	}
	return fulfillment.HealthPolicy{
		Version: r.Version, MetadataGrace: r.MetadataGrace, PeerDiscoveryGrace: r.PeerDiscoveryGrace,
		ThroughputWindow: r.ThroughputWindow, NoProgressWindow: r.NoProgressWindow, ProgressMinBytes: r.ProgressMinBytes,
		TargetETA: r.TargetETA, NormalETACap: r.NormalETACap, NormalETASustain: r.NormalETASustain,
		HardETACap: r.HardETACap, HardETASustain: r.HardETASustain, AvailabilitySustain: r.AvailabilitySustain,
		NextEvaluationInterval: r.NextEvaluationInterval, SwitchMargin: r.SwitchMargin, SwitchDwell: r.SwitchDwell,
		SwitchCooldown: r.SwitchCooldown, MaxSwitchAttempts: r.MaxSwitchAttempts, SwitchWindow: r.SwitchWindow,
		TrialObservation: r.TrialObservation,
	}
}

func verificationPolicy(cfg config.VerificationConfig) fulfillment.VerificationPolicy {
	version, minimum, extensions, stability, probe, _ := cfg.VerificationSettings()
	return fulfillment.VerificationPolicy{Version: version, MinimumBytes: minimum, AllowedExtensions: extensions, StabilityDelay: stability, ProbeEnabled: probe}
}

func importPolicy(cfg config.ImportConfig) fulfillment.ImportPolicy {
	version, mode, _ := cfg.ImportSettings()
	return fulfillment.ImportPolicy{Version: version, Mode: mode}
}

func startFulfillmentRuntime(workSched *fulfillment.Scheduler, reconciler *fulfillment.DownloaderReconciler) {
	if workSched != nil {
		workSched.Start()
	}
}

func stopFulfillmentRuntime(ctx context.Context, workSched *fulfillment.Scheduler, reconciler *fulfillment.DownloaderReconciler) error {
	if workSched == nil {
		return nil
	}
	return workSched.Stop(ctx)
}

func downloaderReconciliationSource(reconciler *fulfillment.DownloaderReconciler) admin.DownloaderReconciliationSource {
	if reconciler == nil {
		return nil
	}
	return reconciler
}

// seedSettings stores the TMDb key and media folders from config or env on a
// fresh install, then loads what the database holds, which wins afterwards.
func seedSettings(settingsSvc *settings.Service, cfg *config.Config) (string, error) {
	tmdbKey, err := settingsSvc.Seed(settings.KeyTMDBAPIKey, cfg.TMDB.APIKey)
	if err != nil {
		return "", err
	}
	moviesPath, err := settingsSvc.Seed(settings.KeyMoviesPath, cfg.Media.MoviesPath)
	if err != nil {
		return "", err
	}
	showsPath, err := settingsSvc.Seed(settings.KeyShowsPath, cfg.Media.ShowsPath)
	if err != nil {
		return "", err
	}
	cfg.SetMediaPaths(config.MediaConfig{MoviesPath: moviesPath, ShowsPath: showsPath})
	return tmdbKey, nil
}

// skipSetupForWorkingInstall marks setup done for an install that starts with
// an account and every required setting, such as one upgraded from before the
// setup screen existed. Call it only when an account exists.
func skipSetupForWorkingInstall(settingsSvc *settings.Service, cfg *config.Config, tmdbKey string) error {
	media := cfg.MediaPaths()
	if tmdbKey == "" || media.MoviesPath == "" || media.ShowsPath == "" {
		return nil
	}
	_, err := settingsSvc.Seed(settings.KeySetupCompleted, "true")
	return err
}

// applySettingChanges hands values saved in Settings to the running services.
func applySettingChanges(cfg *config.Config, tmdbClient *tmdb.Client, librarySvc *library.Service) func(key, value string) {
	var mu sync.Mutex
	return func(key, value string) {
		mu.Lock()
		defer mu.Unlock()
		media := cfg.MediaPaths()
		switch key {
		case settings.KeyTMDBAPIKey:
			tmdbClient.SetAPIKey(value)
		case settings.KeyMoviesPath:
			media.MoviesPath = value
			cfg.SetMediaPaths(media)
			if err := librarySvc.SetRoot(value); err != nil {
				log.Printf("Movie library keeps its previous folder: %v", err)
			}
		case settings.KeyShowsPath:
			media.ShowsPath = value
			cfg.SetMediaPaths(media)
		}
	}
}

func newSubtitleService(sqlDB *sql.DB) *subtitles.Service {
	svc := subtitles.NewService(subtitles.NewRepository(sqlDB))
	svc.SetProbe(subtitles.FFprobeProbe{})
	if path, err := exec.LookPath("ffprobe"); err == nil {
		log.Printf("Media probing available (ffprobe: %s)", path)
	} else {
		log.Printf("Media probing unavailable: ffprobe not found in PATH; embedded subtitle tracks, audio language and runtime stay unknown")
	}
	return svc
}
