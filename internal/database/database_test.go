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

func openMigrator(t *testing.T, path string) (*sql.DB, *migrate.Migrate) {
	t.Helper()
	raw, err := sql.Open("sqlite3", path+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	driver, err := sqlite3.WithInstance(raw, &sqlite3.Config{})
	if err != nil {
		raw.Close()
		t.Fatal(err)
	}
	source, err := iofs.New(migrations.FS, ".")
	if err != nil {
		raw.Close()
		t.Fatal(err)
	}
	m, err := migrate.NewWithInstance("iofs", source, "sqlite3", driver)
	if err != nil {
		raw.Close()
		t.Fatal(err)
	}
	return raw, m
}

func assertIndexExists(t *testing.T, db *sql.DB, name string) {
	t.Helper()
	var found string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&found); err != nil {
		t.Fatalf("expected index %q to exist: %v", name, err)
	}
}

func TestArrMigrationRoundTripAndDataPreservation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arr-migration.db")
	raw, m := openMigrator(t, path)
	defer raw.Close()

	if err := m.Migrate(13); err != nil {
		t.Fatalf("migrate to 13: %v", err)
	}

	now := "2026-08-23T12:00:00Z"
	if _, err := raw.Exec(`INSERT INTO notifications (name, implementation, config, on_grab, on_import) VALUES ('Discord', 'Discord', '{"webhookUrl":"https://discord.example/hook"}', 1, 1)`); err != nil {
		t.Fatalf("seed notification: %v", err)
	}
	if _, err := raw.Exec(`INSERT INTO fulfillment_intents (id, media_type, external_key, title, state, created_at, updated_at) VALUES (1, 'movie', 'tmdb:100', 'Arrival', 'intent.wanted', ?, ?)`, now, now); err != nil {
		t.Fatalf("seed intent: %v", err)
	}
	if _, err := raw.Exec(`INSERT INTO fulfillment_download_attempts (id, intent_id, attempt_number, info_hash, state) VALUES (10, 1, 1, 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 'attempt.failed')`); err != nil {
		t.Fatalf("seed attempt: %v", err)
	}
	if _, err := raw.Exec(`INSERT INTO fulfillment_release_blacklists (intent_id, canonical_hash, originating_attempt_id, classification_reason, actor, created_at) VALUES (1, 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 10, 'zero_progress', 'system', ?)`, now); err != nil {
		t.Fatalf("seed blacklist: %v", err)
	}
	if _, err := raw.Exec(`INSERT INTO fulfillment_work_items (kind, intent_id, state, run_at, created_at, updated_at) VALUES ('fulfillment.upgrade_search', 0, 'work.pending', ?, ?, ?)`, now, now, now); err != nil {
		t.Fatalf("seed work item: %v", err)
	}

	// Up to 14.
	if err := m.Migrate(14); err != nil {
		t.Fatalf("migrate up to 14: %v", err)
	}

	var notifEnabled, onGrab, onImport bool
	if err := raw.QueryRow(`SELECT enabled, on_grab, on_import FROM notifications WHERE name='Discord'`).Scan(&notifEnabled, &onGrab, &onImport); err != nil {
		t.Fatalf("read migrated notification: %v", err)
	}
	if !notifEnabled || !onGrab || !onImport {
		t.Fatalf("migrated notification = enabled:%v grab:%v import:%v, want all true", notifEnabled, onGrab, onImport)
	}

	// Existing blacklist preserved; multiple NULL originating_attempt_id rows allowed; constraints preserved.
	var existingAttemptID sql.NullInt64
	if err := raw.QueryRow(`SELECT originating_attempt_id FROM fulfillment_release_blacklists WHERE intent_id=1 AND canonical_hash='aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'`).Scan(&existingAttemptID); err != nil || !existingAttemptID.Valid || existingAttemptID.Int64 != 10 {
		t.Fatalf("preserved blacklist attempt_id = %+v err=%v, want 10", existingAttemptID, err)
	}
	for _, hash := range []string{"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "cccccccccccccccccccccccccccccccccccccccc"} {
		if _, err := raw.Exec(`INSERT INTO fulfillment_release_blacklists (intent_id, canonical_hash, originating_attempt_id, classification_reason, actor, created_at) VALUES (1, ?, NULL, 'migrated_radarr', 'migration', ?)`, hash, now); err != nil {
			t.Fatalf("insert NULL-attempt blacklist %s: %v", hash, err)
		}
	}
	if _, err := raw.Exec(`INSERT INTO fulfillment_release_blacklists (intent_id, canonical_hash, originating_attempt_id, classification_reason, actor, created_at) VALUES (1, 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', NULL, 'dup', 'migration', ?)`, now); err == nil {
		t.Fatal("duplicate (intent_id, canonical_hash) succeeded")
	}
	if _, err := raw.Exec(`INSERT INTO fulfillment_release_blacklists (intent_id, canonical_hash, originating_attempt_id, classification_reason, actor, created_at) VALUES (1, 'dddddddddddddddddddddddddddddddddddddddd', 10, 'dup_attempt', 'system', ?)`, now); err == nil {
		t.Fatal("duplicate originating_attempt_id succeeded")
	}
	assertIndexExists(t, raw, "idx_fulfillment_blacklists_intent_expiry")

	// Existing work item preserved; global 'migration.apply' allowed; unknown global rejected.
	var upgradeWorkCount int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM fulfillment_work_items WHERE kind='fulfillment.upgrade_search' AND intent_id=0`).Scan(&upgradeWorkCount); err != nil || upgradeWorkCount != 1 {
		t.Fatalf("preserved work item count = %d err=%v, want 1", upgradeWorkCount, err)
	}
	if _, err := raw.Exec(`INSERT INTO fulfillment_work_items (kind, intent_id, state, run_at, created_at, updated_at) VALUES ('migration.apply', 0, 'work.pending', ?, ?, ?)`, now, now, now); err != nil {
		t.Fatalf("insert global migration.apply work item: %v", err)
	}
	if _, err := raw.Exec(`INSERT INTO fulfillment_work_items (kind, intent_id, state, run_at, created_at, updated_at) VALUES ('unknown.global', 0, 'work.pending', ?, ?, ?)`, now, now, now); err == nil {
		t.Fatal("unknown zero-intent work kind succeeded")
	}
	assertIndexExists(t, raw, "idx_fulfillment_work_due")
	assertIndexExists(t, raw, "idx_fulfillment_work_active")

	// Migration tables and indexes.
	assertIndexExists(t, raw, "idx_migration_batch_items_pending")
	assertIndexExists(t, raw, "idx_migration_batch_rows_batch")
	if _, err := raw.Exec(`INSERT INTO migration_snapshots (source_app, source_mode, source_label, source_version, payload, created_at) VALUES ('radarr', 'archive', 'radarr.zip', '5.0.0', '{}', ?)`, now); err != nil {
		t.Fatalf("insert migration_snapshots: %v", err)
	}
	res, err := raw.Exec(`INSERT INTO migration_batches (state, snapshot_ids, selection, created_at, updated_at) VALUES ('applying', '[1]', '{}', ?, ?)`, now, now)
	if err != nil {
		t.Fatalf("insert migration_batches: %v", err)
	}
	batchID, _ := res.LastInsertId()
	if _, err := raw.Exec(`INSERT INTO migration_batch_items (batch_id, item_kind, item_key, payload, state, updated_at) VALUES (?, 'movie', 'tmdb:100', '{}', 'pending', ?)`, batchID, now); err != nil {
		t.Fatalf("insert migration_batch_items: %v", err)
	}
	if _, err := raw.Exec(`INSERT INTO migration_batch_rows (batch_id, entity_kind, entity_id, action, created_fingerprint, created_at) VALUES (?, 'movie', '1', 'created', 'deadbeef', ?)`, batchID, now); err != nil {
		t.Fatalf("insert migration_batch_rows: %v", err)
	}

	// Down to 13.
	if err := m.Migrate(13); err != nil {
		t.Fatalf("migrate down to 13: %v", err)
	}

	var name string
	if err := raw.QueryRow(`SELECT name FROM notifications WHERE name='Discord'`).Scan(&name); err != nil {
		t.Fatalf("notification lost on downgrade: %v", err)
	}
	if _, err := raw.Exec(`SELECT enabled FROM notifications LIMIT 1`); err == nil {
		t.Fatal("notifications.enabled still exists after downgrade")
	}
	var blCount int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM fulfillment_release_blacklists`).Scan(&blCount); err != nil || blCount != 1 {
		t.Fatalf("blacklist count after downgrade = %d err=%v, want 1 preserved row", blCount, err)
	}
	if _, err := raw.Exec(`INSERT INTO fulfillment_release_blacklists (intent_id, canonical_hash, originating_attempt_id, classification_reason, actor, created_at) VALUES (1, 'eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee', NULL, 'should_fail', 'system', ?)`, now); err == nil {
		t.Fatal("NULL originating_attempt_id succeeded after downgrade to 13")
	}
	if _, err := raw.Exec(`INSERT INTO fulfillment_work_items (kind, intent_id, state, run_at, created_at, updated_at) VALUES ('migration.apply', 0, 'work.pending', ?, ?, ?)`, now, now, now); err == nil {
		t.Fatal("global migration.apply succeeded after downgrade to 13")
	}
	assertIndexExists(t, raw, "idx_fulfillment_blacklists_intent_expiry")
	assertIndexExists(t, raw, "idx_fulfillment_work_due")
	assertIndexExists(t, raw, "idx_fulfillment_work_active")

	// Up to 14 again (round-trip).
	if err := m.Migrate(14); err != nil {
		t.Fatalf("re-migrate up to 14: %v", err)
	}
	if err := raw.QueryRow(`SELECT enabled, on_grab, on_import FROM notifications WHERE name='Discord'`).Scan(&notifEnabled, &onGrab, &onImport); err != nil || !notifEnabled || !onGrab || !onImport {
		t.Fatalf("re-migrated notification = enabled:%v grab:%v import:%v err=%v", notifEnabled, onGrab, onImport, err)
	}
	if err := raw.QueryRow(`SELECT COUNT(*) FROM fulfillment_release_blacklists WHERE originating_attempt_id=10`).Scan(&blCount); err != nil || blCount != 1 {
		t.Fatalf("re-migrated blacklist count = %d err=%v, want 1", blCount, err)
	}
	if err := raw.QueryRow(`SELECT COUNT(*) FROM fulfillment_work_items WHERE kind='fulfillment.upgrade_search'`).Scan(&upgradeWorkCount); err != nil || upgradeWorkCount != 1 {
		t.Fatalf("re-migrated work item count = %d err=%v, want 1", upgradeWorkCount, err)
	}
}
