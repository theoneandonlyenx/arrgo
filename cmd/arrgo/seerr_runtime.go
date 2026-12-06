package main

import (
	"context"
	"errors"
	"log"
	"os"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/logger"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/seerr"
)

// seerrRuntimeTarget decides whether Seerr coordination runs and where it points. ARRGO__SEERR__*
// env vars win when set; otherwise the stored integration must be enabled and have a URL. The
// server key defaults to the base URL.
func seerrRuntimeTarget(envURL, envServerKey string, integration *fulfillment.SeerrIntegration, integrationErr error) (enabled bool, baseURL, serverKey string) {
	if envURL != "" {
		key := envServerKey
		if key == "" {
			key = envURL
		}
		return true, envURL, key
	}
	if integrationErr != nil || integration == nil || !integration.Enabled || integration.BaseURL == "" {
		return false, "", ""
	}
	return true, integration.BaseURL, integration.BaseURL
}

// configureSeerrRuntime wires Seerr reconciliation into the work scheduler; it returns nil when
// Seerr is not configured.
func configureSeerrRuntime(workSched *fulfillment.Scheduler, db *database.DB, cfg config.SeerrConfig, movieSvc *movies.Service, selfPort int, loggerSvc *logger.Service) (*fulfillment.SeerrReconciler, error) {
	repo := fulfillment.NewRepository(db.DB)
	integration, integrationErr := repo.GetSeerrIntegration()
	enabled, baseURL, serverKey := seerrRuntimeTarget(cfg.URL, cfg.ServerKey, integration, integrationErr)
	if !enabled {
		return nil, nil
	}
	interval, err := cfg.ReconcileInterval()
	if err != nil {
		return nil, err
	}
	if _, err := repo.EnsureExternalServer(&fulfillment.ExternalServer{
		Source: "seerr", ServerKey: serverKey, BaseURL: baseURL, CreatedAt: time.Now().UTC(),
	}); err != nil {
		return nil, err
	}
	client := seerr.NewManagedClient(repo, nil)
	if movieSvc != nil {
		movieSvc.ConfigureSeerrCancellation(client)
	}
	reconciler, err := fulfillment.NewSeerrReconciler(repo, fulfillment.RealClock{}, seerrAuditClient{client: client, logs: loggerSvc}, interval)
	if err != nil {
		return nil, err
	}
	if err := reconciler.Register(workSched); err != nil {
		return nil, err
	}
	enableSeerrSync(cfg, repo, baseURL, selfPort)
	return reconciler, nil
}

// enableSeerrSync flips syncEnabled on the Seerr Radarr server that points at
// ArrGo so Seerr's scanner and download tracker poll ArrGo's v3 API. Without
// it Seerr never populates downloadStatus, and the request portal stays on
// "Requested". Best effort: never blocks or fails startup.
func enableSeerrSync(cfg config.SeerrConfig, repo *fulfillment.Repository, baseURL string, selfPort int) {
	key := seerrSyncAPIKey(cfg, repo)
	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		hostname = "arrgo"
	}
	go ensureSeerrSyncs(baseURL, key, hostname, selfPort)
}

// ensureSeerrSyncs enables library sync for both the Radarr and Sonarr servers; each is best
// effort and independent, since Seerr may only have one of them pointed at ArrGo.
func ensureSeerrSyncs(baseURL, key, hostname string, selfPort int) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := seerr.EnsureRadarrSyncEnabled(ctx, baseURL, key, hostname, selfPort, 10*time.Second); err != nil {
		log.Printf("Seerr Radarr sync enablement skipped: %v", err)
	}
	if err := seerr.EnsureSonarrSyncEnabled(ctx, baseURL, key, hostname, selfPort, 10*time.Second); err != nil {
		log.Printf("Seerr Sonarr sync enablement skipped: %v", err)
	}
}

// seedSeerrIntegration stores the ARRGO__SEERR__* config as the integration row on first start
// only; afterwards the database (Settings UI) is authoritative.
func seedSeerrIntegration(repo *fulfillment.Repository, cfg config.SeerrConfig) error {
	if cfg.URL == "" {
		return nil
	}
	if _, err := repo.GetSeerrIntegration(); !errors.Is(err, fulfillment.ErrNotFound) {
		return err
	}
	_, err := repo.UpdateSeerrIntegration(fulfillment.SeerrIntegrationInput{
		BaseURL: cfg.URL, APIKey: cfg.APIKey, Enabled: true,
		TimeoutSeconds: 15, MinimumVersionMajor: 3, RateLimitSeconds: 1,
	}, 0, time.Now().UTC())
	return err
}

// server_key only correlates requests; Seerr authenticates with its API key.
// seerrSyncAPIKey reads the stored secret through SeerrIntegrationCredentials:
// GetSeerrIntegration never loads it, so a key saved in Settings was ignored.
func seerrSyncAPIKey(cfg config.SeerrConfig, repo *fulfillment.Repository) string {
	if cfg.APIKey != "" {
		return cfg.APIKey
	}
	if _, key, _, err := repo.SeerrIntegrationCredentials(); err == nil {
		return key
	}
	return ""
}
