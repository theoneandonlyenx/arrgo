package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/api/admin"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/library"
)

type healthReconciliation struct {
	health *fulfillment.DownloaderHealth
	err    error
}

func (f healthReconciliation) DownloaderHealth() (*fulfillment.DownloaderHealth, error) {
	return f.health, f.err
}
func (healthReconciliation) Reconcile(context.Context) error { return nil }

type healthLibrary struct{ admin.LibrarySource }

func (healthLibrary) Health() (*library.Health, error) {
	return &library.Health{Counts: map[library.State]int{library.StateMissing: 2}}, nil
}

type healthSettings struct{ tmdbKey string }

func (healthSettings) GetAPIKey() (string, error)        { return "k", nil }
func (healthSettings) RegenerateAPIKey() (string, error) { return "k", nil }
func (f healthSettings) Get(string) (string, error)      { return f.tmdbKey, nil }
func (healthSettings) Set(string, string) error          { return nil }

func healthSources(checks []string) string { return strings.Join(checks, ",") }

func TestArrHealthReportsFailingChecks(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE indexer_configurations SET enabled = 0`); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Media.MoviesPath = filepath.Join(t.TempDir(), "missing")
	cfg.Media.ShowsPath = t.TempDir()
	s := &Server{
		cfg:             cfg,
		settingsService: healthSettings{},
		reconciliation:  healthReconciliation{health: &fulfillment.DownloaderHealth{State: "degraded", Reason: "connection_refused"}},
		library:         healthLibrary{},
		managedIndexers: indexer.NewService(indexer.NewRepository(db.DB), nil, nil),
	}

	checks := s.arrHealth(context.Background())
	var sources []string
	for _, c := range checks {
		sources = append(sources, c.Source)
		if c.Message == "" || c.WikiURL == "" || (c.Type != "error" && c.Type != "warning") {
			t.Errorf("incomplete check %+v", c)
		}
	}
	want := []string{"DownloadClientCheck", "ImportedFilesCheck", "RootFolderCheck", "MetadataCheck", "IndexerCheck"}
	if healthSources(sources) != healthSources(want) {
		t.Fatalf("sources = %v, want %v", sources, want)
	}
}

func TestArrHealthHealthyAndReadFailures(t *testing.T) {
	cfg := &config.Config{}
	cfg.Media.MoviesPath = t.TempDir()
	cfg.Media.ShowsPath = t.TempDir()
	cfg.TMDB.APIKey = "from-config"
	s := &Server{cfg: cfg, settingsService: healthSettings{}, reconciliation: healthReconciliation{health: &fulfillment.DownloaderHealth{State: "healthy"}}}
	if checks := s.arrHealth(context.Background()); checks == nil || len(checks) != 0 {
		t.Fatalf("healthy = %#v, want empty array", checks)
	}

	s.reconciliation = healthReconciliation{err: errors.New("db locked")}
	checks := s.arrHealth(context.Background())
	if len(checks) != 1 || checks[0].Type != "warning" {
		t.Fatalf("read failure = %+v", checks)
	}

	// A file where the root folder should be is missing as a folder.
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Media.MoviesPath = file
	s.reconciliation = nil
	if checks := s.arrHealth(context.Background()); len(checks) != 1 || checks[0].Source != "RootFolderCheck" {
		t.Fatalf("file as root = %+v", checks)
	}
}
