package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

func TestSeerrRuntimeTarget(t *testing.T) {
	cases := []struct {
		name           string
		envURL         string
		envServerKey   string
		integration    *fulfillment.SeerrIntegration
		integrationErr error
		wantEnabled    bool
		wantBaseURL    string
		wantServerKey  string
	}{
		{"env url defaults key to url", "http://seerr:5055", "", nil, fulfillment.ErrNotFound, true, "http://seerr:5055", "http://seerr:5055"},
		{"env url with explicit key", "http://seerr:5055", "primary", nil, fulfillment.ErrNotFound, true, "http://seerr:5055", "primary"},
		{"dashboard enabled", "", "", &fulfillment.SeerrIntegration{BaseURL: "http://seerr:5055", Enabled: true}, nil, true, "http://seerr:5055", "http://seerr:5055"},
		{"dashboard disabled", "", "", &fulfillment.SeerrIntegration{BaseURL: "http://seerr:5055", Enabled: false}, nil, false, "", ""},
		{"dashboard empty url", "", "", &fulfillment.SeerrIntegration{BaseURL: "", Enabled: true}, nil, false, "", ""},
		{"nothing configured", "", "", nil, fulfillment.ErrNotFound, false, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			enabled, baseURL, serverKey := seerrRuntimeTarget(tc.envURL, tc.envServerKey, tc.integration, tc.integrationErr)
			if enabled != tc.wantEnabled || baseURL != tc.wantBaseURL || serverKey != tc.wantServerKey {
				t.Errorf("got (%v, %q, %q), want (%v, %q, %q)", enabled, baseURL, serverKey, tc.wantEnabled, tc.wantBaseURL, tc.wantServerKey)
			}
		})
	}
}

// TestConfigureSeerrRuntimeFromDashboard covers a dashboard-saved integration with no
// ARRGO__SEERR__* env: the runtime is enabled and a reconcile records a healthy state.
func TestConfigureSeerrRuntimeFromDashboard(t *testing.T) {
	db := newTestDB(t)
	repo := fulfillment.NewRepository(db.DB)
	fakeSeerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"3.4.1"}`))
	}))
	defer fakeSeerr.Close()

	if _, err := repo.UpdateSeerrIntegration(fulfillment.SeerrIntegrationInput{
		BaseURL: fakeSeerr.URL, APIKey: "token", Enabled: true,
		TimeoutSeconds: 15, MinimumVersionMajor: 3, RateLimitSeconds: 1,
	}, 0, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	sched := fulfillment.NewScheduler(repo, fulfillment.RealClock{})
	reconciler, err := configureSeerrRuntime(sched, db, config.SeerrConfig{}, nil, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reconciler == nil {
		t.Fatal("expected a reconciler for a dashboard-configured integration")
	}
	if err := reconciler.Reconcile(t.Context()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	health, err := repo.GetSeerrIntegrationHealth()
	if err != nil {
		t.Fatal(err)
	}
	if health.State != "healthy" || health.Version != "3.4.1" {
		t.Fatalf("health = %+v, want healthy 3.4.1", health)
	}
}

func TestConfigureSeerrRuntimeRequiresConfiguredIntegration(t *testing.T) {
	db := newTestDB(t)
	repo := fulfillment.NewRepository(db.DB)
	sched := fulfillment.NewScheduler(repo, fulfillment.RealClock{})
	reconciler, err := configureSeerrRuntime(sched, db, config.SeerrConfig{}, nil, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reconciler != nil {
		t.Fatal("expected no reconciler without a configured integration")
	}
}

func TestSeerrSyncAPIKeyUsesTheKeySavedInSettings(t *testing.T) {
	repo := fulfillment.NewRepository(newTestDB(t).DB)
	cfg := config.SeerrConfig{ServerKey: "correlation-key"}
	if got := seerrSyncAPIKey(cfg, repo); got != "" {
		t.Fatalf("key = %q, want empty when no API key is known (never the server key)", got)
	}
	if _, err := repo.UpdateSeerrIntegration(fulfillment.SeerrIntegrationInput{BaseURL: "http://seerr:5055", APIKey: "stored-key", Enabled: true}, 0, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if got := seerrSyncAPIKey(cfg, repo); got != "stored-key" {
		t.Fatalf("key = %q, want the API key saved in Settings", got)
	}
	cfg.APIKey = "env-key"
	if got := seerrSyncAPIKey(cfg, repo); got != "env-key" {
		t.Fatalf("key = %q, want the configured Seerr API key", got)
	}
}

func TestSeedSeerrIntegrationFromConfigOnce(t *testing.T) {
	db := newTestDB(t)
	repo := fulfillment.NewRepository(db.DB)
	if err := seedSeerrIntegration(repo, config.SeerrConfig{URL: "http://seerr:5055", APIKey: "k"}); err != nil {
		t.Fatal(err)
	}
	rc, err := repo.SeerrIntegrationRuntimeConfig()
	if err != nil || !rc.Enabled || rc.BaseURL != "http://seerr:5055" || rc.APIKey != "k" {
		t.Fatalf("runtime config = %+v, %v", rc, err)
	}
	// The database stays authoritative: a changed env must not overwrite the stored row.
	if err := seedSeerrIntegration(repo, config.SeerrConfig{URL: "http://other", APIKey: "x"}); err != nil {
		t.Fatal(err)
	}
	if rc, _ = repo.SeerrIntegrationRuntimeConfig(); rc.BaseURL != "http://seerr:5055" {
		t.Fatalf("seed overwrote stored row: %+v", rc)
	}
}

func TestEnsureSeerrSyncsEnablesRadarrAndSonarr(t *testing.T) {
	var mu sync.Mutex
	put := map[string]bool{}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/settings/radarr"):
			_, _ = w.Write([]byte(`[{"id":1,"name":"radarr","hostname":"radarr","port":8080}]`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/settings/sonarr"):
			_, _ = w.Write([]byte(`[{"id":2,"name":"sonarr","hostname":"sonarr","port":8080}]`))
		case r.Method == http.MethodPut:
			mu.Lock()
			put[r.URL.Path] = true
			mu.Unlock()
		}
	}))
	defer fake.Close()
	ensureSeerrSyncs(fake.URL, "key", "arrgo", 8080)
	mu.Lock()
	defer mu.Unlock()
	if !put["/api/v1/settings/radarr/1"] || !put["/api/v1/settings/sonarr/2"] {
		t.Fatalf("PUTs = %v, want radarr and sonarr sync enabled", put)
	}
}
