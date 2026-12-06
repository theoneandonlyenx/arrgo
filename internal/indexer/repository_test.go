package indexer_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"

	_ "github.com/mattn/go-sqlite3"
)

var repositoryTestTime = time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)

func newTestRepository(t *testing.T) *indexer.Repository {
	t.Helper()
	return indexer.NewRepository(newTestDatabase(t).DB)
}

func newTestDatabase(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "indexers.db")})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestRepositoryRoundTripAndRecordHealth(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepository(t)
	created, err := repo.SaveConfiguration(ctx, indexer.Configuration{
		Kind:       "bitsearch",
		Name:       "BitSearch",
		BaseURL:    "https://api.bitsearch.to",
		APIKey:     "key",
		Cookie:     "session=cookie",
		Enabled:    true,
		Categories: []string{"movies", "tv"},
		RateLimit:  200 * time.Millisecond,
		Timeout:    15 * time.Second,
	})
	if err != nil {
		t.Fatalf("save configuration: %v", err)
	}
	if created.ID == 0 || created.Revision != 1 || created.Health != indexer.HealthUnknown || created.UpdatedAt.IsZero() {
		t.Fatalf("created configuration = %#v", created)
	}

	if applied, err := repo.RecordHealth(ctx, created.ID, created.Revision, indexer.HealthHealthy, "", repositoryTestTime); err != nil || !applied {
		t.Fatalf("record healthy: %v", err)
	}
	failureAt := repositoryTestTime.Add(time.Minute)
	if applied, err := repo.RecordHealth(ctx, created.ID, created.Revision, indexer.HealthDegraded, "timeout", failureAt); err != nil || !applied {
		t.Fatalf("record degraded: %v", err)
	}

	got, err := repo.ListConfigurations(ctx)
	if err != nil {
		t.Fatalf("list configurations: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("configuration count = %d, want 1", len(got))
	}
	if !reflect.DeepEqual(got[0].Categories, []string{"movies", "tv"}) ||
		got[0].RateLimit != 200*time.Millisecond || got[0].Timeout != 15*time.Second ||
		got[0].Health != indexer.HealthDegraded || got[0].Reason != "timeout" ||
		!got[0].LastSuccessAt.Equal(repositoryTestTime) || !got[0].LastFailureAt.Equal(failureAt) {
		t.Errorf("round trip = %#v", got[0])
	}

	if err := repo.DeleteConfiguration(ctx, created.ID); err != nil {
		t.Fatalf("delete configuration: %v", err)
	}
	if err := repo.DeleteConfiguration(ctx, created.ID); !errors.Is(err, indexer.ErrConfigurationNotFound) {
		t.Errorf("delete missing configuration = %v, want ErrConfigurationNotFound", err)
	}
}

func TestRepositoryRevisionDiscardsStaleHealth(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepository(t)
	created, err := repo.SaveConfiguration(ctx, indexer.Configuration{
		Kind: "bitsearch", Name: "Old", BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Second, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("create configuration: %v", err)
	}
	created.Name = "New"
	updated, err := repo.SaveConfiguration(ctx, created)
	if err != nil {
		t.Fatalf("update configuration: %v", err)
	}
	if updated.Revision != created.Revision+1 {
		t.Fatalf("updated revision = %d, want %d", updated.Revision, created.Revision+1)
	}
	applied, err := repo.RecordHealth(ctx, created.ID, created.Revision, indexer.HealthHealthy, "", repositoryTestTime)
	if err != nil || applied {
		t.Fatalf("stale health applied=%v error=%v", applied, err)
	}
	configurations, err := repo.ListConfigurations(ctx)
	if err != nil {
		t.Fatalf("list configurations: %v", err)
	}
	if len(configurations) != 1 || configurations[0].Health != indexer.HealthUnknown {
		t.Fatalf("stale health changed configuration: %#v", configurations)
	}
}

func TestRepositoryUpdateClearsStaleHealth(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepository(t)
	configuration, err := repo.SaveConfiguration(ctx, indexer.Configuration{
		Kind: "bitsearch", Name: "Source", BaseURL: "https://old.example", Enabled: true, RateLimit: time.Second, Timeout: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.RecordHealth(ctx, configuration.ID, configuration.Revision, indexer.HealthDegraded, indexer.HealthReasonInvalidConfiguration, repositoryTestTime); err != nil {
		t.Fatal(err)
	}
	configuration.BaseURL = "https://configured.example"
	updated, err := repo.SaveConfiguration(ctx, configuration)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Health != indexer.HealthUnknown || updated.Reason != "" || !updated.LastSuccessAt.IsZero() || !updated.LastFailureAt.IsZero() {
		t.Fatalf("updated configuration retained stale health: %#v", updated)
	}
}

func TestRepositoryBootstrapDoesNotOverwriteManagedConfiguration(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepository(t)
	if err := repo.Bootstrap(ctx, []indexer.Configuration{{
		Kind: "bitsearch", Name: "BitSearch", BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Second, Timeout: time.Second,
	}}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	saved, err := repo.SaveConfiguration(ctx, indexer.Configuration{
		ID: 1, Kind: "bitsearch", Name: "Mine", BaseURL: "https://managed.example", Enabled: false, RateLimit: time.Second, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("save managed configuration: %v", err)
	}
	if err := repo.Bootstrap(ctx, []indexer.Configuration{{
		Kind: "bitsearch", Name: "YAML", BaseURL: "https://yaml.example", Enabled: true, RateLimit: time.Second, Timeout: time.Second,
	}}); err != nil {
		t.Fatalf("second bootstrap: %v", err)
	}
	got, err := repo.ListConfigurations(ctx)
	if err != nil {
		t.Fatalf("list configurations: %v", err)
	}
	if len(got) != 1 || got[0].Name != saved.Name || got[0].Enabled {
		t.Fatalf("bootstrap overwrote managed record: %#v", got)
	}
}

func TestRepositoryBootstrapAddsOnlyMissingKinds(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepository(t)
	defaults := []indexer.Configuration{
		{Kind: "bitsearch", Name: "BitSearch", BaseURL: "https://bitsearch.example", Enabled: true, RateLimit: time.Second, Timeout: time.Second},
		{Kind: "torrentdownload", Name: "TorrentDownload", BaseURL: "https://torrentdownload.example", Enabled: true, RateLimit: time.Second, Timeout: time.Second},
	}
	if err := repo.Bootstrap(ctx, defaults[:1]); err != nil {
		t.Fatalf("first bootstrap: %v", err)
	}
	if err := repo.Bootstrap(ctx, defaults); err != nil {
		t.Fatalf("second bootstrap: %v", err)
	}
	got, err := repo.ListConfigurations(ctx)
	if err != nil {
		t.Fatalf("list configurations: %v", err)
	}
	if len(got) != 2 || got[0].Kind != "bitsearch" || got[1].Kind != "torrentdownload" {
		t.Fatalf("bootstrap configurations = %#v", got)
	}
}

func TestRepositoryAllowsMultipleConfigurationsOfSameKindAndBootstrapStaysIdempotent(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepository(t)
	first, err := repo.SaveConfiguration(ctx, indexer.Configuration{
		Kind: "torznab", Name: "Tracker A", BaseURL: "https://tracker-a.example", RateLimit: time.Second, Timeout: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := repo.SaveConfiguration(ctx, indexer.Configuration{
		Kind: "torznab", Name: "Tracker B", BaseURL: "https://tracker-b.example", RateLimit: time.Second, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("save second Torznab configuration: %v", err)
	}
	if first.ID == second.ID {
		t.Fatal("same-kind configurations share an ID")
	}
	defaults := []indexer.Configuration{{Kind: "torznab", Name: "Bootstrap Torznab", BaseURL: "https://bootstrap.example", RateLimit: time.Second, Timeout: time.Second}}
	if err := repo.Bootstrap(ctx, defaults); err != nil {
		t.Fatal(err)
	}
	got, err := repo.ListConfigurations(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("bootstrap duplicated an existing kind: %#v, %v", got, err)
	}
}

func TestRepositoryBootstrapIsSafeWhenCalledConcurrently(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepository(t)
	defaults := []indexer.Configuration{{
		Kind: "bitsearch", Name: "BitSearch", BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Second, Timeout: time.Second,
	}}
	errs := make(chan error, 2)
	var group sync.WaitGroup
	for range 2 {
		group.Add(1)
		go func() {
			defer group.Done()
			errs <- repo.Bootstrap(ctx, defaults)
		}()
	}
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent bootstrap: %v", err)
		}
	}
	got, err := repo.ListConfigurations(ctx)
	if err != nil {
		t.Fatalf("list configurations: %v", err)
	}
	if len(got) != 1 || got[0].Kind != "bitsearch" {
		t.Fatalf("concurrent bootstrap configurations = %#v", got)
	}
}

func TestProjectConfigurationEmitsEmptyCategoriesArray(t *testing.T) {
	encoded, err := json.Marshal(indexer.ProjectConfiguration(indexer.Configuration{}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"categories":[]`) {
		t.Fatalf("projection = %s, want empty categories array", encoded)
	}
}

func TestRepositoryRejectsInvalidConfiguration(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepository(t)
	for _, configuration := range []indexer.Configuration{
		{Name: "Missing kind", BaseURL: "https://indexer.example", RateLimit: time.Second, Timeout: time.Second},
		{Kind: "bitsearch", RateLimit: time.Second, Timeout: time.Second},
		{Kind: "bitsearch", Name: "Blank URL", BaseURL: "   ", RateLimit: time.Second, Timeout: time.Second},
		{Kind: "bitsearch", Name: "Bad URL", BaseURL: "ftp://example.test", RateLimit: time.Second, Timeout: time.Second},
		{Kind: "bitsearch", Name: "No rate", BaseURL: "https://indexer.example", RateLimit: 0, Timeout: time.Second},
		{Kind: "bitsearch", Name: "No timeout", BaseURL: "https://indexer.example", RateLimit: time.Second, Timeout: 0},
		{Kind: "bitsearch", Name: "Excessive timeout", BaseURL: "https://indexer.example", RateLimit: time.Second, Timeout: 6 * time.Minute},
	} {
		if _, err := repo.SaveConfiguration(ctx, configuration); err == nil {
			t.Errorf("SaveConfiguration(%#v) succeeded", configuration)
		}
	}
}

func TestRepositoryRejectsBaseURLCredentialsQueryAndFragment(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepository(t)
	for _, configuration := range []indexer.Configuration{
		{Kind: "bitsearch", Name: "Credentials", BaseURL: "https://user:secret@indexer.example/search", RateLimit: time.Second, Timeout: time.Second},
		{Kind: "torrentdownload", Name: "Query", BaseURL: "https://indexer.example/search?api_key=secret", RateLimit: time.Second, Timeout: time.Second},
		{Kind: "eztv", Name: "Fragment", BaseURL: "https://indexer.example/search#secret", RateLimit: time.Second, Timeout: time.Second},
	} {
		if _, err := repo.SaveConfiguration(ctx, configuration); err == nil {
			t.Errorf("SaveConfiguration(%q) accepted secret-bearing base URL %q", configuration.Name, configuration.BaseURL)
		}
	}
	if _, err := repo.SaveConfiguration(ctx, indexer.Configuration{
		Kind: "path", Name: "Reverse proxy", BaseURL: "https://indexer.example/proxy/indexer", RateLimit: time.Second, Timeout: time.Second,
	}); err != nil {
		t.Fatalf("SaveConfiguration rejected reverse-proxy path: %v", err)
	}
}

func TestRepositoryRecordHealthRejectsUnrecognizedReason(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepository(t)
	configuration, err := repo.SaveConfiguration(ctx, indexer.Configuration{
		Kind: "bitsearch", Name: "BitSearch", BaseURL: "https://indexer.example", RateLimit: time.Second, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("save configuration: %v", err)
	}
	if _, err := repo.RecordHealth(ctx, configuration.ID, configuration.Revision, indexer.HealthDegraded, "remote token=secret", repositoryTestTime); err == nil {
		t.Fatal("RecordHealth accepted opaque remote reason")
	}
	got, err := repo.ListConfigurations(ctx)
	if err != nil {
		t.Fatalf("list configurations: %v", err)
	}
	if len(got) != 1 || got[0].Health != indexer.HealthUnknown || got[0].Reason != "" {
		t.Fatalf("rejected health reason persisted: %#v", got)
	}
}

func TestRepositoryRecordHealthAllowsKnownReasons(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepository(t)
	configuration, err := repo.SaveConfiguration(ctx, indexer.Configuration{
		Kind: "bitsearch", Name: "BitSearch", BaseURL: "https://indexer.example", RateLimit: time.Second, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("save configuration: %v", err)
	}
	for _, reason := range []indexer.HealthReason{
		"", indexer.HealthReasonTimeout, indexer.HealthReasonUnauthorized, indexer.HealthReasonRateLimited,
		indexer.HealthReasonUnavailable, indexer.HealthReasonMalformed, indexer.HealthReasonCancelled,
		indexer.HealthReasonInvalidConfiguration,
	} {
		if applied, err := repo.RecordHealth(ctx, configuration.ID, configuration.Revision, indexer.HealthDegraded, reason, repositoryTestTime); err != nil || !applied {
			t.Errorf("RecordHealth(%q): %v", reason, err)
		}
	}
}

func TestRepositoryDoesNotProjectUntrustedURLOrReason(t *testing.T) {
	view := indexer.ProjectConfiguration(indexer.Configuration{
		BaseURL: "https://user:secret@indexer.example/path?token=secret#secret",
		Reason:  "remote token=secret",
	})
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("marshal view: %v", err)
	}
	if view.BaseURL != "" || view.Reason != "" || strings.Contains(string(encoded), "secret") {
		t.Fatalf("untrusted values projected: %s", encoded)
	}
}

func TestRepositoryNeverReturnsSecrets(t *testing.T) {
	view := indexer.ProjectConfiguration(indexer.Configuration{APIKey: "secret", Cookie: "sid=secret"})
	if !view.HasAPIKey || !view.HasCookie {
		t.Fatal("secret presence was lost")
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("marshal view: %v", err)
	}
	if strings.Contains(string(encoded), "secret") {
		t.Fatalf("secret leaked: %s", encoded)
	}
}

func TestConfigurationsFromYAMLFallsBackToShippedDefaults(t *testing.T) {
	defaults := indexer.ConfigurationsFromYAML(config.IndexersConfig{
		BitSearch: config.IndexerConfig{
			Enabled: true, BaseURL: "https://bitsearch.example", APIKey: "key", Cookie: "cookie",
			Categories: []string{"movies"}, RateLimitMS: 200, TimeoutMS: 15000,
		},
		TorrentDownload: config.IndexerConfig{Enabled: true},
		EZTV:            config.IndexerConfig{BaseURL: "https://eztv.example"},
	})
	if len(defaults) != 3 {
		t.Fatalf("default count = %d, want 3", len(defaults))
	}
	if defaults[0].Kind != "bitsearch" || defaults[0].Name != "BitSearch" ||
		defaults[0].BaseURL != "https://bitsearch.example" || defaults[0].APIKey != "key" ||
		defaults[0].Cookie != "cookie" || !defaults[0].Enabled ||
		!reflect.DeepEqual(defaults[0].Categories, []string{"movies"}) ||
		defaults[0].RateLimit != 200*time.Millisecond || defaults[0].Timeout != 15*time.Second {
		t.Errorf("BitSearch default = %#v", defaults[0])
	}
	if defaults[1].Kind != "torrentdownload" || defaults[1].Name != "TorrentDownload" || !defaults[1].Enabled ||
		defaults[1].BaseURL != "https://www.torrentdownloads.pro" {
		t.Errorf("TorrentDownload default = %#v", defaults[1])
	}
	if defaults[2].Kind != "eztv" || defaults[2].Name != "EZTV" || defaults[2].Enabled ||
		defaults[2].BaseURL != "https://eztv.example" || defaults[2].RateLimit != time.Second || defaults[2].Timeout != 30*time.Second {
		t.Errorf("EZTV default = %#v", defaults[2])
	}
}

func TestProjectConfigurationReturnsOnlyStoredBaseURL(t *testing.T) {
	tests := []struct{ stored, want string }{
		{"", ""},
		{"https://operator.example/path", "https://operator.example/path"},
	}
	for _, test := range tests {
		if got := indexer.ProjectConfiguration(indexer.Configuration{Kind: "bitsearch", BaseURL: test.stored}).BaseURL; got != test.want {
			t.Errorf("stored base URL %q projected as %q, want %q", test.stored, got, test.want)
		}
	}
}
