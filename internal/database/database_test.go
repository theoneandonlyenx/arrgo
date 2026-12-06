package database

import (
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/sqlite3"
	"github.com/golang-migrate/migrate/v4/source/iofs"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database/migrations"
)

func latestMigration(t *testing.T) int {
	t.Helper()
	files, err := fs.Glob(migrations.FS, "*.up.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("list migrations: %v", err)
	}
	latest, err := strconv.Atoi(files[len(files)-1][:6])
	if err != nil {
		t.Fatal(err)
	}
	return latest
}

// The baseline migration must build a usable database, seed the default
// quality profiles, and be a no-op when the database is opened again.
func TestNewAppliesBaselineAndReopens(t *testing.T) {
	ups, err := fs.Glob(migrations.FS, "*.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	latest := len(ups)
	cfg := config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")}
	for range 2 {
		db, err := New(cfg)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		var version, dirty, profiles int
		if err := db.QueryRow(`SELECT version, dirty FROM schema_migrations`).Scan(&version, &dirty); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow(`SELECT COUNT(*) FROM quality_profiles`).Scan(&profiles); err != nil {
			t.Fatal(err)
		}
		if version != latest || dirty != 0 || profiles != 4 {
			t.Fatalf("version=%d dirty=%d profiles=%d, want %d/0/4", version, dirty, profiles, latest)
		}
		var source, arrApp, arrResource string
		if err := db.QueryRow(`SELECT source, arr_app, arr_resource FROM indexer_configurations LIMIT 1`).Scan(&source, &arrApp, &arrResource); err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("indexer source columns: %v", err)
		}
		db.Close()
	}
}

// An existing qBittorrent connection must survive the download-client
// migration and read back as type qbittorrent.
func TestDownloadClientsMigrationKeepsExistingConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arrgo.db")
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	driver, err := sqlite3.WithInstance(raw, &sqlite3.Config{})
	if err != nil {
		t.Fatal(err)
	}
	source, err := iofs.New(migrations.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	m, err := migrate.NewWithInstance("iofs", source, "sqlite3", driver)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(1); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO qbittorrent_connection(id, host, api_key, enabled, revision) VALUES(1, 'http://qbt:8080', 'k', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	db, err := New(config.DatabaseConfig{Path: path})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer db.Close()
	var clientType, username, host string
	if err := db.QueryRow(`SELECT client_type, username, host FROM qbittorrent_connection WHERE id=1`).Scan(&clientType, &username, &host); err != nil {
		t.Fatal(err)
	}
	if clientType != "qbittorrent" || username != "" || host != "http://qbt:8080" {
		t.Fatalf("migrated row = %q %q %q", clientType, username, host)
	}
	var mappings int
	if err := db.QueryRow(`SELECT COUNT(*) FROM remote_path_mappings`).Scan(&mappings); err != nil || mappings != 0 {
		t.Fatalf("remote_path_mappings count=%d err=%v", mappings, err)
	}
}
