package indexer_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

func syncedConfig(app, name, baseURL string) indexer.Configuration {
	return indexer.Configuration{
		Kind: "torznab", Name: name, BaseURL: baseURL, APIKey: "secret", Enabled: true,
		Categories: []string{indexer.CategoryMovies}, RateLimit: time.Millisecond, Timeout: time.Second,
		ArrApp: app, ArrResource: json.RawMessage(`{"name":"` + name + `"}`),
	}
}

func newSyncService(t *testing.T, repo *indexer.Repository, adapter *serviceAdapter) *indexer.Service {
	t.Helper()
	factory := func(indexer.Configuration) (indexer.Indexer, error) { return adapter, nil }
	service := indexer.NewService(repo, indexer.NewRegistry(map[string]indexer.Factory{"torznab": factory}), newServiceClock())
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("reload: %v", err)
	}
	return service
}

func TestSyncedConfigurationPersistsSourceAndSurvivesRestart(t *testing.T) {
	repo, _ := newServiceDatabase(t)
	adapter := &serviceAdapter{descriptor: indexer.Descriptor{Kind: "torznab", Categories: []string{indexer.CategoryMovies}}}
	service := newSyncService(t, repo, adapter)
	ctx := context.Background()

	saved, err := service.SaveSyncedConfiguration(ctx, syncedConfig("radarr", "Alpha", "https://a.example/api"))
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if saved.Source != indexer.SourceProwlarr || saved.ArrApp != "radarr" || !strings.Contains(string(saved.ArrResource), "Alpha") {
		t.Fatalf("saved view = %+v", saved)
	}
	body, _ := json.Marshal(saved)
	if !strings.Contains(string(body), `"source":"prowlarr"`) || strings.Contains(string(body), "secret") {
		t.Fatalf("view json = %s", body)
	}

	restarted := newSyncService(t, repo, adapter)
	got, err := restarted.SyncedConfiguration(ctx, "radarr", saved.ID)
	if err != nil || got.Name != "Alpha" || !got.HasAPIKey {
		t.Fatalf("after restart = %+v, %v", got, err)
	}
}

func TestSyncedConfigurationIsIdempotentAndKeepsBlankKey(t *testing.T) {
	repo, _ := newServiceDatabase(t)
	service := newSyncService(t, repo, &serviceAdapter{})
	ctx := context.Background()
	first, err := service.SaveSyncedConfiguration(ctx, syncedConfig("radarr", "Alpha", "https://a.example/api"))
	if err != nil {
		t.Fatal(err)
	}
	again := syncedConfig("radarr", "Alpha renamed", "https://a.example/api")
	again.APIKey = ""
	second, err := service.SaveSyncedConfiguration(ctx, again)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID || second.Name != "Alpha renamed" {
		t.Fatalf("second = %+v, want update of %d", second, first.ID)
	}
	stored, err := repo.GetConfiguration(ctx, first.ID)
	if err != nil || stored.APIKey != "secret" {
		t.Fatalf("stored key = %q, %v", stored.APIKey, err)
	}
	if list, _ := service.SyncedConfigurations(ctx, "radarr"); len(list) != 1 {
		t.Fatalf("list = %d rows", len(list))
	}
}

func TestSyncedConfigurationNameCollisionIsSuffixed(t *testing.T) {
	repo, _ := newServiceDatabase(t)
	service := newSyncService(t, repo, &serviceAdapter{})
	ctx := context.Background()
	if _, err := service.CreateConfiguration(ctx, indexer.Configuration{
		Kind: "torznab", Name: "Shared", BaseURL: "https://own.example/api", Enabled: true,
		Categories: []string{indexer.CategoryMovies}, RateLimit: time.Millisecond, Timeout: time.Second,
	}); err != nil {
		t.Fatal(err)
	}
	radarr, err := service.SaveSyncedConfiguration(ctx, syncedConfig("radarr", "Shared", "https://a.example/api"))
	if err != nil {
		t.Fatal(err)
	}
	sonarr, err := service.SaveSyncedConfiguration(ctx, syncedConfig("sonarr", "Shared", "https://a.example/api"))
	if err != nil {
		t.Fatal(err)
	}
	if radarr.Name != "Shared (Radarr)" || sonarr.Name != "Shared (Sonarr)" {
		t.Fatalf("names = %q, %q", radarr.Name, sonarr.Name)
	}
}

func TestSyncedConfigurationIsolationAndReadOnlyGuard(t *testing.T) {
	repo, _ := newServiceDatabase(t)
	service := newSyncService(t, repo, &serviceAdapter{})
	ctx := context.Background()
	radarr, err := service.SaveSyncedConfiguration(ctx, syncedConfig("radarr", "Alpha", "https://a.example/api"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SyncedConfiguration(ctx, "sonarr", radarr.ID); !errors.Is(err, indexer.ErrConfigurationNotFound) {
		t.Fatalf("other app get = %v", err)
	}
	if err := service.DeleteSyncedConfiguration(ctx, "sonarr", radarr.ID); !errors.Is(err, indexer.ErrConfigurationNotFound) {
		t.Fatalf("other app delete = %v", err)
	}
	if _, err := service.SaveSyncedConfiguration(ctx, func() indexer.Configuration {
		c := syncedConfig("sonarr", "Alpha", "https://a.example/api")
		c.ID = radarr.ID
		return c
	}()); !errors.Is(err, indexer.ErrConfigurationNotFound) {
		t.Fatalf("other app update = %v", err)
	}

	update := syncedConfig("radarr", "Hacked", "https://a.example/api")
	update.ID, update.Source = radarr.ID, ""
	if _, err := service.UpdateConfiguration(ctx, update); !errors.Is(err, indexer.ErrReadOnlyConfiguration) {
		t.Fatalf("admin update = %v", err)
	}
	if err := service.DeleteConfiguration(ctx, radarr.ID); !errors.Is(err, indexer.ErrReadOnlyConfiguration) {
		t.Fatalf("admin delete = %v", err)
	}
	if _, err := service.CreateConfiguration(ctx, func() indexer.Configuration {
		c := syncedConfig("radarr", "Forged", "https://f.example/api")
		c.Source = indexer.SourceProwlarr
		return c
	}()); !errors.Is(err, indexer.ErrReadOnlyConfiguration) {
		t.Fatalf("admin create with source = %v", err)
	}
	if err := service.DeleteSyncedConfiguration(ctx, "radarr", radarr.ID); err != nil {
		t.Fatalf("synced delete = %v", err)
	}
}

func TestNewznabIsStoredButNeverSearched(t *testing.T) {
	repo, _ := newServiceDatabase(t)
	adapter := &serviceAdapter{descriptor: indexer.Descriptor{Kind: "torznab", Categories: []string{indexer.CategoryMovies}}}
	service := newSyncService(t, repo, adapter)
	ctx := context.Background()
	usenet := syncedConfig("radarr", "Usenet", "https://n.example/api")
	usenet.Kind = indexer.KindNewznab
	saved, err := service.SaveSyncedConfiguration(ctx, usenet)
	if err != nil {
		t.Fatalf("save newznab: %v", err)
	}
	if err := service.Reload(ctx); err != nil {
		t.Fatalf("reload: %v", err)
	}
	_, _, _ = service.SearchAll(ctx, "movie", indexer.SearchOptions{Category: indexer.CategoryMovies, Page: 1})
	if searches, probes := adapter.calls(); searches != 0 || probes != 0 {
		t.Fatalf("newznab contacted: search=%d probe=%d", searches, probes)
	}
	if err := service.ProbeDraft(ctx, usenet); err != nil {
		t.Fatalf("newznab probe = %v", err)
	}
	if _, err := service.SyncedConfiguration(ctx, "radarr", saved.ID); err != nil {
		t.Fatal(err)
	}
}

func TestProbeDraftDoesNotPersistAndHidesFailureDetail(t *testing.T) {
	repo, _ := newServiceDatabase(t)
	adapter := &serviceAdapter{probe: func(context.Context) error { return errors.New("dial https://x.example/api?apikey=secret") }}
	service := newSyncService(t, repo, adapter)
	ctx := context.Background()

	err := service.ProbeDraft(ctx, syncedConfig("radarr", "Draft", "https://a.example/api"))
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("probe err = %v", err)
	}
	if _, probes := adapter.calls(); probes != 1 {
		t.Fatalf("probes = %d", probes)
	}
	list, err := repo.ListConfigurations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		if c.Name == "Draft" {
			t.Fatal("draft probe persisted a row")
		}
	}

	bad := syncedConfig("radarr", "Draft", "ftp://a.example/api")
	if err := service.ProbeDraft(ctx, bad); indexer.KindOf(err) != indexer.ErrKindInvalidConfiguration {
		t.Fatalf("invalid draft kind = %v", err)
	}
}
